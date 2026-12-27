//go:build windows

package main

import (
	"os"
	"syscall"
)

const attachParentProcess = ^uintptr(0) // (DWORD)-1

// attachParentConsoleIfNeeded reconnects stdout/stderr to the caller's terminal
// when Vane (built with -H=windowsgui) is invoked as a CLI subcommand (`vane agent ...`).
// If stdout is already redirected to a pipe or file, it is left untouched.
func attachParentConsoleIfNeeded() {
	if st, err := os.Stdout.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) == 0 && st.Size() >= 0 {
		// Piped or file-redirected stdout is already usable.
		return
	}
	k32 := syscall.NewLazyDLL("kernel32.dll")
	attachConsole := k32.NewProc("AttachConsole")
	r, _, _ := attachConsole.Call(attachParentProcess)
	if r == 0 {
		return
	}
	if conOut, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = conOut
		os.Stderr = conOut
	}
}
