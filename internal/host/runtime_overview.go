package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

type sidecarRuntimeStatus struct {
	PID       int                     `json:"pid"`
	StartedAt int64                   `json:"startedAt"`
	Adapters  []sidecarRuntimeAdapter `json:"adapters"`
}

type sidecarRuntimeAdapter struct {
	Key         string   `json:"key"`
	AgentID     string   `json:"agentId"`
	Cwd         string   `json:"cwd"`
	Command     string   `json:"command"`
	PID         int      `json:"pid"`
	StartedAt   int64    `json:"startedAt"`
	Users       int      `json:"users"`
	Idle        bool     `json:"idle"`
	SessionKeys []string `json:"sessionKeys"`
}

type winProcessJSONEntry struct {
	ProcessId       int    `json:"ProcessId"`
	ParentProcessId int    `json:"ParentProcessId"`
	Name            string `json:"Name"`
	CommandLine     string `json:"CommandLine"`
	WorkingSetSize  int64  `json:"WorkingSetSize"`
	StartUnix       int64  `json:"StartUnix"`
}

// parseWindowsProcessJSON parses UTF-8 JSON emitted by Get-CimInstance
// Win32_Process (array or single object, with optional UTF-8 BOM) into
// osProcessRow entries with StartedAtUnix and ElapsedSec populated.
func parseWindowsProcessJSON(raw []byte, nowUnix int64) ([]osProcessRow, error) {
	trimmed := strings.TrimSpace(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})))
	if trimmed == "" {
		return nil, errors.New("进程列表输出为空")
	}
	var entries []winProcessJSONEntry
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
			return nil, err
		}
	} else if strings.HasPrefix(trimmed, "{") {
		var single winProcessJSONEntry
		if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
			return nil, err
		}
		entries = []winProcessJSONEntry{single}
	} else {
		return nil, errors.New("进程列表输出格式无效")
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
		elapsed := int64(0)
		if e.StartUnix > 0 && nowUnix >= e.StartUnix {
			elapsed = nowUnix - e.StartUnix
		}
		rows = append(rows, osProcessRow{
			PID:           e.ProcessId,
			PPID:          e.ParentProcessId,
			MemoryKB:      e.WorkingSetSize / 1024,
			ElapsedSec:    elapsed,
			StartedAtUnix: e.StartUnix,
			Name:          e.Name,
			Command:       cmdLine,
		})
	}
	return rows, nil
}

// isValidParentChildEdge guards against OS PID reuse (especially on Windows,
// where ParentProcessId is not rewritten when a parent exits): when both
// timestamps are known, a parent cannot have started strictly after its child
// (allowing a small 2s tolerance for rounding/clock jitter).
func isValidParentChildEdge(parent, child osProcessRow) bool {
	if parent.StartedAtUnix > 0 && child.StartedAtUnix > 0 && parent.StartedAtUnix > child.StartedAtUnix+2 {
		return false
	}
	return true
}

