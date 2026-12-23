package host

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type spawnFixture struct {
	h     *Host
	api   *API
	sp    Space
	sid   string
	calls <-chan frame

	mu     sync.Mutex
	events []Event
}

// newSpawnFixture runs a space against a fake sidecar whose agents accept every
// call, so turns only end when a test says so.
func newSpawnFixture(t *testing.T, in SpaceInput) *spawnFixture {
	t.Helper()
	h, api := newTestSpaceHost(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.presets = []preset{
		{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe},
		{ID: "codex", Name: "Codex", Command: exe, Probe: exe},
	}
	h.idempotency = openIdempotencyStore(h.opts.DataDir, nil)
	f := &spawnFixture{h: h, api: api}
	h.opts.Push = func(p Push) {
		if p.Kind == "space_events" {
			f.mu.Lock()
			f.events = append(f.events, p.Events...)
			f.mu.Unlock()
		}
	}
	in.Name, in.LeaderMode, in.LeadBotID = "spawn", "bot", "bot-lead"
	in.MemberBotIDs = []string{"bot-lead", "bot-fe", "bot-qa"}
	if f.sp, err = api.CreateSpace(in); err != nil {
		t.Fatal(err)
	}
	f.sid = f.sp.ActiveSessionID
	f.calls, _ = lifecycleSidecar(t, h, nil)
	return f
}

func (f *spawnFixture) key(actorID string) string { return spaceSessionKey(f.sp.ID, f.sid, actorID) }

func (f *spawnFixture) send(text, strategy, key string) error {
	return f.api.SendSpaceWithOptions(context.Background(), f.sp.ID, f.sid, textBlocks(text), SpaceSendOptions{Strategy: strategy, IdempotencyKey: key})
}

// waitCall returns the next call of method for actorID, skipping other calls.
func (f *spawnFixture) waitCall(t *testing.T, method, actorID string) string {
	t.Helper()
	return f.waitCalls(t, method, actorID)[actorID]
}

// waitCalls waits for one call of method for every actorID regardless of order.
func (f *spawnFixture) waitCalls(t *testing.T, method string, actorIDs ...string) map[string]string {
	t.Helper()
	want := make(map[string]string, len(actorIDs))
	for _, id := range actorIDs {
		want[f.key(id)] = id
	}
	got := make(map[string]string, len(actorIDs))
	deadline := time.After(10 * time.Second)
	for len(got) < len(want) {
		select {
		case c := <-f.calls:
			if c.Method != method {
				continue
			}
			var p struct {
				Key string `json:"key"`
			}
			_ = json.Unmarshal(c.Params, &p)
			actorID, ok := want[p.Key]
			if !ok {
				continue
			}
			if _, seen := got[actorID]; seen {
				continue
			}
			var buf strings.Builder
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			var v any
			_ = json.Unmarshal(c.Params, &v)
			_ = enc.Encode(v)
			got[actorID] = buf.String()
		case <-deadline:
			var missing []string
			for _, id := range actorIDs {
				if _, ok := got[id]; !ok {
					missing = append(missing, id)
				}
			}
			t.Fatalf("timed out waiting for %s of %v", method, missing)
		}
	}
	return got
}

func (f *spawnFixture) endTurn(actorID, text string) {
	events := []Event{}
	if text != "" {
		events = append(events, Event{"type": "message_delta", "text": text})
	}
	f.h.spaceAgentEvents(f.sp.ID, f.sid, actorID, append(events, Event{"type": "turn_end", "stopReason": "end_turn"}))
}

func (f *spawnFixture) find(eventType string, match func(Event) bool) Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.events {
		if e["type"] == eventType && match(e) {
			return e
		}
	}
	return nil
}

func (f *spawnFixture) hasNotice(text string) bool {
	return f.find("notice", func(e Event) bool { s, _ := e["text"].(string); return strings.Contains(s, text) }) != nil
}

func (f *spawnFixture) workers() []string { return f.h.spaceWorkerIDs(f.sp.ID, f.sid, "bot-fe") }

