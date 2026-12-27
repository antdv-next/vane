package host

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	handoffContextOpenTag          = "<handoff-context>"
	handoffContextCloseTag         = "</handoff-context>"
	forkContextOpenTag             = "<fork-context>"
	forkContextCloseTag            = "</fork-context>"
	importContextOpenTag           = "<import-context>"
	importContextCloseTag          = "</import-context>"
	taskContinuationContextOpenTag = "<task-continuation-context>"
	taskContinuationContextClose   = "</task-continuation-context>"
	maxHandoffChars                = 24000
	maxHandoffTurns                = 20
	maxHandoffEntryChars           = 3200
)

const handoffContextHeader = "以下是本对话此前与其他 Agent 的历史记录。用户刚刚将对话切换给你继续处理，请结合这些上下文和当前工作目录中的最新文件状态无缝衔接，无需重复已完成的工作。"

const forkContextHeader = "以下是本对话在分叉前已经完成的历史记录（分叉点之前的对话）。用户从那里分叉出了这个新会话，请把它当作已经发生的上下文，直接继续处理，无需重复已完成的工作。"

const importContextHeader = "以下是用户从其他环境导入本对话时带来的历史记录。导入后这是新会话，并非原 Agent 的原生会话；请把这些历史当作已经发生的对话，结合当前工作目录继续处理，无需重复已完成的工作。"

const taskContinuationContextHeader = "以下是外部 Agent 上一任务已经完成的历史摘要。这是一个引用上一任务创建的新会话，请把它当作已经发生的上下文，结合当前工作目录中的最新文件状态继续完成本次任务，无需重复已完成的工作。"

// switchAgent changes a conversation's active ACP agent (and optional model)
// without losing its transcript. When prior messages exist, PendingHandoff is
// set so the next sent turn automatically carries over a compact history block.
func (h *Host) switchAgent(ctx context.Context, id, agentID, modelConfigID, modelValue string) (Meta, error) {
	if err := h.guardExternalTaskConversation(id, "SwitchAgent"); err != nil {
		return Meta{}, err
	}
	m, ok := h.store.meta(id)
	if !ok {
		return Meta{}, errors.New("对话不存在")
	}
	if m.BotID != "" {
		return Meta{}, errors.New("Bot 对话已绑定固定 Agent，不能切换供应商")
	}
	if st := h.liveState(id).Status; st == "running" {
		return Meta{}, errors.New("当前回合仍在运行，请先停止后再切换供应商")
	}
	target, ok := h.agent(agentID)
	if !ok {
		return Meta{}, fmt.Errorf("未知的 agent：%s", agentID)
	}
	if !target.Available {
		return Meta{}, fmt.Errorf("没有找到 %s 的命令行（%s），请先安装并登录后再试", target.Name, target.Probe)
	}
	if target.ID == m.AgentID {
		if modelConfigID != "" && modelValue != "" {
			if err := NewAPI(h).SetConfig(ctx, id, modelConfigID, modelValue); err != nil {
				return Meta{}, err
			}
			if updated, ok := h.store.meta(id); ok {
				return updated, nil
			}
		}
		return m, nil
	}

	// Close any live session for the previous agent before switching.
	h.liveMu.Lock()
	_, wasLive := h.lives[id]
	delete(h.lives, id)
	h.liveMu.Unlock()
	if wasLive {
		if sc, err := h.sidecar(); err == nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sc.call(closeCtx, "close", map[string]any{"key": id}, nil)
			cancel()
		}
	}

	if target.ID == "codebuddy" {
		h.refreshEnvIfLoaded()
	}

	prevName := m.AgentName
	hasHistory := h.hasConversationMessages(id)

	updated, ok := h.store.update(id, func(mm *Meta) {
		mm.AgentID = target.ID
		mm.AgentName = target.Name
		mm.AcpSessionID = ""
		mm.ModelConfigID = modelConfigID
		mm.ModelValue = modelValue
		h.applyChatModelDefault(mm)
		mm.PendingHandoff = hasHistory
		// The handoff summary already carries the same transcript a fork or
		// import would inject; keeping any of them would send two context blocks
		// on the next prompt.
		mm.PendingFork = false
		mm.PendingImport = false
		mm.UpdatedAt = now()
	})
	if !ok {
		return Meta{}, errors.New("对话不存在")
	}

	h.pushLive(id)

	if hasHistory {
		noticeText := fmt.Sprintf("已切换供应商：%s → %s（下条消息将自动携带前文上下文）", prevName, target.Name)
		h.emit(id, Event{"type": "notice", "level": "info", "text": noticeText, "t": now()})
	}

	go func() { _, _ = h.connect(context.Background(), id) }()
	return updated, nil
}

