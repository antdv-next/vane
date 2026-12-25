package host

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	scheduleFileVersion    = 1
	maxScheduleRunsPerJob  = 100
	maxScheduleRunErrorLen = 2000
)

func validateScheduleJobID(jobID string) (string, error) {
	id := strings.TrimSpace(jobID)
	if id == "" || id == "." || id == ".." {
		return "", errors.New("无效的定时任务 ID")
	}
	if strings.ContainsAny(id, "/\\\x00") || filepath.Base(id) != id {
		return "", fmt.Errorf("无效的定时任务 ID：%s", jobID)
	}
	return id, nil
}

type scheduleDiskFile struct {
	Version      int             `json:"version"`
	MigratedBots []string        `json:"migratedBots,omitempty"`
	Jobs         []*ScheduledJob `json:"jobs"`
}

// scheduleStore persists ScheduledJob definitions in <dir>/schedules.json and
// per-job execution logs in <dir>/schedule_runs/<jobId>.jsonl using atomic writes.
type scheduleStore struct {
	dir string

	mu            sync.Mutex
	jobs          map[string]*ScheduledJob
	migratedBots  map[string]bool
	lastDiskBytes []byte
	runsMu        sync.Mutex
}

func openScheduleStore(dir string) (*scheduleStore, error) {
	st := &scheduleStore{
		dir:          dir,
		jobs:         map[string]*ScheduledJob{},
		migratedBots: map[string]bool{},
	}
	if dir == "" {
		return st, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "schedule_runs"), 0o755); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(st.jobsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return nil, err
	}
	var disk scheduleDiskFile
	if err := json.Unmarshal(b, &disk); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%d", st.jobsPath(), time.Now().Unix())
		if werr := writeAtomic(backup, b); werr == nil {
			logf("读取 schedules.json 失败，已备份至 %s 并使用空列表: %v", backup, err)
		} else {
			logf("读取 schedules.json 失败，将使用空列表: %v", err)
		}
		return st, nil
	}
	for _, bid := range disk.MigratedBots {
		if bid = strings.TrimSpace(bid); bid != "" {
			st.migratedBots[bid] = true
		}
	}
	for _, j := range disk.Jobs {
		if j == nil {
			continue
		}
		id, err := validateScheduleJobID(j.ID)
		if err != nil {
			logf("忽略无效定时任务 ID (%q): %v", j.ID, err)
			continue
		}
		cp := *j
		cp.ID = id
		st.jobs[cp.ID] = &cp
	}
	st.lastDiskBytes = append([]byte(nil), b...)
	return st, nil
}

func (s *scheduleStore) jobsPath() string {
	return filepath.Join(s.dir, "schedules.json")
}

func (s *scheduleStore) runsPath(jobID string) string {
	return filepath.Join(s.dir, "schedule_runs", jobID+".jsonl")
}

func (s *scheduleStore) saveLocked() error {
	if s.dir == "" {
		return nil
	}
	jobs := make([]*ScheduledJob, 0, len(s.jobs))
	for _, j := range s.jobs {
		cp := *j
		jobs = append(jobs, &cp)
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].CreatedAt != jobs[j].CreatedAt {
			return jobs[i].CreatedAt < jobs[j].CreatedAt
		}
		return jobs[i].ID < jobs[j].ID
	})
	migrated := make([]string, 0, len(s.migratedBots))
	for bid := range s.migratedBots {
		migrated = append(migrated, bid)
	}
	sort.Strings(migrated)
	disk := scheduleDiskFile{
		Version:      scheduleFileVersion,
		MigratedBots: migrated,
		Jobs:         jobs,
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(s.jobsPath(), data); err != nil {
		return err
	}
	s.lastDiskBytes = append([]byte(nil), data...)
	return nil
}

