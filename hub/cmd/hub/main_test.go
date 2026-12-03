package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectNamesTheDataFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		yaml, want string
		ok         bool
	}{
		{"project: game\nhub: {}\n", "game", true},
		{"project: my-game.2\n", "my-game.2", true},
		{"hub: {}\n", "", false},
		{"project: a/b\n", "", false},
		{"project: ..\n", "", false},
	} {
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, "cfas.yaml"), []byte(tc.yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := project(repo)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("%q: got %q, %v", tc.yaml, got, err)
		}
	}
}
