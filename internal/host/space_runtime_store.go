package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	spaceRuntimeSnapshotVersion = 1
	spaceRunLeaseTTL            = 5 * time.Minute
	spaceSweeperInterval        = 15 * time.Second
)

// BotID fields below hold instance ids (see splitSpaceWorkerID), which equal the
// bot id for a member's main instance.
type persistedSpaceInvoke struct {
	SpaceID           string  `json:"spaceId"`
	SessionID         string  `json:"sessionId"`
	BotID             string  `json:"botId"`
	RunID             string  `json:"runId"`
	Source            string  `json:"source"`
	Instruction       string  `json:"instruction"`
	ExtraBlocks       []Block `json:"extraBlocks,omitempty"`
	Hop               int     `json:"hop"`
	ChainID           string  `json:"chainId,omitempty"`
	BatchID           string  `json:"batchId,omitempty"`
	DispatchedBy      string  `json:"dispatchedBy,omitempty"`
	TriggerSeq        int64   `json:"triggerSeq,omitempty"`
	MessageID         string  `json:"messageId,omitempty"`
	ExpectedCancelGen int     `json:"expectedCancelGen"`
	Handoff           string  `json:"handoff,omitempty"`
}

type persistedDispatchResult struct {
	BotID   string `json:"botId"`
	BotName string `json:"botName"`
	Task    string `json:"task"`
	Output  string `json:"output,omitempty"`
	ErrMsg  string `json:"errMsg,omitempty"`
	Done    bool   `json:"done"`
}

type persistedDispatchBatch struct {
	ID        string                             `json:"id"`
	SpaceID   string                             `json:"spaceId"`
	SessionID string                             `json:"sessionId"`
	Hop       int                                `json:"hop"`
	ChainID   string                             `json:"chainId,omitempty"`
	CancelGen int                                `json:"cancelGen"`
	Order     []string                           `json:"order"`
	Results   map[string]persistedDispatchResult `json:"results"`
}

type persistedPendingDispatch struct {
	ID          string               `json:"id"`
	SpaceID     string               `json:"spaceId"`
	SessionID   string               `json:"sessionId"`
	LeaderBotID string               `json:"leaderBotId"`
	LeaderName  string               `json:"leaderName"`
	Hop         int                  `json:"hop"`
	ChainID     string               `json:"chainId,omitempty"`
	CancelGen   int                  `json:"cancelGen"`
	CreatedAt   int64                `json:"createdAt"`
	Entries     []SpaceDispatchEntry `json:"entries"`
	TriggerSeq  int64                `json:"triggerSeq,omitempty"`
}

type persistedSpaceHandoff struct {
	FromRunID   string `json:"fromRunId"`
	FromBotID   string `json:"fromBotId"`
	FromBotName string `json:"fromBotName,omitempty"`
	ToBotID     string `json:"toBotId"`
	ToBotName   string `json:"toBotName,omitempty"`
	Reason      string `json:"reason"`
	Hop         int    `json:"hop"`
	ChainID     string `json:"chainId,omitempty"`
	TriggerSeq  int64  `json:"triggerSeq,omitempty"`
	CancelGen   int    `json:"cancelGen"`
}

// SpaceRuntimeSnapshot durably stores Space orchestration state (queues,
// batches, pending dispatches, handoffs, chainWakes, leases, and claims) so
// host restarts or crashes can recover without losing orchestration progress.
type SpaceRuntimeSnapshot struct {
	Version           int                               `json:"version"`
	UpdatedAt         int64                             `json:"updatedAt"`
	CancelGen         int                               `json:"cancelGen"`
	ChainWakes        map[string]int                    `json:"chainWakes,omitempty"`
	PendingDispatches []persistedPendingDispatch        `json:"pendingDispatches,omitempty"`
	Batches           []persistedDispatchBatch          `json:"batches,omitempty"`
	Queues            map[string][]persistedSpaceInvoke `json:"queues,omitempty"`
	PendingHandoffs   []persistedSpaceHandoff           `json:"pendingHandoffs,omitempty"`
	RunLeases         map[string]SpaceRunLease          `json:"runLeases,omitempty"`
	Claims            []SpaceResourceClaim              `json:"claims,omitempty"`
	// WorkerSlots is the highest parallel-instance slot handed out per bot, so a
	// slot is never reused within a session.
	WorkerSlots map[string]int `json:"workerSlots,omitempty"`
}

