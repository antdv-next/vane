package host

import (
	"strings"
	"testing"
)

func TestSpaceMemberAgentOverrideResolutionAndReset(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "Agent 覆盖测试空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {
				AgentID:         "claude-code",
				ModelConfigID:   "model",
				ModelValue:      "m1",
				ThoughtConfigID: "thought_level",
				ThoughtValue:    "high",
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	// The space override wins for actor resolution while the global Bot keeps its own Agent.
	actor, _, _, ok := h.resolveSpaceActor(sp, "bot-fe")
	if !ok || actor.AgentID != "claude-code" || actor.ModelValue != "m1" || actor.ThoughtValue != "high" {
		t.Fatalf("unexpected resolved actor: %+v (ok=%v)", actor, ok)
	}
	if b, found := h.botByID("bot-fe"); !found || b.AgentID != "codex" {
		t.Fatalf("global bot was mutated: %+v", b)
	}
	lead, _, _, ok := h.resolveSpaceActor(sp, "bot-lead")
	if !ok || lead.AgentID != "claude-code" {
		t.Fatalf("unexpected fallback actor: %+v", lead)
	}

	// Live member state and roster reflect the overridden Agent.
	detail, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	foundFE := false
	for _, m := range detail.Members {
		if m.BotID == "bot-fe" {
			foundFE = true
			if m.AgentID != "claude-code" || m.AgentName != "Claude Code" {
				t.Fatalf("member live agent not overridden: %+v", m)
			}
		}
	}
	if !foundFE {
		t.Fatal("bot-fe missing from live members")
	}

	// Unknown Agents are rejected.
	if _, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {AgentID: "missing-agent"},
		},
	}); err == nil {
		t.Fatal("expected validation error for nonexistent override agent")
	}

	// The override persists and reloads intact.
	h.spaces.flush()
	reopened, err := openSpaceStore(h.opts.DataDir)
	if err != nil {
		t.Fatalf("reopen space store: %v", err)
	}
	t.Cleanup(reopened.closeAllRepos)
	stored, ok := reopened.get(sp.ID)
	if !ok {
		t.Fatal("space missing after reload")
	}
	ov := stored.MemberOverrides["bot-fe"]
	if ov.AgentID != "claude-code" || ov.ModelValue != "m1" || ov.ThoughtValue != "high" {
		t.Fatalf("override not persisted: %+v", ov)
	}

	// Seed a live ACP session + persisted resume state for the overridden member.
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey] = &spaceRuntime{
		sessions: map[string]*spaceMemberSession{
			"bot-fe": {botID: "bot-fe", status: "ready", acpSessionID: "acp-old", pending: map[string]bool{}},
		},
	}
	h.spaceMu.Unlock()
	h.spaces.setMemberState(sp.ID, sid, "bot-fe", func(ms *SpaceMemberState) {
		ms.AcpSessionID = "acp-old"
		ms.SessionCwd = "/tmp/old-cwd"
	})

	// Model/thought-only change closes the live session for the next turn but keeps the
	// persisted resume state (same Agent can continue its session).
	sp2, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {
				AgentID:         "claude-code",
				ModelConfigID:   "model",
				ModelValue:      "m2",
				ThoughtConfigID: "thought_level",
				ThoughtValue:    "max",
			},
		},
	})
	if err != nil {
		t.Fatalf("UpdateSpace model change: %v", err)
	}
	h.spaceMu.Lock()
	_, feAlive := h.spaceRuntimes[runKey].sessions["bot-fe"]
	h.spaceMu.Unlock()
	if feAlive {
		t.Fatal("expected live session to close after model/thought override change")
	}
	if ms := h.spaces.memberState(sp.ID, sid, "bot-fe"); ms.AcpSessionID != "acp-old" || ms.SessionCwd != "/tmp/old-cwd" {
		t.Fatalf("model/thought change must keep persisted resume state: %+v", ms)
	}

	// Reseed live session, then clear the agent override (falls back to global codex).
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey].sessions["bot-fe"] = &spaceMemberSession{
		botID: "bot-fe", status: "ready", acpSessionID: "acp-old", pending: map[string]bool{},
	}
	h.spaceMu.Unlock()
	sp3, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp2.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("UpdateSpace clear override: %v", err)
	}
	if len(sp3.MemberOverrides) != 0 {
		t.Fatalf("expected cleared overrides, got %+v", sp3.MemberOverrides)
	}
	actor3, _, _, ok := h.resolveSpaceActor(sp3, "bot-fe")
	if !ok || actor3.AgentID != "codex" {
		t.Fatalf("expected fallback to global Agent codex, got %+v", actor3)
	}
	h.spaceMu.Lock()
	_, feAlive = h.spaceRuntimes[runKey].sessions["bot-fe"]
	h.spaceMu.Unlock()
	if feAlive {
		t.Fatal("expected live session to close after agent override changed")
	}
	if ms := h.spaces.memberState(sp.ID, sid, "bot-fe"); ms.AcpSessionID != "" || ms.SessionCwd != "" {
		t.Fatalf("expected persisted member state reset after agent change: %+v", ms)
	}
}

