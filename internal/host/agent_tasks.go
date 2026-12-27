package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	agentTasksFileName = "agent_tasks.json"

	taskStateQueued            = "queued"
	taskStateRunning           = "running"
	taskStateWaitingPermission = "waiting_permission"
	taskStateSucceeded         = "succeeded"
	taskStateFailed            = "failed"
	taskStateCancelled         = "cancelled"

	maxTaskFinalTextBytes  = 32 * 1024
	maxTaskChangedFiles    = 200
	maxTaskPendingRequests = 10
	maxTaskPermDetailBytes = 4096
	defaultTaskWaitSeconds = 30
	maxTaskWaitSeconds     = 60
	defaultTaskListLimit   = 50
	maxTaskListLimit       = 200
	taskSubmitRateWindow   = time.Minute
	maxPersistedTasks      = 500
)

type agentTaskRecord struct {
	TaskID                string                  `json:"taskId"`
	CredentialID          string                  `json:"credentialId"`
	IdempotencyKey        string                  `json:"idempotencyKey"`
	State                 string                  `json:"state"`
	StopReason            string                  `json:"stopReason,omitempty"`
	ConversationID        string                  `json:"conversationId"`
	AgentID               string                  `json:"agentId"`
	Cwd                   string                  `json:"cwd"`
	Worktree              bool                    `json:"worktree,omitempty"`
	WorktreePath          string                  `json:"worktreePath,omitempty"`
	WorktreeRepo          string                  `json:"worktreeRepo,omitempty"`
	WorktreeBranch        string                  `json:"worktreeBranch,omitempty"`
	WorktreeBase          string                  `json:"worktreeBase,omitempty"`
	SourceTaskID          string                  `json:"sourceTaskId,omitempty"`
	Prompt                string                  `json:"prompt,omitempty"`
	CreatedAt             int64                   `json:"createdAt"`
	EndedAt               int64                   `json:"endedAt,omitempty"`
	FinalText             string                  `json:"finalText,omitempty"`
	FinalTextTruncated    bool                    `json:"finalTextTruncated,omitempty"`
	ChangedFiles          []string                `json:"changedFiles,omitempty"`
	ChangedFilesTruncated bool                    `json:"changedFilesTruncated,omitempty"`
	ChangedFilesNote      string                  `json:"changedFilesNote,omitempty"`
	PendingRequests       []TaskPendingPermission `json:"pendingRequests,omitempty"`
	Error                 string                  `json:"error,omitempty"`
	Revision              uint64                  `json:"revision"`
}

type agentTasksDiskFile struct {
	Tasks []agentTaskRecord `json:"tasks"`
}

type submitInflight struct {
	done chan struct{}
	snap TaskSnapshot
	err  error
}

type permResolutionState struct {
	inFlight          bool
	resolved          bool
	effectiveOptionID string
	resolvedBy        string
	done              chan struct{}
}

// TaskStore persists and orchestrates external Agent gateway tasks (RFC 0003).
type TaskStore struct {
	h    *Host
	path string

	mu          sync.Mutex
	tasks       map[string]*agentTaskRecord
	byConv      map[string]string
	byIdemp     map[string]string
	inflight    map[string]*submitInflight
	submitTimes map[string][]time.Time
	waiters     map[string]map[chan struct{}]struct{}
	permStates  map[string]*permResolutionState

	// saveMu serializes disk writes outside ts.mu so fs I/O never blocks readers/waiters.
	saveMu sync.Mutex

	startTaskHook func(taskID, convID, prompt, contSummary string)
	permRPCHook   func(ctx context.Context, convID, requestID, optionID string) error
	// Optional test hook invoked during submitNew after placeholder reservation
	// and before finalizing registration (for race/revocation tests).
	beforeFinalizeHook func(taskID string)
}

func newTaskStore(h *Host) *TaskStore {
	ts := &TaskStore{
		h:           h,
		path:        filepath.Join(h.opts.DataDir, agentTasksFileName),
		tasks:       map[string]*agentTaskRecord{},
		byConv:      map[string]string{},
		byIdemp:     map[string]string{},
		inflight:    map[string]*submitInflight{},
		submitTimes: map[string][]time.Time{},
		waiters:     map[string]map[chan struct{}]struct{}{},
		permStates:  map[string]*permResolutionState{},
	}
	ts.loadAndConvergeOnStartup()
	if h != nil {
		h.isExternalTaskNonTerminal = ts.IsNonTerminal
		if h.agentAccess != nil {
			h.agentAccess.SetLifecycleHooks(
				func() { ts.CancelAllActive("外部 Agent 接入已关闭或全部凭证已吊销") },
				func(credID string) { ts.CancelByCredential(credID, "该 Agent 凭证已被吊销或过期") },
			)
		}
	}
	return ts
}

func isTaskTerminal(state string) bool {
	switch state {
	case taskStateSucceeded, taskStateFailed, taskStateCancelled:
		return true
	default:
		return false
	}
}

func idempMapKey(credentialID, key string) string {
	return credentialID + "\x00" + key
}

func permMapKey(convID, requestID string) string {
	return convID + "\x00" + requestID
}

func (ts *TaskStore) loadAndConvergeOnStartup() {
	raw, err := os.ReadFile(ts.path)
	if err != nil {
		return
	}
	var df agentTasksDiskFile
	if err := json.Unmarshal(raw, &df); err != nil {
		return
	}
	changed := false
	nowMs := now()
	for _, rec := range df.Tasks {
		if strings.TrimSpace(rec.TaskID) == "" {
			continue
		}
		cp := rec
		if !isTaskTerminal(cp.State) {
			cp.State = taskStateFailed
			cp.EndedAt = nowMs
			cp.PendingRequests = nil
			if cp.Error == "" {
				cp.Error = "Vane 已重启，未完成任务已终止"
			}
			cp.Revision++
			changed = true
		}
		ts.tasks[cp.TaskID] = &cp
		if cp.ConversationID != "" {
			ts.byConv[cp.ConversationID] = cp.TaskID
		}
		if cp.CredentialID != "" && cp.IdempotencyKey != "" {
			ts.byIdemp[idempMapKey(cp.CredentialID, cp.IdempotencyKey)] = cp.TaskID
		}
	}
	if changed {
		list := ts.pruneAndCollectLocked()
		ts.writeDiskSnapshot(list)
	}
}

// pruneAndCollectLocked bounds in-memory and on-disk task history to
// maxPersistedTasks (retaining all active tasks plus the most recent terminal
// ones) and cleans up orphaned index/permission maps.
func (ts *TaskStore) pruneAndCollectLocked() []agentTaskRecord {
	list := make([]agentTaskRecord, 0, len(ts.tasks))
	for _, r := range ts.tasks {
		if r != nil {
			list = append(list, *r)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt != list[j].CreatedAt {
			return list[i].CreatedAt > list[j].CreatedAt
		}
		return list[i].TaskID < list[j].TaskID
	})
	if len(list) > maxPersistedTasks {
		kept := make([]agentTaskRecord, 0, maxPersistedTasks)
		keptIDs := make(map[string]bool, maxPersistedTasks)
		for _, r := range list {
			if !isTaskTerminal(r.State) || len(kept) < maxPersistedTasks {
				kept = append(kept, r)
				keptIDs[r.TaskID] = true
			}
		}
		for id, rec := range ts.tasks {
			if keptIDs[id] {
				continue
			}
			delete(ts.tasks, id)
			if rec != nil {
				if rec.ConversationID != "" {
					delete(ts.byConv, rec.ConversationID)
					prefix := rec.ConversationID + "\x00"
					for pk := range ts.permStates {
						if strings.HasPrefix(pk, prefix) {
							delete(ts.permStates, pk)
						}
					}
				}
				if rec.CredentialID != "" && rec.IdempotencyKey != "" {
					delete(ts.byIdemp, idempMapKey(rec.CredentialID, rec.IdempotencyKey))
				}
			}
		}
		list = kept
	}
	return list
}

