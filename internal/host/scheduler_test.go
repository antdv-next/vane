package host

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestComputeNextRunMs(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	base := time.Date(2026, 5, 1, 8, 30, 0, 0, loc) // Friday

	t.Run("daily same day and next day", func(t *testing.T) {
		parsed, err := parseScheduleSpec("daily 09:00", loc)
		if err != nil {
			t.Fatalf("parse daily: %v", err)
		}
		got, ok := parsed.nextRunAfter(base, loc)
		want := time.Date(2026, 5, 1, 9, 0, 0, 0, loc)
		if !ok || !got.Equal(want) {
			t.Fatalf("got (%v, %v), want (%v, true)", got, ok, want)
		}

		afterNine := time.Date(2026, 5, 1, 9, 0, 0, 0, loc)
		got2, ok2 := parsed.nextRunAfter(afterNine, loc)
		want2 := time.Date(2026, 5, 2, 9, 0, 0, 0, loc)
		if !ok2 || !got2.Equal(want2) {
			t.Fatalf("got (%v, %v), want (%v, true)", got2, ok2, want2)
		}
	})

	t.Run("interval", func(t *testing.T) {
		parsed, err := parseScheduleSpec("every 45m", loc)
		if err != nil {
			t.Fatalf("parse interval: %v", err)
		}
		got, ok := parsed.nextRunAfter(base, loc)
		want := base.Add(45 * time.Minute)
		if !ok || !got.Equal(want) {
			t.Fatalf("got (%v, %v), want (%v, true)", got, ok, want)
		}
	})

	t.Run("cron weekdays", func(t *testing.T) {
		parsed, err := parseScheduleSpec("30 9 * * 1-5", loc)
		if err != nil {
			t.Fatalf("parse cron: %v", err)
		}
		// Friday 08:30 -> Friday 09:30
		got, ok := parsed.nextRunAfter(base, loc)
		want := time.Date(2026, 5, 1, 9, 30, 0, 0, loc)
		if !ok || !got.Equal(want) {
			t.Fatalf("got (%v, %v), want (%v, true)", got, ok, want)
		}
		// Friday 09:30 -> Monday May 4 09:30
		got2, ok2 := parsed.nextRunAfter(want, loc)
		want2 := time.Date(2026, 5, 4, 9, 30, 0, 0, loc)
		if !ok2 || !got2.Equal(want2) {
			t.Fatalf("got (%v, %v), want (%v, true)", got2, ok2, want2)
		}
	})

	t.Run("one-shot at", func(t *testing.T) {
		parsed, err := parseScheduleSpec("at 2026-05-01 10:15", loc)
		if err != nil {
			t.Fatalf("parse at: %v", err)
		}
		got, ok := parsed.nextRunAfter(base, loc)
		want := time.Date(2026, 5, 1, 10, 15, 0, 0, loc)
		if !ok || !got.Equal(want) {
			t.Fatalf("got (%v, %v), want (%v, true)", got, ok, want)
		}
		if _, ok := parsed.nextRunAfter(want, loc); ok {
			t.Fatalf("expected expired one-shot schedule to return ok=false")
		}
	})
}

