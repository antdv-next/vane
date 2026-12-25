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

func TestRefreshClearsAllSessionsFromEmptySessionsFile(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "空会话空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.spaces.flush()
	sessionsPath := filepath.Join(h.opts.DataDir, "spaces", sp.ID, "sessions.json")
	if err := os.WriteFile(sessionsPath, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}

	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	var got *Space
	for i := range boot.Spaces {
		if boot.Spaces[i].ID == sp.ID {
			got = &boot.Spaces[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("space missing after refresh: %+v", boot.Spaces)
	}
	if len(got.Sessions) != 0 || got.ActiveSessionID != "" {
		t.Fatalf("empty sessions.json was not applied: %+v", *got)
	}
	if sessions := h.spaces.sessionsOf(sp.ID); len(sessions) != 0 {
		t.Fatalf("in-memory sessions = %+v, want none", sessions)
	}

	h.spaces.flush()
	raw, err := os.ReadFile(sessionsPath)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk []*SpaceSession
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	if len(onDisk) != 0 {
		t.Fatalf("stale sessions flushed back to disk: %+v", onDisk)
	}
}

func TestRefreshDropsRemovedSessionRuntimeState(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "清理会话空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := h.spaces.sessionsOf(sp.ID)
	if len(initial) != 1 {
		t.Fatalf("initial sessions = %+v, want one", initial)
	}
	second, err := h.spaces.createSession(sp.ID, "将被外部删除")
	if err != nil {
		t.Fatal(err)
	}
	h.spaces.flush()

	runKey := spaceRunKey(sp.ID, second.ID)
	h.spaces.mu.Lock()
	h.spaces.events[runKey] = []Event{{"type": "user_message"}}
	h.spaces.seqs[runKey] = 1
	h.spaces.states[runKey] = map[string]SpaceMemberState{}
	h.spaces.mu.Unlock()
	h.spaceMu.Lock()
	h.spaceRuntimeLocked(runKey)
	h.spaceMu.Unlock()

	sessionsPath := filepath.Join(h.opts.DataDir, "spaces", sp.ID, "sessions.json")
	raw, err := os.ReadFile(sessionsPath)
	if err != nil {
		t.Fatal(err)
	}
	var sessions []*SpaceSession
	if err := json.Unmarshal(raw, &sessions); err != nil {
		t.Fatal(err)
	}
	kept := sessions[:0]
	for _, sess := range sessions {
		if sess.ID != second.ID {
			kept = append(kept, sess)
		}
	}
	raw, err = json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionsPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var sawMeta, sawRemoved bool
	h.opts.Push = func(p Push) {
		if p.SpaceID != sp.ID {
			return
		}
		if p.Kind == "space_meta" {
			sawMeta = true
		}
		if p.Kind == "space_session_removed" && p.SessionID == second.ID {
			sawRemoved = true
		}
	}
	if _, err := api.Refresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	remaining := h.spaces.sessionsOf(sp.ID)
	if len(remaining) != 1 || remaining[0].ID != initial[0].ID {
		t.Fatalf("sessions after refresh = %+v, want only %s", remaining, initial[0].ID)
	}
	updated, ok := h.spaces.get(sp.ID)
	if !ok || updated.ActiveSessionID != initial[0].ID {
		t.Fatalf("active session = %q, want %s", updated.ActiveSessionID, initial[0].ID)
	}
	h.spaces.mu.Lock()
	_, hasEvents := h.spaces.events[runKey]
	_, hasSeq := h.spaces.seqs[runKey]
	_, hasState := h.spaces.states[runKey]
	h.spaces.mu.Unlock()
	if hasEvents || hasSeq || hasState {
		t.Fatalf("removed session state lingered: events=%v seq=%v state=%v", hasEvents, hasSeq, hasState)
	}
	h.spaceMu.Lock()
	_, hasRuntime := h.spaceRuntimes[runKey]
	h.spaceMu.Unlock()
	if hasRuntime {
		t.Fatal("removed session runtime was not closed")
	}
	if !sawMeta || !sawRemoved {
		t.Fatalf("pushes = meta:%v removed:%v, want both", sawMeta, sawRemoved)
	}

	h.spaces.flush()
	raw, err = os.ReadFile(sessionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &sessions); err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ID != initial[0].ID {
		t.Fatalf("sessions on disk = %+v, want only %s", sessions, initial[0].ID)
	}
}

func writeConversationIndex(t *testing.T, dir string, metas []*Meta) {
	t.Helper()
	raw, err := json.Marshal(metas)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readConversationIndex(t *testing.T, dir string) []*Meta {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var metas []*Meta
	if err := json.Unmarshal(raw, &metas); err != nil {
		t.Fatal(err)
	}
	return metas
}

func TestRefreshPicksUpExternalConversations(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir

	writeConversationIndex(t, dir, []*Meta{
		{ID: "c-ext", Title: "外部对话", AgentID: "claude-code", AgentName: "Claude Code", Cwd: "/tmp/chat", CreatedAt: 1, UpdatedAt: 2},
		{ID: "bot-ext-conv", Title: "外部 Bot 会话", AgentID: "codex", AgentName: "Codex", Cwd: "/tmp/bot", BotID: "bot-lead", BotName: "架构师", CreatedAt: 2, UpdatedAt: 3},
	})
	transcript := []Event{{"type": "user_message", "blocks": []any{map[string]any{"type": "text", "text": "你好"}}}}
	raw, err := json.Marshal(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conversations", "c-ext.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var pushes []Push
	h.opts.Push = func(p Push) { pushes = append(pushes, p) }

	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	got := map[string]Meta{}
	for _, m := range boot.Conversations {
		got[m.ID] = m
	}
	if got["c-ext"].Title != "外部对话" || got["bot-ext-conv"].BotID != "bot-lead" {
		t.Fatalf("Refresh did not load external conversations: %+v", boot.Conversations)
	}
	conv, err := api.Open("c-ext")
	if err != nil {
		t.Fatalf("Open external conversation: %v", err)
	}
	if len(conv.Events) != 1 || conv.Events[0]["type"] != "user_message" {
		t.Fatalf("external transcript not loaded: %+v", conv.Events)
	}
	pushed := map[string]bool{}
	for _, p := range pushes {
		if p.Kind == "meta" {
			pushed[p.ConversationID] = true
		}
	}
	if !pushed["c-ext"] || !pushed["bot-ext-conv"] {
		t.Fatalf("expected meta pushes for external conversations, got %+v", pushes)
	}
}

func TestRefreshUpdatesExternalConversation(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	h.store.create(Meta{ID: "c1", Title: "旧标题", AgentID: "claude-code", AgentName: "Claude Code", Cwd: "/old", CreatedAt: 1, UpdatedAt: 2})
	h.store.flush()

	metas := readConversationIndex(t, dir)
	if len(metas) != 1 {
		t.Fatalf("index = %+v", metas)
	}
	metas[0].Title = "新标题"
	metas[0].Cwd = "/new"
	metas[0].Pinned = true
	metas[0].UpdatedAt = 99
	writeConversationIndex(t, dir, metas)

	var sawMeta bool
	h.opts.Push = func(p Push) {
		if p.Kind == "meta" && p.ConversationID == "c1" && p.Meta != nil && p.Meta.Title == "新标题" {
			sawMeta = true
		}
	}
	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	m, ok := h.store.meta("c1")
	if !ok || m.Title != "新标题" || m.Cwd != "/new" || !m.Pinned || m.UpdatedAt != 99 {
		t.Fatalf("external conversation update not applied: %+v ok=%v", m, ok)
	}
	if len(boot.Conversations) != 1 || boot.Conversations[0].Title != "新标题" {
		t.Fatalf("bootstrap did not include updated conversation: %+v", boot.Conversations)
	}
	if !sawMeta {
		t.Fatal("expected meta push for updated conversation")
	}
}

func TestRefreshRemovesDeletedConversation(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	h.store.create(Meta{ID: "keep", Title: "保留", AgentID: "claude-code", CreatedAt: 1, UpdatedAt: 2})
	h.store.create(Meta{ID: "gone", Title: "删除", AgentID: "claude-code", CreatedAt: 1, UpdatedAt: 3})
	h.store.append("gone", Event{"type": "user_message"}, Event{"type": "turn_end"})
	h.store.flush()
	if _, err := api.Open("gone"); err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(dir, "conversations", "gone.json")
	if _, err := os.Stat(transcriptPath); err != nil {
		t.Fatal(err)
	}

	metas := readConversationIndex(t, dir)
	kept := metas[:0]
	for _, m := range metas {
		if m.ID != "gone" {
			kept = append(kept, m)
		}
	}
	writeConversationIndex(t, dir, kept)

	var removed string
	h.opts.Push = func(p Push) {
		if p.Kind == "removed" {
			removed = p.ConversationID
		}
	}
	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if _, ok := h.store.meta("gone"); ok {
		t.Fatal("removed conversation still exists in memory")
	}
	if removed != "gone" {
		t.Fatalf("removed push = %q, want gone", removed)
	}
	for _, m := range boot.Conversations {
		if m.ID == "gone" {
			t.Fatalf("removed conversation still in bootstrap: %+v", boot.Conversations)
		}
	}
	if _, err := os.Stat(transcriptPath); err != nil {
		t.Fatalf("refresh deleted the conversation transcript: %v", err)
	}
}

func TestRefreshRejectsMalformedConversationIndex(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	h.store.create(Meta{ID: "keep", Title: "保留", AgentID: "claude-code", CreatedAt: 1, UpdatedAt: 2})
	h.store.flush()
	indexPath := filepath.Join(dir, "index.json")
	bad := []byte("{not-json")
	if err := os.WriteFile(indexPath, bad, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := api.Refresh(); err == nil {
		t.Fatal("Refresh accepted malformed index.json")
	}
	if _, ok := h.store.meta("keep"); !ok {
		t.Fatal("in-memory conversation was dropped after malformed refresh")
	}
	got, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(bad) {
		t.Fatalf("malformed index.json was overwritten: %q", got)
	}
}

func TestRefreshReloadsCachedConversationTranscript(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	h.store.create(Meta{ID: "c1", Title: "会话", AgentID: "claude-code", CreatedAt: 1, UpdatedAt: 2})
	h.store.append("c1", Event{"type": "user_message", "text": "before"}, Event{"type": "turn_end"})
	h.store.flush()
	conv, err := api.Open("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Events) != 2 || conv.Events[0]["text"] != "before" {
		t.Fatalf("initial transcript = %+v", conv.Events)
	}

	external := []Event{
		{"type": "user_message", "text": "external"},
		{"type": "turn_end"},
	}
	raw, err := json.Marshal(external)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conversations", "c1.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Refresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	conv, err = api.Open("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Events) != 2 || conv.Events[0]["text"] != "external" {
		t.Fatalf("transcript cache was not reloaded from disk: %+v", conv.Events)
	}
}

func TestRefreshReloadsSchedulesFromDisk(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	schedStore, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore: %v", err)
	}
	h.scheduler = newBotScheduler(h, schedStore)

	keep, err := api.SaveSchedule(ScheduledJobInput{
		BotID:    "bot-lead",
		Name:     "检测更新",
		Enabled:  true,
		Schedule: "daily 09:00",
	})
	if err != nil {
		t.Fatalf("SaveSchedule keep: %v", err)
	}
	gone, err := api.SaveSchedule(ScheduledJobInput{
		BotID:    "bot-lead",
		Name:     "将被删除",
		Enabled:  true,
		Schedule: "daily 10:00",
	})
	if err != nil {
		t.Fatalf("SaveSchedule gone: %v", err)
	}

	// Simulate an external edit / another Host process updating schedules.json:
	// disable `keep`, remove `gone`, and add a new enabled job `ext` with NextRunAt=0.
	disk := scheduleDiskFile{
		Version: scheduleFileVersion,
		Jobs: []*ScheduledJob{
			{
				ID:        keep.ID,
				BotID:     keep.BotID,
				Name:      keep.Name,
				Enabled:   false,
				Schedule:  keep.Schedule,
				NextRunAt: 0,
				CreatedAt: keep.CreatedAt,
				UpdatedAt: keep.UpdatedAt + 1000,
			},
			{
				ID:        "job-external",
				BotID:     "bot-lead",
				Name:      "外部新增任务",
				Enabled:   true,
				Schedule:  "every 15m",
				CreatedAt: keep.CreatedAt + 1,
				UpdatedAt: keep.UpdatedAt + 1000,
			},
		},
	}
	raw, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "schedules.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var updatedPushes = map[string]ScheduledJob{}
	var removedPushes = map[string]bool{}
	h.opts.Push = func(p Push) {
		if p.Kind != "schedule_update" {
			return
		}
		if p.ScheduleJob != nil {
			updatedPushes[p.ScheduleJob.ID] = *p.ScheduleJob
		}
		if p.ScheduleRemovedID != "" {
			removedPushes[p.ScheduleRemovedID] = true
		}
	}

	boot, err := api.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	byID := map[string]ScheduledJob{}
	for _, j := range boot.Schedules {
		byID[j.ID] = j
	}
	if len(byID) != 2 {
		t.Fatalf("expected 2 schedules in bootstrap after Refresh, got %+v", boot.Schedules)
	}
	if gotKeep, ok := byID[keep.ID]; !ok || gotKeep.Enabled {
		t.Fatalf("expected %s disabled after Refresh, got %+v", keep.ID, gotKeep)
	}
	if gotExt, ok := byID["job-external"]; !ok || !gotExt.Enabled || gotExt.NextRunAt <= 0 {
		t.Fatalf("expected external job enabled with computed NextRunAt, got %+v", gotExt)
	}
	if _, stillExists := byID[gone.ID]; stillExists {
		t.Fatalf("expected %s removed after Refresh", gone.ID)
	}
	if !removedPushes[gone.ID] {
		t.Fatalf("expected schedule_update removal push for %s, got %+v", gone.ID, removedPushes)
	}
	if _, ok := updatedPushes[keep.ID]; !ok || updatedPushes[keep.ID].Enabled {
		t.Fatalf("expected schedule_update push for disabled %s, got %+v", keep.ID, updatedPushes)
	}
	if _, ok := updatedPushes["job-external"]; !ok {
		t.Fatalf("expected schedule_update push for external job, got %+v", updatedPushes)
	}
}

func TestRefreshRejectsMalformedSchedulesWithoutDroppingJobs(t *testing.T) {
	h, api := newTestSpaceHost(t)
	dir := h.opts.DataDir
	schedStore, err := openScheduleStore(dir)
	if err != nil {
		t.Fatalf("openScheduleStore: %v", err)
	}
	h.scheduler = newBotScheduler(h, schedStore)

	job, err := api.SaveSchedule(ScheduledJobInput{
		BotID:    "bot-lead",
		Name:     "保留任务",
		Enabled:  true,
		Schedule: "daily 09:00",
	})
	if err != nil {
		t.Fatalf("SaveSchedule: %v", err)
	}
	schedPath := filepath.Join(dir, "schedules.json")
	bad := []byte("{not-json")
	if err := os.WriteFile(schedPath, bad, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := api.Refresh(); err == nil {
		t.Fatal("Refresh accepted malformed schedules.json")
	}
	if _, ok := h.scheduler.store.get(job.ID); !ok {
		t.Fatal("in-memory schedule was dropped after malformed refresh")
	}
	got, err := os.ReadFile(schedPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(bad) {
		t.Fatalf("malformed schedules.json was overwritten: %q", got)
	}
}
