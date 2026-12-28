package host

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
)

func TestChatModelDefaultsPersistAndStayScoped(t *testing.T) {
	h, api := newTestSpaceHost(t)
	settings := h.getSettings()
	settings.ChatModels = map[string]ChatModelPref{
		"claude-code": {ConfigID: "model", Value: "chat-model"},
		"codex":       {ConfigID: "session-model", Value: "other-model"},
	}
	if _, err := api.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	h.settings = loadSettings(h.opts.DataDir)
	chat, err := h.create("claude-code", "")
	if err != nil {
		t.Fatal(err)
	}
	if chat.ModelConfigID != "model" || chat.ModelValue != "chat-model" {
		t.Fatalf("new chat did not inherit saved default: %+v", chat)
	}
	other, err := h.create("codex", "")
	if err != nil || other.ModelValue != "other-model" {
		t.Fatalf("agent-specific default: %+v, %v", other, err)
	}
	sp := Space{LeaderMode: "agent", LeaderAgentID: "claude-code", MemberBotIDs: []string{"bot-lead"}}
	for _, actorID := range []string{spaceLeaderBotID, "bot-lead"} {
		actor, _, _, ok := h.resolveSpaceActor(sp, actorID)
		if !ok || actor.ModelValue != "" {
			t.Fatalf("chat default leaked into space actor: %+v", actor)
		}
	}
	for _, value := range []string{"", "bot-model"} {
		bot, err := h.createOpts("claude-code", "", false, func(m *Meta) {
			m.BotID = "bot-lead"
			m.ModelValue = value
		})
		if err != nil || bot.ModelValue != value {
			t.Fatalf("chat default leaked into bot: %+v, %v", bot, err)
		}
	}
	explicit, err := h.createOpts("claude-code", "", false, func(m *Meta) {
		m.ModelConfigID, m.ModelValue = "model", "explicit-model"
	})
	if err != nil || explicit.ModelValue != "explicit-model" {
		t.Fatalf("explicit model was overwritten: %+v, %v", explicit, err)
	}
	settings = h.getSettings()
	settings.ChatModels = map[string]ChatModelPref{"claude-code": {ConfigID: "model", Value: "new-default"}}
	if _, err := api.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	stored, _ := h.store.meta(chat.ID)
	if stored.ModelValue != "chat-model" {
		t.Fatal("changing defaults rewrote a historical chat")
	}
	h.store.flush()
	reopened, err := openStore(h.opts.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	stored, _ = reopened.meta(chat.ID)
	if stored.ModelValue != "chat-model" || loadSettings(h.opts.DataDir).ChatModels["claude-code"].Value != "new-default" {
		t.Fatal("restart did not preserve independent conversation and settings models")
	}
	settings.ChatModels = nil
	if _, err := api.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	cleared, err := h.create("claude-code", "")
	if err != nil || cleared.ModelValue != "" || len(loadSettings(h.opts.DataDir).ChatModels) != 0 {
		t.Fatalf("cleared default still applied: %+v, %v", cleared, err)
	}
}

func TestChatDefaultAppliedBeforePrompt(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.settings.CustomAgents = []CustomAgent{{ID: "model-test", Name: "Model Test", Command: bin}}
	h.settings.ChatModels = map[string]ChatModelPref{"model-test": {ConfigID: "model", Value: "selected-model"}}
	calls := captureSpacePrompts(t, h)
	m, err := h.create("model-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.send(context.Background(), m.ID, []Block{{"type": "text", "text": "hello"}}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("wanted open, setConfig, prompt; got %d calls", len(calls))
	}
	<-calls
	config := <-calls
	prompt := <-calls
	if config["configId"] != "model" || config["value"] != "selected-model" || prompt["blocks"] == nil {
		t.Fatalf("default not applied before prompt: config=%v prompt=%v", config, prompt)
	}
}

func TestConnectAppliesRestoredConfigOptions(t *testing.T) {
	modelOptions := func(current string) []any {
		return []any{
			map[string]any{
				"id": "model", "category": "model", "currentValue": current,
				"options": []any{
					map[string]any{"value": "default-model", "name": "Default"},
					map[string]any{"value": "selected-model", "name": "Selected"},
				},
			},
		}
	}
	freshOptions := func(model, thought string) []any {
		return []any{
			modelOptions(model)[0],
			map[string]any{
				"id": "reasoning_effort", "category": "thought_level", "currentValue": thought,
				"options": []any{
					map[string]any{"value": "low", "name": "Low"},
					map[string]any{"value": "high", "name": "High"},
				},
			},
		}
	}
	var setCalls []string
	var callsMu sync.Mutex
	h, _, _ := newFakeSidecarHost(t, false, func(h *Host, method string, params map[string]any) any {
		switch method {
		case "open":
			return map[string]any{
				"acpSessionId":  "acp-1",
				"resumed":       false,
				"configOptions": modelOptions("default-model"),
			}
		case "setConfig":
			configID, _ := params["configId"].(string)
			value, _ := params["value"].(string)
			callsMu.Lock()
			setCalls = append(setCalls, configID+"="+value)
			callsMu.Unlock()
			switch configID {
			case "model":
				return map[string]any{"configOptions": freshOptions(value, "low")}
			case "reasoning_effort":
				return map[string]any{"configOptions": freshOptions("selected-model", value)}
			}
		}
		return map[string]any{}
	})
	id := "c1"
	h.store.create(Meta{
		ID: id, AgentID: "codex", AgentName: "Codex", Cwd: t.TempDir(),
		ModelConfigID: "model", ModelValue: "selected-model",
		ThoughtConfigID: "", ThoughtValue: "high",
	})
	live, err := h.connect(context.Background(), id)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if got := currentConfigOptionValue("reasoning_effort", live.ConfigOptions); got != "high" {
		t.Fatalf("restored config options lost the thought level: %#v", live.ConfigOptions)
	}
	if got := currentConfigOptionValue("model", live.ConfigOptions); got != "selected-model" {
		t.Fatalf("restored config options lost the model: %#v", live.ConfigOptions)
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	if len(setCalls) != 2 || setCalls[0] != "model=selected-model" || setCalls[1] != "reasoning_effort=high" {
		t.Fatalf("unexpected restore calls: %v", setCalls)
	}
}

func TestConnectPreservesConfigUpdatesDuringOpen(t *testing.T) {
	initial := []any{
		map[string]any{"id": "model", "category": "model", "currentValue": "default-model"},
	}
	fresh := []any{
		map[string]any{"id": "model", "category": "model", "currentValue": "selected-model"},
		map[string]any{
			"id": "reasoning_effort", "category": "thought_level", "currentValue": "high",
			"options": []any{
				map[string]any{"value": "low", "name": "Low"},
				map[string]any{"value": "high", "name": "High"},
			},
		},
	}
	id := "c1"
	h, _, _ := newFakeSidecarHost(t, false, func(h *Host, method string, params map[string]any) any {
		switch method {
		case "open":
			return map[string]any{"acpSessionId": "acp-1", "resumed": false, "configOptions": initial}
		case "setConfig":
			// Simulate a config_option_update arriving while h.open() awaits the
			// restore setConfig response, which itself omits configOptions.
			h.agentEvents(id, []Event{{"type": "config_update", "configOptions": fresh}})
			return map[string]any{}
		}
		return map[string]any{}
	})
	h.store.create(Meta{
		ID: id, AgentID: "codex", AgentName: "Codex", Cwd: t.TempDir(),
		ModelConfigID: "model", ModelValue: "selected-model",
	})
	live, err := h.connect(context.Background(), id)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if got := currentConfigOptionValue("reasoning_effort", live.ConfigOptions); got != "high" {
		t.Fatalf("connect overwrote config_update received during open: %#v", live.ConfigOptions)
	}
}

func TestConfigSwitchApplied(t *testing.T) {
	opts := func(current any) []any {
		return []any{map[string]any{"id": "model", "currentValue": current}}
	}
	internal := &RPCError{Message: "Internal error: boom", Code: "internal_error"}

	cases := []struct {
		name      string
		err       error
		before    string
		requested string
		opts      []any
		want      bool
	}{
		{"applied before the error", internal, "old", "new", opts("new"), true},
		{"agent kept the old value", internal, "old", "new", opts("old"), false},
		{"already selected is not a switch", internal, "new", "new", opts("new"), false},
		{"other rpc code", &RPCError{Message: "Internal error", Code: "unknown"}, "old", "new", opts("new"), false},
		{"plain error", errors.New("Internal error"), "old", "new", opts("new"), false},
		{"empty requested value", internal, "old", "", opts(""), false},
		{"boolean option", internal, "false", "true", opts(true), true},
		{"numeric option", internal, "1", "3", opts(float64(3)), true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := configSwitchApplied(c.err, "model", c.before, c.requested, c.opts); got != c.want {
				t.Fatalf("configSwitchApplied() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestCurrentConfigOptionValueRendersScalars(t *testing.T) {
	opts := []any{
		map[string]any{"id": "model", "currentValue": "gpt-5"},
		map[string]any{"id": "thinking", "currentValue": true},
		map[string]any{"id": "budget", "currentValue": float64(3)},
		map[string]any{"id": "empty", "currentValue": nil},
	}
	for _, c := range []struct{ id, want string }{
		{"model", "gpt-5"},
		{"thinking", "true"},
		{"budget", "3"},
		{"empty", ""},
		{"missing", ""},
	} {
		if got := currentConfigOptionValue(c.id, opts); got != c.want {
			t.Fatalf("currentConfigOptionValue(%q) = %q, want %q", c.id, got, c.want)
		}
	}
}

func TestThoughtConfigHelpersAndExtractors(t *testing.T) {
	opts := []any{
		map[string]any{
			"id":           "model",
			"category":     "model",
			"currentValue": "claude-sonnet-4",
			"options": []any{
				map[string]any{
					"group": "anthropic",
					"name":  "Anthropic",
					"options": []any{
						map[string]any{"value": "claude-sonnet-4", "name": "Claude Sonnet 4"},
					},
				},
			},
		},
		map[string]any{
			"id":           "reasoning_effort",
			"category":     "thought_level",
			"currentValue": "medium",
			"options": []any{
				map[string]any{"value": "low", "name": "Low"},
				map[string]any{"value": "medium", "name": "Medium"},
				map[string]any{"value": "high", "name": "High"},
			},
		},
	}

	if !isThoughtConfigOption("reasoning_effort", opts) {
		t.Fatal("expected reasoning_effort to be detected as thought config option")
	}
	if isThoughtConfigOption("model", opts) {
		t.Fatal("model must not be detected as thought config option")
	}
	if got := resolveThoughtConfigID(opts, "thought_level"); got != "reasoning_effort" {
		t.Fatalf("resolveThoughtConfigID fallback = %q, want reasoning_effort", got)
	}
	if got := resolveThoughtConfigID(opts, ""); got != "reasoning_effort" {
		t.Fatalf("resolveThoughtConfigID empty pref = %q, want reasoning_effort", got)
	}

	mv, ml := extractModelFromConfigOptions(opts, "")
	if mv != "claude-sonnet-4" || ml != "Claude Sonnet 4 · Anthropic" {
		t.Fatalf("extractModelFromConfigOptions = (%q, %q), want (claude-sonnet-4, Claude Sonnet 4 · Anthropic)", mv, ml)
	}
	tv, tl := extractThoughtFromConfigOptions(opts, "high")
	if tv != "high" || tl != "High" {
		t.Fatalf("extractThoughtFromConfigOptions = (%q, %q), want (high, High)", tv, tl)
	}
}

func TestTerminalSettingsPersistAndNormalize(t *testing.T) {
	h, api := newTestSpaceHost(t)
	blinkOff := false
	s := h.getSettings()
	s.Terminal = TerminalSettings{
		FontFamily:  "  Cascadia Mono  ",
		FontSize:    14.26,
		LineHeight:  1.356,
		CursorStyle: "block",
		CursorBlink: &blinkOff,
		Scrollback:  12000,
		Shell:       "  /bin/zsh  ",
	}
	saved, err := api.SaveSettings(s)
	if err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if saved.Terminal.FontFamily != "Cascadia Mono" ||
		saved.Terminal.FontSize != 14.3 ||
		saved.Terminal.LineHeight != 1.36 ||
		saved.Terminal.CursorStyle != "block" ||
		saved.Terminal.CursorBlink == nil || *saved.Terminal.CursorBlink != false ||
		saved.Terminal.Scrollback != 12000 ||
		saved.Terminal.Shell != "/bin/zsh" {
		t.Fatalf("unexpected saved terminal settings: %+v", saved.Terminal)
	}

	reloaded := loadSettings(h.opts.DataDir)
	if reloaded.Terminal.FontFamily != "Cascadia Mono" ||
		reloaded.Terminal.FontSize != 14.3 ||
		reloaded.Terminal.CursorBlink == nil || *reloaded.Terminal.CursorBlink != false ||
		reloaded.Terminal.Shell != "/bin/zsh" {
		t.Fatalf("unexpected reloaded terminal settings: %+v", reloaded.Terminal)
	}

	// Verify out-of-range values are clamped, invalid cursorStyle is cleared, and quoted shell paths are unwrapped.
	s.Terminal = TerminalSettings{
		FontSize:    99,
		LineHeight:  3.5,
		CursorStyle: "invalid",
		Scrollback:  50,
		Shell:       ` "C:\Program Files\PowerShell\7\pwsh.exe" `,
	}
	clamped, err := api.SaveSettings(s)
	if err != nil {
		t.Fatalf("SaveSettings clamped: %v", err)
	}
	if clamped.Terminal.FontSize != 28 ||
		clamped.Terminal.LineHeight != 2.0 ||
		clamped.Terminal.CursorStyle != "" ||
		clamped.Terminal.Scrollback != 100 ||
		clamped.Terminal.Shell != `C:\Program Files\PowerShell\7\pwsh.exe` {
		t.Fatalf("unexpected clamped terminal settings: %+v", clamped.Terminal)
	}

	// Custom shell takes precedence in defaultShell().
	s.Terminal = TerminalSettings{Shell: "/custom/my-shell"}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings custom shell: %v", err)
	}
	sh, _ := h.defaultShell()
	if sh != "/custom/my-shell" {
		t.Fatalf("defaultShell() = %q, want /custom/my-shell", sh)
	}
}

func TestConnectKeepsUnboundCwdUnbound(t *testing.T) {
	h, _, _ := newFakeSidecarHost(t, false, func(h *Host, method string, params map[string]any) any {
		if method == "open" {
			return map[string]any{"acpSessionId": "acp-unbound", "resumed": false}
		}
		return map[string]any{}
	})
	id := "unbound"
	h.store.create(Meta{ID: id, AgentID: "codex", AgentName: "Codex", Cwd: ""})
	if _, err := h.connect(context.Background(), id); err != nil {
		t.Fatalf("connect: %v", err)
	}
	stored, ok := h.store.meta(id)
	if !ok {
		t.Fatal("conversation missing after connect")
	}
	if stored.Cwd != "" {
		t.Fatalf("connect persisted scratch fallback into Meta.Cwd: %q", stored.Cwd)
	}
}
