package host

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func newTestSpaceHost(t *testing.T) (*Host, *API) {
	t.Helper()
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.flush)
	spSt, err := openSpaceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(spSt.flush)
	t.Cleanup(spSt.closeAllRepos)
	s := loadSettings(dir)
	s.Bots = []Bot{
		{ID: "bot-lead", Name: "架构师", Description: "负责架构拆解与最终把关", AgentID: "claude-code", Enabled: true},
		{ID: "bot-fe", Name: "前端", Description: "负责 Vue 与样式开发", AgentID: "codex", Enabled: true},
		{ID: "bot-fe-pro", Name: "前端架构师", Description: "负责前端工程与性能优化", AgentID: "codex", Enabled: true},
		{ID: "bot-qa", Name: "测试", Description: "负责单测与回归验收", AgentID: "codex", Enabled: true},
	}
	h := &Host{
		store:         st,
		spaces:        spSt,
		opts:          Options{DataDir: dir, CacheDir: dir, Push: func(Push) {}},
		settings:      s,
		envLoaded:     true,
		env:           os.Environ(),
		presets:       []preset{{ID: "claude-code", Name: "Claude Code"}, {ID: "codex", Name: "Codex"}},
		lives:         map[string]*live{},
		spaceRuntimes: map[string]*spaceRuntime{},
	}
	t.Cleanup(func() {
		h.stopSpaceRuns()
		h.Close()
	})
	return h, NewAPI(h)
}

func spaceTestTranscript(t *testing.T, api *API, detail SpaceDetail) []Event {
	t.Helper()
	if len(detail.Items) == 0 {
		return detail.Events
	}
	var events []Event
	for _, item := range detail.Items {
		shard, err := api.GetSpaceShard(detail.Space.ID, detail.Session.ID, item.ItemID)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, shard.Events...)
	}
	return events
}

func captureSpacePrompts(t *testing.T, h *Host) chan map[string]any {
	t.Helper()
	reader, writer := io.Pipe()
	sc := &sidecarProc{
		stdin:   writer,
		pending: map[int64]chan rpcResponse{},
		dead:    make(chan struct{}),
	}
	prompts := make(chan map[string]any, 16)
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			var f frame
			if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
				continue
			}
			var params map[string]any
			_ = json.Unmarshal(f.Params, &params)
			prompts <- params
			sc.mu.Lock()
			ch := sc.pending[f.ID]
			delete(sc.pending, f.ID)
			sc.mu.Unlock()
			if ch != nil {
				ch <- rpcResponse{Result: json.RawMessage(`{}`)}
			}
		}
	}()
	h.scMu.Lock()
	h.sc = sc
	h.scMu.Unlock()
	t.Cleanup(func() {
		h.scMu.Lock()
		h.sc = nil
		h.scMu.Unlock()
		_ = writer.Close()
		_ = reader.Close()
	})
	return prompts
}

func TestSpaceFilesInitAndRosterAutoSync(t *testing.T) {
	h, api := newTestSpaceHost(t)

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "核心研发群",
		Description:  "推进 v2 新功能协作",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	files, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatalf("GetSpaceFiles: %v", err)
	}
	if !strings.Contains(files.Soul, "核心研发群") {
		t.Fatalf("SOUL.md missing space name: %s", files.Soul)
	}
	if !strings.Contains(files.Memory, "空间总记忆") {
		t.Fatalf("MEMORY.md missing default header: %s", files.Memory)
	}
	if !strings.Contains(files.Leader, "空间超管设定") || files.Leader != api.DefaultSpaceLeaderPrompt() {
		t.Fatalf("LEADER.md missing default template: %s", files.Leader)
	}
	if !strings.Contains(files.Roster, "架构师") || !strings.Contains(files.Roster, "Lead") || !strings.Contains(files.Roster, "前端") {
		t.Fatalf("ROSTER.md missing members: %s", files.Roster)
	}

	// User customizes SOUL.md, MEMORY.md, and LEADER.md
	if _, err := api.SaveSpaceFiles(sp.ID, "# 自定义群规\n严格 Code Review", "# 决策\n采用星型调度", "# 自定义超管\n直接推进，少问多干"); err != nil {
		t.Fatal(err)
	}

	// Update members + switch Lead -> ROSTER.md updates, SOUL.md / MEMORY.md / LEADER.md untouched!
	updated, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         "核心研发群",
		Description:  "推进 v2 新功能协作",
		LeadBotID:    "bot-qa",
		MemberBotIDs: []string{"bot-lead", "bot-qa"},
	})
	if err != nil {
		t.Fatalf("UpdateSpace: %v", err)
	}
	if updated.LeadBotID != "bot-qa" {
		t.Fatalf("expected lead bot-qa, got %s", updated.LeadBotID)
	}

	files2, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if files2.Soul != "# 自定义群规\n严格 Code Review" {
		t.Fatalf("SOUL.md was overwritten on member update: %q", files2.Soul)
	}
	if files2.Memory != "# 决策\n采用星型调度" {
		t.Fatalf("MEMORY.md was overwritten on member update: %q", files2.Memory)
	}
	if files2.Leader != "# 自定义超管\n直接推进，少问多干" {
		t.Fatalf("LEADER.md was overwritten on member update: %q", files2.Leader)
	}
	if strings.Contains(files2.Roster, "bot-fe") || !strings.Contains(files2.Roster, "测试") || !strings.Contains(files2.Roster, "Lead") {
		t.Fatalf("ROSTER.md did not reflect member/lead update:\n%s", files2.Roster)
	}

	// Notice event should have been appended to transcript
	detail, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	foundNotice := false
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "notice" {
			txt, _ := ev["text"].(string)
			if strings.Contains(txt, "加入 @测试") && strings.Contains(txt, "移除 @前端") && strings.Contains(txt, "Lead 切换为 @测试") {
				foundNotice = true
			}
		}
	}
	if !foundNotice {
		t.Fatalf("expected membership change notice in events: %+v", detail.Events)
	}

	// Saving updated Bot description via SaveSettings refreshes ROSTER.md
	s := h.getSettings()
	for i := range s.Bots {
		if s.Bots[i].ID == "bot-qa" {
			s.Bots[i].Description = "专注自动化端到端测试"
		}
	}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	files3, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files3.Roster, "专注自动化端到端测试") {
		t.Fatalf("ROSTER.md should sync after SaveSettings:\n%s", files3.Roster)
	}
}

func TestDedicatedLeaderConfigChangeDoesNotEmitMemberUpdateNotice(t *testing.T) {
	_, api := newTestSpaceHost(t)

	sp, err := api.CreateSpace(SpaceInput{
		Name:             "产品协作群",
		LeaderMode:       "agent",
		LeaderName:       "产品经理",
		LeaderAgentID:    "claude-code",
		LeaderModelValue: "claude-sonnet",
		MemberBotIDs:     []string{"bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	if _, err := api.OpenSpace(sp.ID, ""); err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}

	// Changing the dedicated leader's underlying agent / model / thought / name
	// should NOT emit a "成员更新：Lead 切换为 ..." notice.
	if _, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:                  "产品协作群",
		LeaderMode:            "agent",
		LeaderName:            "产品经理",
		LeaderAgentID:         "codex",
		LeaderModelConfigID:   "model",
		LeaderModelValue:      "o3",
		LeaderThoughtConfigID: "thought",
		LeaderThoughtValue:    "high",
		MemberBotIDs:          []string{"bot-fe"},
	}); err != nil {
		t.Fatalf("UpdateSpace leader model/agent: %v", err)
	}

	detail, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatalf("OpenSpace after update: %v", err)
	}
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "notice" {
			t.Fatalf("did not expect member update notice when changing dedicated leader model/agent, got: %+v", ev)
		}
	}

	// Switching leaderMode from dedicated agent to a member bot SHOULD still emit the notice.
	if _, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         "产品协作群",
		LeaderMode:   "bot",
		LeadBotID:    "bot-fe",
		MemberBotIDs: []string{"bot-fe"},
	}); err != nil {
		t.Fatalf("UpdateSpace switch to bot leader: %v", err)
	}
	detail2, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatalf("OpenSpace after mode switch: %v", err)
	}
	foundNotice := false
	for _, ev := range spaceTestTranscript(t, api, detail2) {
		if ev["type"] == "notice" {
			if txt, _ := ev["text"].(string); strings.Contains(txt, "Lead 切换为 @前端") {
				foundNotice = true
			}
		}
	}
	if !foundNotice {
		t.Fatalf("expected Lead switch notice when switching leaderMode to bot, got: %+v", detail2.Events)
	}
}

func TestParseSpaceMentions(t *testing.T) {
	bots := []Bot{
		{ID: "bot-fe", Name: "前端"},
		{ID: "bot-fe-pro", Name: "前端架构师"},
		{ID: "bot-qa", Name: "QA"},
	}

	// Longest name wins over shorter prefix
	got := parseSpaceMentions("请 @前端架构师 和 @QA 看一下这个问题，联系 dev@qa.com 忽略", bots)
	if len(got) != 2 || got[0].BotID != "bot-fe-pro" || got[1].BotID != "bot-qa" {
		t.Fatalf("unexpected mentions: %+v", got)
	}

	// Shorter name still works when matched cleanly
	got2 := parseSpaceMentions("@前端 改下样式", bots)
	if len(got2) != 1 || got2[0].BotID != "bot-fe" {
		t.Fatalf("unexpected mentions2: %+v", got2)
	}

	// No mentions -> nil
	if got3 := parseSpaceMentions("大家觉得这个方案怎么样？", bots); len(got3) != 0 {
		t.Fatalf("expected no mentions, got %+v", got3)
	}
}

func TestLowerSpaceTextOffsets(t *testing.T) {
	for _, text := range []string{
		"@超管 请看",
		"Ⱥİ mixed CASE @超管",
		"坏字节 \xff @超管",
	} {
		lower, offsets := lowerSpaceText(text)
		if want := strings.ToLower(text); lower != want {
			t.Fatalf("lowerSpaceText(%q) = %q, want %q", text, lower, want)
		}
		if len(offsets) != len(lower)+1 {
			t.Fatalf("lowerSpaceText(%q) returned %d offsets for %d lower bytes", text, len(offsets), len(lower))
		}
		for i, off := range offsets {
			if off < 0 || off > len(text) || (off < len(text) && !utf8.RuneStart(text[off])) {
				t.Fatalf("lowerSpaceText(%q) offset %d = %d is not a rune start in the original text", text, i, off)
			}
		}
	}
}

func TestParseAndStripSpaceDispatches(t *testing.T) {
	sp := Space{
		ID:           "sp-1",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe", "bot-qa"},
	}
	bots := []Bot{
		{ID: "bot-lead", Name: "架构师"},
		{ID: "bot-fe", Name: "前端"},
		{ID: "bot-qa", Name: "测试"},
	}

	reply := "我来拆分一下任务，分别交给前端和测试处理。\n\n<dispatch>\n```json\n[\n  {\"to\": \"bot-fe\", \"task\": \"实现导航切换\"},\n  {\"to\": \"测试\", \"task\": \"补充回归测试\"},\n  {\"to\": \"bot-lead\", \"task\": \"不应该派给自己\"},\n  {\"to\": \"不存在的成员\", \"task\": \"目标无效应被记录\"}\n]\n```\n</dispatch>"
	dispatches, diag := parseSpaceDispatches(reply, sp, bots)
	if len(dispatches) != 2 {
		t.Fatalf("expected 2 valid dispatches, got %+v", dispatches)
	}
	if dispatches[0].To != "bot-fe" || dispatches[1].To != "bot-qa" {
		t.Fatalf("unexpected dispatch targets: %+v", dispatches)
	}
	if diag.blocks != 1 || len(diag.invalidTargets) != 1 || diag.invalidTargets[0] != "不存在的成员" {
		t.Fatalf("unexpected dispatch diag: %+v", diag)
	}
	cleaned := stripSpaceDispatchBlocks(reply)
	if strings.Contains(cleaned, "<dispatch>") || !strings.Contains(cleaned, "我来拆分一下任务") {
		t.Fatalf("stripSpaceDispatchBlocks unexpected result: %q", cleaned)
	}
}

func TestParseSpaceDispatchesWithoutClosingTag(t *testing.T) {
	sp := Space{
		ID:           "sp-1",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	}
	bots := []Bot{
		{ID: "bot-lead", Name: "架构师"},
		{ID: "bot-fe", Name: "前端"},
	}

	tests := []struct {
		name  string
		reply string
	}{
		{
			name:  "array payload",
			reply: "派发任务\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"修改样式\"}]",
		},
		{
			name:  "single object payload",
			reply: "派发任务\n<dispatch>\n{\"to\": \"bot-fe\", \"task\": \"修改样式\"}",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dispatches, diag := parseSpaceDispatches(tt.reply, sp, bots)
			if len(dispatches) != 1 || dispatches[0].To != "bot-fe" || dispatches[0].Task != "修改样式" {
				t.Fatalf("expected recovered dispatch, got %+v", dispatches)
			}
			if diag.blocks != 1 || diag.unclosedBlocks != 1 || diag.malformedBlocks != 0 {
				t.Fatalf("unexpected dispatch diag: %+v", diag)
			}
			cleaned := stripSpaceDispatchBlocks(tt.reply)
			if strings.Contains(cleaned, "<dispatch>") || !strings.Contains(cleaned, "派发任务") {
				t.Fatalf("stripSpaceDispatchBlocks unexpected result: %q", cleaned)
			}
		})
	}
}

func TestParseSpaceDispatchesMalformedWithoutClosingTag(t *testing.T) {
	sp := Space{
		ID:           "sp-1",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	}
	bots := []Bot{
		{ID: "bot-lead", Name: "架构师"},
		{ID: "bot-fe", Name: "前端"},
	}
	reply := "派发任务\n<dispatch>\n[{\"to\": \"前端\", \"task\":"

	dispatches, diag := parseSpaceDispatches(reply, sp, bots)
	if len(dispatches) != 0 {
		t.Fatalf("expected no dispatches from malformed payload, got %+v", dispatches)
	}
	if diag.blocks != 1 || diag.unclosedBlocks != 1 || diag.malformedBlocks != 1 {
		t.Fatalf("unexpected dispatch diag: %+v", diag)
	}
	if cleaned := stripSpaceDispatchBlocks(reply); strings.Contains(cleaned, "<dispatch>") {
		t.Fatalf("stripSpaceDispatchBlocks left malformed block: %q", cleaned)
	}
}

func TestParseSpaceDispatchesIgnoresProseMention(t *testing.T) {
	sp := Space{
		ID:           "sp-1",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	}
	bots := []Bot{
		{ID: "bot-lead", Name: "架构师"},
		{ID: "bot-fe", Name: "前端"},
	}

	t.Run("mention without payload", func(t *testing.T) {
		reply := "需求还不明确，先不输出 `<dispatch>`。\n@你 请确认：1. 风格 A  2. 风格 B"
		dispatches, diag := parseSpaceDispatches(reply, sp, bots)
		if len(dispatches) != 0 {
			t.Fatalf("expected no dispatches, got %+v", dispatches)
		}
		if diag.blocks != 0 || diag.unclosedBlocks != 0 || diag.malformedBlocks != 0 {
			t.Fatalf("unexpected dispatch diag: %+v", diag)
		}
		if cleaned := stripSpaceDispatchBlocks(reply); cleaned != reply {
			t.Fatalf("stripSpaceDispatchBlocks dropped prose: %q", cleaned)
		}
	})

	t.Run("mention before a real block", func(t *testing.T) {
		reply := "先不输出 `<dispatch>`，等确认后再派发。\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"修改样式\"}]\n</dispatch>"
		dispatches, diag := parseSpaceDispatches(reply, sp, bots)
		if len(dispatches) != 1 || dispatches[0].To != "bot-fe" {
			t.Fatalf("expected one dispatch, got %+v", dispatches)
		}
		if diag.blocks != 1 || diag.unclosedBlocks != 0 || diag.malformedBlocks != 0 {
			t.Fatalf("unexpected dispatch diag: %+v", diag)
		}
		cleaned := stripSpaceDispatchBlocks(reply)
		if !strings.Contains(cleaned, "先不输出 `<dispatch>`，等确认后再派发。") {
			t.Fatalf("stripSpaceDispatchBlocks dropped prose: %q", cleaned)
		}
		if strings.Contains(cleaned, "修改样式") {
			t.Fatalf("stripSpaceDispatchBlocks left the real block: %q", cleaned)
		}
	})
}