// stripHandoffContext removes any prepended <handoff-context>...</handoff-context>
// wrapper from text so titles, previews, retries, and future handoffs only see
// the user's actual prompt.
func stripHandoffContext(text string) string {
	return stripContextTag(text, handoffContextOpenTag, handoffContextCloseTag)
}

// stripForkContext removes a prepended <fork-context> wrapper (see fork.go).
func stripForkContext(text string) string {
	return stripContextTag(text, forkContextOpenTag, forkContextCloseTag)
}

// stripImportContext removes a prepended <import-context> wrapper (see
// transfer.go).
func stripImportContext(text string) string {
	return stripContextTag(text, importContextOpenTag, importContextCloseTag)
}

// stripTaskContinuationContext removes a prepended <task-continuation-context>
// wrapper injected when continuing from a prior external Agent task.
func stripTaskContinuationContext(text string) string {
	return stripContextTag(text, taskContinuationContextOpenTag, taskContinuationContextClose)
}

func stripContextTag(text, openTag, closeTag string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, openTag) {
		return text
	}
	end := strings.Index(trimmed, closeTag)
	if end == -1 {
		return text
	}
	return strings.TrimSpace(trimmed[end+len(closeTag):])
}

// stripDisplayContext removes the <bot-context> wrapper plus every injected
// context block (handoff, fork, import, task-continuation) from either end of it.
func stripDisplayContext(text string) string {
	for i := 0; i < 64; i++ {
		before := text
		text = stripBotContext(text)
		text = stripTaskContinuationContext(stripImportContext(stripForkContext(stripHandoffContext(text))))
		if text == before {
			break
		}
	}
	return text
}

// stripInjectedBlocks removes any stale <handoff-context> / <fork-context> /
// <import-context> / <task-continuation-context> prefix from outgoing blocks.
func stripInjectedBlocks(blocks []Block) []Block {
	out := make([]Block, 0, len(blocks))
	for _, b := range blocks {
		if b["type"] == "text" {
			if s, ok := b["text"].(string); ok {
				trimmed := strings.TrimSpace(s)
				if strings.HasPrefix(trimmed, handoffContextOpenTag) ||
					strings.HasPrefix(trimmed, forkContextOpenTag) ||
					strings.HasPrefix(trimmed, importContextOpenTag) ||
					strings.HasPrefix(trimmed, taskContinuationContextOpenTag) {
					cleaned := s
					for i := 0; i < 64; i++ {
						before := cleaned
						cleaned = stripTaskContinuationContext(stripImportContext(stripForkContext(stripHandoffContext(cleaned))))
						if cleaned == before || cleaned == "" {
							break
						}
					}
					if cleaned == "" {
						continue
					}
					cp := make(Block, len(b))
					for k, v := range b {
						cp[k] = v
					}
					cp["text"] = cleaned
					out = append(out, cp)
					continue
				}
			}
		}
		out = append(out, b)
	}
	return out
}

// injectHandoffContextIfNeeded prepends a structured summary of previous turns
// onto blocks when the conversation recently switched agents.
func (h *Host) injectHandoffContextIfNeeded(m Meta, blocks []Block) ([]Block, bool) {
	if !m.PendingHandoff || len(blocks) == 0 {
		return blocks, false
	}
	events := h.store.transcript(m.ID)
	handoff := buildHandoffContext(events)
	if handoff == "" {
		return blocks, false
	}
	prefix := handoffContextOpenTag + "\n" + handoff + "\n" + handoffContextCloseTag
	out := make([]Block, len(blocks))
	injected := false
	for i, b := range blocks {
		cp := make(Block, len(b))
		for k, v := range b {
			cp[k] = v
		}
		if !injected && cp["type"] == "text" {
			s, _ := cp["text"].(string)
			cp["text"] = prefix + "\n\n" + s
			injected = true
		}
		out[i] = cp
	}
	if !injected {
		out = append([]Block{{"type": "text", "text": prefix}}, out...)
	}
	return out, true
}

