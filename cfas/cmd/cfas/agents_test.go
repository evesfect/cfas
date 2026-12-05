package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgents(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		label, people, tasks string
		want                 []string
	}{
		{"empty", `[]`, `[]`, []string{"No agents registered."}},
		{"display", `[{"id":"claude:1","kind":"claude","bound":true,"name":"Joshy","activity":"needs-input"},{"id":"human:eve","kind":"human","bound":true},{"id":"codex:2","kind":"codex","bound":true,"activity":"gone"}]`,
			`[{"id":"T3","issue":42,"owner":"claude:1","state":"implementing","scope":[{"glob":"Assets/**","system":"ui"}]}]`, []string{"Joshy needs input", "T3", "#42", "ui", "codex:2 has ended"}},
	} {
		t.Run(tt.label, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("GET /participants", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tt.people)
			})
			mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tt.tasks)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), []string{"agents"}, nil, &stdout, &stderr, func(string) string { return srv.URL }); code != 0 {
				t.Fatalf("exit %d: %s", code, &stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("missing %q in %q", want, &stdout)
				}
			}
			if strings.Contains(stdout.String(), "human:eve") || strings.Contains(stdout.String(), "implementing") {
				t.Errorf("unexpected agent state: %s", &stdout)
			}
		})
	}
}