func (ts *TaskStore) writeDiskSnapshot(list []agentTaskRecord) {
	b, err := json.MarshalIndent(agentTasksDiskFile{Tasks: list}, "", "  ")
	if err != nil {
		logf("agent_tasks marshal failed: %v", err)
		return
	}
	ts.saveMu.Lock()
	defer ts.saveMu.Unlock()
	_ = os.MkdirAll(filepath.Dir(ts.path), 0o755)
	if err := writeAtomicMode(ts.path, b, 0o600); err != nil {
		logf("agent_tasks write failed: %v", err)
	}
}

func (ts *TaskStore) notifyWaitersLocked(taskID string) {
	ws := ts.waiters[taskID]
	if len(ws) == 0 {
		return
	}
	for ch := range ws {
		close(ch)
	}
	delete(ts.waiters, taskID)
}

func snapshotOf(rec *agentTaskRecord) TaskSnapshot {
	files := append([]string{}, rec.ChangedFiles...)
	if files == nil {
		files = []string{}
	}
	totalPending := len(rec.PendingRequests)
	pendingTrunc := totalPending > maxTaskPendingRequests
	limit := totalPending
	if limit > maxTaskPendingRequests {
		limit = maxTaskPendingRequests
	}
	pending := make([]TaskPendingPermission, 0, limit)
	for i := 0; i < limit; i++ {
		p := rec.PendingRequests[i]
		cp := p
		cp.Options = append([]TaskPermissionOption{}, p.Options...)
		if cp.Options == nil {
			cp.Options = []TaskPermissionOption{}
		}
		pending = append(pending, cp)
	}
	return TaskSnapshot{
		TaskID:                   rec.TaskID,
		State:                    rec.State,
		StopReason:               rec.StopReason,
		ConversationID:           rec.ConversationID,
		AgentID:                  rec.AgentID,
		Cwd:                      rec.Cwd,
		Worktree:                 rec.Worktree,
		WorktreeRepo:             rec.WorktreeRepo,
		WorktreeBranch:           rec.WorktreeBranch,
		WorktreeBase:             rec.WorktreeBase,
		SourceTaskID:             rec.SourceTaskID,
		CreatedAt:                rec.CreatedAt,
		EndedAt:                  rec.EndedAt,
		FinalText:                rec.FinalText,
		FinalTextTruncated:       rec.FinalTextTruncated,
		ChangedFiles:             files,
		ChangedFilesTruncated:    rec.ChangedFilesTruncated,
		ChangedFilesNote:         rec.ChangedFilesNote,
		PendingRequests:          pending,
		PendingRequestsTotal:     totalPending,
		PendingRequestsTruncated: pendingTrunc,
		Error:                    rec.Error,
		Revision:                 rec.Revision,
	}
}

// IsNonTerminal reports whether taskID exists and is not in a terminal state.
func (ts *TaskStore) IsNonTerminal(taskID string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	rec, ok := ts.tasks[taskID]
	return ok && rec != nil && !isTaskTerminal(rec.State)
}

func (ts *TaskStore) isWorktreeBusyLocked(canon string) (string, bool) {
	if canon == "" {
		return "", false
	}
	for _, rec := range ts.tasks {
		if rec == nil || isTaskTerminal(rec.State) {
			continue
		}
		candidate := rec.WorktreePath
		if candidate == "" {
			candidate = rec.Cwd
		}
		if candidate == "" {
			continue
		}
		candCanon, cerr := canonicalDir(candidate)
		if cerr != nil || candCanon == "" {
			candCanon = filepath.Clean(candidate)
		}
		if pathWithinDir(candCanon, canon) && pathWithinDir(canon, candCanon) {
			return rec.TaskID, true
		}
	}
	return "", false
}