func (s *spaceStore) runtimePath(spaceID, sessionID string) string {
	return filepath.Join(s.sessionDir(spaceID, sessionID), "runtime.json")
}

func (snap *SpaceRuntimeSnapshot) isEmpty() bool {
	return snap.CancelGen == 0 &&
		len(snap.ChainWakes) == 0 &&
		len(snap.PendingDispatches) == 0 &&
		len(snap.Batches) == 0 &&
		len(snap.Queues) == 0 &&
		len(snap.PendingHandoffs) == 0 &&
		len(snap.RunLeases) == 0 &&
		len(snap.Claims) == 0 &&
		len(snap.WorkerSlots) == 0
}

func (h *Host) snapshotSpaceRuntimeLocked(rt *spaceRuntime) SpaceRuntimeSnapshot {
	snap := SpaceRuntimeSnapshot{
		Version:   spaceRuntimeSnapshotVersion,
		UpdatedAt: now(),
		CancelGen: rt.cancelGen,
	}
	if len(rt.chainWakes) > 0 {
		snap.ChainWakes = make(map[string]int, len(rt.chainWakes))
		for k, v := range rt.chainWakes {
			snap.ChainWakes[k] = v
		}
	}
	if len(rt.workerSlots) > 0 {
		snap.WorkerSlots = make(map[string]int, len(rt.workerSlots))
		for k, v := range rt.workerSlots {
			snap.WorkerSlots[k] = v
		}
	}
	if len(rt.pendingDispatches) > 0 {
		snap.PendingDispatches = make([]persistedPendingDispatch, 0, len(rt.pendingDispatches))
		for _, p := range rt.pendingDispatches {
			if p == nil {
				continue
			}
			snap.PendingDispatches = append(snap.PendingDispatches, persistedPendingDispatch{
				ID:          p.id,
				SpaceID:     p.spaceID,
				SessionID:   p.sessionID,
				LeaderBotID: p.leaderBotID,
				LeaderName:  p.leaderName,
				Hop:         p.hop,
				ChainID:     p.chainID,
				CancelGen:   p.cancelGen,
				CreatedAt:   p.createdAt,
				Entries:     append([]SpaceDispatchEntry(nil), p.entries...),
				TriggerSeq:  p.triggerSeq,
			})
		}
		sort.Slice(snap.PendingDispatches, func(i, j int) bool {
			return snap.PendingDispatches[i].CreatedAt < snap.PendingDispatches[j].CreatedAt
		})
	}
	if len(rt.batches) > 0 {
		snap.Batches = make([]persistedDispatchBatch, 0, len(rt.batches))
		for _, b := range rt.batches {
			if b == nil {
				continue
			}
			res := make(map[string]persistedDispatchResult, len(b.results))
			for rid, r := range b.results {
				if r == nil {
					continue
				}
				res[rid] = persistedDispatchResult{
					BotID:   r.botID,
					BotName: r.botName,
					Task:    r.task,
					Output:  r.output,
					ErrMsg:  r.errMsg,
					Done:    r.done,
				}
			}
			snap.Batches = append(snap.Batches, persistedDispatchBatch{
				ID:        b.id,
				SpaceID:   b.spaceID,
				SessionID: b.sessionID,
				Hop:       b.hop,
				ChainID:   b.chainID,
				CancelGen: b.cancelGen,
				Order:     append([]string(nil), b.order...),
				Results:   res,
			})
		}
		sort.Slice(snap.Batches, func(i, j int) bool { return snap.Batches[i].ID < snap.Batches[j].ID })
	}
	for botID, sess := range rt.sessions {
		if sess == nil {
			continue
		}
		if len(sess.queue) > 0 {
			if snap.Queues == nil {
				snap.Queues = map[string][]persistedSpaceInvoke{}
			}
			items := make([]persistedSpaceInvoke, 0, len(sess.queue))
			for _, inv := range sess.queue {
				if inv == nil {
					continue
				}
				items = append(items, persistedSpaceInvoke{
					SpaceID:           inv.spaceID,
					SessionID:         inv.sessionID,
					BotID:             inv.botID,
					RunID:             inv.runID,
					Source:            inv.source,
					Instruction:       inv.instruction,
					ExtraBlocks:       inv.extraBlocks,
					Hop:               inv.hop,
					ChainID:           inv.chainID,
					BatchID:           inv.batchID,
					DispatchedBy:      inv.dispatchedBy,
					TriggerSeq:        inv.triggerSeq,
					MessageID:         inv.messageID,
					ExpectedCancelGen: inv.expectedCancelGen,
					Handoff:           inv.handoff,
				})
			}
			if len(items) > 0 {
				snap.Queues[botID] = items
			}
		}
		if sess.activeRun != nil && len(sess.activeRun.handoffs) > 0 {
			run := sess.activeRun
			for _, ho := range run.handoffs {
				if ho == nil || ho.sent {
					continue
				}
				snap.PendingHandoffs = append(snap.PendingHandoffs, persistedSpaceHandoff{
					FromRunID:   run.runID,
					FromBotID:   run.botID,
					FromBotName: run.botName,
					ToBotID:     ho.targetID,
					ToBotName:   ho.targetName,
					Reason:      ho.reason,
					Hop:         run.hop + 1,
					ChainID:     run.chainID,
					TriggerSeq:  run.triggerSeq,
					CancelGen:   run.cancelGen,
				})
			}
		}
	}
	if len(rt.leases) > 0 {
		snap.RunLeases = make(map[string]SpaceRunLease, len(rt.leases))
		for botID, lease := range rt.leases {
			if lease != nil {
				snap.RunLeases[botID] = *lease
			}
		}
	}
	if len(rt.claims) > 0 {
		snap.Claims = make([]SpaceResourceClaim, 0, len(rt.claims))
		for _, c := range rt.claims {
			if c != nil {
				snap.Claims = append(snap.Claims, *c)
			}
		}
		sort.Slice(snap.Claims, func(i, j int) bool { return snap.Claims[i].AcquiredAt < snap.Claims[j].AcquiredAt })
	}
	return snap
}

