package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// forkConversation copies a conversation up to and including the turn that
// starts with turnID (the user_message id) into a new conversation. The parent
// is only read: it keeps every event, its title and its own ACP session.
//
// The child inherits agent, cwd (and worktree), bot and model, but not the agent
// session itself: ACP has no standard way to fork, so the next prompt prepends
// the copied transcript as <fork-context> (see injectForkContextIfNeeded).
// Permission mode is not per conversation (the Composer pushes the global
// preference whenever a session becomes ready), so there is nothing to copy.
func (h *Host) forkConversation(id, turnID string) (Meta, error) {
	parent, ok := h.store.meta(id)
	if !ok {
		return Meta{}, errors.New("对话不存在")
	}
	if st := h.liveState(id).Status; st == "running" {
		return Meta{}, errors.New("当前回合仍在运行，请等它结束或先停止后再分叉")
	}
	events := h.store.transcript(id)
	start, end, err := forkBoundary(events, turnID)
	if err != nil {
		return Meta{}, err
	}
	boundaryTurnID, _ := events[start]["id"].(string)
	// The child inherits everything up to and including this turn; later turns
	// stay only in the parent.
	copied, err := deepCopyEvents(events[:end+1])
	if err != nil {
		return Meta{}, fmt.Errorf("复制对话内容失败：%w", err)
	}

	t := now()
	child := parent
	child.ID = newID()
	child.Title = strings.TrimSpace(parent.Title)
	if child.Title == "" {
		child.Title = "新对话"
	}
	child.AcpSessionID = ""
	child.TaskID = "" // the fork belongs to the owner, not to the external task
	child.PendingHandoff = false
	child.PendingImport = false
	child.PendingFork = true
	child.ImportedAt = 0
	child.ImportedFrom = ""
	child.ImportedCwd = ""
	child.ForkedFrom = parent.ID
	child.ForkedFromTurnID = boundaryTurnID
	child.CreatedAt = t
	child.UpdatedAt = t
	child.Pinned = false
	child.Archived = false
	child.Status = "idle"
	child.Pending = 0
	// Overwrite rather than fill in: a fork must not advertise the parent's
	// latest prompt when the copied turns do not contain it.
	child.Preview = forkPreview(copied)

	h.store.createWithEvents(child, copied)
	h.pushMeta(child)
	return child, nil
}

// forkBoundary returns the inclusive event range that belongs to the turn
// starting with turnID. An empty turnID means the latest turn that finished
// normally. The turn must end with a plain end_turn and carry no unanswered
// permission request, otherwise the copy would start the child in an
// incomplete state.
func forkBoundary(events []Event, turnID string) (int, int, error) {
	start := -1
	if turnID == "" {
		for i := len(events) - 1; i >= 0; i-- {
			if t, _ := events[i]["type"].(string); t != "user_message" {
				continue
			}
			if _, err := forkTurnRange(events, i); err == nil {
				start = i
				break
			}
		}
		if start < 0 {
			return 0, 0, errors.New("这个对话还没有正常结束的回合可以分叉")
		}
	} else {
		for i := len(events) - 1; i >= 0; i-- {
			if t, _ := events[i]["type"].(string); t != "user_message" {
				continue
			}
			if got, _ := events[i]["id"].(string); got == turnID {
				start = i
				break
			}
		}
		if start < 0 {
			return 0, 0, errors.New("找不到要分叉的回合，可能已被清理")
		}
	}
	end, err := forkTurnRange(events, start)
	if err != nil {
		return 0, 0, err
	}
	return start, end, nil
}

// forkTurnRange finds the finished turn_end of the turn that starts at start
// and validates it.
func forkTurnRange(events []Event, start int) (int, error) {
	end := -1
	for i := start + 1; i < len(events); i++ {
		if t, _ := events[i]["type"].(string); t == "turn_end" {
			end = i
			break
		}
	}
	if end < 0 {
		return 0, errors.New("这个回合还没有结束，无法分叉")
	}
	if errMsg, _ := events[end]["error"].(string); errMsg != "" {
		return 0, errors.New("这个回合以错误结束，无法分叉")
	}
	reason, _ := events[end]["stopReason"].(string)
	if reason != "end_turn" {
		return 0, fmt.Errorf("只有正常结束的回合才能分叉（当前：%s）", reason)
	}
	for i := start; i <= end; i++ {
		switch t, _ := events[i]["type"].(string); t {
		case "permission_request":
			if events[i]["resolved"] == nil {
				return 0, errors.New("这个回合还有未处理的权限请求，处理后再分叉")
			}
		case "user_message":
			// A prompt accepted while this turn was still running starts its own
			// turn after this one; copying it now would leave the child with a
			// user message that has no answer and no turn_end.
			if i > start {
				return 0, errors.New("这个回合后面还有消息正在处理，请稍后再分叉")
			}
		}
	}
	// A turn that produced no answer, tool call or plan is the shape of a failed
	// run (pi reports provider errors as a bare end_turn plus a warning notice);
	// forking it would only copy an empty bubble.
	if !forkTurnHasOutput(events[start : end+1]) {
		return 0, errors.New("这个回合没有产生任何内容，无法分叉")
	}
	return end, nil
}

// forkTurnHasOutput reports whether the turn produced anything worth copying.
func forkTurnHasOutput(events []Event) bool {
	for _, e := range events {
		switch t, _ := e["type"].(string); t {
		case "message_delta", "tool_call", "plan":
			return true
		}
	}
	return false
}

// forkPreview keeps the child's sidebar preview consistent with the transcript
// it actually contains, instead of whatever the parent said last.
func forkPreview(events []Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		if t, _ := events[i]["type"].(string); t != "user_message" {
			continue
		}
		return oneLine(stripDisplayContext(extractUserBlocksText(events[i]["blocks"])), 80)
	}
	return ""
}

// deepCopyEvents detaches the copied events from the parent's in-memory
// transcript (and from the store's maps) before they are handed to another
// conversation. This also matches the on-disk JSON shape the loader produces.
func deepCopyEvents(events []Event) ([]Event, error) {
	b, err := json.Marshal(events)
	if err != nil {
		return nil, err
	}
	var out []Event
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []Event{}
	}
	return out, nil
}

// injectForkContextIfNeeded prepends the copied pre-fork transcript to the
// first prompt of a forked conversation, since its ACP session starts empty.
func (h *Host) injectForkContextIfNeeded(m Meta, blocks []Block) ([]Block, bool) {
	if !m.PendingFork || len(blocks) == 0 {
		return blocks, false
	}
	contextText := buildForkContext(h.store.transcript(m.ID))
	if contextText == "" {
		return blocks, false
	}
	prefix := forkContextOpenTag + "\n" + contextText + "\n" + forkContextCloseTag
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
