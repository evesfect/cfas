package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeWorkreg answers registration as workreg does for one bound session,
// claude/bound as claude:1, which owns an active task.
func fakeWorkreg(t *testing.T, repo string) (url string, requests *[]string) {
	t.Helper()
	var got []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[{"name":"game","repo":`+quotedPath(repo)+`}]`)
	})
	mux.HandleFunc("POST /participants", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, string(bytes.TrimSpace(body)))
		var reg struct{ Kind, Session, Name string }
		json.Unmarshal(body, &reg)
		id := map[string]string{"claude": "claude:2", "codex": "codex:2", "agent": "agent:2", "human": "human:" + reg.Name}[reg.Kind]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": id, "kind": reg.Kind, "bound": true, "createdAt": "2026-12-03T00:00:00Z"})
	})
	mux.HandleFunc("GET /participants/resolve", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("agentSession") != "claude/bound" {
			http.Error(w, `{"error":{"code":"not_found","message":"no"}}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "claude:1", "kind": "claude", "bound": true, "createdAt": "2026-12-03T00:00:00Z"})
	})
	mux.HandleFunc("DELETE /participants/{id}/binding", func(w http.ResponseWriter, r *http.Request) {
		got = append(got, "unbind "+r.PathValue("id"))
		if r.PathValue("id") == "claude:1" {
			http.Error(w, `{"error":{"code":"conflict","message":"owns an active task"}}`, http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, &got
}

func TestRegistration(t *testing.T) {
	repo := enrollmentCheckout(t)
	t.Chdir(repo)
	for _, tt := range []struct {
		name    string
		args    []string
		env     map[string]string
		code    int
		stdout  string
		request string
	}{
		{name: "a Claude Code session", args: []string{"register"}, env: map[string]string{"CLAUDE_CODE_SESSION_ID": "s1"},
			stdout: "claude:2\n", request: `{"kind":"claude","session":"s1"}`},
		{name: "a Codex thread", args: []string{"register"}, env: map[string]string{"CODEX_THREAD_ID": "t1"},
			stdout: "codex:2\n", request: `{"kind":"codex","session":"t1"}`},
		{name: "a named Codex thread", args: []string{"register", "-n", "Joshy"}, env: map[string]string{"CODEX_THREAD_ID": "t1"},
			stdout: "codex:2\n", request: `{"kind":"codex","name":"Joshy","session":"t1"}`},
		{name: "a named shell", args: []string{"register", "--shell", "-n", "Shell"},
			stdout: "export CFAS_ID=agent:2\n", request: `{"kind":"agent","name":"Shell"}`},
		{name: "human name flag conflict", args: []string{"register", "--human", "eve", "-n", "other"}, code: 1},
		{name: "a shell", args: []string{"register", "--shell"}, env: map[string]string{"CLAUDE_CODE_SESSION_ID": "s1"},
			stdout: "export CFAS_ID=agent:2\n", request: `{"kind":"agent"}`},
		{name: "a human", args: []string{"register", "--human", "eve"},
			stdout: "export CFAS_ID=human:eve\n", request: `{"kind":"human","name":"eve"}`},
		{name: "no session to register", args: []string{"register"}, code: 1},
		{name: "whoami from CFAS_ID", args: []string{"whoami"}, env: map[string]string{"CFAS_ID": "agent:3", "CLAUDE_CODE_SESSION_ID": "bound"},
			stdout: "agent:3\n"},
		{name: "whoami from the session", args: []string{"whoami"}, env: map[string]string{"CLAUDE_CODE_SESSION_ID": "bound"},
			stdout: "claude:1\n"},
		{name: "whoami unregistered", args: []string{"whoami"}, env: map[string]string{"CLAUDE_CODE_SESSION_ID": "other"}, code: 1},
		{name: "unregister", args: []string{"unregister"}, env: map[string]string{"CFAS_ID": "agent:3"}, request: "unbind agent:3"},
		{name: "unregister with an active task", args: []string{"unregister"}, env: map[string]string{"CLAUDE_CODE_SESSION_ID": "bound"},
			code: 2, request: "unbind claude:1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			url, requests := fakeWorkreg(t, repo)
			env := map[string]string{"WORKREG_URL": url, "LOCALAPPDATA": t.TempDir()}
			for k, v := range tt.env {
				env[k] = v
			}
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), tt.args, nil, &stdout, &stderr, func(k string) string { return env[k] })
			if code != tt.code || stdout.String() != tt.stdout {
				t.Errorf("exit %d, stdout %q (stderr %q); want %d, %q", code, stdout.String(), stderr.String(), tt.code, tt.stdout)
			}
			if tt.request != "" && strings.Join(*requests, ";") != tt.request {
				t.Errorf("requests %q, want %q", *requests, tt.request)
			}
		})
	}
}
