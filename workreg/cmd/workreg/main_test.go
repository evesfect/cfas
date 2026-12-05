package main

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/config"
	"github.com/evesfect/cfas/workreg/internal/git"
	"github.com/evesfect/cfas/workreg/internal/server"
	"github.com/evesfect/cfas/workreg/internal/store"
)

func TestExitCode(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]int{200: 0, 201: 0, 204: 0, 400: 1, 403: 2, 404: 1, 409: 2, 500: 1, 501: 1} {
		if got := exitCode(status); got != want {
			t.Errorf("exitCode(%d) = %d, want %d", status, got, want)
		}
	}
}

func TestClaimThenShow(t *testing.T) {
	t.Parallel()
	s, err := store.Open(filepath.Join(t.TempDir(), "workreg.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Project: "game", Workreg: config.Workreg{Systems: map[string][]string{"ui": {"Assets/UI/**"}}}}
	if _, _, err := s.Register(context.Background(), "game", api.Claude, "s1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(s, cfg, git.New(t.TempDir()), time.Now).Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	env := func(string) string { return "" }

	cli := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"--url", srv.URL, "--as", "claude:1", "--json"}, args...), &stdout, &stderr, env)
		return code, stdout.String(), stderr.String()
	}
	if code, out, errOut := cli("claim", "--issue", "12", "--systems", "ui"); code != 0 || !strings.Contains(out, `"id":"T1"`) {
		t.Fatalf("claim: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut := cli("show", "T1")
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"state":"implementing"`) || !strings.Contains(out, `"glob":"Assets/UI/**"`) {
		t.Fatalf("show: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestActivityCommand(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		label, as, activity string
		want                int
	}{
		{"session", "", "working", 0},
		{"name", "Joshy", "needs-input", 0},
		{"invalid", "claude:1", "typo", 1},
		{"unbound", "claude:9", "working", 2},
	} {
		t.Run(tt.label, func(t *testing.T) {
			t.Parallel()
			s, err := store.Open(filepath.Join(t.TempDir(), "workreg.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			if _, _, err := s.Register(ctx, "game", api.Claude, "s1", "Joshy", time.Now()); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(server.New(s, config.Config{Project: "game"}, git.New(t.TempDir()), time.Now).Handler())
			defer srv.Close()
			var stdout, stderr bytes.Buffer
			env := map[string]string{"CLAUDE_CODE_SESSION_ID": "s1"}
			code := run([]string{"--url", srv.URL, "--as", tt.as, "activity", tt.activity}, &stdout, &stderr, func(k string) string { return env[k] })
			if code != tt.want || stdout.Len() != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
			}
			p, err := s.Resolve(ctx, "claude/s1")
			if err != nil {
				t.Fatal(err)
			}
			if code == 0 && (p.Activity == nil || string(*p.Activity) != tt.activity) {
				t.Fatalf("activity not persisted: %+v", p)
			}
		})
	}
}

func TestIdentify(t *testing.T) {
	t.Parallel()
	s, err := store.Open(filepath.Join(t.TempDir(), "workreg.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, r := range []struct {
		kind    api.ParticipantKind
		session string
	}{{api.Claude, "c1"}, {api.Codex, "x1"}, {api.Claude, "c2"}} {
		if _, _, err := s.Register(ctx, "game", r.kind, r.session, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(server.New(s, config.Config{Project: "game"}, git.New(t.TempDir()), time.Now).Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	client, err := api.NewClientWithResponses(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name, as, session string
		env               map[string]string
		want              api.Participant
		err               error
	}{
		{name: "--as or CFAS_ID wins", as: "human:eve", session: "claude/c1", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "c1"}, want: "human:eve"},
		{name: "--session beats the environment", session: "codex/x1", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "c1"}, want: "codex:2"},
		{name: "a Claude Code session", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "c2", "CODEX_THREAD_ID": "x1"}, want: "claude:3"},
		{name: "a Codex thread", env: map[string]string{"CODEX_THREAD_ID": "x1"}, want: "codex:2"},
		{name: "an unregistered session", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "none"}, err: errNotRegistered},
		{name: "no identity at all", err: errNotRegistered},
	} {
		got, err := identify(ctx, client, tt.as, tt.session, func(k string) string { return tt.env[k] })
		if got != tt.want || !errors.Is(err, tt.err) {
			t.Errorf("%s: got %q, %v; want %q, %v", tt.name, got, err, tt.want, tt.err)
		}
	}
}