type handoffTurn struct {
	user      string
	agentName string
	tools     []string
	toolSet   map[string]bool
	assistant strings.Builder
	errText   string
}

func buildHandoffContext(events []Event) string {
	return buildContextSummary(events, handoffContextHeader)
}

func buildForkContext(events []Event) string {
	return buildContextSummary(events, forkContextHeader)
}

func buildImportContext(events []Event) string {
	return buildContextSummary(events, importContextHeader)
}

func buildTaskContinuationContext(events []Event) string {
	return buildContextSummary(events, taskContinuationContextHeader)
}

// injectImportContextIfNeeded prepends the copied pre-import transcript to the
// first prompt of an imported conversation. The imported conversation always
// starts a fresh ACP session: x-chat packages carry the visible transcript,
// not the Agent's private session store.
func (h *Host) injectImportContextIfNeeded(m Meta, blocks []Block) ([]Block, bool) {
	if !m.PendingImport || len(blocks) == 0 {
		return blocks, false
	}
	contextText := buildImportContext(h.store.transcript(m.ID))
	if contextText == "" {
		return blocks, false
	}
	prefix := importContextOpenTag + "\n" + contextText + "\n" + importContextCloseTag
	out := make([]Block, len(blocks))
	injected := false
	for i, b := range blocks {
		cp := make(Block, len(b))
		for k, v := range b {
			cp[k] = v
		}
		if !injected && cp["type"] == "text" {
			s, _ := cp["text"].(string)
			cp["text"] = prefix + "\n\n" + s
			injected = true
		}
		out[i] = cp
	}
	if !injected {
		out = append([]Block{{"type": "text", "text": prefix}}, out...)
	}
	return out, true
}

func buildContextSummary(events []Event, header string) string {
	var turns []*handoffTurn
	var cur *handoffTurn

	for _, ev := range events {
		t, _ := ev["type"].(string)
		switch t {
		case "user_message":
			// A user_message may have been stored with a prior handoff/fork/
			// import context prepended. Strip it before summarizing so repeated
			// migrations or handoffs cannot carry old summaries recursively.
			userStr := stripDisplayContext(extractUserBlocksText(ev["blocks"]))
			agentName, _ := ev["agentName"].(string)
			cur = &handoffTurn{
				user:      userStr,
				agentName: agentName,
				toolSet:   map[string]bool{},
			}
			turns = append(turns, cur)
		case "message_delta":
			if cur == nil {
				continue
			}
			if txt, ok := ev["text"].(string); ok {
				cur.assistant.WriteString(txt)
			}
		case "tool_call", "tool_call_update":
			if cur == nil {
				continue
			}
			call, _ := ev["toolCall"].(map[string]any)
			if call == nil {
				continue
			}
			summary := summarizeHandoffToolCall(call)
			if summary != "" && !cur.toolSet[summary] && len(cur.tools) < 12 {
				cur.toolSet[summary] = true
				cur.tools = append(cur.tools, summary)
			}
		case "turn_end":
			if cur == nil {
				continue
			}
			if errMsg, _ := ev["error"].(string); errMsg != "" {
				cur.errText = errMsg
			} else if reason, _ := ev["stopReason"].(string); reason != "" && reason != "end_turn" && reason != "notice" {
				cur.errText = reason
			}
		}
	}

	// Keep only turns that actually contain user input or assistant output.
	valid := make([]*handoffTurn, 0, len(turns))
	for _, tr := range turns {
		if strings.TrimSpace(tr.user) != "" || strings.TrimSpace(tr.assistant.String()) != "" || len(tr.tools) > 0 {
			valid = append(valid, tr)
		}
	}
	if len(valid) == 0 {
		return ""
	}

	omitted := 0
	if len(valid) > maxHandoffTurns {
		omitted = len(valid) - maxHandoffTurns
		valid = valid[omitted:]
	}

	// Render turns newest-first into a budget so the most recent context is always kept.
	rendered := make([]string, len(valid))
	for i, tr := range valid {
		rendered[i] = formatHandoffTurn(omitted+i+1, tr)
	}

	var picked []string
	used := len([]rune(header)) + 120
	for i := len(rendered) - 1; i >= 0; i-- {
		chunk := rendered[i]
		n := len([]rune(chunk))
		if len(picked) > 0 && used+n > maxHandoffChars {
			omitted += i + 1
			break
		}
		if len(picked) == 0 && used+n > maxHandoffChars {
			chunk = trimRunesTail(chunk, maxHandoffChars-used)
		}
		picked = append(picked, chunk)
		used += len([]rune(chunk))
	}
	// Reverse picked back to chronological order.
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}

	var b strings.Builder
	b.WriteString(header)
	if omitted > 0 {
		fmt.Fprintf(&b, "\n\n（更早的 %d 轮对话已省略）", omitted)
	}
	b.WriteString("\n\n")
	b.WriteString(strings.Join(picked, "\n\n"))
	return strings.TrimSpace(b.String())
}