// persistSpaceRuntime writes the Space session's orchestration runtime state
// atomically via the transactional journal.
func (h *Host) persistSpaceRuntime(spaceID, sessionID string) {
	if h == nil || h.spaces == nil || spaceID == "" || sessionID == "" {
		return
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return
	}
	snap := h.snapshotSpaceRuntimeLocked(rt)
	h.spaceMu.Unlock()

	path := h.spaces.runtimePath(spaceID, sessionID)
	if snap.isEmpty() {
		if h.journal != nil {
			_ = h.journal.Commit([]txOp{{Path: path, Delete: true}})
		} else {
			_ = os.Remove(path)
		}
		return
	}
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	if h.journal != nil {
		_ = h.journal.Commit([]txOp{{Path: path, Data: b, Mode: 0o600}})
	} else {
		_ = writeSpaceAtomicDurable(path, b)
	}
}

func (h *Host) persistAllSpaceRuntimes() {
	h.spaceMu.Lock()
	keys := make([]string, 0, len(h.spaceRuntimes))
	for k, rt := range h.spaceRuntimes {
		if rt != nil && !rt.closing {
			keys = append(keys, k)
		}
	}
	h.spaceMu.Unlock()
	for _, k := range keys {
		spaceID, sessionID := splitSpaceRunKey(k)
		h.persistSpaceRuntime(spaceID, sessionID)
	}
}

