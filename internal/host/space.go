package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	spaceKeyPrefix           = "space:"
	spaceLeaderBotID         = "__leader__"
	maxSpaceHops             = 6
	maxSpaceQueue            = 8  // per-bot pending invokes before new ones are dropped
	maxSpaceChainWakes       = 12 // space_wake handoffs per user turn before the chain is stopped
	currentSpaceCancelGen    = -1 // user-initiated invokes adopt the generation at claim time
	spaceFlushRetry          = time.Second
	defaultMaxSpaceEvents    = 16
	defaultMaxSpaceRepos     = 16
	spaceMigrationRetryDelay = 30 * time.Second
)

func effectiveLeaderMode(sp Space) string {
	if sp.LeaderMode == "agent" {
		return "agent"
	}
	if sp.LeaderMode == "bot" {
		return "bot"
	}
	if strings.TrimSpace(sp.LeaderAgentID) != "" {
		return "agent"
	}
	return "bot"
}

func spaceLeaderTargetID(sp Space) string {
	if effectiveLeaderMode(sp) == "agent" {
		return spaceLeaderBotID
	}
	if sp.LeadBotID != "" {
		return sp.LeadBotID
	}
	if len(sp.MemberBotIDs) > 0 {
		return sp.MemberBotIDs[0]
	}
	return ""
}

func (h *Host) spaceLeaderDisplayName(sp Space) string {
	if effectiveLeaderMode(sp) == "agent" {
		if n := strings.TrimSpace(sp.LeaderName); n != "" {
			return n
		}
		return "Leader"
	}
	return h.botDisplayName(sp.LeadBotID)
}

// effectiveSpaceMemberAgentID resolves the Agent a member bot runs under inside
// a space. A non-empty space override wins over the Bot's global binding.
func effectiveSpaceMemberAgentID(sp Space, bot Bot) string {
	if ov, ok := sp.MemberOverrides[spaceRoleID(bot.ID)]; ok {
		if agentID := strings.TrimSpace(ov.AgentID); agentID != "" {
			return agentID
		}
	}
	return bot.AgentID
}

func effectiveSpaceMemberConfig(sp Space, bot Bot) (modelCfgID, modelVal, thoughtCfgID, thoughtVal string) {
	modelCfgID, modelVal = bot.ModelConfigID, bot.ModelValue
	thoughtCfgID, thoughtVal = bot.ThoughtConfigID, bot.ThoughtValue
	// When the space overrides the member's Agent, the Bot's model/thought
	// settings belong to the old Agent. Follow the new Agent's defaults unless
	// the space explicitly overrides model/thought as well.
	if effectiveSpaceMemberAgentID(sp, bot) != bot.AgentID {
		modelCfgID, modelVal = "", ""
		thoughtCfgID, thoughtVal = "", ""
	}
	if ov, ok := sp.MemberOverrides[spaceRoleID(bot.ID)]; ok {
		if ov.ModelValue != "" {
			modelCfgID = ov.ModelConfigID
			modelVal = ov.ModelValue
		}
		if ov.ThoughtValue != "" {
			thoughtCfgID = ov.ThoughtConfigID
			thoughtVal = ov.ThoughtValue
		}
	}
	return modelCfgID, modelVal, thoughtCfgID, thoughtVal
}

// resolveSpaceActor resolves an actor id: the Leader, a member bot, or one of a
// member's parallel instances. For an instance the returned Bot carries the
// instance id and name on top of its member's settings.
func (h *Host) resolveSpaceActor(sp Space, actorID string) (bot Bot, isLead bool, isDedicatedLeader bool, ok bool) {
	if actorID == spaceLeaderBotID && effectiveLeaderMode(sp) == "agent" {
		name := strings.TrimSpace(sp.LeaderName)
		if name == "" {
			name = "Leader"
		}
		return Bot{
			ID:              spaceLeaderBotID,
			Name:            name,
			Description:     "协作空间超级管理员 Bot（Leader），负责任务拆解、调度成员与维护空间记忆",
			Avatar:          sp.LeaderAvatar,
			AgentID:         sp.LeaderAgentID,
			ModelConfigID:   sp.LeaderModelConfigID,
			ModelValue:      sp.LeaderModelValue,
			ThoughtConfigID: sp.LeaderThoughtConfigID,
			ThoughtValue:    sp.LeaderThoughtValue,
			Enabled:         true,
		}, true, true, true
	}
	roleID, slot := splitSpaceWorkerID(actorID)
	b, found := h.botByID(roleID)
	if !found {
		return Bot{}, false, false, false
	}
	b.ModelConfigID, b.ModelValue, b.ThoughtConfigID, b.ThoughtValue = effectiveSpaceMemberConfig(sp, b)
	b.AgentID = effectiveSpaceMemberAgentID(sp, b)
	b.ID = actorID
	b.Name = spaceInstanceName(b.Name, slot)
	return b, effectiveLeaderMode(sp) == "bot" && actorID == sp.LeadBotID, false, true
}

// spaceRunKey identifies one session's transcript/state within a space.
func spaceRunKey(spaceID, sessionID string) string {
	return spaceID + "/" + sessionID
}

func splitSpaceRunKey(runKey string) (spaceID, sessionID string) {
	if i := strings.IndexByte(runKey, '/'); i > 0 {
		return runKey[:i], runKey[i+1:]
	}
	return runKey, ""
}

// spaceStore manages spaces_index.json, per-space sessions.json and
// per-session transcript.json / state.json with atomic writes and 400ms
// coalescing.
type spaceStore struct {
	dir     string
	journal *txJournal

	flushMu        sync.Mutex
	mu             sync.Mutex
	legacyGate     sync.RWMutex
	spaces         map[string]*Space
	sessions       map[string][]*SpaceSession             // spaceID -> sessions (creation order)
	events         map[string][]Event                     // runKey -> legacy events (bounded by LRU)
	streams        map[string]*streamCompactState         // runKey -> O(1) streaming compactor
	evOrder        []string                               // LRU order for legacy events
	maxEv          int                                    // max clean legacy transcripts in memory
	seqs           map[string]int64                       // runKey -> legacy last seq
	repos          map[string]*spaceSessionRepository     // runKey -> v2 sharded repository (bounded by LRU)
	repoOrder      []string                               // LRU order for open v2 repositories
	maxRepos       int                                    // max idle v2 repositories in memory
	migrating      map[string]bool                        // runKeys with in-flight background migration
	migrationRetry map[string]time.Time                   // runKey -> earliest retry after a failed migration
	states         map[string]map[string]SpaceMemberState // runKey -> botID -> member state
	dirty          map[string]bool                        // "\x00index", "ev:<runKey>", "st:<runKey>", "ss:<spaceID>"
	dirtyRev       map[string]uint64
	revision       uint64
	gone           map[string]bool
	timer          *time.Timer
	timerGen       uint64
	write          func(string, []byte) error
}

func openSpaceStore(dir string) (*spaceStore, error) {
	j, _, err := openTxJournal(dir)
	if err != nil {
		return nil, err
	}
	return openSpaceStoreWithJournal(dir, j)
}

