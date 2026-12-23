package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func textBlocks(text string) []Block { return []Block{{"type": "text", "text": text}} }

// busySpaceMember installs a member that is in the middle of a run.
func busySpaceMember(h *Host, sp Space, botID, runID, batchID string, queue ...*spaceInvoke) {
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.sessions[botID] = &spaceMemberSession{
		botID:        botID,
		status:       "running",
		acpSessionID: "acp-" + botID,
		pending:      map[string]bool{},
		queue:        queue,
		activeRun: &spaceRun{
			runID: runID, spaceID: sp.ID, sessionID: sp.ActiveSessionID, botID: botID, botName: botID,
			batchID: batchID, startedAt: now(), cancelGen: rt.cancelGen, handoffs: map[string]*spaceHandoff{},
		},
	}
}

func queuedInvoke(sp Space, botID, runID, source, text string) *spaceInvoke {
	return &spaceInvoke{
		spaceID: sp.ID, sessionID: sp.ActiveSessionID, botID: botID, runID: runID,
		source: source, instruction: text, expectedCancelGen: currentSpaceCancelGen,
	}
}

type memberSnapshot struct {
	activeRun  string
	cancelling bool
	queue      []string
}

func snapshotMember(h *Host, sp Space, botID string) memberSnapshot {
	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	var out memberSnapshot
	rt := h.spaceRuntimes[spaceRunKey(sp.ID, sp.ActiveSessionID)]
	if rt == nil || rt.sessions[botID] == nil {
		return out
	}
	sess := rt.sessions[botID]
	if sess.activeRun != nil {
		out.activeRun = sess.activeRun.runID
	}
	out.cancelling = sess.cancelRequestedAt > 0
	for _, it := range sess.queue {
		out.queue = append(out.queue, it.instruction)
	}
	return out
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSpaceInterruptOnlyStopsTargetAndKeepsQueues(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	calls, _ := lifecycleSidecar(t, h, nil)
	sid := sp.ActiveSessionID

	busySpaceMember(h, sp, "bot-fe", "run-fe", "", queuedInvoke(sp, "bot-fe", "q-fe", "mention", "前端原排队"))
	busySpaceMember(h, sp, "bot-qa", "run-qa", "", queuedInvoke(sp, "bot-qa", "q-qa", "mention", "测试原排队"))
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[spaceRunKey(sp.ID, sid)]
	rt.pendingDispatches["pd-1"] = &spacePendingDispatch{id: "pd-1", spaceID: sp.ID, sessionID: sid, cancelGen: rt.cancelGen}
	h.spaceMu.Unlock()

	if err := api.SendSpaceWithOptions(context.Background(), sp.ID, sid, textBlocks("@前端 改用方案 B"), SpaceSendOptions{Strategy: "interrupt"}); err != nil {
		t.Fatal(err)
	}
	// The only agent told to cancel is the target.
	lifecycleCall(t, calls, "cancel", spaceSessionKey(sp.ID, sid, "bot-fe"))

	fe := snapshotMember(h, sp, "bot-fe")
	if !fe.cancelling || len(fe.queue) != 2 || !strings.Contains(fe.queue[0], "方案 B") || fe.queue[1] != "前端原排队" {
		t.Fatalf("target must be cancelling with the new instruction ahead of its queue: %+v", fe)
	}
	qa := snapshotMember(h, sp, "bot-qa")
	if qa.cancelling || qa.activeRun != "run-qa" || len(qa.queue) != 1 {
		t.Fatalf("other members must be untouched: %+v", qa)
	}
	h.spaceMu.Lock()
	kept := rt.pendingDispatches["pd-1"] != nil
	h.spaceMu.Unlock()
	if !kept {
		t.Fatal("pending dispatch must survive a scoped interrupt")
	}

	// Once the cancelled turn settles the new instruction is prompted next.
	h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{{"type": "turn_end", "stopReason": "cancelled"}})
	prompt := lifecycleCall(t, calls, "prompt", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if !strings.Contains(string(prompt.Params), "方案 B") {
		t.Fatalf("expected the interrupting instruction to run next: %s", prompt.Params)
	}
	if got := snapshotMember(h, sp, "bot-fe"); len(got.queue) != 1 || got.queue[0] != "前端原排队" {
		t.Fatalf("the original queue must stay behind the interrupt: %+v", got)
	}
}

func TestSpaceInterruptWithoutMentionTargetsLeader(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	calls, _ := lifecycleSidecar(t, h, nil)
	busySpaceMember(h, sp, "bot-lead", "run-lead", "")
	busySpaceMember(h, sp, "bot-fe", "run-fe", "")

	if err := api.InterruptSpace(context.Background(), sp.ID, sp.ActiveSessionID, textBlocks("换个方向"), ""); err != nil {
		t.Fatal(err)
	}
	lifecycleCall(t, calls, "cancel", spaceSessionKey(sp.ID, sp.ActiveSessionID, "bot-lead"))
	if fe := snapshotMember(h, sp, "bot-fe"); fe.cancelling || fe.activeRun != "run-fe" {
		t.Fatalf("worker must keep running: %+v", fe)
	}
}

func TestSpaceInterruptStartsIdleTarget(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	calls, _ := lifecycleSidecar(t, h, nil)
	h.spaceMu.Lock()
	h.spaceRuntimeLocked(spaceRunKey(sp.ID, sp.ActiveSessionID)).sessions["bot-fe"] = &spaceMemberSession{
		botID: "bot-fe", status: "ready", acpSessionID: "acp-fe", pending: map[string]bool{},
	}
	h.spaceMu.Unlock()

	if err := api.InterruptSpace(context.Background(), sp.ID, sp.ActiveSessionID, textBlocks("@前端 开始"), ""); err != nil {
		t.Fatal(err)
	}
	prompt := lifecycleCall(t, calls, "prompt", spaceSessionKey(sp.ID, sp.ActiveSessionID, "bot-fe"))
	if strings.Contains(string(prompt.Params), "用户打断了你当前这一轮") {
		t.Fatalf("idle target must not receive an interrupt preamble: %s", prompt.Params)
	}
}

// An interrupted dispatch worker still owes its batch a result.
func TestSpaceInterruptSettlesBatchOfInterruptedWorker(t *testing.T) {
	for _, connecting := range []bool{false, true} {
		name := "running"
		if connecting {
			name = "connecting"
		}
		t.Run(name, func(t *testing.T) {
			h, api := newTestSpaceHost(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			h.presets = []preset{{ID: "codex", Name: "my-agent", Command: exe, Probe: exe}}
			sp := lifecycleSpace(t, api, false)
			sid := sp.ActiveSessionID
			runKey := spaceRunKey(sp.ID, sid)
			held := map[string]bool{}
			if connecting {
				held["open"] = true
			}
			calls, _ := lifecycleSidecar(t, h, held)
			// Releases the follow-up open, which the fake sidecar never answers.
			t.Cleanup(func() { _ = h.cancelSpaceSession(context.Background(), sp.ID, sid) })

			h.spaceMu.Lock()
			rt := h.spaceRuntimeLocked(runKey)
			// A second, unfinished worker keeps the batch open for inspection.
			rt.batches["b-1"] = &spaceDispatchBatch{
				id: "b-1", spaceID: sp.ID, sessionID: sid, cancelGen: rt.cancelGen, order: []string{"w-1", "w-2"},
				results: map[string]*spaceDispatchResult{
					"w-1": {botID: "bot-fe", botName: "前端"},
					"w-2": {botID: "bot-qa", botName: "测试"},
				},
			}
			gen := rt.cancelGen
			h.spaceMu.Unlock()

			if connecting {
				h.launchSpaceBot(sp.ID, sid, func(release func()) {
					h.invokeSpaceBotWithRelease(context.Background(), sp.ID, sid, "bot-fe", "w-1", "dispatch", "旧任务", nil, 1, "b-1", "架构师", 0, gen, "chain", release)
				})
				waitUntil(t, "agent open", func() bool {
					select {
					case f := <-calls:
						return f.Method == "open"
					default:
						return false
					}
				})
			} else {
				busySpaceMember(h, sp, "bot-fe", "w-1", "b-1")
			}

			if err := api.InterruptSpace(context.Background(), sp.ID, sid, textBlocks("@前端 停下"), ""); err != nil {
				t.Fatal(err)
			}
			if !connecting {
				h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{{"type": "turn_end", "stopReason": "cancelled"}})
			}
			waitUntil(t, "batch entry to settle", func() bool {
				h.spaceMu.Lock()
				defer h.spaceMu.Unlock()
				b := rt.batches["b-1"]
				return b != nil && b.results["w-1"].done && b.results["w-1"].errMsg != ""
			})
		})
	}
}

func TestSpaceStopAllDropsPendingInterrupt(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	calls, _ := lifecycleSidecar(t, h, nil)
	sid := sp.ActiveSessionID
	busySpaceMember(h, sp, "bot-fe", "run-fe", "")
	if err := api.InterruptSpace(context.Background(), sp.ID, sid, textBlocks("@前端 新指示"), ""); err != nil {
		t.Fatal(err)
	}
	lifecycleCall(t, calls, "cancel", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if err := api.CancelSpaceSession(context.Background(), sp.ID, sid); err != nil {
		t.Fatal(err)
	}
	if got := snapshotMember(h, sp, "bot-fe"); len(got.queue) != 0 {
		t.Fatalf("stop all must drop the pending interrupt: %+v", got)
	}
}

func TestCancelSpaceWorkerKeepsQueue(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	calls, _ := lifecycleSidecar(t, h, nil)
	sid := sp.ActiveSessionID
	busySpaceMember(h, sp, "bot-fe", "run-fe", "", queuedInvoke(sp, "bot-fe", "q-1", "mention", "下一项"))

	if err := api.CancelSpaceWorker(context.Background(), sp.ID, sid, "bot-fe"); err != nil {
		t.Fatal(err)
	}
	lifecycleCall(t, calls, "cancel", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if got := snapshotMember(h, sp, "bot-fe"); !got.cancelling || len(got.queue) != 1 {
		t.Fatalf("queue must be kept: %+v", got)
	}
	h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{{"type": "turn_end", "stopReason": "cancelled"}})
	prompt := lifecycleCall(t, calls, "prompt", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if !strings.Contains(string(prompt.Params), "下一项") {
		t.Fatalf("expected the queued task to run next: %s", prompt.Params)
	}
}

func TestCancelSpaceWorkerSecondClickForceStopsConnecting(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)

	cancelCalls := 0
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.sessions["bot-fe"] = &spaceMemberSession{
		botID:         "bot-fe",
		status:        "connecting",
		connecting:    make(chan struct{}),
		connectCancel: func() { cancelCalls++ },
		pending:       map[string]bool{},
		queue:         []*spaceInvoke{queuedInvoke(sp, "bot-fe", "q-1", "mention", "下一项")},
	}
	h.spaceMu.Unlock()

	if err := api.CancelSpaceWorker(context.Background(), sp.ID, sid, "bot-fe"); err != nil {
		t.Fatal(err)
	}
	if cancelCalls != 1 {
		t.Fatalf("expected first cancel to invoke connectCancel, got %d", cancelCalls)
	}
	if got := snapshotMember(h, sp, "bot-fe"); !got.cancelling || len(got.queue) != 1 {
		t.Fatalf("expected connecting member marked cancelling with queue preserved: %+v", got)
	}

	// Second click while still connecting must force-terminate and release the slot.
	if err := api.CancelSpaceWorker(context.Background(), sp.ID, sid, "bot-fe"); err != nil {
		t.Fatal(err)
	}
	if cancelCalls != 2 {
		t.Fatalf("expected second cancel to invoke connectCancel during force-terminate, got %d", cancelCalls)
	}
	waitUntil(t, "connecting session released", func() bool {
		h.spaceMu.Lock()
		defer h.spaceMu.Unlock()
		sess := rt.sessions["bot-fe"]
		return sess == nil || (sess.connecting == nil && sess.cancelRequestedAt == 0)
	})
}

func TestSendSpaceQueueKeepsUserMessagesSeparate(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	busySpaceMember(h, sp, "bot-fe", "run-fe", "")
	for i, text := range []string{"@前端 任务一", "@前端 任务二"} {
		if err := api.SendSpaceWithOptions(context.Background(), sp.ID, sid, textBlocks(text), SpaceSendOptions{Strategy: "queue"}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, text, func() bool { return len(snapshotMember(h, sp, "bot-fe").queue) == i+1 })
	}
	got := snapshotMember(h, sp, "bot-fe")
	if got.cancelling || !strings.Contains(got.queue[0], "任务一") || !strings.Contains(got.queue[1], "任务二") {
		t.Fatalf("expected two FIFO entries and no interrupt: %+v", got)
	}

	// Even same-source entries sharing a trigger never merge; only handoffs do.
	sess := &spaceMemberSession{queue: []*spaceInvoke{{source: "mention", instruction: "a", triggerSeq: 7}}}
	if merged, _ := coalesceSpaceQueueLocked(sess, &spaceInvoke{source: "mention", instruction: "b", triggerSeq: 7}); merged {
		t.Fatal("user messages must never be coalesced")
	}
}

func TestSendSpaceWithOptionsStrategy(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	if err := api.SendSpaceWithOptions(context.Background(), sp.ID, sid, textBlocks("x"), SpaceSendOptions{Strategy: "fork"}); err == nil {
		t.Fatal("unsupported strategies must be rejected, not silently queued")
	}
	busySpaceMember(h, sp, "bot-lead", "run-lead", "")
	if err := api.SendSpaceWithOptions(context.Background(), sp.ID, sid, textBlocks("记录策略"), SpaceSendOptions{Strategy: "interrupt", IdempotencyKey: "k-1"}); err != nil {
		t.Fatal(err)
	}
	detail, err := api.OpenSpace(sp.ID, sid)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(spaceTestTranscript(t, api, detail))
	if !strings.Contains(string(raw), `"strategy":"interrupt"`) {
		t.Fatalf("strategy must be persisted on the user message: %s", raw)
	}
}

// Regression test for the self-deadlock where a sidecar notification
// (Leader turn_end with an interrupting <dispatch>) triggered sc.call("cancel")
// synchronously on the stdout scanner goroutine, blocking every subsequent RPC
// and notification forever.
func TestSidecarNotifyCanCallRPCWithoutDeadlock(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := filepath.Join(t.TempDir(), "fake-sidecar.mjs")
	src := `import readline from "node:readline";
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
send({ method: "ready", params: {} });
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  if (!line.trim()) return;
  const msg = JSON.parse(line);
  if (msg.method === "trigger") {
    send({ id: msg.id, result: { ok: true } });
    send({ method: "events", params: { key: msg.params.leadKey, events: msg.params.events } });
    return;
  }
  if (msg.method === "cancel") {
    send({ id: msg.id, result: { ok: true } });
    send({ method: "events", params: { key: msg.params.key, events: [{ type: "turn_end", stopReason: "cancelled" }] } });
    return;
  }
  if (msg.method === "prompt") {
    send({ id: msg.id, result: { accepted: true } });
    send({ method: "prompt_seen", params: { key: msg.params.key } });
    return;
  }
  if (msg.method === "shutdown") {
    send({ id: msg.id, result: { ok: true } });
    process.exit(0);
  }
  send({ id: msg.id, result: { ok: true } });
});
`
	if err := os.WriteFile(script, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	promptSeen := make(chan string, 4)

	sc, err := startSidecar(nodePath, script, os.Environ(), func(method string, params json.RawMessage) {
		if method == "prompt_seen" {
			var p struct {
				Key string `json:"key"`
			}
			if json.Unmarshal(params, &p) == nil {
				promptSeen <- p.Key
			}
			return
		}
		h.onNotify(method, params)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sc.stop()
	h.scMu.Lock()
	h.sc = sc
	h.scMu.Unlock()
	t.Cleanup(func() {
		h.scMu.Lock()
		h.sc = nil
		h.scMu.Unlock()
	})

	// Leader is running; frontend worker is busy with an existing run.
	busySpaceMember(h, sp, "bot-lead", "run-lead", "")
	h.spaceMu.Lock()
	h.spaceRuntimes[spaceRunKey(sp.ID, sid)].sessions["bot-lead"].activeRun.isLead = true
	h.spaceMu.Unlock()
	busySpaceMember(h, sp, "bot-fe", "run-fe", "")

	leadKey := spaceSessionKey(sp.ID, sid, "bot-lead")
	feKey := spaceSessionKey(sp.ID, sid, "bot-fe")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sc.call(ctx, "trigger", map[string]any{
		"leadKey": leadKey,
		"events": []Event{
			{"type": "message_delta", "text": `<dispatch>[{"to":"前端","strategy":"interrupt","task":"新方向"}]</dispatch>`},
			{"type": "turn_end", "stopReason": "end_turn"},
		},
	}, nil); err != nil {
		t.Fatal(err)
	}

	// If sidecar stdout had deadlocked on sc.call("cancel"), neither the cancel
	// reply nor the follow-up turn_end nor the replacement prompt would arrive.
	select {
	case got := <-promptSeen:
		if got != feKey {
			t.Fatalf("prompt sent to %q, want %q", got, feKey)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for replacement prompt after interrupting dispatch (stdout deadlock?)")
	}
}

// When the Leader dispatches a new task with strategy="interrupt" that replaces
// a worker's running batch task, settling the old single-worker batch must not
// wake the Leader with a redundant cancellation callback.
func TestLeaderInterruptDispatchSupersedesOldBatchNoCallbackLoop(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	calls, _ := lifecycleSidecar(t, h, nil)

	busySpaceMember(h, sp, "bot-lead", "run-lead", "")
	busySpaceMember(h, sp, "bot-fe", "w-old", "b-old")
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	rt.sessions["bot-lead"].activeRun.isLead = true
	rt.batches["b-old"] = &spaceDispatchBatch{
		id: "b-old", spaceID: sp.ID, sessionID: sid, cancelGen: rt.cancelGen,
		order:   []string{"w-old"},
		results: map[string]*spaceDispatchResult{"w-old": {botID: "bot-fe", botName: "前端", task: "旧任务"}},
	}
	h.spaceMu.Unlock()

	h.spaceAgentEvents(sp.ID, sid, "bot-lead", []Event{
		{"type": "message_delta", "text": `<dispatch>[{"to":"前端","strategy":"interrupt","task":"新任务"}]</dispatch>`},
		{"type": "turn_end", "stopReason": "end_turn"},
	})
	lifecycleCall(t, calls, "cancel", spaceSessionKey(sp.ID, sid, "bot-fe"))

	// Old run settles as cancelled -> new task starts on bot-fe, no callback to bot-lead.
	h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{{"type": "turn_end", "stopReason": "cancelled"}})
	prompt := lifecycleCall(t, calls, "prompt", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if !strings.Contains(string(prompt.Params), "新任务") {
		t.Fatalf("expected replacement task on bot-fe: %s", prompt.Params)
	}
	select {
	case extra := <-calls:
		t.Fatalf("superseded batch must not fire a callback to Leader, got %s %s", extra.Method, extra.Params)
	case <-time.After(150 * time.Millisecond):
	}
}

// Reproduces the exact race where a worker's old batch cancels while the Leader
// is busy processing a user correction, queuing a cancelled callback on the
// Leader; when the Leader finishes and re-dispatches that worker, the obsolete
// queued callback must be dropped instead of waking the Leader right away.
func TestLeaderNewDispatchDropsStaleCancelledCallback(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	calls, _ := lifecycleSidecar(t, h, nil)

	busySpaceMember(h, sp, "bot-lead", "run-lead", "")
	busySpaceMember(h, sp, "bot-fe", "w-old", "b-old")
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	rt.sessions["bot-lead"].activeRun.isLead = true
	rt.batches["b-old"] = &spaceDispatchBatch{
		id: "b-old", spaceID: sp.ID, sessionID: sid, cancelGen: rt.cancelGen,
		order:   []string{"w-old"},
		results: map[string]*spaceDispatchResult{"w-old": {botID: "bot-fe", botName: "前端", task: "旧任务"}},
	}
	h.spaceMu.Unlock()

	// Worker cancels while Leader is still busy -> callback queues on Leader.
	h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{{"type": "turn_end", "stopReason": "cancelled"}})
	waitUntil(t, "callback queued on Leader", func() bool {
		return len(snapshotMember(h, sp, "bot-lead").queue) == 1
	})

	// Leader finishes handling user's message and re-dispatches bot-fe.
	h.spaceAgentEvents(sp.ID, sid, "bot-lead", []Event{
		{"type": "message_delta", "text": `<dispatch>[{"to":"前端","task":"修正后的新任务"}]</dispatch>`},
		{"type": "turn_end", "stopReason": "end_turn"},
	})
	prompt := lifecycleCall(t, calls, "prompt", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if !strings.Contains(string(prompt.Params), "修正后的新任务") {
		t.Fatalf("expected new task on bot-fe: %s", prompt.Params)
	}
	if q := snapshotMember(h, sp, "bot-lead").queue; len(q) != 0 {
		t.Fatalf("stale cancelled callback must be dropped from Leader queue: %+v", q)
	}
	select {
	case extra := <-calls:
		t.Fatalf("Leader must not wake on dropped stale callback, got %s %s", extra.Method, extra.Params)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestLeaderPromptIncludesBusyMainMemberStatus(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	busySpaceMember(h, sp, "bot-fe", "run-fe", "")
	h.spaceMu.Lock()
	h.spaceRuntimes[spaceRunKey(sp.ID, sid)].sessions["bot-fe"].activeRun.task = "做差异分析"
	h.spaceMu.Unlock()

	hint := h.spaceLeaderDispatchHint(sp, sid, "callback", 0)
	if !strings.Contains(hint, "当前成员运行状态") || !strings.Contains(hint, "做差异分析") {
		t.Fatalf("expected busy main member in Leader hint, got %q", hint)
	}
}

func TestSpaceForcedTurnEndClearsReadySession(t *testing.T) {
	h, api := newTestSpaceHost(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.presets = []preset{{ID: "codex", Name: "my-agent", Command: exe, Probe: exe}}
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	calls, _ := lifecycleSidecar(t, h, nil)

	busySpaceMember(h, sp, "bot-fe", "run-fe", "", queuedInvoke(sp, "bot-fe", "q-1", "mention", "下一项"))
	h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{{"type": "turn_end", "stopReason": "cancelled", "forced": true}})

	// Because the sidecar disposed the session hard, the next queued task must
	// re-open before prompting instead of prompting a closed key.
	lifecycleCall(t, calls, "open", spaceSessionKey(sp.ID, sid, "bot-fe"))
	prompt := lifecycleCall(t, calls, "prompt", spaceSessionKey(sp.ID, sid, "bot-fe"))
	if !strings.Contains(string(prompt.Params), "下一项") {
		t.Fatalf("expected queued task after forced reopen: %s", prompt.Params)
	}
}

func TestCallbackQueuedPreviewSanitizedAndQuietInTranscript(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp := lifecycleSpace(t, api, false)
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	_, _ = lifecycleSidecar(t, h, nil)

	busySpaceMember(h, sp, "bot-lead", "run-lead", "")
	busySpaceMember(h, sp, "bot-fe", "w-1", "b-1")
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	rt.sessions["bot-lead"].activeRun.isLead = true
	rt.batches["b-1"] = &spaceDispatchBatch{
		id: "b-1", spaceID: sp.ID, sessionID: sid, cancelGen: rt.cancelGen,
		order:   []string{"w-1"},
		results: map[string]*spaceDispatchResult{"w-1": {botID: "bot-fe", botName: "前端", task: "写组件"}},
	}
	h.spaceMu.Unlock()

	h.spaceAgentEvents(sp.ID, sid, "bot-fe", []Event{
		{"type": "message_delta", "text": "已完成"},
		{"type": "turn_end", "stopReason": "end_turn"},
	})
	waitUntil(t, "callback queued on lead", func() bool {
		return len(snapshotMember(h, sp, "bot-lead").queue) == 1
	})

	_, _, queued := h.spaceControlState(sp, sid)
	if len(queued) != 1 || queued[0].Source != "callback" || queued[0].Preview != "待汇总 @前端 的回报" {
		t.Fatalf("expected sanitized callback preview, got %+v", queued)
	}
	detail, err := api.OpenSpace(sp.ID, sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "notice" && strings.Contains(fmt.Sprint(ev["text"]), "正在执行上一项任务") {
			t.Fatalf("internal callback must not spam queue notice into transcript: %+v", ev)
		}
	}
}