func TestSpaceWorkerIDs(t *testing.T) {
	for id, want := range map[string]struct {
		role string
		slot int
	}{
		"bot-fe": {"bot-fe", 1}, "bot-fe~2": {"bot-fe", 2}, "bot~x~12": {"bot~x", 12},
		"bot~1": {"bot~1", 1}, "bot~02": {"bot~02", 1}, "bot~x": {"bot~x", 1}, "~2": {"~2", 1},
	} {
		role, slot := splitSpaceWorkerID(id)
		if role != want.role || slot != want.slot || spaceWorkerID(role, slot) != id {
			t.Errorf("splitSpaceWorkerID(%q) = %q, %d", id, role, slot)
		}
	}
}

func TestSpawnRunsBesideTheBusyMember(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")

	if err := f.send("@前端 顺便做任务 B", "spawn", "key-1"); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "open", "bot-fe~2")
	prompt := f.waitCall(t, "prompt", "bot-fe~2")
	for _, want := range []string{"<context-handoff>", "并行实例 #2", "bot-fe~2", "任务 B", "对你也是只读的"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(prompt, "可更新你自己的个人记忆") {
		t.Error("a parallel instance must not be told to write the bot MEMORY.md")
	}
	if fe := snapshotMember(f.h, f.sp, "bot-fe"); fe.activeRun != "run-fe" || fe.cancelling || len(fe.queue) != 0 {
		t.Fatalf("main instance must be untouched: %+v", fe)
	}

	// Its output is attributed to the member plus the instance.
	f.endTurn("bot-fe~2", "B 完成")
	delta := f.find("message_delta", func(e Event) bool { return e["text"] == "B 完成" })
	if delta["botId"] != "bot-fe" || delta["botName"] != "前端" || delta["workerId"] != "bot-fe~2" || delta["instanceName"] != "前端 #2" {
		t.Fatalf("unexpected attribution: %+v", delta)
	}
	detail, err := f.api.OpenSpace(f.sp.ID, f.sid)
	if err != nil {
		t.Fatal(err)
	}
	var indexed, live bool
	for _, it := range detail.Items {
		indexed = indexed || (it.WorkerID == "bot-fe~2" && it.BotID == "bot-fe" && it.InstanceName == "前端 #2")
	}
	for _, m := range detail.Members {
		if m.WorkerID == "" && m.InstanceName != "" {
			t.Errorf("main instance must stay unnumbered: %+v", m)
		}
		live = live || (m.WorkerID == "bot-fe~2" && m.BotID == "bot-fe" && m.InstanceName == "前端 #2")
	}
	if !indexed || !live {
		t.Fatalf("instance missing from index (%v) or members (%v)", indexed, live)
	}

	// A retry with the same key creates nothing.
	if err := f.send("@前端 顺便做任务 B", "spawn", "key-1"); err != nil {
		t.Fatal(err)
	}
	if got := f.workers(); len(got) != 1 {
		t.Fatalf("retried send must not spawn again: %v", got)
	}

	// The instance can be addressed afterwards and keeps its session.
	if err := f.send("@前端 #2 继续", "queue", ""); err != nil {
		t.Fatal(err)
	}
	if again := f.waitCall(t, "prompt", "bot-fe~2"); strings.Contains(again, "<context-handoff>") {
		t.Error("a resumed instance must not get the initial hand-off again")
	}
}

