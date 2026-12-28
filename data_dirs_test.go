package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antdv-next/x-chat/internal/host"
)

func mustWriteFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateLegacyPairMovesDataAndCache(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")

	mustWriteFile(t, filepath.Join(legacyData, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacyData, "bots", "b1", "SOUL.md"), "soul")
	mustWriteFile(t, filepath.Join(legacyData, "x-chat.lock"), "123")
	mustWriteFile(t, filepath.Join(legacyCache, "sidecar", "main.js"), "script")
	// An existing destination file must survive the merge.
	mustWriteFile(t, filepath.Join(data, "updater.json"), `{}`)

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("migrateLegacyPair: %v", err)
	}

	if b, err := os.ReadFile(filepath.Join(data, "settings.json")); err != nil || string(b) != `{"theme":"light"}` {
		t.Fatalf("settings.json not migrated: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(data, "bots", "b1", "SOUL.md")); err != nil || string(b) != "soul" {
		t.Fatalf("bot files not migrated: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(data, "updater.json")); err != nil {
		t.Fatalf("existing destination file was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "sidecar", "main.js")); err != nil {
		t.Fatalf("cache files not migrated: %v", err)
	}
	if !markerExists(data, migrationDoneMarker) || !markerExists(cache, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
	if _, err := os.Stat(filepath.Join(data, "x-chat.lock")); !os.IsNotExist(err) {
		t.Fatalf("legacy lock should be removed, err=%v", err)
	}
	if _, err := os.Stat(legacyData); !os.IsNotExist(err) {
		t.Fatalf("legacy data dir should be removed, err=%v", err)
	}
	if _, err := os.Stat(legacyCache); !os.IsNotExist(err) {
		t.Fatalf("legacy cache dir should be removed, err=%v", err)
	}
}

func TestMigrateLegacyDirResumesAfterPartialFailure(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")
	mustWriteFile(t, filepath.Join(legacy, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacy, "x.json"), `{}`)
	mustWriteFile(t, filepath.Join(current, "updater.json"), `{}`)

	oldRename := renamePath
	t.Cleanup(func() { renamePath = oldRename })
	renamePath = func(oldpath, newpath string) error {
		if filepath.Base(oldpath) == "x.json" {
			return errors.New("injected rename failure")
		}
		return os.Rename(oldpath, newpath)
	}

	if err := migrateLegacyDir(legacy, current, dataMarkers); err == nil {
		t.Fatal("expected migration to fail")
	}
	// The first entry moved, so the destination now looks like existing data.
	// The in-progress marker must make the next start resume instead of
	// treating the destination as already migrated.
	if !markerExists(current, "settings.json") {
		t.Fatal("expected first entry to be moved before the failure")
	}
	if markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker must not be written on partial failure")
	}
	if !markerExists(current, migrationInProgressMarker) {
		t.Fatal("in-progress marker missing after failure")
	}

	renamePath = oldRename
	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("retry migration: %v", err)
	}
	if _, err := os.Stat(filepath.Join(current, "x.json")); err != nil {
		t.Fatalf("remaining entry not migrated on retry: %v", err)
	}
	if !markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker missing after retry")
	}
	if markerExists(current, migrationInProgressMarker) {
		t.Fatal("in-progress marker should be cleared after completion")
	}
}

func TestMigrateLegacyDirSkipsStaleLegacyWhenDestinationInUse(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")
	mustWriteFile(t, filepath.Join(legacy, "settings.json"), `{"theme":"dark"}`)
	mustWriteFile(t, filepath.Join(legacy, "extra.json"), `{}`)
	mustWriteFile(t, filepath.Join(current, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(current, "conversations", "c1.json"), `{}`)

	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "settings.json")); err != nil || string(b) != `{"theme":"light"}` {
		t.Fatalf("destination settings changed: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(current, "extra.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy data merged after destination was already in use: %v", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "settings.json")); err != nil {
		t.Fatalf("stale legacy data should be left untouched: %v", err)
	}
	if !markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
}

