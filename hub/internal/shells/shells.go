// Package shells finds the shells a shell session can run.
package shells

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
)

// Detect lists the shells installed on this machine, the usual default first.
func Detect() []api.ShellCommand {
	etcShells, _ := os.ReadFile("/etc/shells")
	return detect(runtime.GOOS, exec.LookPath, string(etcShells))
}

func detect(goos string, lookPath func(string) (string, error), etcShells string) []api.ShellCommand {
	found := []api.ShellCommand{}
	add := func(name string, command ...string) {
		found = append(found, api.ShellCommand{Name: name, Command: command})
	}
	if goos != "windows" {
		seen := map[string]bool{}
		for _, line := range strings.Split(etcShells, "\n") {
			p := strings.TrimSpace(line)
			name := path.Base(p)
			if p == "" || strings.HasPrefix(p, "#") || seen[name] {
				continue
			}
			if _, err := lookPath(p); err == nil {
				seen[name] = true
				add(name, p)
			}
		}
		return found
	}
	for _, s := range []struct{ name, exe string }{
		{"Windows PowerShell", "powershell.exe"},
		{"PowerShell", "pwsh.exe"},
		{"Command Prompt", "cmd.exe"},
	} {
		if _, err := lookPath(s.exe); err == nil {
			add(s.name, s.exe)
		}
	}
	if bash := gitBash(lookPath); bash != "" {
		add("Git Bash", bash, "--login", "-i")
	}
	if _, err := lookPath("wsl.exe"); err == nil {
		add("WSL", "wsl.exe")
	}
	return found
}

// gitBash finds Git for Windows' bash next to git, because the bash.exe on PATH is usually WSL's.
func gitBash(lookPath func(string) (string, error)) string {
	git, err := lookPath("git.exe")
	if err != nil {
		return ""
	}
	// git.exe is in <Git>\cmd, <Git>\bin or <Git>\mingw64\bin.
	for root := filepath.Dir(filepath.Dir(git)); root != filepath.Dir(root); root = filepath.Dir(root) {
		if bash, err := lookPath(filepath.Join(root, "bin", "bash.exe")); err == nil {
			return bash
		}
	}
	return ""
}