func TestSpaceDispatchEdgeCases(t *testing.T) {
	sp := Space{
		ID:           "sp-1",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	}
	bots := []Bot{
		{ID: "bot-lead", Name: "架构师"},
		{ID: "bot-fe", Name: "前端"},
	}

	cases := []struct {
		name          string
		reply         string
		wantTasks     []string
		wantBlocks    int
		wantUnclosed  int
		wantMalformed int
		wantCleaned   string
	}{
		{
			name:        "literal open tag inside task JSON",
			reply:       "派发\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"参考 <dispatch> 协议\"}]\n</dispatch>",
			wantTasks:   []string{"参考 <dispatch> 协议"},
			wantBlocks:  1,
			wantCleaned: "派发",
		},
		{
			name:        "literal close tag inside task JSON",
			reply:       "<dispatch>\n[{\"to\": \"前端\", \"task\": \"先写 </dispatch> 再继续\"}]\n</dispatch>",
			wantTasks:   []string{"先写 </dispatch> 再继续"},
			wantBlocks:  1,
			wantCleaned: "",
		},
		{
			name:         "valid JSON followed by prose, missing close",
			reply:        "派发\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n以上是本次派发，等大家确认。",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发\n以上是本次派发，等大家确认。",
		},
		{
			name:         "back-to-back unclosed blocks",
			reply:        "<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"B\"}]",
			wantTasks:    []string{"A", "B"},
			wantBlocks:   2,
			wantUnclosed: 2,
			wantCleaned:  "",
		},
		{
			name:         "unclosed fenced block followed by prose",
			reply:        "派发\n<dispatch>\n```json\n[{\"to\": \"前端\", \"task\": \"A\"}]\n```\n以上是本次派发。",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发\n以上是本次派发。",
		},
		{
			name:        "JSON-looking prose mention before a real block",
			reply:       "先不输出 <dispatch>{\"to\":\"xxx\"}，等确认。\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"B\"}]\n</dispatch>",
			wantTasks:   []string{"B"},
			wantBlocks:  1,
			wantCleaned: "先不输出 <dispatch>{\"to\":\"xxx\"}，等确认。",
		},
		{
			name:        "inline JSON example followed by prose stays prose",
			reply:       "不要输出 <dispatch>{\"to\":\"前端\",\"task\":\"示例\"} 而是直接回复",
			wantCleaned: "不要输出 <dispatch>{\"to\":\"前端\",\"task\":\"示例\"} 而是直接回复",
		},
		{
			name:         "inline unclosed JSON with nothing after is recovered",
			reply:        "现在派发：<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "现在派发：",
		},
		{
			name:         "indented unclosed block followed by prose",
			reply:        "派发\n  <dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n以上。",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发\n  以上。",
		},
		{
			name:          "extra content inside a closed block is malformed",
			reply:         "派发\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n备注\n</dispatch>\n完成",
			wantBlocks:    1,
			wantMalformed: 1,
			wantCleaned:   "派发\n\n完成",
		},
		{
			name:        "inline truncated block stays prose",
			reply:       "不要输出 <dispatch>{\"to\": \"前端\", \"task\": \"示例\" 而是直接回复",
			wantCleaned: "不要输出 <dispatch>{\"to\": \"前端\", \"task\": \"示例\" 而是直接回复",
		},
		{
			name:         "inline unclosed JSON with ideographic space only after",
			reply:        "派发：<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]\u3000",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发：",
		},
		{
			name:         "inline unclosed JSON with no-break space only after",
			reply:        "派发：<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]\u00a0",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发：",
		},
		{
			name:        "ideographic space before closing tag",
			reply:       "<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\u3000</dispatch>",
			wantTasks:   []string{"A"},
			wantBlocks:  1,
			wantCleaned: "",
		},
		{
			name:         "ideographic-space indented block followed by prose",
			reply:        "派发\n\u3000<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n以上。",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发\n\u3000以上。",
		},
		{
			name:        "uppercase tags",
			reply:       "<DISPATCH>[{\"to\": \"前端\", \"task\": \"A\"}]</DISPATCH>",
			wantTasks:   []string{"A"},
			wantBlocks:  1,
			wantCleaned: "",
		},
		{
			name:        "escaped quotes and braces in task JSON",
			reply:       "<dispatch>\n[{\"to\": \"前端\", \"task\": \"说 \\\"好\\\" 并且 {ok}\"}]\n</dispatch>",
			wantTasks:   []string{"说 \"好\" 并且 {ok}"},
			wantBlocks:  1,
			wantCleaned: "",
		},
		{
			name:          "malformed closed block",
			reply:         "派发\n<dispatch>oops</dispatch>\n完成",
			wantBlocks:    1,
			wantMalformed: 1,
			wantCleaned:   "派发\n\n完成",
		},
		{
			name:          "empty block",
			reply:         "<dispatch></dispatch>",
			wantBlocks:    1,
			wantMalformed: 1,
			wantCleaned:   "",
		},
		{
			name:        "two closed blocks",
			reply:       "<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]</dispatch>\n<dispatch>[{\"to\": \"前端\", \"task\": \"B\"}]</dispatch>",
			wantTasks:   []string{"A", "B"},
			wantBlocks:  2,
			wantCleaned: "",
		},
		{
			name:        "closed block with trailing prose mention",
			reply:       "<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]</dispatch>\n之后不要再输出 <dispatch>。",
			wantTasks:   []string{"A"},
			wantBlocks:  1,
			wantCleaned: "之后不要再输出 <dispatch>。",
		},
		{
			name:         "qoder drifted xml closing tags after unclosed block",
			reply:        "按设计稿落地。\n\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n</parameter>\n</function>\n</tool_call>",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "按设计稿落地。",
		},
		{
			name:         "partial drifted xml closing tags with fence",
			reply:        "派发\n<dispatch>\n```json\n[{\"to\": \"前端\", \"task\": \"A\"}]\n```\n</PARAMETER>\n</FUNCTION>\n",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发",
		},
		{
			name:         "inline unclosed block with drifted xml closing tags at eof",
			reply:        "派发：<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]</parameter></function></tool_call>",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发：",
		},
		{
			name:        "inline drifted xml example followed by prose stays prose",
			reply:       "不要输出 <dispatch>{\"to\":\"前端\",\"task\":\"示例\"}</tool_call> 而是直接回复",
			wantCleaned: "不要输出 <dispatch>{\"to\":\"前端\",\"task\":\"示例\"}</tool_call> 而是直接回复",
		},
		{
			name:         "back-to-back unclosed blocks with drifted xml closing tags",
			reply:        "<dispatch>[{\"to\": \"前端\", \"task\": \"A\"}]\n</parameter>\n</function>\n<dispatch>[{\"to\": \"前端\", \"task\": \"B\"}]\n</tool_call>",
			wantTasks:    []string{"A", "B"},
			wantBlocks:   2,
			wantUnclosed: 2,
			wantCleaned:  "",
		},
		{
			name:         "ordinary html closing tag after unclosed block is preserved as prose",
			reply:        "派发\n<dispatch>\n[{\"to\": \"前端\", \"task\": \"A\"}]\n</div>",
			wantTasks:    []string{"A"},
			wantBlocks:   1,
			wantUnclosed: 1,
			wantCleaned:  "派发\n</div>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dispatches, diag := parseSpaceDispatches(tc.reply, sp, bots)
			gotTasks := make([]string, 0, len(dispatches))
			for _, d := range dispatches {
				if d.To != "bot-fe" {
					t.Fatalf("unexpected dispatch target: %+v", dispatches)
				}
				gotTasks = append(gotTasks, d.Task)
			}
			if strings.Join(gotTasks, "|") != strings.Join(tc.wantTasks, "|") {
				t.Fatalf("tasks = %q, want %q", gotTasks, tc.wantTasks)
			}
			if diag.blocks != tc.wantBlocks || diag.unclosedBlocks != tc.wantUnclosed || diag.malformedBlocks != tc.wantMalformed {
				t.Fatalf("diag = {blocks:%d unclosed:%d malformed:%d}, want {%d %d %d}",
					diag.blocks, diag.unclosedBlocks, diag.malformedBlocks, tc.wantBlocks, tc.wantUnclosed, tc.wantMalformed)
			}
			cleaned := stripSpaceDispatchBlocks(tc.reply)
			if cleaned != tc.wantCleaned {
				t.Fatalf("cleaned = %q, want %q", cleaned, tc.wantCleaned)
			}
		})
	}
}

func TestLazyHashContextSyncInSpacePrompt(t *testing.T) {
	sp := Space{ID: "sp-1", Name: "研发群", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead", "bot-fe"}}
	lead := Bot{ID: "bot-lead", Name: "架构师"}
	worker := Bot{ID: "bot-fe", Name: "前端"}
	sf := SpaceFiles{
		SpaceID:    "sp-1",
		Dir:        "/tmp/spaces/sp-1",
		Soul:       "# 群规 v1",
		Memory:     "# 记忆 v1",
		Roster:     "# 花名册 v1",
		Leader:     defaultSpaceLeaderPrompt,
		SoulPath:   "/tmp/spaces/sp-1/SOUL.md",
		MemoryPath: "/tmp/spaces/sp-1/MEMORY.md",
		LeaderPath: "/tmp/spaces/sp-1/LEADER.md",
	}
	ssf := SpaceSessionFiles{
		SpaceID:      "sp-1",
		SessionID:    "ss-1",
		Dir:          "/tmp/spaces/sp-1/sessions/ss-1",
		WorkspaceDir: "/tmp/spaces/sp-1/sessions/ss-1/workspace",
		Memory:       "# 会话记忆 v1",
		MemoryPath:   "/tmp/spaces/sp-1/sessions/ss-1/MEMORY.md",
	}
	bf := BotFiles{
		BotID:      "bot-lead",
		Soul:       "# 个人 SOUL",
		Memory:     "# 个人 MEMORY",
		MemoryPath: "/tmp/bots/bot-lead/MEMORY.md",
	}
	h1 := computeSpacePromptHashes(sp, sf, ssf, bf, true, false)

	// 1. Fresh session gets full <space-context> including editable LEADER.md, Space MEMORY.md, Session MEMORY.md and protocol guardrails
	p1 := buildSpaceMemberPrompt(sp, lead, sf, ssf, bf, SpaceMemberState{}, h1, true, "", "lead", "开始规划")
	if !strings.Contains(p1, "<space-context>") || !strings.Contains(p1, "# 群规 v1") || !strings.Contains(p1, "<dispatch>") {
		t.Fatalf("fresh prompt missing full context:\n%s", p1)
	}
	if !strings.Contains(p1, "协作空间总记忆 (Space MEMORY.md") || !strings.Contains(p1, "# 记忆 v1") {
		t.Fatalf("fresh prompt missing space summary memory:\n%s", p1)
	}
	if !strings.Contains(p1, "当前会话记忆 (Session MEMORY.md") || !strings.Contains(p1, "# 会话记忆 v1") {
		t.Fatalf("fresh prompt missing session memory:\n%s", p1)
	}
	if !strings.Contains(p1, "超管设定与调度策略 (Space LEADER.md)") || !strings.Contains(p1, "严禁替用户做决定") {
		t.Fatalf("fresh leader prompt missing default LEADER.md content:\n%s", p1)
	}

	// Non-leader worker must NOT receive LEADER.md
	hw := computeSpacePromptHashes(sp, sf, ssf, bf, false, false)
	if hw.leaderHash != "" {
		t.Fatalf("worker should not hash LEADER.md, got %q", hw.leaderHash)
	}
	pw := buildSpaceMemberPrompt(sp, worker, sf, ssf, bf, SpaceMemberState{}, hw, true, "", "dispatch", "实现页面")
	if strings.Contains(pw, "Space LEADER.md") || strings.Contains(pw, "严禁替用户做决定") {
		t.Fatalf("worker prompt should not include LEADER.md:\n%s", pw)
	}

	// 2. Resumed session with unchanged hashes gets NO context re-injection
	ms := SpaceMemberState{
		BotID:             "bot-lead",
		SoulHash:          h1.soulHash,
		MemoryHash:        h1.memoryHash,
		SessionMemoryHash: h1.sessionMemoryHash,
		RosterHash:        h1.rosterHash,
		LeaderHash:        h1.leaderHash,
		BotFilesHash:      h1.botFilesHash,
		RulesHash:         h1.rulesHash,
	}
	p2 := buildSpaceMemberPrompt(sp, lead, sf, ssf, bf, ms, h1, false, "[用户]: 补充需求", "lead", "下一步怎么做")
	if strings.Contains(p2, "<space-context>") || strings.Contains(p2, "<space-context-update>") {
		t.Fatalf("unchanged resumed prompt should not re-inject files:\n%s", p2)
	}
	if !strings.Contains(p2, "<space-recent-messages>") || !strings.Contains(p2, "下一步怎么做") {
		t.Fatalf("resumed prompt missing delta/instruction:\n%s", p2)
	}
	// Per-turn lead prefix should not hardcode subjective decision rules that override LEADER.md
	if strings.Contains(p2, "严禁替用户做决定") {
		t.Fatalf("resumed lead trigger prefix should defer to LEADER.md instead of hardcoding subjective rules:\n%s", p2)
	}

	// 3. Resumed session after ROSTER.md changed injects ONLY ROSTER.md
	sf2 := sf
	sf2.Roster = "# 花名册 v2（新加入测试）"
	h2 := computeSpacePromptHashes(sp, sf2, ssf, bf, true, false)
	p3 := buildSpaceMemberPrompt(sp, lead, sf2, ssf, bf, ms, h2, false, "", "lead", "安排测试")
	if !strings.Contains(p3, "<space-context-update>") || !strings.Contains(p3, "新加入测试") {
		t.Fatalf("changed roster should be lazily injected:\n%s", p3)
	}
	if strings.Contains(p3, "# 群规 v1") || strings.Contains(p3, "# 记忆 v1") || strings.Contains(p3, "# 会话记忆 v1") || strings.Contains(p3, "Space LEADER.md") {
		t.Fatalf("unchanged SOUL/MEMORY/SESSION_MEMORY/LEADER should not be injected:\n%s", p3)
	}

	// 3b. Resumed session after Session MEMORY.md changed injects ONLY Session MEMORY.md
	ssf2 := ssf
	ssf2.Memory = "# 会话记忆 v2\n已完成首页布局"
	hSessMem := computeSpacePromptHashes(sp, sf, ssf2, bf, true, false)
	pSessMem := buildSpaceMemberPrompt(sp, lead, sf, ssf2, bf, ms, hSessMem, false, "", "lead", "继续推进")
	if !strings.Contains(pSessMem, "当前会话记忆已更新 (Session MEMORY.md)") || !strings.Contains(pSessMem, "已完成首页布局") {
		t.Fatalf("changed Session MEMORY.md should be lazily injected:\n%s", pSessMem)
	}
	if strings.Contains(pSessMem, "# 记忆 v1") || strings.Contains(pSessMem, "# 群规 v1") {
		t.Fatalf("unchanged Space MEMORY/SOUL should not be injected alongside Session MEMORY update:\n%s", pSessMem)
	}

	// 4. Resumed session after LEADER.md changed injects ONLY LEADER.md
	sf3 := sf
	sf3.Leader = "# 全自动执行超管\n允许自主决策并直接推进。"
	h3 := computeSpacePromptHashes(sp, sf3, ssf, bf, true, false)
	pLeaderUpdate := buildSpaceMemberPrompt(sp, lead, sf3, ssf, bf, ms, h3, false, "", "lead", "开始重构")
	if !strings.Contains(pLeaderUpdate, "超管设定与调度策略已更新") || !strings.Contains(pLeaderUpdate, "全自动执行超管") {
		t.Fatalf("changed LEADER.md should be lazily injected:\n%s", pLeaderUpdate)
	}
	if strings.Contains(pLeaderUpdate, "# 群规 v1") || strings.Contains(pLeaderUpdate, "# 花名册 v1") {
		t.Fatalf("unchanged SOUL/ROSTER should not be injected alongside LEADER.md update:\n%s", pLeaderUpdate)
	}

	// 5. Clearing LEADER.md on a resumed session notifies the leader instead of silently falling back
	sfCleared := sf
	sfCleared.Leader = ""
	hCleared := computeSpacePromptHashes(sp, sfCleared, ssf, bf, true, false)
	pCleared := buildSpaceMemberPrompt(sp, lead, sfCleared, ssf, bf, ms, hCleared, false, "", "lead", "继续")
	if !strings.Contains(pCleared, "超管设定与调度策略已更新") || !strings.Contains(pCleared, "已清空") {
		t.Fatalf("cleared LEADER.md should notify resumed leader:\n%s", pCleared)
	}

	// 6. Resumed session whose stored RulesHash is stale (e.g. sessions created
	// before the rules existed) re-receives the protocol rules via lazy sync
	msStale := ms
	msStale.RulesHash = ""
	p4 := buildSpaceMemberPrompt(sp, lead, sf, ssf, bf, msStale, h1, false, "", "lead", "安排测试")
	if !strings.Contains(p4, "协作与记忆规则已更新") || !strings.Contains(p4, "严禁向自己派发") {
		t.Fatalf("stale rules hash should re-inject protocol rules:\n%s", p4)
	}
}

func TestSpaceCreateWithCustomLeaderPrompt(t *testing.T) {
	_, api := newTestSpaceHost(t)

	custom := "# 主编超管\n严格把控文风，直接分配写作与校对。"
	sp, err := api.CreateSpace(SpaceInput{
		Name:          "内容创作群",
		LeaderMode:    "agent",
		LeaderName:    "主编",
		LeaderAgentID: "claude-code",
		MemberBotIDs:  []string{"bot-fe"},
		LeaderPrompt:  &custom,
	})
	if err != nil {
		t.Fatalf("CreateSpace with custom leaderPrompt: %v", err)
	}
	files, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatalf("GetSpaceFiles: %v", err)
	}
	if files.Leader != custom {
		t.Fatalf("expected custom LEADER.md %q, got %q", custom, files.Leader)
	}

	// SetSpaceCwd leaves LeaderPrompt nil, so LEADER.md must stay untouched.
	projectDir := t.TempDir()
	if _, err := api.SetSpaceCwd(sp.ID, projectDir); err != nil {
		t.Fatalf("SetSpaceCwd: %v", err)
	}
	filesAfterCwd, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatalf("GetSpaceFiles after SetSpaceCwd: %v", err)
	}
	if filesAfterCwd.Leader != custom {
		t.Fatalf("SetSpaceCwd overwrote LEADER.md: got %q want %q", filesAfterCwd.Leader, custom)
	}

	// Explicit empty LeaderPrompt on CreateSpace must be respected (not reverted to default).
	empty := ""
	spEmpty, err := api.CreateSpace(SpaceInput{
		Name:          "极简超管群",
		LeaderMode:    "agent",
		LeaderName:    "超管",
		LeaderAgentID: "claude-code",
		LeaderPrompt:  &empty,
	})
	if err != nil {
		t.Fatalf("CreateSpace with empty leaderPrompt: %v", err)
	}
	emptyFiles, err := api.GetSpaceFiles(spEmpty.ID)
	if err != nil {
		t.Fatalf("GetSpaceFiles empty: %v", err)
	}
	if emptyFiles.Leader != "" {
		t.Fatalf("expected empty LEADER.md to be preserved, got %q", emptyFiles.Leader)
	}
}

