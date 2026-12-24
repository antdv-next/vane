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
}
