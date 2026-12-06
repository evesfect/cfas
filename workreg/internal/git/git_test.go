package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// newRepo creates a repository with tracked files a.txt and b.txt and one commit.
func newRepo(t *testing.T) *Repo {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "user.name", "test"}, {"config", "user.email", "test@example.com"},
		{"config", "core.autocrlf", "false"},
	} {
		run(t, dir, args...)
	}
	write(t, dir, "a.txt", "a")
	write(t, dir, "b.txt", "b")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "init")
	return New(dir)
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStatus(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	write(t, r.Dir, "a.txt", "changed")
	os.Remove(filepath.Join(r.Dir, "b.txt"))
	write(t, r.Dir, "dir/new.txt", "new")

	changes, err := r.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{{Path: "a.txt"}, {Path: "b.txt", Deleted: true}, {Path: "dir/new.txt", Untracked: true}}
	if !slices.Equal(changes, want) {
		t.Errorf("got %+v, want %+v", changes, want)
	}
}

func TestCommitOnlyGivenPathsInDirtyTree(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	write(t, r.Dir, "a.txt", "task change")
	write(t, r.Dir, "task/new.txt", "task file")
	os.Remove(filepath.Join(r.Dir, "b.txt"))
	write(t, r.Dir, "other.txt", "someone else's work")
	run(t, r.Dir, "add", "other.txt") // a human's staged change must stay out of the commit

	const message = "Fix #12 jump\n\n# not a comment\n\n\nbody  \n"
	hash, err := r.Commit(context.Background(), []string{"a.txt", "task/new.txt", "b.txt"}, message)
	if err != nil {
		t.Fatal(err)
	}
	files := strings.Fields(run(t, r.Dir, "show", "--name-only", "--format=", hash))
	if !slices.Equal(files, []string{"a.txt", "b.txt", "task/new.txt"}) {
		t.Errorf("committed files = %v", files)
	}
	if msg := run(t, r.Dir, "cat-file", "commit", hash); !strings.HasSuffix(msg, "\n\n"+message) {
		t.Errorf("message = %q", msg)
	}
	if status := run(t, r.Dir, "status", "--porcelain"); strings.TrimSpace(status) != "A  other.txt" {
		t.Errorf("status after commit = %q, want only other.txt still staged", status)
	}
}

func TestRevert(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	write(t, r.Dir, "a.txt", "task change")
	os.Remove(filepath.Join(r.Dir, "b.txt"))
	write(t, r.Dir, "task/new.txt", "task file")
	write(t, r.Dir, "task/staged.txt", "new and staged")
	run(t, r.Dir, "add", "task/staged.txt")
	write(t, r.Dir, "keep.txt", "not the task's")

	changes, err := r.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	task := slices.DeleteFunc(changes, func(c Change) bool { return c.Path == "keep.txt" })
	if err := r.Revert(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if status := run(t, r.Dir, "status", "--porcelain", "--untracked-files=all"); strings.TrimSpace(status) != "?? keep.txt" {
		t.Errorf("status after revert = %q, want only keep.txt", status)
	}
}
