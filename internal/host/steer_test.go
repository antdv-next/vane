package host

import (
	"context"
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

	// Verify active turn was NOT cancelled.
	h.liveMu.Lock()
	l := h.lives["chat-steer"]
	if l.state.Status != "running" || l.pendingSteer == nil {
		h.liveMu.Unlock()
		t.Fatalf("expected conversation still running with pendingSteer queued, got status=%s pending=%v", l.state.Status, l.pendingSteer)
	}
	h.liveMu.Unlock()

	// Completing the active turn naturally must immediately dispatch the steered message at turn boundary.
	h.finishTurn("chat-steer", Event{"type": "turn_end", "stopReason": "end_turn"})

	deadline := time.Now().Add(3 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		for _, ev := range h.store.transcript("chat-steer") {
			if ev["type"] == "user_message" && ev["idempotencyKey"] == "steer-1" {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !found {
		t.Fatal("expected turn-boundary steer message dispatched right after finishTurn")
	}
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
	h.liveMu.Lock()
	ps := h.lives["chat-int"].pendingSteer
	h.liveMu.Unlock()
	if ps == nil || !ps.forceAfterCancel {
		t.Fatalf("expected pendingSteer with forceAfterCancel=true, got %+v", ps)
	}
}
