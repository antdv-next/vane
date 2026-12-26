package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func TestSpaceBoardParseRenderRoundTrip(t *testing.T) {
	orig := SpaceBoardData{
		Title: "会话任务板",
		Goal:  "落地协作空间会话级任务板，将任务、审批、待复核问题与验收收尾统一沉淀在 BOARD.md。",
		Tasks: []SpaceBoardTask{
			{
				ID:     "T1",
				Owner:  "前端",
				Title:  "实现任务板 UI | 分屏布局",
				Status: "in_progress",
				Note:   "web/src/components/SpaceBoardPanel.vue",
				Detail: "- 支持结构化与 Markdown 原文双视图\n- 支持拖拽调整左右宽度",
			},
			{
				ID:     "T2",
				Owner:  "后端",
				Title:  "实现 BOARD.md 解析与 MCP 工具",
				Status: "done",
				Note:   "internal/host/space_board.go",
			},
			{
				ID:     "T3",
				Owner:  "测试",
				Title:  "补充集成测试",
				Status: "blocked",
				Note:   "等待 D1 拍板",
			},
		},
		Decisions: []SpaceBoardDecision{
			{
				ID:      "D1",
				Title:   "默认布局模式",
				Status:  "pending",
				Summary: "推荐宽屏默认分屏（左板右聊），窄屏自动单列",
				Detail:  "- 选项 A：仅任务板\n- 选项 B：左板右聊分屏（推荐）",
			},
			{
				ID:         "D2",
				Title:      "文件命名",
				Status:     "approved",
				Summary:    "使用 sessions/<sessionId>/BOARD.md",
				Resolution: "已批准，保持与 MEMORY.md 兼容",
			},
		},
		Issues: []SpaceBoardIssue{
			{
				ID:           "V1",
				Owner:        "后端",
				Title:        "并发写入防覆盖",
				Status:       "needs_verify",
				Detail:       "多个 Worker 同时调用 space_board_update 时需串行写盘",
				Verification: "待压测复核",
			},
			{
				ID:           "V2",
				Owner:        "前端",
				Title:        "未保存原文防丢失",
				Status:       "verified",
				Verification: "已通过 dirty 守卫验证",
			},
		},
		Acceptance: []SpaceBoardAcceptance{
			{
				ID:      "A1",
				Title:   "go test ./... 全部通过",
				Checked: true,
				Note:    "包含 space_board_test.go",
			},
			{
				ID:      "A2",
				Title:   "pnpm typecheck 与 pnpm build:web 通过",
				Checked: false,
				Note:    "合并前执行",
			},
		},
		Extra: "## 备注\n这里保留用户手写的额外说明。",
	}

	rendered := renderSpaceBoardMarkdown(orig)
	parsed := parseSpaceBoardMarkdown(rendered)

	if !reflect.DeepEqual(parsed, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v\nrendered:\n%s", parsed, orig, rendered)
	}

	summary := computeSpaceBoardSummary(parsed)
	wantSummary := SpaceBoardSummary{
		TotalTasks:       3,
		DoneTasks:        1,
		InProgressTasks:  1,
		BlockedTasks:     1,
		PendingDecisions: 1,
		OpenIssues:       1,
		TotalAcceptance:  2,
		DoneAcceptance:   1,
		NeedsHuman:       3, // 1 pending decision + 1 open issue + 1 blocked task
	}
	if summary != wantSummary {
		t.Fatalf("summary mismatch: got %+v, want %+v", summary, wantSummary)
	}
}