func TestSpawnLimitsCountOnlyActiveInstances(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 2})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
	if err := f.send("@前端 B", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-fe~2")

	seq := f.h.spaces.latestSeq(spaceRunKey(f.sp.ID, f.sid))
	if err := f.send("@前端 C", "spawn", ""); err == nil || !strings.Contains(err.Error(), "上限（2）") {
		t.Fatalf("expected the limit to reject the spawn, got %v", err)
	}
	if got := f.h.spaces.latestSeq(spaceRunKey(f.sp.ID, f.sid)); got != seq {
		t.Fatal("a rejected spawn must not leave a message behind")
	}
	if fe := snapshotMember(f.h, f.sp, "bot-fe"); len(fe.queue) != 0 {
		t.Fatalf("a rejected spawn must not degrade to queueing: %+v", fe)
	}

	// An idle instance frees its place, and its slot is not reused.
	f.endTurn("bot-fe~2", "done")
	if err := f.send("@前端 C", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-fe~3")

	// The session limit spans roles and leaves the Leader out.
	sp := f.sp
	sp.MaxRoleWorkers, sp.MaxSessionWorkers = 5, 2
	if err := f.h.checkSpaceSpawn(sp, f.sid, []string{"bot-qa"}); err == nil || !strings.Contains(err.Error(), "本会话") {
		t.Fatalf("expected the session limit, got %v", err)
	}
	busySpaceMember(f.h, f.sp, "bot-lead", "run-lead", "")
	sp.MaxSessionWorkers = 3
	if err := f.h.checkSpaceSpawn(sp, f.sid, []string{"bot-qa"}); err != nil {
		t.Fatalf("a busy Leader must not count: %v", err)
	}
	if err := f.h.checkSpaceSpawn(sp, f.sid, []string{"bot-qa", "bot-qa"}); err == nil {
		t.Fatal("targets of one message must be counted together")
	}
}

func TestSpawnRejectsLeader(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	if err := f.send("@架构师 再来一个", "spawn", ""); err == nil {
		t.Fatal("the Leader must stay a single instance")
	}
	busySpaceMember(f.h, f.sp, "bot-lead", "run-lead", "", queuedInvoke(f.sp, "bot-lead", "q-lead", "lead", "排队"))
	if err := f.api.SpawnSpaceQueuedTask(context.Background(), f.sp.ID, f.sid, "bot-lead", "q-lead"); err == nil {
		t.Fatal("a queued Leader task must not be spawned")
	}
	if got := snapshotMember(f.h, f.sp, "bot-lead"); len(got.queue) != 1 {
		t.Fatalf("a refused spawn must keep the task queued: %+v", got)
	}
}

func TestUserStrategyOverridesLeaderDispatch(t *testing.T) {
	for _, written := range []string{``, `,"strategy":"queue"`, `,"strategy":"interrupt"`, `,"strategy":7,"workerId":"bot-fe~9"`} {
		t.Run("spawn"+written, func(t *testing.T) {
			f := newSpawnFixture(t, SpaceInput{})
			busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
			if err := f.send("做任务 B", "spawn", ""); err != nil {
				t.Fatal(err)
			}
			if prompt := f.waitCall(t, "prompt", "bot-lead"); !strings.Contains(prompt, "新开并行") {
				t.Error("the Leader must be told about the picked strategy")
			}
			f.endTurn("bot-lead", `<dispatch>[{"to":"前端","task":"任务 B","handoff":"接口在 api.ts"`+written+`}]</dispatch>`)
			if prompt := f.waitCall(t, "prompt", "bot-fe~2"); !strings.Contains(prompt, "接口在 api.ts") {
				t.Error("the Leader's hand-off note is missing")
			}
			if fe := snapshotMember(f.h, f.sp, "bot-fe"); fe.cancelling || len(fe.queue) != 0 {
				t.Fatalf("main instance must be untouched: %+v", fe)
			}
			ev := f.find("space_dispatch", func(Event) bool { return true })
			raw, _ := json.Marshal(ev["dispatches"])
			if !strings.Contains(string(raw), `"workerId":"bot-fe~2"`) || !strings.Contains(string(raw), `"botId":"bot-fe"`) {
				t.Fatalf("dispatch must name the new instance: %s", raw)
			}
		})
	}

	t.Run("interrupt", func(t *testing.T) {
		f := newSpawnFixture(t, SpaceInput{})
		busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "", queuedInvoke(f.sp, "bot-fe", "q-1", "mention", "原排队"))
		if err := f.send("改做 B", "interrupt", ""); err != nil {
			t.Fatal(err)
		}
		f.waitCall(t, "prompt", "bot-lead")
		f.endTurn("bot-lead", `<dispatch>[{"to":"前端","task":"B1"},{"to":"前端","task":"B2","strategy":"queue"}]</dispatch>`)
		f.waitCall(t, "cancel", "bot-fe")
		if fe := snapshotMember(f.h, f.sp, "bot-fe"); !fe.cancelling || strings.Join(fe.queue, ",") != "B1,B2,原排队" {
			t.Fatalf("both tasks must run next, in order: %+v", fe)
		}
	})

	// A mention already bound the strategy to its targets, and a rejected proposal
	// is interrupted by the host: neither constrains later dispatches.
	t.Run("not locked", func(t *testing.T) {
		f := newSpawnFixture(t, SpaceInput{})
		busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
		if err := f.send("@架构师 换个思路", "interrupt", ""); err != nil {
			t.Fatal(err)
		}
		f.waitCall(t, "prompt", "bot-lead")
		f.endTurn("bot-lead", `<dispatch>[{"to":"前端","task":"B"}]</dispatch>`)
		waitUntil(t, "queued dispatch", func() bool { return len(snapshotMember(f.h, f.sp, "bot-fe").queue) == 1 })
		if snapshotMember(f.h, f.sp, "bot-fe").cancelling {
			t.Fatal("an unlocked dispatch must queue")
		}
	})
}

