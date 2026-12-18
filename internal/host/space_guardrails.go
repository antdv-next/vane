package host

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
)

const (
	defaultSpaceWakeDebounce   = 50 * time.Millisecond
	spaceDuplicateMinRunes     = 20
	spaceDuplicateThreshold    = 0.85
	spaceRecentOutputsCap      = 24
	spaceMsgArbitrationCap     = 64
	spaceDuplicateWindowMillis = 120_000
)

type spaceMsgArbitration struct {
	triggerSeq int64
	chainID    string
	primaryID  string
	targets    []string
	launched   map[string]bool
	createdAt  int64
}

type spacePublishedOutput struct {
	runID      string
	botID      string
	botName    string
	chainID    string
	triggerSeq int64
	normalized string
	grams      map[string]struct{}
	at         int64
}

type spacePendingWake struct {
	timer        *time.Timer
	spaceID      string
	sessionID    string
	botID        string
	sources      []string
	reasons      []string
	instructions []string
	hop          int
	chainID      string
	dispatchedBy string
	triggerSeq   int64
	cancelGen    int
}

// registerSpaceMsgArbitrationLocked elects a primary speaker for a user message
// (preferring the first mentioned member or Leader) and prevents duplicate
// launches for the same (triggerSeq, botID).
func registerSpaceMsgArbitrationLocked(rt *spaceRuntime, triggerSeq int64, chainID string, targetIDs []string, leadID string) *spaceMsgArbitration {
	if rt == nil || len(targetIDs) == 0 {
		return nil
	}
	if rt.msgArbs == nil {
		rt.msgArbs = map[int64]*spaceMsgArbitration{}
	}
	if existing, ok := rt.msgArbs[triggerSeq]; ok && triggerSeq > 0 {
		return existing
	}
	primary := targetIDs[0]
	for _, id := range targetIDs {
		if id == leadID && leadID != "" {
			primary = id
			break
		}
	}
	arb := &spaceMsgArbitration{
		triggerSeq: triggerSeq,
		chainID:    chainID,
		primaryID:  primary,
		targets:    append([]string(nil), targetIDs...),
		launched:   map[string]bool{},
		createdAt:  now(),
	}
	if triggerSeq > 0 {
		rt.msgArbs[triggerSeq] = arb
		if len(rt.msgArbs) > spaceMsgArbitrationCap {
			var oldestKey int64
			var oldestAt int64 = math.MaxInt64
			for k, v := range rt.msgArbs {
				if v != nil && v.createdAt < oldestAt {
					oldestAt = v.createdAt
					oldestKey = k
				}
			}
			if oldestKey != 0 {
				delete(rt.msgArbs, oldestKey)
			}
		}
	}
	return arb
}

func (h *Host) spaceArbitrationHint(runKey, botID string, triggerSeq int64) string {
	if triggerSeq <= 0 {
		return ""
	}
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	var primaryID string
	var targetCount int
	if rt != nil && rt.msgArbs != nil {
		if arb := rt.msgArbs[triggerSeq]; arb != nil {
			primaryID = arb.primaryID
			targetCount = len(arb.targets)
		}
	}
	h.spaceMu.Unlock()
	if targetCount <= 1 || primaryID == "" {
		return ""
	}
	if botID == primaryID {
		return "【多成员仲裁】本条消息同时提到了多位成员，你被选为主回复者，请给出清晰的核心答复，避免与其他成员重复。"
	}
	return fmt.Sprintf("【多成员仲裁】本条消息同时提到了多位成员（主回复者：%s）；请仅从你的专业角度补充增量信息，避免逐字重复主回复者内容。", h.botDisplayName(primaryID))
}

// coalesceSpaceQueueLocked merges duplicate or bursty pending wakes for the
// same busy member into a single pending rerun instead of stacking duplicates.
// Returns (coalesced, queueLen).
func coalesceSpaceQueueLocked(sess *spaceMemberSession, inv *spaceInvoke) (bool, int) {
	if sess == nil || inv == nil || len(sess.queue) == 0 {
		return false, 0
	}
	// Batch worker tasks carry distinct runIDs that must settle their batch individually.
	if inv.batchID != "" {
		return false, len(sess.queue)
	}
	for _, existing := range sess.queue {
		if existing == nil || existing.batchID != "" {
			continue
		}
		if existing.expectedCancelGen != inv.expectedCancelGen &&
			existing.expectedCancelGen != currentSpaceCancelGen &&
			inv.expectedCancelGen != currentSpaceCancelGen {
			continue
		}
		// Coalesce consecutive handoffs into a single pending rerun.
		if inv.source == "handoff" && existing.source == "handoff" {
			mergeSpaceInvokeInto(existing, inv)
			return true, len(sess.queue)
		}
		// Exact duplicate triggerSeq for same mention/lead source -> coalesce.
		if inv.triggerSeq > 0 && existing.triggerSeq == inv.triggerSeq && existing.source == inv.source {
			mergeSpaceInvokeInto(existing, inv)
			return true, len(sess.queue)
		}
	}
	return false, len(sess.queue)
}

