package host

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

const (
	defaultScheduleTimeoutSec  = 600
	defaultScheduleMaxFailures = 3
	defaultScheduleConcurrency = 3
	scheduleMisfireThreshold   = 2 * time.Minute
	scheduleHeartbeatInterval  = 30 * time.Second
	scheduleTargetBot          = "bot"
	scheduleSessionNew         = "new_session"
	scheduleSessionReuse       = "reuse_session"
	scheduleMisfireSkip        = "skip"
	scheduleMisfireRunOnce     = "run_once"
	scheduleNotifyOnError      = "on_error"
	scheduleNotifyAlways       = "always"
	scheduleNotifyNever        = "never"
)

type parsedScheduleKind int

const (
	parsedScheduleNone parsedScheduleKind = iota
	parsedScheduleDaily
	parsedScheduleInterval
	parsedScheduleCron
	parsedScheduleOnce
)

type parsedSchedule struct {
	kind        parsedScheduleKind
	hour        int
	minute      int
	interval    time.Duration
	onceAt      time.Time
	cronMin     uint64
	cronHour    uint64
	cronDOM     uint64
	cronMonth   uint64
	cronDOW     uint64
	cronDOMStar bool
	cronDOWStar bool
}

func resolveScheduleLocation(tz string) (*time.Location, error) {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("无效的时区 %q：%w", tz, err)
	}
	return loc, nil
}

// parseScheduleSpec parses "daily HH:MM", "every 30m", 5-field Unix cron, or "at <RFC3339 / YYYY-MM-DD HH:MM>".
func parseScheduleSpec(spec string, loc *time.Location) (parsedSchedule, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return parsedSchedule{}, errors.New("调度表达式不能为空")
	}
	if loc == nil {
		loc = time.Local
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "at ") {
		raw := strings.TrimSpace(s[3:])
		if raw == "" {
			return parsedSchedule{}, errors.New("一次性定时缺少时间，格式如 at 2026-12-12T09:00:00+08:00 或 at 2026-12-12 09:00")
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsedSchedule{kind: parsedScheduleOnce, onceAt: t.In(loc)}, nil
		}
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04"} {
			if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
				return parsedSchedule{kind: parsedScheduleOnce, onceAt: t}, nil
			}
		}
		return parsedSchedule{}, fmt.Errorf("无效的一次性时间 %q（支持 RFC3339 或 YYYY-MM-DD HH:MM）", raw)
	}

	fields := strings.Fields(s)
	if len(fields) == 5 {
		minMask, err := parseCronField(fields[0], 0, 59, false)
		if err != nil {
			return parsedSchedule{}, fmt.Errorf("Cron 分钟字段错误：%w", err)
		}
		hourMask, err := parseCronField(fields[1], 0, 23, false)
		if err != nil {
			return parsedSchedule{}, fmt.Errorf("Cron 小时字段错误：%w", err)
		}
		domMask, err := parseCronField(fields[2], 1, 31, false)
		if err != nil {
			return parsedSchedule{}, fmt.Errorf("Cron 日期字段错误：%w", err)
		}
		monMask, err := parseCronField(fields[3], 1, 12, false)
		if err != nil {
			return parsedSchedule{}, fmt.Errorf("Cron 月份字段错误：%w", err)
		}
		dowMask, err := parseCronField(fields[4], 0, 7, true)
		if err != nil {
			return parsedSchedule{}, fmt.Errorf("Cron 星期字段错误：%w", err)
		}
		return parsedSchedule{
			kind:        parsedScheduleCron,
			cronMin:     minMask,
			cronHour:    hourMask,
			cronDOM:     domMask,
			cronMonth:   monMask,
			cronDOW:     dowMask,
			cronDOMStar: fields[2] == "*" || strings.HasPrefix(fields[2], "*/"),
			cronDOWStar: fields[4] == "*" || strings.HasPrefix(fields[4], "*/"),
		}, nil
	}

	base, err := parseBotSchedule(s)
	if err != nil {
		return parsedSchedule{}, err
	}
	switch base.kind {
	case botScheduleDaily:
		return parsedSchedule{kind: parsedScheduleDaily, hour: base.hour, minute: base.minute}, nil
	case botScheduleInterval:
		return parsedSchedule{kind: parsedScheduleInterval, interval: base.interval}, nil
	default:
		return parsedSchedule{}, fmt.Errorf("无效的调度表达式 %q", spec)
	}
}

func (p parsedSchedule) cronDayMatches(t time.Time) bool {
	domOK := (p.cronDOM & (1 << uint(t.Day()))) != 0
	dowOK := (p.cronDOW & (1 << uint(t.Weekday()))) != 0
	if !p.cronDOMStar && !p.cronDOWStar {
		return domOK || dowOK
	}
	return domOK && dowOK
}