func TestLockedSpawnAlsoCoversSpaceWake(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
	if err := f.send("做任务 B", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-lead")
	if res := f.h.requestSpaceWake(spaceWakeRequest{Key: f.key("bot-lead"), To: "前端", Reason: "任务 B"}); !res.OK {
		t.Fatal(res.Error)
	}
	f.endTurn("bot-lead", "交给前端")
	f.waitCall(t, "prompt", "bot-fe~2")
	if fe := snapshotMember(f.h, f.sp, "bot-fe"); len(fe.queue) != 0 {
		t.Fatalf("space_wake must not turn the spawn into queueing: %+v", fe)
	}

	// Without a locked strategy space_wake reaches existing instances only.
	if _, ok := f.h.resolveSpaceWakeInstance(f.sp, f.sid, "@前端 #2"); !ok {
		t.Error("an existing instance must be a valid target")
	}
	if _, ok := f.h.resolveSpaceWakeInstance(f.sp, f.sid, "bot-fe~3"); ok {
		t.Error("space_wake must not create instances")
	}
}

func TestDispatchSpawnOverLimit(t *testing.T) {
	entry := func(locked bool) []SpaceDispatchEntry {
		return []SpaceDispatchEntry{{RunID: "w-1", BotID: "bot-fe", BotName: "前端", Task: "B", Strategy: "spawn", StrategyLocked: locked}}
	}
	launch := func(f *spawnFixture, locked bool) {
		f.h.launchSpaceDispatchEntries(f.sp.ID, f.sid, "run-lead", "bot-lead", "架构师", 1, "chain", 0, entry(locked))
	}

	f := newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 1})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
	launch(f, false)
	waitUntil(t, "fallback to the queue", func() bool { return len(snapshotMember(f.h, f.sp, "bot-fe").queue) == 1 })
	if !f.hasNotice("改为排队执行") {
		t.Error("the fallback must be announced")
	}

	f = newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 1})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
	launch(f, true)
	// The Leader hears about the failure instead of waiting forever.
	if prompt := f.waitCall(t, "prompt", "bot-lead"); !strings.Contains(prompt, "并行数已达上限") {
		t.Errorf("callback must carry the reason: %s", prompt)
	}
	if fe := snapshotMember(f.h, f.sp, "bot-fe"); len(fe.queue) != 0 || len(f.workers()) != 0 {
		t.Fatalf("a spawn picked by the user must not degrade: %+v", fe)
	}
}

