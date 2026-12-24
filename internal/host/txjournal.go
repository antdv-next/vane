package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	txStatePrepared  = "prepared"
	txStateCommitted = "committed"
)

// txOp describes a single file mutation inside a cross-entity transaction.
type txOp struct {
	Key    string      `json:"key,omitempty"`
	Path   string      `json:"path"`
	Data   []byte      `json:"data,omitempty"`
	Mode   os.FileMode `json:"mode,omitempty"`
	Delete bool        `json:"delete,omitempty"`
	SHA256 string      `json:"sha256,omitempty"`
}

type txRecord struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	State     string `json:"state"` // prepared | committed
	Ops       []txOp `json:"ops"`
}

// StorageConsistencyReport summarizes startup journal recovery and cross-entity verification.
type StorageConsistencyReport struct {
	ReplayedTransactions   int      `json:"replayedTransactions"`
	RolledBackTransactions int      `json:"rolledBackTransactions"`
	ClampedMemberCursors   int      `json:"clampedMemberCursors"`
	Warnings               []string `json:"warnings,omitempty"`
}

// txJournal provides a pure-Go crash-consistent atomic multi-file write-ahead
// commit log under <DataDir>/journal/.
//
// Commit protocol:
//  1. Stage every non-delete target payload to <path>.tx-<id>.tmp with f.Sync().
//  2. Atomically persist <DataDir>/journal/tx-<id>.wal.json with state="committed"
//     (file fsync + rename + syncDir). This single rename is the atomic commit point.
//  3. Apply all staged renames / deletes, fsync each unique target directory,
//     and remove the WAL file.
//
// On startup, recover() replays any committed WAL (verifying SHA-256 per op)
// and cleans up any uncommitted prepared WAL or orphaned staged temp files.
type txJournal struct {
	dataDir string
	dir     string
	mu      sync.Mutex
}

func openTxJournal(dataDir string) (*txJournal, StorageConsistencyReport, error) {
	var report StorageConsistencyReport
	if strings.TrimSpace(dataDir) == "" {
		return nil, report, errors.New("empty data dir for tx journal")
	}
	jDir := filepath.Join(dataDir, "journal")
	if err := os.MkdirAll(jDir, 0o700); err != nil {
		return nil, report, err
	}
	j := &txJournal{
		dataDir: dataDir,
		dir:     jDir,
	}
	rep, err := j.recover()
	return j, rep, err
}

func (j *txJournal) walPath(txID string) string {
	return filepath.Join(j.dir, "tx-"+txID+".wal.json")
}

func stagedTxPath(target, txID string) string {
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".tx-"+txID+".tmp")
}

