package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *spawnFixture) live(actorID string) (SpaceMemberLive, bool) {
	for _, m := range f.h.spaceMembersLive(f.sp, f.sid) {
		if spaceActorID(m.BotID, m.WorkerID) == actorID {
			return m, true
		}
	}
	return SpaceMemberLive{}, false
}

func (f *spawnFixture) closeWorker(actorID string) error {
	return f.api.CloseSpaceWorker(context.Background(), f.sp.ID, f.sid, actorID)
}

// spawnIdle runs one task in a new instance of 前端 and lets it finish.
func (f *spawnFixture) spawnIdle(t *testing.T, actorID string) {
	t.Helper()
	if err := f.send("@前端 任务 "+actorID, "spawn", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", actorID)
	f.endTurn(actorID, "完成 "+actorID)
}

func (f *spawnFixture) dispatch(t *testing.T, block string) {
	t.Helper()
	if err := f.send("开工", "queue", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-lead")
	f.endTurn("bot-lead", "<dispatch>"+block+"</dispatch>")
}

func TestDispatchFansOutTasksOfOneMember(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	f.dispatch(t, `[{"to":"前端","task":"T1"},{"to":"前端","task":"T2"},{"to":"测试","task":"Q1"},{"to":"前端","task":"T3"}]`)
	want := map[string]string{"bot-fe": "T1", "bot-fe~2": "T2", "bot-fe~3": "T3", "bot-qa": "Q1"}
	for actorID, task := range want {
		waitUntil(t, actorID+" running", func() bool { m, _ := f.live(actorID); return m.Task == task })
	}
	if m, _ := f.live("bot-fe"); m.WorkerID != "" {
		t.Errorf("the main instance takes the first task: %+v", m)
	}
	for actorID, task := range want {
		f.endTurn(actorID, "结果 "+task)
	}
	prompt := f.waitCall(t, "prompt", "bot-lead")
	for _, text := range []string{"@前端 #2", "@前端 #3", "结果 T1", "结果 T2", "结果 T3", "结果 Q1"} {
		if !strings.Contains(prompt, text) {
			t.Errorf("the one summary turn lacks %q", text)
		}
	}
	if m, _ := f.live("bot-lead"); m.Task != "汇总成员的执行结果" {
		t.Errorf("unexpected preview of the summary turn: %q", m.Task)
	}
}

func TestFanOutSpaceDispatch(t *testing.T) {
	for name, tc := range map[string]struct {
		busy  bool
		block string
		want  string // resulting strategies
	}{
		"idle main takes the first": {false, `[{"to":"前端","task":"A"},{"to":"前端","task":"B"}]`, ",spawn"},
		"busy main takes none":      {true, `[{"to":"前端","task":"A"},{"to":"前端","task":"B"}]`, "spawn,spawn"},
		"single task still queues":  {true, `[{"to":"前端","task":"A"},{"to":"测试","task":"B"}]`, ","},
		"explicit queue is kept":    {false, `[{"to":"前端","task":"A","strategy":"queue"},{"to":"前端","task":"B","strategy":"queue"}]`, ","},
		"interrupt takes the main":  {true, `[{"to":"前端","task":"A"},{"to":"前端","task":"B","strategy":"interrupt"}]`, "spawn,interrupt"},
		"named instance is kept":    {false, `[{"to":"前端","task":"A"},{"to":"前端 #2","task":"B"}]`, ","},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSpawnFixture(t, SpaceInput{})
			if tc.busy {
				busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
			}
			items, _ := parseSpaceDispatches("<dispatch>"+tc.block+"</dispatch>", f.sp, f.h.getSettings().Bots)
			var entries []SpaceDispatchEntry
			for _, it := range items {
				entries = append(entries, f.h.newSpaceDispatchEntry(it, ""))
			}
			f.h.fanOutSpaceDispatch(f.sp.ID, f.sid, entries)
			var got []string
			for _, e := range entries {
				got = append(got, e.Strategy)
			}
			if strings.Join(got, ",") != tc.want {
				t.Fatalf("got %q, want %q", strings.Join(got, ","), tc.want)
			}
		})
	}
}

