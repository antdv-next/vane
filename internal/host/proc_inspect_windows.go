//go:build windows

package host

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type osProcessRow struct {
	PID           int
	PPID          int
	CPUPercent    float64
	MemoryKB      int64
	ElapsedSec    int64
	StartedAtUnix int64
	Name          string
	Command       string
}

func inspectProcessTable(ctx context.Context) ([]osProcessRow, error) {
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	script := "[Console]::OutputEncoding=[Text.Encoding]::UTF8; $OutputEncoding=[Text.Encoding]::UTF8; Get-CimInstance Win32_Process | Select-Object ProcessId,ParentProcessId,Name,CommandLine,WorkingSetSize,@{N='StartUnix';E={if($_.CreationDate){[int64]([DateTimeOffset]$_.CreationDate).ToUnixTimeSeconds()}else{0}}} | ConvertTo-Json -Compress"
	cmd := exec.CommandContext(runCtx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("进程列表输出为空")
	}
	return parseWindowsProcessJSON(out, time.Now().Unix())
}

func inspectListeningPorts(ctx context.Context, pids []int) map[int][]int {
	if len(pids) == 0 {
		return nil
	}
	want := make(map[int]bool, len(pids))
	for _, p := range pids {
		if p > 0 {
			want[p] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	// Use `netstat -ano` without `-p tcp` so IPv6 TCP listeners (e.g. [::1]:5173)
	// are included alongside IPv4; parseNetstatListeningPorts filters TCP+LISTENING.
	cmd := exec.CommandContext(runCtx, "netstat", "-ano")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	return parseNetstatListeningPorts(out, want)
}

func terminatePID(pid int, force bool) error {
	if pid <= 1 {
		return errors.New("无效的进程 ID")
	}
	args := []string{"/T", "/PID", strconv.Itoa(pid)}
	if force {
		args = append([]string{"/F"}, args...)
	}
	cmd := exec.Command("taskkill", args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if !force {
		if msg != "" {
			return fmt.Errorf("该进程不支持优雅终止（Windows 控制台进程），请使用「强制终止」：%s", msg)
		}
		return errors.New("该进程不支持优雅终止（Windows 控制台进程），请使用「强制终止」")
	}
	if msg != "" {
		return fmt.Errorf("终止进程 %d 失败：%s", pid, msg)
	}
	return fmt.Errorf("终止进程 %d 失败：%w", pid, err)
}

func terminatePIDTree(pids []int, force bool) error {
	if len(pids) == 0 {
		return nil
	}
	// Windows `taskkill /T` terminates the entire subtree rooted at the target PID.
	return terminatePID(pids[len(pids)-1], force)
}
