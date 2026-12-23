package host

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// spaceWorkerIdleTTL is how long a parallel instance may stay idle before its
// agent process is shut down. The instance itself stays and resumes its ACP
// session the next time it gets work.
const spaceWorkerIdleTTL = 10 * time.Minute

// spaceWorkerQuietLocked reports whether an instance has nothing running,
// waiting or awaiting the user. Callers hold spaceMu.
func spaceWorkerQuietLocked(rt *spaceRuntime, actorID string) bool {
	if rt.pendingWakes[actorID] != nil {
		return false
	}
	sess := rt.sessions[actorID]
	return sess == nil || (!spaceWorkerActive(sess) && sess.suspending == nil && len(sess.pending) == 0)
}

// suspendSpaceWorkerLocked keeps new work for sess waiting until the returned
// func runs, so that closing its agent cannot hit a session opened meanwhile.
// Callers hold spaceMu here but not when calling the returned func.
func (h *Host) suspendSpaceWorkerLocked(sess *spaceMemberSession) (resume func()) {
	ch := make(chan struct{})
	sess.suspending = ch
	return func() {
		h.spaceMu.Lock()
		if sess.suspending == ch {
			sess.suspending = nil
		}
		h.spaceMu.Unlock()
		close(ch)
	}
}

// waitSpaceWorkerResumedLocked blocks while actorID is being suspended. It is
// called with spaceMu held and returns with it held. The waiting work already
// counts as active, so closing the instance is called off.
func (h *Host) waitSpaceWorkerResumedLocked(runKey, actorID string) {
	for {
		rt := h.spaceRuntimes[runKey]
		if rt == nil || rt.sessions[actorID] == nil || rt.sessions[actorID].suspending == nil {
			return
		}
		sess := rt.sessions[actorID]
		sess.starting = true
		ch := sess.suspending
		h.spaceMu.Unlock()
		<-ch
		h.spaceMu.Lock()
	}
}

func (h *Host) closeSpaceWorkerAgent(spaceID, sessionID, actorID string) {
	if sc := h.aliveSidecar(); sc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = sc.call(ctx, "close", map[string]any{"key": spaceSessionKey(spaceID, sessionID, actorID)}, nil)
	}
}

// recycleIdleSpaceWorkers shuts down the agents of parallel instances that have
// been idle since before ts - spaceWorkerIdleTTL. Main instances stay connected.
func (h *Host) recycleIdleSpaceWorkers(spaceID, sessionID string, ts int64) int {
	type target struct {
		actorID string
		sess    *spaceMemberSession
		resume  func()
	}
	var targets []target
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[spaceRunKey(spaceID, sessionID)]
	if rt != nil && !rt.closing {
		for actorID, sess := range rt.sessions {
			if _, slot := splitSpaceWorkerID(actorID); slot < 2 || sess == nil || sess.acpSessionID == "" {
				continue
			}
			if !spaceWorkerQuietLocked(rt, actorID) || ts-max(sess.lastActiveAt, sess.lastAgentEventAt) < spaceWorkerIdleTTL.Milliseconds() {
				continue
			}
			targets = append(targets, target{actorID, sess, h.suspendSpaceWorkerLocked(sess)})
		}
	}
	h.spaceMu.Unlock()
	for _, t := range targets {
		h.closeSpaceWorkerAgent(spaceID, sessionID, t.actorID)
		h.spaceMu.Lock()
		// Not "ready" any more: the next run reopens the agent, resuming the ACP
		// session id kept in the member state.
		t.sess.acpSessionID = ""
		if t.sess.status == "ready" {
			t.sess.status = "idle"
		}
		h.spaceMu.Unlock()
		t.resume()
	}
	if len(targets) > 0 {
		h.pushSpaceLive(spaceID, sessionID)
	}
	return len(targets)
}

