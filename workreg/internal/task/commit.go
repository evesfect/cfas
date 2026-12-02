package task

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Commit holds what workreg puts into an approved task's commit message (PLAN.md §5.8).
type Commit struct {
	Type, System, Summary string
	Notes                 []string
	Issue                 int
	Task, Agent           string
	TestRef, ApprovedBy   string
}

// Message builds the commit message. The scope is omitted when the task has no system,
// and the Tested line when there is no test reference.
func Message(c Commit) string {
	var b strings.Builder
	subject := c.Type
	if c.System != "" {
		subject += "(" + c.System + ")"
	}
	fmt.Fprintf(&b, "%s: %s (#%d)\n\n", subject, c.Summary, c.Issue)
	for _, n := range c.Notes {
		fmt.Fprintf(&b, "- %s\n", strings.TrimPrefix(n, "- "))
	}
	fmt.Fprintf(&b, "\nIssue: #%d\nTask: %s\nAgent: %s\n", c.Issue, c.Task, c.Agent)
	if c.TestRef != "" {
		fmt.Fprintf(&b, "Tested: %s\n", c.TestRef)
	}
	fmt.Fprintf(&b, "Approved-by: %s\n", c.ApprovedBy)
	return b.String()
}

// ValidateCommitInfo checks describe's input: a configured type (any type when none are
// configured), a summary of 1–72 characters and 1–5 non-empty notes.
func ValidateCommitInfo(typ, summary string, notes, types []string) error {
	switch n := utf8.RuneCountInString(summary); {
	case len(types) > 0 && !slices.Contains(types, typ):
		return fmt.Errorf("type %q is not one of %v", typ, types)
	case n == 0 || n > 72:
		return fmt.Errorf("summary must be 1–72 characters, got %d", n)
	case len(notes) == 0 || len(notes) > 5:
		return fmt.Errorf("notes must be 1–5 lines, got %d", len(notes))
	case slices.Contains(notes, ""):
		return errors.New("notes must not be empty")
	}
	return nil
}
