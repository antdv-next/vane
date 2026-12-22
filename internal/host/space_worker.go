package host

import (
	"context"
	"errors"
	"fmt"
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
)

// spaceInterruptForceTimeout is how long an interrupted turn may take to settle
// before its agent session is torn down so the new instruction can run.
const spaceInterruptForceTimeout = 1500 * time.Millisecond

// SpaceSendOptions carries the per-message options of SendSpaceWithOptions.
type SpaceSendOptions struct {
	// Strategy is "queue" (default) or "interrupt".
	Strategy string `json:"strategy,omitempty"`
	// IdempotencyKey deduplicates retried calls when non-empty.
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
}

func normalizeSpaceStrategy(raw string) (string, error) {
	switch s := strings.TrimSpace(raw); s {
	case "", spaceStrategyQueue:
		return spaceStrategyQueue, nil
	case spaceStrategyInterrupt:
		return spaceStrategyInterrupt, nil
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
		_ = sc.call(ctx, "cancel", map[string]any{"key": spaceSessionKey(spaceID, sessionID, botID)}, nil)
	}
}

// interruptSpaceWorkerWith puts inv at the head of its member's queue and
// cancels only that member's current turn; an idle member starts it right away
// with idleSource (when non-empty) so its prompt does not claim a running turn
// was interrupted. It reports whether a turn was actually interrupted.
func (h *Host) interruptSpaceWorkerWith(ctx context.Context, inv *spaceInvoke, idleSource string) (bool, error) {
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(spaceRunKey(inv.spaceID, inv.sessionID))
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return false, errors.New("协作会话已关闭")
	}
	sess := rt.sessions[inv.botID]
	if sess == nil {
		sess = &spaceMemberSession{botID: inv.botID, status: "idle", pending: map[string]bool{}}
		rt.sessions[inv.botID] = sess
	}
	c := markSpaceWorkerCancelLocked(sess)
	if !c.busy && idleSource != "" {
		inv.source = idleSource
	}
	// Bound to this generation: "stop all" must also drop an interrupt that has
	// been popped from the queue but not started yet.
	inv.expectedCancelGen = rt.cancelGen
	sess.queue = append([]*spaceInvoke{inv}, sess.queue...)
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