// IsWorktreeBusy reports whether any non-terminal external task occupies wtPath.
func (ts *TaskStore) IsWorktreeBusy(wtPath string) (string, bool) {
	canon, err := canonicalDir(wtPath)
	if err != nil || canon == "" {
		canon = filepath.Clean(wtPath)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.isWorktreeBusyLocked(canon)
}

// isWorktreeBusyByNormalSession checks whether any live non-task conversation
// (including forks and AttachWorktree sessions) is actively running or connecting
// in wtPath.
func (h *Host) isWorktreeBusyByNormalSession(wtPath string) (string, bool) {
	canon, err := canonicalDir(wtPath)
	if err != nil || canon == "" {
		canon = filepath.Clean(wtPath)
	}
	h.liveMu.Lock()
	liveIDs := make([]string, 0, len(h.lives))
	for id, l := range h.lives {
		if l != nil && (l.state.Status == "running" || l.state.Status == "connecting" || len(l.pending) > 0) {
			liveIDs = append(liveIDs, id)
		}
	}
	for id, sending := range h.sending {
		if sending {
			liveIDs = append(liveIDs, id)
		}
	}
	h.liveMu.Unlock()

	for _, id := range liveIDs {
		m, ok := h.store.meta(id)
		if !ok || m.TaskID != "" {
			continue
		}
		mc, merr := canonicalDir(m.Cwd)
		if merr != nil || mc == "" {
			mc = filepath.Clean(m.Cwd)
		}
		if pathWithinDir(mc, canon) && pathWithinDir(canon, mc) {
			return m.ID, true
		}
	}
	return "", false
}

// guardWorktreeOccupiedByTask blocks starting a normal conversation turn inside
// a worktree that is currently occupied by a non-terminal external task.
func (h *Host) guardWorktreeOccupiedByTask(id string) error {
	if h.taskStore == nil {
		return nil
	}
	m, ok := h.store.meta(id)
	if !ok || m.TaskID != "" || !m.Worktree || strings.TrimSpace(m.Cwd) == "" {
		return nil
	}
	if taskID, busy := h.taskStore.IsWorktreeBusy(m.Cwd); busy {
		return fmt.Errorf("当前 Worktree 正被外部 Agent 任务（%s）占用，请等待任务结束或先取消后再操作", taskID)
	}
	return nil
}

// --------------------------------------------------------------- Submit

func (ts *TaskStore) Submit(ctx context.Context, caller AgentCaller, req SubmitTaskRequest) (TaskSnapshot, error) {
	if ts.h == nil || ts.h.agentAccess == nil || !ts.h.agentAccess.IsCredentialActive(caller.CredentialID) {
		return TaskSnapshot{}, errors.New("Agent 凭证已失效或外部接入未开启")
	}
	idempKey := strings.TrimSpace(req.IdempotencyKey)
	if idempKey == "" {
		return TaskSnapshot{}, errors.New("idempotencyKey 不能为空")
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return TaskSnapshot{}, errors.New("prompt 不能为空")
	}

	ik := idempMapKey(caller.CredentialID, idempKey)

	// Singleflight deduplication per (CredentialID, IdempotencyKey).
	ts.mu.Lock()
	if existingID, ok := ts.byIdemp[ik]; ok {
		if rec, rok := ts.tasks[existingID]; rok && rec != nil {
			snap := snapshotOf(rec)
			ts.mu.Unlock()
			return snap, nil
		}
	}
	if flight, ok := ts.inflight[ik]; ok {
		ts.mu.Unlock()
		select {
		case <-flight.done:
			return flight.snap, flight.err
		case <-ctx.Done():
			return TaskSnapshot{}, ctx.Err()
		}
	}
	flight := &submitInflight{done: make(chan struct{})}
	ts.inflight[ik] = flight
	ts.mu.Unlock()

	snap, err := ts.submitNew(ctx, caller, req, idempKey, prompt)

	ts.mu.Lock()
	flight.snap = snap
	flight.err = err
	close(flight.done)
	delete(ts.inflight, ik)
	ts.mu.Unlock()
	return snap, err
}

func (ts *TaskStore) submitNew(
	ctx context.Context,
	caller AgentCaller,
	req SubmitTaskRequest,
	idempKey, prompt string,
) (TaskSnapshot, error) {
	pol := ts.h.agentAccess.Policy()
	if err := ValidatePermissionMode(pol.PermissionMode); err != nil {
		return TaskSnapshot{}, err
	}
	if err := ts.h.agentAccess.ValidateAgentAllowed(req.AgentID); err != nil {
		return TaskSnapshot{}, err
	}
	if _, ok := ts.h.agent(req.AgentID); !ok {
		return TaskSnapshot{}, fmt.Errorf("未知的 agent：%s", req.AgentID)
	}

	// Pre-resolve source task & target path before taking the atomic reservation lock.
	var srcTask *agentTaskRecord
	if srcID := strings.TrimSpace(req.SourceTaskID); srcID != "" {
		ts.mu.Lock()
		r, ok := ts.tasks[srcID]
		if !ok || r == nil || r.CredentialID != caller.CredentialID {
			ts.mu.Unlock()
			return TaskSnapshot{}, errors.New("源任务不存在或不属于当前凭证")
		}
		if !isTaskTerminal(r.State) {
			ts.mu.Unlock()
			return TaskSnapshot{}, errors.New("只能引用已结束（succeeded / failed / cancelled）的源任务续跑")
		}
		cp := *r
		srcTask = &cp
		ts.mu.Unlock()
	}

	reuseSourceWT := srcTask != nil && srcTask.Worktree && srcTask.WorktreePath != ""
	var (
		validatedCwd  string
		reserveDir    string
		reserveWTPath string
	)

	if reuseSourceWT {
		// Continuation reusing source task's persisted worktree metadata (RFC 5.4).
		if srcTask.WorktreeRepo != "" {
			if _, err := ts.h.agentAccess.ValidateCwd(srcTask.WorktreeRepo); err != nil {
				return TaskSnapshot{}, fmt.Errorf("源任务工作区仓库已不在白名单内：%w", err)
			}
		}
		if !isDir(srcTask.WorktreePath) {
			return TaskSnapshot{}, fmt.Errorf("worktree_missing: 源任务 worktree 目录已不存在（%s）", srcTask.WorktreePath)
		}
		reserveDir = srcTask.WorktreePath
		reserveWTPath = srcTask.WorktreePath
	} else {
		rawCwd := strings.TrimSpace(req.Cwd)
		if rawCwd == "" && srcTask != nil {
			rawCwd = srcTask.Cwd
		}
		var err error
		validatedCwd, err = ts.h.agentAccess.ValidateCwd(rawCwd)
		if err != nil {
			return TaskSnapshot{}, err
		}
		if req.Worktree {
			// Validate the resolved main git repo root against AllowRoots so
			// worktree: true can NEVER check out files outside AllowRoots.
			mainRepo, rerr := ts.h.resolveMainGitRepo(ctx, validatedCwd)
			if rerr != nil {
				return TaskSnapshot{}, rerr
			}
			if _, verr := ts.h.agentAccess.ValidateCwd(mainRepo); verr != nil {
				return TaskSnapshot{}, fmt.Errorf("worktree 所属主仓库不在白名单范围内，已拒绝：%w", verr)
			}
		} else {
			reserveDir = validatedCwd
		}
	}

	// Atomically verify credential, concurrency cap, submit rate limit, and
	// directory occupancy under ONE lock and immediately register a placeholder
	// queued record so concurrent Submit calls cannot breach quotas or collide
	// on the same directory/worktree.
	taskID := "task_" + newID()
	ik := idempMapKey(caller.CredentialID, idempKey)
	nowTime := time.Now()

	ts.mu.Lock()
	if !ts.h.agentAccess.IsCredentialActive(caller.CredentialID) {
		ts.mu.Unlock()
		return TaskSnapshot{}, errors.New("Agent 凭证已失效或外部接入已关闭")
	}
	activeCount := 0
	for _, r := range ts.tasks {
		if r != nil && r.CredentialID == caller.CredentialID && !isTaskTerminal(r.State) {
			activeCount++
		}
	}
	if activeCount >= pol.MaxConcurrentTasks {
		ts.mu.Unlock()
		return TaskSnapshot{}, fmt.Errorf("当前凭证并发任务数已达上限（%d）", pol.MaxConcurrentTasks)
	}
	cutoff := nowTime.Add(-taskSubmitRateWindow)
	recent := ts.submitTimes[caller.CredentialID][:0]
	for _, t := range ts.submitTimes[caller.CredentialID] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	if len(recent) >= pol.MaxSubmitsPerMinute {
		ts.submitTimes[caller.CredentialID] = recent
		ts.mu.Unlock()
		return TaskSnapshot{}, fmt.Errorf("当前凭证每分钟提交频率已达上限（%d/min）", pol.MaxSubmitsPerMinute)
	}
	if reserveDir != "" {
		canonReserve, cerr := canonicalDir(reserveDir)
		if cerr != nil || canonReserve == "" {
			canonReserve = filepath.Clean(reserveDir)
		}
		if busyTaskID, busy := ts.isWorktreeBusyLocked(canonReserve); busy {
			ts.mu.Unlock()
			return TaskSnapshot{}, fmt.Errorf("目标目录/worktree 正在被运行中任务（%s）占用", busyTaskID)
		}
		if busyConvID, busy := ts.h.isWorktreeBusyByNormalSession(canonReserve); busy {
			ts.mu.Unlock()
			return TaskSnapshot{}, fmt.Errorf("目标目录/worktree 正在被普通会话（%s）占用", busyConvID)
		}
	}

	ts.submitTimes[caller.CredentialID] = append(recent, nowTime)
	placeholder := &agentTaskRecord{
		TaskID:          taskID,
		CredentialID:    caller.CredentialID,
		IdempotencyKey:  idempKey,
		State:           taskStateQueued,
		AgentID:         req.AgentID,
		Cwd:             reserveDir,
		WorktreePath:    reserveWTPath,
		SourceTaskID:    strings.TrimSpace(req.SourceTaskID),
		Prompt:          prompt,
		CreatedAt:       now(),
		ChangedFiles:    []string{},
		PendingRequests: []TaskPendingPermission{},
		Revision:        1,
	}
	ts.tasks[taskID] = placeholder
	ts.byIdemp[ik] = taskID
	beforeHook := ts.beforeFinalizeHook
	ts.mu.Unlock()

	rollbackPlaceholder := func() {
		ts.mu.Lock()
		delete(ts.tasks, taskID)
		if ts.byIdemp[ik] == taskID {
			delete(ts.byIdemp, ik)
		}
		ts.mu.Unlock()
	}

	var (
		convMeta       Meta
		worktreePath   string
		worktreeRepo   string
		worktreeBranch string
		worktreeBase   string
		useWorktree    bool
		finalCwd       string
		contSummary    string
		createdFreshWT bool
	)

	if srcTask != nil {
		events := ts.h.store.transcript(srcTask.ConversationID)
		contSummary = buildTaskContinuationContext(events)
	}

	if reuseSourceWT {
		useWorktree = true
		worktreePath = srcTask.WorktreePath
		worktreeRepo = srcTask.WorktreeRepo
		worktreeBranch = srcTask.WorktreeBranch
		worktreeBase = srcTask.WorktreeBase
		finalCwd = srcTask.WorktreePath

		m, err := ts.h.createOpts(req.AgentID, finalCwd, false, func(mm *Meta) {
			mm.TaskID = taskID
			mm.TaskCredentialID = caller.CredentialID
			mm.Worktree = true
			mm.WorktreeRepo = worktreeRepo
			mm.WorktreeBranch = worktreeBranch
			mm.WorktreeBase = worktreeBase
		})
		if err != nil {
			rollbackPlaceholder()
			return TaskSnapshot{}, err
		}
		convMeta = m
	} else if req.Worktree {
		m, err := ts.h.createWithWorktreeOpts(ctx, req.AgentID, validatedCwd, "", "", false, false, func(mm *Meta) {
			mm.TaskID = taskID
			mm.TaskCredentialID = caller.CredentialID
		})
		if err != nil {
			rollbackPlaceholder()
			return TaskSnapshot{}, err
		}
		convMeta = m
		useWorktree = true
		createdFreshWT = true
		worktreePath = m.Cwd
		worktreeRepo = m.WorktreeRepo
		worktreeBranch = m.WorktreeBranch
		worktreeBase = m.WorktreeBase
		finalCwd = m.Cwd
	} else {
		m, err := ts.h.createOpts(req.AgentID, validatedCwd, false, func(mm *Meta) {
			mm.TaskID = taskID
			mm.TaskCredentialID = caller.CredentialID
		})
		if err != nil {
			rollbackPlaceholder()
			return TaskSnapshot{}, err
		}
		convMeta = m
		finalCwd = validatedCwd
	}

	if beforeHook != nil {
		beforeHook(taskID)
	}

	changedNote := "非 worktree 模式不提供变更文件列表"
	if useWorktree {
		if reuseSourceWT {
			changedNote = "基于 worktree 的累计改动（含已提交与未提交，续跑包含源任务改动）"
		} else {
			changedNote = "基于 worktree 的改动（含已提交与未提交）"
		}
	}

	// Re-check credential active AND placeholder not cancelled under lock before
	// finalizing registration (closes the submit-during-revocation race window).
	ts.mu.Lock()
	rec := ts.tasks[taskID]
	aborted := rec == nil || isTaskTerminal(rec.State) || !ts.h.agentAccess.IsCredentialActive(caller.CredentialID)
	if aborted {
		delete(ts.tasks, taskID)
		if ts.byIdemp[ik] == taskID {
			delete(ts.byIdemp, ik)
		}
		ts.mu.Unlock()
		ts.h.remove(convMeta.ID)
		if createdFreshWT && worktreeRepo != "" && worktreePath != "" {
			_, _ = ts.h.runGit(context.Background(), worktreeRepo, "worktree", "remove", "--force", worktreePath)
		}
		return TaskSnapshot{}, errors.New("提交过程中凭证已被吊销或外部接入已关闭，已中止任务")
	}

	rec.ConversationID = convMeta.ID
	rec.Cwd = finalCwd
	rec.Worktree = useWorktree
	rec.WorktreePath = worktreePath
	rec.WorktreeRepo = worktreeRepo
	rec.WorktreeBranch = worktreeBranch
	rec.WorktreeBase = worktreeBase
	rec.ChangedFilesNote = changedNote
	ts.byConv[convMeta.ID] = taskID
	diskList := ts.pruneAndCollectLocked()
	snap := snapshotOf(rec)
	hook := ts.startTaskHook
	ts.mu.Unlock()

	ts.writeDiskSnapshot(diskList)

	if hook != nil {
		hook(taskID, convMeta.ID, prompt, contSummary)
	} else {
		go ts.runTask(taskID, convMeta.ID, prompt, contSummary)
	}
	return snap, nil
}

// --------------------------------------------------------------- Execution & Mode Guard

// exactInteractivePermissionModes enumerates the ONLY exact mode / permission
// config values recognized as requiring per-action user/gateway approval under
// passthrough mode. Substring matching is intentionally avoided so values like
// "agent-full-access", "full-access", "acceptEdits", or unknown modes are
// unconditionally rejected both at startup and on runtime mode_update.
var exactInteractivePermissionModes = map[string]bool{
	"default":     true,
	"ask":         true,
	"supervised":  true,
	"standard":    true,
	"manual":      true,
	"normal":      true,
	"safe":        true,
	"confirm":     true,
	"prompt":      true,
	"interactive": true,
	"on-request":  true,
	"on_request":  true,
	"on-failure":  true,
	"on_failure":  true,
	"untrusted":   true,
	"suggest":     true,
	"read-only":   true,
	"read_only":   true,
	"readonly":    true,
	"code":        true,
	"architect":   true,
	"chat":        true,
}

func isRecognizedInteractiveModeID(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return true
	}
	return exactInteractivePermissionModes[low]
}

