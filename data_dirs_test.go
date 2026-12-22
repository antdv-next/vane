package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
