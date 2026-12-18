package host

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initTestSpaceGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "initial")
	return repo
}

func TestSpaceWorkerWorktreeIsolationMergeAndCleanup(t *testing.T) {
	repo := initTestSpaceGitRepo(t)
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	sp := h.spaces.create(Space{
		ID:           "sp-wt",
		Name:         "Worktree Space",
		Cwd:          repo,
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-w1", "bot-w2"},
		WorktreeMode: spaceWorktreeModeIsolated,
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]

	// Leader stays on main repo; Workers get distinct isolated worktrees.
	leadDir, _, err := h.resolveSpaceMemberWorkDir(context.Background(), &sp, sess.ID, Bot{ID: "bot-lead", Name: "Lead"}, true, false)
	if err != nil {
		t.Fatalf("resolve leader dir: %v", err)
	}
	if !sameDirectory(leadDir, repo) {
		t.Fatalf("expected leader on main repo %s, got %s", repo, leadDir)
	}

	w1Dir, w1State, err := h.resolveSpaceMemberWorkDir(context.Background(), &sp, sess.ID, Bot{ID: "bot-w1", Name: "Worker1"}, false, true)
	if err != nil {
		t.Fatalf("resolve w1 dir: %v", err)
	}
	w2Dir, w2State, err := h.resolveSpaceMemberWorkDir(context.Background(), &sp, sess.ID, Bot{ID: "bot-w2", Name: "Worker2"}, false, true)
	if err != nil {
		t.Fatalf("resolve w2 dir: %v", err)
	}
	if sameDirectory(w1Dir, repo) || sameDirectory(w2Dir, repo) || sameDirectory(w1Dir, w2Dir) {
		t.Fatalf("expected isolated worktrees for w1 and w2, got repo=%s w1=%s w2=%s", repo, w1Dir, w2Dir)
	}
	if w1State.WorktreeBranch == "" || w2State.WorktreeBranch == "" || w1State.WorktreeBranch == w2State.WorktreeBranch {
		t.Fatalf("expected distinct worker branches, got w1=%q w2=%q", w1State.WorktreeBranch, w2State.WorktreeBranch)
	}

	// Each worker edits a different file in its isolated worktree without conflicting.
	if err := os.WriteFile(filepath.Join(w1Dir, "worker1.txt"), []byte("from worker 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w2Dir, "worker2.txt"), []byte("from worker 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wts, err := api.SpaceWorktrees(context.Background(), sp.ID, sess.ID)
	if err != nil {
		t.Fatalf("SpaceWorktrees: %v", err)
	}
	if len(wts) != 2 {
		t.Fatalf("expected 2 worker worktrees, got %+v", wts)
	}
	for _, wt := range wts {
		if !wt.HasChanges || !wt.Exists {
			t.Fatalf("expected existing dirty worktree for %s, got %+v", wt.BotID, wt)
		}
	}

	// Configure git user in repo so auto-commit inside worktree succeeds on clean CI envs.
	for _, d := range []string{repo, w1Dir, w2Dir} {
		_ = exec.Command("git", "-C", d, "config", "user.name", "Test").Run()
		_ = exec.Command("git", "-C", d, "config", "user.email", "test@example.com").Run()
	}

	// Merge worker 1 with squash + cleanup.
	if err := api.MergeSpaceWorktree(context.Background(), sp.ID, sess.ID, "bot-w1", "squash", "merge worker 1", true); err != nil {
		t.Fatalf("MergeSpaceWorktree w1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "worker1.txt")); err != nil {
		t.Fatalf("expected worker1.txt merged into main repo: %v", err)
	}
	if isDir(w1Dir) {
		t.Fatalf("expected w1 worktree cleaned up after merge")
	}

	// Cleanup remaining worker 2 worktree explicitly.
	if err := api.CleanupSpaceWorktrees(context.Background(), sp.ID, sess.ID, "bot-w2", true); err != nil {
		t.Fatalf("CleanupSpaceWorktrees w2: %v", err)
	}
	if isDir(w2Dir) {
		t.Fatalf("expected w2 worktree removed after cleanup")
	}
	remaining, err := api.SpaceWorktrees(context.Background(), sp.ID, sess.ID)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 remaining worktrees, got %+v (err=%v)", remaining, err)
	}
}

func TestSpaceFileAndTaskClaimsDetectConflictsAndRelease(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	api := NewAPI(h)

	sp := h.spaces.create(Space{
		ID:           "sp-claims",
		Name:         "Claims Space",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-w1", "bot-w2"},
	})
	sess := h.spaces.sessionsOf(sp.ID)[0]

	// Worker 1 claims src/api/handler.go.
	c1, err := h.acquireSpaceClaim(sp.ID, sess.ID, "bot-w1", "Worker1", "run-1", "batch-1", "file", "./src/api/handler.go", time.Minute)
	if err != nil {
		t.Fatalf("acquire file claim: %v", err)
	}
	if c1.Resource != "src/api/handler.go" {
		t.Fatalf("expected normalized path, got %q", c1.Resource)
	}

	// Worker 1 re-acquiring same path is idempotent.
	c1Renew, err := h.acquireSpaceClaim(sp.ID, sess.ID, "bot-w1", "Worker1", "run-1", "batch-1", "file", "src/api/handler.go", 2*time.Minute)
	if err != nil || c1Renew.ID != c1.ID {
		t.Fatalf("expected idempotent renewal, got %+v err=%v", c1Renew, err)
	}

	// Worker 2 attempting to claim exact file OR parent dir must fail with conflict!
	if _, err := h.acquireSpaceClaim(sp.ID, sess.ID, "bot-w2", "Worker2", "run-2", "batch-1", "file", "src/api/handler.go", time.Minute); err == nil {
		t.Fatal("expected exact file claim conflict for bot-w2")
	}
	if _, err := h.acquireSpaceClaim(sp.ID, sess.ID, "bot-w2", "Worker2", "run-2", "batch-1", "file", "src/api", time.Minute); err == nil {
		t.Fatal("expected parent directory claim conflict for bot-w2")
	}

	// Traversal path must be rejected.
	if _, err := h.acquireSpaceClaim(sp.ID, sess.ID, "bot-w2", "Worker2", "run-2", "batch-1", "file", "../escape.txt", time.Minute); err == nil {
		t.Fatal("expected path traversal rejected")
	}

	// MCP tool bridge round-trip via onSidecarCall.
	keyW2 := spaceSessionKey(sp.ID, sess.ID, "bot-w2")
	rawReq, _ := json.Marshal(spaceClaimRequest{Key: keyW2, Kind: "task", Resource: "migrate-db", TTLSeconds: 120})
	res, err := h.onSidecarCall(spaceClaimTool, rawReq)
	if err != nil {
		t.Fatalf("onSidecarCall space_claim: %v", err)
	}
	resMap := res.(map[string]any)
	if resMap["ok"] != true {
		t.Fatalf("expected ok=true from space_claim, got %+v", resMap)
	}

	// Verify API listing returns both claims.
	claims, err := api.SpaceClaims(sp.ID, sess.ID)
	if err != nil || len(claims) != 2 {
		t.Fatalf("expected 2 active claims, got %+v (err=%v)", claims, err)
	}

	// Releasing run-1 releases Worker 1's claim so Worker 2 can now acquire it.
	h.releaseSpaceRunClaims(sp.ID, sess.ID, "run-1")
	if _, err := h.acquireSpaceClaim(sp.ID, sess.ID, "bot-w2", "Worker2", "run-2", "batch-1", "file", "src/api/handler.go", time.Minute); err != nil {
		t.Fatalf("expected bot-w2 to acquire file after run-1 released it: %v", err)
	}
	if !strings.Contains(c1.ID, "clm-") {
		t.Fatalf("unexpected claim ID format: %s", c1.ID)
	}
}