func isPermissionConfigOption(opt map[string]any) bool {
	cat, _ := opt["category"].(string)
	id, _ := opt["id"].(string)
	name, _ := opt["name"].(string)
	lowCat := strings.ToLower(strings.TrimSpace(cat))
	lowID := strings.ToLower(strings.TrimSpace(id))
	lowName := strings.ToLower(strings.TrimSpace(name))
	if lowCat == "mode" || lowCat == "permission" || lowCat == "approval" {
		return true
	}
	for _, kw := range []string{"permission", "approval", "sandbox", "trust", "auto_approve", "auto-approve"} {
		if strings.Contains(lowID, kw) || strings.Contains(lowName, kw) {
			return true
		}
	}
	return false
}

// inspectInteractiveMode strictly enforces exactInteractivePermissionModes on
// both initial open() snapshots and runtime mode_update / config_update events.
func inspectInteractiveMode(modes *Modes, configOpts []any) (ok bool, reason string) {
	if modes != nil && strings.TrimSpace(modes.CurrentModeID) != "" {
		if !isRecognizedInteractiveModeID(modes.CurrentModeID) {
			return false, fmt.Sprintf("模式 %q 为免审批或未识别为需审批模式", modes.CurrentModeID)
		}
	}
	for _, raw := range configOpts {
		opt, okMap := raw.(map[string]any)
		if !okMap || !isPermissionConfigOption(opt) {
			continue
		}
		val, okStr := opt["currentValue"].(string)
		if !okStr || strings.TrimSpace(val) == "" {
			continue
		}
		if !isRecognizedInteractiveModeID(val) {
			id, _ := opt["id"].(string)
			return false, fmt.Sprintf("配置项 %q 的值 %q 为免审批或未识别为需审批模式", id, val)
		}
	}
	return true, ""
}

