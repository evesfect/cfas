package monitor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatchRefreshesWithoutMutatingServices(t *testing.T) {
	t.Parallel()
	changed := make(chan struct{})
	var after atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-changed:
			after.Store(true)
			fmt.Fprint(w, "id: 1\ndata: {\"seq\":1,\"type\":\"priority.changed\",\"project\":\"game\",\"ts\":\"2026-01-01T00:00:00Z\",\"data\":{}}\n\n")
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
			return
		}
		<-r.Context().Done()
	})
	for path, body := range map[string]string{"/participants": "[]", "/tasks": "[]", "/holds": "[]", "/audit": `{"files":[]}`} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, body)
		})
	}
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		priority := "agents"
		if after.Load() {
			priority = "user"
		}
		fmt.Fprintf(w, `{"lock":"idle","priority":%q,"editor":{"reachable":true,"autoRefresh":"disabled"}}`, priority)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("monitor issued %s %s", r.Method, r.URL.Path)
			w.WriteHeader(405)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	updates, err := Watch(ctx, server.URL, server.URL, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	await := func(priority string) Snapshot {
		t.Helper()
		for {
			select {
			case s, ok := <-updates:
				if !ok {
					t.Fatal("updates stopped")
				}
				if s.Priority == priority && s.Workreg == "up" && s.Validator == "up" {
					return s
				}
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s priority", priority)
			}
		}
	}
	await("agents")
	close(changed)
	s := await("user")
	if s.Project != "game" || !strings.Contains(strings.Join(s.Events, " "), "priority.changed") {
		t.Fatalf("missing live data: %+v", s)
	}
}

func TestTimelineStopsAtLastSnapshotOfStaleService(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	last := start.Add(time.Minute)
	for _, row := range []struct {
		name            string
		work, validator bool
		want            [4]bool
	}{
		{"workreg disconnected", true, false, [4]bool{false, false, true, true}},
		{"validator disconnected", false, true, [4]bool{true, true, false, true}},
	} {
		t.Run(row.name, func(t *testing.T) {
			work := serviceView{connected: !row.work, snapshot: Snapshot{Now: last}}
			validator := serviceView{connected: !row.validator, snapshot: Snapshot{Now: last}}
			lanes := []Lane{
				{Name: "Round", Spans: []Span{{Start: start, Kind: "wait"}}},
				{Name: "Editor", Spans: []Span{{Start: start, Kind: "test"}}},
				{Name: "Agent", Spans: []Span{{Start: start, Kind: "work"}}},
				{Name: "Testing agent", Spans: []Span{{Start: start, Kind: "test"}}},
			}
			capStaleTimeline(lanes, work, validator)
			for i, lane := range lanes {
				span := lane.Spans[0]
				cutoff := span.ObservedUntil
				if !span.End.IsZero() || row.want[i] && !cutoff.Equal(last) || !row.want[i] && !cutoff.IsZero() {
					t.Errorf("%s: end %v, cutoff %v, want cap: %t", lane.Name, span.End, cutoff, row.want[i])
				}
				m := newMonitor("timeline", true, nil)
				m.snapshot.Timeline = lanes
				detail := strings.Join(m.spanDetail(monitorSpanRef{lane: i, span: span}, start, last.Add(time.Minute), 110, 5), "\n")
				if strings.Contains(detail, "last observed") != row.want[i] {
					t.Errorf("%s has incorrect stale detail: %s", lane.Name, detail)
				}
			}
		})
	}
}