func openSpaceStoreWithJournal(dir string, journal *txJournal) (*spaceStore, error) {
	if err := os.MkdirAll(filepath.Join(dir, "spaces"), 0o755); err != nil {
		return nil, err
	}
	s := &spaceStore{
		dir:            dir,
		journal:        journal,
		spaces:         map[string]*Space{},
		sessions:       map[string][]*SpaceSession{},
		events:         map[string][]Event{},
		streams:        map[string]*streamCompactState{},
		maxEv:          defaultMaxSpaceEvents,
		seqs:           map[string]int64{},
		repos:          map[string]*spaceSessionRepository{},
		maxRepos:       defaultMaxSpaceRepos,
		migrating:      map[string]bool{},
		migrationRetry: map[string]time.Time{},
		states:         map[string]map[string]SpaceMemberState{},
		dirty:          map[string]bool{},
		dirtyRev:       map[string]uint64{},
		gone:           map[string]bool{},
		write:          nil,
	}
	b, err := os.ReadFile(filepath.Join(dir, "spaces_index.json"))
	if err == nil {
		var list []*Space
		if json.Unmarshal(b, &list) == nil {
			for _, sp := range list {
				if sp != nil && sp.ID != "" {
					sp.Dir = filepath.Join(dir, "spaces", sp.ID)
					sp.WorkspaceDir = ""
					sp.Status = "idle"
					sp.RunningBotIDs = nil
					sp.Pending = 0
					sp.Sessions = nil
					if sp.MemberBotIDs == nil {
						sp.MemberBotIDs = []string{}
					}
					s.spaces[sp.ID] = sp
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *spaceStore) spaceDir(id string) string {
	return filepath.Join(s.dir, "spaces", id)
}

func (s *spaceStore) sessionsPath(id string) string {
	return filepath.Join(s.spaceDir(id), "sessions.json")
}

func (s *spaceStore) sessionDir(spaceID, sessionID string) string {
	return filepath.Join(s.spaceDir(spaceID), "sessions", sessionID)
}

// legacyTranscriptPath is where the pre-multi-session transcript lived; it is
// folded into the default session on first load.
func (s *spaceStore) legacyTranscriptPath(id string) string {
	return filepath.Join(s.spaceDir(id), "transcript.json")
}

func (s *spaceStore) transcriptPath(runKey string) string {
	spaceID, sessionID := splitSpaceRunKey(runKey)
	return filepath.Join(s.sessionDir(spaceID, sessionID), "transcript.json")
}

func (s *spaceStore) statePath(runKey string) string {
	spaceID, sessionID := splitSpaceRunKey(runKey)
	return filepath.Join(s.sessionDir(spaceID, sessionID), "state.json")
}

// loadSessionsLocked returns the space's session list, creating (and migrating
// the legacy transcript into) a default session when none exists yet.
func (s *spaceStore) loadSessionsLocked(spaceID string) []*SpaceSession {
	if ss, ok := s.sessions[spaceID]; ok {
		return ss
	}
	var ss []*SpaceSession
	if b, err := os.ReadFile(s.sessionsPath(spaceID)); err == nil {
		_ = json.Unmarshal(b, &ss)
	}
	kept := ss[:0]
	for _, x := range ss {
		if x != nil && x.ID != "" {
			x.Dir = ""
			x.WorkspaceDir = ""
			kept = append(kept, x)
		}
	}
	ss = kept
	if len(ss) == 0 {
		sid := "ss-" + newID()
		legacy := s.legacyTranscriptPath(spaceID)
		if _, err := os.Stat(legacy); err == nil {
			_ = os.MkdirAll(s.sessionDir(spaceID, sid), 0o700)
			if data, readErr := os.ReadFile(legacy); readErr == nil {
				_ = writeSpaceAtomicDurable(filepath.Join(s.sessionDir(spaceID, sid), "transcript.json"), data)
			}
			legacyState := filepath.Join(s.spaceDir(spaceID), "state.json")
			if data, readErr := os.ReadFile(legacyState); readErr == nil {
				_ = writeSpaceAtomicDurable(filepath.Join(s.sessionDir(spaceID, sid), "state.json"), data)
			}
		}
		t := now()
		ss = []*SpaceSession{{ID: sid, Name: "会话 1", CreatedAt: t, UpdatedAt: t}}
		s.markDirtyLocked("ss:" + spaceID)
		s.schedule()
	}
	if sp, ok := s.spaces[spaceID]; ok && sp.ActiveSessionID == "" {
		sp.ActiveSessionID = ss[0].ID
		s.markDirtyLocked("\x00index")
		s.schedule()
	}
	s.sessions[spaceID] = ss
	return ss
}

// sessionsOf returns a sorted copy (most recently active first).
func (s *spaceStore) sessionsOf(spaceID string) []SpaceSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.loadSessionsLocked(spaceID)
	out := make([]SpaceSession, 0, len(ss))
	for _, x := range ss {
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

func cloneSessions(ss []*SpaceSession) []SpaceSession {
	out := make([]SpaceSession, 0, len(ss))
	for _, x := range ss {
		if x != nil {
			cp := *x
			cp.Dir = ""
			cp.WorkspaceDir = ""
			out = append(out, cp)
		}
	}
	return out
}

func (s *spaceStore) list() []Space {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Space, 0, len(s.spaces))
	for _, sp := range s.spaces {
		cp := cloneSpace(*sp)
		cp.Sessions = cloneSessions(s.loadSessionsLocked(sp.ID))
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

func (s *spaceStore) get(id string) (Space, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp, ok := s.spaces[id]
	if !ok {
		return Space{}, false
	}
	cp := cloneSpace(*sp)
	cp.Sessions = cloneSessions(s.loadSessionsLocked(id))
	return cp, true
}

func (s *spaceStore) create(sp Space) Space {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := cloneSpace(sp)
	t := now()
	sid := "ss-" + newID()
	cp.ActiveSessionID = sid
	s.sessions[sp.ID] = []*SpaceSession{{ID: sid, Name: "会话 1", CreatedAt: t, UpdatedAt: t}}
	s.spaces[sp.ID] = &cp
	runKey := spaceRunKey(sp.ID, sid)
	s.events[runKey] = []Event{}
	s.seqs[runKey] = 0
	s.states[runKey] = map[string]SpaceMemberState{}
	s.markDirtyLocked("\x00index")
	s.markDirtyLocked("ss:" + sp.ID)
	s.markDirtyLocked("ev:" + runKey)
	s.markDirtyLocked("st:" + runKey)
	s.schedule()
	cp.Sessions = cloneSessions(s.sessions[sp.ID])
	return cp
}

func (s *spaceStore) update(id string, fn func(sp *Space)) (Space, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp, ok := s.spaces[id]
	if !ok {
		return Space{}, false
	}
	fn(sp)
	s.markDirtyLocked("\x00index")
	s.schedule()
	cp := cloneSpace(*sp)
	cp.Sessions = cloneSessions(s.loadSessionsLocked(id))
	return cp, true
}

func (s *spaceStore) dropSpaceLocked(id string) []*spaceSessionRepository {
	delete(s.spaces, id)
	delete(s.sessions, id)
	spaceID := id + "/"
	var repos []*spaceSessionRepository
	for runKey := range s.events {
		if strings.HasPrefix(runKey, spaceID) {
			delete(s.events, runKey)
			s.dropEventOrderLocked(runKey)
		}
	}
	for runKey := range s.streams {
		if strings.HasPrefix(runKey, spaceID) {
			delete(s.streams, runKey)
		}
	}
	for runKey := range s.seqs {
		if strings.HasPrefix(runKey, spaceID) {
			delete(s.seqs, runKey)
		}
	}
	for runKey, repo := range s.repos {
		if strings.HasPrefix(runKey, spaceID) {
			repos = append(repos, repo)
			delete(s.repos, runKey)
			s.dropRepoOrderLocked(runKey)
		}
	}
	for runKey := range s.states {
		if strings.HasPrefix(runKey, spaceID) {
			delete(s.states, runKey)
		}
	}
	for key := range s.dirty {
		if strings.HasPrefix(key, "ev:"+spaceID) || strings.HasPrefix(key, "st:"+spaceID) || key == "ss:"+id {
			delete(s.dirty, key)
		}
	}
	return repos
}

func (s *spaceStore) dropSessionLocked(spaceID, sessionID string) *spaceSessionRepository {
	runKey := spaceRunKey(spaceID, sessionID)
	delete(s.events, runKey)
	s.dropEventOrderLocked(runKey)
	delete(s.streams, runKey)
	delete(s.seqs, runKey)
	delete(s.states, runKey)
	delete(s.migrating, runKey)
	delete(s.migrationRetry, runKey)
	delete(s.dirty, "ev:"+runKey)
	delete(s.dirty, "st:"+runKey)
	repo := s.repos[runKey]
	if repo != nil {
		delete(s.repos, runKey)
		s.dropRepoOrderLocked(runKey)
	}
	return repo
}

func (s *spaceStore) remove(id string) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	repos := s.dropSpaceLocked(id)
	s.gone[id] = true
	s.markDirtyLocked("\x00index")
	s.schedule()
	s.mu.Unlock()
	for _, repo := range repos {
		_ = repo.close()
	}
	_ = os.RemoveAll(s.spaceDir(id))
}

type spaceReloadResult struct {
	added           []string
	updated         []string
	removed         []string
	removedSessions []spaceSessionRef
}

type spaceSessionRef struct {
	spaceID   string
	sessionID string
}

func normalizeActiveSessionID(current string, sessions []*SpaceSession) string {
	if current == "" {
		if len(sessions) > 0 {
			return sessions[0].ID
		}
		return ""
	}
	for _, sess := range sessions {
		if sess != nil && sess.ID == current {
			return current
		}
	}
	var next *SpaceSession
	for _, sess := range sessions {
		if sess == nil || sess.Archived {
			continue
		}
		if next == nil || sess.UpdatedAt > next.UpdatedAt {
			next = sess
		}
	}
	if next != nil {
		return next.ID
	}
	return ""
}

func persistedSpaceSnapshot(sp Space) Space {
	sp.Dir = ""
	sp.WorkspaceDir = ""
	sp.Status = ""
	sp.RunningBotIDs = nil
	sp.Pending = 0
	sp.Sessions = nil
	return sp
}

// reloadFromDisk reconciles the in-memory space index with spaces_index.json
// and each space's sessions.json. It is used after an agent or another host
// process edits the data directory while this host is running.
func (s *spaceStore) reloadFromDisk() (spaceReloadResult, error) {
	var res spaceReloadResult
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	indexPath := filepath.Join(s.dir, "spaces_index.json")
	b, err := os.ReadFile(indexPath)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	var list []*Space
	if err := json.Unmarshal(b, &list); err != nil {
		return res, fmt.Errorf("解析 spaces_index.json 失败：%w", err)
	}
	type diskSpace struct {
		sp          *Space
		sessions    []*SpaceSession
		hasSessions bool
	}
	var diskSpaces []diskSpace
	seenDisk := map[string]bool{}
	for _, sp := range list {
		if sp == nil || sp.ID == "" || seenDisk[sp.ID] {
			continue
		}
		seenDisk[sp.ID] = true
		sp.Dir = filepath.Join(s.dir, "spaces", sp.ID)
		sp.WorkspaceDir = ""
		sp.Status = "idle"
		sp.RunningBotIDs = nil
		sp.Pending = 0
		sp.Sessions = nil
		if sp.MemberBotIDs == nil {
			sp.MemberBotIDs = []string{}
		}
		ssPath := s.sessionsPath(sp.ID)
		var sessions []*SpaceSession
		hasSessions := false
		if sb, serr := os.ReadFile(ssPath); serr == nil {
			var parsed []*SpaceSession
			if jerr := json.Unmarshal(sb, &parsed); jerr != nil {
				return res, fmt.Errorf("解析协作空间会话失败：%w", jerr)
			}
			kept := make([]*SpaceSession, 0, len(parsed))
			for _, x := range parsed {
				if x != nil && x.ID != "" {
					x.Dir = ""
					x.WorkspaceDir = ""
					kept = append(kept, x)
				}
			}
			sessions = kept
			hasSessions = true
		} else if !errors.Is(serr, os.ErrNotExist) {
			return res, serr
		}
		diskSpaces = append(diskSpaces, diskSpace{sp: sp, sessions: sessions, hasSessions: hasSessions})
	}

	s.mu.Lock()
	var removedRepos []*spaceSessionRepository
	seen := make(map[string]bool, len(diskSpaces))
	for _, ds := range diskSpaces {
		sp := ds.sp
		seen[sp.ID] = true
		prev, exists := s.spaces[sp.ID]
		sessionsChanged := false
		metaChanged := false
		if ds.hasSessions {
			newSessionIDs := make(map[string]bool, len(ds.sessions))
			for _, sess := range ds.sessions {
				newSessionIDs[sess.ID] = true
			}
			if exists {
				for _, old := range s.sessions[sp.ID] {
					if old == nil || newSessionIDs[old.ID] {
						continue
					}
					if repo := s.dropSessionLocked(sp.ID, old.ID); repo != nil {
						removedRepos = append(removedRepos, repo)
					}
					res.removedSessions = append(res.removedSessions, spaceSessionRef{spaceID: sp.ID, sessionID: old.ID})
				}
			}
			sessionsChanged = !reflect.DeepEqual(s.sessions[sp.ID], ds.sessions)
			s.sessions[sp.ID] = ds.sessions
			if nextActive := normalizeActiveSessionID(sp.ActiveSessionID, ds.sessions); nextActive != sp.ActiveSessionID {
				sp.ActiveSessionID = nextActive
				metaChanged = true
			}
			if metaChanged {
				s.markDirtyLocked("\x00index")
				s.schedule()
			}
		}
		if exists {
			if sessionsChanged || metaChanged || !reflect.DeepEqual(persistedSpaceSnapshot(*prev), persistedSpaceSnapshot(*sp)) {
				res.updated = append(res.updated, sp.ID)
			}
		} else {
			res.added = append(res.added, sp.ID)
		}
		s.spaces[sp.ID] = sp
	}
	for id := range s.spaces {
		if seen[id] {
			continue
		}
		removedRepos = append(removedRepos, s.dropSpaceLocked(id)...)
		res.removed = append(res.removed, id)
	}
	for _, ds := range diskSpaces {
		if ds.hasSessions {
			continue
		}
		if _, ok := s.sessions[ds.sp.ID]; ok {
			continue
		}
		s.loadSessionsLocked(ds.sp.ID)
	}
	s.mu.Unlock()
	for _, repo := range removedRepos {
		_ = repo.close()
	}
	return res, nil
}

func (s *spaceStore) touchEventLocked(runKey string) {
	s.dropEventOrderLocked(runKey)
	s.evOrder = append(s.evOrder, runKey)
}

func (s *spaceStore) dropEventOrderLocked(runKey string) {
	for i, cur := range s.evOrder {
		if cur == runKey {
			s.evOrder = append(s.evOrder[:i], s.evOrder[i+1:]...)
			return
		}
	}
}

func (s *spaceStore) evictEventsLocked() {
	limit := s.maxEv
	if limit <= 0 {
		limit = defaultMaxSpaceEvents
	}
	if len(s.events) <= limit {
		return
	}
	kept := s.evOrder[:0]
	for _, rk := range s.evOrder {
		if _, ok := s.events[rk]; !ok {
			continue
		}
		if len(s.events) > limit && !s.dirty["ev:"+rk] {
			delete(s.events, rk)
			delete(s.streams, rk)
			continue
		}
		kept = append(kept, rk)
	}
	s.evOrder = kept
}

func (s *spaceStore) loadEventsLocked(runKey string) []Event {
	if ev, ok := s.events[runKey]; ok {
		s.touchEventLocked(runKey)
		return ev
	}
	var ev []Event
	if b, err := os.ReadFile(s.transcriptPath(runKey)); err == nil {
		_ = json.Unmarshal(b, &ev)
	}
	if ev == nil {
		ev = []Event{}
	}
	var maxSeq int64
	for _, e := range ev {
		if v := eventSeq(e); v > maxSeq {
			maxSeq = v
		}
	}
	if maxSeq == 0 && len(ev) > 0 {
		maxSeq = int64(len(ev))
	}
	s.events[runKey] = ev
	s.seqs[runKey] = maxSeq
	s.touchEventLocked(runKey)
	s.evictEventsLocked()
	return ev
}

func (s *spaceStore) streamStateLocked(runKey string) *streamCompactState {
	st := s.streams[runKey]
	if st == nil {
		st = newStreamCompactState()
		s.streams[runKey] = st
	}
	return st
}

func (s *spaceStore) materializeLocked(runKey string) []Event {
	ev := s.loadEventsLocked(runKey)
	if st := s.streams[runKey]; st != nil {
		st.materialize(ev)
	}
	return ev
}

func (s *spaceStore) transcript(runKey string) []Event {
	if repo, err := s.repositoryForRunKey(runKey, false); err == nil && repo != nil && repo.storageState() == SpaceStorageV2 {
		if events, err := repo.fullTranscript(); err == nil {
			return events
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSpaceEvents(s.materializeLocked(runKey))
}

func (s *spaceStore) latestSeq(runKey string) int64 {
	if repo, err := s.repositoryForRunKey(runKey, false); err == nil && repo != nil && repo.storageState() == SpaceStorageV2 {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		return repo.seq
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	spaceID, sessionID := splitSpaceRunKey(runKey)
	if !s.hasSessionLocked(spaceID, sessionID) {
		return 0
	}
	s.loadEventsLocked(runKey)
	return s.seqs[runKey]
}

func (s *spaceStore) append(runKey string, events ...Event) ([]Event, error) {
	repo, err := s.repositoryForRunKey(runKey, true)
	if err != nil {
		return nil, err
	}
	if repo.storageState() == SpaceStorageV2 {
		return repo.append(events...)
	}
	return s.appendLegacy(runKey, events...)
}

func (s *spaceStore) appendLegacy(runKey string, events ...Event) ([]Event, error) {
	s.legacyGate.RLock()
	defer s.legacyGate.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	spaceID, sessionID := splitSpaceRunKey(runKey)
	if _, ok := s.spaces[spaceID]; !ok {
		return nil, errors.New("协作空间不存在")
	}
	ev := s.loadEventsLocked(runKey)
	st := s.streamStateLocked(runKey)
	artifacts := &spaceArtifactStore{root: s.sessionDir(spaceID, sessionID)}
	stamped := make([]Event, 0, len(events))
	nextSeq := s.seqs[runKey]
	for _, event := range events {
		normalized, err := normalizeSpaceEvent(event, artifacts)
		if err != nil {
			return nil, err
		}
		cp := normalized
		nextSeq++
		cp["seq"] = nextSeq
		ev = st.compact(ev, cp, true)
		stamped = append(stamped, cp)
	}
	s.seqs[runKey] = nextSeq
	s.events[runKey] = ev
	s.markDirtyLocked("ev:" + runKey)
	s.schedule()
	return stamped, nil
}

// ------------------------------------------------------------ sessions CRUD

func (s *spaceStore) createSession(spaceID, name string) (SpaceSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.spaces[spaceID]; !ok {
		return SpaceSession{}, errors.New("协作空间不存在")
	}
	ss := s.loadSessionsLocked(spaceID)
	t := now()
	sess := SpaceSession{ID: "ss-" + newID(), Name: name, CreatedAt: t, UpdatedAt: t}
	s.sessions[spaceID] = append(ss, &sess)
	s.spaces[spaceID].ActiveSessionID = sess.ID
	runKey := spaceRunKey(spaceID, sess.ID)
	s.events[runKey] = []Event{}
	s.seqs[runKey] = 0
	s.states[runKey] = map[string]SpaceMemberState{}
	s.markDirtyLocked("ss:" + spaceID)
	s.markDirtyLocked("\x00index")
	s.markDirtyLocked("ev:" + runKey)
	s.markDirtyLocked("st:" + runKey)
	s.schedule()
	return sess, nil
}

func (s *spaceStore) renameSession(spaceID, sessionID, name string) (SpaceSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.loadSessionsLocked(spaceID)
	for _, x := range ss {
		if x.ID == sessionID {
			x.Name = name
			x.UpdatedAt = now()
			s.markDirtyLocked("ss:" + spaceID)
			s.schedule()
			return *x, nil
		}
	}
	return SpaceSession{}, errors.New("协作会话不存在")
}

func (s *spaceStore) nextDefaultSessionNameLocked(spaceID string) string {
	used := make(map[string]bool, len(s.sessions[spaceID]))
	for _, x := range s.sessions[spaceID] {
		used[x.Name] = true
	}
	for n := 1; ; n++ {
		cand := fmt.Sprintf("会话 %d", n)
		if !used[cand] {
			return cand
		}
	}
}

func (s *spaceStore) appendFreshSessionLocked(spaceID string) *SpaceSession {
	t := now()
	sess := &SpaceSession{
		ID:        "ss-" + newID(),
		Name:      s.nextDefaultSessionNameLocked(spaceID),
		CreatedAt: t,
		UpdatedAt: t,
	}
	s.sessions[spaceID] = append(s.sessions[spaceID], sess)
	if sp, ok := s.spaces[spaceID]; ok {
		sp.ActiveSessionID = sess.ID
		sp.Preview = sess.Preview
		s.markDirtyLocked("\x00index")
	}
	runKey := spaceRunKey(spaceID, sess.ID)
	s.events[runKey] = []Event{}
	s.seqs[runKey] = 0
	s.states[runKey] = map[string]SpaceMemberState{}
	s.markDirtyLocked("ss:" + spaceID)
	s.markDirtyLocked("ev:" + runKey)
	s.markDirtyLocked("st:" + runKey)
	return sess
}

func (s *spaceStore) archiveSession(spaceID, sessionID string, archived bool) (SpaceSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.loadSessionsLocked(spaceID)
	var target *SpaceSession
	for _, x := range ss {
		if x.ID == sessionID {
			target = x
			break
		}
	}
	if target == nil {
		return SpaceSession{}, errors.New("协作会话不存在")
	}
	target.Archived = archived
	s.markDirtyLocked("ss:" + spaceID)
	if archived {
		var next *SpaceSession
		for _, x := range s.sessions[spaceID] {
			if x.Archived {
				continue
			}
			if next == nil || x.UpdatedAt > next.UpdatedAt {
				next = x
			}
		}
		if next == nil {
			next = s.appendFreshSessionLocked(spaceID)
		}
		if sp, ok := s.spaces[spaceID]; ok && (sp.ActiveSessionID == sessionID || sp.ActiveSessionID == "") {
			sp.ActiveSessionID = next.ID
			sp.Preview = next.Preview
			s.markDirtyLocked("\x00index")
		}
	}
	s.schedule()
	return *target, nil
}

func (s *spaceStore) hasSessionLocked(spaceID, sessionID string) bool {
	if _, ok := s.spaces[spaceID]; !ok {
		return false
	}
	for _, sess := range s.loadSessionsLocked(spaceID) {
		if sess.ID == sessionID {
			return true
		}
	}
	return false
}

func (s *spaceStore) hasSession(spaceID, sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasSessionLocked(spaceID, sessionID)
}

func (s *spaceStore) deleteSession(spaceID, sessionID string) error {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	ss := s.loadSessionsLocked(spaceID)
	idx := -1
	for i, x := range ss {
		if x.ID == sessionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return errors.New("协作会话不存在")
	}
	s.sessions[spaceID] = append(ss[:idx], ss[idx+1:]...)
	runKey := spaceRunKey(spaceID, sessionID)
	delete(s.events, runKey)
	s.dropEventOrderLocked(runKey)
	delete(s.streams, runKey)
	delete(s.seqs, runKey)
	delete(s.states, runKey)
	delete(s.dirty, "ev:"+runKey)
	delete(s.dirty, "st:"+runKey)
	var repo *spaceSessionRepository
	if repo = s.repos[runKey]; repo != nil {
		delete(s.repos, runKey)
		s.dropRepoOrderLocked(runKey)
	}
	s.markDirtyLocked("ss:" + spaceID)
	var next *SpaceSession
	for _, x := range s.sessions[spaceID] {
		if x.Archived {
			continue
		}
		if next == nil || x.UpdatedAt > next.UpdatedAt {
			next = x
		}
	}
	if next == nil {
		next = s.appendFreshSessionLocked(spaceID)
	}
	if sp, ok := s.spaces[spaceID]; ok && (sp.ActiveSessionID == sessionID || sp.ActiveSessionID == "") {
		sp.ActiveSessionID = next.ID
		sp.Preview = next.Preview
	}
	s.markDirtyLocked("\x00index")
	s.schedule()
	s.mu.Unlock()
	if repo != nil {
		_ = repo.close()
	}
	sessDir := s.sessionDir(spaceID, sessionID)
	if err := os.RemoveAll(sessDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		logf("删除协作会话目录 %s 失败（可能有残留占用，可忽略）: %v", sessDir, err)
	}
	return nil
}

// updateSessionPreview refreshes one session's preview line and activity time.
func (s *spaceStore) updateSessionPreview(spaceID, sessionID, preview string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.loadSessionsLocked(spaceID)
	for _, x := range ss {
		if x.ID == sessionID {
			if preview != "" {
				x.Preview = preview
			}
			x.UpdatedAt = now()
			s.markDirtyLocked("ss:" + spaceID)
			s.schedule()
			return true
		}
	}
	return false
}

func (s *spaceStore) loadStatesLocked(runKey string) map[string]SpaceMemberState {
	if st, ok := s.states[runKey]; ok {
		return st
	}
	st := map[string]SpaceMemberState{}
	if b, err := os.ReadFile(s.statePath(runKey)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st == nil {
		st = map[string]SpaceMemberState{}
	}
	s.states[runKey] = st
	return st
}

func (s *spaceStore) memberState(spaceID, sessionID, botID string) SpaceMemberState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSessionLocked(spaceID, sessionID) {
		return newSpaceMemberState(botID)
	}
	st := s.loadStatesLocked(spaceRunKey(spaceID, sessionID))
	if ms, ok := st[botID]; ok {
		return ms
	}
	return newSpaceMemberState(botID)
}

func (s *spaceStore) setMemberState(spaceID, sessionID, botID string, fn func(*SpaceMemberState)) SpaceMemberState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasSessionLocked(spaceID, sessionID) {
		return newSpaceMemberState(botID)
	}
	runKey := spaceRunKey(spaceID, sessionID)
	st := s.loadStatesLocked(runKey)
	ms, ok := st[botID]
	if !ok {
		ms = newSpaceMemberState(botID)
	}
	fn(&ms)
	ms.BotID = spaceRoleID(botID)
	ms.WorkerID = spaceWorkerField(botID)
	st[botID] = ms
	s.markDirtyLocked("st:" + runKey)
	s.schedule()
	return ms
}

func (s *spaceStore) markDirtyLocked(key string) {
	s.revision++
	s.dirty[key] = true
	s.dirtyRev[key] = s.revision
}

func (s *spaceStore) schedule() {
	s.scheduleDelay(flushDelay)
}

func (s *spaceStore) scheduleFromRepo() {
	s.mu.Lock()
	s.scheduleDelay(flushDelay)
	s.mu.Unlock()
}

func (s *spaceStore) scheduleDelay(delay time.Duration) {
	if s.timer != nil {
		return
	}
	s.timerGen++
	gen := s.timerGen
	s.timer = time.AfterFunc(delay, func() { s.flushPending(gen) })
}

func (s *spaceStore) flush() {
	s.flushPending(0)
}

func (s *spaceStore) flushPending(gen uint64) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	if gen != 0 && (s.timer == nil || gen != s.timerGen) {
		s.mu.Unlock()
		return
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	repos := make([]*spaceSessionRepository, 0, len(s.repos))
	for _, repo := range s.repos {
		repos = append(repos, repo)
	}
	s.mu.Unlock()

	for _, repo := range repos {
		_ = repo.flush()
	}

	s.mu.Lock()
	if len(s.dirty) == 0 {
		s.mu.Unlock()
		return
	}
	type flushJob struct {
		path     string
		data     any
		revision uint64
		indent   bool
	}
	jobs := map[string]flushJob{}
	for key := range s.dirty {
		job := flushJob{revision: s.dirtyRev[key]}
		switch {
		case key == "\x00index":
			list := make([]*Space, 0, len(s.spaces))
			for _, sp := range s.spaces {
				cp := cloneSpace(*sp)
				cp.WorkspaceDir = ""
				cp.Status = "idle"
				cp.RunningBotIDs = nil
				cp.Pending = 0
				cp.Sessions = nil
				list = append(list, &cp)
			}
			sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt > list[j].UpdatedAt })
			job.path = filepath.Join(s.dir, "spaces_index.json")
			job.data = list
			job.indent = true
		case strings.HasPrefix(key, "ss:"):
			id := strings.TrimPrefix(key, "ss:")
			ss, ok := s.sessions[id]
			if !ok {
				continue
			}
			job.path = s.sessionsPath(id)
			job.data = cloneSessions(ss)
			job.indent = true
		case strings.HasPrefix(key, "ev:"):
			runKey := strings.TrimPrefix(key, "ev:")
			if _, ok := s.events[runKey]; !ok {
				continue
			}
			ev := s.materializeLocked(runKey)
			job.path = s.transcriptPath(runKey)
			job.data = cloneSpaceEvents(ev)
		case strings.HasPrefix(key, "st:"):
			runKey := strings.TrimPrefix(key, "st:")
			st, ok := s.states[runKey]
			if !ok {
				continue
			}
			cp := make(map[string]SpaceMemberState, len(st))
			for botID, state := range st {
				cp[botID] = state
			}
			job.path = s.statePath(runKey)
			job.data = cp
			job.indent = true
		default:
			continue
		}
		jobs[key] = job
	}
	writeFn := s.write
	useJournal := s.journal != nil && writeFn == nil
	if writeFn == nil {
		writeFn = writeAtomic
	}
	s.mu.Unlock()

	failed := map[string]bool{}
	var failures []error
	encoded := make(map[string][]byte, len(jobs))
	for key, job := range jobs {
		var data []byte
		var err error
		if job.indent {
			data, err = json.MarshalIndent(job.data, "", "  ")
		} else {
			data, err = json.Marshal(job.data)
		}
		if err != nil {
			failed[key] = true
			failures = append(failures, fmt.Errorf("encode %s: %w", job.path, err))
			continue
		}
		encoded[key] = data
	}
	if useJournal && len(encoded) > 0 {
		ops := make([]txOp, 0, len(encoded))
		for key, data := range encoded {
			ops = append(ops, txOp{
				Key:  key,
				Path: jobs[key].path,
				Data: data,
				Mode: 0o644,
			})
		}
		for key, err := range s.journal.CommitPartial(ops) {
			failed[key] = true
			failures = append(failures, fmt.Errorf("write %s: %w", jobs[key].path, err))
		}
	} else {
		for key, data := range encoded {
			job := jobs[key]
			if err := os.MkdirAll(filepath.Dir(job.path), 0o755); err != nil {
				failed[key] = true
				failures = append(failures, fmt.Errorf("write %s: %w", job.path, err))
				continue
			}
			if err := writeFn(job.path, data); err != nil {
				failed[key] = true
				failures = append(failures, fmt.Errorf("write %s: %w", job.path, err))
			}
		}
	}

	s.mu.Lock()
	for key := range s.dirty {
		if job, ok := jobs[key]; ok && !failed[key] && s.dirtyRev[key] == job.revision {
			delete(s.dirty, key)
			delete(s.dirtyRev, key)
		}
	}
	for key := range failed {
		s.dirty[key] = true
	}
	if len(failed) > 0 {
		s.scheduleDelay(spaceFlushRetry)
	} else {
		s.evictEventsLocked()
	}
	s.mu.Unlock()
	if len(failed) > 0 {
		logf("保存协作空间失败，将重试: %v", errors.Join(failures...))
	}
}

func cloneSpace(sp Space) Space {
	cp := sp
	// Never nil: memberBotIds has no omitempty, so a nil slice would serialize
	// as null and break frontend iteration on member-less spaces.
	cp.MemberBotIDs = append([]string{}, sp.MemberBotIDs...)
	if len(sp.MemberOverrides) > 0 {
		cp.MemberOverrides = make(map[string]SpaceMemberOverride, len(sp.MemberOverrides))
		for k, v := range sp.MemberOverrides {
			cp.MemberOverrides[k] = v
		}
	} else {
		cp.MemberOverrides = nil
	}
	if sp.RunningBotIDs != nil {
		cp.RunningBotIDs = append([]string(nil), sp.RunningBotIDs...)
	}
	if sp.Sessions != nil {
		cp.Sessions = append([]SpaceSession(nil), sp.Sessions...)
	}
	if sp.AutoAllow != nil {
		v := *sp.AutoAllow
		cp.AutoAllow = &v
	}
	return cp
}

func cloneSpaceEvents(events []Event) []Event {
	out := make([]Event, len(events))
	for i, event := range events {
		out[i] = cloneSpaceEventValue(event).(Event)
	}
	return out
}

func cloneSpaceEventValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cloneSpaceEventValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneSpaceEventValue(item)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(v))
		for i, item := range v {
			out[i] = cloneSpaceEventValue(item).(map[string]any)
		}
		return out
	case []string:
		return append([]string(nil), v...)
	case []byte:
		return append([]byte(nil), v...)
	default:
		return value
	}
}

func eventSeq(e Event) int64 {
	switch v := e["seq"].(type) {
	case int64:
		return v
	case json.Number:
		n, _ := v.Int64()
		return n
	case float64:
		return int64(v)
	case int:
		return int64(v)
	default:
		return 0
	}
}

// compactSpaceEvent folds streaming noise within the same runId so concurrent
// bots never interleave or overwrite each other's deltas or tool calls.
func compactSpaceEvent(ev []Event, e Event) []Event {
	st := streamCompactState{tailIdx: -1, mutableIdx: -1}
	ev = st.compact(ev, e, true)
	st.materialize(ev)
	return ev
}

// ------------------------------------------------------------ runtime state

// spaceMemberSession is one running instance of a member. Throughout the space
// runtime a botID is an instance id (see splitSpaceWorkerID): the plain bot id
// for the main instance, "<botID>~<slot>" for a parallel one.
type spaceMemberSession struct {
	botID             string
	status            string // idle | connecting | ready | running | error
	errMsg            string
	acpSessionID      string
	model             string
	modelValue        string
	thought           string
	thoughtValue      string
	connecting        chan struct{}
	connectCancel     context.CancelFunc
	connectErr        error
	cancelRequestedAt int64
	pending           map[string]bool
	pendingReqs       map[string]Event
	activeRun         *spaceRun
	lastRun           *spaceRun
	queue             []*spaceInvoke
	// starting covers the gap between reserving an instance (or popping its
	// queue) and claiming the session, so it still counts as active.
	starting bool
	// lastAgentEventAt tracks the member's most recent stream output, so the
	// empty-turn retry can tell a dropped prompt from a late one in flight.
	lastAgentEventAt int64
	// lastActiveAt is when the member last started or finished a run.
	lastActiveAt int64
	// suspending is open while the agent of an idle parallel instance is being
	// shut down; new work for the instance waits for it to close.
	suspending chan struct{}
	// autoRetryUsed caps the empty-end_turn retry at one attempt; cleared as
	// soon as a run produces real output again.
	autoRetryUsed bool
}

// spaceInvoke is one pending prompt for a member, either executing or waiting
// in the member's queue. Busy members enqueue instead of dropping the request.
type spaceInvoke struct {
	spaceID      string
	sessionID    string
	botID        string
	runID        string
	source       string
	instruction  string
	extraBlocks  []Block
	hop          int
	chainID      string
	batchID      string
	dispatchedBy string
	triggerSeq   int64
	// messageID links a user-initiated invoke back to the user_message event
	// emitted before the target's busy state was known.
	messageID string
	// expectedCancelGen prevents stale orchestration from running after a
	// session-wide cancel, including when the request waited in the queue.
	expectedCancelGen int
	// handoff is background the Leader wrote for this task.
	handoff string
	// front keeps the request at the head of the queue if it has to wait again.
	front bool
	// interrupted is set when a running turn was cancelled to run this request.
	interrupted bool
	// cancelledWorkers lists the actor IDs of an all-cancelled batch callback
	// (no completed output), so a newer Leader dispatch to those same actors
	// can drop the obsolete queued callback before it triggers duplicate work.
	cancelledWorkers []string
	// queuePreview overrides the raw instruction text when summarizing internal
	// invokes (such as batch callbacks) for the UI queue list.
	queuePreview string
}

// isUserQueuedSource mirrors the frontend queue classification: only these
// invokes correspond to a visible user_message bubble.
func isUserQueuedSource(source string) bool {
	switch source {
	case "", "lead", "mention", "interrupt":
		return true
	default:
		return false
	}
}

// addSpaceCancelledMessages links a dropped queue entry back to the user
// message bubble that was emitted before the busy state was known.
func addSpaceCancelledMessages(ev Event, invs ...*spaceInvoke) Event {
	ids := make([]string, 0, len(invs))
	seqs := make([]int64, 0, len(invs))
	seenID := map[string]bool{}
	seenSeq := map[int64]bool{}
	for _, inv := range invs {
		if inv == nil || !isUserQueuedSource(inv.source) {
			continue
		}
		if inv.messageID != "" && !seenID[inv.messageID] {
			seenID[inv.messageID] = true
			ids = append(ids, inv.messageID)
		}
		if inv.triggerSeq > 0 && !seenSeq[inv.triggerSeq] {
			seenSeq[inv.triggerSeq] = true
			seqs = append(seqs, inv.triggerSeq)
		}
	}
	if len(ids) > 0 {
		ev["cancelledMessageIds"] = ids
	}
	if len(seqs) > 0 {
		ev["cancelledMessageSeqs"] = seqs
	}
	return ev
}

// spaceHandoff is one space_wake request made by a running member. It is
// consumed when that run ends (or immediately if the run already finished).
type spaceHandoff struct {
	targetID   string
	targetName string
	reason     string
	sent       bool
}

type spaceRun struct {
	runID        string
	spaceID      string
	sessionID    string
	botID        string
	botName      string
	isLead       bool
	source       string // mention | lead | dispatch | handoff | callback | summarize
	task         string
	hop          int
	chainID      string
	batchID      string
	dispatchedBy string
	startedAt    int64
	endedAt      int64
	endErr       string // turn_end error, replayed for late space_wake calls
	textBuf      strings.Builder
	toolCalls    int
	// handoffs are space_wake requests made while this run was active.
	handoffs map[string]*spaceHandoff
	// Retry inputs snapshotted so a short-circuited empty turn can be
	// re-invoked with the same instruction and prompt context.
	triggerSeq  int64
	messageID   string
	readSeq     int64 // highest seq actually delivered into this run's prompt snapshot
	extraBlocks []Block
	handoff     string
	cancelGen   int
	cancelled   bool
}

type spaceDispatchResult struct {
	botID      string
	botName    string
	task       string
	output     string
	errMsg     string
	done       bool
	superseded bool
}

type spaceDispatchBatch struct {
	id        string
	spaceID   string
	sessionID string
	hop       int
	chainID   string
	cancelGen int
	results   map[string]*spaceDispatchResult // keyed by worker runID
	order     []string
}

type spacePendingDispatch struct {
	id          string
	spaceID     string
	sessionID   string
	leaderBotID string
	leaderName  string
	hop         int
	chainID     string
	cancelGen   int
	createdAt   int64
	entries     []SpaceDispatchEntry
	triggerSeq  int64
}

type spaceRuntime struct {
	sessions          map[string]*spaceMemberSession   // botID -> session (within one space session)
	batches           map[string]*spaceDispatchBatch   // batchID -> batch
	pendingDispatches map[string]*spacePendingDispatch // dispatchID -> proposal waiting for user approval
	cancelGen         int
	closing           bool
	closeCtx          context.Context
	cancelCalls       context.CancelFunc
	// Serialize Add with closing under spaceMu so deletion can drain safely.
	calls          sync.WaitGroup
	pendingStarts  int // scheduled invokeSpaceBot goroutines not yet claimed/enqueued
	pendingRetries int // scheduled empty-turn retries awaiting their grace timer
	// chainWakes counts space_wake handoffs per user turn so one turn cannot
	// fan out into an unbounded number of handoffs (linear chains are already
	// capped by maxSpaceHops).
	chainWakes    map[string]int
	leases        map[string]*SpaceRunLease      // botID -> active run lease
	claims        map[string]*SpaceResourceClaim // claimID -> active file/task claim
	msgArbs       map[int64]*spaceMsgArbitration // triggerSeq -> message-level routing arbitration
	pendingWakes  map[string]*spacePendingWake   // botID -> debounced wake pending launch
	recentOutputs []spacePublishedOutput         // bounded window of completed peer outputs for duplicate detection
	restored      bool                           // whether runtime.json has been hydrated
	workerSlots   map[string]int                 // bot id -> highest parallel-instance slot handed out
}

func spaceRuntimeIdleLocked(rt *spaceRuntime) bool {
	if rt == nil {
		return true
	}
	if rt.pendingStarts > 0 || rt.pendingRetries > 0 || len(rt.batches) > 0 || len(rt.pendingDispatches) > 0 {
		return false
	}
	for _, sess := range rt.sessions {
		if sess == nil {
			continue
		}
		if sess.activeRun != nil || sess.connecting != nil ||
			sess.status == "running" || sess.status == "connecting" ||
			len(sess.queue) > 0 {
			return false
		}
	}
	return true
}

func (h *Host) maybeNotifySpaceSessionDone(spaceID, sessionID, botID, botName, stopReason, errMsg string) {
	if stopReason == "cancelled" {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	idle := rt != nil && !rt.closing && spaceRuntimeIdleLocked(rt)
	h.spaceMu.Unlock()
	if !idle {
		return
	}
	outcome := "done"
	if stopReason == "error" || stopReason == "max_tokens" || stopReason == "refusal" || errMsg != "" {
		outcome = "error"
		if errMsg == "" && stopReason == "max_tokens" {
			errMsg = "回答超长被截断"
		}
	} else if stopReason != "end_turn" {
		return
	}
	h.opts.Push(Push{
		Kind:      "space_done",
		SpaceID:   spaceID,
		SessionID: sessionID,
		SpaceDone: &SpaceSessionDone{
			Outcome: outcome,
			BotID:   spaceRoleID(botID),
			BotName: botName,
			Error:   errMsg,
		},
	})
}

// spaceRuntimeLocked returns (creating if needed) the runtime scoped to one
// existing space session, or nil if it was deleted. Concurrent sessions never
// share queues or batches.
func (h *Host) spaceRuntimeLocked(runKey string) *spaceRuntime {
	// Never resurrect a deleted session from a delayed callback or queued start.
	spaceID, sessionID := splitSpaceRunKey(runKey)
	if !h.spaces.hasSession(spaceID, sessionID) {
		return nil
	}
	if h.spaceRuntimes == nil {
		h.spaceRuntimes = map[string]*spaceRuntime{}
	}
	rt, ok := h.spaceRuntimes[runKey]
	if !ok {
		rt = &spaceRuntime{
			sessions:          map[string]*spaceMemberSession{},
			batches:           map[string]*spaceDispatchBatch{},
			pendingDispatches: map[string]*spacePendingDispatch{},
			chainWakes:        map[string]int{},
			leases:            map[string]*SpaceRunLease{},
			claims:            map[string]*SpaceResourceClaim{},
			msgArbs:           map[int64]*spaceMsgArbitration{},
			pendingWakes:      map[string]*spacePendingWake{},
			workerSlots:       map[string]int{},
		}
		h.spaceRuntimes[runKey] = rt
	}
	if rt.closeCtx == nil {
		rt.closeCtx, rt.cancelCalls = context.WithCancel(context.Background())
	}
	return rt
}

func spaceSessionKey(spaceID, sessionID, botID string) string {
	return spaceKeyPrefix + spaceID + ":" + sessionID + ":" + botID
}

func parseSpaceSessionKey(key string) (spaceID, sessionID, botID string, ok bool) {
	if !strings.HasPrefix(key, spaceKeyPrefix) {
		return "", "", "", false
	}
	rest := strings.TrimPrefix(key, spaceKeyPrefix)
	parts := strings.SplitN(rest, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// ------------------------------------------------------------ files (SOUL / MEMORY / ROSTER)

func validateSpaceID(spaceID string) (string, error) {
	id := strings.TrimSpace(spaceID)
	if id == "" || id == "." || id == ".." {
		return "", errors.New("无效的协作空间 ID")
	}
	if strings.ContainsAny(id, "/\\\x00") || filepath.Base(id) != id {
		return "", fmt.Errorf("无效的协作空间 ID：%s", spaceID)
	}
	return id, nil
}

func validateSpaceSessionID(sessionID string) (string, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" || id == "." || id == ".." {
		return "", errors.New("无效的协作会话 ID")
	}
	if strings.ContainsAny(id, "/\\\x00") || filepath.Base(id) != id {
		return "", fmt.Errorf("无效的协作会话 ID：%s", sessionID)
	}
	return id, nil
}

func defaultSpaceSoul(name, desc string) string {
	title := strings.TrimSpace(name)
	if title == "" {
		title = "协作空间"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s\n\n", title))
	if d := strings.TrimSpace(desc); d != "" {
		b.WriteString(d + "\n\n")
	}
	b.WriteString(`## 协作目标与规矩
- 本空间由多个专长 Bot 协同完成任务，由 Lead Agent 负责任务拆解、派发与汇总。
- Leader 只做拆解、调度与汇总：不确定该派给谁或缺少关键信息时，先向用户提问澄清，而不是亲自执行。
- 成员之间保持结论简洁、可验证、避免重复劳动；遇到高风险或破坏性操作先汇报等待确认。
- 每个会话以 BOARD.md（会话任务板）作为一等统筹文档：任务分工与进度、待人类审批/拍板事项、执行问题与待复核点、验收收尾清单统一维护在当前会话的 BOARD.md 中，群聊只发简明变更同步；仅跨会话通用的长期约定与大体总结才精简沉淀到空间总 MEMORY.md。
`)
	return b.String()
}

const defaultSpaceMemory = `# 空间总记忆

<!-- 由 Lead Agent 或人工持续维护：仅保留跨会话的大体总结、团队通用规范、用户长期偏好与重要里程碑简述；具体会话的任务与过程请记入各自会话的 BOARD.md / MEMORY.md -->
`

const defaultSpaceSessionMemory = `# 会话记忆

<!-- 补充性会话背景与阶段结论备忘；任务拆解、进度、审批、待复核问题与验收清单请统一维护在同目录的 BOARD.md -->
`

const defaultSpaceLeaderPrompt = `# 空间超管设定

- 你是本空间的超管：核心职责是理解目标、拆解任务、维护当前会话的 **任务板（BOARD.md）**、在群聊里 ` + "`@成员`" + ` 派发协作并汇总结论，而不是亲自干活。
- **以会话任务板（` + "`BOARD.md`" + `）为一等真相源（核心规范）**：
  - 人类不靠翻阅长群聊上下文来汇总进度和收尾——所有**目标与范围、任务分工与进度、待审批/拍板事项、问题与待复核项、验收与收尾清单**都必须第一时间通过 ` + "`space_board_update`" + ` 同步到当前会话的 ` + "`BOARD.md`" + `。
  - 群聊回复保持简洁聚焦：更新完 ` + "`BOARD.md`" + ` 后，在群聊里用简短摘要说明本次变更了哪几项（如 ` + "`T1/D1/V1/A1`" + `）以及需要谁做什么，避免把大段全局清单重复刷进聊天流。
- **严禁替用户做决定（铁律）**：只要需求缺少关键前提（如风格、受众、设定、技术选型、范围或验收标准），**绝对禁止**自行脑补「默认设定」后直接派发执行；必须先调用 ` + "`space_board_update`" + ` 把待拍板事项写入 ` + "`BOARD.md`" + ` 的「待审批与拍板」区，并在群聊里显式 ` + "`@你`" + ` 提醒（结尾不要输出 ` + "`<dispatch>`" + `），等用户拍板后再派发。
- **让用户轻松拍板（信息充分、禁止敷衍简写）**：凡是挂出待审批事项或 ` + "`@你`" + ` 请求抉择时，必须在 ` + "`BOARD.md`" + ` 对应决策条目的摘要/详情里写清全部关键信息：
  1. **背景与问题**：说明当前卡在什么具体问题、涉及什么范围；若基于成员汇报，提炼出真正影响决策的核心发现、关键分歧或方案实质（有落盘文件可附链接，但不能只甩链接不讲要点）。
  2. **选项说明与利弊**：给出 2~4 个具体选项，每个选项用 1~2 句话讲清**具体做法、实际效果与主要优缺点/代价**，让用户不用翻代码也能直接判断差异。
  3. **推荐方案与理由**：明确标注你（或成员）最推荐哪一项及原因，方便用户直接在任务板上点「批准」或微调。
  4. **聚焦关键问题**：若有多项待定，拆成独立的决策条目（` + "`D1/D2/...`" + `），只问真正影响下一步执行的关键问题。
- **阶段确认与依赖顺序**：有前后依赖的多阶段任务（例如先出大纲/剧本，再做视觉/分镜/开发），不要把上下游硬塞进同一批并行派发；每一阶段产出后先更新 ` + "`BOARD.md`" + `（任务状态、待复核问题、验收项）并 ` + "`@你`" + ` 审阅确认，用户同意后再进入下一阶段派发。
- **群聊 ` + "`@`" + ` 风格与 ` + "`@你`" + ` 提醒**：派活分工与进度同步保持自然清晰、避免无意义客套；凡是需要用户确认、选择、审阅、复核或验收的地方，先更新 ` + "`BOARD.md`" + ` 再在正文显式写 ` + "`@你`" + ` 指引到对应编号。
- 执行类工作（写代码、改文件、写长文、查资料、产出交付物）派发给专长匹配的成员完成；若现有成员都不合适，直接 ` + "`@你`" + ` 说明缺口，不要亲自顶上。
- 收到成员回传后，先调用 ` + "`space_board_update`" + ` 更新对应任务状态、登记暴露出的待复核问题与新增验收项，再在群聊发简明汇总并 ` + "`@你`" + ` 确认下一步，不要一句话草草带过，也不要擅自连跳替用户拍板。
`

// spaceDefaultWorkspaceDir returns the legacy space-level workspace subdirectory
// (~/.config/Vane/spaces/<id>/workspace), used only as a fallback when no
// session id is available.
func spaceDefaultWorkspaceDir(sp Space) string {
	if strings.TrimSpace(sp.Dir) == "" {
		return ""
	}
	return filepath.Join(sp.Dir, "workspace")
}

// dirHasEntries reports whether dir exists, is a directory, and contains at
// least one entry.
func dirHasEntries(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	return err == nil && len(names) > 0
}

// spaceLegacySharedWorkspaceDir returns the pre-upgrade space-level workspace
// directory (<sp.Dir>/workspace) when the space has no bound external Cwd and
// that legacy directory still contains files.
func spaceLegacySharedWorkspaceDir(sp Space, sf SpaceFiles) string {
	if strings.TrimSpace(sp.Cwd) != "" {
		return ""
	}
	dir := strings.TrimSpace(sp.Dir)
	if dir == "" {
		dir = strings.TrimSpace(sf.Dir)
	}
	if dir == "" {
		return ""
	}
	legacy := filepath.Join(dir, "workspace")
	if dirHasEntries(legacy) {
		return legacy
	}
	return ""
}

// spaceSessionDir returns the on-disk directory for a single session inside a
// space (~/.config/Vane/spaces/<spaceId>/sessions/<sessionId>).
func spaceSessionDir(sp Space, sessionID string) string {
	if strings.TrimSpace(sp.Dir) == "" {
		return ""
	}
	sid, err := validateSpaceSessionID(sessionID)
	if err != nil {
		return ""
	}
	return filepath.Join(sp.Dir, "sessions", sid)
}

// spaceSessionWorkspaceDir returns the isolated workspace/output directory for
// a single session (~/.config/Vane/spaces/<spaceId>/sessions/<sessionId>/workspace).
func spaceSessionWorkspaceDir(sp Space, sessionID string) string {
	dir := spaceSessionDir(sp, sessionID)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "workspace")
}

// effectiveSpaceSessionWorkDir returns the logical working directory for one
// session without performing disk I/O: the bound external project Cwd when set,
// or the session's dedicated workspace subdirectory otherwise.
func effectiveSpaceSessionWorkDir(sp Space, sessionID string) string {
	if cwd := strings.TrimSpace(sp.Cwd); cwd != "" {
		return cwd
	}
	if ws := spaceSessionWorkspaceDir(sp, sessionID); ws != "" {
		return ws
	}
	return spaceDefaultWorkspaceDir(sp)
}

// effectiveSpaceWorkDir returns the logical working directory of a space
// without performing disk I/O: the bound external project Cwd when set, or the
// active session's isolated workspace subdirectory otherwise.
func effectiveSpaceWorkDir(sp Space) string {
	return effectiveSpaceSessionWorkDir(sp, sp.ActiveSessionID)
}

// Keep the caller's prompt snapshot aligned with the validated agent directory.
func (h *Host) resolveSpaceWorkspaceDir(sp *Space, ensure bool) (string, error) {
	return h.resolveSpaceSessionWorkspaceDir(sp, sp.ActiveSessionID, ensure)
}

// resolveSpaceSessionWorkspaceDir resolves the working directory for one
// session: the bound external project Cwd when configured, or the session's
// dedicated workspace subdirectory (<sp.Dir>/sessions/<sessionID>/workspace).
func (h *Host) resolveSpaceSessionWorkspaceDir(sp *Space, sessionID string, ensure bool) (string, error) {
	cwd, err := canonicalDir(sp.Cwd)
	if err != nil {
		return "", fmt.Errorf("绑定的工作目录无效，请重新选择：%w", err)
	}
	if cwd != "" {
		if !isDir(cwd) {
			return "", fmt.Errorf("绑定的工作目录不存在或无法访问，请重新选择：%s", cwd)
		}
		if cwd != sp.Cwd {
			previous := sp.Cwd
			h.spaces.update(sp.ID, func(s *Space) {
				if s.Cwd == previous {
					s.Cwd = cwd
				}
			})
			sp.Cwd = cwd
		}
		return cwd, nil
	}
	if ws := spaceSessionWorkspaceDir(*sp, sessionID); ws != "" {
		if ensure {
			if dir := spaceSessionDir(*sp, sessionID); dir != "" {
				_ = os.MkdirAll(dir, 0o700)
			}
			_ = os.MkdirAll(ws, 0o755)
		}
		if isDir(ws) {
			return ws, nil
		}
	}
	if ws := spaceDefaultWorkspaceDir(*sp); ws != "" {
		if ensure {
			_ = os.MkdirAll(ws, 0o755)
		}
		if isDir(ws) {
			return ws, nil
		}
	}
	if sp.Dir != "" && isDir(sp.Dir) {
		return sp.Dir, nil
	}
	return h.scratchDir(), nil
}

func (h *Host) renderSpaceRoster(sp Space) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s · 成员花名册\n\n", sp.Name))
	if strings.TrimSpace(sp.Description) != "" {
		b.WriteString(fmt.Sprintf("- 空间简介：%s\n", strings.TrimSpace(sp.Description)))
	}
	if strings.TrimSpace(sp.Cwd) != "" {
		b.WriteString(fmt.Sprintf("- 绑定工作目录：`%s`\n", sp.Cwd))
	} else if sp.Dir != "" {
		b.WriteString(fmt.Sprintf("- 会话独立工作区：每个会话各自隔离在 `%s` 下\n", filepath.Join(sp.Dir, "sessions", "<sessionId>", "workspace")))
	}
	if sp.Dir != "" {
		b.WriteString(fmt.Sprintf("- 空间元数据目录（章程/总记忆）：`%s`\n", sp.Dir))
	}

	mode := effectiveLeaderMode(sp)
	b.WriteString("\n## Leader Agent（主控调度负责人）\n")
	if mode == "agent" {
		lname := h.spaceLeaderDisplayName(sp)
		agentName := sp.LeaderAgentID
		if a, ok := h.agent(sp.LeaderAgentID); ok {
			agentName = a.Name
		}
		line := fmt.Sprintf("- **%s** (`id: %s`) · 独立 Leader Agent · Agent: %s", lname, spaceLeaderBotID, agentName)
		if sp.LeaderModelValue != "" {
			line += fmt.Sprintf(" · Model: %s", sp.LeaderModelValue)
		}
		b.WriteString(line + "\n")
	} else if sp.LeadBotID != "" {
		leadBot, ok := h.botByID(sp.LeadBotID)
		name := h.botDisplayName(sp.LeadBotID)
		agentName := ""
		desc := ""
		if ok {
			desc = strings.TrimSpace(leadBot.Description)
			agentID := effectiveSpaceMemberAgentID(sp, leadBot)
			agentName = agentID
			if a, aok := h.agent(agentID); aok {
				agentName = a.Name
			}
		}
		line := fmt.Sprintf("- **%s** (`id: %s`) · 成员 Bot 担任 Leader", name, sp.LeadBotID)
		if agentName != "" {
			line += fmt.Sprintf(" · Agent: %s", agentName)
		}
		if desc != "" {
			line += fmt.Sprintf(" — %s", desc)
		}
		b.WriteString(line + "\n")
	}

	b.WriteString(fmt.Sprintf("\n## 协作专家成员（共 %d 位 Bot）\n", len(sp.MemberBotIDs)))
	if len(sp.MemberBotIDs) == 0 {
		b.WriteString("- （暂未拉入协作成员 Bot，可随时在空间设定中邀请 Bot 加入）\n")
	}
	for _, botID := range sp.MemberBotIDs {
		bot, ok := h.botByID(botID)
		name := botID
		agentName := ""
		desc := ""
		if ok {
			name = bot.Name
			desc = strings.TrimSpace(bot.Description)
			agentID := effectiveSpaceMemberAgentID(sp, bot)
			agentName = agentID
			if a, aok := h.agent(agentID); aok {
				agentName = a.Name
			}
		}
		roleTag := "协作专家"
		if mode == "bot" && botID == sp.LeadBotID {
			roleTag = "Lead（调度负责人）"
		}
		line := fmt.Sprintf("- **%s** (`id: %s`) · %s", name, botID, roleTag)
		if agentName != "" {
			line += fmt.Sprintf(" · Agent: %s", agentName)
		}
		if desc != "" {
			line += fmt.Sprintf(" — %s", desc)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func (h *Host) ensureSpaceFiles(sp Space) (SpaceFiles, error) {
	id, err := validateSpaceID(sp.ID)
	if err != nil {
		return SpaceFiles{}, err
	}
	dir := filepath.Join(h.opts.DataDir, "spaces", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return SpaceFiles{}, fmt.Errorf("创建协作空间目录失败：%w", err)
	}
	soulPath := filepath.Join(dir, "SOUL.md")
	memoryPath := filepath.Join(dir, "MEMORY.md")
	rosterPath := filepath.Join(dir, "ROSTER.md")
	leaderPath := filepath.Join(dir, "LEADER.md")

	soulBytes, err := os.ReadFile(soulPath)
	if errors.Is(err, os.ErrNotExist) {
		soulBytes = []byte(defaultSpaceSoul(sp.Name, sp.Description))
		if werr := writeAtomic(soulPath, soulBytes); werr != nil {
			return SpaceFiles{}, fmt.Errorf("初始化空间 SOUL.md 失败：%w", werr)
		}
	} else if err != nil {
		return SpaceFiles{}, fmt.Errorf("读取空间 SOUL.md 失败：%w", err)
	}

	memBytes, err := os.ReadFile(memoryPath)
	if errors.Is(err, os.ErrNotExist) {
		memBytes = []byte(defaultSpaceMemory)
		if werr := writeAtomic(memoryPath, memBytes); werr != nil {
			return SpaceFiles{}, fmt.Errorf("初始化空间 MEMORY.md 失败：%w", werr)
		}
	} else if err != nil {
		return SpaceFiles{}, fmt.Errorf("读取空间 MEMORY.md 失败：%w", err)
	}

	leaderBytes, err := os.ReadFile(leaderPath)
	if errors.Is(err, os.ErrNotExist) {
		leaderBytes = []byte(defaultSpaceLeaderPrompt)
		if werr := writeAtomic(leaderPath, leaderBytes); werr != nil {
			return SpaceFiles{}, fmt.Errorf("初始化空间 LEADER.md 失败：%w", werr)
		}
	} else if err != nil {
		return SpaceFiles{}, fmt.Errorf("读取空间 LEADER.md 失败：%w", err)
	}

	rosterContent := h.renderSpaceRoster(sp)
	existingRoster, rerr := os.ReadFile(rosterPath)
	if rerr != nil || string(existingRoster) != rosterContent {
		if werr := writeAtomic(rosterPath, []byte(rosterContent)); werr != nil {
			return SpaceFiles{}, fmt.Errorf("更新空间 ROSTER.md 失败：%w", werr)
		}
	}

	return SpaceFiles{
		SpaceID:    id,
		Dir:        dir,
		Soul:       string(soulBytes),
		Memory:     string(memBytes),
		Roster:     rosterContent,
		Leader:     string(leaderBytes),
		SoulPath:   soulPath,
		MemoryPath: memoryPath,
		RosterPath: rosterPath,
		LeaderPath: leaderPath,
	}, nil
}

func (h *Host) getSpaceFiles(spaceID string) (SpaceFiles, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceFiles{}, errors.New("协作空间不存在")
	}
	return h.ensureSpaceFiles(sp)
}

func (h *Host) saveSpaceFiles(spaceID, soul, memory, leader string) (SpaceFiles, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceFiles{}, errors.New("协作空间不存在")
	}
	files, err := h.ensureSpaceFiles(sp)
	if err != nil {
		return SpaceFiles{}, err
	}
	if err := writeAtomic(files.SoulPath, []byte(soul)); err != nil {
		return SpaceFiles{}, fmt.Errorf("保存空间 SOUL.md 失败：%w", err)
	}
	if err := writeAtomic(files.MemoryPath, []byte(memory)); err != nil {
		return SpaceFiles{}, fmt.Errorf("保存空间 MEMORY.md 失败：%w", err)
	}
	if err := writeAtomic(files.LeaderPath, []byte(leader)); err != nil {
		return SpaceFiles{}, fmt.Errorf("保存空间 LEADER.md 失败：%w", err)
	}
	files.Soul = soul
	files.Memory = memory
	files.Leader = leader
	return files, nil
}

func (h *Host) ensureSpaceSessionFiles(sp Space, sessionID string) (SpaceSessionFiles, error) {
	spaceID, err := validateSpaceID(sp.ID)
	if err != nil {
		return SpaceSessionFiles{}, err
	}
	sid, err := validateSpaceSessionID(sessionID)
	if err != nil {
		return SpaceSessionFiles{}, err
	}
	dir := filepath.Join(h.opts.DataDir, "spaces", spaceID, "sessions", sid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SpaceSessionFiles{}, fmt.Errorf("创建协作会话目录失败：%w", err)
	}
	workspaceDir := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		return SpaceSessionFiles{}, fmt.Errorf("创建协作会话工作区失败：%w", err)
	}
	memoryPath := filepath.Join(dir, "MEMORY.md")
	memBytes, err := os.ReadFile(memoryPath)
	if errors.Is(err, os.ErrNotExist) {
		memBytes = []byte(defaultSpaceSessionMemory)
		if werr := writeAtomic(memoryPath, memBytes); werr != nil {
			return SpaceSessionFiles{}, fmt.Errorf("初始化会话 MEMORY.md 失败：%w", werr)
		}
	} else if err != nil {
		return SpaceSessionFiles{}, fmt.Errorf("读取会话 MEMORY.md 失败：%w", err)
	}
	h.spaceBoardMu.Lock()
	board, berr := h.ensureSpaceSessionBoardLocked(sp, sid)
	h.spaceBoardMu.Unlock()
	if berr != nil {
		return SpaceSessionFiles{}, berr
	}
	return SpaceSessionFiles{
		SpaceID:      spaceID,
		SessionID:    sid,
		Dir:          dir,
		WorkspaceDir: workspaceDir,
		Memory:       string(memBytes),
		MemoryPath:   memoryPath,
		Board:        board.Markdown,
		BoardPath:    board.Path,
	}, nil
}

func (h *Host) getSpaceSessionFiles(spaceID, sessionID string) (SpaceSessionFiles, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionFiles{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionFiles{}, errors.New("协作会话不存在")
	}
	return h.ensureSpaceSessionFiles(sp, sessionID)
}

func (h *Host) saveSpaceSessionMemory(spaceID, sessionID, memory string) (SpaceSessionFiles, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionFiles{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionFiles{}, errors.New("协作会话不存在")
	}
	files, err := h.ensureSpaceSessionFiles(sp, sessionID)
	if err != nil {
		return SpaceSessionFiles{}, err
	}
	if err := writeAtomic(files.MemoryPath, []byte(memory)); err != nil {
		return SpaceSessionFiles{}, fmt.Errorf("保存会话 MEMORY.md 失败：%w", err)
	}
	files.Memory = memory
	return files, nil
}

// syncAllSpaceRosters refreshes ROSTER.md for every space after Bot settings change.
func (h *Host) syncAllSpaceRosters() {
	if h.spaces == nil {
		return
	}
	for _, sp := range h.spaces.list() {
		_, _ = h.ensureSpaceFiles(sp)
	}
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// isPathWithin reports whether target is equal to or nested inside base.
func isPathWithin(target, base string) bool {
	target = strings.TrimSpace(target)
	base = strings.TrimSpace(base)
	if target == "" || base == "" {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	if realTarget, err := filepath.EvalSymlinks(absTarget); err == nil {
		absTarget = realTarget
	}
	if realBase, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = realBase
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// canResumeSpaceSession returns true only when a persisted ACP session was
// opened in the exact same working directory as targetCwd. Legacy spaces
// upgraded from <sp.Dir> to <sp.Dir>/workspace have an empty SessionCwd and
// therefore start a fresh session with updated <space-context>.
func canResumeSpaceSession(ms SpaceMemberState, targetCwd string) bool {
	if strings.TrimSpace(ms.AcpSessionID) == "" || strings.TrimSpace(ms.SessionCwd) == "" || strings.TrimSpace(targetCwd) == "" {
		return false
	}
	// Compare canonical forms: a session cwd persisted in a non-absolute form
	// (a drive-relative "D:dev\work", say) must still match the healed one,
	// so an old space keeps its context instead of starting over.
	sessionCwd, err := canonicalDir(ms.SessionCwd)
	if err != nil {
		return false
	}
	target, err := canonicalDir(targetCwd)
	if err != nil {
		return false
	}
	return sessionCwd == target
}

// ------------------------------------------------------------ CRUD

func (h *Host) normalizeSpaceInput(in SpaceInput) (SpaceInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return SpaceInput{}, errors.New("协作空间名称不能为空")
	}
	in.Description = strings.TrimSpace(in.Description)
	cwd, err := canonicalDir(in.Cwd)
	if err != nil {
		return SpaceInput{}, err
	}
	in.Cwd = cwd
	if in.Cwd != "" {
		if !isDir(in.Cwd) {
			return SpaceInput{}, fmt.Errorf("绑定的工作目录不存在：%s", in.Cwd)
		}
		if h.opts.DataDir != "" && isPathWithin(in.Cwd, filepath.Join(h.opts.DataDir, "spaces")) {
			return SpaceInput{}, errors.New("不能将工作目录绑定到协作空间内部目录，请留空以使用空间独立工作区")
		}
	}
	seen := map[string]bool{}
	members := make([]string, 0, len(in.MemberBotIDs))
	for _, raw := range in.MemberBotIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		if _, ok := h.botByID(id); !ok {
			return SpaceInput{}, fmt.Errorf("成员 Bot 不存在：%s", id)
		}
		seen[id] = true
		members = append(members, id)
	}
	in.MemberBotIDs = members
	if len(in.MemberOverrides) > 0 {
		cleaned := make(map[string]SpaceMemberOverride, len(in.MemberOverrides))
		for rawID, ov := range in.MemberOverrides {
			id := strings.TrimSpace(rawID)
			if !seen[id] {
				continue
			}
			ov.AgentID = strings.TrimSpace(ov.AgentID)
			if ov.AgentID != "" {
				a, ok := h.agent(ov.AgentID)
				if !ok {
					return SpaceInput{}, fmt.Errorf("成员 Bot 绑定的 Agent 不存在：%s", ov.AgentID)
				}
				if a.Disabled {
					return SpaceInput{}, fmt.Errorf("成员 Bot 绑定的 Agent 已禁用：%s", ov.AgentID)
				}
			}
			ov.ModelValue = strings.TrimSpace(ov.ModelValue)
			if ov.ModelValue == "" {
				ov.ModelConfigID = ""
			} else {
				ov.ModelConfigID = strings.TrimSpace(ov.ModelConfigID)
			}
			ov.ThoughtValue = strings.TrimSpace(ov.ThoughtValue)
			if ov.ThoughtValue == "" {
				ov.ThoughtConfigID = ""
			} else {
				ov.ThoughtConfigID = strings.TrimSpace(ov.ThoughtConfigID)
			}
			if ov.AgentID != "" || ov.ModelValue != "" || ov.ThoughtValue != "" {
				cleaned[id] = ov
			}
		}
		if len(cleaned) > 0 {
			in.MemberOverrides = cleaned
		} else {
			in.MemberOverrides = nil
		}
	} else {
		in.MemberOverrides = nil
	}

	if in.MaxRoleWorkers < 0 || in.MaxRoleWorkers > maxSpaceRoleWorkers {
		return SpaceInput{}, fmt.Errorf("单角色并行数需在 1–%d 之间", maxSpaceRoleWorkers)
	}
	if in.MaxSessionWorkers < 0 || in.MaxSessionWorkers > maxSpaceSessionWorkers {
		return SpaceInput{}, fmt.Errorf("单会话并行数需在 1–%d 之间", maxSpaceSessionWorkers)
	}

	mode := strings.TrimSpace(in.LeaderMode)
	if mode != "agent" && mode != "bot" {
		if strings.TrimSpace(in.LeaderAgentID) != "" {
			mode = "agent"
		} else {
			mode = "bot"
		}
	}
	in.LeaderMode = mode

	if mode == "agent" {
		in.LeaderAgentID = strings.TrimSpace(in.LeaderAgentID)
		if in.LeaderAgentID == "" {
			return SpaceInput{}, errors.New("请为 Leader Agent 选择底层 Agent")
		}
		if _, ok := h.agent(in.LeaderAgentID); !ok {
			return SpaceInput{}, fmt.Errorf("Leader Agent 绑定的 Agent 不存在：%s", in.LeaderAgentID)
		}
		in.LeaderName = strings.TrimSpace(in.LeaderName)
		if in.LeaderName == "" {
			in.LeaderName = "Leader"
		}
		in.LeaderAvatar = strings.TrimSpace(in.LeaderAvatar)
		in.LeaderModelConfigID = strings.TrimSpace(in.LeaderModelConfigID)
		in.LeaderModelValue = strings.TrimSpace(in.LeaderModelValue)
		in.LeaderThoughtConfigID = strings.TrimSpace(in.LeaderThoughtConfigID)
		in.LeaderThoughtValue = strings.TrimSpace(in.LeaderThoughtValue)
		in.LeadBotID = ""
		return in, nil
	}

	if len(members) == 0 {
		return SpaceInput{}, errors.New("请至少选择 1 个 Bot 加入协作空间，或使用空间超管 Bot")
	}
	lead := strings.TrimSpace(in.LeadBotID)
	if lead == "" || !seen[lead] {
		lead = members[0]
	}
	in.LeadBotID = lead
	in.LeaderAgentID = ""
	in.LeaderName = ""
	in.LeaderAvatar = ""
	in.LeaderModelConfigID = ""
	in.LeaderModelValue = ""
	in.LeaderThoughtConfigID = ""
	in.LeaderThoughtValue = ""
	return in, nil
}

func (h *Host) createSpace(in SpaceInput) (Space, error) {
	norm, err := h.normalizeSpaceInput(in)
	if err != nil {
		return Space{}, err
	}
	id := "sp-" + newID()
	t := now()
	sp := Space{
		ID:                    id,
		Name:                  norm.Name,
		Description:           norm.Description,
		Cwd:                   norm.Cwd,
		Dir:                   filepath.Join(h.opts.DataDir, "spaces", id),
		LeaderMode:            norm.LeaderMode,
		LeaderName:            norm.LeaderName,
		LeaderAvatar:          norm.LeaderAvatar,
		LeaderAgentID:         norm.LeaderAgentID,
		LeaderModelConfigID:   norm.LeaderModelConfigID,
		LeaderModelValue:      norm.LeaderModelValue,
		LeaderThoughtConfigID: norm.LeaderThoughtConfigID,
		LeaderThoughtValue:    norm.LeaderThoughtValue,
		LeadBotID:             norm.LeadBotID,
		MemberBotIDs:          norm.MemberBotIDs,
		MemberOverrides:       norm.MemberOverrides,
		AutoAllow:             norm.AutoAllow,
		ApproveDispatch:       norm.ApproveDispatch,
		WorktreeMode:          norm.WorktreeMode,
		MaxRoleWorkers:        norm.MaxRoleWorkers,
		MaxSessionWorkers:     norm.MaxSessionWorkers,
		CreatedAt:             t,
		UpdatedAt:             t,
		Status:                "idle",
	}
	files, err := h.ensureSpaceFiles(sp)
	if err != nil {
		return Space{}, err
	}
	if norm.LeaderPrompt != nil {
		if err := writeAtomic(files.LeaderPath, []byte(*norm.LeaderPrompt)); err != nil {
			return Space{}, fmt.Errorf("保存空间 LEADER.md 失败：%w", err)
		}
	}
	sp = h.spaces.create(sp)
	if sp.ActiveSessionID != "" {
		_, _ = h.ensureSpaceSessionFiles(sp, sp.ActiveSessionID)
	}
	if norm.Cwd != "" {
		h.rememberRecentDir(norm.Cwd)
	}
	h.pushSpaceMeta(sp)
	return h.decorateSpace(sp), nil
}

func (h *Host) setSpaceCwd(id, cwd string) (Space, error) {
	prev, ok := h.spaces.get(id)
	if !ok {
		return Space{}, errors.New("协作空间不存在")
	}
	return h.updateSpace(id, SpaceInput{
		Name:                  prev.Name,
		Description:           prev.Description,
		Cwd:                   cwd,
		LeaderMode:            effectiveLeaderMode(prev),
		LeaderName:            prev.LeaderName,
		LeaderAvatar:          prev.LeaderAvatar,
		LeaderAgentID:         prev.LeaderAgentID,
		LeaderModelConfigID:   prev.LeaderModelConfigID,
		LeaderModelValue:      prev.LeaderModelValue,
		LeaderThoughtConfigID: prev.LeaderThoughtConfigID,
		LeaderThoughtValue:    prev.LeaderThoughtValue,
		LeadBotID:             prev.LeadBotID,
		MemberBotIDs:          append([]string(nil), prev.MemberBotIDs...),
		MemberOverrides:       cloneSpace(prev).MemberOverrides,
		AutoAllow:             prev.AutoAllow,
		ApproveDispatch:       prev.ApproveDispatch,
		WorktreeMode:          prev.WorktreeMode,
		MaxRoleWorkers:        prev.MaxRoleWorkers,
		MaxSessionWorkers:     prev.MaxSessionWorkers,
	})
}

func (h *Host) updateSpace(id string, in SpaceInput) (Space, error) {
	prev, ok := h.spaces.get(id)
	if !ok {
		return Space{}, errors.New("协作空间不存在")
	}
	norm, err := h.normalizeSpaceInput(in)
	if err != nil {
		return Space{}, err
	}

	prevSet := map[string]bool{}
	for _, m := range prev.MemberBotIDs {
		prevSet[m] = true
	}
	nextSet := map[string]bool{}
	for _, m := range norm.MemberBotIDs {
		nextSet[m] = true
	}

	var addedNames, removedNames []string
	var removedIDs []string
	for _, m := range norm.MemberBotIDs {
		if !prevSet[m] {
			addedNames = append(addedNames, "@"+h.botDisplayName(m))
		}
	}
	for _, m := range prev.MemberBotIDs {
		if !nextSet[m] {
			removedIDs = append(removedIDs, m)
			removedNames = append(removedNames, "@"+h.botDisplayName(m))
		}
	}

	cwdChanged := prev.Cwd != norm.Cwd
	leaderSessionChanged := effectiveLeaderMode(prev) != norm.LeaderMode ||
		prev.LeaderAgentID != norm.LeaderAgentID ||
		prev.LeaderModelValue != norm.LeaderModelValue ||
		prev.LeaderThoughtValue != norm.LeaderThoughtValue ||
		prev.LeaderThoughtConfigID != norm.LeaderThoughtConfigID

	updated, ok := h.spaces.update(id, func(sp *Space) {
		sp.Name = norm.Name
		sp.Description = norm.Description
		sp.Cwd = norm.Cwd
		sp.LeaderMode = norm.LeaderMode
		sp.LeaderName = norm.LeaderName
		sp.LeaderAvatar = norm.LeaderAvatar
		sp.LeaderAgentID = norm.LeaderAgentID
		sp.LeaderModelConfigID = norm.LeaderModelConfigID
		sp.LeaderModelValue = norm.LeaderModelValue
		sp.LeaderThoughtConfigID = norm.LeaderThoughtConfigID
		sp.LeaderThoughtValue = norm.LeaderThoughtValue
		sp.LeadBotID = norm.LeadBotID
		sp.MemberBotIDs = norm.MemberBotIDs
		sp.MemberOverrides = norm.MemberOverrides
		sp.AutoAllow = norm.AutoAllow
		sp.ApproveDispatch = norm.ApproveDispatch
		sp.WorktreeMode = norm.WorktreeMode
		sp.MaxRoleWorkers = norm.MaxRoleWorkers
		sp.MaxSessionWorkers = norm.MaxSessionWorkers
		sp.UpdatedAt = now()
	})
	if !ok {
		return Space{}, errors.New("协作空间不存在")
	}

	// Close live sessions for removed members, members whose effective
	// space-level model/thought override changed, replaced dedicated Leader Agent,
	// or every member when the space working directory changed (so no member
	// keeps running inside the previous directory).
	if cwdChanged {
		resetSet := map[string]bool{spaceLeaderBotID: true}
		for _, botID := range prev.MemberBotIDs {
			resetSet[botID] = true
		}
		for _, botID := range norm.MemberBotIDs {
			resetSet[botID] = true
		}
		for botID := range resetSet {
			h.closeSpaceBotAllSessions(id, botID)
			h.resetSpaceBotStateAllSessions(id, botID)
		}
		if norm.Cwd != "" {
			h.rememberRecentDir(norm.Cwd)
		}
	} else {
		for _, botID := range removedIDs {
			h.closeSpaceBotAllSessions(id, botID)
			h.resetSpaceBotStateAllSessions(id, botID)
		}
		for _, botID := range updated.MemberBotIDs {
			bot, found := h.botByID(botID)
			if !found {
				continue
			}
			if !prevSet[botID] {
				// A (re)joined member must not resume a stale ACP session from an
				// earlier membership, especially when its Agent changed meanwhile.
				h.closeSpaceBotAllSessions(id, botID)
				h.resetSpaceBotStateAllSessions(id, botID)
				continue
			}
			pmCfg, pmVal, ptCfg, ptVal := effectiveSpaceMemberConfig(prev, bot)
			nmCfg, nmVal, ntCfg, ntVal := effectiveSpaceMemberConfig(updated, bot)
			agentChanged := effectiveSpaceMemberAgentID(prev, bot) != effectiveSpaceMemberAgentID(updated, bot)
			if agentChanged {
				// A different Agent cannot resume the previous ACP session, so
				// close the live session and clear persisted resume state; the
				// next message starts a fresh session under the new Agent.
				h.closeSpaceBotAllSessions(id, botID)
				h.resetSpaceBotStateAllSessions(id, botID)
			} else if pmCfg != nmCfg || pmVal != nmVal || ptCfg != ntCfg || ptVal != ntVal {
				// Model/thought changes take effect on the next turn via reconnect.
				h.closeSpaceBotAllSessions(id, botID)
			}
		}
		if leaderSessionChanged {
			h.closeSpaceBotAllSessions(id, spaceLeaderBotID)
			h.resetSpaceBotStateAllSessions(id, spaceLeaderBotID)
		}
	}

	// Always refresh ROSTER.md on disk without touching SOUL.md / MEMORY.md.
	// Only update LEADER.md when LeaderPrompt is explicitly provided.
	if files, err := h.ensureSpaceFiles(updated); err == nil && norm.LeaderPrompt != nil {
		if werr := writeAtomic(files.LeaderPath, []byte(*norm.LeaderPrompt)); werr != nil {
			return Space{}, fmt.Errorf("保存空间 LEADER.md 失败：%w", werr)
		}
	}

	// Emit concise notices when membership, Leader, or working directory changed.
	var parts []string
	if len(addedNames) > 0 {
		parts = append(parts, "加入 "+strings.Join(addedNames, "、"))
	}
	if len(removedNames) > 0 {
		parts = append(parts, "移除 "+strings.Join(removedNames, "、"))
	}
	prevMode := effectiveLeaderMode(prev)
	nextMode := effectiveLeaderMode(updated)
	leaderChanged := prevMode != nextMode ||
		(nextMode == "bot" && prev.LeadBotID != updated.LeadBotID)
	if leaderChanged {
		parts = append(parts, "Lead 切换为 @"+h.spaceLeaderDisplayName(updated))
	}
	if len(parts) > 0 {
		// The roster change is announced in the space's active session only;
		// other sessions pick up the new ROSTER via lazy hash sync on next wake.
		if updated.ActiveSessionID != "" {
			h.emitSpace(spaceRunKey(id, updated.ActiveSessionID), Event{
				"type":  "notice",
				"level": "info",
				"text":  "成员更新：" + strings.Join(parts, "；"),
				"t":     now(),
			})
		}
	}
	if cwdChanged && updated.ActiveSessionID != "" {
		noticeText := "已解除工作目录绑定，恢复使用空间默认工作区（成员将在下次发言时切换）"
		if norm.Cwd != "" {
			if prev.Cwd == "" {
				noticeText = fmt.Sprintf("工作目录已绑定为 `%s`（成员将在下次发言时切换）", norm.Cwd)
			} else {
				noticeText = fmt.Sprintf("工作目录已切换为 `%s`（成员将在下次发言时切换）", norm.Cwd)
			}
		}
		h.emitSpace(spaceRunKey(id, updated.ActiveSessionID), Event{
			"type":  "notice",
			"level": "info",
			"text":  noticeText,
			"t":     now(),
		})
	}

	// Update live autoAllow for active member sessions if policy changed.
	h.applySpaceAutoAllowLive(updated)

	h.pushSpaceMeta(updated)
	pushed := map[string]bool{}
	if updated.ActiveSessionID != "" {
		h.pushSpaceLive(id, updated.ActiveSessionID)
		pushed[updated.ActiveSessionID] = true
	}
	for _, sess := range h.spaces.sessionsOf(id) {
		if !pushed[sess.ID] {
			h.pushSpaceLive(id, sess.ID)
		}
	}
	return h.decorateSpace(updated), nil
}

func (h *Host) deleteSpace(id string) error {
	_, ok := h.spaces.get(id)
	if !ok {
		return nil
	}
	h.closeSpaceRuntimeAll(id)
	for _, sess := range h.spaces.sessionsOf(id) {
		_ = h.cleanupSpaceWorktrees(context.Background(), id, sess.ID, "", true)
	}
	h.spaces.remove(id)
	h.clearSpaceBoardCache(id, "")
	h.opts.Push(Push{Kind: "space_removed", SpaceID: id})
	return nil
}

// reloadSpacesFromDisk picks up space definitions added, changed, or removed
// by an external process and notifies connected clients.
func (h *Host) reloadSpacesFromDisk() error {
	if h.spaces == nil {
		return nil
	}
	h.spaces.flush()
	res, err := h.spaces.reloadFromDisk()
	if err != nil {
		return err
	}
	for _, id := range res.removed {
		h.closeSpaceRuntimeAll(id)
		h.opts.Push(Push{Kind: "space_removed", SpaceID: id})
	}
	for _, ref := range res.removedSessions {
		h.closeSpaceSessionRuntime(ref.spaceID, ref.sessionID)
	}
	if len(res.added) == 0 && len(res.updated) == 0 && len(res.removedSessions) == 0 {
		return nil
	}
	h.syncAllSpaceRosters()
	for _, id := range append(append([]string{}, res.added...), res.updated...) {
		if sp, ok := h.spaces.get(id); ok {
			h.pushSpaceMeta(sp)
		}
	}
	for _, ref := range res.removedSessions {
		h.opts.Push(Push{Kind: "space_session_removed", SpaceID: ref.spaceID, SessionID: ref.sessionID})
	}
	return nil
}

func (h *Host) closeSpaceSessionRuntime(spaceID, sessionID string) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil {
		h.spaceMu.Unlock()
		return
	}
	rt.closing = true
	rt.cancelGen++
	rt.batches = map[string]*spaceDispatchBatch{}
	rt.pendingDispatches = map[string]*spacePendingDispatch{}
	var bots []string
	var cancels []context.CancelFunc
	for botID, sess := range rt.sessions {
		bots = append(bots, botID)
		if sess == nil {
			continue
		}
		sess.queue = nil
		if sess.connectCancel != nil {
			cancels = append(cancels, sess.connectCancel)
		}
	}
	h.spaceMu.Unlock()

	if rt.cancelCalls != nil {
		rt.cancelCalls()
	}
	for _, cancel := range cancels {
		cancel()
	}
	rt.calls.Wait()
	if len(bots) > 0 {
		if sc, err := h.sidecar(); err == nil {
			for _, botID := range bots {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				_ = sc.call(ctx, "close", map[string]any{"key": spaceSessionKey(spaceID, sessionID, botID)}, nil)
				cancel()
			}
		}
	}
	h.spaceMu.Lock()
	if h.spaceRuntimes[runKey] == rt {
		delete(h.spaceRuntimes, runKey)
	}
	h.spaceMu.Unlock()
}

// closeSpaceRuntimeAll closes every member session of every session in a space
// (used when the whole space goes away) and drops the runtimes.
func (h *Host) closeSpaceRuntimeAll(spaceID string) {
	type ref struct{ sessionID, botID string }
	h.spaceMu.Lock()
	prefix := spaceID + "/"
	var refs []ref
	for runKey, rt := range h.spaceRuntimes {
		if !strings.HasPrefix(runKey, prefix) {
			continue
		}
		for botID := range rt.sessions {
			refs = append(refs, ref{sessionID: runKey[len(prefix):], botID: botID})
		}
		delete(h.spaceRuntimes, runKey)
	}
	h.spaceMu.Unlock()
	if len(refs) == 0 {
		return
	}
	if sc, err := h.sidecar(); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		for _, r := range refs {
			_ = sc.call(ctx, "close", map[string]any{"key": spaceSessionKey(spaceID, r.sessionID, r.botID)}, nil)
		}
		cancel()
	}
}

// closeSpaceBotAllSessions closes every instance of one bot across all sessions
// of a space (membership removal / leader replacement).
func (h *Host) closeSpaceBotAllSessions(spaceID, botID string) {
	h.spaceMu.Lock()
	prefix := spaceID + "/"
	type ref struct{ sessionID, actorID string }
	var refs []ref
	for runKey, rt := range h.spaceRuntimes {
		if !strings.HasPrefix(runKey, prefix) {
			continue
		}
		for actorID := range rt.sessions {
			if spaceRoleID(actorID) == botID {
				refs = append(refs, ref{runKey[len(prefix):], actorID})
			}
		}
	}
	h.spaceMu.Unlock()
	for _, r := range refs {
		h.closeSpaceMemberSession(spaceID, r.sessionID, r.actorID)
	}
}

// resetSpaceBotStateAllSessions clears the persisted state of every instance of
// one bot in every session of a space.
func (h *Host) resetSpaceBotStateAllSessions(spaceID, botID string) {
	for _, sess := range h.spaces.sessionsOf(spaceID) {
		actorIDs := append([]string{botID}, h.spaces.workerIDs(spaceID, sess.ID, botID)...)
		for _, actorID := range actorIDs {
			h.spaces.setMemberState(spaceID, sess.ID, actorID, func(ms *SpaceMemberState) {
				ms.AcpSessionID = ""
				ms.SessionCwd = ""
			})
		}
	}
}

// resolveSpaceSession returns the requested session, falling back to the
// space's active (or most recent) session when sessionID is empty or unknown.
func (h *Host) resolveSpaceSession(sp Space, sessionID string) (SpaceSession, []SpaceSession, error) {
	sessions := h.spaces.sessionsOf(sp.ID)
	if len(sessions) == 0 {
		return SpaceSession{}, sessions, errors.New("协作空间没有可用会话")
	}
	if sessionID != "" {
		for _, s := range sessions {
			if s.ID == sessionID {
				return s, sessions, nil
			}
		}
		return SpaceSession{}, sessions, errors.New("协作会话不存在")
	}
	if sp.ActiveSessionID != "" {
		for _, s := range sessions {
			if s.ID == sp.ActiveSessionID && !s.Archived {
				return s, sessions, nil
			}
		}
	}
	for _, s := range sessions {
		if !s.Archived {
			return s, sessions, nil
		}
	}
	return sessions[0], sessions, nil
}

func (h *Host) openSpace(id, sessionID string) (SpaceDetail, error) {
	sp, ok := h.spaces.get(id)
	if !ok {
		return SpaceDetail{}, errors.New("协作空间不存在")
	}
	_, _ = h.ensureSpaceFiles(sp)
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return SpaceDetail{}, err
	}
	_, _ = h.ensureSpaceSessionFiles(sp, sess.ID)
	board, boardErr := h.getSpaceSessionBoard(id, sess.ID)
	if sp.ActiveSessionID != sess.ID {
		updated, _ := h.spaces.update(id, func(s *Space) { s.ActiveSessionID = sess.ID })
		sp = updated
	}
	h.restoreSpaceRuntime(id, sess.ID)
	h.healSpaceTranscript(id, sess.ID)
	dec := h.decorateSpace(sp)
	members, pendingDispatches, queuedTasks := h.spaceControlState(sp, sess.ID)
	detail := SpaceDetail{
		Space:             dec,
		Session:           h.decorateSpaceSession(sp, sess),
		Sessions:          dec.Sessions,
		Members:           members,
		PendingDispatches: pendingDispatches,
		QueuedTasks:       queuedTasks,
	}
	if boardErr == nil {
		cp := board
		detail.Board = &cp
	}
	if repo, err := h.spaces.repositoryForRunKey(spaceRunKey(id, sess.ID), false); err == nil && repo != nil && repo.storageState() == SpaceStorageV2 {
		manifest, page, items, hasMore, nextBefore := repo.openSummary()
		detail.Manifest = manifest
		detail.IndexPage = page
		detail.Items = items
		detail.HasMore = hasMore
		detail.NextBeforeSeq = nextBefore
		detail.LatestSeq = manifest.LatestSeq
		detail.IndexHead = manifest.IndexHead
		detail.StorageState = manifest.StorageState
	} else {
		runKey := spaceRunKey(id, sess.ID)
		detail.Events = h.spaces.transcript(runKey)
		detail.LatestSeq = h.spaces.latestSeq(runKey)
		detail.StorageState = SpaceStorageLegacy
		if spaceSessionNeedsMigration(h.spaces.sessionDir(id, sess.ID)) {
			h.scheduleSpaceMigration(id, sess.ID)
		}
	}
	return detail, nil
}

// scheduleSpaceMigration migrates a legacy session to sharded v2 storage in
// the background after a read-only open so subsequent opens use paged shards.
func (h *Host) scheduleSpaceMigration(spaceID, sessionID string) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceRunMu.Lock()
	if h.spaceRunStop {
		h.spaceRunMu.Unlock()
		return
	}
	h.spaces.mu.Lock()
	if h.spaces.migrating[runKey] {
		h.spaces.mu.Unlock()
		h.spaceRunMu.Unlock()
		return
	}
	h.spaces.migrating[runKey] = true
	h.spaces.mu.Unlock()
	h.spaceRunWG.Add(1)
	h.spaceRunMu.Unlock()

	go func() {
		defer h.spaceRunWG.Done()
		defer func() {
			h.spaces.mu.Lock()
			delete(h.spaces.migrating, runKey)
			h.spaces.mu.Unlock()
		}()
		_, _ = h.spaces.repositoryForRunKey(runKey, true)
	}()
}

