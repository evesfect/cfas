//go:build !windows

package config

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockFile waits for an exclusive lock on f, held until f is closed or the process ends.
func lockFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX) }