// nextRunAfter returns the next trigger timestamp strictly after from, or (zero, false)
// when no future occurrence exists (e.g. an expired one-shot schedule).
func (p parsedSchedule) nextRunAfter(from time.Time, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.Local
	}
	ref := from.In(loc)
	switch p.kind {
	case parsedScheduleOnce:
		target := p.onceAt.In(loc)
		if target.After(ref) {
			return target, true
		}
		return time.Time{}, false
	case parsedScheduleInterval:
		if p.interval <= 0 {
			return time.Time{}, false
		}
		return ref.Add(p.interval), true
	case parsedScheduleDaily:
		cand := time.Date(ref.Year(), ref.Month(), ref.Day(), p.hour, p.minute, 0, 0, loc)
		if !cand.After(ref) {
			cand = time.Date(ref.Year(), ref.Month(), ref.Day()+1, p.hour, p.minute, 0, 0, loc)
		}
		return cand, true
	case parsedScheduleCron:
		// Start at the next whole minute strictly after ref.
		t := ref.Truncate(time.Minute).Add(time.Minute)
		limit := t.AddDate(8, 0, 0)
		refY, refM, refD := ref.Date()
		refH, refMin := ref.Hour(), ref.Minute()
		for t.Before(limit) {
			if (p.cronMonth & (1 << uint(t.Month()))) == 0 {
				t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
				continue
			}
			if !p.cronDayMatches(t) {
				t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
				continue
			}
			if (p.cronHour & (1 << uint(t.Hour()))) == 0 {
				t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
				continue
			}
			if (p.cronMin & (1 << uint(t.Minute()))) == 0 {
				t = t.Add(time.Minute)
				continue
			}
			// Guard against DST fall-back repeating the exact same local wall-clock
			// minute (e.g. 01:30 EDT -> 01:30 EST) and double-firing a cron job.
			y, m, d := t.Date()
			if y == refY && m == refM && d == refD && t.Hour() == refH && t.Minute() == refMin {
				t = t.Add(time.Minute)
				continue
			}
			return t, true
		}
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}

func computeNextRunMs(spec, tz string, from time.Time) (int64, parsedScheduleKind, error) {
	loc, err := resolveScheduleLocation(tz)
	if err != nil {
		return 0, parsedScheduleNone, err
	}
	parsed, err := parseScheduleSpec(spec, loc)
	if err != nil {
		return 0, parsedScheduleNone, err
	}
	next, ok := parsed.nextRunAfter(from, loc)
	if !ok {
		return 0, parsed.kind, nil
	}
	return next.UnixMilli(), parsed.kind, nil
}

type activeScheduleRun struct {
	jobID  string
	runID  string
	convID string
	doneCh chan scheduleTurnOutcome
	once   sync.Once
}

type scheduleTurnOutcome struct {
	status string // ok | error | cancelled
	errMsg string
}

var errScheduleCancelled = errors.New("定时任务已中止")

func (a *activeScheduleRun) finish(out scheduleTurnOutcome) {
	a.once.Do(func() {
		a.doneCh <- out
		close(a.doneCh)
	})
}

type scheduleExecutorFunc func(ctx context.Context, job ScheduledJob, run *ScheduleRun) (convID, summary string, err error)

// botScheduler manages persistent 1:N scheduled jobs with wall-clock heartbeat
// sleep recovery, misfire policies, overlap/concurrency guards, timeouts, and
// circuit-breaker auto-pausing.
type botScheduler struct {
	h        *Host
	store    *scheduleStore
	clock    func() time.Time
	executor scheduleExecutorFunc

	sem chan struct{}

	mu            sync.Mutex
	activeJobs    map[string]string
	activeCancels map[string]context.CancelFunc
	activeConvs   map[string]*activeScheduleRun
	started       bool
	stoppedFlag   bool

	wakeCh  chan struct{}
	stopCh  chan struct{}
	stopped chan struct{}
	wg      sync.WaitGroup
}

func newBotScheduler(h *Host, st *scheduleStore) *botScheduler {
	s := &botScheduler{
		h:             h,
		store:         st,
		clock:         time.Now,
		sem:           make(chan struct{}, defaultScheduleConcurrency),
		activeJobs:    map[string]string{},
		activeCancels: map[string]context.CancelFunc{},
		activeConvs:   map[string]*activeScheduleRun{},
		wakeCh:        make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
		stopped:       make(chan struct{}),
	}
	s.executor = s.executeBotJob
	return s
}

func (s *botScheduler) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stoppedFlag
}

