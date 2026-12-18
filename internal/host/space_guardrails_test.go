package host

import (
	"strings"
	"testing"
	"time"
)

func TestSpaceMessageArbitrationElectsPrimaryAndGeneratesHints(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	sp := h.spaces.create(Space{
		ID:           "sp-arb",
		Name:         "Arb Space",
		MemberBotIDs: []string{"bot-a", "bot-b"},
		LeadBotID:    "bot-b",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	arb := registerSpaceMsgArbitrationLocked(rt, 10, "chain-1", []string{"bot-a", "bot-b"}, "bot-b")
	h.spaceMu.Unlock()

	if arb.primaryID != "bot-b" {
		t.Fatalf("expected leader bot-b elected as primary, got %s", arb.primaryID)
	}
	primaryHint := h.spaceArbitrationHint(runKey, "bot-b", 10)
	secondaryHint := h.spaceArbitrationHint(runKey, "bot-a", 10)
	if !strings.Contains(primaryHint, "主回复者") {
		t.Fatalf("expected primary hint, got %q", primaryHint)
	}
	if !strings.Contains(secondaryHint, "增量信息") {
		t.Fatalf("expected secondary hint, got %q", secondaryHint)
	}
}

func TestSpaceQueueCoalescesPendingHandoffsForBusyMember(t *testing.T) {
	sess := &spaceMemberSession{
		botID:  "bot-a",
		status: "running",
		queue: []*spaceInvoke{
			{
				botID:             "bot-a",
				runID:             "r1",
				source:            "handoff",
				instruction:       "first wake reason",
				dispatchedBy:      "BotB",
				triggerSeq:        5,
				expectedCancelGen: 1,
			},
		},
	}

	coalesced, qLen := coalesceSpaceQueueLocked(sess, &spaceInvoke{
		botID:             "bot-a",
		runID:             "r2",
		source:            "handoff",
		instruction:       "second wake reason",
		dispatchedBy:      "BotC",
		triggerSeq:        8,
		expectedCancelGen: 1,
	})
	if !coalesced || qLen != 1 {
		t.Fatalf("expected handoff coalesced into 1 item, got coalesced=%v len=%d", coalesced, qLen)
	}
	if !strings.Contains(sess.queue[0].instruction, "first wake reason") || !strings.Contains(sess.queue[0].instruction, "second wake reason") {
		t.Fatalf("expected merged instructions, got %q", sess.queue[0].instruction)
	}
	if sess.queue[0].triggerSeq != 8 {
		t.Fatalf("expected triggerSeq updated to 8, got %d", sess.queue[0].triggerSeq)
	}

	// Distinct batch tasks must NOT be coalesced.
	coalescedBatch, _ := coalesceSpaceQueueLocked(sess, &spaceInvoke{
		botID:             "bot-a",
		runID:             "r3",
		source:            "dispatch",
		batchID:           "batch-1",
		instruction:       "batch job",
		expectedCancelGen: 1,
	})
	if coalescedBatch {
		t.Fatal("batch worker tasks must not be coalesced")
	}
}

func TestSpaceDebouncedWakeCoalescesRapidBurst(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	h.spaceWakeDebounce = 120 * time.Millisecond
	sp := h.spaces.create(Space{
		ID:           "sp-debounce",
		Name:         "Debounce Space",
		MemberBotIDs: []string{"bot-a", "bot-b"},
		LeadBotID:    "bot-a",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	h.scheduleDebouncedSpaceWake(sp.ID, sess.ID, "bot-b", "wake one", 1, "BotA", 10, 0, "chain-1")
	h.scheduleDebouncedSpaceWake(sp.ID, sess.ID, "bot-b", "wake two", 1, "BotC", 12, 0, "chain-1")

	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	pw := rt.pendingWakes["bot-b"]
	if pw == nil {
		h.spaceMu.Unlock()
		t.Fatal("expected pending debounced wake")
	}
	if len(pw.instructions) != 2 {
		h.spaceMu.Unlock()
		t.Fatalf("expected 2 merged wake instructions, got %v", pw.instructions)
	}
	if rt.pendingStarts != 1 {
		h.spaceMu.Unlock()
		t.Fatalf("expected only 1 pendingStart reserved for coalesced burst, got %d", rt.pendingStarts)
	}
	// Cancel before timer fires to keep test isolated without spawning sidecar.
	h.cancelPendingWakesLocked(rt)
	if rt.pendingStarts != 0 {
		h.spaceMu.Unlock()
		t.Fatalf("expected pendingStarts decremented to 0 after cancel, got %d", rt.pendingStarts)
	}
	h.spaceMu.Unlock()
}

func TestSpaceDuplicateOutputDetectionSuppressesCascadingHandoffs(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	sp := h.spaces.create(Space{
		ID:           "sp-dup",
		Name:         "Dup Space",
		MemberBotIDs: []string{"bot-a", "bot-b"},
		LeadBotID:    "bot-a",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	h.spaceMu.Lock()
	_ = h.spaceRuntimeLocked(runKey)
	h.spaceMu.Unlock()

	msg := "我已经完成了数据库迁移脚本与回滚方案的检查，所有索引和字段类型均符合生产规范，可以直接进入集成测试阶段。"
	runA := &spaceRun{runID: "run-a", botID: "bot-a", botName: "BotA", chainID: "c1", triggerSeq: 5}
	dup, _ := h.detectAndRecordSpaceOutput(runKey, runA, msg)
	if dup != nil {
		t.Fatalf("first reply should not be flagged duplicate: %+v", dup)
	}

	// Near-verbatim reply from peer bot-b in the same chain.
	runB := &spaceRun{runID: "run-b", botID: "bot-b", botName: "BotB", chainID: "c1", triggerSeq: 5}
	nearDup := "我已经完成了数据库迁移脚本与回滚方案的检查，所有索引和字段类型均符合生产规范，可以直接进入集成测试阶段！"
	dup, sim := h.detectAndRecordSpaceOutput(runKey, runB, nearDup)
	if dup == nil || dup.runID != "run-a" || sim < 0.85 {
		t.Fatalf("expected peer near-duplicate detected against run-a, got dup=%+v sim=%.3f", dup, sim)
	}

	// Distinct reply from peer bot-b should NOT be flagged.
	distinct := "从安全审计角度补充：建议为外部回调接口增加 HMAC 签名校验与重放窗口限制，并补充速率限制测试。"
	dup2, sim2 := h.detectAndRecordSpaceOutput(runKey, runB, distinct)
	if dup2 != nil {
		t.Fatalf("distinct reply wrongly flagged duplicate: dup=%+v sim=%.3f", dup2, sim2)
	}
}
