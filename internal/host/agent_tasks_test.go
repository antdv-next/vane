package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setupEnabledAgentHost(t *testing.T, maxConc, maxPerMin int) (*Host, *AgentAdmin, string, string, string) {
	t.Helper()
	h, dataDir := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	workDir := t.TempDir()
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:             true,
		AllowRoots:          []string{workDir},
		AllowedAgentIDs:     []string{"claude-code"},
		PermissionMode:      agentPermissionPassthrough,
		MaxConcurrentTasks:  maxConc,
		MaxSubmitsPerMinute: maxPerMin,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	c1, err := admin.CreateCredential("client-a", 0)
	if err != nil {
		t.Fatalf("CreateCredential a: %v", err)
	}
	c2, err := admin.CreateCredential("client-b", 0)
	if err != nil {
		t.Fatalf("CreateCredential b: %v", err)
	}
	// Stub startTaskHook by default so unit tests control lifecycle transitions deterministically.
	h.TaskStore().startTaskHook = func(taskID, convID, prompt, contSummary string) {}
	return h, admin, dataDir, c1.Credential.CredentialID, c2.Credential.CredentialID
}

func TestTaskStoreSubmitIdempotencyQuotasAndCrossCredentialIsolation(t *testing.T) {
	h, _, _, credA, credB := setupEnabledAgentHost(t, 2, 10)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}
	callerB := AgentCaller{CredentialID: credB}

	// Empty idempotencyKey rejected.
	if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		AgentID: "claude-code", Cwd: workDir, Prompt: "hello",
	}); err == nil {
		t.Fatalf("expected empty idempotencyKey to be rejected")
	}

	// Same (CredentialID, IdempotencyKey) deduplicates and returns the exact same TaskID.
	snap1, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "k-1", AgentID: "claude-code", Cwd: workDir, Prompt: "task 1",
	})
	if err != nil {
		t.Fatalf("Submit 1: %v", err)
	}
	snap1Dup, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "k-1", AgentID: "claude-code", Cwd: workDir, Prompt: "task 1",
	})
	if err != nil || snap1Dup.TaskID != snap1.TaskID {
		t.Fatalf("expected deduplicated task %s, got %+v err=%v", snap1.TaskID, snap1Dup, err)
	}

	// Cross-credential isolation: credB cannot Get, Wait, Cancel, or RespondPermission on credA's task.
	if _, err := ts.Get(callerB, snap1.TaskID); err == nil {
		t.Fatalf("expected Get from another credential to fail")
	}
	if _, err := ts.Cancel(context.Background(), callerB, snap1.TaskID); err == nil {
		t.Fatalf("expected Cancel from another credential to fail")
	}
	listB, err := ts.List(callerB, ListTasksRequest{})
	if err != nil || len(listB) != 0 {
		t.Fatalf("expected credB List to be empty, got %+v err=%v", listB, err)
	}

	// Second task in a distinct subdirectory hits MaxConcurrentTasks = 2; third is rejected.
	sub2 := filepath.Join(workDir, "sub2")
	sub3 := filepath.Join(workDir, "sub3")
	_ = os.MkdirAll(sub2, 0o755)
	_ = os.MkdirAll(sub3, 0o755)
	if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "k-2", AgentID: "claude-code", Cwd: sub2, Prompt: "task 2",
	}); err != nil {
		t.Fatalf("Submit 2: %v", err)
	}
	if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "k-3", AgentID: "claude-code", Cwd: sub3, Prompt: "task 3",
	}); err == nil || !strings.Contains(err.Error(), "并发任务数已达上限") {
		t.Fatalf("expected concurrency cap error, got: %v", err)
	}

	// Dispatch via AgentGateway.List returns only credA's 2 tasks.
	out, err := h.AgentGateway().Dispatch(context.Background(), callerA, "List", nil)
	if err != nil {
		t.Fatalf("AgentGateway.List: %v", err)
	}
	snaps, ok := out.([]TaskSnapshot)
	if !ok || len(snaps) != 2 {
		t.Fatalf("expected 2 tasks for credA, got %#v", out)
	}
}

