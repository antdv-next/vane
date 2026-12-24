package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateExternalAgentEnv(t *testing.T) map[string]string {
	t.Helper()
	dirs := map[string]string{
		"CLAUDE_CONFIG_DIR":      t.TempDir(),
		"CODEX_HOME":             t.TempDir(),
		"XDG_DATA_HOME":          t.TempDir(),
		"PI_CODING_AGENT_DIR":    t.TempDir(),
		"OMP_CODING_AGENT_DIR":   t.TempDir(),
		"CODEBUDDY_CONFIG_DIR":   t.TempDir(),
		"QODER_CONFIG_DIR":       t.TempDir(),
		"COMMANDCODE_CONFIG_DIR": t.TempDir(),
		"GEMINI_CLI_HOME":        t.TempDir(),
		"GROK_HOME":              t.TempDir(),
		"ANTIGRAVITY_HOME":       t.TempDir(),
	}
	for k, v := range dirs {
		t.Setenv(k, v)
	}
	return dirs
}

func TestExternalImportAndNativeExportClaudeCodeAndCodex(t *testing.T) {
	dirs := isolateExternalAgentEnv(t)
	claudeRoot := dirs["CLAUDE_CONFIG_DIR"]
	codexRoot := dirs["CODEX_HOME"]
	workDir := t.TempDir()

	// Seed a native Claude Code session file.
	claudeProj := filepath.Join(claudeRoot, "projects", encodeClaudeProjectDir(workDir))
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeFile := filepath.Join(claudeProj, "11111111-2222-4333-8444-555555555555.jsonl")
	claudeJSONL := strings.Join([]string{
		`{"type":"user","sessionId":"11111111-2222-4333-8444-555555555555","cwd":"` + workDir + `","timestamp":"2026-04-01T10:00:00Z","message":{"role":"user","content":"帮我优化登录表单"}}`,
		`{"type":"assistant","sessionId":"11111111-2222-4333-8444-555555555555","cwd":"` + workDir + `","timestamp":"2026-04-01T10:00:05Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"检查表单校验"},{"type":"text","text":"已完成登录表单校验优化。"}]}}`,
		`{"type":"summary","summary":"登录表单校验优化","leafUuid":"leaf-1"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(claudeFile, []byte(claudeJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	// Seed a native Codex session file.
	codexDir := filepath.Join(codexRoot, "sessions", "2026", "04", "02")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexFile := filepath.Join(codexDir, "rollout-2026-04-02T08-00-00-aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee.jsonl")
	codexJSONL := strings.Join([]string{
		`{"timestamp":"2026-04-02T08:00:00Z","type":"session_meta","payload":{"id":"aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee","timestamp":"2026-04-02T08:00:00Z","cwd":"` + workDir + `"}}`,
		`{"timestamp":"2026-04-02T08:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>ignored</environment_context>"}]}}`,
		`{"timestamp":"2026-04-02T08:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"给 API 添加分页支持"}]}}`,
		`{"timestamp":"2026-04-02T08:00:06Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"已经为接口加上 cursor 分页。"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(codexFile, []byte(codexJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newTransferTestHost(t)
	api := NewAPI(h)

	res, err := api.ListExternalSessions("all")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sessions) != 2 {
		t.Fatalf("discovered sessions = %d, want 2: %+v", len(res.Sessions), res.Sessions)
	}

	var claudeSess, codexSess ExternalSessionSummary
	for _, s := range res.Sessions {
		if s.SourceID == "claude-code" {
			claudeSess = s
		} else if s.SourceID == "codex" {
			codexSess = s
		}
	}
	if claudeSess.Title != "登录表单校验优化" || claudeSess.TurnCount != 1 {
		t.Fatalf("claude session summary = %+v", claudeSess)
	}
	if codexSess.Title != "给 API 添加分页支持" || codexSess.TurnCount != 1 {
		t.Fatalf("codex session summary = %+v", codexSess)
	}

	// Preview works lazily by opaque ID and includes resume command + source path.
	preview, err := api.PreviewExternalSession(claudeSess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if preview.TurnCount != 1 || len(preview.Messages) != 2 || !strings.Contains(preview.Messages[1].Text, "已完成登录表单校验优化") {
		t.Fatalf("claude preview = %+v", preview)
	}
	if !strings.Contains(preview.ResumeCommand, "claude --resume "+claudeSess.NativeID) {
		t.Fatalf("claude preview resumeCommand = %q", preview.ResumeCommand)
	}
	if preview.SourcePath == "" {
		t.Fatalf("claude preview sourcePath should be populated")
	}

	codexPreview, err := api.PreviewExternalSession(codexSess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(codexPreview.ResumeCommand, "codex resume "+codexSess.NativeID) {
		t.Fatalf("codex preview resumeCommand = %q", codexPreview.ResumeCommand)
	}

	// Import both into Vane.
	impJob, err := api.StartExternalImport(ExternalImportRequest{
		IDs:      []string{claudeSess.ID, codexSess.ID},
		Continue: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	impJob = waitTransferJob(t, api, impJob.ID)
	if impJob.Status != "done" || impJob.Source != "agent" || len(impJob.ImportedIDs) != 2 || len(impJob.Failures) != 0 {
		t.Fatalf("external import job = %+v", impJob)
	}

	// Export an imported Vane conversation directly to Codex, then re-scan Codex and verify round-trip.
	exportCodexJob, err := api.StartTransferExport(TransferExportRequest{
		IDs:    []string{impJob.ImportedIDs[0]},
		Target: "codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	exportCodexJob = waitTransferJob(t, api, exportCodexJob.ID)
	if exportCodexJob.Status != "done" || exportCodexJob.Target != "codex" || len(exportCodexJob.ExportedSessions) != 1 {
		t.Fatalf("codex export job = %+v", exportCodexJob)
	}
	expCodex := exportCodexJob.ExportedSessions[0]
	if !strings.HasPrefix(expCodex.ResumeCommand, "codex resume ") || expCodex.Path == "" {
		t.Fatalf("exported codex session = %+v", expCodex)
	}
	if _, err := os.Stat(expCodex.Path); err != nil {
		t.Fatalf("exported codex file missing: %v", err)
	}

	// Export the second conversation directly to Claude Code and verify round-trip.
	exportClaudeJob, err := api.StartTransferExport(TransferExportRequest{
		IDs:    []string{impJob.ImportedIDs[1]},
		Target: "claude-code",
	})
	if err != nil {
		t.Fatal(err)
	}
	exportClaudeJob = waitTransferJob(t, api, exportClaudeJob.ID)
	if exportClaudeJob.Status != "done" || exportClaudeJob.Target != "claude-code" || len(exportClaudeJob.ExportedSessions) != 1 {
		t.Fatalf("claude export job = %+v", exportClaudeJob)
	}
	expClaude := exportClaudeJob.ExportedSessions[0]
	if !strings.HasPrefix(expClaude.ResumeCommand, "claude --resume ") || expClaude.Path == "" {
		t.Fatalf("exported claude session = %+v", expClaude)
	}
	if _, err := os.Stat(expClaude.Path); err != nil {
		t.Fatalf("exported claude file missing: %v", err)
	}

	// Re-scanning should now see 2 Claude Code + 2 Codex sessions = 4 total.
	resAfter, err := api.ListExternalSessions("all")
	if err != nil {
		t.Fatal(err)
	}
	if len(resAfter.Sessions) != 4 {
		t.Fatalf("sessions after native exports = %d, want 4", len(resAfter.Sessions))
	}
}

func TestExternalImportAndExportAdditionalAgents(t *testing.T) {
	dirs := isolateExternalAgentEnv(t)
	workDir := t.TempDir()

	// 1. Pi native JSONL session.
	piDir := filepath.Join(dirs["PI_CODING_AGENT_DIR"], "sessions", encodePiSessionDir(workDir))
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	piJSONL := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi-sess-1","timestamp":"2026-05-01T10:00:00Z","cwd":"` + workDir + `"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-05-01T10:00:01Z","message":{"role":"user","content":[{"type":"text","text":"用 Go 写一个并发队列"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-05-01T10:00:04Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"设计 ring buffer"},{"type":"text","text":"已实现带锁的泛型并发队列。"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(piDir, "2026-05-01T10-00-00-000Z_pi-sess-1.jsonl"), []byte(piJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Oh My Pi native JSONL session (with leading title header).
	ompDir := filepath.Join(dirs["OMP_CODING_AGENT_DIR"], "sessions", encodePiSessionDir(workDir))
	if err := os.MkdirAll(ompDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ompJSONL := strings.Join([]string{
		`{"type":"title","title":"Oh My Pi 性能排查"}`,
		`{"type":"session","version":3,"id":"omp-sess-1","timestamp":"2026-05-02T10:00:00Z","cwd":"` + workDir + `"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-05-02T10:00:01Z","message":{"role":"user","content":"分析内存泄漏"}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-05-02T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"定位到 goroutine 未释放。"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(ompDir, "2026-05-02T10-00-00-000Z_omp-sess-1.jsonl"), []byte(ompJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. CodeBuddy native JSONL session.
	cbDir := filepath.Join(dirs["CODEBUDDY_CONFIG_DIR"], "projects", encodeClaudeProjectDir(workDir))
	if err := os.MkdirAll(cbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cbJSONL := strings.Join([]string{
		`{"type":"user","sessionId":"cb-1","cwd":"` + workDir + `","timestamp":"2026-05-03T10:00:00Z","message":{"role":"user","content":"重构订单模块"}}`,
		`{"type":"assistant","sessionId":"cb-1","cwd":"` + workDir + `","timestamp":"2026-05-03T10:00:04Z","message":{"role":"assistant","content":[{"type":"text","text":"已完成订单服务拆分。"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(cbDir, "cb-1.jsonl"), []byte(cbJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Qoder native JSONL session.
	qoderDir := filepath.Join(dirs["QODER_CONFIG_DIR"], "projects", encodeClaudeProjectDir(workDir))
	if err := os.MkdirAll(qoderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	qoderJSONL := strings.Join([]string{
		`{"type":"user","sessionId":"qd-1","cwd":"` + workDir + `","timestamp":"2026-05-04T10:00:00Z","message":{"role":"user","content":"生成单元测试"}}`,
		`{"type":"assistant","sessionId":"qd-1","cwd":"` + workDir + `","timestamp":"2026-05-04T10:00:04Z","message":{"role":"assistant","content":[{"type":"text","text":"已补齐核心路径测试。"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(qoderDir, "qd-1.jsonl"), []byte(qoderJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. Gemini CLI native JSON session.
	gemDir := filepath.Join(dirs["GEMINI_CLI_HOME"], "tmp", "projhash123", "chats")
	if err := os.MkdirAll(gemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gemJSON := `{"sessionId":"gem-1","startTime":"2026-05-05T10:00:00Z","lastUpdated":"2026-05-05T10:00:10Z","messages":[{"type":"user","timestamp":"2026-05-05T10:00:01Z","content":"解释 Rust 生命周期"},{"type":"gemini","timestamp":"2026-05-05T10:00:05Z","content":"生命周期确保引用在作用域内有效。"}]}`
	if err := os.WriteFile(filepath.Join(gemDir, "session-2026-05-05.json"), []byte(gemJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newTransferTestHost(t)
	api := NewAPI(h)

	res, err := api.ListExternalSessions("all")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sessions) != 5 {
		t.Fatalf("discovered sessions = %d, want 5: %+v", len(res.Sessions), res.Sessions)
	}

	bySource := map[string]ExternalSessionSummary{}
	for _, s := range res.Sessions {
		bySource[s.SourceID] = s
	}
	if bySource["oh-my-pi"].Title != "Oh My Pi 性能排查" {
		t.Fatalf("oh-my-pi summary = %+v", bySource["oh-my-pi"])
	}
	if bySource["gemini-cli"].Title != "解释 Rust 生命周期" {
		t.Fatalf("gemini-cli summary = %+v", bySource["gemini-cli"])
	}

	// Import all 5 sessions into Vane.
	ids := make([]string, 0, len(res.Sessions))
	for _, s := range res.Sessions {
		ids = append(ids, s.ID)
	}
	impJob, err := api.StartExternalImport(ExternalImportRequest{
		IDs:      ids,
		Continue: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	impJob = waitTransferJob(t, api, impJob.ID)
	if impJob.Status != "done" || len(impJob.ImportedIDs) != 5 || len(impJob.Failures) != 0 {
		t.Fatalf("multi-agent import job = %+v", impJob)
	}

	// Native export round-trip to Pi and CodeBuddy.
	piExport, err := api.StartTransferExport(TransferExportRequest{
		IDs:    []string{impJob.ImportedIDs[0]},
		Target: "pi",
	})
	if err != nil {
		t.Fatal(err)
	}
	piExport = waitTransferJob(t, api, piExport.ID)
	if piExport.Status != "done" || len(piExport.ExportedSessions) != 1 || !strings.HasPrefix(piExport.ExportedSessions[0].ResumeCommand, "pi --session ") {
		t.Fatalf("pi export job = %+v", piExport)
	}

	cbExport, err := api.StartTransferExport(TransferExportRequest{
		IDs:    []string{impJob.ImportedIDs[1]},
		Target: "codebuddy",
	})
	if err != nil {
		t.Fatal(err)
	}
	cbExport = waitTransferJob(t, api, cbExport.ID)
	if cbExport.Status != "done" || len(cbExport.ExportedSessions) != 1 || !strings.HasPrefix(cbExport.ExportedSessions[0].ResumeCommand, "codebuddy --resume ") {
		t.Fatalf("codebuddy export job = %+v", cbExport)
	}

	// Re-scanning should now see 7 sessions (5 seeded + 1 exported Pi + 1 exported CodeBuddy).
	resAfter, err := api.ListExternalSessions("all")
	if err != nil {
		t.Fatal(err)
	}
	if len(resAfter.Sessions) != 7 {
		t.Fatalf("sessions after Pi & CodeBuddy exports = %d, want 7", len(resAfter.Sessions))
	}
}

func TestPreviewSplitsThinkingAndToolsAndBuildsResumeCommands(t *testing.T) {
	m := Meta{
		ID:        "c1",
		Title:     "分析脚本",
		AgentID:   "pi",
		AgentName: "Pi",
		Cwd:       "/tmp/my app/scratch",
	}
	events := []Event{
		{
			"type":      "user_message",
			"agentName": "Pi",
			"blocks":    []Block{{"type": "text", "text": "帮我看下日志"}},
		},
		{
			"type": "tool_call",
			"toolCall": map[string]any{
				"title": "bash",
			},
		},
		{
			"type": "tool_call",
			"toolCall": map[string]any{
				"title": "read",
			},
		},
		{
			"type": "thought_delta",
			"text": "先检查入口文件",
		},
		{
			"type": "message_delta",
			"text": "<thinking>step 1</think>\n\n<thinking>step 2</thinking>\n\n这里是最终结论，使用 `foo()` 即可。",
		},
	}

	p := previewTransferConversation(m, events)
	if len(p.Messages) != 2 {
		t.Fatalf("messages = %+v", p.Messages)
	}
	asst := p.Messages[1]
	if len(asst.Tools) != 2 || asst.Tools[0] != "bash" || asst.Tools[1] != "read" {
		t.Fatalf("unexpected tools: %+v", asst.Tools)
	}
	if strings.Contains(asst.Text, "[工具操作]") || strings.Contains(asst.Text, "<thinking>") {
		t.Fatalf("answer text should not contain tool prefix or raw thinking tags: %q", asst.Text)
	}
	if asst.Text != "这里是最终结论，使用 `foo()` 即可。" {
		t.Fatalf("answer text = %q", asst.Text)
	}
	if !strings.Contains(asst.Thinking, "先检查入口文件") || !strings.Contains(asst.Thinking, "step 1") || !strings.Contains(asst.Thinking, "step 2") {
		t.Fatalf("thinking = %q", asst.Thinking)
	}

	// Verify resume command builders across CLI agents.
	cases := []struct {
		agentID, sessionID, path, cwd string
		want                          string
	}{
		{
			agentID: "pi", path: "/Users/carl/.pi/agent/sessions/s1.jsonl", cwd: "/Users/carl/Library/Application Support/x-chat/scratch",
			want: "cd '/Users/carl/Library/Application Support/x-chat/scratch' && pi --session /Users/carl/.pi/agent/sessions/s1.jsonl",
		},
		{
			agentID: "claude-code", sessionID: "sess-1", cwd: "/repo",
			want: "cd /repo && claude --resume sess-1",
		},
		{
			agentID: "codex", sessionID: "cx-1", cwd: "",
			want: "codex resume cx-1",
		},
		{
			agentID: "opencode", sessionID: "oc-1", cwd: "/repo",
			want: "cd /repo && opencode --session oc-1",
		},
		{
			agentID: "gemini-cli", sessionID: "gm-1", cwd: "/repo",
			want: "cd /repo && gemini --resume gm-1",
		},
		{
			agentID: "antigravity", sessionID: "ag-1", cwd: "/repo",
			want: "",
		},
	}
	for _, tc := range cases {
		got := buildAgentResumeCommand(tc.agentID, tc.sessionID, tc.path, tc.cwd)
		if got != tc.want {
			t.Fatalf("buildAgentResumeCommand(%q) = %q, want %q", tc.agentID, got, tc.want)
		}
	}
}
