package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockHandlesReadOnlyLockFile(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "vane.lock")
	if err := os.WriteFile(lockPath, []byte("99999\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockPath, 0o644) })

	release, ok, err := Lock(dir)
	if err != nil || !ok {
		t.Fatalf("Lock on read-only lock file: ok=%v err=%v", ok, err)
	}
	defer release()

	if pid := Holder(dir); pid != os.Getpid() {
		t.Fatalf("Holder = %d, want %d", pid, os.Getpid())
	}
	if pid := readLockHolderOffset(lockPath); pid != os.Getpid() {
		t.Fatalf("readLockHolderOffset = %d, want %d", pid, os.Getpid())
	}
}

func TestReadLockHolderOffsetFallback(t *testing.T) {
	dir := t.TempDir()

	// New format ("\n <pid>\n"): readable both from byte 0 (older/Unix readers)
	// and from byte 1 (Windows when byte 0 is exclusively locked).
	newLock := filepath.Join(dir, "new.lock")
	if err := os.WriteFile(newLock, []byte("\n 42424\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if pid := readLockHolder(newLock); pid != 42424 {
		t.Fatalf("readLockHolder(new) = %d, want 42424", pid)
	}
	if pid := readLockHolderOffset(newLock); pid != 42424 {
		t.Fatalf("readLockHolderOffset(new) = %d, want 42424", pid)
	}

	// Legacy format ("<pid>\n"): full read succeeds, while offset-1 fallback
	// must return 0 rather than a truncated PID ("2424").
	legacyLock := filepath.Join(dir, "legacy.lock")
	if err := os.WriteFile(legacyLock, []byte("42424\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if pid := readLockHolder(legacyLock); pid != 42424 {
		t.Fatalf("readLockHolder(legacy) = %d, want 42424", pid)
	}
	if pid := readLockHolderOffset(legacyLock); pid != 0 {
		t.Fatalf("readLockHolderOffset(legacy) = %d, want 0", pid)
	}
}
