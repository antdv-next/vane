package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	maxIdempotencyEntries = 2048
	idempotencyTTLMs      = 7 * 24 * 3600 * 1000
)

type idempotencyEntry struct {
	Key       string `json:"key"`
	MessageID string `json:"messageId"`
	CreatedAt int64  `json:"createdAt"`
}

type inflightIdempotency struct {
	done  chan struct{}
	msgID string
	err   error
}

// idempotencyStore deduplicates retried or concurrent Send / SendSpace requests
// using client-supplied idempotency keys, persisted durably across host restarts.
type idempotencyStore struct {
	path    string
	journal *txJournal

	mu       sync.Mutex
	entries  map[string]idempotencyEntry
	inflight map[string]*inflightIdempotency
}

func openIdempotencyStore(dataDir string, journal *txJournal) *idempotencyStore {
	s := &idempotencyStore{
		path:     filepath.Join(dataDir, "idempotency.json"),
		journal:  journal,
		entries:  map[string]idempotencyEntry{},
		inflight: map[string]*inflightIdempotency{},
	}
	if b, err := os.ReadFile(s.path); err == nil {
		var list []idempotencyEntry
		if json.Unmarshal(b, &list) == nil {
			cutoff := now() - idempotencyTTLMs
			for _, e := range list {
				if e.Key != "" && e.MessageID != "" && (e.CreatedAt == 0 || e.CreatedAt >= cutoff) {
					s.entries[e.Key] = e
				}
			}
		}
	}
	return s
}

func idempotencyCompositeKey(scope, targetID, clientKey string) string {
	return scope + ":" + targetID + ":" + strings.TrimSpace(clientKey)
}

func deterministicMessageID(compositeKey string) string {
	return "msg-" + sha256Hex([]byte(compositeKey))[:16]
}

// begin acquires an idempotency slot for (scope, targetID, clientKey).
//   - When clientKey is empty, returns a fresh random message ID and a no-op finish.
//   - When the key was already committed, returns (originalMsgID, true, nil, nil).
//   - When an identical request is currently in-flight, waits for it to settle and
//     returns its result with duplicate=true.
//   - Otherwise claims the slot and returns a finish callback that MUST be called.
func (s *idempotencyStore) begin(scope, targetID, clientKey string) (msgID string, duplicate bool, waitErr error, finish func(err error, committed bool)) {
	trimmed := strings.TrimSpace(clientKey)
	if s == nil || trimmed == "" {
		return newID(), false, nil, func(error, bool) {}
	}
	fullKey := idempotencyCompositeKey(scope, targetID, trimmed)

	s.mu.Lock()
	if e, ok := s.entries[fullKey]; ok {
		s.mu.Unlock()
		return e.MessageID, true, nil, nil
	}
	if inf, ok := s.inflight[fullKey]; ok {
		s.mu.Unlock()
		<-inf.done
		return inf.msgID, true, inf.err, nil
	}
	inf := &inflightIdempotency{
		done:  make(chan struct{}),
		msgID: deterministicMessageID(fullKey),
	}
	s.inflight[fullKey] = inf
	s.mu.Unlock()

	var once sync.Once
	return inf.msgID, false, nil, func(err error, committed bool) {
		once.Do(func() {
			var snap []idempotencyEntry
			s.mu.Lock()
			inf.err = err
			delete(s.inflight, fullKey)
			if committed {
				s.entries[fullKey] = idempotencyEntry{
					Key:       fullKey,
					MessageID: inf.msgID,
					CreatedAt: now(),
				}
				s.pruneLocked()
				snap = s.snapshotLocked()
			}
			close(inf.done)
			s.mu.Unlock()

			if committed {
				s.persist(snap)
			}
		})
	}
}

func (s *idempotencyStore) pruneLocked() {
	cutoff := now() - idempotencyTTLMs
	for k, e := range s.entries {
		if e.CreatedAt > 0 && e.CreatedAt < cutoff {
			delete(s.entries, k)
		}
	}
	if len(s.entries) <= maxIdempotencyEntries {
		return
	}
	list := s.snapshotLocked()
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt < list[j].CreatedAt })
	drop := len(list) - maxIdempotencyEntries
	for i := 0; i < drop; i++ {
		delete(s.entries, list[i].Key)
	}
}

func (s *idempotencyStore) snapshotLocked() []idempotencyEntry {
	out := make([]idempotencyEntry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

func (s *idempotencyStore) persist(list []idempotencyEntry) {
	b, err := json.Marshal(list)
	if err != nil {
		return
	}
	if s.journal != nil {
		_ = s.journal.Commit([]txOp{{Path: s.path, Data: b, Mode: 0o600}})
		return
	}
	_ = writeSpaceAtomicDurable(s.path, b)
}
