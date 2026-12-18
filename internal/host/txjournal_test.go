package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTxJournalAtomicCommitAndWALCleanup(t *testing.T) {
	dir := t.TempDir()
	j, rep, err := openTxJournal(dir)
	if err != nil {
		t.Fatalf("openTxJournal: %v", err)
	}
	if rep.ReplayedTransactions != 0 || rep.RolledBackTransactions != 0 {
		t.Fatalf("unexpected initial report: %+v", rep)
	}

	p1 := filepath.Join(dir, "index.json")
	p2 := filepath.Join(dir, "conversations", "c1.json")
	if err := j.Commit([]txOp{
		{Key: "index", Path: p1, Data: []byte(`[{"id":"c1"}]`), Mode: 0o644},
		{Key: "c1", Path: p2, Data: []byte(`[{"type":"user_message"}]`), Mode: 0o644},
	}); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	got1, err := os.ReadFile(p1)
	if err != nil || string(got1) != `[{"id":"c1"}]` {
		t.Fatalf("p1 = %q, err = %v", got1, err)
	}
	got2, err := os.ReadFile(p2)
	if err != nil || string(got2) != `[{"type":"user_message"}]` {
		t.Fatalf("p2 = %q, err = %v", got2, err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "journal"))
	if err != nil {
		t.Fatalf("ReadDir journal: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected WAL cleaned up after commit, found %d files", len(entries))
	}
}

func TestTxJournalReplaysCommittedWALOnCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	j, _, err := openTxJournal(dir)
	if err != nil {
		t.Fatalf("openTxJournal: %v", err)
	}

	// Simulate a crash right after writing a committed WAL where only file A
	// was renamed and file B was not yet updated.
	pA := filepath.Join(dir, "a.json")
	pB := filepath.Join(dir, "b.json")
	if err := os.WriteFile(pA, []byte(`"newA"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pB, []byte(`"oldB"`), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := txRecord{
		ID:        "crash-tx-1",
		CreatedAt: now(),
		State:     txStateCommitted,
		Ops: []txOp{
			{Key: "a", Path: pA, Data: []byte(`"newA"`), Mode: 0o644, SHA256: sha256Hex([]byte(`"newA"`))},
			{Key: "b", Path: pB, Data: []byte(`"newB"`), Mode: 0o644, SHA256: sha256Hex([]byte(`"newB"`))},
		},
	}
	walBytes, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSpaceAtomicDurable(j.walPath(rec.ID), walBytes); err != nil {
		t.Fatal(err)
	}

	// Reopening the journal must replay the committed transaction atomically.
	_, rep, err := openTxJournal(dir)
	if err != nil {
		t.Fatalf("reopen txJournal: %v", err)
	}
	if rep.ReplayedTransactions != 1 {
		t.Fatalf("expected 1 replayed transaction, got %+v", rep)
	}
	gotB, err := os.ReadFile(pB)
	if err != nil || string(gotB) != `"newB"` {
		t.Fatalf("expected pB replayed to newB, got %q (err=%v)", gotB, err)
	}
}

func TestTxJournalRollsBackPreparedWAL(t *testing.T) {
	dir := t.TempDir()
	j, _, err := openTxJournal(dir)
	if err != nil {
		t.Fatalf("openTxJournal: %v", err)
	}

	target := filepath.Join(dir, "state.json")
	if err := os.WriteFile(target, []byte(`"original"`), 0o644); err != nil {
		t.Fatal(err)
	}
	staged := stagedTxPath(target, "uncommitted-tx")
	if err := os.WriteFile(staged, []byte(`"partial"`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := txRecord{
		ID:        "uncommitted-tx",
		CreatedAt: now(),
		State:     txStatePrepared,
		Ops: []txOp{
			{Key: "state", Path: target, Data: []byte(`"partial"`), Mode: 0o644},
		},
	}
	b, _ := json.Marshal(rec)
	if err := writeSpaceAtomicDurable(j.walPath(rec.ID), b); err != nil {
		t.Fatal(err)
	}

	_, rep, err := openTxJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rep.RolledBackTransactions != 1 {
		t.Fatalf("expected 1 rolled back tx, got %+v", rep)
	}
	got, _ := os.ReadFile(target)
	if string(got) != `"original"` {
		t.Fatalf("target should remain unchanged, got %q", got)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("staged file should be cleaned up, err=%v", err)
	}
}

func TestVerifyStorageConsistencyClampsFutureLastSeenSeq(t *testing.T) {
	dir := t.TempDir()
	j, _, err := openTxJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := openStoreWithJournal(dir, j)
	if err != nil {
		t.Fatal(err)
	}
	spSt, err := openSpaceStoreWithJournal(dir, j)
	if err != nil {
		t.Fatal(err)
	}
	sp := spSt.create(Space{ID: "sp-cons", Name: "consistency", MemberBotIDs: []string{"b1"}})
	sessions := spSt.sessionsOf(sp.ID)
	if len(sessions) == 0 {
		t.Fatal("expected default session")
	}
	sess := sessions[0]
	runKey := spaceRunKey(sp.ID, sess.ID)
	spSt.append(runKey, Event{"type": "user_message", "text": "hello"})
	latest := spSt.latestSeq(runKey)
	if latest <= 0 {
		t.Fatalf("expected positive latestSeq, got %d", latest)
	}
	// Simulate a desynced state.json whose LastSeenSeq jumped ahead of LatestSeq.
	spSt.setMemberState(sp.ID, sess.ID, "b1", func(ms *SpaceMemberState) {
		ms.LastSeenSeq = latest + 50
	})
	spSt.flush()

	rep := verifyStorageConsistency(st, spSt)
	if rep.ClampedMemberCursors != 1 {
		t.Fatalf("expected 1 clamped cursor, got %+v", rep)
	}
	if ms := spSt.memberState(sp.ID, sess.ID, "b1"); ms.LastSeenSeq != latest {
		t.Fatalf("expected LastSeenSeq clamped to %d, got %d", latest, ms.LastSeenSeq)
	}
}

func TestStoreRemoveCommitsIndexAndTranscriptAtomically(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.create(Meta{ID: "c-remove", Title: "Remove me"})
	st.append("c-remove", Event{"type": "user_message", "text": "hi"})
	st.flush()

	st.remove("c-remove")

	if _, err := os.Stat(st.path("c-remove")); !os.IsNotExist(err) {
		t.Fatalf("expected transcript removed, err=%v", err)
	}
	reopened, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.meta("c-remove"); ok {
		t.Fatal("removed conversation still present in index.json")
	}
}
