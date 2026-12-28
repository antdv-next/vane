// Package host is x-chat's backend: it keeps conversations, runs the
// acp-hub sidecar that drives the agents, and tells the pages what happens
// through Push. The page reaches it through API, bound with mygo or served
// over HTTP (see Serve).
package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Options configure a Host.
type Options struct {
	DataDir  string
	CacheDir string
	Version  string
	Mode     string // desktop | web
	// Push delivers updates to every page.
	Push func(Push)
	// Desktop integrations; nil in web mode.
	PickFolder   func(ctx context.Context) (string, error)
	PickFile     func(ctx context.Context, title string, extensions []string) (string, error)
	SaveFile     func(ctx context.Context, title, suggestedName string, extensions []string) (string, error)
	Reveal       func(path string) error
	OpenExternal func(target string) error
	Notify       func(conversationID, title, subtitle, body string, sound bool) error
	// CheckUpdates opens the update window; nil in web mode.
	CheckUpdates func()
	// Detached native editor window hooks; nil in web mode.
	OpenEditorWindow     func() error
	CloseEditorWindow    func() error
	FocusMainWindow      func() error
	HasMainWindow        func() bool
	SetEditorAlwaysOnTop func(bool) error
	SetEditorDirty       func(bool) error
}

// Host owns the conversations and the sidecar.
type Host struct {
	opts        Options
	journal     *txJournal
	idempotency *idempotencyStore
	bootID      string
	store       *store
	spaces      *spaceStore

	envMu        sync.Mutex
	envLoaded    bool
	envFromLogin bool
	env          []string

	settingsMu sync.Mutex
	settings   Settings

	scMu        sync.Mutex
	sc          *sidecarProc
	presets     []preset
	nodeVersion string
	nodeErr     string

	// Successful model probes are shared briefly across clients, and concurrent
	// probes for the same agent/cwd collapse into one sidecar call.
	probeMu      sync.Mutex
	probeCache   map[probeCacheKey]probeCacheEntry
	probeFlights map[probeCacheKey]*probeFlight
	probeEpoch   map[probeCacheKey]uint64

	liveMu  sync.Mutex
	lives   map[string]*live
	sending map[string]bool

	// Btw (旁聊) threads live only in memory (see btw.go).
	btwMu       sync.Mutex
	btwByParent map[string]string

	spaceDeleteMu          sync.Mutex
	spaceMu                sync.Mutex
	spaceRuntimes          map[string]*spaceRuntime
	spaceWakeDebounce      time.Duration
	spaceBoardMu           sync.Mutex
	spaceBoardPushedHashes map[string]string
	spaceBoardRevisions    map[string]uint64
	spaceBoardSummaries    map[string]SpaceBoardSummary
	// Space bot invocations run in the background and touch the data dir
	// (bot files, transcripts). Tracking them lets tests drain the writes
	// before the temp dir is removed.
	spaceRunMu   sync.Mutex
	spaceRunWG   sync.WaitGroup
	spaceRunStop bool
	sweeperStop  chan struct{}
	sweeperDone  chan struct{}

	termMu sync.Mutex
	terms  map[string]*termSession

	worktreeMu sync.Mutex

	// Running agent installs, keyed by agent id, so the page can cancel one.
	installMu sync.Mutex
	installs  map[string]context.CancelFunc

	// Short-lived listening port cache for RuntimeOverview so 2s polling
	// does not invoke lsof/netstat on every tick.
	portCacheMu sync.Mutex
	portCacheAt time.Time
	portCache   map[int][]int

	// Conversation import/export files and background jobs. Initialized lazily
	// so tests that construct a Host literal still get a working temp area.
	transferOnce sync.Once
	transfer     *transferManager

	fileSrvMu      sync.Mutex
	fileSrv        *http.Server
	fileSrvBaseURL string
	fileSrvToken   string

	editorMu      sync.Mutex
	editorReady   bool
	editorSeq     int64
	editorPending []EditorOpenRequest

	botMu      sync.Mutex
	botRunning map[string]string
	botRuns    map[string]botRunState
	scheduler  *botScheduler

	localPush    func(Push)
	pushLog      *pushLog
	remote       *RemoteManager
	agentAccess  *AgentAccessManager
	agentGateway *AgentGateway
	taskStore    *TaskStore
	// Optional hook installed by TaskStore (PR 2) so API.Delete blocks deleting
	// a task conversation while its external task is non-terminal.
	isExternalTaskNonTerminal func(taskID string) bool
}

type pendingConversationSteer struct {
	blocks           []Block
	idempotencyKey   string
	forceAfterCancel bool
}

type live struct {
	state        LiveState
	turnUsage    Event
	acpSessionID string
	connecting   chan struct{}
	err          error
	pending      map[string]bool
	pendingReqs  map[string]Event
	pendingSteer *pendingConversationSteer
	// Incremented whenever agentEvents applies a config_update while connect is
	// still opening the session, so connect can keep the newer options instead
	// of overwriting them with the snapshot returned by open().
	configRev uint64
}

func sortedPendingEvents(m map[string]Event) []Event {
	if len(m) == 0 {
		return nil
	}
	out := make([]Event, 0, len(m))
	for _, ev := range m {
		if ev != nil {
			out = append(out, ev)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ti, _ := out[i]["t"].(int64)
		tj, _ := out[j]["t"].(int64)
		if ti != tj {
			return ti < tj
		}
		ri, _ := out[i]["requestId"].(string)
		rj, _ := out[j]["requestId"].(string)
		return ri < rj
	})
	return out
}

