//go:build !windows

package monitor

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockSettingsFile(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_EX)
}

func replaceSettingsFile(source, target string) error {
	return os.Rename(source, target)
}