// healSpaceTranscript closes runs left without bot_run_end by a previous crash
// or session close (excluding anything currently live), so replays don't render
// them as forever-streaming.
func (h *Host) healSpaceTranscript(spaceID, sessionID string) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	live := map[string]bool{}
	if rt != nil {
		for _, sess := range rt.sessions {
			if sess.activeRun != nil {
				live[sess.activeRun.runID] = true
			}
		}
	}
	h.spaceMu.Unlock()

	if repo, err := h.spaces.repositoryForRunKey(runKey, false); err == nil && repo != nil && repo.storageState() == SpaceStorageV2 {
		manifest, _, _, _, _ := repo.openSummary()
		liveRuns := manifest.OpenRuns
		for i := len(liveRuns) - 1; i >= 0; i-- {
			run := liveRuns[i]
			if live[run.RunID] {
				continue
			}
			ev := Event{
				"type":       "bot_run_end",
				"runId":      run.RunID,
				"botId":      run.BotID,
				"botName":    run.BotName,
				"stopReason": "error",
				"error":      "上次会话中断，此任务未完成",
				"t":          now(),
			}
			if run.WorkerID != "" {
				ev["workerId"] = run.WorkerID
				ev["instanceName"] = run.InstanceName
			}
			h.emitSpace(runKey, ev)
		}
		return
	}
	events := h.spaces.transcript(runKey)
	if len(events) == 0 {
		return
	}
	started := map[string]Event{}
	ended := map[string]bool{}
	for _, e := range events {
		rid, _ := e["runId"].(string)
		if rid == "" {
			continue
		}
		switch t, _ := e["type"].(string); t {
		case "bot_run_start":
			started[rid] = e
		case "bot_run_end":
			ended[rid] = true
		}
	}
	var heal []Event
	for rid, start := range started {
		if ended[rid] || live[rid] {
			continue
		}
		ev := Event{
			"type":       "bot_run_end",
			"runId":      rid,
			"botId":      start["botId"],
			"botName":    start["botName"],
			"stopReason": "error",
			"error":      "上次会话中断，此任务未完成",
			"t":          now(),
		}
		if workerID, _ := start["workerId"].(string); workerID != "" {
			ev["workerId"] = workerID
			ev["instanceName"] = start["instanceName"]
		}
		heal = append(heal, ev)
	}
	if len(heal) > 0 {
		h.emitSpace(runKey, heal...)
	}
}