func mergeSpaceInvokeInto(dst, src *spaceInvoke) {
	if dst == nil || src == nil {
		return
	}
	srcInst := strings.TrimSpace(src.instruction)
	dstInst := strings.TrimSpace(dst.instruction)
	if srcInst != "" && srcInst != dstInst && !strings.Contains(dstInst, srcInst) {
		if dstInst == "" {
			dst.instruction = srcInst
		} else {
			dst.instruction = dstInst + "\n\n---\n\n" + srcInst
		}
	}
	if src.triggerSeq > dst.triggerSeq {
		dst.triggerSeq = src.triggerSeq
	}
	if src.hop > dst.hop {
		dst.hop = src.hop
	}
	if len(src.extraBlocks) > 0 {
		dst.extraBlocks = append(dst.extraBlocks, src.extraBlocks...)
	}
	if src.dispatchedBy != "" && dst.dispatchedBy != src.dispatchedBy && !strings.Contains(dst.dispatchedBy, src.dispatchedBy) {
		if dst.dispatchedBy == "" {
			dst.dispatchedBy = src.dispatchedBy
		} else {
			dst.dispatchedBy += "、" + src.dispatchedBy
		}
	}
}

// scheduleDebouncedSpaceWake coalesces rapid concurrent space_wake handoffs
// targeting the same member within a short debounce window before launching.
func (h *Host) scheduleDebouncedSpaceWake(spaceID, sessionID, botID, instruction string, hop int, dispatchedBy string, triggerSeq int64, cancelGen int, chainID string) {
	debounce := h.spaceWakeDebounce
	if debounce <= 0 {
		h.launchSpaceBot(spaceID, sessionID, func(release func()) {
			h.invokeSpaceBotWithRelease(context.Background(), spaceID, sessionID, botID, "run-"+newID(), "handoff", instruction, nil, hop, "", dispatchedBy, triggerSeq, cancelGen, chainID, release)
		})
		return
	}

	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing || (cancelGen != currentSpaceCancelGen && rt.cancelGen != cancelGen) {
		h.spaceMu.Unlock()
		return
	}
	if rt.pendingWakes == nil {
		rt.pendingWakes = map[string]*spacePendingWake{}
	}
	if existing, ok := rt.pendingWakes[botID]; ok && existing != nil && existing.cancelGen == cancelGen {
		if trimmed := strings.TrimSpace(instruction); trimmed != "" {
			dup := false
			for _, prev := range existing.instructions {
				if prev == trimmed {
					dup = true
					break
				}
			}
			if !dup {
				existing.instructions = append(existing.instructions, trimmed)
			}
		}
		if dispatchedBy != "" && !strings.Contains(existing.dispatchedBy, dispatchedBy) {
			if existing.dispatchedBy == "" {
				existing.dispatchedBy = dispatchedBy
			} else {
				existing.dispatchedBy += "、" + dispatchedBy
			}
		}
		if triggerSeq > existing.triggerSeq {
			existing.triggerSeq = triggerSeq
		}
		if hop > existing.hop {
			existing.hop = hop
		}
		h.spaceMu.Unlock()
		return
	}

	pw := &spacePendingWake{
		spaceID:      spaceID,
		sessionID:    sessionID,
		botID:        botID,
		instructions: []string{strings.TrimSpace(instruction)},
		hop:          hop,
		chainID:      chainID,
		dispatchedBy: dispatchedBy,
		triggerSeq:   triggerSeq,
		cancelGen:    cancelGen,
	}
	rt.pendingStarts++
	rt.pendingWakes[botID] = pw
	pw.timer = time.AfterFunc(debounce, func() {
		h.flushDebouncedSpaceWake(runKey, botID, pw)
	})
	h.spaceMu.Unlock()
}

func (h *Host) flushDebouncedSpaceWake(runKey, botID string, expected *spacePendingWake) {
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt.closing || rt.pendingWakes == nil || rt.pendingWakes[botID] != expected {
		if rt != nil && rt.pendingStarts > 0 && rt.pendingWakes != nil && rt.pendingWakes[botID] == expected {
			delete(rt.pendingWakes, botID)
			rt.pendingStarts--
		}
		h.spaceMu.Unlock()
		return
	}
	delete(rt.pendingWakes, botID)
	if expected.cancelGen != currentSpaceCancelGen && rt.cancelGen != expected.cancelGen {
		if rt.pendingStarts > 0 {
			rt.pendingStarts--
		}
		h.spaceMu.Unlock()
		return
	}
	mergedInstruction := strings.Join(expected.instructions, "\n\n---\n\n")
	h.spaceMu.Unlock()

	h.launchSpaceBotReserved(expected.spaceID, expected.sessionID, func(release func()) {
		h.invokeSpaceBotWithRelease(
			context.Background(),
			expected.spaceID,
			expected.sessionID,
			expected.botID,
			"run-"+newID(),
			"handoff",
			mergedInstruction,
			nil,
			expected.hop,
			"",
			expected.dispatchedBy,
			expected.triggerSeq,
			expected.cancelGen,
			expected.chainID,
			release,
		)
	})
}

