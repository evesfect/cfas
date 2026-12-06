package config

import (
	"slices"
	"testing"
)

// planExample is the cfas.yaml example from PLAN.md §3.5.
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
  issues: optional
  approval: { mode: custom, rule: "ask when a scene changes" }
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
	if len(c.Workreg.Systems) != 3 || len(c.Workreg.Exclusive) != 5 {
		t.Errorf("got %d systems, %d exclusive", len(c.Workreg.Systems), len(c.Workreg.Exclusive))
	}
	if c.Workreg.Issues != "optional" || c.Workreg.Approval != (Policy{"custom", "ask when a scene changes"}) {
		t.Errorf("issues = %q, approval = %+v", c.Workreg.Issues, c.Workreg.Approval)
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
		"unknown issues":       "project: g\nworkreg:\n  issues: sometimes\n",
		"unknown approval":     "project: g\nworkreg:\n  approval: never\n",
		"custom without rule":  "project: g\nworkreg:\n  approval: custom\n",
	} {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: got no error", name)
		}
	}
}

func TestParseModes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, doc string
		issues    string
		approval  Policy
	}{
		{"defaults keep today's behaviour", "project: g\n", "required", Policy{Mode: "manual"}},
		{"an old commit section still loads", "project: g\nworkreg:\n  commit: { types: [feat] }\n", "required", Policy{Mode: "manual"}},
		{"a bare mode", "project: g\nworkreg:\n  approval: auto\n", "required", Policy{Mode: "auto"}},
		{"a mapping", "project: g\nworkreg:\n  approval: { mode: balanced }\n", "required", Policy{Mode: "balanced"}},
	} {
		c, err := Parse([]byte(tc.doc))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if c.Workreg.Issues != tc.issues || c.Workreg.Approval != tc.approval {
			t.Errorf("%s: issues %q, approval %+v", tc.name, c.Workreg.Issues, c.Workreg.Approval)
		}
	}
}