func (s *botScheduler) Start() {
	s.mu.Lock()
	if s.started || s.stoppedFlag {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()

	s.migrateLegacyBotSchedules()
	s.reconcileOnStartup()

	go s.runLoop()
}

func (s *botScheduler) Stop() {
	s.mu.Lock()
	if s.stoppedFlag {
		s.mu.Unlock()
		return
	}
	s.stoppedFlag = true
	wasStarted := s.started
	close(s.stopCh)
	s.mu.Unlock()

	if wasStarted {
		<-s.stopped
	}
	s.wg.Wait()
}

func (s *botScheduler) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *botScheduler) migrateLegacyBotSchedules() []ScheduledJob {
	if s.h == nil || s.store == nil {
		return nil
	}
	bots := s.h.getSettings().Bots
	nowTime := s.clock()
	nowMs := nowTime.UnixMilli()
	var created []ScheduledJob
	clearedSpecs := map[string]string{}
	for _, b := range bots {
		spec := strings.TrimSpace(b.Schedule)
		if spec == "" {
			continue
		}
		if s.store.isBotMigrated(b.ID) {
			clearedSpecs[b.ID] = spec
			continue
		}
		nextMs, _, err := computeNextRunMs(spec, "", nowTime)
		if err != nil {
			logf("迁移旧 Bot 定时任务失败 (%s): %v", b.ID, err)
			_ = s.store.markBotMigrated(b.ID)
			clearedSpecs[b.ID] = spec
			continue
		}
		job := ScheduledJob{
			ID:                     "job-" + newID(),
			TargetType:             scheduleTargetBot,
			BotID:                  b.ID,
			Name:                   fmt.Sprintf("%s 定时任务", b.Name),
			Enabled:                b.Enabled,
			Schedule:               spec,
			Prompt:                 strings.TrimSpace(b.Prompt),
			SessionPolicy:          scheduleSessionNew,
			MisfirePolicy:          scheduleMisfireSkip,
			NotifyPolicy:           scheduleNotifyAlways,
			TimeoutSec:             defaultScheduleTimeoutSec,
			MaxConsecutiveFailures: defaultScheduleMaxFailures,
			CreatedAt:              nowMs,
			UpdatedAt:              nowMs,
		}
		if job.Enabled {
			job.NextRunAt = nextMs
		}
		if err := s.store.put(job); err != nil {
			logf("保存迁移定时任务失败 (%s): %v", b.ID, err)
			continue
		}
		_ = s.store.markBotMigrated(b.ID)
		created = append(created, job)
		clearedSpecs[b.ID] = spec
	}
	// Clear migrated legacy Bot.Schedule fields from settings.json so a missing or
	// recreated schedules.json cannot resurrect previously disabled/deleted tasks.
	if len(clearedSpecs) > 0 && s.h.opts.DataDir != "" {
		s.h.settingsMu.Lock()
		changed := false
		nextBots := append([]Bot(nil), s.h.settings.Bots...)
		for i := range nextBots {
			if orig, ok := clearedSpecs[nextBots[i].ID]; ok && strings.TrimSpace(nextBots[i].Schedule) == orig {
				nextBots[i].Schedule = ""
				changed = true
			}
		}
		var snapshot Settings
		if changed {
			s.h.settings.Bots = nextBots
			snapshot = s.h.settings
		}
		s.h.settingsMu.Unlock()
		if changed {
			if err := saveSettings(s.h.opts.DataDir, snapshot); err != nil {
				logf("清理已迁移的旧 Bot.Schedule 失败: %v", err)
			}
		}
	}
	return created
}

func (s *botScheduler) reloadFromDisk() error {
	if s == nil || s.store == nil {
		return nil
	}
	updated, removed, err := s.store.reloadFromDisk()
	if err != nil {
		return err
	}
	byID := make(map[string]ScheduledJob, len(updated))
	for _, j := range updated {
		byID[j.ID] = j
	}
	for _, j := range s.migrateLegacyBotSchedules() {
		byID[j.ID] = j
	}
	nowTime := s.clock()
	for _, j := range s.store.list("") {
		if !j.Enabled || j.NextRunAt > 0 {
			continue
		}
		nextMs, _, cerr := computeNextRunMs(j.Schedule, j.Timezone, nowTime)
		if cerr != nil || nextMs <= 0 {
			continue
		}
		if upd, ok, uerr := s.store.update(j.ID, func(cur *ScheduledJob) {
			if cur.Enabled && cur.NextRunAt == 0 {
				cur.NextRunAt = nextMs
			}
		}); uerr == nil && ok {
			byID[upd.ID] = upd
		}
	}
	for _, id := range removed {
		s.pushRemoved(id)
	}
	if len(byID) > 0 {
		jobs := make([]ScheduledJob, 0, len(byID))
		for _, j := range byID {
			jobs = append(jobs, j)
		}
		sort.Slice(jobs, func(i, j int) bool {
			if jobs[i].CreatedAt != jobs[j].CreatedAt {
				return jobs[i].CreatedAt < jobs[j].CreatedAt
			}
			return jobs[i].ID < jobs[j].ID
		})
		for _, j := range jobs {
			s.pushJob(j)
		}
	}
	s.wake()
	return nil
}

func (h *Host) reloadSchedulesFromDisk() error {
	if h.scheduler == nil {
		return nil
	}
	return h.scheduler.reloadFromDisk()
}

