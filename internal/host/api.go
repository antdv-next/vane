package host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// API is the service the page calls: bound as "Host" in the desktop app and
// served at /api/call/<Method> in web mode. Every method is safe to call
// concurrently.
type API struct{ h *Host }

// NewAPI returns the page-facing API of h.
func NewAPI(h *Host) *API { return &API{h: h} }

// Bootstrap returns everything the first frame needs.
func (a *API) Bootstrap() Bootstrap {
	h := a.h
	home, _ := os.UserHomeDir()
	agents := h.agents()
	h.scMu.Lock()
	nodeVersion, nodeErr := h.nodeVersion, h.nodeErr
	h.scMu.Unlock()
	metas := h.store.list()
	for i := range metas {
		st := h.liveState(metas[i].ID)
		metas[i].Status = st.Status
		metas[i].Pending = len(st.PendingRequests)
	}
	spaces := []Space{}
	if h.spaces != nil {
		rawSpaces := h.spaces.list()
		spaces = make([]Space, 0, len(rawSpaces))
		for _, sp := range rawSpaces {
			spaces = append(spaces, h.decorateSpace(sp))
		}
	}
	hostname := ""
	if h.remote != nil {
		hostname = strings.TrimSpace(h.remote.deviceName())
	}
	if hostname == "" {
		if hn, err := os.Hostname(); err == nil {
			hostname = strings.TrimSuffix(strings.TrimSpace(hn), ".local")
		}
	}
	schedules := []ScheduledJob{}
	if h.scheduler != nil {
		schedules = h.scheduler.listJobs("")
	}
	pushSeq, pushEpoch := h.pushLog.cursor()
	exeName := ""
	if exe, err := os.Executable(); err == nil {
		exeName = filepath.Base(exe)
	}
	return Bootstrap{
		Version:            h.opts.Version,
		ExecutableName:     exeName,
		Platform:           runtime.GOOS,
		Mode:               h.opts.Mode,
		Hostname:           hostname,
		Home:               home,
		ScratchDir:         internalScratchDir(h.opts.DataDir),
		PushSeq:            pushSeq,
		PushEpoch:          pushEpoch,
		Settings:           h.getSettings(),
		Agents:             agents,
		Conversations:      metas,
		Spaces:             spaces,
		Schedules:          schedules,
		PendingPermissions: h.listPendingPermissions(),
		NodeVersion:        nodeVersion,
		NodeError:          nodeErr,
	}
}

// Refresh re-reads settings/Bots, conversation records, and collaboration
// spaces from disk so changes made by an agent or another host process show up
// without restarting.
func (a *API) Refresh() (Bootstrap, error) {
	h := a.h
	loaded, found, err := readSettingsFile(h.opts.DataDir)
	if err != nil {
		return Bootstrap{}, err
	}
	if found {
		if _, err := a.SaveSettings(loaded); err != nil {
			return Bootstrap{}, err
		}
	}
	if err := h.reloadConversationsFromDisk(); err != nil {
		return Bootstrap{}, err
	}
	if err := h.reloadSpacesFromDisk(); err != nil {
		return Bootstrap{}, err
	}
	if err := h.reloadSchedulesFromDisk(); err != nil {
		return Bootstrap{}, err
	}
	return a.Bootstrap(), nil
}

// Agents probes the agents again (after the user installed one, say).
func (a *API) Agents() []AgentInfo { return a.h.agents() }

// ReplayPushes replays missed global Push events strictly after afterSeq for
// clients reconnecting over Remote WS, HTTP, or desktop transports.
func (a *API) ReplayPushes(afterSeq uint64, pushEpoch string) PushReplayResult {
	if a.h == nil || a.h.pushLog == nil {
		return PushReplayResult{Truncated: true, Pushes: []Push{}}
	}
	return a.h.pushLog.replay(afterSeq, pushEpoch)
}

// InspectAgentUpdates checks installed coding agents, their install channels,
// and available updates without modifying anything on disk. Results stream
// progressively as agent_update pushes as each agent finishes.
func (a *API) InspectAgentUpdates(ctx context.Context, opts AgentUpdateOptions) (*AgentUpdateReport, error) {
	a.h.refreshEnvIfLoaded()
	return auInspectAllStream(context.WithoutCancel(ctx), a.h.environ(), opts, func(p AgentUpdateProgress) {
		a.h.opts.Push(Push{Kind: "agent_update", AgentUpdate: &p})
	})
}