func TestCompactSpaceEventIsolatesConcurrentRuns(t *testing.T) {
	var ev []Event
	ev = compactSpaceEvent(ev, Event{"type": "message_delta", "runId": "r1", "text": "hello ", "seq": int64(1)})
	ev = compactSpaceEvent(ev, Event{"type": "message_delta", "runId": "r2", "text": "world ", "seq": int64(2)})
	ev = compactSpaceEvent(ev, Event{"type": "message_delta", "runId": "r2", "text": "!", "seq": int64(3)})
	ev = compactSpaceEvent(ev, Event{"type": "message_delta", "runId": "r1", "text": "there", "seq": int64(4)})

	if len(ev) != 3 {
		t.Fatalf("expected 3 events (r1, r2-merged, r1), got %d: %+v", len(ev), ev)
	}
	if ev[0]["runId"] != "r1" || ev[0]["text"] != "hello " {
		t.Fatalf("unexpected ev[0]: %+v", ev[0])
	}
	if ev[1]["runId"] != "r2" || ev[1]["text"] != "world !" {
		t.Fatalf("unexpected ev[1]: %+v", ev[1])
	}
	if ev[2]["runId"] != "r1" || ev[2]["text"] != "there" {
		t.Fatalf("unexpected ev[2]: %+v", ev[2])
	}
}

func TestSpaceDedicatedLeaderAgentMode(t *testing.T) {
	_, api := newTestSpaceHost(t)

	// Create a space with a dedicated Leader Agent (even with 0 bots or with worker bots)
	sp, err := api.CreateSpace(SpaceInput{
		Name:          "架构攻坚空间",
		LeaderMode:    "agent",
		LeaderName:    "主控 Leader",
		LeaderAgentID: "claude-code",
		MemberBotIDs:  []string{"bot-fe", "bot-qa"},
	})
	if err != nil {
		t.Fatalf("CreateSpace dedicated leader: %v", err)
	}
	if sp.LeaderMode != "agent" || sp.LeaderAgentID != "claude-code" || sp.LeaderName != "主控 Leader" {
		t.Fatalf("unexpected dedicated leader space: %+v", sp)
	}

	files, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files.Roster, "主控 Leader") || !strings.Contains(files.Roster, "独立 Leader Agent") || !strings.Contains(files.Roster, "Claude Code") {
		t.Fatalf("ROSTER.md missing dedicated leader info:\n%s", files.Roster)
	}

	detail, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Members) != 3 || detail.Members[0].BotID != spaceLeaderBotID || !detail.Members[0].IsLead || detail.Members[0].AgentID != "claude-code" {
		t.Fatalf("expected dedicated leader as first live member, got: %+v", detail.Members)
	}
}