func (h *Host) listActiveInstalls() []string {
	h.installMu.Lock()
	defer h.installMu.Unlock()
	if len(h.installs) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.installs))
	for k := range h.installs {
		if k == "" {
			out = append(out, "batch")
		} else {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (h *Host) listActiveBtwThreads() []RuntimeBtwThread {
	h.btwMu.Lock()
	pairs := make([][2]string, 0, len(h.btwByParent))
	for parentID, btwID := range h.btwByParent {
		pairs = append(pairs, [2]string{parentID, btwID})
	}
	h.btwMu.Unlock()
	if len(pairs) == 0 {
		return nil
	}
	out := make([]RuntimeBtwThread, 0, len(pairs))
	for _, pair := range pairs {
		parentID, btwID := pair[0], pair[1]
		st := h.liveState(btwID)
		agentID := ""
		if m, ok := h.store.meta(btwID); ok {
			agentID = m.AgentID
		} else if pm, ok := h.store.meta(parentID); ok {
			agentID = pm.AgentID
		}
		out = append(out, RuntimeBtwThread{
			ID:       btwID,
			ParentID: parentID,
			Status:   st.Status,
			AgentID:  agentID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ParentID < out[j].ParentID })
	return out
}

func (h *Host) listActiveJobs() []RuntimeJobSummary {
	if h.scheduler == nil {
		return nil
	}
	jobs := h.scheduler.listJobs("")
	var out []RuntimeJobSummary
	for _, j := range jobs {
		if j.LastStatus != "running" {
			continue
		}
		out = append(out, RuntimeJobSummary{
			JobID:          j.ID,
			Name:           j.Name,
			BotID:          j.BotID,
			ConversationID: j.LastConversationID,
			StartedAt:      j.LastRunAt,
		})
	}
	return out
}

func isInternalRuntimeProcess(row osProcessRow) bool {
	cmd := strings.ToLower(row.Command)
	if strings.Contains(cmd, "--space-mcp") {
		return true
	}
	name := strings.ToLower(row.Name)
	switch name {
	case "ps", "lsof", "ss", "netstat", "netstat.exe":
		return true
	}
	if strings.Contains(cmd, "win32_process") && strings.Contains(name, "powershell") {
		return true
	}
	return false
}

// buildManagedProcesses extracts all descendant processes under the given managed
// roots (sidecar, adapters, terminals) and attaches CPU/memory/elapsed metrics to
// adapters and sidecar from the same OS process table snapshot.
func buildManagedProcesses(
	rows []osProcessRow,
	sidecarPID int,
	adapters []RuntimeAdapter,
	terminals []RuntimeTerminal,
	selfPID int,
) ([]RuntimeProcess, int64, float64) {
	return buildManagedProcessesWithOptions(rows, sidecarPID, adapters, terminals, selfPID, true)
}

func buildManagedProcessesWithOptions(
	rows []osProcessRow,
	sidecarPID int,
	adapters []RuntimeAdapter,
	terminals []RuntimeTerminal,
	selfPID int,
	includeSidecarChildren bool,
) ([]RuntimeProcess, int64, float64) {
	if len(rows) == 0 {
		return []RuntimeProcess{}, 0, 0
	}
	byPID := make(map[int]osProcessRow, len(rows))
	for _, r := range rows {
		byPID[r.PID] = r
	}
	children := make(map[int][]int, len(rows))
	for _, r := range rows {
		if parent, ok := byPID[r.PPID]; ok && !isValidParentChildEdge(parent, r) {
			continue
		}
		children[r.PPID] = append(children[r.PPID], r.PID)
	}

	var sidecarMem int64
	var sidecarCPU float64
	if sidecarPID > 0 {
		if r, ok := byPID[sidecarPID]; ok {
			sidecarMem = r.MemoryKB
			sidecarCPU = r.CPUPercent
		}
	}

	adapterByPID := make(map[int]int, len(adapters))
	for i := range adapters {
		pid := adapters[i].PID
		if pid <= 0 {
			continue
		}
		adapterByPID[pid] = i
		if r, ok := byPID[pid]; ok {
			adapters[i].CPUPercent = r.CPUPercent
			adapters[i].MemoryKB = r.MemoryKB
			adapters[i].ElapsedSec = r.ElapsedSec
		}
	}

	termByPID := make(map[int]RuntimeTerminal, len(terminals))
	for _, term := range terminals {
		if term.PID > 0 && !term.Closed {
			termByPID[term.PID] = term
		}
	}

	type queueItem struct {
		pid        int
		ownerKind  string
		ownerID    string
		sessionKey string
	}

	visited := map[int]bool{}
	queue := make([]queueItem, 0, 32)
	pushChildren := func(rootPID int, ownerKind, ownerID, sessionKey string) {
		if rootPID <= 0 {
			return
		}
		for _, child := range children[rootPID] {
			if child == selfPID || visited[child] {
				continue
			}
			// Do not steal a known adapter root into generic sidecar children;
			// adapter roots are traversed first so their descendants stay attributed
			// to that adapter.
			if ownerKind == "sidecar" {
				if _, isAdapter := adapterByPID[child]; isAdapter {
					continue
				}
			}
			visited[child] = true
			queue = append(queue, queueItem{
				pid:        child,
				ownerKind:  ownerKind,
				ownerID:    ownerID,
				sessionKey: sessionKey,
			})
		}
	}

	// 1) Traverse adapter subtrees first for most-specific attribution.
	for i := range adapters {
		a := adapters[i]
		if a.PID <= 0 {
			continue
		}
		visited[a.PID] = true
		sessKey := ""
		if len(a.SessionKeys) == 1 {
			sessKey = a.SessionKeys[0]
		}
		pushChildren(a.PID, "adapter", a.Key, sessKey)
	}

	// 2) Traverse terminal subtrees.
	for _, term := range terminals {
		if term.PID <= 0 || term.Closed {
			continue
		}
		visited[term.PID] = true
		pushChildren(term.PID, "terminal", term.ID, "")
	}

	// 3) Traverse remaining sidecar descendants (e.g. MCP bridge helpers or uncached probes).
	// When sidecar runtime_status failed, skip generic sidecar children so live
	// adapter roots are never exposed as ordinary killable processes.
	if sidecarPID > 0 && includeSidecarChildren {
		visited[sidecarPID] = true
		pushChildren(sidecarPID, "sidecar", "sidecar", "")
	}

	out := make([]RuntimeProcess, 0, len(queue))
	for head := 0; head < len(queue); head++ {
		item := queue[head]
		row, ok := byPID[item.pid]
		if !ok {
			continue
		}
		out = append(out, RuntimeProcess{
			PID:        row.PID,
			PPID:       row.PPID,
			OwnerKind:  item.ownerKind,
			OwnerID:    item.ownerID,
			SessionKey: item.sessionKey,
			Name:       row.Name,
			Command:    row.Command,
			CPUPercent: row.CPUPercent,
			MemoryKB:   row.MemoryKB,
			ElapsedSec: row.ElapsedSec,
			Internal:   isInternalRuntimeProcess(row),
		})
		for _, child := range children[item.pid] {
			if child == selfPID || visited[child] {
				continue
			}
			visited[child] = true
			queue = append(queue, queueItem{
				pid:        child,
				ownerKind:  item.ownerKind,
				ownerID:    item.ownerID,
				sessionKey: item.sessionKey,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Internal != out[j].Internal {
			return !out[i].Internal
		}
		if out[i].OwnerKind != out[j].OwnerKind {
			return out[i].OwnerKind < out[j].OwnerKind
		}
		return out[i].PID < out[j].PID
	})
	return out, sidecarMem, sidecarCPU
}

func (h *Host) runtimeOverview(ctx context.Context) (RuntimeOverview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res := RuntimeOverview{
		CapturedAt:     now(),
		Adapters:       []RuntimeAdapter{},
		Terminals:      h.listTerms(),
		Processes:      []RuntimeProcess{},
		BtwThreads:     h.listActiveBtwThreads(),
		ActiveInstalls: h.listActiveInstalls(),
		ActiveJobs:     h.listActiveJobs(),
	}

	sc := h.aliveSidecar()
	sidecarStatusOK := true
	if sc != nil {
		res.SidecarAlive = true
		if sc.cmd != nil && sc.cmd.Process != nil {
			res.SidecarPID = sc.cmd.Process.Pid
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var status sidecarRuntimeStatus
		err := sc.call(rpcCtx, "runtime_status", map[string]any{}, &status)
		cancel()
		if err != nil {
			sidecarStatusOK = false
			res.Warnings = append(res.Warnings, fmt.Sprintf("Sidecar 适配器状态采集失败：%v", err))
		} else {
			if status.PID > 0 {
				res.SidecarPID = status.PID
			}
			res.Adapters = make([]RuntimeAdapter, 0, len(status.Adapters))
			for _, a := range status.Adapters {
				name := a.AgentID
				if info, ok := h.agent(a.AgentID); ok && strings.TrimSpace(info.Name) != "" {
					name = info.Name
				}
				keys := a.SessionKeys
				if keys == nil {
					keys = []string{}
				}
				res.Adapters = append(res.Adapters, RuntimeAdapter{
					Key:         a.Key,
					AgentID:     a.AgentID,
					AgentName:   name,
					Cwd:         a.Cwd,
					Command:     a.Command,
					PID:         a.PID,
					StartedAt:   a.StartedAt,
					Users:       a.Users,
					Idle:        a.Idle,
					SessionKeys: keys,
				})
			}
		}
	}

	hasRoots := res.SidecarPID > 0 || len(res.Adapters) > 0 || len(res.Terminals) > 0
	if !hasRoots {
		return res, nil
	}

	rows, err := inspectProcessTable(ctx)
	if err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("受管进程表采集失败（可能超时或受限）：%v", err))
		return res, nil
	}
	if len(rows) == 0 {
		return res, nil
	}

	procs, sidecarMem, sidecarCPU := buildManagedProcessesWithOptions(rows, res.SidecarPID, res.Adapters, res.Terminals, os.Getpid(), sidecarStatusOK)
	res.SidecarMemory = sidecarMem
	res.SidecarCPU = sidecarCPU
	res.Processes = procs

	// Probe listening ports only for managed non-internal processes and adapter PIDs.
	portPIDs := make([]int, 0, len(procs)+len(res.Adapters))
	seenPID := map[int]bool{}
	for _, p := range procs {
		if p.PID > 0 && !p.Internal && !seenPID[p.PID] {
			seenPID[p.PID] = true
			portPIDs = append(portPIDs, p.PID)
		}
	}
	for _, a := range res.Adapters {
		if a.PID > 0 && !seenPID[a.PID] {
			seenPID[a.PID] = true
			portPIDs = append(portPIDs, a.PID)
		}
	}
	if len(portPIDs) > 0 {
		if portMap := h.cachedListeningPorts(ctx, portPIDs); len(portMap) > 0 {
			for i := range res.Processes {
				if ports := portMap[res.Processes[i].PID]; len(ports) > 0 {
					res.Processes[i].Ports = ports
				}
			}
			for i := range res.Adapters {
				if ports := portMap[res.Adapters[i].PID]; len(ports) > 0 {
					res.Adapters[i].Ports = ports
				}
			}
		}
	}

	return res, nil
}

const runtimePortCacheTTL = 3 * time.Second

func (h *Host) cachedListeningPorts(ctx context.Context, pids []int) map[int][]int {
	if len(pids) == 0 {
		return nil
	}
	nowTime := time.Now()
	h.portCacheMu.Lock()
	if h.portCache != nil && nowTime.Sub(h.portCacheAt) < runtimePortCacheTTL {
		cached := make(map[int][]int, len(pids))
		for _, pid := range pids {
			if ports := h.portCache[pid]; len(ports) > 0 {
				cached[pid] = append([]int(nil), ports...)
			}
		}
		h.portCacheMu.Unlock()
		return cached
	}
	h.portCacheMu.Unlock()

	fresh := inspectListeningPorts(ctx, pids)
	h.portCacheMu.Lock()
	if fresh == nil {
		h.portCache = map[int][]int{}
	} else {
		h.portCache = make(map[int][]int, len(fresh))
		for pid, ports := range fresh {
			h.portCache[pid] = append([]int(nil), ports...)
		}
	}
	h.portCacheAt = time.Now()
	h.portCacheMu.Unlock()
	return fresh
}

// parseNetstatListeningPorts parses `netstat -ano` output (Windows, IPv4 + IPv6)
// and filters results to TCP LISTENING rows in the requested PID set.
func parseNetstatListeningPorts(raw []byte, wantPIDs map[int]bool) map[int][]int {
	seen := map[int]map[int]struct{}{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		// Expected: TCP  0.0.0.0:5173  0.0.0.0:0  LISTENING  12345
		if len(fields) < 5 {
			continue
		}
		if !strings.EqualFold(fields[0], "TCP") || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		pid := 0
		for _, ch := range fields[4] {
			if ch < '0' || ch > '9' {
				pid = -1
				break
			}
			pid = pid*10 + int(ch-'0')
		}
		if pid <= 0 || (len(wantPIDs) > 0 && !wantPIDs[pid]) {
			continue
		}
		addr := fields[1]
		idx := strings.LastIndexByte(addr, ':')
		if idx < 0 || idx+1 >= len(addr) {
			continue
		}
		port := 0
		for _, ch := range addr[idx+1:] {
			if ch < '0' || ch > '9' {
				port = -1
				break
			}
			port = port*10 + int(ch-'0')
		}
		if port <= 0 || port > 65535 {
			continue
		}
		if seen[pid] == nil {
			seen[pid] = map[int]struct{}{}
		}
		seen[pid][port] = struct{}{}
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

// isManagedDescendantPID checks that targetPID is strictly a valid descendant of
// the host's alive sidecar or built-in terminals, rejecting host self, sidecar
// itself, adapter roots, terminal roots, unrelated OS processes, and false links
// caused by PID reuse (parent StartedAtUnix > child StartedAtUnix + 2).
func isManagedDescendantPID(rows []osProcessRow, targetPID int, sidecarPID int, termPIDs []int, selfPID int) bool {
	return isManagedDescendantPIDWithProtected(rows, targetPID, sidecarPID, nil, termPIDs, selfPID)
}

func isManagedDescendantPIDWithProtected(rows []osProcessRow, targetPID int, sidecarPID int, adapterPIDs []int, termPIDs []int, selfPID int) bool {
	if targetPID <= 1 || targetPID == selfPID || targetPID == sidecarPID {
		return false
	}
	for _, ap := range adapterPIDs {
		if ap > 0 && targetPID == ap {
			return false
		}
	}
	byPID := make(map[int]osProcessRow, len(rows))
	for _, r := range rows {
		byPID[r.PID] = r
	}
	curRow, exists := byPID[targetPID]
	if !exists {
		return false
	}
	roots := map[int]bool{}
	if sidecarPID > 0 {
		roots[sidecarPID] = true
	}
	for _, p := range termPIDs {
		if p > 0 {
			roots[p] = true
		}
	}
	if len(roots) == 0 {
		return false
	}
	for depth := 0; depth < 64; depth++ {
		ppid := curRow.PPID
		if ppid <= 0 || ppid == curRow.PID {
			return false
		}
		parentRow, hasParent := byPID[ppid]
		if hasParent && !isValidParentChildEdge(parentRow, curRow) {
			return false
		}
		if roots[ppid] {
			return true
		}
		if !hasParent {
			return false
		}
		curRow = parentRow
	}
	return false
}

// collectDescendantPIDs returns valid descendants of targetPID followed by
// targetPID itself (deepest descendants first) while respecting creation-time
// edges and skipping protected PIDs (host, sidecar, adapter roots, terminals).
func collectDescendantPIDs(rows []osProcessRow, targetPID int, protected map[int]bool) []int {
	if targetPID <= 1 {
		return nil
	}
	byPID := make(map[int]osProcessRow, len(rows))
	for _, r := range rows {
		byPID[r.PID] = r
	}
	children := make(map[int][]int, len(rows))
	for _, r := range rows {
		if parent, ok := byPID[r.PPID]; ok && !isValidParentChildEdge(parent, r) {
			continue
		}
		children[r.PPID] = append(children[r.PPID], r.PID)
	}
	visited := map[int]bool{targetPID: true}
	bfs := []int{targetPID}
	for i := 0; i < len(bfs); i++ {
		p := bfs[i]
		for _, ch := range children[p] {
			if ch <= 1 || visited[ch] || protected[ch] {
				continue
			}
			visited[ch] = true
			bfs = append(bfs, ch)
		}
	}
	// Reverse BFS order so grandchildren/children are signaled before their wrapper parent.
	out := make([]int, len(bfs))
	for i := range bfs {
		out[i] = bfs[len(bfs)-1-i]
	}
	return out
}

func validateKillTarget(
	rows []osProcessRow,
	pid int,
	sidecarPID int,
	adapterPIDs []int,
	termPIDs []int,
	selfPID int,
	adapterStatusUnavailable bool,
	expectedCommand string,
) error {
	if pid <= 1 || pid == selfPID {
		return errors.New("拒绝终止无效或受保护的进程")
	}
	for _, ap := range adapterPIDs {
		if ap > 0 && pid == ap {
			return errors.New("不能直接终止共享适配器根进程，请先停止对应会话或使用「回收空闲」")
		}
	}
	if adapterStatusUnavailable {
		// Still allow terminating built-in terminal children even if sidecar RPC
		// timed out, but never allow killing anything in the sidecar subtree when
		// live adapter root PIDs could not be verified.
		if !isManagedDescendantPIDWithProtected(rows, pid, 0, nil, termPIDs, selfPID) {
			if sidecarPID <= 0 || isManagedDescendantPIDWithProtected(rows, pid, sidecarPID, nil, nil, selfPID) {
				return errors.New("无法确认适配器状态，已拒绝终止操作，请稍后重试")
			}
			return errors.New("只能终止由当前工作台派生的子进程")
		}
	} else if !isManagedDescendantPIDWithProtected(rows, pid, sidecarPID, adapterPIDs, termPIDs, selfPID) {
		return errors.New("只能终止由当前工作台派生的子进程")
	}
	if wantCmd := strings.TrimSpace(expectedCommand); wantCmd != "" {
		matched := false
		for _, r := range rows {
			if r.PID == pid {
				matched = strings.TrimSpace(r.Command) == wantCmd
				break
			}
		}
		if !matched {
			return errors.New("目标进程已变更或 PID 已被复用，请刷新运行总览后重试")
		}
	}
	return nil
}

func (h *Host) killRuntimeProcess(ctx context.Context, pid int, force bool, expectedCommand string) error {
	if pid <= 1 || pid == os.Getpid() {
		return errors.New("拒绝终止无效或受保护的进程")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sidecarPID := 0
	var adapterPIDs []int
	adapterStatusUnavailable := false
	if sc := h.aliveSidecar(); sc != nil {
		if sc.cmd != nil && sc.cmd.Process != nil {
			sidecarPID = sc.cmd.Process.Pid
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		var status sidecarRuntimeStatus
		if err := sc.call(rpcCtx, "runtime_status", map[string]any{}, &status); err != nil {
			adapterStatusUnavailable = true
		} else {
			if status.PID > 0 {
				sidecarPID = status.PID
			}
			for _, a := range status.Adapters {
				if a.PID > 0 {
					adapterPIDs = append(adapterPIDs, a.PID)
				}
			}
		}
		cancel()
	}
	terms := h.listTerms()
	termPIDs := make([]int, 0, len(terms))
	for _, t := range terms {
		if t.PID > 0 && !t.Closed {
			termPIDs = append(termPIDs, t.PID)
		}
	}
	rows, err := inspectProcessTable(ctx)
	if err != nil {
		return errors.New("无法校验进程归属，已拒绝终止操作")
	}
	if err := validateKillTarget(rows, pid, sidecarPID, adapterPIDs, termPIDs, os.Getpid(), adapterStatusUnavailable, expectedCommand); err != nil {
		return err
	}
	protected := map[int]bool{os.Getpid(): true}
	if sidecarPID > 0 {
		protected[sidecarPID] = true
	}
	for _, ap := range adapterPIDs {
		protected[ap] = true
	}
	for _, tp := range termPIDs {
		protected[tp] = true
	}
	treePIDs := collectDescendantPIDs(rows, pid, protected)
	return terminatePIDTree(treePIDs, force)
}

func (h *Host) reclaimIdleAdapter(ctx context.Context, adapterKey string) error {
	key := strings.TrimSpace(adapterKey)
	if key == "" {
		return errors.New("adapterKey 不能为空")
	}
	sc := h.aliveSidecar()
	if sc == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return sc.call(rpcCtx, "reclaim_adapter", map[string]any{"key": key}, nil)
}
