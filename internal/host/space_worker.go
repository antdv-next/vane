package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Send strategies a user can pick for one space message.
const (
	// spaceStrategyQueue appends the message behind the target's current work.
	spaceStrategyQueue = "queue"
	// spaceStrategyInterrupt cancels only the target's current turn and runs the
	// message next; its queue and every other member stay untouched.
	spaceStrategyInterrupt = "interrupt"
	// spaceStrategySpawn runs the message in a new parallel instance of the
	// target and leaves its existing instances alone.
	spaceStrategySpawn = "spawn"
)

const (
	defaultSpaceRoleWorkers    = 3
	defaultSpaceSessionWorkers = 8
	maxSpaceRoleWorkers        = 10
	maxSpaceSessionWorkers     = 20

	spaceContextHandoffRunes = 3000 // budget of one <context-handoff>
	spaceLeaderHandoffRunes  = 1500 // the Leader's own note inside it
	spaceOverviewRunes       = 600
)

// spaceInterruptForceTimeout is how long an interrupted turn may take to settle
// before its agent session is torn down so the new instruction can run.
const spaceInterruptForceTimeout = 1500 * time.Millisecond

// SpaceSendOptions carries the per-message options of SendSpaceWithOptions.
type SpaceSendOptions struct {
	// Strategy is "queue" (default), "interrupt" or "spawn".
	Strategy string `json:"strategy,omitempty"`
	// IdempotencyKey deduplicates retried calls when non-empty.
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	// implicit marks a strategy the host chose on the user's behalf. It is not
	// recorded, so it does not bind what the Leader dispatches afterwards.
	implicit bool
}

func normalizeSpaceStrategy(raw string) (string, error) {
	switch s := strings.TrimSpace(raw); s {
	case "", spaceStrategyQueue:
		return spaceStrategyQueue, nil
	case spaceStrategyInterrupt:
		return spaceStrategyInterrupt, nil
	case spaceStrategySpawn:
		return spaceStrategySpawn, nil
	default:
		return "", fmt.Errorf("不支持的发送策略：%s", s)
	}
}

// spaceWorkerCancel is the state captured under spaceMu when a member's current
// turn is asked to stop.
type spaceWorkerCancel struct {
	busy          bool
	alreadyAsked  bool // a stop was already pending before this request
	runID         string
	connectCancel context.CancelFunc
}

// markSpaceWorkerCancelLocked flags a busy member as cancelling. Its queue is
// left alone. Callers hold spaceMu and pass the result to cancelSpaceWorkerTurn
// after unlocking.
func markSpaceWorkerCancelLocked(sess *spaceMemberSession) spaceWorkerCancel {
	if sess == nil {
		return spaceWorkerCancel{}
	}
	if sess.activeRun == nil && sess.connecting == nil && sess.status != "running" && sess.status != "connecting" {
		return spaceWorkerCancel{}
	}
	c := spaceWorkerCancel{
		busy:          true,
		alreadyAsked:  sess.cancelRequestedAt > 0,
		connectCancel: sess.connectCancel,
	}
	if sess.activeRun != nil {
		c.runID = sess.activeRun.runID
	}
	sess.cancelRequestedAt = now()
	return c
}

// cancelSpaceWorkerTurn stops the turn captured by markSpaceWorkerCancelLocked.
// Whatever is queued behind it starts once the turn settles, or once the
// watchdog tears down an unresponsive session.
func (h *Host) cancelSpaceWorkerTurn(ctx context.Context, spaceID, sessionID, botID string, c spaceWorkerCancel) {
	if !c.busy {
		return
	}
	if c.connectCancel != nil {
		c.connectCancel()
	}
	// Armed before the sidecar call so a hung agent cannot postpone it.
	h.scheduleSpaceCancelWatchdog(spaceID, sessionID, botID, c.runID, spaceInterruptForceTimeout)
	if sc := h.aliveSidecar(); sc != nil {
		cancelCtx, cancel := context.WithTimeout(ctx, spaceCancelForceTimeout)
		defer cancel()
		_ = sc.call(cancelCtx, "cancel", map[string]any{"key": spaceSessionKey(spaceID, sessionID, botID)}, nil)
	}
}

