package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func enrollmentCheckout(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return repo
}

func seedEnrollment(t *testing.T, getenv func(string) string, repo, kind, session string) {
	t.Helper()
	c := cli{getenv: getenv}
	root, err := checkoutRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	path := c.enrollmentPath(root, kind, session)
	if err := saveEnrollment(path, kind+":1"); err != nil {
		t.Fatal(err)
	}
}

func quotedPath(path string) string {
	data, _ := json.Marshal(path)
	return string(data)
}

func TestHookEnrollmentLifecycle(t *testing.T) {
	repo, other := enrollmentCheckout(t), enrollmentCheckout(t)
	sub := filepath.Join(repo, "Assets")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	var status, calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if code := status.Load(); code != http.StatusOK && (code != http.StatusNotFound || r.URL.Path != "/projects") {
			http.Error(w, "unavailable", int(code))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /projects":
			fmt.Fprint(w, `[{"name":"game","repo":`+quotedPath(repo)+`}]`)
		case "POST /participants", "GET /participants/resolve":
			fmt.Fprint(w, `{"id":"claude:1","kind":"claude","bound":true}`)
		case "DELETE /participants/claude:1/binding", "POST /participants/claude:1/activity":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	env := map[string]string{"WORKREG_URL": srv.URL, "LOCALAPPDATA": t.TempDir(), "CLAUDE_CODE_SESSION_ID": "s1"}
	call := func(input string, args ...string) (int, string, string) {
		var out, stderr bytes.Buffer
		code := run(context.Background(), args, strings.NewReader(input), &out, &stderr, func(k string) string { return env[k] })
		return code, out.String(), stderr.String()
	}
	check := func(t *testing.T, cwd, kind, session, event, data, want string) {
		t.Helper()
		cwdJSON, _ := json.Marshal(cwd)
		p := fmt.Sprintf(`{"session_id":%q,"cwd":%s,%s}`, session, cwdJSON, data)
		code, out, stderr := call(p, "hook", kind, event)
		if code != 0 || want == "" && (out != "" || stderr != "") || !strings.Contains(out, want) {
			t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, stderr, want)
		}
	}
	const (
		approve = `"prompt":"/approve"`
		reject  = `"prompt":"$reject fix it"`
		commit  = `"tool_name":"Bash","tool_input":{"command":"git commit"}`
		edit    = `"tool_name":"Edit","tool_input":{"file_path":"Assets/A.cs"}`
		deny    = `"permissionDecision":"deny"`
		block   = `"decision":"block"`
	)
	status.Store(http.StatusOK)
	for _, tt := range []struct{ event, data string }{{"prompt", approve}, {"prompt", reject}, {"pre-tool", commit}, {"post-tool", edit}, {"stop", `"tool_name":""`}} {
		t.Run("before enrollment "+tt.event+tt.data, func(t *testing.T) {
			before := calls.Load()
			check(t, repo, "claude", "s1", tt.event, tt.data, "")
			if calls.Load() != before {
				t.Error("an unenrolled hook contacted workreg")
			}
		})
	}
	status.Store(http.StatusServiceUnavailable)
	if code, _, _ := call("", "register"); code == 0 {
		t.Error("register succeeded with workreg down")
	}
	check(t, repo, "claude", "s1", "prompt", approve, "")

	status.Store(http.StatusOK)
	if code, out, stderr := call("", "register"); code != 0 || out != "claude:1\n" {
		t.Fatalf("register: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	check(t, sub, "claude", "s1", "pre-tool", commit, deny)
	check(t, repo, "claude", "s1", "pre-tool", `"tool_name":"PowerShell","tool_input":{"command":"git commit"}`, deny)
	check(t, repo, "claude", "s1", "session-end", `"tool_name":""`, "")
	outage := func(t *testing.T) {
		for _, tt := range []struct{ cwd, kind, session, event, data, want string }{
			{repo, "claude", "s1", "pre-tool", edit, deny},
			{repo, "claude", "s1", "pre-tool", commit, deny},
			{repo, "claude", "s1", "prompt", approve, block},
			{other, "claude", "s1", "prompt", approve, ""},
			{repo, "codex", "s1", "prompt", reject, ""},
			{repo, "claude", "s2", "pre-tool", commit, ""},
		} {
			check(t, tt.cwd, tt.kind, tt.session, tt.event, tt.data, tt.want)
		}
	}
	status.Store(http.StatusServiceUnavailable)
	t.Run("server error", outage)
	check(t, repo, "claude", "s1", "pre-tool", `"tool_name":"Bash","tool_input":{"command":"cfas unregister"}`, deny)
	status.Store(http.StatusNotFound)
	t.Run("binding missing", outage)
	for _, tt := range []struct{ command, want string }{
		{"cfas register", ""},
		{"cfas unregister", ""},
		{"cfas register --shell", deny},
		{"cfas unregister && git commit", deny},
		{"cfas register\ngit commit", deny},
		{"CFAS_ID=human:eve cfas unregister", deny},
	} {
		t.Run("recovery "+tt.command, func(t *testing.T) {
			cmd, _ := json.Marshal(tt.command)
			check(t, repo, "claude", "s1", "pre-tool", `"tool_name":"Bash","tool_input":{"command":`+string(cmd)+`}`, tt.want)
		})
	}
	for _, attempt := range []string{"first attempt", "retry"} {
		if code, _, stderr := call("", "unregister"); code != 0 {
			t.Errorf("unregister after 404 (%s): exit %d, stderr %q", attempt, code, stderr)
		}
	}
	check(t, repo, "claude", "s1", "pre-tool", commit, "")
	seedEnrollment(t, func(k string) string { return env[k] }, repo, "claude", "s1")
	env["WORKREG_URL"] = "http://%"
	t.Run("invalid endpoint", outage)
	env["WORKREG_URL"] = srv.URL

	status.Store(http.StatusOK)
	if code, _, stderr := call("", "unregister"); code != 0 {
		t.Fatalf("unregister: exit %d, stderr %q", code, stderr)
	}
	check(t, repo, "claude", "s1", "prompt", approve, "")
	check(t, repo, "claude", "s1", "pre-tool", commit, "")

	if code, _, stderr := call("", "register"); code != 0 {
		t.Fatalf("register again: exit %d, stderr %q", code, stderr)
	}
	srv.Close()
	t.Run("connection refused", outage)
}

func TestEnrollmentMutationKeepsSameKeyExclusiveThroughUnbind(t *testing.T) {
	repo := enrollmentCheckout(t)
	t.Chdir(repo)
	deleting, release := make(chan struct{}), make(chan struct{})
	var registrations atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /projects":
			fmt.Fprint(w, `[{"name":"game","repo":`+quotedPath(repo)+`}]`)
		case "GET /participants/resolve":
			fmt.Fprint(w, `{"id":"claude:1","kind":"claude","bound":true}`)
		case "DELETE /participants/claude:1/binding":
			close(deleting)
			<-release
			w.WriteHeader(http.StatusNoContent)
		case "POST /participants":
			registrations.Add(1)
			fmt.Fprint(w, `{"id":"claude:1","kind":"claude","bound":true}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	data := t.TempDir()
	env := func(session string) func(string) string {
		return func(k string) string {
			return map[string]string{"WORKREG_URL": srv.URL, "LOCALAPPDATA": data, "CLAUDE_CODE_SESSION_ID": session}[k]
		}
	}
	seedEnrollment(t, env("s1"), repo, "claude", "s1")
	call := func(session, cmd string) int {
		var out, stderr bytes.Buffer
		code := run(context.Background(), []string{cmd}, nil, &out, &stderr, env(session))
		t.Logf("%s %s: exit %d: %s%s", session, cmd, code, out.String(), stderr.String())
		return code
	}
	done := make(chan int, 1)
	go func() { done <- call("s1", "unregister") }()
	select {
	case <-deleting:
	case code := <-done:
		t.Fatalf("unregister exited before unbind: %d", code)
	}
	if got := call("s1", "register"); got == 0 || registrations.Load() != 0 {
		t.Errorf("overlapping registration reached workreg: exit %d, requests %d", got, registrations.Load())
	}
	if got := call("s2", "register"); got != 0 {
		t.Errorf("registration for another key failed: exit %d", got)
	}
	close(release)
	if got := <-done; got != 0 {
		t.Fatalf("unregister: exit %d", got)
	}
	if got := call("s1", "register"); got != 0 {
		t.Fatalf("registration retry: exit %d", got)
	}
	c := cli{getenv: env("s1")}
	root, err := checkoutRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	path := c.enrollmentPath(root, "claude", "s1")
	if id, err := os.ReadFile(path); err != nil || string(id) != "claude:1" {
		t.Errorf("fresh enrollment: marker %q, err %v", id, err)
	}
}

func TestEnrollmentRejectsUnverifiedWorkregCheckout(t *testing.T) {
	repo, other := enrollmentCheckout(t), enrollmentCheckout(t)
	for _, dir := range []string{repo, other} {
		if err := os.WriteFile(filepath.Join(dir, "cfas.yaml"), []byte("project: game\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(repo)
	for _, tt := range []struct{ name, served, want string }{
		{"same project name different checkout", other, "different checkout"},
		{"missing checkout", "", "does not report its checkout"},
		{"relative checkout", ".", "does not report its checkout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var unexpected atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "GET" && r.URL.Path == "/projects" {
					_ = json.NewEncoder(w).Encode([]map[string]string{{"name": "game", "repo": tt.served}})
					return
				}
				unexpected.Add(1)
				fmt.Fprint(w, `{"id":"claude:1","kind":"claude","bound":true}`)
			}))
			defer srv.Close()
			data := t.TempDir()
			getenv := func(k string) string {
				return map[string]string{"WORKREG_URL": srv.URL, "LOCALAPPDATA": data, "CLAUDE_CODE_SESSION_ID": "s1"}[k]
			}
			seedEnrollment(t, getenv, repo, "claude", "s1")
			var out, stderr bytes.Buffer
			for _, args := range [][]string{{"register"}, {"register", "--shell"}, {"unregister"}} {
				out.Reset()
				stderr.Reset()
				if code := run(context.Background(), args, nil, &out, &stderr, getenv); code == 0 || !strings.Contains(stderr.String(), tt.want) {
					t.Errorf("%v: exit %d, stdout %q, stderr %q; want %q", args, code, out.String(), stderr.String(), tt.want)
				}
			}
			for _, command := range []string{"git status", "cfas register", "cfas unregister"} {
				out.Reset()
				stderr.Reset()
				input, _ := json.Marshal(map[string]any{"cwd": repo, "session_id": "s1", "tool_name": "Bash", "tool_input": map[string]string{"command": command}})
				code := run(context.Background(), []string{"hook", "claude", "pre-tool"}, bytes.NewReader(input), &out, &stderr, getenv)
				if code != 0 || !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), tt.want) {
					t.Errorf("hook for %q: exit %d, stdout %q, stderr %q; want denial with %q", command, code, out.String(), stderr.String(), tt.want)
				}
			}
			if got := unexpected.Load(); got != 0 {
				t.Errorf("unverified service received %d non-identity requests", got)
			}
		})
	}
}
