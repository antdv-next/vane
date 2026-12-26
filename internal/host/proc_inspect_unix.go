//go:build !windows

package host

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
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

func parsePsElapsed(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	var days int64
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		if d, err := strconv.ParseInt(s[:idx], 10, 64); err == nil && d >= 0 {
			days = d
		}
		s = s[idx+1:]
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		sec, _ := strconv.ParseInt(parts[0], 10, 64)
		return days*86400 + sec
	case 2:
		min, _ := strconv.ParseInt(parts[0], 10, 64)
		sec, _ := strconv.ParseInt(parts[1], 10, 64)
		return days*86400 + min*60 + sec
	case 3:
		hr, _ := strconv.ParseInt(parts[0], 10, 64)
		min, _ := strconv.ParseInt(parts[1], 10, 64)
		sec, _ := strconv.ParseInt(parts[2], 10, 64)
		return days*86400 + hr*3600 + min*60 + sec
	default:
		return days * 86400
	}
}

func parsePsOutput(raw []byte) []osProcessRow {
	rows := make([]osProcessRow, 0, 128)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		// Fields: pid ppid pcpu rss etime comm args...
		// Because comm itself can contain spaces on macOS (e.g. "Google Chrome Helper"),
		// parse the first 5 numeric/time columns carefully, then take the remainder as args
		// and derive Name from the first executable token when needed.
		fields := splitNFields(line, 6)
		if len(fields) < 6 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		cpu, _ := strconv.ParseFloat(fields[2], 64)
		rss, _ := strconv.ParseInt(fields[3], 10, 64)
		elapsed := parsePsElapsed(fields[4])
		cmdLine := strings.TrimSpace(fields[5])
		name := deriveProcName(cmdLine)
		rows = append(rows, osProcessRow{
			PID:        pid,
			PPID:       ppid,
			CPUPercent: cpu,
			MemoryKB:   rss,
			ElapsedSec: elapsed,
			Name:       name,
			Command:    cmdLine,
		})
	}
	return rows
}

func splitNFields(s string, n int) []string {
	out := make([]string, 0, n)
	i := 0
	for len(out) < n-1 {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return out
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		out = append(out, s[start:i])
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < len(s) {
		out = append(out, s[i:])
	}
	return out
}

func deriveProcName(cmdLine string) string {
	s := strings.TrimSpace(cmdLine)
	if s == "" {
		return ""
	}
	first := s
	if idx := strings.IndexAny(s, " \t"); idx > 0 {
		first = s[:idx]
	}
	first = strings.TrimLeft(first, "-")
	base := filepath.Base(first)
	if base == "" || base == "." || base == "/" {
		return first
	}
	return base
}

func inspectProcessTable(ctx context.Context) ([]osProcessRow, error) {
	runCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "ps", "-eo", "pid=,ppid=,pcpu=,rss=,etime=,args=")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parsePsOutput(out), nil
}

func parseLsofPorts(raw []byte) map[int][]int {
	seen := map[int]map[int]struct{}{}
	curPID := 0
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := sc.Text()
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			if pid, err := strconv.Atoi(strings.TrimSpace(line[1:])); err == nil && pid > 0 {
				curPID = pid
			} else {
				curPID = 0
			}
		case 'n':
			if curPID <= 0 {
				continue
			}
			addr := strings.TrimSpace(line[1:])
			// e.g. "*:5173", "127.0.0.1:4311", "[::1]:3000"
			if idx := strings.LastIndexByte(addr, ':'); idx >= 0 && idx+1 < len(addr) {
				portStr := addr[idx+1:]
				if space := strings.IndexAny(portStr, " \t("); space >= 0 {
					portStr = portStr[:space]
				}
				if port, err := strconv.Atoi(portStr); err == nil && port > 0 && port <= 65535 {
					if seen[curPID] == nil {
						seen[curPID] = map[int]struct{}{}
					}
					seen[curPID][port] = struct{}{}
				}
			}
		}
	}
	out := make(map[int][]int, len(seen))
	for pid, set := range seen {
		ports := make([]int, 0, len(set))
		for p := range set {
			ports = append(ports, p)
		}
		sort.Ints(ports)
		out[pid] = ports
	}
	return out
}

func inspectListeningPorts(ctx context.Context, pids []int) map[int][]int {
	if len(pids) == 0 {
		return nil
	}
	if _, err := exec.LookPath("lsof"); err != nil {
		return nil
	}
	parts := make([]string, 0, len(pids))
	for _, p := range pids {
		if p > 0 {
			parts = append(parts, strconv.Itoa(p))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "lsof", "-nP", "-a", "-iTCP", "-sTCP:LISTEN", "-F", "pn", "-p", strings.Join(parts, ","))
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	return parseLsofPorts(out)
}

func terminatePID(pid int, force bool) error {
	if pid <= 1 {
		return errors.New("无效的进程 ID")
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
