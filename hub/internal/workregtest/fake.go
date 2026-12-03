// Package workregtest fakes workreg's event stream and task endpoints for the hub's tests.
package workregtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

// Workreg is a fake workreg.
type Workreg struct {
	URL string

	mu     sync.Mutex
	events []map[string]any
	tasks  []workreg.Task
	added  chan struct{} // closed and replaced when an event is added
}

// New serves a fake workreg with no tasks or events.
func New(t *testing.T) *Workreg {
	w := &Workreg{added: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", w.stream)
	mux.HandleFunc("GET /tasks", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		write(rw, http.StatusOK, w.tasks)
	})
	mux.HandleFunc("GET /tasks/{id}", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		i := slices.IndexFunc(w.tasks, func(t workreg.Task) bool { return t.Id == r.PathValue("id") })
		if i < 0 {
			write(rw, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "not_found", "message": "no such task"}})
			return
		}
		write(rw, http.StatusOK, w.tasks[i])
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	w.URL = srv.URL
	return w
}

// Set adds or replaces a task and adds a task.state_changed event about it.
func (w *Workreg) Set(t workreg.Task) {
	if t.Scope == nil {
		t.Scope = []workreg.ScopeEntry{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if i := slices.IndexFunc(w.tasks, func(o workreg.Task) bool { return o.Id == t.Id }); i >= 0 {
		w.tasks[i] = t
	} else {
		w.tasks = append(w.tasks, t)
	}
	w.addLocked(map[string]any{"type": "task.state_changed", "task": t.Id, "data": map[string]any{"from": t.State, "to": t.State}})
}

// Event adds an event that is about no task.
func (w *Workreg) Event() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.addLocked(map[string]any{"type": "hold.placed", "data": map[string]any{}})
}

func (w *Workreg) addLocked(ev map[string]any) {
	ev["seq"], ev["ts"], ev["project"], ev["attention"] = len(w.events)+1, "2026-12-03T10:00:00Z", "game", false
	w.events = append(w.events, ev)
	close(w.added)
	w.added = make(chan struct{})
}

// stream serves the events after since, then each new one, until the client leaves.
func (w *Workreg) stream(rw http.ResponseWriter, r *http.Request) {
	var since int
	fmt.Sscan(r.URL.Query().Get("since"), &since)
	rw.Header().Set("Content-Type", "text/event-stream")
	for {
		w.mu.Lock()
		pending, added := slices.Clone(w.events[min(since, len(w.events)):]), w.added
		w.mu.Unlock()
		for _, ev := range pending {
			data, _ := json.Marshal(ev)
			fmt.Fprintf(rw, "data: %s\n\n", data)
			since++
		}
		rw.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-added:
		}
	}
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
