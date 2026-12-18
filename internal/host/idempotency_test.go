package host

import (
	"context"
	"sync"
	"testing"
)

func TestSendIdempotencyKeyDeduplicatesRetriesAndPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	api := NewAPI(h)

	h.store.create(Meta{
		ID:        "chat-idemp",
		Title:     "Idemp",
		AgentID:   "missing-agent",
		AgentName: "Missing",
		Cwd:       dir,
	})

	// First send commits user_message (connect may fail gracefully with turn_end error).
	if err := api.Send(context.Background(), "chat-idemp", []Block{{"type": "text", "text": "hello once"}}, "req-abc-1"); err != nil {
		t.Fatalf("first Send failed: %v", err)
	}
	// Retry with the exact same idempotency key must be a no-op returning nil.
	if err := api.Send(context.Background(), "chat-idemp", []Block{{"type": "text", "text": "hello once"}}, "req-abc-1"); err != nil {
		t.Fatalf("duplicate Send failed: %v", err)
	}

	evs := h.store.transcript("chat-idemp")
	userCount := 0
	var firstMsgID string
	for _, e := range evs {
		if e["type"] == "user_message" {
			userCount++
			firstMsgID, _ = e["id"].(string)
			if e["idempotencyKey"] != "req-abc-1" {
				t.Fatalf("expected idempotencyKey stamped on user_message, got %#v", e["idempotencyKey"])
			}
		}
	}
	if userCount != 1 {
		t.Fatalf("expected exactly 1 user_message after retry, got %d", userCount)
	}
	if firstMsgID == "" {
		t.Fatal("expected deterministic non-empty user_message id")
	}

	h.Close()

	// Restart host on the same DataDir: same key must still deduplicate!
	h2, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	api2 := NewAPI(h2)
	if err := api2.Send(context.Background(), "chat-idemp", []Block{{"type": "text", "text": "hello once"}}, "req-abc-1"); err != nil {
		t.Fatalf("post-restart duplicate Send failed: %v", err)
	}
	evs2 := h2.store.transcript("chat-idemp")
	userCount2 := 0
	for _, e := range evs2 {
		if e["type"] == "user_message" {
			userCount2++
		}
	}
	if userCount2 != 1 {
		t.Fatalf("expected still 1 user_message after restart retry, got %d", userCount2)
	}
}

func TestSendSpaceIdempotencyKeyDeduplicatesConcurrentAndRepeatedSubmits(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	sp := h.spaces.create(Space{
		ID:           "sp-idemp",
		Name:         "Idemp Space",
		MemberBotIDs: []string{"bot-a"},
		LeadBotID:    "bot-a",
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]
	runKey := spaceRunKey(sp.ID, sess.ID)

	// Fire 5 concurrent SendSpace calls with the same idempotency key.
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := 0; i < 5; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[idx] = api.SendSpace(context.Background(), sp.ID, sess.ID, []Block{{"type": "text", "text": "deploy now"}}, "space-key-42")
		}()
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent call %d returned error: %v", i, e)
		}
	}
	// Follow-up retry after completion.
	if err := api.SendSpace(context.Background(), sp.ID, sess.ID, []Block{{"type": "text", "text": "deploy now"}}, "space-key-42"); err != nil {
		t.Fatalf("retry SendSpace failed: %v", err)
	}

	evs := h.spaces.transcript(runKey)
	userCount := 0
	for _, e := range evs {
		if e["type"] == "user_message" {
			userCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("expected exactly 1 space user_message across concurrent retries, got %d", userCount)
	}
}
