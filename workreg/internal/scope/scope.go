// Package scope holds the scope, conflict and write-hold rules (PLAN.md §5.2).
// Paths are compared case-insensitively with forward slashes, because Unity
// projects live on case-insensitive file systems.
package scope

import (
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Mode is a scope entry's mode.
type Mode string

const (
	Write     Mode = "write"
	Exclusive Mode = "exclusive"
	Read      Mode = "read"
)

// Entry is one glob of a task's scope.
type Entry struct {
	Glob string
	Mode Mode
}

// Hold is a write-hold on path globs that exempts some tasks.
type Hold struct {
	ID     string
	Paths  []string
	Exempt []string
}

func norm(p string) string { return strings.ToLower(strings.ReplaceAll(p, `\`, "/")) }

// prefix is the literal part of a glob before its first wildcard.
func prefix(glob string) string {
	g := norm(glob)
	if i := strings.IndexAny(g, "*?[{"); i >= 0 {
		return g[:i]
	}
	return g
}

// Overlap reports whether two globs may match a common path: the literal prefix
// of one is a prefix of the other's. This is conservative; false positives are accepted.
func Overlap(a, b string) bool {
	pa, pb := prefix(a), prefix(b)
	return strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)
}

// Conflict reports whether two entries conflict: read never conflicts, and any
// two overlapping write or exclusive entries do.
func Conflict(a, b Entry) bool {
	return a.Mode != Read && b.Mode != Read && Overlap(a.Glob, b.Glob)
}

// ModeFor returns exclusive for a written glob that matches an exclusive pattern.
func ModeFor(glob string, requested Mode, exclusive []string) Mode {
	if requested == Read {
		return requested
	}
	for _, p := range exclusive {
		if ok, _ := doublestar.Match(norm(p), norm(glob)); ok {
			return Exclusive
		}
	}
	return requested
}

// Contains reports whether glob matches path. A .meta file follows its asset.
func Contains(glob, path string) bool {
	g, p := norm(glob), norm(path)
	if ok, _ := doublestar.Match(g, p); ok {
		return true
	}
	if asset, ok := strings.CutSuffix(p, ".meta"); ok {
		ok, _ = doublestar.Match(g, asset)
		return ok
	}
	return false
}

// Blocking returns the first hold that refuses a write to path by a file whose
// owner task is owner ("" when no task owns the path).
func Blocking(path, owner string, holds []Hold) (Hold, bool) {
	for _, h := range holds {
		covered := slices.ContainsFunc(h.Paths, func(g string) bool { return Contains(g, path) })
		if covered && (owner == "" || !slices.Contains(h.Exempt, owner)) {
			return h, true
		}
	}
	return Hold{}, false
}