// UpgradeAgents upgrades outdated coding agents via their original install channel
// and refreshes the host login environment when any agent was updated.
// Output streams in as agent_update pushes; CancelAgentInstall stops it.
func (a *API) UpgradeAgents(ctx context.Context, opts AgentUpdateOptions) (*AgentUpdateReport, error) {
	opKey := ""
	if len(opts.Only) == 1 {
		opKey = opts.Only[0]
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if !a.h.beginInstall(opKey, cancel) {
		cancel()
		return nil, errors.New("已有正在进行的更新或安装任务")
	}
	defer func() {
		a.h.endInstall(opKey)
		cancel()
	}()
	report, err := auUpgrade(runCtx, a.h.environ(), opts, func(p AgentUpdateProgress) {
		a.h.opts.Push(Push{Kind: "agent_update", AgentUpdate: &p})
	})
	if report != nil && report.Summary.Updated > 0 {
		a.h.refreshEnv()
		for _, r := range report.Results {
			if r.Status == auStatusUpdated {
				a.h.invalidateAgentProbes(r.ID)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return report, nil
}

// InstallAgent installs an agent via the chosen available channel (mise/npm/pnpm/bun/brew).
// The command's output streams in as agent_update pushes; CancelAgentInstall stops it.
func (a *API) InstallAgent(ctx context.Context, agentID string, channel AgentUpdateChannel) (*AgentUpdateResult, error) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if !a.h.beginInstall(agentID, cancel) {
		cancel()
		return nil, errors.New("该 Agent 正在安装中")
	}
	defer func() {
		a.h.endInstall(agentID)
		cancel()
	}()
	res, err := auInstall(runCtx, a.h.environ(), agentID, channel, func(p AgentUpdateProgress) {
		a.h.opts.Push(Push{Kind: "agent_update", AgentUpdate: &p})
	})
	if err != nil {
		return nil, err
	}
	a.h.refreshEnv()
	a.h.invalidateAgentProbes(agentID)
	// Re-inspect with refreshed environment so newly added shims/binaries are reflected accurately.
	// Cap verification so an unreachable npm registry cannot leave the install stuck at 90%.
	verifyCtx, vCancel := context.WithTimeout(runCtx, 20*time.Second)
	defer vCancel()
	if report, ierr := auInspectAll(verifyCtx, a.h.environ(), AgentUpdateOptions{Only: []string{agentID}}); ierr == nil && len(report.Results) > 0 {
		r := report.Results[0]
		a.h.opts.Push(Push{Kind: "agent_update", AgentUpdate: &AgentUpdateProgress{
			Stage: "done", AgentID: r.ID, AgentName: r.Agent, Completed: 1, Total: 1, Percent: 100, Message: "安装完成", Result: &r,
		}})
		return &r, nil
	}
	if runCtx.Err() != nil {
		return nil, errors.New("已取消安装")
	}
	return res, nil
}

// CancelAgentInstall stops a running install or upgrade; the ongoing call then
// fails with a cancellation error. Pass an empty agentID to cancel a batch upgrade.
func (a *API) CancelAgentInstall(agentID string) error {
	if !a.h.cancelInstall(agentID) {
		return errors.New("没有正在进行的安装或更新")
	}
	return nil
}

// UninstallAgent removes an installed agent via its detected original channel.
func (a *API) UninstallAgent(ctx context.Context, agentID string) (*AgentUpdateResult, error) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if !a.h.beginInstall(agentID, cancel) {
		cancel()
		return nil, errors.New("该 Agent 正在安装或更新中")
	}
	defer func() {
		a.h.endInstall(agentID)
		cancel()
	}()
	res, err := auUninstall(runCtx, a.h.environ(), agentID, func(p AgentUpdateProgress) {
		a.h.opts.Push(Push{Kind: "agent_update", AgentUpdate: &p})
	})
	if err != nil {
		return nil, err
	}
	a.h.refreshEnv()
	a.h.invalidateAgentProbes(agentID)
	verifyCtx, vCancel := context.WithTimeout(runCtx, 20*time.Second)
	defer vCancel()
	if report, ierr := auInspectAll(verifyCtx, a.h.environ(), AgentUpdateOptions{Only: []string{agentID}}); ierr == nil && len(report.Results) > 0 {
		r := report.Results[0]
		a.h.opts.Push(Push{Kind: "agent_update", AgentUpdate: &AgentUpdateProgress{
			Stage: "done", AgentID: r.ID, AgentName: r.Agent, Completed: 1, Total: 1, Percent: 100, Message: "卸载完成", Result: &r,
		}})
		return &r, nil
	}
	return res, nil
}

// CheckUpdates opens the app's update window; the check itself runs in the
// background and the window reports the result. Only desktop builds have
// one: `x-chat serve` updates by replacing the binary by hand.
func (a *API) CheckUpdates() error {
	if a.h.opts.CheckUpdates == nil {
		return errors.New("自动更新只在桌面应用中可用")
	}
	a.h.opts.CheckUpdates()
	return nil
}

// ProbeModels briefly connects to an agent to read its available configOptions (including models) without creating a conversation.
func (a *API) ProbeModels(ctx context.Context, agentID, cwd string) ([]any, error) {
	return a.h.probeAgent(context.WithoutCancel(ctx), agentID, cwd, false)
}

// RefreshModels re-reads configOptions from a freshly spawned agent process,
// so models added outside (dsh profile, npm install, provider config, or
// CodeBuddy CN/intl environment changes) show up without restarting x-chat.
func (a *API) RefreshModels(ctx context.Context, agentID, cwd string) ([]any, error) {
	a.h.refreshEnv()
	return a.h.probeAgent(context.WithoutCancel(ctx), agentID, cwd, true)
}

// Create starts a conversation with an agent in a working directory and
// connects it in the background, so its modes and models show up quickly.
func (a *API) Create(agentID, cwd string) (Meta, error) {
	m, err := a.h.create(agentID, cwd)
	if err != nil {
		return Meta{}, err
	}
	go func() { _, _ = a.h.connect(context.Background(), m.ID) }()
	return m, nil
}

// CreateWorktree creates an isolated git worktree for repoDir and starts a new
// conversation rooted in that worktree. When detach is true, no new branch is
// created: an unchecked-out local baseBranch is checked out directly, otherwise
// a detached HEAD worktree is created at baseBranch.
func (a *API) CreateWorktree(ctx context.Context, agentID, repoDir, baseBranch, branchName string, detach bool) (Meta, error) {
	meta, err := a.h.createWithWorktree(context.WithoutCancel(ctx), agentID, repoDir, baseBranch, branchName, detach)
	if err == nil {
		go func() { _, _ = a.h.connect(context.Background(), meta.ID) }()
	}
	return meta, err
}

func (a *API) AttachWorktree(ctx context.Context, agentID, path string) (Meta, error) {
	meta, err := a.h.attachWorktree(context.WithoutCancel(ctx), agentID, path)
	if err == nil {
		go func() { _, _ = a.h.connect(context.Background(), meta.ID) }()
	}
	return meta, err
}

// ForkConversation copies a conversation up to the given turn into a new
// conversation and leaves the original untouched. turnID is the user_message
// id of the turn to fork at; empty forks the latest finished turn. The child is
// not connected here: the first prompt carries the copied transcript.
func (a *API) ForkConversation(id, turnID string) (Meta, error) {
	return a.h.forkConversation(id, turnID)
}

func (a *API) ListWorktrees(ctx context.Context, repoDir string) ([]WorktreeInfo, error) {
	return a.h.listWorktrees(context.WithoutCancel(ctx), repoDir)
}

func (a *API) WorktreeStatus(ctx context.Context, id string) (WorktreeStatus, error) {
	return a.h.worktreeStatus(context.WithoutCancel(ctx), id)
}

func (a *API) MergeWorktree(ctx context.Context, id, strategy, commitMsg string, cleanup bool) error {
	return a.h.mergeWorktree(context.WithoutCancel(ctx), id, strategy, commitMsg, cleanup)
}

func (a *API) RemoveWorktree(ctx context.Context, id string, force, deleteBranch bool) error {
	return a.h.removeWorktree(context.WithoutCancel(ctx), id, force, deleteBranch)
}

// RemoveWorktreeByPath removes any linked git worktree directly by its directory path.
func (a *API) RemoveWorktreeByPath(ctx context.Context, wtPath string, deleteBranch bool) error {
	return a.h.removeWorktreeByPath(context.WithoutCancel(ctx), wtPath, deleteBranch)
}

// Open returns a conversation's transcript and live state.
func (a *API) Open(id string) (Conversation, error) {
	m, ok := a.h.store.meta(id)
	if !ok {
		return Conversation{}, errors.New("对话不存在")
	}
	st := a.h.liveState(id)
	m.Status = st.Status
	events, revision := a.h.store.transcriptSnapshot(id)
	return Conversation{Meta: m, Events: events, Live: st, Epoch: a.h.store.epoch, Revision: revision}, nil
}

// Connect makes sure the conversation has a live agent session.
func (a *API) Connect(ctx context.Context, id string) (LiveState, error) {
	return a.h.connect(context.WithoutCancel(ctx), id)
}

// Send sends the user's message. The reply streams in as push events.
// Send appends a user message and starts a turn. When idempotencyKey is
// non-empty, duplicate or retried calls with the same key return the original
// outcome without duplicating the user_message or re-triggering the agent.
func (a *API) Send(ctx context.Context, id string, blocks []Block, idempotencyKey string) error {
	return a.h.sendWithKey(context.WithoutCancel(ctx), id, blocks, idempotencyKey)
}

// Steer injects guidance into a running conversation at the earliest in-turn or
// turn boundary without cancelling the active turn.
func (a *API) Steer(ctx context.Context, id string, blocks []Block, idempotencyKey string) (SteerResult, error) {
	return a.h.steer(context.WithoutCancel(ctx), id, blocks, idempotencyKey)
}

// Interrupt explicitly cancels a running conversation turn and runs blocks next.
func (a *API) Interrupt(ctx context.Context, id string, blocks []Block, idempotencyKey string) error {
	return a.h.interrupt(context.WithoutCancel(ctx), id, blocks, idempotencyKey)
}

// Cancel stops the running turn. For external Agent gateway task conversations,
// local desktop cancel routes through TaskStore so the task atomically moves to
// cancelled and frees its concurrency slot (RFC 0003).
func (a *API) Cancel(ctx context.Context, id string) error {
	if m, ok := a.h.store.meta(id); ok && m.TaskID != "" && a.h.taskStore != nil {
		_, err := a.h.taskStore.cancelByTaskID(ctx, m.TaskID, "机主已在本机取消任务")
		return err
	}
	if a.h.liveState(id).Status != "running" {
		return nil
	}
	return a.h.callLive(ctx, id, "cancel", map[string]any{})
}

// Respond answers a permission request; an empty optionID dismisses it.
// Shares Host-level per-requestId first-writer-wins locking with external
// AgentGateway.RespondPermission so only one response reaches sidecar.
func (a *API) Respond(ctx context.Context, id, requestID, optionID string) error {
	if a.h.taskStore != nil {
		_, err := a.h.taskStore.respondPermissionShared(ctx, id, requestID, optionID, "local")
		return err
	}
	params := map[string]any{"requestId": requestID}
	if optionID != "" {
		params["optionId"] = optionID
	}
	return a.h.callLive(ctx, id, "permission", params)
}

// SetMode switches the session mode (e.g. plan mode).
func (a *API) SetMode(ctx context.Context, id, modeID string) error {
	if err := a.h.guardExternalTaskConversation(id, "SetMode"); err != nil {
		return err
	}
	return a.h.callLive(ctx, id, "setMode", map[string]any{"modeId": modeID})
}

// SwitchAgent switches a conversation to another ACP agent (and optionally
// pre-selects a model) while preserving its transcript. If the conversation
// already has messages, the next turn automatically injects a structured
// handoff summary for the new agent.
func (a *API) SwitchAgent(ctx context.Context, id, agentID, modelConfigID, modelValue string) (Meta, error) {
	return a.h.switchAgent(context.WithoutCancel(ctx), id, agentID, modelConfigID, modelValue)
}

// SetConfig changes a session config option, such as the model.
func (a *API) SetConfig(ctx context.Context, id, configID string, value any) error {
	if err := a.h.guardExternalTaskConversation(id, "SetConfig"); err != nil {
		return err
	}
	prevOpts := a.h.liveState(id).ConfigOptions
	prevVal := currentConfigOptionValue(configID, prevOpts)
	if err := a.h.callLive(ctx, id, "setConfig", map[string]any{"configId": configID, "value": value}); err != nil {
		// Host-side fallback only: the sidecar waits for the agent's
		// config_option_update before it surfaces the error, so the main check
		// lives there (appliedConfigOptions). This still guards a rejected RPC
		// whose applied value reached live state through another route. Keep
		// the choice only when the live options actually moved to the requested
		// value; a request for the value that was already selected just
		// re-selects a no-op and must still surface its error.
		if !configSwitchApplied(err, configID, prevVal, configValueString(value), a.h.liveState(id).ConfigOptions) {
			return err
		}
	}
	// ACP keeps config options in the session only. Remember the model choice
	// on the conversation so open() can re-apply it after a restart or resume.
	opts := a.h.liveState(id).ConfigOptions
	if len(opts) == 0 {
		opts = prevOpts
	}
	if chosen, ok := value.(string); ok && isModelConfigOption(configID, opts) {
		if prevVal == "" {
			if m, ok := a.h.store.meta(id); ok {
				prevVal = m.ModelValue
			}
		}
		a.h.store.update(id, func(m *Meta) {
			m.ModelConfigID = configID
			m.ModelValue = chosen
		})
		if chosen != "" && chosen != prevVal && a.h.hasConversationMessages(id) {
			prevLabel := configOptionLabel(configID, prevVal, opts)
			nextLabel := configOptionLabel(configID, chosen, opts)
			noticeText := fmt.Sprintf("模型已切换为 %s", nextLabel)
			if prevLabel != "" && prevLabel != nextLabel {
				noticeText = fmt.Sprintf("模型已切换：%s → %s", prevLabel, nextLabel)
			}
			ev := Event{"type": "notice", "level": "info", "text": noticeText, "t": now()}
			if m, ok := a.h.store.meta(id); ok {
				if m.AgentID != "" {
					ev["agentId"] = m.AgentID
				}
				if m.AgentName != "" {
					ev["agentName"] = m.AgentName
				}
			}
			a.h.emit(id, ev)
		}
	} else if chosen, ok := value.(string); ok && isThoughtConfigOption(configID, opts) {
		a.h.store.update(id, func(m *Meta) {
			m.ThoughtConfigID = configID
			m.ThoughtValue = chosen
		})
	}
	return nil
}

func isModelConfigOption(configID string, options []any) bool {
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok || opt["id"] != configID {
			continue
		}
		if category, _ := opt["category"].(string); category == "model" {
			return true
		}
		break
	}
	return strings.Contains(strings.ToLower(configID), "model")
}

func isThoughtConfigOption(configID string, options []any) bool {
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok || opt["id"] != configID {
			continue
		}
		if category, _ := opt["category"].(string); category == "thought_level" {
			return true
		}
		break
	}
	lower := strings.ToLower(configID)
	return strings.Contains(lower, "thought") || strings.Contains(lower, "reason") || strings.Contains(lower, "effort")
}

