package host

import (
	"context"
	"errors"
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
	cmd := row.Command
	if strings.Contains(cmd, "--space-mcp") {
		return true
	}
	if row.Name == "ps" || row.Name == "lsof" {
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
	if len(rows) == 0 {
		return []RuntimeProcess{}, 0, 0
	}
	byPID := make(map[int]osProcessRow, len(rows))
	children := make(map[int][]int, len(rows))
	for _, r := range rows {
		byPID[r.PID] = r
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
	if sidecarPID > 0 {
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
	if sc != nil {
		res.SidecarAlive = true
		if sc.cmd != nil && sc.cmd.Process != nil {
			res.SidecarPID = sc.cmd.Process.Pid
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var status sidecarRuntimeStatus
		err := sc.call(rpcCtx, "runtime_status", map[string]any{}, &status)
		cancel()
		if err == nil {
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
	if err != nil || len(rows) == 0 {
		return res, nil
	}

	procs, sidecarMem, sidecarCPU := buildManagedProcesses(rows, res.SidecarPID, res.Adapters, res.Terminals, os.Getpid())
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

// parseNetstatListeningPorts parses `netstat -ano -p tcp` output (Windows)
// and filters results to the requested PID set.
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

// isManagedDescendantPID checks that targetPID is strictly a descendant of the
// host's alive sidecar or built-in terminals, never the host itself, sidecar
// itself, or an unrelated OS process.
func isManagedDescendantPID(rows []osProcessRow, targetPID int, sidecarPID int, termPIDs []int, selfPID int) bool {
	if targetPID <= 1 || targetPID == selfPID || targetPID == sidecarPID {
		return false
	}
	parentByPID := make(map[int]int, len(rows))
	for _, r := range rows {
		parentByPID[r.PID] = r.PPID
	}
	if _, exists := parentByPID[targetPID]; !exists {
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
	cur := targetPID
	for depth := 0; depth < 64; depth++ {
		ppid, ok := parentByPID[cur]
		if !ok || ppid <= 0 || ppid == cur {
			return false
		}
		if roots[ppid] {
			return true
		}
		cur = ppid
	}
	return false
}

func (h *Host) killRuntimeProcess(ctx context.Context, pid int, force bool) error {
	if pid <= 1 || pid == os.Getpid() {
		return errors.New("拒绝终止无效或受保护的进程")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sidecarPID := 0
	if sc := h.aliveSidecar(); sc != nil && sc.cmd != nil && sc.cmd.Process != nil {
		sidecarPID = sc.cmd.Process.Pid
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
	if !isManagedDescendantPID(rows, pid, sidecarPID, termPIDs, os.Getpid()) {
		return errors.New("只能终止由当前工作台派生的子进程")
	}
	return terminatePID(pid, force)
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
