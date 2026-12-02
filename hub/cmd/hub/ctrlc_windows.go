package main

import "golang.org/x/sys/windows"

var setConsoleCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// restoreCtrlC undoes an "ignore Ctrl+C" setting inherited from the process that
// started the hub; terminals the hub starts inherit it too, and console programs
// in them would then never see Ctrl+C (docs/findings/agents.md).
func restoreCtrlC() error {
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return err
	}
	return nil
}