// interruptSpaceWorkerWith puts invs, all for one instance, at the head of its
// queue in order and cancels only that instance's current turn. An idle instance
// starts right away with idleSource (when non-empty) so its prompt does not claim
// a running turn was interrupted. It reports whether a turn was interrupted.
func (h *Host) interruptSpaceWorkerWith(ctx context.Context, idleSource string, invs ...*spaceInvoke) (bool, error) {
	if len(invs) == 0 {
		return false, nil
	}
	inv := invs[0]
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(spaceRunKey(inv.spaceID, inv.sessionID))
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return false, errors.New("协作会话已关闭")
	}
	if inv.expectedCancelGen != currentSpaceCancelGen && inv.expectedCancelGen != rt.cancelGen {
		h.spaceMu.Unlock()
		return false, errors.New("本轮协作已被取消")
	}
	sess := rt.sessions[inv.botID]
	if sess == nil {
		sess = &spaceMemberSession{botID: inv.botID, status: "idle", pending: map[string]bool{}}
		rt.sessions[inv.botID] = sess
	}
	c := markSpaceWorkerCancelLocked(sess)
	if c.busy && inv.source == "dispatch" && sess.activeRun != nil && sess.activeRun.batchID != "" {
		if oldBatch := rt.batches[sess.activeRun.batchID]; oldBatch != nil {
			if oldRes := oldBatch.results[sess.activeRun.runID]; oldRes != nil {
				oldRes.superseded = true
			}
		}
	}
	for _, it := range invs {
		if !c.busy && idleSource != "" {
			it.source = idleSource
		}
		// Bound to this generation: "stop all" must also drop an interrupt that
		// has been popped from the queue but not started yet.
		it.expectedCancelGen = rt.cancelGen
		it.front = true
	}
	inv.interrupted = c.busy
	sess.queue = append(append([]*spaceInvoke(nil), invs...), sess.queue...)
	h.spaceMu.Unlock()

	h.persistSpaceRuntime(inv.spaceID, inv.sessionID)
	h.pushSpaceLive(inv.spaceID, inv.sessionID)
	if !c.busy {
		h.pumpSpaceQueue(inv.spaceID, inv.sessionID, inv.botID)
		return false, nil
	}
	h.cancelSpaceWorkerTurn(ctx, inv.spaceID, inv.sessionID, inv.botID, c)
	return true, nil
}

// cancelSpaceWorker stops only the current turn of one member and keeps its
// queue, so the next queued task runs afterwards. Asking again while the turn is
// still stopping forcibly terminates it.
func (h *Host) cancelSpaceWorker(ctx context.Context, spaceID, sessionID, workerID string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sessMeta, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sessMeta.ID

	h.spaceMu.Lock()
	var c spaceWorkerCancel
	if rt := h.spaceRuntimes[spaceRunKey(spaceID, sessionID)]; rt != nil && !rt.closing {
		c = markSpaceWorkerCancelLocked(rt.sessions[workerID])
	}
	h.spaceMu.Unlock()
	h.pushSpaceLive(spaceID, sessionID)
	if c.alreadyAsked {
		h.forceTerminateSpaceMemberRun(spaceID, sessionID, workerID, c.runID, "已强制停止")
		return nil
	}
	h.cancelSpaceWorkerTurn(ctx, spaceID, sessionID, workerID, c)
	return nil
}

func (h *Host) spaceActorName(sp Space, actorID string) string {
	if bot, _, _, ok := h.resolveSpaceActor(sp, actorID); ok && strings.TrimSpace(bot.Name) != "" {
		return bot.Name
	}
	return h.botDisplayName(actorID)
}

func (h *Host) noticeSpaceInterrupted(runKey string, names []string) {
	if len(names) == 0 {
		return
	}
	h.emitSpace(runKey, Event{
		"type":  "notice",
		"level": "info",
		"text":  fmt.Sprintf("已打断 %s 的当前任务，优先处理新指示（原有排队保留，其他成员不受影响）", strings.Join(names, "、")),
		"t":     now(),
	})
}

// ------------------------------------------------------------ instance identity
//
// A member bot is a role that may run several instances in one session. The main
// instance is identified by the bot id itself, so existing data stays valid;
// parallel ones by "<botID>~<slot>" with slot >= 2. Events and API payloads
// always carry the bot id in botId and add workerId / instanceName only for
// parallel instances.

func splitSpaceWorkerID(actorID string) (roleID string, slot int) {
	if i := strings.LastIndexByte(actorID, '~'); i > 0 {
		if n, err := strconv.Atoi(actorID[i+1:]); err == nil && n > 1 && strconv.Itoa(n) == actorID[i+1:] {
			return actorID[:i], n
		}
	}
	return actorID, 1
}