func TestTaskStoreRestartConvergesNonTerminalTasksToFailed(t *testing.T) {
	h, _, dataDir, credA, _ := setupEnabledAgentHost(t, 10, 30)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}

	sub1 := filepath.Join(workDir, "r1")
	sub2 := filepath.Join(workDir, "r2")
	_ = os.MkdirAll(sub1, 0o755)
	_ = os.MkdirAll(sub2, 0o755)

	runningSnap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "r-1", AgentID: "claude-code", Cwd: sub1, Prompt: "in flight",
	})
	if err != nil {
		t.Fatalf("Submit running: %v", err)
	}
	doneSnap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "r-2", AgentID: "claude-code", Cwd: sub2, Prompt: "already done",
	})
	if err != nil {
		t.Fatalf("Submit done: %v", err)
	}
	ts.onTurnFinished(doneSnap.ConversationID, Event{"type": "turn_end", "stopReason": "end_turn"})

	h.Close()

	h2, err := New(Options{
		DataDir:  dataDir,
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "desktop",
		Push:     func(Push) {},
	})
	if err != nil {
		t.Fatalf("restart host: %v", err)
	}
	defer h2.Close()

	afterRunning, err := h2.TaskStore().Get(callerA, runningSnap.TaskID)
	if err != nil || afterRunning.State != taskStateFailed || afterRunning.EndedAt == 0 {
		t.Fatalf("expected non-terminal task converged to failed after restart, got %+v err=%v", afterRunning, err)
	}
	afterDone, err := h2.TaskStore().Get(callerA, doneSnap.TaskID)
	if err != nil || afterDone.State != taskStateSucceeded {
		t.Fatalf("expected succeeded task preserved after restart, got %+v err=%v", afterDone, err)
	}
}

