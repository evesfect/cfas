package task

import (
	"strings"
	"testing"
)

func TestMessage(t *testing.T) {
	t.Parallel()
	c := Commit{
		Type: "feat", System: "player-movement", Summary: "Add dash ability", Issue: 12,
		Notes: []string{"Dash on Shift", "- 0.5s cooldown"},
		Task:  "T3", Agent: "claude:1", TestRef: "round 12, turn 2", ApprovedBy: "human:eve",
	}
	want := `feat(player-movement): Add dash ability (#12)

- Dash on Shift
- 0.5s cooldown

Issue: #12
Task: T3
Agent: claude:1
Tested: round 12, turn 2
Approved-by: human:eve
`
	if got := Message(c); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	c.System, c.TestRef = "", ""
	got := Message(c)
	if !strings.HasPrefix(got, "feat: Add dash ability (#12)\n") || strings.Contains(got, "Tested:") {
		t.Errorf("without system and test reference:\n%s", got)
	}
}

func TestValidateCommitInfo(t *testing.T) {
	t.Parallel()
	types := []string{"feat", "fix"}
	ok := []string{"note"}
	for _, tc := range []struct {
		name         string
		typ, summary string
		notes        []string
		wantErr      bool
	}{
		{"valid", "feat", "Add dash", ok, false},
		{"unknown type", "docs", "Add dash", ok, true},
		{"empty summary", "feat", "", ok, true},
		{"summary of 72 characters", "feat", strings.Repeat("a", 72), ok, false},
		{"summary of 73 characters", "feat", strings.Repeat("a", 73), ok, true},
		{"no notes", "feat", "Add dash", nil, true},
		{"six notes", "feat", "Add dash", []string{"a", "b", "c", "d", "e", "f"}, true},
		{"empty note", "feat", "Add dash", []string{""}, true},
	} {
		if err := ValidateCommitInfo(tc.typ, tc.summary, tc.notes, types); (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, want error %v", tc.name, err, tc.wantErr)
		}
	}
}