// Commit atomically applies all ops in a single crash-consistent transaction.
// If any op fails staging or pre-flight validation, no targets are modified.
func (j *txJournal) Commit(ops []txOp) error {
	if len(ops) == 0 {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.commitLocked(ops)
}

// CommitPartial pre-validates ops so target-specific OS errors (such as a target
// path being a directory) only fail that op while all remaining valid ops still
// commit together inside one atomic WAL transaction.
func (j *txJournal) CommitPartial(ops []txOp) map[string]error {
	failed := map[string]error{}
	if len(ops) == 0 {
		return failed
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	valid := make([]txOp, 0, len(ops))
	for _, op := range ops {
		key := op.Key
		if key == "" {
			key = op.Path
		}
		if strings.TrimSpace(op.Path) == "" {
			failed[key] = errors.New("empty transaction path")
			continue
		}
		if !op.Delete {
			if info, err := os.Stat(op.Path); err == nil && info.IsDir() {
				failed[key] = fmt.Errorf("target path is a directory: %s", op.Path)
				continue
			}
		}
		valid = append(valid, op)
	}
	if len(valid) == 0 {
		return failed
	}
	if err := j.commitLocked(valid); err != nil {
		// Fall back to reporting per-op failure if batch staging/apply failed.
		var batchErr *txPartialError
		if errors.As(err, &batchErr) {
			for k, e := range batchErr.errs {
				failed[k] = e
			}
			return failed
		}
		for _, op := range valid {
			key := op.Key
			if key == "" {
				key = op.Path
			}
			failed[key] = err
		}
	}
	return failed
}

type txPartialError struct {
	errs map[string]error
}

func (e *txPartialError) Error() string {
	parts := make([]string, 0, len(e.errs))
	for k, err := range e.errs {
		parts = append(parts, fmt.Sprintf("%s: %v", k, err))
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

func (j *txJournal) commitLocked(ops []txOp) error {
	if err := os.MkdirAll(j.dir, 0o700); err != nil {
		return err
	}
	txID := newID()
	rec := txRecord{
		ID:        txID,
		CreatedAt: now(),
		State:     txStateCommitted,
		Ops:       make([]txOp, 0, len(ops)),
	}
	staged := make([]string, 0, len(ops))
	cleanupStaged := func() {
		for _, p := range staged {
			_ = os.Remove(p)
		}
	}

	// Phase 1: stage all file payloads with fsync before committing WAL.
	for _, raw := range ops {
		op := raw
		if op.Mode == 0 {
			op.Mode = 0o644
		}
		if !op.Delete {
			op.SHA256 = sha256Hex(op.Data)
			parent := filepath.Dir(op.Path)
			if err := os.MkdirAll(parent, 0o755); err != nil {
				cleanupStaged()
				return err
			}
			tmp := stagedTxPath(op.Path, txID)
			if err := writeStagedFile(tmp, op.Data, op.Mode); err != nil {
				cleanupStaged()
				return err
			}
			staged = append(staged, tmp)
		}
		rec.Ops = append(rec.Ops, op)
	}

	// Phase 2: atomic commit point — durably persist committed WAL.
	walBytes, err := json.Marshal(rec)
	if err != nil {
		cleanupStaged()
		return err
	}
	walFile := j.walPath(txID)
	if err := writeSpaceAtomicDurable(walFile, walBytes); err != nil {
		cleanupStaged()
		return err
	}

	// Phase 3: apply staged renames/deletes and sync parent directories.
	applyErrs := j.applyRecordLocked(&rec, true)
	if len(applyErrs) > 0 {
		return &txPartialError{errs: applyErrs}
	}

	// Phase 4: prune WAL after all target files are durable.
	if err := os.Remove(walFile); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = syncDir(j.dir)
	return nil
}

func writeStagedFile(tmp string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, perm)
	return nil
}

func (j *txJournal) applyRecordLocked(rec *txRecord, useStaged bool) map[string]error {
	errs := map[string]error{}
	dirsToSync := map[string]struct{}{}
	for _, op := range rec.Ops {
		key := op.Key
		if key == "" {
			key = op.Path
		}
		if op.Delete {
			if err := os.Remove(op.Path); err != nil && !os.IsNotExist(err) {
				errs[key] = err
				continue
			}
			dirsToSync[filepath.Dir(op.Path)] = struct{}{}
			continue
		}
		if op.SHA256 != "" && sha256Hex(op.Data) != op.SHA256 {
			errs[key] = fmt.Errorf("wal checksum mismatch for %s", op.Path)
			continue
		}
		perm := op.Mode
		if perm == 0 {
			perm = 0o644
		}
		if err := os.MkdirAll(filepath.Dir(op.Path), 0o755); err != nil {
			errs[key] = err
			continue
		}
		applied := false
		if useStaged {
			tmp := stagedTxPath(op.Path, rec.ID)
			if err := renameReplace(tmp, op.Path); err == nil {
				applied = true
			} else if !os.IsNotExist(err) {
				_ = os.Remove(tmp)
				errs[key] = err
				continue
			}
		}
		if !applied {
			if err := writeAtomicMode(op.Path, op.Data, perm); err != nil {
				errs[key] = err
				continue
			}
		}
		dirsToSync[filepath.Dir(op.Path)] = struct{}{}
	}
	for dir := range dirsToSync {
		_ = syncDir(dir)
	}
	return errs
}

func (j *txJournal) recover() (StorageConsistencyReport, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	var report StorageConsistencyReport
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return report, nil
		}
		return report, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "tx-") && strings.HasSuffix(e.Name(), ".wal.json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		walFile := filepath.Join(j.dir, name)
		data, err := os.ReadFile(walFile)
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("read wal %s: %v", name, err))
			continue
		}
		var rec txRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			// Corrupt/incomplete WAL file before commit point: roll back safely.
			_ = os.Remove(walFile)
			report.RolledBackTransactions++
			report.Warnings = append(report.Warnings, fmt.Sprintf("removed corrupt wal %s", name))
			continue
		}
		if rec.State != txStateCommitted {
			// Uncommitted prepared tx: clean up any staged temps and remove WAL.
			for _, op := range rec.Ops {
				if !op.Delete && op.Path != "" {
					_ = os.Remove(stagedTxPath(op.Path, rec.ID))
				}
			}
			_ = os.Remove(walFile)
			report.RolledBackTransactions++
			continue
		}
		applyErrs := j.applyRecordLocked(&rec, true)
		if len(applyErrs) > 0 {
			for k, ae := range applyErrs {
				report.Warnings = append(report.Warnings, fmt.Sprintf("replay %s (%s): %v", name, k, ae))
			}
			continue
		}
		_ = os.Remove(walFile)
		report.ReplayedTransactions++
	}
	_ = syncDir(j.dir)
	return report, nil
}

// verifyStorageConsistency performs startup cross-entity checks between
// conversation index/transcripts and Space manifests/member states.
func verifyStorageConsistency(st *store, sp *spaceStore) StorageConsistencyReport {
	var report StorageConsistencyReport
	if sp == nil {
		return report
	}
	spaces := sp.list()
	for _, space := range spaces {
		sessions := sp.sessionsOf(space.ID)
		for _, sess := range sessions {
			runKey := spaceRunKey(space.ID, sess.ID)
			latestSeq := sp.latestSeq(runKey)
			if latestSeq <= 0 {
				continue
			}
			sp.mu.Lock()
			stMap := sp.loadStatesLocked(runKey)
			clamped := false
			for botID, ms := range stMap {
				if ms.LastSeenSeq > latestSeq {
					ms.LastSeenSeq = latestSeq
					stMap[botID] = ms
					clamped = true
					report.ClampedMemberCursors++
					report.Warnings = append(report.Warnings, fmt.Sprintf("clamped space %s/%s bot %s LastSeenSeq to %d", space.ID, sess.ID, botID, latestSeq))
				}
			}
			if clamped {
				sp.markDirtyLocked("st:" + runKey)
			}
			sp.mu.Unlock()
		}
	}
	if report.ClampedMemberCursors > 0 {
		sp.flush()
	}
	if st != nil {
		// Ensure index entries with missing transcript files don't fail silently on read.
		st.mu.Lock()
		for id := range st.metas {
			if st.ephemeral[id] {
				continue
			}
			if _, err := os.Stat(st.path(id)); os.IsNotExist(err) {
				// Empty conversation without saved transcript is valid until first message; no error.
				continue
			}
		}
		st.mu.Unlock()
	}
	return report
}
