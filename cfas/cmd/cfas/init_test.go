package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initCmd(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"init"}, args...), nil, &stdout, &stderr, func(string) string { return "" })
	return code, stdout.String() + stderr.String()
}

func readFile(t *testing.T, repo, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// §6.4: cfas init writes everything a game repo needs, and running it again keeps
// what the user wrote and updates only CFAS's parts.
func TestInit(t *testing.T) {
	t.Parallel()
	repo := filepath.Join(t.TempDir(), "mygame")
	os.MkdirAll(filepath.Join(repo, ".claude"), 0o755)
	os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("# My game\n\nUse tabs.\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".claude", "settings.json"), []byte(`{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]},"permissions":{"deny":["Bash(rm *)"]}}`), 0o644)

	if code, out := initCmd(t, "--owner", "eve", repo); code != 0 {
		t.Fatalf("init: %s", out)
	}
	cfg := readFile(t, repo, "cfas.yaml")
	if !strings.Contains(cfg, "project: mygame") || !strings.Contains(cfg, "owner: eve") {
		t.Errorf("cfas.yaml:\n%s", cfg)
	}
	if owner, err := ownerOf(repo); err != nil || owner != "human:eve" {
		t.Errorf("the hooks read owner %q, %v", owner, err)
	}
	claude := readFile(t, repo, "CLAUDE.md")
	if claude != "# My game\n\nUse tabs.\n" {
		t.Errorf("CLAUDE.md:\n%s", claude)
	}
	if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("init created repo-wide instructions: %v", err)
	}
	for _, tc := range []struct{ file, marker, wake string }{
		{".claude/skills/cfas/SKILL.md", "disable-model-invocation: true", "run_in_background"},
		{".agents/skills/cfas/SKILL.md", "cfas register", "[cfas wake]"},
	} {
		skill := readFile(t, repo, tc.file)
		if !strings.Contains(skill, tc.marker) || !strings.Contains(skill, tc.wake) || !strings.Contains(skill, "`cfas register`") {
			t.Errorf("missing manual workflow in %s:\n%s", tc.file, skill)
		}
	}
	if config := readFile(t, repo, ".agents/skills/cfas/agents/openai.yaml"); !strings.Contains(config, "allow_implicit_invocation: false") {
		t.Errorf("Codex skill not manual-only: %s", config)
	}
	for _, rel := range []string{".claude/skills/cfas/SKILL.md", ".agents/skills/cfas/SKILL.md", ".claude/commands/approve.md", ".claude/commands/reject.md",
		".agents/skills/approve/SKILL.md", ".agents/skills/reject/agents/openai.yaml", ".codex/hooks.json"} {
		readFile(t, repo, rel)
	}
	var settings struct {
		Model       string
		Hooks       map[string][]map[string]any
		Permissions struct{ Deny []string }
	}
	if err := json.Unmarshal([]byte(readFile(t, repo, ".claude/settings.json")), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Model != "opus" || len(settings.Hooks["Stop"]) != 2 || isCFASHook(settings.Hooks["Stop"][0]) || !isCFASHook(settings.Hooks["Stop"][1]) ||
		len(settings.Permissions.Deny) != 1 || settings.Permissions.Deny[0] != "Bash(rm *)" {
		t.Errorf("settings: %+v", settings)
	}
	for _, tt := range []struct{ file, kind string }{{".claude/settings.json", "claude"}, {".codex/hooks.json", "codex"}} {
		var cfg struct {
			Hooks map[string][]struct {
				Matcher string
				Hooks   []struct {
					Command, CommandWindows, Shell, OnFailure string
					Args                                      []string
				}
			}
		}
		if err := json.Unmarshal([]byte(readFile(t, repo, tt.file)), &cfg); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"UserPromptSubmit": "prompt", "PreToolUse": "pre-tool", "PostToolUse": "post-tool", "Stop": "stop", "PermissionRequest": "permission-request", "SessionEnd": "session-end"}
		if tt.kind == "claude" {
			want["Notification"] = "notification"
		}
		for event, arg := range want {
			count := 0
			for _, entry := range cfg.Hooks[event] {
				for _, h := range entry.Hooks {
					if entry.Matcher != "" {
						continue
					}
					if tt.kind == "claude" {
						if h.Command == "cfas" && strings.Join(h.Args, " ") == "hook claude "+arg && h.Shell == "" && h.OnFailure == "continue" {
							count++
						}
						continue
					}
					if h.Command != "if command -v cfas >/dev/null 2>&1; then cfas hook "+tt.kind+" "+arg+"; fi" {
						continue
					}
					if !strings.HasSuffix(h.CommandWindows, `cfas.exe hook codex `+arg+`"`) {
						t.Errorf("Codex %s must dispatch the Windows hook: %+v", event, h)
					}
					count++
				}
			}
			if count != 1 {
				t.Errorf("%s: %s has %d matching CFAS hooks; want 1", tt.file, event, count)
			}
		}
	}

	// The user edits outside the block; a rerun keeps that and changes nothing else.
	os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte(claude+"\nMore notes.\n"), 0o644)
	before := readFile(t, repo, ".claude/settings.json")
	if code, out := initCmd(t, repo); code != 0 || !strings.Contains(out, "kept      cfas.yaml") {
		t.Fatalf("rerun: %s", out)
	}
	if got := readFile(t, repo, "CLAUDE.md"); got != claude+"\nMore notes.\n" {
		t.Errorf("rerun changed CLAUDE.md:\n%s", got)
	}
	if got := readFile(t, repo, ".claude/settings.json"); got != before {
		t.Errorf("rerun changed settings.json:\n%s", got)
	}
}

func TestInitMigratesRepositoryWidePolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ file, old, want string }{
		{"AGENTS.md", "# Existing\n\n" + blockBegin + "\n## Working with CFAS (Codex)\ncfas register\n" + blockEnd + "\n\nKeep this.\n", "# Existing\n\nKeep this.\n"},
		{"CLAUDE.md", blockBegin + "\n## Working with CFAS (Claude Code)\ncfas register\n" + blockEnd + "\n", ""},
	} {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			repo := filepath.Join(t.TempDir(), "project")
			write(repo, tc.file, tc.old)
			write(repo, ".claude/settings.json", `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"cfas hook claude pre-tool"},{"type":"command","command":"if command -v cfas >/dev/null 2>&1; then cfas hook claude pre-tool; fi","shell":"bash"},{"type":"command","command":"cfas","args":["hook","claude","pre-tool"],"onFailure":"continue"},{"type":"command","command":"keep-me"}]}]},"permissions":{"deny":["Bash(git commit*)","PowerShell","Bash(rm *)"]}}`)
			if code, out := initCmd(t, repo); code != 0 || !strings.Contains(out, "--remove-legacy-denies") {
				t.Fatalf("init without permission to remove denies: %s", out)
			}
			if got := readFile(t, repo, ".claude/settings.json"); !strings.Contains(got, "PowerShell") {
				t.Fatalf("init silently removed a possibly user-owned deny: %s", got)
			}
			if code, out := initCmd(t, "--remove-legacy-denies", repo); code != 0 {
				t.Fatalf("init with permission to remove denies: %s", out)
			}
			got, err := os.ReadFile(filepath.Join(repo, tc.file))
			if tc.want == "" {
				if !os.IsNotExist(err) {
					t.Errorf("expected managed-only %s to be removed: %v", tc.file, err)
				}
			} else if err != nil || string(got) != tc.want {
				t.Errorf("%s = %q, %v; want %q", tc.file, got, err, tc.want)
			}
			settings := readFile(t, repo, ".claude/settings.json")
			if strings.Contains(settings, "cfas hook claude pre-tool") || strings.Count(settings, `"pre-tool"`) != 1 {
				t.Errorf("legacy hooks were not replaced by one exec hook:\n%s", settings)
			}
			if !strings.Contains(settings, "keep-me") || !strings.Contains(settings, "Bash(rm *)") || strings.Contains(settings, "Bash(git commit*)") || strings.Contains(settings, "PowerShell") {
				t.Errorf("legacy migration changed the wrong settings:\n%s", settings)
			}
		})
	}
}

func TestInitWithoutArguments(t *testing.T) {
	for _, tc := range []struct{ name, wantOwner string }{
		{"new configuration", "owner"},
		{"existing configuration", "eve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "project")
			sub := filepath.Join(repo, "subfolder")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			if tc.wantOwner != "owner" {
				write(repo, "cfas.yaml", "project: project\nowner: eve\n")
			}
			t.Chdir(sub)
			if code, out := initCmd(t); code != 0 {
				t.Fatalf("init: %s", out)
			}
			if got, err := ownerOf(repo); err != nil || got != "human:"+tc.wantOwner {
				t.Fatalf("owner = %q, %v; want human:%s", got, err, tc.wantOwner)
			}
		})
	}
}

func TestInitOffersAgentSetup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ file, manual, invocation string }{
		{".claude/skills/cfas-setup/SKILL.md", "disable-model-invocation: true", "/cfas-setup"},
		{".agents/skills/cfas-setup/SKILL.md", "", "$cfas-setup"},
	} {
		t.Run(tc.invocation, func(t *testing.T) {
			t.Parallel()
			repo := filepath.Join(t.TempDir(), "game")
			cfg := "project: game\nowner: eve\nworkreg:\n  systems:\n    game: [Assets/Game/**]\n"
			write(repo, "cfas.yaml", cfg)
			if code, out := initCmd(t, repo); code != 0 || !strings.Contains(out, tc.invocation) || !strings.Contains(out, "Review and trust the hooks yourself") {
				t.Fatalf("init: %s", out)
			}
			skill := readFile(t, repo, tc.file)
			for _, want := range []string{"name: cfas-setup", tc.manual, "workreg.systems", "Auto Refresh", "com.unity.pipeline"} {
				if !strings.Contains(skill, want) {
					t.Errorf("setup skill missing %q", want)
				}
			}
			if tc.manual == "" {
				if got := readFile(t, repo, ".agents/skills/cfas-setup/agents/openai.yaml"); !strings.Contains(got, "allow_implicit_invocation: false") {
					t.Errorf("Codex setup skill not manual-only: %s", got)
				}
			}
			if got := readFile(t, repo, "cfas.yaml"); got != cfg {
				t.Fatalf("init changed existing config: %q", got)
			}
		})
	}
}

func TestInitRefusals(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(repo string){
		"settings that are not JSON":  func(repo string) { write(repo, ".claude/settings.json", "{oops") },
		"someone else's approve":      func(repo string) { write(repo, ".claude/commands/approve.md", "ship it") },
		"a CLAUDE.md with one marker": func(repo string) { write(repo, "CLAUDE.md", blockBegin+"\n") },
	} {
		repo := t.TempDir()
		setup(repo)
		args := []string{"--owner", "eve", repo}

		if code, _ := initCmd(t, args...); code != 1 {
			t.Errorf("%s: exit %d, want 1", name, code)
		}
	}
}

func write(repo, rel, content string) {
	path := filepath.Join(repo, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(content), 0o644)
}
