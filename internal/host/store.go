package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// store keeps conversations on disk: index.json lists their metadata and
// conversations/<id>.json holds each transcript. Writes are atomic
// (unique temp file + rename) and transcripts are written at most every 400ms
// while an agent streams.
type store struct {
	dir     string
	journal *txJournal

	flushMu   sync.Mutex
	mu        sync.Mutex
	metas     map[string]*Meta
	events    map[string][]Event // loaded transcripts (bounded by LRU)
	streams   map[string]*streamCompactState
	streaming map[string]bool // conversations between user_message and turn_end
	evOrder   []string        // LRU order for loaded transcripts (oldest first)
	maxEv     int             // max clean transcripts retained in memory
	dirty     map[string]bool
	flushing  map[string]bool
	epoch     string
	revisions map[string]uint64
	/** Conversations deleted here, so a merge with the file doesn't bring them back. */
	gone map[string]bool
	/** Btw threads: present in metas/events while the host runs, but never persisted. */
	ephemeral       map[string]bool
	timer           *time.Timer
	timerGeneration uint64
}

const (
	indexKey                   = "\x00index"
	flushDelay                 = 400 * time.Millisecond
	flushRetryDelay            = 2 * time.Second
	defaultMaxLoadedTranscript = 24
)

func openStore(dir string) (*store, error) {
	j, _, err := openTxJournal(dir)
	if err != nil {
		return nil, err
	}
	return openStoreWithJournal(dir, j)
}

