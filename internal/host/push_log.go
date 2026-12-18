package host

import (
	"sync"
)

const defaultPushReplayCapacity = 2048

// pushLog assigns monotonic global sequence numbers to outgoing Push envelopes
// and retains a bounded replay buffer so slow or reconnecting clients can catch
// up from afterSeq without losing real-time state events.
type pushLog struct {
	mu      sync.Mutex
	epoch   string
	nextSeq uint64
	cap     int
	entries []Push
}

func newPushLog(capacity int) *pushLog {
	if capacity <= 0 {
		capacity = defaultPushReplayCapacity
	}
	return &pushLog{
		epoch:   newID(),
		cap:     capacity,
		entries: make([]Push, 0, min(capacity, 256)),
	}
}

func (l *pushLog) cursor() (seq uint64, epoch string) {
	if l == nil {
		return 0, ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nextSeq, l.epoch
}

// record stamps a monotonic global Seq and PushEpoch on p (if not already
// stamped by an upstream Host pushLog) and appends it to the replay buffer.
func (l *pushLog) record(p Push) Push {
	if l == nil {
		return p
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if p.PushEpoch != "" && p.Seq > 0 {
		l.epoch = p.PushEpoch
		if p.Seq > l.nextSeq {
			l.nextSeq = p.Seq
		}
	} else {
		l.nextSeq++
		p.Seq = l.nextSeq
		p.PushEpoch = l.epoch
	}
	// Avoid letting high-frequency raw PTY byte chunks evict state pushes from
	// the replay ring, while still numbering them monotonically.
	if p.Kind != "term_out" {
		l.entries = append(l.entries, p)
		if len(l.entries) > l.cap {
			trim := len(l.entries) - l.cap
			copy(l.entries, l.entries[trim:])
			l.entries = l.entries[:l.cap]
		}
	}
	return p
}

// replay returns all retained pushes with Seq > afterSeq.
// Truncated is true when pushEpoch mismatches or afterSeq fell behind the
// oldest retained push, signaling the client to fall back to snapshot reload.
func (l *pushLog) replay(afterSeq uint64, pushEpoch string) PushReplayResult {
	if l == nil {
		return PushReplayResult{Truncated: true, Pushes: []Push{}}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	res := PushReplayResult{
		PushEpoch: l.epoch,
		LatestSeq: l.nextSeq,
		Pushes:    []Push{},
	}
	if len(l.entries) > 0 {
		res.OldestSeq = l.entries[0].Seq
	}
	if pushEpoch != "" && pushEpoch != l.epoch {
		res.Truncated = true
		return res
	}
	if afterSeq == 0 {
		// Fresh client without a cursor starts from live stream.
		return res
	}
	if afterSeq == l.nextSeq {
		return res
	}
	if afterSeq > l.nextSeq {
		res.Truncated = true
		return res
	}
	if len(l.entries) == 0 {
		res.Truncated = true
		return res
	}
	if afterSeq+1 < l.entries[0].Seq {
		res.Truncated = true
		return res
	}
	for _, p := range l.entries {
		if p.Seq > afterSeq {
			res.Pushes = append(res.Pushes, p)
		}
	}
	return res
}