// resolveModelConfigID returns the concrete ACP configOption id for model
// selection on the live session, preferring preferredID when present and
// falling back to the session's model option.
func resolveModelConfigID(options []any, preferredID string) string {
	pref := strings.TrimSpace(preferredID)
	if pref != "" {
		for _, raw := range options {
			if opt, ok := raw.(map[string]any); ok {
				if id, _ := opt["id"].(string); id == pref {
					return id
				}
			}
		}
	}
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cat, _ := opt["category"].(string); cat == "model" {
			if id, _ := opt["id"].(string); id != "" {
				return id
			}
		}
	}
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := opt["id"].(string)
		if strings.Contains(strings.ToLower(id), "model") {
			return id
		}
	}
	return pref
}

// resolveThoughtConfigID returns the concrete ACP configOption id for thinking
// effort on the live session, preferring preferredID when present and falling
// back to the session's thought_level option.
func resolveThoughtConfigID(options []any, preferredID string) string {
	pref := strings.TrimSpace(preferredID)
	if pref != "" {
		for _, raw := range options {
			if opt, ok := raw.(map[string]any); ok {
				if id, _ := opt["id"].(string); id == pref {
					return id
				}
			}
		}
	}
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cat, _ := opt["category"].(string); cat == "thought_level" {
			if id, _ := opt["id"].(string); id != "" {
				return id
			}
		}
	}
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := opt["id"].(string)
		lower := strings.ToLower(id)
		if strings.Contains(lower, "thought") || strings.Contains(lower, "reason") || strings.Contains(lower, "effort") {
			return id
		}
	}
	return pref
}

// configSwitchApplied reports whether a failed setConfig is safe to treat as
// applied: the agent answered with an internal error, yet the live options now
// show the requested value and it differs from the value before the request.
// The "differs" check matters: agents reject re-selecting the current model
// (missing provider auth, for example) and that failure is real.
func configSwitchApplied(err error, configID, before, requested string, opts []any) bool {
	if requested == "" || requested == before {
		return false
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != "internal_error" {
		return false
	}
	return currentConfigOptionValue(configID, opts) == requested
}

// configValueString normalizes an ACP config value for comparison. ACP uses
// strings for select options and booleans for toggles, so both sides of a
// comparison must render them the same way.
func configValueString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func currentConfigOptionValue(configID string, options []any) string {
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok || opt["id"] != configID {
			continue
		}
		return configValueString(opt["currentValue"])
	}
	return ""
}

func configOptionLabel(configID, value string, options []any) string {
	if value == "" {
		return ""
	}
	for _, raw := range options {
		opt, ok := raw.(map[string]any)
		if !ok || opt["id"] != configID {
			continue
		}
		rawList, ok := opt["options"].([]any)
		if !ok {
			break
		}
		for _, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if groupOpts, ok := m["options"].([]any); ok {
				for _, sub := range groupOpts {
					if sm, ok := sub.(map[string]any); ok && sm["value"] == value {
						if name, _ := sm["name"].(string); name != "" {
							return name
						}
					}
				}
				continue
			}
			if m["value"] == value {
				if name, _ := m["name"].(string); name != "" {
					return name
				}
			}
		}
		break
	}
	return value
}

func (h *Host) hasConversationMessages(id string) bool {
	for _, ev := range h.store.transcript(id) {
		if t, _ := ev["type"].(string); t == "user_message" {
			return true
		}
	}
	return false
}

// Rename sets a conversation's title; agents no longer retitle it.
func (a *API) Rename(id, title string) (Meta, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Meta{}, errors.New("标题不能为空")
	}
	m, ok := a.h.store.update(id, func(m *Meta) { m.Title = cleanTitle(title, 120); m.TitleLocked = true })
	if !ok {
		return Meta{}, errors.New("对话不存在")
	}
	a.h.pushMeta(m)
	return m, nil
}

// Pin pins or unpins a conversation to the top of the sidebar.
func (a *API) Pin(id string, pinned bool) (Meta, error) {
	m, ok := a.h.store.update(id, func(m *Meta) { m.Pinned = pinned })
	if !ok {
		return Meta{}, errors.New("对话不存在")
	}
	a.h.pushMeta(m)
	return m, nil
}

// Archive archives or unarchives a conversation.
func (a *API) Archive(id string, archived bool) (Meta, error) {
	m, ok := a.h.store.update(id, func(m *Meta) { m.Archived = archived })
	if !ok {
		return Meta{}, errors.New("对话不存在")
	}
	a.h.pushMeta(m)
	return m, nil
}

// Delete removes a conversation and ends its session.
func (a *API) Delete(id string) error {
	if err := a.h.guardExternalTaskDelete(id); err != nil {
		return err
	}
	a.h.remove(id)
	return nil
}