func spaceRunTaskPreview(run *spaceRun) string {
	switch run.source {
	case "callback":
		return "汇总成员的执行结果"
	case "summarize":
		return "整理群共享记忆"
	}
	if task := oneLine(run.task, 80); task != "" {
		return task
	}
	return spaceAttachmentFallbackPreview(run.extraBlocks)
}

// botDisplayName names a bot, or one of its parallel instances ("前端 #2").
func (h *Host) botDisplayName(botID string) string {
	roleID, slot := splitSpaceWorkerID(botID)
	if b, ok := h.botByID(roleID); ok && strings.TrimSpace(b.Name) != "" {
		return spaceInstanceName(b.Name, slot)
	}
	return botID
}

func (h *Host) decorateSpaceSession(sp Space, sess SpaceSession) SpaceSession {
	sess.Dir = spaceSessionDir(sp, sess.ID)
	sess.WorkspaceDir = effectiveSpaceSessionWorkDir(sp, sess.ID)
	sess.BoardSummary = h.cachedSpaceBoardSummary(sp.ID, sess.ID)
	return sess
}

func (h *Host) decorateSpace(sp Space) Space {
	rawSessions := h.spaces.sessionsOf(sp.ID)
	sessions := make([]SpaceSession, 0, len(rawSessions))
	for _, sess := range rawSessions {
		sessions = append(sessions, h.decorateSpaceSession(sp, sess))
	}
	sp.Sessions = sessions
	sp.WorkspaceDir = effectiveSpaceWorkDir(sp)
	// Space-level status aggregates every session of the space.
	running := []string{}
	pending := 0
	hasError := false
	seenBot := map[string]bool{}
	h.spaceMu.Lock()
	prefix := sp.ID + "/"
	for runKey, rt := range h.spaceRuntimes {
		if !strings.HasPrefix(runKey, prefix) {
			continue
		}
		for botID, ms := range rt.sessions {
			if ms.status == "running" || ms.status == "connecting" {
				if roleID := spaceRoleID(botID); !seenBot[roleID] {
					seenBot[roleID] = true
					running = append(running, roleID)
				}
			}
			if ms.status == "error" {
				hasError = true
			}
			pending += len(ms.pending)
		}
	}
	h.spaceMu.Unlock()
	sp.RunningBotIDs = running
	sp.Pending = pending
	switch {
	case len(running) > 0:
		sp.Status = "running"
	case hasError:
		sp.Status = "error"
	default:
		sp.Status = "idle"
	}
	return sp
}

func (h *Host) spaceMembersLive(sp Space, sessionID string) []SpaceMemberLive {
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[spaceRunKey(sp.ID, sessionID)]
	mode := effectiveLeaderMode(sp)
	out := make([]SpaceMemberLive, 0, len(sp.MemberBotIDs)+1)

	appendSessionState := func(item *SpaceMemberLive, sessionBotID string) {
		if rt != nil {
			if sess, ok := rt.sessions[sessionBotID]; ok {
				item.Status = sess.status
				item.Error = sess.errMsg
				item.Pending = len(sess.pending)
				item.PendingRequests = sortedPendingEvents(sess.pendingReqs)
				item.Queued = len(sess.queue)
				if sess.model != "" {
					item.Model = sess.model
				}
				if sess.modelValue != "" {
					item.ModelValue = sess.modelValue
				}
				if sess.thought != "" {
					item.Thought = sess.thought
				}
				if sess.thoughtValue != "" {
					item.ThoughtValue = sess.thoughtValue
				}
				if sess.activeRun != nil {
					item.ActiveRunID = sess.activeRun.runID
					item.Task = spaceRunTaskPreview(sess.activeRun)
				}
				if sess.cancelRequestedAt > 0 {
					item.Cancelling = true
				}
			}
		}
		ms := h.spaces.memberState(sp.ID, sessionID, sessionBotID)
		if ms.WorktreePath != "" {
			item.WorktreePath = ms.WorktreePath
			item.WorktreeBranch = ms.WorktreeBranch
		}
		_, slot := splitSpaceWorkerID(sessionBotID)
		item.Sleeping = slot > 1 && item.Status == "idle" && ms.AcpSessionID != ""
	}

	if mode == "agent" && sp.LeaderAgentID != "" {
		agentName := sp.LeaderAgentID
		if a, ok := h.agent(sp.LeaderAgentID); ok {
			agentName = a.Name
		}
		leaderItem := SpaceMemberLive{
			BotID:        spaceLeaderBotID,
			BotName:      h.spaceLeaderDisplayName(sp),
			AgentID:      sp.LeaderAgentID,
			AgentName:    agentName,
			Model:        sp.LeaderModelValue,
			ModelValue:   sp.LeaderModelValue,
			Thought:      sp.LeaderThoughtValue,
			ThoughtValue: sp.LeaderThoughtValue,
			IsLead:       true,
			Status:       "idle",
		}
		appendSessionState(&leaderItem, spaceLeaderBotID)
		out = append(out, leaderItem)
	}

	for _, botID := range sp.MemberBotIDs {
		bot, hasBot := h.botByID(botID)
		agentID := ""
		agentName := ""
		modelValue := ""
		thoughtValue := ""
		botName := botID
		if hasBot {
			agentID = effectiveSpaceMemberAgentID(sp, bot)
			_, modelValue, _, thoughtValue = effectiveSpaceMemberConfig(sp, bot)
			agentName = agentID
			if a, ok := h.agent(agentID); ok {
				agentName = a.Name
			}
			botName = bot.Name
		}
		item := SpaceMemberLive{
			BotID:        botID,
			BotName:      botName,
			AgentID:      agentID,
			AgentName:    agentName,
			Model:        modelValue,
			ModelValue:   modelValue,
			Thought:      thoughtValue,
			ThoughtValue: thoughtValue,
			IsLead:       mode == "bot" && botID == sp.LeadBotID,
			Status:       "idle",
		}
		base := item
		appendSessionState(&item, botID)
		out = append(out, item)
		for _, workerID := range h.spaceWorkerIDsLocked(rt, sp.ID, sessionID, botID) {
			_, slot := splitSpaceWorkerID(workerID)
			worker := base
			worker.IsLead = false
			worker.WorkerID = workerID
			worker.InstanceName = spaceInstanceName(botName, slot)
			appendSessionState(&worker, workerID)
			out = append(out, worker)
		}
	}
	h.spaceMu.Unlock()
	return out
}

func (h *Host) spaceControlState(sp Space, sessionID string) ([]SpaceMemberLive, []SpacePendingDispatch, []SpaceQueuedTask) {
	members := h.spaceMembersLive(sp, sessionID)
	runKey := spaceRunKey(sp.ID, sessionID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var pendingDispatches []SpacePendingDispatch
	var queuedTasks []SpaceQueuedTask
	if rt != nil {
		if len(rt.pendingDispatches) > 0 {
			pendingDispatches = make([]SpacePendingDispatch, 0, len(rt.pendingDispatches))
			for _, pd := range rt.pendingDispatches {
				entries := make([]SpaceDispatchEntry, len(pd.entries))
				copy(entries, pd.entries)
				pendingDispatches = append(pendingDispatches, SpacePendingDispatch{
					ID:          pd.id,
					LeaderBotID: pd.leaderBotID,
					LeaderName:  pd.leaderName,
					CreatedAt:   pd.createdAt,
					Entries:     entries,
				})
			}
			sort.Slice(pendingDispatches, func(i, j int) bool {
				return pendingDispatches[i].CreatedAt < pendingDispatches[j].CreatedAt ||
					(pendingDispatches[i].CreatedAt == pendingDispatches[j].CreatedAt && pendingDispatches[i].ID < pendingDispatches[j].ID)
			})
		}
		for _, m := range members {
			actorID := spaceActorID(m.BotID, m.WorkerID)
			sess := rt.sessions[actorID]
			if sess == nil || len(sess.queue) == 0 {
				continue
			}
			botName := m.BotName
			if botName == "" {
				botName = m.BotID
			}
			for i, inv := range sess.queue {
				preview := spaceQueuedTaskPreview(inv)
				queuedTasks = append(queuedTasks, SpaceQueuedTask{
					RunID:        inv.runID,
					BotID:        m.BotID,
					BotName:      botName,
					WorkerID:     m.WorkerID,
					InstanceName: m.InstanceName,
					Source:       inv.source,
					Preview:      preview,
					DispatchedBy: inv.dispatchedBy,
					Position:     i + 1,
					MessageID:    inv.messageID,
					TriggerSeq:   inv.triggerSeq,
				})
			}
		}
	}
	h.spaceMu.Unlock()
	return members, pendingDispatches, queuedTasks
}

func (h *Host) pushSpaceMeta(sp Space) {
	dec := h.decorateSpace(sp)
	h.opts.Push(Push{Kind: "space_meta", SpaceID: sp.ID, Space: &dec})
}

func (h *Host) pushSpaceLive(spaceID, sessionID string) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return
	}
	members, pendingDispatches, queuedTasks := h.spaceControlState(sp, sessionID)
	h.opts.Push(Push{
		Kind:                   "space_live",
		SpaceID:                spaceID,
		SessionID:              sessionID,
		SpaceMembers:           members,
		SpacePendingDispatches: pendingDispatches,
		SpaceQueuedTasks:       queuedTasks,
	})
	h.pushSpaceMeta(sp)
}

func (h *Host) emitSpace(runKey string, events ...Event) ([]Event, error) {
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return nil, errors.New("协作会话已关闭")
	}
	rt.calls.Add(1)
	h.spaceMu.Unlock()
	defer rt.calls.Done()
	stamped, err := h.spaces.append(runKey, events...)
	if err != nil {
		logf("保存协作空间事件失败: %v", err)
		return nil, err
	}
	if len(stamped) > 0 {
		spaceID, sessionID := splitSpaceRunKey(runKey)
		h.opts.Push(Push{Kind: "space_events", SpaceID: spaceID, SessionID: sessionID, Events: stamped})
	}
	return stamped, nil
}

func (h *Host) effectiveSpaceAutoAllow(sp Space, bot Bot) bool {
	// Pi / Oh My Pi only supports full access; see effectiveAutoAllow.
	if isPiAgentID(effectiveSpaceMemberAgentID(sp, bot)) {
		return true
	}
	if sp.AutoAllow != nil {
		return *sp.AutoAllow
	}
	if bot.AutoAllow != nil {
		return *bot.AutoAllow
	}
	return h.getSettings().AutoAllow
}

func (h *Host) applySpaceAutoAllowLive(sp Space) {
	go func() {
		h.applySpaceAutoAllow(sp)
	}()
}

// applySpaceAutoAllow pushes the space policy to its live member sessions.
// Each call gets its own deadline so one busy member cannot starve the rest.
func (h *Host) applySpaceAutoAllow(sp Space) {
	h.scMu.Lock()
	sc := h.sc
	h.scMu.Unlock()
	if sc == nil || !sc.alive() {
		return
	}
	type liveRef struct {
		sessionID string
		botID     string
		allow     bool
		ok        bool
	}
	h.spaceMu.Lock()
	prefix := sp.ID + "/"
	var liveBots []liveRef
	for runKey, rt := range h.spaceRuntimes {
		if !strings.HasPrefix(runKey, prefix) {
			continue
		}
		for botID := range rt.sessions {
			liveBots = append(liveBots, liveRef{sessionID: runKey[len(prefix):], botID: botID})
		}
	}
	h.spaceMu.Unlock()
	if len(liveBots) == 0 {
		return
	}
	for i := range liveBots {
		if bot, _, _, ok := h.resolveSpaceActor(sp, liveBots[i].botID); ok {
			liveBots[i].allow = h.effectiveSpaceAutoAllow(sp, bot)
			liveBots[i].ok = true
		}
	}
	// Apply tightening (false) before widening: a timed-out call must not
	// leave a session auto-approving while the UI shows "ask".
	for _, allow := range []bool{false, true} {
		for _, ref := range liveBots {
			if !ref.ok || ref.allow != allow {
				continue
			}
			key := spaceSessionKey(sp.ID, ref.sessionID, ref.botID)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := sc.call(ctx, "setAutoAllow", map[string]any{
				"key":       key,
				"autoAllow": allow,
			}, nil)
			cancel()
			if err != nil {
				logf("set space autoAllow for %s: %v", key, err)
			}
		}
	}
}

// ------------------------------------------------------------ @ mentions & <dispatch> parsing

type spaceMention struct {
	BotID    string `json:"botId"`
	BotName  string `json:"botName"`
	WorkerID string `json:"workerId,omitempty"`
}