func (s *botScheduler) reconcileOnStartup() {
	nowTime := s.clock()
	nowMs := nowTime.UnixMilli()
	const interruptedMsg = "宿主重启导致上次定时执行中断"
	for _, j := range s.store.list("") {
		s.store.reconcileRunningRuns(j.ID, nowMs, interruptedMsg)
		changed := false
		_, _, _ = s.store.update(j.ID, func(cur *ScheduledJob) {
			if cur.LastStatus == "running" {
				cur.LastStatus = "error"
				cur.LastError = interruptedMsg
				changed = true
			}
			if cur.Enabled && cur.NextRunAt == 0 {
				if nextMs, _, err := computeNextRunMs(cur.Schedule, cur.Timezone, nowTime); err == nil && nextMs > 0 {
					cur.NextRunAt = nextMs
					changed = true
				}
			}
		})
		if changed {
			if updated, ok := s.store.get(j.ID); ok {
				s.pushJob(updated)
			}
		}
	}
}

func (s *botScheduler) runLoop() {
	defer close(s.stopped)
	// Heartbeat catches wall-clock jumps after OS sleep/wake when Go's monotonic timer pauses.
	heartbeat := time.NewTicker(scheduleHeartbeatInterval)
	defer heartbeat.Stop()

	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()

	for {
		s.tick(s.clock())
		delay := s.nextWakeDelay(s.clock())
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(delay)

		select {
		case <-s.stopCh:
			return
		case <-timer.C:
		case <-heartbeat.C:
		case <-s.wakeCh:
		}
	}
}

func (s *botScheduler) nextWakeDelay(nowTime time.Time) time.Duration {
	const maxWait = 24 * time.Hour
	const minWait = 250 * time.Millisecond
	var earliest int64
	for _, j := range s.store.list("") {
		if !j.Enabled || j.NextRunAt <= 0 {
			continue
		}
		if earliest == 0 || j.NextRunAt < earliest {
			earliest = j.NextRunAt
		}
	}
	if earliest == 0 {
		return maxWait
	}
	d := time.UnixMilli(earliest).Sub(nowTime)
	if d < minWait {
		return minWait
	}
	if d > maxWait {
		return maxWait
	}
	return d
}

// tick scans enabled jobs and triggers or skips any whose NextRunAt has elapsed.
func (s *botScheduler) tick(nowTime time.Time) {
	nowMs := nowTime.UnixMilli()
	jobs := s.store.list("")
	for _, j := range jobs {
		if !j.Enabled || j.NextRunAt <= 0 || nowMs < j.NextRunAt {
			continue
		}

		// Atomically re-check eligibility and advance NextRunAt (or disable on
		// corrupted schedule / expired one-shot) so concurrent toggle/edit/delete
		// cannot race with dispatch and corrupted jobs cannot busy-loop.
		var (
			claimed   bool
			disabled  bool
			isMisfire bool
		)
		updated, ok, _ := s.store.update(j.ID, func(cur *ScheduledJob) {
			if !cur.Enabled || cur.NextRunAt <= 0 || nowMs < cur.NextRunAt {
				return
			}
			missedBy := time.Duration(nowMs-cur.NextRunAt) * time.Millisecond
			isMisfire = missedBy > scheduleMisfireThreshold

			nextMs, kind, err := computeNextRunMs(cur.Schedule, cur.Timezone, nowTime)
			if err != nil {
				logf("定时任务 %s 计算下次执行时间失败，已自动停用: %v", cur.ID, err)
				cur.Enabled = false
				cur.NextRunAt = 0
				cur.LastStatus = "error"
				cur.LastError = err.Error()
				cur.UpdatedAt = nowMs
				disabled = true
				return
			}
			if kind == parsedScheduleOnce || nextMs == 0 {
				cur.Enabled = false
				cur.NextRunAt = 0
			} else {
				cur.NextRunAt = nextMs
			}
			cur.UpdatedAt = nowMs
			claimed = true
		})
		if !ok {
			continue
		}
		if !claimed && !disabled {
			if updated != j {
				s.pushJob(updated)
			}
			continue
		}
		s.pushJob(updated)
		if !claimed {
			continue
		}

		if isMisfire && updated.MisfirePolicy != scheduleMisfireRunOnce {
			continue
		}

		trigger := "schedule"
		if isMisfire {
			trigger = "misfire"
		}
		s.dispatchAsync(updated, trigger)
	}
}

