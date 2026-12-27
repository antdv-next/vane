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

	mu            sync.Mutex
	tasks         map[string]*agentTaskRecord // taskId -> record
	byConv        map[string]string           // conversationId -> taskId
	byIdemp       map[string]string           // credID + "\x00" + key -> taskId
	inflight      map[string]*submitInflight  // credID + "\x00" + key -> singleflight
	submitTimes   map[string][]time.Time      // credID -> timestamps within 1m window
	waiters       map[string]map[chan struct{}]struct{}
	permStates    map[string]*permResolutionState // convID + "\x00" + requestId -> first-writer-wins state
	startTaskHook func(taskID, convID, prompt, contSummary string)
	permRPCHook   func(ctx context.Context, convID, requestID, optionID string) error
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
				func(credID string) { ts.CancelByCredential(credID, "该 Agent 凭证已被吊销") },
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
		ts.saveLocked()
	}
}

func (ts *TaskStore) saveLocked() {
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
		// Retain all active tasks plus the most recent terminal ones.
		kept := make([]agentTaskRecord, 0, maxPersistedTasks)
		for _, r := range list {
			if !isTaskTerminal(r.State) || len(kept) < maxPersistedTasks {
				kept = append(kept, r)
			}
		}
		list = kept
	}
	b, err := json.MarshalIndent(agentTasksDiskFile{Tasks: list}, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(ts.path), 0o755)
	_ = writeAtomicMode(ts.path, b, 0o600)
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
	pending := make([]TaskPendingPermission, 0, len(rec.PendingRequests))
	for _, p := range rec.PendingRequests {
		cp := p
		cp.Options = append([]TaskPermissionOption{}, p.Options...)
		if cp.Options == nil {
			cp.Options = []TaskPermissionOption{}
		}
		pending = append(pending, cp)
	}
	return TaskSnapshot{
		TaskID:                rec.TaskID,
		State:                 rec.State,
		ConversationID:        rec.ConversationID,
		AgentID:               rec.AgentID,
		Cwd:                   rec.Cwd,
		Worktree:              rec.Worktree,
		WorktreeRepo:          rec.WorktreeRepo,
		WorktreeBranch:        rec.WorktreeBranch,
		WorktreeBase:          rec.WorktreeBase,
		SourceTaskID:          rec.SourceTaskID,
		CreatedAt:             rec.CreatedAt,
		EndedAt:               rec.EndedAt,
		FinalText:             rec.FinalText,
		FinalTextTruncated:    rec.FinalTextTruncated,
		ChangedFiles:          files,
		ChangedFilesTruncated: rec.ChangedFilesTruncated,
		ChangedFilesNote:      rec.ChangedFilesNote,
		PendingRequests:       pending,
		Error:                 rec.Error,
		Revision:              rec.Revision,
	}
}

// IsNonTerminal reports whether taskID exists and is not in a terminal state.
func (ts *TaskStore) IsNonTerminal(taskID string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	rec, ok := ts.tasks[taskID]
	return ok && rec != nil && !isTaskTerminal(rec.State)
}

