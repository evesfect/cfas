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

// fakeControl answers the human commands' calls to workreg and validator, which
// share one address here, and records the calls that change something.
func fakeControl(t *testing.T) (url string, requests *[]string) {
	t.Helper()
	var got []string
	reply := func(w http.ResponseWriter, status int, v string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, v)
	}
	// record notes the call and refuses a caller that is not a human, as the services do.
	record := func(w http.ResponseWriter, r *http.Request, what string, ok string) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(what+" "+string(bytes.TrimSpace(body)))+" as "+r.Header.Get("X-Cfas-Participant"))
		if !strings.HasPrefix(r.Header.Get("X-Cfas-Participant"), "human:") {
			reply(w, http.StatusForbidden, `{"error":{"code":"forbidden","message":"only a human may do that"}}`)
			return
		}
		if ok == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		reply(w, http.StatusOK, ok)
	}
	const round = `{"id":4,"state":"compiling","members":[],"waitingFor":[],"queue":[],"openedAt":"2026-12-04T09:00:00Z","stopping":true}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /participants", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, `[{"id":"claude:1","kind":"claude","bound":true,"name":"Joshy","createdAt":"2026-12-03T00:00:00Z"},
			{"id":"codex:2","kind":"codex","bound":true,"createdAt":"2026-12-03T00:00:00Z"}]`)
	})
	mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, `[{"id":"T1","issue":1,"owner":"claude:1","state":"awaiting-approval","scope":[]},
			{"id":"T3","issue":3,"owner":"claude:1","state":"blocked","scope":[]},
			{"id":"T4","issue":4,"owner":"codex:2","state":"blocked","scope":[]},
			{"id":"T5","issue":5,"owner":"codex:2","state":"blocked","scope":[]}]`)
	})
	mux.HandleFunc("GET /tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, `{"id":"`+r.PathValue("id")+`","issue":7,"owner":"codex:2","state":"awaiting-approval","scope":[]}`)
	})
	mux.HandleFunc("POST /tasks/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, "approve "+r.PathValue("id"), `{"id":"`+r.PathValue("id")+`","state":"done","commit":"abc1234"}`)
	})
	mux.HandleFunc("POST /tasks/{id}/reject", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, "reject "+r.PathValue("id"), `{"id":"`+r.PathValue("id")+`","state":"failed"}`)
	})
	mux.HandleFunc("DELETE /tasks/{id}/blocker", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, "answer "+r.PathValue("id"), `{"id":"`+r.PathValue("id")+`","state":"implementing"}`)
	})
	mux.HandleFunc("PUT /priority", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, "priority", `{"lock":"idle","priority":"user","editor":{"reachable":true},"round":`+round+`}`)
	})
	mux.HandleFunc("PUT /approval", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, "approval", `{"name":"game","repo":"/game","approval":{"mode":"auto"}}`)
	})
	mux.HandleFunc("PUT /testing", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, "testing", `{"lock":"idle","priority":"agents","editor":{"reachable":true},"testing":{"mode":"balanced"}}`)
	})
	mux.HandleFunc("POST /rounds/current/run", func(w http.ResponseWriter, r *http.Request) { record(w, r, "run", round) })
	mux.HandleFunc("POST /rounds/current/abort", func(w http.ResponseWriter, r *http.Request) { record(w, r, "abort", round) })
	mux.HandleFunc("POST /turns/current/end", func(w http.ResponseWriter, r *http.Request) { record(w, r, "end turn", "") })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, &got
}

// PLAN.md §6.6: the human commands are thin calls to the services as the user, and
// name a task by its ID or by the agent whose one task is in the state they need.
func TestHumanCommands(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		args     []string
		code     int
		stdout   string
		requests string
	}{
		{"priority user", []string{"priority", "user"}, 0, "Priority: user", `priority {"priority":"user"} as human:eve`},
		{"an unknown priority", []string{"priority", "me"}, 1, "", ""},
		{"approval auto", []string{"approval", "auto"}, 0, "Approval: auto", `approval {"mode":"auto"} as human:eve`},
		{"an unknown approval mode", []string{"approval", "sometimes"}, 1, "", ""},
		{"testing balanced", []string{"testing", "balanced"}, 0, "Testing: balanced", `testing {"mode":"balanced"} as human:eve`},
		{"an unknown testing mode", []string{"testing", "never"}, 1, "", ""},
		{"an agent may not set the testing mode", []string{"testing", "--as", "claude:1", "strict"}, 2, "", `testing {"mode":"strict"} as claude:1`},
		{"run now", []string{"round", "run"}, 0, "Round 4", "run as human:eve"},
		{"abort", []string{"round", "abort"}, 0, "Round 4 stops at the next safe boundary. Its unfinished work waits until you run a round.", `abort {"now":false} as human:eve`},
		{"emergency stop", []string{"round", "abort", "--now"}, 0, "Emergency stop: round 4 stops now. Its unfinished work waits until you run a round.", `abort {"now":true} as human:eve`},
		{"end the turn", []string{"turn", "end", "stuck", "in", "Play", "Mode"}, 0, "ended", `end turn {"reason":"stuck in Play Mode"} as human:eve`},
		{"an agent is refused", []string{"priority", "--as", "claude:1", "user"}, 2, "", `priority {"priority":"user"} as claude:1`},
		{"approve an agent's task and a task", []string{"approve", "Joshy", "T7"}, 0, "Approved T1: committed abc1234",
			"approve T1 as human:eve;approve T7 as human:eve"},
		{"approve an unknown agent", []string{"approve", "Ghost"}, 1, "", ""},
		{"reject", []string{"reject", "claude:1", "fix the menu"}, 0, "Rejected T1", `reject T1 {"feedback":"fix the menu"} as human:eve`},
		{"reject without feedback", []string{"reject", "Joshy"}, 1, "", ""},
		{"answer", []string{"answer", "Joshy", "use the old API"}, 0, "Answered T3", `answer T3 {"answer":"use the old API"} as human:eve`},
		{"answer an agent with two questions", []string{"answer", "codex:2", "yes"}, 1, "", ""},
		{"answer an agent with none", []string{"answer", "Joshy", "T1"}, 0, "Answered T3", `answer T3 {"answer":"T1"} as human:eve`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url, requests := fakeControl(t)
			env := map[string]string{"WORKREG_URL": url, "VALIDATOR_URL": url, "CFAS_ID": "human:eve"}
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), tc.args, nil, &stdout, &stderr, func(k string) string { return env[k] })
			if code != tc.code || !strings.Contains(stdout.String(), tc.stdout) {
				t.Errorf("exit %d, stdout %q, stderr %q; want %d, %q", code, &stdout, &stderr, tc.code, tc.stdout)
			}
			if got := strings.Join(*requests, ";"); got != tc.requests {
				t.Errorf("requests %q, want %q", got, tc.requests)
			}
		})
	}
}