// SaveSettings stores the settings and returns them as stored.
func (a *API) SaveSettings(s Settings) (Settings, error) {
	h := a.h
	chatModels := make(map[string]ChatModelPref, len(s.ChatModels))
	for agentID, model := range s.ChatModels {
		model.ConfigID = strings.TrimSpace(model.ConfigID)
		model.Value = strings.TrimSpace(model.Value)
		if agentID != "" && model.Value != "" {
			chatModels[agentID] = model
		}
	}
	s.ChatModels = chatModels
	if s.Agents == nil {
		s.Agents = map[string]AgentOverride{}
	}
	s.RecentDirs = filterOutScratchDirs(h.opts.DataDir, normalizeRecentDirs(s.RecentDirs))
	s.PinnedProjects = filterOutScratchDirs(h.opts.DataDir, normalizeRecentDirs(s.PinnedProjects))
	s.HiddenProjects = filterOutScratchDirs(h.opts.DataDir, normalizeRecentDirs(s.HiddenProjects))
	s.ProjectOrder = filterOutScratchDirs(h.opts.DataDir, normalizeProjectOrder(s.ProjectOrder))
	s.SendKey = normalizeSendKey(s.SendKey)
	s.LogoColor = normalizeLogoColor(s.LogoColor)
	if s.ProjectSort != "manual" {
		s.ProjectSort = "recent"
	}
	s.Terminal = normalizeTerminalSettings(s.Terminal)
	// Older versions allowed custom agent ids that now collide with a built-in
	// Pi id. Keep those savable so an unrelated settings change is not blocked;
	// only a newly introduced collision is rejected.
	legacyCustomIDs := map[string]bool{}
	for _, c := range h.getSettings().CustomAgents {
		legacyCustomIDs[strings.ToLower(strings.TrimSpace(c.ID))] = true
	}
	for i, c := range s.CustomAgents {
		c.ID = strings.TrimSpace(c.ID)
		if c.ID == "" {
			c.ID = "custom-" + newID()
		}
		// Reserved Pi ids carry a forced permission policy; a new custom agent
		// reusing one (even case-insensitively) would silently inherit it.
		if isReservedPiAgentID(c.ID) && !legacyCustomIDs[strings.ToLower(c.ID)] {
			return Settings{}, fmt.Errorf("自定义 Agent 的 ID 不能使用内置 Agent 的 ID：%s", c.ID)
		}
		if strings.TrimSpace(c.Command) == "" {
			return Settings{}, errors.New("自定义 agent 需要填写启动命令")
		}
		s.CustomAgents[i] = c
	}
	bots, err := normalizeBots(s.Bots)
	if err != nil {
		return Settings{}, err
	}
	s.Bots = bots
	h.settingsMu.Lock()
	prevBots := make(map[string]Bot, len(h.settings.Bots))
	for _, b := range h.settings.Bots {
		prevBots[b.ID] = b
	}
	prevAgents := make(map[string]AgentOverride, len(h.settings.Agents))
	for id, ov := range h.settings.Agents {
		prevAgents[id] = ov
	}
	prevCustom := make(map[string]CustomAgent, len(h.settings.CustomAgents))
	for _, c := range h.settings.CustomAgents {
		prevCustom[c.ID] = c
	}
	h.settings = s
	h.settingsMu.Unlock()
	if err := saveSettings(h.opts.DataDir, s); err != nil {
		return Settings{}, err
	}
	changedAgents := map[string]bool{}
	for id, prev := range prevAgents {
		cur := s.Agents[id]
		if prev.Command != cur.Command || !slices.Equal(prev.Args, cur.Args) || !maps.Equal(prev.Env, cur.Env) {
			changedAgents[id] = true
		}
	}
	for id, cur := range s.Agents {
		if _, existed := prevAgents[id]; !existed {
			if cur.Command != "" || len(cur.Args) > 0 || len(cur.Env) > 0 {
				changedAgents[id] = true
			}
		}
	}
	for _, c := range s.CustomAgents {
		if prev, existed := prevCustom[c.ID]; existed {
			if prev.Command != c.Command || !slices.Equal(prev.Args, c.Args) || !maps.Equal(prev.Env, c.Env) {
				changedAgents[c.ID] = true
			}
		}
	}
	if len(changedAgents) > 0 {
		h.refreshEnvIfLoaded()
		for id := range changedAgents {
			h.invalidateAgentProbes(id)
		}
		h.recycleAgentSessions(changedAgents)
	}
	if h.remote != nil {
		h.remote.ApplySettings(s.Remote)
	}
	for _, b := range s.Bots {
		_, _ = h.ensureBotFiles(b.ID)
		if prev, existed := prevBots[b.ID]; existed {
			agentChanged := prev.AgentID != b.AgentID
			modelChanged := prev.ModelConfigID != b.ModelConfigID || prev.ModelValue != b.ModelValue
			thoughtChanged := prev.ThoughtConfigID != b.ThoughtConfigID || prev.ThoughtValue != b.ThoughtValue
			if agentChanged || modelChanged || thoughtChanged {
				for _, sp := range h.spaces.list() {
					for _, mid := range sp.MemberBotIDs {
						if mid != b.ID {
							continue
						}
						ov := sp.MemberOverrides[b.ID]
						prevAgent := effectiveSpaceMemberAgentID(sp, prev)
						nextAgent := effectiveSpaceMemberAgentID(sp, b)
						effectiveAgentChanged := prevAgent != nextAgent
						droppedOverrides := false
						if effectiveAgentChanged && (ov.ModelValue != "" || ov.ThoughtValue != "") {
							// The member's effective Agent changed; drop space-level
							// model/thought overrides that belonged to the previous Agent.
							droppedOverrides = true
							h.spaces.update(sp.ID, func(cur *Space) {
								if cur.MemberOverrides == nil {
									return
								}
								curOv, ok := cur.MemberOverrides[b.ID]
								if !ok {
									return
								}
								curOv.ModelConfigID = ""
								curOv.ModelValue = ""
								curOv.ThoughtConfigID = ""
								curOv.ThoughtValue = ""
								if curOv.AgentID == "" {
									delete(cur.MemberOverrides, b.ID)
								} else {
									cur.MemberOverrides[b.ID] = curOv
								}
								if len(cur.MemberOverrides) == 0 {
									cur.MemberOverrides = nil
								}
							})
						}
						// Space-customized agent/model/thought takes precedence over the Bot's own
						// setting: never overwrite MemberOverrides and only recycle sessions whose
						// effective config changed. A pinned space Agent is unaffected by changes
						// to the global Bot's Agent.
						pmCfg, pmVal, ptCfg, ptVal := effectiveSpaceMemberConfig(sp, prev)
						currentSp := sp
						if droppedOverrides {
							if cur, ok := h.spaces.get(sp.ID); ok {
								currentSp = cur
							}
						}
						nmCfg, nmVal, ntCfg, ntVal := effectiveSpaceMemberConfig(currentSp, b)
						if effectiveAgentChanged {
							h.closeSpaceBotAllSessions(sp.ID, b.ID)
							h.resetSpaceBotStateAllSessions(sp.ID, b.ID)
							h.pushSpaceLive(sp.ID, sp.ActiveSessionID)
						} else if pmCfg != nmCfg || pmVal != nmVal || ptCfg != ntCfg || ptVal != ntVal {
							h.closeSpaceBotAllSessions(sp.ID, b.ID)
							h.pushSpaceLive(sp.ID, sp.ActiveSessionID)
						}
						break
					}
				}
			}
		}
	}
	if h.scheduler != nil {
		aliveBots := make(map[string]bool, len(s.Bots))
		for _, b := range s.Bots {
			aliveBots[b.ID] = true
		}
		for prevID := range prevBots {
			if !aliveBots[prevID] {
				h.scheduler.deleteJobsByBot(prevID)
			}
		}
	}
	h.syncAllSpaceRosters()
	h.scMu.Lock()
	sc := h.sc
	h.scMu.Unlock()
	if sc != nil && sc.alive() {
		go func() {
			// Reset every live session to "ask" first. The broadcast must never
			// widen: a bot or space session explicitly set to "ask" would
			// auto-approve until its correction lands, and a timed-out
			// correction would leave it that way. Resetting is also fail-safe:
			// if a per-session call times out, the session keeps asking instead
			// of auto-approving while the UI shows "ask".
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := sc.call(ctx, "setAutoAllow", map[string]any{"autoAllow": false}, nil); err != nil {
				logf("broadcast autoAllow=false: %v", err)
			}
			cancel()

			type sessionPolicy struct {
				id    string
				allow bool
			}
			h.liveMu.Lock()
			liveIDs := make([]string, 0, len(h.lives))
			for id := range h.lives {
				liveIDs = append(liveIDs, id)
			}
			h.liveMu.Unlock()
			policies := make([]sessionPolicy, 0, len(liveIDs))
			for _, id := range liveIDs {
				if m, ok := h.store.meta(id); ok {
					policies = append(policies, sessionPolicy{id: id, allow: h.effectiveAutoAllow(m)})
				}
			}
			// Re-apply each session's effective policy (Pi, bot overrides),
			// tightening (false) before widening (true). The false pass also
			// repairs any session the broadcast did not reach in time.
			for _, allow := range []bool{false, true} {
				for _, p := range policies {
					if p.allow != allow {
						continue
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					err := sc.call(ctx, "setAutoAllow", map[string]any{"key": p.id, "autoAllow": allow}, nil)
					cancel()
					if err != nil {
						logf("setAutoAllow for %s: %v", p.id, err)
					}
				}
			}
			for _, sp := range h.spaces.list() {
				h.applySpaceAutoAllow(sp)
			}
		}()
	}
	h.opts.Push(Push{Kind: "settings", Settings: &s})
	return s, nil
}

// StartBot wakes a bot in a fresh conversation and immediately sends its prompt with SOUL + MEMORY.
func (a *API) StartBot(ctx context.Context, botID, promptOverride string) (Meta, error) {
	return a.h.startBot(context.WithoutCancel(ctx), botID, promptOverride)
}

// OpenBotChat opens a fresh interactive conversation with a bot (SOUL + MEMORY
// are automatically injected when the user sends the first message).
func (a *API) OpenBotChat(botID string) (Meta, error) {
	return a.h.openBotChat(botID)
}

// GetBotFiles returns a bot's on-disk SOUL.md and MEMORY.md, creating defaults if missing.
func (a *API) GetBotFiles(botID string) (BotFiles, error) {
	return a.h.ensureBotFiles(botID)
}

// SaveBotFiles writes a bot's SOUL.md and MEMORY.md atomically to disk.
func (a *API) SaveBotFiles(botID, soul, memory string) (BotFiles, error) {
	return a.h.saveBotFiles(botID, soul, memory)
}

// ListSchedules returns all scheduled jobs (or only those targeting botID when non-empty).
func (a *API) ListSchedules(botID string) []ScheduledJob {
	if a.h.scheduler == nil {
		return []ScheduledJob{}
	}
	return a.h.scheduler.listJobs(botID)
}

// SaveSchedule creates or updates a scheduled job and persists it to schedules.json.
func (a *API) SaveSchedule(in ScheduledJobInput) (ScheduledJob, error) {
	if a.h.scheduler == nil {
		return ScheduledJob{}, errors.New("定时任务引擎未初始化")
	}
	return a.h.scheduler.saveJob(in)
}

// DeleteSchedule deletes a scheduled job and its execution history.
func (a *API) DeleteSchedule(id string) error {
	if a.h.scheduler == nil {
		return errors.New("定时任务引擎未初始化")
	}
	return a.h.scheduler.deleteJob(id)
}

// ToggleSchedule enables or disables a scheduled job.
func (a *API) ToggleSchedule(id string, enabled bool) (ScheduledJob, error) {
	if a.h.scheduler == nil {
		return ScheduledJob{}, errors.New("定时任务引擎未初始化")
	}
	return a.h.scheduler.toggleJob(id, enabled)
}

// RunScheduleNow immediately triggers a scheduled job outside its normal schedule.
func (a *API) RunScheduleNow(_ context.Context, id string) (ScheduleRun, error) {
	if a.h.scheduler == nil {
		return ScheduleRun{}, errors.New("定时任务引擎未初始化")
	}
	return a.h.scheduler.runNow(id)
}

// ListScheduleRuns returns recent execution history records for a scheduled job.
func (a *API) ListScheduleRuns(jobID string, limit int) []ScheduleRun {
	if a.h.scheduler == nil {
		return []ScheduleRun{}
	}
	return a.h.scheduler.listRuns(jobID, limit)
}

// CreateSpace creates a new multi-bot collaboration space and initializes its SOUL.md, MEMORY.md, and ROSTER.md.
func (a *API) CreateSpace(in SpaceInput) (Space, error) {
	return a.h.createSpace(in)
}

// UpdateSpace updates a space's name, members, lead, directory, or permission policy and refreshes ROSTER.md.
func (a *API) UpdateSpace(id string, in SpaceInput) (Space, error) {
	return a.h.updateSpace(id, in)
}

// SetSpaceCwd binds, switches, or clears (empty string) a space's external working directory.
func (a *API) SetSpaceCwd(id, cwd string) (Space, error) {
	return a.h.setSpaceCwd(id, cwd)
}

// DeleteSpace deletes a space, closes its member sessions, and removes its directory.
func (a *API) DeleteSpace(id string) error {
	return a.h.deleteSpace(id)
}

// OpenSpace returns a space's metadata, one session's transcript, the session
// list, and live member states. An empty sessionID opens the space's active
// (or most recent) session.
func (a *API) OpenSpace(id, sessionID string) (SpaceDetail, error) {
	return a.h.openSpace(id, sessionID)
}

// GetSpaceArtifact loads one lazily stored payload from a space session.
func (a *API) GetSpaceArtifact(id, sessionID, artifactID string) (SpaceArtifact, error) {
	return a.h.getSpaceArtifact(id, sessionID, artifactID)
}

// SendSpace sends a user message to one session of a space, routing to
// explicitly @-mentioned bots or the Lead Agent. When idempotencyKey is
// non-empty, duplicate/retried calls with the same key are deduplicated.
func (a *API) SendSpace(ctx context.Context, id, sessionID string, blocks []Block, idempotencyKey string) error {
	return a.h.sendSpaceMessageWithOptions(context.WithoutCancel(ctx), id, sessionID, blocks, SpaceSendOptions{IdempotencyKey: idempotencyKey})
}

// SendSpaceWithOptions sends a user message with an explicit strategy: "queue"
// (default) runs it after the target's current work, "interrupt" cancels only
// the target's current turn and runs it next, "spawn" runs it in a new parallel
// instance of the target. The target is every @-mentioned member. When nobody is
// mentioned the Leader handles the message, and the members it dispatches run
// under the picked strategy.
func (a *API) SendSpaceWithOptions(ctx context.Context, id, sessionID string, blocks []Block, opts SpaceSendOptions) error {
	return a.h.sendSpaceMessageWithOptions(context.WithoutCancel(ctx), id, sessionID, blocks, opts)
}

// InterruptSpace is SendSpaceWithOptions with the "interrupt" strategy. Other
// members, existing queues and pending dispatches are left untouched; use
// CancelSpaceSession to stop everything.
func (a *API) InterruptSpace(ctx context.Context, id, sessionID string, blocks []Block, idempotencyKey string) error {
	return a.h.sendSpaceMessageWithOptions(context.WithoutCancel(ctx), id, sessionID, blocks, SpaceSendOptions{
		Strategy:       spaceStrategyInterrupt,
		IdempotencyKey: idempotencyKey,
	})
}

// ApproveSpaceDispatch approves a pending Leader dispatch proposal (all entries
// when runIDs is empty, or only the selected runIDs) and launches the workers.
func (a *API) ApproveSpaceDispatch(ctx context.Context, id, sessionID, dispatchID string, runIDs []string) error {
	return a.h.approveSpaceDispatch(context.WithoutCancel(ctx), id, sessionID, dispatchID, runIDs)
}

// RejectSpaceDispatch discards a pending Leader dispatch proposal and, when
// reason is non-empty, sends it back to the Leader as steering feedback.
func (a *API) RejectSpaceDispatch(ctx context.Context, id, sessionID, dispatchID, reason string) error {
	return a.h.rejectSpaceDispatch(context.WithoutCancel(ctx), id, sessionID, dispatchID, reason)
}

// CancelSpaceQueuedTask removes a single pending invoke from a member's queue.
func (a *API) CancelSpaceQueuedTask(ctx context.Context, id, sessionID, botID, runID string) error {
	return a.h.cancelSpaceQueuedTask(context.WithoutCancel(ctx), id, sessionID, botID, runID)
}

// SteerSpace delivers non-destructive turn-boundary steering guidance to active
// Space target bots without cancelling running turns.
func (a *API) SteerSpace(ctx context.Context, id, sessionID string, blocks []Block, idempotencyKey string) (SteerResult, error) {
	return a.h.steerSpaceMessage(context.WithoutCancel(ctx), id, sessionID, blocks, idempotencyKey)
}

// SteerSpaceQueuedTask moves a queued invoke to the front of a member's queue
// and registers turn/tool-boundary steer without cancelling its active run.
func (a *API) SteerSpaceQueuedTask(ctx context.Context, id, sessionID, botID, runID string) error {
	return a.h.steerSpaceQueuedTask(context.WithoutCancel(ctx), id, sessionID, botID, runID)
}

// InterruptSpaceQueuedTask moves a queued invoke to the front of a member's
// queue and explicitly cancels its active run so the task executes immediately.
func (a *API) InterruptSpaceQueuedTask(ctx context.Context, id, sessionID, botID, runID string) error {
	return a.h.interruptSpaceQueuedTask(context.WithoutCancel(ctx), id, sessionID, botID, runID)
}

// SpawnSpaceQueuedTask takes a queued invoke out of a member's queue and runs it
// right away in a new parallel instance of that member.
func (a *API) SpawnSpaceQueuedTask(ctx context.Context, id, sessionID, workerID, runID string) error {
	return a.h.spawnSpaceQueuedTask(context.WithoutCancel(ctx), id, sessionID, workerID, runID)
}

// ResumeSpaceRuntime restores any persisted orchestration state (queues, pending
// dispatches, batches, handoffs) and pumps idle members with queued tasks.
func (a *API) ResumeSpaceRuntime(ctx context.Context, id, sessionID string) (int, error) {
	sp, ok := a.h.spaces.get(id)
	if !ok {
		return 0, errors.New("协作空间不存在")
	}
	sess, _, err := a.h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return 0, err
	}
	return a.h.resumeSpaceQueuedTasks(context.WithoutCancel(ctx), id, sess.ID), nil
}

