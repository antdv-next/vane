package host

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRefreshPicksUpExternalBotAndSpace(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir

	s := h.getSettings()
	s.Bots = append(s.Bots, Bot{ID: "bot-ext", Name: "外部 Bot", AgentID: "codex", Enabled: true})
	if err := saveSettings(dir, s); err != nil {
		t.Fatal(err)
	}
	spaceID := "sp-external"
	index := []*Space{{
		ID:           spaceID,
		Name:         "外部协作空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-ext",
		MemberBotIDs: []string{"bot-ext"},
		CreatedAt:    1,
		UpdatedAt:    2,
	}}
	raw, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "spaces_index.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var pushes []Push
	h.opts.Push = func(p Push) { pushes = append(pushes, p) }

	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	foundBot := false
	for _, b := range boot.Settings.Bots {
		if b.ID == "bot-ext" {
			foundBot = true
			break
		}
	}
	if !foundBot {
		t.Fatalf("Refresh did not load external bot: %+v", boot.Settings.Bots)
	}
	if _, ok := h.botByID("bot-ext"); !ok {
		t.Fatal("host settings still missing external bot")
	}
	var foundSpace *Space
	for i := range boot.Spaces {
		if boot.Spaces[i].ID == spaceID {
			foundSpace = &boot.Spaces[i]
			break
		}
	}
	if foundSpace == nil {
		t.Fatalf("Refresh did not load external space: %+v", boot.Spaces)
	}
	if foundSpace.Name != "外部协作空间" || len(foundSpace.Sessions) != 1 {
		t.Fatalf("unexpected refreshed space: %+v", *foundSpace)
	}
	if _, err := api.OpenSpace(spaceID, ""); err != nil {
		t.Fatalf("OpenSpace after Refresh: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "spaces", spaceID, "SOUL.md")); err != nil {
		t.Fatalf("space files were not initialized: %v", err)
	}
	sawSettings, sawSpace := false, false
	for _, p := range pushes {
		if p.Kind == "settings" {
			sawSettings = true
		}
		if p.Kind == "space_meta" && p.SpaceID == spaceID {
			sawSpace = true
		}
	}
	if !sawSettings || !sawSpace {
		t.Fatalf("expected settings and space_meta pushes, got %+v", pushes)
	}
}

func TestRefreshPicksUpExternalSpaceSession(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "协作空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.spaces.flush()
	sessionsPath := filepath.Join(h.opts.DataDir, "spaces", sp.ID, "sessions.json")
	raw, err := os.ReadFile(sessionsPath)
	if err != nil {
		t.Fatal(err)
	}
	var sessions []*SpaceSession
	if err := json.Unmarshal(raw, &sessions); err != nil {
		t.Fatal(err)
	}
	sessions = append(sessions, &SpaceSession{ID: "ss-external", Name: "外部会话", CreatedAt: 2, UpdatedAt: 3})
	raw, err = json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionsPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	found := false
	for _, got := range boot.Spaces {
		if got.ID != sp.ID {
			continue
		}
		for _, sess := range got.Sessions {
			if sess.ID == "ss-external" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("Refresh did not pick up external session: %+v", boot.Spaces)
	}
}

func TestRefreshRejectsMalformedSettings(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	settingsPath := filepath.Join(dir, "settings.json")
	if err := saveSettings(dir, h.getSettings()); err != nil {
		t.Fatal(err)
	}
	bad := []byte("{not-json")
	if err := os.WriteFile(settingsPath, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	before := h.getSettings()

	if _, err := api.Refresh(); err == nil {
		t.Fatal("Refresh accepted malformed settings.json")
	}
	after := h.getSettings()
	if len(after.Bots) != len(before.Bots) {
		t.Fatalf("in-memory settings changed: before=%+v after=%+v", before.Bots, after.Bots)
	}
	got, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(bad) {
		t.Fatalf("malformed settings.json was overwritten: %q", got)
	}
}

func TestRefreshRejectsMalformedSpacesIndexWithoutDroppingSpaces(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "保留空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.spaces.flush()
	indexPath := filepath.Join(h.opts.DataDir, "spaces_index.json")
	if err := os.WriteFile(indexPath, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := api.Refresh(); err == nil {
		t.Fatal("Refresh accepted malformed spaces_index.json")
	}
	if _, ok := h.spaces.get(sp.ID); !ok {
		t.Fatal("in-memory space was dropped after malformed refresh")
	}
}

func TestRefreshRemovesDeletedExternalSpace(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "将被删除",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.spaces.flush()
	if err := os.WriteFile(filepath.Join(h.opts.DataDir, "spaces_index.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	var removed string
	h.opts.Push = func(p Push) {
		if p.Kind == "space_removed" {
			removed = p.SpaceID
		}
	}

	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if _, ok := h.spaces.get(sp.ID); ok {
		t.Fatal("removed space still exists in memory")
	}
	if removed != sp.ID {
		t.Fatalf("space_removed = %q, want %q", removed, sp.ID)
	}
	for _, got := range boot.Spaces {
		if got.ID == sp.ID {
			t.Fatalf("removed space still in bootstrap: %+v", got)
		}
	}
	// A refresh removal must not delete the on-disk space directory.
	if _, err := os.Stat(filepath.Join(h.opts.DataDir, "spaces", sp.ID)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Fatal("refresh deleted the space directory")
		}
		t.Fatal(err)
	}
}