func TestSpaceAgentOverrideUsesNewAgentDefaults(t *testing.T) {
	h, api := newTestSpaceHost(t)
	s := h.getSettings()
	for i := range s.Bots {
		if s.Bots[i].ID == "bot-fe" {
			s.Bots[i].ModelConfigID = "model"
			s.Bots[i].ModelValue = "old-model"
			s.Bots[i].ThoughtConfigID = "thought_level"
			s.Bots[i].ThoughtValue = "low"
		}
	}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings seed: %v", err)
	}
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "Agent 默认值继承测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {AgentID: "claude-code"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	// Scheme A: overriding the Agent drops inheritance of the old Agent's bot config.
	actor, _, _, ok := h.resolveSpaceActor(sp, "bot-fe")
	if !ok || actor.AgentID != "claude-code" || actor.ModelValue != "" || actor.ThoughtValue != "" {
		t.Fatalf("expected new Agent defaults, got %+v", actor)
	}
	if b, _ := h.botByID("bot-fe"); b.ModelValue != "old-model" || b.ThoughtValue != "low" {
		t.Fatalf("global bot mutated: %+v", b)
	}
	detail, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	for _, m := range detail.Members {
		if m.BotID == "bot-fe" && (m.AgentID != "claude-code" || m.ModelValue != "" || m.ThoughtValue != "") {
			t.Fatalf("unexpected live member config: %+v", m)
		}
	}

	// Global Bot model/thought changes do not affect a pinned-Agent member with no
	// explicit model/thought override, so its live session stays untouched.
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey] = &spaceRuntime{
		sessions: map[string]*spaceMemberSession{
			"bot-fe": {botID: "bot-fe", status: "ready", acpSessionID: "acp-pinned", pending: map[string]bool{}},
		},
	}
	h.spaceMu.Unlock()
	s2 := h.getSettings()
	for i := range s2.Bots {
		if s2.Bots[i].ID == "bot-fe" {
			s2.Bots[i].ModelValue = "new-global-model"
			s2.Bots[i].ThoughtValue = "high"
		}
	}
	if _, err := api.SaveSettings(s2); err != nil {
		t.Fatalf("SaveSettings global model change: %v", err)
	}
	h.spaceMu.Lock()
	_, feAlive := h.spaceRuntimes[runKey].sessions["bot-fe"]
	h.spaceMu.Unlock()
	if !feAlive {
		t.Fatal("pinned-Agent member session should not recycle when only global Bot model/thought changes")
	}

	// Explicit model/thought overrides still apply under the overridden Agent.
	sp2, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {
				AgentID:         "claude-code",
				ModelConfigID:   "model",
				ModelValue:      "claude-opus",
				ThoughtConfigID: "thought_level",
				ThoughtValue:    "max",
			},
		},
	})
	if err != nil {
		t.Fatalf("UpdateSpace explicit overrides: %v", err)
	}
	actor2, _, _, _ := h.resolveSpaceActor(sp2, "bot-fe")
	if actor2.ModelValue != "claude-opus" || actor2.ThoughtValue != "max" {
		t.Fatalf("explicit overrides not applied: %+v", actor2)
	}

	// Clearing the override falls back to the global Bot and inherits its config again.
	sp3, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("UpdateSpace clear override: %v", err)
	}
	actor3, _, _, _ := h.resolveSpaceActor(sp3, "bot-fe")
	if actor3.AgentID != "codex" || actor3.ModelValue != "new-global-model" || actor3.ThoughtValue != "high" {
		t.Fatalf("expected fallback to global bot config, got %+v", actor3)
	}
}

func TestSpacePinnedAgentSurvivesGlobalBotAgentChange(t *testing.T) {
	h, api := newTestSpaceHost(t)
	s := h.getSettings()
	for i := range s.Bots {
		if s.Bots[i].ID == "bot-fe" {
			s.Bots[i].AgentID = "codex"
		}
	}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings seed: %v", err)
	}
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "固定 Agent 覆盖测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {
				AgentID:         "claude-code",
				ModelConfigID:   "model",
				ModelValue:      "m1",
				ThoughtConfigID: "thought_level",
				ThoughtValue:    "high",
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey] = &spaceRuntime{
		sessions: map[string]*spaceMemberSession{
			"bot-fe": {botID: "bot-fe", status: "ready", acpSessionID: "acp-pinned", pending: map[string]bool{}},
		},
	}
	h.spaceMu.Unlock()
	h.spaces.setMemberState(sp.ID, sid, "bot-fe", func(ms *SpaceMemberState) {
		ms.AcpSessionID = "acp-pinned"
		ms.SessionCwd = "/tmp/pinned"
	})

	// Change the global Bot's Agent to the same Agent the space already pinned.
	s2 := h.getSettings()
	for i := range s2.Bots {
		if s2.Bots[i].ID == "bot-fe" {
			s2.Bots[i].AgentID = "claude-code"
		}
	}
	if _, err := api.SaveSettings(s2); err != nil {
		t.Fatalf("SaveSettings global agent change: %v", err)
	}

	stored, _ := h.spaces.get(sp.ID)
	ov := stored.MemberOverrides["bot-fe"]
	if ov.AgentID != "claude-code" || ov.ModelValue != "m1" || ov.ThoughtValue != "high" {
		t.Fatalf("pinned-Agent overrides were cleared by global agent change: %+v", ov)
	}
	h.spaceMu.Lock()
	_, feAlive := h.spaceRuntimes[runKey].sessions["bot-fe"]
	h.spaceMu.Unlock()
	if !feAlive {
		t.Fatal("pinned-Agent live session should not be closed by global agent change")
	}
	if ms := h.spaces.memberState(sp.ID, sid, "bot-fe"); ms.AcpSessionID != "acp-pinned" || ms.SessionCwd != "/tmp/pinned" {
		t.Fatalf("pinned-Agent member state should not be reset: %+v", ms)
	}
}