// SpaceWorktrees lists all isolated Git worktrees allocated to Space workers in one session.
func (a *API) SpaceWorktrees(ctx context.Context, id, sessionID string) ([]SpaceWorkerWorktree, error) {
	return a.h.spaceWorktrees(context.WithoutCancel(ctx), id, sessionID)
}

// MergeSpaceWorktree merges one Space worker's isolated worktree branch back
// into the Space's base branch ("merge" or "squash") and optionally cleans up.
func (a *API) MergeSpaceWorktree(ctx context.Context, id, sessionID, botID, strategy, commitMsg string, cleanup bool) error {
	return a.h.mergeSpaceWorktree(context.WithoutCancel(ctx), id, sessionID, botID, strategy, commitMsg, cleanup)
}

// CleanupSpaceWorktrees removes one (botID != "") or all worker worktrees in one Space session.
func (a *API) CleanupSpaceWorktrees(ctx context.Context, id, sessionID, botID string, force bool) error {
	return a.h.cleanupSpaceWorktrees(context.WithoutCancel(ctx), id, sessionID, botID, force)
}

// SpaceClaims lists all active file and task claims in a Space session.
func (a *API) SpaceClaims(id, sessionID string) ([]SpaceResourceClaim, error) {
	return a.h.listSpaceClaims(id, sessionID)
}

// ReleaseSpaceClaim manually releases a file or task claim by its claim ID.
func (a *API) ReleaseSpaceClaim(id, sessionID, claimID string) error {
	return a.h.releaseSpaceClaimByID(id, sessionID, claimID)
}

// CancelSpaceSession stops all running bots in one space session and cancels
// its pending Lead callbacks.
func (a *API) CancelSpaceSession(ctx context.Context, id, sessionID string) error {
	return a.h.cancelSpaceSession(context.WithoutCancel(ctx), id, sessionID)
}

// CancelSpaceBot stops a single running bot inside one space session and drops
// its queued tasks.
func (a *API) CancelSpaceBot(ctx context.Context, id, sessionID, botID string) error {
	return a.h.cancelSpaceBot(context.WithoutCancel(ctx), id, sessionID, botID)
}

// CancelSpaceWorker stops only the current turn of one member and keeps its
// queue, unlike CancelSpaceBot which also drops the queued tasks.
func (a *API) CancelSpaceWorker(ctx context.Context, id, sessionID, workerID string) error {
	return a.h.cancelSpaceWorker(context.WithoutCancel(ctx), id, sessionID, workerID)
}

// CloseSpaceWorker removes an idle parallel instance ("<botId>~<slot>") from one
// space session. Its worktree is removed too unless it holds unmerged work.
func (a *API) CloseSpaceWorker(ctx context.Context, id, sessionID, workerID string) error {
	return a.h.closeSpaceWorker(context.WithoutCancel(ctx), id, sessionID, workerID)
}

// RespondSpace answers a permission request raised by a specific bot inside one
// space session.
func (a *API) RespondSpace(ctx context.Context, id, sessionID, botID, requestID, optionID string) error {
	return a.h.respondSpacePermission(context.WithoutCancel(ctx), id, sessionID, botID, requestID, optionID)
}

// NewSpaceSession appends a fresh collaboration thread to a space.
func (a *API) NewSpaceSession(id, name string) (SpaceSession, error) {
	return a.h.newSpaceSession(id, name)
}

// RenameSpaceSession renames one session of a space.
func (a *API) RenameSpaceSession(id, sessionID, name string) error {
	return a.h.renameSpaceSession(id, sessionID, name)
}

// ArchiveSpaceSession archives or unarchives one session of a space.
func (a *API) ArchiveSpaceSession(id, sessionID string, archived bool) error {
	return a.h.archiveSpaceSession(id, sessionID, archived)
}

// DeleteSpaceSession removes one session and closes its member connections.
// If no active session remains, a fresh empty session is created automatically.
func (a *API) DeleteSpaceSession(id, sessionID string) error {
	return a.h.deleteSpaceSession(id, sessionID)
}

// DefaultSpaceLeaderPrompt returns the built-in default template for a space's LEADER.md.
func (a *API) DefaultSpaceLeaderPrompt() string {
	return defaultSpaceLeaderPrompt
}

// GetSpaceFiles returns a space's on-disk SOUL.md, MEMORY.md, LEADER.md, and ROSTER.md.
func (a *API) GetSpaceFiles(id string) (SpaceFiles, error) {
	return a.h.getSpaceFiles(id)
}

// SaveSpaceFiles saves edits to a space's SOUL.md, MEMORY.md, and LEADER.md.
func (a *API) SaveSpaceFiles(id, soul, memory, leader string) (SpaceFiles, error) {
	return a.h.saveSpaceFiles(id, soul, memory, leader)
}

// GetSpaceSessionFiles returns one session's on-disk BOARD.md, MEMORY.md and workspace paths.
func (a *API) GetSpaceSessionFiles(id, sessionID string) (SpaceSessionFiles, error) {
	return a.h.getSpaceSessionFiles(id, sessionID)
}

// SaveSpaceSessionMemory saves edits to one session's on-disk MEMORY.md.
func (a *API) SaveSpaceSessionMemory(id, sessionID, memory string) (SpaceSessionFiles, error) {
	return a.h.saveSpaceSessionMemory(id, sessionID, memory)
}

// GetSpaceSessionBoard returns one session's first-class BOARD.md document and parsed state.
func (a *API) GetSpaceSessionBoard(id, sessionID string) (SpaceSessionBoard, error) {
	return a.h.getSpaceSessionBoard(id, sessionID)
}

// SaveSpaceSessionBoard saves raw Markdown edits to one session's BOARD.md.
// When baseHash is non-empty and differs from the current on-disk hash,
// ErrSpaceBoardConflict is returned to prevent silently overwriting concurrent edits.
func (a *API) SaveSpaceSessionBoard(id, sessionID, markdown, baseHash string) (SpaceSessionBoard, error) {
	return a.h.saveSpaceSessionBoard(id, sessionID, markdown, baseHash)
}

// PatchSpaceSessionBoard applies atomic structured updates (tasks, approvals, issues, acceptance) to BOARD.md.
func (a *API) PatchSpaceSessionBoard(id, sessionID string, patch SpaceBoardPatch) (SpaceSessionBoard, error) {
	return a.h.patchSpaceSessionBoard(id, sessionID, patch, "你", false)
}

// PinSpace pins or unpins a space in the sidebar.
func (a *API) PinSpace(id string, pinned bool) (Space, error) {
	sp, ok := a.h.spaces.update(id, func(s *Space) { s.Pinned = pinned })
	if !ok {
		return Space{}, errors.New("协作空间不存在")
	}
	a.h.pushSpaceMeta(sp)
	return a.h.decorateSpace(sp), nil
}

// ArchiveSpace archives or unarchives a space.
func (a *API) ArchiveSpace(id string, archived bool) (Space, error) {
	sp, ok := a.h.spaces.update(id, func(s *Space) { s.Archived = archived })
	if !ok {
		return Space{}, errors.New("协作空间不存在")
	}
	a.h.pushSpaceMeta(sp)
	return a.h.decorateSpace(sp), nil
}

