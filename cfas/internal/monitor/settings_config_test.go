package monitor

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSettings(t *testing.T) {
	t.Parallel()
	const config = `project: Starling
owner: cat
workreg:
  systems: {ui: [Assets/UI/**]}
  exclusive: ['**/*.unity']
  staleAfterHours: 6
  approval: {mode: custom, rule: Check the owner.}
  notifyCommand: notify-workreg
validator:
  engine: unity
  roots: [Assets, Packages]
  priority: user
  noticeSeconds: 0
  testing: strict
  round: {attentionAfterMinutes: 45}
  turn: {maxMinutes: 20}
  results: {maxDiagnosticLinesPerTask: 20}
  notifyCommand: notify-validator
  unity: {projectPath: Game, compileTimeoutMinutes: 10}
`
	for _, tc := range []struct {
		name, config string
		want         map[string]string
	}{
		{"all IDs", config, map[string]string{
			"project": "Starling", "owner": "cat", "systems": `{"ui":["Assets/UI/**"]}`,
			"exclusive": `["**/*.unity"]`, "stale": "6", "approval": "custom", "approval-rule": "Check the owner.",
			"issues": "optional", "workreg-notify": "notify-workreg", "engine": "unity", "roots": `["Assets","Packages"]`,
			"priority": "user", "notice": "0", "testing": "strict", "testing-rule": "", "round": "45", "turn": "20",
			"budget": "3", "results": "20", "validator-notify": "notify-validator", "unity-path": "Game", "unity-timeout": "10",
		}},
		{"legacy config", "project: old\n", map[string]string{
			"project": "old", "owner": "", "systems": `{}`, "exclusive": `[]`, "stale": "0",
			"approval": "balanced", "approval-rule": "", "issues": "optional", "workreg-notify": "", "engine": "",
			"roots": `[]`, "priority": "", "notice": "0", "testing": "balanced", "testing-rule": "", "round": "", "turn": "",
			"budget": "3", "results": "", "validator-notify": "", "unity-path": "", "unity-timeout": "",
		}},
		{"non-mapping", "[project]\n", nil},
		{"malformed setting", "project: old\nworkreg:\n  systems: [bad]\n", nil},
		{"duplicate key", "project: first\nproject: second\n", nil},
		{"multiple documents", "project: first\n---\nproject: second\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeSettingsFile(t, t.TempDir(), tc.config)
			got, err := LoadSettings(path)
			if tc.want == nil {
				if err == nil {
					t.Fatal("LoadSettings succeeded on invalid YAML")
				}
				return
			}
			if err != nil || !maps.Equal(got, tc.want) {
				t.Fatalf("LoadSettings = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestSaveSetting(t *testing.T) {
	t.Parallel()
	const original = `# header
project: Starling # project comment
owner: cat
workreg:
  approval: balanced # policy comment
  systems: {ui: [Assets/UI/**]} # systems comment
validator:
  testing: {mode: custom, rule: Keep stable diagnostics.}
  budget: {maxFailedRoundsPerTask: 2}
foreign: {nested: [1, false]} # foreign comment
`
	for _, tc := range []struct {
		id, value, wantError string
	}{
		{"project", "new.Game_1", ""}, {"owner", "other: owner", ""},
		{"issues", "required", ""}, {"systems", `{"render":["Render/**"]}`, ""},
		{"exclusive", `["**/*.prefab"]`, ""}, {"stale", "5", ""},
		{"workreg-notify", "run # this is literal", ""}, {"engine", "fake", ""},
		{"roots", `["Source"]`, ""}, {"notice", "0", ""},
		{"round", "5", ""}, {"turn", "5", ""}, {"budget", "5", ""}, {"results", "5", ""},
		{"validator-notify", "run", ""}, {"unity-path", "Game", ""}, {"unity-timeout", "5", ""},
		{"approval-rule", "Review builds.\nUse the logs.\n", ""},
		{"testing-rule", "Follow these checks.", ""},
		{"testing-rule", "  \n", "requires a rule"},
		{"priority", "agents", "live service"}, {"approval", "auto", "live service"}, {"testing", "strict", "live service"},
		{"foreign", "erase", "unknown setting"}, {"project", "../bad", "project ID"},
		{"owner", "  ", "owner"}, {"issues", "sometimes", "optional"}, {"engine", "other", "unity"},
		{"engine", "unity", "Unity project path"},
		{"roots", `[]`, "at least one"}, {"exclusive", `null`, "JSON"}, {"systems", `{"ui":[]}`, "at least one"},
		{"stale", "0", "positive"}, {"notice", "-1", "nonnegative"}, {"budget", "three", "integer"},
		{"unity-path", "../Other", "relative"},
	} {
		t.Run(tc.id+"/"+tc.value, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			settingsGit(t, dir, "init", "-q")
			path := writeSettingsFile(t, dir, original)
			before, err := LoadSettings(path)
			if err != nil {
				t.Fatal(err)
			}
			beforeInfo := settingsFileInfo(t, path)
			err = SaveSetting(path, tc.id, tc.value)
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || string(data) != original {
					t.Fatalf("SaveSetting error = %v; want %q and unchanged file:\n%s", err, tc.wantError, data)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			afterInfo, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if os.SameFile(beforeInfo, afterInfo) || beforeInfo.Mode().Perm() != afterInfo.Mode().Perm() {
				t.Fatal("SaveSetting did not replace the file with the same permissions")
			}
			before[tc.id] = tc.value
			after, err := LoadSettings(path)
			if err != nil || !maps.Equal(before, after) {
				t.Fatalf("settings = %v, %v; want %v", after, err, before)
			}
			for _, text := range []string{"# header", "# project comment", "# policy comment", "# systems comment", "foreign: {nested: [1, false]} # foreign comment"} {
				if !strings.Contains(string(data), text) {
					t.Errorf("lost %q:\n%s", text, data)
				}
			}
		})
	}
}

func TestSaveSettingPolicyShapes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, config, id, wantMode string
	}{
		{"missing approval", "project: old\n", "approval-rule", "balanced"},
		{"scalar testing", "project: old\nvalidator: {testing: strict}\n", "testing-rule", "strict"},
		{"mapping without mode", "project: old\nworkreg:\n  approval: {rule: Old text, later: keep}\n", "approval-rule", "balanced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			settingsGit(t, dir, "init", "-q")
			path := writeSettingsFile(t, dir, tc.config)
			const rule = "Review builds.\nUse the logs.\n"
			if err := SaveSetting(path, tc.id, rule); err != nil {
				t.Fatal(err)
			}
			got, err := LoadSettings(path)
			if err != nil || got[tc.id] != rule || got[strings.TrimSuffix(tc.id, "-rule")] != tc.wantMode {
				t.Fatalf("LoadSettings = %v, %v; want inline rule text and %q mode", got, err, tc.wantMode)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "mode: "+tc.wantMode) || strings.Contains(tc.config, "later: keep") && !strings.Contains(string(data), "later: keep") {
				t.Fatalf("mode must be explicit for service writes; unrelated policy fields must stay:\n%s", data)
			}
		})
	}
}

func TestSaveSettingSharedRepositoryLock(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	settingsGit(t, repo, "init", "-q")
	settingsGit(t, repo, "-c", "user.name=Monitor Test", "-c", "user.email=test@example.com", "commit", "-qm", "initial", "--allow-empty")
	checkout := filepath.Join(t.TempDir(), "linked")
	settingsGit(t, repo, "worktree", "add", "--detach", checkout)
	path := writeSettingsFile(t, checkout, "project: initial\n")

	start, results := make(chan struct{}), make(chan error, 2)
	for id, value := range map[string]string{"issues": "required", "owner": "cat"} {
		go func() {
			<-start
			results <- SaveSetting(path, id, value)
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "cfas.yaml.lock")); err != nil {
		t.Fatalf("expected the same common-dir lock as the services: %v", err)
	}
	got, err := LoadSettings(path)
	if err != nil || got["issues"] != "required" || got["owner"] != "cat" {
		t.Fatalf("concurrent saves lost a setting: %v, %v", got, err)
	}
}

func settingsFileInfo(t *testing.T, path string) os.FileInfo {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func settingsGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeSettingsFile(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, "cfas.yaml")
	if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}
