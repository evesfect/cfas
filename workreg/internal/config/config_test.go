package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
		{"defaults are optional issues and balanced approval", "project: g\n", "optional", Policy{Mode: "balanced"}},
		{"an old commit section still loads", "project: g\nworkreg:\n  commit: { types: [feat] }\n", "optional", Policy{Mode: "balanced"}},
		{"a bare mode", "project: g\nworkreg:\n  approval: auto\n", "optional", Policy{Mode: "auto"}},
		{"a mapping", "project: g\nworkreg:\n  approval: { mode: manual }\n", "optional", Policy{Mode: "manual"}},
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

// §6.6: a mode switched at runtime is written to cfas.yaml, changing only its value.
func TestSetMode(t *testing.T) {
	t.Parallel()
	const file = "project: g # the game\r\nworkreg:\r\n  issues: optional\r\n  approval: balanced   # balanced | manual\r\n  staleAfterHours: 6\r\n"
	for _, tc := range []struct{ name, from, mode, want, err string }{
		{"a bare mode keeps its comment", file, "manual", "  approval: manual   # balanced | manual\r\n  staleAfterHours: 6\r\n", ""},
		{"a quoted mode", "project: g\nworkreg:\n  approval: \"auto\" # x\n", "manual", "  approval: manual # x\n", ""},
		{"a mapping keeps its rule", "project: g\nworkreg:\n  approval: { mode: custom, rule: \"a rule\" }\n", "auto", "  approval: { mode: auto, rule: \"a rule\" }\n", ""},
		{"a missing mode joins its section", "project: g\nworkreg:\n  issues: optional\n", "auto", "workreg:\n  approval: auto\n  issues: optional\n", ""},
		{"a missing section is added", "project: g\n", "auto", "project: g\nworkreg:\n  approval: auto\n", ""},
		{"a result that does not parse is not written", "project: g\nworkreg:\n  approval: auto\n", "custom", "project: g\nworkreg:\n  approval: auto\n", "rule"},
	} {
		path := repoFile(t, tc.from)
		err := SetMode(path, "workreg", "approval", tc.mode)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.err)
		}
		if got, _ := os.ReadFile(path); !strings.Contains(string(got), tc.want) {
			t.Errorf("%s: wrote %q, want it to contain %q", tc.name, got, tc.want)
		}
	}
}

// repoFile is path of a new cfas.yaml holding content, in a new git repository.
func repoFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	path := filepath.Join(dir, "cfas.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// §6.6: workreg and validator may write at once; neither change is lost.
func TestSetModeConcurrently(t *testing.T) {
	t.Parallel()
	path := repoFile(t, "project: g\nworkreg:\n  issues: optional\n  approval: balanced\n")
	var wg sync.WaitGroup
	for _, w := range []struct{ key, last string }{{"issues", "required"}, {"approval", "auto"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				mode := w.last
				if i < 19 {
					mode = map[string]string{"issues": "optional", "approval": "manual"}[w.key]
				}
				if err := SetMode(path, "workreg", w.key, mode); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	c, err := Load(path)
	if err != nil || c.Workreg.Issues != "required" || c.Workreg.Approval.Mode != "auto" {
		t.Errorf("a change was lost: %+v %v", c.Workreg, err)
	}
}

func TestSetModeNeedsARepository(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cfas.yaml")
	if err := os.WriteFile(path, []byte("project: g\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetMode(path, "workreg", "approval", "auto"); err == nil || !strings.Contains(err.Error(), "git repository") {
		t.Errorf("err %v", err)
	}
}