func TestSpaceRemovedAndRejoinedMemberResetsSessionState(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "移除重加测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {AgentID: "claude-code", ModelConfigID: "model", ModelValue: "m1"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	h.spaces.setMemberState(sp.ID, sid, "bot-fe", func(ms *SpaceMemberState) {
		ms.AcpSessionID = "acp-claude"
		ms.SessionCwd = "/tmp/claude"
	})
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey] = &spaceRuntime{
		sessions: map[string]*spaceMemberSession{
			"bot-fe": {botID: "bot-fe", status: "ready", acpSessionID: "acp-claude", pending: map[string]bool{}},
		},
	}
	h.spaceMu.Unlock()

	if _, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	}); err != nil {
		t.Fatalf("UpdateSpace remove member: %v", err)
	}
	if ms := h.spaces.memberState(sp.ID, sid, "bot-fe"); ms.AcpSessionID != "" || ms.SessionCwd != "" || ms.LastSeenSeq != 0 {
		t.Fatalf("removed member state was not reset: %+v", ms)
	}
	// Re-seed stale state + live session as if it lingered before re-adding under a new Agent.
	h.spaces.setMemberState(sp.ID, sid, "bot-fe", func(ms *SpaceMemberState) {
		ms.AcpSessionID = "acp-stale"
		ms.SessionCwd = "/tmp/stale"
	})
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey].sessions["bot-fe"] = &spaceMemberSession{
		botID: "bot-fe", status: "ready", acpSessionID: "acp-stale", pending: map[string]bool{},
	}
	h.spaceMu.Unlock()

	sp2, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("UpdateSpace re-add member: %v", err)
	}
	actor, _, _, ok := h.resolveSpaceActor(sp2, "bot-fe")
	if !ok || actor.AgentID != "codex" {
		t.Fatalf("expected re-added member to use global Agent codex, got %+v", actor)
	}
	if ms := h.spaces.memberState(sp.ID, sid, "bot-fe"); ms.AcpSessionID != "" || ms.SessionCwd != "" {
		t.Fatalf("re-added member must not keep stale ACP resume state: %+v", ms)
	}
	h.spaceMu.Lock()
	_, feAlive := h.spaceRuntimes[runKey].sessions["bot-fe"]
	h.spaceMu.Unlock()
	if feAlive {
		t.Fatal("re-added member stale live session should be closed")
	}
}

func TestSpaceMemberOverrideRejectsDisabledAgent(t *testing.T) {
	h, api := newTestSpaceHost(t)
	s := h.getSettings()
	s.Agents = map[string]AgentOverride{
		"codex": {Disabled: true},
	}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings disable agent: %v", err)
	}
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "禁用 Agent 校验测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	_, err = api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {AgentID: "codex"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "已禁用") {
		t.Fatalf("expected disabled-Agent validation error, got %v", err)
	}
}

func TestSpaceMemberOverridePendingPermissionUsesEffectiveAgent(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "审批 Agent 覆盖测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-fe": {AgentID: "codex"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sid)
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey] = &spaceRuntime{
		sessions: map[string]*spaceMemberSession{
			"bot-fe": {
				botID:   "bot-fe",
				status:  "running",
				pending: map[string]bool{"req-1": true},
				pendingReqs: map[string]Event{
					"req-1": {"type": "permission_request", "requestId": "req-1", "t": int64(1)},
				},
			},
		},
	}
	h.spaceMu.Unlock()

	perms := h.listPendingPermissions()
	if len(perms) != 1 {
		t.Fatalf("expected 1 pending permission, got %d: %+v", len(perms), perms)
	}
	if perms[0].AgentID != "codex" {
		t.Fatalf("pending permission should report space-overridden Agent codex, got %+v", perms[0])
	}
	if perms[0].AgentName != "Codex" {
		t.Fatalf("pending permission should report overridden AgentName Codex, got %+v", perms[0])
	}
}