func formatHandoffTurn(index int, tr *handoffTurn) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### 第 %d 轮 · 用户\n%s", index, trimRunesMiddle(strings.TrimSpace(tr.user), maxHandoffEntryChars))
	asstLabel := "助手"
	if tr.agentName != "" {
		asstLabel = "助手（" + tr.agentName + "）"
	}
	asstText := strings.TrimSpace(tr.assistant.String())
	if len(tr.tools) > 0 || asstText != "" || tr.errText != "" {
		fmt.Fprintf(&b, "\n\n### 第 %d 轮 · %s", index, asstLabel)
		if len(tr.tools) > 0 {
			b.WriteString("\n[工具操作] ")
			b.WriteString(strings.Join(tr.tools, "；"))
		}
		if asstText != "" {
			b.WriteString("\n")
			b.WriteString(trimRunesMiddle(asstText, maxHandoffEntryChars))
		}
		if tr.errText != "" {
			fmt.Fprintf(&b, "\n[本轮异常结束] %s", oneLine(tr.errText, 240))
		}
	}
	return b.String()
}

func extractUserBlocksText(raw any) string {
	var blocks []map[string]any
	switch v := raw.(type) {
	case []Block:
		blocks = v
	case []any:
		blocks = make([]map[string]any, 0, len(v))
		for _, item := range v {
			if bm, ok := item.(map[string]any); ok {
				blocks = append(blocks, bm)
			}
		}
	}
	var parts []string
	var files []string
	imgCount := 0
	for _, bm := range blocks {
		bt, _ := bm["type"].(string)
		switch bt {
		case "text":
			if s, _ := bm["text"].(string); s != "" {
				cleaned := stripDisplayContext(s)
				if cleaned != "" {
					parts = append(parts, cleaned)
				}
			}
		case "image":
			imgCount++
		case "resource_link":
			if name, _ := bm["name"].(string); name != "" {
				files = append(files, name)
			} else if uri, _ := bm["uri"].(string); uri != "" {
				files = append(files, uri)
			}
		}
	}
	if imgCount > 0 {
		parts = append(parts, fmt.Sprintf("[附带 %d 张图片]", imgCount))
	}
	if len(files) > 0 {
		parts = append(parts, fmt.Sprintf("[附带文件: %s]", strings.Join(files, ", ")))
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func summarizeHandoffToolCall(call map[string]any) string {
	title, _ := call["title"].(string)
	kind, _ := call["kind"].(string)
	label := strings.TrimSpace(title)
	if label == "" {
		label = strings.TrimSpace(kind)
	}
	if label == "" {
		return ""
	}
	label = oneLine(label, 100)
	if locs, ok := call["locations"].([]any); ok && len(locs) > 0 {
		if first, ok := locs[0].(map[string]any); ok {
			if p, _ := first["path"].(string); p != "" && !strings.Contains(label, p) {
				label += " (" + p + ")"
			}
		}
	}
	return label
}

func trimRunesMiddle(s string, max int) string {
	r := []rune(s)
	if len(r) <= max || max < 40 {
		return s
	}
	head := max * 2 / 3
	tail := max - head - 10
	if tail < 10 {
		return string(r[:max]) + "…"
	}
	return string(r[:head]) + "\n…（已截断）…\n" + string(r[len(r)-tail:])
}

func trimRunesTail(s string, max int) string {
	r := []rune(s)
	if len(r) <= max || max <= 0 {
		return s
	}
	return "…\n" + string(r[len(r)-max:])
}
