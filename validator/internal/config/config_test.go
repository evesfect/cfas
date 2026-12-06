package config

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	const valid = `project: game
validator:
  engine: fake
  roots: [Assets]
  priority: agents
  noticeSeconds: 10
  round: { attentionAfterMinutes: 45 }
  turn: { maxMinutes: 20 }
  budget: { maxFailedRoundsPerTask: 3 }
  results: { maxDiagnosticLinesPerTask: 20 }
`
	for _, tc := range []struct {
		name, from, to, err string
	}{
		{"valid", "", "", ""},
		{"no project", "project: game", "", "project"},
		{"an unknown engine", "engine: fake", "engine: godot", "engine"},
		{"no roots", "roots: [Assets]", "roots: []", "roots"},
		{"an unknown priority", "priority: agents", "priority: me", "priority"},
		{"a negative notice", "noticeSeconds: 10", "noticeSeconds: -1", "noticeSeconds"},
		{"no notice is allowed", "noticeSeconds: 10", "noticeSeconds: 0", ""},
		{"no attention time", "attentionAfterMinutes: 45", "attentionAfterMinutes: 0", "attentionAfterMinutes"},
		{"no turn length", "maxMinutes: 20", "maxMinutes: 0", "maxMinutes"},
		{"no retry budget", "maxFailedRoundsPerTask: 3", "maxFailedRoundsPerTask: 0", "maxFailedRoundsPerTask"},
		{"no diagnostics cap", "maxDiagnosticLinesPerTask: 20", "maxDiagnosticLinesPerTask: 0", "maxDiagnosticLinesPerTask"},
		{"unity needs its section", "engine: fake", "engine: unity", "projectPath"},
		{"unity", "engine: fake", "engine: unity\n  unity: { projectPath: Game, compileTimeoutMinutes: 10 }", ""},
		{"an absolute project path", "engine: fake", "engine: unity\n  unity: { projectPath: /game, compileTimeoutMinutes: 10 }", "projectPath"},
		{"an unknown testing mode", "priority: agents", "priority: agents\n  testing: sometimes", "testing"},
		{"custom testing without a rule", "priority: agents", "priority: agents\n  testing: custom", "testing"},
		{"custom testing", "priority: agents", "priority: agents\n  testing: { mode: custom, rule: test UI changes }", ""},
		{"no compile timeout", "engine: fake", "engine: unity\n  unity: { projectPath: ., compileTimeoutMinutes: 0 }", "compileTimeoutMinutes"},
	} {
		_, err := Parse([]byte(strings.Replace(valid, tc.from, tc.to, 1)))
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// A cfas.yaml written by cfas init before the retry budget or notifyCommand
// existed still loads, with the documented defaults.
func TestParseDefaults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, extra string
		budget      int
		notify      string
		testing     Policy
	}{
		{"older cfas.yaml", "", 3, "", Policy{Mode: "strict"}},
		{"set", "  budget: { maxFailedRoundsPerTask: 5 }\n  notifyCommand: notify-send cfas\n  testing: balanced\n", 5, "notify-send cfas", Policy{Mode: "balanced"}},
	} {
		c, err := Parse([]byte(`project: game
validator:
  engine: fake
  roots: [Assets]
  priority: agents
  noticeSeconds: 10
  round: { attentionAfterMinutes: 45 }
  turn: { maxMinutes: 20 }
  results: { maxDiagnosticLinesPerTask: 20 }
` + tc.extra))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if v := c.Validator; v.Budget.MaxFailedRoundsPerTask != tc.budget || v.NotifyCommand != tc.notify || v.Testing != tc.testing {
			t.Errorf("%s: budget %d, notifyCommand %q, testing %+v", tc.name, v.Budget.MaxFailedRoundsPerTask, v.NotifyCommand, v.Testing)
		}
	}
}
