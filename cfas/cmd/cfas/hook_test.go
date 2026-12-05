package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeServices answers the hooks' calls to workreg and validator and records the
// ones that change something. claude/s1 is claude:1, which owns tasks.
func fakeServices(t *testing.T, tasks string) (workregURL, validatorURL string, requests *[]string) {
	t.Helper()
	var got []string
	record := func(r *http.Request, what string) {
		got = append(got, what+" as "+r.Header.Get("X-Cfas-Participant"))
	}
	reply := func(w http.ResponseWriter, v string) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /participants/resolve", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("agentSession") != "claude/s1" {
			http.Error(w, `{"error":{"code":"not_found","message":"no"}}`, http.StatusNotFound)
			return
		}
		reply(w, `{"id":"claude:1","kind":"claude","bound":true,"createdAt":"2026-12-03T00:00:00Z"}`)
	})
	mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) { reply(w, tasks) })
	mux.HandleFunc("POST /tasks/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		record(r, "approve "+r.PathValue("id"))
		reply(w, `{"id":"T1","state":"done","owner":"claude:1","commit":"abc1234"}`)
	})
	mux.HandleFunc("POST /tasks/{id}/reject", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		record(r, "reject "+r.PathValue("id")+" "+string(bytes.TrimSpace(body)))
		reply(w, `{"id":"T1","state":"failed","owner":"claude:1"}`)
	})
	mux.HandleFunc("DELETE /tasks/{id}/blocker", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		record(r, "unblock "+r.PathValue("id")+" "+string(bytes.TrimSpace(body)))
		reply(w, `{"id":"T1","state":"implementing","owner":"claude:1"}`)
	})
	mux.HandleFunc("GET /holds/check", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Query().Get("path")
		got = append(got, "hold-check "+filepath.Base(path))
		if strings.Contains(path, "Held") {
			reply(w, `{"path":"x","allowed":false,"hold":{"id":"1","paths":["Assets/**"],"placedBy":"service:validator","reason":"round 1 is compiling"}}`)
			return
		}
		reply(w, `{"path":"x","allowed":true}`)
	})
	mux.HandleFunc("POST /edits", func(w http.ResponseWriter, r *http.Request) {
		var e struct{ Path string }
		json.NewDecoder(r.Body).Decode(&e)
		record(r, "edit "+filepath.Base(e.Path))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /turns/check", func(w http.ResponseWriter, r *http.Request) {
		got = append(got, "turn-check "+r.URL.Query().Get("participant"))
		if strings.Contains(r.URL.Query().Get("command"), "playmode") {
			reply(w, `{"allowed":false,"reason":"it is not your turn"}`)
			return
		}
		reply(w, `{"allowed":true,"reason":"read-only"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, srv.URL, &got
}

const (
	awaitingApproval = `[{"id":"T1","state":"awaiting-approval","owner":"claude:1"}]`
	blocked          = `[{"id":"T1","state":"blocked","owner":"claude:1"}]`
)

func TestHook(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "cfas.yaml"), []byte("project: game\nowner: eve\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "Assets")
	os.Mkdir(sub, 0o755)
	type input struct {
		SessionID string         `json:"session_id"`
		Cwd       string         `json:"cwd"`
		Prompt    string         `json:"prompt,omitempty"`
		ToolName  string         `json:"tool_name,omitempty"`
		ToolInput map[string]any `json:"tool_input,omitempty"`
	}
	prompt := func(text string) input { return input{SessionID: "s1", Cwd: sub, Prompt: text} }
	bash := func(command string) input {
		return input{SessionID: "s1", Cwd: repo, ToolName: "Bash", ToolInput: map[string]any{"command": command}}
	}
	for _, tt := range []struct {
		name, event, tasks string
		in                 input
		stdout             string // a substring; "" means no output
		requests           []string
	}{
		{name: "/approve commits the session's task as the owner", event: "prompt", tasks: awaitingApproval, in: prompt("/approve"),
			stdout: `"decision":"block","reason":"Approved T1 as human:eve: committed abc1234."`, requests: []string{"approve T1 as human:eve"}},
		{name: "$approve in Codex", event: "prompt", tasks: awaitingApproval, in: prompt("  $approve "),
			stdout: "Approved T1", requests: []string{"approve T1 as human:eve"}},
		{name: "/reject sends the feedback", event: "prompt", tasks: awaitingApproval, in: prompt("/reject the jump is too low"),
			stdout: "Rejected T1", requests: []string{`reject T1 {"feedback":"the jump is too low"} as human:eve`}},
		{name: "/reject with the feedback on the next line", event: "prompt", tasks: awaitingApproval, in: prompt("/reject\nfix the jump"),
			stdout: "Rejected T1", requests: []string{`reject T1 {"feedback":"fix the jump"} as human:eve`}},
		{name: "/reject needs feedback", event: "prompt", tasks: awaitingApproval, in: prompt("/reject"), stdout: "Say what to fix: /reject <feedback>"},
		{name: "nothing to approve", event: "prompt", tasks: `[]`, in: prompt("/approve"), stdout: "no task awaiting approval"},
		{name: "two tasks to approve", event: "prompt", tasks: `[{"id":"T1","state":"awaiting-approval","owner":"claude:1"},{"id":"T2","state":"awaiting-approval","owner":"claude:1"}]`,
			in: prompt("/approve"), stdout: "several tasks awaiting approval (T1, T2)"},
		{name: "an unregistered session cannot approve", event: "prompt", tasks: awaitingApproval,
			in: input{SessionID: "other", Cwd: repo, Prompt: "/approve"}, stdout: "not registered"},
		{name: "a longer word is not the command", event: "prompt", tasks: awaitingApproval, in: prompt("/approvals")},
		{name: "a reply unblocks a blocked task", event: "prompt", tasks: blocked, in: prompt("use the old sprite"),
			requests: []string{`unblock T1 {"answer":"use the old sprite"} as human:eve`}},
		{name: "a Codex wake-up is not a reply", event: "prompt", tasks: blocked, in: prompt(`[cfas wake] {"reason":"answered"}`)},
		{name: "a Claude task notification is not a reply", event: "prompt", tasks: blocked, in: prompt("<task-notification> wait exited")},
		{name: "a reply with nothing blocked", event: "prompt", tasks: awaitingApproval, in: prompt("looks good")},

		{name: "git commit is denied", event: "pre-tool", in: bash("git -C . commit -m x"), stdout: `"permissionDecision":"deny"`},
		{name: "git status is allowed", event: "pre-tool", in: bash("git status && git diff")},
		{name: "acting as a human is denied", event: "pre-tool", in: bash("workreg unblock T1 --as human:eve"), stdout: "never act as a human"},
		{name: "workreg approve is denied", event: "pre-tool", in: bash("workreg --url http://x approve T1"), stdout: "only the user approves"},
		{name: "the word in an argument is allowed", event: "pre-tool", in: bash(`workreg describe T1 --summary "add reject sound" && git log --grep reset`)},
		{name: "cfas answer is denied", event: "pre-tool", in: bash(`cfas answer T1 "yes"`), stdout: "only the user"},
		{name: "the engine controls are denied", event: "pre-tool", in: bash(`cfas round abort --now`), stdout: "only the user"},
		{name: "the priority is denied", event: "pre-tool", in: bash(`cfas.exe priority user`), stdout: "only the user"},
		{name: "ending a turn is denied", event: "pre-tool", in: bash(`cfas turn end`), stdout: "only the user"},
		{name: "cfas review is allowed", event: "pre-tool", in: bash(`cfas review T1`)},
		{name: "setting CFAS_ID to a human is denied", event: "pre-tool", in: bash(`$env:CFAS_ID = "human:eve"; workreg unblock T1`), stdout: "never act as a human"},
		{name: "codex queue is denied", event: "pre-tool", in: bash(`codex queue --thread x --message "$approve"`), stdout: "not for agents"},
		{name: "a unity command asks validator", event: "pre-tool", in: bash("unity command editor status"), requests: []string{"turn-check claude:1"}},
		{name: "a refused unity command is denied", event: "pre-tool", in: bash("unity command editor.playmode start"),
			stdout: "CFAS: it is not your turn.", requests: []string{"turn-check claude:1"}},
		{name: "an unregistered session is not checked", event: "pre-tool",
			in: input{SessionID: "other", Cwd: repo, ToolName: "Bash", ToolInput: map[string]any{"command": "git commit"}}},
		{name: "a held write is denied", event: "pre-tool",
			in:     input{SessionID: "s1", Cwd: repo, ToolName: "Write", ToolInput: map[string]any{"file_path": filepath.Join(repo, "Held.cs")}},
			stdout: "is held (round 1 is compiling)", requests: []string{"hold-check Held.cs"}},
		{name: "a Codex patch checks each file", event: "pre-tool",
			in: input{SessionID: "s1", Cwd: repo, ToolName: "apply_patch", ToolInput: map[string]any{
				"command": "*** Begin Patch\n*** Update File: Assets/A.cs\n@@\n*** Add File: Assets/B.cs\n+x\n*** End Patch"}},
			requests: []string{"hold-check A.cs", "hold-check B.cs"}},
		{name: "a write is recorded", event: "post-tool",
			in:       input{SessionID: "s1", Cwd: repo, ToolName: "Edit", ToolInput: map[string]any{"file_path": filepath.Join(repo, "A.cs")}},
			requests: []string{"edit A.cs as claude:1"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			wr, va, requests := fakeServices(t, tt.tasks)
			env := map[string]string{"WORKREG_URL": wr, "VALIDATOR_URL": va}
			payload, _ := json.Marshal(tt.in)
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"hook", "claude", tt.event}, bytes.NewReader(payload), &stdout, &stderr, func(k string) string { return env[k] })
			if code != 0 || tt.stdout == "" && stdout.Len() > 0 || !strings.Contains(stdout.String(), tt.stdout) {
				t.Errorf("exit %d, stdout %q (stderr %q); want %q", code, stdout.String(), stderr.String(), tt.stdout)
			}
			var changed []string
			for _, r := range *requests {
				if !strings.HasPrefix(r, "hold-check") || len(tt.requests) > 0 {
					changed = append(changed, r)
				}
			}
			if strings.Join(changed, ";") != strings.Join(tt.requests, ";") {
				t.Errorf("requests %q, want %q", changed, tt.requests)
			}
		})
	}
}

func TestHookWithoutWorkreg(t *testing.T) {
	t.Parallel()
	env := map[string]string{"WORKREG_URL": "http://127.0.0.1:1"}
	for event, want := range map[string]string{"prompt": "workreg is not running", "pre-tool": ""} {
		payload := `{"session_id":"s1","cwd":".","prompt":"/approve","tool_name":"Bash","tool_input":{"command":"git commit"}}`
		var stdout bytes.Buffer
		run(context.Background(), []string{"hook", "claude", event}, strings.NewReader(payload), &stdout, io.Discard, func(k string) string { return env[k] })
		if want == "" && stdout.Len() > 0 || !strings.Contains(stdout.String(), want) {
			t.Errorf("%s without workreg: %q, want %q", event, stdout.String(), want)
		}
	}
}