// restoreSpaceRuntime loads persisted runtime.json (if present and not yet
// restored into memory), reconciles expired leases from crashed processes,
// recovers unsent handoffs into target queues, and cleans expired claims.
func (h *Host) restoreSpaceRuntime(spaceID, sessionID string) {
	if h == nil || h.spaces == nil || spaceID == "" || sessionID == "" {
		return
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil && rt.restored {
		h.spaceMu.Unlock()
		return
	}
	h.spaceMu.Unlock()

	path := h.spaces.runtimePath(spaceID, sessionID)
	data, err := os.ReadFile(path)
	if err != nil {
		h.spaceMu.Lock()
		if rt := h.spaceRuntimes[runKey]; rt != nil {
			rt.restored = true
		}
		h.spaceMu.Unlock()
		return
	}
	var snap SpaceRuntimeSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		logf("忽略损坏的 Space runtime 快照 %s: %v", path, err)
		return
	}

	var expiredBatchWorkers []struct {
		batchID string
		runID   string
		errMsg  string
	}
	changed := false
	ts := now()

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.restored {
		h.spaceMu.Unlock()
		return
	}
	rt.restored = true
	if snap.CancelGen > rt.cancelGen {
		rt.cancelGen = snap.CancelGen
	}
	for k, v := range snap.ChainWakes {
		if v > rt.chainWakes[k] {
			rt.chainWakes[k] = v
		}
	}
	for k, v := range snap.WorkerSlots {
		if v > rt.workerSlots[k] {
			rt.workerSlots[k] = v
		}
	}
	for _, p := range snap.PendingDispatches {
		if p.ID == "" || p.CancelGen != rt.cancelGen {
			continue
		}
		if _, exists := rt.pendingDispatches[p.ID]; !exists {
			rt.pendingDispatches[p.ID] = &spacePendingDispatch{
				id:          p.ID,
				spaceID:     p.SpaceID,
				sessionID:   p.SessionID,
				leaderBotID: p.LeaderBotID,
				leaderName:  p.LeaderName,
				hop:         p.Hop,
				chainID:     p.ChainID,
				cancelGen:   p.CancelGen,
				createdAt:   p.CreatedAt,
				entries:     append([]SpaceDispatchEntry(nil), p.Entries...),
				triggerSeq:  p.TriggerSeq,
			}
		}
	}
	for _, b := range snap.Batches {
		if b.ID == "" || b.CancelGen != rt.cancelGen {
			continue
		}
		if _, exists := rt.batches[b.ID]; !exists {
			res := make(map[string]*spaceDispatchResult, len(b.Results))
			for rid, r := range b.Results {
				res[rid] = &spaceDispatchResult{
					botID:   r.BotID,
					botName: r.BotName,
					task:    r.Task,
					output:  r.Output,
					errMsg:  r.ErrMsg,
					done:    r.Done,
				}
			}
			rt.batches[b.ID] = &spaceDispatchBatch{
				id:        b.ID,
				spaceID:   b.SpaceID,
				sessionID: b.SessionID,
				hop:       b.Hop,
				chainID:   b.ChainID,
				cancelGen: b.CancelGen,
				order:     append([]string(nil), b.Order...),
				results:   res,
			}
		}
	}
	for botID, items := range snap.Queues {
		if len(items) == 0 {
			continue
		}
		sess := rt.sessions[botID]
		if sess == nil {
			sess = &spaceMemberSession{botID: botID, status: "idle", pending: map[string]bool{}}
			rt.sessions[botID] = sess
		}
		for _, it := range items {
			if it.ExpectedCancelGen != currentSpaceCancelGen && it.ExpectedCancelGen != rt.cancelGen {
				changed = true
				continue
			}
			sess.queue = append(sess.queue, &spaceInvoke{
				spaceID:           it.SpaceID,
				sessionID:         it.SessionID,
				botID:             it.BotID,
				runID:             it.RunID,
				source:            it.Source,
				instruction:       it.Instruction,
				extraBlocks:       it.ExtraBlocks,
				hop:               it.Hop,
				chainID:           it.ChainID,
				batchID:           it.BatchID,
				dispatchedBy:      it.DispatchedBy,
				triggerSeq:        it.TriggerSeq,
				messageID:         it.MessageID,
				expectedCancelGen: it.ExpectedCancelGen,
				handoff:           it.Handoff,
			})
		}
	}

	// Reclaim stale leases from previous crashed host processes or expired TTLs.
	expiredRuns := map[string]bool{}
	for botID, lease := range snap.RunLeases {
		stale := lease.BootID != h.bootID || (lease.ExpiresAt > 0 && lease.ExpiresAt <= ts)
		if stale {
			changed = true
			if lease.RunID != "" {
				expiredRuns[lease.RunID] = true
			}
			if lease.BatchID != "" && lease.RunID != "" {
				expiredBatchWorkers = append(expiredBatchWorkers, struct {
					batchID string
					runID   string
					errMsg  string
				}{
					batchID: lease.BatchID,
					runID:   lease.RunID,
					errMsg:  "宿主重启，任务租约已失效",
				})
			}
			continue
		}
		l := lease
		rt.leases[botID] = &l
	}

	// Recover unsent handoffs from interrupted runs into the target member's durable queue.
	for _, ho := range snap.PendingHandoffs {
		if ho.CancelGen != rt.cancelGen || ho.ToBotID == "" {
			changed = true
			continue
		}
		sess := rt.sessions[ho.ToBotID]
		if sess == nil {
			sess = &spaceMemberSession{botID: ho.ToBotID, status: "idle", pending: map[string]bool{}}
			rt.sessions[ho.ToBotID] = sess
		}
		sess.queue = append(sess.queue, &spaceInvoke{
			spaceID:           spaceID,
			sessionID:         sessionID,
			botID:             ho.ToBotID,
			runID:             "run-" + newID(),
			source:            "handoff",
			instruction:       ho.Reason,
			hop:               ho.Hop,
			chainID:           ho.ChainID,
			dispatchedBy:      ho.FromBotName,
			triggerSeq:        ho.TriggerSeq,
			expectedCancelGen: ho.CancelGen,
		})
		changed = true
	}

	// Restore active resource claims, dropping expired claims or claims held by expired runs.
	for _, c := range snap.Claims {
		if c.ID == "" {
			continue
		}
		if (c.ExpiresAt > 0 && c.ExpiresAt <= ts) || (c.RunID != "" && expiredRuns[c.RunID]) {
			changed = true
			continue
		}
		cp := c
		rt.claims[c.ID] = &cp
	}
	h.spaceMu.Unlock()

	for _, w := range expiredBatchWorkers {
		h.recordBatchFailure(spaceID, sessionID, w.batchID, w.runID, w.errMsg)
	}
	if changed {
		h.persistSpaceRuntime(spaceID, sessionID)
	}
}