// IsWorktreeBusy reports whether any non-terminal external task occupies wtPath.
func (ts *TaskStore) IsWorktreeBusy(wtPath string) (string, bool) {
	canon, err := canonicalDir(wtPath)
	if err != nil || canon == "" {
		canon = filepath.Clean(wtPath)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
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
		if candCanon == canon {
			return rec.TaskID, true
		}
	}
	return "", false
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
		if mc == canon {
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

	// Check quotas (rate limit + active concurrency) under lock.
	nowTime := time.Now()
	ts.mu.Lock()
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
	ts.submitTimes[caller.CredentialID] = append(recent, nowTime)

	// Optional continuation from a terminal source task owned by the same credential.
	var srcTask *agentTaskRecord
	if srcID := strings.TrimSpace(req.SourceTaskID); srcID != "" {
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
	}
	ts.mu.Unlock()

	var (
		convMeta       Meta
		taskID         = "task_" + newID()
		worktreePath   string
		worktreeRepo   string
		worktreeBranch string
		worktreeBase   string
		useWorktree    bool
		finalCwd       string
		contSummary    string
	)

	if srcTask != nil {
		events := ts.h.store.transcript(srcTask.ConversationID)
		contSummary = buildTaskContinuationContext(events)
	}

	if srcTask != nil && srcTask.Worktree && srcTask.WorktreePath != "" {
		// Continuation reusing source task's persisted worktree metadata (RFC 5.4):
		// NEVER read Meta.Cwd, NEVER call attachWorktree, NEVER fall back when missing.
		if srcTask.WorktreeRepo != "" {
			if _, err := ts.h.agentAccess.ValidateCwd(srcTask.WorktreeRepo); err != nil {
				return TaskSnapshot{}, fmt.Errorf("源任务工作区仓库已不在白名单内：%w", err)
			}
		}
		if !isDir(srcTask.WorktreePath) {
			return TaskSnapshot{}, fmt.Errorf("worktree_missing: 源任务 worktree 目录已不存在（%s）", srcTask.WorktreePath)
		}
		if busyTaskID, busy := ts.IsWorktreeBusy(srcTask.WorktreePath); busy {
			return TaskSnapshot{}, fmt.Errorf("worktree 正在被运行中任务（%s）占用", busyTaskID)
		}
		if busyConvID, busy := ts.h.isWorktreeBusyByNormalSession(srcTask.WorktreePath); busy {
			return TaskSnapshot{}, fmt.Errorf("worktree 正在被普通会话（%s）占用", busyConvID)
		}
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
			return TaskSnapshot{}, err
		}
		convMeta = m
	} else {
		rawCwd := strings.TrimSpace(req.Cwd)
		if rawCwd == "" && srcTask != nil {
			rawCwd = srcTask.Cwd
		}
		validatedCwd, err := ts.h.agentAccess.ValidateCwd(rawCwd)
		if err != nil {
			return TaskSnapshot{}, err
		}
		if req.Worktree {
			m, err := ts.h.createWithWorktreeOpts(ctx, req.AgentID, validatedCwd, "", "", false, false, func(mm *Meta) {
				mm.TaskID = taskID
				mm.TaskCredentialID = caller.CredentialID
			})
			if err != nil {
				return TaskSnapshot{}, err
			}
			convMeta = m
			useWorktree = true
			worktreePath = m.Cwd
			worktreeRepo = m.WorktreeRepo
			worktreeBranch = m.WorktreeBranch
			worktreeBase = m.WorktreeBase
			finalCwd = m.Cwd
		} else {
			if busyTaskID, busy := ts.IsWorktreeBusy(validatedCwd); busy {
				return TaskSnapshot{}, fmt.Errorf("目标目录正在被运行中任务（%s）占用", busyTaskID)
			}
			if busyConvID, busy := ts.h.isWorktreeBusyByNormalSession(validatedCwd); busy {
				return TaskSnapshot{}, fmt.Errorf("目标目录正在被普通会话（%s）占用", busyConvID)
			}
			m, err := ts.h.createOpts(req.AgentID, validatedCwd, false, func(mm *Meta) {
				mm.TaskID = taskID
				mm.TaskCredentialID = caller.CredentialID
			})
			if err != nil {
				return TaskSnapshot{}, err
			}
			convMeta = m
			finalCwd = validatedCwd
		}
	}

	changedNote := "非 worktree 模式不提供变更文件列表"
	if useWorktree {
		if srcTask != nil && srcTask.Worktree {
			changedNote = "基于 worktree 的累计改动（含已提交与未提交，续跑包含源任务改动）"
		} else {
			changedNote = "基于 worktree 的改动（含已提交与未提交）"
		}
	}

	rec := &agentTaskRecord{
		TaskID:           taskID,
		CredentialID:     caller.CredentialID,
		IdempotencyKey:   idempKey,
		State:            taskStateQueued,
		ConversationID:   convMeta.ID,
		AgentID:          req.AgentID,
		Cwd:              finalCwd,
		Worktree:         useWorktree,
		WorktreePath:     worktreePath,
		WorktreeRepo:     worktreeRepo,
		WorktreeBranch:   worktreeBranch,
		WorktreeBase:     worktreeBase,
		SourceTaskID:     strings.TrimSpace(req.SourceTaskID),
		Prompt:           prompt,
		CreatedAt:        now(),
		ChangedFiles:     []string{},
		ChangedFilesNote: changedNote,
		PendingRequests:  []TaskPendingPermission{},
		Revision:         1,
	}

	ts.mu.Lock()
	ts.tasks[taskID] = rec
	ts.byConv[convMeta.ID] = taskID
	ts.byIdemp[idempMapKey(caller.CredentialID, idempKey)] = taskID
	ts.saveLocked()
	snap := snapshotOf(rec)
	hook := ts.startTaskHook
	ts.mu.Unlock()

	if hook != nil {
		hook(taskID, convMeta.ID, prompt, contSummary)
	} else {
		go ts.runTask(taskID, convMeta.ID, prompt, contSummary)
	}
	return snap, nil
}

