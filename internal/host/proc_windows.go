//go:build windows

package host

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// The app is built with -H=windowsgui and has no console: without this every
// console child (node, and the agents it spawns) would flash a window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func prepareSidecarProc(cmd *exec.Cmd) {
	hideWindow(cmd)
}

// killCmdTree terminates cmd and all descendant processes (e.g. sidecar ->
// claude-agent-acp -> claude.exe) so orphaned children cannot hold file locks.
func killCmdTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	killCmd := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	hideWindow(killCmd)
	if err := killCmd.Run(); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}

// killProcessTree cancels the whole tree. An install is cmd.exe -> npm.cmd ->
// node, and killing only the direct child would leave node downloading into
// node_modules after the user gave up.
func killProcessTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		return killCmdTree(cmd)
	}
}