// syncFromDiskLocked reconciles in-memory jobs and migratedBots against
// schedules.json when the file on disk has changed since our last read/write.
// In strict mode (used by explicit Refresh), malformed JSON returns an error
// without touching in-memory state. In non-strict mode (used before local
// writes), read/parse errors are logged and the current in-memory state is kept.
func (s *scheduleStore) syncFromDiskLocked(strict bool) (updated []ScheduledJob, removed []string, err error) {
	if s.dir == "" {
		return nil, nil, nil
	}
	b, readErr := os.ReadFile(s.jobsPath())
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			if len(s.lastDiskBytes) == 0 {
				return nil, nil, nil
			}
			for id := range s.jobs {
				removed = append(removed, id)
			}
			sort.Strings(removed)
			s.jobs = map[string]*ScheduledJob{}
			if strict {
				s.migratedBots = map[string]bool{}
			}
			s.lastDiskBytes = nil
			return nil, removed, nil
		}
		if strict {
			return nil, nil, fmt.Errorf("读取 schedules.json 失败：%w", readErr)
		}
		logf("同步读取 schedules.json 失败（保留内存态）: %v", readErr)
		return nil, nil, nil
	}
	if bytes.Equal(b, s.lastDiskBytes) {
		return nil, nil, nil
	}
	var disk scheduleDiskFile
	if uerr := json.Unmarshal(b, &disk); uerr != nil {
		if strict {
			return nil, nil, fmt.Errorf("解析 schedules.json 失败：%w", uerr)
		}
		logf("同步解析 schedules.json 失败（保留内存态）: %v", uerr)
		return nil, nil, nil
	}
	nextMigrated := map[string]bool{}
	if !strict {
		for bid := range s.migratedBots {
			nextMigrated[bid] = true
		}
	}
	for _, bid := range disk.MigratedBots {
		if bid = strings.TrimSpace(bid); bid != "" {
			nextMigrated[bid] = true
		}
	}
	nextJobs := map[string]*ScheduledJob{}
	for _, j := range disk.Jobs {
		if j == nil {
			continue
		}
		id, verr := validateScheduleJobID(j.ID)
		if verr != nil {
			logf("忽略无效定时任务 ID (%q): %v", j.ID, verr)
			continue
		}
		cp := *j
		cp.ID = id
		nextJobs[cp.ID] = &cp
	}
	for id := range s.jobs {
		if _, ok := nextJobs[id]; !ok {
			removed = append(removed, id)
		}
	}
	for id, nj := range nextJobs {
		if prev, ok := s.jobs[id]; !ok || *prev != *nj {
			updated = append(updated, *nj)
		}
	}
	sort.Strings(removed)
	sort.Slice(updated, func(i, j int) bool {
		if updated[i].CreatedAt != updated[j].CreatedAt {
			return updated[i].CreatedAt < updated[j].CreatedAt
		}
		return updated[i].ID < updated[j].ID
	})
	s.jobs = nextJobs
	s.migratedBots = nextMigrated
	s.lastDiskBytes = append([]byte(nil), b...)
	return updated, removed, nil
}

// reloadFromDisk strictly reloads schedules.json from disk and returns the
// added/updated jobs and removed job IDs compared to the previous in-memory view.
func (s *scheduleStore) reloadFromDisk() ([]ScheduledJob, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncFromDiskLocked(true)
}

func (s *scheduleStore) list(botID string) []ScheduledJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	filter := strings.TrimSpace(botID)
	out := make([]ScheduledJob, 0, len(s.jobs))
	for _, j := range s.jobs {
		if filter != "" && j.BotID != filter {
			continue
		}
		out = append(out, *j)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *scheduleStore) get(id string) (ScheduledJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return ScheduledJob{}, false
	}
	return *j, true
}

func (s *scheduleStore) put(job ScheduledJob) error {
	id, err := validateScheduleJobID(job.ID)
	if err != nil {
		return err
	}
	job.ID = id
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, _ = s.syncFromDiskLocked(false)
	prev, hadPrev := s.jobs[id]
	cp := job
	s.jobs[id] = &cp
	if err := s.saveLocked(); err != nil {
		if hadPrev {
			s.jobs[id] = prev
		} else {
			delete(s.jobs, id)
		}
		return err
	}
	return nil
}