func (h *Host) listPendingPermissions() []PendingPermission {
	out := []PendingPermission{}

	type convPending struct {
		convID string
		reqs   []Event
	}
	var convItems []convPending
	h.liveMu.Lock()
	for id, l := range h.lives {
		if len(l.pendingReqs) == 0 {
			continue
		}
		convItems = append(convItems, convPending{
			convID: id,
			reqs:   sortedPendingEvents(l.pendingReqs),
		})
	}
	h.liveMu.Unlock()

	for _, item := range convItems {
		m, ok := h.store.meta(item.convID)
		if !ok {
			continue
		}
		if m.Ephemeral {
			continue
		}
		scope := "chat"
		if m.BotID != "" {
			scope = "bot"
		}
		for _, ev := range item.reqs {
			rid, _ := ev["requestId"].(string)
			if rid == "" {
				continue
			}
			out = append(out, PendingPermission{
				Scope:          scope,
				ConversationID: m.ID,
				BotID:          m.BotID,
				BotName:        m.BotName,
				Title:          m.Title,
				AgentID:        m.AgentID,
				AgentName:      m.AgentName,
				RequestID:      rid,
				Event:          ev,
			})
		}
	}

	if h.spaces != nil {
		type spacePending struct {
			spaceID   string
			sessionID string
			botID     string
			reqs      []Event
		}
		var spItems []spacePending
		h.spaceMu.Lock()
		for runKey, rt := range h.spaceRuntimes {
			if rt == nil || rt.closing {
				continue
			}
			spaceID, sessionID := splitSpaceRunKey(runKey)
			for botID, sess := range rt.sessions {
				if sess == nil || len(sess.pendingReqs) == 0 {
					continue
				}
				spItems = append(spItems, spacePending{
					spaceID:   spaceID,
					sessionID: sessionID,
					botID:     botID,
					reqs:      sortedPendingEvents(sess.pendingReqs),
				})
			}
		}
		h.spaceMu.Unlock()

		for _, item := range spItems {
			sp, ok := h.spaces.get(item.spaceID)
			if !ok {
				continue
			}
			roleID, _ := splitSpaceWorkerID(item.botID)
			botName := item.botID
			agentID := ""
			agentName := ""
			if item.botID == spaceLeaderBotID {
				botName = sp.LeaderName
				if botName == "" {
					botName = "超管"
				}
				agentID = sp.LeaderAgentID
			} else if b, bok := h.botByID(roleID); bok {
				botName = h.botDisplayName(item.botID)
				agentID = effectiveSpaceMemberAgentID(sp, b)
			}
			if a, aok := h.agent(agentID); aok {
				agentName = a.Name
			}
			title := sp.Name
			for _, sess := range sp.Sessions {
				if sess.ID == item.sessionID && sess.Name != "" {
					title = sp.Name + " · " + sess.Name
					break
				}
			}
			for _, ev := range item.reqs {
				rid, _ := ev["requestId"].(string)
				if rid == "" {
					continue
				}
				out = append(out, PendingPermission{
					Scope:     "space",
					SpaceID:   item.spaceID,
					SessionID: item.sessionID,
					BotID:     roleID,
					WorkerID:  spaceWorkerField(item.botID),
					BotName:   botName,
					Title:     title,
					AgentID:   agentID,
					AgentName: agentName,
					RequestID: rid,
					Event:     ev,
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		ti, _ := out[i].Event["t"].(int64)
		tj, _ := out[j].Event["t"].(int64)
		if ti != tj {
			return ti > tj
		}
		return out[i].RequestID < out[j].RequestID
	})
	return out
}

// New opens the data directory and prepares the host. Agents start lazily.
func New(opts Options) (*Host, error) {
	if opts.Push == nil {
		opts.Push = func(Push) {}
	}
	localPush := opts.Push
	journal, journalReport, err := openTxJournal(opts.DataDir)
	if err != nil {
		return nil, err
	}
	if journalReport.ReplayedTransactions > 0 || journalReport.RolledBackTransactions > 0 {
		logf("事务日志恢复完成: replayed=%d rolledBack=%d", journalReport.ReplayedTransactions, journalReport.RolledBackTransactions)
	}
	st, err := openStoreWithJournal(opts.DataDir, journal)
	if err != nil {
		return nil, err
	}
	spSt, err := openSpaceStoreWithJournal(opts.DataDir, journal)
	if err != nil {
		return nil, err
	}
	if report := verifyStorageConsistency(st, spSt); report.ClampedMemberCursors > 0 || len(report.Warnings) > 0 {
		logf("存储一致性校验: clamped=%d warnings=%d", report.ClampedMemberCursors, len(report.Warnings))
	}
	schedSt, err := openScheduleStore(opts.DataDir)
	if err != nil {
		return nil, err
	}
	settings, settingsHealed := loadSettingsWithHealed(opts.DataDir)
	if settingsHealed {
		_ = saveSettings(opts.DataDir, settings)
	}
	h := &Host{
		opts:              opts,
		journal:           journal,
		idempotency:       openIdempotencyStore(opts.DataDir, journal),
		bootID:            newID(),
		localPush:         localPush,
		pushLog:           newPushLog(defaultPushReplayCapacity),
		store:             st,
		spaces:            spSt,
		settings:          settings,
		lives:             map[string]*live{},
		spaceRuntimes:     map[string]*spaceRuntime{},
		spaceWakeDebounce: defaultSpaceWakeDebounce,
		terms:             map[string]*termSession{},
		installs:          map[string]context.CancelFunc{},
		botRunning:        map[string]string{},
		botRuns:           map[string]botRunState{},
	}
	h.remote = newRemoteManager(h)
	h.agentAccess = newAgentAccessManager(h)
	h.agentGateway = newAgentGateway(h)
	h.taskStore = newTaskStore(h)
	h.scheduler = newBotScheduler(h, schedSt)
	h.transfer = newTransferManager(h)
	h.opts.Push = func(p Push) {
		p = h.pushLog.record(p)
		localPush(p)
		if h.remote != nil {
			h.remote.Push(p)
		}
	}
	if h.settings.Remote.Enabled {
		h.remote.ApplySettings(h.settings.Remote)
	}
	h.scheduler.Start()
	h.startSpaceSweeper()
	// Resolve the login environment and warm the sidecar up in the
	// background, so the first conversation doesn't wait for either.
	go func() {
		_, _ = h.sidecar()
	}()
	return h, nil
}

// Remote returns the host's zero-server E2EE remote control manager.
func (h *Host) Remote() *RemoteManager { return h.remote }

// AgentAccess returns the host's external Agent policy and credential manager.
func (h *Host) AgentAccess() *AgentAccessManager { return h.agentAccess }

// AgentGateway returns the host's external Agent RPC gateway.
func (h *Host) AgentGateway() *AgentGateway { return h.agentGateway }

// TaskStore returns the host's external Agent task store.
func (h *Host) TaskStore() *TaskStore { return h.taskStore }

func (h *Host) resolveConnectCwd(m Meta) (string, error) {
	cwd, _, err := h.resolveConnectCwdDetail(m)
	return cwd, err
}

func (h *Host) resolveConnectCwdDetail(m Meta) (cwd string, fallback bool, err error) {
	sessionCwd, err := canonicalDir(m.Cwd)
	if err != nil {
		return "", false, err
	}
	if sessionCwd == "" || !isDir(sessionCwd) {
		if m.TaskID != "" {
			return "", false, fmt.Errorf("外部任务工作目录不存在或不可访问：%s", m.Cwd)
		}
		return h.scratchDir(), true, nil
	}
	return sessionCwd, false, nil
}

// guardExternalTaskConversation blocks non-gateway mutation APIs on conversations
// created by the external Agent gateway (RFC 0003 Section 5.2).
func (h *Host) guardExternalTaskConversation(id, action string) error {
	m, ok := h.store.meta(id)
	if !ok || m.TaskID == "" {
		return nil
	}
	return fmt.Errorf("该会话由外部 Agent 任务（%s）管理，不允许执行 %s 操作", m.TaskID, action)
}

// guardExternalTaskDelete blocks deleting an external task conversation while
// its task is still non-terminal (queued / running / waiting_permission).
func (h *Host) guardExternalTaskDelete(id string) error {
	m, ok := h.store.meta(id)
	if !ok || m.TaskID == "" {
		return nil
	}
	if h.isExternalTaskNonTerminal != nil && h.isExternalTaskNonTerminal(m.TaskID) {
		return fmt.Errorf("外部 Agent 任务（%s）尚未结束，请先取消任务后再删除会话", m.TaskID)
	}
	st := h.liveState(id)
	if st.Status == "running" || st.Status == "connecting" || len(st.PendingRequests) > 0 {
		return fmt.Errorf("外部 Agent 任务（%s）仍在运行或等待审批，请先取消任务后再删除会话", m.TaskID)
	}
	return nil
}

// ConfigureRemote mutates Settings.Remote, persists settings.json, and applies
// the updated E2EE remote bridge configuration immediately.
func (h *Host) ConfigureRemote(fn func(*RemoteSettings)) (RemoteStatus, error) {
	if fn != nil {
		h.settingsMu.Lock()
		s := h.settings
		fn(&s.Remote)
		h.settings = s
		h.settingsMu.Unlock()
		if err := saveSettings(h.opts.DataDir, s); err != nil {
			return RemoteStatus{}, err
		}
		if h.remote != nil {
			h.remote.ApplySettings(s.Remote)
		}
		if h.opts.Push != nil {
			h.opts.Push(Push{Kind: "settings", Settings: &s})
		}
	}
	if h.remote == nil {
		return RemoteStatus{}, nil
	}
	return h.remote.Status(), nil
}

func (h *Host) transferManager() *transferManager {
	h.transferOnce.Do(func() {
		if h.transfer == nil {
			h.transfer = newTransferManager(h)
		}
	})
	return h.transfer
}

func (h *Host) emitLocalPush(p Push) {
	if h.localPush != nil {
		h.localPush(p)
	}
}

// Close stops the agents, terminals and writes everything pending to disk.
func (h *Host) Close() {
	h.stopSpaceSweeper()
	h.persistAllSpaceRuntimes()
	h.spaceMu.Lock()
	for _, rt := range h.spaceRuntimes {
		if rt != nil {
			rt.closing = true
			h.cancelPendingWakesLocked(rt)
		}
	}
	h.spaceMu.Unlock()
	if h.scheduler != nil {
		h.scheduler.Stop()
	}
	if h.agentAccess != nil {
		h.agentAccess.Close()
	}
	if h.remote != nil {
		h.remote.Close()
	}
	h.cancelAllInstalls()
	h.closeFileServer()
	h.closeAllTerms()
	h.scMu.Lock()
	sc := h.sc
	h.sc = nil
	h.scMu.Unlock()
	if sc != nil {
		sc.stop()
	}
	h.stopSpaceRuns()
	if h.transfer != nil {
		h.transfer.close()
	}
	h.store.flush()
	if h.spaces != nil {
		h.spaces.flush()
		h.spaces.closeAllRepos()
	}
}

func (h *Host) environ() []string {
	h.envMu.Lock()
	defer h.envMu.Unlock()
	if !h.envLoaded {
		h.env = loginEnv()
		h.envLoaded = true
		h.envFromLogin = true
	}
	return h.env
}

func (h *Host) refreshEnv() {
	env := loginEnv()
	h.envMu.Lock()
	h.env = env
	h.envLoaded = true
	h.envFromLogin = true
	h.envMu.Unlock()
}

func (h *Host) refreshEnvIfLoaded() {
	h.envMu.Lock()
	fromLogin := h.envFromLogin
	h.envMu.Unlock()
	if fromLogin {
		h.refreshEnv()
	}
}

func (h *Host) getSettings() Settings {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	return h.settings
}

// Settings returns a copy of the current settings.
func (h *Host) Settings() Settings { return h.getSettings() }

// ------------------------------------------------------------ the sidecar

func (h *Host) nodePath() (string, error) {
	if p := h.getSettings().NodePath; p != "" {
		if lookPath(h.environ(), p) == "" {
			return "", fmt.Errorf("设置里的 node 路径不存在：%s", p)
		}
		return p, nil
	}
	if p := lookPath(h.environ(), "node"); p != "" {
		return p, nil
	}
	return "", errors.New("没有找到 Node.js（需要 22 或更高版本）。安装后重启 Vane，或在设置里指定 node 路径")
}

func (h *Host) sidecar() (*sidecarProc, error) {
	h.scMu.Lock()
	defer h.scMu.Unlock()
	if h.sc != nil && h.sc.alive() {
		return h.sc, nil
	}
	node, err := h.nodePath()
	if err != nil {
		h.nodeErr = err.Error()
		return nil, err
	}
	verCmd := execCmd(node, "--version")
	verCmd.Env = h.environ()
	hideWindow(verCmd)
	if out, err := verCmd.Output(); err == nil {
		h.nodeVersion = strings.TrimSpace(string(out))
	}
	script, err := sidecarScript(h.opts.CacheDir)
	if err != nil {
		h.nodeErr = err.Error()
		return nil, err
	}
	sidecarEnv := append([]string(nil), h.environ()...)
	if h.opts.CacheDir != "" {
		sidecarEnv = append(sidecarEnv, "XCHAT_ACP_CACHE_DIR="+filepath.Join(h.opts.CacheDir, "acp-bridges"))
	}
	sc, err := startSidecar(node, script, sidecarEnv, h.onNotify, h.onSidecarCall)
	if err != nil {
		h.nodeErr = err.Error()
		return nil, err
	}
	var presets []preset
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sc.call(ctx, "catalog", nil, &presets); err != nil {
		sc.stop()
		h.nodeErr = err.Error()
		return nil, err
	}
	h.sc, h.presets, h.nodeErr = sc, presets, ""
	go func() {
		<-sc.dead
		h.sidecarDied(sc)
	}()
	return sc, nil
}

// sidecarDied ends every session of a sidecar that exited.
func (h *Host) sidecarDied(sc *sidecarProc) {
	h.scMu.Lock()
	if h.sc == sc {
		h.sc = nil
	}
	h.scMu.Unlock()
	h.liveMu.Lock()
	ids := make([]string, 0, len(h.lives))
	for id := range h.lives {
		ids = append(ids, id)
	}
	h.liveMu.Unlock()
	for _, id := range ids {
		h.sessionClosed(id, "agent 宿主进程退出了")
	}
	h.closeAllSpaceSessions("agent 宿主进程退出了")
}

func (h *Host) onNotify(method string, params json.RawMessage) {
	switch method {
	case "events":
		var p struct {
			Key    string  `json:"key"`
			Events []Event `json:"events"`
		}
		if json.Unmarshal(params, &p) == nil {
			if spaceID, sessionID, botID, ok := parseSpaceSessionKey(p.Key); ok {
				h.spaceAgentEvents(spaceID, sessionID, botID, p.Events)
			} else {
				h.agentEvents(p.Key, p.Events)
			}
		}
	case "closed":
		var p struct {
			Key   string `json:"key"`
			Error string `json:"error"`
		}
		if json.Unmarshal(params, &p) == nil {
			if spaceID, sessionID, botID, ok := parseSpaceSessionKey(p.Key); ok {
				h.spaceSessionClosed(spaceID, sessionID, botID, p.Error)
			} else {
				h.sessionClosed(p.Key, p.Error)
			}
		}
	}
}

// ---------------------------------------------------------------- agents

func (h *Host) agents() []AgentInfo {
	h.scMu.Lock()
	presets := h.presets
	h.scMu.Unlock()
	if presets == nil {
		if _, err := h.sidecar(); err == nil {
			h.scMu.Lock()
			presets = h.presets
			h.scMu.Unlock()
		}
	}
	s := h.getSettings()
	env := h.environ()
	out := []AgentInfo{}
	for _, p := range presets {
		a := AgentInfo{
			ID: p.ID, Name: p.Name, Description: p.Description, Command: p.Command, Args: p.Args,
			Homepage: p.Homepage, Probe: p.Probe, LoginCommand: p.LoginCommand,
		}
		if o, ok := s.Agents[p.ID]; ok {
			a.Disabled = o.Disabled
			if o.Command != "" {
				if rest, ok := strings.CutPrefix(a.LoginCommand, p.Command+" "); ok {
					command := o.Command
					if strings.ContainsAny(command, " \t") {
						command = `"` + command + `"`
					}
					a.LoginCommand = command + " " + rest
				}
				a.Command, a.Args, a.Probe = o.Command, o.Args, o.Command
			}
			a.Env = o.Env
		}
		a.Resolved = lookPath(env, a.Probe)
		a.Available = a.Resolved != "" && lookPath(env, a.Command) != ""
		out = append(out, a)
	}
	for _, c := range s.CustomAgents {
		a := AgentInfo{ID: c.ID, Name: c.Name, Description: strings.TrimSpace(c.Command + " " + strings.Join(c.Args, " ")), Command: c.Command, Args: c.Args, Env: c.Env, Probe: c.Command, Custom: true}
		a.Resolved = lookPath(env, c.Command)
		a.Available = a.Resolved != ""
		out = append(out, a)
	}
	return out
}

// normalizeCodeBuddyRegionValue maps common CodeBuddy site/endpoint values to
// CODEBUDDY_INTERNET_ENVIRONMENT ("internal" for China site, "" for international).
func normalizeCodeBuddyRegionValue(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	switch {
	case s == "internal" || s == "cn" || s == "china" || strings.Contains(s, "copilot.tencent.com") || strings.Contains(s, "codebuddy.cn"):
		return "internal", true
	case s == "international" || s == "intl" || s == "global" || strings.Contains(s, "codebuddy.ai"):
		return "", true
	default:
		return "", false
	}
}

// detectCodeBuddySettingsRegion inspects $CODEBUDDY_CONFIG_DIR/settings.json
// (or ~/.codebuddy/settings.json) for a configured site/region when the login
// shell does not explicitly set CODEBUDDY_INTERNET_ENVIRONMENT.
func detectCodeBuddySettingsRegion(env []string) (string, bool) {
	cfgDir := ""
	home := ""
	userProfile := ""
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch {
		case strings.EqualFold(k, "CODEBUDDY_CONFIG_DIR"):
			cfgDir = strings.TrimSpace(v)
		case strings.EqualFold(k, "HOME"):
			home = strings.TrimSpace(v)
		case strings.EqualFold(k, "USERPROFILE"):
			userProfile = strings.TrimSpace(v)
		}
	}
	if home == "" {
		home = userProfile
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if cfgDir != "" {
		if cfgDir == "~" && home != "" {
			cfgDir = home
		} else if (strings.HasPrefix(cfgDir, "~/") || strings.HasPrefix(cfgDir, `~\`)) && home != "" {
			cfgDir = filepath.Join(home, cfgDir[2:])
		}
	} else {
		if home == "" {
			return "", false
		}
		cfgDir = filepath.Join(home, ".codebuddy")
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, "settings.json"))
	if err != nil || len(data) == 0 {
		return "", false
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", false
	}
	if envMap, ok := parsed["env"].(map[string]any); ok {
		if raw, ok := envMap["CODEBUDDY_INTERNET_ENVIRONMENT"].(string); ok {
			if region, matched := normalizeCodeBuddyRegionValue(raw); matched {
				return region, true
			}
		}
	}
	for _, key := range []string{"internetEnvironment", "region", "site", "endpoint", "baseUrl", "apiUrl"} {
		if raw, ok := parsed[key].(string); ok {
			if region, matched := normalizeCodeBuddyRegionValue(raw); matched {
				return region, true
			}
		}
	}
	return "", false
}

// effectiveAgentEnv builds the per-agent environment overrides sent to the
// sidecar. For CodeBuddy, shell-level CODEBUDDY_* variables are mirrored from
// the current host environment (with fallback to ~/.codebuddy/settings.json)
// so x-chat matches the user's terminal CLI; explicit settings overrides
// (Auto / China "internal" / International "") always take precedence.
func (h *Host) effectiveAgentEnv(a AgentInfo) map[string]string {
	var out map[string]string
	if a.ID == "codebuddy" {
		env := h.environ()
		hasShellRegion := false
		for _, kv := range env {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || !strings.HasPrefix(strings.ToUpper(k), "CODEBUDDY_") {
				continue
			}
			if strings.EqualFold(k, "CODEBUDDY_INTERNET_ENVIRONMENT") {
				hasShellRegion = true
				k = "CODEBUDDY_INTERNET_ENVIRONMENT"
			}
			if out == nil {
				out = map[string]string{}
			}
			out[k] = v
		}
		// When shell has no explicit CODEBUDDY_INTERNET_ENVIRONMENT, check
		// ~/.codebuddy/settings.json before falling back to unset ("" -> sidecar unsets).
		if !hasShellRegion {
			if out == nil {
				out = map[string]string{}
			}
			if region, ok := detectCodeBuddySettingsRegion(env); ok {
				out["CODEBUDDY_INTERNET_ENVIRONMENT"] = region
			} else {
				out["CODEBUDDY_INTERNET_ENVIRONMENT"] = ""
			}
		}
	}
	if len(a.Env) > 0 {
		if out == nil {
			out = make(map[string]string, len(a.Env))
		}
		for k, v := range a.Env {
			out[k] = v
		}
	}
	return out
}

// recycleAgentSessions closes idle/ready live sessions for any agent whose
// launch command, args, or environment changed so the next turn connects with
// a fresh sidecar process.
func (h *Host) recycleAgentSessions(changed map[string]bool) {
	if len(changed) == 0 {
		return
	}
	h.liveMu.Lock()
	var closeIDs []string
	var ephemeralIDs []string
	for id, l := range h.lives {
		if l == nil || l.state.Status == "running" || l.connecting != nil {
			continue
		}
		if h.store != nil {
			if m, ok := h.store.meta(id); ok && changed[m.AgentID] {
				closeIDs = append(closeIDs, id)
				if m.Ephemeral {
					ephemeralIDs = append(ephemeralIDs, id)
				}
				delete(h.lives, id)
			}
		}
	}
	h.liveMu.Unlock()
	if len(closeIDs) > 0 {
		h.scMu.Lock()
		sc := h.sc
		h.scMu.Unlock()
		for _, id := range closeIDs {
			if sc != nil && sc.alive() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = sc.call(ctx, "close", map[string]any{"key": id}, nil)
				cancel()
			}
			h.pushLive(id)
		}
		// Closing a btw session tears down (and deletes) the agent's forked
		// session on disk, so drop the stale AcpSessionID; the next turn will
		// re-fork cleanly from the parent under the updated agent settings.
		for _, id := range ephemeralIDs {
			if updated, ok := h.store.update(id, func(mm *Meta) { mm.AcpSessionID = "" }); ok {
				h.pushMeta(updated)
			}
		}
	}
	if h.spaces != nil {
		bots := map[string]Bot{}
		for _, b := range h.getSettings().Bots {
			bots[b.ID] = b
		}
		for _, sp := range h.spaces.list() {
			for _, bid := range sp.MemberBotIDs {
				b, ok := bots[bid]
				if !ok {
					continue
				}
				if changed[effectiveSpaceMemberAgentID(sp, b)] {
					h.closeSpaceBotAllSessions(sp.ID, bid)
				}
			}
		}
	}
}

func (h *Host) agent(id string) (AgentInfo, bool) {
	for _, a := range h.agents() {
		if a.ID == id {
			return a, true
		}
	}
	return AgentInfo{}, false
}

// ---------------------------------------------------------- conversations

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return time.Now().Format("060102") + "-" + hex.EncodeToString(b)
}

func now() int64 { return time.Now().UnixMilli() }

func (h *Host) liveState(id string) LiveState {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	if l, ok := h.lives[id]; ok {
		return l.state
	}
	return LiveState{Status: "idle", ConfigOptions: []any{}, Commands: []Command{}}
}

func (h *Host) pushMeta(m Meta) {
	h.liveMu.Lock()
	if l, ok := h.lives[m.ID]; ok {
		m.Status = l.state.Status
		m.Pending = len(l.pending)
	} else {
		m.Status = "idle"
	}
	h.liveMu.Unlock()
	h.opts.Push(Push{Kind: "meta", ConversationID: m.ID, Meta: &m})
}

func (h *Host) pushLive(id string) {
	st := h.liveState(id)
	h.opts.Push(Push{Kind: "live", ConversationID: id, Live: &st})
	if m, ok := h.store.meta(id); ok {
		h.pushMeta(m)
	}
}

func (h *Host) emit(id string, events ...Event) {
	if revision := h.store.append(id, events...); revision != 0 {
		h.opts.Push(Push{Kind: "events", ConversationID: id, Events: events, Epoch: h.store.epoch, Revision: revision})
	}
}

func internalScratchDir(dataDir string) string {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return ""
	}
	dir := filepath.Join(dataDir, "scratch")
	if canon, err := canonicalDir(dir); err == nil && canon != "" {
		return canon
	}
	return filepath.Clean(dir)
}

func isInternalScratchDir(dataDir, dir string) bool {
	scratch := internalScratchDir(dataDir)
	if scratch == "" {
		return false
	}
	normScratch := normalizeRecentDir(scratch)
	if normScratch == "" {
		return false
	}
	same := func(candidate string) bool {
		norm := normalizeRecentDir(candidate)
		if norm == "" {
			return false
		}
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			return strings.EqualFold(norm, normScratch)
		}
		return norm == normScratch
	}
	if same(dir) {
		return true
	}
	if canon, err := canonicalDir(dir); err == nil && canon != "" && same(canon) {
		return true
	}
	return false
}

func containsScratchDir(dataDir string, dirs []string) bool {
	if len(dirs) == 0 || strings.TrimSpace(dataDir) == "" {
		return false
	}
	for _, d := range dirs {
		if isInternalScratchDir(dataDir, d) {
			return true
		}
	}
	return false
}

func filterOutScratchDirs(dataDir string, dirs []string) []string {
	if len(dirs) == 0 || strings.TrimSpace(dataDir) == "" {
		return dirs
	}
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if isInternalScratchDir(dataDir, d) {
			continue
		}
		out = append(out, d)
	}
	return out
}

func (h *Host) isScratchDir(dir string) bool {
	return isInternalScratchDir(h.opts.DataDir, dir)
}

func (h *Host) scratchDir() string {
	if h.opts.DataDir != "" {
		dir := filepath.Join(h.opts.DataDir, "scratch")
		if err := os.MkdirAll(dir, 0o755); err == nil {
			return dir
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return os.TempDir()
}

func (h *Host) create(agentID, cwd string) (Meta, error) {
	return h.createOpts(agentID, cwd, true, nil)
}

func (h *Host) createOpts(agentID, cwd string, remember bool, mutate func(*Meta)) (Meta, error) {
	a, ok := h.agent(agentID)
	if !ok {
		return Meta{}, fmt.Errorf("未知的 agent：%s", agentID)
	}
	cwd, err := canonicalDir(cwd)
	if err != nil {
		return Meta{}, err
	}
	if h.isScratchDir(cwd) {
		cwd = ""
	}
	if cwd != "" {
		if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
			return Meta{}, fmt.Errorf("工作目录不存在：%s", cwd)
		}
	}
	t := now()
	m := Meta{ID: newID(), Title: "新对话", AgentID: a.ID, AgentName: a.Name, Cwd: cwd, CreatedAt: t, UpdatedAt: t, Status: "idle"}
	if mutate != nil {
		mutate(&m)
	}
	h.applyChatModelDefault(&m)
	h.store.create(m)
	if remember {
		h.rememberDir(cwd, a.ID)
	}
	h.pushMeta(m)
	return m, nil
}

func (h *Host) applyChatModelDefault(m *Meta) {
	if m.BotID != "" || m.ModelValue != "" {
		return
	}
	if pref := h.getSettings().ChatModels[m.AgentID]; pref.Value != "" {
		m.ModelConfigID = pref.ConfigID
		m.ModelValue = pref.Value
	}
}

func (h *Host) rememberDir(dir, agentID string) {
	h.settingsMu.Lock()
	s := h.settings
	if dir != "" && !h.isScratchDir(dir) {
		s.RecentDirs = prependRecentDir(s.RecentDirs, dir)
	}
	s.DefaultAgent = agentID
	h.settings = s
	h.settingsMu.Unlock()
	_ = saveSettings(h.opts.DataDir, s)
	h.opts.Push(Push{Kind: "settings", Settings: &s})
}

func (h *Host) rememberRecentDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" || h.isScratchDir(dir) {
		return
	}
	h.settingsMu.Lock()
	s := h.settings
	s.RecentDirs = prependRecentDir(s.RecentDirs, dir)
	h.settings = s
	h.settingsMu.Unlock()
	_ = saveSettings(h.opts.DataDir, s)
	h.opts.Push(Push{Kind: "settings", Settings: &s})
}

// maxRecentDirs bounds the remembered project list. The page keeps the
// projects the user added here, so a conversation start must not drop them.
const maxRecentDirs = 32

var driveRootRe = regexp.MustCompile(`^[a-zA-Z]:/?$`)

func normalizeRecentDir(dir string) string {
	dir = strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	if dir == "" {
		return ""
	}
	if dir == "/" || driveRootRe.MatchString(dir) {
		return strings.TrimSuffix(dir, "/") + "/"
	}
	return strings.TrimRight(dir, "/")
}

func normalizeRecentDirs(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = normalizeRecentDir(d)
		if d == "" {
			continue
		}
		seen := false
		for _, kept := range out {
			if kept == d {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, d)
		}
	}
	if len(out) > maxRecentDirs {
		out = out[:maxRecentDirs]
	}
	return out
}

func prependRecentDir(existing []string, dir string) []string {
	return normalizeRecentDirs(append([]string{dir}, existing...))
}

// maxProjectOrder bounds the manual project folder order. Only folders that
// still have chats show up in the sidebar, so the cap can be generous.
const maxProjectOrder = 200

func normalizeProjectOrder(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = normalizeRecentDir(d)
		if d == "" {
			continue
		}
		seen := false
		for _, kept := range out {
			if kept == d {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, d)
		}
	}
	if len(out) > maxProjectOrder {
		out = out[:maxProjectOrder]
	}
	return out
}

// connect makes sure the conversation has a live agent session.
func (h *Host) connect(ctx context.Context, id string) (LiveState, error) {
	m, ok := h.store.meta(id)
	if !ok {
		return LiveState{}, errors.New("对话不存在")
	}
	h.liveMu.Lock()
	if l, ok := h.lives[id]; ok {
		if l.connecting != nil {
			ch := l.connecting
			h.liveMu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return LiveState{}, ctx.Err()
			}
			h.liveMu.Lock()
			l = h.lives[id]
			if l == nil {
				h.liveMu.Unlock()
				return LiveState{}, errors.New("连接已断开")
			}
			st, err := l.state, l.err
			h.liveMu.Unlock()
			return st, err
		}
		if l.state.Status == "ready" || l.state.Status == "running" {
			st := l.state
			h.liveMu.Unlock()
			return st, nil
		}
	}
	l := &live{
		state:      LiveState{Status: "connecting", ConfigOptions: []any{}, Commands: []Command{}},
		connecting: make(chan struct{}),
		pending:    map[string]bool{},
	}
	h.lives[id] = l
	configRev := l.configRev
	h.liveMu.Unlock()
	h.pushLive(id)

	st, acpSessionID, err := h.open(ctx, m)

	h.liveMu.Lock()
	if err != nil {
		l.state = LiveState{Status: "error", Error: err.Error(), ConfigOptions: []any{}, Commands: []Command{}}
		l.err = err
	} else {
		// Preserve session updates (notably available_commands_update / usage /
		// config_options) pushed by the agent while h.open() was still
		// completing (e.g. setConfig restoring model or thought level).
		if l.configRev != configRev && len(l.state.ConfigOptions) > 0 {
			st.ConfigOptions = l.state.ConfigOptions
		}
		if len(st.Commands) == 0 && len(l.state.Commands) > 0 {
			st.Commands = l.state.Commands
		}
		if st.Usage == nil && l.state.Usage != nil {
			st.Usage = l.state.Usage
		}
		l.state = st
		l.acpSessionID = acpSessionID
	}
	close(l.connecting)
	l.connecting = nil
	if err != nil {
		// Keep the error visible until the next attempt; the next connect retries.
		h.lives[id] = l
	}
	h.liveMu.Unlock()
	h.pushLive(id)
	return st, err
}

func (h *Host) open(ctx context.Context, m Meta) (LiveState, string, error) {
	if m.AgentID == "codebuddy" && m.AcpSessionID == "" {
		h.refreshEnvIfLoaded()
	}
	a, ok := h.agent(m.AgentID)
	if !ok {
		return LiveState{}, "", fmt.Errorf("agent %s 不存在或已被移除", m.AgentID)
	}
	if !a.Available {
		return LiveState{}, "", fmt.Errorf("没有找到 %s 的命令行（%s）。安装并登录后再试", a.Name, a.Probe)
	}
	sc, err := h.sidecar()
	if err != nil {
		return LiveState{}, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var res struct {
		AcpSessionID  string        `json:"acpSessionId"`
		Resumed       bool          `json:"resumed"`
		AgentInfo     *AgentVersion `json:"agentInfo"`
		Capabilities  Capabilities  `json:"capabilities"`
		Modes         *Modes        `json:"modes"`
		ConfigOptions []any         `json:"configOptions"`
	}
	sessionCwd, usedFallback, err := h.resolveConnectCwdDetail(m)
	if err != nil {
		return LiveState{}, "", err
	}
	if !usedFallback && m.Cwd != "" && sessionCwd != m.Cwd && !h.isScratchDir(sessionCwd) {
		// Heal a cwd persisted in a non-absolute form (a drive-relative
		// "D:dev\work" from an older build, say): agents reject it.
		// Never persist a scratch fallback into Meta.Cwd.
		h.store.update(m.ID, func(mm *Meta) { mm.Cwd = sessionCwd })
	}
	params := map[string]any{
		"key":       m.ID,
		"agent":     map[string]any{"id": a.ID, "command": a.Command, "args": a.Args, "env": h.effectiveAgentEnv(a)},
		"cwd":       sessionCwd,
		"autoAllow": h.effectiveAutoAllow(m),
	}
	if m.TaskID != "" {
		params["externalTask"] = true
	}
	if m.Ephemeral {
		// A btw session must not run tools: Claude disables its built-ins via
		// _meta (in the sidecar), and every agent also auto-rejects permission
		// requests instead of waiting for (or silently allowing) one.
		params["autoDeny"] = true
		params["btw"] = true
		// Always pass forkFrom when the parent has a persisted ACP session:
		// on first connect it creates the fork, and on reconnect after an
		// unexpected teardown it lets the sidecar re-fork instead of falling
		// back to an empty context-less session.
		parentID := m.BtwParentID
		source := ""
		if parentID != "" {
			source = h.btwForkSource(parentID)
		}
		if m.AcpSessionID == "" && source == "" {
			return LiveState{}, "", errors.New("当前对话还没有可 fork 的会话")
		}
		if source != "" {
			params["forkFrom"] = source
		}
	}
	if m.AcpSessionID != "" {
		params["resumeId"] = m.AcpSessionID
	}
	if err := sc.call(ctx, "open", params, &res); err != nil {
		return LiveState{}, "", friendlyError(a, err)
	}
	if res.ConfigOptions == nil {
		res.ConfigOptions = []any{}
	}
	// A fresh (or re-created) ACP session starts with the agent's default
	// model, and not every agent restores config options on session/load.
	// Re-apply the model the user picked for this conversation.
	if m.ModelValue != "" {
		if modelCfgID := resolveModelConfigID(res.ConfigOptions, m.ModelConfigID); modelCfgID != "" {
			// The agent may already be on this model even though its ACP option
			// list omits it (Command Code reports a current free model that its
			// embedded table lacks). Re-applying it would be rejected as an
			// unknown model, so treat the current value as already applied.
			if currentConfigOptionValue(modelCfgID, res.ConfigOptions) != m.ModelValue {
				var applied struct {
					ConfigOptions []any `json:"configOptions"`
				}
				if err := sc.call(ctx, "setConfig", map[string]any{
					"key": m.ID, "configId": modelCfgID, "value": m.ModelValue,
				}, &applied); err != nil {
					logf("restore model for %s: %v", m.ID, err)
					h.emit(m.ID, Event{"type": "notice", "level": "warn", "text": fmt.Sprintf("无法应用所选模型 %s，请检查 Agent 的模型配置：%v", m.ModelValue, err), "t": now()})
				} else if len(applied.ConfigOptions) > 0 {
					res.ConfigOptions = applied.ConfigOptions
				} else {
					for _, raw := range res.ConfigOptions {
						if opt, ok := raw.(map[string]any); ok && opt["id"] == modelCfgID {
							opt["currentValue"] = m.ModelValue
							break
						}
					}
				}
			}
		}
	}
	if m.ThoughtValue != "" {
		if thoughtCfgID := resolveThoughtConfigID(res.ConfigOptions, m.ThoughtConfigID); thoughtCfgID != "" {
			var applied struct {
				ConfigOptions []any `json:"configOptions"`
			}
			if err := sc.call(ctx, "setConfig", map[string]any{
				"key": m.ID, "configId": thoughtCfgID, "value": m.ThoughtValue,
			}, &applied); err != nil {
				logf("restore thought level for %s: %v", m.ID, err)
			} else if len(applied.ConfigOptions) > 0 {
				res.ConfigOptions = applied.ConfigOptions
			} else {
				for _, raw := range res.ConfigOptions {
					if opt, ok := raw.(map[string]any); ok && opt["id"] == thoughtCfgID {
						opt["currentValue"] = m.ThoughtValue
						break
					}
				}
			}
		}
	}
	hadHistory := m.AcpSessionID != ""
	// Only persist AcpSessionID when resuming an existing session; fresh
	// sessions are persisted on the first sent prompt (Codex only writes a
	// thread to disk once a message is sent, so saving an empty session ID
	// causes session/load to fail on the next restart).
	if res.Resumed {
		h.store.update(m.ID, func(mm *Meta) { mm.AcpSessionID = res.AcpSessionID })
	} else if hadHistory {
		h.store.update(m.ID, func(mm *Meta) { mm.AcpSessionID = "" })
		noticeText := a.Name + " 无法恢复之前的上下文，接下来是一个新的会话"
		if h.shouldEmitResetNotice(m.ID, noticeText) {
			h.emit(m.ID, Event{"type": "notice", "level": "info", "text": noticeText, "t": now()})
		}
	}
	return LiveState{
		Status:        "ready",
		AgentInfo:     res.AgentInfo,
		Capabilities:  res.Capabilities,
		Modes:         res.Modes,
		ConfigOptions: res.ConfigOptions,
		Commands:      []Command{},
		Resumed:       res.Resumed,
	}, res.AcpSessionID, nil
}

// shouldEmitResetNotice returns true only if the conversation had at least one
// user message since the last identical reset notice, preventing duplicate
// notices when re-clicking an idle conversation that cannot resume sessions.
func (h *Host) shouldEmitResetNotice(id, text string) bool {
	events := h.store.transcript(id)
	hasActivity := false
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		t, _ := e["type"].(string)
		if t == "notice" {
			if msg, _ := e["text"].(string); msg == text {
				return hasActivity
			}
			continue
		}
		if t == "user_message" || t == "message_delta" || t == "tool_call" {
			hasActivity = true
		}
	}
	return hasActivity
}

const probeCacheTTL = 10 * time.Minute

type probeCacheKey struct {
	agentID string
	cwd     string
}

type probeCacheEntry struct {
	options []any
	at      time.Time
}

type probeFlight struct {
	done    chan struct{}
	options []any
	err     error
}

func (h *Host) ensureProbeMapsLocked() {
	if h.probeCache == nil {
		h.probeCache = map[probeCacheKey]probeCacheEntry{}
	}
	if h.probeFlights == nil {
		h.probeFlights = map[probeCacheKey]*probeFlight{}
	}
	if h.probeEpoch == nil {
		h.probeEpoch = map[probeCacheKey]uint64{}
	}
}

// invalidateAgentProbes drops cached model lists for one agent and makes
// in-flight probe results from before the change skip the cache write.
func (h *Host) invalidateAgentProbes(agentID string) {
	h.probeMu.Lock()
	defer h.probeMu.Unlock()
	h.ensureProbeMapsLocked()
	keys := map[probeCacheKey]bool{}
	for key := range h.probeCache {
		if key.agentID == agentID {
			keys[key] = true
			delete(h.probeCache, key)
		}
	}
	for key := range h.probeFlights {
		if key.agentID == agentID {
			keys[key] = true
			delete(h.probeFlights, key)
		}
	}
	for key := range keys {
		h.probeEpoch[key]++
	}
	for key := range h.probeEpoch {
		if key.agentID == agentID && !keys[key] {
			delete(h.probeEpoch, key)
		}
	}
}

func (h *Host) runProbe(ctx context.Context, a AgentInfo, cwd string, refresh bool) ([]any, error) {
	sc, err := h.sidecar()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var res struct {
		ConfigOptions []any `json:"configOptions"`
	}
	params := map[string]any{
		"agent": map[string]any{"id": a.ID, "command": a.Command, "args": a.Args, "env": h.effectiveAgentEnv(a)},
		"cwd":   cwd,
		// refresh makes the sidecar spawn a fresh agent process, so config
		// changed outside (new models in dsh/magpie etc.) is picked up.
		"refresh": refresh,
	}
	if err := sc.call(ctx, "probe", params, &res); err != nil {
		return nil, friendlyError(a, err)
	}
	if res.ConfigOptions == nil {
		res.ConfigOptions = []any{}
	}
	return res.ConfigOptions, nil
}

func (h *Host) probeAgent(ctx context.Context, agentID, cwd string, refresh bool) ([]any, error) {
	a, ok := h.agent(agentID)
	if !ok {
		return nil, fmt.Errorf("agent %s 不存在或已被移除", agentID)
	}
	if !a.Available {
		return nil, fmt.Errorf("没有找到 %s 的命令行（%s）", a.Name, a.Probe)
	}
	if fixed, err := canonicalDir(cwd); err == nil && fixed != "" && isDir(fixed) {
		cwd = fixed
	} else {
		cwd = h.scratchDir()
	}
	key := probeCacheKey{agentID: a.ID, cwd: cwd}

	h.probeMu.Lock()
	h.ensureProbeMapsLocked()
	if refresh {
		h.probeEpoch[key]++
		delete(h.probeCache, key)
	} else if entry, ok := h.probeCache[key]; ok {
		if time.Since(entry.at) < probeCacheTTL {
			opts := entry.options
			h.probeMu.Unlock()
			return opts, nil
		}
		delete(h.probeCache, key)
	}
	if !refresh {
		if flight, ok := h.probeFlights[key]; ok {
			h.probeMu.Unlock()
			select {
			case <-flight.done:
				return flight.options, flight.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	epoch := h.probeEpoch[key]
	flight := &probeFlight{done: make(chan struct{})}
	h.probeFlights[key] = flight
	h.probeMu.Unlock()

	opts, err := h.runProbe(ctx, a, cwd, refresh)

	h.probeMu.Lock()
	if h.probeFlights[key] == flight {
		delete(h.probeFlights, key)
	}
	if err == nil && h.probeEpoch[key] == epoch {
		h.probeCache[key] = probeCacheEntry{options: opts, at: time.Now()}
	}
	flight.options, flight.err = opts, err
	close(flight.done)
	h.probeMu.Unlock()
	return opts, err
}

var authErrorPattern = regexp.MustCompile(`(?i)\b(?:o?auth(?:entication|enticated|enticate|orization|orized)?|unauthenticated|login|log[ -]?in|unauthorized)\b`)

func friendlyError(a AgentInfo, err error) error {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case authErrorPattern.MatchString(strings.ReplaceAll(msg, "_", " ")):
		login := a.LoginCommand
		if login == "" {
			login = a.Probe
		}
		return fmt.Errorf("%s 需要先登录：在终端运行 %s 完成登录后重试（%s）", a.Name, login, msg)
	case strings.Contains(low, "agent_not_found") || strings.Contains(low, "enoent"):
		return fmt.Errorf("启动 %s 失败：找不到命令 %s", a.Name, a.Command)
	}
	return fmt.Errorf("连接 %s 失败：%s", a.Name, msg)
}

func (h *Host) send(ctx context.Context, id string, blocks []Block) error {
	return h.sendWithKey(ctx, id, blocks, "")
}

func (h *Host) sendWithKey(ctx context.Context, id string, blocks []Block, idempotencyKey string) error {
	if err := h.guardExternalTaskConversation(id, "Send"); err != nil {
		return err
	}
	if err := h.guardWorktreeOccupiedByTask(id); err != nil {
		return err
	}
	return h.sendWithKeyInternal(ctx, id, blocks, idempotencyKey)
}

// sendExternalTaskPrompt is the internal gateway-only entry for dispatching a
// task's initial prompt (after connect() & initial-mode verification).
func (h *Host) sendExternalTaskPrompt(ctx context.Context, id string, blocks []Block, continuationPrefix string) error {
	m, ok := h.store.meta(id)
	if !ok {
		return errors.New("对话不存在")
	}
	blocks = stripInjectedBlocks(blocks)
	if len(blocks) == 0 {
		return errors.New("消息不能为空")
	}
	if strings.TrimSpace(continuationPrefix) != "" {
		out := make([]Block, len(blocks))
		injected := false
		for i, b := range blocks {
			cp := make(Block, len(b))
			for k, v := range b {
				cp[k] = v
			}
			if !injected && cp["type"] == "text" {
				s, _ := cp["text"].(string)
				cp["text"] = continuationPrefix + "\n\n" + s
				injected = true
			}
			out[i] = cp
		}
		if !injected {
			out = append([]Block{{"type": "text", "text": continuationPrefix}}, out...)
		}
		blocks = out
	}

	text := ""
	for _, b := range blocks {
		if b["type"] == "text" {
			s, _ := b["text"].(string)
			text += s
		}
	}
	userEv := Event{
		"type":      "user_message",
		"id":        newID(),
		"blocks":    blocks,
		"agentId":   m.AgentID,
		"agentName": m.AgentName,
		"t":         now(),
	}
	h.emit(id, userEv)
	displayText := stripDisplayContext(text)
	m, _ = h.store.update(id, func(mm *Meta) {
		mm.UpdatedAt = now()
		if p := oneLine(displayText, 80); p != "" {
			mm.Preview = p
		}
		if !mm.TitleLocked && mm.Title == "新对话" {
			if t := cleanTitle(displayText, 120); t != "" {
				mm.Title = t
			}
		}
	})
	h.pushMeta(m)

	h.liveMu.Lock()
	l := h.lives[id]
	if l == nil {
		h.liveMu.Unlock()
		return errors.New("连接已断开")
	}
	sid := l.acpSessionID
	l.state.Status = "running"
	l.state.TurnStartedAt = now()
	h.liveMu.Unlock()
	if sid != "" {
		if updated, ok := h.store.update(id, func(mm *Meta) { mm.AcpSessionID = sid }); ok {
			h.pushMeta(updated)
		}
	}
	h.pushLive(id)

	sc, err := h.sidecar()
	if err != nil {
		return err
	}
	return sc.call(ctx, "prompt", map[string]any{"key": id, "blocks": blocks}, nil)
}

func (h *Host) sendWithKeyInternal(ctx context.Context, id string, blocks []Block, idempotencyKey string) error {
	m, ok := h.store.meta(id)
	if !ok {
		return errors.New("对话不存在")
	}
	if len(blocks) == 0 {
		return errors.New("消息不能为空")
	}
	trimmedKey := strings.TrimSpace(idempotencyKey)
	msgID, duplicate, waitErr, finishIdemp := h.idempotency.begin("chat", id, trimmedKey)
	if duplicate {
		return waitErr
	}
	committed := false
	var sendErr error
	defer func() {
		finishIdemp(sendErr, committed)
	}()

	h.liveMu.Lock()
	current := h.lives[id]
	if h.sending[id] || (current != nil && current.state.Status == "running") {
		h.liveMu.Unlock()
		sendErr = errors.New("上一轮还没结束，先停止它或等它完成")
		return sendErr
	}
	if h.sending == nil {
		h.sending = make(map[string]bool)
	}
	h.sending[id] = true
	h.liveMu.Unlock()
	defer func() {
		h.liveMu.Lock()
		delete(h.sending, id)
		h.liveMu.Unlock()
	}()
	blocks = stripInjectedBlocks(blocks)
	if len(blocks) == 0 {
		sendErr = errors.New("消息不能为空")
		return sendErr
	}
	blocks = h.injectBotContextIfNeeded(m, blocks)
	blocks, usedHandoff := h.injectHandoffContextIfNeeded(m, blocks)
	blocks, usedFork := h.injectForkContextIfNeeded(m, blocks)
	blocks, usedImport := h.injectImportContextIfNeeded(m, blocks)
	// Btw adds its short standing note only to the copy sent to the agent; the
	// ephemeral transcript keeps the user's own blocks. Full context comes from
	// forking the parent ACP session, not from a summary.
	wireBlocks := blocks
	if m.Ephemeral {
		wireBlocks = btwWireBlocks(m, blocks)
	}
	text := ""
	for _, b := range blocks {
		if b["type"] == "text" {
			s, _ := b["text"].(string)
			text += s
		}
	}
	userEv := Event{
		"type":      "user_message",
		"id":        msgID,
		"blocks":    blocks,
		"agentId":   m.AgentID,
		"agentName": m.AgentName,
		"t":         now(),
	}
	if trimmedKey != "" {
		userEv["idempotencyKey"] = trimmedKey
	}
	h.emit(id, userEv)
	committed = true
	first := m.Preview == ""
	displayText := stripDisplayContext(text)
	fallbackPreview := ""
	if strings.TrimSpace(displayText) == "" && len(blocks) > 0 {
		fallbackPreview = "[图片]"
		for _, b := range blocks {
			if b["type"] != "image" && b["type"] != "text" {
				fallbackPreview = "[附件]"
				break
			}
		}
	}
	m, _ = h.store.update(id, func(mm *Meta) {
		mm.UpdatedAt = now()
		if p := oneLine(displayText, 80); p != "" {
			mm.Preview = p
		} else if fallbackPreview != "" {
			mm.Preview = fallbackPreview
		}
		if first && !mm.TitleLocked && mm.Title == "新对话" {
			if t := cleanTitle(displayText, 120); t != "" {
				mm.Title = t
			} else if fallbackPreview != "" {
				mm.Title = fallbackPreview
			}
		}
	})
	h.pushMeta(m)

	if _, err := h.connect(context.WithoutCancel(ctx), id); err != nil {
		errEv := Event{"type": "turn_end", "stopReason": "error", "error": err.Error(), "t": now()}
		h.emit(id, errEv)
		h.onBotTurnFinished(id, errEv)
		return nil
	}
	h.liveMu.Lock()
	l := h.lives[id]
	if l == nil {
		h.liveMu.Unlock()
		return errors.New("连接已断开")
	}
	sid := l.acpSessionID
	l.state.Status = "running"
	l.state.TurnStartedAt = now()
	h.liveMu.Unlock()
	if sid != "" {
		if updated, ok := h.store.update(id, func(mm *Meta) { mm.AcpSessionID = sid }); ok {
			h.pushMeta(updated)
		}
	}
	h.pushLive(id)

	sc, err := h.sidecar()
	if err == nil {
		err = sc.call(ctx, "prompt", map[string]any{"key": id, "blocks": wireBlocks}, nil)
	}
	if err != nil {
		h.finishTurn(id, Event{"type": "turn_end", "stopReason": "error", "error": err.Error()})
		return nil
	}
	if usedHandoff {
		if updated, ok := h.store.update(id, func(mm *Meta) { mm.PendingHandoff = false }); ok {
			h.pushMeta(updated)
		}
	}
	if usedFork {
		if updated, ok := h.store.update(id, func(mm *Meta) { mm.PendingFork = false }); ok {
			h.pushMeta(updated)
		}
	}
	if usedImport {
		if updated, ok := h.store.update(id, func(mm *Meta) { mm.PendingImport = false }); ok {
			h.pushMeta(updated)
		}
	}
	return nil
}

func (h *Host) finishTurn(id string, e Event) {
	stopReason, _ := e["stopReason"].(string)
	forced, _ := e["forced"].(bool)
	h.liveMu.Lock()
	l := h.lives[id]
	var started int64
	var nextSteer *pendingConversationSteer
	var turnUsage Event
	if l != nil {
		started = l.state.TurnStartedAt
		if forced && l.connecting == nil {
			delete(h.lives, id)
		} else if l.state.Status == "running" {
			l.state.Status = "ready"
		}
		l.state.TurnStartedAt = 0
		turnUsage = l.turnUsage
		l.turnUsage = nil
		l.pending = map[string]bool{}
		l.pendingReqs = nil
		l.state.PendingRequests = nil
		l.state.PendingSteer = nil
		if l.pendingSteer != nil {
			if stopReason != "cancelled" || l.pendingSteer.forceAfterCancel {
				nextSteer = l.pendingSteer
			}
			l.pendingSteer = nil
		}
	}
	h.liveMu.Unlock()
	e["t"] = now()
	if started > 0 {
		e["durationMs"] = now() - started
	}
	if len(turnUsage) > 0 {
		e["usage"] = turnUsage
	}
	h.emit(id, e)
	h.store.update(id, func(mm *Meta) {
		mm.UpdatedAt = now()
		if forced {
			mm.AcpSessionID = ""
		}
	})
	h.pushLive(id)
	h.onBotTurnFinished(id, e)
	if nextSteer != nil {
		go func(st *pendingConversationSteer) {
			_ = h.sendWithKey(context.Background(), id, st.blocks, st.idempotencyKey)
		}(nextSteer)
	}
}

func summarizeSteerBlocks(blocks []Block) string {
	var parts []string
	imgCount := 0
	fileCount := 0
	for _, b := range blocks {
		switch b["type"] {
		case "text":
			if t, ok := b["text"].(string); ok {
				if s := oneLine(t, 120); s != "" {
					parts = append(parts, s)
				}
			}
		case "image":
			imgCount++
		case "resource_link":
			fileCount++
		}
	}
	if imgCount > 0 {
		parts = append(parts, fmt.Sprintf("[图片×%d]", imgCount))
	}
	if fileCount > 0 {
		parts = append(parts, fmt.Sprintf("[附件×%d]", fileCount))
	}
	return oneLine(strings.Join(parts, " "), 140)
}

// steer delivers new guidance to a running conversation at the earliest in-turn
// or turn boundary WITHOUT cancelling the active turn. When the conversation is
// idle, it behaves as a normal send.
func (h *Host) steer(ctx context.Context, id string, blocks []Block, idempotencyKey string) (SteerResult, error) {
	if err := h.guardExternalTaskConversation(id, "Steer"); err != nil {
		return SteerResult{}, err
	}
	if err := h.guardWorktreeOccupiedByTask(id); err != nil {
		return SteerResult{}, err
	}
	m, ok := h.store.meta(id)
	if !ok {
		return SteerResult{}, errors.New("对话不存在")
	}
	blocks = stripInjectedBlocks(blocks)
	if len(blocks) == 0 {
		return SteerResult{}, errors.New("消息不能为空")
	}
	h.liveMu.Lock()
	l := h.lives[id]
	isRunning := l != nil && l.state.Status == "running"
	h.liveMu.Unlock()
	if !isRunning {
		if err := h.sendWithKey(ctx, id, blocks, idempotencyKey); err != nil {
			return SteerResult{}, err
		}
		return SteerResult{Mode: "immediate"}, nil
	}

	var scRes struct {
		Accepted     bool   `json:"accepted"`
		Mode         string `json:"mode"`
		Injected     bool   `json:"injected"`
		PendingCount int    `json:"pendingCount"`
	}
	if sc := h.aliveSidecar(); sc != nil {
		_ = sc.call(ctx, "steer", map[string]any{
			"key":    id,
			"blocks": blocks,
			"id":     idempotencyKey,
		}, &scRes)
	}
	if scRes.Mode == "in_turn" && scRes.Injected {
		ev := Event{
			"type":      "user_message",
			"id":        newID(),
			"blocks":    blocks,
			"agentId":   m.AgentID,
			"agentName": m.AgentName,
			"steer":     true,
			"steerMode": "in_turn",
			"t":         now(),
		}
		if trimmed := strings.TrimSpace(idempotencyKey); trimmed != "" {
			ev["idempotencyKey"] = trimmed
		}
		h.emit(id, ev)
		return SteerResult{Mode: "in_turn", Injected: true}, nil
	}

	// Non-destructive turn-boundary delivery: retain current turn output and
	// dispatch this steer immediately when the active turn settles.
	h.liveMu.Lock()
	l = h.lives[id]
	stillRunning := l != nil && l.state.Status == "running"
	if stillRunning {
		if l.pendingSteer != nil {
			l.pendingSteer.blocks = append(l.pendingSteer.blocks, blocks...)
			if idempotencyKey != "" {
				l.pendingSteer.idempotencyKey = idempotencyKey
			}
		} else {
			l.pendingSteer = &pendingConversationSteer{
				blocks:         append([]Block(nil), blocks...),
				idempotencyKey: idempotencyKey,
			}
		}
		l.state.PendingSteer = append([]Block(nil), l.pendingSteer.blocks...)
	}
	h.liveMu.Unlock()
	if !stillRunning {
		if err := h.sendWithKey(ctx, id, blocks, idempotencyKey); err != nil {
			return SteerResult{}, err
		}
		return SteerResult{Mode: "immediate"}, nil
	}
	h.pushLive(id)
	noticeText := "已提交中途引导，将在当前回合边界自动注入，不中断正在进行的工作"
	if preview := summarizeSteerBlocks(blocks); preview != "" {
		noticeText = fmt.Sprintf("已提交中途引导（将在当前回合结束后注入）：%s", preview)
	}
	h.emit(id, Event{
		"type":  "notice",
		"level": "info",
		"text":  noticeText,
		"t":     now(),
	})
	return SteerResult{Mode: "turn_boundary", Injected: false, PendingCount: max(1, scRes.PendingCount)}, nil
}

// interrupt cancels the active conversation turn and schedules blocks to run as
// soon as the cancelled turn settles (explicit interrupt semantics).
func (h *Host) interrupt(ctx context.Context, id string, blocks []Block, idempotencyKey string) error {
	if err := h.guardExternalTaskConversation(id, "Interrupt"); err != nil {
		return err
	}
	if err := h.guardWorktreeOccupiedByTask(id); err != nil {
		return err
	}
	if _, ok := h.store.meta(id); !ok {
		return errors.New("对话不存在")
	}
	blocks = stripInjectedBlocks(blocks)
	if len(blocks) == 0 {
		return errors.New("消息不能为空")
	}
	h.liveMu.Lock()
	l := h.lives[id]
	isRunning := l != nil && l.state.Status == "running"
	if isRunning {
		key := idempotencyKey
		if key == "" && l.pendingSteer != nil {
			key = l.pendingSteer.idempotencyKey
		}
		l.pendingSteer = &pendingConversationSteer{
			blocks:           append([]Block(nil), blocks...),
			idempotencyKey:   key,
			forceAfterCancel: true,
		}
		l.state.PendingSteer = append([]Block(nil), blocks...)
	}
	h.liveMu.Unlock()
	if !isRunning {
		return h.sendWithKey(ctx, id, blocks, idempotencyKey)
	}
	h.pushLive(id)
	if sc := h.aliveSidecar(); sc != nil {
		return sc.call(ctx, "cancel", map[string]any{"key": id}, nil)
	}
	return nil
}

func (h *Host) agentEvents(id string, events []Event) {
	if _, ok := h.store.meta(id); !ok {
		return
	}
	liveChanged := false
	var keep []Event
	var turnEnd Event
	h.liveMu.Lock()
	l := h.lives[id]
	for _, e := range events {
		e["t"] = now()
		t, _ := e["type"].(string)
		if l != nil {
			switch t {
			case "mode_update":
				if l.state.Modes != nil {
					if cur, ok := e["currentModeId"].(string); ok {
						l.state.Modes.CurrentModeID = cur
						liveChanged = true
					}
				}
			case "config_update":
				// An empty list is never a real "no options" update; it means the
				// agent omitted configOptions from a response. Keeping the old
				// list avoids wiping the options the UI is showing.
				if opts, ok := e["configOptions"].([]any); ok && len(opts) > 0 {
					l.state.ConfigOptions = opts
					l.configRev++
					liveChanged = true
				}
			case "commands_update":
				var cmds []Command
				b, _ := json.Marshal(e["commands"])
				_ = json.Unmarshal(b, &cmds)
				l.state.Commands = cmds
				liveChanged = true
			case "usage":
				if u, ok := e["usage"].(map[string]any); ok {
					l.state.Usage = u
					l.turnUsage = u
					liveChanged = true
				}
			case "permission_request":
				if rid, ok := e["requestId"].(string); ok {
					l.pending[rid] = true
					if l.pendingReqs == nil {
						l.pendingReqs = map[string]Event{}
					}
					l.pendingReqs[rid] = e
					l.state.PendingRequests = sortedPendingEvents(l.pendingReqs)
					liveChanged = true
				}
			case "permission_resolved":
				if rid, ok := e["requestId"].(string); ok {
					delete(l.pending, rid)
					delete(l.pendingReqs, rid)
					l.state.PendingRequests = sortedPendingEvents(l.pendingReqs)
					liveChanged = true
				}
			}
		}
		if t == "turn_end" {
			turnEnd = e
			continue
		}
		if t == "session_info" {
			if title, ok := e["title"].(string); ok && strings.TrimSpace(title) != "" {
				go func(title string) {
					changed := false
					if m, ok := h.store.update(id, func(mm *Meta) {
						if mm.TitleLocked {
							return
						}
						clean := sanitizeSessionTitle(title, mm.BotID != "")
						if clean == "" || clean == mm.Title {
							return
						}
						mm.Title = clean
						changed = true
					}); ok && changed {
						h.pushMeta(m)
					}
				}(title)
			}
		}
		keep = append(keep, e)
	}
	h.liveMu.Unlock()
	ephemeral := false
	isExternalTask := false
	if m, ok := h.store.meta(id); ok {
		ephemeral = m.Ephemeral
		isExternalTask = m.TaskID != ""
	}
	if len(keep) > 0 {
		h.emit(id, keep...)
		if h.taskStore != nil && isExternalTask {
			for _, ev := range keep {
				h.taskStore.onAgentEvent(id, ev)
			}
		}
		settled := map[string]bool{}
		for _, ev := range keep {
			if t, _ := ev["type"].(string); t == "permission_resolved" {
				if rid, _ := ev["requestId"].(string); rid != "" {
					settled[rid] = true
				}
			}
		}
		for _, ev := range keep {
			if t, _ := ev["type"].(string); t == "permission_request" {
				if ephemeral {
					continue
				}
				rid, _ := ev["requestId"].(string)
				if resolved, _ := ev["resolved"].(bool); !resolved && !settled[rid] {
					detail := ""
					if tc, ok := ev["toolCall"].(map[string]any); ok {
						if title, _ := tc["title"].(string); title != "" {
							detail = title
						} else if kind, _ := tc["kind"].(string); kind != "" {
							detail = kind
						}
					}
					title := ""
					if m, ok := h.store.meta(id); ok {
						title = m.Title
					}
					// When the main desktop window is closed to tray, no frontend page is
					// mounted to fire notifyNeedYou; dispatch a native OS notification directly.
					if h.opts.Notify != nil && (h.opts.HasMainWindow == nil || !h.opts.HasMainWindow()) {
						settings := h.getSettings()
						if settings.NotifyNeedYou {
							nTitle := title
							if nTitle == "" {
								nTitle = "Vane"
							}
							nBody := detail
							if nBody == "" {
								nBody = "Agent 正在等待你确认工具权限，点击打开审批。"
							}
							_ = h.opts.Notify(id, nTitle, "需要你的确认", nBody, settings.NotifySound)
						}
					}
					if h.remote != nil && !isExternalTask {
						h.remote.notifyRemoteWebhooks("need_you", id, title, detail)
					}
				}
			}
		}
	}
	if turnEnd != nil {
		wasScheduled := h.scheduler != nil && h.scheduler.hasActiveScheduledRun(id)
		if wasScheduled {
			turnEnd["scheduled"] = true
		}
		h.finishTurn(id, turnEnd)
		if h.taskStore != nil && isExternalTask {
			h.taskStore.onTurnFinished(id, turnEnd)
		}
		if h.remote != nil && !wasScheduled && !ephemeral && !isExternalTask {
			reason, _ := turnEnd["stopReason"].(string)
			errMsg, _ := turnEnd["error"].(string)
			if reason == "end_turn" || reason == "error" || reason == "max_tokens" || reason == "refusal" || errMsg != "" {
				title := ""
				if m, ok := h.store.meta(id); ok {
					title = m.Title
				}
				h.remote.notifyRemoteWebhooks("turn_done", id, title, errMsg)
			}
		}
	} else if liveChanged {
		h.pushLive(id)
	}
}

func (h *Host) sessionClosed(id, reason string) {
	h.liveMu.Lock()
	l, ok := h.lives[id]
	running := ok && l.state.Status == "running"
	if ok && l.connecting == nil {
		delete(h.lives, id)
	}
	h.liveMu.Unlock()
	if !ok {
		return
	}
	if running {
		msg := "agent 会话中断了"
		if reason != "" {
			msg += "：" + reason
		}
		h.emit(id, Event{"type": "turn_end", "stopReason": "error", "error": msg, "t": now()})
	}
	h.releaseBotRun(id)
	if h.scheduler != nil {
		h.scheduler.onSessionClosed(id, reason)
	}
	if h.taskStore != nil {
		h.taskStore.onSessionClosed(id, reason)
	}
	h.pushLive(id)
}

func (h *Host) callLive(ctx context.Context, id, method string, params map[string]any) error {
	if _, err := h.connect(ctx, id); err != nil {
		return err
	}
	sc, err := h.sidecar()
	if err != nil {
		return err
	}
	params["key"] = id
	return sc.call(ctx, method, params, nil)
}

func (h *Host) syncAutoAllowForConversation(id string) {
	if id == "" {
		return
	}
	h.liveMu.Lock()
	_, isLive := h.lives[id]
	h.liveMu.Unlock()
	if !isLive {
		return
	}
	m, ok := h.store.meta(id)
	if !ok {
		return
	}
	h.scMu.Lock()
	sc := h.sc
	h.scMu.Unlock()
	if sc == nil || !sc.alive() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = sc.call(ctx, "setAutoAllow", map[string]any{"key": id, "autoAllow": h.effectiveAutoAllow(m)}, nil)
	cancel()
}

func (h *Host) reloadConversationsFromDisk() error {
	if h.store == nil {
		return nil
	}
	h.store.flush()
	res, err := h.store.reloadFromDisk()
	if err != nil {
		return err
	}
	for _, id := range res.removed {
		h.dropConversationRuntime(id)
	}
	for _, id := range res.added {
		if m, ok := h.store.meta(id); ok {
			h.pushMeta(m)
		}
	}
	for _, id := range res.updated {
		if m, ok := h.store.meta(id); ok {
			h.pushMeta(m)
		}
	}
	return nil
}

func (h *Host) dropConversationRuntime(id string) {
	h.liveMu.Lock()
	_, wasLive := h.lives[id]
	delete(h.lives, id)
	h.liveMu.Unlock()
	if wasLive {
		if sc, err := h.sidecar(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sc.call(ctx, "close", map[string]any{"key": id}, nil)
			cancel()
		}
	}
	h.releaseBotRun(id)
	if h.scheduler != nil {
		h.scheduler.onSessionClosed(id, "对话已删除")
	}
	children := h.btwChildren(id)
	h.btwForget(id)
	h.opts.Push(Push{Kind: "removed", ConversationID: id})
	for _, child := range children {
		if m, ok := h.store.meta(child); ok && m.Ephemeral {
			h.remove(child)
		}
	}
}

func (h *Host) remove(id string) {
	h.liveMu.Lock()
	_, wasLive := h.lives[id]
	delete(h.lives, id)
	h.liveMu.Unlock()
	if wasLive {
		if sc, err := h.sidecar(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sc.call(ctx, "close", map[string]any{"key": id}, nil)
			cancel()
		}
	}
	h.releaseBotRun(id)
	if h.scheduler != nil {
		h.scheduler.onSessionClosed(id, "对话已删除")
	}
	h.store.remove(id)
	children := h.btwChildren(id)
	h.btwForget(id)
	h.opts.Push(Push{Kind: "removed", ConversationID: id})
	// Removing a main conversation discards the temporary side chat with it.
	for _, child := range children {
		h.remove(child)
	}
}

// ------------------------------------------------------------- utilities

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// cleanTitle normalizes whitespace into a single line and caps length without
// baking a literal ellipsis into stored titles; the UI handles visual overflow.
func cleanTitle(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if max > 0 && len(r) > max {
		return string(r[:max])
	}
	return s
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// Empty means unbound; relative paths retain the operating system's resolution semantics.
func canonicalDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	p = expandHome(p)
	if !filepath.IsAbs(p) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", fmt.Errorf("工作目录必须是绝对路径：%s", p)
		}
		p = abs
	}
	p = filepath.Clean(p)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("工作目录必须是绝对路径：%s", p)
	}
	return p, nil
}

func listDir(path string) (DirListing, error) {
	path = expandHome(strings.TrimSpace(path))
	if path == "" {
		path, _ = os.UserHomeDir()
	}
	path, err := canonicalDir(path)
	if err != nil {
		return DirListing{}, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return DirListing{}, fmt.Errorf("打不开目录：%s", path)
	}
	out := DirListing{Path: path, Dirs: []string{}, Roots: osRoots()}
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	}
	for _, e := range entries {
		name := e.Name()
		if name == ".git" {
			out.IsRepo = true
		}
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		if e.IsDir() || (e.Type()&os.ModeSymlink != 0 && isDir(filepath.Join(path, name))) {
			out.Dirs = append(out.Dirs, name)
		}
	}
	sort.Slice(out.Dirs, func(i, j int) bool { return strings.ToLower(out.Dirs[i]) < strings.ToLower(out.Dirs[j]) })
	return out, nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func (h *Host) runGit(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := h.runGitRaw(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

func (h *Host) runGitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	gitBin := lookPath(h.environ(), "git")
	if gitBin == "" {
		gitBin = "git"
	}
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, gitBin, fullArgs...)
	cmd.Env = h.environ()
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

func (h *Host) gitInfo(ctx context.Context, path string) (GitInfo, error) {
	dir := expandHome(strings.TrimSpace(path))
	if dir == "" || !isDir(dir) {
		return GitInfo{Branches: []string{}}, nil
	}
	out, err := h.runGit(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || out != "true" {
		return GitInfo{Branches: []string{}}, nil
	}
	branch, err := h.runGit(ctx, dir, "symbolic-ref", "--short", "HEAD")
	if err != nil || branch == "" {
		branch, _ = h.runGit(ctx, dir, "rev-parse", "--short", "HEAD")
	}
	rawBranches, _ := h.runGit(ctx, dir, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads/")
	branches := []string{}
	for _, line := range strings.Split(rawBranches, "\n") {
		if b := strings.TrimSpace(line); b != "" {
			branches = append(branches, b)
		}
	}
	return GitInfo{IsRepo: true, Branch: branch, Branches: branches}, nil
}

func (h *Host) gitCheckout(ctx context.Context, path, branch string) (GitInfo, error) {
	dir := expandHome(strings.TrimSpace(path))
	if dir == "" || !isDir(dir) {
		return GitInfo{}, errors.New("工作目录不存在")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return GitInfo{}, errors.New("无效的分支名")
	}
	if _, err := h.runGit(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return GitInfo{}, fmt.Errorf("本地分支不存在：%s", branch)
	}
	if _, err := h.runGit(ctx, dir, "checkout", branch); err != nil {
		return GitInfo{}, fmt.Errorf("切换分支失败：%s", err.Error())
	}
	return h.gitInfo(ctx, dir)
}

func (h *Host) gitCreateBranch(ctx context.Context, path, branch string) (GitInfo, error) {
	dir := expandHome(strings.TrimSpace(path))
	if dir == "" || !isDir(dir) {
		return GitInfo{}, errors.New("工作目录不存在")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return GitInfo{}, errors.New("无效的分支名")
	}
	if _, err := h.runGit(ctx, dir, "check-ref-format", "--branch", branch); err != nil {
		return GitInfo{}, fmt.Errorf("分支名格式无效：%s", branch)
	}
	if _, err := h.runGit(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return GitInfo{}, fmt.Errorf("分支 %s 已存在", branch)
	}
	if _, err := h.runGit(ctx, dir, "checkout", "-b", branch); err != nil {
		return GitInfo{}, fmt.Errorf("新建分支失败：%s", err.Error())
	}
	return h.gitInfo(ctx, dir)
}

func (h *Host) gitDeleteBranch(ctx context.Context, path, branch string, force bool) (GitInfo, error) {
	dir := expandHome(strings.TrimSpace(path))
	if dir == "" || !isDir(dir) {
		return GitInfo{}, errors.New("工作目录不存在")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return GitInfo{}, errors.New("无效的分支名")
	}
	if _, err := h.runGit(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return GitInfo{}, fmt.Errorf("本地分支不存在：%s", branch)
	}
	if cur, err := h.runGit(ctx, dir, "symbolic-ref", "--short", "HEAD"); err == nil && cur == branch {
		return GitInfo{}, fmt.Errorf("不能删除当前所在的分支 %s", branch)
	}
	if h.isBranchCheckedOut(ctx, dir, branch) {
		return GitInfo{}, fmt.Errorf("分支 %s 正被其他工作区检出，无法删除", branch)
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	if _, err := h.runGit(ctx, dir, "branch", flag, branch); err != nil {
		msg := err.Error()
		if !force && strings.Contains(strings.ToLower(msg), "not fully merged") {
			return GitInfo{}, fmt.Errorf("分支 %s 包含未合并的提交，如需强行删除请勾选「强制删除」", branch)
		}
		return GitInfo{}, fmt.Errorf("删除分支失败：%s", msg)
	}
	return h.gitInfo(ctx, dir)
}

// MarkEditorClosed resets detached editor window readiness when the OS window closes.
func (h *Host) MarkEditorClosed() {
	h.editorMu.Lock()
	h.editorReady = false
	h.editorPending = nil
	h.editorMu.Unlock()
	h.opts.Push(Push{Kind: "editor_sync", EditorSync: &EditorSyncEvent{Action: "closed"}})
}

func logf(format string, args ...any) { log.Printf("x-chat: "+format, args...) }