// --------------------------------------------------------------- Execution & Mode Guard

var nonInteractiveModeKeywords = []string{
	"bypass", "dontask", "dont_ask", "dont-ask",
	"full-auto", "full_auto", "fullauto",
	"danger", "yolo", "auto-approve", "auto_approve", "autoapprove",
	"allow-all", "allow_all", "allowall", "never", "unrestricted", "skip",
}

var recognizedInteractiveModeKeywords = []string{
	"default", "ask", "plan", "acceptedits", "accept_edits", "accept-edits",
	"normal", "on-request", "on_request", "on-failure", "on_failure",
	"suggest", "untrusted", "read-only", "read_only", "readonly",
	"workspace-write", "workspace_write", "safe", "confirm", "prompt",
	"interactive", "standard", "code", "architect", "chat", "agent",
}

func classifyPermissionModeName(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return "empty"
	}
	for _, kw := range nonInteractiveModeKeywords {
		if strings.Contains(low, kw) {
			return "non_interactive"
		}
	}
	for _, kw := range recognizedInteractiveModeKeywords {
		if low == kw || strings.Contains(low, kw) {
			return "interactive"
		}
	}
	return "unknown"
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

// inspectInteractiveMode checks live Modes & permission ConfigOptions for
// passthrough compliance. If strictInitial is true, unrecognized non-empty mode
// names are also rejected (per RFC 0003 PR 2 #4).
func inspectInteractiveMode(modes *Modes, configOpts []any, strictInitial bool) (ok bool, reason string) {
	if modes != nil && strings.TrimSpace(modes.CurrentModeID) != "" {
		cls := classifyPermissionModeName(modes.CurrentModeID)
		if cls == "non_interactive" {
			return false, fmt.Sprintf("检测到免审批模式 %q", modes.CurrentModeID)
		}
		if strictInitial && cls == "unknown" {
			return false, fmt.Sprintf("无法识别初始模式 %q 是否需要权限审批", modes.CurrentModeID)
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
		cls := classifyPermissionModeName(val)
		if cls == "non_interactive" {
			id, _ := opt["id"].(string)
			return false, fmt.Sprintf("检测到配置项 %q 为免审批值 %q", id, val)
		}
		if strictInitial && cls == "unknown" {
			id, _ := opt["id"].(string)
			return false, fmt.Sprintf("无法识别配置项 %q 的初始值 %q 是否需要权限审批", id, val)
		}
	}
	return true, ""
}

func findInteractiveFallbackMode(modes *Modes) (string, bool) {
	if modes == nil {
		return "", false
	}
	preferred := []string{"default", "ask", "on-request", "normal", "safe", "interactive", "plan"}
	for _, want := range preferred {
		for _, m := range modes.AvailableModes {
			if strings.EqualFold(strings.TrimSpace(m.ID), want) {
				return m.ID, true
			}
		}
	}
	for _, m := range modes.AvailableModes {
		if classifyPermissionModeName(m.ID) == "interactive" {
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
	ok, reason := inspectInteractiveMode(st.Modes, st.ConfigOptions, true)
	if ok {
		return nil
	}
	// Attempt switching to a recognized interactive mode before failing.
	if fallbackMode, hasFallback := findInteractiveFallbackMode(st.Modes); hasFallback {
		if err := ts.h.callLive(ctx, convID, "setMode", map[string]any{"modeId": fallbackMode}); err == nil {
			after := ts.h.liveState(convID)
			if okAfter, _ := inspectInteractiveMode(after.Modes, after.ConfigOptions, true); okAfter {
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

	// 3) Atomically check non-terminal and transition queued -> running under the SAME lock (RFC 5.3).
	ts.mu.Lock()
	rec, ok := ts.tasks[taskID]
	if !ok || rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	rec.State = taskStateRunning
	rec.Revision++
	ts.saveLocked()
	ts.notifyWaitersLocked(taskID)
	ts.mu.Unlock()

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
		if sc := ts.h.aliveSidecar(); sc != nil {
			cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = sc.call(cancelCtx, "cancel", map[string]any{"key": convID}, nil)
			cancel()
		}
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
	if isTaskTerminal(rec.State) || (afterRevision > 0 && rec.Revision > afterRevision) || rec.State == taskStateWaitingPermission {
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
// API.Cancel, credential revocation, and disabling Agent Access.
func (ts *TaskStore) cancelByTaskID(ctx context.Context, taskID, reason string) (TaskSnapshot, error) {
	ts.mu.Lock()
	rec, ok := ts.tasks[taskID]
	if !ok || rec == nil {
		ts.mu.Unlock()
		return TaskSnapshot{}, errors.New("任务不存在")
	}
	if isTaskTerminal(rec.State) {
		snap := snapshotOf(rec)
		ts.mu.Unlock()
		return snap, nil
	}
	convID := rec.ConversationID
	rec.State = taskStateCancelled
	rec.EndedAt = now()
	rec.PendingRequests = []TaskPendingPermission{}
	if strings.TrimSpace(reason) != "" {
		rec.Error = reason
	}
	rec.Revision++
	ts.saveLocked()
	ts.notifyWaitersLocked(taskID)
	snap := snapshotOf(rec)
	ts.mu.Unlock()

	if convID != "" && ts.h != nil {
		if sc := ts.h.aliveSidecar(); sc != nil {
			cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = sc.call(cancelCtx, "cancel", map[string]any{"key": convID}, nil)
			cancel()
		}
	}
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
	ts.saveLocked()
	ts.notifyWaitersLocked(taskID)
	ts.mu.Unlock()

	if convID != "" && ts.h != nil {
		if sc := ts.h.aliveSidecar(); sc != nil {
			cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = sc.call(cancelCtx, "cancel", map[string]any{"key": convID}, nil)
			cancel()
		}
	}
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

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s[:maxBytes])
	// Trim incomplete trailing UTF-8 continuation bytes.
	for len(b) > 0 && (b[len(b)-1]&0xC0) == 0x80 {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && (b[len(b)-1]&0x80) != 0 {
		b = b[:len(b)-1]
	}
	return string(b)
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

	// If already resolved earlier, return idempotent {applied: false, ...}.
	if targetPerm == nil {
		if res, already := ts.resolvedPermissionResult(convID, rid); already {
			return res, nil
		}
		return RespondPermissionResult{}, errors.New("权限请求不存在或已处理")
	}

	// Validate optionId belongs to this request and kind is strictly allow_once / reject_once.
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
	state := ""
	if taskID, tok := ts.byConv[convID]; tok {
		if rec := ts.tasks[taskID]; rec != nil {
			state = rec.State
		}
	}
	return RespondPermissionResult{
		Applied:           false,
		State:             state,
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
		// Claim the in-flight slot atomically so only ONE caller dispatches to sidecar.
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
			// If sidecar returned a transient error (NOT permission_unknown),
			// roll back the reservation so the task does not stay wedged in waiting_permission.
			if !strings.Contains(strings.ToLower(rpcErr.Error()), "permission_unknown") {
				ps.inFlight = false
				close(ps.done)
				delete(ts.permStates, pk)
				ts.mu.Unlock()
				return RespondPermissionResult{}, rpcErr
			}
			// Already resolved in sidecar (e.g. auto-allowed or cancelled concurrently).
			ps.inFlight = false
			ps.resolved = true
			if ps.resolvedBy == "" {
				ps.resolvedBy = "auto"
			}
			close(ps.done)
			ts.removePendingLocked(convID, requestID)
			state := ts.taskStateForConvLocked(convID)
			ts.mu.Unlock()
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
		ts.removePendingLocked(convID, requestID)
		state := ts.taskStateForConvLocked(convID)
		ts.mu.Unlock()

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

func (ts *TaskStore) removePendingLocked(convID, requestID string) {
	taskID, ok := ts.byConv[convID]
	if !ok {
		return
	}
	rec := ts.tasks[taskID]
	if rec == nil || isTaskTerminal(rec.State) {
		return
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
	ts.saveLocked()
	ts.notifyWaitersLocked(taskID)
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
		if resolved, _ := ev["resolved"].(bool); resolved {
			if rid, _ := ev["requestId"].(string); rid != "" {
				pk := permMapKey(convID, rid)
				optID := ""
				if rm, ok := ev["resolved"].(map[string]any); ok {
					optID, _ = rm["optionId"].(string)
				}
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
			if !exists && len(rec.PendingRequests) < maxTaskPendingRequests {
				rec.PendingRequests = append(rec.PendingRequests, perm)
			}
			rec.State = taskStateWaitingPermission
			rec.Revision++
			ts.saveLocked()
			ts.notifyWaitersLocked(taskID)
		}
		ts.mu.Unlock()
		return

	case "permission_resolved":
		rid, _ := ev["requestId"].(string)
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
			ts.removePendingLocked(convID, rid)
		}
		ts.mu.Unlock()
		return

	case "mode_update", "config_update":
		ts.mu.Unlock()
		// RFC 5.1: under non-auto mode, if the agent switches itself to a
		// non-interactive permission mode, immediately cancel and fail the task.
		if ts.h != nil && ts.h.agentAccess != nil && ts.h.agentAccess.PermissionMode() != agentPermissionAuto {
			st := ts.h.liveState(convID)
			if okMode, _ := inspectInteractiveMode(st.Modes, st.ConfigOptions, false); !okMode {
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

	nextState := taskStateSucceeded
	switch {
	case stopReason == "cancelled":
		nextState = taskStateCancelled
	case errMsg != "" || stopReason == "error":
		nextState = taskStateFailed
		if errMsg == "" {
			errMsg = "Agent 回合异常结束"
		}
	case stopReason == "refusal":
		nextState = taskStateFailed
		if errMsg == "" {
			errMsg = "Agent 拒绝执行该任务"
		}
	}

	ts.mu.Lock()
	rec, ok = ts.tasks[taskID]
	if !ok || rec == nil || isTaskTerminal(rec.State) {
		ts.mu.Unlock()
		return
	}
	rec.State = nextState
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
	ts.saveLocked()
	ts.notifyWaitersLocked(taskID)
	ts.mu.Unlock()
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

func (ts *TaskStore) extractFinalText(convID string) (string, bool) {
	if ts.h == nil || ts.h.store == nil {
		return "", false
	}
	events := ts.h.store.transcript(convID)
	var b strings.Builder
	for _, ev := range events {
		if t, _ := ev["type"].(string); t == "message_delta" {
			if txt, ok := ev["text"].(string); ok {
				b.WriteString(txt)
			}
		}
	}
	full := strings.TrimSpace(b.String())
	if len(full) <= maxTaskFinalTextBytes {
		return full, false
	}
	return truncateUTF8(full, maxTaskFinalTextBytes), true
}
