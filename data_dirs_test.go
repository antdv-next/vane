package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateLegacyDir(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "x-chat")
	current := filepath.Join(root, "Vane")

	mustWrite := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(legacy, "settings.json"), `{"theme":"light"}`)
	mustWrite(filepath.Join(legacy, "bots", "b1", "SOUL.md"), "soul")
	mustWrite(filepath.Join(legacy, "x-chat.lock"), "123")
	mustWrite(filepath.Join(current, "updater.json"), `{}`)

	migrateLegacyDir(legacy, current, "settings.json", "index.json", "conversations")

	if _, err := os.Stat(filepath.Join(current, "settings.json")); err != nil {
		t.Fatalf("settings.json not migrated: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(current, "bots", "b1", "SOUL.md")); err != nil || string(b) != "soul" {
		t.Fatalf("bot files not migrated: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(current, "updater.json")); err != nil {
		t.Fatalf("existing destination file was removed: %v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy dir should be removed, stat err=%v", err)
	}

	// A stale legacy directory must not be merged again once the new dir is in use.
	mustWrite(filepath.Join(legacy, "settings.json"), `{"theme":"dark"}`)
	mustWrite(filepath.Join(legacy, "extra.json"), `{}`)
	migrateLegacyDir(legacy, current, "settings.json", "index.json", "conversations")
	if b, err := os.ReadFile(filepath.Join(current, "settings.json")); err != nil || string(b) != `{"theme":"light"}` {
		t.Fatalf("destination settings changed: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(current, "extra.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy data merged after destination was already in use: %v", err)
	}
}