func (s *botScheduler) dispatchAsync(job ScheduledJob, trigger string) (ScheduleRun, bool) {
	runID := "run-" + newID()
	nowMs := s.clock().UnixMilli()

	s.mu.Lock()
	if s.stoppedFlag {
		s.mu.Unlock()
		return ScheduleRun{}, false
	}
	if _, busy := s.activeJobs[job.ID]; busy {
		s.mu.Unlock()
		skipped := ScheduleRun{
			ID:         runID,
			JobID:      job.ID,
			BotID:      job.BotID,
			Trigger:    trigger,
			Status:     "skipped_overlap",
			StartedAt:  nowMs,
			FinishedAt: nowMs,
			Error:      "上一次执行尚未结束，已跳过本次触发",
		}
		_ = s.store.upsertRun(skipped)
		if updated, ok, _ := s.store.update(job.ID, func(cur *ScheduledJob) {
			cur.LastStatus = "skipped_overlap"
			cur.LastError = skipped.Error
			cur.UpdatedAt = nowMs
		}); ok {
			s.pushJob(updated)
		}
		return skipped, false
	}
	s.activeJobs[job.ID] = runID
	s.wg.Add(1)
	s.mu.Unlock()

	run := ScheduleRun{
		ID:        runID,
		JobID:     job.ID,
		BotID:     job.BotID,
		Trigger:   trigger,
		Status:    "running",
		StartedAt: nowMs,
	}
	_ = s.store.upsertRun(run)
	if updated, ok, _ := s.store.update(job.ID, func(cur *ScheduledJob) {
		cur.LastRunAt = nowMs
		cur.LastStatus = "running"
		cur.LastError = ""
		cur.UpdatedAt = nowMs
	}); ok {
		s.pushJob(updated)
	}

	go func(run ScheduleRun) {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.activeJobs, job.ID)
			delete(s.activeCancels, job.ID)
			s.mu.Unlock()
		}()

		// Acquire global concurrency slot.
		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-s.stopCh:
			s.finalizeRun(job, run, "", "", "cancelled", "宿主正在关闭")
			return
		}

		timeout := time.Duration(job.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = defaultScheduleTimeoutSec * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		s.mu.Lock()
		if s.stoppedFlag {
			s.mu.Unlock()
			s.finalizeRun(job, run, "", "", "cancelled", "宿主正在关闭")
			return
		}
		s.activeCancels[job.ID] = cancel
		s.mu.Unlock()

		// Cancel execution if host shuts down.
		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-s.stopCh:
				cancel()
			case <-stopWatch:
			}
		}()
		defer close(stopWatch)

		convID, summary, err := s.executor(ctx, job, &run)
		status := "ok"
		errMsg := ""
		if err != nil {
			switch {
			case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
				status = "timeout"
				errMsg = fmt.Sprintf("执行超时（超过 %d 秒已自动中止）", int(timeout.Seconds()))
			case s.isStopping():
				status = "cancelled"
				errMsg = "宿主正在关闭"
			case errors.Is(err, errScheduleCancelled) || errors.Is(err, context.Canceled):
				status = "cancelled"
				errMsg = err.Error()
			default:
				status = "error"
				errMsg = err.Error()
			}
		}
		s.finalizeRun(job, run, convID, summary, status, errMsg)
	}(run)

	return run, true
}

func (s *botScheduler) finalizeRun(job ScheduledJob, run ScheduleRun, convID, summary, status, errMsg string) {
	finishMs := s.clock().UnixMilli()
	run.Status = status
	run.ConversationID = convID
	run.FinishedAt = finishMs
	if finishMs >= run.StartedAt {
		run.DurationMs = finishMs - run.StartedAt
	}
	run.Error = errMsg
	run.Summary = summary
	_ = s.store.upsertRun(run)

	var updatedJob ScheduledJob
	var hasJob bool
	var autoPausedNow bool
	if cur, ok, _ := s.store.update(job.ID, func(j *ScheduledJob) {
		j.LastStatus = status
		j.LastError = errMsg
		if convID != "" {
			j.LastConversationID = convID
			if j.SessionPolicy == scheduleSessionReuse {
				j.ReuseConversationID = convID
			}
		}
		if status == "ok" {
			j.ConsecutiveFailures = 0
			j.AutoPaused = false
		} else if status == "error" || status == "timeout" {
			j.ConsecutiveFailures++
			if j.MaxConsecutiveFailures > 0 && j.ConsecutiveFailures >= j.MaxConsecutiveFailures && j.Enabled {
				j.Enabled = false
				j.NextRunAt = 0
				j.AutoPaused = true
				autoPausedNow = true
			}
		}
		j.UpdatedAt = finishMs
	}); ok {
		updatedJob = cur
		hasJob = true
		s.pushJob(updatedJob)
	}

	if hasJob && status != "cancelled" {
		s.notifyCompletion(updatedJob, run, autoPausedNow)
	}
}

func (s *botScheduler) notifyCompletion(job ScheduledJob, run ScheduleRun, autoPausedNow bool) {
	if s.h == nil {
		return
	}
	policy := job.NotifyPolicy
	if policy == "" {
		policy = scheduleNotifyAlways
	}
	if policy == scheduleNotifyNever {
		return
	}
	isErr := run.Status == "error" || run.Status == "timeout"
	if policy == scheduleNotifyOnError && !isErr {
		return
	}

	title := fmt.Sprintf("定时任务「%s」", job.Name)
	var subtitle, body string
	if isErr {
		subtitle = "执行失败"
		if run.Status == "timeout" {
			subtitle = "执行超时"
		}
		body = run.Error
		if autoPausedNow {
			body += fmt.Sprintf("（连续失败 %d 次，已自动暂停）", job.ConsecutiveFailures)
		}
	} else {
		subtitle = "执行完成"
		body = run.Summary
		if body == "" {
			body = "任务已完成，可打开会话查看结果。"
		}
	}

	settings := s.h.getSettings()
	if s.h.opts.Notify != nil && settings.NotifyTurnDone {
		_ = s.h.opts.Notify(run.ConversationID, title, subtitle, body, settings.NotifySound)
	}
	if s.h.remote != nil {
		detail := fmt.Sprintf("%s：%s", subtitle, body)
		s.h.remote.notifyRemoteWebhooks("turn_done", run.ConversationID, title, detail)
	}
}