func openStoreWithJournal(dir string, journal *txJournal) (*store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o755); err != nil {
		return nil, err
	}
	s := &store{
		dir:       dir,
		journal:   journal,
		metas:     map[string]*Meta{},
		events:    map[string][]Event{},
		streams:   map[string]*streamCompactState{},
		streaming: map[string]bool{},
		maxEv:     defaultMaxLoadedTranscript,
		dirty:     map[string]bool{},
		flushing:  map[string]bool{},
		epoch:     newID(),
		revisions: map[string]uint64{},
		gone:      map[string]bool{},
		ephemeral: map[string]bool{},
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err == nil {
		var list []*Meta
		if json.Unmarshal(b, &list) == nil {
			healed := false
			for _, m := range list {
				if m != nil && m.ID != "" {
					m.Status = "idle"
					m.Pending = 0
					if m.Cwd != "" && !m.Worktree && m.TaskID == "" && isInternalScratchDir(dir, m.Cwd) {
						m.Cwd = ""
						healed = true
					}
					if !m.TitleLocked && sanitizeSessionTitle(m.Title, m.BotID != "") == "" && m.Title != "" {
						if p := cleanTitle(stripDisplayContext(m.Preview), 120); p != "" {
							m.Title = p
						} else {
							m.Title = "新对话"
						}
						healed = true
					} else if !m.TitleLocked && strings.HasSuffix(m.Title, "…") {
						if full := s.healTruncatedTitle(m); full != "" {
							m.Title = full
							healed = true
						}
					}
					s.metas[m.ID] = m
				}
			}
			if healed {
				s.dirty[indexKey] = true
				s.schedule(flushDelay)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

// healTruncatedTitle restores an auto-generated title that an older build
// truncated with a literal "…", using the first user_message (or preview)
// when it shares the same prefix.
func (s *store) healTruncatedTitle(m *Meta) string {
	prefix := strings.TrimSuffix(m.Title, "…")
	if prefix == "" {
		return ""
	}
	prefixRunes := len([]rune(prefix))
	if full := s.firstUserTitle(m.ID); strings.HasPrefix(full, prefix) && len([]rune(full)) > prefixRunes {
		return full
	}
	if p := cleanTitle(stripDisplayContext(strings.TrimSuffix(m.Preview, "…")), 120); strings.HasPrefix(p, prefix) && len([]rune(p)) > prefixRunes {
		return p
	}
	return ""
}

func (s *store) firstUserTitle(id string) string {
	b, err := os.ReadFile(s.path(id))
	if err != nil {
		return ""
	}
	var evs []Event
	if json.Unmarshal(b, &evs) != nil {
		return ""
	}
	for _, ev := range evs {
		if t, _ := ev["type"].(string); t != "user_message" {
			continue
		}
		blocks, _ := ev["blocks"].([]any)
		var parts []string
		for _, raw := range blocks {
			bm, _ := raw.(map[string]any)
			if bt, _ := bm["type"].(string); bt == "text" {
				if txt, _ := bm["text"].(string); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
		if len(parts) > 0 {
			return cleanTitle(stripDisplayContext(strings.Join(parts, " ")), 120)
		}
		break
	}
	return ""
}

func (s *store) list() []Meta {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Meta, 0, len(s.metas))
	for _, m := range s.metas {
		if s.ephemeral[m.ID] {
			continue
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

func (s *store) meta(id string) (Meta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.metas[id]
	if !ok {
		return Meta{}, false
	}
	return *m, true
}

type conversationReloadResult struct {
	added   []string
	updated []string
	removed []string
}

func persistedMetaSnapshot(m Meta) Meta {
	m.Status = ""
	m.Pending = 0
	return m
}

// reloadFromDisk reconciles the in-memory conversation index with index.json
// and drops clean transcript caches so subsequent reads pick up external edits.
func (s *store) reloadFromDisk() (conversationReloadResult, error) {
	var res conversationReloadResult
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	indexPath := s.path(indexKey)
	b, err := os.ReadFile(indexPath)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	var list []*Meta
	if err := json.Unmarshal(b, &list); err != nil {
		return res, fmt.Errorf("解析 index.json 失败：%w", err)
	}
	diskMetas := make(map[string]*Meta, len(list))
	for _, m := range list {
		if m == nil || m.ID == "" {
			continue
		}
		if _, dup := diskMetas[m.ID]; dup {
			continue
		}
		cp := *m
		cp.Status = "idle"
		cp.Pending = 0
		if cp.Cwd != "" && !cp.Worktree && cp.TaskID == "" && isInternalScratchDir(s.dir, cp.Cwd) {
			cp.Cwd = ""
		}
		diskMetas[cp.ID] = &cp
	}

	s.mu.Lock()
	for id, dm := range diskMetas {
		if s.ephemeral[id] || s.gone[id] {
			continue
		}
		prev, exists := s.metas[id]
		if !exists {
			s.metas[id] = dm
			res.added = append(res.added, id)
			continue
		}
		if persistedMetaSnapshot(*prev) != persistedMetaSnapshot(*dm) {
			dm.Status, dm.Pending = prev.Status, prev.Pending
			s.metas[id] = dm
			res.updated = append(res.updated, id)
		}
	}
	for id := range s.metas {
		if s.ephemeral[id] {
			continue
		}
		if _, ok := diskMetas[id]; ok {
			continue
		}
		if s.dirty[id] || s.streaming[id] || s.flushing[id] {
			continue
		}
		delete(s.metas, id)
		delete(s.events, id)
		delete(s.streams, id)
		delete(s.streaming, id)
		delete(s.revisions, id)
		delete(s.dirty, id)
		s.dropEventOrderLocked(id)
		res.removed = append(res.removed, id)
	}
	for id := range s.events {
		if s.ephemeral[id] || s.dirty[id] || s.streaming[id] || s.flushing[id] {
			continue
		}
		delete(s.events, id)
		delete(s.streams, id)
		s.dropEventOrderLocked(id)
	}
	s.mu.Unlock()
	sort.Strings(res.added)
	sort.Strings(res.updated)
	sort.Strings(res.removed)
	return res, nil
}

// update changes a conversation's metadata under the lock and returns the result.
func (s *store) update(id string, fn func(m *Meta)) (Meta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.metas[id]
	if !ok {
		return Meta{}, false
	}
	fn(m)
	if s.ephemeral[id] {
		return *m, true
	}
	s.dirty[indexKey] = true
	s.schedule(flushDelay)
	return *m, true
}

func (s *store) create(m Meta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := m
	s.metas[m.ID] = &cp
	s.events[m.ID] = []Event{}
	delete(s.streams, m.ID)
	s.touchEventLocked(m.ID)
	s.dirty[indexKey] = true
	s.dirty[m.ID] = true
	s.evictEventsLocked()
	s.schedule(flushDelay)
}

// createWithEvents seeds a conversation with an existing transcript, as a fork
// copies one. The events are copied so the caller's (and the parent's) slices
// are never mutated by later appends; the write still goes through the normal
// atomic flush path.
func (s *store) createWithEvents(m Meta, events []Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := m
	s.metas[m.ID] = &cp
	seed := make([]Event, 0, len(events))
	for _, e := range events {
		seed = append(seed, cloneEvent(e))
	}
	s.events[m.ID] = seed
	delete(s.streams, m.ID)
	s.touchEventLocked(m.ID)
	s.dirty[indexKey] = true
	s.dirty[m.ID] = true
	s.evictEventsLocked()
	s.schedule(flushDelay)
}

// createEphemeral adds a conversation that only exists in memory. It never
// touches index.json or conversations/, is not returned by list(), and is not
// bounded by the transcript LRU (its tab may stay open indefinitely).
func (s *store) createEphemeral(m Meta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := m
	s.metas[m.ID] = &cp
	s.events[m.ID] = []Event{}
	s.ephemeral[m.ID] = true
	delete(s.streams, m.ID)
	s.touchEventLocked(m.ID)
}

func (s *store) remove(id string) {
	s.mu.Lock()
	ephemeral := s.ephemeral[id]
	s.mu.Unlock()
	if ephemeral {
		s.mu.Lock()
		delete(s.metas, id)
		delete(s.events, id)
		delete(s.streams, id)
		delete(s.streaming, id)
		delete(s.revisions, id)
		delete(s.ephemeral, id)
		delete(s.dirty, id)
		s.dropEventOrderLocked(id)
		s.mu.Unlock()
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	delete(s.metas, id)
	delete(s.events, id)
	delete(s.streams, id)
	delete(s.streaming, id)
	delete(s.revisions, id)
	s.dropEventOrderLocked(id)
	delete(s.dirty, id)
	s.gone[id] = true
	s.mergeDiskIndexLocked()
	indexList := make([]*Meta, 0, len(s.metas))
	for _, m := range s.metas {
		if s.ephemeral[m.ID] {
			continue
		}
		cp := *m
		indexList = append(indexList, &cp)
	}
	delete(s.dirty, indexKey)
	s.mu.Unlock()

	sort.Slice(indexList, func(i, j int) bool { return indexList[i].UpdatedAt > indexList[j].UpdatedAt })
	if data, err := json.MarshalIndent(indexList, "", " "); err == nil && s.journal != nil {
		if err := s.journal.Commit([]txOp{
			{Key: indexKey, Path: s.path(indexKey), Data: data, Mode: 0o644},
			{Key: id, Path: s.path(id), Delete: true},
		}); err == nil {
			return
		}
	}
	s.mu.Lock()
	s.dirty[indexKey] = true
	s.schedule(flushDelay)
	s.mu.Unlock()
	_ = os.Remove(s.path(id))
}

func (s *store) touchEventLocked(id string) {
	s.dropEventOrderLocked(id)
	s.evOrder = append(s.evOrder, id)
}

func (s *store) dropEventOrderLocked(id string) {
	for i, cur := range s.evOrder {
		if cur == id {
			s.evOrder = append(s.evOrder[:i], s.evOrder[i+1:]...)
			return
		}
	}
}

func (s *store) evictEventsLocked() {
	limit := s.maxEv
	if limit <= 0 {
		limit = defaultMaxLoadedTranscript
	}
	if len(s.events) <= limit {
		return
	}
	kept := s.evOrder[:0]
	for _, id := range s.evOrder {
		if _, ok := s.events[id]; !ok {
			continue
		}
		if s.ephemeral[id] {
			kept = append(kept, id)
			continue
		}
		if len(s.events) > limit && !s.dirty[id] && !s.streaming[id] && !s.flushing[id] {
			delete(s.events, id)
			delete(s.streams, id)
			continue
		}
		kept = append(kept, id)
	}
	s.evOrder = kept
}

func (s *store) path(id string) string {
	if id == indexKey {
		return filepath.Join(s.dir, "index.json")
	}
	return filepath.Join(s.dir, "conversations", id+".json")
}

func newStreamCompactState() *streamCompactState {
	return &streamCompactState{tailIdx: -1, mutableIdx: -1}
}

func (s *store) streamStateLocked(id string) *streamCompactState {
	st := s.streams[id]
	if st == nil {
		st = newStreamCompactState()
		s.streams[id] = st
	}
	return st
}

func (s *store) materializeLocked(id string) []Event {
	ev := s.loadLocked(id)
	if st := s.streams[id]; st != nil {
		st.materialize(ev)
	}
	return ev
}

// materializeForFlushLocked snapshots a dirty transcript without touching its
// LRU position. Counting the flush pass as an access would reorder evOrder by
// map iteration order and evict an arbitrary conversation.
func (s *store) materializeForFlushLocked(id string) []Event {
	ev := s.loadWithTouchLocked(id, false)
	if st := s.streams[id]; st != nil {
		st.materialize(ev)
	}
	return ev
}

func (s *store) transcript(id string) []Event {
	events, _ := s.transcriptSnapshot(id)
	return events
}

func (s *store) transcriptSnapshot(id string) ([]Event, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.materializeLocked(id)...), s.revisions[id]
}

func (s *store) loadLocked(id string) []Event {
	return s.loadWithTouchLocked(id, true)
}

func (s *store) loadWithTouchLocked(id string, touch bool) []Event {
	if ev, ok := s.events[id]; ok {
		if touch {
			s.touchEventLocked(id)
		}
		return ev
	}
	var ev []Event
	if b, err := os.ReadFile(s.path(id)); err == nil {
		_ = json.Unmarshal(b, &ev)
	}
	if ev == nil {
		ev = []Event{}
	}
	s.events[id] = ev
	s.touchEventLocked(id)
	s.evictEventsLocked()
	return ev
}

// append adds events to a transcript, folding streaming noise into the
// entries it updates in amortized O(1) per delta (see streamCompactState).
func (s *store) append(id string, events ...Event) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.metas[id]; !ok || len(events) == 0 {
		return 0
	}
	ev := s.loadLocked(id)
	st := s.streamStateLocked(id)
	for _, e := range events {
		ev = st.compact(ev, e, false)
		if e["type"] == "turn_end" {
			delete(s.streaming, id)
		} else {
			s.streaming[id] = true
		}
	}
	s.events[id] = ev
	s.revisions[id]++
	if s.ephemeral[id] {
		return s.revisions[id]
	}
	s.dirty[id] = true
	s.schedule(flushDelay)
	return s.revisions[id]
}

func (s *store) schedule(delay time.Duration) {
	if s.timer != nil {
		return
	}
	s.timerGeneration++
	generation := s.timerGeneration
	s.timer = time.AfterFunc(delay, func() { s.flushPending(generation) })
}

func (s *store) flush() {
	s.flushPending(0)
}

func (s *store) flushPending(generation uint64) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	if generation != 0 && (s.timer == nil || generation != s.timerGeneration) {
		s.mu.Unlock()
		return
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	type flushSnapshot struct {
		events []Event
		index  bool
	}
	snaps := make(map[string]flushSnapshot, len(s.dirty))
	var indexList []*Meta
	needIndex := false
	for id := range s.dirty {
		if id == indexKey {
			needIndex = true
			continue
		}
		if s.ephemeral[id] {
			continue
		}
		ev := s.materializeForFlushLocked(id)
		snaps[id] = flushSnapshot{events: append([]Event(nil), ev...)}
		s.flushing[id] = true
	}
	if needIndex {
		// Merge any unseen entries written by another instance under lock,
		// then copy Meta values so JSON encoding can run lock-free.
		s.mergeDiskIndexLocked()
		indexList = make([]*Meta, 0, len(s.metas))
		for _, m := range s.metas {
			if s.ephemeral[m.ID] {
				continue
			}
			cp := *m
			indexList = append(indexList, &cp)
		}
		snaps[indexKey] = flushSnapshot{index: true}
	}
	clear(s.dirty)
	s.mu.Unlock()

	jobs := make(map[string][]byte, len(snaps))
	failed := make(map[string]bool)
	var failures []error
	for id, snap := range snaps {
		var data []byte
		var err error
		if snap.index {
			sort.Slice(indexList, func(i, j int) bool { return indexList[i].UpdatedAt > indexList[j].UpdatedAt })
			data, err = json.MarshalIndent(indexList, "", " ")
		} else {
			data, err = json.Marshal(snap.events)
		}
		if err != nil {
			failed[id] = true
			failures = append(failures, fmt.Errorf("encode %s: %w", s.path(id), err))
			continue
		}
		jobs[id] = data
	}
	if s.journal != nil && len(jobs) > 0 {
		ops := make([]txOp, 0, len(jobs))
		for id, data := range jobs {
			ops = append(ops, txOp{
				Key:  id,
				Path: s.path(id),
				Data: data,
				Mode: 0o644,
			})
		}
		for id, err := range s.journal.CommitPartial(ops) {
			failed[id] = true
			failures = append(failures, fmt.Errorf("write %s: %w", s.path(id), err))
		}
	} else {
		for id, data := range jobs {
			path := s.path(id)
			if err := writeAtomic(path, data); err != nil {
				failed[id] = true
				failures = append(failures, fmt.Errorf("write %s: %w", path, err))
			}
		}
	}
	s.mu.Lock()
	for id := range failed {
		s.dirty[id] = true
	}
	clear(s.flushing)
	s.evictEventsLocked()
	if len(failed) > 0 {
		s.schedule(flushRetryDelay)
	}
	s.mu.Unlock()
	if len(failed) > 0 {
		logf("保存会话失败，将重试: %v", errors.Join(failures...))
	}
}

func (s *store) mergeDiskIndexLocked() {
	// Another instance (or an older one still shutting down) may have
	// written conversations this process never saw: keep them.
	if data, err := os.ReadFile(s.path(indexKey)); err == nil {
		var disk []*Meta
		if json.Unmarshal(data, &disk) == nil {
			for _, meta := range disk {
				if meta == nil || meta.ID == "" || s.gone[meta.ID] {
					continue
				}
				if _, known := s.metas[meta.ID]; !known {
					meta.Status, meta.Pending = "idle", 0
					s.metas[meta.ID] = meta
				}
			}
		}
	}
}

// writeAtomic writes b to a unique sibling temp file and atomically renames it
// over path, preventing concurrent writers or multiple instances from racing on
// a shared ".tmp" filename.
func writeAtomic(path string, b []byte) error {
	return writeAtomicMode(path, b, 0o644)
}

func writeAtomicMode(path string, b []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := renameReplace(tmp, path); err != nil {
		return err
	}
	cleanup = false
	_ = syncDir(dir)
	return nil
}

// streamCompactState accelerates transcript compaction from O(N^2) to amortized
// O(1) per streaming delta and tool update while preserving exact compacted
// output and immutable Event snapshots for concurrent readers/flushers.
type streamCompactState struct {
	tailType   string
	tailRunID  string
	tailIdx    int
	tailBuf    strings.Builder
	tailSeq    any
	tailDirty  bool
	mutableIdx int // only ev[mutableIdx] may be mutated in-place; -1 after any snapshot
	toolIdx    map[string]int
}

func (st *streamCompactState) materialize(ev []Event) {
	if st.tailDirty {
		if st.tailIdx >= 0 && st.tailIdx < len(ev) && ev[st.tailIdx]["type"] == st.tailType {
			merged := cloneEvent(ev[st.tailIdx])
			merged["text"] = st.tailBuf.String()
			if st.tailSeq != nil {
				merged["seq"] = st.tailSeq
			}
			ev[st.tailIdx] = merged
		}
		st.tailDirty = false
	}
	st.mutableIdx = -1
}

func (st *streamCompactState) resetTail() {
	st.tailType = ""
	st.tailRunID = ""
	st.tailIdx = -1
	st.tailSeq = nil
	st.tailDirty = false
	st.tailBuf.Reset()
}

func (st *streamCompactState) compact(ev []Event, e Event, scopedByRun bool) []Event {
	t, _ := e["type"].(string)
	runID := ""
	if scopedByRun {
		runID, _ = e["runId"].(string)
	}
	switch t {
	case "mode_update", "commands_update", "config_update", "raw", "usage":
		return ev

	case "message_delta", "thought_delta":
		txt, _ := e["text"].(string)
		if n := len(ev); n > 0 {
			last := ev[n-1]
			lastRun := ""
			if scopedByRun {
				lastRun, _ = last["runId"].(string)
			}
			if last["type"] == t && lastRun == runID {
				if st.tailType == t && st.tailRunID == runID && st.tailIdx == n-1 {
					st.tailBuf.WriteString(txt)
					if scopedByRun {
						st.tailSeq = e["seq"]
					}
					st.tailDirty = true
					return ev
				}
				a, _ := last["text"].(string)
				st.tailBuf.Reset()
				st.tailBuf.Grow(len(a) + len(txt))
				st.tailBuf.WriteString(a)
				st.tailBuf.WriteString(txt)
				st.tailType = t
				st.tailRunID = runID
				st.tailIdx = n - 1
				if scopedByRun {
					st.tailSeq = e["seq"]
				} else {
					st.tailSeq = nil
				}
				st.tailDirty = true
				return ev
			}
		}
		st.materialize(ev)
		ev = append(ev, e)
		st.tailBuf.Reset()
		st.tailBuf.WriteString(txt)
		st.tailType = t
		st.tailRunID = runID
		st.tailIdx = len(ev) - 1
		if scopedByRun {
			st.tailSeq = e["seq"]
		} else {
			st.tailSeq = nil
		}
		st.tailDirty = false
		return ev

	case "tool_call_update", "tool_call":
		call, _ := e["toolCall"].(map[string]any)
		id, _ := call["toolCallId"].(string)
		et := eventInt(e["t"])
		if id != "" {
			key := id
			if scopedByRun {
				key = runID + "\x00" + id
			}
			idx := -1
			if st.toolIdx != nil {
				if cand, ok := st.toolIdx[key]; ok && cand >= 0 && cand < len(ev) && ev[cand]["type"] == "tool_call" {
					prev, _ := ev[cand]["toolCall"].(map[string]any)
					prevRun := ""
					if scopedByRun {
						prevRun, _ = ev[cand]["runId"].(string)
					}
					if prevRun == runID && prev["toolCallId"] == id {
						idx = cand
					}
				}
			}
			if idx < 0 {
				idx = findToolCallBackward(ev, id, runID, scopedByRun)
			}
			if idx >= 0 {
				prev, _ := ev[idx]["toolCall"].(map[string]any)
				call = withToolCallTiming(call, prev, ev[idx], et)
				if st.mutableIdx == idx && prev != nil {
					for k, v := range call {
						prev[k] = v
					}
				} else {
					merged := make(map[string]any, len(prev)+len(call))
					for k, v := range prev {
						merged[k] = v
					}
					for k, v := range call {
						merged[k] = v
					}
					next := cloneEvent(ev[idx])
					next["toolCall"] = merged
					ev[idx] = next
					st.mutableIdx = idx
				}
				if st.toolIdx == nil {
					st.toolIdx = map[string]int{}
				}
				st.toolIdx[key] = idx
				return ev
			}
		}
		st.materialize(ev)
		st.resetTail()
		added := cloneEvent(e)
		if t == "tool_call_update" {
			added["type"] = "tool_call"
		}
		if call != nil {
			cpCall := make(map[string]any, len(call)+3)
			for k, v := range call {
				cpCall[k] = v
			}
			added["toolCall"] = withToolCallTiming(cpCall, nil, e, et)
		}
		ev = append(ev, added)
		st.mutableIdx = len(ev) - 1
		if id != "" {
			if st.toolIdx == nil {
				st.toolIdx = map[string]int{}
			}
			key := id
			if scopedByRun {
				key = runID + "\x00" + id
			}
			st.toolIdx[key] = len(ev) - 1
		}
		return ev

	case "plan":
		for i := len(ev) - 1; i >= 0; i-- {
			if scopedByRun {
				if ev[i]["type"] == "bot_run_start" && ev[i]["runId"] == runID {
					break
				}
				if ev[i]["type"] == "plan" && ev[i]["runId"] == runID {
					next := cloneEvent(e)
					if prevSeq, ok := ev[i]["seq"]; ok {
						next["seq"] = prevSeq
					}
					ev[i] = next
					return ev
				}
			} else {
				if ev[i]["type"] == "user_message" || ev[i]["type"] == "turn_end" {
					break
				}
				if ev[i]["type"] == "plan" {
					ev[i] = e
					return ev
				}
			}
		}
		st.materialize(ev)
		st.resetTail()
		return append(ev, e)

	case "permission_resolved":
		for i := len(ev) - 1; i >= 0; i-- {
			if ev[i]["type"] == "permission_request" && ev[i]["requestId"] == e["requestId"] {
				next := cloneEvent(ev[i])
				next["resolved"] = map[string]any{"optionId": e["optionId"], "auto": e["auto"]}
				ev[i] = next
				return ev
			}
		}
		return ev

	case "user_message", "turn_end":
		st.materialize(ev)
		st.resetTail()
		if !scopedByRun && st.toolIdx != nil {
			clear(st.toolIdx)
		}
		return append(ev, e)

	default:
		st.materialize(ev)
		st.resetTail()
		return append(ev, e)
	}
}

func findToolCallBackward(ev []Event, id, runID string, scopedByRun bool) int {
	for i := len(ev) - 1; i >= 0; i-- {
		et := ev[i]["type"]
		if scopedByRun {
			if et == "bot_run_start" && ev[i]["runId"] == runID {
				break
			}
			if et != "tool_call" {
				continue
			}
			if r, _ := ev[i]["runId"].(string); r != runID {
				continue
			}
		} else {
			if et == "user_message" || et == "turn_end" {
				break
			}
			if et != "tool_call" {
				continue
			}
		}
		prev, _ := ev[i]["toolCall"].(map[string]any)
		if prev["toolCallId"] == id {
			return i
		}
	}
	return -1
}

// eventInt reads a numeric event field regardless of whether it came from a
// live Go map or a JSON-decoded archive (which yields float64).
func eventInt(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return int64(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	}
	return 0
}

// withToolCallTiming stamps start/end timestamps on a tool-call snapshot so
// folded archive transcripts retain the same timing as the live event stream.
func withToolCallTiming(call, prev map[string]any, event Event, et int64) map[string]any {
	if call == nil || et <= 0 {
		return call
	}
	out := make(map[string]any, len(call)+3)
	for k, v := range call {
		out[k] = v
	}
	startedAt := eventInt(out["startedAt"])
	if startedAt <= 0 && prev != nil {
		startedAt = eventInt(prev["startedAt"])
	}
	if startedAt <= 0 {
		startedAt = eventInt(event["t"])
	}
	if startedAt <= 0 {
		startedAt = et
	}
	out["startedAt"] = startedAt
	if status, _ := out["status"].(string); status == "completed" || status == "failed" || status == "cancelled" {
		out["endedAt"] = et
		if et >= startedAt {
			out["durationMs"] = et - startedAt
		}
	}
	return out
}

// compact appends e to a transcript, merging it into what it updates within
// the current turn: adjacent text deltas join, tool call updates fold into
// their call, a plan replaces the previous plan, a resolved permission marks
// its request. Session-level state (modes, commands, config) isn't kept.
func compact(ev []Event, e Event) []Event {
	st := streamCompactState{tailIdx: -1, mutableIdx: -1}
	ev = st.compact(ev, e, false)
	st.materialize(ev)
	return ev
}

func cloneEvent(e Event) Event {
	out := make(Event, len(e))
	for k, v := range e {
		out[k] = v
	}
	return out
}

// settings.json

func normalizeSendKey(raw string) string {
	switch raw {
	case "enter", "modEnter", "cmdEnter":
		return raw
	default:
		return "modEnter"
	}
}

func defaultSettings() Settings {
	return Settings{
		Theme:           "system",
		ThemeBackground: "acrylic",
		FileViewerMode:  "docked",
		ProjectSort:     "recent",
		SendKey:         "modEnter",
		NotifyNeedYou:   true,
		NotifyTurnDone:  true,
		NotifySound:     true,
		NotifyInApp:     true,
		Agents:          map[string]AgentOverride{},
		ChatModels:      map[string]ChatModelPref{},
		Bots:            []Bot{},
	}
}

func normalizeLoadedSettings(dir string, s Settings) Settings {
	if s.Agents == nil {
		s.Agents = map[string]AgentOverride{}
	}
	if s.Bots == nil {
		s.Bots = []Bot{}
	}
	if s.ChatModels == nil {
		s.ChatModels = map[string]ChatModelPref{}
	}
	if s.Theme == "" {
		s.Theme = "system"
	}
	if s.ThemeBackground == "" {
		s.ThemeBackground = "acrylic"
	}
	s.LogoColor = normalizeLogoColor(s.LogoColor)
	if s.FileViewerMode != "floating" {
		s.FileViewerMode = "docked"
	}
	if s.ProjectSort != "manual" {
		s.ProjectSort = "recent"
	}
	s.RecentDirs = filterOutScratchDirs(dir, normalizeRecentDirs(s.RecentDirs))
	s.PinnedProjects = filterOutScratchDirs(dir, normalizeRecentDirs(s.PinnedProjects))
	s.HiddenProjects = filterOutScratchDirs(dir, normalizeRecentDirs(s.HiddenProjects))
	s.ProjectOrder = filterOutScratchDirs(dir, normalizeProjectOrder(s.ProjectOrder))
	s.SendKey = normalizeSendKey(s.SendKey)
	s.Terminal = normalizeTerminalSettings(s.Terminal)
	return s
}

func loadSettingsWithHealed(dir string) (Settings, bool) {
	s := defaultSettings()
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return normalizeLoadedSettings(dir, s), false
	}
	_ = json.Unmarshal(b, &s)
	hadScratch := containsScratchDir(dir, s.RecentDirs) ||
		containsScratchDir(dir, s.PinnedProjects) ||
		containsScratchDir(dir, s.HiddenProjects) ||
		containsScratchDir(dir, s.ProjectOrder)
	return normalizeLoadedSettings(dir, s), hadScratch
}

func loadSettings(dir string) Settings {
	s, _ := loadSettingsWithHealed(dir)
	return s
}

// readSettingsFile strictly parses settings.json for an explicit refresh. A
// missing file is reported as absent instead of resetting settings to defaults.
func readSettingsFile(dir string) (Settings, bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, false, nil
	}
	if err != nil {
		return Settings{}, false, err
	}
	s := defaultSettings()
	if err := json.Unmarshal(b, &s); err != nil {
		return Settings{}, false, fmt.Errorf("解析 settings.json 失败：%w", err)
	}
	return normalizeLoadedSettings(dir, s), true, nil
}

func normalizeLogoColor(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "#ffffff":
		return ""
	case "#60a5fa":
		return "#60a5fa"
	case "#34d399":
		return "#34d399"
	case "#fb7185":
		return "#fb7185"
	default:
		return ""
	}
}

func stripOuterQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func normalizeTerminalSettings(t TerminalSettings) TerminalSettings {
	t.FontFamily = strings.TrimSpace(t.FontFamily)
	t.Shell = stripOuterQuotes(t.Shell)
	if math.IsNaN(t.FontSize) || math.IsInf(t.FontSize, 0) || t.FontSize <= 0 {
		t.FontSize = 0
	} else {
		if t.FontSize < 10 {
			t.FontSize = 10
		} else if t.FontSize > 28 {
			t.FontSize = 28
		}
		t.FontSize = math.Round(t.FontSize*10) / 10
	}
	if math.IsNaN(t.LineHeight) || math.IsInf(t.LineHeight, 0) || t.LineHeight <= 0 {
		t.LineHeight = 0
	} else {
		if t.LineHeight < 1.0 {
			t.LineHeight = 1.0
		} else if t.LineHeight > 2.0 {
			t.LineHeight = 2.0
		}
		t.LineHeight = math.Round(t.LineHeight*100) / 100
	}
	switch t.CursorStyle {
	case "", "bar", "block", "underline":
	default:
		t.CursorStyle = ""
	}
	if t.Scrollback <= 0 {
		t.Scrollback = 0
	} else if t.Scrollback < 100 {
		t.Scrollback = 100
	} else if t.Scrollback > 100000 {
		t.Scrollback = 100000
	}
	return t
}

func saveSettings(dir string, s Settings) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// settings.json may contain relay tokens, webhook secrets, and custom agent env secrets.
	return writeAtomicMode(filepath.Join(dir, "settings.json"), b, 0o600)
}
