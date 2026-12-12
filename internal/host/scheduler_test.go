package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

	// Re-running migration or deleting the migrated job must not duplicate it.
	if err := sched.deleteJob(jobs[0].ID); err != nil {
		t.Fatalf("deleteJob: %v", err)
	}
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
