package host

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	externalScanMaxBytes = 16 << 20 // 16 MiB per JSONL line
	externalMaxSessions  = 2000
)

// TransferAgentSource describes one local CLI Agent whose native session store
// can be imported into Vane and/or targeted for direct native export.
type TransferAgentSource struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Dir          string `json:"dir"`
	Detected     bool   `json:"detected"`
	SessionCount int    `json:"sessionCount"`
	CanImport    bool   `json:"canImport"`
	CanExport    bool   `json:"canExport"`
}

// ExternalSessionSummary is a metadata row for one native session discovered in
// a local Agent's storage directory.
type ExternalSessionSummary struct {
	ID             string `json:"id"`
	SourceID       string `json:"sourceId"`
	NativeID       string `json:"nativeId"`
	Title          string `json:"title"`
	AgentID        string `json:"agentId"`
	AgentName      string `json:"agentName"`
	Cwd            string `json:"cwd,omitempty"`
	Preview        string `json:"preview,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
	Bytes          int64  `json:"bytes"`
	TurnCount      int    `json:"turnCount"`
	AgentAvailable bool   `json:"agentAvailable"`
	CwdAvailable   bool   `json:"cwdAvailable"`
}

// ExternalSessionsResult is returned by ListExternalSessions.
type ExternalSessionsResult struct {
	Sources  []TransferAgentSource    `json:"sources"`
	Sessions []ExternalSessionSummary `json:"sessions"`
}

// ExternalImportRequest imports selected native sessions from local Agents into
// Vane's own conversation store.
type ExternalImportRequest struct {
	IDs           []string          `json:"ids"`
	Continue      bool              `json:"continue"`
	TargetAgentID string            `json:"targetAgentId,omitempty"`
	CwdMap        map[string]string `json:"cwdMap,omitempty"`
}

type externalSessionRef struct {
	id         string
	sourceID   string
	nativeID   string
	path       string
	storageDir string
	summary    ExternalSessionSummary
}

func externalAgentDisplayName(id string) string {
	switch id {
	case "claude-code":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "opencode":
		return "OpenCode"
	case "pi":
		return "Pi"
	case "oh-my-pi":
		return "Oh My Pi"
	case "codebuddy":
		return "CodeBuddy"
	case "qoder":
		return "Qoder"
	case "command-code":
		return "Command Code"
	case "gemini-cli":
		return "Gemini CLI"
	case "grok":
		return "Grok"
	case "antigravity":
		return "Antigravity"
	default:
		return id
	}
}

type claudeFamilyConfig struct {
	id          string
	envVar      string
	defaultBase string // relative to ~, e.g. ".claude"
	resumeCLI   string // e.g. "claude"
}

func claudeFamilyConfigs() map[string]claudeFamilyConfig {
	return map[string]claudeFamilyConfig{
		"claude-code":  {id: "claude-code", envVar: "CLAUDE_CONFIG_DIR", defaultBase: ".claude", resumeCLI: "claude"},
		"codebuddy":    {id: "codebuddy", envVar: "CODEBUDDY_CONFIG_DIR", defaultBase: ".codebuddy", resumeCLI: "codebuddy"},
		"qoder":        {id: "qoder", envVar: "QODER_CONFIG_DIR", defaultBase: ".qoder", resumeCLI: "qodercli"},
		"command-code": {id: "command-code", envVar: "COMMANDCODE_CONFIG_DIR", defaultBase: ".commandcode", resumeCLI: "command-code"},
	}
}

func (c claudeFamilyConfig) projectsDir() string {
	if env := strings.TrimSpace(os.Getenv(c.envVar)); env != "" {
		return filepath.Join(expandHome(env), "projects")
	}
	return filepath.Join(expandHome("~"), c.defaultBase, "projects")
}

type piFamilyConfig struct {
	id          string
	envVar      string
	defaultBase string // relative to ~, e.g. ".pi/agent"
	resumeCLI   string // e.g. "pi" or "omp"
	writeTitle  bool
}

func piFamilyConfigs() map[string]piFamilyConfig {
	return map[string]piFamilyConfig{
		"pi":       {id: "pi", envVar: "PI_CODING_AGENT_DIR", defaultBase: filepath.Join(".pi", "agent"), resumeCLI: "pi", writeTitle: false},
		"oh-my-pi": {id: "oh-my-pi", envVar: "OMP_CODING_AGENT_DIR", defaultBase: filepath.Join(".omp", "agent"), resumeCLI: "omp", writeTitle: true},
	}
}

func (c piFamilyConfig) sessionsDir() string {
	if env := strings.TrimSpace(os.Getenv(c.envVar)); env != "" {
		return filepath.Join(expandHome(env), "sessions")
	}
	return filepath.Join(expandHome("~"), c.defaultBase, "sessions")
}

func codexBaseDir() string {
	if env := strings.TrimSpace(os.Getenv("CODEX_HOME")); env != "" {
		return expandHome(env)
	}
	return filepath.Join(expandHome("~"), ".codex")
}

func codexSessionsDir() string {
	return filepath.Join(codexBaseDir(), "sessions")
}

func opencodeStorageDir() string {
	if env := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); env != "" {
		return filepath.Join(expandHome(env), "opencode", "storage")
	}
	return filepath.Join(expandHome("~"), ".local", "share", "opencode", "storage")
}

func geminiTmpDir() string {
	if env := strings.TrimSpace(os.Getenv("GEMINI_CLI_HOME")); env != "" {
		return filepath.Join(expandHome(env), "tmp")
	}
	return filepath.Join(expandHome("~"), ".gemini", "tmp")
}

func grokSessionsDir() string {
	if env := strings.TrimSpace(os.Getenv("GROK_HOME")); env != "" {
		return filepath.Join(expandHome(env), "sessions")
	}
	return filepath.Join(expandHome("~"), ".grok", "sessions")
}

func antigravitySessionsDir() string {
	if env := strings.TrimSpace(os.Getenv("ANTIGRAVITY_HOME")); env != "" {
		return expandHome(env)
	}
	return filepath.Join(expandHome("~"), ".gemini", "antigravity")
}

func externalSessionID(sourceID, path string) string {
	sum := sha256.Sum256([]byte(sourceID + "\x00" + filepath.Clean(path)))
	return "ext_" + strings.ReplaceAll(sourceID, "-", "_") + "_" + hex.EncodeToString(sum[:12])
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func encodeClaudeProjectDir(cwd string) string {
	cwd = filepath.Clean(strings.TrimSpace(cwd))
	if cwd == "" || cwd == "." {
		cwd = expandHome("~")
	}
	var sb strings.Builder
	sb.Grow(len(cwd))
	for _, r := range cwd {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	out := sb.String()
	if out == "" {
		return "-default"
	}
	return out
}

func encodePiSessionDir(cwd string) string {
	cwd = filepath.Clean(strings.TrimSpace(cwd))
	if cwd == "" || cwd == "." {
		cwd = expandHome("~")
	}
	trimmed := strings.TrimLeft(cwd, `/\`)
	var sb strings.Builder
	sb.Grow(len(trimmed) + 4)
	sb.WriteString("--")
	for _, r := range trimmed {
		if r == '/' || r == '\\' || r == ':' {
			sb.WriteByte('-')
		} else {
			sb.WriteRune(r)
		}
	}
	sb.WriteString("--")
	return sb.String()
}

func quoteShellArg(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$`!&|;()<>*?[]{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func parseRFC3339Millis(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

func parseAnyTimestampMillis(raw json.RawMessage) int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return parseRFC3339Millis(s)
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil && n > 0 {
		// Seconds vs milliseconds heuristic
		if n < 1e11 {
			return int64(n * 1000)
		}
		return int64(n)
	}
	return 0
}

func isWrapperPromptText(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return true
	}
	prefixes := []string{
		"<environment_context>",
		"<INSTRUCTIONS>",
		"<instructions>",
		"<permissions instructions>",
		"<collaboration_mode>",
		"<system-reminder>",
		"<local-command-caveat>",
		"<command-name>",
		"<local-command-stdout>",
		"# AGENTS.md instructions",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func cleanExternalPreviewText(s string) string {
	s = strings.TrimSpace(stripDisplayContext(s))
	if s == "" || isWrapperPromptText(s) {
		return ""
	}
	return oneLine(s, 280)
}

// ListExternalSessions scans native session directories of supported local
// Agents and returns summaries plus per-source detection status.
func (a *API) ListExternalSessions(sourceFilter string) (ExternalSessionsResult, error) {
	h := a.h
	filter := strings.ToLower(strings.TrimSpace(sourceFilter))
	avail := h.transferAgentAvailability()

	claudeCfgs := claudeFamilyConfigs()
	piCfgs := piFamilyConfigs()

	claudeDir := claudeCfgs["claude-code"].projectsDir()
	codexDir := codexSessionsDir()
	opencodeDir := opencodeStorageDir()
	piDir := piCfgs["pi"].sessionsDir()
	ompDir := piCfgs["oh-my-pi"].sessionsDir()
	codebuddyDir := claudeCfgs["codebuddy"].projectsDir()
	qoderDir := claudeCfgs["qoder"].projectsDir()
	commandCodeDir := claudeCfgs["command-code"].projectsDir()
	geminiDir := geminiTmpDir()
	grokDir := grokSessionsDir()
	antigravityDir := antigravitySessionsDir()

	sources := []TransferAgentSource{
		{
			ID:        "claude-code",
			Name:      externalAgentDisplayName("claude-code"),
			Dir:       claudeDir,
			Detected:  isDir(claudeDir),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "codex",
			Name:      externalAgentDisplayName("codex"),
			Dir:       codexDir,
			Detected:  isDir(codexDir) || isDir(codexBaseDir()),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "opencode",
			Name:      externalAgentDisplayName("opencode"),
			Dir:       opencodeDir,
			Detected:  isDir(filepath.Join(opencodeDir, "session")),
			CanImport: true,
			CanExport: false,
		},
		{
			ID:        "pi",
			Name:      externalAgentDisplayName("pi"),
			Dir:       piDir,
			Detected:  isDir(piDir),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "oh-my-pi",
			Name:      externalAgentDisplayName("oh-my-pi"),
			Dir:       ompDir,
			Detected:  isDir(ompDir),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "codebuddy",
			Name:      externalAgentDisplayName("codebuddy"),
			Dir:       codebuddyDir,
			Detected:  isDir(codebuddyDir),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "qoder",
			Name:      externalAgentDisplayName("qoder"),
			Dir:       qoderDir,
			Detected:  isDir(qoderDir),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "command-code",
			Name:      externalAgentDisplayName("command-code"),
			Dir:       commandCodeDir,
			Detected:  isDir(commandCodeDir),
			CanImport: true,
			CanExport: true,
		},
		{
			ID:        "gemini-cli",
			Name:      externalAgentDisplayName("gemini-cli"),
			Dir:       geminiDir,
			Detected:  isDir(geminiDir),
			CanImport: true,
			CanExport: false,
		},
		{
			ID:        "grok",
			Name:      externalAgentDisplayName("grok"),
			Dir:       grokDir,
			Detected:  isDir(grokDir),
			CanImport: true,
			CanExport: false,
		},
		{
			ID:        "antigravity",
			Name:      externalAgentDisplayName("antigravity"),
			Dir:       antigravityDir,
			Detected:  isDir(antigravityDir),
			CanImport: true,
			CanExport: false,
		},
	}

	var allRefs []externalSessionRef
	for i := range sources {
		src := &sources[i]
		var refs []externalSessionRef
		switch src.ID {
		case "claude-code", "codebuddy", "qoder", "command-code":
			refs = scanClaudeFamilySessions(claudeCfgs[src.ID], avail[src.ID])
		case "codex":
			refs = scanCodexSessions(codexBaseDir(), avail["codex"])
		case "opencode":
			refs = scanOpenCodeSessions(opencodeDir, avail["opencode"])
		case "pi", "oh-my-pi":
			refs = scanPiFamilySessions(piCfgs[src.ID], avail[src.ID])
		case "gemini-cli":
			refs = scanGeminiCLISessions(geminiDir, avail["gemini-cli"])
		case "grok":
			refs = scanGenericAgentSessions("grok", grokDir, avail["grok"], true)
		case "antigravity":
			refs = scanGenericAgentSessions("antigravity", antigravityDir, avail["antigravity"], false)
		}
		src.SessionCount = len(refs)
		if len(refs) > 0 {
			src.Detected = true
		}
		if filter == "" || filter == "all" || filter == src.ID {
			allRefs = append(allRefs, refs...)
		}
	}

	sort.Slice(allRefs, func(i, j int) bool {
		if allRefs[i].summary.UpdatedAt != allRefs[j].summary.UpdatedAt {
			return allRefs[i].summary.UpdatedAt > allRefs[j].summary.UpdatedAt
		}
		return allRefs[i].summary.Title < allRefs[j].summary.Title
	})
	if len(allRefs) > externalMaxSessions {
		allRefs = allRefs[:externalMaxSessions]
	}

	tm := h.transferManager()
	tm.mu.Lock()
	if tm.externalSessions == nil {
		tm.externalSessions = map[string]externalSessionRef{}
	}
	for k, existing := range tm.externalSessions {
		if filter == "" || filter == "all" || existing.sourceID == filter {
			delete(tm.externalSessions, k)
		}
	}
	sessions := make([]ExternalSessionSummary, 0, len(allRefs))
	for _, ref := range allRefs {
		tm.externalSessions[ref.id] = ref
		sessions = append(sessions, ref.summary)
	}
	tm.mu.Unlock()

	return ExternalSessionsResult{
		Sources:  sources,
		Sessions: sessions,
	}, nil
}

func buildAgentResumeCommand(agentID, sessionID, sessionPath, cwd string) string {
	agentID = strings.TrimSpace(agentID)
	sessionID = strings.TrimSpace(sessionID)
	sessionPath = strings.TrimSpace(sessionPath)
	cwd = strings.TrimSpace(cwd)

	var base string
	switch agentID {
	case "claude-code", "codebuddy", "qoder", "command-code":
		if cfg, ok := claudeFamilyConfigs()[agentID]; ok && sessionID != "" {
			base = cfg.resumeCLI + " --resume " + quoteShellArg(sessionID)
		}
	case "pi", "oh-my-pi":
		if cfg, ok := piFamilyConfigs()[agentID]; ok && sessionPath != "" {
			base = cfg.resumeCLI + " --session " + quoteShellArg(sessionPath)
		}
	case "codex":
		if sessionID != "" {
			base = "codex resume " + quoteShellArg(sessionID)
		}
	case "opencode":
		if sessionID != "" {
			base = "opencode --session " + quoteShellArg(sessionID)
		}
	case "gemini-cli":
		if sessionID != "" {
			base = "gemini --resume " + quoteShellArg(sessionID)
		}
	case "grok":
		if sessionID != "" {
			base = "grok --resume " + quoteShellArg(sessionID)
		}
	}
	if base == "" {
		return ""
	}
	if cwd != "" {
		return "cd " + quoteShellArg(cwd) + " && " + base
	}
	return base
}

// PreviewExternalSession parses one discovered native Agent session on demand
// and returns the bounded preview used by the settings modal.
func (a *API) PreviewExternalSession(id string) (TransferPreview, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return TransferPreview{}, errors.New("缺少会话 ID")
	}
	tm := a.h.transferManager()
	tm.mu.Lock()
	ref, ok := tm.externalSessions[id]
	tm.mu.Unlock()
	if !ok {
		return TransferPreview{}, errors.New("找不到这条本机 Agent 会话，请先刷新列表")
	}
	meta, events, err := parseExternalSession(ref)
	if err != nil {
		return TransferPreview{}, err
	}
	preview := previewTransferConversation(meta, events)
	preview.SourceName = ref.summary.AgentName
	preview.SourcePath = ref.path
	preview.ResumeCommand = buildAgentResumeCommand(ref.sourceID, ref.nativeID, ref.path, preview.Cwd)
	return preview, nil
}

// StartExternalImport imports selected native local Agent sessions into Vane
// in the background.
func (a *API) StartExternalImport(req ExternalImportRequest) (TransferJob, error) {
	h := a.h
	if len(req.IDs) == 0 {
		return TransferJob{}, errors.New("请至少勾选一条要导入的会话")
	}
	ids, err := uniqueTransferIDs(req.IDs)
	if err != nil {
		return TransferJob{}, err
	}
	if targetID := strings.TrimSpace(req.TargetAgentID); targetID != "" {
		if _, ok := h.agent(targetID); !ok {
			return TransferJob{}, fmt.Errorf("指定的目标 Agent 不存在：%s", targetID)
		}
	}
	tm := h.transferManager()
	tm.mu.Lock()
	refs := make([]externalSessionRef, 0, len(ids))
	for _, id := range ids {
		ref, ok := tm.externalSessions[id]
		if !ok {
			tm.mu.Unlock()
			return TransferJob{}, fmt.Errorf("本机 Agent 会话已失效，请刷新列表后重试（%s）", id)
		}
		refs = append(refs, ref)
	}
	tm.mu.Unlock()

	jobID, ctx := tm.beginJob("import", len(refs), "准备从本机 Agent 导入")
	if jobID == "" {
		return TransferJob{}, errors.New("应用正在退出，无法开始导入")
	}
	tm.updateJob(jobID, func(j *TransferJob) {
		j.Source = "agent"
	}, false)
	go h.runExternalImport(ctx, jobID, refs, req)
	job, _ := tm.job(jobID)
	return job, nil
}

func (h *Host) runExternalImport(ctx context.Context, jobID string, refs []externalSessionRef, req ExternalImportRequest) {
	tm := h.transferManager()
	defer tm.wg.Done()

	importedIDs := []string{}
	importedTitles := []string{}
	failures := []TransferFailure{}

	targetAgentID := strings.TrimSpace(req.TargetAgentID)
	targetAgentName := ""
	if targetAgentID != "" {
		if info, ok := h.agent(targetAgentID); ok {
			targetAgentName = info.Name
		}
	}

	for i, ref := range refs {
		if ctx.Err() != nil {
			tm.updateJob(jobID, func(j *TransferJob) {
				j.ImportedIDs = append([]string(nil), importedIDs...)
				j.ImportedTitles = append([]string(nil), importedTitles...)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, false)
			tm.finishCancelled(jobID, fmt.Sprintf("已取消，已导入的 %d 条会话仍然保留", len(importedIDs)))
			return
		}
		title := ref.summary.Title
		if strings.TrimSpace(title) == "" {
			title = "未命名对话"
		}
		tm.updateJob(jobID, func(j *TransferJob) {
			j.Current = title
			j.Message = fmt.Sprintf("正在从 %s 导入", ref.summary.AgentName)
		}, true)

		parsedMeta, events, err := parseExternalSession(ref)
		if err != nil {
			failures = append(failures, TransferFailure{ID: ref.id, Title: title, Error: err.Error()})
			tm.updateJob(jobID, func(j *TransferJob) {
				j.Completed = i + 1
				j.Percent = (i + 1) * 100 / len(refs)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, true)
			continue
		}
		if len(events) == 0 {
			failures = append(failures, TransferFailure{ID: ref.id, Title: title, Error: "该会话没有可导入的聊天内容"})
			tm.updateJob(jobID, func(j *TransferJob) {
				j.Completed = i + 1
				j.Percent = (i + 1) * 100 / len(refs)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, true)
			continue
		}

		meta, merr := h.buildExternalImportMeta(parsedMeta, ref, req, targetAgentID, targetAgentName, now())
		if merr != nil {
			failures = append(failures, TransferFailure{ID: ref.id, Title: title, Error: merr.Error()})
		} else {
			if meta.PendingImport && buildImportContext(events) == "" {
				meta.PendingImport = false
			}
			h.store.createWithEvents(meta, events)
			h.store.flush()
			h.pushMeta(meta)
			importedIDs = append(importedIDs, meta.ID)
			importedTitles = append(importedTitles, meta.Title)
		}

		tm.updateJob(jobID, func(j *TransferJob) {
			j.Completed = i + 1
			j.Percent = (i + 1) * 100 / len(refs)
			j.ImportedIDs = append([]string(nil), importedIDs...)
			j.ImportedTitles = append([]string(nil), importedTitles...)
			j.Failures = append([]TransferFailure(nil), failures...)
		}, true)
	}

	h.store.flush()
	if ctx.Err() != nil {
		tm.finishCancelled(jobID, fmt.Sprintf("已取消，已导入的 %d 条会话仍然保留", len(importedIDs)))
		return
	}

	status := "done"
	statusMsg := fmt.Sprintf("已从本机 Agent 导入 %d 条会话", len(importedIDs))
	if len(failures) > 0 {
		statusMsg += fmt.Sprintf("，%d 条失败", len(failures))
	}
	if len(importedIDs) == 0 && len(failures) > 0 {
		status = "error"
		statusMsg = fmt.Sprintf("没有导入任何会话，%d 条失败", len(failures))
	}
	tm.updateJob(jobID, func(j *TransferJob) {
		j.Status = status
		j.Completed = len(refs)
		j.Percent = 100
		j.Current = ""
		j.Message = statusMsg
		if status == "error" {
			j.Error = statusMsg
		} else {
			j.Error = ""
		}
		j.ImportedIDs = append([]string(nil), importedIDs...)
		j.ImportedTitles = append([]string(nil), importedTitles...)
		j.Failures = append([]TransferFailure(nil), failures...)
	}, true)
}

func (h *Host) buildExternalImportMeta(parsed Meta, ref externalSessionRef, req ExternalImportRequest, targetAgentID, targetAgentName string, at int64) (Meta, error) {
	sourceCwd := strings.TrimSpace(parsed.Cwd)
	if sourceCwd == "" {
		sourceCwd = strings.TrimSpace(ref.summary.Cwd)
	}
	resolvedCwd, _ := transferUsableLocalDir(sourceCwd)
	if mapped, ok := transferLookupCwdMap(req.CwdMap, parsed.Cwd, sourceCwd); ok {
		expanded := expandHome(strings.TrimSpace(mapped))
		if !filepath.IsAbs(expanded) {
			return Meta{}, fmt.Errorf("映射的工作目录必须是绝对路径：%s", mapped)
		}
		cwd, err := canonicalDir(expanded)
		if err != nil || cwd == "" || !isDir(cwd) {
			return Meta{}, fmt.Errorf("映射的工作目录不存在：%s", mapped)
		}
		resolvedCwd = cwd
	}
	if req.Continue && sourceCwd != "" && resolvedCwd == "" {
		return Meta{}, errors.New("原工作目录在本机不存在，请为它选择目录，或改用“仅保存历史”")
	}

	agentID := ref.summary.AgentID
	agentName := ref.summary.AgentName
	if targetAgentID != "" {
		agentID = targetAgentID
		if targetAgentName != "" {
			agentName = targetAgentName
		} else {
			agentName = targetAgentID
		}
	} else if info, ok := h.agent(agentID); ok && strings.TrimSpace(info.Name) != "" {
		agentName = info.Name
	}

	title := cleanTitle(parsed.Title, 300)
	if title == "" {
		title = cleanTitle(ref.summary.Title, 300)
	}
	if title == "" {
		title = "导入的对话"
	}
	createdAt := parsed.CreatedAt
	if createdAt <= 0 {
		createdAt = ref.summary.CreatedAt
	}
	if createdAt <= 0 {
		createdAt = at
	}
	preview := parsed.Preview
	if preview == "" {
		preview = ref.summary.Preview
	}

	return Meta{
		ID:            newID(),
		Title:         title,
		TitleLocked:   true,
		AgentID:       cleanTitle(agentID, 128),
		AgentName:     cleanTitle(agentName, 120),
		Cwd:           resolvedCwd,
		CreatedAt:     createdAt,
		UpdatedAt:     at,
		ImportedAt:    at,
		ImportedFrom:  ref.sourceID + ":" + ref.nativeID,
		ImportedCwd:   sourceCwd,
		PendingImport: req.Continue,
		Preview:       oneLine(stripDisplayContext(preview), 300),
	}, nil
}

// ============================================================================
// Claude-Family Scanner & Parser (Claude Code / CodeBuddy / Qoder / Command Code)
// ============================================================================

func scanClaudeFamilySessions(cfg claudeFamilyConfig, agentAvailable bool) []externalSessionRef {
	projectsDir := cfg.projectsDir()
	if !isDir(projectsDir) {
		return nil
	}
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	var refs []externalSessionRef
	for _, dirEntry := range entries {
		if !dirEntry.IsDir() {
			continue
		}
		projPath := filepath.Join(projectsDir, dirEntry.Name())
		files, err := os.ReadDir(projPath)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			name := f.Name()
			if !strings.HasSuffix(name, ".jsonl") || strings.HasPrefix(name, "agent-") {
				continue
			}
			fullPath := filepath.Join(projPath, name)
			info, err := f.Info()
			if err != nil || info.Size() == 0 {
				continue
			}
			ref, ok := inspectClaudeFamilyFile(cfg.id, fullPath, info, agentAvailable)
			if ok {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

func inspectClaudeFamilyFile(sourceID, path string, info fs.FileInfo, agentAvailable bool) (externalSessionRef, bool) {
	meta, events, nativeID, err := parseClaudeFamilyJSONL(sourceID, path, true)
	if err != nil {
		return externalSessionRef{}, false
	}
	turns := countTransferTurns(events)
	if turns == 0 && strings.TrimSpace(meta.Title) == "" && strings.TrimSpace(meta.Preview) == "" {
		return externalSessionRef{}, false
	}
	if nativeID == "" {
		nativeID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	updatedAt := meta.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = info.ModTime().UnixMilli()
	}
	createdAt := meta.CreatedAt
	if createdAt <= 0 {
		createdAt = updatedAt
	}
	displayName := externalAgentDisplayName(sourceID)
	title := cleanTitle(meta.Title, 240)
	if title == "" {
		title = displayName + " 会话"
	}
	_, cwdOK := transferUsableLocalDir(meta.Cwd)
	id := externalSessionID(sourceID, path)
	summary := ExternalSessionSummary{
		ID:             id,
		SourceID:       sourceID,
		NativeID:       nativeID,
		Title:          title,
		AgentID:        sourceID,
		AgentName:      displayName,
		Cwd:            meta.Cwd,
		Preview:        meta.Preview,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
		Bytes:          info.Size(),
		TurnCount:      turns,
		AgentAvailable: agentAvailable,
		CwdAvailable:   meta.Cwd == "" || cwdOK,
	}
	return externalSessionRef{
		id:       id,
		sourceID: sourceID,
		nativeID: nativeID,
		path:     path,
		summary:  summary,
	}, true
}

func parseClaudeFamilyJSONL(sourceID, path string, summaryOnly bool) (Meta, []Event, string, error) {
	displayName := externalAgentDisplayName(sourceID)
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, nil, "", fmt.Errorf("读取 %s 会话失败：%w", displayName, err)
	}
	defer f.Close()

	var (
		nativeID  string
		cwd       string
		summary   string
		firstUser string
		lastUser  string
		createdAt int64
		updatedAt int64
		events    []Event
		inTurn    bool
	)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), externalScanMaxBytes)

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec struct {
			Type        string `json:"type"`
			SessionID   string `json:"sessionId"`
			Cwd         string `json:"cwd"`
			Timestamp   string `json:"timestamp"`
			IsMeta      bool   `json:"isMeta"`
			IsSidechain bool   `json:"isSidechain"`
			Summary     string `json:"summary"`
			Message     struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec.SessionID != "" && nativeID == "" {
			nativeID = rec.SessionID
		}
		if rec.Cwd != "" && cwd == "" {
			cwd = strings.TrimSpace(rec.Cwd)
		}
		ts := parseRFC3339Millis(rec.Timestamp)
		if ts > 0 {
			if createdAt == 0 || ts < createdAt {
				createdAt = ts
			}
			if ts > updatedAt {
				updatedAt = ts
			}
		}

		switch rec.Type {
		case "summary":
			if s := strings.TrimSpace(rec.Summary); s != "" {
				summary = s
			}
		case "user":
			if rec.IsMeta || rec.IsSidechain {
				continue
			}
			text := extractClaudeUserText(rec.Message.Content)
			if text == "" || isWrapperPromptText(text) {
				continue
			}
			if firstUser == "" {
				firstUser = text
			}
			lastUser = text
			if inTurn && !summaryOnly {
				events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": ts})
			}
			inTurn = true
			if summaryOnly {
				events = append(events, Event{"type": "user_message"})
			} else {
				events = append(events, Event{
					"type":      "user_message",
					"id":        newID(),
					"blocks":    []Block{{"type": "text", "text": text}},
					"agentId":   sourceID,
					"agentName": displayName,
					"t":         ts,
				})
			}
		case "assistant":
			if rec.IsSidechain || summaryOnly {
				continue
			}
			appendClaudeAssistantEvents(&events, rec.Message.Content, ts)
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrTooLong) {
		return Meta{}, nil, nativeID, fmt.Errorf("解析 %s 会话失败：%w", displayName, err)
	}
	if inTurn && !summaryOnly {
		events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": updatedAt})
	}

	title := cleanTitle(summary, 240)
	if title == "" {
		title = cleanTitle(cleanExternalPreviewText(firstUser), 120)
	}
	preview := cleanExternalPreviewText(lastUser)
	if preview == "" {
		preview = cleanExternalPreviewText(firstUser)
	}
	meta := Meta{
		ID:        nativeID,
		Title:     title,
		AgentID:   sourceID,
		AgentName: displayName,
		Cwd:       cwd,
		Preview:   preview,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	return meta, events, nativeID, nil
}

func extractClaudeUserText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" || b.Type == "" {
			if t := strings.TrimSpace(b.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func appendClaudeAssistantEvents(events *[]Event, raw json.RawMessage, ts int64) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if strings.TrimSpace(s) != "" {
			*events = append(*events, Event{"type": "message_delta", "text": s, "t": ts})
		}
		return
	}
	var blocks []struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Thinking  string `json:"thinking"`
		ID        string `json:"id"`
		Name      string `json:"name"`
		Input     any    `json:"input"`
		Arguments any    `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" {
				*events = append(*events, Event{"type": "thought_delta", "text": b.Thinking, "t": ts})
			}
		case "text":
			if b.Text != "" {
				*events = append(*events, Event{"type": "message_delta", "text": b.Text, "t": ts})
			}
		case "tool_use", "toolCall":
			callID := b.ID
			if callID == "" {
				callID = newID()
			}
			rawIn := b.Input
			if rawIn == nil {
				rawIn = b.Arguments
			}
			*events = append(*events, Event{
				"type": "tool_call",
				"toolCall": map[string]any{
					"toolCallId": callID,
					"status":     "completed",
					"kind":       "other",
					"title":      b.Name,
					"rawInput":   rawIn,
				},
				"t": ts,
			})
		}
	}
}

// ============================================================================
// Pi-Family Scanner & Parser (Pi / Oh My Pi)
// ============================================================================

func scanPiFamilySessions(cfg piFamilyConfig, agentAvailable bool) []externalSessionRef {
	root := cfg.sessionsDir()
	if !isDir(root) {
		return nil
	}
	var refs []externalSessionRef
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		ref, ok := inspectPiFamilyFile(cfg.id, path, info, agentAvailable)
		if ok {
			refs = append(refs, ref)
		}
		return nil
	})
	return refs
}

func inspectPiFamilyFile(sourceID, path string, info fs.FileInfo, agentAvailable bool) (externalSessionRef, bool) {
	meta, events, nativeID, err := parsePiFamilyJSONL(sourceID, path, true)
	if err != nil {
		return externalSessionRef{}, false
	}
	turns := countTransferTurns(events)
	if turns == 0 && strings.TrimSpace(meta.Title) == "" && strings.TrimSpace(meta.Preview) == "" {
		return externalSessionRef{}, false
	}
	if nativeID == "" {
		nativeID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	updatedAt := meta.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = info.ModTime().UnixMilli()
	}
	createdAt := meta.CreatedAt
	if createdAt <= 0 {
		createdAt = updatedAt
	}
	displayName := externalAgentDisplayName(sourceID)
	title := cleanTitle(meta.Title, 240)
	if title == "" {
		title = displayName + " 会话"
	}
	_, cwdOK := transferUsableLocalDir(meta.Cwd)
	id := externalSessionID(sourceID, path)
	summary := ExternalSessionSummary{
		ID:             id,
		SourceID:       sourceID,
		NativeID:       nativeID,
		Title:          title,
		AgentID:        sourceID,
		AgentName:      displayName,
		Cwd:            meta.Cwd,
		Preview:        meta.Preview,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
		Bytes:          info.Size(),
		TurnCount:      turns,
		AgentAvailable: agentAvailable,
		CwdAvailable:   meta.Cwd == "" || cwdOK,
	}
	return externalSessionRef{
		id:       id,
		sourceID: sourceID,
		nativeID: nativeID,
		path:     path,
		summary:  summary,
	}, true
}

func parsePiFamilyJSONL(sourceID, path string, summaryOnly bool) (Meta, []Event, string, error) {
	displayName := externalAgentDisplayName(sourceID)
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, nil, "", fmt.Errorf("读取 %s 会话失败：%w", displayName, err)
	}
	defer f.Close()

	var (
		nativeID     string
		cwd          string
		sessionTitle string
		firstUser    string
		lastUser     string
		createdAt    int64
		updatedAt    int64
		events       []Event
		inTurn       bool
	)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), externalScanMaxBytes)

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Cwd       string          `json:"cwd"`
			Title     string          `json:"title"`
			Name      string          `json:"name"`
			Timestamp json.RawMessage `json:"timestamp"`
			Message   struct {
				Role      string          `json:"role"`
				Content   json.RawMessage `json:"content"`
				Timestamp json.RawMessage `json:"timestamp"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		ts := parseAnyTimestampMillis(rec.Timestamp)
		if ts == 0 {
			ts = parseAnyTimestampMillis(rec.Message.Timestamp)
		}
		if ts > 0 {
			if createdAt == 0 || ts < createdAt {
				createdAt = ts
			}
			if ts > updatedAt {
				updatedAt = ts
			}
		}

		switch rec.Type {
		case "title":
			if s := strings.TrimSpace(rec.Title); s != "" {
				sessionTitle = s
			}
		case "session_info":
			if s := strings.TrimSpace(rec.Name); s != "" {
				sessionTitle = s
			}
		case "session":
			if rec.ID != "" && nativeID == "" {
				nativeID = rec.ID
			}
			if rec.Cwd != "" && cwd == "" {
				cwd = strings.TrimSpace(rec.Cwd)
			}
		case "message":
			role := strings.ToLower(strings.TrimSpace(rec.Message.Role))
			switch role {
			case "user":
				text := extractClaudeUserText(rec.Message.Content)
				if text == "" || isWrapperPromptText(text) {
					continue
				}
				if firstUser == "" {
					firstUser = text
				}
				lastUser = text
				if inTurn && !summaryOnly {
					events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": ts})
				}
				inTurn = true
				if summaryOnly {
					events = append(events, Event{"type": "user_message"})
				} else {
					events = append(events, Event{
						"type":      "user_message",
						"id":        newID(),
						"blocks":    []Block{{"type": "text", "text": text}},
						"agentId":   sourceID,
						"agentName": displayName,
						"t":         ts,
					})
				}
			case "assistant":
				if summaryOnly {
					continue
				}
				appendClaudeAssistantEvents(&events, rec.Message.Content, ts)
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrTooLong) {
		return Meta{}, nil, nativeID, fmt.Errorf("解析 %s 会话失败：%w", displayName, err)
	}
	if inTurn && !summaryOnly {
		events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": updatedAt})
	}

	title := cleanTitle(sessionTitle, 240)
	if title == "" {
		title = cleanTitle(cleanExternalPreviewText(firstUser), 120)
	}
	preview := cleanExternalPreviewText(lastUser)
	if preview == "" {
		preview = cleanExternalPreviewText(firstUser)
	}
	meta := Meta{
		ID:        nativeID,
		Title:     title,
		AgentID:   sourceID,
		AgentName: displayName,
		Cwd:       cwd,
		Preview:   preview,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	return meta, events, nativeID, nil
}

// ============================================================================
// Codex Scanner & Parser
// ============================================================================

func scanCodexSessions(codexDir string, agentAvailable bool) []externalSessionRef {
	var roots []string
	for _, sub := range []string{"sessions", "archived_sessions"} {
		p := filepath.Join(codexDir, sub)
		if isDir(p) {
			roots = append(roots, p)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	var refs []externalSessionRef
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() == 0 {
				return nil
			}
			ref, ok := inspectCodexFile(path, info, agentAvailable)
			if ok {
				refs = append(refs, ref)
			}
			return nil
		})
	}
	return refs
}

func inspectCodexFile(path string, info fs.FileInfo, agentAvailable bool) (externalSessionRef, bool) {
	meta, events, nativeID, err := parseCodexJSONL(path, true)
	if err != nil {
		return externalSessionRef{}, false
	}
	turns := countTransferTurns(events)
	if turns == 0 && strings.TrimSpace(meta.Title) == "" && strings.TrimSpace(meta.Preview) == "" {
		return externalSessionRef{}, false
	}
	if nativeID == "" {
		nativeID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	updatedAt := meta.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = info.ModTime().UnixMilli()
	}
	createdAt := meta.CreatedAt
	if createdAt <= 0 {
		createdAt = updatedAt
	}
	title := cleanTitle(meta.Title, 240)
	if title == "" {
		title = "Codex 会话"
	}
	_, cwdOK := transferUsableLocalDir(meta.Cwd)
	id := externalSessionID("codex", path)
	summary := ExternalSessionSummary{
		ID:             id,
		SourceID:       "codex",
		NativeID:       nativeID,
		Title:          title,
		AgentID:        "codex",
		AgentName:      externalAgentDisplayName("codex"),
		Cwd:            meta.Cwd,
		Preview:        meta.Preview,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
		Bytes:          info.Size(),
		TurnCount:      turns,
		AgentAvailable: agentAvailable,
		CwdAvailable:   meta.Cwd == "" || cwdOK,
	}
	return externalSessionRef{
		id:       id,
		sourceID: "codex",
		nativeID: nativeID,
		path:     path,
		summary:  summary,
	}, true
}

func parseCodexJSONL(path string, summaryOnly bool) (Meta, []Event, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, nil, "", fmt.Errorf("读取 Codex 会话失败：%w", err)
	}
	defer f.Close()

	var (
		nativeID      string
		cwd           string
		createdAt     int64
		updatedAt     int64
		firstUser     string
		lastUser      string
		respEvents    []Event
		fallbackEvs   []Event
		respInTurn    bool
		fallInTurn    bool
		hasRespMsgs   bool
		fallFirstUser string
		fallLastUser  string
	)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), externalScanMaxBytes)

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var env struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(line, &env); err != nil {
			continue
		}
		ts := parseRFC3339Millis(env.Timestamp)
		if ts > 0 {
			if createdAt == 0 || ts < createdAt {
				createdAt = ts
			}
			if ts > updatedAt {
				updatedAt = ts
			}
		}

		switch env.Type {
		case "session_meta":
			var p struct {
				ID        string `json:"id"`
				Cwd       string `json:"cwd"`
				Timestamp string `json:"timestamp"`
			}
			if json.Unmarshal(env.Payload, &p) == nil {
				if p.ID != "" {
					nativeID = p.ID
				}
				if p.Cwd != "" {
					cwd = strings.TrimSpace(p.Cwd)
				}
				if pts := parseRFC3339Millis(p.Timestamp); pts > 0 {
					if createdAt == 0 || pts < createdAt {
						createdAt = pts
					}
					if pts > updatedAt {
						updatedAt = pts
					}
				}
			}

		case "response_item":
			var p struct {
				Type      string          `json:"type"`
				Role      string          `json:"role"`
				Content   json.RawMessage `json:"content"`
				Name      string          `json:"name"`
				CallID    string          `json:"call_id"`
				Arguments string          `json:"arguments"`
				Input     any             `json:"input"`
				Summary   []struct {
					Text string `json:"text"`
				} `json:"summary"`
			}
			if json.Unmarshal(env.Payload, &p) != nil {
				continue
			}
			switch p.Type {
			case "message":
				text := extractCodexMessageText(p.Content)
				if p.Role == "user" {
					if text == "" || isWrapperPromptText(text) {
						continue
					}
					hasRespMsgs = true
					if firstUser == "" {
						firstUser = text
					}
					lastUser = text
					if respInTurn && !summaryOnly {
						respEvents = append(respEvents, Event{"type": "turn_end", "stopReason": "end_turn", "t": ts})
					}
					respInTurn = true
					if summaryOnly {
						respEvents = append(respEvents, Event{"type": "user_message"})
					} else {
						respEvents = append(respEvents, Event{
							"type":      "user_message",
							"id":        newID(),
							"blocks":    []Block{{"type": "text", "text": text}},
							"agentId":   "codex",
							"agentName": externalAgentDisplayName("codex"),
							"t":         ts,
						})
					}
				} else if p.Role == "assistant" {
					if text == "" {
						continue
					}
					hasRespMsgs = true
					if !summaryOnly {
						respEvents = append(respEvents, Event{"type": "message_delta", "text": text, "t": ts})
					}
				}
			case "reasoning":
				if summaryOnly {
					continue
				}
				var parts []string
				for _, s := range p.Summary {
					if t := strings.TrimSpace(s.Text); t != "" {
						parts = append(parts, t)
					}
				}
				if len(parts) > 0 {
					respEvents = append(respEvents, Event{
						"type": "thought_delta",
						"text": strings.Join(parts, "\n"),
						"t":    ts,
					})
				}
			case "function_call", "custom_tool_call":
				if summaryOnly {
					continue
				}
				callID := p.CallID
				if callID == "" {
					callID = newID()
				}
				var rawInput any = p.Input
				if rawInput == nil && strings.TrimSpace(p.Arguments) != "" {
					var parsed any
					if json.Unmarshal([]byte(p.Arguments), &parsed) == nil {
						rawInput = parsed
					} else {
						rawInput = p.Arguments
					}
				}
				respEvents = append(respEvents, Event{
					"type": "tool_call",
					"toolCall": map[string]any{
						"toolCallId": callID,
						"status":     "completed",
						"kind":       "other",
						"title":      p.Name,
						"rawInput":   rawInput,
					},
					"t": ts,
				})
			}

		case "event_msg":
			var p struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Text    string `json:"text"`
			}
			if json.Unmarshal(env.Payload, &p) != nil {
				continue
			}
			switch p.Type {
			case "user_message":
				text := strings.TrimSpace(p.Message)
				if text == "" {
					text = strings.TrimSpace(p.Text)
				}
				if text == "" || isWrapperPromptText(text) {
					continue
				}
				if fallFirstUser == "" {
					fallFirstUser = text
				}
				fallLastUser = text
				if fallInTurn && !summaryOnly {
					fallbackEvs = append(fallbackEvs, Event{"type": "turn_end", "stopReason": "end_turn", "t": ts})
				}
				fallInTurn = true
				if summaryOnly {
					fallbackEvs = append(fallbackEvs, Event{"type": "user_message"})
				} else {
					fallbackEvs = append(fallbackEvs, Event{
						"type":      "user_message",
						"id":        newID(),
						"blocks":    []Block{{"type": "text", "text": text}},
						"agentId":   "codex",
						"agentName": externalAgentDisplayName("codex"),
						"t":         ts,
					})
				}
			case "agent_message":
				if summaryOnly {
					continue
				}
				text := strings.TrimSpace(p.Message)
				if text == "" {
					text = strings.TrimSpace(p.Text)
				}
				if text != "" {
					fallbackEvs = append(fallbackEvs, Event{"type": "message_delta", "text": text, "t": ts})
				}
			case "agent_reasoning":
				if summaryOnly {
					continue
				}
				text := strings.TrimSpace(p.Text)
				if text == "" {
					text = strings.TrimSpace(p.Message)
				}
				if text != "" {
					fallbackEvs = append(fallbackEvs, Event{"type": "thought_delta", "text": text, "t": ts})
				}
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrTooLong) {
		return Meta{}, nil, nativeID, fmt.Errorf("解析 Codex 会话失败：%w", err)
	}

	events := respEvents
	if !hasRespMsgs && len(fallbackEvs) > 0 {
		events = fallbackEvs
		firstUser = fallFirstUser
		lastUser = fallLastUser
		if fallInTurn && !summaryOnly {
			events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": updatedAt})
		}
	} else if respInTurn && !summaryOnly {
		events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": updatedAt})
	}

	title := cleanTitle(cleanExternalPreviewText(firstUser), 120)
	preview := cleanExternalPreviewText(lastUser)
	if preview == "" {
		preview = cleanExternalPreviewText(firstUser)
	}
	meta := Meta{
		ID:        nativeID,
		Title:     title,
		AgentID:   "codex",
		AgentName: externalAgentDisplayName("codex"),
		Cwd:       cwd,
		Preview:   preview,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	return meta, events, nativeID, nil
}

func extractCodexMessageText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		if p.Type == "input_text" || p.Type == "output_text" || p.Type == "text" {
			if t := strings.TrimSpace(p.Text); t != "" {
				out = append(out, t)
			}
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// ============================================================================
// OpenCode Scanner & Parser
// ============================================================================

type opencodeSessionFile struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Directory string `json:"directory"`
	Time      struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}

func scanOpenCodeSessions(storageDir string, agentAvailable bool) []externalSessionRef {
	sessionRoot := filepath.Join(storageDir, "session")
	if !isDir(sessionRoot) {
		return nil
	}
	var refs []externalSessionRef
	_ = filepath.WalkDir(sessionRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > 2<<20 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var sf opencodeSessionFile
		if json.Unmarshal(raw, &sf) != nil || strings.TrimSpace(sf.ID) == "" {
			return nil
		}
		createdAt := sf.Time.Created
		updatedAt := sf.Time.Updated
		if updatedAt <= 0 {
			updatedAt = info.ModTime().UnixMilli()
		}
		if createdAt <= 0 {
			createdAt = updatedAt
		}
		cwd := strings.TrimSpace(sf.Directory)
		_, cwdOK := transferUsableLocalDir(cwd)
		title := cleanTitle(sf.Title, 240)
		if title == "" {
			title = "OpenCode 会话"
		}
		id := externalSessionID("opencode", path)
		refs = append(refs, externalSessionRef{
			id:         id,
			sourceID:   "opencode",
			nativeID:   sf.ID,
			path:       path,
			storageDir: storageDir,
			summary: ExternalSessionSummary{
				ID:             id,
				SourceID:       "opencode",
				NativeID:       sf.ID,
				Title:          title,
				AgentID:        "opencode",
				AgentName:      externalAgentDisplayName("opencode"),
				Cwd:            cwd,
				Preview:        title,
				CreatedAt:      createdAt,
				UpdatedAt:      updatedAt,
				Bytes:          info.Size(),
				TurnCount:      0,
				AgentAvailable: agentAvailable,
				CwdAvailable:   cwd == "" || cwdOK,
			},
		})
		return nil
	})
	return refs
}

func parseOpenCodeSession(ref externalSessionRef) (Meta, []Event, error) {
	msgDir := filepath.Join(ref.storageDir, "message", ref.nativeID)
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		return Meta{}, nil, fmt.Errorf("读取 OpenCode 消息目录失败：%w", err)
	}
	type ocMsg struct {
		ID   string `json:"id"`
		Role string `json:"role"`
		Time struct {
			Created int64 `json:"created"`
		} `json:"time"`
	}
	var msgs []ocMsg
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(msgDir, e.Name()))
		if err != nil {
			continue
		}
		var m ocMsg
		if json.Unmarshal(raw, &m) == nil && m.ID != "" {
			msgs = append(msgs, m)
		}
	}
	sort.Slice(msgs, func(i, j int) bool {
		if msgs[i].Time.Created != msgs[j].Time.Created {
			return msgs[i].Time.Created < msgs[j].Time.Created
		}
		return msgs[i].ID < msgs[j].ID
	})

	var (
		events    []Event
		inTurn    bool
		firstUser string
		lastUser  string
	)
	for _, m := range msgs {
		partDir := filepath.Join(ref.storageDir, "part", m.ID)
		partFiles, _ := os.ReadDir(partDir)
		sort.Slice(partFiles, func(i, j int) bool { return partFiles[i].Name() < partFiles[j].Name() })
		var textParts []string
		for _, pf := range partFiles {
			if pf.IsDir() || !strings.HasSuffix(pf.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(partDir, pf.Name()))
			if err != nil {
				continue
			}
			var part struct {
				Type  string `json:"type"`
				Text  string `json:"text"`
				Tool  string `json:"tool"`
				State struct {
					Input any `json:"input"`
				} `json:"state"`
			}
			if json.Unmarshal(raw, &part) != nil {
				continue
			}
			switch part.Type {
			case "text":
				if strings.TrimSpace(part.Text) != "" {
					textParts = append(textParts, part.Text)
				}
			case "reasoning":
				if m.Role == "assistant" && strings.TrimSpace(part.Text) != "" {
					events = append(events, Event{"type": "thought_delta", "text": part.Text, "t": m.Time.Created})
				}
			case "tool":
				if m.Role == "assistant" && part.Tool != "" {
					events = append(events, Event{
						"type": "tool_call",
						"toolCall": map[string]any{
							"toolCallId": newID(),
							"status":     "completed",
							"kind":       "other",
							"title":      part.Tool,
							"rawInput":   part.State.Input,
						},
						"t": m.Time.Created,
					})
				}
			}
		}
		joined := strings.TrimSpace(strings.Join(textParts, "\n"))
		if m.Role == "user" {
			if joined == "" {
				continue
			}
			if firstUser == "" {
				firstUser = joined
			}
			lastUser = joined
			if inTurn {
				events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": m.Time.Created})
			}
			inTurn = true
			events = append(events, Event{
				"type":      "user_message",
				"id":        newID(),
				"blocks":    []Block{{"type": "text", "text": joined}},
				"agentId":   "opencode",
				"agentName": externalAgentDisplayName("opencode"),
				"t":         m.Time.Created,
			})
		} else if m.Role == "assistant" && joined != "" {
			events = append(events, Event{"type": "message_delta", "text": joined, "t": m.Time.Created})
		}
	}
	if inTurn {
		events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": ref.summary.UpdatedAt})
	}
	preview := cleanExternalPreviewText(lastUser)
	if preview == "" {
		preview = cleanExternalPreviewText(firstUser)
	}
	meta := Meta{
		ID:        ref.nativeID,
		Title:     ref.summary.Title,
		AgentID:   "opencode",
		AgentName: externalAgentDisplayName("opencode"),
		Cwd:       ref.summary.Cwd,
		Preview:   preview,
		CreatedAt: ref.summary.CreatedAt,
		UpdatedAt: ref.summary.UpdatedAt,
	}
	return meta, events, nil
}

// ============================================================================
// Gemini CLI Scanner & Parser (~/.gemini/tmp/<hash>/chats/session-*.json[l])
// ============================================================================

type geminiCLIMessage struct {
	ID        string          `json:"id"`
	Timestamp json.RawMessage `json:"timestamp"`
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	Thoughts  json.RawMessage `json:"thoughts"`
	ToolCalls []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Args any    `json:"args"`
	} `json:"toolCalls"`
}

