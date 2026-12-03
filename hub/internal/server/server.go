// Package server is the hub server: it follows each service's event stream and
// fans health and events out to clients over one WebSocket.
package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/evesfect/cfas/hub/internal/api"
	"github.com/evesfect/cfas/hub/internal/github"
	"github.com/evesfect/cfas/hub/internal/store"
	"github.com/evesfect/cfas/hub/internal/web"
	"github.com/evesfect/cfas/hub/internal/workreg"
)

const (
	// sendBuffer is how many messages may wait for one client; a client that
	// falls further behind is dropped so it cannot hold up the others.
	sendBuffer = 1024
	// writeTimeout is how long one message may take to reach a client.
	writeTimeout = 10 * time.Second
)

// Service is a service the hub follows.
type Service struct {
	Name api.ServiceName
	URL  string
}

// Options configure a hub.
type Options struct {
	Store  *store.Store
	Repo   string         // the game repository, whose origin is the GitHub repository
	GitHub *github.Config // nil: no issues API and no Status sync
}

// Hub follows the services' event streams and serves the hub API.
type Hub struct {
	services   []Service
	retryDelay time.Duration
	http       *http.Client
	store      *store.Store
	repo       string
	workreg    *workreg.Client // nil when the hub follows no workreg

	mu      sync.Mutex
	health  []api.ServiceHealth // same order as services
	clients map[*client]struct{}

	gh issues
}

type client struct {
	send chan []byte // closed when the hub drops the client
}

// New returns a hub for the given services and options. Each service starts as
// unreachable until Run connects to it.
func New(services []Service, opts Options) *Hub {
	h := &Hub{
		services: services, retryDelay: 2 * time.Second, http: &http.Client{},
		store: opts.Store, repo: opts.Repo, workreg: workregClient(services),
		clients: map[*client]struct{}{},
	}
	for _, s := range services {
		h.health = append(h.health, api.ServiceHealth{Name: s.Name, Url: s.URL, Reachable: false, Error: ptr("not connected yet")})
	}
	h.newIssues(opts.GitHub)
	return h
}

// Run follows every service's event stream, and syncs GitHub if the hub has it,
// until ctx ends, reconnecting after errors.
func (h *Hub) Run(ctx context.Context) {
	var wg sync.WaitGroup
	if h.gh.syncer != nil {
		wg.Go(func() {
			if err := h.gh.syncer.Run(ctx); err != nil {
				h.reportSync(err)
			}
		})
	}
	for i := range h.services {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.watch(ctx, i)
		}()
	}
	wg.Wait()
}

// Handler serves the hub API, and hub-web at /.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web.Files())) // the API's more specific routes win
	return api.HandlerWithOptions(h, api.StdHTTPServerOptions{BaseRouter: mux})
}

func (h *Hub) watch(ctx context.Context, i int) {
	var last int64
	for ctx.Err() == nil {
		err := h.follow(ctx, i, &last)
		if ctx.Err() != nil {
			return
		}
		h.setHealth(i, false, err.Error())
		select {
		case <-ctx.Done():
			return
		case <-time.After(h.retryDelay):
		}
	}
}

// follow reads one connection to a service's event stream, publishing events after
// *last and advancing it, so a reconnect resumes without repeating or missing events.
func (h *Hub) follow(ctx context.Context, i int, last *int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/events?since=%d", h.services[i].URL, *last), nil)
	if err != nil {
		return err
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("event stream answered %s", resp.Status)
	}
	h.setHealth(i, true, "")
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20) // events can be larger than the default 64 KB line limit
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return fmt.Errorf("unreadable event: %w", err)
		}
		seq, _ := ev["seq"].(float64)
		if int64(seq) <= *last {
			continue
		}
		*last = int64(seq)
		h.publish(api.EventMessage{Type: api.Event, Service: h.services[i].Name, Event: ev})
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return errors.New("event stream ended")
}

func (h *Hub) setHealth(i int, reachable bool, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cur := &h.health[i]
	if cur.Reachable == reachable && deref(cur.Error) == reason {
		return
	}
	cur.Reachable, cur.Error = reachable, nil
	if reason != "" {
		cur.Error = ptr(reason)
	}
	h.broadcastLocked(h.healthMessageLocked())
}

func (h *Hub) healthMessageLocked() api.HealthMessage {
	return api.HealthMessage{Type: api.HealthMessageTypeHealth, Services: append([]api.ServiceHealth(nil), h.health...)}
}

func (h *Hub) publish(msg any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(msg)
}

// broadcastLocked queues msg for every client and drops clients whose queue is full.
func (h *Hub) broadcastLocked(msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	for c := range h.clients {
		select {
		case c.send <- data:
		default:
			delete(h.clients, c)
			close(c.send)
		}
	}
}

func (h *Hub) clientCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// GetHealth reports whether each service is reachable.
func (h *Hub) GetHealth(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	health := api.Health{Services: append([]api.ServiceHealth(nil), h.health...)}
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(health)
}

// Connect upgrades to the client WebSocket: the current health first, then every
// change and event. Clients send nothing.
func (h *Hub) Connect(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	c := &client{send: make(chan []byte, sendBuffer)}
	h.mu.Lock()
	health, _ := json.Marshal(h.healthMessageLocked())
	// Queued before registering, so it precedes any change or event.
	c.send <- health
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
	}()

	ctx := conn.CloseRead(r.Context())
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-c.send:
			if !ok {
				conn.Close(websocket.StatusPolicyViolation, "client too slow")
				return
			}
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := conn.Write(wctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
