//go:build windows

package main

import (
	"os"
	"syscall"
)

const attachParentProcess = ^uintptr(0) // (DWORD)-1

func isRedirectedStdFile(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && (st.Mode()&os.ModeCharDevice) == 0 && st.Size() >= 0
}

// attachParentConsoleIfNeeded reconnects stdout and/or stderr to the caller's
// terminal independently when Vane (built with -H=windowsgui) is invoked as a
// CLI subcommand (`vane agent ...`). Redirected streams (e.g. `> out.json`) are
// preserved so stderr errors remain visible on the terminal even when stdout is redirected.
func attachParentConsoleIfNeeded() {
	needStdout := !isRedirectedStdFile(os.Stdout)
	needStderr := !isRedirectedStdFile(os.Stderr)
	if !needStdout && !needStderr {
		return
	}
	k32 := syscall.NewLazyDLL("kernel32.dll")
	attachConsole := k32.NewProc("AttachConsole")
	r, _, _ := attachConsole.Call(attachParentProcess)
	if r == 0 {
		return
	}
	if needStdout {
		if conOut, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout = conOut
		}
	}
	if needStderr {
		if conErr, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stderr = conErr
		}
	}
}