// ListDir lists the subdirectories of path, for the folder picker.
func (a *API) ListDir(path string) (DirListing, error) { return listDir(path) }

// ListSkills returns local skills discovered in project and user skill directories.
func (a *API) ListSkills(cwd string) []SkillInfo { return listSkills(cwd) }

// GitInfo returns the current git branch and local branches for path.
func (a *API) GitInfo(ctx context.Context, path string) (GitInfo, error) {
	return a.h.gitInfo(ctx, path)
}

// GitCheckout switches the git repository at path to branch and returns updated info.
func (a *API) GitCheckout(ctx context.Context, path, branch string) (GitInfo, error) {
	return a.h.gitCheckout(ctx, path, branch)
}

// GitCreateBranch creates a new local branch at HEAD in path, checks it out, and returns updated info.
func (a *API) GitCreateBranch(ctx context.Context, path, branch string) (GitInfo, error) {
	return a.h.gitCreateBranch(ctx, path, branch)
}

// GitDeleteBranch deletes a local branch in path and returns updated info.
func (a *API) GitDeleteBranch(ctx context.Context, path, branch string, force bool) (GitInfo, error) {
	return a.h.gitDeleteBranch(ctx, path, branch, force)
}

// PickFolder shows the system's folder dialog; "" when canceled or unavailable.
func (a *API) PickFolder(ctx context.Context) (string, error) {
	if a.h.opts.PickFolder == nil {
		return "", nil
	}
	return a.h.opts.PickFolder(ctx)
}

// Reveal shows a path in the file manager.
func (a *API) Reveal(path string) error {
	if a.h.opts.Reveal == nil {
		return errors.New("网页模式下不能打开文件管理器")
	}
	return a.h.opts.Reveal(expandHome(path))
}

// OpenLink opens a link clicked in a transcript or a terminal: web links go
// to the default browser, file links (paths, file:// URLs, and paths with
// :line suffixes) go to the file manager. Relative paths resolve against cwd.
func (a *API) OpenLink(target, cwd string) error {
	target = strings.TrimSpace(target)
	if target == "" || strings.HasPrefix(target, "#") {
		return nil
	}
	u, uerr := url.Parse(target)
	scheme := ""
	if uerr == nil {
		scheme = strings.ToLower(u.Scheme)
	}
	if runtime.GOOS == "windows" && len(scheme) == 1 {
		// C:\dir\file looks like the URL scheme "c".
		scheme, u, uerr = "", nil, errors.New("path")
	}
	switch scheme {
	case "", "file":
		if uerr != nil {
			u = nil
		}
		return a.openLocalLink(target, u, cwd)
	case "javascript", "data", "vbscript":
		return fmt.Errorf("不支持的链接：%s", target)
	}
	if a.h.opts.OpenExternal == nil {
		return errors.New("网页模式下不能打开外部链接")
	}
	return a.h.opts.OpenExternal(target)
}

func (a *API) openLocalLink(target string, u *url.URL, cwd string) error {
	p := target
	if u != nil && u.Path != "" {
		p = u.Path
		if u.Scheme == "file" {
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				// On Windows, "file://C:/path" parses with Host="C:" and Path="/path".
				// The drive letter is part of the path, not a UNC host.
				if runtime.GOOS == "windows" && len(u.Host) == 2 && u.Host[1] == ':' {
					p = u.Host + p
				} else {
					p = "//" + u.Host + p
				}
			}
			if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
				p = p[1:]
			}
		}
	}
	p = expandHome(filepath.FromSlash(strings.TrimSpace(p)))
	if p == "" {
		return fmt.Errorf("无效的链接：%s", target)
	}
	if !filepath.IsAbs(p) {
		base := expandHome(strings.TrimSpace(cwd))
		if base == "" {
			return fmt.Errorf("无法解析相对路径：%s", target)
		}
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	if _, err := os.Stat(p); err != nil {
		// Agents often link to "file.go:12" or "file.go:12:3".
		if trimmed, ok := trimLineSuffix(p); ok {
			p = trimmed
		}
	}
	if _, err := os.Stat(p); err != nil {
		return fmt.Errorf("文件不存在：%s", p)
	}
	if a.h.opts.Reveal == nil {
		return errors.New("网页模式下不能打开文件管理器")
	}
	return a.h.opts.Reveal(p)
}

// trimLineSuffix drops one or two trailing :number parts when the path
// before them exists.
func trimLineSuffix(p string) (string, bool) {
	base := p
	for range 2 {
		idx := strings.LastIndex(base, ":")
		if idx <= 0 || idx == len(base)-1 {
			return "", false
		}
		for _, r := range base[idx+1:] {
			if r < '0' || r > '9' {
				return "", false
			}
		}
		base = base[:idx]
		if _, err := os.Stat(base); err == nil {
			return base, true
		}
	}
	return "", false
}

// Notify displays a native OS desktop notification.
func (a *API) Notify(conversationID, title, subtitle, body string, sound bool) error {
	if a.h.opts.Notify == nil {
		return nil
	}
	return a.h.opts.Notify(conversationID, title, subtitle, body, sound)
}

// WorkspaceTree returns the file tree of cwd for the workspace panel.
func (a *API) WorkspaceTree(cwd string) ([]WorkspaceNode, error) {
	return listWorkspaceTree(cwd)
}

// WorkspaceListDir returns the immediate children of relPath inside cwd for lazy tree expansion.
func (a *API) WorkspaceListDir(cwd, relPath string) ([]WorkspaceNode, error) {
	return listWorkspaceDir(cwd, relPath)
}

// WorkspaceReadFile returns the UTF-8 text content of a file inside cwd.
func (a *API) WorkspaceReadFile(cwd, relPath string) (string, error) {
	return readWorkspaceFile(cwd, relPath)
}

// WorkspaceWriteFile saves UTF-8 text content to a file inside cwd.
func (a *API) WorkspaceWriteFile(cwd, relPath, content string) error {
	return writeWorkspaceFile(cwd, relPath, content)
}

// WorkspaceFileInfo returns metadata and a streaming HTTP URL for a workspace file.
func (a *API) WorkspaceFileInfo(cwd, relPath string) (WorkspaceFileInfo, error) {
	return a.h.workspaceFileInfo(cwd, relPath)
}

func (a *API) WorkspaceCreate(cwd, relPath string, isDir bool) error {
	return createWorkspaceEntry(cwd, relPath, isDir)
}

func (a *API) WorkspaceRename(cwd, oldRelPath, newRelPath string) error {
	return renameWorkspaceEntry(cwd, oldRelPath, newRelPath)
}

func (a *API) WorkspaceDelete(cwd, relPath string) error {
	return deleteWorkspaceEntry(cwd, relPath)
}

// WorkspaceSearch searches text content across files strictly inside cwd.
func (a *API) WorkspaceSearch(ctx context.Context, cwd, query string, opts WorkspaceSearchOptions) (WorkspaceSearchResult, error) {
	return searchWorkspaceContent(ctx, cwd, query, opts)
}

// EditorOpen opens or focuses a file in the detached desktop editor window.
func (a *API) EditorOpen(req EditorOpenRequest) error {
	h := a.h
	h.editorMu.Lock()
	h.editorSeq++
	req.Seq = h.editorSeq
	if !h.editorReady {
		h.editorPending = append(h.editorPending, req)
		if len(h.editorPending) > 50 {
			h.editorPending = h.editorPending[len(h.editorPending)-50:]
		}
	}
	h.editorMu.Unlock()

	h.opts.Push(Push{Kind: "editor_open", EditorOpen: &req})
	if h.opts.OpenEditorWindow != nil {
		return h.opts.OpenEditorWindow()
	}
	return nil
}

// EditorTakePending marks the detached editor window ready and returns any
// open requests queued while it was launching.
func (a *API) EditorTakePending() []EditorOpenRequest {
	h := a.h
	h.editorMu.Lock()
	h.editorReady = true
	out := h.editorPending
	h.editorPending = nil
	h.editorMu.Unlock()
	if out == nil {
		return []EditorOpenRequest{}
	}
	return out
}

// EditorSync forwards state synchronization events between the main window and
// the detached editor window.
func (a *API) EditorSync(ev EditorSyncEvent) error {
	h := a.h
	h.opts.Push(Push{Kind: "editor_sync", EditorSync: &ev})
	if ev.Action == "reveal" && h.opts.FocusMainWindow != nil {
		return h.opts.FocusMainWindow()
	}
	return nil
}

// EditorShow brings the detached editor window to the front.
func (a *API) EditorShow() error {
	if a.h.opts.OpenEditorWindow != nil {
		return a.h.opts.OpenEditorWindow()
	}
	return nil
}

// EditorClose closes the detached editor window if open.
func (a *API) EditorClose() error {
	if a.h.opts.CloseEditorWindow != nil {
		return a.h.opts.CloseEditorWindow()
	}
	return nil
}

// EditorSetAlwaysOnTop toggles the detached editor window's always-on-top flag.
func (a *API) EditorSetAlwaysOnTop(v bool) error {
	if a.h.opts.SetEditorAlwaysOnTop != nil {
		return a.h.opts.SetEditorAlwaysOnTop(v)
	}
	return nil
}

// EditorSetDirty updates the detached editor window's native unsaved indicator.
func (a *API) EditorSetDirty(v bool) error {
	if a.h.opts.SetEditorDirty != nil {
		return a.h.opts.SetEditorDirty(v)
	}
	return nil
}

// TermCreate spawns an interactive PTY shell session rooted at cwd.
func (a *API) TermCreate(cwd string, cols, rows int) (TermInfo, error) {
	return a.h.termCreate(cwd, cols, rows)
}

// TermWrite sends keyboard input to a running terminal session.
func (a *API) TermWrite(id, data string) error {
	return a.h.termWrite(id, data)
}

// TermResize updates the PTY dimensions of a running terminal session.
func (a *API) TermResize(id string, cols, rows int) error {
	return a.h.termResize(id, cols, rows)
}