func TestMigrateLegacyDataRefusesWhileOldVersionRunning(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")
	mustWriteFile(t, filepath.Join(legacyData, "settings.json"), `{"theme":"light"}`)

	releaseLegacy, ok, err := host.LockLegacy(legacyData)
	if err != nil || !ok {
		t.Fatalf("LockLegacy: ok=%v err=%v", ok, err)
	}
	oldTimeout, oldPoll := legacyLockWaitTimeout, legacyLockPollInterval
	legacyLockWaitTimeout = 40 * time.Millisecond
	legacyLockPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		legacyLockWaitTimeout = oldTimeout
		legacyLockPollInterval = oldPoll
	})
	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err == nil ||
		!strings.Contains(err.Error(), "旧版本 x-chat 仍在运行") {
		t.Fatalf("expected old-version error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("data moved while old version held the lock: %v", err)
	}
	releaseLegacy()

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("migration after old version exited: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "settings.json")); err != nil {
		t.Fatalf("settings not migrated after lock was released: %v", err)
	}
}

func TestMigrateLegacyDirLeavesGitWorktreesInPlace(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")

	repoDir := filepath.Join(root, "repo")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	run(repoDir, "init", "-b", "main")
	run(repoDir, "config", "user.name", "Test")
	run(repoDir, "config", "user.email", "test@example.com")
	mustWriteFile(t, filepath.Join(repoDir, "README.md"), "# demo\n")
	run(repoDir, "add", "README.md")
	run(repoDir, "commit", "-m", "init")

	wtPath := filepath.Join(legacy, "worktrees", "repo", "wt1")
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		t.Fatal(err)
	}
	run(repoDir, "worktree", "add", "-b", "wt/test", wtPath, "main")

	mustWriteFile(t, filepath.Join(legacy, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacy, "conversations", "c1.json"), `{}`)

	if err := migrateLegacyDir(legacy, current, dataMarkers, "worktrees"); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(current, "settings.json")); err != nil {
		t.Fatalf("settings.json not migrated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(current, "worktrees")); !os.IsNotExist(err) {
		t.Fatalf("worktrees must not be moved into the new data dir: %v", err)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree moved away: %v", err)
	}
	if inside := run(wtPath, "rev-parse", "--is-inside-work-tree"); inside != "true" {
		t.Fatalf("worktree is broken after migration: %q", inside)
	}
	resolvedWt, err := filepath.EvalSymlinks(wtPath)
	if err != nil {
		t.Fatal(err)
	}
	list := run(repoDir, "worktree", "list", "--porcelain")
	if !strings.Contains(list, "worktree "+filepath.ToSlash(resolvedWt)) {
		t.Fatalf("worktree missing from git metadata:\n%s", list)
	}
	if strings.Contains(list, "prunable") {
		t.Fatalf("worktree became prunable after migration:\n%s", list)
	}
}

func TestMigrateLegacyPairIgnoresCacheFailure(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")

	mustWriteFile(t, filepath.Join(legacyData, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacyCache, "acp-bridges", "b.js"), "bridge")
	// Force per-entry cache move so we can inject a failure on acp-bridges.
	mustWriteFile(t, filepath.Join(cache, "existing.txt"), "keep")

	oldRename := renamePath
	t.Cleanup(func() { renamePath = oldRename })
	renamePath = func(oldpath, newpath string) error {
		if filepath.Base(oldpath) == "acp-bridges" {
			return errors.New("injected cache rename failure")
		}
		return os.Rename(oldpath, newpath)
	}

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("cache failure should not abort startup, got: %v", err)
	}
	if !markerExists(data, migrationDoneMarker) {
		t.Fatal("data migration should have completed")
	}
	if markerExists(cache, migrationDoneMarker) {
		t.Fatal("cache completion marker must not be written after failure")
	}

	renamePath = oldRename
	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("retry migration: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "acp-bridges", "b.js")); err != nil {
		t.Fatalf("cache entry not migrated on retry: %v", err)
	}
	if !markerExists(cache, migrationDoneMarker) {
		t.Fatal("cache completion marker missing after retry")
	}
}

