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

func TestNormalizeBoardTaskStatusReviewAliasAndTemplateComments(t *testing.T) {
	for _, raw := range []string{"?", "review", "评审中", "待复核", "待审"} {
		if got := normalizeBoardTaskStatus(raw); got != "review" {
			t.Fatalf("normalizeBoardTaskStatus(%q) = %q, want review", raw, got)
		}
	}
	legacy := "# 会话任务板\n\n## 任务与进度\n<!-- 格式：- [状态] T1 | 负责人 | 任务标题 | 进展或交付物 -->\n<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 待复核 · [x] 已完成 -->\n"
	parsed := parseSpaceBoardMarkdown(legacy)
	if note := strings.TrimSpace(parsed.SectionNotes["tasks"]); note != "" {
		t.Fatalf("expected legacy task legend comment to be stripped, got %q", note)
	}
	fresh := renderSpaceBoardMarkdown(emptySpaceBoardData())
	if !strings.Contains(fresh, "[?] 评审中") {
		t.Fatalf("expected rendered empty board legend to use 评审中, got:\n%s", fresh)
	}
	parsedFresh := parseSpaceBoardMarkdown(fresh)
	if note := strings.TrimSpace(parsedFresh.SectionNotes["tasks"]); note != "" {
		t.Fatalf("expected new task legend comment to be stripped, got %q", note)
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
	if data.Tasks[0].ID != "T10" || data.Tasks[0].Title != "Plain task without id or pipes" || data.Tasks[0].Status != "todo" {
		t.Fatalf("unexpected task[0]: %+v", data.Tasks[0])
	}
	if data.Tasks[1].ID != "T11" || data.Tasks[1].Owner != "Alice" || data.Tasks[1].Status != "in_progress" {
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
	savedRaw, err := api.SaveSpaceSessionBoard(sp.ID, sess2.ID, "# 会话任务板\n\n## 目标与范围\n手动编写目标\n\n## 验收与收尾清单\n- [x] A1 | 手动验收\n", board2.Hash)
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

func TestSpaceBoardLosslessPreservationAndMarkdownEdgeCases(t *testing.T) {
	raw := `# 会话任务板

这是标题与首个章节之间的前言说明，不能被删掉。

## 目标与范围
完成核心交付，支持代码块：

` + "```markdown" + `
## 代码块内的二级标题不能切分章节
` + "```" + `

## 任务与进度
以下为本周优先任务说明段落：

- [ ] T2 | 后端 | a\\\|b 含反斜杠与竖线 | n
- [ ] 无编号任务

## 待审批与拍板
- [?] D1 | 架构方案选型 | 推荐方案 B
  背景说明
  ## 方案 A
  具体做法 A
  ## 方案 B
  具体做法 B

## 验收标准说明
必须通过压测，P99 < 200ms。

## 备注
其他手写备注。
`

	parsed := parseSpaceBoardMarkdown(raw)
	if parsed.Preamble != "这是标题与首个章节之间的前言说明，不能被删掉。" {
		t.Fatalf("preamble lost: %q", parsed.Preamble)
	}
	if !strings.Contains(parsed.Goal, "## 代码块内的二级标题不能切分章节") {
		t.Fatalf("code fence inside goal truncated: %q", parsed.Goal)
	}
	if parsed.SectionNotes["tasks"] != "以下为本周优先任务说明段落：" {
		t.Fatalf("section leading prose lost: %+v", parsed.SectionNotes)
	}
	if len(parsed.Tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %+v", parsed.Tasks)
	}
	if parsed.Tasks[0].ID != "T2" || parsed.Tasks[0].Title != `a\|b 含反斜杠与竖线` || parsed.Tasks[0].Note != "n" {
		t.Fatalf("backslash+pipe escaping broken: %+v", parsed.Tasks[0])
	}
	if parsed.Tasks[1].ID != "T3" {
		t.Fatalf("expected collision-free auto ID T3 after T2, got %q", parsed.Tasks[1].ID)
	}
	if len(parsed.Decisions) != 1 || !strings.Contains(parsed.Decisions[0].Detail, "## 方案 A") || !strings.Contains(parsed.Decisions[0].Detail, "## 方案 B") {
		t.Fatalf("indented ## inside decision detail truncated: %+v", parsed.Decisions)
	}
	if !strings.Contains(parsed.Extra, "## 验收标准说明\n必须通过压测，P99 < 200ms。") {
		t.Fatalf("custom section containing keyword was hijacked or dropped: %q", parsed.Extra)
	}
	if !strings.Contains(parsed.Extra, "## 备注\n其他手写备注。") {
		t.Fatalf("extra section lost: %q", parsed.Extra)
	}

	// Patching T2 must preserve preamble, section prose, indented ## details,
	// backslash+pipe title, and custom "## 验收标准说明" section intact.
	patched := applySpaceBoardPatch(parsed, SpaceBoardPatch{
		Tasks: []SpaceBoardTaskPatch{{ID: "T2", Status: strPtr("done")}},
	}, "你")
	rendered := renderSpaceBoardMarkdown(patched)
	reparsed := parseSpaceBoardMarkdown(rendered)

	if reparsed.Preamble != parsed.Preamble {
		t.Fatalf("preamble lost after patch+render: %q", reparsed.Preamble)
	}
	if reparsed.SectionNotes["tasks"] != parsed.SectionNotes["tasks"] {
		t.Fatalf("section prose lost after patch+render: %+v", reparsed.SectionNotes)
	}
	if reparsed.Tasks[0].Title != `a\|b 含反斜杠与竖线` || reparsed.Tasks[0].Note != "n" || reparsed.Tasks[0].Status != "done" {
		t.Fatalf("T2 corrupted after round-trip: %+v\nrendered:\n%s", reparsed.Tasks[0], rendered)
	}
	if !strings.Contains(reparsed.Decisions[0].Detail, "## 方案 A") || !strings.Contains(reparsed.Decisions[0].Detail, "## 方案 B") {
		t.Fatalf("D1 detail truncated after round-trip: %+v", reparsed.Decisions[0])
	}
	if !strings.Contains(reparsed.Extra, "## 验收标准说明\n必须通过压测，P99 < 200ms。") {
		t.Fatalf("custom section lost after round-trip: %q", reparsed.Extra)
	}
}

func TestSpaceBoardSaveConflictGuard(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "版本冲突测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID

	initial, err := api.GetSpaceSessionBoard(sp.ID, sid)
	if err != nil {
		t.Fatalf("GetSpaceSessionBoard: %v", err)
	}

	// Bot concurrently adds a task.
	if _, err := h.patchSpaceSessionBoard(sp.ID, sid, SpaceBoardPatch{
		Tasks: []SpaceBoardTaskPatch{{Title: strPtr("Bot 新增任务")}},
	}, "前端", true); err != nil {
		t.Fatalf("bot patch: %v", err)
	}

	// Saving with stale baseHash must fail with ErrSpaceBoardConflict.
	if _, err := api.SaveSpaceSessionBoard(sp.ID, sid, initial.Markdown+"\n手写旧内容", initial.Hash); err != ErrSpaceBoardConflict {
		t.Fatalf("expected ErrSpaceBoardConflict, got %v", err)
	}

	// Verify Bot's task was NOT overwritten.
	cur, err := api.GetSpaceSessionBoard(sp.ID, sid)
	if err != nil {
		t.Fatalf("GetSpaceSessionBoard after conflict: %v", err)
	}
	if len(cur.Data.Tasks) != 1 || cur.Data.Tasks[0].Title != "Bot 新增任务" {
		t.Fatalf("bot task lost after conflict rejection: %+v", cur.Data.Tasks)
	}

	// Explicit force save (empty baseHash) succeeds.
	forced, err := api.SaveSpaceSessionBoard(sp.ID, sid, "# 会话任务板\n\n## 目标与范围\n确认强制覆盖\n", "")
	if err != nil {
		t.Fatalf("force SaveSpaceSessionBoard: %v", err)
	}
	if forced.Data.Goal != "确认强制覆盖" {
		t.Fatalf("unexpected forced goal: %q", forced.Data.Goal)
	}
}

func TestSpaceBoardBotGuardrails(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "审批权限护栏测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID
	feKey := spaceSessionKey(sp.ID, sid, "bot-fe")

	// Bot can add a pending decision and an unchecked acceptance item.
	addPayload, _ := json.Marshal(map[string]any{
		"key": feKey,
		"decisions": []map[string]any{
			{"title": "选型确认", "summary": "推荐 B"},
		},
		"acceptance": []map[string]any{
			{"title": "全量单测通过", "checked": false, "note": "go test ./..."},
		},
	})
	res, err := h.onSidecarCall(spaceBoardUpdateTool, addPayload)
	if err != nil {
		t.Fatalf("add pending: %v", err)
	}
	if m, _ := res.(map[string]any); m["ok"] != true {
		t.Fatalf("expected bot add pending ok=true, got %+v", m)
	}

	// Bot MUST NOT self-approve D1.
	approvePayload, _ := json.Marshal(map[string]any{
		"key": feKey,
		"decisions": []map[string]any{
			{"id": "D1", "status": "approved", "resolution": "我自己批了"},
		},
	})
	res, err = h.onSidecarCall(spaceBoardUpdateTool, approvePayload)
	if err != nil {
		t.Fatalf("bot approve call: %v", err)
	}
	if m, _ := res.(map[string]any); m["ok"] != false {
		t.Fatalf("expected bot self-approval rejected, got %+v", m)
	}

	// Bot MUST NOT check off A1.
	checkPayload, _ := json.Marshal(map[string]any{
		"key": feKey,
		"acceptance": []map[string]any{
			{"id": "A1", "checked": true},
		},
	})
	res, err = h.onSidecarCall(spaceBoardUpdateTool, checkPayload)
	if err != nil {
		t.Fatalf("bot check acceptance call: %v", err)
	}
	if m, _ := res.(map[string]any); m["ok"] != false {
		t.Fatalf("expected bot acceptance check-off rejected, got %+v", m)
	}

	// Human approves D1 and checks off A1 via API.
	if _, err := api.PatchSpaceSessionBoard(sp.ID, sid, SpaceBoardPatch{
		Decisions:  []SpaceBoardDecisionPatch{{ID: "D1", Status: strPtr("approved"), Resolution: strPtr("人类批准")}},
		Acceptance: []SpaceBoardAcceptancePatch{{ID: "A1", Checked: boolPtr(true)}},
	}); err != nil {
		t.Fatalf("human patch: %v", err)
	}

	// Bot MUST NOT modify, reopen, or delete human-approved D1 or human-checked A1.
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{
			name: "tamper approved decision title/summary/detail",
			payload: map[string]any{
				"key":       feKey,
				"decisions": []map[string]any{{"id": "D1", "title": "偷偷改成方案 A", "summary": "改成 A", "detail": "新详情"}},
			},
		},
		{
			name: "reopen approved decision to pending",
			payload: map[string]any{
				"key":       feKey,
				"decisions": []map[string]any{{"id": "D1", "status": "pending"}},
			},
		},
		{
			name: "delete approved decision",
			payload: map[string]any{
				"key":       feKey,
				"decisions": []map[string]any{{"id": "D1", "remove": true}},
			},
		},
		{
			name: "tamper checked acceptance title",
			payload: map[string]any{
				"key":        feKey,
				"acceptance": []map[string]any{{"id": "A1", "title": "篡改已签收验收项"}},
			},
		},
		{
			name: "uncheck checked acceptance",
			payload: map[string]any{
				"key":        feKey,
				"acceptance": []map[string]any{{"id": "A1", "checked": false}},
			},
		},
		{
			name: "delete checked acceptance",
			payload: map[string]any{
				"key":        feKey,
				"acceptance": []map[string]any{{"id": "A1", "remove": true}},
			},
		},
	} {
		raw, _ := json.Marshal(tc.payload)
		res, err := h.onSidecarCall(spaceBoardUpdateTool, raw)
		if err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		if m, _ := res.(map[string]any); m["ok"] != false {
			t.Fatalf("%s: expected rejected, got %+v", tc.name, m)
		}
	}

	// Verify human-approved D1 and human-checked A1 remain completely unchanged.
	after, err := api.GetSpaceSessionBoard(sp.ID, sid)
	if err != nil {
		t.Fatalf("GetSpaceSessionBoard after guardrail checks: %v", err)
	}
	if len(after.Data.Decisions) != 1 || after.Data.Decisions[0].Title != "选型确认" || after.Data.Decisions[0].Status != "approved" {
		t.Fatalf("approved D1 mutated by bot: %+v", after.Data.Decisions)
	}
	if len(after.Data.Acceptance) != 1 || after.Data.Acceptance[0].Title != "全量单测通过" || !after.Data.Acceptance[0].Checked {
		t.Fatalf("checked A1 mutated by bot: %+v", after.Data.Acceptance)
	}
}

func TestSpaceBoardUnclosedCodeFenceDoesNotSwallowFollowingSections(t *testing.T) {
	base := SpaceBoardData{
		Title: "会话任务板",
		Tasks: []SpaceBoardTask{
			{ID: "T1", Owner: "后端", Title: "任务一", Status: "in_progress"},
			{ID: "T2", Owner: "前端", Title: "任务二", Status: "todo"},
		},
		Decisions: []SpaceBoardDecision{
			{ID: "D1", Title: "方案审批", Status: "pending", Summary: "推荐 B"},
		},
	}

	// 1. Unclosed fence in goal must auto-close on render so T1/T2/D1 survive.
	withUnclosedGoal := applySpaceBoardPatch(base, SpaceBoardPatch{
		Goal: strPtr("x\n```\ncode without closing fence"),
	}, "超管")
	reparsedGoal := parseSpaceBoardMarkdown(renderSpaceBoardMarkdown(withUnclosedGoal))
	if len(reparsedGoal.Tasks) != 2 || len(reparsedGoal.Decisions) != 1 {
		t.Fatalf("unclosed fence in goal swallowed sections: tasks=%+v decisions=%+v", reparsedGoal.Tasks, reparsedGoal.Decisions)
	}

	// 2. Unclosed fence in item detail must auto-close on render so T2/D1 survive.
	withUnclosedDetail := applySpaceBoardPatch(base, SpaceBoardPatch{
		Tasks: []SpaceBoardTaskPatch{
			{ID: "T1", Detail: strPtr("详情说明\n```go\nfmt.Println(\"unclosed\")")},
		},
	}, "后端")
	reparsedDetail := parseSpaceBoardMarkdown(renderSpaceBoardMarkdown(withUnclosedDetail))
	if len(reparsedDetail.Tasks) != 2 || reparsedDetail.Tasks[1].ID != "T2" || len(reparsedDetail.Decisions) != 1 {
		t.Fatalf("unclosed fence in T1 detail swallowed T2/D1: tasks=%+v decisions=%+v", reparsedDetail.Tasks, reparsedDetail.Decisions)
	}
}

func TestSpaceBoardPreservesTitlelessEntriesAndUserHTMLComments(t *testing.T) {
	raw := `# 会话任务板

<!-- 用户前言注释 --> 注释后的行尾文字

## 目标与范围
<!-- 用户目标注释 --> 目标正文

## 任务与进度
- [ ] T2 | bob |
  无标题条目的详情也必须保留
- [ ] T1 | alice | 正常任务
`
	parsed := parseSpaceBoardMarkdown(raw)
	patched := applySpaceBoardPatch(parsed, SpaceBoardPatch{
		Tasks: []SpaceBoardTaskPatch{{ID: "T1", Status: strPtr("done")}},
	}, "你")
	rendered := renderSpaceBoardMarkdown(patched)

	for _, want := range []string{
		"<!-- 用户前言注释 --> 注释后的行尾文字",
		"<!-- 用户目标注释 --> 目标正文",
		"- [ ] T2 | bob |",
		"无标题条目的详情也必须保留",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("lost %q after structured update:\n%s", want, rendered)
		}
	}

	// Verify idempotency on a second parse+render cycle.
	reparsed := parseSpaceBoardMarkdown(rendered)
	if len(reparsed.Tasks) != 1 || reparsed.Tasks[0].ID != "T1" || reparsed.Tasks[0].Status != "done" {
		t.Fatalf("unexpected tasks on reparse: %+v", reparsed.Tasks)
	}
}

func TestSpaceBoardMultilineHTMLCommentsIgnoredAndAutoClosed(t *testing.T) {
	raw := `# 会话任务板

## 目标与范围
<!--
## 注释里的二级标题不能切分章节
-->
正式目标内容

## 待审批与拍板
<!--
- [x] D9 | 注释掉的旧审批 | 用 A | 同意
-->
- [?] D1 | pick A or B | 推荐 B
`
	parsed := parseSpaceBoardMarkdown(raw)
	if len(parsed.Decisions) != 1 || parsed.Decisions[0].ID != "D1" || parsed.Decisions[0].Status != "pending" {
		t.Fatalf("commented-out decision should not be parsed as active: %+v", parsed.Decisions)
	}
	if !strings.Contains(parsed.Goal, "正式目标内容") || !strings.Contains(parsed.Goal, "## 注释里的二级标题不能切分章节") {
		t.Fatalf("multiline comment in goal split section or lost text: %q", parsed.Goal)
	}
	if !strings.Contains(parsed.SectionNotes["decisions"], "D9 | 注释掉的旧审批") {
		t.Fatalf("commented-out block should be preserved in sectionNotes: %+v", parsed.SectionNotes)
	}

	// Render + reparse must remain idempotent and keep D9 commented out.
	rendered := renderSpaceBoardMarkdown(parsed)
	reparsed := parseSpaceBoardMarkdown(rendered)
	if len(reparsed.Decisions) != 1 || reparsed.Decisions[0].ID != "D1" {
		t.Fatalf("commented-out decision leaked after render+reparse: %+v\nrendered:\n%s", reparsed.Decisions, rendered)
	}

	// Unclosed HTML comment in goal or item detail must auto-close on render so
	// subsequent sections and entries are never swallowed.
	withUnclosedGoalComment := applySpaceBoardPatch(SpaceBoardData{
		Title: "会话任务板",
		Tasks: []SpaceBoardTask{{ID: "T1", Owner: "后端", Title: "任务一", Status: "todo"}},
		Decisions: []SpaceBoardDecision{
			{ID: "D1", Title: "审批一", Status: "pending"},
		},
	}, SpaceBoardPatch{
		Goal: strPtr("目标\n<!-- 未闭合注释"),
	}, "超管")
	reparsedUnclosedGoal := parseSpaceBoardMarkdown(renderSpaceBoardMarkdown(withUnclosedGoalComment))
	if len(reparsedUnclosedGoal.Tasks) != 1 || len(reparsedUnclosedGoal.Decisions) != 1 {
		t.Fatalf("unclosed HTML comment in goal swallowed following sections: tasks=%+v decisions=%+v", reparsedUnclosedGoal.Tasks, reparsedUnclosedGoal.Decisions)
	}

	withUnclosedDetailComment := applySpaceBoardPatch(SpaceBoardData{
		Title: "会话任务板",
		Tasks: []SpaceBoardTask{
			{ID: "T1", Owner: "后端", Title: "任务一", Status: "todo"},
			{ID: "T2", Owner: "前端", Title: "任务二", Status: "todo"},
		},
	}, SpaceBoardPatch{
		Tasks: []SpaceBoardTaskPatch{{ID: "T1", Detail: strPtr("详情\n<!-- 未闭合详情注释")}},
	}, "后端")
	reparsedUnclosedDetail := parseSpaceBoardMarkdown(renderSpaceBoardMarkdown(withUnclosedDetailComment))
	if len(reparsedUnclosedDetail.Tasks) != 2 || reparsedUnclosedDetail.Tasks[1].ID != "T2" {
		t.Fatalf("unclosed HTML comment in T1 detail swallowed T2: %+v", reparsedUnclosedDetail.Tasks)
	}
}

func TestSpaceBoardEntryHeaderWithHTMLCommentMarkerDoesNotSwallowSections(t *testing.T) {
	base := SpaceBoardData{
		Title: "会话任务板",
		Tasks: []SpaceBoardTask{
			{ID: "T1", Owner: "后端", Title: "支持 `<!--` 注释语法", Status: "todo", Note: "检查 <!-- 未闭合符号"},
		},
		Decisions: []SpaceBoardDecision{
			{ID: "D1", Title: "pick A or B (`<!--`)", Status: "pending", Summary: "推荐 B <!-- 摘要"},
		},
		Issues: []SpaceBoardIssue{
			{ID: "V1", Owner: "前端", Title: "排查 <!-- 边界", Status: "needs_verify"},
		},
		Acceptance: []SpaceBoardAcceptance{
			{ID: "A1", Title: "验证 `<!--` 回归", Checked: false, Note: "go test <!--"},
		},
		Extra: "## 备注\n保留末尾自定义章节。",
	}

	rendered := renderSpaceBoardMarkdown(base)
	reparsed := parseSpaceBoardMarkdown(rendered)
	if len(reparsed.Tasks) != 1 || reparsed.Tasks[0].ID != "T1" || reparsed.Tasks[0].Title != "支持 `<!--` 注释语法" || reparsed.Tasks[0].Note != "检查 <!-- 未闭合符号" {
		t.Fatalf("task with <!-- corrupted: %+v\nrendered:\n%s", reparsed.Tasks, rendered)
	}
	if len(reparsed.Decisions) != 1 || reparsed.Decisions[0].ID != "D1" || reparsed.Decisions[0].Status != "pending" {
		t.Fatalf("decision swallowed after task with <!--: %+v\nrendered:\n%s", reparsed.Decisions, rendered)
	}
	if len(reparsed.Issues) != 1 || reparsed.Issues[0].ID != "V1" {
		t.Fatalf("issue swallowed after decision with <!--: %+v\nrendered:\n%s", reparsed.Issues, rendered)
	}
	if len(reparsed.Acceptance) != 1 || reparsed.Acceptance[0].ID != "A1" {
		t.Fatalf("acceptance swallowed after issue with <!--: %+v\nrendered:\n%s", reparsed.Acceptance, rendered)
	}
	if !strings.Contains(reparsed.Extra, "## 备注\n保留末尾自定义章节。") {
		t.Fatalf("extra section swallowed after acceptance with <!--: %q", reparsed.Extra)
	}

	// Follow-up structured update must keep all sections intact as well.
	patched := applySpaceBoardPatch(reparsed, SpaceBoardPatch{
		Tasks: []SpaceBoardTaskPatch{{ID: "T1", Status: strPtr("done")}},
	}, "你")
	final := parseSpaceBoardMarkdown(renderSpaceBoardMarkdown(patched))
	if len(final.Tasks) != 1 || final.Tasks[0].Status != "done" || len(final.Decisions) != 1 || final.Decisions[0].Status != "pending" || len(final.Issues) != 1 || len(final.Acceptance) != 1 {
		t.Fatalf("follow-up update corrupted sections: %+v", final)
	}
}

func TestSpaceBoardDirectDiskEditNotSwallowedByMcpGetOrSecondOpen(t *testing.T) {
	var mu sync.Mutex
	var pushes []Push
	h, api := newTestSpaceHost(t)
	h.opts.Push = func(p Push) {
		if p.Kind == "space_board" {
			mu.Lock()
			pushes = append(pushes, p)
			mu.Unlock()
		}
	}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "space_board_get 防吞推送测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID

	detail, err := api.OpenSpace(sp.ID, sid)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	mu.Lock()
	before := len(pushes)
	mu.Unlock()

	// Scenario 1: Bot A edits BOARD.md directly -> Bot B calls space_board_get -> Bot A finishes.
	if err := os.WriteFile(detail.Board.Path, []byte("# 会话任务板\n\n## 目标与范围\n直接编辑 1\n"), 0o644); err != nil {
		t.Fatalf("direct write 1: %v", err)
	}
	getPayload, _ := json.Marshal(map[string]any{"key": spaceSessionKey(sp.ID, sid, "bot-fe")})
	if _, err := h.onSidecarCall(spaceBoardGetTool, getPayload); err != nil {
		t.Fatalf("space_board_get: %v", err)
	}
	h.syncSpaceSessionBoardFromDisk(sp.ID, sid)

	mu.Lock()
	after1 := len(pushes)
	mu.Unlock()
	if after1 != before+1 {
		t.Fatalf("expected 1 push after direct edit + space_board_get + sync, got %d", after1-before)
	}

	// Scenario 2: Bot edits BOARD.md directly -> another tab calls OpenSpace -> must broadcast push so first tab updates too.
	if err := os.WriteFile(detail.Board.Path, []byte("# 会话任务板\n\n## 目标与范围\n直接编辑 2\n"), 0o644); err != nil {
		t.Fatalf("direct write 2: %v", err)
	}
	if _, err := api.OpenSpace(sp.ID, sid); err != nil {
		t.Fatalf("second OpenSpace: %v", err)
	}
	mu.Lock()
	after2 := len(pushes)
	mu.Unlock()
	if after2 != after1+1 {
		t.Fatalf("expected second OpenSpace after disk change to broadcast push, got %d", after2-after1)
	}
}

func TestSpaceBoardDirectDiskEditNotSwallowedByEnsureRead(t *testing.T) {
	var mu sync.Mutex
	var pushes []Push
	h, api := newTestSpaceHost(t)
	h.opts.Push = func(p Push) {
		if p.Kind == "space_board" {
			mu.Lock()
			pushes = append(pushes, p)
			mu.Unlock()
		}
	}

	sp, err := api.CreateSpace(SpaceInput{
		Name:         "磁盘直改防吞推送测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead", "bot-fe"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID

	// Initial open records the initial pushed hash.
	detail, err := api.OpenSpace(sp.ID, sid)
	if err != nil {
		t.Fatalf("OpenSpace: %v", err)
	}
	mu.Lock()
	before := len(pushes)
	mu.Unlock()

	// Bot A edits BOARD.md directly on disk.
	if err := os.WriteFile(detail.Board.Path, []byte("# 会话任务板\n\n## 目标与范围\nBot A 直接编辑磁盘\n"), 0o644); err != nil {
		t.Fatalf("direct write: %v", err)
	}

	// Bot B starts and calls ensureSpaceSessionFiles BEFORE Bot A finishes.
	if _, err := h.ensureSpaceSessionFiles(sp, sid); err != nil {
		t.Fatalf("ensureSpaceSessionFiles: %v", err)
	}

	// Bot A finishes and calls syncSpaceSessionBoardFromDisk: push MUST still fire!
	h.syncSpaceSessionBoardFromDisk(sp.ID, sid)

	mu.Lock()
	after := len(pushes)
	mu.Unlock()
	if after != before+1 {
		t.Fatalf("expected 1 space_board push after direct edit + ensure read, got %d", after-before)
	}
}

func TestSpaceBoardSummarySurvivesRestartWithoutCreatingFiles(t *testing.T) {
	h, api := newTestSpaceHost(t)
	sp, err := api.CreateSpace(SpaceInput{
		Name:         "重启恢复摘要测试",
		LeadBotID:    "bot-lead",
		MemberBotIDs: []string{"bot-lead"},
	})
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	sid := sp.ActiveSessionID

	if _, err := api.PatchSpaceSessionBoard(sp.ID, sid, SpaceBoardPatch{
		Decisions: []SpaceBoardDecisionPatch{{Title: strPtr("待审批事项")}},
		Issues:    []SpaceBoardIssuePatch{{Title: strPtr("待复核问题")}},
	}); err != nil {
		t.Fatalf("PatchSpaceSessionBoard: %v", err)
	}

	// Simulate app restart by clearing in-memory board caches.
	h.clearSpaceBoardCache(sp.ID, sid)

	dec := h.decorateSpace(sp)
	if len(dec.Sessions) == 0 || dec.Sessions[0].BoardSummary == nil {
		t.Fatalf("expected decorateSpace to restore BoardSummary from disk after restart")
	}
	if dec.Sessions[0].BoardSummary.PendingDecisions != 1 || dec.Sessions[0].BoardSummary.OpenIssues != 1 {
		t.Fatalf("unexpected restored summary: %+v", dec.Sessions[0].BoardSummary)
	}

	// For a session whose directory does not exist, decorateSpace must NOT create anything.
	ghostDir := filepath.Join(sp.Dir, "sessions", "ss-ghost")
	ghost := h.decorateSpaceSession(sp, SpaceSession{ID: "ss-ghost", Name: "未初始化会话"})
	if ghost.BoardSummary != nil {
		t.Fatalf("expected nil summary for non-existent session, got %+v", ghost.BoardSummary)
	}
	if _, err := os.Stat(ghostDir); !os.IsNotExist(err) {
		t.Fatalf("decorateSpaceSession must not create missing session dir, stat err=%v", err)
	}
}