// TermClose terminates a terminal session and releases its PTY.
func (a *API) TermClose(id string) error {
	return a.h.termClose(id)
}

// RuntimeOverview returns an on-demand snapshot of managed runtime entities
// (sidecar, ACP agent adapters, built-in terminals, managed child processes,
// active installs, and running scheduled jobs).
func (a *API) RuntimeOverview(ctx context.Context) (RuntimeOverview, error) {
	return a.h.runtimeOverview(ctx)
}

// KillRuntimeProcess terminates a child process (and its descendant subtree)
// verified to belong to this host's sidecar or built-in terminal process trees.
// When expectedCommand is non-empty, it must still match the live process
// command line so PID reuse during confirmation cannot kill an unrelated process.
func (a *API) KillRuntimeProcess(ctx context.Context, pid int, force bool, expectedCommand string) error {
	return a.h.killRuntimeProcess(ctx, pid, force, expectedCommand)
}

// ReclaimIdleAdapter disposes an idle cached ACP agent process inside sidecar.
func (a *API) ReclaimIdleAdapter(ctx context.Context, adapterKey string) error {
	return a.h.reclaimIdleAdapter(ctx, adapterKey)
}

// RemoteStatus returns the live status of this host's E2EE remote control bridge.
func (a *API) RemoteStatus() RemoteStatus {
	return a.h.remote.Status()
}

// RemoteStartPair creates a short-lived pairing code and QR payload.
func (a *API) RemoteStartPair() (ActivePairSession, error) {
	return a.h.remote.StartPair()
}

// RemoteCancelPair invalidates the active pairing code.
func (a *API) RemoteCancelPair() {
	a.h.remote.CancelPair()
}

// RemoteApprovePair approves an incoming remote device pairing request.
func (a *API) RemoteApprovePair(id string) error {
	return a.h.remote.ApprovePair(id)
}

// RemoteRejectPair rejects an incoming remote device pairing request.
func (a *API) RemoteRejectPair(id string) error {
	return a.h.remote.RejectPair(id)
}

// RemoteRevokeClient removes a paired device and disconnects any live sessions from it.
func (a *API) RemoteRevokeClient(pubKey string) error {
	return a.h.remote.RevokeClient(pubKey)
}

// RemoteStartTunnel launches a temporary Cloudflare Quick Tunnel for zero-config public access.
func (a *API) RemoteStartTunnel() (RemoteStatus, error) {
	return a.h.remote.StartTunnel()
}

// RemoteStopTunnel stops any running Cloudflare Quick Tunnel.
func (a *API) RemoteStopTunnel() RemoteStatus {
	return a.h.remote.StopTunnel()
}

// RemoteTestWebhook sends a test notification through the specified webhook config.
func (a *API) RemoteTestWebhook(ctx context.Context, w RemoteWebhook) error {
	return a.h.remote.TestWebhook(ctx, w)
}

const maxTrajectoryBytes = 8 << 20

func isSessionUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		hex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		dash := c == '-' && (i == 8 || i == 13 || i == 18 || i == 23)
		if !hex && !dash {
			return false
		}
	}
	return true
}

func readTailBounded(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return nil, false
	}
	offset := int64(0)
	if info.Size() > maxBytes {
		offset = info.Size() - maxBytes
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, false
	}
	if offset > 0 {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	return data, true
}

func readFileBounded(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() > maxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

func safePayloadName(name string) bool {
	if len(name) == 0 || len(name) > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// SessionTrajectory returns the tail of an agent's own session log for the
// given ACP session id. Each agent has a different on-disk layout; the host
// only locates and reads the bounded log (and decompresses zstd frames),
// while parsing happens in packages/claude-trajectory on the frontend.
func (a *API) SessionTrajectory(agentID, sessionID string) (string, error) {
	if !isSafeTrajectorySessionID(sessionID) {
		return "", nil
	}
	kind := trajectoryAgentKind(agentID)
	switch kind {
	case "claude", "codebuddy", "qoder", "command-code":
		roots := claudeFamilyProjectsRoots(kind)
		if data, ok := findPlainProjectTrajectory(roots, sessionID); ok {
			return string(data), nil
		}
		return "", nil
	case "pi", "oh-my-pi":
		cfg := piFamilyConfigs()[kind]
		if data, ok := findPiTrajectory(cfg.sessionsDir(), sessionID); ok {
			return string(data), nil
		}
		return "", nil
	case "codex":
		if data, ok := findCodexTrajectory(sessionID); ok {
			return string(data), nil
		}
		return "", nil
	case "dsh":
		if data, ok := findDshTrajectory(sessionID); ok {
			return string(data), nil
		}
		return "", nil
	case "grok":
		if text, ok := findGrokTrajectory(sessionID); ok {
			return text, nil
		}
		return "", nil
	case "opencode":
		if text, ok := opencodeLegacyTrajectory(sessionID); ok {
			return text, nil
		}
		return opencodeSQLiteTrajectory(a, sessionID), nil
	default:
		return "", nil
	}
}

func trajectoryAgentKind(agentID string) string {
	s := strings.ToLower(strings.TrimSpace(agentID))
	switch {
	case strings.Contains(s, "codebuddy"):
		return "codebuddy"
	case strings.Contains(s, "qoder"):
		return "qoder"
	case strings.Contains(s, "command") && strings.Contains(s, "code"):
		return "command-code"
	case strings.Contains(s, "claude"):
		return "claude"
	case strings.Contains(s, "oh-my-pi") || strings.Contains(s, "ohmy") || s == "omp":
		return "oh-my-pi"
	case s == "pi" || strings.HasPrefix(s, "pi-"):
		return "pi"
	case strings.Contains(s, "codex"):
		return "codex"
	case s == "dsh" || strings.HasPrefix(s, "dsh-"):
		return "dsh"
	case strings.Contains(s, "grok"):
		return "grok"
	case strings.Contains(s, "opencode"):
		return "opencode"
	default:
		return ""
	}
}

func isSafeTrajectorySessionID(s string) bool {
	if isSessionUUID(s) {
		return true
	}
	prefix := ""
	switch {
	case strings.HasPrefix(s, "ses_"):
		prefix = "ses_"
	case strings.HasPrefix(s, "session-"):
		prefix = "session-"
	default:
		return false
	}
	if len(s) <= len(prefix)+3 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !alnum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func claudeFamilyProjectsRoots(kind string) []string {
	cfgKey := kind
	if kind == "claude" {
		cfgKey = "claude-code"
	}
	cfg, ok := claudeFamilyConfigs()[cfgKey]
	if !ok {
		return nil
	}
	roots := []string{cfg.projectsDir()}
	if kind == "codebuddy" {
		fallback := filepath.Join(expandHome("~"), ".claude", "projects")
		if fallback != roots[0] {
			roots = append(roots, fallback)
		}
	}
	return roots
}

func findPlainProjectTrajectory(roots []string, sessionID string) ([]byte, bool) {
	name := sessionID + ".jsonl"
	for _, root := range roots {
		candidates := []string{filepath.Join(root, name)}
		if entries, err := os.ReadDir(root); err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					candidates = append(candidates, filepath.Join(root, entry.Name(), name))
				}
			}
		}
		for _, path := range candidates {
			if data, ok := readTailBounded(path, maxTrajectoryBytes); ok && len(data) > 0 {
				return data, true
			}
		}
	}
	return nil, false
}

func findPiTrajectory(root, sessionID string) ([]byte, bool) {
	var found []byte
	ok := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		stem := strings.TrimSuffix(name, ".jsonl")
		if stem != sessionID && !strings.HasSuffix(stem, "_"+sessionID) {
			return nil
		}
		if data, readOK := readTailBounded(path, maxTrajectoryBytes); readOK && len(data) > 0 {
			found = data
			ok = true
			return fs.SkipAll
		}
		return nil
	})
	return found, ok
}

func findCodexTrajectory(sessionID string) ([]byte, bool) {
	roots := []string{codexSessionsDir(), filepath.Join(codexBaseDir(), "archived_sessions")}
	for _, root := range roots {
		var found []byte
		ok := false
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			trimmed := strings.TrimSuffix(strings.TrimSuffix(name, ".zstd"), ".zst")
			if !strings.HasSuffix(trimmed, ".jsonl") {
				return nil
			}
			stem := strings.TrimSuffix(trimmed, ".jsonl")
			if stem != sessionID && !strings.HasSuffix(stem, "-"+sessionID) {
				return nil
			}
			var data []byte
			var readOK bool
			if strings.HasSuffix(name, ".zstd") || strings.HasSuffix(name, ".zst") {
				data, readOK = readTailZstdBounded(path, maxTrajectoryBytes)
			} else {
				data, readOK = readTailBounded(path, maxTrajectoryBytes)
			}
			if readOK && len(data) > 0 {
				found = data
				ok = true
				return fs.SkipAll
			}
			return nil
		})
		if ok {
			return found, true
		}
	}
	return nil, false
}

func readTailZstdBounded(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return nil, false
	}
	dec, err := zstd.NewReader(f)
	if err != nil {
		return nil, false
	}
	defer dec.Close()
	tail := make([]byte, 0, maxBytes)
	buf := make([]byte, 32*1024)
	truncated := false
	for {
		n, readErr := dec.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if int64(len(chunk)) >= maxBytes {
				truncated = true
				tail = append(tail[:0], chunk[len(chunk)-int(maxBytes):]...)
			} else {
				if int64(len(tail)+len(chunk)) > maxBytes {
					drop := int64(len(tail)+len(chunk)) - maxBytes
					tail = tail[drop:]
					truncated = true
				}
				tail = append(tail, chunk...)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, false
		}
	}
	if truncated && len(tail) > 0 {
		if idx := bytes.IndexByte(tail, '\n'); idx >= 0 {
			tail = tail[idx+1:]
		}
	}
	return tail, true
}

func dshSessionsDir() string {
	if env := strings.TrimSpace(os.Getenv("DSH_HOME")); env != "" {
		return filepath.Join(expandHome(env), "sessions")
	}
	return filepath.Join(expandHome("~"), ".dsh", "sessions")
}