func spaceWorkerID(roleID string, slot int) string {
	if slot < 2 {
		return roleID
	}
	return roleID + "~" + strconv.Itoa(slot)
}

func spaceRoleID(actorID string) string {
	roleID, _ := splitSpaceWorkerID(actorID)
	return roleID
}

// spaceWorkerField is the workerId to publish: empty for a main instance.
func spaceWorkerField(actorID string) string {
	if _, slot := splitSpaceWorkerID(actorID); slot > 1 {
		return actorID
	}
	return ""
}

// spaceActorID is the inverse of publishing botId + workerId.
func spaceActorID(botID, workerID string) string {
	if workerID != "" {
		return workerID
	}
	return botID
}

func spaceInstanceName(roleName string, slot int) string {
	if slot < 2 {
		return roleName
	}
	return fmt.Sprintf("%s #%d", roleName, slot)
}

func spaceRoleName(instanceName string, slot int) string {
	if slot < 2 {
		return instanceName
	}
	return strings.TrimSuffix(instanceName, fmt.Sprintf(" #%d", slot))
}

func stampSpaceActor(ev Event, actorID, name string) Event {
	roleID, slot := splitSpaceWorkerID(actorID)
	ev["botId"] = roleID
	ev["botName"] = spaceRoleName(name, slot)
	if slot > 1 {
		ev["workerId"] = actorID
		ev["instanceName"] = name
	}
	return ev
}

func spaceEventActorID(e Event) string {
	botID, _ := e["botId"].(string)
	workerID, _ := e["workerId"].(string)
	return spaceActorID(botID, workerID)
}

func spaceEventActorName(e Event) string {
	if name, _ := e["instanceName"].(string); name != "" {
		return name
	}
	name, _ := e["botName"].(string)
	return name
}

func (ms SpaceMemberState) actorID() string { return spaceActorID(ms.BotID, ms.WorkerID) }

func (c SpaceResourceClaim) actorID() string { return spaceActorID(c.BotID, c.WorkerID) }

func (e SpaceDispatchEntry) actorID() string { return spaceActorID(e.BotID, e.WorkerID) }

func (e SpaceDispatchEntry) displayName() string {
	if e.InstanceName != "" {
		return e.InstanceName
	}
	return e.BotName
}

func newSpaceMemberState(actorID string) SpaceMemberState {
	return SpaceMemberState{BotID: spaceRoleID(actorID), WorkerID: spaceWorkerField(actorID)}
}

// workerIDs lists the parallel instances of one bot recorded in a session.
func (s *spaceStore) workerIDs(spaceID, sessionID, roleID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSessionLocked(spaceID, sessionID) {
		return nil
	}
	var out []string
	for actorID, ms := range s.loadStatesLocked(spaceRunKey(spaceID, sessionID)) {
		if role, slot := splitSpaceWorkerID(actorID); slot > 1 && role == roleID && !ms.Closed {
			out = append(out, actorID)
		}
	}
	sortSpaceWorkerIDs(out)
	return out
}

// lastWorkerSlot is the highest slot on record for a bot, closed instances included.
func (s *spaceStore) lastWorkerSlot(spaceID, sessionID, roleID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := 1
	if s.hasSessionLocked(spaceID, sessionID) {
		for actorID := range s.loadStatesLocked(spaceRunKey(spaceID, sessionID)) {
			if role, slot := splitSpaceWorkerID(actorID); role == roleID {
				last = max(last, slot)
			}
		}
	}
	return last
}

func sortSpaceWorkerIDs(ids []string) {
	sort.Slice(ids, func(i, j int) bool {
		_, a := splitSpaceWorkerID(ids[i])
		_, b := splitSpaceWorkerID(ids[j])
		return a < b
	})
}

// spaceWorkerIDsLocked also covers instances restored from runtime.json whose
// member state never reached the disk. Callers hold spaceMu; rt may be nil.
func (h *Host) spaceWorkerIDsLocked(rt *spaceRuntime, spaceID, sessionID, roleID string) []string {
	ids := h.spaces.workerIDs(spaceID, sessionID, roleID)
	if rt == nil {
		return ids
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		seen[id] = true
	}
	for actorID := range rt.sessions {
		if role, slot := splitSpaceWorkerID(actorID); slot > 1 && role == roleID && !seen[actorID] {
			ids = append(ids, actorID)
		}
	}
	sortSpaceWorkerIDs(ids)
	return ids
}

