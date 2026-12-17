package host

import "errors"

// The standing note is attached to every prompt sent into the ephemeral
// session as a second guard (Claude also has its built-in tools disabled by
// _meta; other agents rely on this note plus permission auto-denial).
const btwPromptNote = "（这是一条临时旁聊消息，不属于主对话，也不会保存到主对话。请直接回答用户的问题；不要调用任何工具，不要读取或写入文件，不要执行命令。）"

// BtwOpen returns the in-memory side chat attached to parentID, creating it on
// first use. A btw thread inherits the parent's agent, working directory and
// model selection but never appears in the sidebar, index.json or Bootstrap.
// Only agents advertising ACP session/fork are offered btw; full context comes
// from forking the parent conversation instead of a token-costly summary.
func (a *API) BtwOpen(parentID string) (Meta, error) {
	return a.h.btwOpen(parentID)
}

// BtwClose discards an ephemeral btw thread and its agent session. Closing a
// normal conversation ID is rejected; deleting the parent conversation closes
// its btw threads automatically.
func (a *API) BtwClose(id string) error {
	return a.h.btwClose(id)
}

func (h *Host) btwOpen(parentID string) (Meta, error) {
	parent, ok := h.store.meta(parentID)
	if !ok || parent.Ephemeral {
		return Meta{}, errors.New("对话不存在")
	}
	if !h.liveState(parentID).Capabilities.Fork {
		return Meta{}, errors.New("当前 Agent 不支持旁聊（需要 ACP session/fork）")
	}
	if parent.AcpSessionID == "" {
		// Forking happens in a fresh agent process and reads the source
		// session from the agent's own store, so the conversation must have
		// sent at least one prompt (its AcpSessionID is persisted by then).
		return Meta{}, errors.New("当前对话还没有可 fork 的会话，请先发送一条消息")
	}
	h.btwMu.Lock()
	if h.btwByParent == nil {
		h.btwByParent = map[string]string{}
	}
	if id := h.btwByParent[parentID]; id != "" {
		if m, ok := h.store.meta(id); ok {
			h.btwMu.Unlock()
			return m, nil
		}
		delete(h.btwByParent, parentID)
	}
	t := now()
	m := Meta{
		ID:              "btw-" + newID(),
		Title:           "旁聊",
		TitleLocked:     true,
		AgentID:         parent.AgentID,
		AgentName:       parent.AgentName,
		Cwd:             parent.Cwd,
		ModelConfigID:   parent.ModelConfigID,
		ModelValue:      parent.ModelValue,
		ThoughtConfigID: parent.ThoughtConfigID,
		ThoughtValue:    parent.ThoughtValue,
		CreatedAt:       t,
		UpdatedAt:       t,
		Status:          "idle",
		Ephemeral:       true,
		BtwParentID:     parentID,
	}
	h.store.createEphemeral(m)
	h.btwByParent[parentID] = m.ID
	h.btwMu.Unlock()
	h.pushMeta(m)
	return m, nil
}

// btwForkSource returns the persisted ACP session id a btw thread should fork.
// The fork runs in its own agent process, so it can rely only on the session
// the agent has already stored (persisted after the parent's first prompt).
func (h *Host) btwForkSource(parentID string) string {
	if m, ok := h.store.meta(parentID); ok {
		return m.AcpSessionID
	}
	return ""
}

func (h *Host) btwClose(id string) error {
	m, ok := h.store.meta(id)
	if !ok {
		return nil
	}
	if !m.Ephemeral {
		return errors.New("不是旁聊会话")
	}
	h.remove(id)
	return nil
}

// btwForget removes the thread's parent linkage (on btw close / parent delete).
func (h *Host) btwForget(id string) {
	h.btwMu.Lock()
	defer h.btwMu.Unlock()
	for parent, tid := range h.btwByParent {
		if tid == id {
			delete(h.btwByParent, parent)
		}
	}
}

// btwChildren returns the ephemeral thread(s) attached to parentID.
func (h *Host) btwChildren(parentID string) []string {
	h.btwMu.Lock()
	defer h.btwMu.Unlock()
	if id := h.btwByParent[parentID]; id != "" {
		return []string{id}
	}
	return nil
}

// btwWireBlocks prepends the short standing note to the blocks sent to the
// agent; the stored transcript keeps the user's clean blocks.
func btwWireBlocks(m Meta, blocks []Block) []Block {
	if !m.Ephemeral || len(blocks) == 0 {
		return blocks
	}
	text := btwPromptNote
	out := make([]Block, len(blocks))
	injected := false
	for i, b := range blocks {
		cp := make(Block, len(b))
		for k, v := range b {
			cp[k] = v
		}
		if !injected && cp["type"] == "text" {
			s, _ := cp["text"].(string)
			cp["text"] = text + "\n\n" + s
			injected = true
		}
		out[i] = cp
	}
	if !injected {
		out = append([]Block{{"type": "text", "text": text}}, out...)
	}
	return out
}
