//go:build windows

package host

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type osProcessRow struct {
	PID        int
	PPID       int
	CPUPercent float64
	MemoryKB   int64
	ElapsedSec int64
	Name       string
	Command    string
}

type winProcessEntry struct {
	ProcessId       int    `json:"ProcessId"`
	ParentProcessId int    `json:"ParentProcessId"`
	Name            string `json:"Name"`
	CommandLine     string `json:"CommandLine"`
	WorkingSetSize  int64  `json:"WorkingSetSize"`
}

func inspectProcessTable(ctx context.Context) ([]osProcessRow, error) {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	script := "Get-CimInstance Win32_Process | Select-Object ProcessId,ParentProcessId,Name,CommandLine,WorkingSetSize | ConvertTo-Json -Compress"
	cmd := exec.CommandContext(runCtx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(out))
	var entries []winProcessEntry
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
			return nil, err
		}
	} else if strings.HasPrefix(trimmed, "{") {
		var single winProcessEntry
		if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
			return nil, err
		}
		entries = []winProcessEntry{single}
	}
	rows := make([]osProcessRow, 0, len(entries))
	for _, e := range entries {
		if e.ProcessId <= 0 {
			continue
		}
		cmdLine := strings.TrimSpace(e.CommandLine)
		if cmdLine == "" {
			cmdLine = e.Name
		}
		rows = append(rows, osProcessRow{
			PID:      e.ProcessId,
			PPID:     e.ParentProcessId,
			MemoryKB: e.WorkingSetSize / 1024,
			Name:     e.Name,
			Command:  cmdLine,
		})
	}
	return rows, nil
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
	runCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "netstat", "-ano", "-p", "tcp")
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
	return cmd.Run()
}