func TestMigrateLegacyDirReplacesHostSkeleton(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")
	mustWriteFile(t, filepath.Join(legacy, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacy, "index.json"), `{"conversations":[]}`)
	mustWriteFile(t, filepath.Join(legacy, "conversations", "c1.json"), `{}`)

	// Fresh host startup (for example during `mygo generate`) creates this skeleton.
	mustWriteFile(t, filepath.Join(current, "settings.json"), `{"theme":"system"}`)
	mustWriteFile(t, filepath.Join(current, "remote.json"), `{"fresh":true}`)
	for _, dir := range []string{"conversations", "journal", "schedule_runs", "spaces"} {
		if err := os.MkdirAll(filepath.Join(current, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "settings.json")); err != nil || string(b) != `{"theme":"light"}` {
		t.Fatalf("legacy settings not migrated over skeleton: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "remote.json")); err != nil || string(b) != `{"fresh":true}` {
		t.Fatalf("legacy remote.json not migrated over skeleton: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(current, "conversations", "c1.json")); err != nil {
		t.Fatalf("legacy conversations not migrated: %v", err)
	}
	if !markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
}

func TestMigrateLegacyPairRecoversAfterSkeletonMarker(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")
	mustWriteFile(t, filepath.Join(legacyData, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacyData, "conversations", "c1.json"), `{}`)
	mustWriteFile(t, filepath.Join(legacyData, "index.json"), `{"conversations":[]}`)

	mustWriteFile(t, filepath.Join(data, "settings.json"), `{"theme":"system"}`)
	if err := os.MkdirAll(filepath.Join(data, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(data, migrationDoneMarker), "1\n")

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("migrateLegacyPair: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(data, "settings.json")); err != nil || string(b) != `{"theme":"light"}` {
		t.Fatalf("legacy settings not recovered: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(data, "conversations", "c1.json")); err != nil {
		t.Fatalf("legacy conversations not recovered: %v", err)
	}
	if !markerExists(data, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
}

func TestDesktopDataDirsIsolatesGenerate(t *testing.T) {
	t.Setenv("MYGO_GENERATE", "1")
	data, cache, cleanup := desktopDataDirs()
	realData, realCache := dataDirs()
	if data == realData || cache == realCache {
		t.Fatalf("generate must use isolated dirs, got %q %q", data, cache)
	}
	mustWriteFile(t, filepath.Join(data, "settings.json"), `{}`)
	cleanup()
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("temp data dir not cleaned up: %v", err)
	}
}

func TestDesktopDataDirsIsolatesDevFromProd(t *testing.T) {
	t.Setenv("MYGO_GENERATE", "")
	t.Setenv("X_CHAT_DATA", "")
	t.Setenv("MYGO_ENV", "")

	prodData, prodCache := dataDirs()
	devData, devCache, cleanup := desktopDataDirs()
	defer cleanup()
	if !isDevDesktop() {
		t.Fatal("expected isDevDesktop() to be true in dev test environment")
	}
	if devData == prodData || devCache == prodCache {
		t.Fatalf("dev desktop dirs must be isolated from prod: dev=(%q, %q) prod=(%q, %q)", devData, devCache, prodData, prodCache)
	}
	if filepath.Base(devData) != "Vane-dev" || filepath.Base(devCache) != "Vane-dev" {
		t.Fatalf("expected Vane-dev dirs, got (%q, %q)", devData, devCache)
	}

	// MYGO_ENV=production falls back to production dirs.
	t.Setenv("MYGO_ENV", "production")
	if isDevDesktop() {
		t.Fatal("expected isDevDesktop() to be false when MYGO_ENV=production")
	}
	gotProdData, gotProdCache, cleanupProd := desktopDataDirs()
	defer cleanupProd()
	if gotProdData != prodData || gotProdCache != prodCache {
		t.Fatalf("production desktop dirs = (%q, %q), want (%q, %q)", gotProdData, gotProdCache, prodData, prodCache)
	}

	// Explicit X_CHAT_DATA always overrides dev isolation.
	custom := t.TempDir()
	t.Setenv("MYGO_ENV", "")
	t.Setenv("X_CHAT_DATA", custom)
	if isDevDesktop() {
		t.Fatal("expected isDevDesktop() to be false when X_CHAT_DATA is set")
	}
	gotCustomData, gotCustomCache, cleanupCustom := desktopDataDirs()
	defer cleanupCustom()
	if gotCustomData != custom || gotCustomCache != filepath.Join(custom, "cache") {
		t.Fatalf("custom desktop dirs = (%q, %q), want (%q, %q)", gotCustomData, gotCustomCache, custom, filepath.Join(custom, "cache"))
	}
}

func TestMigrateLegacyDirFallsBackToCopyOnPermissionDenied(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")

	mustWriteFile(t, filepath.Join(legacy, "bots", "b1", "SOUL.md"), "soul-v1")
	mustWriteFile(t, filepath.Join(legacy, "bots", "b1", "MEMORY.md"), "mem-v1")
	mustWriteFile(t, filepath.Join(legacy, "settings.json"), `{"theme":"dark"}`)
	// Mark a legacy file read-only to ensure fallback copy + cleanup handles it.
	roFile := filepath.Join(legacy, "bots", "b1", "readonly.txt")
	mustWriteFile(t, roFile, "ro-data")
	if err := os.Chmod(roFile, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roFile, 0o600) })

	// Force per-entry path (like Windows where x-chat.lock prevents dir rename).
	mustWriteFile(t, filepath.Join(current, "updater.json"), `{}`)

	oldRename, oldDelays := renamePath, migrateRetryDelays
	t.Cleanup(func() {
		renamePath = oldRename
		migrateRetryDelays = oldDelays
	})
	migrateRetryDelays = []time.Duration{0}
	renamePath = func(oldpath, newpath string) error {
		if filepath.Base(oldpath) == "bots" {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: os.ErrPermission}
		}
		return os.Rename(oldpath, newpath)
	}

	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "bots", "b1", "SOUL.md")); err != nil || string(b) != "soul-v1" {
		t.Fatalf("SOUL.md not copied: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "bots", "b1", "MEMORY.md")); err != nil || string(b) != "mem-v1" {
		t.Fatalf("MEMORY.md not copied: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "bots", "b1", "readonly.txt")); err != nil || string(b) != "ro-data" {
		t.Fatalf("readonly.txt not copied: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "bots")); !os.IsNotExist(err) {
		t.Fatalf("legacy bots should be removed after fallback copy, err=%v", err)
	}
	if !markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
}

func TestMigrateLegacyPairSucceedsWhenLockedLegacySourceCannotBeRemoved(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")

	mustWriteFile(t, filepath.Join(legacyData, "bots", "b1", "SOUL.md"), "soul-locked")
	mustWriteFile(t, filepath.Join(legacyData, "settings.json"), `{"theme":"light"}`)
	// Simulate an interrupted earlier migration that already wrote in-progress.
	mustWriteFile(t, filepath.Join(data, migrationInProgressMarker), "1\n")

	oldRename, oldRemove, oldDelays := renamePath, removeAllPath, migrateRetryDelays
	t.Cleanup(func() {
		renamePath = oldRename
		removeAllPath = oldRemove
		migrateRetryDelays = oldDelays
	})
	migrateRetryDelays = []time.Duration{0}
	renamePath = func(oldpath, newpath string) error {
		if filepath.Base(oldpath) == "bots" {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: os.ErrPermission}
		}
		return os.Rename(oldpath, newpath)
	}
	removeAllPath = func(path string) error {
		if path == filepath.Join(legacyData, "bots") {
			return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
		}
		return os.RemoveAll(path)
	}

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("migrateLegacyPair: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(data, "bots", "b1", "SOUL.md")); err != nil || string(b) != "soul-locked" {
		t.Fatalf("bots not copied into Vane: %q %v", b, err)
	}
	if !markerExists(data, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
	if markerExists(data, migrationInProgressMarker) {
		t.Fatal("in-progress marker should be removed")
	}

	// Subsequent launch must treat migration as done and leave new Vane edits intact.
	mustWriteFile(t, filepath.Join(data, "bots", "b1", "SOUL.md"), "updated-in-vane")
	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("second migrateLegacyPair: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(data, "bots", "b1", "SOUL.md")); err != nil || string(b) != "updated-in-vane" {
		t.Fatalf("second launch overwrote Vane data: %q %v", b, err)
	}
}

func TestMigrateLegacyDirMergesWhenLockedDestinationCannotBeRemoved(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")

	mustWriteFile(t, filepath.Join(legacy, "bots", "b1", "SOUL.md"), "legacy-soul")
	// Empty destination skeleton dir that Windows refuses to delete due to an open handle.
	if err := os.MkdirAll(filepath.Join(current, "bots"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldRemove, oldDelays := removeAllPath, migrateRetryDelays
	t.Cleanup(func() {
		removeAllPath = oldRemove
		migrateRetryDelays = oldDelays
	})
	migrateRetryDelays = []time.Duration{0}
	removeAllPath = func(path string) error {
		if path == filepath.Join(current, "bots") {
			return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
		}
		return os.RemoveAll(path)
	}

	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "bots", "b1", "SOUL.md")); err != nil || string(b) != "legacy-soul" {
		t.Fatalf("bots not merged into locked destination: %q %v", b, err)
	}
	if !markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker missing")
	}
}

func TestMigrateLegacyDirRetriesTransientRenameLock(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")

	mustWriteFile(t, filepath.Join(legacy, "bots", "b1", "SOUL.md"), "transient-ok")
	mustWriteFile(t, filepath.Join(current, "updater.json"), `{}`)

	oldRename, oldDelays := renamePath, migrateRetryDelays
	t.Cleanup(func() {
		renamePath = oldRename
		migrateRetryDelays = oldDelays
	})
	migrateRetryDelays = []time.Duration{0, 0, 0}
	attempts := 0
	renamePath = func(oldpath, newpath string) error {
		if filepath.Base(oldpath) == "bots" {
			attempts++
			if attempts < 3 {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: os.ErrPermission}
			}
		}
		return os.Rename(oldpath, newpath)
	}

	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 rename attempts, got %d", attempts)
	}
	if b, err := os.ReadFile(filepath.Join(current, "bots", "b1", "SOUL.md")); err != nil || string(b) != "transient-ok" {
		t.Fatalf("bots not migrated after transient retry: %q %v", b, err)
	}
}