func (s *scheduleStore) update(id string, fn func(*ScheduledJob)) (ScheduledJob, bool, error) {
	cleanID, err := validateScheduleJobID(id)
	if err != nil {
		return ScheduledJob{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, _ = s.syncFromDiskLocked(false)
	j, ok := s.jobs[cleanID]
	if !ok {
		return ScheduledJob{}, false, nil
	}
	before := *j
	fn(j)
	cp := *j
	if cp == before {
		return before, true, nil
	}
	if err := s.saveLocked(); err != nil {
		*j = before
		return ScheduledJob{}, true, err
	}
	return cp, true, nil
}

func (s *scheduleStore) remove(id string) (bool, error) {
	cleanID, err := validateScheduleJobID(id)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	_, _, _ = s.syncFromDiskLocked(false)
	prev, ok := s.jobs[cleanID]
	if !ok {
		s.mu.Unlock()
		return false, nil
	}
	delete(s.jobs, cleanID)
	if err := s.saveLocked(); err != nil {
		s.jobs[cleanID] = prev
		s.mu.Unlock()
		return false, err
	}
	s.mu.Unlock()
	if s.dir != "" {
		s.runsMu.Lock()
		_ = os.Remove(s.runsPath(cleanID))
		s.runsMu.Unlock()
	}
	return true, nil
}

func (s *scheduleStore) isBotMigrated(botID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.migratedBots[botID]
}

func (s *scheduleStore) markBotMigrated(botID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, _ = s.syncFromDiskLocked(false)
	if s.migratedBots[botID] {
		return nil
	}
	s.migratedBots[botID] = true
	return s.saveLocked()
}

func (s *scheduleStore) readRunsLocked(jobID string) []ScheduleRun {
	if s.dir == "" {
		return []ScheduleRun{}
	}
	f, err := os.Open(s.runsPath(jobID))
	if err != nil {
		return []ScheduleRun{}
	}
	defer f.Close()
	out := []ScheduleRun{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r ScheduleRun
		if json.Unmarshal([]byte(line), &r) == nil && r.ID != "" {
			out = append(out, r)
		}
	}
	return out
}

func (s *scheduleStore) writeRunsLocked(jobID string, runs []ScheduleRun) error {
	if s.dir == "" {
		return nil
	}
	if len(runs) > maxScheduleRunsPerJob {
		runs = runs[len(runs)-maxScheduleRunsPerJob:]
	}
	var b strings.Builder
	for _, r := range runs {
		raw, err := json.Marshal(r)
		if err != nil {
			continue
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return writeAtomic(s.runsPath(jobID), []byte(b.String()))
}

// upsertRun appends a new run or updates an existing run with the same ID,
// keeping the last maxScheduleRunsPerJob entries on disk.
func (s *scheduleStore) upsertRun(run ScheduleRun) error {
	jobID, err := validateScheduleJobID(run.JobID)
	if err != nil || strings.TrimSpace(run.ID) == "" {
		return nil
	}
	run.JobID = jobID
	run.Error = truncateRunes(run.Error, maxScheduleRunErrorLen)
	// Skip writing if the job was already deleted so finishing runs don't recreate orphaned .jsonl files.
	s.mu.Lock()
	_, exists := s.jobs[jobID]
	s.mu.Unlock()
	if !exists {
		return nil
	}
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	runs := s.readRunsLocked(jobID)
	replaced := false
	for i := range runs {
		if runs[i].ID == run.ID {
			runs[i] = run
			replaced = true
			break
		}
	}
	if !replaced {
		runs = append(runs, run)
	}
	return s.writeRunsLocked(jobID, runs)
}

func (s *scheduleStore) reconcileRunningRuns(jobID string, nowMs int64, errMsg string) {
	cleanID, err := validateScheduleJobID(jobID)
	if err != nil || s.dir == "" {
		return
	}
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	runs := s.readRunsLocked(cleanID)
	changed := false
	for i := range runs {
		if runs[i].Status == "running" {
			runs[i].Status = "error"
			runs[i].Error = truncateRunes(errMsg, maxScheduleRunErrorLen)
			runs[i].FinishedAt = nowMs
			if nowMs >= runs[i].StartedAt {
				runs[i].DurationMs = nowMs - runs[i].StartedAt
			}
			changed = true
		}
	}
	if changed {
		_ = s.writeRunsLocked(cleanID, runs)
	}
}

// listRuns returns the most recent runs for jobID in reverse chronological order.
func (s *scheduleStore) listRuns(jobID string, limit int) []ScheduleRun {
	cleanID, err := validateScheduleJobID(jobID)
	if err != nil {
		return []ScheduleRun{}
	}
	if limit <= 0 {
		limit = 50
	} else if limit > maxScheduleRunsPerJob {
		limit = maxScheduleRunsPerJob
	}
	s.runsMu.Lock()
	runs := s.readRunsLocked(cleanID)
	s.runsMu.Unlock()
	if len(runs) == 0 {
		return []ScheduleRun{}
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].StartedAt != runs[j].StartedAt {
			return runs[i].StartedAt > runs[j].StartedAt
		}
		return runs[i].ID > runs[j].ID
	})
	if len(runs) > limit {
		runs = runs[:limit]
	}
	return runs
}
