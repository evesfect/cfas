package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRestart(t *testing.T) {
	t.Parallel()
	game, other, invalid := t.TempDir(), t.TempDir(), t.TempDir()
	for dir, config := range map[string]string{game: "project: game\n", other: "project: other\n", invalid: "project: .invalid\n"} {
		if err := os.WriteFile(filepath.Join(dir, "cfas.yaml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	child := filepath.Join(game, "Assets")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, running             string
		args                      []string
		stopCode, startCode, code int
		want                      []string
	}{
		{name: "restarts the running project", running: game, want: []string{"stop", game}},
		{name: "explicit folder resolves to same project", running: game, args: []string{"--repo", child}, want: []string{"stop", game}},
		{name: "does not stop a different project", running: game, args: []string{"--repo", other}, code: 1},
		{name: "checks project before stopping", running: invalid, code: 1},
		{name: "does not start after stop fails", running: game, stopCode: 1, code: 1, want: []string{"stop"}},
		{name: "starts when stopped", args: []string{"--repo", child}, want: []string{game}},
		{name: "propagates startup failure", running: game, startCode: 1, code: 1, want: []string{"stop", game}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			var stderr bytes.Buffer
			got := restart(tc.args, &stderr, func() (state, error) {
				if tc.running == "" {
					return state{}, errors.New("not running")
				}
				return state{Repo: tc.running}, nil
			}, func() int { calls = append(calls, "stop"); return tc.stopCode }, func(repo string) int { calls = append(calls, repo); return tc.startCode })
			if got != tc.code || !slices.Equal(calls, tc.want) {
				t.Fatalf("exit %d, calls %v, stderr %q; want exit %d, calls %v", got, calls, stderr.String(), tc.code, tc.want)
			}
		})
	}
}