func TestSpawnSpaceQueuedTaskMovesBatchWork(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	task := queuedInvoke(f.sp, "bot-fe", "w-1", "dispatch", "批量任务")
	task.batchID = "b-1"
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "", queuedInvoke(f.sp, "bot-fe", "q-0", "mention", "留下"), task)
	f.h.spaceMu.Lock()
	rt := f.h.spaceRuntimes[spaceRunKey(f.sp.ID, f.sid)]
	rt.batches["b-1"] = &spaceDispatchBatch{id: "b-1", spaceID: f.sp.ID, sessionID: f.sid, order: []string{"w-1"},
		results: map[string]*spaceDispatchResult{"w-1": {botID: "bot-fe", botName: "前端", task: "批量任务"}}}
	f.h.spaceMu.Unlock()

	spawn := func() error {
		return f.api.SpawnSpaceQueuedTask(context.Background(), f.sp.ID, f.sid, "bot-fe", "w-1")
	}
	if err := spawn(); err != nil {
		t.Fatal(err)
	}
	if err := spawn(); err == nil {
		t.Fatal("the same task must not spawn twice")
	}
	f.waitCall(t, "prompt", "bot-fe~2")
	if fe := snapshotMember(f.h, f.sp, "bot-fe"); strings.Join(fe.queue, ",") != "留下" || fe.activeRun != "run-fe" {
		t.Fatalf("only the chosen task may leave: %+v", fe)
	}
	f.endTurn("bot-fe~2", "批量结果")
	if prompt := f.waitCall(t, "prompt", "bot-lead"); !strings.Contains(prompt, "@前端 #2") || !strings.Contains(prompt, "批量结果") {
		t.Fatalf("the batch must settle with the instance's result: %s", prompt)
	}
}

func TestSpaceWorkersSurviveRestart(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	runKey := spaceRunKey(f.sp.ID, f.sid)
	busySpaceMember(f.h, f.sp, "bot-fe~4", "run-4", "", queuedInvoke(f.sp, "bot-fe~4", "q-4", "mention", "恢复后继续"))
	f.h.spaceMu.Lock()
	rt := f.h.spaceRuntimes[runKey]
	rt.workerSlots["bot-fe"] = 6
	rt.sessions["bot-fe~4"].queue[0].handoff = "交接"
	f.h.registerSpaceRunLeaseLocked(rt, rt.sessions["bot-fe~4"].activeRun)
	f.h.spaceMu.Unlock()
	f.h.persistSpaceRuntime(f.sp.ID, f.sid)

	f.h.spaceMu.Lock()
	delete(f.h.spaceRuntimes, runKey)
	f.h.spaceMu.Unlock()
	f.h.restoreSpaceRuntime(f.sp.ID, f.sid)

	if got := snapshotMember(f.h, f.sp, "bot-fe~4"); strings.Join(got.queue, ",") != "恢复后继续" {
		t.Fatalf("instance queue lost: %+v", got)
	}
	f.h.spaceMu.Lock()
	defer f.h.spaceMu.Unlock()
	rt = f.h.spaceRuntimes[runKey]
	if rt.sessions["bot-fe~4"].queue[0].handoff != "交接" {
		t.Error("hand-off note lost")
	}
	if id, err := f.h.reserveSpaceWorkerLocked(f.sp, rt, f.sid, "bot-fe"); err != nil || id != "bot-fe~7" {
		t.Fatalf("slots must never be reused: %q, %v", id, err)
	}
}

func TestSpaceWorkerWorktreesAndClaims(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{Cwd: initTestSpaceGitRepo(t)})
	for _, text := range []string{"@前端 A", "@前端 B"} {
		if err := f.send(text, "spawn", ""); err != nil {
			t.Fatal(err)
		}
	}
	// "git worktree add" can take several seconds on a loaded machine.
	worktreeOf := func(actorID string) string {
		return f.h.spaces.memberState(f.sp.ID, f.sid, actorID).WorktreePath
	}
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if worktreeOf("bot-fe~2") != "" && worktreeOf("bot-fe~3") != "" {
			break
		}
	}
	if a, b := worktreeOf("bot-fe~2"), worktreeOf("bot-fe~3"); a == "" || b == "" || a == b {
		t.Fatalf("expected two separate worktrees, got %q and %q", a, b)
	}
	if main := f.h.spaces.memberState(f.sp.ID, f.sid, "bot-fe"); main.WorktreePath != "" {
		t.Fatalf("main instance must not move: %+v", main)
	}
	list, err := f.api.SpaceWorktrees(context.Background(), f.sp.ID, f.sid)
	if err != nil || len(list) != 2 || list[0].BotID != "bot-fe" || list[0].WorkerID != "bot-fe~2" || list[1].WorkerID != "bot-fe~3" {
		t.Fatalf("unexpected worktrees: %+v, %v", list, err)
	}

	claim := func(actorID string) map[string]any {
		return f.h.requestSpaceClaim(spaceClaimRequest{Key: f.key(actorID), Kind: "file", Resource: "src/a.ts"})
	}
	if res := claim("bot-fe~2"); res["ok"] != true {
		t.Fatalf("claim failed: %+v", res)
	}
	if res := claim("bot-fe~3"); res["ok"] == true || !strings.Contains(res["error"].(string), "前端 #2") {
		t.Fatalf("siblings must conflict: %+v", res)
	}

	// Cleanup by instance id leaves the sibling alone.
	f.waitPrompts(t, "bot-fe~2", "bot-fe~3")
	f.endTurn("bot-fe~2", "done")
	if err := f.api.CleanupSpaceWorktrees(context.Background(), f.sp.ID, f.sid, "bot-fe~2", true); err != nil {
		t.Fatal(err)
	}
	if a, b := f.h.spaces.memberState(f.sp.ID, f.sid, "bot-fe~2"), f.h.spaces.memberState(f.sp.ID, f.sid, "bot-fe~3"); a.WorktreePath != "" || b.WorktreePath == "" {
		t.Fatalf("cleanup hit the wrong instance: %+v %+v", a, b)
	}
}