func TestFanOutBeyondTheLimitQueues(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 2})
	busySpaceMember(f.h, f.sp, "bot-fe", "run-fe", "")
	f.dispatch(t, `[{"to":"前端","task":"A"},{"to":"前端","task":"B"},{"to":"前端","task":"C"}]`)
	f.waitCall(t, "prompt", "bot-fe~2")
	waitUntil(t, "overflow queued", func() bool { return len(snapshotMember(f.h, f.sp, "bot-fe").queue) == 2 })
	if got := f.workers(); len(got) != 1 {
		t.Fatalf("limit exceeded: %v", got)
	}
	if !f.hasNotice("改为排队执行") {
		t.Error("the fallback must be announced")
	}
}

func TestFanOutFromIdleMainRespectsRoleAndSessionLimits(t *testing.T) {
	t.Run("role limit", func(t *testing.T) {
		f := newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 2})
		f.dispatch(t, `[{"to":"前端","task":"A"},{"to":"前端","task":"B"},{"to":"前端","task":"C"}]`)
		f.waitCall(t, "prompt", "bot-fe")
		f.waitCall(t, "prompt", "bot-fe~2")
		waitUntil(t, "third task queued on main", func() bool { return len(snapshotMember(f.h, f.sp, "bot-fe").queue) == 1 })
		if got := f.workers(); len(got) != 1 || got[0] != "bot-fe~2" {
			t.Fatalf("role limit exceeded when main started idle: %v", got)
		}
		if !f.hasNotice("改为排队执行") {
			t.Error("expected overflow notice")
		}
	})

	t.Run("session limit", func(t *testing.T) {
		f := newSpawnFixture(t, SpaceInput{MaxRoleWorkers: 3, MaxSessionWorkers: 2})
		f.dispatch(t, `[{"to":"前端","task":"A"},{"to":"前端","task":"B"},{"to":"测试","task":"Q"}]`)
		f.waitCall(t, "prompt", "bot-fe")
		f.waitCall(t, "prompt", "bot-qa")
		waitUntil(t, "overflow queued on main", func() bool { return len(snapshotMember(f.h, f.sp, "bot-fe").queue) == 1 })
		if got := f.workers(); len(got) != 0 {
			t.Fatalf("session limit exceeded when multiple roles started idle: %v", got)
		}
		if !f.hasNotice("改为排队执行") {
			t.Error("expected session-limit overflow notice")
		}
	})
}

func TestCloseSpaceWorkerAbortedByWorkKeepsWorktreeAndResumeID(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{Cwd: initTestSpaceGitRepo(t)})
	if err := f.send("@前端 任务", "spawn", ""); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); snapshotMember(f.h, f.sp, "bot-fe~2").activeRun == "" && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	wtPath := f.h.spaces.memberState(f.sp.ID, f.sid, "bot-fe~2").WorktreePath
	if wtPath == "" || !isDir(wtPath) {
		t.Fatalf("expected clean worktree for bot-fe~2, got %q", wtPath)
	}
	f.endTurn("bot-fe~2", "done")

	calls, respond := lifecycleSidecar(t, f.h, map[string]bool{"close": true})
	f.calls = calls
	done := make(chan error, 1)
	go func() { done <- f.closeWorker("bot-fe~2") }()
	closing := lifecycleCall(t, calls, "close", f.key("bot-fe~2"))

	if err := f.send("@前端 #2 继续", "queue", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "arriving task waiting", func() bool {
		f.h.spaceMu.Lock()
		defer f.h.spaceMu.Unlock()
		return f.h.spaceRuntimes[spaceRunKey(f.sp.ID, f.sid)].sessions["bot-fe~2"].starting
	})
	respond(closing)
	if err := <-done; err == nil {
		t.Fatal("expected closeSpaceWorker to abort when new work arrived")
	}
	open := f.waitCall(t, "open", "bot-fe~2")
	if !strings.Contains(open, `"resumeId":"my-project-session"`) {
		t.Fatalf("aborted close must preserve AcpSessionID for resume: %s", open)
	}
	if !isDir(wtPath) {
		t.Fatalf("aborted close must preserve worktree %q", wtPath)
	}
}