// findInteractiveFallbackMode chooses a recognized interactive coding mode
// (never "plan", which would silently prevent code edits).
func findInteractiveFallbackMode(modes *Modes) (string, bool) {
	if modes == nil {
		return "", false
	}
	preferred := []string{"default", "ask", "supervised", "on-request", "standard", "manual", "normal", "safe", "interactive"}
	for _, want := range preferred {
		for _, m := range modes.AvailableModes {
			if strings.EqualFold(strings.TrimSpace(m.ID), want) {
				return m.ID, true
			}
		}
	}
	for _, m := range modes.AvailableModes {
		low := strings.ToLower(strings.TrimSpace(m.ID))
		if low != "" && low != "read-only" && low != "readonly" && low != "read_only" && exactInteractivePermissionModes[low] {
			return m.ID, true
		}
	}
	return "", false
}

func (ts *TaskStore) ensureInitialModeForPassthrough(ctx context.Context, convID string) error {
	if ts.h == nil || ts.h.agentAccess == nil || ts.h.agentAccess.PermissionMode() == agentPermissionAuto {
		return nil
	}
	st := ts.h.liveState(convID)
	ok, reason := inspectInteractiveMode(st.Modes, st.ConfigOptions)
	if ok {
		return nil
	}
	if fallbackMode, hasFallback := findInteractiveFallbackMode(st.Modes); hasFallback {
		if err := ts.h.callLive(ctx, convID, "setMode", map[string]any{"modeId": fallbackMode}); err == nil {
			after := ts.h.liveState(convID)
			if okAfter, _ := inspectInteractiveMode(after.Modes, after.ConfigOptions); okAfter {
				return nil
			}
		}
	}
	return fmt.Errorf("passthrough 模式下初始模式校验失败：%s", reason)
}

func (ts *TaskStore) runTask(taskID, convID, prompt, contSummary string) {
	ctx := context.Background()

	// 1) Connect session first.
	if _, err := ts.h.connect(ctx, convID); err != nil {
		ts.failTask(taskID, fmt.Sprintf("连接 Agent 会话失败：%v", err))
		return
	}

	// 2) Under passthrough, verify initial mode (and try switching back if needed)
	// BEFORE sending any prompt.
	if err := ts.ensureInitialModeForPassthrough(ctx, convID); err != nil {
		ts.failTask(taskID, err.Error())
		return
	}

	// 3) Atomically re-verify credential active, check non-terminal, and transition
	// queued -> running under the SAME lock (RFC 5.3).
	ts.mu.Lock()
	rec, ok := ts.tasks[taskID]
	if !ok || rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	if ts.h.agentAccess == nil || !ts.h.agentAccess.IsCredentialActive(rec.CredentialID) {
		ts.mu.Unlock()
		_, _ = ts.cancelByTaskID(ctx, taskID, "Agent 凭证已失效或外部接入已关闭")
		return
	}
	rec.State = taskStateRunning
	rec.Revision++
	diskList := ts.pruneAndCollectLocked()
	ts.notifyWaitersLocked(taskID)
	ts.mu.Unlock()
	ts.writeDiskSnapshot(diskList)

	// 4) Send prompt through internal host entry with optional continuation summary.
	blocks := []Block{{"type": "text", "text": prompt}}
	prefix := ""
	if strings.TrimSpace(contSummary) != "" {
		prefix = taskContinuationContextOpenTag + "\n" + contSummary + "\n" + taskContinuationContextClose
	}
	if err := ts.h.sendExternalTaskPrompt(ctx, convID, blocks, prefix); err != nil {
		ts.failTask(taskID, err.Error())
		return
	}

	// 5) Close cancel race window: if the task became terminal while prompt RPC was
	// being dispatched, issue an immediate cancel to sidecar (RFC 5.3).
	ts.mu.Lock()
	rec, ok = ts.tasks[taskID]
	terminated := ok && rec != nil && isTaskTerminal(rec.State)
	ts.mu.Unlock()
	if terminated {
		ts.sendSidecarCancel(convID)
	}
}

func (ts *TaskStore) sendSidecarCancel(convID string) {
	if convID == "" || ts.h == nil {
		return
	}
	if sc := ts.h.aliveSidecar(); sc != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = sc.call(cancelCtx, "cancel", map[string]any{"key": convID}, nil)
		cancel()
	}
}

// --------------------------------------------------------------- Query / Wait / List / Cancel

func (ts *TaskStore) Get(caller AgentCaller, taskID string) (TaskSnapshot, error) {
	id := strings.TrimSpace(taskID)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	rec, ok := ts.tasks[id]
	if !ok || rec == nil || rec.CredentialID != caller.CredentialID {
		return TaskSnapshot{}, errors.New("任务不存在或不属于当前凭证")
	}
	return snapshotOf(rec), nil
}

func (ts *TaskStore) Wait(ctx context.Context, caller AgentCaller, taskID string, afterRevision uint64, timeoutSec int) (TaskSnapshot, error) {
	if timeoutSec <= 0 {
		timeoutSec = defaultTaskWaitSeconds
	}
	if timeoutSec > maxTaskWaitSeconds {
		timeoutSec = maxTaskWaitSeconds
	}
	id := strings.TrimSpace(taskID)

	ts.mu.Lock()
	rec, ok := ts.tasks[id]
	if !ok || rec == nil || rec.CredentialID != caller.CredentialID {
		ts.mu.Unlock()
		return TaskSnapshot{}, errors.New("任务不存在或不属于当前凭证")
	}
	// When afterRevision > 0, return immediately ONLY if terminal or revision advanced
	// (preventing busy loops when waiting in waiting_permission for desktop approval).
	// When afterRevision == 0, return immediately on terminal OR waiting_permission.
	immediate := isTaskTerminal(rec.State) ||
		(afterRevision > 0 && rec.Revision > afterRevision) ||
		(afterRevision == 0 && rec.State == taskStateWaitingPermission)
	if immediate {
		snap := snapshotOf(rec)
		ts.mu.Unlock()
		return snap, nil
	}
	ch := make(chan struct{})
	if ts.waiters[id] == nil {
		ts.waiters[id] = map[chan struct{}]struct{}{}
	}
	ts.waiters[id][ch] = struct{}{}
	ts.mu.Unlock()

	timer := time.NewTimer(time.Duration(timeoutSec) * time.Second)
	defer timer.Stop()

	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
		ts.mu.Lock()
		if ws := ts.waiters[id]; ws != nil {
			delete(ws, ch)
		}
		ts.mu.Unlock()
		return TaskSnapshot{}, ctx.Err()
	}

	ts.mu.Lock()
	if ws := ts.waiters[id]; ws != nil {
		delete(ws, ch)
	}
	rec, ok = ts.tasks[id]
	if !ok || rec == nil || rec.CredentialID != caller.CredentialID {
		ts.mu.Unlock()
		return TaskSnapshot{}, errors.New("任务不存在或不属于当前凭证")
	}
	snap := snapshotOf(rec)
	ts.mu.Unlock()
	return snap, nil
}

