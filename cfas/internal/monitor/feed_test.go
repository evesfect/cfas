package monitor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadEvents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, wire string
		want       int64
	}{
		{"empty keepalive", ": comment\n\n", 0},
		{"resume with replay duplicate", "data: {\"seq\":4}\n\ndata: {\"seq\":5,\n data: \"type\":\"turn.started\"}\n\n", 5},
		{"partial event is not committed", "data: {\"seq\":5}\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got int64
			_ = readEvents(strings.NewReader(strings.ReplaceAll(tc.wire, "\n data:", "\ndata:")), 4, func(e event) { got = e.Seq })
			if got != tc.want {
				t.Fatalf("received sequence %d; want %d", got, tc.want)
			}
		})
	}
}

func TestFollowEventsReconnectsWithSequence(t *testing.T) {
	t.Parallel()
	seen := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/events" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		seq := r.URL.Query().Get("since")
		seen <- seq
		w.Header().Set("Content-Type", "text/event-stream")
		if seq == "0" {
			fmt.Fprint(w, "data: {\"seq\":1}\n\n")
			return
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	received := make(chan update, 8)
	go follow(ctx, server.Client(), server.URL, received)
	for _, want := range []string{"0", "1"} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("since = %q; want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatal("stream did not connect")
		}
	}
}
