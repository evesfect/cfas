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
		{"no diagnostics cap", "maxDiagnosticLinesPerTask: 20", "maxDiagnosticLinesPerTask: 0", "maxDiagnosticLinesPerTask"},
		{"unity needs its section", "engine: fake", "engine: unity", "projectPath"},
		{"unity", "engine: fake", "engine: unity\n  unity: { projectPath: Game, compileTimeoutMinutes: 10 }", ""},
		{"an absolute project path", "engine: fake", "engine: unity\n  unity: { projectPath: /game, compileTimeoutMinutes: 10 }", "projectPath"},
		{"no compile timeout", "engine: fake", "engine: unity\n  unity: { projectPath: ., compileTimeoutMinutes: 0 }", "compileTimeoutMinutes"},
	} {
		_, err := Parse([]byte(strings.Replace(valid, tc.from, tc.to, 1)))
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