func TestSpaceBoardHandEditedMarkdownTolerance(t *testing.T) {
	handwritten := `# Custom Session Board

## Goal
Build a calm review workflow.

## Tasks
- [ ] Plain task without id or pipes
- [/] Alice | Build parser | wip
- [x] T9 | Bob | Done item

## Decisions
- [?] Choose icon set
  - Option A: Lucide
  - Option B: Heroicons
- [-] Rejected choice | not needed

## Issues
- [!] Check edge case on Windows paths

## Acceptance
- [x] Unit tests green
- [ ] Manual smoke check
`
	data := parseSpaceBoardMarkdown(handwritten)
	if data.Title != "Custom Session Board" {
		t.Fatalf("unexpected title: %q", data.Title)
	}
	if data.Goal != "Build a calm review workflow." {
		t.Fatalf("unexpected goal: %q", data.Goal)
	}
	if len(data.Tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d: %+v", len(data.Tasks), data.Tasks)
	}
	if data.Tasks[0].ID != "T1" || data.Tasks[0].Title != "Plain task without id or pipes" || data.Tasks[0].Status != "todo" {
		t.Fatalf("unexpected task[0]: %+v", data.Tasks[0])
	}
	if data.Tasks[1].Owner != "Alice" || data.Tasks[1].Status != "in_progress" {
		t.Fatalf("unexpected task[1]: %+v", data.Tasks[1])
	}
	if data.Tasks[2].ID != "T9" || data.Tasks[2].Status != "done" {
		t.Fatalf("unexpected task[2]: %+v", data.Tasks[2])
	}
	if len(data.Decisions) != 2 || data.Decisions[0].Status != "pending" || !strings.Contains(data.Decisions[0].Detail, "Option A") || data.Decisions[1].Status != "rejected" {
		t.Fatalf("unexpected decisions: %+v", data.Decisions)
	}
	if len(data.Issues) != 1 || data.Issues[0].Status != "open" {
		t.Fatalf("unexpected issues: %+v", data.Issues)
	}
	if len(data.Acceptance) != 2 || !data.Acceptance[0].Checked || data.Acceptance[1].Checked {
		t.Fatalf("unexpected acceptance: %+v", data.Acceptance)
	}
}

