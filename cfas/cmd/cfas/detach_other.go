//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// startDetached starts a process in its own session, so closing the terminal
// that started it does not stop it.
func startDetached(out *os.File, name string, args ...string) (*exec.Cmd, error) {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}

func hideWindow(*exec.Cmd) {}

// shortcut: on other systems a crashed supervisor leaves its services running;
// bind them to it (Linux: Pdeathsig) if CFAS is used there.
func killWithMe() error { return nil }