// waitPrompts waits until every listed instance is running its turn.
func (f *spawnFixture) waitPrompts(t *testing.T, actorIDs ...string) {
	t.Helper()
	for _, id := range actorIDs {
		waitUntil(t, id+" running", func() bool { return snapshotMember(f.h, f.sp, id).activeRun != "" })
	}
}

func TestSpawnWithoutWorktreeWarns(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{Cwd: initTestSpaceGitRepo(t), WorktreeMode: "shared"})
	if err := f.send("@前端 A", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-fe~2")
	if !f.hasNotice("共用工作目录") {
		t.Fatal("sharing a directory with siblings must be announced")
	}
}

func TestStopAndRemoveMemberCoverItsInstances(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	if err := f.send("@前端 A", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-fe~2")
	f.waitPrompts(t, "bot-fe~2")
	in := SpaceInput{Name: "spawn", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead", "bot-qa"}}
	if _, err := f.api.UpdateSpace(f.sp.ID, in); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "close", "bot-fe~2")
	end := f.find("bot_run_end", func(e Event) bool { return e["workerId"] == "bot-fe~2" })
	if end == nil {
		t.Fatal("the instance's run must be closed in the transcript")
	}
	if ms := f.h.spaces.memberState(f.sp.ID, f.sid, "bot-fe~2"); ms.AcpSessionID != "" {
		t.Fatalf("a removed member's instance must not be resumable: %+v", ms)
	}
}

func TestSpaceWorkerLimitSettings(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 4, MaxSessionWorkers: 9, WorktreeMode: "shared"})
	got, err := f.api.SetSpaceCwd(f.sp.ID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxRoleWorkers != 4 || got.MaxSessionWorkers != 9 || got.WorktreeMode != "shared" {
		t.Fatalf("switching the directory must keep the settings: %+v", got)
	}
	if role, session := spaceWorkerLimits(Space{}); role != 3 || session != 8 {
		t.Fatalf("unexpected defaults %d/%d", role, session)
	}
	for _, in := range []SpaceInput{{MaxRoleWorkers: -1}, {MaxRoleWorkers: maxSpaceRoleWorkers + 1}, {MaxSessionWorkers: maxSpaceSessionWorkers + 1}} {
		in.Name, in.MemberBotIDs = "x", []string{"bot-fe"}
		if _, err := f.api.CreateSpace(in); err == nil {
			t.Errorf("limits out of range must be rejected: %+v", in)
		}
	}
}