func TestScheduleStorePersistenceAndMigration(t *testing.T) {
	dir := t.TempDir()
	// Seed settings.json with a legacy Bot.Schedule.
	s := loadSettings(dir)
	s.Bots = []Bot{
		{
			ID:       "bot-legacy",
			Name:     "晨报助手",
			AgentID:  "claude",
			Schedule: "daily 08:30",
			Prompt:   "汇总今日待办",
			Enabled:  true,
		},
	}
	if err := saveSettings(dir, s); err != nil {
		t.Fatalf("saveSettings: %v", err)
	}

	st, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore: %v", err)
	}
	h := &Host{opts: Options{DataDir: dir}, settings: s}
	sched := newBotScheduler(h, st)
	sched.migrateLegacyBotSchedules()

	jobs := sched.listJobs("bot-legacy")
	if len(jobs) != 1 {
		t.Fatalf("expected 1 migrated job, got %d", len(jobs))
	}
	if jobs[0].Schedule != "daily 08:30" || jobs[0].Prompt != "汇总今日待办" || !jobs[0].Enabled || jobs[0].NextRunAt == 0 {
		t.Fatalf("unexpected migrated job: %+v", jobs[0])
	}

	// Legacy Bot.Schedule must be cleared from settings.json after migration so
	// losing schedules.json later cannot resurrect disabled/deleted jobs.
	reloadedSettings := loadSettings(dir)
	if len(reloadedSettings.Bots) != 1 || reloadedSettings.Bots[0].Schedule != "" {
		t.Fatalf("expected migrated legacy Bot.Schedule cleared in settings.json, got %+v", reloadedSettings.Bots)
	}

	// Re-running migration or deleting the migrated job (even after removing schedules.json) must not recreate it.
	if err := sched.deleteJob(jobs[0].ID); err != nil {
		t.Fatalf("deleteJob: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "schedules.json"))
	st2, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("reopen schedule store: %v", err)
	}
	sched2 := newBotScheduler(h, st2)
	sched2.migrateLegacyBotSchedules()
	if got := len(sched2.listJobs("bot-legacy")); got != 0 {
		t.Fatalf("expected deleted migrated job not to be recreated, got %d", got)
	}
}

func TestSchedulerMisfirePolicies(t *testing.T) {
	dir := t.TempDir()
	st, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore: %v", err)
	}
	base := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	nowVal := base
	var clockMu sync.Mutex
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return nowVal
	}
	setNow := func(tm time.Time) {
		clockMu.Lock()
		defer clockMu.Unlock()
		nowVal = tm
	}

	sched := newBotScheduler(nil, st)
	sched.clock = getNow

	var mu sync.Mutex
	triggered := map[string]string{}
	sched.executor = func(_ context.Context, job ScheduledJob, run *ScheduleRun) (string, string, error) {
		mu.Lock()
		triggered[job.ID] = run.Trigger
		mu.Unlock()
		return "conv-1", "done", nil
	}

	skipJob, err := sched.saveJob(ScheduledJobInput{
		BotID:         "bot-1",
		Name:          "跳过过期",
		Enabled:       true,
		Schedule:      "every 10m",
		MisfirePolicy: scheduleMisfireSkip,
	})
	if err != nil {
		t.Fatalf("save skipJob: %v", err)
	}
	runOnceJob, err := sched.saveJob(ScheduledJobInput{
		BotID:         "bot-1",
		Name:          "补跑一次",
		Enabled:       true,
		Schedule:      "every 10m",
		MisfirePolicy: scheduleMisfireRunOnce,
	})
	if err != nil {
		t.Fatalf("save runOnceJob: %v", err)
	}

	// Simulate laptop sleep for 25 minutes (15m past NextRunAt -> misfire).
	setNow(base.Add(25 * time.Minute))
	sched.tick(getNow())
	sched.wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if _, ok := triggered[skipJob.ID]; ok {
		t.Fatalf("expected skipJob not to run on misfire")
	}
	if trig, ok := triggered[runOnceJob.ID]; !ok || trig != "misfire" {
		t.Fatalf("expected runOnceJob to run with trigger=misfire, got (%q, %v)", trig, ok)
	}

	// Both jobs should have advanced NextRunAt into the future.
	updatedSkip, _ := st.get(skipJob.ID)
	if updatedSkip.NextRunAt <= getNow().UnixMilli() {
		t.Fatalf("expected skipJob NextRunAt to advance past now, got %d <= %d", updatedSkip.NextRunAt, getNow().UnixMilli())
	}
}

