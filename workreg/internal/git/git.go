// Package git runs the git command in the shared working tree. Commands that
// change the repository run one at a time (PLAN.md §5.8).
package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Change is one changed path in the working tree, relative to the repository root.
type Change struct {
	Path      string
	Untracked bool
	Deleted   bool
}

// Repo is a git working tree.
type Repo struct {
	Dir string
	mu  sync.Mutex
}

// New returns the repository at dir.
func New(dir string) *Repo { return &Repo{Dir: dir} }

func (r *Repo) git(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Dir}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

// Status lists changed, deleted and untracked files (git status), sorted by path.
// A rename is reported as the deleted old path and the changed new path.
func (r *Repo) Status(ctx context.Context) ([]Change, error) {
	out, err := r.git(ctx, "", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var changes []Change
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		xy, path := f[:2], f[3:]
		switch {
		case xy == "??":
			changes = append(changes, Change{Path: path, Untracked: true})
		case xy[0] == 'R' || xy[0] == 'C':
			i++ // the next field is the original path
			if xy[0] == 'R' && i < len(fields) {
				changes = append(changes, Change{Path: fields[i], Deleted: true})
			}
			changes = append(changes, Change{Path: path})
		default:
			changes = append(changes, Change{Path: path, Deleted: strings.Contains(xy, "D")})
		}
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return changes, nil
}

// Commit commits exactly paths (new, changed or deleted) with message, unaltered, and returns
// the commit hash. Other staged changes stay staged and out of the commit.
func (r *Repo) Commit(ctx context.Context, paths []string, message string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pathspec := append([]string{"--"}, paths...)
	if _, err := r.git(ctx, "", append([]string{"add", "-A"}, pathspec...)...); err != nil {
		return "", err
	}
	if _, err := r.git(ctx, message, append([]string{"commit", "-q", "--only", "--cleanup=verbatim", "-F", "-"}, pathspec...)...); err != nil {
		return "", err
	}
	hash, err := r.git(ctx, "", "rev-parse", "HEAD")
	return strings.TrimSpace(hash), err
}

// Revert restores tracked changes to HEAD and deletes untracked files.
func (r *Repo) Revert(ctx context.Context, changes []Change) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	tracked := []string{}
	for _, c := range changes {
		if c.Untracked {
			if err := os.Remove(filepath.Join(r.Dir, filepath.FromSlash(c.Path))); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		tracked = append(tracked, c.Path)
	}
	if len(tracked) == 0 {
		return nil
	}
	_, err := r.git(ctx, "", append([]string{"restore", "--source=HEAD", "--staged", "--worktree", "--"}, tracked...)...)
	return err
}
