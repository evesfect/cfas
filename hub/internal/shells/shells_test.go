package shells

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
)

// onPath is a fake PATH: a bare name resolves to its value, an existing path to itself.
func onPath(files map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if p, ok := files[name]; ok {
			return p, nil
		}
		for _, p := range files {
			if p == name {
				return p, nil
			}
		}
		return "", errors.New("not found")
	}
}

func TestDetectWindows(t *testing.T) {
	t.Parallel()
	git := filepath.Join("C:", "Program Files", "Git")
	bash := filepath.Join(git, "bin", "bash.exe")
	gitBash := api.ShellCommand{Name: "Git Bash", Command: api.Command{bash, "--login", "-i"}}
	for _, tc := range []struct {
		rule  string
		files map[string]string
		want  []api.ShellCommand
	}{
		{
			"the Windows shells on PATH are listed, Windows PowerShell first",
			map[string]string{"powershell.exe": "ps", "pwsh.exe": "pwsh", "cmd.exe": "cmd", "wsl.exe": "wsl"},
			[]api.ShellCommand{
				{Name: "Windows PowerShell", Command: api.Command{"powershell.exe"}},
				{Name: "PowerShell", Command: api.Command{"pwsh.exe"}},
				{Name: "Command Prompt", Command: api.Command{"cmd.exe"}},
				{Name: "WSL", Command: api.Command{"wsl.exe"}},
			},
		},
		{
			"Git Bash is found from git in Git's cmd folder",
			map[string]string{"git.exe": filepath.Join(git, "cmd", "git.exe"), "bash": bash},
			[]api.ShellCommand{gitBash},
		},
		{
			"Git Bash is found from git in Git's mingw64 folder",
			map[string]string{"git.exe": filepath.Join(git, "mingw64", "bin", "git.exe"), "bash": bash},
			[]api.ShellCommand{gitBash},
		},
		{
			"bash.exe on PATH is WSL's, not Git Bash",
			map[string]string{"bash.exe": filepath.Join("C:", "Windows", "System32", "bash.exe")},
			[]api.ShellCommand{},
		},
	} {
		if got := detect("windows", onPath(tc.files), ""); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v", tc.rule, got)
		}
	}
}

func TestDetectUnix(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule      string
		etcShells string
		files     map[string]string
		want      []api.ShellCommand
	}{
		{
			"the installed shells in /etc/shells are listed once per name",
			"# comment\n/bin/sh\n/bin/bash\n/usr/bin/bash\n/usr/bin/zsh\n/usr/bin/fish\n",
			map[string]string{"sh": "/bin/sh", "bash": "/bin/bash", "bash2": "/usr/bin/bash", "zsh": "/usr/bin/zsh"},
			[]api.ShellCommand{
				{Name: "sh", Command: api.Command{"/bin/sh"}},
				{Name: "bash", Command: api.Command{"/bin/bash"}},
				{Name: "zsh", Command: api.Command{"/usr/bin/zsh"}},
			},
		},
	} {
		if got := detect("linux", onPath(tc.files), tc.etcShells); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v", tc.rule, got)
		}
	}
}
