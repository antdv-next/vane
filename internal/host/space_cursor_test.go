package host

import (
	"strings"
	"testing"
)

func TestExtractRecentSpaceDigestExcludesSelfAndCapturesLatePeerDeltas(t *testing.T) {
	events := []Event{
		{"type": "bot_run_start", "seq": int64(5), "runId": "r-peer", "botId": "bot-b", "botName": "PeerB"},
		{"type": "bot_run_start", "seq": int64(6), "runId": "r-self", "botId": "bot-a", "botName": "SelfA"},
		{"type": "message_delta", "seq": int64(7), "runId": "r-self", "botId": "bot-a", "botName": "SelfA", "text": "my own previous answer"},
		{"type": "message_delta", "seq": int64(8), "runId": "r-peer", "botId": "bot-b", "botName": "PeerB", "text": "peer update during run"},
		{"type": "user_message", "seq": int64(9), "blocks": []Block{{"type": "text", "text": "new user constraint"}}},
	}

	// afterSeq = 5 means r-peer's bot_run_start was at <= afterSeq, while its
	// message_delta arrived at seq 8 > afterSeq.
	digest := extractRecentSpaceDigestForBot(events, 5, 0, 16, "bot-a")
	if strings.Contains(digest, "my own previous answer") {
		t.Fatalf("digest should exclude bot-a's own output: %q", digest)
	}
	if !strings.Contains(digest, "peer update during run") {
		t.Fatalf("digest lost peer delta whose run started at <= afterSeq: %q", digest)
	}
	if !strings.Contains(digest, "new user constraint") {
		t.Fatalf("digest missing user message after afterSeq: %q", digest)
	}
}

func TestFinishSpaceRunPreservesPeerDeltaWithoutSwallowingLastSeenSeq(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	sp := h.spaces.create(Space{
		ID:           "sp-cursor",
		Name:         "Cursor Test",
		MemberBotIDs: []string{"bot-a", "bot-b"},
		LeadBotID:    "bot-a",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	// Trigger message at seq 1
	evs, _ := h.spaces.append(runKey, Event{
		"type":   "user_message",
		"blocks": []Block{{"type": "text", "text": "initial prompt"}},
	})
	triggerSeq := eventSeq(evs[0])

	// Register active run for bot-a with readSeq = triggerSeq
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	run := &spaceRun{
		runID:      "run-a-1",
		spaceID:    sp.ID,
		sessionID:  sess.ID,
		botID:      "bot-a",
		botName:    "BotA",
		source:     "mention",
		triggerSeq: triggerSeq,
		readSeq:    triggerSeq,
		startedAt:  now(),
		handoffs:   map[string]*spaceHandoff{},
	}
	run.textBuf.WriteString("BotA reply")
	rt.sessions["bot-a"] = &spaceMemberSession{
		botID:     "bot-a",
		status:    "running",
		activeRun: run,
		pending:   map[string]bool{},
	}
	h.spaceMu.Unlock()

	h.spaces.setMemberState(sp.ID, sess.ID, "bot-a", func(s *SpaceMemberState) {
		s.LastSeenSeq = triggerSeq
		s.SnapshotSeq = triggerSeq
	})

	// While bot-a is running, bot-b publishes a peer reply!
	h.emitSpace(runKey, Event{
		"type":    "bot_run_start",
		"runId":   "run-b-1",
		"botId":   "bot-b",
		"botName": "BotB",
	})
	peerDeltaEvs, _ := h.spaces.append(runKey, Event{
		"type":    "message_delta",
		"runId":   "run-b-1",
		"botId":   "bot-b",
		"botName": "BotB",
		"text":    "critical peer message from BotB",
	})
	peerSeq := eventSeq(peerDeltaEvs[0])

	// Now finish bot-a's run.
	h.finishSpaceRun(sp.ID, sess.ID, "bot-a", Event{"stopReason": "end_turn"})

	ms := h.spaces.memberState(sp.ID, sess.ID, "bot-a")
	if ms.LastSeenSeq != triggerSeq {
		t.Fatalf("expected LastSeenSeq to stay at readSeq=%d when peer delta arrived, got %d", triggerSeq, ms.LastSeenSeq)
	}
	if ms.PendingPeerDeltaSeq < peerSeq {
		t.Fatalf("expected PendingPeerDeltaSeq >= %d, got %d", peerSeq, ms.PendingPeerDeltaSeq)
	}

	// Verify that the next digest for bot-a sees BotB's message without repeating BotA's own output.
	allEvents := h.spaces.recentTranscript(runKey, ms.LastSeenSeq, 0, 16)
	digest := extractRecentSpaceDigestForBot(allEvents, ms.LastSeenSeq, 0, 16, "bot-a")
	if !strings.Contains(digest, "critical peer message from BotB") {
		t.Fatalf("next digest must include peer message arrived during run, got: %q", digest)
	}
}

func TestFinishSpaceRunAdvancesLastSeenSeqWhenNoPeerDelta(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	sp := h.spaces.create(Space{
		ID:           "sp-cursor-clean",
		Name:         "Cursor Clean",
		MemberBotIDs: []string{"bot-a"},
		LeadBotID:    "bot-a",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	evs, _ := h.spaces.append(runKey, Event{
		"type":   "user_message",
		"blocks": []Block{{"type": "text", "text": "hello"}},
	})
	triggerSeq := eventSeq(evs[0])

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	run := &spaceRun{
		runID:      "run-a-1",
		spaceID:    sp.ID,
		sessionID:  sess.ID,
		botID:      "bot-a",
		botName:    "BotA",
		source:     "mention",
		triggerSeq: triggerSeq,
		readSeq:    triggerSeq,
		startedAt:  now(),
		handoffs:   map[string]*spaceHandoff{},
	}
	run.textBuf.WriteString("solo reply")
	rt.sessions["bot-a"] = &spaceMemberSession{
		botID:     "bot-a",
		status:    "running",
		activeRun: run,
		pending:   map[string]bool{},
	}
	h.spaceMu.Unlock()

	h.finishSpaceRun(sp.ID, sess.ID, "bot-a", Event{"stopReason": "end_turn"})

	ms := h.spaces.memberState(sp.ID, sess.ID, "bot-a")
	latest := h.spaces.latestSeq(runKey)
	if ms.LastSeenSeq != latest {
		t.Fatalf("expected LastSeenSeq=%d when no peer delta, got %d", latest, ms.LastSeenSeq)
	}
	if ms.PendingPeerDeltaSeq != 0 {
		t.Fatalf("expected PendingPeerDeltaSeq=0, got %d", ms.PendingPeerDeltaSeq)
	}
}