func (h *Host) spaceWorkerIDs(spaceID, sessionID, roleID string) []string {
	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	return h.spaceWorkerIDsLocked(h.spaceRuntimes[spaceRunKey(spaceID, sessionID)], spaceID, sessionID, roleID)
}

// ------------------------------------------------------------ spawning

func spaceWorkerLimits(sp Space) (perRole, perSession int) {
	perRole, perSession = sp.MaxRoleWorkers, sp.MaxSessionWorkers
	if perRole <= 0 {
		perRole = defaultSpaceRoleWorkers
	}
	if perSession <= 0 {
		perSession = defaultSpaceSessionWorkers
	}
	return perRole, perSession
}

func spaceWorkerActive(sess *spaceMemberSession) bool {
	return sess != nil && (sess.starting || sess.activeRun != nil || sess.connecting != nil ||
		sess.status == "running" || sess.status == "connecting" || len(sess.queue) > 0)
}

// checkSpaceSpawnLocked reports why one more instance of each role in roleIDs
// cannot be started. Idle instances do not count towards the limits.
func (h *Host) checkSpaceSpawnLocked(sp Space, rt *spaceRuntime, roleIDs ...string) error {
	return h.checkSpaceSpawnWithPendingLocked(sp, rt, nil, roleIDs...)
}

// checkSpaceSpawnWithPendingLocked is checkSpaceSpawnLocked plus pendingActors:
// non-spawn instances from the same dispatch batch that are about to start and
// therefore also occupy concurrency slots.
func (h *Host) checkSpaceSpawnWithPendingLocked(sp Space, rt *spaceRuntime, pendingActors map[string]bool, roleIDs ...string) error {
	leaderID := spaceLeaderTargetID(sp)
	active := map[string]int{}
	total := 0
	for actorID, sess := range rt.sessions {
		if roleID := spaceRoleID(actorID); roleID != leaderID && spaceWorkerActive(sess) {
			active[roleID]++
			total++
		}
	}
	for actorID := range pendingActors {
		if roleID := spaceRoleID(actorID); roleID != leaderID && !spaceWorkerActive(rt.sessions[actorID]) {
			active[roleID]++
			total++
		}
	}
	members := map[string]bool{}
	for _, id := range sp.MemberBotIDs {
		members[id] = true
	}
	perRole, perSession := spaceWorkerLimits(sp)
	for _, roleID := range roleIDs {
		if roleID == leaderID || roleID == spaceLeaderBotID {
			return errors.New("超管只能有一个实例，不能新开并行")
		}
		if !members[roleID] {
			return fmt.Errorf("成员不存在：%s", roleID)
		}
		if active[roleID] >= perRole {
			return fmt.Errorf("@%s 的并行数已达上限（%d），请等待其中一个完成，或在协作空间设置中调高", h.botDisplayName(roleID), perRole)
		}
		if total >= perSession {
			return fmt.Errorf("本会话的并行数已达上限（%d），请等待其中一个完成，或在协作空间设置中调高", perSession)
		}
		active[roleID]++
		total++
	}
	return nil
}

func (h *Host) checkSpaceSpawn(sp Space, sessionID string, actorIDs []string) error {
	roleIDs := make([]string, 0, len(actorIDs))
	for _, id := range actorIDs {
		roleIDs = append(roleIDs, spaceRoleID(id))
	}
	h.restoreSpaceRuntime(sp.ID, sessionID)
	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	rt := h.spaceRuntimeLocked(spaceRunKey(sp.ID, sessionID))
	if rt == nil || rt.closing {
		return errors.New("协作会话已关闭")
	}
	return h.checkSpaceSpawnLocked(sp, rt, roleIDs...)
}

// reserveSpaceWorkerLocked allocates a new instance of roleID with a slot that
// was never used in this session. The caller must follow up with
// startReservedSpaceWorker, until which the instance counts as active.
func (h *Host) reserveSpaceWorkerLocked(sp Space, rt *spaceRuntime, sessionID, roleID string) (string, error) {
	return h.reserveSpaceWorkerWithPendingLocked(sp, rt, sessionID, roleID, nil)
}