func (s *botScheduler) executeBotJob(ctx context.Context, job ScheduledJob, run *ScheduleRun) (string, string, error) {
	h := s.h
	bot, ok := h.botByID(job.BotID)
	if !ok {
		return "", "", fmt.Errorf("未找到 Bot：%s", job.BotID)
	}
	if _, ok := h.agent(bot.AgentID); !ok {
		return "", "", fmt.Errorf("Bot「%s」绑定的 Agent 不存在：%s", bot.Name, bot.AgentID)
	}
	files, err := h.ensureBotFiles(bot.ID)
	if err != nil {
		return "", "", err
	}

	wakeTime := s.clock()
	if loc, lerr := resolveScheduleLocation(job.Timezone); lerr == nil && loc != nil {
		wakeTime = wakeTime.In(loc)
	}
	var convMeta Meta
	reused := false
	if job.SessionPolicy == scheduleSessionReuse && job.ReuseConversationID != "" {
		if existing, ok := h.store.meta(job.ReuseConversationID); ok && !existing.Archived && existing.BotID == bot.ID && existing.AgentID == bot.AgentID {
			convMeta = existing
			reused = true
		}
	}
	if !reused {
		title := formatBotTaskTitle(job.TitleFormat, bot, job, wakeTime)
		convMeta, err = h.createOpts(bot.AgentID, files.Dir, false, func(m *Meta) {
			m.Title = title
			m.TitleLocked = true
			m.BotID = bot.ID
			m.BotName = bot.Name
			m.ScheduleJobID = job.ID
			m.ScheduleJobName = job.Name
			if bot.ModelValue != "" {
				m.ModelConfigID = bot.ModelConfigID
				m.ModelValue = bot.ModelValue
			}
			if bot.ThoughtValue != "" {
				m.ThoughtConfigID = bot.ThoughtConfigID
				m.ThoughtValue = bot.ThoughtValue
			}
		})
		if err != nil {
			return "", "", err
		}
	}

	run.ConversationID = convMeta.ID
	_ = s.store.upsertRun(*run)

	active := &activeScheduleRun{
		jobID:  job.ID,
		runID:  run.ID,
		convID: convMeta.ID,
		doneCh: make(chan scheduleTurnOutcome, 1),
	}
	s.mu.Lock()
	s.activeConvs[convMeta.ID] = active
	s.mu.Unlock()
	h.syncAutoAllowForConversation(convMeta.ID)
	defer func() {
		s.mu.Lock()
		if s.activeConvs[convMeta.ID] == active {
			delete(s.activeConvs, convMeta.ID)
		}
		s.mu.Unlock()
		h.syncAutoAllowForConversation(convMeta.ID)
	}()

	task := strings.TrimSpace(job.Prompt)
	if task == "" {
		task = strings.TrimSpace(bot.Prompt)
	}
	var text string
	if reused {
		if task == "" {
			task = "请按定时任务要求继续推进工作，并汇报最新进展。"
		}
		text = fmt.Sprintf("[定时触发 %s] %s", wakeTime.Format("2006-01-02 15:04"), task)
	} else {
		text = buildBotWakePrompt(bot, files, task, wakeTime)
	}
	blocks := []Block{{"type": "text", "text": text}}

	if err := h.send(ctx, convMeta.ID, blocks); err != nil {
		return convMeta.ID, "", err
	}

	// If send failed to connect, it emitted turn_end synchronously; wait on doneCh or ctx.
	select {
	case out := <-active.doneCh:
		summary := s.extractLastSummary(convMeta.ID)
		if ctx.Err() != nil {
			return convMeta.ID, summary, ctx.Err()
		}
		switch out.status {
		case "ok":
			return convMeta.ID, summary, nil
		case "cancelled":
			return convMeta.ID, summary, errScheduleCancelled
		default:
			if out.errMsg == "" {
				out.errMsg = "定时执行异常结束"
			}
			return convMeta.ID, summary, errors.New(out.errMsg)
		}
	case <-ctx.Done():
		if h.liveState(convMeta.ID).Status == "running" {
			if sc, scErr := h.sidecar(); scErr == nil && sc != nil && sc.alive() {
				cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = sc.call(cancelCtx, "cancel", map[string]any{"key": convMeta.ID}, nil)
				cancel()
			}
		}
		return convMeta.ID, s.extractLastSummary(convMeta.ID), ctx.Err()
	}
}