type spaceMentionHit struct {
	// pos is a byte offset into the original text, not the lower-cased copy.
	pos     int
	mention spaceMention
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func hasPrefixFoldASCII(s, lowerNeedle string) bool {
	if len(s) < len(lowerNeedle) {
		return false
	}
	for i := 0; i < len(lowerNeedle); i++ {
		if asciiLowerByte(s[i]) != lowerNeedle[i] {
			return false
		}
	}
	return true
}

// lowerSpaceString lower-cases s rune by rune with unicode.ToLower so candidate
// matching agrees with lowerSpaceText even for runes like 'İ' where
// strings.ToLower emits a multi-rune decomposition.
func lowerSpaceString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// lowerSpaceText lower-cases text rune by rune and returns, for every byte
// offset in the lower-cased string, the byte offset of its source rune in text.
// unicode.ToLower can change byte lengths ("Ⱥ" → "ⱥ"), so hits matched in the
// lower-cased string must be mapped back before they slice the original text.
func lowerSpaceText(text string) (string, []int) {
	var b strings.Builder
	b.Grow(len(text))
	offsets := make([]int, 0, len(text)+1)
	for i := 0; i < len(text); {
		r, w := utf8.DecodeRuneInString(text[i:])
		from := b.Len()
		b.WriteRune(unicode.ToLower(r))
		for at := from; at < b.Len(); at++ {
			offsets = append(offsets, i)
		}
		i += w
	}
	return b.String(), append(offsets, len(text))
}

func isMentionWordLeft(b byte) bool {
	b = asciiLowerByte(b)
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func isMentionWordRight(b byte) bool {
	b = asciiLowerByte(b)
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func findSpaceMentions(text string, members []Bot) []spaceMentionHit {
	firstAt := strings.IndexByte(text, '@')
	if firstAt < 0 || len(members) == 0 {
		return nil
	}

	// Sort longest name first so "@前端架构师" wins over "@前端".
	sorted := append([]Bot(nil), members...)
	sort.Slice(sorted, func(i, j int) bool {
		return utf8.RuneCountInString(sorted[i].Name) > utf8.RuneCountInString(sorted[j].Name)
	})

	type span struct{ start, end int }
	overlaps := func(spans []span, start, end int) bool {
		for _, sp := range spans {
			if start < sp.end && sp.start < end {
				return true
			}
		}
		return false
	}

	ascii := isASCIIString(text)
	searchText := text
	var offsets []int
	if !ascii {
		searchText, offsets = lowerSpaceText(text)
	}

	// Collect '@' byte offsets once via SIMD IndexByte instead of scanning the
	// entire text 2*len(members) times.
	var atPositions [16]int
	ats := atPositions[:0]
	for pos := strings.IndexByte(searchText, '@'); pos >= 0; {
		ats = append(ats, pos)
		next := strings.IndexByte(searchText[pos+1:], '@')
		if next < 0 {
			break
		}
		pos += 1 + next
	}

	var used []span
	seen := make(map[string]bool, len(sorted))
	var hits []spaceMentionHit

	for _, b := range sorted {
		if seen[b.ID] {
			continue
		}
		candidates := [2]string{lowerSpaceString(strings.TrimSpace(b.Name)), lowerSpaceString(b.ID)}
		for _, cand := range candidates {
			if cand == "" {
				continue
			}
			candASCII := ascii && isASCIIString(cand)
			if ascii && !candASCII {
				continue
			}
			for _, abs := range ats {
				end := abs + 1 + len(cand)
				if end > len(searchText) {
					continue
				}
				if abs > 0 && isMentionWordLeft(searchText[abs-1]) {
					continue
				}
				if end < len(searchText) && isMentionWordRight(searchText[end]) {
					continue
				}
				var matched bool
				if candASCII {
					matched = hasPrefixFoldASCII(searchText[abs+1:], cand)
				} else {
					matched = strings.HasPrefix(searchText[abs+1:], cand)
				}
				if !matched || overlaps(used, abs, end) {
					continue
				}
				used = append(used, span{start: abs, end: end})
				seen[b.ID] = true
				origPos := abs
				if offsets != nil {
					origPos = offsets[abs]
				}
				hits = append(hits, spaceMentionHit{
					pos: origPos,
					mention: spaceMention{
						BotID:    spaceRoleID(b.ID),
						BotName:  b.Name,
						WorkerID: spaceWorkerField(b.ID),
					},
				})
				break
			}
			if seen[b.ID] {
				break
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	return hits
}

func parseSpaceMentions(text string, members []Bot) []spaceMention {
	hits := findSpaceMentions(text, members)
	if len(hits) == 0 {
		return nil
	}
	out := make([]spaceMention, 0, len(hits))
	for _, hit := range hits {
		out = append(out, hit.mention)
	}
	return out
}

// spaceMentionables lists who a message can @: the Leader, the members, and the
// parallel instances of the given session ("@前端 #2").
func (h *Host) spaceMentionables(sp Space, sessionID string) []Bot {
	mentionables := make([]Bot, 0, len(sp.MemberBotIDs)+1)
	if leaderBot, _, _, ok := h.resolveSpaceActor(sp, spaceLeaderBotID); ok {
		mentionables = append(mentionables, leaderBot)
	}
	for _, id := range sp.MemberBotIDs {
		if b, ok := h.botByID(id); ok {
			mentionables = append(mentionables, b)
			for _, workerID := range h.spaceWorkerIDs(sp.ID, sessionID, id) {
				_, slot := splitSpaceWorkerID(workerID)
				worker := b
				worker.ID = workerID
				worker.Name = spaceInstanceName(b.Name, slot)
				mentionables = append(mentionables, worker)
			}
		}
	}
	return mentionables
}

// spaceDispatchItem is one validated task of a <dispatch> block.
type spaceDispatchItem struct {
	To       string // member bot id
	WorkerID string // parallel instance to continue, empty for the main one
	Strategy string // "" (queue) | "interrupt" | "spawn"
	Handoff  string
	Task     string
	// Sequential is set when the Leader explicitly wrote strategy "queue".
	Sequential bool
}

func (it spaceDispatchItem) actorID() string { return spaceActorID(it.To, it.WorkerID) }

// spaceDispatchPayload is the JSON a Leader writes. Optional fields are decoded
// loosely so that a wrong type never costs the task itself.
type spaceDispatchPayload struct {
	To       string          `json:"to"`
	Task     string          `json:"task"`
	WorkerID json.RawMessage `json:"workerId"`
	Strategy json.RawMessage `json:"strategy"`
	Handoff  json.RawMessage `json:"handoff"`
}

const (
	dispatchOpenTag  = "<dispatch>"
	dispatchCloseTag = "</dispatch>"
)

// dispatchDriftedCloseTags lists model-emitted XML tool-call closing tags
// (such as Qoder/Qwen's </parameter></function></tool_call>) that some models
// hallucinate instead of </dispatch> after a long JSON dispatch payload.
var dispatchDriftedCloseTags = []string{
	"</parameter>",
	"</function>",
	"</tool_call>",
	"</tool_calls>",
	"</invoke>",
	"</function_calls>",
	"</antml:parameter>",
	"</antml:function>",
	"</antml:invoke>",
	"</antml:function_calls>",
}

func indexASCIITag(text, lowerTag string) int {
	n := len(lowerTag)
	for off := 0; off+n <= len(text); {
		rel := strings.IndexByte(text[off:], '<')
		if rel < 0 {
			return -1
		}
		pos := off + rel
		if pos+n > len(text) {
			return -1
		}
		if hasPrefixFoldASCII(text[pos:], lowerTag) {
			return pos
		}
		off = pos + 1
	}
	return -1
}

type spaceDispatchBlock struct {
	start        int
	contentStart int
	contentEnd   int
	end          int
	closed       bool
}

// spaceDispatchBlocks finds complete blocks plus recoverable ones whose closing
// tag is missing. A block is recognized by a leading JSON object/array payload
// (optionally inside a ```json fence); prose such as "先不输出 `<dispatch>`"
// stays untouched. Scanning is positional, so a literal "<dispatch>" inside a
// JSON task string cannot split the surrounding block.
func spaceDispatchBlocks(text string) []spaceDispatchBlock {
	first := indexASCIITag(text, dispatchOpenTag)
	if first < 0 {
		return nil
	}
	var opensBuf [8]int
	opens := append(opensBuf[:0], first)
	for off := first + len(dispatchOpenTag); off+len(dispatchOpenTag) <= len(text); {
		rel := indexASCIITag(text[off:], dispatchOpenTag)
		if rel < 0 {
			break
		}
		pos := off + rel
		opens = append(opens, pos)
		off = pos + len(dispatchOpenTag)
	}

	blocks := make([]spaceDispatchBlock, 0, len(opens))
	consumed := 0
	for i, start := range opens {
		if start < consumed {
			continue
		}
		tagEnd := start + len(dispatchOpenTag)
		contentStart, jsonEnd := dispatchPayloadSpan(text, tagEnd)
		if jsonEnd > 0 {
			after := skipDispatchSuffix(text, jsonEnd)
			limit, trailingOpen := nextDispatchOpen(opens, i+1, after, len(text))
			if closePos := indexASCIITag(text[after:limit], dispatchCloseTag); closePos >= 0 {
				contentEnd := jsonEnd
				if closePos != 0 {
					// Extra content between the payload and the closing tag would
					// be silently dropped; keep it in the payload so it reports
					// as malformed instead.
					contentEnd = after + closePos
				}
				end := after + closePos + len(dispatchCloseTag)
				blocks = append(blocks, spaceDispatchBlock{
					start:        start,
					contentStart: contentStart,
					contentEnd:   contentEnd,
					end:          end,
					closed:       true,
				})
				consumed = end
				continue
			}
			// No closing tag. Also swallow any drifted XML tool-call closing
			// tags (e.g. </parameter></function></tool_call>) that immediately
			// follow the JSON payload so they never leak into bubbles/previews.
			// Back-to-back blocks are recovered when only whitespace separates
			// them from the next opening tag. A trailing block is always
			// recovered, except that prose after it only counts when the tag
			// starts its line; an inline JSON example such as
			// "不要输出 <dispatch>{"to":...} 而是直接回复" stays prose.
			end := skipDispatchDriftedCloseTags(text, after, limit)
			rest := skipDispatchSpace(text, end)
			if trailingOpen {
				if rest != limit {
					continue
				}
			} else if rest != len(text) && !dispatchAtLineStart(text, start) {
				continue
			}
			blocks = append(blocks, spaceDispatchBlock{
				start:        start,
				contentStart: contentStart,
				contentEnd:   jsonEnd,
				end:          end,
			})
			consumed = end
			continue
		}
		// Payload is not a balanced JSON value: keep closed-block detection for
		// malformed payloads, and recover a trailing JSON-looking block so the
		// host can warn instead of silently dropping it.
		limit, _ := nextDispatchOpen(opens, i+1, tagEnd, len(text))
		if closePos := indexASCIITag(text[tagEnd:limit], dispatchCloseTag); closePos >= 0 {
			end := tagEnd + closePos + len(dispatchCloseTag)
			blocks = append(blocks, spaceDispatchBlock{
				start:        start,
				contentStart: tagEnd,
				contentEnd:   tagEnd + closePos,
				end:          end,
				closed:       true,
			})
			consumed = end
			continue
		}
		// Recover only a line-leading truncated payload; an inline mention such
		// as "不要输出 <dispatch>{示例 而是直接回复" is prose and must keep its
		// trailing text.
		if i == len(opens)-1 && dispatchAtLineStart(text, start) && looksLikeDispatchPayload(text[tagEnd:]) {
			blocks = append(blocks, spaceDispatchBlock{
				start:        start,
				contentStart: tagEnd,
				contentEnd:   len(text),
				end:          len(text),
			})
			consumed = len(text)
		}
	}
	return blocks
}

// dispatchPayloadSpan skips an optional ```json fence and returns the payload
// start plus the end (exclusive) of the balanced JSON value at that position.
// jsonEnd is 0 when no balanced JSON value starts there.
func dispatchPayloadSpan(text string, from int) (contentStart, jsonEnd int) {
	i := skipDispatchSpace(text, from)
	if strings.HasPrefix(text[i:], "```") {
		i = skipDispatchSpace(text, i+3)
		if len(text)-i >= 4 && strings.EqualFold(text[i:i+4], "json") {
			i = skipDispatchSpace(text, i+4)
		}
	}
	if i >= len(text) || (text[i] != '[' && text[i] != '{') {
		return i, 0
	}
	end := jsonValueEnd(text, i)
	if end < 0 {
		return i, 0
	}
	return i, end
}

// skipDispatchSuffix skips whitespace and an optional closing code fence after
// a payload so the closing tag can be matched directly.
func skipDispatchSuffix(text string, i int) int {
	i = skipDispatchSpace(text, i)
	if strings.HasPrefix(text[i:], "```") {
		i = skipDispatchSpace(text, i+3)
	}
	return i
}

// skipDispatchDriftedCloseTags consumes a sequence of model-emitted XML
// tool-call closing tags immediately following an unclosed JSON dispatch
// payload, stopping at limit. Must stay in lockstep with web/src/transcript.ts.
func skipDispatchDriftedCloseTags(text string, i, limit int) int {
	pos := i
	for {
		cur := skipDispatchSpace(text, pos)
		if cur >= limit || text[cur] != '<' {
			return pos
		}
		matched := 0
		for _, tag := range dispatchDriftedCloseTags {
			if cur+len(tag) <= limit && hasPrefixFoldASCII(text[cur:], tag) {
				matched = len(tag)
				break
			}
		}
		if matched == 0 {
			return pos
		}
		pos = skipDispatchSpace(text, cur+matched)
		if pos > limit {
			pos = limit
		}
	}
}

// dispatchAtLineStart reports whether only indentation precedes i on its line.
func dispatchAtLineStart(text string, i int) bool {
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		switch {
		case r == '\n' || r == '\r':
			return true
		case isDispatchSpace(r):
			i -= size
		default:
			return false
		}
	}
	return true
}

// isDispatchSpace is kept explicit so the Go and TypeScript scanners agree.
// Full-width and no-break spaces are common in Chinese agent output.
func isDispatchSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\r', '\n', '\u00a0', '\u3000':
		return true
	}
	return false
}

func skipDispatchSpace(text string, i int) int {
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isDispatchSpace(r) {
			return i
		}
		i += size
	}
	return i
}

// jsonValueEnd returns the index just past the balanced JSON object/array that
// starts at i, or -1 when the brackets never balance or mismatch (e.g. "{]").
// String escapes and matching delimiter types are tracked; json.Unmarshal still
// validates the full JSON grammar.
func jsonValueEnd(text string, i int) int {
	var stackBuf [32]byte
	stack := stackBuf[:0]
	inString := false
	escaped := false
	for ; i < len(text); i++ {
		c := text[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) == 0 || stack[len(stack)-1] != c {
				return -1
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// nextDispatchOpen returns the first opening tag at or after at. When there is
// none, limit is end and trailingOpen is false.
func nextDispatchOpen(opens []int, from, at, end int) (limit int, trailingOpen bool) {
	for _, pos := range opens[from:] {
		if pos >= at {
			return pos, true
		}
	}
	return end, false
}

func trimDispatchSpace(s string) string {
	return strings.TrimFunc(s, isDispatchSpace)
}

func normalizeDispatchBlock(raw string) string {
	raw = trimDispatchSpace(raw)
	if strings.HasPrefix(raw, "```") {
		raw = trimDispatchSpace(raw[3:])
		if len(raw) >= 4 && strings.EqualFold(raw[:4], "json") {
			raw = trimDispatchSpace(raw[4:])
		}
	}
	if strings.HasSuffix(raw, "```") {
		raw = trimDispatchSpace(raw[:len(raw)-3])
	}
	return raw
}

func looksLikeDispatchPayload(raw string) bool {
	raw = normalizeDispatchBlock(raw)
	return strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{")
}

// spaceDispatchDiag explains why a Lead's dispatch blocks produced no (or
// fewer) runnable tasks, so the host can surface failures instead of dropping
// them silently.
type spaceDispatchDiag struct {
	blocks          int      // number of parsed <dispatch> blocks (prose mentions excluded)
	unclosedBlocks  int      // blocks missing </dispatch>
	malformedBlocks int      // blocks whose payload is not valid JSON
	invalidTargets  []string // targets that did not resolve to a space member
	selfTargets     []string // targets that resolved to the Leader itself
}

func parseSpaceDispatches(text string, sp Space, bots []Bot) ([]spaceDispatchItem, spaceDispatchDiag) {
	blocks := spaceDispatchBlocks(text)
	diag := spaceDispatchDiag{blocks: len(blocks)}
	if len(blocks) == 0 {
		return nil, diag
	}
	memberSet := map[string]bool{}
	for _, id := range sp.MemberBotIDs {
		memberSet[id] = true
	}
	byName := map[string]string{}
	for _, b := range bots {
		if memberSet[b.ID] {
			byName[strings.ToLower(strings.TrimSpace(b.Name))] = b.ID
		}
	}
	leaderID := spaceLeaderTargetID(sp)
	dedicatedLeaderName := ""
	if effectiveLeaderMode(sp) == "agent" {
		dedicatedLeaderName = strings.TrimSpace(sp.LeaderName)
		if dedicatedLeaderName == "" {
			dedicatedLeaderName = "Leader"
		}
	}

	var out []spaceDispatchItem
	for _, block := range blocks {
		if !block.closed {
			diag.unclosedBlocks++
		}
		raw := normalizeDispatchBlock(text[block.contentStart:block.contentEnd])
		if raw == "" {
			diag.malformedBlocks++
			continue
		}
		var items []spaceDispatchPayload
		if err := json.Unmarshal([]byte(raw), &items); err != nil {
			var single spaceDispatchPayload
			if err2 := json.Unmarshal([]byte(raw), &single); err2 == nil && single.To != "" {
				items = []spaceDispatchPayload{single}
			} else {
				diag.malformedBlocks++
				continue
			}
		}
		for _, it := range items {
			target := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(it.To), "@"))
			task := strings.TrimSpace(it.Task)
			if target == "" || task == "" {
				continue
			}
			resolveMember := func(name string) string {
				if memberSet[name] {
					return name
				}
				return byName[strings.ToLower(name)]
			}
			workerHint := looseJSONText(it.WorkerID)
			resolved := resolveMember(target)
			if resolved == "" {
				// "前端 #2" / "bot-fe~2" address one instance directly.
				if role, slot := splitSpaceInstanceRef(target); slot > 0 {
					if id := resolveMember(role); id != "" {
						resolved = id
						workerHint = fmt.Sprintf("#%d", slot)
					}
				}
			}
			if resolved != "" {
				// Resolved to a member.
			} else if leaderID == spaceLeaderBotID && (target == spaceLeaderBotID || strings.EqualFold(target, dedicatedLeaderName)) {
				resolved = spaceLeaderBotID
			}
			// Ignore unknown targets or self-dispatch to Leader.
			if resolved == leaderID {
				diag.selfTargets = append(diag.selfTargets, target)
				continue
			}
			if resolved == "" {
				diag.invalidTargets = append(diag.invalidTargets, target)
				continue
			}
			item := spaceDispatchItem{
				To:       resolved,
				Task:     task,
				Strategy: normalizeDispatchStrategy(looseJSONText(it.Strategy)),
				Handoff:  looseJSONText(it.Handoff),

				Sequential: strings.EqualFold(looseJSONText(it.Strategy), spaceStrategyQueue),
			}
			// A spawned task always gets a new instance.
			if workerHint != "" && item.Strategy != spaceStrategySpawn {
				slot, ok := parseSpaceWorkerHint(resolved, workerHint)
				if !ok {
					diag.invalidTargets = append(diag.invalidTargets, target+" "+workerHint)
					continue
				}
				item.WorkerID = spaceWorkerField(spaceWorkerID(resolved, slot))
			}
			out = append(out, item)
		}
	}
	return out, diag
}

func trimOuterSpace(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\ufeff'
	})
}

func stripSpaceDispatchBlocks(text string) string {
	blocks := spaceDispatchBlocks(text)
	if len(blocks) == 0 {
		return trimOuterSpace(text)
	}
	var cleaned strings.Builder
	last := 0
	for _, block := range blocks {
		if block.start < last {
			continue
		}
		cleaned.WriteString(text[last:block.start])
		last = block.end
	}
	cleaned.WriteString(text[last:])
	return trimOuterSpace(cleaned.String())
}

// ------------------------------------------------------------ prompt & lazy hash sync

func extractRecentSpaceDigest(events []Event, afterSeq, beforeSeq int64, maxItems int) string {
	return extractRecentSpaceDigestForBot(events, afterSeq, beforeSeq, maxItems, "")
}

// excludeBotID is an instance id: a member's other instances stay in the digest.
func extractRecentSpaceDigestForBot(events []Event, afterSeq, beforeSeq int64, maxItems int, excludeBotID string) string {
	return extractRecentSpaceDigestLimited(events, afterSeq, beforeSeq, maxItems, excludeBotID, 1200)
}

func extractRecentSpaceDigestLimited(events []Event, afterSeq, beforeSeq int64, maxItems int, excludeBotID string, itemRunes int) string {
	type line struct {
		speaker string
		body    string
	}
	// Group final bot text by runId for events after afterSeq (and strictly before beforeSeq if > 0).
	botTexts := map[string]*strings.Builder{}
	var order []struct {
		kind  string
		key   string
		text  string
		label string
	}
	seenRun := map[string]bool{}
	excludedRuns := map[string]bool{}

	for _, e := range events {
		seq := eventSeq(e)
		if seq <= afterSeq {
			continue
		}
		if beforeSeq > 0 && seq >= beforeSeq {
			continue
		}
		t, _ := e["type"].(string)
		switch t {
		case "user_message":
			var txt strings.Builder
			appendBlockText := func(bm map[string]any) {
				if bm["type"] == "text" {
					if s, _ := bm["text"].(string); s != "" {
						txt.WriteString(s)
					}
				}
			}
			switch blocks := e["blocks"].(type) {
			case []Block:
				for _, bm := range blocks {
					appendBlockText(bm)
				}
			case []any:
				for _, raw := range blocks {
					if bm, ok := raw.(map[string]any); ok {
						appendBlockText(bm)
					}
				}
			}
			s := strings.TrimSpace(txt.String())
			if s != "" {
				order = append(order, struct {
					kind, key, text, label string
				}{kind: "user", text: s, label: "用户"})
			}
		case "bot_run_start":
			rid, _ := e["runId"].(string)
			bid := spaceEventActorID(e)
			if excludeBotID != "" && bid == excludeBotID {
				if rid != "" {
					excludedRuns[rid] = true
				}
				continue
			}
			bname := spaceEventActorName(e)
			if rid != "" && !seenRun[rid] {
				seenRun[rid] = true
				botTexts[rid] = &strings.Builder{}
				order = append(order, struct {
					kind, key, text, label string
				}{kind: "bot", key: rid, label: bname})
			}
		case "message_delta":
			rid, _ := e["runId"].(string)
			bid := spaceEventActorID(e)
			if excludeBotID != "" && (bid == excludeBotID || (rid != "" && excludedRuns[rid])) {
				continue
			}
			if rid != "" {
				sb, ok := botTexts[rid]
				if !ok && !seenRun[rid] {
					// Peer bot started at seq <= afterSeq and streamed deltas after afterSeq.
					seenRun[rid] = true
					sb = &strings.Builder{}
					botTexts[rid] = sb
					label := spaceEventActorName(e)
					if label == "" {
						label = "成员"
					}
					order = append(order, struct {
						kind, key, text, label string
					}{kind: "bot", key: rid, label: label})
				}
				if sb != nil {
					if s, _ := e["text"].(string); s != "" {
						sb.WriteString(s)
					}
				}
			}
		case "notice":
			if s, _ := e["text"].(string); strings.TrimSpace(s) != "" {
				order = append(order, struct {
					kind, key, text, label string
				}{kind: "notice", text: strings.TrimSpace(s), label: "系统通知"})
			}
		}
	}

	var lines []line
	for _, it := range order {
		if it.kind == "bot" {
			sb := botTexts[it.key]
			if sb == nil {
				continue
			}
			cleaned := stripSpaceDispatchBlocks(sb.String())
			if cleaned == "" {
				continue
			}
			lines = append(lines, line{speaker: it.label, body: truncateRunes(cleaned, itemRunes)})
		} else {
			lines = append(lines, line{speaker: it.label, body: truncateRunes(it.text, itemRunes)})
		}
	}
	if maxItems > 0 && len(lines) > maxItems {
		lines = lines[len(lines)-maxItems:]
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(fmt.Sprintf("[%s]: %s\n\n", l.speaker, l.body))
	}
	return strings.TrimSpace(b.String())
}

// spacePeerDeltaSince checks whether any user or peer-bot conversational events
// arrived after afterSeq (excluding events authored by botID itself).
func (h *Host) spacePeerDeltaSince(runKey, botID string, afterSeq int64) (bool, int64) {
	events := h.spaces.recentTranscript(runKey, afterSeq, 0, 64)
	var maxPeerSeq int64
	for _, e := range events {
		seq := eventSeq(e)
		if seq <= afterSeq {
			continue
		}
		t, _ := e["type"].(string)
		switch t {
		case "user_message":
			if seq > maxPeerSeq {
				maxPeerSeq = seq
			}
		case "bot_run_start", "message_delta", "bot_run_end":
			evBotID := spaceEventActorID(e)
			if evBotID != "" && evBotID != botID {
				if seq > maxPeerSeq {
					maxPeerSeq = seq
				}
			}
		}
	}
	return maxPeerSeq > 0, maxPeerSeq
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// spaceRulesText renders the "协作与记忆规则" block for a space member. It is
// hashed into spacePromptHashes so resumed sessions re-receive the rules via
// lazy sync whenever they change (e.g. a rules adjustment should reach existing
// Leader sessions, not only freshly opened ones).
func spaceRulesText(sp Space, sf SpaceFiles, ssf SpaceSessionFiles, bf BotFiles, isLead, isDedicatedLeader bool) string {
	var b strings.Builder
	hasBoundProject := strings.TrimSpace(sp.Cwd) != ""
	sessionOutputDir := strings.TrimSpace(ssf.WorkspaceDir)
	if sessionOutputDir == "" {
		sessionOutputDir = spaceSessionWorkspaceDir(sp, ssf.SessionID)
	}
	if sessionOutputDir == "" && sf.Dir != "" {
		sessionOutputDir = filepath.Join(sf.Dir, "outputs")
	}
	sessionMemPath := strings.TrimSpace(ssf.MemoryPath)
	sessionBoardPath := strings.TrimSpace(ssf.BoardPath)
	legacyWS := spaceLegacySharedWorkspaceDir(sp, sf)
	if isLead {
		if sessionBoardPath != "" {
			b.WriteString(fmt.Sprintf("- **会话任务板是一等公民（`%s`）**：请优先调用 `space_board_update` / `space_board_get` 工具维护当前会话的任务板（`BOARD.md`），统一记录：**目标与范围**、**任务分工与进度（T1…）**、**待人类审批/拍板事项（D1…）**、**执行问题与待复核点（V1…）**、**验收与收尾清单（A1…）**。不要把这些关键状态只埋在群聊上下文里；群聊里只发精简的变更同步并指出对应编号（如 `D1/V1/A1`），让人类可以直接在任务板上集中审阅、批复与收尾。\n", sessionBoardPath))
		}
		if len(sp.MemberBotIDs) == 0 {
			b.WriteString("- 本空间当前没有成员 Bot，所有任务由你直接完成，不需要输出 `<dispatch>`。\n")
		} else {
			b.WriteString("- **严禁向自己派发**：你本人就是本空间超管（Leader），绝不能在 `<dispatch>` 或 `space_wake` 里把任务派发给自己；当用户直接 `@` 你提问、要求你阐述逻辑、解释方案或总结结论时，直接以第一人称回复即可，不要输出 `<dispatch>`。\n")
			b.WriteString("- 派发协议：需要多任务并行或需要成员完成后回传汇总时，在回复**最末尾**附一个派发块（之后不要再输出任何文字），系统会唤醒对应成员执行并在完成后回传给你：\n")
			b.WriteString("<dispatch>\n[{\"to\": \"<成员名称或botId>\", \"task\": \"清晰具体的子任务说明，带必要的上下文与验收标准\"}]\n</dispatch>\n")
			b.WriteString("- `to` 必须逐字使用花名册中的成员名称或 botId，JSON 必须合法；无前后依赖的独立子任务才放在同一个派发块里并行。\n")
			b.WriteString("- 同一个派发块里给同一成员的多项任务，会自动分给它的多个并行实例同时执行，全部完成后统一回传给你汇总；有先后依赖或会改动相同文件的任务，请合并成一项，或把每一项的 `strategy` 写成 `queue` 让它依次执行。\n")
			b.WriteString("- 派发项的可选字段：`strategy` 取 `queue`（排在该成员当前任务之后依次执行，单项任务默认如此）、`interrupt`（打断该成员当前回合，立即执行）或 `spawn`（新开该成员的并行实例，拥有全新上下文，不影响它正在做的事）；`workerId` 指定继续使用某个已有的并行实例；`handoff` 写交接背景（已有结论、相关文件、约束），新开并行实例时务必填写。用户为消息选定策略时，以用户的选择为准。\n")
			b.WriteString("- 需要单个成员接手时，调用 `space_wake` 工具（目标用花名册中的 botId）；多任务并行仍用 `<dispatch>`。正文里的 `@名字` 只用于展示，不会唤醒任何人。\n")
		}
		if hasBoundProject {
			b.WriteString(fmt.Sprintf("- **工作目录边界（按会话隔离输出）**：当前空间已绑定工作目录 `%s`，代码修改、命令执行与文档按既有规范直接在工作目录内进行；不要随意在工作目录根目录新建 `outputs/` 等无关临时文件夹污染仓库。非源码的过程性长方案/草稿/报告请写入当前会话专属目录 `%s`，不要写入空间共享目录。\n", sp.Cwd, sessionOutputDir))
		} else {
			b.WriteString(fmt.Sprintf("- **长产物优先落盘（按会话隔离）**：正式长交付物（剧本、设计方案、长文档等）优先写入当前会话独立工作目录 `%s`（可使用相对路径如 `outputs/plan-v1.md` 或直接写入当前目录），群聊里只发核心结论与相对文件链接（如 `[方案 v1](outputs/plan-v1.md)`），避免刷屏与截断。\n", sessionOutputDir))
			if legacyWS != "" {
				b.WriteString(fmt.Sprintf("- **历史共享工作区**：升级前的旧产物仍保留在 `%s`；如用户提及升级前的旧文件或要求继续修改历史产物，请先到该目录查找并读取，新交付物默认写入当前会话独立工作目录 `%s`。\n", legacyWS, sessionOutputDir))
			}
		}
		if sessionMemPath != "" {
			b.WriteString(fmt.Sprintf("- **双层记忆维护规则（你是共享记忆的唯一维护者）**：\n  1. **当前会话记忆**（`%s`）：记录本会话具体做了什么、任务背景、阶段决策、已确认方案、产物路径与待办；本会话内的具体进展与结论请增量写入这里。\n  2. **空间总记忆**（`%s`）：仅保留**跨会话的大体总结与长期共识**（团队通用规范、用户长期偏好与红线、跨任务复用的关键结论，或一两行里程碑简述）；**不要把单次会话的执行过程、临时方案或细节流水账塞进空间总记忆**。\n", sessionMemPath, sf.MemoryPath))
		} else {
			b.WriteString(fmt.Sprintf("- 空间总记忆路径：`%s`。作为空间超管，你是共享记忆的唯一维护者：仅将跨会话的大体总结与长期共识增量更新到空间总 MEMORY.md，不要塞入单次任务的临时细节。\n", sf.MemoryPath))
		}
		if sf.LeaderPath != "" {
			b.WriteString(fmt.Sprintf("- 空间章程路径：`%s`；超管设定路径：`%s`。仅在用户明确要求修改群规或超管设定时才更新 SOUL.md / LEADER.md。\n", sf.SoulPath, sf.LeaderPath))
		} else {
			b.WriteString(fmt.Sprintf("- 空间章程路径：`%s`。仅在用户明确要求修改群规时才更新 SOUL.md。\n", sf.SoulPath))
		}
		if !isDedicatedLeader && bf.MemoryPath != "" {
			b.WriteString(fmt.Sprintf("- 你的个人记忆路径：`%s`。\n", bf.MemoryPath))
		}
	} else {
		b.WriteString("- 你是本空间的协作专家，请基于你的专长高质量完成当前指派或 `@` 提问，给出清晰、可验证的结论。\n")
		b.WriteString("- 不要替用户做超出指派范围的重大假设；如发现关键歧义或需要用户拍板，请在回复中显式 `@你` 说明。\n")
		if hasBoundProject {
			b.WriteString(fmt.Sprintf("- **工作目录边界（按会话隔离输出）**：当前空间已绑定工作目录 `%s`，代码修改、命令执行与文档请在工作目录内按既有规范进行；不要随意在工作目录根目录新建 `outputs/` 等无关临时文件夹污染仓库。若需产出非源码的长方案/草稿/报告，请写入当前会话专属目录 `%s`。\n", sp.Cwd, sessionOutputDir))
		} else {
			b.WriteString(fmt.Sprintf("- **长产物优先落盘（按会话隔离）**：超过 500 字的正式交付物（剧本、方案、大纲、长文档等）优先写入当前会话独立工作目录 `%s`（如相对路径 `outputs/plan-v1.md`），群聊回复里给出精简摘要与相对文件链接即可。\n", sessionOutputDir))
			if legacyWS != "" {
				b.WriteString(fmt.Sprintf("- **历史共享工作区**：升级前的旧产物仍保留在 `%s`；如用户或派发任务提及升级前的旧文件，请先到该目录查找并读取，新交付物默认写入当前会话独立工作目录 `%s`。\n", legacyWS, sessionOutputDir))
			}
		}
		b.WriteString("- 不要输出 `<dispatch>` 派发块（任务调度由超管负责）。\n")
		b.WriteString("- 需要超管或其他成员接手时，必须调用 `space_wake` 工具（目标用花名册中的 botId），并在 reason 里说明要对方做什么；正文里的 `@名字` 只用于展示，不会唤醒任何人。\n")
		if sessionBoardPath != "" {
			b.WriteString(fmt.Sprintf("- **会话任务板（`%s`）**：本会话的任务分工、审批结论、待复核问题与验收清单统一维护在 `BOARD.md`。开始工作前请先关注其中已确认的决策与任务要求；完成进展、发现需要复核的问题/风险、或需要补充验收交付物时，可调用 `space_board_update` 更新自己负责的任务进度/登记问题/补充验收项（或调用 `space_board_get` 查看最新状态），并在群聊给出精简汇报。\n", sessionBoardPath))
		}
		if sessionMemPath != "" {
			b.WriteString(fmt.Sprintf("- 当前会话记忆（只读参考）：`%s`；空间总记忆（只读参考）：`%s`。请不要直接修改这两个共享记忆文件，关键结论在回复中汇报给超管即可。\n", sessionMemPath, sf.MemoryPath))
		} else {
			b.WriteString(fmt.Sprintf("- 空间总记忆（只读参考）：`%s`，请不要直接修改空间总记忆，关键结论在回复中汇报给超管即可。\n", sf.MemoryPath))
		}
		if bf.memoryReadOnly {
			b.WriteString(fmt.Sprintf("- 你是并行实例，个人记忆 `%s` 对你也是只读的，请不要修改；值得沉淀的经验写在回复里。\n", bf.MemoryPath))
		} else {
			b.WriteString(fmt.Sprintf("- 如需记录个人偏好/经验，可更新你自己的个人记忆：`%s`。\n", bf.MemoryPath))
		}
	}
	return b.String()
}

type spacePromptHashes struct {
	soulHash          string
	memoryHash        string
	sessionMemoryHash string
	sessionBoardHash  string
	rosterHash        string
	leaderHash        string
	botFilesHash      string
	rulesHash         string
}

func computeSpacePromptHashes(sp Space, sf SpaceFiles, ssf SpaceSessionFiles, bf BotFiles, isLead, isDedicatedLeader bool) spacePromptHashes {
	leaderHash := ""
	if isLead {
		leaderHash = hashText(sf.Leader)
	}
	sessionMemHash := ""
	if ssf.MemoryPath != "" || strings.TrimSpace(ssf.Memory) != "" {
		sessionMemHash = hashText(ssf.Memory)
	}
	sessionBoardHash := ""
	if ssf.BoardPath != "" || strings.TrimSpace(ssf.Board) != "" {
		sessionBoardHash = hashText(ssf.Board)
	}
	return spacePromptHashes{
		soulHash:          hashText(sf.Soul),
		memoryHash:        hashText(sf.Memory),
		sessionMemoryHash: sessionMemHash,
		sessionBoardHash:  sessionBoardHash,
		rosterHash:        hashText(sf.Roster),
		leaderHash:        leaderHash,
		botFilesHash:      hashText(bf.Soul + "\n---\n" + bf.Memory),
		rulesHash:         hashText(spaceRulesText(sp, sf, ssf, bf, isLead, isDedicatedLeader)),
	}
}

// buildSpaceMemberPrompt constructs either a full initial context injection (when
// the ACP session is fresh) or a minimal lazy-synced delta prompt (injecting only
// files whose hashes changed since the member's last wake + new messages).
func buildSpaceMemberPrompt(
	sp Space,
	bot Bot,
	sf SpaceFiles,
	ssf SpaceSessionFiles,
	bf BotFiles,
	ms SpaceMemberState,
	hashes spacePromptHashes,
	freshSession bool,
	deltaDigest string,
	source string,
	instruction string,
) string {
	isLead := bot.ID == spaceLeaderTargetID(sp)
	isDedicatedLeader := bot.ID == spaceLeaderBotID && effectiveLeaderMode(sp) == "agent"
	var b strings.Builder
	sessionWS := strings.TrimSpace(ssf.WorkspaceDir)
	if sessionWS == "" {
		sessionWS = spaceSessionWorkspaceDir(sp, ssf.SessionID)
	}

	if freshSession {
		b.WriteString("<space-context>\n")
		b.WriteString(fmt.Sprintf("协作空间: %s (%s)\n", sp.Name, sp.ID))
		if strings.TrimSpace(ssf.SessionID) != "" {
			b.WriteString(fmt.Sprintf("当前会话: %s\n", ssf.SessionID))
		}
		if strings.TrimSpace(sp.Cwd) != "" {
			b.WriteString(fmt.Sprintf("当前执行工作目录（已绑定）: %s\n", sp.Cwd))
			if sessionWS != "" {
				b.WriteString(fmt.Sprintf("当前会话专属目录（本会话输出/草稿）: %s\n", sessionWS))
			}
		} else if sessionWS != "" {
			b.WriteString(fmt.Sprintf("当前执行工作目录（当前会话独立工作区）: %s\n", sessionWS))
		} else if ws := effectiveSpaceWorkDir(sp); ws != "" {
			b.WriteString(fmt.Sprintf("当前执行工作目录（空间独立工作区）: %s\n", ws))
		}
		if legacyWS := spaceLegacySharedWorkspaceDir(sp, sf); legacyWS != "" {
			b.WriteString(fmt.Sprintf("历史共享工作区（升级前的旧产物在这里）: %s\n", legacyWS))
		}
		if strings.TrimSpace(ssf.Dir) != "" {
			b.WriteString(fmt.Sprintf("当前会话目录（会话记忆/产出）: %s\n", ssf.Dir))
		}
		b.WriteString(fmt.Sprintf("空间元数据目录（章程/总记忆）: %s\n", sf.Dir))
		b.WriteString(fmt.Sprintf("你的身份: %s (%s)", bot.Name, bot.ID))
		if isLead {
			b.WriteString(" — 本空间超级管理员 Bot（Leader）\n")
		} else {
			b.WriteString(" — 本空间协作专家\n")
		}

		if !isDedicatedLeader {
			b.WriteString("\n## 你的个人身份 (Bot SOUL.md)\n")
			if s := strings.TrimSpace(bf.Soul); s != "" {
				b.WriteString(s + "\n")
			} else {
				b.WriteString("（未配置）\n")
			}
			b.WriteString("\n## 你的个人长期记忆 (Bot MEMORY.md)\n")
			if s := strings.TrimSpace(bf.Memory); s != "" {
				b.WriteString(s + "\n")
			} else {
				b.WriteString("（暂无）\n")
			}
		}

		if isLead {
			if s := strings.TrimSpace(sf.Leader); s != "" {
				b.WriteString("\n## 超管设定与调度策略 (Space LEADER.md)\n")
				b.WriteString(s + "\n")
			}
		}

		b.WriteString("\n## 协作空间章程 (Space SOUL.md)\n")
		b.WriteString(strings.TrimSpace(sf.Soul) + "\n")

		b.WriteString("\n## 协作空间总记忆 (Space MEMORY.md — 跨会话大体总结)\n")
		b.WriteString(strings.TrimSpace(sf.Memory) + "\n")

		if ssf.BoardPath != "" || strings.TrimSpace(ssf.Board) != "" {
			b.WriteString("\n## 当前会话任务板 (Session BOARD.md — 本会话一等统筹文档：任务/进度/审批/待复核/验收)\n")
			if s := strings.TrimSpace(ssf.Board); s != "" {
				b.WriteString(s + "\n")
			} else {
				b.WriteString("（暂无）\n")
			}
		}

		if ssf.MemoryPath != "" || strings.TrimSpace(ssf.Memory) != "" {
			b.WriteString("\n## 当前会话记忆 (Session MEMORY.md — 本会话具体进展与要点)\n")
			if s := strings.TrimSpace(ssf.Memory); s != "" {
				b.WriteString(s + "\n")
			} else {
				b.WriteString("（暂无）\n")
			}
		}

		b.WriteString("\n## 成员花名册 (Space ROSTER.md)\n")
		b.WriteString(strings.TrimSpace(sf.Roster) + "\n")

		b.WriteString("\n## 协作与记忆规则\n")
		b.WriteString(spaceRulesText(sp, sf, ssf, bf, isLead, isDedicatedLeader))
		b.WriteString("</space-context>\n\n")
	} else {
		// Lazy incremental sync: inject ONLY changed files!
		var updates strings.Builder
		if hashes.rosterHash != ms.RosterHash {
			updates.WriteString("### 成员花名册已更新 (ROSTER.md)\n")
			updates.WriteString(strings.TrimSpace(sf.Roster) + "\n\n")
		}
		if isLead && hashes.leaderHash != ms.LeaderHash {
			updates.WriteString("### 超管设定与调度策略已更新 (Space LEADER.md)\n")
			if s := strings.TrimSpace(sf.Leader); s != "" {
				updates.WriteString(s + "\n\n")
			} else {
				updates.WriteString("（已清空，当前仅遵循系统协作协议与空间章程）\n\n")
			}
		}
		if hashes.soulHash != ms.SoulHash {
			updates.WriteString("### 协作空间章程已更新 (Space SOUL.md)\n")
			updates.WriteString(strings.TrimSpace(sf.Soul) + "\n\n")
		}
		if hashes.memoryHash != ms.MemoryHash {
			updates.WriteString("### 协作空间总记忆已更新 (Space MEMORY.md)\n")
			updates.WriteString(strings.TrimSpace(sf.Memory) + "\n\n")
		}
		if hashes.sessionBoardHash != "" && hashes.sessionBoardHash != ms.SessionBoardHash {
			updates.WriteString("### 当前会话任务板已更新 (Session BOARD.md — 以最新任务/审批/复核/验收状态为准)\n")
			updates.WriteString(strings.TrimSpace(ssf.Board) + "\n\n")
		}
		if hashes.sessionMemoryHash != "" && hashes.sessionMemoryHash != ms.SessionMemoryHash {
			updates.WriteString("### 当前会话记忆已更新 (Session MEMORY.md)\n")
			updates.WriteString(strings.TrimSpace(ssf.Memory) + "\n\n")
		}
		if hashes.rulesHash != ms.RulesHash {
			updates.WriteString("### 协作与记忆规则已更新（以本次为准）\n")
			updates.WriteString(spaceRulesText(sp, sf, ssf, bf, isLead, isDedicatedLeader) + "\n\n")
		}
		if !isDedicatedLeader && hashes.botFilesHash != ms.BotFilesHash {
			updates.WriteString("### 你的个人设定/记忆已更新\n")
			updates.WriteString(strings.TrimSpace(bf.Soul) + "\n\n" + strings.TrimSpace(bf.Memory) + "\n\n")
		}
		if updates.Len() > 0 {
			b.WriteString("<space-context-update>\n")
			b.WriteString(updates.String())
			b.WriteString("</space-context-update>\n\n")
		}
	}

	if strings.TrimSpace(deltaDigest) != "" {
		if ms.PendingPeerDeltaSeq > ms.LastSeenSeq {
			b.WriteString("<space-recent-messages note=\"含上一轮运行期间到达的新消息\">\n")
		} else {
			b.WriteString("<space-recent-messages>\n")
		}
		b.WriteString(deltaDigest)
		b.WriteString("\n</space-recent-messages>\n\n")
	}

	switch source {
	case "interrupt":
		if isLead {
			b.WriteString("【用户打断了你当前这一轮的决策与执行，并要求优先处理下面的最新指示。请停止被打断的方案，按最新指示重新评估并给出修正方案或执行。其他成员正在执行的任务和已有排队不受影响，仍会继续】\n")
		} else {
			b.WriteString("【用户打断了你当前这一轮任务，并要求优先处理下面的最新指示。请停止被打断的任务，按最新指示执行；你已有的排队任务仍会在之后依次执行】\n")
		}
	case "mention":
		if isLead {
			b.WriteString(fmt.Sprintf("【用户在群聊中显式 @ 了你（你是本空间超管「%s」）。如果用户是在向你提问、让你解释或阐述逻辑，请直接以第一人称回复，不要输出 <dispatch>，也绝对不要把任务派发给自己；仅在确实需要其他协作成员执行具体工作时才派发给花名册中的其他成员】\n", bot.Name))
		} else {
			b.WriteString("【用户在群聊中显式 @ 了你】\n")
		}
	case "lead":
		b.WriteString("【用户向协作空间发来了新消息，你是本空间超管。请遵循你的超管设定（LEADER.md）与协作协议处理（需要单成员接手可调用 space_wake，需要回传汇总或多任务并行则在回复末尾用 <dispatch>...</dispatch>）】\n")
	case "dispatch":
		b.WriteString("【Lead Agent 向你派发了协作任务】\n")
	case "handoff":
		if isLead {
			b.WriteString("【成员通过 space_wake 把任务移交给你；请按你的超管设定处理它的汇报并决定下一步，非必要不要重新派发】\n")
		} else {
			b.WriteString("【有人（超管或其他成员）通过 space_wake 把任务移交给你；请按它的说明接手，完成后视需要继续移交或汇报给超管】\n")
		}
	case "callback":
		b.WriteString("【成员协作结果已回报，请按你的超管设定整理结果并决定下一步（回复用户或继续派发）】\n")
	case "summarize":
		if strings.TrimSpace(ssf.MemoryPath) != "" {
			b.WriteString(fmt.Sprintf("【请整理本会话近期群聊中的关键决策、进展与产物，优先增量写入当前会话记忆 `%s`；仅当存在跨会话通用的长期约定或需要更新空间大体总结时，再精简提炼几行增量写入空间总记忆 `%s`，并简短汇报更新了哪些内容】\n", ssf.MemoryPath, sf.MemoryPath))
		} else {
			b.WriteString(fmt.Sprintf("【请整理近期群聊中的关键决策、约定与结论，精简提炼后增量写入空间总记忆 `%s`，并简短汇报更新了哪些内容】\n", sf.MemoryPath))
		}
	}
	b.WriteString(strings.TrimSpace(instruction))
	return b.String()
}

// ------------------------------------------------------------ sidecar session & execution

type spaceResolvedConfig struct {
	modelLabel   string
	modelValue   string
	thoughtLabel string
	thoughtValue string
}

func extractOptionValueAndLabel(opt map[string]any, overrideValue string) (value, label string) {
	target := strings.TrimSpace(overrideValue)
	if target == "" {
		if cur, ok := opt["currentValue"].(string); ok {
			target = strings.TrimSpace(cur)
		}
	}
	if target == "" {
		return "", ""
	}
	if rawItems, ok := opt["options"].([]any); ok {
		for _, item := range rawItems {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if nested, ok := m["options"].([]any); ok {
				groupName, _ := m["name"].(string)
				for _, sub := range nested {
					sm, ok := sub.(map[string]any)
					if !ok {
						continue
					}
					if v, _ := sm["value"].(string); v == target {
						if n, _ := sm["name"].(string); strings.TrimSpace(n) != "" {
							if strings.TrimSpace(groupName) != "" {
								return target, strings.TrimSpace(n) + " · " + strings.TrimSpace(groupName)
							}
							return target, strings.TrimSpace(n)
						}
						return target, target
					}
				}
				continue
			}
			if v, _ := m["value"].(string); v == target {
				if n, _ := m["name"].(string); strings.TrimSpace(n) != "" {
					return target, strings.TrimSpace(n)
				}
				return target, target
			}
		}
	}
	return target, target
}

func extractModelFromConfigOptions(opts []any, overrideValue string) (value, label string) {
	for _, raw := range opts {
		opt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := opt["id"].(string)
		cat, _ := opt["category"].(string)
		if cat != "model" && !strings.Contains(strings.ToLower(id), "model") {
			continue
		}
		return extractOptionValueAndLabel(opt, overrideValue)
	}
	v := strings.TrimSpace(overrideValue)
	return v, v
}

func extractThoughtFromConfigOptions(opts []any, overrideValue string) (value, label string) {
	for _, raw := range opts {
		opt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := opt["id"].(string)
		cat, _ := opt["category"].(string)
		lower := strings.ToLower(id)
		if cat != "thought_level" && !strings.Contains(lower, "thought") && !strings.Contains(lower, "reason") && !strings.Contains(lower, "effort") {
			continue
		}
		return extractOptionValueAndLabel(opt, overrideValue)
	}
	v := strings.TrimSpace(overrideValue)
	return v, v
}

// connectSpaceSession opens (or resumes) the ACP session for a bot inside a
// space. It performs no runtime-state mutation: the caller settles the claimed
// session entry atomically together with run registration.
func (h *Host) connectSpaceSession(ctx context.Context, sp Space, sessionID string, bot Bot) (resumed bool, acpSessionID string, resolved spaceResolvedConfig, err error) {
	return h.connectSpaceSessionWithWorktree(ctx, sp, sessionID, bot, false, false)
}

func (h *Host) connectSpaceSessionWithWorktree(ctx context.Context, sp Space, sessionID string, bot Bot, isLead, useWorktree bool) (resumed bool, acpSessionID string, resolved spaceResolvedConfig, err error) {
	a, ok := h.agent(bot.AgentID)
	if !ok {
		return false, "", spaceResolvedConfig{}, fmt.Errorf("Bot「%s」绑定的 Agent 不存在：%s", bot.Name, bot.AgentID)
	}
	if !a.Available {
		return false, "", spaceResolvedConfig{}, fmt.Errorf("没有找到 %s 的命令行（%s）", a.Name, a.Probe)
	}

	sessionCwd, ms, err := h.resolveSpaceMemberWorkDir(ctx, &sp, sessionID, bot, isLead, useWorktree)
	if err != nil {
		return false, "", spaceResolvedConfig{}, err
	}
	sc, scErr := h.sidecar()
	var openRes struct {
		AcpSessionID  string `json:"acpSessionId"`
		Resumed       bool   `json:"resumed"`
		ConfigOptions []any  `json:"configOptions"`
	}
	if scErr == nil {
		openCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		params := map[string]any{
			"key":       spaceSessionKey(sp.ID, sessionID, bot.ID),
			"agent":     map[string]any{"id": a.ID, "command": a.Command, "args": a.Args, "env": h.effectiveAgentEnv(a)},
			"cwd":       sessionCwd,
			"autoAllow": h.effectiveSpaceAutoAllow(sp, bot),
		}
		if canResumeSpaceSession(ms, sessionCwd) {
			params["resumeId"] = ms.AcpSessionID
		}
		if err := openCtx.Err(); err != nil {
			return false, "", spaceResolvedConfig{}, err
		}
		if err := sc.call(openCtx, "open", params, &openRes); err != nil {
			scErr = friendlyError(a, err)
		} else {
			var applied struct {
				ConfigOptions []any `json:"configOptions"`
			}
			if bot.ModelValue != "" {
				if modelCfgID := resolveModelConfigID(openRes.ConfigOptions, bot.ModelConfigID); modelCfgID != "" {
					applied.ConfigOptions = nil
					if err := sc.call(openCtx, "setConfig", map[string]any{
						"key":      spaceSessionKey(sp.ID, sessionID, bot.ID),
						"configId": modelCfgID,
						"value":    bot.ModelValue,
					}, &applied); err == nil {
						if len(applied.ConfigOptions) > 0 {
							openRes.ConfigOptions = applied.ConfigOptions
						} else {
							for _, raw := range openRes.ConfigOptions {
								if opt, ok := raw.(map[string]any); ok && opt["id"] == modelCfgID {
									opt["currentValue"] = bot.ModelValue
									break
								}
							}
						}
					}
				}
			}
			if bot.ThoughtValue != "" {
				if thoughtCfgID := resolveThoughtConfigID(openRes.ConfigOptions, bot.ThoughtConfigID); thoughtCfgID != "" {
					applied.ConfigOptions = nil
					if err := sc.call(openCtx, "setConfig", map[string]any{
						"key":      spaceSessionKey(sp.ID, sessionID, bot.ID),
						"configId": thoughtCfgID,
						"value":    bot.ThoughtValue,
					}, &applied); err == nil {
						if len(applied.ConfigOptions) > 0 {
							openRes.ConfigOptions = applied.ConfigOptions
						} else {
							for _, raw := range openRes.ConfigOptions {
								if opt, ok := raw.(map[string]any); ok && opt["id"] == thoughtCfgID {
									opt["currentValue"] = bot.ThoughtValue
									break
								}
							}
						}
					}
				}
			}
		}
	}
	if scErr != nil {
		return false, "", spaceResolvedConfig{}, scErr
	}
	if err := ctx.Err(); err != nil {
		return false, "", spaceResolvedConfig{}, err
	}
	h.spaces.setMemberState(sp.ID, sessionID, bot.ID, func(ms *SpaceMemberState) {
		ms.AcpSessionID = openRes.AcpSessionID
		ms.SessionCwd = sessionCwd
		ms.Closed = false // a task that raced with closing brings the instance back
	})
	mVal, mLabel := extractModelFromConfigOptions(openRes.ConfigOptions, bot.ModelValue)
	tVal, tLabel := extractThoughtFromConfigOptions(openRes.ConfigOptions, bot.ThoughtValue)
	return openRes.Resumed, openRes.AcpSessionID, spaceResolvedConfig{
		modelLabel:   mLabel,
		modelValue:   mVal,
		thoughtLabel: tLabel,
		thoughtValue: tVal,
	}, nil
}

func (h *Host) closeSpaceMemberSession(spaceID, sessionID, botID string) {
	key := spaceSessionKey(spaceID, sessionID, botID)
	runKey := spaceRunKey(spaceID, sessionID)
	h.failSpaceQueue(spaceID, sessionID, botID, "成员会话已关闭")
	h.spaceMu.Lock()
	wasLive := false
	var run *spaceRun
	if rt, ok := h.spaceRuntimes[runKey]; ok {
		if sess, exists := rt.sessions[botID]; exists {
			wasLive = true
			run = sess.activeRun
			delete(rt.sessions, botID)
		}
	}
	h.spaceMu.Unlock()
	if run != nil {
		// Compensate the interrupted run so replays don't render it as
		// forever-streaming after the member is removed or replaced.
		h.emitSpace(runKey, stampSpaceActor(Event{
			"type":       "bot_run_end",
			"runId":      run.runID,
			"stopReason": "error",
			"error":      "成员会话已关闭",
			"t":          now(),
		}, run.botID, run.botName))
		if run.batchID != "" {
			h.recordBatchFailure(spaceID, sessionID, run.batchID, run.runID, "成员会话已关闭")
		}
	}
	if wasLive {
		if sc, err := h.sidecar(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			_ = sc.call(ctx, "close", map[string]any{"key": key}, nil)
			cancel()
		}
	}
}

var spaceDefaultSessionNameRe = regexp.MustCompile(`^会话 \d+$`)

func spaceAttachmentFallbackPreview(extraBlocks []Block) string {
	if len(extraBlocks) == 0 {
		return ""
	}
	for _, b := range extraBlocks {
		if b["type"] != "image" {
			return "[附件消息]"
		}
	}
	return "[图片消息]"
}

func (h *Host) sendSpaceMessage(ctx context.Context, spaceID, sessionID string, blocks []Block) error {
	return h.sendSpaceMessageWithOptions(ctx, spaceID, sessionID, blocks, SpaceSendOptions{})
}

func (h *Host) sendSpaceMessageWithOptions(ctx context.Context, spaceID, sessionID string, blocks []Block, opts SpaceSendOptions) error {
	strategy, err := normalizeSpaceStrategy(opts.Strategy)
	if err != nil {
		return err
	}
	interrupt := strategy == spaceStrategyInterrupt
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	if len(blocks) == 0 {
		return errors.New("消息不能为空")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sess.ID
	runKey := spaceRunKey(spaceID, sessionID)

	trimmedKey := strings.TrimSpace(opts.IdempotencyKey)
	scope := "space"
	if strategy != spaceStrategyQueue {
		scope = "space_" + strategy
	}
	msgID, duplicate, waitErr, finishIdemp := h.idempotency.begin(scope, runKey, trimmedKey)
	if duplicate {
		return waitErr
	}
	committed := false
	var sendErr error
	defer func() {
		finishIdemp(sendErr, committed)
	}()
	var textParts []string
	var extraBlocks []Block
	for _, b := range blocks {
		if b["type"] == "text" {
			if s, _ := b["text"].(string); s != "" {
				textParts = append(textParts, s)
			}
		} else {
			extraBlocks = append(extraBlocks, b)
		}
	}
	text := strings.TrimSpace(strings.Join(textParts, "\n"))
	mentions := parseSpaceMentions(text, h.spaceMentionables(sp, sessionID))

	targetIDs := make([]string, 0, len(mentions)+1)
	if len(mentions) > 0 {
		for _, m := range mentions {
			targetIDs = append(targetIDs, spaceActorID(m.BotID, m.WorkerID))
		}
	} else {
		leadID := spaceLeaderTargetID(sp)
		if leadID == "" {
			return errors.New("协作空间没有可用的 Leader Agent")
		}
		targetIDs = append(targetIDs, leadID)
	}

	// Without a mention the Leader picks the members, and the instances are
	// created when its dispatch runs.
	spawn := strategy == spaceStrategySpawn && len(mentions) > 0
	if spawn {
		if err := h.checkSpaceSpawn(sp, sessionID, targetIDs); err != nil {
			sendErr = err
			return err
		}
	}

	userEv := Event{
		"type":   "user_message",
		"id":     msgID,
		"blocks": blocks,
		"t":      now(),
	}
	if opts.Strategy != "" && !opts.implicit {
		userEv["strategy"] = strategy
	}
	if trimmedKey != "" {
		userEv["idempotencyKey"] = trimmedKey
	}
	if len(mentions) > 0 {
		userEv["mentions"] = mentions
	}
	stamped, err := h.emitSpace(runKey, userEv)
	if err != nil {
		sendErr = err
		return err
	}
	committed = true
	var msgSeq int64
	if len(stamped) > 0 {
		msgSeq = eventSeq(stamped[len(stamped)-1])
	}

	// Auto-name a default-named session from its first user message and stamp its preview immediately.
	preview := oneLine(text, 80)
	if preview == "" {
		preview = spaceAttachmentFallbackPreview(extraBlocks)
	}
	if spaceDefaultSessionNameRe.MatchString(sess.Name) {
		if title := cleanTitle(text, 120); title != "" {
			_, _ = h.spaces.renameSession(spaceID, sessionID, title)
		} else if preview != "" {
			_, _ = h.spaces.renameSession(spaceID, sessionID, preview)
		}
	}
	if preview != "" {
		_ = h.spaces.updateSessionPreview(spaceID, sessionID, preview)
	}
	updated, _ := h.spaces.update(spaceID, func(s *Space) {
		s.UpdatedAt = now()
		if preview != "" {
			s.Preview = preview
		}
	})
	h.pushSpaceMeta(updated)

	// Routing: explicit @ mentions go directly to mentioned actors; otherwise default to Leader Agent.
	// One user message owns one wake chain, shared by every actor it starts.
	chainID := "chain-" + newID()
	defaultSource := "lead"
	if len(mentions) > 0 {
		defaultSource = "mention"
	}
	source := defaultSource
	if interrupt {
		source = "interrupt"
	}
	if spawn {
		type spawnItem struct {
			workerID string
			err      error
		}
		h.spaceMu.Lock()
		rt := h.spaceRuntimeLocked(runKey)
		if rt == nil || rt.closing {
			h.spaceMu.Unlock()
			return errors.New("协作会话已关闭")
		}
		cancelGen := rt.cancelGen
		results := make([]spawnItem, 0, len(targetIDs))
		spawnedIDs := make([]string, 0, len(targetIDs))
		for _, tid := range targetIDs {
			workerID, err := h.reserveSpaceWorkerLocked(sp, rt, sessionID, spaceRoleID(tid))
			results = append(results, spawnItem{workerID: workerID, err: err})
			if err == nil {
				spawnedIDs = append(spawnedIDs, workerID)
			}
		}
		if len(spawnedIDs) > 0 {
			arb := registerSpaceMsgArbitrationLocked(rt, msgSeq, chainID, spawnedIDs, spaceLeaderTargetID(sp))
			for _, id := range spawnedIDs {
				if arb != nil {
					arb.launched[id] = true
				}
			}
		}
		h.spaceMu.Unlock()
		for _, res := range results {
			if res.err != nil {
				h.emitSpace(runKey, Event{"type": "notice", "level": "warn", "text": "未能新开并行实例：" + res.err.Error(), "t": now()})
				continue
			}
			h.noticeSpaceSpawned(runKey, res.workerID)
			h.startReservedSpaceWorker(&spaceInvoke{
				spaceID:           spaceID,
				sessionID:         sessionID,
				botID:             res.workerID,
				runID:             "run-" + newID(),
				source:            source,
				instruction:       text,
				extraBlocks:       extraBlocks,
				chainID:           chainID,
				triggerSeq:        msgSeq,
				messageID:         msgID,
				expectedCancelGen: cancelGen,
			})
		}
		return nil
	}

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return errors.New("协作会话已关闭")
	}
	arb := registerSpaceMsgArbitrationLocked(rt, msgSeq, chainID, targetIDs, spaceLeaderTargetID(sp))
	launchTargets := make([]string, 0, len(targetIDs))
	for _, tid := range targetIDs {
		if arb != nil {
			if arb.launched[tid] {
				continue
			}
			arb.launched[tid] = true
		}
		launchTargets = append(launchTargets, tid)
	}
	if !interrupt {
		rt.pendingStarts += len(launchTargets)
	}
	h.spaceMu.Unlock()

	if interrupt {
		var interrupted []string
		for _, tid := range launchTargets {
			hit, err := h.interruptSpaceWorkerWith(ctx, defaultSource, &spaceInvoke{
				spaceID:           spaceID,
				sessionID:         sessionID,
				botID:             tid,
				runID:             "run-" + newID(),
				source:            source,
				instruction:       text,
				extraBlocks:       extraBlocks,
				chainID:           chainID,
				triggerSeq:        msgSeq,
				messageID:         msgID,
				expectedCancelGen: currentSpaceCancelGen,
			})
			if err != nil {
				return err
			}
			if hit {
				interrupted = append(interrupted, "@"+h.spaceActorName(sp, tid))
			}
		}
		h.noticeSpaceInterrupted(runKey, interrupted)
		return nil
	}

	for _, targetID := range launchTargets {
		tid := targetID
		h.launchSpaceBotReserved(spaceID, sessionID, func(release func()) {
			h.runSpaceInvoke(context.WithoutCancel(ctx), &spaceInvoke{
				spaceID:           spaceID,
				sessionID:         sessionID,
				botID:             tid,
				runID:             "run-" + newID(),
				source:            source,
				instruction:       text,
				extraBlocks:       extraBlocks,
				chainID:           chainID,
				triggerSeq:        msgSeq,
				messageID:         msgID,
				expectedCancelGen: currentSpaceCancelGen,
			}, release)
		})
	}
	return nil
}

// goSpaceBot runs a space bot invocation in the background. In-flight runs are
// tracked so stopSpaceRuns can drain them before the data dir is torn down.
func (h *Host) goSpaceBot(fn func()) bool {
	h.spaceRunMu.Lock()
	if h.spaceRunStop {
		h.spaceRunMu.Unlock()
		return false
	}
	h.spaceRunWG.Add(1)
	h.spaceRunMu.Unlock()
	go func() {
		defer h.spaceRunWG.Done()
		fn()
	}()
	return true
}

func (h *Host) launchSpaceBot(spaceID, sessionID string, fn func(release func())) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return
	}
	rt.pendingStarts++
	h.spaceMu.Unlock()
	h.launchSpaceBotReserved(spaceID, sessionID, fn)
}

// launchSpaceBotReserved spawns a goroutine for an already-reserved pendingStarts
// slot and guarantees the slot is released on early abort or shutdown.
func (h *Host) launchSpaceBotReserved(spaceID, sessionID string, fn func(release func())) {
	runKey := spaceRunKey(spaceID, sessionID)
	var once sync.Once
	release := func() {
		once.Do(func() {
			h.spaceMu.Lock()
			if rt := h.spaceRuntimes[runKey]; rt != nil && rt.pendingStarts > 0 {
				rt.pendingStarts--
			}
			h.spaceMu.Unlock()
		})
	}
	if !h.goSpaceBot(func() {
		defer release()
		fn(release)
	}) {
		release()
	}
}

// stopSpaceRuns refuses new space bot invocations and waits for the running
// ones to return. Tests call it before removing their temp data dir.
func (h *Host) stopSpaceRuns() {
	h.spaceRunMu.Lock()
	h.spaceRunStop = true
	h.spaceRunMu.Unlock()
	h.spaceRunWG.Wait()
}

func (h *Host) invokeSpaceBot(
	ctx context.Context,
	spaceID, sessionID, botID, runID, source, instruction string,
	extraBlocks []Block,
	hop int,
	batchID, dispatchedBy string,
	triggerSeq int64,
	expectedCancelGen int,
	chainID string,
) {
	h.invokeSpaceBotWithRelease(ctx, spaceID, sessionID, botID, runID, source, instruction, extraBlocks, hop, batchID, dispatchedBy, triggerSeq, expectedCancelGen, chainID, nil)
}

func (h *Host) invokeSpaceBotWithRelease(
	ctx context.Context,
	spaceID, sessionID, botID, runID, source, instruction string,
	extraBlocks []Block,
	hop int,
	batchID, dispatchedBy string,
	triggerSeq int64,
	expectedCancelGen int,
	chainID string,
	releasePending func(),
) {
	h.runSpaceInvoke(ctx, &spaceInvoke{
		spaceID:           spaceID,
		sessionID:         sessionID,
		botID:             botID,
		runID:             runID,
		source:            source,
		instruction:       instruction,
		extraBlocks:       extraBlocks,
		hop:               hop,
		chainID:           chainID,
		batchID:           batchID,
		dispatchedBy:      dispatchedBy,
		triggerSeq:        triggerSeq,
		expectedCancelGen: expectedCancelGen,
	}, releasePending)
}

// runSpaceInvoke runs one request, or queues it when its member is busy.
func (h *Host) runSpaceInvoke(ctx context.Context, inv *spaceInvoke, releasePending func()) {
	spaceID, sessionID, botID, runID := inv.spaceID, inv.sessionID, inv.botID, inv.runID
	source, instruction, extraBlocks := inv.source, inv.instruction, inv.extraBlocks
	hop, chainID, batchID, dispatchedBy := inv.hop, inv.chainID, inv.batchID, inv.dispatchedBy
	triggerSeq, expectedCancelGen := inv.triggerSeq, inv.expectedCancelGen
	claimedSession := false
	defer func() {
		if !claimedSession {
			h.clearSpaceWorkerStarting(spaceID, sessionID, botID)
		}
	}()
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return
	}
	if runID == "" {
		runID = "run-" + newID()
	}
	if chainID == "" {
		chainID = "chain-" + newID()
	}
	runKey := spaceRunKey(spaceID, sessionID)
	bot, isLead, isDedicatedLeader, ok := h.resolveSpaceActor(sp, botID)
	if !ok {
		h.emitSpace(runKey, Event{"type": "notice", "level": "error", "text": fmt.Sprintf("成员不存在：%s", botID), "t": now()})
		h.recordBatchFailure(spaceID, sessionID, batchID, runID, "成员不存在")
		return
	}
	agentName := bot.AgentID
	if a, aok := h.agent(bot.AgentID); aok {
		agentName = a.Name
	}

	if _, err := h.resolveSpaceSessionWorkspaceDir(&sp, sessionID, true); err != nil {
		h.emitSpace(runKey, Event{"type": "notice", "level": "error", "text": err.Error(), "t": now()})
		h.recordBatchFailure(spaceID, sessionID, batchID, runID, err.Error())
		return
	}
	sf, err := h.ensureSpaceFiles(sp)
	if err != nil {
		h.emitSpace(runKey, Event{"type": "notice", "level": "error", "text": err.Error(), "t": now()})
		h.recordBatchFailure(spaceID, sessionID, batchID, runID, err.Error())
		return
	}
	ssf, err := h.ensureSpaceSessionFiles(sp, sessionID)
	if err != nil {
		h.emitSpace(runKey, Event{"type": "notice", "level": "error", "text": err.Error(), "t": now()})
		h.recordBatchFailure(spaceID, sessionID, batchID, runID, err.Error())
		return
	}
	var bf BotFiles
	if !isDedicatedLeader {
		bf, err = h.ensureBotFiles(spaceRoleID(bot.ID))
		if err != nil {
			h.emitSpace(runKey, Event{"type": "notice", "level": "error", "text": err.Error(), "t": now()})
			h.recordBatchFailure(spaceID, sessionID, batchID, runID, err.Error())
			return
		}
	}

	_, slot := splitSpaceWorkerID(bot.ID)
	bf.memoryReadOnly = slot > 1

	// Atomically claim the member's session. A busy member enqueues the request
	// instead of dropping it, so user messages, dispatches and callbacks all
	// survive an ongoing turn.
	h.spaceMu.Lock()
	h.waitSpaceWorkerResumedLocked(runKey, botID)
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return
	}
	if expectedCancelGen != currentSpaceCancelGen && rt.cancelGen != expectedCancelGen {
		h.spaceMu.Unlock()
		// The queue entry was already popped by pumpSpaceQueue; keep the next
		// one moving instead of wedging the member on a stale generation.
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		return
	}
	cancelGen := rt.cancelGen
	sess := rt.sessions[botID]
	if sess != nil && (sess.activeRun != nil || sess.connecting != nil || sess.status == "running") {
		queued := *inv
		queued.runID, queued.chainID = runID, chainID
		candidate := &queued
		if coalesced, queueLen := coalesceSpaceQueueLocked(sess, candidate); coalesced {
			h.spaceMu.Unlock()
			h.persistSpaceRuntime(spaceID, sessionID)
			if releasePending != nil {
				releasePending()
			}
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "info",
				"text":  fmt.Sprintf("@%s 已有待执行的同类唤醒，本次请求已合并（队列共 %d 项）", bot.Name, queueLen),
				"t":     now(),
			})
			h.pushSpaceLive(spaceID, sessionID)
			return
		}
		// An interrupt that lost the member to another start keeps its place at the
		// head of the queue and is never dropped by the queue limit.
		if source == "interrupt" || inv.front {
			sess.queue = append([]*spaceInvoke{candidate}, sess.queue...)
			h.spaceMu.Unlock()
			h.persistSpaceRuntime(spaceID, sessionID)
			if releasePending != nil {
				releasePending()
			}
			h.pushSpaceLive(spaceID, sessionID)
			return
		}
		if len(sess.queue) >= maxSpaceQueue {
			h.spaceMu.Unlock()
			h.emitSpace(runKey, addSpaceCancelledMessages(Event{
				"type":  "notice",
				"level": "warn",
				"text":  fmt.Sprintf("@%s 的任务队列已满（%d 项），本次请求被丢弃", bot.Name, len(sess.queue)),
				"t":     now(),
			}, inv))
			h.recordBatchFailure(spaceID, sessionID, batchID, runID, "任务队列已满")
			return
		}
		sess.queue = append(sess.queue, candidate)
		queueLen := len(sess.queue)
		h.spaceMu.Unlock()
		h.persistSpaceRuntime(spaceID, sessionID)
		if releasePending != nil {
			releasePending()
		}
		if source == "lead" || source == "mention" {
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "info",
				"text":  fmt.Sprintf("@%s 正在执行上一项任务，本次请求已排队（第 %d 位）", bot.Name, queueLen),
				"t":     now(),
			})
		}
		h.pushSpaceLive(spaceID, sessionID)
		return
	}
	rt.calls.Add(1)
	defer rt.calls.Done()
	wasReady := false
	readySessionID := ""
	openCtx, openCancel := context.WithCancel(ctx)
	stopCloseCancel := context.AfterFunc(rt.closeCtx, openCancel)
	defer stopCloseCancel()
	if sess == nil {
		sess = &spaceMemberSession{
			botID:         botID,
			status:        "connecting",
			connecting:    make(chan struct{}),
			connectCancel: openCancel,
			pending:       map[string]bool{},
		}
		rt.sessions[botID] = sess
	} else {
		wasReady = sess.status == "ready" && sess.acpSessionID != ""
		if wasReady {
			readySessionID = sess.acpSessionID
		}
		sess.status = "connecting"
		sess.errMsg = ""
		sess.connectErr = nil
		sess.cancelRequestedAt = 0
		sess.connecting = make(chan struct{})
		sess.connectCancel = openCancel
	}
	sess.starting = false
	sess.lastActiveAt = now()
	claimedSession = true
	h.spaceMu.Unlock()
	defer openCancel()
	if releasePending != nil {
		releasePending()
	}
	h.pushSpaceLive(spaceID, sessionID)
	claimed := sess

	resumed := wasReady
	openSessionID := readySessionID
	var openCfg spaceResolvedConfig
	var connErr error
	useWorktree := h.shouldUseSpaceWorktree(sp, sessionID, bot.ID, isLead, batchID)
	if !wasReady {
		resumed, openSessionID, openCfg, connErr = h.connectSpaceSessionWithWorktree(openCtx, sp, sessionID, bot, isLead, useWorktree)
	}
	if connErr != nil {
		h.spaceMu.Lock()
		rtNow := h.spaceRuntimes[runKey]
		cancelledWhileConnecting := openCtx.Err() != nil || errors.Is(connErr, context.Canceled) || rtNow == nil || rtNow.closing || rtNow.cancelGen != cancelGen
		if rtNow != nil && !rtNow.closing && rtNow.sessions[botID] == claimed {
			sess.connectCancel = nil
			sess.cancelRequestedAt = 0
			if sess.connecting != nil {
				if cancelledWhileConnecting {
					if sess.acpSessionID != "" {
						sess.status = "ready"
					} else {
						sess.status = "idle"
					}
					sess.errMsg = ""
					sess.connectErr = nil
				} else {
					sess.status = "error"
					sess.errMsg = connErr.Error()
					sess.connectErr = connErr
				}
				close(sess.connecting)
				sess.connecting = nil
			}
		}
		h.spaceMu.Unlock()
		h.pushSpaceLive(spaceID, sessionID)
		if cancelledWhileConnecting {
			// Stopping one member must still settle its batch, or the Leader waits forever.
			h.recordBatchFailure(spaceID, sessionID, batchID, runID, "已取消")
			h.pumpSpaceQueue(spaceID, sessionID, botID)
			return
		}
		errStartEv := stampSpaceActor(Event{
			"type":      "bot_run_start",
			"runId":     runID,
			"agentId":   bot.AgentID,
			"agentName": agentName,
			"isLead":    isLead,
			"source":    source,
			"t":         now(),
		}, bot.ID, bot.Name)
		if inv.messageID != "" {
			errStartEv["triggerMessageId"] = inv.messageID
		}
		if source == "dispatch" || source == "handoff" {
			errStartEv["task"] = strings.TrimSpace(instruction)
			errStartEv["dispatchedBy"] = dispatchedBy
		}
		h.emitSpace(runKey, errStartEv)
		h.emitSpace(runKey, stampSpaceActor(Event{
			"type":       "bot_run_end",
			"runId":      runID,
			"stopReason": "error",
			"error":      connErr.Error(),
			"t":          now(),
		}, bot.ID, bot.Name))
		h.recordBatchFailure(spaceID, sessionID, batchID, runID, connErr.Error())
		h.failSpaceQueue(spaceID, sessionID, botID, connErr.Error())
		h.maybeNotifySpaceSessionDone(spaceID, sessionID, bot.ID, bot.Name, "error", connErr.Error())
		return
	}

	// Build prompt with lazy hash sync + delta messages.
	ms := h.spaces.memberState(spaceID, sessionID, bot.ID)
	hashes := computeSpacePromptHashes(sp, sf, ssf, bf, isLead, isDedicatedLeader)
	freshSession := !resumed || ms.RosterHash == ""
	snapshotSeq := h.spaces.latestSeq(runKey)
	afterSeq := ms.LastSeenSeq
	beforeSeq := int64(0)
	digestLimit := 16
	switch source {
	case "mention", "lead", "interrupt":
		beforeSeq = triggerSeq
	case "summarize":
		// Summarize must see recent history regardless of the leader's own read
		// cursor: right after a turn LastSeenSeq == latestSeq, which used to
		// produce an empty digest and pointless summarize runs.
		afterSeq = 0
		beforeSeq = triggerSeq
		digestLimit = 40
	}
	if freshSession {
		afterSeq = 0
	}
	digestBeforeSeq := beforeSeq
	readSeq := snapshotSeq
	if beforeSeq > 0 {
		readSeq = beforeSeq
	} else if snapshotSeq > 0 {
		digestBeforeSeq = snapshotSeq + 1
	}
	if readSeq < ms.LastSeenSeq {
		readSeq = ms.LastSeenSeq
	}
	allEvents := h.spaces.recentTranscript(runKey, afterSeq, digestBeforeSeq, digestLimit)
	digest := ""
	handoffNote := ""
	if slot > 1 && freshSession {
		// A new parallel instance knows nothing yet: one bounded hand-off replaces
		// the usual digest of recent messages.
		excludeID := bot.ID
		if ms.LastSeenSeq > 0 {
			// It worked before but its agent could not resume: its own replies are
			// all it has left to pick up from.
			excludeID = ""
		}
		recent := extractRecentSpaceDigestLimited(allEvents, afterSeq, digestBeforeSeq, digestLimit, excludeID, 400)
		handoffNote = buildSpaceContextHandoff(bot, inv.handoff, recent, h.spaceInstanceOverview(sp, sessionID, bot.ID))
	} else {
		digest = extractRecentSpaceDigestForBot(allEvents, afterSeq, digestBeforeSeq, digestLimit, bot.ID)
		handoffNote = leaderHandoffNote(inv.handoff)
	}
	promptInstruction := instruction
	if handoffNote != "" {
		promptInstruction = handoffNote + "\n\n" + instruction
	}

	promptText := buildSpaceMemberPrompt(sp, bot, sf, ssf, bf, ms, hashes, freshSession, digest, source, promptInstruction)
	if inv.interrupted && source != "interrupt" {
		promptText = "【你当前这一轮任务已被打断，请停止被打断的任务，优先执行下面的新任务；已有的排队任务仍会在之后依次执行】\n\n" + promptText
	}
	if isLead {
		if hint := h.spaceLeaderDispatchHint(sp, sessionID, source, triggerSeq); hint != "" {
			promptText = hint + "\n\n" + promptText
		}
	}
	if ms.WorktreePath != "" {
		promptText = fmt.Sprintf("【独立 Worktree 隔离】你当前运行在独立 Git Worktree 目录 `%s`（分支 `%s`，基准 `%s`）。请仅在此 Worktree 内修改文件，必要时调用 `space_claim` 声明正在编辑的文件或任务以避免与其他 Worker 冲突。\n\n", ms.WorktreePath, ms.WorktreeBranch, ms.WorktreeBase) + promptText
	}
	if arbHint := h.spaceArbitrationHint(runKey, bot.ID, triggerSeq); arbHint != "" {
		promptText = arbHint + "\n\n" + promptText
	}
	promptBlocks := append([]Block{{"type": "text", "text": promptText}}, extraBlocks...)

	// Register active run & emit bot_run_start.
	run := &spaceRun{
		runID:        runID,
		spaceID:      spaceID,
		sessionID:    sessionID,
		botID:        bot.ID,
		botName:      bot.Name,
		isLead:       isLead,
		source:       source,
		task:         instruction,
		hop:          hop,
		chainID:      chainID,
		batchID:      batchID,
		dispatchedBy: dispatchedBy,
		startedAt:    now(),
		triggerSeq:   triggerSeq,
		messageID:    inv.messageID,
		readSeq:      readSeq,
		extraBlocks:  extraBlocks,
		handoff:      inv.handoff,
		cancelGen:    cancelGen,
		handoffs:     map[string]*spaceHandoff{},
	}

	// Settle the connect result and register the run in ONE critical section so
	// no other invoke can slip in between "ready" and "running".
	h.spaceMu.Lock()
	rt = h.spaceRuntimes[runKey]
	registered := false
	cancelledBeforeStart := rt == nil || rt.closing || rt.cancelGen != cancelGen || openCtx.Err() != nil
	if !cancelledBeforeStart {
		sess = rt.sessions[bot.ID]
		if sess == claimed {
			sess.status = "running"
			sess.errMsg = ""
			sess.cancelRequestedAt = 0
			sess.connectCancel = nil
			sess.acpSessionID = openSessionID
			if openCfg.modelLabel != "" {
				sess.model = openCfg.modelLabel
			}
			if openCfg.modelValue != "" {
				sess.modelValue = openCfg.modelValue
			}
			if openCfg.thoughtLabel != "" {
				sess.thought = openCfg.thoughtLabel
			}
			if openCfg.thoughtValue != "" {
				sess.thoughtValue = openCfg.thoughtValue
			}
			if sess.connecting != nil {
				close(sess.connecting)
				sess.connecting = nil
			}
			sess.activeRun = run
			h.registerSpaceRunLeaseLocked(rt, run)
			registered = true
		}
	} else if rt != nil && !rt.closing && rt.sessions[bot.ID] == claimed {
		// Cancelled while preparing: release the claim cleanly so the member never wedges in "connecting".
		claimed.connectCancel = nil
		claimed.cancelRequestedAt = 0
		if openSessionID != "" {
			claimed.acpSessionID = openSessionID
		}
		if claimed.acpSessionID != "" {
			claimed.status = "ready"
		} else {
			claimed.status = "idle"
		}
		claimed.errMsg = ""
		if claimed.connecting != nil {
			close(claimed.connecting)
			claimed.connecting = nil
		}
	}
	h.spaceMu.Unlock()
	if !registered {
		if cancelledBeforeStart {
			h.recordBatchFailure(spaceID, sessionID, batchID, runID, "已取消")
			h.pushSpaceLive(spaceID, sessionID)
			h.pumpSpaceQueue(spaceID, sessionID, botID)
		}
		// The claimed session was closed or cancelled while preparing; do not start the run.
		return
	}
	h.persistSpaceRuntime(spaceID, sessionID)
	if batchID != "" {
		_, _ = h.acquireSpaceClaim(spaceID, sessionID, bot.ID, bot.Name, runID, batchID, "task", batchID+":"+bot.ID, defaultSpaceClaimTTL)
	}

	// Advance LastSeenSeq only to this run's prompt snapshot watermark (readSeq),
	// never to latestSeq, so concurrent peer/user messages arriving after readSeq
	// remain visible to the next turn.
	h.spaces.setMemberState(spaceID, sessionID, bot.ID, func(s *SpaceMemberState) {
		if openSessionID != "" {
			s.AcpSessionID = openSessionID
		}
		if run.readSeq > s.LastSeenSeq {
			s.LastSeenSeq = run.readSeq
		}
		s.SnapshotSeq = run.readSeq
		s.PendingPeerDeltaSeq = 0
		s.SoulHash = hashes.soulHash
		s.MemoryHash = hashes.memoryHash
		s.SessionMemoryHash = hashes.sessionMemoryHash
		s.SessionBoardHash = hashes.sessionBoardHash
		s.RosterHash = hashes.rosterHash
		s.LeaderHash = hashes.leaderHash
		s.BotFilesHash = hashes.botFilesHash
		s.RulesHash = hashes.rulesHash
	})

	startEv := stampSpaceActor(Event{
		"type":      "bot_run_start",
		"runId":     runID,
		"agentId":   bot.AgentID,
		"agentName": agentName,
		"isLead":    run.isLead,
		"source":    source,
		"t":         run.startedAt,
	}, bot.ID, bot.Name)
	if inv.messageID != "" {
		startEv["triggerMessageId"] = inv.messageID
	}
	if source == "dispatch" || source == "handoff" {
		startEv["task"] = strings.TrimSpace(instruction)
		startEv["dispatchedBy"] = dispatchedBy
	}
	h.emitSpace(runKey, startEv)
	h.pushSpaceLive(spaceID, sessionID)

	sc, err := h.sidecar()
	if err == nil {
		h.spaceMu.Lock()
		current := h.spaceRuntimes[runKey]
		canPrompt := current == rt && !rt.closing && rt.cancelGen == cancelGen && rt.sessions[bot.ID] == claimed && claimed.activeRun == run
		h.spaceMu.Unlock()
		if !canPrompt || openCtx.Err() != nil {
			return
		}
		err = sc.call(openCtx, "prompt", map[string]any{
			"key":    spaceSessionKey(spaceID, sessionID, bot.ID),
			"blocks": promptBlocks,
		}, nil)
	}
	if err != nil {
		h.finishSpaceRun(spaceID, sessionID, bot.ID, Event{"type": "turn_end", "stopReason": "error", "error": err.Error()})
	}
}

