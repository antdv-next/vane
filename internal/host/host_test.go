package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antdv-next/x-chat/internal/sidecar"
)

func TestConcurrentSendHasOneTurnOwner(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	h.store.create(Meta{ID: "chat", AgentID: "claude-code", Title: "新对话"})
	h.lives["chat"] = &live{state: LiveState{Status: "ready"}, acpSessionID: "session", pending: map[string]bool{}}
	calls := captureSpacePrompts(t, h)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	h.opts.Push = func(p Push) {
		for _, ev := range p.Events {
			if p.Kind == "events" && ev["type"] == "user_message" {
				entered <- struct{}{}
				<-release
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- h.send(ctx, "chat", []Block{{"type": "text", "text": "first"}}) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first send did not enter")
	}
	second := make(chan error, 1)
	go func() { second <- h.send(ctx, "chat", []Block{{"type": "text", "text": "second"}}) }()
	select {
	case err := <-second:
		if err == nil {
			t.Fatal("concurrent send was accepted")
		}
	case <-ctx.Done():
		t.Fatal("concurrent send was not rejected immediately")
	}
	unblock()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || len(h.store.transcript("chat")) != 1 {
		t.Fatalf("expected one prompt/message, got %d/%d", len(calls), len(h.store.transcript("chat")))
	}
	h.liveMu.Lock()
	claimed := h.sending["chat"]
	h.liveMu.Unlock()
	if claimed {
		t.Fatal("send claim was not released")
	}
}

func TestSendClaimsAreConversationScoped(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	for _, id := range []string{"first", "second"} {
		h.store.create(Meta{ID: id, AgentID: "claude-code"})
		h.lives[id] = &live{state: LiveState{Status: "ready"}, acpSessionID: id, pending: map[string]bool{}}
	}
	captureSpacePrompts(t, h)
	entered, release := make(chan struct{}), make(chan struct{})
	h.opts.Push = func(p Push) {
		if p.Kind == "events" && p.ConversationID == "first" && len(p.Events) > 0 && p.Events[0]["type"] == "user_message" {
			close(entered)
			<-release
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.send(ctx, "first", []Block{{"type": "text", "text": "one"}}) }()
	defer func() { close(release); <-done }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first conversation did not start")
	}
	other := make(chan error, 1)
	go func() { other <- h.send(ctx, "second", []Block{{"type": "text", "text": "two"}}) }()
	select {
	case err := <-other:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("one conversation blocked another")
	}
}

func TestSendReleasesClaimAfterConnectFailure(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	h.store.create(Meta{ID: "chat", AgentID: "missing"})
	for i := 0; i < 2; i++ {
		if err := h.send(context.Background(), "chat", []Block{{"type": "text", "text": "retry"}}); err != nil {
			t.Fatalf("send %d retained the previous claim: %v", i, err)
		}
	}
	if got := len(h.store.transcript("chat")); got != 4 {
		t.Fatalf("expected two attempts and two error endings, got %d events", got)
	}
}

func TestConversationSnapshotAndPushShareRevision(t *testing.T) {
	h, api := newTestSpaceHost(t)
	h.store.create(Meta{ID: "chat"})
	var pushes []Push
	h.opts.Push = func(p Push) {
		if p.Kind == "events" {
			pushes = append(pushes, p)
		}
	}
	h.emit("chat", Event{"type": "message_delta", "text": "first"})
	conv, err := api.Open("chat")
	if err != nil {
		t.Fatal(err)
	}
	h.lives["chat"] = &live{state: LiveState{Status: "running"}}
	h.sessionClosed("chat", "closed")
	if conv.Epoch == "" || conv.Revision != 1 || len(pushes) != 2 || pushes[0].Epoch != conv.Epoch || pushes[1].Epoch != conv.Epoch || pushes[1].Revision != 2 {
		t.Fatalf("inconsistent cursor: snapshot=%+v pushes=%+v", conv, pushes)
	}
}

func TestCompactFoldsStreaming(t *testing.T) {
	var ev []Event
	for _, e := range []Event{
		{"type": "user_message", "blocks": []any{}},
		{"type": "thought_delta", "text": "a"},
		{"type": "thought_delta", "text": "b"},
		{"type": "tool_call", "toolCall": map[string]any{"toolCallId": "x", "status": "in_progress", "title": "读"}},
		{"type": "plan", "entries": []any{1}},
		{"type": "tool_call_update", "toolCall": map[string]any{"toolCallId": "x", "status": "completed"}},
		{"type": "plan", "entries": []any{1, 2}},
		{"type": "permission_request", "requestId": "r"},
		{"type": "permission_resolved", "requestId": "r", "optionId": "allow"},
		{"type": "message_delta", "text": "he"},
		{"type": "message_delta", "text": "llo"},
		{"type": "usage", "usage": map[string]any{}},
	} {
		ev = compact(ev, e)
	}
	types := []string{}
	for _, e := range ev {
		types = append(types, e["type"].(string))
	}
	want := []string{"user_message", "thought_delta", "tool_call", "plan", "permission_request", "message_delta"}
	if len(types) != len(want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("types = %v, want %v", types, want)
		}
	}
	if ev[1]["text"] != "ab" || ev[5]["text"] != "hello" {
		t.Fatalf("deltas not merged: %v / %v", ev[1]["text"], ev[5]["text"])
	}
	call := ev[2]["toolCall"].(map[string]any)
	if call["status"] != "completed" || call["title"] != "读" {
		t.Fatalf("tool call not folded: %v", call)
	}
	if len(ev[3]["entries"].([]any)) != 2 {
		t.Fatalf("plan not replaced")
	}
	if ev[4]["resolved"] == nil {
		t.Fatalf("permission not marked resolved")
	}
}

func TestCompactPreservesToolTimingAndTurnUsage(t *testing.T) {
	var ev []Event
	for _, e := range []Event{
		{"type": "tool_call", "toolCall": map[string]any{"toolCallId": "tc1", "status": "in_progress"}, "t": int64(1000)},
		{"type": "tool_call_update", "toolCall": map[string]any{"toolCallId": "tc1", "status": "completed", "rawOutput": "ok"}, "t": int64(1250)},
		{"type": "turn_end", "stopReason": "end_turn", "durationMs": int64(500), "usage": map[string]any{"totalTokens": 42}, "t": int64(1500)},
	} {
		ev = compact(ev, e)
	}
	if len(ev) != 2 {
		t.Fatalf("events = %d, want 2", len(ev))
	}
	call := ev[0]["toolCall"].(map[string]any)
	if call["startedAt"] != int64(1000) || call["endedAt"] != int64(1250) || call["durationMs"] != int64(250) {
		t.Fatalf("tool timing lost: %v", call)
	}
	usage := ev[1]["usage"].(map[string]any)
	if usage["totalTokens"] != 42 {
		t.Fatalf("turn usage lost: %v", usage)
	}
}

func TestCompactPreservesToolTimingFromJSONDecodedEvents(t *testing.T) {
	var ev []Event
	for _, e := range []Event{
		{
			"type":     "tool_call",
			"toolCall": map[string]any{"toolCallId": "tc1", "status": "in_progress", "startedAt": float64(1000)},
			"t":        float64(1000),
		},
		{
			"type":     "tool_call_update",
			"toolCall": map[string]any{"toolCallId": "tc1", "status": "completed", "rawOutput": "ok"},
			"t":        float64(1250),
		},
	} {
		ev = compact(ev, e)
	}
	if len(ev) != 1 {
		t.Fatalf("events = %d, want 1", len(ev))
	}
	call := ev[0]["toolCall"].(map[string]any)
	if call["startedAt"] != int64(1000) || call["endedAt"] != int64(1250) || call["durationMs"] != int64(250) {
		t.Fatalf("tool timing lost for JSON-decoded events: %v", call)
	}
}

func TestSessionTrajectoryLocatesRootAndNestedLogs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sid := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	api := &API{}

	claudeLog := filepath.Join(home, ".claude", "projects", "-proj", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(claudeLog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeLog, []byte("{\"type\":\"user\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := api.SessionTrajectory("claude-code", sid); err != nil || got != "{\"type\":\"user\"}\n" {
		t.Fatalf("nested claude log = %q, err = %v", got, err)
	}

	codebuddyLog := filepath.Join(home, ".codebuddy", "projects", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(codebuddyLog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codebuddyLog, []byte("{\"type\":\"message\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := api.SessionTrajectory("codebuddy", sid); err != nil || got != "{\"type\":\"message\"}\n" {
		t.Fatalf("root codebuddy log = %q, err = %v", got, err)
	}

	for _, bad := range []string{"", "../" + sid, strings.ToUpper(sid) + "x"} {
		if got, err := api.SessionTrajectory("codebuddy", bad); err != nil || got != "" {
			t.Fatalf("invalid session %q returned %q, err = %v", bad, got, err)
		}
	}
}

func TestSessionPromptPayloadReadsTraceAndRejectsTraversal(t *testing.T) {
	writeTrace := func(t *testing.T, home, sid, toolInput string, payload []byte) {
		t.Helper()
		worker := filepath.Join(home, ".codebuddy", "traces", "123")
		if err := os.MkdirAll(filepath.Join(worker, "payloads"), 0o755); err != nil {
			t.Fatal(err)
		}
		if payload != nil {
			if err := os.WriteFile(filepath.Join(worker, "payloads", strings.Repeat("a", 64)), payload, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		start, err := json.Marshal(map[string]any{
			"type":  "trace_start",
			"trace": map[string]any{"agent": map[string]any{"sessionId": sid}},
		})
		if err != nil {
			t.Fatal(err)
		}
		span, err := json.Marshal(map[string]any{
			"type": "span_end",
			"span": map[string]any{"type": "generation", "toolInput": toolInput},
		})
		if err != nil {
			t.Fatal(err)
		}
		body := string(start) + "\n" + string(span) + "\n"
		if err := os.WriteFile(filepath.Join(worker, "trace_test.jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("reads referenced payload", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		sid := "01a2644f-3b1c-7f2f-9c5d-1a2b3c4d5e6f"
		hash := strings.Repeat("a", 64)
		writeTrace(t, home, sid, "__WBTPREF1__:"+hash+":13", []byte("system prompt"))
		got, err := (&API{}).SessionPromptPayload("codebuddy", sid)
		if err != nil || got != "system prompt" {
			t.Fatalf("payload = %q, err = %v", got, err)
		}
	})

	t.Run("rejects non-hex payload names", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		sid := "01a2644f-3b1c-7f2f-9c5d-1a2b3c4d5e6f"
		secret := filepath.Join(home, ".codebuddy", "traces", "123", "secret")
		if err := os.MkdirAll(filepath.Dir(secret), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(secret, []byte("leaked"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeTrace(t, home, sid, "__WBTPREF1__:../secret:6", nil)
		got, err := (&API{}).SessionPromptPayload("codebuddy", sid)
		if err != nil || got != "" {
			t.Fatalf("traversal payload = %q, err = %v", got, err)
		}
	})

	t.Run("returns inline payload and ignores other sessions", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		sid := "01a2644f-3b1c-7f2f-9c5d-1a2b3c4d5e6f"
		writeTrace(t, home, sid, "[{\"role\":\"system\"}]", nil)
		got, err := (&API{}).SessionPromptPayload("codebuddy", sid)
		if err != nil || got != "[{\"role\":\"system\"}]" {
			t.Fatalf("inline payload = %q, err = %v", got, err)
		}
		if got, err := (&API{}).SessionPromptPayload("codebuddy", "11111111-2222-4333-8444-555555555555"); err != nil || got != "" {
			t.Fatalf("other session payload = %q, err = %v", got, err)
		}
		if got, err := (&API{}).SessionPromptPayload("claude-code", sid); err != nil || got != "" {
			t.Fatalf("non-codebuddy payload = %q, err = %v", got, err)
		}
	})
}

func TestSidecarAgentCatalog(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	if len(sidecar.Script()) == 0 {
		t.Skip("sidecar not built (pnpm build:sidecar)")
	}
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir, CacheDir: dir, Mode: "web"})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.sidecar(); err != nil {
		t.Fatal(err)
	}
	var agentIDs []string
	var openCode AgentInfo
	var grok AgentInfo
	var commandCode AgentInfo
	for _, agent := range NewAPI(h).Agents() {
		agentIDs = append(agentIDs, agent.ID)
		if agent.ID == "opencode" {
			openCode = agent
		}
		if agent.ID == "grok" {
			grok = agent
		}
		if agent.ID == "command-code" {
			commandCode = agent
		}
	}
	want := []string{"claude-code", "codex", "antigravity", "opencode", "codebuddy", "qoder", "grok", "oh-my-pi", "pi", "dsh", "command-code"}
	if !slices.Equal(agentIDs, want) {
		t.Fatalf("agent IDs = %v, want %v", agentIDs, want)
	}
	if openCode.Command != "opencode" || openCode.Probe != "opencode" || !slices.Equal(openCode.Args, []string{"acp"}) {
		t.Fatalf("OpenCode launch = %q %q (probe %q), want opencode acp", openCode.Command, openCode.Args, openCode.Probe)
	}
	if grok.Command != "grok" || grok.Probe != "grok" || !slices.Equal(grok.Args, []string{"agent", "stdio"}) || grok.LoginCommand != "grok login" {
		t.Fatalf("Grok launch = %q %q (probe %q, login %q), want grok agent stdio", grok.Command, grok.Args, grok.Probe, grok.LoginCommand)
	}
	if commandCode.Command != "command-code" || commandCode.Probe != "command-code" || !slices.Equal(commandCode.Args, []string{"acp"}) || commandCode.LoginCommand != "command-code login" {
		t.Fatalf("Command Code launch = %q %q (probe %q, login %q), want command-code acp", commandCode.Command, commandCode.Args, commandCode.Probe, commandCode.LoginCommand)
	}
}

func TestFriendlyErrorUsesAgentLoginCommand(t *testing.T) {
	got := friendlyError(AgentInfo{Name: "Grok Build", Probe: "grok", LoginCommand: "grok login"}, errors.New("unauthorized"))
	want := "Grok Build 需要先登录：在终端运行 grok login 完成登录后重试（unauthorized）"
	if got.Error() != want {
		t.Fatalf("friendlyError = %q, want %q", got, want)
	}
	got = friendlyError(AgentInfo{Name: "Example", Probe: "example"}, errors.New("auth required"))
	want = "Example 需要先登录：在终端运行 example 完成登录后重试（auth required）"
	if got.Error() != want {
		t.Fatalf("fallback friendlyError = %q, want %q", got, want)
	}
	got = friendlyError(AgentInfo{Name: "Example", Probe: "example"}, errors.New("author metadata missing"))
	want = "连接 Example 失败：author metadata missing"
	if got.Error() != want {
		t.Fatalf("non-auth friendlyError = %q, want %q", got, want)
	}
	for _, msg := range []string{
		`{"type":"authentication_error"}`,
		"OAuth token has expired",
		"auth_required",
	} {
		got = friendlyError(AgentInfo{Name: "Example", Probe: "example"}, errors.New(msg))
		want = "Example 需要先登录：在终端运行 example 完成登录后重试（" + msg + "）"
		if got.Error() != want {
			t.Fatalf("friendlyError(%q) = %q, want %q", msg, got, want)
		}
	}
}

func TestAgentLoginCommandFollowsCommandOverride(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		want    string
	}{
		{name: "path", command: "/opt/grok/bin/grok", want: "/opt/grok/bin/grok login"},
		{name: "path with spaces", command: "/Applications/Grok Tools/grok", want: `"/Applications/Grok Tools/grok" login`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &Host{
				presets: []preset{{ID: "grok", Name: "Grok Build", Command: "grok", Probe: "grok", LoginCommand: "grok login"}},
				settings: Settings{Agents: map[string]AgentOverride{
					"grok": {Command: tc.command},
				}},
				envLoaded: true,
				env:       os.Environ(),
			}
			agents := h.agents()
			if len(agents) != 1 {
				t.Fatalf("agents = %+v", agents)
			}
			if agents[0].LoginCommand != tc.want {
				t.Fatalf("LoginCommand = %q, want %q", agents[0].LoginCommand, tc.want)
			}
		})
	}
}

func TestArchivePersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.flush)
	st.create(Meta{ID: "c1", Title: "hello", AgentID: "codex", AgentName: "Codex", Cwd: dir, CreatedAt: 1, UpdatedAt: 1})
	h := &Host{store: st, opts: Options{Push: func(Push) {}}, lives: map[string]*live{}}
	api := NewAPI(h)

	m, err := api.Archive("c1", true)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Archived {
		t.Fatalf("expected Archived=true")
	}
	st.flush()

	st2, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := st2.meta("c1")
	if !ok || !got.Archived {
		t.Fatalf("expected archived state to persist, got ok=%v meta=%+v", ok, got)
	}

	h2 := &Host{store: st2, opts: Options{Push: func(Push) {}}, lives: map[string]*live{}}
	m2, err := NewAPI(h2).Archive("c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Archived {
		t.Fatalf("expected Archived=false")
	}
	st2.flush()

	st3, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got3, ok := st3.meta("c1")
	if !ok || got3.Archived {
		t.Fatalf("expected unarchived state to persist, got ok=%v meta=%+v", ok, got3)
	}
}

func TestCodeBuddyEnvCompatibility(t *testing.T) {
	if !shouldImportLoginEnv("CODEBUDDY_INTERNET_ENVIRONMENT") {
		t.Fatalf("expected CODEBUDDY_INTERNET_ENVIRONMENT to be imported from login shell")
	}
	if !shouldImportLoginEnv("CODEBUDDY_API_KEY") || !shouldImportLoginEnv("CODEBUDDY_CONFIG_DIR") {
		t.Fatalf("expected CODEBUDDY_* variables to be imported from login shell")
	}
	if shouldImportLoginEnv("RANDOM_UNRELATED_VAR") {
		t.Fatalf("unexpectedly imported unrelated variable")
	}

	h := &Host{
		envLoaded: true,
		env: []string{
			"PATH=/usr/bin",
			"CODEBUDDY_INTERNET_ENVIRONMENT=internal",
			"CODEBUDDY_API_KEY=secret",
		},
	}

	// Default ("auto"): inherits CODEBUDDY_* from host environment.
	gotAuto := h.effectiveAgentEnv(AgentInfo{ID: "codebuddy"})
	if gotAuto["CODEBUDDY_INTERNET_ENVIRONMENT"] != "internal" || gotAuto["CODEBUDDY_API_KEY"] != "secret" {
		t.Fatalf("auto env = %#v, want internal + secret", gotAuto)
	}

	// Explicit international override (""): overrides shell "internal".
	gotIntl := h.effectiveAgentEnv(AgentInfo{
		ID:  "codebuddy",
		Env: map[string]string{"CODEBUDDY_INTERNET_ENVIRONMENT": ""},
	})
	if v, ok := gotIntl["CODEBUDDY_INTERNET_ENVIRONMENT"]; !ok || v != "" {
		t.Fatalf("intl env = %#v, want explicit empty override", gotIntl)
	}

	// When shell has no CODEBUDDY_INTERNET_ENVIRONMENT and no settings.json region, keeps it unset ("" -> sidecar unsets).
	emptyCfgDir := t.TempDir()
	hNoRegion := &Host{envLoaded: true, env: []string{"PATH=/usr/bin", "CODEBUDDY_CONFIG_DIR=" + emptyCfgDir}}
	gotUnset := hNoRegion.effectiveAgentEnv(AgentInfo{ID: "codebuddy"})
	if v, ok := gotUnset["CODEBUDDY_INTERNET_ENVIRONMENT"]; !ok || v != "" {
		t.Fatalf("unset env = %#v, want explicit empty unset signal", gotUnset)
	}

	// Falls back to settings.json when shell omits CODEBUDDY_INTERNET_ENVIRONMENT.
	cnCfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cnCfgDir, "settings.json"), []byte(`{"env":{"CODEBUDDY_INTERNET_ENVIRONMENT":"internal"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	hFromFile := &Host{envLoaded: true, env: []string{"PATH=/usr/bin", "CODEBUDDY_CONFIG_DIR=" + cnCfgDir}}
	if got := hFromFile.effectiveAgentEnv(AgentInfo{ID: "codebuddy"})["CODEBUDDY_INTERNET_ENVIRONMENT"]; got != "internal" {
		t.Fatalf("settings.json fallback = %q, want internal", got)
	}

	// Explicit empty shell CODEBUDDY_INTERNET_ENVIRONMENT="" wins over settings.json.
	hExplicitEmpty := &Host{envLoaded: true, env: []string{"PATH=/usr/bin", "CODEBUDDY_CONFIG_DIR=" + cnCfgDir, "CODEBUDDY_INTERNET_ENVIRONMENT="}}
	if v, ok := hExplicitEmpty.effectiveAgentEnv(AgentInfo{ID: "codebuddy"})["CODEBUDDY_INTERNET_ENVIRONMENT"]; !ok || v != "" {
		t.Fatalf("explicit empty shell env = %q (ok=%v), want empty", v, ok)
	}
}

func TestCreateWithoutWorkingDir(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.flush)
	h := &Host{
		store:     st,
		opts:      Options{DataDir: dir, Push: func(Push) {}},
		envLoaded: true,
		env:       os.Environ(),
		presets:   []preset{{ID: "codex", Name: "Codex", Command: "codex", Probe: "codex"}},
		lives:     map[string]*live{},
	}

	m, err := h.create("codex", "")
	if err != nil {
		t.Fatalf("create with empty cwd failed: %v", err)
	}
	if m.Cwd != "" {
		t.Fatalf("expected empty Cwd, got %q", m.Cwd)
	}
	if len(h.settings.RecentDirs) != 0 {
		t.Fatalf("expected RecentDirs to remain empty, got %v", h.settings.RecentDirs)
	}
	if h.settings.DefaultAgent != "codex" {
		t.Fatalf("expected DefaultAgent=codex, got %q", h.settings.DefaultAgent)
	}

	scratch := h.scratchDir()
	wantScratch := filepath.Join(dir, "scratch")
	if scratch != wantScratch {
		t.Fatalf("scratchDir = %q, want %q", scratch, wantScratch)
	}
	if info, err := os.Stat(scratch); err != nil || !info.IsDir() {
		t.Fatalf("scratch dir not created: %v", err)
	}
}

func TestProjectFolderPrefsPersist(t *testing.T) {
	dir := t.TempDir()
	h := &Host{
		opts:     Options{DataDir: dir, Push: func(Push) {}},
		settings: loadSettings(dir),
		lives:    map[string]*live{},
	}
	api := NewAPI(h)

	s := h.settings
	s.PinnedProjects = []string{"/repo/a/", "", "/repo/b"}
	s.HiddenProjects = []string{"/repo/old", "/repo/old"}
	s.ProjectSort = "manual"
	s.ProjectOrder = []string{"/repo/b/", "/repo/a", "/repo/b", ""}
	saved, err := api.SaveSettings(s)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(saved.PinnedProjects, ","), "/repo/a,/repo/b"; got != want {
		t.Fatalf("PinnedProjects = %q, want %q", got, want)
	}
	if got, want := strings.Join(saved.HiddenProjects, ","), "/repo/old"; got != want {
		t.Fatalf("HiddenProjects = %q, want %q", got, want)
	}
	if saved.ProjectSort != "manual" {
		t.Fatalf("ProjectSort = %q, want manual", saved.ProjectSort)
	}
	if got, want := strings.Join(saved.ProjectOrder, ","), "/repo/b,/repo/a"; got != want {
		t.Fatalf("ProjectOrder = %q, want %q", got, want)
	}

	reloaded := loadSettings(dir)
	if got, want := strings.Join(reloaded.PinnedProjects, ","), "/repo/a,/repo/b"; got != want {
		t.Fatalf("reloaded PinnedProjects = %q, want %q", got, want)
	}
	if got, want := strings.Join(reloaded.HiddenProjects, ","), "/repo/old"; got != want {
		t.Fatalf("reloaded HiddenProjects = %q, want %q", got, want)
	}
	if reloaded.ProjectSort != "manual" {
		t.Fatalf("reloaded ProjectSort = %q, want manual", reloaded.ProjectSort)
	}
	if got, want := strings.Join(reloaded.ProjectOrder, ","), "/repo/b,/repo/a"; got != want {
		t.Fatalf("reloaded ProjectOrder = %q, want %q", got, want)
	}

	reloaded.ProjectSort = "bogus"
	normalized, err := api.SaveSettings(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.ProjectSort != "recent" {
		t.Fatalf("invalid ProjectSort normalized to %q, want recent", normalized.ProjectSort)
	}
}

func TestSaveSettingsSendKey(t *testing.T) {
	dir := t.TempDir()
	h := &Host{
		opts:     Options{DataDir: dir, Push: func(Push) {}},
		settings: loadSettings(dir),
		lives:    map[string]*live{},
	}
	api := NewAPI(h)

	if h.settings.SendKey != "modEnter" {
		t.Fatalf("default SendKey = %q, want modEnter", h.settings.SendKey)
	}

	for _, key := range []string{"enter", "cmdEnter", "modEnter"} {
		s := h.getSettings()
		s.SendKey = key
		saved, err := api.SaveSettings(s)
		if err != nil {
			t.Fatalf("SaveSettings(%q): %v", key, err)
		}
		if saved.SendKey != key {
			t.Fatalf("saved SendKey = %q, want %q", saved.SendKey, key)
		}
		if reloaded := loadSettings(dir); reloaded.SendKey != key {
			t.Fatalf("reloaded SendKey = %q, want %q", reloaded.SendKey, key)
		}
	}

	s := h.getSettings()
	s.SendKey = "invalid"
	normalized, err := api.SaveSettings(s)
	if err != nil {
		t.Fatalf("SaveSettings(invalid): %v", err)
	}
	if normalized.SendKey != "modEnter" {
		t.Fatalf("invalid SendKey normalized to %q, want modEnter", normalized.SendKey)
	}
}

func TestCanonicalDirWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	volume := filepath.VolumeName(cwd)
	project := filepath.Join(cwd, "my-project")
	for _, tc := range []struct{ input, want string }{
		{volume, cwd},
		{volume + ".", cwd},
		{volume + "my-project", project},
		{volume + `..\my-project`, filepath.Join(filepath.Dir(cwd), "my-project")},
		{"my-project", project},
		{project[len(volume):], project},
		{filepath.ToSlash(project[len(volume):]), project},
		{project, project},
		{filepath.ToSlash(project), project},
		{volume + `\`, volume + `\`},
		{`\\server\share\my-project`, `\\server\share\my-project`},
		{`\\?\` + project, `\\?\` + project},
	} {
		if got, err := canonicalDir(tc.input); err != nil || got != tc.want {
			t.Errorf("canonicalDir(%q) = %q, %v; want %q", tc.input, got, err, tc.want)
		}
	}
	for _, input := range []string{volume, volume + "."} {
		listing, err := listDir(input)
		if err != nil || listing.Path != cwd {
			t.Errorf("listDir(%q) = %q, %v; want %q", input, listing.Path, err, cwd)
		}
	}
	if !canResumeSpaceSession(SpaceMemberState{AcpSessionID: "session", SessionCwd: volume + "."}, cwd) {
		t.Error("drive-relative session should resume in the same directory")
	}
	if canResumeSpaceSession(SpaceMemberState{AcpSessionID: "session", SessionCwd: volume + "."}, volume+`\`) {
		t.Error("drive-relative session must not resume at the drive root")
	}
}

func TestCanonicalDir(t *testing.T) {
	dir := t.TempDir()
	got, err := canonicalDir(dir)
	if err != nil {
		t.Fatalf("canonicalDir(%q): %v", dir, err)
	}
	if got != filepath.Clean(dir) {
		t.Fatalf("canonicalDir(%q) = %q, want %q", dir, got, filepath.Clean(dir))
	}
	// Surrounding whitespace, a trailing separator and "." segments are gone,
	// so two ways of naming one directory compare equal.
	got, err = canonicalDir("  " + dir + string(filepath.Separator) + ".  ")
	if err != nil || got != filepath.Clean(dir) {
		t.Fatalf("canonicalDir with noise = %q, %v", got, err)
	}
	if got, err := canonicalDir("   "); err != nil || got != "" {
		t.Fatalf("canonicalDir(empty) = %q, %v; want empty without error", got, err)
	}
	t.Chdir(dir)
	for _, input := range []string{".", "my-project", "missing/../my-project"} {
		want, err := filepath.Abs(input)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := canonicalDir(input); err != nil || got != want {
			t.Errorf("canonicalDir(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestListDirCanonicalizesCwd(t *testing.T) {
	dir := t.TempDir()
	listing, err := listDir("  " + dir + "  ")
	if err != nil {
		t.Fatalf("listDir(%q): %v", dir, err)
	}
	if listing.Path != filepath.Clean(dir) {
		t.Fatalf("listDir path = %q, want %q", listing.Path, filepath.Clean(dir))
	}
	abs, err := listDir(dir)
	if err != nil || !filepath.IsAbs(abs.Path) {
		t.Fatalf("listDir did not return an absolute path: %q, %v", abs.Path, err)
	}
}

func TestListDirRootsStayReachableAboveADrive(t *testing.T) {
	dir := t.TempDir()
	listing, err := listDir(dir)
	if err != nil {
		t.Fatalf("listDir(%q): %v", dir, err)
	}
	if len(listing.Roots) == 0 {
		t.Fatal("listDir returned no roots for the picker to go back to")
	}

	volume := filepath.VolumeName(listing.Path)
	want := "/"
	if volume != "" {
		want = volume + string(filepath.Separator)
	}
	if !slices.Contains(listing.Roots, want) {
		t.Fatalf("listDir roots = %v, want one of them to be %q", listing.Roots, want)
	}

	root, err := listDir(want)
	if err != nil {
		t.Fatalf("listDir(%q): %v", want, err)
	}
	if root.Parent != "" {
		t.Errorf("listDir(%q) parent = %q, want no parent above a volume root", want, root.Parent)
	}
	if !slices.Equal(root.Roots, listing.Roots) {
		t.Errorf("listDir(%q) roots = %v, want %v", want, root.Roots, listing.Roots)
	}
}

func TestPrependRecentDirNormalizesDedupsAndCaps(t *testing.T) {
	got := prependRecentDir([]string{"/a/", "", "/b", "/a"}, "  /c/  ")
	want := []string{"/c", "/a", "/b"}
	if !slices.Equal(got, want) {
		t.Fatalf("prependRecentDir = %v, want %v", got, want)
	}

	existing := make([]string, 0, maxRecentDirs+4)
	for i := 0; i < maxRecentDirs+4; i++ {
		existing = append(existing, fmt.Sprintf("/dir-%d", i))
	}
	capped := prependRecentDir(existing, "/newest")
	if len(capped) != maxRecentDirs {
		t.Fatalf("prependRecentDir kept %d dirs, want %d", len(capped), maxRecentDirs)
	}
	if capped[0] != "/newest" || capped[1] != "/dir-0" {
		t.Fatalf("prependRecentDir order = %v", capped[:2])
	}
}

func TestConnectUnboundAndMissingCwdDoNotPersistScratch(t *testing.T) {
	var openedCwds []string
	var mu sync.Mutex
	h, _, _ := newFakeSidecarHost(t, false, func(h *Host, method string, params map[string]any) any {
		if method == "open" {
			cwd, _ := params["cwd"].(string)
			mu.Lock()
			openedCwds = append(openedCwds, cwd)
			mu.Unlock()
			return map[string]any{"acpSessionId": "acp-1", "resumed": false, "configOptions": []any{}}
		}
		return map[string]any{}
	})

	// 1. Unbound conversation spawns in scratchDir without persisting scratch into Meta.Cwd or RecentDirs.
	unbound, err := h.create("codex", "")
	if err != nil {
		t.Fatalf("create unbound: %v", err)
	}
	if _, err := h.connect(context.Background(), unbound.ID); err != nil {
		t.Fatalf("connect unbound: %v", err)
	}
	gotUnbound, ok := h.store.meta(unbound.ID)
	if !ok {
		t.Fatal("unbound conversation missing")
	}
	if gotUnbound.Cwd != "" {
		t.Fatalf("unbound Meta.Cwd = %q, want empty", gotUnbound.Cwd)
	}
	if len(h.getSettings().RecentDirs) != 0 {
		t.Fatalf("RecentDirs polluted by unbound connect: %v", h.getSettings().RecentDirs)
	}

	// 2. Missing bound directory falls back to scratchDir at connect time without overwriting Meta.Cwd.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	h.store.create(Meta{ID: "missing-cwd", AgentID: "codex", AgentName: "Codex", Cwd: missingDir})
	if _, err := h.connect(context.Background(), "missing-cwd"); err != nil {
		t.Fatalf("connect missing cwd: %v", err)
	}
	gotMissing, ok := h.store.meta("missing-cwd")
	if !ok {
		t.Fatal("missing-cwd conversation missing")
	}
	if gotMissing.Cwd != missingDir {
		t.Fatalf("missing Meta.Cwd overwritten: got %q, want %q", gotMissing.Cwd, missingDir)
	}

	// 3. Non-canonical existing directory is still healed to its canonical path.
	realDir := t.TempDir()
	nonCanonical := realDir + string(filepath.Separator) + "."
	h.store.create(Meta{ID: "heal-cwd", AgentID: "codex", AgentName: "Codex", Cwd: nonCanonical})
	if _, err := h.connect(context.Background(), "heal-cwd"); err != nil {
		t.Fatalf("connect non-canonical cwd: %v", err)
	}
	gotHealed, ok := h.store.meta("heal-cwd")
	if !ok {
		t.Fatal("heal-cwd conversation missing")
	}
	wantHealed := filepath.Clean(realDir)
	if gotHealed.Cwd != wantHealed {
		t.Fatalf("non-canonical Meta.Cwd = %q, want %q", gotHealed.Cwd, wantHealed)
	}

	wantScratch := h.scratchDir()
	mu.Lock()
	defer mu.Unlock()
	if len(openedCwds) != 3 || openedCwds[0] != wantScratch || openedCwds[1] != wantScratch || openedCwds[2] != wantHealed {
		t.Fatalf("sidecar open cwds = %v, want [%q, %q, %q]", openedCwds, wantScratch, wantScratch, wantHealed)
	}
}

func TestScratchDirNeverPersistedOrRememberedAndHealedOnLoad(t *testing.T) {
	dir := t.TempDir()
	scratch := filepath.Join(dir, "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	realProject := t.TempDir()

	// Seed pre-existing polluted settings.json and index.json (from an older build).
	pollutedSettings := defaultSettings()
	pollutedSettings.RecentDirs = []string{scratch, realProject}
	pollutedSettings.PinnedProjects = []string{scratch, realProject}
	pollutedSettings.HiddenProjects = []string{scratch}
	pollutedSettings.ProjectOrder = []string{scratch, realProject}
	if err := saveSettings(dir, pollutedSettings); err != nil {
		t.Fatalf("saveSettings: %v", err)
	}
	indexJSON, err := json.Marshal([]Meta{
		{ID: "polluted-chat", Title: "Unbound", AgentID: "codex", AgentName: "Codex", Cwd: scratch, CreatedAt: 1, UpdatedAt: 1},
		{ID: "bound-chat", Title: "Bound", AgentID: "codex", AgentName: "Codex", Cwd: realProject, CreatedAt: 2, UpdatedAt: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), indexJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	h, err := New(Options{DataDir: dir, CacheDir: t.TempDir(), Push: func(Push) {}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(h.Close)

	// Loaded settings and persisted settings.json must strip scratch.
	wantProject := normalizeRecentDir(realProject)
	if got := h.getSettings().RecentDirs; !slices.Equal(got, []string{wantProject}) {
		t.Fatalf("loaded RecentDirs = %v, want [%q]", got, wantProject)
	}
	if got := h.getSettings().PinnedProjects; !slices.Equal(got, []string{wantProject}) {
		t.Fatalf("loaded PinnedProjects = %v, want [%q]", got, wantProject)
	}
	if got := h.getSettings().HiddenProjects; len(got) != 0 {
		t.Fatalf("loaded HiddenProjects = %v, want empty", got)
	}
	if got := h.getSettings().ProjectOrder; !slices.Equal(got, []string{wantProject}) {
		t.Fatalf("loaded ProjectOrder = %v, want [%q]", got, wantProject)
	}
	rawSettings, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSettings), scratch) {
		t.Fatalf("healed settings.json still contains scratch path: %s", string(rawSettings))
	}

	// Loaded index.json must heal polluted scratch Meta.Cwd back to unbound "".
	healedMeta, ok := h.store.meta("polluted-chat")
	if !ok || healedMeta.Cwd != "" {
		t.Fatalf("polluted-chat Meta.Cwd = %q (ok=%v), want empty", healedMeta.Cwd, ok)
	}
	boundMeta, ok := h.store.meta("bound-chat")
	if !ok || boundMeta.Cwd != realProject {
		t.Fatalf("bound-chat Meta.Cwd = %q (ok=%v), want %q", boundMeta.Cwd, ok, realProject)
	}

	// Bootstrap exposes scratchDir for frontend filtering.
	api := NewAPI(h)
	boot := api.Bootstrap()
	if boot.ScratchDir != internalScratchDir(dir) {
		t.Fatalf("Bootstrap.ScratchDir = %q, want %q", boot.ScratchDir, internalScratchDir(dir))
	}

	// Explicit create / rememberDir / rememberRecentDir / SaveSettings must all reject scratch pollution.
	h.presets = []preset{{ID: "codex", Name: "Codex", Command: "codex", Probe: "codex"}}
	created, err := h.create("codex", scratch)
	if err != nil {
		t.Fatalf("create with scratch cwd: %v", err)
	}
	if created.Cwd != "" {
		t.Fatalf("create with scratch cwd persisted %q, want empty", created.Cwd)
	}
	h.rememberDir(scratch, "codex")
	h.rememberRecentDir(scratch)
	if got := h.getSettings().RecentDirs; !slices.Equal(got, []string{wantProject}) {
		t.Fatalf("RecentDirs after remember(scratch) = %v, want [%q]", got, wantProject)
	}

	s := h.getSettings()
	s.RecentDirs = []string{scratch + string(filepath.Separator), realProject}
	s.PinnedProjects = []string{scratch}
	s.HiddenProjects = []string{scratch}
	s.ProjectOrder = []string{scratch, realProject}
	saved, err := api.SaveSettings(s)
	if err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if !slices.Equal(saved.RecentDirs, []string{wantProject}) || len(saved.PinnedProjects) != 0 || len(saved.HiddenProjects) != 0 || !slices.Equal(saved.ProjectOrder, []string{wantProject}) {
		t.Fatalf("SaveSettings retained scratch: recent=%v pinned=%v hidden=%v order=%v", saved.RecentDirs, saved.PinnedProjects, saved.HiddenProjects, saved.ProjectOrder)
	}
}