func TestParseSpaceDispatchOptions(t *testing.T) {
	sp := Space{LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead", "bot-fe"}}
	bots := []Bot{{ID: "bot-lead", Name: "架构师"}, {ID: "bot-fe", Name: "前端"}}
	for payload, want := range map[string]spaceDispatchItem{
		`{"to":"前端","task":"x"}`:                                    {To: "bot-fe", Task: "x"},
		`{"to":"前端 #2","task":"x"}`:                                 {To: "bot-fe", WorkerID: "bot-fe~2", Task: "x"},
		`{"to":"前端 #1","task":"x"}`:                                 {To: "bot-fe", Task: "x"},
		`{"to":"@bot-fe~3","task":"x","strategy":"Interrupt"}`:      {To: "bot-fe", WorkerID: "bot-fe~3", Strategy: "interrupt", Task: "x"},
		`{"to":"前端","workerId":2,"task":"x","strategy":"queue"}`:    {To: "bot-fe", WorkerID: "bot-fe~2", Task: "x", Sequential: true},
		`{"to":"前端","workerId":"main","task":"x","strategy":"??"}`:  {To: "bot-fe", Task: "x"},
		`{"to":"前端","workerId":"#2","task":"x","strategy":"spawn"}`: {To: "bot-fe", Strategy: "spawn", Task: "x"},
		`{"to":"前端","task":"x","handoff":{"files":["a.ts"]}}`:       {To: "bot-fe", Handoff: `{"files":["a.ts"]}`, Task: "x"},
		`{"to":"前端","task":"x","handoff":null,"workerId":null}`:     {To: "bot-fe", Task: "x"},
	} {
		items, _ := parseSpaceDispatches("<dispatch>["+payload+"]</dispatch>", sp, bots)
		if len(items) != 1 || items[0] != want {
			t.Errorf("%s => %+v, want %+v", payload, items, want)
		}
	}
	for _, payload := range []string{`{"to":"架构师 #2","task":"x"}`, `{"to":"前端","workerId":"bot-qa~2","task":"x"}`} {
		items, diag := parseSpaceDispatches("<dispatch>["+payload+"]</dispatch>", sp, bots)
		if len(items) != 0 || len(diag.selfTargets)+len(diag.invalidTargets) != 1 {
			t.Errorf("%s must be refused: %+v %+v", payload, items, diag)
		}
	}
}

func TestSpaceContextHandoffIsBounded(t *testing.T) {
	long := strings.Repeat("旧消息", 3000) + "最新结论"
	out := buildSpaceContextHandoff(Bot{ID: "bot-fe~2", Name: "前端 #2"}, strings.Repeat("交", 5000), long, "- 前端：运行中")
	if n := len([]rune(out)); n > spaceContextHandoffRunes+60 {
		t.Fatalf("hand-off too long: %d runes", n)
	}
	for _, want := range []string{"最新结论", "- 前端：运行中", "角色 botId: bot-fe）"} {
		if !strings.Contains(out, want) {
			t.Errorf("hand-off lacks %q", want)
		}
	}
}

func TestMultiTargetSpawnElectsSpawnedPrimaryForArbitration(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
	busySpaceMember(f.h, f.sp, "bot-qa", "run-qa", "")

	if err := f.send("@前端 @测试 一起看下这个方案", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	prompts := f.waitCalls(t, "prompt", "bot-fe~2", "bot-qa~2")
	fePrompt, qaPrompt := prompts["bot-fe~2"], prompts["bot-qa~2"]
	if !strings.Contains(fePrompt, "你被选为主回复者") {
		t.Fatalf("first spawned instance must be elected primary: %s", fePrompt)
	}
	if !strings.Contains(qaPrompt, "主回复者：前端 #2") {
		t.Fatalf("second spawned instance must reference the spawned primary: %s", qaPrompt)
	}
}

func TestLockedSpawnSpaceWakeIgnoresFullMainQueue(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	fullQueue := make([]*spaceInvoke, maxSpaceQueue)
	for i := range fullQueue {
		fullQueue[i] = queuedInvoke(f.sp, "bot-fe", "q-"+string(rune('a'+i)), "mention", "排队任务")
	}
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "", fullQueue...)

	if err := f.send("紧急新开并行处理", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-lead")
	if res := f.h.requestSpaceWake(spaceWakeRequest{Key: f.key("bot-lead"), To: "前端", Reason: "并行任务"}); !res.OK {
		t.Fatalf("locked spawn space_wake must not be blocked by main queue limit: %s", res.Error)
	}
	f.endTurn("bot-lead", "已交给前端新实例")
	f.waitCall(t, "prompt", "bot-fe~2")
}