func (h *Host) spaceAgentEvents(spaceID, sessionID, botID string, events []Event) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	liveChanged := false
	var keep []Event
	var turnEnd Event

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var sess *spaceMemberSession
	var run *spaceRun
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return
	}
	if rt != nil {
		sess = rt.sessions[botID]
		if sess != nil {
			run = sess.activeRun
		}
	}
	runID := ""
	botName := h.botDisplayName(botID)
	if botID == spaceLeaderBotID {
		botName = h.spaceLeaderDisplayName(sp)
	}
	if run != nil {
		runID = run.runID
		botName = run.botName
		h.touchSpaceRunLeaseLocked(rt, botID, run.runID)
	} else if sess != nil && sess.lastRun != nil {
		// The agent kept streaming after its run ended (post-turn
		// continuation): stamp late output with the finished run's id so the
		// transcript can still attach it to that run's bubble.
		runID = sess.lastRun.runID
		botName = sess.lastRun.botName
	}

	for _, e := range events {
		e["t"] = now()
		if runID != "" {
			e["runId"] = runID
		}
		stampSpaceActor(e, botID, botName)
		t, _ := e["type"].(string)
		switch t {
		case "config_update":
			if sess != nil {
				if opts, ok := e["configOptions"].([]any); ok {
					if mv, ml := extractModelFromConfigOptions(opts, ""); (ml != "" && ml != sess.model) || (mv != "" && mv != sess.modelValue) {
						if ml != "" {
							sess.model = ml
						}
						if mv != "" {
							sess.modelValue = mv
						}
						liveChanged = true
					}
					if tv, tl := extractThoughtFromConfigOptions(opts, ""); (tl != "" && tl != sess.thought) || (tv != "" && tv != sess.thoughtValue) {
						if tl != "" {
							sess.thought = tl
						}
						if tv != "" {
							sess.thoughtValue = tv
						}
						liveChanged = true
					}
				}
			}
			continue
		case "mode_update", "commands_update", "usage", "raw", "session_info":
			continue
		case "message_delta":
			if run != nil {
				if s, _ := e["text"].(string); s != "" {
					run.textBuf.WriteString(s)
				}
			}
		case "tool_call":
			if run != nil {
				run.toolCalls++
			}
		case "permission_request":
			if sess != nil {
				if rid, ok := e["requestId"].(string); ok {
					sess.pending[rid] = true
					if sess.pendingReqs == nil {
						sess.pendingReqs = map[string]Event{}
					}
					sess.pendingReqs[rid] = e
					liveChanged = true
				}
			}
		case "permission_resolved":
			if sess != nil {
				if rid, ok := e["requestId"].(string); ok {
					delete(sess.pending, rid)
					delete(sess.pendingReqs, rid)
					liveChanged = true
				}
			}
		case "turn_end":
			turnEnd = e
			continue
		}
		keep = append(keep, e)
	}
	if len(keep) > 0 && sess != nil {
		sess.lastAgentEventAt = now()
	}
	h.spaceMu.Unlock()

	if len(keep) > 0 {
		h.emitSpace(spaceRunKey(spaceID, sessionID), keep...)
		if h.opts.Notify != nil && (h.opts.HasMainWindow == nil || !h.opts.HasMainWindow()) {
			settings := h.getSettings()
			if settings.NotifyNeedYou {
				settled := map[string]bool{}
				for _, ev := range keep {
					if t, _ := ev["type"].(string); t == "permission_resolved" {
						if rid, _ := ev["requestId"].(string); rid != "" {
							settled[rid] = true
						}
					}
				}
				for _, ev := range keep {
					if t, _ := ev["type"].(string); t == "permission_request" {
						rid, _ := ev["requestId"].(string)
						if resolved, _ := ev["resolved"].(bool); !resolved && !settled[rid] {
							detail := ""
							if tc, ok := ev["toolCall"].(map[string]any); ok {
								if title, _ := tc["title"].(string); title != "" {
									detail = title
								} else if kind, _ := tc["kind"].(string); kind != "" {
									detail = kind
								}
							}
							if detail == "" {
								detail = "协作空间成员正在等待你确认工具权限，点击打开审批。"
							}
							spTitle := "协作空间"
							if sp, ok := h.spaces.get(spaceID); ok && sp.Name != "" {
								spTitle = sp.Name
							}
							target := "space:" + spaceID
							if sessionID != "" {
								target += "/" + sessionID
							}
							_ = h.opts.Notify(target, spTitle, "需要你的确认", detail, settings.NotifySound)
						}
					}
				}
			}
		}
	}
	if turnEnd != nil {
		h.finishSpaceRun(spaceID, sessionID, botID, turnEnd)
	} else if liveChanged {
		h.pushSpaceLive(spaceID, sessionID)
	}
}