func (s *botScheduler) extractLastSummary(convID string) string {
	if s.h == nil || convID == "" {
		return ""
	}
	events := s.h.store.transcript(convID)
	var parts []string
	for i := len(events) - 1; i >= 0; i-- {
		t, _ := events[i]["type"].(string)
		if t == "user_message" {
			break
		}
		if t == "message_delta" {
			if txt, _ := events[i]["text"].(string); strings.TrimSpace(txt) != "" {
				parts = append(parts, txt)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return oneLine(strings.Join(parts, ""), 160)
}

func (s *botScheduler) onTurnFinished(convID string, ev Event) {
	if s == nil || convID == "" {
		return
	}
	s.mu.Lock()
	active := s.activeConvs[convID]
	s.mu.Unlock()
	if active == nil {
		return
	}
	reason, _ := ev["stopReason"].(string)
	errMsg, _ := ev["error"].(string)
	if reason == "cancelled" || reason == "canceled" {
		active.finish(scheduleTurnOutcome{status: "cancelled", errMsg: "任务已中止"})
		return
	}
	if reason == "error" || reason == "refusal" || errMsg != "" {
		if errMsg == "" {
			errMsg = "Agent 返回错误（" + reason + "）"
		}
		active.finish(scheduleTurnOutcome{status: "error", errMsg: errMsg})
		return
	}
	active.finish(scheduleTurnOutcome{status: "ok"})
}

func (s *botScheduler) hasActiveScheduledRun(convID string) bool {
	if s == nil || convID == "" {
		return false
	}
	s.mu.Lock()
	_, ok := s.activeConvs[convID]
	s.mu.Unlock()
	return ok
}

func (s *botScheduler) onSessionClosed(convID, reason string) {
	if s == nil || convID == "" {
		return
	}
	s.mu.Lock()
	active := s.activeConvs[convID]
	s.mu.Unlock()
	if active == nil {
		return
	}
	msg := "Agent 会话提前关闭"
	if strings.TrimSpace(reason) != "" {
		msg += "：" + reason
	}
	active.finish(scheduleTurnOutcome{status: "error", errMsg: msg})
}

func (s *botScheduler) pushJob(job ScheduledJob) {
	if s.h == nil || s.h.opts.Push == nil {
		return
	}
	cp := job
	s.h.opts.Push(Push{Kind: "schedule_update", ScheduleJob: &cp})
}

func (s *botScheduler) pushRemoved(id string) {
	if s.h == nil || s.h.opts.Push == nil {
		return
	}
	s.h.opts.Push(Push{Kind: "schedule_update", ScheduleRemovedID: id})
}

// ------------------------------------------------------------ API methods

func (s *botScheduler) listJobs(botID string) []ScheduledJob {
	if s == nil || s.store == nil {
		return []ScheduledJob{}
	}
	return s.store.list(botID)
}

func (s *botScheduler) saveJob(in ScheduledJobInput) (ScheduledJob, error) {
	botID := strings.TrimSpace(in.BotID)
	if botID == "" {
		return ScheduledJob{}, errors.New("请选择目标 Bot")
	}
	if s.h != nil {
		if _, ok := s.h.botByID(botID); !ok {
			return ScheduledJob{}, fmt.Errorf("未找到 Bot：%s", botID)
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return ScheduledJob{}, errors.New("定时任务名称不能为空")
	}
	spec := strings.TrimSpace(in.Schedule)
	tz := strings.TrimSpace(in.Timezone)
	nowTime := s.clock()
	nextMs, kind, err := computeNextRunMs(spec, tz, nowTime)
	if err != nil {
		return ScheduledJob{}, err
	}
	if kind == parsedScheduleOnce && in.Enabled && nextMs == 0 {
		return ScheduledJob{}, errors.New("一次性定时时间必须晚于当前时间")
	}
	if kind == parsedScheduleCron && nextMs == 0 {
		return ScheduledJob{}, errors.New("Cron 表达式无法匹配任何有效日期")
	}

	sessionPolicy := strings.TrimSpace(in.SessionPolicy)
	if sessionPolicy != scheduleSessionReuse {
		sessionPolicy = scheduleSessionNew
	}
	misfirePolicy := strings.TrimSpace(in.MisfirePolicy)
	if misfirePolicy != scheduleMisfireRunOnce {
		misfirePolicy = scheduleMisfireSkip
	}
	notifyPolicy := strings.TrimSpace(in.NotifyPolicy)
	switch notifyPolicy {
	case scheduleNotifyOnError, scheduleNotifyNever:
	default:
		notifyPolicy = scheduleNotifyAlways
	}
	timeoutSec := in.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultScheduleTimeoutSec
	}
	if timeoutSec < 30 {
		timeoutSec = 30
	}
	if timeoutSec > 7200 {
		timeoutSec = 7200
	}
	maxFailures := defaultScheduleMaxFailures
	if in.MaxConsecutiveFailures != nil {
		maxFailures = *in.MaxConsecutiveFailures
		if maxFailures < 0 {
			maxFailures = 0
		}
	}

	nowMs := nowTime.UnixMilli()
	id := strings.TrimSpace(in.ID)
	apply := func(job *ScheduledJob) {
		job.TargetType = scheduleTargetBot
		job.BotID = botID
		job.Name = name
		job.Enabled = in.Enabled
		job.Schedule = spec
		job.Timezone = tz
		job.Prompt = strings.TrimSpace(in.Prompt)
		job.TitleFormat = strings.TrimSpace(in.TitleFormat)
		job.SessionPolicy = sessionPolicy
		job.MisfirePolicy = misfirePolicy
		job.NotifyPolicy = notifyPolicy
		job.TimeoutSec = timeoutSec
		job.MaxConsecutiveFailures = maxFailures
		job.UpdatedAt = nowMs
		if job.Enabled {
			job.NextRunAt = nextMs
			job.AutoPaused = false
			job.ConsecutiveFailures = 0
		} else {
			job.NextRunAt = 0
		}
	}

	var job ScheduledJob
	if id != "" {
		cleanID, verr := validateScheduleJobID(id)
		if verr != nil {
			return ScheduledJob{}, verr
		}
		updated, ok, err := s.store.update(cleanID, apply)
		if err != nil {
			return ScheduledJob{}, err
		}
		if !ok {
			return ScheduledJob{}, fmt.Errorf("定时任务不存在：%s", cleanID)
		}
		job = updated
	} else {
		job = ScheduledJob{
			ID:        "job-" + newID(),
			CreatedAt: nowMs,
		}
		apply(&job)
		if err := s.store.put(job); err != nil {
			return ScheduledJob{}, err
		}
	}

	s.pushJob(job)
	s.wake()
	return job, nil
}

func (s *botScheduler) cancelActiveJob(id string) {
	s.mu.Lock()
	cancel := s.activeCancels[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *botScheduler) deleteJob(id string) error {
	cleanID, err := validateScheduleJobID(id)
	if err != nil {
		return err
	}
	s.cancelActiveJob(cleanID)
	removed, err := s.store.remove(cleanID)
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("定时任务不存在：%s", cleanID)
	}
	s.pushRemoved(cleanID)
	s.wake()
	return nil
}

func (s *botScheduler) deleteJobsByBot(botID string) {
	if s == nil || s.store == nil {
		return
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	jobs := s.store.list(botID)
	if len(jobs) == 0 {
		return
	}
	for _, j := range jobs {
		s.cancelActiveJob(j.ID)
		if removed, err := s.store.remove(j.ID); err == nil && removed {
			s.pushRemoved(j.ID)
		}
	}
	s.wake()
}

func (s *botScheduler) toggleJob(id string, enabled bool) (ScheduledJob, error) {
	cleanID, err := validateScheduleJobID(id)
	if err != nil {
		return ScheduledJob{}, err
	}
	existing, ok := s.store.get(cleanID)
	if !ok {
		return ScheduledJob{}, fmt.Errorf("定时任务不存在：%s", cleanID)
	}
	nowTime := s.clock()
	var nextMs int64
	if enabled {
		var kind parsedScheduleKind
		nextMs, kind, err = computeNextRunMs(existing.Schedule, existing.Timezone, nowTime)
		if err != nil {
			return ScheduledJob{}, err
		}
		if kind == parsedScheduleOnce && nextMs == 0 {
			return ScheduledJob{}, errors.New("一次性定时时间已过期，请修改时间后再启用")
		}
		if kind == parsedScheduleCron && nextMs == 0 {
			return ScheduledJob{}, errors.New("Cron 表达式无法匹配任何有效日期")
		}
	}
	updated, ok, err := s.store.update(cleanID, func(j *ScheduledJob) {
		j.Enabled = enabled
		j.UpdatedAt = nowTime.UnixMilli()
		if enabled {
			j.NextRunAt = nextMs
			j.AutoPaused = false
			j.ConsecutiveFailures = 0
		} else {
			j.NextRunAt = 0
		}
	})
	if err != nil {
		return ScheduledJob{}, err
	}
	if !ok {
		return ScheduledJob{}, fmt.Errorf("定时任务不存在：%s", cleanID)
	}
	s.pushJob(updated)
	s.wake()
	return updated, nil
}

func (s *botScheduler) runNow(id string) (ScheduleRun, error) {
	cleanID, err := validateScheduleJobID(id)
	if err != nil {
		return ScheduleRun{}, err
	}
	job, ok := s.store.get(cleanID)
	if !ok {
		return ScheduleRun{}, fmt.Errorf("定时任务不存在：%s", cleanID)
	}
	run, started := s.dispatchAsync(job, "manual")
	if !started {
		if s.isStopping() {
			return run, errors.New("定时调度器正在关闭")
		}
		return run, errors.New("该定时任务正在执行中，请稍候")
	}
	return run, nil
}

func (s *botScheduler) listRuns(jobID string, limit int) []ScheduleRun {
	if s == nil || s.store == nil {
		return []ScheduleRun{}
	}
	return s.store.listRuns(jobID, limit)
}
