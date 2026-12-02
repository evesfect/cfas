package main

import (
	"bytes"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/unity-orchestration/workreg/internal/config"
	"github.com/evesfect/unity-orchestration/workreg/internal/git"
	"github.com/evesfect/unity-orchestration/workreg/internal/server"
	"github.com/evesfect/unity-orchestration/workreg/internal/store"
)

func TestExitCode(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]int{200: 0, 201: 0, 204: 0, 400: 1, 404: 1, 409: 2, 500: 1, 501: 1} {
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