func scanGeminiCLISessions(tmpDir string, agentAvailable bool) []externalSessionRef {
	if !isDir(tmpDir) {
		return nil
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil
	}
	var refs []externalSessionRef
	for _, proj := range entries {
		if !proj.IsDir() {
			continue
		}
		chatsDir := filepath.Join(tmpDir, proj.Name(), "chats")
		if !isDir(chatsDir) {
			continue
		}
		files, err := os.ReadDir(chatsDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			name := f.Name()
			if !strings.HasPrefix(name, "session-") || (!strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".jsonl")) {
				continue
			}
			fullPath := filepath.Join(chatsDir, name)
			info, err := f.Info()
			if err != nil || info.Size() == 0 || info.Size() > 32<<20 {
				continue
			}
			ref, ok := inspectGeminiCLIFile(fullPath, info, agentAvailable)
			if ok {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

func inspectGeminiCLIFile(path string, info fs.FileInfo, agentAvailable bool) (externalSessionRef, bool) {
	meta, events, nativeID, err := parseGeminiCLISession(path, true)
	if err != nil {
		return externalSessionRef{}, false
	}
	turns := countTransferTurns(events)
	if turns == 0 && strings.TrimSpace(meta.Title) == "" && strings.TrimSpace(meta.Preview) == "" {
		return externalSessionRef{}, false
	}
	if nativeID == "" {
		nativeID = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".jsonl"), ".json")
	}
	updatedAt := meta.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = info.ModTime().UnixMilli()
	}
	createdAt := meta.CreatedAt
	if createdAt <= 0 {
		createdAt = updatedAt
	}
	title := cleanTitle(meta.Title, 240)
	if title == "" {
		title = "Gemini CLI 会话"
	}
	_, cwdOK := transferUsableLocalDir(meta.Cwd)
	id := externalSessionID("gemini-cli", path)
	summary := ExternalSessionSummary{
		ID:             id,
		SourceID:       "gemini-cli",
		NativeID:       nativeID,
		Title:          title,
		AgentID:        "gemini-cli",
		AgentName:      externalAgentDisplayName("gemini-cli"),
		Cwd:            meta.Cwd,
		Preview:        meta.Preview,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
		Bytes:          info.Size(),
		TurnCount:      turns,
		AgentAvailable: agentAvailable,
		CwdAvailable:   meta.Cwd == "" || cwdOK,
	}
	return externalSessionRef{
		id:       id,
		sourceID: "gemini-cli",
		nativeID: nativeID,
		path:     path,
		summary:  summary,
	}, true
}