func TestSpaceBoardAPIAndSessionIsolation(t *testing.T) {
	var mu sync.Mutex
	var boardPushes []Push
	h, api := newTestSpaceHost(t)
	h.opts.Push = func(p Push) {
		if p.Kind == "space_board" {
			mu.Lock()
			boardPushes = append(boardPushes, p)
			mu.Unlock()
		}
	}

	if _, err := api.SaveSettings(Settings{
		Bots: []Bot{
			{ID: "bot-lead", Name: "超管", AgentID: "claude-code", Enabled: true},
			{ID: "bot-fe", Name: "前端", AgentID: "claude-code", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "任务板隔离测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sess1ID := sp.ActiveSessionID

	detail, err := api.OpenSpace(sp.ID, sess1ID)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	if detail.Board == nil {
		t.Fatalf("expected OpenSpace to include session Board")
	}
	wantPath := filepath.Join(sp.Dir, "sessions", sess1ID, "BOARD.md")
	if detail.Board.Path != wantPath {
		t.Fatalf("expected board path %q, got %q", wantPath, detail.Board.Path)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("expected BOARD.md created on disk: %v", err)
	}

	// Patch session 1 board with structured operations.
	patched, err := api.PatchSpaceSessionBoard(sp.ID, sess1ID, SpaceBoardPatch{
		Goal: strPtr("实现会话任务板一等工作台"),
		Tasks: []SpaceBoardTaskPatch{
			{Title: strPtr("拆解前后端接口"), Owner: strPtr("超管"), Status: strPtr("in_progress")},
		},
		Decisions: []SpaceBoardDecisionPatch{
			{Title: strPtr("是否默认分屏"), Summary: strPtr("推荐默认分屏")},
		},
		Issues: []SpaceBoardIssuePatch{
			{Title: strPtr("核对窄屏降级行为"), Owner: strPtr("前端"), Status: strPtr("needs_verify")},
		},
		Acceptance: []SpaceBoardAcceptancePatch{
			{Title: strPtr("前后端测试通过"), Checked: boolPtr(false)},
		},
	})
	if err != nil {
		t.Fatalf("PatchSpaceSessionBoard: %v", err)
	}
	if len(patched.Data.Tasks) != 1 || patched.Data.Tasks[0].ID != "T1" {
		t.Fatalf("unexpected tasks after patch: %+v", patched.Data.Tasks)
	}
	if len(patched.Data.Decisions) != 1 || patched.Data.Decisions[0].ID != "D1" || patched.Summary.PendingDecisions != 1 {
		t.Fatalf("unexpected decisions after patch: %+v (summary=%+v)", patched.Data.Decisions, patched.Summary)
	}
	if patched.Summary.OpenIssues != 1 || patched.Summary.TotalAcceptance != 1 || patched.Summary.NeedsHuman != 2 {
		t.Fatalf("unexpected summary: %+v", patched.Summary)
	}

	// Approve D1 and check off A1 by ID.
	resolved, err := api.PatchSpaceSessionBoard(sp.ID, sess1ID, SpaceBoardPatch{
		Decisions:  []SpaceBoardDecisionPatch{{ID: "D1", Status: strPtr("approved"), Resolution: strPtr("同意默认分屏")}},
		Acceptance: []SpaceBoardAcceptancePatch{{ID: "A1", Checked: boolPtr(true)}},
	})
	if err != nil {
		t.Fatalf("PatchSpaceSessionBoard resolve: %v", err)
	}
	if resolved.Data.Decisions[0].Status != "approved" || resolved.Data.Decisions[0].Resolution != "同意默认分屏" {
		t.Fatalf("D1 not updated: %+v", resolved.Data.Decisions[0])
	}
	if resolved.Summary.PendingDecisions != 0 || resolved.Summary.DoneAcceptance != 1 {
		t.Fatalf("unexpected resolved summary: %+v", resolved.Summary)
	}

	// Session 2 must have its own clean isolated BOARD.md.
	sess2, err := api.NewSpaceSession(sp.ID, "会话 2")
	if err != nil {
		t.Fatalf("NewSpaceSession: %v", err)
	}
	board2, err := api.GetSpaceSessionBoard(sp.ID, sess2.ID)
	if err != nil {
		t.Fatalf("GetSpaceSessionBoard(sess2): %v", err)
	}
	if len(board2.Data.Tasks) != 0 || board2.Data.Goal != "" {
		t.Fatalf("session 2 board polluted by session 1: %+v", board2.Data)
	}

	// Raw Markdown edit persists and pushes space_board.
	savedRaw, err := api.SaveSpaceSessionBoard(sp.ID, sess2.ID, "# 会话任务板\n\n## 目标与范围\n手动编写目标\n\n## 验收与收尾清单\n- [x] A1 | 手动验收\n")
	if err != nil {
		t.Fatalf("SaveSpaceSessionBoard: %v", err)
	}
	if savedRaw.Data.Goal != "手动编写目标" || savedRaw.Summary.DoneAcceptance != 1 {
		t.Fatalf("raw save mismatch: %+v", savedRaw)
	}

	mu.Lock()
	pushCount := len(boardPushes)
	mu.Unlock()
	if pushCount < 3 {
		t.Fatalf("expected at least 3 space_board pushes, got %d", pushCount)
	}
}

func TestSpaceBoardMcpToolsAndPromptSync(t *testing.T) {
	var mu sync.Mutex
	var boardPushes []Push
	h, api := newTestSpaceHost(t)
	h.opts.Push = func(p Push) {
		if p.Kind == "space_board" {
			mu.Lock()
			boardPushes = append(boardPushes, p)
			mu.Unlock()
		}
	}

	if _, err := api.SaveSettings(Settings{
		Bots: []Bot{
			{ID: "bot-lead", Name: "超管", AgentID: "claude-code", Enabled: true},
			{ID: "bot-fe", Name: "前端", AgentID: "claude-code", Enabled: true},
		},
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "MCP 任务板测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID

	// Reject non-space session keys.
	badRes, err := h.onSidecarCall(spaceBoardGetTool, json.RawMessage(`{"key":"conv-123"}`))
	if err != nil {
		t.Fatalf("onSidecarCall bad key: %v", err)
	}
	if m, ok := badRes.(map[string]any); !ok || m["ok"] != false {
		t.Fatalf("expected ok=false for non-space key, got %+v", badRes)
	}

	leadKey := spaceSessionKey(sp.ID, sid, "bot-lead")
	updatePayload, _ := json.Marshal(map[string]any{
		"key":  leadKey,
		"goal": "完成任务板一等公民改造",
		"tasks": []map[string]any{
			{"title": "实现后端解析", "status": "in_progress"},
		},
		"decisions": []map[string]any{
			{"title": "确认交互模式", "summary": "推荐默认分屏"},
		},
	})
	res, err := h.onSidecarCall(spaceBoardUpdateTool, updatePayload)
	if err != nil {
		t.Fatalf("onSidecarCall space_board_update: %v", err)
	}
	resMap, _ := res.(map[string]any)
	if resMap["ok"] != true {
		t.Fatalf("expected space_board_update ok=true, got %+v", resMap)
	}

	// Verify space_board_get reads back the updated board.
	getPayload, _ := json.Marshal(map[string]any{"key": spaceSessionKey(sp.ID, sid, "bot-fe")})
	getRes, err := h.onSidecarCall(spaceBoardGetTool, getPayload)
	if err != nil {
		t.Fatalf("onSidecarCall space_board_get: %v", err)
	}
	getMap, _ := getRes.(map[string]any)
	if getMap["ok"] != true || !strings.Contains(getMap["markdown"].(string), "完成任务板一等公民改造") {
		t.Fatalf("unexpected space_board_get result: %+v", getMap)
	}

	// Verify prompt injection includes BOARD.md on fresh session and delta update when changed.
	sf, _ := h.ensureSpaceFiles(sp)
	ssf, _ := h.ensureSpaceSessionFiles(sp, sid)
	bf := BotFiles{}
	leadBot, _, _, _ := h.resolveSpaceActor(sp, "bot-lead")
	feBot, _, _, _ := h.resolveSpaceActor(sp, "bot-fe")

	leadHashes := computeSpacePromptHashes(sp, sf, ssf, bf, true, false)
	freshPrompt := buildSpaceMemberPrompt(sp, leadBot, sf, ssf, bf, SpaceMemberState{}, leadHashes, true, "", "user", "开始任务")
	if !strings.Contains(freshPrompt, "Session BOARD.md") || !strings.Contains(freshPrompt, "space_board_update") {
		t.Fatalf("fresh leader prompt missing BOARD.md context or tool guidance:\n%s", freshPrompt)
	}

	// Peer (bot-fe) had an older hash; delta prompt should include updated BOARD.md.
	feHashes := computeSpacePromptHashes(sp, sf, ssf, bf, false, false)
	feState := SpaceMemberState{
		SoulHash:          feHashes.soulHash,
		MemoryHash:        feHashes.memoryHash,
		SessionMemoryHash: feHashes.sessionMemoryHash,
		SessionBoardHash:  "stale-hash",
		RosterHash:        feHashes.rosterHash,
		BotFilesHash:      feHashes.botFilesHash,
		RulesHash:         feHashes.rulesHash,
	}
	deltaPrompt := buildSpaceMemberPrompt(sp, feBot, sf, ssf, bf, feState, feHashes, false, "", "dispatch", "执行 T1")
	if !strings.Contains(deltaPrompt, "当前会话任务板已更新") || !strings.Contains(deltaPrompt, "完成任务板一等公民改造") {
		t.Fatalf("delta prompt missing updated BOARD.md:\n%s", deltaPrompt)
	}

	// Direct disk edit to BOARD.md is picked up by syncSpaceSessionBoardFromDisk.
	mu.Lock()
	beforeSync := len(boardPushes)
	mu.Unlock()
	if err := os.WriteFile(ssf.BoardPath, []byte("# 会话任务板\n\n## 目标与范围\n磁盘直改测试\n"), 0o644); err != nil {
		t.Fatalf("write BOARD.md directly: %v", err)
	}
	h.syncSpaceSessionBoardFromDisk(sp.ID, sid)
	mu.Lock()
	afterSync := len(boardPushes)
	mu.Unlock()
	if afterSync <= beforeSync {
		t.Fatalf("expected syncSpaceSessionBoardFromDisk to emit space_board push (before=%d after=%d)", beforeSync, afterSync)
	}
}