func TestMigrateLegacyDirRemovesReadOnlySkeleton(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")

	mustWriteFile(t, filepath.Join(legacy, "bots", "b1", "SOUL.md"), "fresh-soul")
	mustWriteFile(t, filepath.Join(legacy, "settings.json"), `{"theme":"dark"}`)

	// Create a read-only skeleton file in destination (not a dataMarker).
	skeletonSettings := filepath.Join(current, "settings.json")
	mustWriteFile(t, skeletonSettings, `{"theme":"system"}`)
	if err := os.Chmod(skeletonSettings, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(skeletonSettings, 0o600) })

	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("migrateLegacyDir: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "settings.json")); err != nil || string(b) != `{"theme":"dark"}` {
		t.Fatalf("settings.json not replaced over read-only skeleton: %q %v", b, err)
	}
}

func TestMigrateLegacyPairWaitsForExitingLegacyLock(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")
	mustWriteFile(t, filepath.Join(legacyData, "settings.json"), `{"theme":"light"}`)
	mustWriteFile(t, filepath.Join(legacyData, "bots", "b1", "SOUL.md"), "relaunch-soul")

	releaseLegacy, ok, err := host.LockLegacy(legacyData)
	if err != nil || !ok {
		t.Fatalf("LockLegacy: ok=%v err=%v", ok, err)
	}

	oldTimeout, oldPoll := legacyLockWaitTimeout, legacyLockPollInterval
	legacyLockWaitTimeout = 500 * time.Millisecond
	legacyLockPollInterval = 15 * time.Millisecond
	t.Cleanup(func() {
		legacyLockWaitTimeout = oldTimeout
		legacyLockPollInterval = oldPoll
	})

	go func() {
		time.Sleep(60 * time.Millisecond)
		releaseLegacy()
	}()

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("migrateLegacyPair should wait for exiting lock: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(data, "bots", "b1", "SOUL.md")); err != nil || string(b) != "relaunch-soul" {
		t.Fatalf("bots not migrated after waiting for lock: %q %v", b, err)
	}
}