func parseGeminiCLISession(path string, summaryOnly bool) (Meta, []Event, string, error) {
	var (
		nativeID  string
		cwd       string
		summary   string
		createdAt int64
		updatedAt int64
		msgs      []geminiCLIMessage
	)

	if strings.HasSuffix(path, ".jsonl") {
		f, err := os.Open(path)
		if err != nil {
			return Meta{}, nil, "", fmt.Errorf("读取 Gemini CLI 会话失败：%w", err)
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), externalScanMaxBytes)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var hdr struct {
				SessionID   string          `json:"sessionId"`
				Cwd         string          `json:"cwd"`
				Summary     string          `json:"summary"`
				StartTime   json.RawMessage `json:"startTime"`
				LastUpdated json.RawMessage `json:"lastUpdated"`
			}
			if json.Unmarshal(line, &hdr) == nil {
				if hdr.SessionID != "" && nativeID == "" {
					nativeID = hdr.SessionID
				}
				if hdr.Cwd != "" && cwd == "" {
					cwd = strings.TrimSpace(hdr.Cwd)
				}
				if hdr.Summary != "" && summary == "" {
					summary = strings.TrimSpace(hdr.Summary)
				}
				if ts := parseAnyTimestampMillis(hdr.StartTime); ts > 0 && (createdAt == 0 || ts < createdAt) {
					createdAt = ts
				}
				if ts := parseAnyTimestampMillis(hdr.LastUpdated); ts > updatedAt {
					updatedAt = ts
				}
			}
			var m geminiCLIMessage
			if json.Unmarshal(line, &m) == nil && (m.Type != "" || m.Role != "") {
				msgs = append(msgs, m)
			}
		}
	} else {
		raw, err := os.ReadFile(path)
		if err != nil {
			return Meta{}, nil, "", fmt.Errorf("读取 Gemini CLI 会话失败：%w", err)
		}
		var doc struct {
			SessionID   string             `json:"sessionId"`
			Cwd         string             `json:"cwd"`
			Summary     string             `json:"summary"`
			StartTime   json.RawMessage    `json:"startTime"`
			LastUpdated json.RawMessage    `json:"lastUpdated"`
			Messages    []geminiCLIMessage `json:"messages"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return Meta{}, nil, "", fmt.Errorf("解析 Gemini CLI 会话失败：%w", err)
		}
		nativeID = doc.SessionID
		cwd = strings.TrimSpace(doc.Cwd)
		summary = strings.TrimSpace(doc.Summary)
		createdAt = parseAnyTimestampMillis(doc.StartTime)
		updatedAt = parseAnyTimestampMillis(doc.LastUpdated)
		msgs = doc.Messages
	}

	var (
		events    []Event
		inTurn    bool
		firstUser string
		lastUser  string
	)
	for _, m := range msgs {
		ts := parseAnyTimestampMillis(m.Timestamp)
		if ts > 0 {
			if createdAt == 0 || ts < createdAt {
				createdAt = ts
			}
			if ts > updatedAt {
				updatedAt = ts
			}
		}
		kind := strings.ToLower(strings.TrimSpace(m.Type))
		if kind == "" {
			kind = strings.ToLower(strings.TrimSpace(m.Role))
		}
		text := extractClaudeUserText(m.Content)
		switch kind {
		case "user":
			if text == "" || isWrapperPromptText(text) {
				continue
			}
			if firstUser == "" {
				firstUser = text
			}
			lastUser = text
			if inTurn && !summaryOnly {
				events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": ts})
			}
			inTurn = true
			if summaryOnly {
				events = append(events, Event{"type": "user_message"})
			} else {
				events = append(events, Event{
					"type":      "user_message",
					"id":        newID(),
					"blocks":    []Block{{"type": "text", "text": text}},
					"agentId":   "gemini-cli",
					"agentName": externalAgentDisplayName("gemini-cli"),
					"t":         ts,
				})
			}
		case "gemini", "model", "assistant":
			if summaryOnly {
				continue
			}
			if thought := extractGeminiThoughts(m.Thoughts); thought != "" {
				events = append(events, Event{"type": "thought_delta", "text": thought, "t": ts})
			}
			for _, tc := range m.ToolCalls {
				callID := tc.ID
				if callID == "" {
					callID = newID()
				}
				events = append(events, Event{
					"type": "tool_call",
					"toolCall": map[string]any{
						"toolCallId": callID,
						"status":     "completed",
						"kind":       "other",
						"title":      tc.Name,
						"rawInput":   tc.Args,
					},
					"t": ts,
				})
			}
			if text != "" {
				events = append(events, Event{"type": "message_delta", "text": text, "t": ts})
			}
		}
	}
	if inTurn && !summaryOnly {
		events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": updatedAt})
	}

	title := cleanTitle(summary, 240)
	if title == "" {
		title = cleanTitle(cleanExternalPreviewText(firstUser), 120)
	}
	preview := cleanExternalPreviewText(lastUser)
	if preview == "" {
		preview = cleanExternalPreviewText(firstUser)
	}
	meta := Meta{
		ID:        nativeID,
		Title:     title,
		AgentID:   "gemini-cli",
		AgentName: externalAgentDisplayName("gemini-cli"),
		Cwd:       cwd,
		Preview:   preview,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	return meta, events, nativeID, nil
}

func extractGeminiThoughts(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var items []struct {
		Subject     string `json:"subject"`
		Description string `json:"description"`
		Text        string `json:"text"`
	}
	if json.Unmarshal(raw, &items) == nil {
		var parts []string
		for _, it := range items {
			switch {
			case it.Subject != "" && it.Description != "":
				parts = append(parts, it.Subject+": "+it.Description)
			case it.Description != "":
				parts = append(parts, it.Description)
			case it.Text != "":
				parts = append(parts, it.Text)
			case it.Subject != "":
				parts = append(parts, it.Subject)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}

// ============================================================================
// Generic JSONL/JSON Scanner & Parser (Grok / Antigravity)
// ============================================================================

func scanGenericAgentSessions(sourceID, root string, agentAvailable, allowJSON bool) []externalSessionRef {
	if !isDir(root) {
		return nil
	}
	var refs []externalSessionRef
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		isJSONL := strings.HasSuffix(name, ".jsonl")
		isJSON := allowJSON && strings.HasSuffix(name, ".json") && name != "settings.json" && name != "config.json" && name != "state.json"
		if !isJSONL && !isJSON {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > 32<<20 {
			return nil
		}
		ref, ok := inspectGenericAgentFile(sourceID, path, info, agentAvailable)
		if ok {
			refs = append(refs, ref)
		}
		return nil
	})
	return refs
}

func inspectGenericAgentFile(sourceID, path string, info fs.FileInfo, agentAvailable bool) (externalSessionRef, bool) {
	meta, events, nativeID, err := parseGenericAgentSession(sourceID, path, true)
	if err != nil {
		return externalSessionRef{}, false
	}
	turns := countTransferTurns(events)
	if turns == 0 {
		return externalSessionRef{}, false
	}
	if nativeID == "" {
		nativeID = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".jsonl"), ".json")
	}
	updatedAt := meta.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = info.ModTime().UnixMilli()
	}
	createdAt := meta.CreatedAt
	if createdAt <= 0 {
		createdAt = updatedAt
	}
	displayName := externalAgentDisplayName(sourceID)
	title := cleanTitle(meta.Title, 240)
	if title == "" {
		title = displayName + " 会话"
	}
	_, cwdOK := transferUsableLocalDir(meta.Cwd)
	id := externalSessionID(sourceID, path)
	summary := ExternalSessionSummary{
		ID:             id,
		SourceID:       sourceID,
		NativeID:       nativeID,
		Title:          title,
		AgentID:        sourceID,
		AgentName:      displayName,
		Cwd:            meta.Cwd,
		Preview:        meta.Preview,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
		Bytes:          info.Size(),
		TurnCount:      turns,
		AgentAvailable: agentAvailable,
		CwdAvailable:   meta.Cwd == "" || cwdOK,
	}
	return externalSessionRef{
		id:       id,
		sourceID: sourceID,
		nativeID: nativeID,
		path:     path,
		summary:  summary,
	}, true
}

func parseGenericAgentSession(sourceID, path string, summaryOnly bool) (Meta, []Event, string, error) {
	displayName := externalAgentDisplayName(sourceID)
	var (
		nativeID     string
		cwd          string
		sessionTitle string
		firstUser    string
		lastUser     string
		createdAt    int64
		updatedAt    int64
		events       []Event
		inTurn       bool
	)

	appendRecord := func(role string, content json.RawMessage, textFallback string, ts int64) {
		if ts > 0 {
			if createdAt == 0 || ts < createdAt {
				createdAt = ts
			}
			if ts > updatedAt {
				updatedAt = ts
			}
		}
		role = strings.ToLower(strings.TrimSpace(role))
		switch role {
		case "user", "human":
			text := extractClaudeUserText(content)
			if text == "" {
				text = strings.TrimSpace(textFallback)
			}
			if text == "" || isWrapperPromptText(text) {
				return
			}
			if firstUser == "" {
				firstUser = text
			}
			lastUser = text
			if inTurn && !summaryOnly {
				events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": ts})
			}
			inTurn = true
			if summaryOnly {
				events = append(events, Event{"type": "user_message"})
			} else {
				events = append(events, Event{
					"type":      "user_message",
					"id":        newID(),
					"blocks":    []Block{{"type": "text", "text": text}},
					"agentId":   sourceID,
					"agentName": displayName,
					"t":         ts,
				})
			}
		case "assistant", "model", "agent":
			if summaryOnly {
				return
			}
			if len(bytes.TrimSpace(content)) > 0 {
				appendClaudeAssistantEvents(&events, content, ts)
			} else if strings.TrimSpace(textFallback) != "" {
				events = append(events, Event{"type": "message_delta", "text": textFallback, "t": ts})
			}
		}
	}

	if strings.HasSuffix(path, ".json") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return Meta{}, nil, "", fmt.Errorf("读取 %s 会话失败：%w", displayName, err)
		}
		var doc struct {
			ID        string          `json:"id"`
			SessionID string          `json:"sessionId"`
			Title     string          `json:"title"`
			Summary   string          `json:"summary"`
			Cwd       string          `json:"cwd"`
			Directory string          `json:"directory"`
			CreatedAt json.RawMessage `json:"createdAt"`
			UpdatedAt json.RawMessage `json:"updatedAt"`
			Messages  []struct {
				Role      string          `json:"role"`
				Type      string          `json:"type"`
				Content   json.RawMessage `json:"content"`
				Text      string          `json:"text"`
				Timestamp json.RawMessage `json:"timestamp"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return Meta{}, nil, "", fmt.Errorf("解析 %s 会话失败：%w", displayName, err)
		}
		nativeID = firstNonEmpty(doc.SessionID, doc.ID)
		sessionTitle = firstNonEmpty(doc.Title, doc.Summary)
		cwd = firstNonEmpty(doc.Cwd, doc.Directory)
		createdAt = parseAnyTimestampMillis(doc.CreatedAt)
		updatedAt = parseAnyTimestampMillis(doc.UpdatedAt)
		for _, m := range doc.Messages {
			role := firstNonEmpty(m.Role, m.Type)
			appendRecord(role, m.Content, m.Text, parseAnyTimestampMillis(m.Timestamp))
		}
	} else {
		f, err := os.Open(path)
		if err != nil {
			return Meta{}, nil, "", fmt.Errorf("读取 %s 会话失败：%w", displayName, err)
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), externalScanMaxBytes)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var rec struct {
				Type      string          `json:"type"`
				Role      string          `json:"role"`
				SessionID string          `json:"sessionId"`
				ID        string          `json:"id"`
				Cwd       string          `json:"cwd"`
				Directory string          `json:"directory"`
				Title     string          `json:"title"`
				Summary   string          `json:"summary"`
				Text      string          `json:"text"`
				Content   json.RawMessage `json:"content"`
				Timestamp json.RawMessage `json:"timestamp"`
				Message   struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
					Text    string          `json:"text"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &rec) != nil {
				continue
			}
			if nativeID == "" {
				nativeID = firstNonEmpty(rec.SessionID, rec.ID)
			}
			if cwd == "" {
				cwd = firstNonEmpty(rec.Cwd, rec.Directory)
			}
			if sessionTitle == "" {
				sessionTitle = firstNonEmpty(rec.Title, rec.Summary)
			}
			ts := parseAnyTimestampMillis(rec.Timestamp)
			role := firstNonEmpty(rec.Message.Role, rec.Role, rec.Type)
			content := rec.Message.Content
			if len(bytes.TrimSpace(content)) == 0 {
				content = rec.Content
			}
			textFallback := firstNonEmpty(rec.Message.Text, rec.Text)
			appendRecord(role, content, textFallback, ts)
		}
	}

	if inTurn && !summaryOnly {
		events = append(events, Event{"type": "turn_end", "stopReason": "end_turn", "t": updatedAt})
	}
	title := cleanTitle(sessionTitle, 240)
	if title == "" {
		title = cleanTitle(cleanExternalPreviewText(firstUser), 120)
	}
	preview := cleanExternalPreviewText(lastUser)
	if preview == "" {
		preview = cleanExternalPreviewText(firstUser)
	}
	meta := Meta{
		ID:        nativeID,
		Title:     title,
		AgentID:   sourceID,
		AgentName: displayName,
		Cwd:       cwd,
		Preview:   preview,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	return meta, events, nativeID, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func parseExternalSession(ref externalSessionRef) (Meta, []Event, error) {
	switch ref.sourceID {
	case "claude-code", "codebuddy", "qoder", "command-code":
		meta, events, _, err := parseClaudeFamilyJSONL(ref.sourceID, ref.path, false)
		return meta, events, err
	case "codex":
		meta, events, _, err := parseCodexJSONL(ref.path, false)
		return meta, events, err
	case "opencode":
		return parseOpenCodeSession(ref)
	case "pi", "oh-my-pi":
		meta, events, _, err := parsePiFamilyJSONL(ref.sourceID, ref.path, false)
		return meta, events, err
	case "gemini-cli":
		meta, events, _, err := parseGeminiCLISession(ref.path, false)
		return meta, events, err
	case "grok", "antigravity":
		meta, events, _, err := parseGenericAgentSession(ref.sourceID, ref.path, false)
		return meta, events, err
	default:
		return Meta{}, nil, fmt.Errorf("不支持的来源 Agent：%s", ref.sourceID)
	}
}

// ============================================================================
// Direct Native Export to Local Agents
// ============================================================================

type exportTurn struct {
	userText      string
	userTime      int64
	assistantText string
	thinkingText  string
	assistantTime int64
	tools         []string
}

func extractExportTurns(events []Event, fallbackTime int64) []exportTurn {
	var turns []exportTurn
	var cur *exportTurn
	var assistantBuf strings.Builder
	var thinkingBuf strings.Builder
	toolSeen := map[string]bool{}

	flush := func() {
		if cur == nil {
			return
		}
		cur.assistantText = strings.TrimSpace(assistantBuf.String())
		cur.thinkingText = strings.TrimSpace(thinkingBuf.String())
		if cur.assistantTime <= 0 {
			cur.assistantTime = cur.userTime
		}
		turns = append(turns, *cur)
		cur = nil
		assistantBuf.Reset()
		thinkingBuf.Reset()
		toolSeen = map[string]bool{}
	}

	for _, ev := range events {
		t, _ := ev["type"].(string)
		ts := eventTimestamp(ev, fallbackTime)
		switch t {
		case "user_message":
			flush()
			text := strings.TrimSpace(stripDisplayContext(extractUserBlocksText(ev["blocks"])))
			if text == "" {
				text = "[非文本消息]"
			}
			cur = &exportTurn{userText: text, userTime: ts}
		case "message_delta":
			if cur != nil {
				assistantBuf.WriteString(stringValue(ev["text"]))
				if ts > cur.assistantTime {
					cur.assistantTime = ts
				}
			}
		case "thought_delta":
			if cur != nil {
				thinkingBuf.WriteString(stringValue(ev["text"]))
			}
		case "tool_call", "tool_call_update":
			if cur == nil {
				continue
			}
			call, _ := ev["toolCall"].(map[string]any)
			if call == nil {
				continue
			}
			if s := summarizeHandoffToolCall(call); s != "" && !toolSeen[s] && len(cur.tools) < 12 {
				toolSeen[s] = true
				cur.tools = append(cur.tools, s)
			}
		}
	}
	flush()
	return turns
}

func eventTimestamp(ev Event, fallback int64) int64 {
	switch v := ev["t"].(type) {
	case int64:
		if v > 0 {
			return v
		}
	case float64:
		if v > 0 {
			return int64(v)
		}
	case int:
		if v > 0 {
			return int64(v)
		}
	}
	if fallback > 0 {
		return fallback
	}
	return now()
}

func formatRFC3339Millis(ms int64) string {
	if ms <= 0 {
		ms = now()
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func writeJSONLAtomically(dest string, lines [][]byte) error {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Errorf("创建目标目录失败：%w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".vane-export-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败：%w", err)
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	for _, line := range lines {
		if _, err := tmp.Write(line); err != nil {
			return err
		}
		if _, err := tmp.Write([]byte{'\n'}); err != nil {
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, abs); err != nil {
		if rerr := replaceTransferFile(tmpName, abs); rerr != nil {
			return rerr
		}
	}
	ok = true
	return nil
}

func exportConversationToClaudeFamily(m Meta, events []Event, cfg claudeFamilyConfig) (TransferExportedSession, error) {
	turns := extractExportTurns(events, m.UpdatedAt)
	if len(turns) == 0 {
		return TransferExportedSession{}, errors.New("该会话没有可导出的消息内容")
	}
	cwd := strings.TrimSpace(m.Cwd)
	if cwd == "" {
		cwd = expandHome("~")
	}
	sessionID := newUUIDv4()
	encoded := encodeClaudeProjectDir(cwd)
	destPath := filepath.Join(cfg.projectsDir(), encoded, sessionID+".jsonl")

	var lines [][]byte
	var parentUUID any = nil
	lastUUID := ""

	for _, turn := range turns {
		userUUID := newUUIDv4()
		userRec := map[string]any{
			"parentUuid":  parentUUID,
			"isSidechain": false,
			"userType":    "external",
			"cwd":         cwd,
			"sessionId":   sessionID,
			"version":     "2.1.0",
			"type":        "user",
			"message": map[string]any{
				"role":    "user",
				"content": turn.userText,
			},
			"uuid":      userUUID,
			"timestamp": formatRFC3339Millis(turn.userTime),
		}
		raw, err := json.Marshal(userRec)
		if err != nil {
			return TransferExportedSession{}, err
		}
		lines = append(lines, raw)
		parentUUID = userUUID
		lastUUID = userUUID

		body := turn.assistantText
		if len(turn.tools) > 0 {
			prefix := "[历史工具调用] " + strings.Join(turn.tools, "；")
			if body != "" {
				body = prefix + "\n\n" + body
			} else {
				body = prefix
			}
		}
		if body != "" || turn.thinkingText != "" {
			var content []map[string]any
			if turn.thinkingText != "" {
				content = append(content, map[string]any{
					"type":     "thinking",
					"thinking": turn.thinkingText,
				})
			}
			if body != "" {
				content = append(content, map[string]any{
					"type": "text",
					"text": body,
				})
			}
			asstUUID := newUUIDv4()
			asstRec := map[string]any{
				"parentUuid":  parentUUID,
				"isSidechain": false,
				"userType":    "external",
				"cwd":         cwd,
				"sessionId":   sessionID,
				"version":     "2.1.0",
				"type":        "assistant",
				"message": map[string]any{
					"role":    "assistant",
					"content": content,
				},
				"uuid":      asstUUID,
				"timestamp": formatRFC3339Millis(turn.assistantTime),
			}
			raw, err := json.Marshal(asstRec)
			if err != nil {
				return TransferExportedSession{}, err
			}
			lines = append(lines, raw)
			parentUUID = asstUUID
			lastUUID = asstUUID
		}
	}

	if title := strings.TrimSpace(m.Title); title != "" && lastUUID != "" {
		sumRec := map[string]any{
			"type":     "summary",
			"summary":  title,
			"leafUuid": lastUUID,
		}
		if raw, err := json.Marshal(sumRec); err == nil {
			lines = append(lines, raw)
		}
	}

	if err := writeJSONLAtomically(destPath, lines); err != nil {
		return TransferExportedSession{}, err
	}
	return TransferExportedSession{
		SourceID:        m.ID,
		Title:           m.Title,
		TargetAgentID:   cfg.id,
		TargetAgentName: externalAgentDisplayName(cfg.id),
		NativeSessionID: sessionID,
		Path:            destPath,
		Cwd:             cwd,
		ResumeCommand:   cfg.resumeCLI + " --resume " + sessionID,
	}, nil
}

func exportConversationToPiFamily(m Meta, events []Event, cfg piFamilyConfig) (TransferExportedSession, error) {
	turns := extractExportTurns(events, m.UpdatedAt)
	if len(turns) == 0 {
		return TransferExportedSession{}, errors.New("该会话没有可导出的消息内容")
	}
	cwd := strings.TrimSpace(m.Cwd)
	if cwd == "" {
		cwd = expandHome("~")
	}
	sessionID := newUUIDv4()
	nowUTC := time.Now().UTC()
	tsStamp := nowUTC.Format("2006-01-02T15-04-05-000Z")
	destPath := filepath.Join(cfg.sessionsDir(), encodePiSessionDir(cwd), fmt.Sprintf("%s_%s.jsonl", tsStamp, sessionID))

	var lines [][]byte
	if cfg.writeTitle {
		if title := strings.TrimSpace(m.Title); title != "" {
			if raw, err := json.Marshal(map[string]any{"type": "title", "title": title}); err == nil {
				lines = append(lines, raw)
			}
		}
	}
	startTS := formatRFC3339Millis(turns[0].userTime)
	headerRec := map[string]any{
		"type":      "session",
		"version":   3,
		"id":        sessionID,
		"timestamp": startTS,
		"cwd":       cwd,
	}
	raw, err := json.Marshal(headerRec)
	if err != nil {
		return TransferExportedSession{}, err
	}
	lines = append(lines, raw)

	var parentID any = nil
	for _, turn := range turns {
		userEntryID := newID()
		userRec := map[string]any{
			"type":      "message",
			"id":        userEntryID,
			"parentId":  parentID,
			"timestamp": formatRFC3339Millis(turn.userTime),
			"message": map[string]any{
				"role":      "user",
				"content":   []map[string]any{{"type": "text", "text": turn.userText}},
				"timestamp": turn.userTime,
			},
		}
		raw, err := json.Marshal(userRec)
		if err != nil {
			return TransferExportedSession{}, err
		}
		lines = append(lines, raw)
		parentID = userEntryID

		body := turn.assistantText
		if len(turn.tools) > 0 {
			prefix := "[历史工具调用] " + strings.Join(turn.tools, "；")
			if body != "" {
				body = prefix + "\n\n" + body
			} else {
				body = prefix
			}
		}
		if body != "" || turn.thinkingText != "" {
			var content []map[string]any
			if turn.thinkingText != "" {
				content = append(content, map[string]any{"type": "thinking", "thinking": turn.thinkingText})
			}
			if body != "" {
				content = append(content, map[string]any{"type": "text", "text": body})
			}
			asstEntryID := newID()
			asstRec := map[string]any{
				"type":      "message",
				"id":        asstEntryID,
				"parentId":  parentID,
				"timestamp": formatRFC3339Millis(turn.assistantTime),
				"message": map[string]any{
					"role":      "assistant",
					"content":   content,
					"timestamp": turn.assistantTime,
				},
			}
			raw, err := json.Marshal(asstRec)
			if err != nil {
				return TransferExportedSession{}, err
			}
			lines = append(lines, raw)
			parentID = asstEntryID
		}
	}

	if title := strings.TrimSpace(m.Title); title != "" && !cfg.writeTitle {
		infoRec := map[string]any{
			"type":      "session_info",
			"id":        newID(),
			"parentId":  parentID,
			"timestamp": formatRFC3339Millis(m.UpdatedAt),
			"name":      title,
		}
		if raw, err := json.Marshal(infoRec); err == nil {
			lines = append(lines, raw)
		}
	}

	if err := writeJSONLAtomically(destPath, lines); err != nil {
		return TransferExportedSession{}, err
	}
	return TransferExportedSession{
		SourceID:        m.ID,
		Title:           m.Title,
		TargetAgentID:   cfg.id,
		TargetAgentName: externalAgentDisplayName(cfg.id),
		NativeSessionID: sessionID,
		Path:            destPath,
		Cwd:             cwd,
		ResumeCommand:   cfg.resumeCLI + " --session " + quoteShellArg(destPath),
	}, nil
}

func exportConversationToCodex(m Meta, events []Event) (TransferExportedSession, error) {
	turns := extractExportTurns(events, m.UpdatedAt)
	if len(turns) == 0 {
		return TransferExportedSession{}, errors.New("该会话没有可导出的消息内容")
	}
	cwd := strings.TrimSpace(m.Cwd)
	if cwd == "" {
		cwd = expandHome("~")
	}
	sessionID := newUUIDv4()
	nowUTC := time.Now().UTC()
	relDir := filepath.Join(
		fmt.Sprintf("%04d", nowUTC.Year()),
		fmt.Sprintf("%02d", int(nowUTC.Month())),
		fmt.Sprintf("%02d", nowUTC.Day()),
	)
	fileName := fmt.Sprintf("rollout-%s-%s.jsonl", nowUTC.Format("2006-01-02T15-04-05"), sessionID)
	destPath := filepath.Join(codexSessionsDir(), relDir, fileName)

	var lines [][]byte
	startTS := formatRFC3339Millis(turns[0].userTime)
	metaRec := map[string]any{
		"timestamp": startTS,
		"type":      "session_meta",
		"payload": map[string]any{
			"id":          sessionID,
			"timestamp":   startTS,
			"cwd":         cwd,
			"originator":  "vane",
			"cli_version": "0.1.0",
			"source":      "cli",
		},
	}
	raw, err := json.Marshal(metaRec)
	if err != nil {
		return TransferExportedSession{}, err
	}
	lines = append(lines, raw)

	for _, turn := range turns {
		userTS := formatRFC3339Millis(turn.userTime)
		userRec := map[string]any{
			"timestamp": userTS,
			"type":      "response_item",
			"payload": map[string]any{
				"type": "message",
				"role": "user",
				"content": []map[string]any{
					{"type": "input_text", "text": turn.userText},
				},
			},
		}
		raw, err := json.Marshal(userRec)
		if err != nil {
			return TransferExportedSession{}, err
		}
		lines = append(lines, raw)

		body := turn.assistantText
		if len(turn.tools) > 0 {
			prefix := "[历史工具调用] " + strings.Join(turn.tools, "；")
			if body != "" {
				body = prefix + "\n\n" + body
			} else {
				body = prefix
			}
		}
		if body != "" {
			asstTS := formatRFC3339Millis(turn.assistantTime)
			asstRec := map[string]any{
				"timestamp": asstTS,
				"type":      "response_item",
				"payload": map[string]any{
					"type": "message",
					"role": "assistant",
					"content": []map[string]any{
						{"type": "output_text", "text": body},
					},
				},
			}
			raw, err := json.Marshal(asstRec)
			if err != nil {
				return TransferExportedSession{}, err
			}
			lines = append(lines, raw)
		}
	}

	if err := writeJSONLAtomically(destPath, lines); err != nil {
		return TransferExportedSession{}, err
	}
	return TransferExportedSession{
		SourceID:        m.ID,
		Title:           m.Title,
		TargetAgentID:   "codex",
		TargetAgentName: externalAgentDisplayName("codex"),
		NativeSessionID: sessionID,
		Path:            destPath,
		Cwd:             cwd,
		ResumeCommand:   "codex resume " + sessionID,
	}, nil
}

func (h *Host) runTransferExportToAgent(ctx context.Context, jobID string, ids []string, target string) {
	tm := h.transferManager()
	defer tm.wg.Done()

	claudeCfgs := claudeFamilyConfigs()
	piCfgs := piFamilyConfigs()
	targetName := externalAgentDisplayName(target)
	exported := []TransferExportedSession{}
	failures := []TransferFailure{}

	for i, id := range ids {
		if ctx.Err() != nil {
			tm.updateJob(jobID, func(j *TransferJob) {
				j.ExportedSessions = append([]TransferExportedSession(nil), exported...)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, false)
			tm.finishCancelled(jobID, fmt.Sprintf("已取消导出，已写入 %s 的 %d 条会话保留", targetName, len(exported)))
			return
		}
		m, ok := h.store.meta(id)
		if !ok {
			failures = append(failures, TransferFailure{ID: id, Error: "对话不存在"})
			tm.updateJob(jobID, func(j *TransferJob) {
				j.Completed = i + 1
				j.Percent = (i + 1) * 100 / len(ids)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, true)
			continue
		}
		title := m.Title
		if strings.TrimSpace(title) == "" {
			title = "未命名对话"
		}
		tm.updateJob(jobID, func(j *TransferJob) {
			j.Current = title
			j.Message = fmt.Sprintf("正在导出到 %s", targetName)
		}, true)

		if m.Ephemeral {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: "旁聊会话仅存在于内存，不能导出"})
		} else if h.transferConversationBusy(id) {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: "当前回合仍在运行，未能导出"})
		} else {
			events, _ := h.store.transcriptSnapshot(id)
			if h.transferConversationBusy(id) {
				failures = append(failures, TransferFailure{ID: id, Title: title, Error: "导出过程中对话开始运行，请重新导出"})
			} else {
				var res TransferExportedSession
				var err error
				switch target {
				case "claude-code", "codebuddy", "qoder", "command-code":
					res, err = exportConversationToClaudeFamily(m, events, claudeCfgs[target])
				case "codex":
					res, err = exportConversationToCodex(m, events)
				case "pi", "oh-my-pi":
					res, err = exportConversationToPiFamily(m, events, piCfgs[target])
				default:
					err = fmt.Errorf("不支持的导出目标：%s", target)
				}
				if err != nil {
					failures = append(failures, TransferFailure{ID: id, Title: title, Error: err.Error()})
				} else {
					if strings.TrimSpace(res.Title) == "" {
						res.Title = title
					}
					exported = append(exported, res)
				}
			}
		}

		tm.updateJob(jobID, func(j *TransferJob) {
			j.Completed = i + 1
			j.Percent = (i + 1) * 100 / len(ids)
			j.ExportedSessions = append([]TransferExportedSession(nil), exported...)
			j.Failures = append([]TransferFailure(nil), failures...)
		}, true)
	}

	if ctx.Err() != nil {
		tm.finishCancelled(jobID, fmt.Sprintf("已取消导出，已写入 %s 的 %d 条会话保留", targetName, len(exported)))
		return
	}

	status := "done"
	msg := fmt.Sprintf("已导出 %d 条会话到 %s", len(exported), targetName)
	if len(failures) > 0 {
		msg += fmt.Sprintf("，%d 条失败", len(failures))
	}
	if len(exported) == 0 && len(failures) > 0 {
		status = "error"
		msg = fmt.Sprintf("没有成功导出任何会话，%d 条失败", len(failures))
	}
	tm.updateJob(jobID, func(j *TransferJob) {
		j.Status = status
		j.Completed = len(ids)
		j.Percent = 100
		j.Current = ""
		j.Message = msg
		if status == "error" {
			j.Error = msg
		} else {
			j.Error = ""
		}
		j.ExportedSessions = append([]TransferExportedSession(nil), exported...)
		j.Failures = append([]TransferFailure(nil), failures...)
	}, true)
}