func (h *Host) reserveSpaceWorkerWithPendingLocked(sp Space, rt *spaceRuntime, sessionID, roleID string, pendingActors map[string]bool) (string, error) {
	if err := h.checkSpaceSpawnWithPendingLocked(sp, rt, pendingActors, roleID); err != nil {
		return "", err
	}
	last := max(rt.workerSlots[roleID], h.spaces.lastWorkerSlot(sp.ID, sessionID, roleID))
	for _, id := range h.spaceWorkerIDsLocked(rt, sp.ID, sessionID, roleID) {
		_, slot := splitSpaceWorkerID(id)
		last = max(last, slot)
	}
	if rt.workerSlots == nil {
		rt.workerSlots = map[string]int{}
	}
	rt.workerSlots[roleID] = last + 1
	workerID := spaceWorkerID(roleID, last+1)
	rt.sessions[workerID] = &spaceMemberSession{
		botID:    workerID,
		status:   "idle",
		pending:  map[string]bool{},
		starting: true,
	}
	h.spaces.setMemberState(sp.ID, sessionID, workerID, func(*SpaceMemberState) {})
	return workerID, nil
}

// startReservedSpaceWorker hands inv to the instance reserved for it. Going
// through the queue makes the task durable before the agent is opened.
func (h *Host) startReservedSpaceWorker(inv *spaceInvoke) {
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[spaceRunKey(inv.spaceID, inv.sessionID)]
	var sess *spaceMemberSession
	if rt != nil && !rt.closing {
		sess = rt.sessions[inv.botID]
	}
	if sess == nil || inv.expectedCancelGen != rt.cancelGen {
		if sess != nil {
			sess.starting = false
		}
		h.spaceMu.Unlock()
		h.recordBatchFailure(inv.spaceID, inv.sessionID, inv.batchID, inv.runID, "已取消")
		h.pushSpaceLive(inv.spaceID, inv.sessionID)
		return
	}
	sess.queue = append(sess.queue, inv)
	sess.starting = false
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(inv.spaceID, inv.sessionID)
	h.pushSpaceLive(inv.spaceID, inv.sessionID)
	h.pumpSpaceQueue(inv.spaceID, inv.sessionID, inv.botID)
}

func (h *Host) clearSpaceWorkerStarting(spaceID, sessionID, actorID string) {
	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	if rt := h.spaceRuntimes[spaceRunKey(spaceID, sessionID)]; rt != nil {
		if sess := rt.sessions[actorID]; sess != nil {
			sess.starting = false
		}
	}
}

func (h *Host) noticeSpaceSpawned(runKey, workerID string) {
	h.emitSpace(runKey, Event{
		"type":  "notice",
		"level": "info",
		"text":  fmt.Sprintf("已新开并行实例 @%s，不影响 @%s 的现有任务", h.botDisplayName(workerID), h.botDisplayName(spaceRoleID(workerID))),
		"t":     now(),
	})
}

// spawnSpaceQueuedTask moves one queued task of a member into a new instance.
// The task leaves the queue in the same critical section that reserves the
// instance, so a repeated call cannot spawn it twice.
func (h *Host) spawnSpaceQueuedTask(_ context.Context, spaceID, sessionID, actorID, runID string) error {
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

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var target *spaceInvoke
	index := -1
	if rt != nil && !rt.closing && rt.sessions[actorID] != nil {
		for i, inv := range rt.sessions[actorID].queue {
			if inv.runID == runID {
				target, index = inv, i
				break
			}
		}
	}
	if target == nil {
		h.spaceMu.Unlock()
		h.pushSpaceLive(spaceID, sessionID)
		return errors.New("该排队任务已开始或不存在")
	}
	// Taken out first: an instance that only had this task queued frees its place.
	sess := rt.sessions[actorID]
	queue := sess.queue
	sess.queue = append(append([]*spaceInvoke(nil), queue[:index]...), queue[index+1:]...)
	workerID, err := h.reserveSpaceWorkerLocked(sp, rt, sessionID, spaceRoleID(actorID))
	if err != nil {
		sess.queue = queue
		h.spaceMu.Unlock()
		return err
	}
	moved := *target
	moved.botID = workerID
	moved.expectedCancelGen = rt.cancelGen
	moved.front, moved.interrupted = false, false
	if moved.source == "interrupt" {
		moved.source = "mention"
	}
	if b := rt.batches[moved.batchID]; b != nil {
		if res := b.results[moved.runID]; res != nil {
			res.botID = workerID
			res.botName = h.botDisplayName(workerID)
		}
	}
	h.spaceMu.Unlock()
	h.noticeSpaceSpawned(runKey, workerID)
	h.startReservedSpaceWorker(&moved)
	return nil
}