func TestMigrateLegacyPairSkipsLegacyLockWhenOnlyCachePending(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")

	// Data is already migrated (real data + done marker), while legacyData still
	// exists (e.g. worktrees stayed behind) and x-chat.lock is held.
	mustWriteFile(t, filepath.Join(legacyData, "worktrees", "wt1", "README.md"), "wt")
	mustWriteFile(t, filepath.Join(data, "bots", "b1", "SOUL.md"), "migrated")
	mustWriteFile(t, filepath.Join(data, migrationDoneMarker), "1\n")
	mustWriteFile(t, filepath.Join(legacyCache, "acp-bridges", "b.js"), "bridge")

	releaseLegacy, ok, err := host.LockLegacy(legacyData)
	if err != nil || !ok {
		t.Fatalf("LockLegacy: ok=%v err=%v", ok, err)
	}
	defer releaseLegacy()

	oldTimeout, oldPoll := legacyLockWaitTimeout, legacyLockPollInterval
	legacyLockWaitTimeout = 40 * time.Millisecond
	legacyLockPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		legacyLockWaitTimeout = oldTimeout
		legacyLockPollInterval = oldPoll
	})

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("cache-only migration should not be blocked by legacy data lock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "acp-bridges", "b.js")); err != nil {
		t.Fatalf("cache entry not migrated: %v", err)
	}
}