func TestIdleWorkerIsRecycledAndResumes(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	f.spawnIdle(t, "bot-fe~2")
	f.spawnIdle(t, "bot-fe~3")
	if err := f.send("@前端 主实例", "queue", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-fe")
	f.endTurn("bot-fe", "ok")
	if err := f.send("@前端 #3 继续", "queue", ""); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "prompt", "bot-fe~3")
	f.waitPrompts(t, "bot-fe~3")

	recycle := func(after time.Duration) int {
		return f.h.recycleIdleSpaceWorkers(f.sp.ID, f.sid, now()+after.Milliseconds())
	}
	if n := recycle(spaceWorkerIdleTTL - time.Minute); n != 0 {
		t.Fatalf("recycled %d instances too early", n)
	}
	// Neither the busy instance nor the idle main one may be shut down.
	if n := recycle(spaceWorkerIdleTTL + time.Minute); n != 1 {
		t.Fatalf("recycled %d instances, want 1", n)
	}
	f.waitCall(t, "close", "bot-fe~2")
	if m, ok := f.live("bot-fe~2"); !ok || !m.Sleeping || m.Status != "idle" {
		t.Fatalf("a recycled instance must stay listed as sleeping: %+v", m)
	}
	if n := recycle(spaceWorkerIdleTTL + time.Minute); n != 0 {
		t.Fatal("a sleeping instance must not be recycled again")
	}
	if err := f.send("@前端 #2 继续", "queue", ""); err != nil {
		t.Fatal(err)
	}
	if open := f.waitCall(t, "open", "bot-fe~2"); !strings.Contains(open, `"resumeId":"my-project-session"`) {
		t.Fatalf("waking up must resume the ACP session: %s", open)
	}
	f.waitCall(t, "prompt", "bot-fe~2")
}

// A task that arrives while the agent is being shut down must neither reach the
// dying agent nor get lost, and it calls off closing the instance.
func TestWorkArrivingDuringSuspendWaits(t *testing.T) {
	for name, suspend := range map[string]func(*spawnFixture) error{
		"recycle": func(f *spawnFixture) error {
			f.h.recycleIdleSpaceWorkers(f.sp.ID, f.sid, now()+2*spaceWorkerIdleTTL.Milliseconds())
			return nil
		},
		"close": func(f *spawnFixture) error { return f.closeWorker("bot-fe~2") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newSpawnFixture(t, SpaceInput{})
			f.spawnIdle(t, "bot-fe~2")
			calls, respond := lifecycleSidecar(t, f.h, map[string]bool{"close": true})
			f.calls = calls
			done := make(chan error, 1)
			go func() { done <- suspend(f) }()
			closing := lifecycleCall(t, calls, "close", f.key("bot-fe~2"))
			if err := f.send("@前端 #2 新任务", "queue", ""); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, "task waiting", func() bool {
				f.h.spaceMu.Lock()
				defer f.h.spaceMu.Unlock()
				return f.h.spaceRuntimes[spaceRunKey(f.sp.ID, f.sid)].sessions["bot-fe~2"].starting
			})
			// The agent's own "closed" report must not disturb the waiting task.
			f.h.spaceSessionClosed(f.sp.ID, f.sid, "bot-fe~2", "")
			select {
			case c := <-calls:
				t.Fatalf("%s sent before the old agent closed", c.Method)
			case <-time.After(100 * time.Millisecond):
			}
			respond(closing)
			if err := <-done; (name == "close") != (err != nil) {
				t.Fatalf("unexpected result: %v", err)
			}
			if prompt := f.waitCall(t, "prompt", "bot-fe~2"); !strings.Contains(prompt, "新任务") {
				t.Fatalf("wrong prompt: %s", prompt)
			}
		})
	}
}