func TestSchedulerOverlapAndCircuitBreaker(t *testing.T) {
	dir := t.TempDir()
	st, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore: %v", err)
	}
	sched := newBotScheduler(nil, st)

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	sched.executor = func(_ context.Context, _ ScheduledJob, _ *ScheduleRun) (string, string, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		return "", "", errors.New("boom")
	}

	maxFail := 2
	job, err := sched.saveJob(ScheduledJobInput{
		BotID:                  "bot-1",
		Name:                   "巡检任务",
		Enabled:                true,
		Schedule:               "every 5m",
		MaxConsecutiveFailures: &maxFail,
	})
	if err != nil {
		t.Fatalf("saveJob: %v", err)
	}

	// Run 1 starts and blocks; concurrent runNow must be rejected and recorded as skipped_overlap.
	if _, err := sched.runNow(job.ID); err != nil {
		t.Fatalf("first runNow: %v", err)
	}
	<-started
	if _, err := sched.runNow(job.ID); err == nil {
		t.Fatalf("expected second concurrent runNow to fail with overlap error")
	}
	close(release)
	sched.wg.Wait()

	// After 1st failure: still enabled, ConsecutiveFailures == 1.
	after1, _ := st.get(job.ID)
	if !after1.Enabled || after1.ConsecutiveFailures != 1 || after1.AutoPaused {
		t.Fatalf("unexpected state after 1st failure: %+v", after1)
	}

	// 2nd failure triggers circuit breaker -> Enabled=false, AutoPaused=true.
	if _, err := sched.runNow(job.ID); err != nil {
		t.Fatalf("second runNow: %v", err)
	}
	sched.wg.Wait()

	after2, _ := st.get(job.ID)
	if after2.Enabled || !after2.AutoPaused || after2.ConsecutiveFailures != 2 {
		t.Fatalf("expected circuit breaker auto-pause after 2 failures, got %+v", after2)
	}

	runs := sched.listRuns(job.ID, 10)
	if len(runs) != 3 { // 2 failed runs + 1 skipped_overlap
		t.Fatalf("expected 3 runs recorded, got %d: %+v", len(runs), runs)
	}

	// Re-enabling resets AutoPaused and ConsecutiveFailures.
	reEnabled, err := sched.toggleJob(job.ID, true)
	if err != nil {
		t.Fatalf("toggleJob(true): %v", err)
	}
	if !reEnabled.Enabled || reEnabled.AutoPaused || reEnabled.ConsecutiveFailures != 0 || reEnabled.NextRunAt == 0 {
		t.Fatalf("unexpected re-enabled state: %+v", reEnabled)
	}
}