func (h *Host) finishSpaceRun(spaceID, sessionID, botID string, turnEnd Event) {
	runKey := spaceRunKey(spaceID, sessionID)
	stopReason, _ := turnEnd["stopReason"].(string)
	errMsg, _ := turnEnd["error"].(string)
	forced, _ := turnEnd["forced"].(bool)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var run *spaceRun
	var handoffs []*spaceHandoff
	curCancelGen := 0
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return
	}
	rt.calls.Add(1)
	defer rt.calls.Done()
	if rt != nil {
		curCancelGen = rt.cancelGen
		if sess, ok := rt.sessions[botID]; ok {
			run = sess.activeRun
			sess.activeRun = nil
			if run != nil {
				if run.chainID == "" {
					run.chainID = run.runID
				}
				run.endedAt = now()
				run.endErr = errMsg
				if stopReason == "cancelled" || run.cancelGen != curCancelGen {
					run.cancelled = true
				}
				sess.lastRun = run
				h.releaseSpaceRunLeaseLocked(rt, botID, run.runID)
				// Consume every space_wake accepted during this run in the same
				// critical section that retires it, so a concurrent late tool
				// call can never wake the target twice.
				for _, ho := range run.handoffs {
					if !ho.sent {
						ho.sent = true
						handoffs = append(handoffs, ho)
					}
				}
			}
			if forced {
				sess.acpSessionID = ""
				sess.status = "idle"
			} else if sess.status == "running" {
				sess.status = "ready"
			}
			sess.cancelRequestedAt = 0
			sess.lastActiveAt = now()
			sess.pending = map[string]bool{}
			sess.pendingReqs = nil
			if run != nil && run.textBuf.Len() > 0 {
				sess.autoRetryUsed = false
			}
		}
	}
	h.spaceMu.Unlock()

	if run == nil {
		h.pushSpaceLive(spaceID, sessionID)
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		return
	}

	durationMs := int64(0)
	if run.startedAt > 0 {
		durationMs = now() - run.startedAt
	}
	endEv := stampSpaceActor(Event{
		"type":       "bot_run_end",
		"runId":      run.runID,
		"stopReason": stopReason,
		"t":          now(),
	}, run.botID, run.botName)
	if errMsg != "" {
		endEv["error"] = errMsg
	}
	if durationMs > 0 {
		endEv["durationMs"] = durationMs
	}
	rawOutput := run.textBuf.String()
	cleanOutput := stripSpaceDispatchBlocks(rawOutput)
	var dupOf *spacePublishedOutput
	var dupSim float64
	if !run.cancelled && stopReason == "end_turn" && errMsg == "" && cleanOutput != "" {
		dupOf, dupSim = h.detectAndRecordSpaceOutput(runKey, run, cleanOutput)
		if dupOf != nil {
			endEv["duplicateOf"] = dupOf.runID
			endEv["duplicateBotName"] = dupOf.botName
			endEv["duplicateSimilarity"] = dupSim
		}
	}
	hasPeerDelta, maxPeerSeq := h.spacePeerDeltaSince(runKey, botID, run.readSeq)
	if hasPeerDelta {
		endEv["peerDeltaPendingSeq"] = maxPeerSeq
	}
	h.emitSpace(runKey, endEv)
	h.syncSpaceSessionBoardFromDisk(spaceID, sessionID)
	if dupOf != nil {
		h.emitSpace(runKey, Event{
			"type":  "notice",
			"level": "info",
			"text":  fmt.Sprintf("检测到 @%s 的回复与 @%s 高度重复（%.0f%%），已抑制重复连锁派发", run.botName, dupOf.botName, dupSim*100),
			"t":     now(),
		})
	}

	// Re-check after emitting bot_run_end so we only advance LastSeenSeq past
	// this run's output when no peer/user messages arrived during execution.
	hasPeerDelta, maxPeerSeq = h.spacePeerDeltaSince(runKey, botID, run.readSeq)
	latestSeq := h.spaces.latestSeq(runKey)
	h.spaces.setMemberState(spaceID, sessionID, botID, func(s *SpaceMemberState) {
		if hasPeerDelta {
			// Preserve the read watermark so peer messages arriving during the
			// run are guaranteed to be injected as delta on the next prompt.
			if run.readSeq > s.LastSeenSeq {
				s.LastSeenSeq = run.readSeq
			}
			if maxPeerSeq > s.PendingPeerDeltaSeq {
				s.PendingPeerDeltaSeq = maxPeerSeq
			}
		} else {
			if latestSeq > s.LastSeenSeq {
				s.LastSeenSeq = latestSeq
			}
			s.PendingPeerDeltaSeq = 0
		}
	})

	// A forced kill (silence watchdog or double-stop) disposed the agent-side
	// session; drop the persisted resume id so the next invoke starts a fresh
	// session instead of resuming a likely-wedged one.
	if forced {
		h.spaces.setMemberState(spaceID, sessionID, botID, func(s *SpaceMemberState) {
			s.AcpSessionID = ""
			s.SessionCwd = ""
		})
	}

	// Update space preview from clean bot response text.
	h.spaces.update(spaceID, func(sp *Space) {
		sp.UpdatedAt = now()
		if p := oneLine(cleanOutput, 80); p != "" {
			sp.Preview = run.botName + ": " + p
		}
	})
	if p := oneLine(cleanOutput, 80); p != "" {
		// Keep the trailing "名字: " off the preview when a turn produced no
		// output (e.g. a short-circuited empty end_turn).
		_ = h.spaces.updateSessionPreview(spaceID, sessionID, run.botName+": "+p)
	}
	h.pushSpaceLive(spaceID, sessionID)
	h.releaseSpaceRunClaims(spaceID, sessionID, run.runID)
	h.persistSpaceRuntime(spaceID, sessionID)

	// A locally cancelled worker still owes its batch a terminal result. Global
	// cancellation changes the generation and drops the whole batch instead.
	if run.cancelGen != curCancelGen || stopReason == "cancelled" {
		if run.cancelGen == curCancelGen && run.batchID != "" {
			if errMsg == "" {
				errMsg = "已取消"
			}
			h.completeBatchWorker(spaceID, sessionID, run.batchID, run.runID, cleanOutput, errMsg)
		}
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		return
	}

	if dupOf != nil && run.batchID == "" {
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		h.maybeNotifySpaceSessionDone(spaceID, sessionID, run.botID, run.botName, stopReason, errMsg)
		return
	}

	// Short-circuited empty turn: a sub-second end_turn with no text and no
	// tool calls is the signature of an agent that resolved a prompt received
	// while its previous turn was still streaming (CodeBuddy answers mid-turn
	// prompts this way and replies later via out-of-band updates). Surface it
	// instead of leaving a silent empty bubble, and retry once if the late
	// reply never shows up.
	if stopReason == "end_turn" && errMsg == "" && run.textBuf.Len() == 0 && run.toolCalls == 0 &&
		durationMs > 0 && durationMs < 5_000 && run.batchID == "" &&
		(run.source == "mention" || run.source == "lead" || run.source == "handoff") {
		endAt := now()
		h.emitSpace(runKey, Event{
			"type":  "notice",
			"level": "info",
			"text": fmt.Sprintf("@%s 本次回复为空（%dms 内 end_turn）：它上一回合可能仍在后台执行，回复或将稍后到达；若持续无输出将自动重试一次",
				run.botName, durationMs),
			"t": endAt,
		})
		h.scheduleSpaceEmptyRetry(run, endAt)
	}

	// 1) If this was a Worker run inside a dispatch batch, report back to the batch.
	if run.batchID != "" {
		h.completeBatchWorker(spaceID, sessionID, run.batchID, run.runID, cleanOutput, errMsg)
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		h.maybeNotifySpaceSessionDone(spaceID, sessionID, run.botID, run.botName, stopReason, errMsg)
		return
	}

	// Parse Lead dispatches before launching handoffs: a target that is woken
	// through space_wake may also appear in <dispatch>, and its structured task
	// must be merged into the handoff instead of being silently dropped.
	sp, spOK := h.spaces.get(spaceID)
	var dispatches []spaceDispatchItem
	var diag spaceDispatchDiag
	wantDispatch := run.isLead && stopReason == "end_turn"
	if wantDispatch && spOK {
		dispatches, diag = parseSpaceDispatches(rawOutput, sp, h.getSettings().Bots)
	}
	// The strategy the user picked for the message behind this turn. It wins over
	// whatever the Leader wrote, and space_wake must not bypass it either.
	lockedStrategy := ""
	if len(dispatches) > 0 || len(handoffs) > 0 {
		lockedStrategy = h.lockedSpaceStrategy(run)
	}
	if lockedStrategy != spaceStrategySpawn {
		dispatches = h.dropUnknownSpaceWorkers(sp, sessionID, dispatches, &diag)
	}
	// Only plain queued tasks may be merged into a space_wake of the same member.
	mergeable := func(d spaceDispatchItem) bool {
		return lockedStrategy != "" || d.Strategy == ""
	}

	// space_wake is an explicit tool call, so hand off regardless of how the
	// turn ended (max_tokens included). Cancelled/stale runs returned above and
	// never reach this point. Batch workers report through completeBatchWorker.
	// When the space enables ApproveDispatch, Leader-initiated handoffs are folded
	// into the approval proposal instead of waking workers immediately.
	wokenTargets := map[string]bool{}
	var gatedHandoffItems []spaceDispatchItem
	if len(handoffs) > 0 && spOK {
		mergedTasks := map[string][]string{}
		for _, d := range dispatches {
			if mergeable(d) {
				mergedTasks[d.actorID()] = append(mergedTasks[d.actorID()], d.Task)
			}
		}
		for _, ho := range handoffs {
			target, ok := h.resolveSpaceWakeInstance(sp, sessionID, ho.targetID)
			if !ok {
				h.emitSpace(runKey, Event{
					"type":  "notice",
					"level": "warn",
					"text":  fmt.Sprintf("space_wake 目标「%s」已不是本空间成员，移交已忽略", ho.targetName),
					"t":     now(),
				})
				continue
			}
			wokenTargets[target.ID] = true
			if run.isLead && (sp.ApproveDispatch || lockedStrategy != "") {
				task := strings.TrimSpace(ho.reason)
				if tasks := mergedTasks[target.ID]; len(tasks) > 0 {
					if task != "" {
						task += "\n"
					}
					task += strings.Join(tasks, "\n")
				}
				if task == "" {
					task = "接手推进当前协作任务"
				}
				gatedHandoffItems = append(gatedHandoffItems, spaceDispatchItem{To: spaceRoleID(target.ID), WorkerID: spaceWorkerField(target.ID), Task: task})
				continue
			}
			var extra strings.Builder
			if tasks := mergedTasks[target.ID]; len(tasks) > 0 {
				extra.WriteString("\n\n[同时派发的任务]\n")
				for _, task := range tasks {
					extra.WriteString("- " + task + "\n")
				}
			}
			h.launchSpaceHandoff(run, ho, target, cleanOutput, errMsg, extra.String())
		}
	}

	// 2) If this was Lead finishing cleanly, inspect for structured <dispatch> directives.
	if wantDispatch || len(gatedHandoffItems) > 0 {
		if !spOK {
			return
		}
		for _, name := range diag.invalidTargets {
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "warn",
				"text":  fmt.Sprintf("派发目标「%s」不是本空间成员，已忽略（Leader 需使用花名册中的成员名称或 botId）", name),
				"t":     now(),
			})
		}
		if len(diag.selfTargets) > 0 {
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "warn",
				"text":  fmt.Sprintf("超管不能向自己派发任务（%s），已自动忽略", strings.Join(diag.selfTargets, "、")),
				"t":     now(),
			})
		}
		if diag.malformedBlocks > 0 {
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "warn",
				"text":  fmt.Sprintf("检测到 %d 个无法解析的 <dispatch> 派发块（JSON 不完整或格式错误），已忽略", diag.malformedBlocks),
				"t":     now(),
			})
		}
		if len(wokenTargets) > 0 && len(dispatches) > 0 {
			filtered := dispatches[:0]
			for _, d := range dispatches {
				if wokenTargets[d.actorID()] && mergeable(d) {
					continue
				}
				filtered = append(filtered, d)
			}
			dispatches = filtered
		}
		if len(gatedHandoffItems) > 0 {
			dispatches = append(gatedHandoffItems, dispatches...)
		}
		if len(dispatches) == 0 {
			if diag.blocks > 0 && diag.malformedBlocks == 0 && len(diag.invalidTargets) == 0 && len(diag.selfTargets) == 0 {
				h.emitSpace(runKey, Event{
					"type":  "notice",
					"level": "warn",
					"text":  fmt.Sprintf("检测到 %d 个 <dispatch> 派发块，但未解析出有效任务：to 必须是成员名称或 botId、task 不能为空", diag.blocks),
					"t":     now(),
				})
			}
			h.pumpSpaceQueue(spaceID, sessionID, botID)
			h.maybeNotifySpaceSessionDone(spaceID, sessionID, run.botID, run.botName, stopReason, errMsg)
			return
		}
		if run.hop >= maxSpaceHops {
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "warn",
				"text":  fmt.Sprintf("已达到单轮协作调度上限（%d 跳），已停止继续派发，请人工指示下一步", maxSpaceHops),
				"t":     now(),
			})
			h.pumpSpaceQueue(spaceID, sessionID, botID)
			h.maybeNotifySpaceSessionDone(spaceID, sessionID, run.botID, run.botName, stopReason, errMsg)
			return
		}

		entries := make([]SpaceDispatchEntry, 0, len(dispatches))
		for _, d := range dispatches {
			entries = append(entries, h.newSpaceDispatchEntry(d, lockedStrategy))
		}
		if lockedStrategy == "" {
			h.fanOutSpaceDispatch(spaceID, sessionID, entries)
		}

		if sp.ApproveDispatch {
			h.proposeSpaceDispatch(rt, run, entries)
			h.pumpSpaceQueue(spaceID, sessionID, botID)
			return
		}

		h.launchSpaceDispatchEntries(spaceID, sessionID, run.runID, run.botID, run.botName, run.hop+1, run.chainID, curCancelGen, entries)
	}

	h.pumpSpaceQueue(spaceID, sessionID, botID)
	h.maybeNotifySpaceSessionDone(spaceID, sessionID, run.botID, run.botName, stopReason, errMsg)
}

// proposeSpaceDispatch is shared by turn-end dispatches and late Leader wakes.
// It never creates a runtime: a stale callback cannot revive a deleted session.
func (h *Host) proposeSpaceDispatch(expected *spaceRuntime, run *spaceRun, entries []SpaceDispatchEntry) bool {
	runKey := spaceRunKey(run.spaceID, run.sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt != expected || rt.closing || rt.cancelGen != run.cancelGen || run.cancelled || len(entries) == 0 {
		h.spaceMu.Unlock()
		return false
	}
	approvalID := "disp-" + newID()
	rt.pendingDispatches[approvalID] = &spacePendingDispatch{
		id: approvalID, spaceID: run.spaceID, sessionID: run.sessionID,
		leaderBotID: run.botID, leaderName: run.botName,
		hop: run.hop + 1, chainID: run.chainID, cancelGen: run.cancelGen,
		createdAt: now(), entries: entries, triggerSeq: h.spaces.latestSeq(runKey),
	}
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(run.spaceID, run.sessionID)
	h.emitSpace(runKey, Event{
		"type": "notice", "level": "info",
		"text": fmt.Sprintf("%s 提议派发 %d 项任务，请确认后再执行（或驳回修改方向）", run.botName, len(entries)),
		"t":    now(),
	})
	h.pushSpaceLive(run.spaceID, run.sessionID)
	return true
}

func (h *Host) launchSpaceDispatchEntries(
	spaceID, sessionID, leaderRunID, leaderBotID, leaderName string,
	hop int, chainID string, expectedCancelGen int,
	entries []SpaceDispatchEntry,
) {
	if len(entries) == 0 {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return
	}
	// Spawned entries are rewritten to their new instance below.
	entries = append([]SpaceDispatchEntry(nil), entries...)
	batchID := "batch-" + newID()
	batch := &spaceDispatchBatch{
		id:        batchID,
		spaceID:   spaceID,
		sessionID: sessionID,
		hop:       hop,
		chainID:   chainID,
		cancelGen: expectedCancelGen,
		results:   map[string]*spaceDispatchResult{},
	}

	h.spaceMu.Lock()
	rt2 := h.spaceRuntimes[runKey]
	if rt2 == nil || rt2.closing || rt2.cancelGen != expectedCancelGen {
		h.spaceMu.Unlock()
		return
	}
	rejected, fallbacks := h.reserveSpaceDispatchWorkersLocked(sp, rt2, sessionID, entries)
	dispatchedActors := make(map[string]bool, len(entries))
	for _, e := range entries {
		actorID := e.actorID()
		dispatchedActors[actorID] = true
		batch.results[e.RunID] = &spaceDispatchResult{
			botID:   actorID,
			botName: e.displayName(),
			task:    e.Task,
		}
		batch.order = append(batch.order, e.RunID)
		if e.Strategy == "" {
			rt2.pendingStarts++
		}
	}
	rt2.batches[batchID] = batch
	// Drop any queued all-cancelled batch callbacks on the Leader whose workers
	// are already being re-dispatched in this batch, so the Leader doesn't wake
	// immediately after dispatching to re-react to an older cancellation.
	if leaderSess := rt2.sessions[leaderBotID]; leaderSess != nil && len(leaderSess.queue) > 0 {
		kept := leaderSess.queue[:0]
		for _, q := range leaderSess.queue {
			if q != nil && q.source == "callback" && len(q.cancelledWorkers) > 0 && allActorsInSet(q.cancelledWorkers, dispatchedActors) {
				continue
			}
			kept = append(kept, q)
		}
		leaderSess.queue = kept
	}
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)

	dispatchEntries := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		item := map[string]any{
			"runId":   e.RunID,
			"botId":   e.BotID,
			"botName": e.BotName,
			"task":    e.Task,
		}
		if e.WorkerID != "" {
			item["workerId"] = e.WorkerID
			item["instanceName"] = e.InstanceName
		}
		if e.Strategy != "" {
			item["strategy"] = e.Strategy
		}
		dispatchEntries = append(dispatchEntries, item)
	}
	ev := Event{
		"type":       "space_dispatch",
		"botId":      leaderBotID,
		"botName":    leaderName,
		"batchId":    batchID,
		"dispatches": dispatchEntries,
		"t":          now(),
	}
	if leaderRunID != "" {
		ev["runId"] = leaderRunID
	}
	h.emitSpace(runKey, ev)

	for _, text := range fallbacks {
		h.emitSpace(runKey, Event{"type": "notice", "level": "warn", "text": text, "t": now()})
	}

	seq := h.spaces.latestSeq(runKey)
	interrupts := map[string][]*spaceInvoke{}
	var interruptOrder []string
	for _, e := range entries {
		inv := &spaceInvoke{
			spaceID:           spaceID,
			sessionID:         sessionID,
			botID:             e.actorID(),
			runID:             e.RunID,
			source:            "dispatch",
			instruction:       e.Task,
			hop:               hop,
			chainID:           chainID,
			batchID:           batchID,
			dispatchedBy:      leaderName,
			triggerSeq:        seq,
			expectedCancelGen: expectedCancelGen,
			handoff:           e.Handoff,
		}
		switch {
		case rejected[e.RunID] != nil:
			reason := rejected[e.RunID].Error()
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "warn",
				"text":  fmt.Sprintf("未能为 @%s 新开并行实例：%s", e.BotName, reason),
				"t":     now(),
			})
			h.recordBatchFailure(spaceID, sessionID, batchID, e.RunID, reason)
		case e.Strategy == spaceStrategySpawn:
			h.startReservedSpaceWorker(inv)
		case e.Strategy == spaceStrategyInterrupt:
			if interrupts[inv.botID] == nil {
				interruptOrder = append(interruptOrder, inv.botID)
			}
			interrupts[inv.botID] = append(interrupts[inv.botID], inv)
		default:
			h.launchSpaceBotReserved(spaceID, sessionID, func(release func()) {
				h.runSpaceInvoke(context.Background(), inv, release)
			})
		}
	}
	var interrupted []string
	for _, actorID := range interruptOrder {
		if hit, err := h.interruptSpaceWorkerWith(context.Background(), "", interrupts[actorID]...); err == nil && hit {
			interrupted = append(interrupted, "@"+h.botDisplayName(actorID))
		}
	}
	h.noticeSpaceInterrupted(runKey, interrupted)
}

// scheduleSpaceEmptyRetry re-invokes a member whose run ended as a
// short-circuited empty end_turn. Mid-turn prompts are either queued inside
// the agent (a late reply will stream in on its own) or silently dropped; if
// after a grace period nothing has arrived and the member is still idle, the
// prompt was dropped, so send it again — once, with a fresh run and prompt.
func (h *Host) scheduleSpaceEmptyRetry(run *spaceRun, endAt int64) {
	const emptyRetryDelay = 15 * time.Second
	runKey := spaceRunKey(run.spaceID, run.sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt.closing || rt.cancelGen != run.cancelGen {
		h.spaceMu.Unlock()
		return
	}
	rt.pendingRetries++
	h.spaceMu.Unlock()
	time.AfterFunc(emptyRetryDelay, func() {
		h.spaceMu.Lock()
		rt := h.spaceRuntimes[runKey]
		if rt != nil && rt.pendingRetries > 0 {
			rt.pendingRetries--
		}
		var sess *spaceMemberSession
		notCancelled := rt != nil && !rt.closing && rt.cancelGen == run.cancelGen
		if notCancelled {
			sess = rt.sessions[run.botID]
		}
		skip := sess == nil || sess.activeRun != nil || sess.connecting != nil ||
			sess.status == "running" || len(sess.queue) > 0 || sess.autoRetryUsed ||
			sess.lastAgentEventAt > endAt
		if skip {
			h.spaceMu.Unlock()
			// A newer turn took over or the late reply already streamed in.
			if notCancelled {
				h.maybeNotifySpaceSessionDone(run.spaceID, run.sessionID, run.botID, run.botName, "end_turn", "")
			}
			return
		}
		sess.autoRetryUsed = true
		rt.pendingStarts++
		h.spaceMu.Unlock()
		h.emitSpace(runKey, Event{
			"type":  "notice",
			"level": "info",
			"text":  fmt.Sprintf("@%s 空回复后持续无输出，已自动重试「%s」", run.botName, oneLine(run.task, 60)),
			"t":     now(),
		})
		h.pushSpaceLive(run.spaceID, run.sessionID)
		h.launchSpaceBotReserved(run.spaceID, run.sessionID, func(release func()) {
			h.runSpaceInvoke(context.Background(), &spaceInvoke{
				spaceID: run.spaceID, sessionID: run.sessionID, botID: run.botID, runID: "run-" + newID(),
				source: run.source, instruction: run.task, extraBlocks: run.extraBlocks,
				hop: run.hop, chainID: run.chainID, batchID: run.batchID, dispatchedBy: run.dispatchedBy,
				triggerSeq: run.triggerSeq, messageID: run.messageID, expectedCancelGen: run.cancelGen, handoff: run.handoff,
			}, release)
		})
	})
}

func (h *Host) recordBatchFailure(spaceID, sessionID, batchID, runID, errMsg string) {
	if batchID == "" || runID == "" {
		return
	}
	h.completeBatchWorker(spaceID, sessionID, batchID, runID, "", errMsg)
}

// pumpSpaceQueue starts the next queued invoke for a member whose run just
// finished. One item at a time; the following item is pumped when that run ends.
func (h *Host) pumpSpaceQueue(spaceID, sessionID, botID string) {
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[spaceRunKey(spaceID, sessionID)]
	var next *spaceInvoke
	if rt != nil && !rt.closing {
		if sess, ok := rt.sessions[botID]; ok && len(sess.queue) > 0 &&
			sess.activeRun == nil && sess.connecting == nil && sess.status != "running" {
			next = sess.queue[0]
			sess.queue = sess.queue[1:]
			sess.starting = true
			rt.pendingStarts++
		}
	}
	h.spaceMu.Unlock()
	if next == nil {
		return
	}
	h.persistSpaceRuntime(spaceID, sessionID)
	h.launchSpaceBotReserved(next.spaceID, next.sessionID, func(release func()) {
		h.runSpaceInvoke(context.Background(), next, release)
	})
}

// failSpaceQueue drains a member's queued invokes, reporting each pending
// batch item as failed and telling the user why nothing will run.
func (h *Host) failSpaceQueue(spaceID, sessionID, botID, errMsg string) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var dropped []*spaceInvoke
	if rt != nil {
		if sess, ok := rt.sessions[botID]; ok {
			dropped = sess.queue
			sess.queue = nil
		}
	}
	h.spaceMu.Unlock()
	if len(dropped) == 0 {
		return
	}
	for _, it := range dropped {
		h.recordBatchFailure(spaceID, sessionID, it.batchID, it.runID, errMsg)
	}
	h.emitSpace(runKey, addSpaceCancelledMessages(Event{
		"type":  "notice",
		"level": "warn",
		"text":  fmt.Sprintf("@%s 的 %d 个排队任务已取消：%s", h.botDisplayName(botID), len(dropped), errMsg),
		"t":     now(),
	}, dropped...))
	h.pushSpaceLive(spaceID, sessionID)
}