func (h *Host) registerSpaceRunLeaseLocked(rt *spaceRuntime, run *spaceRun) {
	if rt == nil || run == nil {
		return
	}
	if rt.leases == nil {
		rt.leases = map[string]*SpaceRunLease{}
	}
	ts := now()
	rt.leases[run.botID] = &SpaceRunLease{
		RunID:       run.runID,
		BotID:       spaceRoleID(run.botID),
		WorkerID:    spaceWorkerField(run.botID),
		BotName:     run.botName,
		BootID:      h.bootID,
		BatchID:     run.batchID,
		Source:      run.source,
		StartedAt:   ts,
		HeartbeatAt: ts,
		ExpiresAt:   ts + spaceRunLeaseTTL.Milliseconds(),
	}
}

func (h *Host) touchSpaceRunLeaseLocked(rt *spaceRuntime, botID, runID string) {
	if rt == nil || rt.leases == nil {
		return
	}
	if lease, ok := rt.leases[botID]; ok && lease != nil && (runID == "" || lease.RunID == runID) {
		ts := now()
		lease.HeartbeatAt = ts
		lease.ExpiresAt = ts + spaceRunLeaseTTL.Milliseconds()
	}
}

func (h *Host) releaseSpaceRunLeaseLocked(rt *spaceRuntime, botID, runID string) {
	if rt == nil || rt.leases == nil {
		return
	}
	if lease, ok := rt.leases[botID]; ok && lease != nil && (runID == "" || lease.RunID == runID) {
		delete(rt.leases, botID)
	}
}