func TestSchedulerSecurityDSTAndLifecycleFixes(t *testing.T) {
	t.Run("path traversal blocked in listRuns and deleteJob", func(t *testing.T) {
		dir := t.TempDir()
		secret := filepath.Join(dir, "secret.jsonl")
		if err := os.WriteFile(secret, []byte(`{"id":"r1","jobId":"x","status":"ok"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		st, err := openScheduleStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		sched := newBotScheduler(nil, st)
		if runs := sched.listRuns("../secret", 10); len(runs) != 0 {
			t.Fatalf("expected path traversal to return empty, got %+v", runs)
		}
		if err := sched.deleteJob("../secret"); err == nil {
			t.Fatalf("expected deleteJob to reject path traversal ID")
		}
		if _, err := os.Stat(secret); err != nil {
			t.Fatalf("secret file must remain intact: %v", err)
		}
	})

	t.Run("DST spring-forward daily and fall-back cron", func(t *testing.T) {
		ny, err := resolveScheduleLocation("America/New_York")
		if err != nil {
			t.Fatalf("load America/New_York: %v", err)
		}
		// Spring-forward: 2026-03-08 02:30 normalizes to 03:30 EDT; next day must stay 02:30 EDT, not 03:30 EDT.
		daily, err := parseScheduleSpec("daily 02:30", ny)
		if err != nil {
			t.Fatal(err)
		}
		atSpring := time.Date(2026, 3, 8, 3, 30, 0, 0, ny)
		nextDay, ok := daily.nextRunAfter(atSpring, ny)
		if !ok || nextDay.Hour() != 2 || nextDay.Minute() != 30 || nextDay.Day() != 9 {
			t.Fatalf("daily spring-forward next = %v, want 2026-03-09 02:30", nextDay)
		}

		// Fall-back: 2026-11-01 01:30 EDT must NOT double-fire at 01:30 EST one hour later.
		cron, err := parseScheduleSpec("30 1 * * *", ny)
		if err != nil {
			t.Fatal(err)
		}
		firstFallBack := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(ny) // 01:30 EDT (UTC-4)
		nextCron, ok := cron.nextRunAfter(firstFallBack, ny)
		if !ok || nextCron.Day() != 2 || nextCron.Hour() != 1 || nextCron.Minute() != 30 {
			t.Fatalf("cron fall-back next = %v, want 2026-11-02 01:30", nextCron)
		}
	})

	t.Run("impossible cron rejected and maxConsecutiveFailures 0 serialized", func(t *testing.T) {
		st, err := openScheduleStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sched := newBotScheduler(nil, st)
		if _, err := sched.saveJob(ScheduledJobInput{
			BotID:    "bot-1",
			Name:     "Feb 31",
			Enabled:  true,
			Schedule: "0 9 31 2 *",
		}); err == nil {
			t.Fatalf("expected impossible cron 0 9 31 2 * to be rejected")
		}
		zero := 0
		job, err := sched.saveJob(ScheduledJobInput{
			BotID:                  "bot-1",
			Name:                   "No pause",
			Enabled:                true,
			Schedule:               "every 10m",
			MaxConsecutiveFailures: &zero,
		})
		if err != nil {
			t.Fatalf("saveJob: %v", err)
		}
		raw, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"maxConsecutiveFailures":0`) {
			t.Fatalf("expected maxConsecutiveFailures:0 in JSON, got %s", string(raw))
		}
	})

	t.Run("Stop cancels active run without tripping circuit breaker and deleteJobsByBot cleans up", func(t *testing.T) {
		st, err := openScheduleStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sched := newBotScheduler(nil, st)
		started := make(chan struct{})
		sched.executor = func(ctx context.Context, job ScheduledJob, run *ScheduleRun) (string, string, error) {
			close(started)
			<-ctx.Done()
			return "", "", ctx.Err()
		}
		maxFail := 1
		job, err := sched.saveJob(ScheduledJobInput{
			BotID:                  "bot-del",
			Name:                   "Shutdown job",
			Enabled:                true,
			Schedule:               "every 10m",
			MaxConsecutiveFailures: &maxFail,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sched.runNow(job.ID); err != nil {
			t.Fatal(err)
		}
		<-started
		sched.Stop()

		after, ok := st.get(job.ID)
		if !ok {
			t.Fatalf("job disappeared")
		}
		if after.ConsecutiveFailures != 0 || after.AutoPaused || after.LastStatus != "cancelled" {
			t.Fatalf("expected cancelled without failure count on Stop, got %+v", after)
		}

		sched.deleteJobsByBot("bot-del")
		if left := sched.listJobs("bot-del"); len(left) != 0 {
			t.Fatalf("expected deleteJobsByBot to remove all jobs, got %+v", left)
		}
	})
}

type fakeSidecarCall struct {
	Method string
	Params map[string]any
}

func newFakeSidecarHost(t *testing.T, botAutoAllow bool, onCall func(h *Host, method string, params map[string]any) any) (*Host, *[]fakeSidecarCall, *sync.Mutex) {
	t.Helper()
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.flush)
	schedStore, err := openScheduleStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	sc := &sidecarProc{
		stdin:   pw,
		pending: map[int64]chan rpcResponse{},
		dead:    make(chan struct{}),
	}
	binDir := t.TempDir()
	binName := "codex"
	if runtime.GOOS == "windows" {
		binName = "codex.exe"
	}
	fakeBin := filepath.Join(binDir, binName)
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	botAllow := botAutoAllow
	h := &Host{
		store:     st,
		opts:      Options{DataDir: dir, Push: func(Push) {}},
		envLoaded: true,
		env:       []string{"PATH=" + binDir + string(os.PathListSeparator) + "/bin:/usr/bin"},
		presets:   []preset{{ID: "codex", Name: "Codex", Command: fakeBin, Probe: "codex"}},
		lives:     map[string]*live{},
		sc:        sc,
		settings: Settings{
			AutoAllow: false,
			Bots: []Bot{
				{
					ID:        "bot-perm",
					Name:      "PermBot",
					AgentID:   "codex",
					AutoAllow: &botAllow,
				},
			},
		},
	}
	h.scheduler = newBotScheduler(h, schedStore)

	var callsMu sync.Mutex
	var calls []fakeSidecarCall
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
		for scanner.Scan() {
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			callsMu.Lock()
			calls = append(calls, fakeSidecarCall{Method: req.Method, Params: req.Params})
			callsMu.Unlock()

			var res any = map[string]any{}
			if onCall != nil {
				res = onCall(h, req.Method, req.Params)
			}
			raw, _ := json.Marshal(res)
			sc.mu.Lock()
			ch := sc.pending[req.ID]
			delete(sc.pending, req.ID)
			sc.mu.Unlock()
			if ch != nil {
				ch <- rpcResponse{Result: raw}
			}
		}
	}()
	t.Cleanup(func() {
		_ = pw.Close()
		_ = pr.Close()
		<-done
	})
	return h, &calls, &callsMu
}

func TestSchedulerRespectsBotPermissionAndPendingSnapshot(t *testing.T) {
	permArrived := make(chan struct{})
	var notifiedConv atomic.Value
	h, calls, callsMu := newFakeSidecarHost(t, false, func(h *Host, method string, params map[string]any) any {
		switch method {
		case "open":
			return map[string]any{"sessionId": "acp-1", "resumed": false}
		case "prompt":
			key, _ := params["key"].(string)
			go func() {
				h.agentEvents(key, []Event{
					{
						"type":      "permission_request",
						"requestId": "req-wait-1",
						"toolCall":  map[string]any{"title": "Write file", "kind": "edit"},
						"options": []map[string]any{
							{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
							{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
						},
					},
				})
				close(permArrived)
			}()
			return map[string]any{}
		default:
			return map[string]any{}
		}
	})
	h.settings.NotifyNeedYou = true
	h.opts.HasMainWindow = func() bool { return false }
	h.opts.Notify = func(convID, title, subtitle, body string, sound bool) error {
		notifiedConv.Store(convID)
		return nil
	}

	// Scheduled tasks follow the Bot's permission mode and never escalate past Bot.AutoAllow=false.
	job, err := h.scheduler.saveJob(ScheduledJobInput{
		BotID:         "bot-perm",
		Name:          "Inherit Bot Permission",
		Enabled:       true,
		Schedule:      "every 10m",
		SessionPolicy: scheduleSessionNew,
		NotifyPolicy:  scheduleNotifyNever,
	})
	if err != nil {
		t.Fatalf("saveJob: %v", err)
	}
	if _, err := h.scheduler.runNow(job.ID); err != nil {
		t.Fatalf("runNow: %v", err)
	}
	select {
	case <-permArrived:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for permission_request")
	}

	pending := h.listPendingPermissions()
	if len(pending) != 1 || pending[0].RequestID != "req-wait-1" || pending[0].Scope != "bot" {
		t.Fatalf("expected 1 bot pending permission snapshot, got %+v", pending)
	}
	convID := pending[0].ConversationID
	if got := notifiedConv.Load(); got != convID {
		t.Fatalf("expected tray OS notification for conv %s, got %v", convID, got)
	}

	// Resolve permission and finish turn; pending snapshot must clear.
	h.agentEvents(convID, []Event{
		{"type": "permission_resolved", "requestId": "req-wait-1", "optionId": "allow"},
		{"type": "message_delta", "text": "done"},
		{"type": "turn_end", "stopReason": "end_turn"},
	})
	h.scheduler.wg.Wait()

	if left := h.listPendingPermissions(); len(left) != 0 {
		t.Fatalf("expected pending permissions to clear after resolution, got %+v", left)
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	for _, c := range *calls {
		if c.Method == "open" && c.Params["key"] == convID {
			if allow, _ := c.Params["autoAllow"].(bool); allow {
				t.Fatalf("expected open autoAllow=false (respecting bot AutoAllow=false), calls=%+v", *calls)
			}
		}
	}
}

func TestScheduleStoreSyncsDiskBeforeWritePreventsClobber(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)

	stA, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore A: %v", err)
	}
	schedA := newBotScheduler(nil, stA)
	schedA.clock = func() time.Time { return base }

	job1, err := schedA.saveJob(ScheduledJobInput{
		BotID:    "bot-1",
		Name:     "检测更新",
		Enabled:  true,
		Schedule: "every 10m",
	})
	if err != nil {
		t.Fatalf("saveJob job1: %v", err)
	}
	job2, err := schedA.saveJob(ScheduledJobInput{
		BotID:    "bot-1",
		Name:     "巡检日志",
		Enabled:  true,
		Schedule: "every 30m",
	})
	if err != nil {
		t.Fatalf("saveJob job2: %v", err)
	}

	// Open a second scheduler instance pointing at the same data directory
	// (simulating a stale second process holding the earlier in-memory snapshot).
	stB, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore B: %v", err)
	}
	schedB := newBotScheduler(nil, stB)
	var dispatched atomic.Int32
	schedB.executor = func(_ context.Context, _ ScheduledJob, _ *ScheduleRun) (string, string, error) {
		dispatched.Add(1)
		return "", "ok", nil
	}

	// Instance A disables job1.
	if _, err := schedA.toggleJob(job1.ID, false); err != nil {
		t.Fatalf("toggleJob(false): %v", err)
	}

	// Instance B ticks past job1's old NextRunAt: must reload disk, see Enabled=false,
	// skip dispatch, and NOT overwrite schedules.json back to Enabled=true.
	schedB.clock = func() time.Time { return base.Add(11 * time.Minute) }
	schedB.tick(base.Add(11 * time.Minute))
	schedB.wg.Wait()
	if dispatched.Load() != 0 {
		t.Fatalf("expected disabled job1 not to dispatch on stale instance B, dispatched=%d", dispatched.Load())
	}

	// Instance B finalizing an in-flight run of job1 must preserve Enabled=false.
	schedB.finalizeRun(job1, ScheduleRun{ID: "run-1", JobID: job1.ID, BotID: job1.BotID, StartedAt: base.UnixMilli()}, "", "done", "ok", "")

	// Instance B updating unrelated job2 must also preserve job1's Enabled=false on disk.
	if _, err := schedB.saveJob(ScheduledJobInput{
		ID:       job2.ID,
		BotID:    job2.BotID,
		Name:     "巡检日志 v2",
		Enabled:  true,
		Schedule: "every 30m",
	}); err != nil {
		t.Fatalf("saveJob job2 on B: %v", err)
	}

	reopened, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	got1, ok := reopened.get(job1.ID)
	if !ok {
		t.Fatalf("job1 missing after reopen")
	}
	if got1.Enabled || got1.NextRunAt != 0 {
		t.Fatalf("job1 was clobbered back to enabled: %+v", got1)
	}
	if got1.LastStatus != "ok" {
		t.Fatalf("expected job1 LastStatus=ok, got %q", got1.LastStatus)
	}
	got2, ok := reopened.get(job2.ID)
	if !ok || got2.Name != "巡检日志 v2" {
		t.Fatalf("expected updated job2, got %+v ok=%v", got2, ok)
	}
}