func TestTaskStorePermissionPassthroughValidationAndFirstWriterWins(t *testing.T) {
	h, _, _, credA, _ := setupEnabledAgentHost(t, 10, 30)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}

	snap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "perm-1", AgentID: "claude-code", Cwd: workDir, Prompt: "run tests",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// Emit a normal permission_request and a truncated permission_request.
	ts.onAgentEvent(snap.ConversationID, Event{
		"type":      "permission_request",
		"requestId": "req-1",
		"toolCall": map[string]any{
			"title":    "Bash",
			"kind":     "execute",
			"rawInput": map[string]any{"command": "go test ./..."},
		},
		"options": []any{
			map[string]any{"optionId": "opt-allow-once", "name": "允许一次", "kind": "allow_once"},
			map[string]any{"optionId": "opt-allow-always", "name": "总是允许", "kind": "allow_always"},
			map[string]any{"optionId": "opt-reject-once", "name": "拒绝", "kind": "reject_once"},
		},
	})
	ts.onAgentEvent(snap.ConversationID, Event{
		"type":      "permission_request",
		"requestId": "req-trunc",
		"toolCall": map[string]any{
			"title":    "Bash",
			"kind":     "execute",
			"rawInput": map[string]any{"command": strings.Repeat("x", maxTaskPermDetailBytes+512)},
		},
		"options": []any{
			map[string]any{"optionId": "t-allow", "name": "允许一次", "kind": "allow_once"},
			map[string]any{"optionId": "t-reject", "name": "拒绝", "kind": "reject_once"},
		},
	})

	cur, err := ts.Get(callerA, snap.TaskID)
	if err != nil || cur.State != taskStateWaitingPermission || len(cur.PendingRequests) != 2 {
		t.Fatalf("expected waiting_permission with 2 pending requests, got %+v err=%v", cur, err)
	}
	if cur.PendingRequests[0].Command != "go test ./..." || !cur.PendingRequests[1].DetailTruncated {
		t.Fatalf("unexpected pending request details: %+v", cur.PendingRequests)
	}

	// Reject allow_always, empty optionId, and foreign optionId.
	if _, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-1", "opt-allow-always"); err == nil {
		t.Fatalf("expected allow_always rejected for external caller")
	}
	if _, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-1", ""); err == nil {
		t.Fatalf("expected empty optionId rejected for external caller")
	}
	if _, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-1", "foreign-opt"); err == nil {
		t.Fatalf("expected foreign optionId rejected")
	}

	// Truncated detail: external caller MUST NOT allow_once, only reject_once.
	if _, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-trunc", "t-allow"); err == nil {
		t.Fatalf("expected allow_once rejected when detailTruncated=true")
	}

	// Transient sidecar RPC error must roll back reservation so a subsequent retry succeeds.
	var rpcCalls atomic.Int32
	failFirst := true
	ts.permRPCHook = func(ctx context.Context, convID, requestID, optionID string) error {
		rpcCalls.Add(1)
		if failFirst {
			failFirst = false
			return errors.New("temporary pipe error")
		}
		return nil
	}
	if _, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-trunc", "t-reject"); err == nil {
		t.Fatalf("expected transient sidecar RPC error to propagate")
	}
	// Retry succeeds after rollback!
	resTrunc, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-trunc", "t-reject")
	if err != nil || !resTrunc.Applied {
		t.Fatalf("expected retry after transient error to succeed and apply, got %+v err=%v", resTrunc, err)
	}

	// First-writer-wins: concurrent local API.Respond + external RespondPermission on req-1
	// must send ONLY ONE RPC to sidecar; exactly one caller sees Applied=true.
	rpcCalls.Store(0)
	gate := make(chan struct{})
	ts.permRPCHook = func(ctx context.Context, convID, requestID, optionID string) error {
		rpcCalls.Add(1)
		<-gate
		return nil
	}

	var wg sync.WaitGroup
	var extRes, locRes RespondPermissionResult
	var extErr, locErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		extRes, extErr = ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-1", "opt-allow-once")
	}()
	go func() {
		defer wg.Done()
		locRes, locErr = ts.respondPermissionShared(context.Background(), snap.ConversationID, "req-1", "opt-reject-once", "local")
	}()
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()

	if extErr != nil || locErr != nil {
		t.Fatalf("unexpected errors in concurrent respond: extErr=%v locErr=%v", extErr, locErr)
	}
	if rpcCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 sidecar RPC call, got %d", rpcCalls.Load())
	}
	if extRes.Applied == locRes.Applied {
		t.Fatalf("expected exactly one winner (applied=true), got ext=%+v loc=%+v", extRes, locRes)
	}

	// Duplicate follow-up returns idempotent applied=false without hitting sidecar.
	dupRes, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "req-1", "opt-allow-once")
	if err != nil || dupRes.Applied || rpcCalls.Load() != 1 {
		t.Fatalf("expected idempotent applied=false without extra sidecar call, got %+v err=%v calls=%d", dupRes, err, rpcCalls.Load())
	}

	// Both pending requests resolved -> task returns from waiting_permission to running.
	afterAll, _ := ts.Get(callerA, snap.TaskID)
	if afterAll.State != taskStateRunning || len(afterAll.PendingRequests) != 0 {
		t.Fatalf("expected task back in running with 0 pending requests, got %+v", afterAll)
	}
}

func TestTaskStoreInitialModeAndRuntimeModeDeviationGuard(t *testing.T) {
	// Initial mode AND runtime mode classification checks (exact allowlist, no substring bugs).
	for _, forbidden := range []string{"bypassPermissions", "agent-full-access", "full-access", "acceptEdits", "plan", "mystery_custom_mode"} {
		if ok, _ := inspectInteractiveMode(&Modes{CurrentModeID: forbidden}, nil); ok {
			t.Fatalf("expected mode %q rejected under passthrough", forbidden)
		}
	}
	if ok, _ := inspectInteractiveMode(&Modes{CurrentModeID: "default"}, nil); !ok {
		t.Fatalf("expected default mode allowed")
	}
	// Fallback must NOT select "plan" (would silently turn a coding task read-only).
	if fb, ok := findInteractiveFallbackMode(&Modes{
		CurrentModeID: "build",
		AvailableModes: []Mode{
			{ID: "build", Name: "Build"},
			{ID: "plan", Name: "Plan"},
		},
	}); ok {
		t.Fatalf("expected no fallback when only build/plan exist, got %q", fb)
	}
	fb, ok := findInteractiveFallbackMode(&Modes{
		CurrentModeID: "bypassPermissions",
		AvailableModes: []Mode{
			{ID: "bypassPermissions", Name: "Bypass"},
			{ID: "default", Name: "Default"},
		},
	})
	if !ok || fb != "default" {
		t.Fatalf("expected fallback mode 'default', got %q ok=%v", fb, ok)
	}

	// Runtime mode_update switching to full-access under passthrough fails task immediately.
	h, _, _, credA, _ := setupEnabledAgentHost(t, 10, 30)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}
	snap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "mode-1", AgentID: "claude-code", Cwd: workDir, Prompt: "check mode",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	h.liveMu.Lock()
	h.lives[snap.ConversationID] = &live{
		state: LiveState{
			Status: "running",
			Modes:  &Modes{CurrentModeID: "full-access"},
		},
	}
	h.liveMu.Unlock()

	ts.onAgentEvent(snap.ConversationID, Event{"type": "mode_update", "currentModeId": "full-access"})
	after, _ := ts.Get(callerA, snap.TaskID)
	if after.State != taskStateFailed || !strings.Contains(after.Error, "non-interactive permission mode") {
		t.Fatalf("expected task failed on non-interactive mode_update (full-access), got %+v", after)
	}
}