func TestSpaceSessionMigrationAndIsolation(t *testing.T) {
	h, api := newTestSpaceHost(t)

	// Create a space, then simulate a legacy single-transcript space by
	// rewriting the store entry and dropping an old transcript.json on disk.
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "迁移空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.spaces.remove(sp.ID)

	legacySpace := sp
	legacySpace.Dir = ""
	legacySpace.Sessions = nil
	legacySpace.ActiveSessionID = ""
	b, _ := json.Marshal([]*Space{&legacySpace})
	// Rebuild a realistic legacy layout: spaces_index.json + transcript.json.
	// (remove() wiped the space directory, so recreate it first.)
	if err := os.MkdirAll(sp.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexPath := h.spaces.dir + "/spaces_index.json"
	if err := os.WriteFile(indexPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	legacyTranscript := `[{"type":"user_message","id":"m1","blocks":[{"type":"text","text":"历史消息"}],"seq":1}]`
	if err := os.WriteFile(h.spaces.legacyTranscriptPath(sp.ID), []byte(legacyTranscript), 0o644); err != nil {
		t.Fatal(err)
	}
	// Simulate an app restart so the legacy index/transcript are reloaded.
	spSt2, err := openSpaceStore(h.opts.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	h.spaces = spSt2

	detail, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Sessions) != 1 {
		t.Fatalf("expected 1 migrated session, got %+v", detail.Sessions)
	}
	if events := spaceTestTranscript(t, api, detail); len(events) != 1 || events[0]["id"] != "m1" {
		t.Fatalf("legacy transcript not migrated: %+v", events)
	}
	migrated := detail.Session.ID
	if detail.Space.ActiveSessionID != migrated {
		t.Fatalf("active session id not set: %q vs %q", detail.Space.ActiveSessionID, migrated)
	}
	if data, err := os.ReadFile(h.spaces.legacyTranscriptPath(sp.ID)); err != nil || string(data) != legacyTranscript {
		t.Fatalf("legacy transcript should be preserved: %q %v", data, err)
	}

	// A second session starts empty and stays isolated from the first.
	sess2, err := api.NewSpaceSession(sp.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	d2, err := api.OpenSpace(sp.ID, sess2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if events := spaceTestTranscript(t, api, d2); len(events) != 0 {
		t.Fatalf("new session should be empty, got %+v", events)
	}
	if err := api.SendSpace(context.Background(), sp.ID, sess2.ID, []Block{{"type": "text", "text": "第二轮任务"}}, ""); err != nil {
		t.Fatal(err)
	}
	d2b, _ := api.OpenSpace(sp.ID, sess2.ID)
	if len(spaceTestTranscript(t, api, d2b)) == 0 {
		t.Fatal("message not appended to session 2")
	}
	d1b, _ := api.OpenSpace(sp.ID, migrated)
	if events := spaceTestTranscript(t, api, d1b); len(events) != 1 {
		t.Fatalf("session 1 transcript polluted: %+v", events)
	}
	if d2b.Session.Name != "第二轮任务" {
		t.Fatalf("session not auto-named from first message: %q", d2b.Session.Name)
	}

	// Deleting one session works, and deleting the last remaining session
	// replaces it with a fresh empty active session.
	if err := api.DeleteSpaceSession(sp.ID, migrated); err != nil {
		t.Fatalf("deleting one of two sessions should work: %v", err)
	}
	if err := api.DeleteSpaceSession(sp.ID, sess2.ID); err != nil {
		t.Fatalf("deleting the last remaining session should succeed: %v", err)
	}
	afterDelete, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatalf("open space after deleting last session: %v", err)
	}
	if len(afterDelete.Sessions) != 1 || afterDelete.Session.ID == sess2.ID {
		t.Fatalf("expected 1 fresh replacement session, got %+v (active=%q)", afterDelete.Sessions, afterDelete.Session.ID)
	}
	if events := spaceTestTranscript(t, api, afterDelete); len(events) != 0 {
		t.Fatalf("replacement session should be empty, got %+v", events)
	}

	// Archiving the last active session also provisions a fresh empty active session,
	// and deleting that active session keeps archived sessions archived.
	freshID := afterDelete.Session.ID
	if err := api.ArchiveSpaceSession(sp.ID, freshID, true); err != nil {
		t.Fatalf("archiving the last active session should succeed: %v", err)
	}
	afterArchive, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatalf("open space after archiving last active session: %v", err)
	}
	if afterArchive.Session.ID == freshID || afterArchive.Session.Archived {
		t.Fatalf("expected active session to switch to a fresh non-archived session, got %+v", afterArchive.Session)
	}
	if err := api.DeleteSpaceSession(sp.ID, afterArchive.Session.ID); err != nil {
		t.Fatalf("deleting the only active session with archived sibling should succeed: %v", err)
	}
	afterDeleteWithArchived, err := api.OpenSpace(sp.ID, "")
	if err != nil {
		t.Fatalf("open space after deleting active session with archived sibling: %v", err)
	}
	if afterDeleteWithArchived.Session.ID == freshID || afterDeleteWithArchived.Session.Archived {
		t.Fatalf("archived session should stay archived; active=%+v", afterDeleteWithArchived.Session)
	}
	var foundArchived bool
	for _, s := range afterDeleteWithArchived.Sessions {
		if s.ID == freshID && s.Archived {
			foundArchived = true
		}
	}
	if !foundArchived {
		t.Fatalf("expected archived session %s to remain archived, got %+v", freshID, afterDeleteWithArchived.Sessions)
	}
}

func TestSpaceSessionReplacementPersistsAndPreservesArchivedHistory(t *testing.T) {
	for _, action := range []string{"delete", "archive", "archive-then-delete", "archive-view-then-delete", "archive-view-then-archive"} {
		t.Run(action, func(t *testing.T) {
			h, api := newTestSpaceHost(t)
			sp := lifecycleSpace(t, api, false)
			sid := sp.ActiveSessionID
			runKey := spaceRunKey(sp.ID, sid)
			if _, err := h.spaces.append(runKey, Event{"type": "notice", "text": "my-project history"}); err != nil {
				t.Fatal(err)
			}
			state := h.spaces.setMemberState(sp.ID, sid, "bot-lead", func(ms *SpaceMemberState) {
				ms.AcpSessionID = "my-project-session"
				ms.LastSeenSeq = 1
			})
			h.spaces.updateSessionPreview(sp.ID, sid, "my-project history")
			h.spaces.update(sp.ID, func(s *Space) { s.Preview = "my-project history" })
			var err error
			if action == "delete" {
				err = api.DeleteSpaceSession(sp.ID, sid)
			} else {
				err = api.ArchiveSpaceSession(sp.ID, sid, true)
			}
			if err != nil {
				t.Fatal(err)
			}
			fresh := assertSpaceReplacement(t, h.spaces, sp.ID, sid)
			if strings.HasPrefix(action, "archive-view") {
				if _, err := api.OpenSpace(sp.ID, sid); err != nil {
					t.Fatal(err)
				}
				h.spaces.update(sp.ID, func(s *Space) { s.Preview = "my-project history" })
			}
			if strings.HasSuffix(action, "then-delete") {
				if err := api.DeleteSpaceSession(sp.ID, fresh.ID); err != nil {
					t.Fatal(err)
				}
				fresh = assertSpaceReplacement(t, h.spaces, sp.ID, sid, fresh.ID)
			} else if strings.HasSuffix(action, "then-archive") {
				if err := api.ArchiveSpaceSession(sp.ID, fresh.ID, true); err != nil {
					t.Fatal(err)
				}
				fresh = assertSpaceReplacement(t, h.spaces, sp.ID, sid, fresh.ID)
			}
			h.spaces.flush()
			h.spaces.closeAllRepos()
			reopened, err := openSpaceStore(h.opts.DataDir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(reopened.flush)
			t.Cleanup(reopened.closeAllRepos)
			if got := assertSpaceReplacement(t, reopened, sp.ID, sid); got != fresh {
				t.Fatalf("replacement changed after reload: %+v, want %+v", got, fresh)
			}
			sessions := reopened.sessionsOf(sp.ID)
			if action == "delete" {
				if len(sessions) != 1 || reopened.hasSession(sp.ID, sid) {
					t.Fatalf("deleted session survived reload: %+v", sessions)
				}
				if _, err := os.Stat(reopened.sessionDir(sp.ID, sid)); !os.IsNotExist(err) {
					t.Fatalf("deleted directory survived reload: %v", err)
				}
				return
			}
			wantSessions := 2
			if strings.HasSuffix(action, "then-archive") {
				wantSessions = 3
			}
			if len(sessions) != wantSessions || fresh.Name != fmt.Sprintf("会话 %d", wantSessions) {
				t.Fatalf("archived history or unique default name lost: %+v", sessions)
			}
			var archived SpaceSession
			for _, sess := range sessions {
				if sess.ID == sid {
					archived = sess
				}
			}
			if !archived.Archived || archived.Name != "会话 1" || archived.Preview != "my-project history" {
				t.Fatalf("archived metadata changed: %+v", archived)
			}
			if events := reopened.transcript(runKey); len(events) != 1 || events[0]["text"] != "my-project history" {
				t.Fatalf("archived history changed: %+v", events)
			}
			if got := reopened.memberState(sp.ID, sid, "bot-lead"); got != state {
				t.Fatalf("archived member state changed: %+v, want %+v", got, state)
			}
		})
	}
}

func TestNewSpaceSessionReusesEmptyAndPopulatesPreview(t *testing.T) {
	_, api := newTestSpaceHost(t)

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "复用测试空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	initialID := sp.ActiveSessionID

	// Clicking "新建会话" while the initial session is still empty should reuse it
	reused, err := api.NewSpaceSession(sp.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if reused.ID != initialID {
		t.Fatalf("expected empty session %s to be reused, got %s", initialID, reused.ID)
	}

	// Sending a message immediately stamps the session preview and auto-renames it
	if err := api.SendSpace(context.Background(), sp.ID, initialID, []Block{{"type": "text", "text": "优化终端高度问题"}}, ""); err != nil {
		t.Fatal(err)
	}
	detail, err := api.OpenSpace(sp.ID, initialID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Session.Preview != "优化终端高度问题" || detail.Session.Name != "优化终端高度问题" {
		t.Fatalf("expected preview and name to be populated immediately, got name=%q preview=%q", detail.Session.Name, detail.Session.Preview)
	}

	// Now that the first session has content, NewSpaceSession creates a fresh one
	fresh, err := api.NewSpaceSession(sp.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == initialID {
		t.Fatalf("expected fresh session after previous session received messages, got same id %s", initialID)
	}
}

func stopSpaceFlushTimer(s *spaceStore) {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Unlock()
}

func forceLegacySpaceTestSession(h *Host, spaceID, sessionID string) {
	dir := h.spaces.sessionDir(spaceID, sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		panic(err)
	}
	if err := os.WriteFile(h.spaces.transcriptPath(spaceRunKey(spaceID, sessionID)), []byte("[]"), 0o600); err != nil {
		panic(err)
	}
}

func TestSpaceFlushRetainsDirtyAfterWriteFailure(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{Name: "写盘重试", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"}})
	if err != nil {
		t.Fatal(err)
	}
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	forceLegacySpaceTestSession(h, sp.ID, sp.ActiveSessionID)
	stopSpaceFlushTimer(h.spaces)
	writes := 0
	h.spaces.write = func(string, []byte) error {
		writes++
		return errors.New("disk full")
	}
	if _, err := h.spaces.appendLegacy(runKey, Event{"type": "user_message", "text": "first"}); err != nil {
		t.Fatal(err)
	}
	stopSpaceFlushTimer(h.spaces)
	h.spaces.flush()
	if !h.spaces.dirty["ev:"+runKey] {
		t.Fatalf("failed write cleared dirty transcript (writes=%d, dirty=%v)", writes, h.spaces.dirty)
	}

	stopSpaceFlushTimer(h.spaces)
	h.spaces.write = writeAtomic
	h.spaces.flush()
	if h.spaces.dirty["ev:"+runKey] {
		t.Fatal("successful retry left transcript dirty")
	}
	data, err := os.ReadFile(h.spaces.transcriptPath(runKey))
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	if err := json.Unmarshal(data, &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0]["text"] != "first" {
		t.Fatalf("unexpected persisted events: %+v", events)
	}
}

func TestSpaceFlushDoesNotClearConcurrentAppend(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{Name: "并发写入", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"}})
	if err != nil {
		t.Fatal(err)
	}
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	forceLegacySpaceTestSession(h, sp.ID, sp.ActiveSessionID)
	stopSpaceFlushTimer(h.spaces)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h.spaces.write = func(path string, data []byte) error {
		if strings.HasSuffix(path, "transcript.json") {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		return writeAtomic(path, data)
	}
	if _, err := h.spaces.appendLegacy(runKey, Event{"type": "user_message", "text": "first"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		h.spaces.flush()
		close(done)
	}()
	<-entered
	if _, err := h.spaces.appendLegacy(runKey, Event{"type": "user_message", "text": "second"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if !h.spaces.dirty["ev:"+runKey] {
		t.Fatal("old flush cleared a newer append")
	}
	stopSpaceFlushTimer(h.spaces)
	h.spaces.flush()
	data, err := os.ReadFile(h.spaces.transcriptPath(runKey))
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	if err := json.Unmarshal(data, &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1]["text"] != "second" {
		t.Fatalf("concurrent append was lost: %+v", events)
	}
}

func TestSpaceArtifactStoreRoundTripAndHash(t *testing.T) {
	root := t.TempDir()
	store := &spaceArtifactStore{root: root}
	data := []byte("artifact payload")
	ref, err := store.Put(data, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ref.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Fatalf("unexpected artifact data: %q", got)
	}
	if _, err := store.Put(data, "text/plain"); err != nil {
		t.Fatalf("dedup put failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "artifacts", ref.ArtifactID), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ref.ArtifactID); err == nil {
		t.Fatal("expected hash mismatch")
	}
}

func TestSpaceArtifactStoreRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "artifacts")); err != nil {
		t.Fatal(err)
	}
	store := &spaceArtifactStore{root: root}
	if _, err := store.Put([]byte("payload"), "text/plain"); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outside, sha256Hex([]byte("payload")))); !os.IsNotExist(err) {
		t.Fatalf("artifact escaped session root: %v", err)
	}
}

func TestNormalizeSpaceEventExternalizesLargePayloads(t *testing.T) {
	store := &spaceArtifactStore{root: t.TempDir()}
	longText := strings.Repeat("x", spaceArtifactInlineLimit+100)
	image := []byte(strings.Repeat("image", 5000))
	event := Event{
		"type": "tool_call",
		"toolCall": map[string]any{
			"toolCallId": "tool-1",
			"rawOutput":  "secret raw output",
			"content": []any{
				map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": longText}},
				map[string]any{"type": "content", "content": map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(image)}},
			},
		},
	}
	normalized, err := normalizeSpaceEvent(event, store)
	if err != nil {
		t.Fatal(err)
	}
	call := normalized["toolCall"].(map[string]any)
	if _, ok := call["rawOutput"]; ok {
		t.Fatal("rawOutput was retained")
	}
	content := call["content"].([]any)
	textContent := content[0].(map[string]any)["content"].(map[string]any)
	textRef, ok := textContent["artifactRef"].(SpaceArtifactRef)
	if !ok || textContent["textTruncated"] != true {
		t.Fatalf("long text was not externalized: %+v", textContent)
	}
	gotText, err := store.Get(textRef.ArtifactID)
	if err != nil || string(gotText) != longText {
		t.Fatalf("text artifact round trip failed: %v", err)
	}
	imageContent := content[1].(map[string]any)["content"].(map[string]any)
	imageRef, ok := imageContent["artifactRef"].(SpaceArtifactRef)
	if !ok {
		t.Fatalf("image was not externalized: %+v", imageContent)
	}
	if _, ok := imageContent["data"]; ok {
		t.Fatal("inline image data was retained")
	}
	gotImage, err := store.Get(imageRef.ArtifactID)
	if err != nil || string(gotImage) != string(image) {
		t.Fatalf("image artifact round trip failed: %v", err)
	}
}

func TestSpaceAppendNormalizesPersistedAndPushedEvents(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{Name: "产物规范化", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"}})
	if err != nil {
		t.Fatal(err)
	}
	var pushes []Push
	h.opts.Push = func(p Push) { pushes = append(pushes, p) }
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	image := []byte(strings.Repeat("pixel", 5000))
	stamped, err := h.emitSpace(runKey, Event{
		"type": "user_message",
		"id":   "message-1",
		"blocks": []Block{{
			"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(image),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	blocks := stamped[0]["blocks"].([]any)
	block := blocks[0].(map[string]any)
	if _, ok := block["artifactRef"]; !ok {
		t.Fatalf("pushed image was not normalized: %+v", block)
	}
	if len(pushes) != 1 || pushes[0].Kind != "space_events" {
		t.Fatalf("unexpected pushes: %+v", pushes)
	}
	if _, err := h.emitSpace(runKey, Event{
		"type": "tool_call",
		"toolCall": map[string]any{
			"toolCallId": "tool-1",
			"rawOutput":  "raw secret",
			"content":    []any{},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.emitSpace(runKey, Event{
		"type": "tool_call_update",
		"toolCall": map[string]any{
			"toolCallId": "tool-1",
			"status":     "completed",
		},
	}); err != nil {
		t.Fatal(err)
	}
	h.spaces.flush()
	persisted, err := json.Marshal(h.spaces.transcript(runKey))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(persisted), "rawOutput") || strings.Contains(string(persisted), `"data":"`) {
		t.Fatalf("transcript retained large or raw payloads: %s", persisted)
	}
	repo, repoErr := h.spaces.repositoryForRunKey(runKey, false)
	if repoErr != nil {
		t.Fatal(repoErr)
	}
	if _, repoErr := repo.fullTranscript(); repoErr != nil {
		t.Fatalf("v2 transcript before reopen: %v", repoErr)
	}
	reopened, err := openSpaceStore(h.opts.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.closeAllRepos)
	reopenedRepo, err := reopened.repositoryForRunKey(runKey, false)
	if err != nil {
		t.Fatalf("reopen v2 repository: %v", err)
	}
	if reopenedRepo == nil {
		t.Fatal("reopen lost v2 repository")
	}
	if _, err := reopenedRepo.fullTranscript(); err != nil {
		t.Fatalf("reopened v2 transcript: %v", err)
	}
	events := reopened.transcript(runKey)
	if len(events) != 3 {
		t.Fatalf("unexpected persisted event count: %d", len(events))
	}
	artifactID := events[0]["blocks"].([]any)[0].(map[string]any)["artifactRef"].(map[string]any)["artifactId"].(string)
	artifact, err := api.GetSpaceArtifact(sp.ID, sp.ActiveSessionID, artifactID)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(artifact.Data)
	if err != nil || string(decoded) != string(image) {
		t.Fatalf("artifact API round trip failed: %v", err)
	}
}

func TestSpaceAppendArtifactFailureDoesNotAdvanceSeq(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{Name: "产物失败", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"}})
	if err != nil {
		t.Fatal(err)
	}
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	sessionDir := h.spaces.sessionDir(sp.ID, sp.ActiveSessionID)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "artifacts"), []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	seq := h.spaces.latestSeq(runKey)
	_, err = h.spaces.append(runKey,
		Event{"type": "notice", "text": "must roll back"},
		Event{
			"type": "user_message",
			"blocks": []Block{{
				"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 20000))),
			}},
		},
	)
	if err == nil {
		t.Fatal("expected artifact write failure")
	}
	if got := h.spaces.latestSeq(runKey); got != seq {
		t.Fatalf("failed event advanced seq from %d to %d", seq, got)
	}
	if got := len(h.spaces.events[runKey]); got != 0 {
		t.Fatalf("failed batch persisted %d events", got)
	}
}

func TestSpaceArtifactAPIRejectsOtherSession(t *testing.T) {
	h, api := newTestSpaceHost(t)
	first, err := api.CreateSpace(SpaceInput{Name: "空间一", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := api.CreateSpace(SpaceInput{Name: "空间二", LeaderMode: "bot", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"}})
	if err != nil {
		t.Fatal(err)
	}
	store := &spaceArtifactStore{root: h.spaces.sessionDir(first.ID, first.ActiveSessionID)}
	ref, err := store.Put([]byte("private"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.GetSpaceArtifact(second.ID, second.ActiveSessionID, ref.ArtifactID); err == nil {
		t.Fatal("cross-session artifact read was not rejected")
	}
}

func TestParseSpaceDispatchesDedicatedLeaderSelfDispatch(t *testing.T) {
	sp := Space{
		ID:            "sp-agent",
		LeaderMode:    "agent",
		LeaderName:    "产品经理",
		LeaderAgentID: "claude-code",
		MemberBotIDs:  []string{"bot-fe", "bot-qa"},
	}
	bots := []Bot{
		{ID: "bot-fe", Name: "前端专家"},
		{ID: "bot-qa", Name: "代码审查"},
	}

	reply := "我重新讲一遍。\n<dispatch>\n[{\"to\": \"产品经理\", \"task\": \"重新阐述一遍逻辑\"}, {\"to\": \"__leader__\", \"task\": \"不要派给自己\"}]\n</dispatch>"
	dispatches, diag := parseSpaceDispatches(reply, sp, bots)
	if len(dispatches) != 0 {
		t.Fatalf("expected 0 dispatches for self-dispatch, got %+v", dispatches)
	}
	if len(diag.invalidTargets) != 0 {
		t.Fatalf("dedicated leader self-dispatch should not be classified as invalidTargets: %+v", diag.invalidTargets)
	}
	if len(diag.selfTargets) != 2 || diag.selfTargets[0] != "产品经理" || diag.selfTargets[1] != "__leader__" {
		t.Fatalf("expected selfTargets [产品经理 __leader__], got %+v", diag.selfTargets)
	}

	lead := Bot{ID: spaceLeaderBotID, Name: "产品经理"}
	sf := SpaceFiles{SpaceID: sp.ID, Dir: "/tmp/spaces/sp-agent", MemoryPath: "/tmp/spaces/sp-agent/MEMORY.md"}
	ssf := SpaceSessionFiles{SpaceID: sp.ID, SessionID: "ss-1", Dir: "/tmp/spaces/sp-agent/sessions/ss-1", WorkspaceDir: "/tmp/spaces/sp-agent/sessions/ss-1/workspace", MemoryPath: "/tmp/spaces/sp-agent/sessions/ss-1/MEMORY.md"}
	hashes := computeSpacePromptHashes(sp, sf, ssf, BotFiles{}, true, true)
	prompt := buildSpaceMemberPrompt(sp, lead, sf, ssf, BotFiles{}, SpaceMemberState{}, hashes, true, "", "mention", "@产品经理 再阐述一遍逻辑")
	if !strings.Contains(prompt, "严禁向自己派发") || !strings.Contains(prompt, "你是本空间超管「产品经理」") {
		t.Fatalf("leader mention prompt missing self-dispatch guard:\n%s", prompt)
	}
}

func TestSpaceWorkspaceDirIsolationAndBinding(t *testing.T) {
	h, api := newTestSpaceHost(t)
	h.settings.DefaultAgent = "claude-code"

	// 1. Unbound space uses an isolated per-session workspace directory
	// (<sp.Dir>/sessions/<sessionId>/workspace), keeping SOUL.md / MEMORY.md /
	// ROSTER.md / sessions out of the working directory and isolating sessions
	// from each other.
	sp, err := api.CreateSpace(SpaceInput{
		Name:          "研发协作群",
		LeaderMode:    "agent",
		LeaderName:    "超管",
		LeaderAgentID: "claude-code",
		MemberBotIDs:  []string{"bot-fe", "bot-qa"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sess1ID := sp.ActiveSessionID
	wantSess1WS := filepath.Join(sp.Dir, "sessions", sess1ID, "workspace")
	if sp.Cwd != "" {
		t.Fatalf("expected empty Cwd, got %q", sp.Cwd)
	}
	if sp.WorkspaceDir != wantSess1WS {
		t.Fatalf("expected default session WorkspaceDir %q, got %q", wantSess1WS, sp.WorkspaceDir)
	}
	if !isDir(wantSess1WS) {
		t.Fatalf("expected session 1 workspace directory to exist at %q", wantSess1WS)
	}
	// Space root should not create an unused shared workspace/ directory.
	if isDir(filepath.Join(sp.Dir, "workspace")) {
		t.Fatalf("unexpected shared space-level workspace directory at %q", filepath.Join(sp.Dir, "workspace"))
	}
	nodes, err := listWorkspaceTree(sp.WorkspaceDir)
	if err != nil {
		t.Fatalf("listWorkspaceTree(default): %v", err)
	}
	if len(nodes) != 0 {
		t.Fatalf("expected clean default workspace free of SOUL/MEMORY/sessions, got %+v", nodes)
	}

	// Session 1 has its own MEMORY.md separate from Space MEMORY.md.
	ssf1, err := api.GetSpaceSessionFiles(sp.ID, sess1ID)
	if err != nil {
		t.Fatalf("GetSpaceSessionFiles(sess1): %v", err)
	}
	if ssf1.WorkspaceDir != wantSess1WS || !strings.Contains(ssf1.Memory, "会话记忆") {
		t.Fatalf("unexpected session 1 files: %+v", ssf1)
	}

	// Seed persisted member ACP sessions across multiple space sessions so we can
	// verify per-session isolation and that switching cwd resets EVERY member.
	sess2, err := api.NewSpaceSession(sp.ID, "需求二")
	if err != nil {
		t.Fatalf("NewSpaceSession: %v", err)
	}
	wantSess2WS := filepath.Join(sp.Dir, "sessions", sess2.ID, "workspace")
	if sess2.WorkspaceDir != wantSess2WS || !isDir(wantSess2WS) {
		t.Fatalf("expected session 2 isolated workspace %q, got %q (exists=%v)", wantSess2WS, sess2.WorkspaceDir, isDir(wantSess2WS))
	}
	if wantSess1WS == wantSess2WS {
		t.Fatalf("sessions must have distinct workspace directories")
	}
	// Writing a file in session 1 workspace and updating session 1 memory must NOT leak into session 2.
	if err := os.WriteFile(filepath.Join(wantSess1WS, "draft-a.md"), []byte("only session 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := api.SaveSpaceSessionMemory(sp.ID, sess1ID, "# 会话 1 记忆\n完成方案 A"); err != nil {
		t.Fatalf("SaveSpaceSessionMemory(sess1): %v", err)
	}
	sess2Nodes, err := listWorkspaceTree(wantSess2WS)
	if err != nil {
		t.Fatalf("listWorkspaceTree(sess2): %v", err)
	}
	if len(sess2Nodes) != 0 {
		t.Fatalf("session 2 workspace polluted by session 1: %+v", sess2Nodes)
	}
	ssf2, err := api.GetSpaceSessionFiles(sp.ID, sess2.ID)
	if err != nil {
		t.Fatalf("GetSpaceSessionFiles(sess2): %v", err)
	}
	if strings.Contains(ssf2.Memory, "完成方案 A") {
		t.Fatalf("session 2 memory polluted by session 1: %s", ssf2.Memory)
	}
	for _, sid := range []string{sess1ID, sess2.ID} {
		for _, bid := range []string{spaceLeaderBotID, "bot-fe", "bot-qa"} {
			h.spaces.setMemberState(sp.ID, sid, bid, func(ms *SpaceMemberState) {
				ms.AcpSessionID = "acp-" + sid + "-" + bid
			})
		}
	}

	// 2. Bind external project directory via SetSpaceCwd.
	projectA := t.TempDir()
	sentinelA := filepath.Join(projectA, "README.md")
	if err := os.WriteFile(sentinelA, []byte("# project A\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	bound, err := api.SetSpaceCwd(sp.ID, projectA)
	if err != nil {
		t.Fatalf("SetSpaceCwd(projectA): %v", err)
	}
	if bound.Cwd != projectA || bound.WorkspaceDir != projectA {
		t.Fatalf("expected Cwd and WorkspaceDir = %q, got cwd=%q ws=%q", projectA, bound.Cwd, bound.WorkspaceDir)
	}
	if bound.Dir != sp.Dir {
		t.Fatalf("metadata Dir must stay unchanged: got %q want %q", bound.Dir, sp.Dir)
	}
	// External project directory must remain completely unpolluted by space metadata.
	for _, metaFile := range []string{"SOUL.md", "MEMORY.md", "ROSTER.md", "LEADER.md", "sessions"} {
		if _, err := os.Stat(filepath.Join(projectA, metaFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("external project dir polluted with %s", metaFile)
		}
	}
	// RecentDirs should remember projectA without altering DefaultAgent.
	if len(h.settings.RecentDirs) == 0 || h.settings.RecentDirs[0] != projectA {
		t.Fatalf("expected RecentDirs[0] = %q, got %v", projectA, h.settings.RecentDirs)
	}
	if h.settings.DefaultAgent != "claude-code" {
		t.Fatalf("DefaultAgent should remain untouched, got %q", h.settings.DefaultAgent)
	}
	// Every member across every session must have its AcpSessionID cleared.
	for _, sid := range []string{sess1ID, sess2.ID} {
		for _, bid := range []string{spaceLeaderBotID, "bot-fe", "bot-qa"} {
			if got := h.spaces.memberState(sp.ID, sid, bid).AcpSessionID; got != "" {
				t.Fatalf("expected AcpSessionID reset for session=%s bot=%s, still %q", sid, bid, got)
			}
		}
	}
	// ROSTER.md should reflect both bound project dir and space metadata dir.
	files, err := api.GetSpaceFiles(sp.ID)
	if err != nil {
		t.Fatalf("GetSpaceFiles: %v", err)
	}
	if !strings.Contains(files.Roster, projectA) || !strings.Contains(files.Roster, sp.Dir) {
		t.Fatalf("expected ROSTER.md to include both projectA and metadata dir:\n%s", files.Roster)
	}

	// 3. Clearing cwd restores the active session's isolated workspace and resets members again.
	h.spaces.setMemberState(sp.ID, bound.ActiveSessionID, "bot-fe", func(ms *SpaceMemberState) {
		ms.AcpSessionID = "acp-after-bind"
	})
	unbound, err := api.SetSpaceCwd(sp.ID, "")
	if err != nil {
		t.Fatalf("SetSpaceCwd(clear): %v", err)
	}
	wantActiveWS := filepath.Join(sp.Dir, "sessions", unbound.ActiveSessionID, "workspace")
	if unbound.Cwd != "" || unbound.WorkspaceDir != wantActiveWS {
		t.Fatalf("expected cleared cwd and active session workspace %q, got cwd=%q ws=%q", wantActiveWS, unbound.Cwd, unbound.WorkspaceDir)
	}
	if got := h.spaces.memberState(sp.ID, bound.ActiveSessionID, "bot-fe").AcpSessionID; got != "" {
		t.Fatalf("expected member AcpSessionID reset after clearing cwd, got %q", got)
	}

	// 3b. Deleting session 1 cleans up session 1's workspace & memory while preserving Space MEMORY.md and session 2.
	if err := api.DeleteSpaceSession(sp.ID, sess1ID); err != nil {
		t.Fatalf("DeleteSpaceSession(sess1): %v", err)
	}
	if _, err := os.Stat(wantSess1WS); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session 1 workspace should be deleted with session, stat err=%v", err)
	}
	if !isDir(wantSess2WS) {
		t.Fatalf("session 2 workspace should survive deleting session 1")
	}
	if _, err := os.Stat(files.MemoryPath); err != nil {
		t.Fatalf("space MEMORY.md should survive deleting session 1: %v", err)
	}

	// 4. Re-bind projectA and delete space: space metadata Dir is deleted, but
	// user's bound project directory and its files must NEVER be deleted.
	if _, err := api.SetSpaceCwd(sp.ID, projectA); err != nil {
		t.Fatalf("re-bind projectA: %v", err)
	}
	if err := api.DeleteSpace(sp.ID); err != nil {
		t.Fatalf("DeleteSpace: %v", err)
	}
	if _, err := os.Stat(sentinelA); err != nil {
		t.Fatalf("bound external project file should survive DeleteSpace: %v", err)
	}
}

func TestSpacePromptDirectoryBoundaries(t *testing.T) {
	sf := SpaceFiles{
		SpaceID:    "sp-1",
		Dir:        "/tmp/spaces/sp-1",
		SoulPath:   "/tmp/spaces/sp-1/SOUL.md",
		MemoryPath: "/tmp/spaces/sp-1/MEMORY.md",
		Soul:       "# 章程",
		Memory:     "# 空间总记忆",
		Roster:     "# 花名册",
	}
	ssf := SpaceSessionFiles{
		SpaceID:      "sp-1",
		SessionID:    "ss-42",
		Dir:          "/tmp/spaces/sp-1/sessions/ss-42",
		WorkspaceDir: "/tmp/spaces/sp-1/sessions/ss-42/workspace",
		Memory:       "# 本会话记忆",
		MemoryPath:   "/tmp/spaces/sp-1/sessions/ss-42/MEMORY.md",
	}
	bf := BotFiles{MemoryPath: "/tmp/bots/bot-fe/MEMORY.md"}
	member := Bot{ID: "bot-fe", Name: "前端"}
	leader := Bot{ID: spaceLeaderBotID, Name: "超管"}

	// Unbound space: uses <dir>/sessions/<sessionId>/workspace and keeps outputs scoped to session workspace.
	unboundSp := Space{
		ID:           "sp-1",
		Name:         "创作群",
		Dir:          "/tmp/spaces/sp-1",
		LeaderMode:   "agent",
		MemberBotIDs: []string{"bot-fe"},
	}
	unboundHashes := computeSpacePromptHashes(unboundSp, sf, ssf, bf, false, false)
	unboundPrompt := buildSpaceMemberPrompt(unboundSp, member, sf, ssf, bf, SpaceMemberState{}, unboundHashes, true, "", "dispatch", "写大纲")
	if !strings.Contains(unboundPrompt, "当前执行工作目录（当前会话独立工作区）: "+ssf.WorkspaceDir) {
		t.Fatalf("unbound prompt missing per-session workspace dir:\n%s", unboundPrompt)
	}
	if !strings.Contains(unboundPrompt, "长产物优先落盘（按会话隔离）") {
		t.Fatalf("unbound prompt should include session-scoped outputs guidance:\n%s", unboundPrompt)
	}

	// Leader prompt must distinguish Session MEMORY.md (details) vs Space MEMORY.md (high-level summary only).
	leadHashes := computeSpacePromptHashes(unboundSp, sf, ssf, BotFiles{}, true, true)
	leadPrompt := buildSpaceMemberPrompt(unboundSp, leader, sf, ssf, BotFiles{}, SpaceMemberState{}, leadHashes, true, "", "lead", "规划架构")
	if !strings.Contains(leadPrompt, ssf.MemoryPath) || !strings.Contains(leadPrompt, "不要把单次会话的执行过程") {
		t.Fatalf("leader prompt missing two-tier memory boundary rules:\n%s", leadPrompt)
	}

	// Bound project space: distinguishes project cwd vs per-session output dir and forbids polluting repo root.
	boundSp := unboundSp
	boundSp.Cwd = "/tmp/projects/my-app"
	boundHashes := computeSpacePromptHashes(boundSp, sf, ssf, bf, false, false)
	boundPrompt := buildSpaceMemberPrompt(boundSp, member, sf, ssf, bf, SpaceMemberState{}, boundHashes, true, "", "dispatch", "修 bug")
	if !strings.Contains(boundPrompt, "当前执行工作目录（已绑定）: /tmp/projects/my-app") {
		t.Fatalf("bound prompt missing bound project dir:\n%s", boundPrompt)
	}
	if !strings.Contains(boundPrompt, "当前会话专属目录（本会话输出/草稿）: "+ssf.WorkspaceDir) {
		t.Fatalf("bound prompt missing per-session output dir:\n%s", boundPrompt)
	}
	if !strings.Contains(boundPrompt, "空间元数据目录（章程/总记忆）: /tmp/spaces/sp-1") {
		t.Fatalf("bound prompt missing metadata dir:\n%s", boundPrompt)
	}
	if !strings.Contains(boundPrompt, "不要随意在工作目录根目录新建 `outputs/`") {
		t.Fatalf("bound prompt missing anti-pollution guard:\n%s", boundPrompt)
	}
	if strings.Contains(boundPrompt, filepath.Join(sf.Dir, "outputs")) {
		t.Fatalf("bound prompt must not direct outputs to shared space-level outputs/ dir:\n%s", boundPrompt)
	}
	if unboundHashes.rulesHash == boundHashes.rulesHash {
		t.Fatalf("expected rulesHash to differ between unbound and project-bound spaces")
	}
}

func TestSpaceCwdMigrationUsesConsistentSnapshot(t *testing.T) {
	for _, legacyCwd := range []string{"my-project", "missing/../my-project"} {
		t.Run(legacyCwd, func(t *testing.T) {
			t.Chdir(t.TempDir())
			project, err := filepath.Abs("my-project")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(project, 0o755); err != nil {
				t.Fatal(err)
			}
			h, api := newTestSpaceHost(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe}}
			sp, err := api.CreateSpace(SpaceInput{
				Name: "目录迁移", Cwd: project, LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"},
			})
			if err != nil {
				t.Fatal(err)
			}
			h.spaces.update(sp.ID, func(s *Space) { s.Cwd = legacyCwd })
			calls := captureSpacePrompts(t, h)
			h.invokeSpaceBotWithRelease(context.Background(), sp.ID, sp.ActiveSessionID, "bot-lead", "migration-run", "lead", "检查目录", nil, 0, "", "", 0, currentSpaceCancelGen, "migration-chain", nil)
			stored, _ := h.spaces.get(sp.ID)
			if stored.Cwd != project {
				t.Errorf("stored cwd = %q, want %q", stored.Cwd, project)
			}
			var openCwd, prompt string
			for len(calls) > 0 {
				call := <-calls
				if cwd, ok := call["cwd"].(string); ok {
					openCwd = cwd
				}
				if blocks, ok := call["blocks"].([]any); ok {
					for _, raw := range blocks {
						block, _ := raw.(map[string]any)
						text, _ := block["text"].(string)
						prompt += text
					}
				}
			}
			if openCwd != project {
				t.Errorf("agent cwd = %q, want %q", openCwd, project)
			}
			if !strings.Contains(prompt, "当前执行工作目录（已绑定）: "+project+"\n") {
				t.Error("first prompt does not describe the normalized working directory")
			}
			roster, err := os.ReadFile(filepath.Join(sp.Dir, "ROSTER.md"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(roster), "绑定工作目录：`"+project+"`") {
				t.Error("ROSTER does not describe the normalized working directory")
			}
			state := h.spaces.memberState(sp.ID, sp.ActiveSessionID, "bot-lead")
			if state.SessionCwd != project {
				t.Errorf("session cwd = %q, want %q", state.SessionCwd, project)
			}
		})
	}
}

func TestSpaceMissingBoundCwdDoesNotOpenAgent(t *testing.T) {
	for _, invoke := range []bool{false, true} {
		t.Run(fmt.Sprintf("invoke=%t", invoke), func(t *testing.T) {
			h, api := newTestSpaceHost(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe}}
			sp, err := api.CreateSpace(SpaceInput{
				Name: "目录失效", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead"},
			})
			if err != nil {
				t.Fatal(err)
			}
			missing := filepath.Join(t.TempDir(), "missing-project")
			sp, _ = h.spaces.update(sp.ID, func(s *Space) { s.Cwd = missing })
			calls := captureSpacePrompts(t, h)
			if invoke {
				h.invokeSpaceBotWithRelease(context.Background(), sp.ID, sp.ActiveSessionID, "bot-lead", "missing-run", "lead", "检查目录", nil, 0, "", "", 0, currentSpaceCancelGen, "missing-chain", nil)
				found := false
				for _, event := range h.spaces.transcript(spaceRunKey(sp.ID, sp.ActiveSessionID)) {
					text, _ := event["text"].(string)
					if strings.Contains(text, "请重新选择") {
						found = true
					}
				}
				if !found {
					t.Error("missing directory did not produce a reselect notice")
				}
			} else {
				bot, _ := h.botByID("bot-lead")
				if _, _, _, err := h.connectSpaceSession(context.Background(), sp, sp.ActiveSessionID, bot); err == nil || !strings.Contains(err.Error(), "请重新选择") {
					t.Errorf("connect error = %v, want directory reselect error", err)
				}
			}
			if len(calls) != 0 {
				t.Errorf("invalid bound cwd sent %d sidecar requests", len(calls))
			}
			stored, _ := h.spaces.get(sp.ID)
			if stored.Cwd != missing {
				t.Errorf("invalid bound cwd was overwritten: %q", stored.Cwd)
			}
		})
	}
}

func TestCanResumeSpaceSessionCanonicalCwd(t *testing.T) {
	t.Chdir(t.TempDir())
	project, err := filepath.Abs("my-project")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sessionID, sessionCwd, target string
		want                                bool
	}{
		{"relative", "session", "my-project", project, true},
		{"clean", "session", "missing/../my-project", project, true},
		{"different", "session", "other-project", project, false},
		{"no id", "", project, project, false},
		{"no previous cwd", "session", "", project, false},
		{"no target", "session", project, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := SpaceMemberState{AcpSessionID: tc.sessionID, SessionCwd: tc.sessionCwd}
			if got := canResumeSpaceSession(ms, tc.target); got != tc.want {
				t.Errorf("canResumeSpaceSession = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestSpaceLegacySessionResumeGuardAndInternalCwdReject(t *testing.T) {
	h, api := newTestSpaceHost(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe}}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "升级兼容测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	wantWS := filepath.Join(sp.Dir, "sessions", sp.ActiveSessionID, "workspace")

	// 1. Binding Cwd inside <DataDir>/spaces (including sp.Dir or session workspace)
	// must be rejected so DeleteSpace can never delete a user-bound "project dir".
	for _, bad := range []string{sp.Dir, wantWS, filepath.Join(h.opts.DataDir, "spaces")} {
		if _, err := api.SetSpaceCwd(sp.ID, bad); err == nil {
			t.Fatalf("expected SetSpaceCwd(%q) to be rejected", bad)
		}
	}

	// 2. decorateSpace must be pure/no-I/O: removing workspace/ and calling decorateSpace
	// should not recreate it on disk (openSpace / ensureSpaceSessionFiles / connectSpaceSession do).
	if err := os.RemoveAll(wantWS); err != nil {
		t.Fatal(err)
	}
	dec := h.decorateSpace(sp)
	if dec.WorkspaceDir != wantWS {
		t.Fatalf("expected decorated WorkspaceDir %q, got %q", wantWS, dec.WorkspaceDir)
	}
	if isDir(wantWS) {
		t.Fatalf("decorateSpace should not perform disk I/O to create %q", wantWS)
	}
	if _, err := api.OpenSpace(sp.ID, sp.ActiveSessionID); err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	if !isDir(wantWS) {
		t.Fatalf("OpenSpace should ensure session workspace dir exists at %q", wantWS)
	}

	// 3. Legacy space upgrade: persisted member state has an old AcpSessionID from
	// <sp.Dir> or shared <sp.Dir>/workspace. connectSpaceSession must NOT pass resumeId
	// into the new per-session workspace directory, and must persist SessionCwd after
	// opening so subsequent connects in the same directory DO resume.
	h.spaces.setMemberState(sp.ID, sp.ActiveSessionID, "bot-lead", func(ms *SpaceMemberState) {
		ms.AcpSessionID = "legacy-acp-in-sp-dir"
		ms.SessionCwd = ""
	})

	reader, writer := io.Pipe()
	sc := &sidecarProc{
		stdin:   writer,
		pending: map[int64]chan rpcResponse{},
		dead:    make(chan struct{}),
	}
	openCalls := make(chan map[string]any, 4)
	go func() {
		scanner := bufio.NewScanner(reader)
		n := 0
		for scanner.Scan() {
			var f frame
			if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
				continue
			}
			var params map[string]any
			_ = json.Unmarshal(f.Params, &params)
			if f.Method == "open" {
				n++
				openCalls <- params
			}
			sc.mu.Lock()
			ch := sc.pending[f.ID]
			delete(sc.pending, f.ID)
			sc.mu.Unlock()
			if ch != nil {
				resumed := params["resumeId"] != nil
				resp, _ := json.Marshal(map[string]any{
					"acpSessionId": fmt.Sprintf("fresh-acp-%d", n),
					"resumed":      resumed,
				})
				ch <- rpcResponse{Result: resp}
			}
		}
	}()
	h.scMu.Lock()
	h.sc = sc
	h.scMu.Unlock()
	t.Cleanup(func() {
		h.scMu.Lock()
		h.sc = nil
		h.scMu.Unlock()
		_ = writer.Close()
		_ = reader.Close()
	})

	leadBot, _ := h.botByID("bot-lead")
	resumed1, acp1, _, err := h.connectSpaceSession(context.Background(), sp, sp.ActiveSessionID, leadBot)
	if err != nil {
		t.Fatalf("connectSpaceSession (legacy upgrade): %v", err)
	}
	call1 := <-openCalls
	if _, hasResume := call1["resumeId"]; hasResume {
		t.Fatalf("legacy member state with empty SessionCwd must NOT pass resumeId, got %+v", call1)
	}
	if call1["cwd"] != wantWS {
		t.Fatalf("expected cwd=%q, got %v", wantWS, call1["cwd"])
	}
	if resumed1 {
		t.Fatalf("expected resumed=false on legacy cwd upgrade")
	}
	msAfter1 := h.spaces.memberState(sp.ID, sp.ActiveSessionID, "bot-lead")
	if msAfter1.SessionCwd != wantWS || msAfter1.AcpSessionID != acp1 {
		t.Fatalf("expected persisted SessionCwd=%q and AcpSessionID=%q, got %+v", wantWS, acp1, msAfter1)
	}

	// Second connect in the same working directory should pass resumeId.
	resumed2, _, _, err := h.connectSpaceSession(context.Background(), sp, sp.ActiveSessionID, leadBot)
	if err != nil {
		t.Fatalf("connectSpaceSession (same cwd resume): %v", err)
	}
	call2 := <-openCalls
	if call2["resumeId"] != acp1 {
		t.Fatalf("expected resumeId=%q for matching SessionCwd, got %+v", acp1, call2)
	}
	if !resumed2 {
		t.Fatalf("expected resumed=true when SessionCwd matches")
	}
}

func TestSpaceWithoutMembersSerializesEmptyMemberBotIDs(t *testing.T) {
	h, api := newTestSpaceHost(t)
	h.settings.DefaultAgent = "claude-code"

	// A space with only a dedicated Leader agent has no member bots; memberBotIds
	// must still serialize as [] so the page can iterate it without guarding.
	for _, in := range []SpaceInput{
		{Name: "仅超管", LeaderMode: "agent", LeaderName: "超管", LeaderAgentID: "claude-code"},
		{Name: "空成员", LeaderMode: "agent", LeaderName: "超管", LeaderAgentID: "claude-code", MemberBotIDs: []string{}},
	} {
		sp, err := api.CreateSpace(in)
		if err != nil {
			t.Fatalf("CreateSpace(%s): %v", in.Name, err)
		}
		assertMemberBotIDsNotNull(t, "create", sp)
		if got, ok := h.spaces.get(sp.ID); !ok {
			t.Fatalf("space %s missing from store", sp.ID)
		} else {
			assertMemberBotIDsNotNull(t, "get", got)
		}
	}

	for _, sp := range api.Bootstrap().Spaces {
		assertMemberBotIDsNotNull(t, "bootstrap", sp)
	}
	for _, sp := range h.spaces.list() {
		assertMemberBotIDsNotNull(t, "list", sp)
	}
}

func assertMemberBotIDsNotNull(t *testing.T, label string, sp Space) {
	t.Helper()
	b, err := json.Marshal(sp)
	if err != nil {
		t.Fatalf("%s: marshal space %s: %v", label, sp.ID, err)
	}
	var raw struct {
		MemberBotIDs *[]string `json:"memberBotIds"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("%s: unmarshal space %s: %v", label, sp.ID, err)
	}
	if raw.MemberBotIDs == nil {
		t.Fatalf("%s: space %s serialized memberBotIds as null: %s", label, sp.ID, b)
	}
}

func TestSpaceMemberOverridesIndependence(t *testing.T) {
	h, api := newTestSpaceHost(t)

	// Give the three bots explicit default models and thought levels.
	s := h.getSettings()
	s.Bots = []Bot{
		{
			ID:              "bot-lead",
			Name:            "架构师",
			AgentID:         "claude-code",
			ModelConfigID:   "model",
			ModelValue:      "claude-sonnet",
			ThoughtConfigID: "thought_level",
			ThoughtValue:    "medium",
			Enabled:         true,
		},
		{
			ID:              "bot-fe",
			Name:            "前端",
			AgentID:         "claude-code",
			ModelConfigID:   "model",
			ModelValue:      "claude-sonnet",
			ThoughtConfigID: "thought_level",
			ThoughtValue:    "low",
			Enabled:         true,
		},
		{
			ID:              "bot-qa",
			Name:            "测试",
			AgentID:         "claude-code",
			ModelConfigID:   "model",
			ModelValue:      "claude-haiku",
			ThoughtConfigID: "thought_level",
			ThoughtValue:    "low",
			Enabled:         true,
		},
	}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings initial: %v", err)
	}

	// Create a space where:
	// - bot-lead overrides BOTH model and thought
	// - bot-fe overrides ONLY model (thought follows Bot)
	// - bot-qa follows Bot for both
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "独立模型测试空间",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe", "bot-qa"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-lead": {
				ModelConfigID:   "model",
				ModelValue:      "claude-opus",
				ThoughtConfigID: "thought_level",
				ThoughtValue:    "max",
			},
			"bot-fe": {
				ModelConfigID: "model",
				ModelValue:    "claude-opus",
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	// 1. Verify resolveSpaceActor & spaceMembersLive apply space overrides over Bot defaults.
	leadActor, isLead, _, ok := h.resolveSpaceActor(sp, "bot-lead")
	if !ok || !isLead || leadActor.ModelValue != "claude-opus" || leadActor.ThoughtValue != "max" {
		t.Fatalf("unexpected bot-lead actor: %+v (isLead=%v ok=%v)", leadActor, isLead, ok)
	}
	feActor, _, _, ok := h.resolveSpaceActor(sp, "bot-fe")
	if !ok || feActor.ModelValue != "claude-opus" || feActor.ThoughtValue != "low" {
		t.Fatalf("unexpected bot-fe actor: %+v", feActor)
	}
	qaActor, _, _, ok := h.resolveSpaceActor(sp, "bot-qa")
	if !ok || qaActor.ModelValue != "claude-haiku" || qaActor.ThoughtValue != "low" {
		t.Fatalf("unexpected bot-qa actor: %+v", qaActor)
	}

	// Verify Bot settings themselves were NOT mutated by creating the space override.
	if b, _ := h.botByID("bot-lead"); b.ModelValue != "claude-sonnet" || b.ThoughtValue != "medium" {
		t.Fatalf("Bot settings mutated unexpectedly: %+v", b)
	}

	// Seed synthetic live sessions in the space runtime to verify selective session recycling.
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	h.spaceMu.Lock()
	h.spaceRuntimes[runKey] = &spaceRuntime{
		sessions: map[string]*spaceMemberSession{
			"bot-lead": {botID: "bot-lead", status: "ready", pending: map[string]bool{}},
			"bot-fe":   {botID: "bot-fe", status: "ready", pending: map[string]bool{}},
			"bot-qa":   {botID: "bot-qa", status: "ready", pending: map[string]bool{}},
		},
	}
	h.spaceMu.Unlock()

	// 2. Mutate ALL three bots' model & thought in global Settings.
	s2 := h.getSettings()
	s2.Bots = append([]Bot(nil), s2.Bots...)
	for i := range s2.Bots {
		s2.Bots[i].ModelValue = "claude-sonnet-next"
		s2.Bots[i].ThoughtValue = "high"
	}
	if _, err := api.SaveSettings(s2); err != nil {
		t.Fatalf("SaveSettings update bots: %v", err)
	}

	// Reload space and verify custom overrides were NOT overwritten!
	spAfterBotEdit, ok := h.spaces.get(sp.ID)
	if !ok {
		t.Fatal("space missing after SaveSettings")
	}
	if ov := spAfterBotEdit.MemberOverrides["bot-lead"]; ov.ModelValue != "claude-opus" || ov.ThoughtValue != "max" {
		t.Fatalf("bot-lead space override was overwritten by bot edit: %+v", ov)
	}
	if ov := spAfterBotEdit.MemberOverrides["bot-fe"]; ov.ModelValue != "claude-opus" || ov.ThoughtValue != "" {
		t.Fatalf("bot-fe space override was corrupted by bot edit: %+v", ov)
	}

	// Verify effective resolved configs:
	// - bot-lead keeps both overrides
	// - bot-fe keeps custom model, inherits updated thought "high"
	// - bot-qa inherits both updated model and thought
	if a, _, _, _ := h.resolveSpaceActor(spAfterBotEdit, "bot-lead"); a.ModelValue != "claude-opus" || a.ThoughtValue != "max" {
		t.Fatalf("bot-lead effective config changed unexpectedly: %+v", a)
	}
	if a, _, _, _ := h.resolveSpaceActor(spAfterBotEdit, "bot-fe"); a.ModelValue != "claude-opus" || a.ThoughtValue != "high" {
		t.Fatalf("bot-fe effective config wrong: %+v", a)
	}
	if a, _, _, _ := h.resolveSpaceActor(spAfterBotEdit, "bot-qa"); a.ModelValue != "claude-sonnet-next" || a.ThoughtValue != "high" {
		t.Fatalf("bot-qa effective config wrong: %+v", a)
	}

	// Verify live session recycling:
	// - bot-lead (fully customized) stayed live!
	// - bot-fe (thought inherited) and bot-qa (both inherited) were closed to pick up new settings.
	h.spaceMu.Lock()
	rt := h.spaceRuntimes[runKey]
	_, leadAlive := rt.sessions["bot-lead"]
	_, feAlive := rt.sessions["bot-fe"]
	_, qaAlive := rt.sessions["bot-qa"]
	h.spaceMu.Unlock()
	if !leadAlive {
		t.Fatal("expected fully-overridden bot-lead session to stay untouched when Bot settings changed")
	}
	if feAlive || qaAlive {
		t.Fatalf("expected bot-fe and bot-qa sessions to recycle on inherited setting change (feAlive=%v qaAlive=%v)", feAlive, qaAlive)
	}

	// 3. Updating space override closes only the member whose override changed and does NOT alter Bot settings.
	updated, err := api.UpdateSpace(sp.ID, SpaceInput{
		Name:         sp.Name,
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
		MemberOverrides: map[string]SpaceMemberOverride{
			"bot-lead": {
				ModelConfigID:   "model",
				ModelValue:      "claude-opus-2",
				ThoughtConfigID: "thought_level",
				ThoughtValue:    "max",
			},
			"bot-qa": { // removed member -> must be pruned
				ModelConfigID: "model",
				ModelValue:    "stale-model",
			},
		},
	})
	if err != nil {
		t.Fatalf("UpdateSpace: %v", err)
	}
	if _, hasRemoved := updated.MemberOverrides["bot-qa"]; hasRemoved {
		t.Fatal("expected removed member override to be pruned")
	}
	if b, _ := h.botByID("bot-lead"); b.ModelValue != "claude-sonnet-next" {
		t.Fatalf("UpdateSpace must not touch Bot settings, got %+v", b)
	}
	h.spaceMu.Lock()
	_, leadAliveAfterOverrideEdit := h.spaceRuntimes[runKey].sessions["bot-lead"]
	h.spaceMu.Unlock()
	if leadAliveAfterOverrideEdit {
		t.Fatal("expected bot-lead session to be recycled after its space override changed")
	}

	// 4. Switching a Bot's underlying AgentID drops stale space overrides from the previous agent.
	s3 := h.getSettings()
	s3.Bots = append([]Bot(nil), s3.Bots...)
	for i := range s3.Bots {
		if s3.Bots[i].ID == "bot-lead" {
			s3.Bots[i].AgentID = "codex"
		}
	}
	if _, err := api.SaveSettings(s3); err != nil {
		t.Fatalf("SaveSettings change agentId: %v", err)
	}
	spAfterAgentSwitch, _ := h.spaces.get(sp.ID)
	if _, stillHas := spAfterAgentSwitch.MemberOverrides["bot-lead"]; stillHas {
		t.Fatalf("expected stale override to be cleared when Bot switched AgentID, got %+v", spAfterAgentSwitch.MemberOverrides)
	}
}

func TestSpaceCancelForceStopAndConnectingCleanup(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "急停测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	connectCancelled := false
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.sessions["bot-lead"] = &spaceMemberSession{
		botID:   "bot-lead",
		status:  "running",
		pending: map[string]bool{},
		activeRun: &spaceRun{
			runID:     "run-stuck",
			spaceID:   sp.ID,
			sessionID: sp.ActiveSessionID,
			botID:     "bot-lead",
			botName:   "架构师",
			startedAt: now() - 2000,
			cancelGen: rt.cancelGen,
		},
		queue: []*spaceInvoke{{runID: "run-q1", botID: "bot-lead", source: "mention", instruction: "排队任务", triggerSeq: 77, messageID: "msg-queued"}},
	}
	rt.sessions["bot-fe"] = &spaceMemberSession{
		botID:         "bot-fe",
		status:        "connecting",
		connecting:    make(chan struct{}),
		connectCancel: func() { connectCancelled = true },
		pending:       map[string]bool{},
	}
	rt.pendingDispatches["disp-1"] = &spacePendingDispatch{
		id:        "disp-1",
		spaceID:   sp.ID,
		sessionID: sp.ActiveSessionID,
		entries:   []SpaceDispatchEntry{{RunID: "r1", BotID: "bot-fe", BotName: "前端", Task: "改按钮"}},
	}
	h.spaceMu.Unlock()

	// CancelSpaceSession cancels connecting members, clears queues & pending dispatches,
	// and forcibly terminates stuck runs when sidecar is absent or on double-stop.
	if err := api.CancelSpaceSession(context.Background(), sp.ID, sp.ActiveSessionID); err != nil {
		t.Fatalf("CancelSpaceSession: %v", err)
	}
	if !connectCancelled {
		t.Fatal("expected connecting member's connectCancel to be invoked")
	}

	detail, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	if len(detail.QueuedTasks) != 0 {
		t.Fatalf("expected queued tasks cleared, got %+v", detail.QueuedTasks)
	}
	if len(detail.PendingDispatches) != 0 {
		t.Fatalf("expected pending dispatches cleared, got %+v", detail.PendingDispatches)
	}
	foundCancelledEnd := false
	foundQueuedCancelMeta := false
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "bot_run_end" && ev["runId"] == "run-stuck" && ev["stopReason"] == "cancelled" {
			foundCancelledEnd = true
		}
		if ev["type"] == "notice" {
			ids := spaceStringSlice(ev, "cancelledMessageIds")
			seqs := spaceInt64Slice(ev, "cancelledMessageSeqs")
			if len(ids) == 1 && ids[0] == "msg-queued" && len(seqs) == 1 && seqs[0] == 77 {
				foundQueuedCancelMeta = true
			}
		}
	}
	if !foundCancelledEnd {
		t.Fatal("expected forced-stop bot_run_end with stopReason=cancelled for run-stuck")
	}
	if !foundQueuedCancelMeta {
		t.Fatal("expected cancel session notice to record cancelled queued message metadata")
	}
}

func TestSpaceDispatchApprovalGate(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:            "审批闸门测试",
		LeaderMode:      "bot",
		LeadBotID:       "bot-lead",
		MemberBotIDs:    []string{"bot-lead", "bot-fe", "bot-qa"},
		ApproveDispatch: true,
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	if !sp.ApproveDispatch {
		t.Fatal("expected ApproveDispatch=true to persist on Space")
	}

	// Simulate Leader finishing a run with a 2-worker <dispatch> block.
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	leadRun := &spaceRun{
		runID:     "run-lead-1",
		spaceID:   sp.ID,
		sessionID: sp.ActiveSessionID,
		botID:     "bot-lead",
		botName:   "架构师",
		isLead:    true,
		source:    "lead",
		startedAt: now() - 500,
		cancelGen: rt.cancelGen,
		handoffs:  map[string]*spaceHandoff{},
	}
	leadRun.textBuf.WriteString("方案如下：\n<dispatch>\n[{\"to\": \"bot-fe\", \"task\": \"实现前端页面\"}, {\"to\": \"bot-qa\", \"task\": \"编写测试用例\"}]\n</dispatch>")
	rt.sessions["bot-lead"] = &spaceMemberSession{
		botID:     "bot-lead",
		status:    "running",
		pending:   map[string]bool{},
		activeRun: leadRun,
	}
	h.spaceMu.Unlock()

	h.finishSpaceRun(sp.ID, sp.ActiveSessionID, "bot-lead", Event{"type": "turn_end", "stopReason": "end_turn"})

	// Workers must NOT have started yet; proposal must sit in PendingDispatches.
	detail, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	if len(detail.PendingDispatches) != 1 {
		t.Fatalf("expected 1 pending dispatch, got %+v", detail.PendingDispatches)
	}
	pd := detail.PendingDispatches[0]
	if len(pd.Entries) != 2 {
		t.Fatalf("expected 2 proposed entries, got %+v", pd.Entries)
	}
	h.spaceMu.Lock()
	batchCountBefore := len(h.spaceRuntimes[runKey].batches)
	h.spaceMu.Unlock()
	if batchCountBefore != 0 {
		t.Fatalf("expected 0 active batches before approval, got %d", batchCountBefore)
	}

	// Rejecting without reason discards the proposal cleanly without starting workers.
	if err := api.RejectSpaceDispatch(context.Background(), sp.ID, sp.ActiveSessionID, pd.ID, ""); err != nil {
		t.Fatalf("RejectSpaceDispatch: %v", err)
	}
	detailAfterReject, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace after reject: %v", err)
	}
	if len(detailAfterReject.PendingDispatches) != 0 {
		t.Fatalf("expected pending dispatches cleared after reject, got %+v", detailAfterReject.PendingDispatches)
	}

	// Seed another proposal and approve ONLY the first entry.
	h.spaceMu.Lock()
	rt = h.spaceRuntimeLocked(runKey)
	rt.pendingDispatches["disp-2"] = &spacePendingDispatch{
		id:          "disp-2",
		spaceID:     sp.ID,
		sessionID:   sp.ActiveSessionID,
		leaderBotID: "bot-lead",
		leaderName:  "架构师",
		hop:         1,
		chainID:     "chain-2",
		cancelGen:   rt.cancelGen,
		createdAt:   now(),
		entries: []SpaceDispatchEntry{
			{RunID: "run-w1", BotID: "bot-fe", BotName: "前端", Task: "实现前端"},
			{RunID: "run-w2", BotID: "bot-qa", BotName: "测试", Task: "跳过此项"},
		},
	}
	h.spaceMu.Unlock()

	if err := api.ApproveSpaceDispatch(context.Background(), sp.ID, sp.ActiveSessionID, "disp-2", []string{"run-w1"}); err != nil {
		t.Fatalf("ApproveSpaceDispatch: %v", err)
	}
	detailAfterApprove, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace after approve: %v", err)
	}
	if len(detailAfterApprove.PendingDispatches) != 0 {
		t.Fatalf("expected pending dispatches cleared after approve")
	}
	foundDispatchEvent := false
	for _, ev := range spaceTestTranscript(t, api, detailAfterApprove) {
		if ev["type"] == "space_dispatch" {
			if arr, ok := ev["dispatches"].([]any); ok && len(arr) == 1 {
				if first, ok := arr[0].(map[string]any); ok && first["runId"] == "run-w1" {
					foundDispatchEvent = true
				}
			}
		}
	}
	if !foundDispatchEvent {
		t.Fatal("expected space_dispatch event containing only the approved entry run-w1")
	}
}

func TestSpaceQueuedMessageIdentityAndCancellationMetadata(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "排队渲染测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sessionID := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sessionID)

	blockedMsg, err := h.emitSpace(runKey, Event{
		"type": "user_message", "id": "msg-cancel", "blocks": []Block{{"type": "text", "text": "有问题的地方先记录下来。"}}, "t": now(),
	})
	if err != nil || len(blockedMsg) != 1 {
		t.Fatalf("emit user_message: %v %+v", err, blockedMsg)
	}
	blockedSeq := eventSeq(blockedMsg[0])
	internalMsg, err := h.emitSpace(runKey, Event{
		"type": "user_message", "id": "msg-internal", "blocks": []Block{{"type": "text", "text": "内部任务"}}, "t": now(),
	})
	if err != nil || len(internalMsg) != 1 {
		t.Fatalf("emit internal user_message: %v %+v", err, internalMsg)
	}
	internalSeq := eventSeq(internalMsg[0])

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.sessions["bot-lead"] = &spaceMemberSession{
		botID:   "bot-lead",
		status:  "running",
		pending: map[string]bool{},
		activeRun: &spaceRun{
			runID: "run-active", spaceID: sp.ID, sessionID: sessionID, botID: "bot-lead", botName: "架构师", startedAt: now(),
		},
		queue: []*spaceInvoke{
			{runID: "q-user", botID: "bot-lead", source: "mention", instruction: "有问题的地方先记录下来。", triggerSeq: blockedSeq, messageID: "msg-cancel"},
			{runID: "q-internal", botID: "bot-lead", source: "callback", instruction: "内部汇总", triggerSeq: internalSeq, messageID: "msg-internal"},
		},
	}
	h.spaceMu.Unlock()

	detail, err := api.OpenSpace(sp.ID, sessionID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	if len(detail.QueuedTasks) != 2 {
		t.Fatalf("expected 2 queued tasks, got %+v", detail.QueuedTasks)
	}
	if detail.QueuedTasks[0].MessageID != "msg-cancel" || detail.QueuedTasks[0].TriggerSeq != blockedSeq {
		t.Fatalf("queued task missing message identity: %+v", detail.QueuedTasks[0])
	}
	if detail.QueuedTasks[1].MessageID != "msg-internal" || detail.QueuedTasks[1].TriggerSeq != internalSeq {
		t.Fatalf("internal queued task missing identity: %+v", detail.QueuedTasks[1])
	}

	if err := api.CancelSpaceQueuedTask(context.Background(), sp.ID, sessionID, "bot-lead", "q-user"); err != nil {
		t.Fatalf("CancelSpaceQueuedTask(q-user): %v", err)
	}
	detail, err = api.OpenSpace(sp.ID, sessionID)
	if err != nil {
		t.Fatalf("OpenSpace after user cancel: %v", err)
	}
	foundUserCancel := false
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] != "notice" {
			continue
		}
		ids := spaceStringSlice(ev, "cancelledMessageIds")
		seqs := spaceInt64Slice(ev, "cancelledMessageSeqs")
		if len(ids) == 1 && ids[0] == "msg-cancel" && len(seqs) == 1 && seqs[0] == blockedSeq {
			foundUserCancel = true
		}
	}
	if !foundUserCancel {
		t.Fatalf("cancelled user queue notice missing cancelled message metadata: %+v", spaceTestTranscript(t, api, detail))
	}
	foundNoticeSummary := false
	for _, item := range detail.Items {
		if item.Kind == "notice" && len(item.CancelledMessageIDs) == 1 && item.CancelledMessageIDs[0] == "msg-cancel" &&
			len(item.CancelledMessageSeqs) == 1 && item.CancelledMessageSeqs[0] == blockedSeq {
			foundNoticeSummary = true
			break
		}
	}
	if !foundNoticeSummary {
		t.Fatalf("v2 notice summary missing cancellation metadata: %+v", detail.Items)
	}

	if err := api.CancelSpaceQueuedTask(context.Background(), sp.ID, sessionID, "bot-lead", "q-internal"); err != nil {
		t.Fatalf("CancelSpaceQueuedTask(q-internal): %v", err)
	}
	detail, err = api.OpenSpace(sp.ID, sessionID)
	if err != nil {
		t.Fatalf("OpenSpace after internal cancel: %v", err)
	}
	for _, item := range detail.Items {
		if item.Kind == "notice" && len(item.CancelledMessageIDs) > 0 {
			if len(item.CancelledMessageIDs) > 1 || item.CancelledMessageIDs[0] == "msg-internal" {
				t.Fatalf("internal queued task must not expose cancellation metadata: %+v", item)
			}
		}
	}
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "notice" {
			ids := spaceStringSlice(ev, "cancelledMessageIds")
			for _, id := range ids {
				if id == "msg-internal" {
					t.Fatalf("internal cancellation notice leaked message metadata: %+v", ev)
				}
			}
		}
	}
}

func TestSpaceQueuedMessageStartKeepsTriggerMessageId(t *testing.T) {
	h, api := newTestSpaceHost(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe}}
	_ = captureSpacePrompts(t, h)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "排队启动测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sessionID := sp.ActiveSessionID
	runKey := spaceRunKey(sp.ID, sessionID)

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.sessions["bot-lead"] = &spaceMemberSession{
		botID:   "bot-lead",
		status:  "running",
		pending: map[string]bool{},
		activeRun: &spaceRun{
			runID: "run-active", spaceID: sp.ID, sessionID: sessionID, botID: "bot-lead", botName: "架构师", startedAt: now(),
		},
	}
	h.spaceMu.Unlock()

	if err := api.SendSpace(context.Background(), sp.ID, sessionID, []Block{{"type": "text", "text": "排队后再启动"}}, ""); err != nil {
		t.Fatalf("SendSpace: %v", err)
	}

	var detail SpaceDetail
	var queued SpaceQueuedTask
	deadline := time.Now().Add(3 * time.Second)
	for {
		detail, err = api.OpenSpace(sp.ID, sessionID)
		if err != nil {
			t.Fatalf("OpenSpace while queued: %v", err)
		}
		if len(detail.QueuedTasks) == 1 {
			queued = detail.QueuedTasks[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("send did not enqueue behind busy member: %+v", detail.QueuedTasks)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var msgID string
	var msgSeq int64
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "user_message" {
			msgID, _ = ev["id"].(string)
			msgSeq = eventSeq(ev)
		}
	}
	if msgID == "" || queued.MessageID != msgID || queued.TriggerSeq != msgSeq {
		t.Fatalf("queued task identity mismatch: msgID=%q seq=%d task=%+v", msgID, msgSeq, queued)
	}
	for _, ev := range spaceTestTranscript(t, api, detail) {
		if ev["type"] == "bot_run_start" {
			t.Fatalf("queued message must not start a run before dequeue: %+v", ev)
		}
	}

	h.spaceMu.Lock()
	rt = h.spaceRuntimes[runKey]
	sess := rt.sessions["bot-lead"]
	sess.activeRun = nil
	sess.status = "idle"
	h.spaceMu.Unlock()
	h.pumpSpaceQueue(sp.ID, sessionID, "bot-lead")

	deadline = time.Now().Add(3 * time.Second)
	for {
		detail, err = api.OpenSpace(sp.ID, sessionID)
		if err != nil {
			t.Fatalf("OpenSpace after pump: %v", err)
		}
		for _, ev := range spaceTestTranscript(t, api, detail) {
			if ev["type"] == "bot_run_start" {
				if ev["runId"] != queued.RunID || ev["triggerMessageId"] != msgID {
					t.Fatalf("dequeued run missing triggerMessageId: runId=%v trigger=%v want=%q", ev["runId"], ev["triggerMessageId"], msgID)
				}
				goto started
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("dequeued task did not emit bot_run_start")
		}
		time.Sleep(10 * time.Millisecond)
	}
started:
	for _, item := range detail.Items {
		if item.Kind == "bot_run" && item.ItemID == queued.RunID && item.TriggerMessageID != msgID {
			t.Fatalf("v2 run summary missing triggerMessageId: %+v", item)
		}
	}
}

func TestSpaceQueueVisibilityCancelAndSteer(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "队列管理测试",
		LeaderMode:   "bot",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	rt.sessions["bot-lead"] = &spaceMemberSession{
		botID:   "bot-lead",
		status:  "running",
		pending: map[string]bool{},
		activeRun: &spaceRun{
			runID:     "run-active",
			spaceID:   sp.ID,
			sessionID: sp.ActiveSessionID,
			botID:     "bot-lead",
			botName:   "架构师",
			startedAt: now(),
			cancelGen: rt.cancelGen,
		},
		queue: []*spaceInvoke{
			{runID: "q-1", botID: "bot-lead", source: "lead", instruction: "第一条排队任务"},
			{runID: "q-2", botID: "bot-lead", source: "mention", instruction: "第二条排队任务"},
			{runID: "q-3", botID: "bot-lead", source: "lead", instruction: "紧急插队任务"},
		},
	}
	h.spaceMu.Unlock()

	detail, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	if len(detail.QueuedTasks) != 3 || detail.QueuedTasks[0].RunID != "q-1" || detail.QueuedTasks[2].Position != 3 {
		t.Fatalf("unexpected initial queued tasks: %+v", detail.QueuedTasks)
	}

	// Cancel q-1 and verify remaining order.
	if err := api.CancelSpaceQueuedTask(context.Background(), sp.ID, sp.ActiveSessionID, "bot-lead", "q-1"); err != nil {
		t.Fatalf("CancelSpaceQueuedTask: %v", err)
	}
	detail2, _ := api.OpenSpace(sp.ID, sp.ActiveSessionID)
	if len(detail2.QueuedTasks) != 2 || detail2.QueuedTasks[0].RunID != "q-2" || detail2.QueuedTasks[0].Position != 1 {
		t.Fatalf("unexpected queued tasks after cancel: %+v", detail2.QueuedTasks)
	}

	// Steer q-3 to the front of the queue WITHOUT cancelling the active run (turn-boundary steer).
	if err := api.SteerSpaceQueuedTask(context.Background(), sp.ID, sp.ActiveSessionID, "bot-lead", "q-3"); err != nil {
		t.Fatalf("SteerSpaceQueuedTask: %v", err)
	}
	h.spaceMu.Lock()
	sess := h.spaceRuntimes[runKey].sessions["bot-lead"]
	if sess == nil || len(sess.queue) != 2 || sess.queue[0].runID != "q-3" || sess.cancelRequestedAt != 0 {
		h.spaceMu.Unlock()
		t.Fatalf("expected q-3 promoted to queue head without cancelRequestedAt, got sess=%+v", sess)
	}
	h.spaceMu.Unlock()

	// Explicit interrupt promotes q-2 and marks active run as cancelling.
	if err := api.InterruptSpaceQueuedTask(context.Background(), sp.ID, sp.ActiveSessionID, "bot-lead", "q-2"); err != nil {
		t.Fatalf("InterruptSpaceQueuedTask: %v", err)
	}
	h.spaceMu.Lock()
	sess = h.spaceRuntimes[runKey].sessions["bot-lead"]
	if sess == nil || len(sess.queue) != 2 || sess.queue[0].runID != "q-2" || sess.cancelRequestedAt == 0 {
		h.spaceMu.Unlock()
		t.Fatalf("expected q-2 promoted to queue head with cancelRequestedAt set, got sess=%+v", sess)
	}
	h.spaceMu.Unlock()
}

// pi-acp reports a failed pi turn as a bare end_turn; the sidecar recovers the
// reason from pi's session file and, for a space run, hands it over as
// turn_end.error. That must fail the run and suppress the generic "empty reply"
// notice + retry that an errorless empty end_turn would trigger.
func TestSpaceAgentErrorFailsRunWithoutEmptyTurnRetry(t *testing.T) {
	const piError = "Connection error.: bad port"
	for _, tc := range []struct {
		name       string
		agentError string
		wantEmpty  bool
	}{
		{name: "with agent error", agentError: piError},
		{name: "empty end_turn only", wantEmpty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, api := newTestSpaceHost(t)
			sp, err := api.CreateSpace(SpaceInput{
				Name:         "agent 错误",
				LeaderMode:   "bot",
				LeadBotID:    "bot-lead",
				MemberBotIDs: []string{"bot-lead", "bot-fe"},
			})
			if err != nil {
				t.Fatalf("CreateSpace: %v", err)
			}
			runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
			h.spaceMu.Lock()
			rt := h.spaceRuntimeLocked(runKey)
			run := &spaceRun{
				runID:     "run-err",
				spaceID:   sp.ID,
				sessionID: sp.ActiveSessionID,
				botID:     "bot-lead",
				botName:   "Lead",
				isLead:    true,
				source:    "lead",
				startedAt: now() - 200,
				cancelGen: rt.cancelGen,
				handoffs:  map[string]*spaceHandoff{},
			}
			rt.sessions["bot-lead"] = &spaceMemberSession{
				botID:     "bot-lead",
				status:    "running",
				pending:   map[string]bool{},
				activeRun: run,
			}
			h.spaceMu.Unlock()

			turnEnd := Event{"type": "turn_end", "stopReason": "end_turn"}
			if tc.agentError != "" {
				turnEnd["error"] = tc.agentError
			}
			h.finishSpaceRun(sp.ID, sp.ActiveSessionID, "bot-lead", turnEnd)

			detail, err := api.OpenSpace(sp.ID, sp.ActiveSessionID)
			if err != nil {
				t.Fatalf("OpenSpace: %v", err)
			}
			sawRunEnd, sawEmptyNotice := false, false
			for _, ev := range spaceTestTranscript(t, api, detail) {
				switch ev["type"] {
				case "bot_run_end":
					if ev["runId"] != "run-err" {
						continue
					}
					got, _ := ev["error"].(string)
					if got != tc.agentError {
						t.Fatalf("bot_run_end error = %q, want %q", got, tc.agentError)
					}
					sawRunEnd = true
				case "notice":
					if text, _ := ev["text"].(string); strings.Contains(text, "本次回复为空") {
						sawEmptyNotice = true
					}
				}
			}
			if !sawRunEnd {
				t.Fatal("missing bot_run_end for the failed run")
			}
			if sawEmptyNotice != tc.wantEmpty {
				t.Fatalf("empty-turn notice = %v, want %v", sawEmptyNotice, tc.wantEmpty)
			}
			h.spaceMu.Lock()
			pendingRetries := h.spaceRuntimes[runKey].pendingRetries
			h.spaceMu.Unlock()
			if tc.wantEmpty && pendingRetries != 1 {
				t.Fatalf("empty turn should schedule one retry, got %d", pendingRetries)
			}
			if !tc.wantEmpty && pendingRetries != 0 {
				t.Fatalf("failed run must not be retried as an empty turn, got %d", pendingRetries)
			}
		})
	}
}

func TestSpaceSessionsIsolateCwdAndSessionMemory(t *testing.T) {
	h, api := newTestSpaceHost(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe}}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "多任务协作空间",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sess1ID := sp.ActiveSessionID
	sess2, err := api.NewSpaceSession(sp.ID, "第二任务")
	if err != nil {
		t.Fatalf("NewSpaceSession: %v", err)
	}

	if _, err := api.SaveSpaceFiles(sp.ID, "# 章程", "# 空间总记忆\n全空间通用规范：严格审查", defaultSpaceLeaderPrompt); err != nil {
		t.Fatalf("SaveSpaceFiles: %v", err)
	}
	if _, err := api.SaveSpaceSessionMemory(sp.ID, sess1ID, "# 会话 1 记忆\n专属任务 Alpha 细节"); err != nil {
		t.Fatalf("SaveSpaceSessionMemory(sess1): %v", err)
	}
	if _, err := api.SaveSpaceSessionMemory(sp.ID, sess2.ID, "# 会话 2 记忆\n专属任务 Beta 细节"); err != nil {
		t.Fatalf("SaveSpaceSessionMemory(sess2): %v", err)
	}

	calls := captureSpacePrompts(t, h)
	h.invokeSpaceBotWithRelease(context.Background(), sp.ID, sess1ID, "bot-lead", "run-s1", "lead", "推进 Alpha", nil, 0, "", "", 0, currentSpaceCancelGen, "chain-s1", nil)
	h.invokeSpaceBotWithRelease(context.Background(), sp.ID, sess2.ID, "bot-lead", "run-s2", "lead", "推进 Beta", nil, 0, "", "", 0, currentSpaceCancelGen, "chain-s2", nil)

	var openCwds []string
	var prompts []string
	for len(calls) > 0 {
		call := <-calls
		if cwd, ok := call["cwd"].(string); ok {
			openCwds = append(openCwds, cwd)
		}
		if blocks, ok := call["blocks"].([]any); ok && len(blocks) > 0 {
			if blk, ok := blocks[0].(map[string]any); ok {
				if text, ok := blk["text"].(string); ok {
					prompts = append(prompts, text)
				}
			}
		}
	}

	wantWS1 := filepath.Join(sp.Dir, "sessions", sess1ID, "workspace")
	wantWS2 := filepath.Join(sp.Dir, "sessions", sess2.ID, "workspace")
	if len(openCwds) != 2 || openCwds[0] != wantWS1 || openCwds[1] != wantWS2 {
		t.Fatalf("expected isolated per-session open cwds [%q %q], got %+v", wantWS1, wantWS2, openCwds)
	}
	if len(prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	if !strings.Contains(prompts[0], "全空间通用规范：严格审查") || !strings.Contains(prompts[0], "专属任务 Alpha 细节") || strings.Contains(prompts[0], "专属任务 Beta 细节") {
		t.Fatalf("session 1 prompt should receive space summary + session 1 memory only:\n%s", prompts[0])
	}
	if !strings.Contains(prompts[1], "全空间通用规范：严格审查") || !strings.Contains(prompts[1], "专属任务 Beta 细节") || strings.Contains(prompts[1], "专属任务 Alpha 细节") {
		t.Fatalf("session 2 prompt should receive space summary + session 2 memory only:\n%s", prompts[1])
	}
	// Verify SessionMemoryHash was persisted on member state for both sessions.
	if h.spaces.memberState(sp.ID, sess1ID, "bot-lead").SessionMemoryHash == "" {
		t.Fatalf("expected SessionMemoryHash persisted for session 1")
	}
	if h.spaces.memberState(sp.ID, sess2.ID, "bot-lead").SessionMemoryHash == "" {
		t.Fatalf("expected SessionMemoryHash persisted for session 2")
	}
}

func TestSpaceUpgradeExposesNonEmptyLegacyWorkspaceInPrompt(t *testing.T) {
	h, api := newTestSpaceHost(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.presets = []preset{{ID: "claude-code", Name: "Claude Code", Command: exe, Probe: exe}}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "升级旧空间",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sessID := sp.ActiveSessionID

	// On Unix, verify session root keeps 0o700 permission instead of being widened to 0o755.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(sp.Dir, "sessions", sessID))
		if err != nil {
			t.Fatalf("stat session dir: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("session dir perm = %o, want 700", perm)
		}
	}

	// Simulate an upgraded legacy space whose pre-upgrade artifacts remain in <sp.Dir>/workspace.
	legacyWS := filepath.Join(sp.Dir, "workspace")
	legacyArtifact := filepath.Join(legacyWS, "outputs", "plan-v1.md")
	if err := os.MkdirAll(filepath.Dir(legacyArtifact), 0o755); err != nil {
		t.Fatalf("mkdir legacy outputs: %v", err)
	}
	if err := os.WriteFile(legacyArtifact, []byte("# 旧方案 v1\n"), 0o644); err != nil {
		t.Fatalf("write legacy artifact: %v", err)
	}

	// Simulate a persisted pre-upgrade member state pointing at the old shared workspace cwd.
	h.spaces.setMemberState(sp.ID, sessID, "bot-lead", func(s *SpaceMemberState) {
		s.AcpSessionID = "legacy-acp-session"
		s.SessionCwd = legacyWS
		s.RosterHash = "old-roster-hash"
	})

	// Both Leader and Worker prompts should include the legacy shared workspace path when non-empty.
	sf, err := h.ensureSpaceFiles(sp)
	if err != nil {
		t.Fatalf("ensureSpaceFiles: %v", err)
	}
	ssf, err := h.ensureSpaceSessionFiles(sp, sessID)
	if err != nil {
		t.Fatalf("ensureSpaceSessionFiles: %v", err)
	}
	workerBot, _ := h.botByID("bot-fe")
	workerHashes := computeSpacePromptHashes(sp, sf, ssf, BotFiles{BotID: workerBot.ID}, false, false)
	workerPrompt := buildSpaceMemberPrompt(sp, workerBot, sf, ssf, BotFiles{BotID: workerBot.ID}, SpaceMemberState{}, workerHashes, true, "", "dispatch", "继续修改 outputs/plan-v1.md")
	if !strings.Contains(workerPrompt, "历史共享工作区") || !strings.Contains(workerPrompt, legacyWS) {
		t.Fatalf("worker prompt should mention non-empty legacy shared workspace %q:\n%s", legacyWS, workerPrompt)
	}

	// End-to-end invoke for Leader: cwd switches to isolated session workspace, fresh context exposes legacyWS,
	// and pre-upgrade files remain intact on disk.
	calls := captureSpacePrompts(t, h)
	h.invokeSpaceBotWithRelease(context.Background(), sp.ID, sessID, "bot-lead", "run-legacy", "lead", "继续改 outputs/plan-v1.md", nil, 0, "", "", 0, currentSpaceCancelGen, "chain-legacy", nil)

	var openCwd, promptText string
	for len(calls) > 0 {
		call := <-calls
		if cwd, ok := call["cwd"].(string); ok {
			openCwd = cwd
		}
		if blocks, ok := call["blocks"].([]any); ok && len(blocks) > 0 {
			if blk, ok := blocks[0].(map[string]any); ok {
				if text, ok := blk["text"].(string); ok {
					promptText = text
				}
			}
		}
	}
	wantSessionWS := filepath.Join(sp.Dir, "sessions", sessID, "workspace")
	if openCwd != wantSessionWS {
		t.Fatalf("open cwd = %q, want %q", openCwd, wantSessionWS)
	}
	if !strings.Contains(promptText, "历史共享工作区") || !strings.Contains(promptText, legacyWS) {
		t.Fatalf("leader prompt should expose legacy shared workspace %q:\n%s", legacyWS, promptText)
	}
	if _, err := os.Stat(legacyArtifact); err != nil {
		t.Fatalf("legacy artifact should remain untouched on disk: %v", err)
	}

	// Once legacy workspace is empty (or space is bound to an external cwd), the legacy hint is omitted.
	boundSp := sp
	boundSp.Cwd = t.TempDir()
	boundHashes := computeSpacePromptHashes(boundSp, sf, ssf, BotFiles{BotID: workerBot.ID}, false, false)
	boundPrompt := buildSpaceMemberPrompt(boundSp, workerBot, sf, ssf, BotFiles{BotID: workerBot.ID}, SpaceMemberState{}, boundHashes, true, "", "dispatch", "检查代码")
	if strings.Contains(boundPrompt, "历史共享工作区") {
		t.Fatalf("bound space prompt should not include legacy shared workspace hint:\n%s", boundPrompt)
	}

	if err := os.RemoveAll(legacyWS); err != nil {
		t.Fatalf("remove legacy workspace: %v", err)
	}
	if err := os.MkdirAll(legacyWS, 0o755); err != nil {
		t.Fatalf("recreate empty legacy workspace: %v", err)
	}
	emptyHashes := computeSpacePromptHashes(sp, sf, ssf, BotFiles{BotID: workerBot.ID}, false, false)
	emptyPrompt := buildSpaceMemberPrompt(sp, workerBot, sf, ssf, BotFiles{BotID: workerBot.ID}, SpaceMemberState{}, emptyHashes, true, "", "dispatch", "新建方案")
	if strings.Contains(emptyPrompt, "历史共享工作区") {
		t.Fatalf("empty legacy workspace should not trigger legacy hint:\n%s", emptyPrompt)
	}
}