// reserveSpaceDispatchWorkersLocked gives every spawn entry its own instance.
// Entries that cannot get one are rejected when the user asked for the spawn;
// when it was the Leader's idea they queue on the main instance instead.
func (h *Host) reserveSpaceDispatchWorkersLocked(sp Space, rt *spaceRuntime, sessionID string, entries []SpaceDispatchEntry) (rejected map[string]error, fallbacks []string) {
	rejected = map[string]error{}
	// Count non-spawn targets in the same batch that are still idle right now,
	// so fan-out cannot exceed per-role or per-session limits.
	pendingActors := map[string]bool{}
	for _, e := range entries {
		if e.Strategy != spaceStrategySpawn {
			pendingActors[e.actorID()] = true
		}
	}
	for i := range entries {
		e := &entries[i]
		if e.Strategy != spaceStrategySpawn {
			continue
		}
		workerID, err := h.reserveSpaceWorkerWithPendingLocked(sp, rt, sessionID, e.BotID, pendingActors)
		switch {
		case err == nil:
			e.WorkerID = workerID
			e.InstanceName = h.botDisplayName(workerID)
		case e.StrategyLocked:
			rejected[e.RunID] = err
		default:
			e.Strategy = ""
			pendingActors[e.actorID()] = true
			if text := fmt.Sprintf("%s；超出的任务改为排队执行", err.Error()); !slices.Contains(fallbacks, text) {
				fallbacks = append(fallbacks, text)
			}
		}
	}
	return rejected, fallbacks
}

// ------------------------------------------------------------ dispatch strategies

// lockedSpaceStrategy returns the strategy the user explicitly picked for the
// message this Leader turn answers, or "" when the Leader may choose. It is read
// back from the transcript, so it survives queueing and restarts.
func (h *Host) lockedSpaceStrategy(run *spaceRun) string {
	if run == nil || !run.isLead {
		return ""
	}
	return h.userSpaceStrategy(spaceRunKey(run.spaceID, run.sessionID), run.source, run.triggerSeq)
}

func (h *Host) userSpaceStrategy(runKey, source string, triggerSeq int64) string {
	// Other sources use triggerSeq as a read cursor, not as a user message.
	if triggerSeq <= 0 || (source != "lead" && source != "interrupt") {
		return ""
	}
	for _, e := range h.spaces.recentTranscript(runKey, triggerSeq-1, triggerSeq+1, 0) {
		if eventSeq(e) != triggerSeq || e["type"] != "user_message" || e["mentions"] != nil {
			continue
		}
		if s, _ := e["strategy"].(string); s == spaceStrategyInterrupt || s == spaceStrategySpawn {
			return s
		}
	}
	return ""
}

func normalizeDispatchStrategy(raw string) string {
	switch s := strings.ToLower(strings.TrimSpace(raw)); s {
	case spaceStrategyInterrupt, spaceStrategySpawn:
		return s
	default:
		return ""
	}
}

func looseJSONText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return trimmed
}

var spaceInstanceRefRe = regexp.MustCompile(`^(.*?)\s*#\s*(\d+)$`)

