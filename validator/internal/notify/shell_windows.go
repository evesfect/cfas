package notify

import (
	"context"
	"os/exec"
	"syscall"
)

// shell runs command through cmd.exe as written. cmd does not undo the quoting Go
// gives each argument, so the command line is set whole; /S keeps inner quotes.
func shell(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + command + `"`}
	return cmd
}