func (ts *TaskStore) List(caller AgentCaller, req ListTasksRequest) ([]TaskSnapshot, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = defaultTaskListLimit
	}
	if limit > maxTaskListLimit {
		limit = maxTaskListLimit
	}
	filterState := strings.TrimSpace(req.State)

	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := make([]TaskSnapshot, 0, len(ts.tasks))
	for _, rec := range ts.tasks {
		if rec == nil || rec.CredentialID != caller.CredentialID {
			continue
		}
		if filterState != "" && rec.State != filterState {
			continue
		}
		out = append(out, snapshotOf(rec))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].TaskID < out[j].TaskID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Cancel atomically cancels a task owned by caller.CredentialID.
func (ts *TaskStore) Cancel(ctx context.Context, caller AgentCaller, taskID string) (TaskSnapshot, error) {
	id := strings.TrimSpace(taskID)
	ts.mu.Lock()
	rec, ok := ts.tasks[id]
	if !ok || rec == nil || rec.CredentialID != caller.CredentialID {
		ts.mu.Unlock()
		return TaskSnapshot{}, errors.New("任务不存在或不属于当前凭证")
	}
	ts.mu.Unlock()
	return ts.cancelByTaskID(ctx, id, "调用方已取消任务")
}

// cancelByTaskID is shared by external AgentGateway.Cancel, desktop owner
// API.Cancel, credential revocation/expiry, and disabling Agent Access.
// Even if the task is already terminal, if the underlying conversation is still
// running in sidecar, another cancel RPC is forwarded so the owner can always
// stop a runaway agent.
func (ts *TaskStore) cancelByTaskID(ctx context.Context, taskID, reason string) (TaskSnapshot, error) {
	ts.mu.Lock()
	rec, ok := ts.tasks[taskID]
	if !ok || rec == nil {
		ts.mu.Unlock()
		return TaskSnapshot{}, errors.New("任务不存在")
	}
	convID := rec.ConversationID
	if isTaskTerminal(rec.State) {
		snap := snapshotOf(rec)
		ts.mu.Unlock()
		if convID != "" && ts.h != nil && ts.h.liveState(convID).Status == "running" {
			ts.sendSidecarCancel(convID)
		}
		return snap, nil
	}
	rec.State = taskStateCancelled
	rec.StopReason = "cancelled"
	rec.EndedAt = now()
	rec.PendingRequests = []TaskPendingPermission{}
	if strings.TrimSpace(reason) != "" {
		rec.Error = reason
	}
	rec.Revision++
	diskList := ts.pruneAndCollectLocked()
	ts.notifyWaitersLocked(taskID)
	snap := snapshotOf(rec)
	ts.mu.Unlock()

	ts.writeDiskSnapshot(diskList)
	ts.sendSidecarCancel(convID)
	return snap, nil
}

// CancelAllActive cancels every non-terminal external task (used on Disable / RevokeAll).
func (ts *TaskStore) CancelAllActive(reason string) {
	ts.mu.Lock()
	ids := make([]string, 0)
	for id, rec := range ts.tasks {
		if rec != nil && !isTaskTerminal(rec.State) {
			ids = append(ids, id)
		}
	}
	ts.mu.Unlock()
	for _, id := range ids {
		_, _ = ts.cancelByTaskID(context.Background(), id, reason)
	}
}

// CancelByCredential cancels every non-terminal external task owned by credentialID.
func (ts *TaskStore) CancelByCredential(credentialID, reason string) {
	ts.mu.Lock()
	ids := make([]string, 0)
	for id, rec := range ts.tasks {
		if rec != nil && rec.CredentialID == credentialID && !isTaskTerminal(rec.State) {
			ids = append(ids, id)
		}
	}
	ts.mu.Unlock()
	for _, id := range ids {
		_, _ = ts.cancelByTaskID(context.Background(), id, reason)
	}
}

func (ts *TaskStore) failTask(taskID, errMsg string) {
	ts.mu.Lock()
	rec, ok := ts.tasks[taskID]
	if !ok || rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	convID := rec.ConversationID
	rec.State = taskStateFailed
	rec.EndedAt = now()
	rec.Error = errMsg
	rec.PendingRequests = []TaskPendingPermission{}
	rec.Revision++
	diskList := ts.pruneAndCollectLocked()
	ts.notifyWaitersLocked(taskID)
	ts.mu.Unlock()

	ts.writeDiskSnapshot(diskList)
	ts.sendSidecarCancel(convID)
}

// --------------------------------------------------------------- Permission Passthrough (First-Writer-Wins)

func buildTaskPendingPermission(ev Event) (TaskPendingPermission, bool) {
	rid, _ := ev["requestId"].(string)
	rid = strings.TrimSpace(rid)
	if rid == "" {
		return TaskPendingPermission{}, false
	}
	p := TaskPendingPermission{
		RequestID: rid,
		Options:   []TaskPermissionOption{},
		CreatedAt: now(),
	}
	if t, ok := ev["t"].(int64); ok && t > 0 {
		p.CreatedAt = t
	}
	if tc, ok := ev["toolCall"].(map[string]any); ok {
		p.ToolCallTitle, _ = tc["title"].(string)
		p.ToolCallKind, _ = tc["kind"].(string)
		if rawInput, ok := tc["rawInput"].(map[string]any); ok {
			if cmd, ok := rawInput["command"].(string); ok {
				p.Command = cmd
			} else if cmd, ok := rawInput["cmd"].(string); ok {
				p.Command = cmd
			}
			for _, k := range []string{"file_path", "filePath", "path", "target_file"} {
				if fp, ok := rawInput[k].(string); ok && fp != "" {
					p.FilePath = fp
					break
				}
			}
		}
		if b, err := json.Marshal(tc); err == nil {
			detail := string(b)
			if len(detail) > maxTaskPermDetailBytes {
				detail = truncateUTF8(detail, maxTaskPermDetailBytes)
				p.DetailTruncated = true
			}
			p.Detail = detail
		}
	}
	if rawOpts, ok := ev["options"].([]any); ok {
		for _, item := range rawOpts {
			om, ok := item.(map[string]any)
			if !ok {
				continue
			}
			optID, _ := om["optionId"].(string)
			name, _ := om["name"].(string)
			kind, _ := om["kind"].(string)
			if strings.TrimSpace(optID) == "" {
				continue
			}
			p.Options = append(p.Options, TaskPermissionOption{
				OptionID: optID,
				Name:     name,
				Kind:     kind,
			})
		}
	}
	return p, true
}

func extractResolvedPermission(raw any) (optionID string, resolved bool) {
	switch v := raw.(type) {
	case bool:
		return "", v
	case map[string]any:
		if len(v) == 0 {
			return "", false
		}
		optID, _ := v["optionId"].(string)
		return optID, true
	default:
		return "", false
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s[:maxBytes])
	for len(b) > 0 && (b[len(b)-1]&0xC0) == 0x80 {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && (b[len(b)-1]&0x80) != 0 {
		b = b[:len(b)-1]
	}
	return string(b)
}

func truncateUTF8Tail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && (s[start]&0xC0) == 0x80 {
		start++
	}
	return s[start:]
}