func (h *Host) cancelPendingWakesLocked(rt *spaceRuntime) {
	if rt == nil || len(rt.pendingWakes) == 0 {
		return
	}
	for botID, pw := range rt.pendingWakes {
		if pw != nil && pw.timer != nil {
			if pw.timer.Stop() && rt.pendingStarts > 0 {
				rt.pendingStarts--
			}
		}
		delete(rt.pendingWakes, botID)
	}
}

// normalizeSpaceOutputText strips dispatch markup, punctuation, and whitespace
// variance so near-verbatim duplicate replies across bots are reliably detected.
func normalizeSpaceOutputText(text string) string {
	clean := stripSpaceDispatchBlocks(text)
	var b strings.Builder
	b.Grow(len(clean))
	prevSpace := false
	for _, r := range strings.ToLower(clean) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if unicode.IsSpace(r) && !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func outputCharacterGrams(norm string) map[string]struct{} {
	runes := []rune(norm)
	grams := make(map[string]struct{}, len(runes))
	if len(runes) < 3 {
		if len(runes) > 0 {
			grams[norm] = struct{}{}
		}
		return grams
	}
	for i := 0; i <= len(runes)-3; i++ {
		grams[string(runes[i:i+3])] = struct{}{}
	}
	return grams
}

// spaceOutputSimilarity computes a [0,1] similarity score between two normalized
// bot outputs using exact match + rune trigram Sørensen-Dice coefficient.
func spaceOutputSimilarity(normA string, gramsA map[string]struct{}, normB string, gramsB map[string]struct{}) float64 {
	if normA == "" || normB == "" {
		return 0
	}
	if normA == normB {
		return 1.0
	}
	if len(gramsA) == 0 || len(gramsB) == 0 {
		return 0
	}
	small, large := gramsA, gramsB
	if len(small) > len(large) {
		small, large = large, small
	}
	inter := 0
	for g := range small {
		if _, ok := large[g]; ok {
			inter++
		}
	}
	return float64(2*inter) / float64(len(gramsA)+len(gramsB))
}

// detectDuplicateSpaceOutput checks whether cleanOutput duplicates a recent
// peer bot reply in the same chain, trigger message, or recent time window.
// When not duplicate, it records the output for future comparisons.
func (h *Host) detectAndRecordSpaceOutput(runKey string, run *spaceRun, cleanOutput string) (dupOf *spacePublishedOutput, similarity float64) {
	if run == nil {
		return nil, 0
	}
	norm := normalizeSpaceOutputText(cleanOutput)
	if len([]rune(norm)) < spaceDuplicateMinRunes {
		return nil, 0
	}
	grams := outputCharacterGrams(norm)
	ts := now()

	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	rt := h.spaceRuntimes[runKey]
	if rt == nil || rt.closing {
		return nil, 0
	}

	var best *spacePublishedOutput
	var bestSim float64
	for i := len(rt.recentOutputs) - 1; i >= 0; i-- {
		prev := rt.recentOutputs[i]
		if prev.botID == run.botID {
			continue
		}
		sameScope := (run.chainID != "" && prev.chainID == run.chainID) ||
			(run.triggerSeq > 0 && prev.triggerSeq == run.triggerSeq) ||
			(ts-prev.at <= spaceDuplicateWindowMillis)
		if !sameScope {
			continue
		}
		sim := spaceOutputSimilarity(norm, grams, prev.normalized, prev.grams)
		if sim > bestSim {
			bestSim = sim
			cp := prev
			best = &cp
		}
	}
	if best != nil && bestSim >= spaceDuplicateThreshold {
		return best, bestSim
	}

	rt.recentOutputs = append(rt.recentOutputs, spacePublishedOutput{
		runID:      run.runID,
		botID:      run.botID,
		botName:    run.botName,
		chainID:    run.chainID,
		triggerSeq: run.triggerSeq,
		normalized: norm,
		grams:      grams,
		at:         ts,
	})
	if len(rt.recentOutputs) > spaceRecentOutputsCap {
		rt.recentOutputs = rt.recentOutputs[len(rt.recentOutputs)-spaceRecentOutputsCap:]
	}
	return nil, bestSim
}
