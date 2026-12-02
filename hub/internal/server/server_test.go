package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/store"
)

// fake is a service whose event stream the test drives.
type fake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	down  bool
	conns chan *stream
}

// stream is one connection to a fake's event stream.
type stream struct {
	since int64
	send  chan string
	close chan struct{}
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{conns: make(chan *stream, 16)}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		down := f.down
		f.mu.Unlock()
		if down || r.URL.Path != "/events" {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		s := &stream{since: since, send: make(chan string, 4096), close: make(chan struct{})}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		f.conns <- s
		for {
			select {
			case ev := <-s.send:
				fmt.Fprintf(w, "data: %s\n\n", ev)
				w.(http.Flusher).Flush()
			case <-s.close:
				return
			case <-r.Context().Done():
				return
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) setDown(down bool) { f.mu.Lock(); f.down = down; f.mu.Unlock() }

func (f *fake) next(t *testing.T) *stream {
	t.Helper()
	select {
	case s := <-f.conns:
		return s
	case <-time.After(10 * time.Second): // fails a hung test instead of blocking the run
		t.Fatal("the hub did not connect to the service")
		return nil
	}
}

func event(seq int64) string {
	return fmt.Sprintf(`{"seq":%d,"ts":"2026-12-02T10:00:00Z","type":"task.claimed","project":"game","attention":false,"data":{}}`, seq)
}

// startHub runs a hub following the given services and returns its URL and the hub.
func startHub(t *testing.T, services ...Service) (string, *Hub) {
	t.Helper()
	return startHubWith(t, Options{}, services...)
}

// startHubWith runs a hub with opts, filling in a fresh database if opts has none.
func startHubWith(t *testing.T, opts Options, services ...Service) (string, *Hub) {
	t.Helper()
	if opts.Store == nil {
		st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"), api.Settings{ScrollbackBytes: 1 << 20, Shell: api.Command{"sh"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		opts.Store = st
	}
	h := New(services, opts)
	h.retryDelay = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go h.Run(ctx)
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { h.Close(); cancel(); srv.Close() })
	return srv.URL, h
}

// message is a decoded hub message of any kind.
type message struct {
	Type     string              `json:"type"`
	Services []api.ServiceHealth `json:"services"`
	Service  string              `json:"service"`
	Event    struct {
		Seq int64 `json:"seq"`
	} `json:"event"`
	Sessions []api.Session `json:"sessions"`
	Session  int64         `json:"session"`
	Offset   int64         `json:"offset"`
	Data     []byte        `json:"data"`
}

// dial connects a client and returns a channel of its messages.
func dial(t *testing.T, url string) <-chan message { return connect(t, url).msgs }

// wsClient is a connected client: its messages, a way to send, and a way to disconnect.
type wsClient struct {
	msgs  <-chan message
	conn  *websocket.Conn
	close context.CancelFunc
}

func (c *wsClient) send(t *testing.T, m any) {
	t.Helper()
	data, _ := json.Marshal(m)
	if err := c.conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
}

func connect(t *testing.T, url string) *wsClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(8 << 20)
	out := make(chan message, 8192)
	registered := make(chan struct{})
	go func() {
		defer close(out)
		for first := true; ; first = false {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var m message
			if json.Unmarshal(data, &m) == nil {
				out <- m
			}
			if first {
				close(registered)
			}
		}
	}()
	// The hub queues the first message as it registers the client, so after it
	// arrives no event, change or output can be missed.
	select {
	case <-registered:
	case <-time.After(10 * time.Second): // fails a hung test instead of blocking the run
		t.Fatal("the hub sent no first message")
	}
	return &wsClient{msgs: out, conn: conn, close: cancel}
}

func recv(t *testing.T, msgs <-chan message) message {
	t.Helper()
	select {
	case m, ok := <-msgs:
		if !ok {
			t.Fatal("the connection closed")
		}
		return m
	case <-time.After(10 * time.Second): // fails a hung test instead of blocking the run
		t.Fatal("no message arrived")
		return message{}
	}
}

// nextEvent skips health messages and returns the next event.
func nextEvent(t *testing.T, msgs <-chan message) message {
	t.Helper()
	for {
		if m := recv(t, msgs); m.Type == "event" {
			return m
		}
	}
}

// waitHealth skips events until a health message shows service reachable == want.
func waitHealth(t *testing.T, msgs <-chan message, service string, want bool) {
	t.Helper()
	for {
		m := recv(t, msgs)
		for _, s := range m.Services {
			if m.Type == "health" && string(s.Name) == service && s.Reachable == want {
				return
			}
		}
	}
}

func TestEventsFromAllServicesReachClients(t *testing.T) {
	t.Parallel()
	a, b := newFake(t), newFake(t)
	url, _ := startHub(t, Service{Name: api.Workreg, URL: a.srv.URL}, Service{Name: api.Unityval, URL: b.srv.URL})
	sa, sb := a.next(t), b.next(t)
	msgs := dial(t, url)
	waitHealth(t, msgs, "unityval", true)

	sa.send <- event(1)
	sb.send <- event(1)
	sa.send <- event(2)
	got := map[string][]int64{}
	for range 3 {
		m := nextEvent(t, msgs)
		got[m.Service] = append(got[m.Service], m.Event.Seq)
	}
	if fmt.Sprint(got["workreg"]) != "[1 2]" || fmt.Sprint(got["unityval"]) != "[1]" {
		t.Errorf("events by service = %v", got)
	}
}

func TestNewClientGetsCurrentHealthFirst(t *testing.T) {
	t.Parallel()
	a := newFake(t)
	url, _ := startHub(t, Service{Name: api.Workreg, URL: a.srv.URL})
	a.next(t)
	waitHealth(t, dial(t, url), "workreg", true)

	first := recv(t, dial(t, url))
	if first.Type != "health" || len(first.Services) != 1 || !first.Services[0].Reachable {
		t.Errorf("first message of a new client = %+v", first)
	}
}

func TestRecoversAndResumesAfterLastEvent(t *testing.T) {
	t.Parallel()
	a := newFake(t)
	url, _ := startHub(t, Service{Name: api.Workreg, URL: a.srv.URL})
	s := a.next(t)
	msgs := dial(t, url)
	s.send <- event(1)
	s.send <- event(2)
	if nextEvent(t, msgs).Event.Seq != 1 || nextEvent(t, msgs).Event.Seq != 2 {
		t.Fatal("events 1 and 2 did not arrive in order")
	}

	a.setDown(true)
	close(s.close)
	waitHealth(t, msgs, "workreg", false)

	a.setDown(false)
	s = a.next(t)
	if s.since != 2 {
		t.Errorf("reconnected with since=%d, want 2", s.since)
	}
	waitHealth(t, msgs, "workreg", true)
	s.send <- event(2) // a duplicate the service might resend
	s.send <- event(3)
	if m := nextEvent(t, msgs); m.Event.Seq != 3 {
		t.Errorf("event after recovery = %d, want 3 (2 must not repeat)", m.Event.Seq)
	}
}

func TestHealthEndpoint(t *testing.T) {
	t.Parallel()
	a := newFake(t)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close() // an address where nothing listens
	url, _ := startHub(t, Service{Name: api.Workreg, URL: a.srv.URL}, Service{Name: api.Unityval, URL: gone.URL})
	a.next(t)
	waitHealth(t, dial(t, url), "workreg", true)

	resp, err := http.Get(url + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var h api.Health
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		t.Fatal(err)
	}
	if len(h.Services) != 2 || !h.Services[0].Reachable || h.Services[1].Reachable || h.Services[1].Error == nil {
		t.Errorf("health = %+v", h)
	}
}

func TestStalledClientIsDroppedOthersKeepReceiving(t *testing.T) {
	t.Parallel()
	a := newFake(t)
	url, h := startHub(t, Service{Name: api.Workreg, URL: a.srv.URL})
	s := a.next(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stalled, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stalled.CloseNow() // never read from: its buffers fill up
	healthy := dial(t, url)

	const total = 3000
	padding := strings.Repeat("x", 4096)
	go func() {
		for seq := int64(1); seq <= total; seq++ {
			s.send <- strings.Replace(event(seq), `"data":{}`, `"data":{"pad":"`+padding+`"}`, 1)
		}
	}()
	for want := int64(1); want <= total; want++ {
		if got := nextEvent(t, healthy).Event.Seq; got != want {
			t.Fatalf("healthy client got event %d, want %d", got, want)
		}
	}
	if n := h.clientCount(); n != 1 {
		t.Errorf("clients after the burst = %d, want 1 (the stalled one dropped)", n)
	}
}