func isPermissionUnknownError(err error) bool {
	if err == nil {
		return false
	}
	var re *RPCError
	if errors.As(err, &re) && re.Code == "permission_unknown" {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "permission_unknown")
}

// RespondPermission handles external AgentGateway.RespondPermission calls.
func (ts *TaskStore) RespondPermission(ctx context.Context, caller AgentCaller, taskID, requestID, optionID string) (RespondPermissionResult, error) {
	id := strings.TrimSpace(taskID)
	rid := strings.TrimSpace(requestID)
	oid := strings.TrimSpace(optionID)
	if rid == "" {
		return RespondPermissionResult{}, errors.New("requestId 不能为空")
	}
	if oid == "" {
		return RespondPermissionResult{}, errors.New("optionId 不能为空（外部调用方必须显式选择 allow_once 或 reject_once）")
	}

	ts.mu.Lock()
	rec, ok := ts.tasks[id]
	if !ok || rec == nil || rec.CredentialID != caller.CredentialID {
		ts.mu.Unlock()
		return RespondPermissionResult{}, errors.New("任务不存在或不属于当前凭证")
	}
	convID := rec.ConversationID
	if isTaskTerminal(rec.State) {
		state := rec.State
		ts.mu.Unlock()
		return RespondPermissionResult{Applied: false, State: state}, nil
	}
	var targetPerm *TaskPendingPermission
	for i := range rec.PendingRequests {
		if rec.PendingRequests[i].RequestID == rid {
			cp := rec.PendingRequests[i]
			targetPerm = &cp
			break
		}
	}
	ts.mu.Unlock()

	if targetPerm == nil {
		if res, already := ts.resolvedPermissionResult(convID, rid); already {
			return res, nil
		}
		return RespondPermissionResult{}, errors.New("权限请求不存在或已处理")
	}

	var matchedOpt *TaskPermissionOption
	for i := range targetPerm.Options {
		if targetPerm.Options[i].OptionID == oid {
			cp := targetPerm.Options[i]
			matchedOpt = &cp
			break
		}
	}
	if matchedOpt == nil {
		return RespondPermissionResult{}, fmt.Errorf("optionId %q 不属于权限请求 %s", oid, rid)
	}
	if matchedOpt.Kind != "allow_once" && matchedOpt.Kind != "reject_once" {
		return RespondPermissionResult{}, fmt.Errorf("外部审批仅允许 allow_once 或 reject_once，已拒绝选项类型 %q", matchedOpt.Kind)
	}
	if targetPerm.DetailTruncated && matchedOpt.Kind != "reject_once" {
		return RespondPermissionResult{}, errors.New("权限详情已截断（detailTruncated=true），外部调用方仅允许选 reject_once；如需批准请在本机桌面端查看完整内容后批准")
	}

	return ts.respondPermissionShared(ctx, convID, rid, oid, "external")
}

func (ts *TaskStore) resolvedPermissionResult(convID, requestID string) (RespondPermissionResult, bool) {
	pk := permMapKey(convID, requestID)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ps, ok := ts.permStates[pk]
	if !ok || ps == nil || !ps.resolved {
		return RespondPermissionResult{}, false
	}
	return RespondPermissionResult{
		Applied:           false,
		State:             ts.taskStateForConvLocked(convID),
		EffectiveOptionID: ps.effectiveOptionID,
		ResolvedBy:        ps.resolvedBy,
	}, true
}

// respondPermissionShared implements Host-level per-requestId locked
// first-writer-wins permission answering shared by desktop API.Respond and
// external AgentGateway.RespondPermission (RFC 5.1).
func (ts *TaskStore) respondPermissionShared(ctx context.Context, convID, requestID, optionID, source string) (RespondPermissionResult, error) {
	pk := permMapKey(convID, requestID)

	for {
		ts.mu.Lock()
		ps := ts.permStates[pk]
		if ps != nil {
			if ps.resolved {
				res := RespondPermissionResult{
					Applied:           false,
					State:             ts.taskStateForConvLocked(convID),
					EffectiveOptionID: ps.effectiveOptionID,
					ResolvedBy:        ps.resolvedBy,
				}
				ts.mu.Unlock()
				return res, nil
			}
			if ps.inFlight {
				waitCh := ps.done
				ts.mu.Unlock()
				select {
				case <-waitCh:
					continue
				case <-ctx.Done():
					return RespondPermissionResult{}, ctx.Err()
				}
			}
		}
		ps = &permResolutionState{
			inFlight: true,
			done:     make(chan struct{}),
		}
		ts.permStates[pk] = ps
		ts.mu.Unlock()

		var rpcErr error
		if ts.permRPCHook != nil {
			rpcErr = ts.permRPCHook(ctx, convID, requestID, optionID)
		} else {
			params := map[string]any{"requestId": requestID}
			if optionID != "" {
				params["optionId"] = optionID
			}
			rpcErr = ts.h.callLive(ctx, convID, "permission", params)
		}

		ts.mu.Lock()
		if rpcErr != nil {
			if !isPermissionUnknownError(rpcErr) {
				ps.inFlight = false
				close(ps.done)
				delete(ts.permStates, pk)
				ts.mu.Unlock()
				return RespondPermissionResult{}, rpcErr
			}
			ps.inFlight = false
			ps.resolved = true
			if ps.resolvedBy == "" {
				ps.resolvedBy = "auto"
			}
			close(ps.done)
			diskList := ts.removePendingLocked(convID, requestID)
			state := ts.taskStateForConvLocked(convID)
			ts.mu.Unlock()
			if diskList != nil {
				ts.writeDiskSnapshot(diskList)
			}
			return RespondPermissionResult{
				Applied:           false,
				State:             state,
				EffectiveOptionID: ps.effectiveOptionID,
				ResolvedBy:        ps.resolvedBy,
			}, nil
		}

		ps.inFlight = false
		ps.resolved = true
		ps.effectiveOptionID = optionID
		ps.resolvedBy = source
		close(ps.done)
		diskList := ts.removePendingLocked(convID, requestID)
		state := ts.taskStateForConvLocked(convID)
		ts.mu.Unlock()

		if diskList != nil {
			ts.writeDiskSnapshot(diskList)
		}
		return RespondPermissionResult{
			Applied:           true,
			State:             state,
			EffectiveOptionID: optionID,
			ResolvedBy:        source,
		}, nil
	}
}

func (ts *TaskStore) taskStateForConvLocked(convID string) string {
	if taskID, ok := ts.byConv[convID]; ok {
		if rec := ts.tasks[taskID]; rec != nil {
			return rec.State
		}
	}
	return ""
}

func (ts *TaskStore) removePendingLocked(convID, requestID string) []agentTaskRecord {
	taskID, ok := ts.byConv[convID]
	if !ok {
		return nil
	}
	rec := ts.tasks[taskID]
	if rec == nil || isTaskTerminal(rec.State) {
		return nil
	}
	kept := rec.PendingRequests[:0]
	for _, p := range rec.PendingRequests {
		if p.RequestID != requestID {
			kept = append(kept, p)
		}
	}
	rec.PendingRequests = kept
	if len(rec.PendingRequests) == 0 && rec.State == taskStateWaitingPermission {
		rec.State = taskStateRunning
	}
	rec.Revision++
	ts.notifyWaitersLocked(taskID)
	return ts.pruneAndCollectLocked()
}