// splitSpaceInstanceRef splits "前端 #2" or "bot-fe~2"; slot is 0 for neither.
func splitSpaceInstanceRef(ref string) (role string, slot int) {
	if roleID, n := splitSpaceWorkerID(ref); n > 1 {
		return roleID, n
	}
	m := spaceInstanceRefRe.FindStringSubmatch(strings.TrimSpace(ref))
	if m == nil {
		return "", 0
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n < 1 {
		return "", 0
	}
	return m[1], n
}

// parseSpaceWorkerHint reads the workerId of a dispatch: the instance id, "#2"
// or a bare slot number.
func parseSpaceWorkerHint(roleID, hint string) (slot int, ok bool) {
	if hint == roleID {
		return 1, true
	}
	if n, err := strconv.Atoi(hint); err == nil {
		return n, n >= 1
	}
	if role, n := splitSpaceWorkerID(hint); n > 1 {
		return n, role == roleID
	}
	if _, n := splitSpaceInstanceRef(hint); n > 0 {
		return n, true
	}
	// Not an instance reference at all ("main", "none"): no particular instance.
	return 1, true
}

func (h *Host) hasSpaceWorker(spaceID, sessionID, workerID string) bool {
	for _, id := range h.spaceWorkerIDs(spaceID, sessionID, spaceRoleID(workerID)) {
		if id == workerID {
			return true
		}
	}
	return false
}

func (h *Host) dropUnknownSpaceWorkers(sp Space, sessionID string, items []spaceDispatchItem, diag *spaceDispatchDiag) []spaceDispatchItem {
	kept := make([]spaceDispatchItem, 0, len(items))
	for _, it := range items {
		if it.WorkerID != "" && !h.hasSpaceWorker(sp.ID, sessionID, it.WorkerID) {
			diag.invalidTargets = append(diag.invalidTargets, h.botDisplayName(it.WorkerID))
			continue
		}
		kept = append(kept, it)
	}
	return kept
}

// newSpaceDispatchEntry applies the user's locked strategy, if any, to one task.
func (h *Host) newSpaceDispatchEntry(it spaceDispatchItem, locked string) SpaceDispatchEntry {
	e := SpaceDispatchEntry{
		RunID:    "run-" + newID(),
		BotID:    it.To,
		BotName:  h.botDisplayName(it.To),
		Task:     it.Task,
		Strategy: it.Strategy,
		Handoff:  it.Handoff,

		sequential: it.Sequential,
	}
	if locked != "" {
		e.Strategy = locked
		e.StrategyLocked = true
	}
	if it.WorkerID != "" && e.Strategy != spaceStrategySpawn {
		e.WorkerID = it.WorkerID
		e.InstanceName = h.botDisplayName(it.WorkerID)
	}
	return e
}

// resolveSpaceWakeInstance also accepts an existing parallel instance. It never
// creates one: space_wake cannot spawn.
func (h *Host) resolveSpaceWakeInstance(sp Space, sessionID, to string) (Bot, bool) {
	if bot, ok := h.resolveSpaceWakeTarget(sp, to); ok {
		return bot, true
	}
	role, slot := splitSpaceInstanceRef(strings.TrimPrefix(strings.TrimSpace(to), "@"))
	if slot < 1 {
		return Bot{}, false
	}
	bot, ok := h.resolveSpaceWakeTarget(sp, role)
	if !ok || slot == 1 {
		return bot, ok
	}
	workerID := spaceWorkerID(bot.ID, slot)
	if !h.hasSpaceWorker(sp.ID, sessionID, workerID) {
		return Bot{}, false
	}
	worker, _, _, ok := h.resolveSpaceActor(sp, workerID)
	return worker, ok
}

// ------------------------------------------------------------ prompts

// spaceInstanceOverview describes what the other members are doing, one line per
// instance, skipping idle members that have no parallel instance.
func (h *Host) spaceInstanceOverview(sp Space, sessionID, excludeActorID string) string {
	members := h.spaceMembersLive(sp, sessionID)
	instances := map[string]int{}
	for _, m := range members {
		instances[m.BotID]++
	}
	tasks := map[string]string{}
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[spaceRunKey(sp.ID, sessionID)]; rt != nil {
		for actorID, sess := range rt.sessions {
			if sess != nil && sess.activeRun != nil {
				tasks[actorID] = oneLine(sess.activeRun.task, 60)
			}
		}
	}
	h.spaceMu.Unlock()

	var lines []string
	for _, m := range members {
		actorID := spaceActorID(m.BotID, m.WorkerID)
		busy := m.Status == "running" || m.Status == "connecting"
		if m.IsLead || actorID == excludeActorID || (!busy && m.Queued == 0 && instances[m.BotID] < 2) {
			continue
		}
		name := m.InstanceName
		if name == "" {
			name = m.BotName
		}
		state := "空闲"
		if busy {
			state = "运行中"
		}
		line := fmt.Sprintf("- %s（%s）：%s", name, actorID, state)
		if task := tasks[actorID]; task != "" {
			line += "，任务：" + task
		}
		if m.Queued > 0 {
			line += fmt.Sprintf("，排队 %d 项", m.Queued)
		}
		if m.WorktreeBranch != "" {
			line += "，分支 " + m.WorktreeBranch
		}
		lines = append(lines, line)
	}
	return truncateRunes(strings.Join(lines, "\n"), spaceOverviewRunes)
}

func leaderHandoffNote(note string) string {
	note = strings.TrimSpace(note)
	if note == "" {
		return ""
	}
	return "<context-handoff>\n## 超管交接说明\n" + truncateRunes(note, spaceLeaderHandoffRunes) + "\n</context-handoff>"
}

// buildSpaceContextHandoff is the background a new parallel instance starts
// with. The space SOUL and MEMORY are not repeated here because the first prompt
// already carries them in <space-context>.
func buildSpaceContextHandoff(bot Bot, leaderNote, recent, overview string) string {
	roleID, slot := splitSpaceWorkerID(bot.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "你是「%s」的并行实例 #%d（workerId: %s，角色 botId: %s），上下文是全新的，看不到其他实例的对话。只负责下面交给你的任务，不要接手其他实例正在做的事。\n",
		spaceRoleName(bot.Name, slot), slot, bot.ID, roleID)
	if note := strings.TrimSpace(leaderNote); note != "" {
		b.WriteString("\n## 超管交接说明\n" + truncateRunes(note, spaceLeaderHandoffRunes) + "\n")
	}
	if overview != "" {
		b.WriteString("\n## 其他成员的运行情况\n" + overview + "\n")
	}
	const heading = "\n## 近期消息摘要\n"
	budget := spaceContextHandoffRunes - len([]rune(b.String())) - len([]rune(heading)) - 2
	if recent = strings.TrimSpace(recent); recent != "" && budget > 0 {
		// Newest messages matter most, so trim from the start.
		if r := []rune(recent); len(r) > budget {
			recent = "…" + string(r[len(r)-budget:])
		}
		b.WriteString(heading + recent + "\n")
	}
	return "<context-handoff>\n" + b.String() + "</context-handoff>"
}

// spaceLeaderDispatchHint tells the Leader which strategy the user picked and
// which parallel instances it can address.
func (h *Host) spaceLeaderDispatchHint(sp Space, sessionID, source string, triggerSeq int64) string {
	var parts []string
	switch h.userSpaceStrategy(spaceRunKey(sp.ID, sessionID), source, triggerSeq) {
	case spaceStrategySpawn:
		parts = append(parts, "【用户为这条消息选择了「新开并行」：你派发的每一项都会在目标成员的新并行实例中执行，系统会强制采用该策略。请用 <dispatch> 派发，并在 handoff 里写清交接背景】")
	case spaceStrategyInterrupt:
		parts = append(parts, "【用户为这条消息选择了「打断目标」：你派发的目标成员会被打断当前回合并立即执行新任务，系统会强制采用该策略。请只派发给确实需要改变方向的成员】")
	}
	hasWorkers := false
	for _, id := range sp.MemberBotIDs {
		if len(h.spaceWorkerIDs(sp.ID, sessionID, id)) > 0 {
			hasWorkers = true
			break
		}
	}
	if overview := h.spaceInstanceOverview(sp, sessionID, ""); overview != "" {
		if hasWorkers {
			parts = append(parts, "【成员实例】括号内为 workerId，派发时可用它指定继续某个实例；运行中的成员请勿重复派发相同任务：\n"+overview)
		} else {
			parts = append(parts, "【当前成员运行状态】以下成员正在执行或有排队任务，请勿重复派发相同任务：\n"+overview)
		}
	}
	return strings.Join(parts, "\n\n")
}

func allActorsInSet(actors []string, set map[string]bool) bool {
	if len(actors) == 0 {
		return false
	}
	for _, id := range actors {
		if !set[id] {
			return false
		}
	}
	return true
}

// spaceCallbackQueuePreview produces a short user-facing summary for a queued
// Leader callback instead of exposing raw internal prompt text.
func spaceCallbackQueuePreview(results []spaceDispatchResult) string {
	var names []string
	seen := map[string]bool{}
	for _, r := range results {
		name := strings.TrimSpace(r.botName)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, "@"+name)
	}
	switch len(names) {
	case 0:
		return "待汇总成员执行回报"
	case 1:
		return fmt.Sprintf("待汇总 %s 的回报", names[0])
	case 2:
		return fmt.Sprintf("待汇总 %s、%s 的回报", names[0], names[1])
	default:
		return fmt.Sprintf("待汇总 %s、%s 等 %d 项回报", names[0], names[1], len(names))
	}
}

func spaceQueuedTaskPreview(inv *spaceInvoke) string {
	if inv == nil {
		return "排队中的协作任务"
	}
	if p := oneLine(inv.queuePreview, 90); p != "" {
		return p
	}
	if inv.source == "callback" {
		return "待汇总成员执行回报"
	}
	if inv.source == "summarize" {
		return "整理协作空间长期记忆"
	}
	preview := oneLine(inv.instruction, 90)
	if preview == "" {
		preview = spaceAttachmentFallbackPreview(inv.extraBlocks)
	}
	if preview == "" {
		preview = "排队中的协作任务"
	}
	return preview
}
