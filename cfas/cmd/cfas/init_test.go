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
	if !strings.HasPrefix(claude, "# My game\n\nUse tabs.\n\n"+blockBegin) || !strings.Contains(claude, "run_in_background") || !strings.Contains(claude, "`/approve`") {
		t.Errorf("CLAUDE.md:\n%s", claude)
	}
	if agents := readFile(t, repo, "AGENTS.md"); !strings.Contains(agents, "[cfas wake]") || !strings.Contains(agents, "`$approve`") {
		t.Errorf("AGENTS.md:\n%s", agents)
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
		settings.Permissions.Deny[0] != "Bash(rm *)" || !strings.Contains(strings.Join(settings.Permissions.Deny, " "), "Bash(git commit*)") {
		t.Errorf("settings: %+v", settings)
	}
	for _, tt := range []struct{ file, kind string }{{".claude/settings.json", "claude"}, {".codex/hooks.json", "codex"}} {
		var cfg struct {
			Hooks map[string][]struct {
				Matcher string
				Hooks   []struct{ Command string }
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
					if h.Command == "cfas hook "+tt.kind+" "+arg && entry.Matcher == "" {
						count++
					}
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
