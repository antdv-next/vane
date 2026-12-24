package host

import (
	"testing"
)

func TestSpaceRuntimePersistsAndRestoresAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	h1, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}

	sp := h1.spaces.create(Space{
		ID:              "sp-durable",
		Name:            "Durable Space",
		MemberBotIDs:    []string{"bot-a", "bot-b"},
		LeadBotID:       "bot-a",
		ApproveDispatch: true,
	})
	sess := h1.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	h1.spaceMu.Lock()
	rt := h1.spaceRuntimeLocked(runKey)
	rt.cancelGen = 2
	rt.chainWakes["chain-1"] = 3
	rt.pendingDispatches["disp-1"] = &spacePendingDispatch{
		id:          "disp-1",
		spaceID:     sp.ID,
		sessionID:   sess.ID,
		leaderBotID: "bot-a",
		leaderName:  "BotA",
		hop:         1,
		chainID:     "chain-1",
		cancelGen:   2,
		createdAt:   now(),
		entries: []SpaceDispatchEntry{
			{RunID: "run-w1", BotID: "bot-b", BotName: "BotB", Task: "implement feature"},
		},
	}
	rt.batches["batch-1"] = &spaceDispatchBatch{
		id:        "batch-1",
		spaceID:   sp.ID,
		sessionID: sess.ID,
		hop:       1,
		chainID:   "chain-1",
		cancelGen: 2,
		order:     []string{"run-b1", "run-b2"},
		results: map[string]*spaceDispatchResult{
			"run-b1": {botID: "bot-b", botName: "BotB", task: "part 1", output: "done 1", done: true},
			"run-b2": {botID: "bot-a", botName: "BotA", task: "part 2", done: false},
		},
	}
	activeRun := &spaceRun{
		runID:     "run-active-1",
		spaceID:   sp.ID,
		sessionID: sess.ID,
		botID:     "bot-a",
		botName:   "BotA",
		hop:       1,
		chainID:   "chain-1",
		cancelGen: 2,
		handoffs: map[string]*spaceHandoff{
			"bot-b": {targetID: "bot-b", targetName: "BotB", reason: "take over crashed handoff"},
		},
	}
	rt.sessions["bot-a"] = &spaceMemberSession{
		botID:     "bot-a",
		status:    "running",
		activeRun: activeRun,
		pending:   map[string]bool{},
		queue: []*spaceInvoke{
			{
				spaceID:           sp.ID,
				sessionID:         sess.ID,
				botID:             "bot-a",
				runID:             "run-q1",
				source:            "mention",
				instruction:       "queued follow-up",
				hop:               0,
				chainID:           "chain-2",
				triggerSeq:        17,
				messageID:         "msg-q1",
				expectedCancelGen: 2,
			},
		},
	}
	h1.registerSpaceRunLeaseLocked(rt, activeRun)
	h1.spaceMu.Unlock()

	h1.persistSpaceRuntime(sp.ID, sess.ID)
	h1.Close()

	// Simulate host restart with a fresh Host instance on the same DataDir.
	h2, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()

	detail, err := h2.openSpace(sp.ID, sess.ID)
	if err != nil {
		t.Fatalf("openSpace after restart: %v", err)
	}

	if len(detail.PendingDispatches) != 1 || detail.PendingDispatches[0].ID != "disp-1" {
		t.Fatalf("expected persisted pending dispatch disp-1 restored, got %+v", detail.PendingDispatches)
	}
	// Expect queued task for bot-a AND recovered handoff queued for bot-b!
	if len(detail.QueuedTasks) != 2 {
		t.Fatalf("expected 2 queued tasks (1 original + 1 recovered handoff), got %+v", detail.QueuedTasks)
	}
	var queuedUser *SpaceQueuedTask
	for i := range detail.QueuedTasks {
		if detail.QueuedTasks[i].RunID == "run-q1" {
			queuedUser = &detail.QueuedTasks[i]
			break
		}
	}
	if queuedUser == nil || queuedUser.MessageID != "msg-q1" || queuedUser.TriggerSeq != 17 {
		t.Fatalf("expected restored queued user task identity messageId=msg-q1 triggerSeq=17, got %+v", queuedUser)
	}

	h2.spaceMu.Lock()
	rt2 := h2.spaceRuntimes[runKey]
	if rt2 == nil {
		h2.spaceMu.Unlock()
		t.Fatal("expected restored spaceRuntime")
	}
	if rt2.cancelGen != 2 || rt2.chainWakes["chain-1"] != 3 {
		h2.spaceMu.Unlock()
		t.Fatalf("expected cancelGen=2 chainWakes[chain-1]=3, got cancelGen=%d chainWakes=%v", rt2.cancelGen, rt2.chainWakes)
	}
	if rt2.batches["batch-1"] == nil || !rt2.batches["batch-1"].results["run-b1"].done {
		h2.spaceMu.Unlock()
		t.Fatalf("expected batch-1 restored with completed worker result")
	}
	if len(rt2.leases) != 0 {
		h2.spaceMu.Unlock()
		t.Fatalf("expected stale lease from previous boot reclaimed on restart, got %+v", rt2.leases)
	}
	h2.spaceMu.Unlock()
}

func TestSpaceRuntimeSweeperReapsExpiredLeaseAndClaims(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	sp := h.spaces.create(Space{
		ID:           "sp-sweep",
		Name:         "Sweep Space",
		MemberBotIDs: []string{"bot-a"},
		LeadBotID:    "bot-a",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.leases["bot-a"] = &SpaceRunLease{
		RunID:       "run-stale",
		BotID:       "bot-a",
		BootID:      h.bootID,
		StartedAt:   now() - 600_000,
		HeartbeatAt: now() - 600_000,
		ExpiresAt:   now() - 10_000,
	}
	rt.claims["claim-1"] = &SpaceResourceClaim{
		ID:         "claim-1",
		Kind:       "file",
		Resource:   "src/main.go",
		BotID:      "bot-a",
		RunID:      "run-stale",
		AcquiredAt: now() - 600_000,
		ExpiresAt:  now() + 60_000, // still valid TTL, but owner run lease expired!
	}
	rt.claims["claim-expired"] = &SpaceResourceClaim{
		ID:         "claim-expired",
		Kind:       "task",
		Resource:   "task-1",
		BotID:      "bot-a",
		AcquiredAt: now() - 600_000,
		ExpiresAt:  now() - 1_000,
	}
	h.spaceMu.Unlock()

	cleaned := h.sweepSpaceRuntimeNow(sp.ID, sess.ID)
	if cleaned != 3 {
		t.Fatalf("expected 3 expired entries swept (1 lease + 2 claims), got %d", cleaned)
	}
	h.spaceMu.Lock()
	if len(rt.leases) != 0 || len(rt.claims) != 0 {
		h.spaceMu.Unlock()
		t.Fatalf("expected leases and claims empty after sweep, got leases=%d claims=%d", len(rt.leases), len(rt.claims))
	}
	h.spaceMu.Unlock()
}
