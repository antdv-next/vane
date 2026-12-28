package host

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestConversationSteerQueuesAtTurnBoundaryWithoutCancelling(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	h.store.create(Meta{
		ID:        "chat-steer",
		Title:     "Steer",
		AgentID:   "missing-agent",
		AgentName: "Missing",
		Cwd:       dir,
	})
	h.liveMu.Lock()
	h.lives["chat-steer"] = &live{
		state: LiveState{
			Status:        "running",
			TurnStartedAt: now(),
		},
		pending: map[string]bool{},
	}
	h.liveMu.Unlock()

	res, err := api.Steer(context.Background(), "chat-steer", []Block{{"type": "text", "text": "switch to plan B"}}, "steer-1")
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if res.Mode != "turn_boundary" {
		t.Fatalf("expected turn_boundary mode, got %+v", res)
	}

	// Verify active turn was NOT cancelled and live.PendingSteer exposes the message.
	h.liveMu.Lock()
	l := h.lives["chat-steer"]
	if l.state.Status != "running" || l.pendingSteer == nil {
		h.liveMu.Unlock()
		t.Fatalf("expected conversation still running with pendingSteer queued, got status=%s pending=%v", l.state.Status, l.pendingSteer)
	}
	if len(l.state.PendingSteer) != 1 || l.state.PendingSteer[0]["text"] != "switch to plan B" {
		h.liveMu.Unlock()
		t.Fatalf("expected live.PendingSteer to expose queued blocks, got %+v", l.state.PendingSteer)
	}
	h.liveMu.Unlock()

	// Verify the emitted notice includes the user's steer message preview.
	foundNotice := false
	for _, ev := range h.store.transcript("chat-steer") {
		if ev["type"] == "notice" {
			if txt, _ := ev["text"].(string); strings.Contains(txt, "switch to plan B") {
				foundNotice = true
			}
		}
	}
	if !foundNotice {
		t.Fatalf("expected steer notice to include message preview, transcript=%+v", h.store.transcript("chat-steer"))
	}

	// Completing the active turn naturally must clear PendingSteer and dispatch at turn boundary.
	h.finishTurn("chat-steer", Event{"type": "turn_end", "stopReason": "end_turn"})

	h.liveMu.Lock()
	if cur := h.lives["chat-steer"]; cur != nil && len(cur.state.PendingSteer) != 0 {
		h.liveMu.Unlock()
		t.Fatalf("expected live.PendingSteer cleared on finishTurn, got %+v", cur.state.PendingSteer)
	}
	h.liveMu.Unlock()

	if !waitForUserMessage(h, "chat-steer", "steer-1") {
		t.Fatal("expected turn-boundary steer message dispatched right after finishTurn")
	}
}

func TestConversationSteerClearedOnManualCancel(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	h.store.create(Meta{
		ID:        "chat-steer-cancel",
		Title:     "SteerCancel",
		AgentID:   "missing-agent",
		AgentName: "Missing",
		Cwd:       dir,
	})
	h.liveMu.Lock()
	h.lives["chat-steer-cancel"] = &live{
		state: LiveState{
			Status:        "running",
			TurnStartedAt: now(),
		},
		pending: map[string]bool{},
	}
	h.liveMu.Unlock()

	if _, err := api.Steer(context.Background(), "chat-steer-cancel", []Block{{"type": "text", "text": "abandoned steer"}}, "steer-cancel-1"); err != nil {
		t.Fatalf("Steer: %v", err)
	}

	// User manually cancels the turn: non-destructive pendingSteer must be discarded, not leaked to a future turn.
	h.finishTurn("chat-steer-cancel", Event{"type": "turn_end", "stopReason": "cancelled"})

	h.liveMu.Lock()
	l := h.lives["chat-steer-cancel"]
	if l.pendingSteer != nil || len(l.state.PendingSteer) != 0 {
		h.liveMu.Unlock()
		t.Fatalf("expected pendingSteer cleared on manual cancel, got pending=%v state=%v", l.pendingSteer, l.state.PendingSteer)
	}
	h.liveMu.Unlock()
}

// waitForUserMessage reports whether the user message sent with idempotencyKey
// reaches the transcript of conversation id within a few seconds.
func waitForUserMessage(h *Host, id, idempotencyKey string) bool {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range h.store.transcript(id) {
			if ev["type"] == "user_message" && ev["idempotencyKey"] == idempotencyKey {
				return true
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func TestConversationInterruptMarksForceAfterCancel(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	h.store.create(Meta{
		ID:        "chat-int",
		Title:     "Interrupt",
		AgentID:   "missing-agent",
		AgentName: "Missing",
		Cwd:       dir,
	})
	h.liveMu.Lock()
	h.lives["chat-int"] = &live{
		state: LiveState{
			Status:        "running",
			TurnStartedAt: now(),
		},
		pending: map[string]bool{},
	}
	h.liveMu.Unlock()

	if err := api.Interrupt(context.Background(), "chat-int", []Block{{"type": "text", "text": "abort and redo"}}, "int-1"); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	// With a sidecar running, its "cancel" answers a session it does not know
	// with turn_end/cancelled, so the steer may already have been taken and
	// dispatched by now. Without one it is still pending.
	var ps *pendingConversationSteer
	h.liveMu.Lock()
	if l := h.lives["chat-int"]; l != nil {
		ps = l.pendingSteer
	}
	h.liveMu.Unlock()
	if ps != nil && !ps.forceAfterCancel {
		t.Fatalf("expected pendingSteer with forceAfterCancel=true, got %+v", ps)
	}

	// Either way the message must go out once the cancelled turn settles.
	h.finishTurn("chat-int", Event{"type": "turn_end", "stopReason": "cancelled"})
	if !waitForUserMessage(h, "chat-int", "int-1") {
		t.Fatal("expected interrupt message dispatched after the cancelled turn settled")
	}
}

func TestConversationInterruptPromotesPendingSteer(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	h.store.create(Meta{
		ID:        "chat-promote",
		Title:     "Promote",
		AgentID:   "missing-agent",
		AgentName: "Missing",
		Cwd:       dir,
	})
	h.liveMu.Lock()
	h.lives["chat-promote"] = &live{
		state: LiveState{
			Status:        "running",
			TurnStartedAt: now(),
		},
		pending: map[string]bool{},
	}
	h.liveMu.Unlock()

	blocks := []Block{{"type": "text", "text": "promote me"}}
	if _, err := api.Steer(context.Background(), "chat-promote", blocks, "steer-keep"); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	// Promoting via Interrupt with empty idempotencyKey preserves the steer's key and forces dispatch after cancel.
	if err := api.Interrupt(context.Background(), "chat-promote", blocks, ""); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	h.finishTurn("chat-promote", Event{"type": "turn_end", "stopReason": "cancelled"})
	if !waitForUserMessage(h, "chat-promote", "steer-keep") {
		t.Fatal("expected promoted pending steer dispatched after cancelled turn settled")
	}
}