func TestTaskStoreOwnerLocalCancelAndRevocationCancel(t *testing.T) {
	h, admin, _, credA, _ := setupEnabledAgentHost(t, 1, 30)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}
	api := NewAPI(h)

	snap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "cancel-1", AgentID: "claude-code", Cwd: workDir, Prompt: "long job",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// Desktop owner Cancel routes through TaskStore, marks task cancelled, and frees concurrency slot.
	if err := api.Cancel(context.Background(), snap.ConversationID); err != nil {
		t.Fatalf("API.Cancel: %v", err)
	}
	afterCancel, _ := ts.Get(callerA, snap.TaskID)
	if afterCancel.State != taskStateCancelled {
		t.Fatalf("expected task cancelled by local API.Cancel, got %+v", afterCancel)
	}

	// Concurrency slot freed -> another task can now be submitted.
	snap2, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "cancel-2", AgentID: "claude-code", Cwd: workDir, Prompt: "job 2",
	})
	if err != nil {
		t.Fatalf("Submit after cancel: %v", err)
	}

	// Revoking credential cancels its active task immediately.
	if _, err := admin.RevokeCredential(credA); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	afterRevoke, _ := ts.Get(callerA, snap2.TaskID)
	if afterRevoke.State != taskStateCancelled {
		t.Fatalf("expected task cancelled upon credential revocation, got %+v", afterRevoke)
	}
}

func TestTaskStoreContinuationWorktreeMissingAndBidirectionalOccupancy(t *testing.T) {
	h, _, _, credA, _ := setupEnabledAgentHost(t, 10, 30)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}

	// Strip <task-continuation-context> in stripDisplayContext and stripInjectedBlocks.
	wrapped := taskContinuationContextOpenTag + "\nsummary\n" + taskContinuationContextClose + "\n\nreal user prompt"
	if got := stripDisplayContext(wrapped); got != "real user prompt" {
		t.Fatalf("stripDisplayContext failed: %q", got)
	}
	stripped := stripInjectedBlocks([]Block{{"type": "text", "text": wrapped}})
	if len(stripped) != 1 || stripped[0]["text"] != "real user prompt" {
		t.Fatalf("stripInjectedBlocks failed: %+v", stripped)
	}

	// Create a finished source task with a persisted worktree path that is later deleted.
	fakeWT := filepath.Join(workDir, "ephemeral-wt")
	if err := os.MkdirAll(fakeWT, 0o755); err != nil {
		t.Fatalf("mkdir fakeWT: %v", err)
	}
	srcSnap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "src-1", AgentID: "claude-code", Cwd: fakeWT, Prompt: "initial",
	})
	if err != nil {
		t.Fatalf("Submit src: %v", err)
	}
	ts.mu.Lock()
	ts.tasks[srcSnap.TaskID].Worktree = true
	ts.tasks[srcSnap.TaskID].WorktreePath = fakeWT
	ts.tasks[srcSnap.TaskID].WorktreeRepo = workDir
	ts.tasks[srcSnap.TaskID].WorktreeBranch = "wt/test"
	ts.tasks[srcSnap.TaskID].WorktreeBase = "main"
	ts.mu.Unlock()
	ts.onTurnFinished(srcSnap.ConversationID, Event{"type": "turn_end", "stopReason": "end_turn"})

	// Remove the worktree directory -> continuation MUST fail with worktree_missing (no fallback!).
	_ = os.RemoveAll(fakeWT)
	if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "cont-missing", AgentID: "claude-code", SourceTaskID: srcSnap.TaskID, Prompt: "continue",
	}); err == nil || !strings.Contains(err.Error(), "worktree_missing") {
		t.Fatalf("expected worktree_missing error, got: %v", err)
	}

	// Bidirectional worktree occupancy check:
	// 1) Normal worktree conversation cannot Send while external task occupies that worktree.
	wtDir := filepath.Join(workDir, "shared-wt")
	_ = os.MkdirAll(wtDir, 0o755)
	activeTask, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "occ-1", AgentID: "claude-code", Cwd: wtDir, Prompt: "occupy",
	})
	if err != nil {
		t.Fatalf("Submit occupy: %v", err)
	}
	normalConv, err := h.createOpts("claude-code", wtDir, false, func(mm *Meta) {
		mm.Worktree = true
		mm.WorktreeRepo = workDir
	})
	if err != nil {
		t.Fatalf("createOpts normal: %v", err)
	}
	if err := NewAPI(h).Send(context.Background(), normalConv.ID, []Block{{"type": "text", "text": "clash"}}, ""); err == nil || !strings.Contains(err.Error(), activeTask.TaskID) {
		t.Fatalf("expected normal Send blocked while external task occupies worktree, got: %v", err)
	}

	// 2) External task cannot Submit onto a directory occupied by a running normal conversation.
	_, _ = ts.Cancel(context.Background(), callerA, activeTask.TaskID)
	h.liveMu.Lock()
	h.lives[normalConv.ID] = &live{state: LiveState{Status: "running"}}
	h.liveMu.Unlock()
	if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "occ-2", AgentID: "claude-code", Cwd: wtDir, Prompt: "clash back",
	}); err == nil || !strings.Contains(err.Error(), normalConv.ID) {
		t.Fatalf("expected external Submit blocked while normal session occupies directory, got: %v", err)
	}
}

