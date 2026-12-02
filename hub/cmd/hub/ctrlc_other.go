//go:build !windows

package main

// restoreCtrlC is needed only on Windows.
func restoreCtrlC() error { return nil }