// closeSpaceWorker removes an idle parallel instance from its session. A
// worktree without changes goes with it; one that still holds work is kept,
// along with its branch, and stays available to the worktree APIs.
func (h *Host) closeSpaceWorker(ctx context.Context, spaceID, sessionID, workerID string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sessMeta, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sessMeta.ID
	runKey := spaceRunKey(spaceID, sessionID)
	roleID, slot := splitSpaceWorkerID(workerID)
	if slot < 2 {
		return errors.New("只能关闭并行实例")
	}
	h.restoreSpaceRuntime(spaceID, sessionID)
	if !h.hasSpaceWorker(spaceID, sessionID, workerID) {
		h.pushSpaceLive(spaceID, sessionID)
		return errors.New("该并行实例不存在或已关闭")
	}
	name := h.botDisplayName(workerID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return errors.New("协作会话已关闭")
	}
	if !spaceWorkerQuietLocked(rt, workerID) {
		h.spaceMu.Unlock()
		return fmt.Errorf("@%s 仍有任务在执行或排队，请等待完成或先停止", name)
	}
	for _, pd := range rt.pendingDispatches {
		for _, e := range pd.entries {
			if e.actorID() == workerID {
				h.spaceMu.Unlock()
				return fmt.Errorf("@%s 有待确认的派发，请先处理", name)
			}
		}
	}
	sess := rt.sessions[workerID]
	if sess == nil {
		sess = &spaceMemberSession{botID: workerID, status: "idle", pending: map[string]bool{}}
		rt.sessions[workerID] = sess
	}
	resume := h.suspendSpaceWorkerLocked(sess)
	h.spaceMu.Unlock()
	defer resume()

	h.closeSpaceWorkerAgent(spaceID, sessionID, workerID)

	hasPendingWork := func(rt *spaceRuntime) bool {
		if rt.pendingWakes[workerID] != nil || spaceWorkerActive(sess) || len(sess.pending) > 0 {
			return true
		}
		for _, pd := range rt.pendingDispatches {
			for _, e := range pd.entries {
				if e.actorID() == workerID {
					return true
				}
			}
		}
		return false
	}

	h.spaceMu.Lock()
	sess.acpSessionID = ""
	if sess.status == "ready" {
		sess.status = "idle"
	}
	if hasPendingWork(rt) {
		h.spaceMu.Unlock()
		return fmt.Errorf("@%s 刚收到新任务，未关闭", name)
	}
	h.spaceMu.Unlock()

	kept := h.dropCleanSpaceWorktree(ctx, spaceID, sessionID, workerID)

	h.spaceMu.Lock()
	if hasPendingWork(rt) {
		h.spaceMu.Unlock()
		return fmt.Errorf("@%s 刚收到新任务，未关闭", name)
	}
	if rt.sessions[workerID] == sess {
		delete(rt.sessions, workerID)
	}
	// Even without a state entry the slot must not be handed out again.
	rt.workerSlots[roleID] = max(rt.workerSlots[roleID], slot)
	h.spaces.retireWorker(spaceID, sessionID, workerID)
	h.spaceMu.Unlock()

	h.releaseSpaceClaim(spaceID, sessionID, workerID, "", "", true)
	h.persistSpaceRuntime(spaceID, sessionID)
	text := fmt.Sprintf("已关闭并行实例 @%s", name)
	if kept.WorktreePath != "" {
		text += fmt.Sprintf("；它的 Worktree 还有未合入的内容，已保留（分支 `%s`，目录 `%s`）", kept.WorktreeBranch, kept.WorktreePath)
	}
	h.emitSpace(runKey, Event{"type": "notice", "level": "info", "text": text, "t": now()})
	h.pushSpaceLive(spaceID, sessionID)
	return nil
}

// dropCleanSpaceWorktree removes a member's worktree when that loses nothing.
// Otherwise, or when in doubt, it returns the state describing what was kept.
func (h *Host) dropCleanSpaceWorktree(ctx context.Context, spaceID, sessionID, actorID string) SpaceMemberState {
	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()
	ms := h.spaces.memberState(spaceID, sessionID, actorID)
	if ms.WorktreePath == "" {
		return ms
	}
	if !isDir(ms.WorktreePath) || ms.WorktreeBase == "" || ms.WorktreeBase == "HEAD" {
		return ms
	}
	files, err := h.parsePorcelainFiles(ctx, ms.WorktreePath)
	if err != nil || len(files) > 0 {
		return ms
	}
	// The agent may have switched branches, so look at both.
	for _, ref := range []string{"HEAD", "refs/heads/" + ms.WorktreeBranch} {
		count, err := h.runGit(ctx, ms.WorktreePath, "rev-list", "--count", "refs/heads/"+ms.WorktreeBase+".."+ref, "--")
		if err != nil || strings.TrimSpace(count) != "0" {
			return ms
		}
	}
	if err := h.cleanupSpaceWorkerWorktreeLocked(ctx, spaceID, sessionID, actorID, ms, false, false); err != nil {
		return ms
	}
	return SpaceMemberState{}
}

// retireWorker forgets a parallel instance, keeping only the record of a
// worktree that still exists.
func (s *spaceStore) retireWorker(spaceID, sessionID, workerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSessionLocked(spaceID, sessionID) {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	st := s.loadStatesLocked(runKey)
	ms, ok := st[workerID]
	if !ok {
		return
	}
	if ms.WorktreePath == "" {
		delete(st, workerID)
	} else {
		ms.Closed = true
		ms.AcpSessionID, ms.SessionCwd = "", ""
		st[workerID] = ms
	}
	s.markDirtyLocked("st:" + runKey)
	s.schedule()
}

// fanOutSpaceDispatch runs several tasks for one member side by side: a free
// main instance takes the first and each other one gets a new instance. Tasks
// that name an instance or a strategy, "queue" included, stay as written.
func (h *Host) fanOutSpaceDispatch(spaceID, sessionID string, entries []SpaceDispatchEntry) {
	plain := map[string]int{}
	mainTaken := map[string]bool{}
	for _, e := range entries {
		switch {
		case e.WorkerID != "":
		case e.Strategy == "" && !e.sequential:
			plain[e.BotID]++
		case e.Strategy == spaceStrategyInterrupt:
			mainTaken[e.BotID] = true
		}
	}
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[spaceRunKey(spaceID, sessionID)]
	busy := map[string]bool{}
	for botID := range plain {
		busy[botID] = rt != nil && spaceWorkerActive(rt.sessions[botID])
	}
	h.spaceMu.Unlock()
	for i := range entries {
		e := &entries[i]
		if e.WorkerID != "" || e.Strategy != "" || e.sequential || (plain[e.BotID] < 2 && !mainTaken[e.BotID]) {
			continue
		}
		if !mainTaken[e.BotID] && !busy[e.BotID] {
			mainTaken[e.BotID] = true
			continue
		}
		e.Strategy = spaceStrategySpawn
	}
}