func dshLogVersion(name string) (int, bool) {
	trimmed := strings.TrimSuffix(strings.TrimSuffix(name, ".zstd"), ".zst")
	if !strings.HasPrefix(trimmed, "session.v") || !strings.HasSuffix(trimmed, ".jsonl") {
		return 0, false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(trimmed, "session.v"), ".jsonl")
	if mid == "" {
		return 0, false
	}
	v, err := strconv.Atoi(mid)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func readDshSessionDir(dir string) ([]byte, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	type candidate struct {
		path    string
		version int
		zstd    bool
	}
	var candidates []candidate
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		version, ok := dshLogVersion(name)
		if !ok {
			continue
		}
		candidates = append(candidates, candidate{
			path:    filepath.Join(dir, name),
			version: version,
			zstd:    strings.HasSuffix(name, ".zstd") || strings.HasSuffix(name, ".zst"),
		})
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if a.version != b.version {
			if a.version > b.version {
				return -1
			}
			return 1
		}
		if a.zstd != b.zstd {
			if a.zstd {
				return -1
			}
			return 1
		}
		return 0
	})
	for _, c := range candidates {
		var data []byte
		var ok bool
		if c.zstd {
			data, ok = readTailZstdBounded(c.path, maxTrajectoryBytes)
		} else {
			data, ok = readTailBounded(c.path, maxTrajectoryBytes)
		}
		if ok && len(data) > 0 {
			return data, true
		}
	}
	return nil, false
}

func findDshTrajectory(sessionID string) ([]byte, bool) {
	targets := map[string]bool{sessionID: true}
	if strings.HasPrefix(sessionID, "session-") {
		targets[strings.TrimPrefix(sessionID, "session-")] = true
	} else {
		targets["session-"+sessionID] = true
	}
	root := dshSessionsDir()
	var found []byte
	ok := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == root {
			return nil
		}
		if !targets[d.Name()] {
			return nil
		}
		if data, hit := readDshSessionDir(path); hit {
			found = data
			ok = true
			return fs.SkipAll
		}
		return fs.SkipDir
	})
	return found, ok
}

func findGrokTrajectory(sessionID string) (string, bool) {
	root := grokSessionsDir()
	var dir string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == root {
			return nil
		}
		if d.Name() == sessionID {
			dir = path
			return fs.SkipAll
		}
		return nil
	})
	if dir == "" {
		return "", false
	}
	updates, ok := readTailBounded(filepath.Join(dir, "updates.jsonl"), maxTrajectoryBytes)
	if !ok || len(bytes.TrimSpace(updates)) == 0 {
		return "", false
	}
	var sb strings.Builder
	if summary, ok := readFileBounded(filepath.Join(dir, "summary.json"), 1<<20); ok {
		trimmed := bytes.TrimSpace(summary)
		if len(trimmed) > 0 && json.Valid(trimmed) {
			sb.WriteString(`{"type":"grok-summary","summary":`)
			sb.Write(trimmed)
			sb.WriteString("}\n")
		}
	}
	if sysPrompt, ok := readFileBounded(filepath.Join(dir, "system_prompt.txt"), 1<<20); ok {
		if len(bytes.TrimSpace(sysPrompt)) > 0 {
			line, err := json.Marshal(map[string]string{"type": "grok-system", "text": string(sysPrompt)})
			if err == nil {
				sb.Write(line)
				sb.WriteByte('\n')
			}
		}
	}
	sb.Write(updates)
	return sb.String(), true
}

func opencodeLegacyTrajectory(sessionID string) (string, bool) {
	storageDir := opencodeStorageDir()
	sessionRoot := filepath.Join(storageDir, "session")
	name := sessionID + ".json"
	var sessionRaw []byte
	tryPath := func(path string) bool {
		if strings.HasSuffix(path, ".json") && filepath.Base(path) != name {
			return false
		}
		raw, ok := readFileBounded(path, 4<<20)
		if !ok || !json.Valid(raw) {
			return false
		}
		var sf struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &sf) == nil && sf.ID != "" && sf.ID != sessionID {
			return false
		}
		sessionRaw = raw
		return true
	}
	candidates := []string{filepath.Join(sessionRoot, name)}
	if entries, err := os.ReadDir(sessionRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				candidates = append(candidates, filepath.Join(sessionRoot, entry.Name(), name))
			}
		}
	}
	for _, path := range candidates {
		if tryPath(path) {
			break
		}
	}
	if sessionRaw == nil {
		_ = filepath.WalkDir(sessionRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() != name {
				return nil
			}
			if tryPath(path) {
				return fs.SkipAll
			}
			return nil
		})
	}
	if sessionRaw == nil {
		return "", false
	}

	messageDir := filepath.Join(storageDir, "message", sessionID)
	entries, err := os.ReadDir(messageDir)
	if err != nil {
		return "", false
	}
	type messageEntry struct {
		id      string
		created int64
		raw     json.RawMessage
	}
	var messages []messageEntry
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, ok := readFileBounded(filepath.Join(messageDir, entry.Name()), 4<<20)
		if !ok || !json.Valid(raw) {
			continue
		}
		var meta struct {
			ID   string `json:"id"`
			Time struct {
				Created int64 `json:"created"`
			} `json:"time"`
		}
		_ = json.Unmarshal(raw, &meta)
		if meta.ID == "" {
			meta.ID = strings.TrimSuffix(entry.Name(), ".json")
		}
		messages = append(messages, messageEntry{id: meta.ID, created: meta.Time.Created, raw: json.RawMessage(raw)})
	}
	if len(messages) == 0 {
		return "", false
	}
	slices.SortFunc(messages, func(a, b messageEntry) int {
		if a.created != b.created {
			if a.created < b.created {
				return -1
			}
			return 1
		}
		return strings.Compare(a.id, b.id)
	})
	type docMessage struct {
		Message json.RawMessage   `json:"message"`
		Parts   []json.RawMessage `json:"parts"`
	}
	budget := maxTrajectoryBytes - len(sessionRaw) - 256
	if budget < 1024 {
		budget = 1024
	}
	selected := make([]docMessage, 0, 16)
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		partDir := filepath.Join(storageDir, "part", msg.id)
		partFiles, _ := os.ReadDir(partDir)
		slices.SortFunc(partFiles, func(a, b fs.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})
		var parts []json.RawMessage
		size := len(msg.raw) + 128
		for _, pf := range partFiles {
			if pf.IsDir() || !strings.HasSuffix(pf.Name(), ".json") {
				continue
			}
			raw, ok := readFileBounded(filepath.Join(partDir, pf.Name()), 4<<20)
			if !ok || !json.Valid(raw) {
				continue
			}
			if size+len(raw) > budget && len(selected) > 0 {
				continue
			}
			parts = append(parts, json.RawMessage(raw))
			size += len(raw)
		}
		if size > budget && len(selected) > 0 {
			break
		}
		selected = append(selected, docMessage{Message: msg.raw, Parts: parts})
		budget -= size
		if budget <= 0 {
			break
		}
	}
	slices.Reverse(selected)
	doc := struct {
		Session  json.RawMessage `json:"session"`
		Messages []docMessage    `json:"messages"`
	}{Session: sessionRaw, Messages: selected}
	out, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(out), true
}

func opencodeSQLiteTrajectory(a *API, sessionID string) string {
	dbPath := filepath.Join(filepath.Dir(opencodeStorageDir()), "opencode.db")
	if info, err := os.Stat(dbPath); err != nil || info.IsDir() {
		return ""
	}
	if a == nil || a.h == nil {
		return ""
	}
	sc := a.h.aliveSidecar()
	if sc == nil {
		var err error
		sc, err = a.h.sidecar()
		if err != nil {
			return ""
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var out string
	if err := sc.call(ctx, "sessionTrajectory", map[string]any{
		"sessionId": sessionID,
		"dbPath":    dbPath,
	}, &out); err != nil {
		return ""
	}
	return out
}

// SessionPromptPayload returns the raw CodeBuddy trace payload (the recorded
// model request, which carries the system prompt) for the given ACP session id.
// Claude Code exposes context injections in its own JSONL, so it returns "".
func (a *API) SessionPromptPayload(agentID, sessionID string) (string, error) {
	if !strings.Contains(strings.ToLower(agentID), "codebuddy") || !isSessionUUID(sessionID) {
		return "", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil
	}
	traces := filepath.Join(home, ".codebuddy", "traces")
	workerDirs, err := os.ReadDir(traces)
	if err != nil {
		return "", nil
	}
	needle := `"sessionId":"` + sessionID + `"`
	for _, wd := range workerDirs {
		if !wd.IsDir() {
			continue
		}
		dir := filepath.Join(traces, wd.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			payload, ok := codebuddyPromptFromTrace(filepath.Join(dir, f.Name()), dir, needle)
			if ok {
				return payload, nil
			}
		}
	}
	return "", nil
}

func codebuddyPromptFromTrace(path, dir, needle string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), maxTrajectoryBytes)
	matched := false
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			first = false
			if !strings.Contains(line, needle) &&
				strings.Contains(line, `"type":"trace_start"`) &&
				strings.Contains(line, `"sessionId":`) {
				return "", false
			}
		}
		if !matched {
			if !strings.Contains(line, needle) {
				continue
			}
			matched = true
		}
		if !strings.Contains(line, `"type":"span_end"`) || !strings.Contains(line, `"type":"generation"`) {
			continue
		}
		var row struct {
			Span struct {
				ToolInput string `json:"toolInput"`
			} `json:"span"`
		}
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		ti := row.Span.ToolInput
		if strings.HasPrefix(ti, "__WBTPREF") {
			parts := strings.Split(ti, ":")
			if len(parts) == 3 && safePayloadName(parts[1]) {
				if b, ok := readFileBounded(filepath.Join(dir, "payloads", parts[1]), maxTrajectoryBytes); ok {
					return string(b), true
				}
			}
		} else if strings.HasPrefix(ti, "[") {
			return ti, true
		}
	}
	return "", false
}