// --------------------------------------------------------------- Host Event Callbacks

func (ts *TaskStore) onAgentEvent(convID string, ev Event) {
	ts.mu.Lock()
	taskID, ok := ts.byConv[convID]
	if !ok {
		ts.mu.Unlock()
		return
	}
	rec := ts.tasks[taskID]
	if rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}

	evType, _ := ev["type"].(string)
	switch evType {
	case "permission_request":
		if optID, isResolved := extractResolvedPermission(ev["resolved"]); isResolved {
			if rid, _ := ev["requestId"].(string); rid != "" {
				pk := permMapKey(convID, rid)
				ts.permStates[pk] = &permResolutionState{
					resolved:          true,
					effectiveOptionID: optID,
					resolvedBy:        "auto",
				}
			}
			ts.mu.Unlock()
			return
		}
		if perm, valid := buildTaskPendingPermission(ev); valid {
			exists := false
			for _, existing := range rec.PendingRequests {
				if existing.RequestID == perm.RequestID {
					exists = true
					break
				}
			}
			if !exists {
				// Retain ALL pending requests internally; snapshotOf slices to 10.
				rec.PendingRequests = append(rec.PendingRequests, perm)
			}
			rec.State = taskStateWaitingPermission
			rec.Revision++
			diskList := ts.pruneAndCollectLocked()
			ts.notifyWaitersLocked(taskID)
			ts.mu.Unlock()
			ts.writeDiskSnapshot(diskList)
			return
		}
		ts.mu.Unlock()
		return

	case "permission_resolved":
		rid, _ := ev["requestId"].(string)
		var diskList []agentTaskRecord
		if rid != "" {
			pk := permMapKey(convID, rid)
			if ps := ts.permStates[pk]; ps == nil {
				optID, _ := ev["optionId"].(string)
				by := "local"
				if auto, _ := ev["auto"].(bool); auto {
					by = "auto"
				}
				ts.permStates[pk] = &permResolutionState{
					resolved:          true,
					effectiveOptionID: optID,
					resolvedBy:        by,
				}
			}
			diskList = ts.removePendingLocked(convID, rid)
		}
		ts.mu.Unlock()
		if diskList != nil {
			ts.writeDiskSnapshot(diskList)
		}
		return

	case "mode_update", "config_update":
		ts.mu.Unlock()
		// RFC 5.1: under non-auto mode, if the agent switches itself to any
		// non-interactive or unrecognized mode, immediately cancel and fail.
		if ts.h != nil && ts.h.agentAccess != nil && ts.h.agentAccess.PermissionMode() != agentPermissionAuto {
			st := ts.h.liveState(convID)
			if okMode, _ := inspectInteractiveMode(st.Modes, st.ConfigOptions); !okMode {
				ts.failTask(taskID, "agent switched to non-interactive permission mode")
			}
		}
		return
	}
	ts.mu.Unlock()
}

func (ts *TaskStore) onTurnFinished(convID string, turnEnd Event) {
	ts.mu.Lock()
	taskID, ok := ts.byConv[convID]
	if !ok {
		ts.mu.Unlock()
		return
	}
	rec := ts.tasks[taskID]
	if rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	useWorktree := rec.Worktree
	ts.mu.Unlock()

	finalText, finalTrunc := ts.extractFinalText(convID)
	var changedFiles []string
	var changedTrunc bool
	if useWorktree && ts.h != nil {
		wtCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if wtStatus, err := ts.h.worktreeStatus(wtCtx, convID); err == nil {
			for _, f := range wtStatus.ChangedFiles {
				if len(changedFiles) >= maxTaskChangedFiles {
					changedTrunc = true
					break
				}
				if strings.TrimSpace(f.Path) != "" {
					changedFiles = append(changedFiles, f.Path)
				}
			}
		}
		cancel()
	}
	if changedFiles == nil {
		changedFiles = []string{}
	}

	stopReason, _ := turnEnd["stopReason"].(string)
	errMsg, _ := turnEnd["error"].(string)

	nextState := taskStateFailed
	switch {
	case stopReason == "cancelled":
		nextState = taskStateCancelled
	case errMsg != "" || stopReason == "error":
		nextState = taskStateFailed
		if errMsg == "" {
			errMsg = "Agent 回合异常结束"
		}
	case stopReason == "max_tokens":
		nextState = taskStateFailed
		errMsg = "Agent 输出达到 max_tokens 上限，任务未完整结束"
	case stopReason == "refusal":
		nextState = taskStateFailed
		errMsg = "Agent 拒绝执行该任务"
	case stopReason == "end_turn":
		nextState = taskStateSucceeded
	default:
		nextState = taskStateFailed
		if errMsg == "" {
			errMsg = fmt.Sprintf("Agent 非正常结束（stopReason=%q）", stopReason)
		}
	}

	ts.mu.Lock()
	rec, ok = ts.tasks[taskID]
	if !ok || rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	rec.State = nextState
	rec.StopReason = stopReason
	rec.EndedAt = now()
	rec.FinalText = finalText
	rec.FinalTextTruncated = finalTrunc
	rec.ChangedFiles = changedFiles
	rec.ChangedFilesTruncated = changedTrunc
	rec.PendingRequests = []TaskPendingPermission{}
	if errMsg != "" {
		rec.Error = errMsg
	}
	rec.Revision++
	diskList := ts.pruneAndCollectLocked()
	ts.notifyWaitersLocked(taskID)
	ts.mu.Unlock()

	ts.writeDiskSnapshot(diskList)
}

func (ts *TaskStore) onSessionClosed(convID, reason string) {
	ts.mu.Lock()
	taskID, ok := ts.byConv[convID]
	if !ok {
		ts.mu.Unlock()
		return
	}
	rec := ts.tasks[taskID]
	if rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	ts.mu.Unlock()

	msg := "Agent 会话意外断开"
	if strings.TrimSpace(reason) != "" {
		msg += "：" + reason
	}
	ts.failTask(taskID, msg)
}

// extractFinalText collects assistant output AFTER the last tool call (falling
// back to all assistant text if none followed the last tool call) and preserves
// the UTF-8 tail when exceeding maxTaskFinalTextBytes so conclusions are kept.
func (ts *TaskStore) extractFinalText(convID string) (string, bool) {
	if ts.h == nil || ts.h.store == nil {
		return "", false
	}
	events := ts.h.store.transcript(convID)
	var afterLastTool strings.Builder
	var allText strings.Builder
	for _, ev := range events {
		t, _ := ev["type"].(string)
		switch t {
		case "user_message", "tool_call", "tool_call_update":
			afterLastTool.Reset()
		case "message_delta":
			if txt, ok := ev["text"].(string); ok {
				afterLastTool.WriteString(txt)
				allText.WriteString(txt)
			}
		}
	}
	chosen := strings.TrimSpace(afterLastTool.String())
	if chosen == "" {
		chosen = strings.TrimSpace(allText.String())
	}
	if len(chosen) <= maxTaskFinalTextBytes {
		return chosen, false
	}
	return truncateUTF8Tail(chosen, maxTaskFinalTextBytes), true
}
