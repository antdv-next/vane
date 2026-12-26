package host

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Space MCP tools exposed to agents through the sidecar; the host owns every
// routing, claim, and coordination decision.
const (
	spaceWakeTool        = "space_wake"
	spaceClaimTool       = "space_claim"
	spaceReleaseTool     = "space_release"
	spaceClaimsTool      = "space_claims"
	spaceBoardGetTool    = "space_board_get"
	spaceBoardUpdateTool = "space_board_update"
)

type spaceWakeRequest struct {
	Key    string `json:"key"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type spaceWakeResult struct {
	OK      bool   `json:"ok"`
	Queued  bool   `json:"queued,omitempty"`
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
}

type spaceClaimRequest struct {
	Key        string `json:"key"`
	Kind       string `json:"kind"`     // file | task
	Resource   string `json:"resource"` // relative path or task id
	TTLSeconds int    `json:"ttlSeconds,omitempty"`
}

type spaceReleaseRequest struct {
	Key      string `json:"key"`
	Kind     string `json:"kind,omitempty"`
	Resource string `json:"resource,omitempty"`
	All      bool   `json:"all,omitempty"`
}

type spaceClaimsRequest struct {
	Key string `json:"key"`
}

type spaceBoardGetRequest struct {
	Key string `json:"key"`
}

type spaceBoardUpdateRequest struct {
	Key        string                      `json:"key"`
	Goal       *string                     `json:"goal,omitempty"`
	Tasks      []SpaceBoardTaskPatch       `json:"tasks,omitempty"`
	Decisions  []SpaceBoardDecisionPatch   `json:"decisions,omitempty"`
	Issues     []SpaceBoardIssuePatch      `json:"issues,omitempty"`
	Acceptance []SpaceBoardAcceptancePatch `json:"acceptance,omitempty"`
}

// onSidecarCall answers requests the sidecar makes back to the host.
func (h *Host) onSidecarCall(method string, params json.RawMessage) (any, error) {
	switch method {
	case spaceWakeTool:
		var req spaceWakeRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("space_wake 参数无效：%w", err)
		}
		return h.requestSpaceWake(req), nil
	case spaceClaimTool:
		var req spaceClaimRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("space_claim 参数无效：%w", err)
		}
		return h.requestSpaceClaim(req), nil
	case spaceReleaseTool:
		var req spaceReleaseRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("space_release 参数无效：%w", err)
		}
		return h.requestSpaceRelease(req), nil
	case spaceClaimsTool:
		var req spaceClaimsRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("space_claims 参数无效：%w", err)
		}
		return h.requestSpaceClaims(req), nil
	case spaceBoardGetTool:
		var req spaceBoardGetRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("space_board_get 参数无效：%w", err)
		}
		return h.requestSpaceBoardGet(req), nil
	case spaceBoardUpdateTool:
		var req spaceBoardUpdateRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("space_board_update 参数无效：%w", err)
		}
		return h.requestSpaceBoardUpdate(req), nil
	default:
		return nil, fmt.Errorf("未知的 sidecar 调用：%s", method)
	}
}

func (h *Host) requestSpaceBoardGet(req spaceBoardGetRequest) map[string]any {
	spaceID, sessionID, _, ok := parseSpaceSessionKey(req.Key)
	if !ok {
		return map[string]any{"ok": false, "error": "仅可在协作空间会话中调用 space_board_get"}
	}
	board, err := h.getSpaceSessionBoardReadOnly(spaceID, sessionID)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{
		"ok":       true,
		"path":     board.Path,
		"summary":  board.Summary,
		"data":     board.Data,
		"markdown": board.Markdown,
	}
}

func (h *Host) requestSpaceBoardUpdate(req spaceBoardUpdateRequest) map[string]any {
	spaceID, sessionID, callerID, ok := parseSpaceSessionKey(req.Key)
	if !ok {
		return map[string]any{"ok": false, "error": "仅可在协作空间会话中调用 space_board_update"}
	}
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return map[string]any{"ok": false, "error": "协作空间不存在"}
	}
	defaultOwner := h.botDisplayName(callerID)
	if callerID == spaceLeaderBotID {
		defaultOwner = h.spaceLeaderDisplayName(sp)
	}
	patch := SpaceBoardPatch{
		Goal:       req.Goal,
		Tasks:      req.Tasks,
		Decisions:  req.Decisions,
		Issues:     req.Issues,
		Acceptance: req.Acceptance,
	}
	board, err := h.patchSpaceSessionBoard(spaceID, sessionID, patch, defaultOwner, true)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	// Mark the caller's own SessionBoardHash up to date so it doesn't receive
	// a redundant echo on its next turn while peers still see the update.
	h.spaces.setMemberState(spaceID, sessionID, callerID, func(s *SpaceMemberState) {
		s.SessionBoardHash = board.Hash
	})
	return map[string]any{
		"ok":      true,
		"path":    board.Path,
		"summary": board.Summary,
		"data":    board.Data,
	}
}

func (h *Host) requestSpaceClaim(req spaceClaimRequest) map[string]any {
	spaceID, sessionID, callerID, ok := parseSpaceSessionKey(req.Key)
	if !ok {
		return map[string]any{"ok": false, "error": "仅可在协作空间会话中调用 space_claim"}
	}
	runKey := spaceRunKey(spaceID, sessionID)
	runID := ""
	batchID := ""
	botName := h.botDisplayName(callerID)
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		if sess := rt.sessions[callerID]; sess != nil && sess.activeRun != nil {
			runID = sess.activeRun.runID
			batchID = sess.activeRun.batchID
			if sess.activeRun.botName != "" {
				botName = sess.activeRun.botName
			}
		}
	}
	h.spaceMu.Unlock()
	ttl := defaultSpaceClaimTTL
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}
	claim, err := h.acquireSpaceClaim(spaceID, sessionID, callerID, botName, runID, batchID, req.Kind, req.Resource, ttl)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "claim": claim}
}

func (h *Host) requestSpaceRelease(req spaceReleaseRequest) map[string]any {
	spaceID, sessionID, callerID, ok := parseSpaceSessionKey(req.Key)
	if !ok {
		return map[string]any{"ok": false, "error": "仅可在协作空间会话中调用 space_release"}
	}
	count := h.releaseSpaceClaim(spaceID, sessionID, callerID, req.Kind, req.Resource, req.All)
	return map[string]any{"ok": true, "released": count}
}

func (h *Host) requestSpaceClaims(req spaceClaimsRequest) map[string]any {
	spaceID, sessionID, _, ok := parseSpaceSessionKey(req.Key)
	if !ok {
		return map[string]any{"ok": false, "error": "仅可在协作空间会话中调用 space_claims"}
	}
	claims, err := h.listSpaceClaims(spaceID, sessionID)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "claims": claims}
}

func (r spaceWakeResult) fail(format string, args ...any) spaceWakeResult {
	return spaceWakeResult{OK: false, Error: fmt.Sprintf(format, args...)}
}

// resolveSpaceWakeTarget resolves a tool's `to` argument against the space
// roster. botId is exact; a display name must be unique. The Leader is a valid
// target in both dedicated-agent and member-bot modes.
func (h *Host) resolveSpaceWakeTarget(sp Space, to string) (Bot, bool) {
	to = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(to), "@"))
	if to == "" {
		return Bot{}, false
	}
	leaderID := spaceLeaderTargetID(sp)
	candidates := make([]Bot, 0, len(sp.MemberBotIDs)+1)
	seen := map[string]bool{}
	add := func(b Bot) {
		if b.ID == "" || seen[b.ID] {
			return
		}
		seen[b.ID] = true
		candidates = append(candidates, b)
	}
	if leaderID != "" {
		if lead, _, _, ok := h.resolveSpaceActor(sp, leaderID); ok {
			add(lead)
		}
	}
	for _, id := range sp.MemberBotIDs {
		if b, ok := h.botByID(id); ok {
			add(b)
		}
	}
	// botId is unambiguous and always wins; a display name must be unique.
	for _, b := range candidates {
		if to == b.ID {
			return b, true
		}
	}
	var matches []Bot
	for _, b := range candidates {
		if strings.EqualFold(to, strings.TrimSpace(b.Name)) {
			matches = append(matches, b)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return Bot{}, false
}

func (h *Host) spaceWakeTargetNames(sp Space) string {
	names := make([]string, 0, len(sp.MemberBotIDs)+1)
	seen := map[string]bool{}
	add := func(b Bot) {
		if b.ID == "" || seen[b.ID] {
			return
		}
		seen[b.ID] = true
		names = append(names, fmt.Sprintf("%s(%s)", b.Name, b.ID))
	}
	if lead, _, _, ok := h.resolveSpaceActor(sp, spaceLeaderTargetID(sp)); ok {
		add(lead)
	}
	for _, id := range sp.MemberBotIDs {
		if b, ok := h.botByID(id); ok {
			add(b)
		}
	}
	return strings.Join(names, "、")
}

// requestSpaceWake validates one tool call and either records it on the active
// run (consumed at turn_end) or launches it immediately when the run already
// finished while the MCP round trip was in flight.
func (h *Host) requestSpaceWake(req spaceWakeRequest) spaceWakeResult {
	spaceID, sessionID, botID, ok := parseSpaceSessionKey(strings.TrimSpace(req.Key))
	if !ok {
		return spaceWakeResult{}.fail("space_wake 只能在协作空间会话内调用")
	}
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return spaceWakeResult{}.fail("协作空间不存在")
	}
	to := strings.TrimSpace(req.To)
	target, ok := h.resolveSpaceWakeInstance(sp, sessionID, to)
	if !ok {
		return spaceWakeResult{}.fail("目标「%s」不是本空间唯一的成员。可用：%s", to, h.spaceWakeTargetNames(sp))
	}
	if target.ID == botID {
		return spaceWakeResult{}.fail("不能唤醒自己；如需继续工作请直接输出结果")
	}
	reason := truncateRunes(strings.TrimSpace(req.Reason), 2000)

	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var run *spaceRun
	immediate := false
	if rt != nil {
		if sess := rt.sessions[botID]; sess != nil {
			if sess.activeRun != nil {
				run = sess.activeRun
			} else {
				run = sess.lastRun
				immediate = run != nil
			}
		}
	}
	if run == nil {
		h.spaceMu.Unlock()
		return spaceWakeResult{}.fail("当前没有可移交的回合；请在回复过程中调用 space_wake")
	}
	if run.batchID != "" {
		h.spaceMu.Unlock()
		return spaceWakeResult{}.fail("你在批量派发中执行；请把结论写进回复，超管会收到汇总")
	}
	if rt.closing || run.cancelGen != rt.cancelGen || run.cancelled {
		h.spaceMu.Unlock()
		return spaceWakeResult{}.fail("本轮协作已被取消，移交未生效")
	}
	// An accepted wake is idempotent: check it before the queue/hop/chain
	// gates, which may have changed between a client retry and this call.
	// Otherwise a retry could report failure for a handoff that is already
	// scheduled, and the agent may compensate by waking someone else.
	if ho := run.handoffs[target.ID]; ho != nil {
		if !ho.sent && reason != "" && !strings.Contains(ho.reason, reason) {
			ho.reason = truncateRunes(ho.reason+"\n补充："+reason, 2000)
		}
		if ho.sent {
			h.spaceMu.Unlock()
			return spaceWakeResult{OK: true, Queued: true, Message: "已移交 @" + target.Name}
		}
		h.spaceMu.Unlock()
		return spaceWakeResult{OK: true, Queued: true, Message: "已受理，本回合结束后唤醒 @" + target.Name}
	}
	if immediate && run.endedAt > 0 && now()-run.endedAt > 30_000 {
		h.spaceMu.Unlock()
		return spaceWakeResult{}.fail("该回合已经结束，不能再移交")
	}
	if targetSess := rt.sessions[target.ID]; targetSess != nil {
		busy := targetSess.activeRun != nil || targetSess.connecting != nil || targetSess.status == "running"
		// A Leader run locked to "spawn" or "interrupt" does not enqueue behind
		// the target's existing queue limit.
		if busy && len(targetSess.queue) >= maxSpaceQueue && !(run.isLead && h.lockedSpaceStrategy(run) != "") {
			h.spaceMu.Unlock()
			return spaceWakeResult{}.fail("@%s 的任务队列已满，请稍后再试或直接回复用户", target.Name)
		}
	}
	if run.hop+1 > maxSpaceHops {
		h.spaceMu.Unlock()
		return spaceWakeResult{}.fail("已达到单轮协作调度上限（%d 跳），请直接回复用户或超管", maxSpaceHops)
	}
	chainID := run.chainID
	if chainID == "" {
		chainID = run.runID
		run.chainID = chainID
	}
	if rt.chainWakes == nil {
		rt.chainWakes = map[string]int{}
	}
	if rt.chainWakes[chainID] >= maxSpaceChainWakes {
		h.spaceMu.Unlock()
		return spaceWakeResult{}.fail("本轮协作移交次数已达上限（%d 次），请直接回复用户", maxSpaceChainWakes)
	}
	if reason == "" {
		reason = "（未说明原因）"
	}
	ho := &spaceHandoff{targetID: target.ID, targetName: target.Name, reason: reason}
	if run.handoffs == nil {
		run.handoffs = map[string]*spaceHandoff{}
	}
	run.handoffs[target.ID] = ho
	rt.chainWakes[chainID]++
	if immediate {
		ho.sent = true
	}
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)

	if immediate {
		lock := h.lockedSpaceStrategy(run)
		if run.isLead && (sp.ApproveDispatch || lock != "") {
			entries := []SpaceDispatchEntry{h.newSpaceDispatchEntry(spaceDispatchItem{
				To: spaceRoleID(target.ID), WorkerID: spaceWorkerField(target.ID), Task: ho.reason,
			}, lock)}
			if !sp.ApproveDispatch {
				h.launchSpaceDispatchEntries(spaceID, sessionID, run.runID, run.botID, run.botName, run.hop+1, chainID, run.cancelGen, entries)
				return spaceWakeResult{OK: true, Queued: true, Message: "已移交 @" + target.Name}
			}
			if !h.proposeSpaceDispatch(rt, run, entries) {
				return spaceWakeResult{}.fail("本轮协作已被取消，移交未生效")
			}
			return spaceWakeResult{OK: true, Queued: true, Message: "已提议派发，等待确认 @" + target.Name}
		}
		output := stripSpaceDispatchBlocks(run.textBuf.String())
		h.launchSpaceHandoff(run, ho, target, output, run.endErr, "")
		return spaceWakeResult{OK: true, Queued: true, Message: "已移交 @" + target.Name}
	}
	return spaceWakeResult{OK: true, Queued: true, Message: "已受理，本回合结束后唤醒 @" + target.Name}
}

// launchSpaceHandoff wakes one target with the source member's report. It runs
// at the end of the source turn (or immediately for a late tool call), so the
// target always sees a completed turn rather than a partial stream.
func (h *Host) launchSpaceHandoff(run *spaceRun, ho *spaceHandoff, target Bot, output, errMsg, extra string) {
	if run == nil || ho == nil || target.ID == "" {
		return
	}
	sp, ok := h.spaces.get(run.spaceID)
	if !ok {
		return
	}
	report := strings.TrimSpace(output)
	if report == "" {
		report = "（无正文输出）"
	} else {
		report = truncateRunes(report, 2000)
	}
	if errMsg != "" {
		report += fmt.Sprintf("\n\n（本回合异常结束：%s）", truncateRunes(errMsg, 300))
	}
	_, targetIsLead, _, _ := h.resolveSpaceActor(sp, target.ID)
	var header string
	if targetIsLead {
		header = fmt.Sprintf("成员 @%s 通过 space_wake 请你接手。\n原因：%s\n\n它本回合的输出：", run.botName, ho.reason)
	} else if run.isLead {
		header = fmt.Sprintf("超管 @%s 通过 space_wake 把任务移交给你。\n原因：%s\n\n它本回合的输出：", run.botName, ho.reason)
	} else {
		header = fmt.Sprintf("成员 @%s 通过 space_wake 把任务移交给你。\n原因：%s\n\n它本回合的输出：", run.botName, ho.reason)
	}
	instruction := header + "\n" + report + extra
	seq := h.spaces.latestSeq(spaceRunKey(run.spaceID, run.sessionID))
	h.scheduleDebouncedSpaceWake(
		run.spaceID,
		run.sessionID,
		target.ID,
		instruction,
		run.hop+1,
		run.botName,
		seq,
		run.cancelGen,
		run.chainID,
	)
}