// sweepExpiredSpaceRuntime scans one runtime for expired run leases and claims,
// releasing them and returning the number of cleaned entries.
func (h *Host) sweepSpaceRuntimeNow(spaceID, sessionID string) int {
	runKey := spaceRunKey(spaceID, sessionID)
	ts := now()
	cleaned := 0
	var expiredBatchWorkers []struct {
		batchID string
		runID   string
	}
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return 0
	}
	expiredRuns := map[string]bool{}
	for botID, lease := range rt.leases {
		if lease == nil {
			delete(rt.leases, botID)
			cleaned++
			continue
		}
		if lease.ExpiresAt > 0 && lease.ExpiresAt <= ts {
			sess := rt.sessions[botID]
			// Only reap if session has no active live heartbeat newer than expiry.
			if sess == nil || sess.activeRun == nil || sess.lastAgentEventAt <= lease.HeartbeatAt {
				delete(rt.leases, botID)
				if lease.RunID != "" {
					expiredRuns[lease.RunID] = true
				}
				if lease.BatchID != "" && lease.RunID != "" {
					expiredBatchWorkers = append(expiredBatchWorkers, struct {
						batchID string
						runID   string
					}{batchID: lease.BatchID, runID: lease.RunID})
				}
				cleaned++
			}
		}
	}
	for id, claim := range rt.claims {
		if claim == nil || (claim.ExpiresAt > 0 && claim.ExpiresAt <= ts) || (claim.RunID != "" && expiredRuns[claim.RunID]) {
			delete(rt.claims, id)
			cleaned++
		}
	}
	h.spaceMu.Unlock()

	for _, w := range expiredBatchWorkers {
		h.recordBatchFailure(spaceID, sessionID, w.batchID, w.runID, "任务租约已超时")
	}
	if cleaned > 0 {
		h.persistSpaceRuntime(spaceID, sessionID)
		h.pushSpaceLive(spaceID, sessionID)
	}
	return cleaned
}

func (h *Host) startSpaceSweeper() {
	stop := make(chan struct{})
	h.sweeperStop = stop
	h.sweeperDone = make(chan struct{})
	go func() {
		defer close(h.sweeperDone)
		ticker := time.NewTicker(spaceSweeperInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				h.spaceMu.Lock()
				keys := make([]string, 0, len(h.spaceRuntimes))
				for k, rt := range h.spaceRuntimes {
					if rt != nil && !rt.closing {
						keys = append(keys, k)
					}
				}
				h.spaceMu.Unlock()
				for _, k := range keys {
					spaceID, sessionID := splitSpaceRunKey(k)
					h.sweepSpaceRuntimeNow(spaceID, sessionID)
					h.recycleIdleSpaceWorkers(spaceID, sessionID, now())
				}
			}
		}
	}()
}

func (h *Host) stopSpaceSweeper() {
	if h.sweeperStop != nil {
		close(h.sweeperStop)
		h.sweeperStop = nil
	}
	if h.sweeperDone != nil {
		<-h.sweeperDone
		h.sweeperDone = nil
	}
}

// resumeSpaceQueuedTasks pumps any idle members with recovered durable queued tasks.
func (h *Host) resumeSpaceQueuedTasks(ctx context.Context, spaceID, sessionID string) int {
	_ = ctx
	h.restoreSpaceRuntime(spaceID, sessionID)
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var bots []string
	if rt != nil && !rt.closing {
		for botID, sess := range rt.sessions {
			if sess != nil && len(sess.queue) > 0 && sess.activeRun == nil && sess.connecting == nil && sess.status != "running" {
				bots = append(bots, botID)
			}
		}
	}
	h.spaceMu.Unlock()
	for _, botID := range bots {
		h.pumpSpaceQueue(spaceID, sessionID, botID)
	}
	return len(bots)
}
