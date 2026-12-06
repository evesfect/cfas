package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestInitHookLaunchers(t *testing.T) {
	t.Parallel()
	cmdPath := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	bash := os.Getenv("CLAUDE_CODE_GIT_BASH_PATH")
	if git, err := exec.LookPath("git.exe"); bash == "" && err == nil {
		for dir := filepath.Dir(git); filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
			candidate := filepath.Join(dir, "bin", "bash.exe")
			if _, err := os.Stat(candidate); err == nil {
				bash = candidate
				break
			}
		}
	}
	repo := filepath.Join(t.TempDir(), "game with spaces")
	write(repo, "cfas.yaml", "project: game\nowner: eve\n")
	if code, out := initCmd(t, repo); code != 0 {
		t.Fatalf("init: %s", out)
	}
	fixtureDir := filepath.Join(t.TempDir(), "bin with spaces")
	if out, err := exec.Command("go", "build", "-o", filepath.Join(fixtureDir, "cfas.exe"), "./testdata/hookfixture").CombinedOutput(); err != nil {
		t.Fatalf("building hook fixture: %v: %s", err, out)
	}
	readHook := func(file string) string {
		t.Helper()
		type hook struct{ Command, CommandWindows, Shell string }
		var cfg struct {
			Hooks map[string][]struct{ Hooks []hook }
		}
		if err := json.Unmarshal([]byte(readFile(t, repo, file)), &cfg); err != nil {
			t.Fatal(err)
		}
		h := cfg.Hooks["PreToolUse"][0].Hooks[0]
		if h.CommandWindows != "" {
			return h.CommandWindows
		}
		if h.Shell != "bash" {
			t.Fatalf("Claude hook shell = %q; want bash", h.Shell)
		}
		return h.Command
	}
	codex := readHook(".codex/hooks.json")
	claude := readHook(".claude/settings.json")
	for _, launcher := range []struct {
		name, agent string
		command     func(*testing.T) *exec.Cmd
	}{
		{"Codex/cmd", "codex", func(t *testing.T) *exec.Cmd {
			// Codex 0.174 wraps the hook in literal quotes and passes it as a raw /C argument.
			cmd := exec.Command(cmdPath)
			const createNoWindow = 0x08000000
			cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + cmdPath + `" /C "` + codex + `"`, CreationFlags: createNoWindow}
			return cmd
		}},
		{"Codex/PowerShell", "codex", func(t *testing.T) *exec.Cmd {
			return exec.Command(powershell, "-NoProfile", "-NonInteractive", "-Command", codex+"\nif ($?) { exit 0 }\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\nexit 1")
		}},
		{"Claude/Git Bash", "claude", func(t *testing.T) *exec.Cmd {
			if bash == "" {
				t.Skip("Git Bash is not installed")
			}
			return exec.Command(bash, "-c", claude)
		}},
	} {
		for _, tc := range []struct {
			name, input string
			present     bool
			wantExit    int
		}{
			{"missing", `{"tool":"fixture"}`, false, 0},
			{"present", `{"tool":"fixture","path":"café"}`, true, 0},
			{"propagates exit code", `{"block":true}`, true, 2},
		} {
			t.Run(launcher.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				path := filepath.Dir(cmdPath)
				wantOut := ""
				if tc.present {
					path = fixtureDir + ";" + path
					wantOut = "hook " + launcher.agent + " pre-tool\n" + tc.input
				}
				cmd := launcher.command(t)
				cmd.Dir = repo
				cmd.Env = append(os.Environ(), "PATH="+path)
				cmd.Stdin = strings.NewReader(tc.input)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if exit := cmd.ProcessState.ExitCode(); exit != tc.wantExit || string(out) != wantOut || stderr.Len() != 0 {
					t.Errorf("exit %d (%v), stdout %q, stderr %q; want exit %d, stdout %q and no stderr", exit, err, out, stderr.String(), tc.wantExit, wantOut)
				}
			})
		}
	}
}
