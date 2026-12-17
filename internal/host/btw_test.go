package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedBtwParent(t *testing.T, h *Host) Meta {
	t.Helper()
	h.store.create(Meta{
		ID:            "parent",
		Title:         "主对话",
		AgentID:       "claude-code",
		AgentName:     "Claude Code",
		Cwd:           t.TempDir(),
		ModelConfigID: "model",
		ModelValue:    "main-model",
		AcpSessionID:  "parent-session",
	})
	h.store.append("parent",
		Event{"type": "user_message", "id": "u1", "blocks": []Block{{"type": "text", "text": "主对话的问题"}}, "t": 1},
		Event{"type": "message_delta", "text": "主对话的回答", "t": 2},
		Event{"type": "turn_end", "stopReason": "end_turn", "t": 3},
	)
	h.liveMu.Lock()
	h.lives["parent"] = &live{
		state:        LiveState{Status: "ready", Capabilities: Capabilities{Fork: true}},
		acpSessionID: "parent-session",
		pending:      map[string]bool{},
	}
	h.liveMu.Unlock()
	parent, _ := h.store.meta("parent")
	return parent
}

func TestBtwOpenIsEphemeralAndNeverPersisted(t *testing.T) {
	h, api := newTestSpaceHost(t)
	seedBtwParent(t, h)
	var pushes []Push
	h.opts.Push = func(p Push) { pushes = append(pushes, p) }

	child, err := api.BtwOpen("parent")
	if err != nil {
		t.Fatal(err)
	}
	if !child.Ephemeral || child.BtwParentID != "parent" {
		t.Fatalf("btw meta is not marked ephemeral: %+v", child)
	}
	if child.AgentID != "claude-code" || child.ModelValue != "main-model" {
		t.Fatalf("btw did not inherit the parent's agent/model: %+v", child)
	}
	if child.TitleLocked != true || child.Title != "旁聊" {
		t.Fatalf("unexpected btw title: %+v", child)
	}
	if got := len(h.store.list()); got != 1 {
		t.Fatalf("btw leaked into store.list(): %d entries", got)
	}
	boot := api.Bootstrap()
	if got := len(boot.Conversations); got != 1 || boot.Conversations[0].ID != "parent" {
		t.Fatalf("btw leaked into Bootstrap: %+v", boot.Conversations)
	}
	again, err := api.BtwOpen("parent")
	if err != nil || again.ID != child.ID {
		t.Fatalf("BtwOpen did not reuse the thread: %+v err=%v", again, err)
	}
	if _, err := api.BtwOpen(child.ID); err == nil {
		t.Fatal("btw must not be usable as a parent conversation")
	}

	// Appending transcript events and editing meta must stay in memory.
	h.emit(child.ID, Event{"type": "user_message", "id": "b1", "blocks": []Block{{"type": "text", "text": "临时问题"}}, "t": 4})
	h.store.update(child.ID, func(m *Meta) { m.Title = "改过的旁聊" })
	h.store.flush()

	path := filepath.Join(h.opts.DataDir, "conversations", child.ID+".json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("btw transcript was written to disk: %v", err)
	}
	index, err := os.ReadFile(filepath.Join(h.opts.DataDir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(index), child.ID) {
		t.Fatalf("btw meta leaked into index.json: %s", index)
	}
	reopened, err := openStore(h.opts.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.meta(child.ID); ok {
		t.Fatal("btw survived a store reopen")
	}
	sawMetaPush := false
	for _, p := range pushes {
		if p.ConversationID == child.ID && p.Meta != nil && p.Meta.Ephemeral {
			sawMetaPush = true
		}
	}
	if !sawMetaPush {
		t.Fatal("expected an ephemeral meta push for the btw thread")
	}

	if err := api.BtwClose(child.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.store.meta(child.ID); ok {
		t.Fatal("btw still present after BtwClose")
	}
	if _, ok := h.store.meta("parent"); !ok {
		t.Fatal("closing the btw thread touched the parent")
	}
	fresh, err := api.BtwOpen("parent")
	if err != nil || fresh.ID == child.ID {
		t.Fatalf("BtwClose did not let a fresh thread start: %+v err=%v", fresh, err)
	}
	if err := api.BtwClose("parent"); err == nil {
		t.Fatal("BtwClose must reject a non-ephemeral conversation")
	}
}

func TestDeletingParentClearsBtwThread(t *testing.T) {
	h, api := newTestSpaceHost(t)
	seedBtwParent(t, h)
	child, err := api.BtwOpen("parent")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a parent that is not live here, so Delete doesn't try to spawn a sidecar.
	h.liveMu.Lock()
	delete(h.lives, "parent")
	h.liveMu.Unlock()
	if err := api.Delete("parent"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.store.meta(child.ID); ok {
		t.Fatal("deleting the parent left its btw thread behind")
	}
}

func TestBtwSendForksParentAndKeepsCleanTranscript(t *testing.T) {
	h, api := newTestSpaceHost(t)
	seedBtwParent(t, h)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.scMu.Lock()
	h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: bin, Probe: bin, Args: []string{}}}
	h.scMu.Unlock()
	child, err := api.BtwOpen("parent")
	if err != nil {
		t.Fatal(err)
	}
	calls := captureSpacePrompts(t, h)
	question := "这里为什么这样改？"
	if err := h.send(context.Background(), child.ID, []Block{{"type": "text", "text": question}}); err != nil {
		t.Fatal(err)
	}

	openCall := <-calls
	if openCall["key"] != child.ID || openCall["autoDeny"] != true || openCall["autoAllow"] != false {
		t.Fatalf("btw open must enable autoDeny and never autoAllow: %v", openCall)
	}
	if openCall["forkFrom"] != "parent-session" || openCall["btw"] != true {
		t.Fatalf("btw open must fork the parent's persisted ACP session: %v", openCall)
	}
	if _, hasForkKey := openCall["forkKey"]; hasForkKey {
		t.Fatalf("a btw fork must use its own agent process, not the parent's connection: %v", openCall)
	}
	if _, hasResume := openCall["resumeId"]; hasResume {
		t.Fatalf("a fresh btw thread must not resume anything: %v", openCall)
	}
	configCall := <-calls
	if configCall["value"] != "main-model" {
		t.Fatalf("btw did not re-apply the parent's model to the fresh session: %v", configCall)
	}
	promptCall := <-calls
	raw, _ := json.Marshal(promptCall["blocks"])
	var blocks []map[string]any
	if err := json.Unmarshal(raw, &blocks); err != nil {
		t.Fatal(err)
	}
	text, _ := blocks[0]["text"].(string)
	if !strings.HasPrefix(text, btwPromptNote) || !strings.HasSuffix(text, question) {
		t.Fatalf("btw prompt must carry the standing note and the user's question only:\n%s", text)
	}
	// Context now comes from the ACP session fork, not from a summary in the prompt.
	for _, unwanted := range []string{"主对话的问题", "主对话的回答", "<btw-context>"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("btw prompt still carries summary context %q:\n%s", unwanted, text)
		}
	}

	// The stored (and displayed) transcript keeps the user's own text only.
	stored := ""
	for _, ev := range h.store.transcript(child.ID) {
		if ev["type"] == "user_message" {
			b, _ := json.Marshal(ev["blocks"])
			var got []map[string]any
			_ = json.Unmarshal(b, &got)
			stored, _ = got[0]["text"].(string)
		}
	}
	if stored != question {
		t.Fatalf("stored btw user message leaked injected context: %q", stored)
	}

	// A later prompt also carries only the short standing note (no summary).
	m, _ := h.store.meta(child.ID)
	next := btwWireBlocks(m, []Block{{"type": "text", "text": "再问一个"}})
	nextText, _ := next[0]["text"].(string)
	if !strings.HasPrefix(nextText, btwPromptNote) || !strings.HasSuffix(nextText, "再问一个") || strings.Contains(nextText, "主对话的问题") {
		t.Fatalf("btw standing note or clean prompt is wrong: %q", nextText)
	}
}

func TestBtwOpenRequiresPersistedParentSession(t *testing.T) {
	h, api := newTestSpaceHost(t)
	seedBtwParent(t, h)
	h.store.update("parent", func(m *Meta) { m.AcpSessionID = "" })
	if _, err := api.BtwOpen("parent"); err == nil {
		t.Fatal("BtwOpen must wait for the parent's persisted ACP session id")
	}
}

func TestBtwOpenRequiresForkCapability(t *testing.T) {
	h, api := newTestSpaceHost(t)
	seedBtwParent(t, h)
	h.liveMu.Lock()
	h.lives["parent"].state.Capabilities.Fork = false
	h.liveMu.Unlock()
	if _, err := api.BtwOpen("parent"); err == nil {
		t.Fatal("BtwOpen must reject an agent that does not advertise session/fork")
	}
}

func TestBtwNeverAutoAllowsTools(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	h.settings.AutoAllow = true
	if h.effectiveAutoAllow(Meta{Ephemeral: true, AgentID: "pi"}) {
		t.Fatal("btw must not inherit the global auto-allow setting (even for Pi)")
	}
	if !h.effectiveAutoAllow(Meta{AgentID: "claude-code"}) {
		t.Fatal("normal conversations must still follow the global auto-allow setting")
	}
}

func TestBtwRecycleClearsAcpSessionID(t *testing.T) {
	h, api := newTestSpaceHost(t)
	seedBtwParent(t, h)
	child, err := api.BtwOpen("parent")
	if err != nil {
		t.Fatal(err)
	}
	h.store.update(child.ID, func(m *Meta) { m.AcpSessionID = "forked-session" })
	h.liveMu.Lock()
	h.lives[child.ID] = &live{
		state:        LiveState{Status: "ready"},
		acpSessionID: "forked-session",
		pending:      map[string]bool{},
	}
	h.liveMu.Unlock()

	var pushedMeta *Meta
	h.opts.Push = func(p Push) {
		if p.Kind == "meta" && p.ConversationID == child.ID && p.Meta != nil {
			cp := *p.Meta
			pushedMeta = &cp
		}
	}

	h.recycleAgentSessions(map[string]bool{"claude-code": true})

	got, ok := h.store.meta(child.ID)
	if !ok {
		t.Fatal("btw meta missing after recycle")
	}
	if got.AcpSessionID != "" {
		t.Fatalf("recycleAgentSessions must clear btw AcpSessionID so reconnect re-forks, got %q", got.AcpSessionID)
	}
	if pushedMeta == nil || pushedMeta.AcpSessionID != "" {
		t.Fatalf("expected updated btw meta push with empty AcpSessionID, got %+v", pushedMeta)
	}
	// Normal parent keeps its persisted AcpSessionID for session/load.
	parent, _ := h.store.meta("parent")
	if parent.AcpSessionID != "parent-session" {
		t.Fatalf("parent AcpSessionID was unexpectedly changed: %q", parent.AcpSessionID)
	}
}