func (h *Host) completeBatchWorker(spaceID, sessionID, batchID, runID, output, errMsg string) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return
	}
	b := rt.batches[batchID]
	if b == nil || b.cancelGen != rt.cancelGen {
		h.spaceMu.Unlock()
		return
	}
	res := b.results[runID]
	if res == nil || res.done {
		h.spaceMu.Unlock()
		return
	}
	res.output = output
	res.errMsg = errMsg
	res.done = true

	allDone := true
	for _, r := range b.results {
		if !r.done {
			allDone = false
			break
		}
	}
	if !allDone {
		h.spaceMu.Unlock()
		h.persistSpaceRuntime(spaceID, sessionID)
		return
	}
	delete(rt.batches, batchID)
	allSuperseded := true
	for _, r := range b.results {
		if !r.superseded {
			allSuperseded = false
			break
		}
	}
	if allSuperseded {
		h.spaceMu.Unlock()
		h.persistSpaceRuntime(spaceID, sessionID)
		return
	}
	rt.pendingStarts++
	ordered := make([]spaceDispatchResult, 0, len(b.order))
	for _, rid := range b.order {
		if r := b.results[rid]; r != nil {
			ordered = append(ordered, *r)
		}
	}
	hop := b.hop
	cancelGen := b.cancelGen
	chainID := b.chainID
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)

	releaseReserved := func() {
		h.spaceMu.Lock()
		if rt := h.spaceRuntimes[runKey]; rt != nil && rt.pendingStarts > 0 {
			rt.pendingStarts--
		}
		h.spaceMu.Unlock()
	}

	sp, ok := h.spaces.get(spaceID)
	if !ok {
		releaseReserved()
		return
	}
	leadID := spaceLeaderTargetID(sp)
	if leadID == "" {
		releaseReserved()
		return
	}
	var sb strings.Builder
	sb.WriteString("你之前派发的协作子任务已全部执行完毕，以下是各成员回报：\n\n")
	allCancelled := len(ordered) > 0
	cancelledWorkers := make([]string, 0, len(ordered))
	for _, r := range ordered {
		sb.WriteString(fmt.Sprintf("### @%s（任务：%s）\n", r.botName, oneLine(r.task, 80)))
		if ms := h.spaces.memberState(spaceID, sessionID, r.botID); ms.WorktreeBranch != "" {
			sb.WriteString(fmt.Sprintf("- 独立 Worktree 分支：`%s`（目录：`%s`）\n", ms.WorktreeBranch, ms.WorktreePath))
		}
		isCancelErr := r.superseded || r.errMsg == "已取消" || strings.Contains(r.errMsg, "已强制停止")
		if !isCancelErr || strings.TrimSpace(r.output) != "" {
			allCancelled = false
		} else {
			cancelledWorkers = append(cancelledWorkers, r.botID)
		}
		if r.superseded {
			sb.WriteString("状态：已被新的派发任务打断替换（新任务已在执行中，无需重复派发）\n\n")
		} else if r.errMsg != "" {
			sb.WriteString(fmt.Sprintf("状态：执行失败（%s）\n\n", r.errMsg))
		} else if strings.TrimSpace(r.output) != "" {
			sb.WriteString(truncateRunes(strings.TrimSpace(r.output), 3000) + "\n\n")
		} else {
			sb.WriteString("（无正文输出）\n\n")
		}
	}
	sb.WriteString("请综合以上结果给出清晰、有信息量的总结（提炼核心产出、关键发现或分歧，有落盘文件请附链接）；凡是需要用户审阅、选择方向或进入下一依赖阶段的地方，务必显式 `@你` 说明当前卡点、每个选项的具体做法与利弊，以及你的推荐方案和理由（不要只列干瘪标题或一句话带过），等待用户拍板，不要擅自继续派发下一阶段。")

	if !allCancelled {
		cancelledWorkers = nil
	}
	callbackPreview := spaceCallbackQueuePreview(ordered)
	seq := h.spaces.latestSeq(runKey)
	h.launchSpaceBotReserved(spaceID, sessionID, func(release func()) {
		h.runSpaceInvoke(context.Background(), &spaceInvoke{
			spaceID:           spaceID,
			sessionID:         sessionID,
			botID:             leadID,
			runID:             "run-" + newID(),
			source:            "callback",
			instruction:       sb.String(),
			hop:               hop,
			chainID:           chainID,
			triggerSeq:        seq,
			expectedCancelGen: cancelGen,
			cancelledWorkers:  cancelledWorkers,
			queuePreview:      callbackPreview,
		}, release)
	})
}

func (h *Host) spaceSessionClosed(spaceID, sessionID, botID, reason string) {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		if sess := rt.sessions[botID]; sess != nil && sess.suspending != nil {
			// Shut down on purpose while idle; work that arrives now must survive.
			h.spaceMu.Unlock()
			return
		}
	}
	h.spaceMu.Unlock()
	msg := "成员会话中断了"
	if reason != "" {
		msg += "：" + reason
	}
	h.failSpaceQueue(spaceID, sessionID, botID, msg)
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var run *spaceRun
	var dropped []*spaceHandoff
	if rt != nil && !rt.closing {
		if sess, ok := rt.sessions[botID]; ok {
			run = sess.activeRun
			if run != nil {
				// The agent-side session is gone: accepted handoffs cannot run
				// and late space_wake calls must not record new ones.
				run.cancelled = true
				for _, ho := range run.handoffs {
					if !ho.sent {
						ho.sent = true
						dropped = append(dropped, ho)
					}
				}
			}
			if sess.connecting == nil {
				delete(rt.sessions, botID)
			}
		}
	}
	h.spaceMu.Unlock()

	if run != nil {
		h.emitSpace(runKey, stampSpaceActor(Event{
			"type":       "bot_run_end",
			"runId":      run.runID,
			"stopReason": "error",
			"error":      msg,
			"t":          now(),
		}, run.botID, run.botName))
		if len(dropped) > 0 {
			names := make([]string, 0, len(dropped))
			for _, ho := range dropped {
				names = append(names, "@"+ho.targetName)
			}
			h.emitSpace(runKey, Event{
				"type":  "notice",
				"level": "warn",
				"text":  "成员会话中断，已受理的 space_wake 移交未执行：" + strings.Join(names, "、"),
				"t":     now(),
			})
		}
		if run.batchID != "" {
			h.recordBatchFailure(spaceID, sessionID, run.batchID, run.runID, msg)
		}
		// The session died mid-turn, so its CLI-side state is suspect. Drop the
		// persisted resume id; the next invoke opens a fresh session.
		h.spaces.setMemberState(spaceID, sessionID, botID, func(s *SpaceMemberState) {
			s.AcpSessionID = ""
			s.SessionCwd = ""
		})
		h.maybeNotifySpaceSessionDone(spaceID, sessionID, run.botID, run.botName, "error", msg)
	}
	h.pushSpaceLive(spaceID, sessionID)
}

const spaceCancelForceTimeout = 2500 * time.Millisecond

// aliveSidecar returns the currently running sidecar without cold-starting a
// new Node.js process during cancel/close/cleanup paths.
func (h *Host) aliveSidecar() *sidecarProc {
	h.scMu.Lock()
	sc := h.sc
	h.scMu.Unlock()
	if sc != nil && sc.alive() {
		return sc
	}
	return nil
}

// forceTerminateSpaceMemberRun forcibly tears down a wedged/unresponsive member
// session, compensates its active run as cancelled, clears its persisted ACP
// resume id so the next invoke opens cleanly, and drains any remaining queue.
func (h *Host) forceTerminateSpaceMemberRun(spaceID, sessionID, botID, expectedRunID, reason string) {
	runKey := spaceRunKey(spaceID, sessionID)
	key := spaceSessionKey(spaceID, sessionID, botID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var run *spaceRun
	var connectCancel context.CancelFunc
	var wasLive bool
	var remainingQueue []*spaceInvoke
	if rt != nil && !rt.closing {
		if sess, ok := rt.sessions[botID]; ok && sess != nil {
			if expectedRunID != "" && (sess.activeRun == nil || sess.activeRun.runID != expectedRunID) {
				h.spaceMu.Unlock()
				return
			}
			wasLive = true
			run = sess.activeRun
			connectCancel = sess.connectCancel
			remainingQueue = sess.queue
			sess.queue = nil
			sess.connectCancel = nil
			sess.cancelRequestedAt = 0
			if sess.connecting != nil {
				close(sess.connecting)
				sess.connecting = nil
			}
			delete(rt.sessions, botID)
			if len(remainingQueue) > 0 {
				// Preserve any newly-steered queue items on a fresh idle session shell so pumpSpaceQueue can run them.
				rt.sessions[botID] = &spaceMemberSession{
					botID:   botID,
					status:  "idle",
					pending: map[string]bool{},
					queue:   remainingQueue,
				}
			}
		}
	}
	h.spaceMu.Unlock()

	if connectCancel != nil {
		connectCancel()
	}
	if run != nil {
		durationMs := int64(0)
		if run.startedAt > 0 {
			durationMs = now() - run.startedAt
		}
		endEv := stampSpaceActor(Event{
			"type":       "bot_run_end",
			"runId":      run.runID,
			"stopReason": "cancelled",
			"t":          now(),
		}, run.botID, run.botName)
		if reason != "" {
			endEv["error"] = reason
		}
		if durationMs > 0 {
			endEv["durationMs"] = durationMs
		}
		h.emitSpace(runKey, endEv)
		if run.batchID != "" {
			h.recordBatchFailure(spaceID, sessionID, run.batchID, run.runID, reason)
		}
		h.spaces.setMemberState(spaceID, sessionID, botID, func(s *SpaceMemberState) {
			s.AcpSessionID = ""
			s.SessionCwd = ""
		})
	}
	if wasLive {
		if sc := h.aliveSidecar(); sc != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = sc.call(closeCtx, "close", map[string]any{"key": key}, nil)
			cancel()
		}
	}
	h.pushSpaceLive(spaceID, sessionID)
	if len(remainingQueue) > 0 {
		h.pumpSpaceQueue(spaceID, sessionID, botID)
	}
}

func (h *Host) scheduleSpaceCancelWatchdog(spaceID, sessionID, botID, runID string, delay time.Duration) {
	if runID == "" || delay <= 0 {
		return
	}
	h.goSpaceBot(func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		<-timer.C
		h.spaceRunMu.Lock()
		stopped := h.spaceRunStop
		h.spaceRunMu.Unlock()
		if stopped {
			return
		}
		h.forceTerminateSpaceMemberRun(spaceID, sessionID, botID, runID, "已强制停止未响应的任务")
	})
}

// cancelSpaceSession stops every running/connecting member and drops queues,
// batches, and pending dispatches of one space session. Clicking stop a second
// time while a member is still cancelling forcibly terminates its session.
func (h *Host) cancelSpaceSession(ctx context.Context, spaceID, sessionID string) error {
	runKey := spaceRunKey(spaceID, sessionID)
	type stopTarget struct {
		botID     string
		runID     string
		forceKill bool
	}
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var targets []stopTarget
	var connectCancels []context.CancelFunc
	var droppedQueues []*spaceInvoke
	hadPendingDispatches := false
	if rt != nil {
		rt.cancelGen++
		rt.batches = map[string]*spaceDispatchBatch{}
		if len(rt.pendingDispatches) > 0 {
			hadPendingDispatches = true
			rt.pendingDispatches = map[string]*spacePendingDispatch{}
		}
		h.cancelPendingWakesLocked(rt)
		ts := now()
		for botID, sess := range rt.sessions {
			if sess == nil {
				continue
			}
			droppedQueues = append(droppedQueues, sess.queue...)
			sess.queue = nil
			if sess.connectCancel != nil {
				connectCancels = append(connectCancels, sess.connectCancel)
			}
			if sess.status == "running" || sess.activeRun != nil {
				rid := ""
				if sess.activeRun != nil {
					rid = sess.activeRun.runID
				}
				force := sess.cancelRequestedAt > 0
				sess.cancelRequestedAt = ts
				targets = append(targets, stopTarget{botID: botID, runID: rid, forceKill: force})
			}
		}
	}
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)

	for _, cancelFn := range connectCancels {
		cancelFn()
	}
	if hadPendingDispatches {
		h.emitSpace(runKey, Event{
			"type":  "notice",
			"level": "info",
			"text":  "已取消待确认的派发方案",
			"t":     now(),
		})
	}
	userQueuedDropped := 0
	for _, inv := range droppedQueues {
		if inv != nil && isUserQueuedSource(inv.source) {
			userQueuedDropped++
		}
	}
	if userQueuedDropped > 0 {
		h.emitSpace(runKey, addSpaceCancelledMessages(Event{
			"type":  "notice",
			"level": "info",
			"text":  fmt.Sprintf("已取消 %d 个排队任务", userQueuedDropped),
			"t":     now(),
		}, droppedQueues...))
	}
	h.pushSpaceLive(spaceID, sessionID)

	if len(targets) == 0 {
		return nil
	}
	sc := h.aliveSidecar()
	for _, t := range targets {
		if t.forceKill || sc == nil {
			h.forceTerminateSpaceMemberRun(spaceID, sessionID, t.botID, t.runID, "已强制停止")
			continue
		}
		cancelCtx, cancel := context.WithTimeout(ctx, spaceCancelForceTimeout)
		_ = sc.call(cancelCtx, "cancel", map[string]any{"key": spaceSessionKey(spaceID, sessionID, t.botID)}, nil)
		cancel()
		h.scheduleSpaceCancelWatchdog(spaceID, sessionID, t.botID, t.runID, spaceCancelForceTimeout)
	}
	return nil
}

func (h *Host) cancelSpaceBot(ctx context.Context, spaceID, sessionID, botID string) error {
	// Stopping a member also drops whatever is queued behind the current run.
	h.failSpaceQueue(spaceID, sessionID, botID, "已手动停止")

	runKey := spaceRunKey(spaceID, sessionID)
	var connectCancel context.CancelFunc
	var runID string
	var forceKill bool
	var isRunning bool

	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		if sess := rt.sessions[botID]; sess != nil {
			connectCancel = sess.connectCancel
			if sess.status == "running" || sess.activeRun != nil {
				isRunning = true
				if sess.activeRun != nil {
					runID = sess.activeRun.runID
				}
				forceKill = sess.cancelRequestedAt > 0
				sess.cancelRequestedAt = now()
			}
		}
	}
	h.spaceMu.Unlock()

	if connectCancel != nil {
		connectCancel()
	}
	h.pushSpaceLive(spaceID, sessionID)

	if !isRunning {
		return nil
	}
	if forceKill {
		h.forceTerminateSpaceMemberRun(spaceID, sessionID, botID, runID, "已强制停止")
		return nil
	}
	sc := h.aliveSidecar()
	if sc == nil {
		h.forceTerminateSpaceMemberRun(spaceID, sessionID, botID, runID, "已强制停止")
		return nil
	}
	cancelCtx, cancel := context.WithTimeout(ctx, spaceCancelForceTimeout)
	err := sc.call(cancelCtx, "cancel", map[string]any{"key": spaceSessionKey(spaceID, sessionID, botID)}, nil)
	cancel()
	if err != nil {
		h.forceTerminateSpaceMemberRun(spaceID, sessionID, botID, runID, "已强制停止")
		return nil
	}
	h.scheduleSpaceCancelWatchdog(spaceID, sessionID, botID, runID, spaceCancelForceTimeout)
	return nil
}

func (h *Host) approveSpaceDispatch(_ context.Context, spaceID, sessionID, dispatchID string, runIDs []string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sess.ID
	runKey := spaceRunKey(spaceID, sessionID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var pd *spacePendingDispatch
	var curCancelGen int
	if rt != nil && !rt.closing {
		pd = rt.pendingDispatches[dispatchID]
		curCancelGen = rt.cancelGen
		if pd != nil && pd.cancelGen != curCancelGen {
			pd = nil
		}
		if pd != nil {
			delete(rt.pendingDispatches, dispatchID)
		}
	}
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)

	if pd == nil {
		h.pushSpaceLive(spaceID, sessionID)
		return errors.New("该派发方案已处理或已过期")
	}

	selected := pd.entries
	if len(runIDs) > 0 {
		allow := make(map[string]bool, len(runIDs))
		for _, rid := range runIDs {
			allow[rid] = true
		}
		filtered := make([]SpaceDispatchEntry, 0, len(pd.entries))
		for _, e := range pd.entries {
			if allow[e.RunID] {
				filtered = append(filtered, e)
			}
		}
		selected = filtered
	}
	if len(selected) == 0 {
		h.emitSpace(runKey, Event{
			"type":  "notice",
			"level": "info",
			"text":  "未选择任何子任务，本次派发已取消",
			"t":     now(),
		})
		h.pushSpaceLive(spaceID, sessionID)
		return nil
	}

	h.pushSpaceLive(spaceID, sessionID)
	h.launchSpaceDispatchEntries(
		spaceID,
		sessionID,
		"",
		pd.leaderBotID,
		pd.leaderName,
		pd.hop,
		pd.chainID,
		curCancelGen,
		selected,
	)
	return nil
}

func (h *Host) rejectSpaceDispatch(ctx context.Context, spaceID, sessionID, dispatchID, reason string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sess.ID
	runKey := spaceRunKey(spaceID, sessionID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var pd *spacePendingDispatch
	if rt != nil {
		pd = rt.pendingDispatches[dispatchID]
		if pd != nil {
			delete(rt.pendingDispatches, dispatchID)
		}
	}
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)

	if pd == nil {
		h.pushSpaceLive(spaceID, sessionID)
		return errors.New("该派发方案已处理或已过期")
	}

	trimmed := strings.TrimSpace(reason)
	msg := fmt.Sprintf("已驳回 %s 的派发方案（%d 项任务未执行）", pd.leaderName, len(pd.entries))
	h.emitSpace(runKey, Event{
		"type":  "notice",
		"level": "info",
		"text":  msg,
		"t":     now(),
	})
	h.pushSpaceLive(spaceID, sessionID)

	if trimmed != "" {
		return h.sendSpaceMessageWithOptions(ctx, spaceID, sessionID, []Block{{"type": "text", "text": trimmed}}, SpaceSendOptions{Strategy: spaceStrategyInterrupt, implicit: true})
	}
	return nil
}

func (h *Host) cancelSpaceQueuedTask(_ context.Context, spaceID, sessionID, botID, runID string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sessMeta, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sessMeta.ID
	runKey := spaceRunKey(spaceID, sessionID)

	var removed *spaceInvoke
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		if sess := rt.sessions[botID]; sess != nil && len(sess.queue) > 0 {
			next := make([]*spaceInvoke, 0, len(sess.queue))
			for _, inv := range sess.queue {
				if removed == nil && inv.runID == runID {
					removed = inv
					continue
				}
				next = append(next, inv)
			}
			sess.queue = next
		}
	}
	h.spaceMu.Unlock()

	if removed == nil {
		h.pushSpaceLive(spaceID, sessionID)
		return nil
	}
	if removed.batchID != "" {
		h.recordBatchFailure(spaceID, sessionID, removed.batchID, removed.runID, "已取消排队任务")
	}
	h.emitSpace(runKey, addSpaceCancelledMessages(Event{
		"type":  "notice",
		"level": "info",
		"text":  fmt.Sprintf("已取消 @%s 的排队任务：%s", h.botDisplayName(botID), oneLine(removed.instruction, 48)),
		"t":     now(),
	}, removed))
	h.pushSpaceLive(spaceID, sessionID)
	return nil
}

// steerSpaceQueuedTask promotes a queued invoke to the front of a member's
// queue and injects turn/tool-boundary steer guidance WITHOUT cancelling or
// aborting the active run. Explicit cancel-and-rerun lives in interruptSpaceQueuedTask.
func (h *Host) steerSpaceQueuedTask(ctx context.Context, spaceID, sessionID, botID, runID string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sessMeta, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sessMeta.ID
	runKey := spaceRunKey(spaceID, sessionID)

	var target *spaceInvoke
	var isBusy bool
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		if sess := rt.sessions[botID]; sess != nil && len(sess.queue) > 0 {
			rest := make([]*spaceInvoke, 0, len(sess.queue))
			for _, inv := range sess.queue {
				if target == nil && inv.runID == runID {
					target = inv
					continue
				}
				rest = append(rest, inv)
			}
			if target != nil {
				target.expectedCancelGen = currentSpaceCancelGen
				sess.queue = append([]*spaceInvoke{target}, rest...)
				if sess.activeRun != nil || sess.status == "running" || sess.status == "connecting" {
					isBusy = true
				}
			}
		}
	}
	h.spaceMu.Unlock()

	if target == nil {
		h.pushSpaceLive(spaceID, sessionID)
		return errors.New("该排队任务已开始或不存在")
	}
	h.persistSpaceRuntime(spaceID, sessionID)
	h.pushSpaceLive(spaceID, sessionID)

	if !isBusy {
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		return nil
	}

	steerBlocks := append([]Block{{"type": "text", "text": target.instruction}}, target.extraBlocks...)
	var scRes struct {
		Accepted bool   `json:"accepted"`
		Mode     string `json:"mode"`
		Injected bool   `json:"injected"`
	}
	if sc := h.aliveSidecar(); sc != nil {
		_ = sc.call(ctx, "steer", map[string]any{
			"key":    spaceSessionKey(spaceID, sessionID, botID),
			"blocks": steerBlocks,
			"id":     target.runID,
		}, &scRes)
	}
	if scRes.Mode == "in_turn" && scRes.Injected {
		// Delivered natively mid-turn: remove the now-consumed queued item.
		h.spaceMu.Lock()
		if rt := h.spaceRuntimes[runKey]; rt != nil {
			if sess := rt.sessions[botID]; sess != nil && len(sess.queue) > 0 && sess.queue[0].runID == target.runID {
				sess.queue = sess.queue[1:]
			}
		}
		h.spaceMu.Unlock()
		h.persistSpaceRuntime(spaceID, sessionID)
		h.pushSpaceLive(spaceID, sessionID)
		h.emitSpace(runKey, Event{
			"type":  "notice",
			"level": "info",
			"text":  fmt.Sprintf("已将任务直接注入 @%s 的当前回合（steer）", h.botDisplayName(botID)),
			"t":     now(),
		})
		return nil
	}
	h.emitSpace(runKey, Event{
		"type":  "notice",
		"level": "info",
		"text":  fmt.Sprintf("已将任务置顶为 @%s 的下一个回合边界 steer（不打断当前执行）", h.botDisplayName(botID)),
		"t":     now(),
	})
	return nil
}

// interruptSpaceQueuedTask moves a queued invoke to the front of a member's
// queue and explicitly cancels its active run so the queued task runs next.
func (h *Host) interruptSpaceQueuedTask(ctx context.Context, spaceID, sessionID, botID, runID string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sessMeta, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sessMeta.ID
	runKey := spaceRunKey(spaceID, sessionID)

	var target *spaceInvoke
	var c spaceWorkerCancel
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		if sess := rt.sessions[botID]; sess != nil && len(sess.queue) > 0 {
			rest := make([]*spaceInvoke, 0, len(sess.queue))
			for _, inv := range sess.queue {
				if target == nil && inv.runID == runID {
					target = inv
					continue
				}
				rest = append(rest, inv)
			}
			if target != nil {
				// Move target to the very front of this member's queue and bind it to
				// the current generation so a later "stop all" drops it even if popped.
				target.expectedCancelGen = rt.cancelGen
				sess.queue = append([]*spaceInvoke{target}, rest...)
				c = markSpaceWorkerCancelLocked(sess)
				target.interrupted = target.interrupted || c.busy
			}
		}
	}
	h.spaceMu.Unlock()

	if target == nil {
		h.pushSpaceLive(spaceID, sessionID)
		return errors.New("该排队任务已开始或不存在")
	}

	h.persistSpaceRuntime(spaceID, sessionID)
	h.pushSpaceLive(spaceID, sessionID)
	if !c.busy {
		h.pumpSpaceQueue(spaceID, sessionID, botID)
		return nil
	}

	h.cancelSpaceWorkerTurn(ctx, spaceID, sessionID, botID, c)
	return nil
}

// steerSpaceMessage injects non-destructive guidance into running Space target
// bots (via native ACP steer extension or tool/turn-boundary steer) without
// cancelling active turns; idle targets start normally.
func (h *Host) steerSpaceMessage(ctx context.Context, spaceID, sessionID string, blocks []Block, idempotencyKey string) (SteerResult, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SteerResult{}, errors.New("协作空间不存在")
	}
	if len(blocks) == 0 {
		return SteerResult{}, errors.New("消息不能为空")
	}
	sessMeta, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return SteerResult{}, err
	}
	sessionID = sessMeta.ID
	runKey := spaceRunKey(spaceID, sessionID)

	var textParts []string
	for _, b := range blocks {
		if b["type"] == "text" {
			if s, _ := b["text"].(string); s != "" {
				textParts = append(textParts, s)
			}
		}
	}
	text := strings.TrimSpace(strings.Join(textParts, "\n"))
	mentions := parseSpaceMentions(text, h.spaceMentionables(sp, sessionID))
	var targetIDs []string
	if len(mentions) > 0 {
		for _, m := range mentions {
			targetIDs = append(targetIDs, spaceActorID(m.BotID, m.WorkerID))
		}
	} else if leadID := spaceLeaderTargetID(sp); leadID != "" {
		targetIDs = append(targetIDs, leadID)
	}
	if len(targetIDs) == 0 {
		return SteerResult{}, errors.New("协作空间没有可用的目标成员")
	}

	var busyTargets []string
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil && !rt.closing {
		for _, tid := range targetIDs {
			if sess := rt.sessions[tid]; sess != nil && (sess.activeRun != nil || sess.status == "running") {
				busyTargets = append(busyTargets, tid)
			}
		}
	}
	h.spaceMu.Unlock()

	if len(busyTargets) == 0 {
		if err := h.sendSpaceMessageWithOptions(ctx, spaceID, sessionID, blocks, SpaceSendOptions{IdempotencyKey: idempotencyKey}); err != nil {
			return SteerResult{}, err
		}
		return SteerResult{Mode: "immediate"}, nil
	}

	inTurnCount := 0
	if sc := h.aliveSidecar(); sc != nil {
		for _, tid := range busyTargets {
			var scRes struct {
				Mode     string `json:"mode"`
				Injected bool   `json:"injected"`
			}
			_ = sc.call(ctx, "steer", map[string]any{
				"key":    spaceSessionKey(spaceID, sessionID, tid),
				"blocks": blocks,
				"id":     idempotencyKey,
			}, &scRes)
			if scRes.Mode == "in_turn" && scRes.Injected {
				inTurnCount++
			}
		}
	}
	if inTurnCount == len(busyTargets) && len(busyTargets) == len(targetIDs) {
		userEv := Event{
			"type":      "user_message",
			"id":        newID(),
			"blocks":    blocks,
			"steer":     true,
			"steerMode": "in_turn",
			"t":         now(),
		}
		if trimmed := strings.TrimSpace(idempotencyKey); trimmed != "" {
			userEv["idempotencyKey"] = trimmed
		}
		if len(mentions) > 0 {
			userEv["mentions"] = mentions
		}
		_, _ = h.emitSpace(runKey, userEv)
		return SteerResult{Mode: "in_turn", Injected: true}, nil
	}

	// Queue non-destructively so running targets finish cleanly and run the steer at turn boundary.
	if err := h.sendSpaceMessageWithOptions(ctx, spaceID, sessionID, blocks, SpaceSendOptions{IdempotencyKey: idempotencyKey}); err != nil {
		return SteerResult{}, err
	}
	return SteerResult{Mode: "turn_boundary", Injected: inTurnCount > 0, PendingCount: len(busyTargets) - inTurnCount}, nil
}

func (h *Host) respondSpacePermission(ctx context.Context, spaceID, sessionID, botID, requestID, optionID string) error {
	sc, err := h.sidecar()
	if err != nil {
		return err
	}
	params := map[string]any{
		"key":       spaceSessionKey(spaceID, sessionID, botID),
		"requestId": requestID,
	}
	if optionID != "" {
		params["optionId"] = optionID
	}
	return sc.call(ctx, "permission", params, nil)
}

// ------------------------------------------------------------ space sessions

// newSpaceSession appends a fresh collaboration thread to a space. When no
// explicit name is supplied and the space already has an unused empty session,
// reuse it so repeated clicks do not pile up blank threads.
func (h *Host) newSpaceSession(spaceID, name string) (SpaceSession, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSession{}, errors.New("协作空间不存在")
	}
	norm := strings.TrimSpace(name)
	if norm == "" {
		for _, existing := range sp.Sessions {
			if existing.Archived || existing.Preview != "" || !spaceDefaultSessionNameRe.MatchString(existing.Name) {
				continue
			}
			if h.spaces.latestSeq(spaceRunKey(spaceID, existing.ID)) > 0 {
				continue
			}
			updated, _ := h.spaces.update(spaceID, func(s *Space) { s.ActiveSessionID = existing.ID })
			_, _ = h.ensureSpaceSessionFiles(updated, existing.ID)
			h.pushSpaceMeta(updated)
			return h.decorateSpaceSession(updated, existing), nil
		}
		used := make(map[string]bool, len(sp.Sessions))
		for _, s := range sp.Sessions {
			used[s.Name] = true
		}
		for n := 1; ; n++ {
			cand := fmt.Sprintf("会话 %d", n)
			if !used[cand] {
				norm = cand
				break
			}
		}
	}
	sess, err := h.spaces.createSession(spaceID, norm)
	if err != nil {
		return SpaceSession{}, err
	}
	updated, _ := h.spaces.update(spaceID, func(s *Space) { s.UpdatedAt = now() })
	_, _ = h.ensureSpaceSessionFiles(updated, sess.ID)
	h.pushSpaceMeta(updated)
	return h.decorateSpaceSession(updated, sess), nil
}

func (h *Host) renameSpaceSession(spaceID, sessionID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("会话名称不能为空")
	}
	if _, err := h.spaces.renameSession(spaceID, sessionID, name); err != nil {
		return err
	}
	sp, _ := h.spaces.get(spaceID)
	if sp.ID != "" {
		h.pushSpaceMeta(sp)
	}
	return nil
}

func (h *Host) archiveSpaceSession(spaceID, sessionID string, archived bool) error {
	if _, err := h.spaces.archiveSession(spaceID, sessionID, archived); err != nil {
		return err
	}
	sp, _ := h.spaces.get(spaceID)
	if sp.ID != "" {
		if sp.ActiveSessionID != "" {
			_, _ = h.ensureSpaceSessionFiles(sp, sp.ActiveSessionID)
		}
		h.pushSpaceMeta(sp)
	}
	return nil
}

func (h *Host) deleteSpaceSession(spaceID, sessionID string) error {
	// Serialize validation through removal so duplicate deletions cannot tear
	// down the same session twice.
	h.spaceDeleteMu.Lock()
	defer h.spaceDeleteMu.Unlock()
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return errors.New("协作会话不存在")
	}
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil {
		h.spaceMu.Unlock()
		return errors.New("协作会话不存在")
	}
	rt.closing = true
	rt.cancelGen++
	rt.batches = map[string]*spaceDispatchBatch{}
	rt.pendingDispatches = map[string]*spacePendingDispatch{}
	var bots []string
	var cancels []context.CancelFunc
	for botID, sess := range rt.sessions {
		bots = append(bots, botID)
		if sess == nil {
			continue
		}
		sess.queue = nil
		if sess.connectCancel != nil {
			cancels = append(cancels, sess.connectCancel)
		}
	}
	h.spaceMu.Unlock()

	// Cancelled RPC waiters can leave ACP opens alive, so drain before closing every captured key.
	rt.cancelCalls()
	for _, cancel := range cancels {
		cancel()
	}
	rt.calls.Wait()
	if len(bots) > 0 {
		if sc, err := h.sidecar(); err == nil {
			for _, botID := range bots {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				_ = sc.call(ctx, "close", map[string]any{"key": spaceSessionKey(spaceID, sessionID, botID)}, nil)
				cancel()
			}
		}
	}
	if err := h.spaces.deleteSession(spaceID, sessionID); err != nil {
		return err
	}
	h.spaceMu.Lock()
	delete(h.spaceRuntimes, runKey)
	h.spaceMu.Unlock()
	h.clearSpaceBoardCache(spaceID, sessionID)
	sp, _ = h.spaces.get(spaceID)
	if sp.ID != "" {
		if sp.ActiveSessionID != "" {
			_, _ = h.ensureSpaceSessionFiles(sp, sp.ActiveSessionID)
		}
		h.pushSpaceMeta(sp)
	}
	h.opts.Push(Push{Kind: "space_session_removed", SpaceID: spaceID, SessionID: sessionID})
	return nil
}

func (h *Host) closeAllSpaceSessions(reason string) {
	h.spaceMu.Lock()
	type ref struct{ spaceID, sessionID, botID string }
	var refs []ref
	for runKey, rt := range h.spaceRuntimes {
		if rt == nil || rt.closing {
			continue
		}
		spaceID, sessionID := splitSpaceRunKey(runKey)
		for botID := range rt.sessions {
			refs = append(refs, ref{spaceID, sessionID, botID})
		}
	}
	h.spaceMu.Unlock()
	for _, r := range refs {
		h.spaceSessionClosed(r.spaceID, r.sessionID, r.botID, reason)
	}
}
