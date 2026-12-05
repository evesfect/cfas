package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestActivityHook(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ label, kind, event, data, activity string }{
		{"prompt", "claude", "prompt", `"prompt":"hi"`, "working"},
		{"wake", "codex", "prompt", `"prompt":"[cfas wake] go"`, "working"},
		{"pre-tool", "claude", "pre-tool", `"tool_name":"Read"`, "working"},
		{"post-tool", "codex", "post-tool", `"tool_name":"Read"`, "working"},
		{"stop", "codex", "stop", `"hook_event_name":"Stop"`, "idle"},
		{"permission", "claude", "permission-request", `"hook_event_name":"PermissionRequest"`, "needs-input"},
		{"notification", "claude", "notification", `"notification_type":"permission_prompt"`, "needs-input"},
		{"idle notification", "claude", "notification", `"notification_type":"idle_prompt"`, "idle"},
		{"end", "claude", "session-end", `"hook_event_name":"SessionEnd"`, "gone"},
		{"unregistered", "codex", "stop", `"unregistered":true`, ""},
	} {
		t.Run(tt.label, func(t *testing.T) {
			t.Parallel()
			var requests []string
			mux := http.NewServeMux()
			mux.HandleFunc("GET /participants/resolve", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("agentSession") != tt.kind+"/s1" || tt.label == "unregistered" {
					w.WriteHeader(404)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"id":"`+tt.kind+`:1"}`)
			})
			mux.HandleFunc("POST /participants/{id}/activity", func(w http.ResponseWriter, r *http.Request) {
				var data struct{ Activity string }
				if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
					t.Error(err)
				}
				requests = append(requests, r.PathValue("id")+" "+r.Header.Get("X-Cfas-Participant")+" "+data.Activity)
				w.WriteHeader(204)
			})
			mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, "[]")
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"hook", tt.kind, tt.event}, strings.NewReader(`{"session_id":"s1",`+tt.data+`}`), &stdout, &stderr, func(string) string { return srv.URL })
			if code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
				t.Errorf("exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
			}
			var want []string
			if tt.activity != "" {
				want = []string{tt.kind + ":1 " + tt.kind + ":1 " + tt.activity}
			}
			if !reflect.DeepEqual(requests, want) {
				t.Errorf("got %q, want %q", requests, want)
			}
		})
	}
}