func TestTaskStoreFinalTextTruncationAndWaitWakesOnRevision(t *testing.T) {
	h, _, _, credA, _ := setupEnabledAgentHost(t, 10, 30)
	workDir := h.AgentAccess().Policy().AllowRoots[0]
	ts := h.TaskStore()
	callerA := AgentCaller{CredentialID: credA}

	snap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
		IdempotencyKey: "wait-1", AgentID: "claude-code", Cwd: workDir, Prompt: "big output",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	bigText := strings.Repeat("A", maxTaskFinalTextBytes+1024)
	h.store.append(snap.ConversationID, Event{"type": "message_delta", "text": bigText, "t": now()})

	waitDone := make(chan TaskSnapshot, 1)
	go func() {
		raw, err := h.AgentGateway().Dispatch(context.Background(), callerA, "Wait", []json.RawMessage{
			json.RawMessage(`"` + snap.TaskID + `"`),
			json.RawMessage(`1`),
			json.RawMessage(`10`),
		})
		if err == nil {
			waitDone <- raw.(TaskSnapshot)
		}
	}()

	time.Sleep(40 * time.Millisecond)
	ts.onTurnFinished(snap.ConversationID, Event{"type": "turn_end", "stopReason": "end_turn"})

	select {
	case res := <-waitDone:
		if res.State != taskStateSucceeded || !res.FinalTextTruncated || len(res.FinalText) != maxTaskFinalTextBytes {
			t.Fatalf("unexpected Wait result: state=%s trunc=%v len=%d", res.State, res.FinalTextTruncated, len(res.FinalText))
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("Wait did not wake up when task finished")
	}
}

func TestTaskStorePR79ReviewRegressions(t *testing.T) {
	// 1) Concurrent submits cannot breach MaxConcurrentTasks = 1.
	t.Run("concurrent_submit_quota", func(t *testing.T) {
		h, _, _, credA, _ := setupEnabledAgentHost(t, 1, 30)
		workDir := h.AgentAccess().Policy().AllowRoots[0]
		ts := h.TaskStore()
		callerA := AgentCaller{CredentialID: credA}

		var wg sync.WaitGroup
		var okCount atomic.Int32
		for i := 0; i < 4; i++ {
			sub := filepath.Join(workDir, "c-"+string(rune('a'+i)))
			_ = os.MkdirAll(sub, 0o755)
			wg.Add(1)
			go func(idx int, dir string) {
				defer wg.Done()
				if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
					IdempotencyKey: "conc-" + string(rune('a'+idx)),
					AgentID:        "claude-code",
					Cwd:            dir,
					Prompt:         "work",
				}); err == nil {
					okCount.Add(1)
				}
			}(i, sub)
		}
		wg.Wait()
		if okCount.Load() != 1 {
			t.Fatalf("expected exactly 1 concurrent submit to succeed under MaxConcurrentTasks=1, got %d", okCount.Load())
		}
	})

	// 2) Revoking credential during submitNew aborts registration cleanly.
	t.Run("revoke_during_submit", func(t *testing.T) {
		h, admin, _, credA, _ := setupEnabledAgentHost(t, 5, 30)
		workDir := h.AgentAccess().Policy().AllowRoots[0]
		ts := h.TaskStore()
		callerA := AgentCaller{CredentialID: credA}
		ts.beforeFinalizeHook = func(taskID string) {
			_, _ = admin.RevokeCredential(credA)
		}
		if _, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
			IdempotencyKey: "rev-mid", AgentID: "claude-code", Cwd: workDir, Prompt: "work",
		}); err == nil {
			t.Fatalf("expected Submit aborted when credential is revoked mid-submit")
		}
		list, _ := ts.List(callerA, ListTasksRequest{})
		if len(list) != 0 {
			t.Fatalf("expected 0 registered tasks after mid-submit revocation, got %+v", list)
		}
	})

	// 3) worktree: true rejects subdirectories whose parent git repo root is outside AllowRoots.
	t.Run("worktree_parent_repo_outside_allowroots", func(t *testing.T) {
		h, admin, _, credA, _ := setupEnabledAgentHost(t, 5, 30)
		repoRoot := t.TempDir()
		subDir := filepath.Join(repoRoot, "sub")
		_ = os.MkdirAll(subDir, 0o755)
		run := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = repoRoot
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
			}
		}
		run("init")
		run("config", "user.email", "test@example.com")
		run("config", "user.name", "Test")
		_ = os.WriteFile(filepath.Join(repoRoot, "outside.txt"), []byte("secret"), 0o644)
		_ = os.WriteFile(filepath.Join(subDir, "inside.txt"), []byte("ok"), 0o644)
		run("add", ".")
		run("commit", "-m", "init")

		if _, err := admin.SavePolicy(AgentAccessPolicy{
			Enabled:             true,
			AllowRoots:          []string{subDir}, // ONLY subDir allowed, NOT repoRoot
			AllowedAgentIDs:     []string{"claude-code"},
			PermissionMode:      agentPermissionPassthrough,
			MaxConcurrentTasks:  5,
			MaxSubmitsPerMinute: 30,
		}, false); err != nil {
			t.Fatalf("SavePolicy subDir: %v", err)
		}
		if _, err := h.TaskStore().Submit(context.Background(), AgentCaller{CredentialID: credA}, SubmitTaskRequest{
			IdempotencyKey: "wt-escape", AgentID: "claude-code", Cwd: subDir, Prompt: "read outside", Worktree: true,
		}); err == nil || !strings.Contains(err.Error(), "主仓库不在白名单") {
			t.Fatalf("expected worktree: true rejected when repo root is outside AllowRoots, got: %v", err)
		}
	})

	// 4) Real *RPCError{Code: "permission_unknown"} resolves cleanly, 11th pending request
	// is retained, map-typed ev["resolved"] does not flicker waiting_permission,
	// Wait with afterRevision blocks instead of spinning, max_tokens maps to failed,
	// and FinalText keeps post-tool tail.
	t.Run("rpc_error_11th_perm_wait_max_tokens_and_final_tail", func(t *testing.T) {
		h, _, _, credA, _ := setupEnabledAgentHost(t, 5, 30)
		workDir := h.AgentAccess().Policy().AllowRoots[0]
		ts := h.TaskStore()
		callerA := AgentCaller{CredentialID: credA}

		snap, err := ts.Submit(context.Background(), callerA, SubmitTaskRequest{
			IdempotencyKey: "misc-1", AgentID: "claude-code", Cwd: workDir, Prompt: "work",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}

		// Map-typed ev["resolved"] (auto-approved by sidecar) must NOT enter waiting_permission.
		ts.onAgentEvent(snap.ConversationID, Event{
			"type":      "permission_request",
			"requestId": "auto-1",
			"resolved":  map[string]any{"optionId": "allow", "auto": true},
		})
		cur, _ := ts.Get(callerA, snap.TaskID)
		if cur.State == taskStateWaitingPermission || len(cur.PendingRequests) != 0 {
			t.Fatalf("auto-resolved map permission_request must not enter waiting_permission: %+v", cur)
		}

		// Emit 11 pending requests: snapshot exposes 10 + PendingRequestsTotal=11 + Truncated=true,
		// and the 11th is NOT dropped internally.
		for i := 1; i <= 11; i++ {
			ts.onAgentEvent(snap.ConversationID, Event{
				"type":      "permission_request",
				"requestId": "p-" + string(rune('a'+i-1)),
				"options":   []any{map[string]any{"optionId": "ok", "kind": "allow_once", "name": "ok"}},
			})
		}
		cur, _ = ts.Get(callerA, snap.TaskID)
		if len(cur.PendingRequests) != 10 || cur.PendingRequestsTotal != 11 || !cur.PendingRequestsTruncated {
			t.Fatalf("expected 10/11 truncated pending requests, got len=%d total=%d trunc=%v",
				len(cur.PendingRequests), cur.PendingRequestsTotal, cur.PendingRequestsTruncated)
		}

		// Wait with afterRevision == cur.Revision while waiting_permission must NOT spin immediately.
		waitCtx, cancelWait := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancelWait()
		startWait := time.Now()
		_, werr := ts.Wait(waitCtx, callerA, snap.TaskID, cur.Revision, 5)
		if werr != context.DeadlineExceeded || time.Since(startWait) < 80*time.Millisecond {
			t.Fatalf("expected Wait(afterRevision=cur) to block until timeout/change, err=%v elapsed=%v", werr, time.Since(startWait))
		}

		// Real *RPCError{Code:"permission_unknown"} must match and clear pending request without sticking.
		ts.permRPCHook = func(ctx context.Context, convID, requestID, optionID string) error {
			return &RPCError{Code: "permission_unknown", Message: "Unknown permission requestId: " + requestID}
		}
		resUnk, err := ts.RespondPermission(context.Background(), callerA, snap.TaskID, "p-a", "ok")
		if err != nil || resUnk.Applied {
			t.Fatalf("expected permission_unknown RPCError to return applied=false without error, got %+v err=%v", resUnk, err)
		}
		// 11th request (p-k) is still tracked and now visible in the 10-item window!
		after1, _ := ts.Get(callerA, snap.TaskID)
		if after1.PendingRequestsTotal != 10 || after1.PendingRequests[9].RequestID != "p-k" {
			t.Fatalf("expected 11th request p-k preserved, got total=%d last=%+v", after1.PendingRequestsTotal, after1.PendingRequests)
		}

		// FinalText keeps post-tool text and preserves UTF-8 tail if > 32KB; max_tokens maps to failed.
		h.store.append(snap.ConversationID,
			Event{"type": "message_delta", "text": "pre-tool chatter " + strings.Repeat("Z", 1000), "t": now()},
			Event{"type": "tool_call", "id": "tc1", "t": now()},
			Event{"type": "message_delta", "text": strings.Repeat("B", maxTaskFinalTextBytes+100) + "FINAL_CONCLUSION", "t": now()},
		)
		ts.onTurnFinished(snap.ConversationID, Event{"type": "turn_end", "stopReason": "max_tokens"})
		doneSnap, _ := ts.Get(callerA, snap.TaskID)
		if doneSnap.State != taskStateFailed || doneSnap.StopReason != "max_tokens" {
			t.Fatalf("expected max_tokens to map to failed, got %+v", doneSnap)
		}
		if !doneSnap.FinalTextTruncated || !strings.HasSuffix(doneSnap.FinalText, "FINAL_CONCLUSION") {
			t.Fatalf("expected FinalText tail to preserve FINAL_CONCLUSION, got suffix=%q", doneSnap.FinalText[max(0, len(doneSnap.FinalText)-30):])
		}
	})
}