func TestCloseSpaceWorker(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{})
	f.spawnIdle(t, "bot-fe~2")
	for _, id := range []string{"bot-fe", "bot-lead", "bot-fe~9"} {
		if err := f.closeWorker(id); err == nil {
			t.Errorf("%s must not be closable", id)
		}
	}
	busySpaceMember(f.h, f.sp, "bot-fe~3", "run-3", "")
	if err := f.closeWorker("bot-fe~3"); err == nil {
		t.Error("a running instance must be stopped first")
	}
	if err := f.closeWorker("bot-fe~2"); err != nil {
		t.Fatal(err)
	}
	f.waitCall(t, "close", "bot-fe~2")
	if _, ok := f.live("bot-fe~2"); ok || !f.hasNotice("已关闭并行实例 @前端 #2") {
		t.Fatal("the instance must be gone, with a notice")
	}
	if err := f.closeWorker("bot-fe~2"); err == nil {
		t.Error("closing twice must fail")
	}
	f.endTurn("bot-fe~3", "")
	if err := f.closeWorker("bot-fe~3"); err != nil {
		t.Fatal(err)
	}
	f.spawnIdle(t, "bot-fe~4") // slots of closed instances are never reused
}

func TestCloseSpaceWorkerKeepsUnmergedWorktree(t *testing.T) {
	f := newSpawnFixture(t, SpaceInput{Cwd: initTestSpaceGitRepo(t)})
	ctx := context.Background()
	path := map[string]string{}
	for _, id := range []string{"bot-fe~2", "bot-fe~3", "bot-fe~4"} {
		if err := f.send("@前端 "+id, "spawn", ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"bot-fe~2", "bot-fe~3", "bot-fe~4"} {
		// "git worktree add" can take several seconds on a loaded machine.
		for deadline := time.Now().Add(time.Minute); snapshotMember(f.h, f.sp, id).activeRun == "" && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		if path[id] = f.h.spaces.memberState(f.sp.ID, f.sid, id).WorktreePath; path[id] == "" {
			t.Fatalf("%s has no worktree", id)
		}
	}
	// #2 stays clean, #3 has an uncommitted file, #4 an unmerged commit.
	for _, id := range []string{"bot-fe~3", "bot-fe~4"} {
		if err := os.WriteFile(filepath.Join(path[id], "work.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-m", "work"}} {
		if _, err := f.h.runGit(ctx, path["bot-fe~4"], args...); err != nil {
			t.Fatal(err)
		}
	}
	for id := range path {
		f.endTurn(id, "done")
		if err := f.closeWorker(id); err != nil {
			t.Fatal(err)
		}
	}
	if isDir(path["bot-fe~2"]) || !isDir(path["bot-fe~3"]) || !isDir(path["bot-fe~4"]) {
		t.Fatal("only the clean worktree may be removed")
	}
	if got := f.workers(); len(got) != 0 {
		t.Fatalf("closed instances still listed: %v", got)
	}
	list, err := f.api.SpaceWorktrees(ctx, f.sp.ID, f.sid)
	if err != nil || len(list) != 2 {
		t.Fatalf("kept worktrees must stay manageable: %+v, %v", list, err)
	}
	if last := f.h.spaces.lastWorkerSlot(f.sp.ID, f.sid, "bot-fe"); last != 4 {
		t.Fatalf("lost track of used slots: %d", last)
	}
	if err := f.api.CleanupSpaceWorktrees(ctx, f.sp.ID, f.sid, "bot-fe~3", true); err != nil || isDir(path["bot-fe~3"]) {
		t.Fatalf("explicit cleanup must still work: %v", err)
	}
}