func TestMigrateLegacyPairStopsWaitingWhenAnotherInstanceFinishes(t *testing.T) {
	root := t.TempDir()
	legacyData := filepath.Join(root, "x-chat")
	data := filepath.Join(root, "Vane")
	legacyCache := filepath.Join(root, "cache", "x-chat")
	cache := filepath.Join(root, "cache", "Vane")
	mustWriteFile(t, filepath.Join(legacyData, "bots", "b1", "SOUL.md"), "soul")

	releaseLegacy, ok, err := host.LockLegacy(legacyData)
	if err != nil || !ok {
		t.Fatalf("LockLegacy: ok=%v err=%v", ok, err)
	}
	defer releaseLegacy()

	oldTimeout, oldPoll := legacyLockWaitTimeout, legacyLockPollInterval
	legacyLockWaitTimeout = 500 * time.Millisecond
	legacyLockPollInterval = 15 * time.Millisecond
	t.Cleanup(func() {
		legacyLockWaitTimeout = oldTimeout
		legacyLockPollInterval = oldPoll
	})

	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.MkdirAll(filepath.Join(data, "bots", "b1"), 0o755)
		_ = os.WriteFile(filepath.Join(data, "bots", "b1", "SOUL.md"), []byte("soul"), 0o600)
		_ = writeMigrationMarker(data, migrationDoneMarker)
	}()

	if err := migrateLegacyPair(legacyData, data, legacyCache, cache); err != nil {
		t.Fatalf("should recognize concurrent migration completion: %v", err)
	}
}

// A copied entry must keep its legacy source until the whole migration is
// done: the next start replaces the destination with whatever legacy still has.
func TestMigrateLegacyDirKeepsCopiedSourceUntilCompletion(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")
	soul := filepath.Join("bots", "b1", "SOUL.md")
	mustWriteFile(t, filepath.Join(legacy, soul), "soul")
	mustWriteFile(t, filepath.Join(legacy, "x.json"), `{}`)
	mustWriteFile(t, filepath.Join(current, "updater.json"), `{}`)

	oldRename, oldRemove, oldDelays := renamePath, removeAllPath, migrateRetryDelays
	t.Cleanup(func() {
		renamePath = oldRename
		removeAllPath = oldRemove
		migrateRetryDelays = oldDelays
	})
	migrateRetryDelays = []time.Duration{0}
	failLast := true
	renamePath = func(oldpath, newpath string) error {
		switch filepath.Base(oldpath) {
		case "bots":
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: os.ErrPermission}
		case "x.json":
			if failLast {
				return errors.New("injected rename failure")
			}
		}
		return os.Rename(oldpath, newpath)
	}
	// Like Windows when a process has <legacy>/bots/b1 as its working
	// directory: the files go away, the directory itself does not.
	removeAllPath = func(path string) error {
		if path == filepath.Join(legacy, "bots") {
			_ = os.Remove(filepath.Join(legacy, soul))
			return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
		}
		return os.RemoveAll(path)
	}

	if err := migrateLegacyDir(legacy, current, dataMarkers); err == nil {
		t.Fatal("expected migration to fail")
	}
	failLast = false
	if err := migrateLegacyDir(legacy, current, dataMarkers); err != nil {
		t.Fatalf("retry migration: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, soul)); err != nil || string(b) != "soul" {
		t.Fatalf("copied entry lost on retry: %q %v", b, err)
	}
	if !markerExists(current, migrationDoneMarker) {
		t.Fatal("completion marker missing after retry")
	}
	if markerExists(legacy, soul) {
		t.Fatal("legacy source should be cleaned up once the migration is done")
	}
}
