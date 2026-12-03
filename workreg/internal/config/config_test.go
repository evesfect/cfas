package config

import (
	"slices"
	"testing"
)

// planExample is the cfas.yaml example from PLAN.md §3.6.
const planExample = `
project: mygame
workreg:
  systems:
    player-movement: ["Assets/Game/Player/Movement/**"]
    combat:          ["Assets/Game/Combat/**"]
    ui:              ["Assets/Game/UI/**"]
  exclusive:
    - "**/*.unity"
    - "**/*.prefab"
    - "**/*.asset"
    - "ProjectSettings/**"
    - "Packages/manifest.json"
  commit:
    types: [feat, fix, refactor, perf, test, art, chore, docs]
  staleAfterHours: 6
  notifyCommand: ""
validator:
  engine: unity
  roots: [Assets, Packages, ProjectSettings]
  priority: agents
  noticeSeconds: 10
  round:   { attentionAfterMinutes: 45 }
  turn:    { maxMinutes: 20 }
  budget:  { maxFailedRoundsPerTask: 3 }
  results: { maxDiagnosticLinesPerTask: 20 }
  notifyCommand: ""
  unity:
    projectPath: .
`

func TestParsePlanExample(t *testing.T) {
	t.Parallel()
	c, err := Parse([]byte(planExample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Project != "mygame" {
		t.Errorf("project = %q", c.Project)
	}
	if got := c.Workreg.Systems["combat"]; !slices.Equal(got, []string{"Assets/Game/Combat/**"}) {
		t.Errorf("systems[combat] = %v", got)
	}
	if len(c.Workreg.Systems) != 3 || len(c.Workreg.Exclusive) != 5 || len(c.Workreg.Commit.Types) != 8 {
		t.Errorf("got %d systems, %d exclusive, %d commit types", len(c.Workreg.Systems), len(c.Workreg.Exclusive), len(c.Workreg.Commit.Types))
	}
	if c.Workreg.StaleAfterHours != 6 {
		t.Errorf("staleAfterHours = %d", c.Workreg.StaleAfterHours)
	}
}

func TestParseRejects(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"missing project":      "workreg:\n  systems:\n    ui: [\"Assets/UI/**\"]\n",
		"system without globs": "project: g\nworkreg:\n  systems:\n    ui: []\n",
		"project with a slash": "project: a/b\n",
		"project of dots":      "project: ..\n",
	} {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: got no error", name)
		}
	}
}
