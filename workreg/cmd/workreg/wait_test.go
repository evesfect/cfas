package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/config"
	"github.com/evesfect/cfas/workreg/internal/git"
	"github.com/evesfect/cfas/workreg/internal/server"
	"github.com/evesfect/cfas/workreg/internal/store"
)

// TestMain also serves as the stand-in codex: the wait tests run this test binary in
// codex's place with FAKE_CODEX_LOG set, and it records its arguments, one per line.
func TestMain(m *testing.M) {
	if log := os.Getenv("FAKE_CODEX_LOG"); log != "" {
		if err := os.WriteFile(log, []byte(strings.Join(os.Args[1:], "\n")), 0o644); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWaitRetriesThenWakesCodex(t *testing.T) {
	// Not parallel: it replaces the codex command and the retry delay.
	answers := []int{http.StatusInternalServerError, http.StatusNoContent, http.StatusOK}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tasks/T1/wait" {
			http.NotFound(w, r)
			return
		}
		status := answers[min(int(calls.Add(1))-1, len(answers)-1)]
		if status == http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"reason":"testing","next":"Your turn."}`)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	log := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("FAKE_CODEX_LOG", log)
	defer swap(&codexCommand, []string{os.Args[0]})()
	defer swap(&retryDelay, 0)()

	var stdout, stderr bytes.Buffer
	env := func(k string) string { return map[string]string{"CODEX_THREAD_ID": "thread-1"}[k] }
	if code := run([]string{"--url", srv.URL, "wait", "T1"}, &stdout, &stderr, env); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if calls.Load() != 3 {
		t.Errorf("wait made %d requests, want 3 (error, no change, result)", calls.Load())
	}
	want := `{"reason":"testing","next":"Your turn."}`
	if strings.TrimSpace(stdout.String()) != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("codex was not run: %v", err)
	}
	if got := strings.Split(string(args), "\n"); !slices.Equal(got, []string{"queue", "--thread", "thread-1", "--message", want}) {
		t.Errorf("codex args = %q", got)
	}
}

func TestWaitWithoutCodexThreadOnlyPrints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"reason":"done","next":"Stop."}`)
	}))
	defer srv.Close()
	log := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("FAKE_CODEX_LOG", log)
	defer swap(&codexCommand, []string{os.Args[0]})()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--url", srv.URL, "wait", "T1"}, &stdout, &stderr, func(string) string { return "" }); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("codex was run without CODEX_THREAD_ID")
	}
}

func TestHoldCheckExitCodes(t *testing.T) {
	t.Parallel()
	s, err := store.Open(filepath.Join(t.TempDir(), "workreg.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Register(context.Background(), "game", api.Claude, "s1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Project: "game", Workreg: config.Workreg{Systems: map[string][]string{"ui": {"Assets/UI/**"}}}}
	srv := httptest.NewServer(server.New(s, cfg, git.New(t.TempDir()), time.Now).Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	hold, _ := json.Marshal(api.HoldRequest{Paths: []string{"Assets/**"}, Reason: "round 1 is compiling", ExpiresAt: time.Now().Add(time.Hour)})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/holds", bytes.NewReader(hold))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cfas-Participant", "human:eve")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("place hold: %v %v", err, resp)
	}

	for _, tt := range []struct {
		name, session, path string
		want                int
	}{
		{"a held path is refused", "claude/s1", "Assets/UI/Menu.cs", 2},
		{"a path outside the hold is allowed", "claude/s1", "AgentScripts/1/Setup.cs", 0},
		{"an unregistered session is not checked", "claude/other", "Assets/UI/Menu.cs", 0},
		{"no session is not checked", "", "Assets/UI/Menu.cs", 0},
	} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"--url", srv.URL, "--session=" + tt.session, "hold-check", tt.path}, &stdout, &stderr, func(string) string { return "" })
		if code != tt.want {
			t.Errorf("%s: exit %d, want %d (stderr %q)", tt.name, code, tt.want, stderr.String())
		}
		if tt.want == 2 && !strings.Contains(stdout.String(), "round 1 is compiling") {
			t.Errorf("%s: stdout %q should give the hold's reason", tt.name, stdout.String())
		}
	}
}

func TestSplitNotes(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		`- Dash on Shift\n- 0.5s cooldown`: {"Dash on Shift", "0.5s cooldown"}, // literal \n, as in §5.1's example
		"- one\n\n- two\n":                 {"one", "two"},
		"single":                           {"single"},
	} {
		if got := splitNotes(in); !slices.Equal(got, want) {
			t.Errorf("splitNotes(%q) = %q, want %q", in, got, want)
		}
	}
}

// swap sets *p to v and returns a function that restores it.
func swap[T any](p *T, v T) func() {
	old := *p
	*p = v
	return func() { *p = old }
}
