package host

// Event is one entry of a conversation's transcript: the agent's events as
// acp-hub reports them (message_delta, tool_call, plan, permission_request…)
// plus the host's own (user_message, turn_end, notice). The page reduces the
// same stream live and on load, so what it shows never depends on which.
type Event = map[string]any

// Settings are the user's preferences, stored in settings.json.
type Settings struct {
	Theme           string                   `json:"theme"`                     // system | light | dark
	ThemeBackground string                   `json:"themeBackground,omitempty"` // acrylic | solid
	LogoColor       string                   `json:"logoColor,omitempty"`       // "" (default white) | #60a5fa | #34d399 | #fb7185
	FileViewerMode  string                   `json:"fileViewerMode,omitempty"`  // docked | floating
	ChatWidth       int                      `json:"chatWidth,omitempty"`       // message column max width in px; 0 = default
	SendKey         string                   `json:"sendKey"`                   // enter | modEnter | cmdEnter
	AutoAllow       bool                     `json:"autoAllow"`                 // answer permission requests with "allow once"
	NotifyNeedYou   bool                     `json:"notifyNeedYou"`             // notify when an agent waits for user confirmation
	NotifyTurnDone  bool                     `json:"notifyTurnDone"`            // notify when a conversation turn finishes
	NotifySound     bool                     `json:"notifySound"`               // play sound with desktop notifications
	NotifyInApp     bool                     `json:"notifyInApp"`               // collect pending/finished sessions in the sidebar bell
	DefaultAgent    string                   `json:"defaultAgent"`              // agent of new conversations
	ChatModels      map[string]ChatModelPref `json:"chatModels,omitempty"`
	RecentDirs      []string                 `json:"recentDirs"`
	PinnedProjects  []string                 `json:"pinnedProjects,omitempty"` // project folders pinned to the top of the sidebar
	HiddenProjects  []string                 `json:"hiddenProjects,omitempty"` // project folders removed from the sidebar; their chats fall back to 最近
	ProjectSort     string                   `json:"projectSort,omitempty"`    // recent | manual; how project folders order in the sidebar
	ProjectOrder    []string                 `json:"projectOrder,omitempty"`   // manual order of project folders in the sidebar
	NodePath        string                   `json:"nodePath,omitempty"`
	Agents          map[string]AgentOverride `json:"agents"`
	CustomAgents    []CustomAgent            `json:"customAgents"`
	Bots            []Bot                    `json:"bots"`
	Remote          RemoteSettings           `json:"remote,omitempty"`
	Terminal        TerminalSettings         `json:"terminal,omitempty"`
}

// TerminalSettings configures the built-in xterm.js terminal appearance and shell.
type TerminalSettings struct {
	FontFamily  string  `json:"fontFamily,omitempty"`  // custom CSS font-family prepended before default monospace stack
	FontSize    float64 `json:"fontSize,omitempty"`    // px; 0 = default (12.5)
	LineHeight  float64 `json:"lineHeight,omitempty"`  // multiplier; 0 = default (1.42)
	CursorStyle string  `json:"cursorStyle,omitempty"` // bar | block | underline
	CursorBlink *bool   `json:"cursorBlink,omitempty"` // nil = default (true)
	Scrollback  int     `json:"scrollback,omitempty"`  // lines; 0 = default (5000)
	Shell       string  `json:"shell,omitempty"`       // optional custom shell executable path
}

type ChatModelPref struct {
	ConfigID string `json:"configId"`
	Value    string `json:"value"`
}

// RemoteSettings configures zero-server E2EE remote control on this host.
type RemoteSettings struct {
	Enabled            bool            `json:"enabled"`
	Mode               string          `json:"mode,omitempty"`    // lan | cloudflared | custom | relay
	LanHost            string          `json:"lanHost,omitempty"` // optional explicit LAN IP when host has multiple NICs
	DeviceName         string          `json:"deviceName,omitempty"`
	ListenAddr         string          `json:"listenAddr,omitempty"` // default 0.0.0.0:4319
	CustomURL          string          `json:"customUrl,omitempty"`  // user reverse proxy / named tunnel / tailscale serve
	RelayURL           string          `json:"relayUrl,omitempty"`   // optional self-hosted relay (wss://...)
	RelayToken         string          `json:"relayToken,omitempty"`
	CloudflaredEnabled bool            `json:"cloudflaredEnabled,omitempty"`
	WebAppURL          string          `json:"webAppUrl,omitempty"` // optional hosted PWA base URL for QR links & webhooks
	Webhooks           []RemoteWebhook `json:"webhooks,omitempty"`
}

// RemoteWebhook sends approval / completion notifications directly from desktop to user channels.
type RemoteWebhook struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Preset         string `json:"preset"` // bark | ntfy | feishu | dingtalk | wecom | telegram | custom
	URL            string `json:"url"`
	Secret         string `json:"secret,omitempty"` // optional token / chat_id / bearer
	Enabled        bool   `json:"enabled"`
	OnNeedYou      bool   `json:"onNeedYou"`
	OnTurnDone     bool   `json:"onTurnDone"`
	IncludeDetails bool   `json:"includeDetails,omitempty"`
}

// RemoteEndpoint is one candidate network address a remote control client can reach this host through.
type RemoteEndpoint struct {
	Kind     string `json:"kind"` // lan | tailscale | cloudflared | custom | relay
	Label    string `json:"label"`
	URL      string `json:"url"`
	Priority int    `json:"priority"`
}

// AuthorizedClient is a paired remote controller allowed to establish E2EE sessions with this host.
type AuthorizedClient struct {
	PubKey      string `json:"pubKey"`
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	PairedAt    int64  `json:"pairedAt"`
	LastSeenAt  int64  `json:"lastSeenAt,omitempty"`
	Online      bool   `json:"online,omitempty"`
}

// PendingPair represents an incoming pairing request waiting for user approval on desktop.
type PendingPair struct {
	ID          string `json:"id"`
	PubKey      string `json:"pubKey"`
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	RemoteAddr  string `json:"remoteAddr,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
}

// ActivePairSession holds a short-lived pairing code and QR payload generated by the host.
type ActivePairSession struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
	Payload   string `json:"payload"` // base64url JSON for QR / link (?pair=...)
	ShareURL  string `json:"shareUrl,omitempty"`
}

// RemoteStatus summarizes live remote-control state for the desktop UI.
type RemoteStatus struct {
	Enabled           bool               `json:"enabled"`
	Running           bool               `json:"running"`
	Error             string             `json:"error,omitempty"`
	DeviceID          string             `json:"deviceId"`
	DeviceName        string             `json:"deviceName"`
	HostPubKey        string             `json:"hostPubKey"`
	Fingerprint       string             `json:"fingerprint"`
	ListenAddr        string             `json:"listenAddr,omitempty"`
	Endpoints         []RemoteEndpoint   `json:"endpoints"`
	TunnelStatus      string             `json:"tunnelStatus,omitempty"` // off | starting | running | error
	TunnelURL         string             `json:"tunnelUrl,omitempty"`
	TunnelError       string             `json:"tunnelError,omitempty"`
	CloudflaredFound  bool               `json:"cloudflaredFound"`
	TailscaleFound    bool               `json:"tailscaleFound"`
	RelayStatus       string             `json:"relayStatus,omitempty"` // off | connecting | connected | error
	RelayError        string             `json:"relayError,omitempty"`
	ConnectedClients  int                `json:"connectedClients"`
	AuthorizedClients []AuthorizedClient `json:"authorizedClients"`
	PendingPairs      []PendingPair      `json:"pendingPairs"`
	ActivePair        *ActivePairSession `json:"activePair,omitempty"`
}

// Bot is a persistent agent persona with its own directory (SOUL.md & MEMORY.md)
// that wakes on a schedule or manual dispatch in a fresh session.
type Bot struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"` // short role / specialty summary for group rosters
	Avatar          string `json:"avatar,omitempty"`      // emoji or local image data URL
	AgentID         string `json:"agentId"`
	ModelConfigID   string `json:"modelConfigId,omitempty"`
	ModelValue      string `json:"modelValue,omitempty"`
	ThoughtConfigID string `json:"thoughtConfigId,omitempty"`
	ThoughtValue    string `json:"thoughtValue,omitempty"`
	Schedule        string `json:"schedule,omitempty"` // "", "daily HH:MM", "every 30m", "every 2h"
	Prompt          string `json:"prompt,omitempty"`
	Enabled         bool   `json:"enabled"`
	// AutoAllow overrides Settings.AutoAllow for this bot when non-nil.
	AutoAllow *bool `json:"autoAllow,omitempty"`
}

// ScheduledJob defines an independent recurring or one-shot task decoupled from Bot (1:N).
type ScheduledJob struct {
	ID                     string `json:"id"`
	TargetType             string `json:"targetType,omitempty"` // "bot" (extensible to "space")
	BotID                  string `json:"botId"`
	Name                   string `json:"name"`
	Enabled                bool   `json:"enabled"`
	Schedule               string `json:"schedule"`           // "daily HH:MM" | "every 30m" | 5-field cron | "at <RFC3339>"
	Timezone               string `json:"timezone,omitempty"` // optional IANA timezone; empty = local
	Prompt                 string `json:"prompt"`
	TitleFormat            string `json:"titleFormat,omitempty"`   // e.g. "{YYYY-MM-DD HH:mm:ss} {task}"
	SessionPolicy          string `json:"sessionPolicy,omitempty"` // "new_session" | "reuse_session"
	MisfirePolicy          string `json:"misfirePolicy,omitempty"` // "skip" | "run_once"
	NotifyPolicy           string `json:"notifyPolicy,omitempty"`  // "always" | "on_error" | "never"
	TimeoutSec             int    `json:"timeoutSec,omitempty"`    // default 600s
	MaxConsecutiveFailures int    `json:"maxConsecutiveFailures"`  // default 3; 0 = no auto-pause
	NextRunAt              int64  `json:"nextRunAt,omitempty"`     // Unix ms; 0 when disabled or finished
	LastRunAt              int64  `json:"lastRunAt,omitempty"`
	LastStatus             string `json:"lastStatus,omitempty"` // "" | "running" | "ok" | "error" | "timeout" | "skipped_overlap"
	LastError              string `json:"lastError,omitempty"`
	LastConversationID     string `json:"lastConversationId,omitempty"`
	ReuseConversationID    string `json:"reuseConversationId,omitempty"`
	ConsecutiveFailures    int    `json:"consecutiveFailures,omitempty"`
	AutoPaused             bool   `json:"autoPaused,omitempty"`
	CreatedAt              int64  `json:"createdAt"`
	UpdatedAt              int64  `json:"updatedAt"`
}

// ScheduledJobInput carries user-editable fields for creating or updating a ScheduledJob.
type ScheduledJobInput struct {
	ID                     string `json:"id,omitempty"`
	TargetType             string `json:"targetType,omitempty"`
	BotID                  string `json:"botId"`
	Name                   string `json:"name"`
	Enabled                bool   `json:"enabled"`
	Schedule               string `json:"schedule"`
	Timezone               string `json:"timezone,omitempty"`
	Prompt                 string `json:"prompt"`
	TitleFormat            string `json:"titleFormat,omitempty"`
	SessionPolicy          string `json:"sessionPolicy,omitempty"`
	MisfirePolicy          string `json:"misfirePolicy,omitempty"`
	NotifyPolicy           string `json:"notifyPolicy,omitempty"`
	TimeoutSec             int    `json:"timeoutSec,omitempty"`
	MaxConsecutiveFailures *int   `json:"maxConsecutiveFailures,omitempty"`
}

// ScheduleRun records one execution attempt of a ScheduledJob.
type ScheduleRun struct {
	ID             string `json:"id"`
	JobID          string `json:"jobId"`
	BotID          string `json:"botId"`
	Trigger        string `json:"trigger"` // "schedule" | "manual" | "misfire"
	Status         string `json:"status"`  // "running" | "ok" | "error" | "timeout" | "skipped_overlap"
	ConversationID string `json:"conversationId,omitempty"`
	StartedAt      int64  `json:"startedAt"`
	FinishedAt     int64  `json:"finishedAt,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	Error          string `json:"error,omitempty"`
	Summary        string `json:"summary,omitempty"`
}

// SpaceMemberOverride lets a space customize a member bot's underlying Agent,
// model and/or thinking effort independently from the Bot's own settings.
// Empty fields follow the Bot's configured value (which falls back to the
// Agent default).
type SpaceMemberOverride struct {
	AgentID         string `json:"agentId,omitempty"`
	ModelConfigID   string `json:"modelConfigId,omitempty"`
	ModelValue      string `json:"modelValue,omitempty"`
	ThoughtConfigID string `json:"thoughtConfigId,omitempty"`
	ThoughtValue    string `json:"thoughtValue,omitempty"`
}

// Space is a multi-bot collaboration room with its own directory
// (SOUL.md, MEMORY.md, ROSTER.md), explicit @ mentions, and a Leader Agent.
type Space struct {
	ID                    string                         `json:"id"`
	Name                  string                         `json:"name"`
	Description           string                         `json:"description,omitempty"`
	Cwd                   string                         `json:"cwd,omitempty"`          // optional bound external project directory
	Dir                   string                         `json:"dir,omitempty"`          // on-disk space metadata directory (~/.config/x-chat/spaces/<id>)
	WorkspaceDir          string                         `json:"workspaceDir,omitempty"` // derived effective working directory (Cwd when bound, otherwise active session's Dir/workspace)
	LeaderMode            string                         `json:"leaderMode,omitempty"`   // "agent" (space super-admin Leader Bot) | "bot" (an existing member Bot)
	LeaderName            string                         `json:"leaderName,omitempty"`
	LeaderAvatar          string                         `json:"leaderAvatar,omitempty"`
	LeaderAgentID         string                         `json:"leaderAgentId,omitempty"`
	LeaderModelConfigID   string                         `json:"leaderModelConfigId,omitempty"`
	LeaderModelValue      string                         `json:"leaderModelValue,omitempty"`
	LeaderThoughtConfigID string                         `json:"leaderThoughtConfigId,omitempty"`
	LeaderThoughtValue    string                         `json:"leaderThoughtValue,omitempty"`
	LeadBotID             string                         `json:"leadBotId,omitempty"`
	MemberBotIDs          []string                       `json:"memberBotIds"`
	MemberOverrides       map[string]SpaceMemberOverride `json:"memberOverrides,omitempty"`
	AutoAllow             *bool                          `json:"autoAllow,omitempty"`         // nil = inherit per-bot/global, true/false = space override
	ApproveDispatch       bool                           `json:"approveDispatch,omitempty"`   // require user confirmation before Leader dispatches workers
	WorktreeMode          string                         `json:"worktreeMode,omitempty"`      // "" | "auto" | "isolated" | "shared"
	MaxRoleWorkers        int                            `json:"maxRoleWorkers,omitempty"`    // parallel instances of one member per session; 0 = default
	MaxSessionWorkers     int                            `json:"maxSessionWorkers,omitempty"` // parallel instances per session, Leader excluded; 0 = default
	CreatedAt             int64                          `json:"createdAt"`
	UpdatedAt             int64                          `json:"updatedAt"`
	Pinned                bool                           `json:"pinned,omitempty"`
	Archived              bool                           `json:"archived,omitempty"`
	Preview               string                         `json:"preview,omitempty"`
	// Last opened session; persisted so reopening the space restores context.
	ActiveSessionID string `json:"activeSessionId,omitempty"`
	// Live derived fields (not persisted):
	Status        string         `json:"status"`
	RunningBotIDs []string       `json:"runningBotIds,omitempty"`
	Pending       int            `json:"pending,omitempty"`
	Sessions      []SpaceSession `json:"sessions,omitempty"`
}

// SpaceSession is one collaboration thread inside a space: its own transcript,
// session-local memory, isolated workspace directory, and fresh member agent
// contexts, while the space's members / SOUL / top-level summary MEMORY stay shared.
type SpaceSession struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Preview   string `json:"preview,omitempty"`
	Archived  bool   `json:"archived,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
	// Derived on-disk directories (not persisted in sessions.json):
	Dir          string             `json:"dir,omitempty"`
	WorkspaceDir string             `json:"workspaceDir,omitempty"`
	BoardSummary *SpaceBoardSummary `json:"boardSummary,omitempty"`
}

// SpaceSessionFiles holds a single session's on-disk BOARD.md, MEMORY.md and workspace paths.
type SpaceSessionFiles struct {
	SpaceID      string `json:"spaceId"`
	SessionID    string `json:"sessionId"`
	Dir          string `json:"dir"`
	WorkspaceDir string `json:"workspaceDir"`
	Memory       string `json:"memory"`
	MemoryPath   string `json:"memoryPath"`
	Board        string `json:"board"`
	BoardPath    string `json:"boardPath"`
}

// SpaceBoardTask is one tracked task item on a session's BOARD.md.
type SpaceBoardTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Owner  string `json:"owner,omitempty"`
	Status string `json:"status"` // todo | in_progress | blocked | review | done
	Note   string `json:"note,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// SpaceBoardDecision is one approval or decision point waiting on or resolved by the human.
type SpaceBoardDecision struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"` // pending | approved | rejected
	Summary    string `json:"summary,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Resolution string `json:"resolution,omitempty"`
}

// SpaceBoardIssue is one problem, risk, or item needing re-verification.
type SpaceBoardIssue struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Status       string `json:"status"` // open | needs_verify | verified
	Owner        string `json:"owner,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Verification string `json:"verification,omitempty"`
}

// SpaceBoardAcceptance is one closing/acceptance checklist item.
type SpaceBoardAcceptance struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Checked bool   `json:"checked"`
	Note    string `json:"note,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// SpaceBoardData is the structured view parsed from a session's canonical BOARD.md.
type SpaceBoardData struct {
	Title        string                 `json:"title,omitempty"`
	Preamble     string                 `json:"preamble,omitempty"`
	Goal         string                 `json:"goal,omitempty"`
	Tasks        []SpaceBoardTask       `json:"tasks"`
	Decisions    []SpaceBoardDecision   `json:"decisions"`
	Issues       []SpaceBoardIssue      `json:"issues"`
	Acceptance   []SpaceBoardAcceptance `json:"acceptance"`
	SectionNotes map[string]string      `json:"sectionNotes,omitempty"`
	Extra        string                 `json:"extra,omitempty"`
}

// SpaceBoardSummary aggregates live counters for a session's BOARD.md.
type SpaceBoardSummary struct {
	TotalTasks       int `json:"totalTasks"`
	DoneTasks        int `json:"doneTasks"`
	InProgressTasks  int `json:"inProgressTasks"`
	BlockedTasks     int `json:"blockedTasks"`
	PendingDecisions int `json:"pendingDecisions"`
	OpenIssues       int `json:"openIssues"`
	TotalAcceptance  int `json:"totalAcceptance"`
	DoneAcceptance   int `json:"doneAcceptance"`
	NeedsHuman       int `json:"needsHuman"`
}

// SpaceSessionBoard represents the first-class session control document (BOARD.md).
type SpaceSessionBoard struct {
	SpaceID   string            `json:"spaceId"`
	SessionID string            `json:"sessionId"`
	Path      string            `json:"path"`
	Markdown  string            `json:"markdown"`
	Hash      string            `json:"hash"`
	Revision  uint64            `json:"revision,omitempty"`
	UpdatedAt int64             `json:"updatedAt"`
	Data      SpaceBoardData    `json:"data"`
	Summary   SpaceBoardSummary `json:"summary"`
}

// SpaceBoardTaskPatch upserts or removes one task on BOARD.md.
type SpaceBoardTaskPatch struct {
	ID     string  `json:"id,omitempty"`
	Title  *string `json:"title,omitempty"`
	Owner  *string `json:"owner,omitempty"`
	Status *string `json:"status,omitempty"`
	Note   *string `json:"note,omitempty"`
	Detail *string `json:"detail,omitempty"`
	Remove bool    `json:"remove,omitempty"`
}

// SpaceBoardDecisionPatch upserts or removes one approval/decision item on BOARD.md.
type SpaceBoardDecisionPatch struct {
	ID         string  `json:"id,omitempty"`
	Title      *string `json:"title,omitempty"`
	Status     *string `json:"status,omitempty"`
	Summary    *string `json:"summary,omitempty"`
	Detail     *string `json:"detail,omitempty"`
	Resolution *string `json:"resolution,omitempty"`
	Remove     bool    `json:"remove,omitempty"`
}

// SpaceBoardIssuePatch upserts or removes one issue/verification item on BOARD.md.
type SpaceBoardIssuePatch struct {
	ID           string  `json:"id,omitempty"`
	Title        *string `json:"title,omitempty"`
	Owner        *string `json:"owner,omitempty"`
	Status       *string `json:"status,omitempty"`
	Detail       *string `json:"detail,omitempty"`
	Verification *string `json:"verification,omitempty"`
	Remove       bool    `json:"remove,omitempty"`
}

// SpaceBoardAcceptancePatch upserts or removes one acceptance checklist item on BOARD.md.
type SpaceBoardAcceptancePatch struct {
	ID      string  `json:"id,omitempty"`
	Title   *string `json:"title,omitempty"`
	Checked *bool   `json:"checked,omitempty"`
	Note    *string `json:"note,omitempty"`
	Detail  *string `json:"detail,omitempty"`
	Remove  bool    `json:"remove,omitempty"`
}

// SpaceBoardPatch applies atomic structured updates to a session's BOARD.md.
type SpaceBoardPatch struct {
	Goal       *string                     `json:"goal,omitempty"`
	Tasks      []SpaceBoardTaskPatch       `json:"tasks,omitempty"`
	Decisions  []SpaceBoardDecisionPatch   `json:"decisions,omitempty"`
	Issues     []SpaceBoardIssuePatch      `json:"issues,omitempty"`
	Acceptance []SpaceBoardAcceptancePatch `json:"acceptance,omitempty"`
}

// SpaceInput carries user-editable fields when creating or updating a Space.
type SpaceInput struct {
	Name                  string                         `json:"name"`
	Description           string                         `json:"description,omitempty"`
	Cwd                   string                         `json:"cwd,omitempty"`
	LeaderMode            string                         `json:"leaderMode,omitempty"` // "agent" | "bot"
	LeaderName            string                         `json:"leaderName,omitempty"`
	LeaderAvatar          string                         `json:"leaderAvatar,omitempty"`
	LeaderAgentID         string                         `json:"leaderAgentId,omitempty"`
	LeaderModelConfigID   string                         `json:"leaderModelConfigId,omitempty"`
	LeaderModelValue      string                         `json:"leaderModelValue,omitempty"`
	LeaderThoughtConfigID string                         `json:"leaderThoughtConfigId,omitempty"`
	LeaderThoughtValue    string                         `json:"leaderThoughtValue,omitempty"`
	LeadBotID             string                         `json:"leadBotId,omitempty"`
	MemberBotIDs          []string                       `json:"memberBotIds"`
	MemberOverrides       map[string]SpaceMemberOverride `json:"memberOverrides,omitempty"`
	AutoAllow             *bool                          `json:"autoAllow,omitempty"`
	ApproveDispatch       bool                           `json:"approveDispatch,omitempty"`
	WorktreeMode          string                         `json:"worktreeMode,omitempty"` // "" | "auto" | "isolated" | "shared"
	MaxRoleWorkers        int                            `json:"maxRoleWorkers,omitempty"`
	MaxSessionWorkers     int                            `json:"maxSessionWorkers,omitempty"`
	LeaderPrompt          *string                        `json:"leaderPrompt,omitempty"` // optional initial/updated LEADER.md content
}

// SpaceFiles holds a space's on-disk SOUL.md, MEMORY.md, LEADER.md and auto-generated ROSTER.md.
type SpaceFiles struct {
	SpaceID    string `json:"spaceId"`
	Dir        string `json:"dir"`
	Soul       string `json:"soul"`
	Memory     string `json:"memory"`
	Roster     string `json:"roster"`
	Leader     string `json:"leader"`
	SoulPath   string `json:"soulPath"`
	MemoryPath string `json:"memoryPath"`
	RosterPath string `json:"rosterPath"`
	LeaderPath string `json:"leaderPath"`
}

// SpaceMemberLive reports the live session state of one bot inside a space.
// Parallel instances of a member are separate entries that share its BotID.
type SpaceMemberLive struct {
	BotID           string  `json:"botId"`
	BotName         string  `json:"botName"`
	WorkerID        string  `json:"workerId,omitempty"` // "<botId>~<slot>"; empty for the main instance
	InstanceName    string  `json:"instanceName,omitempty"`
	AgentID         string  `json:"agentId"`
	AgentName       string  `json:"agentName"`
	Model           string  `json:"model,omitempty"`
	ModelValue      string  `json:"modelValue,omitempty"`
	Thought         string  `json:"thought,omitempty"`
	ThoughtValue    string  `json:"thoughtValue,omitempty"`
	IsLead          bool    `json:"isLead"`
	Status          string  `json:"status"` // idle | connecting | ready | running | error
	Error           string  `json:"error,omitempty"`
	Pending         int     `json:"pending,omitempty"`
	PendingRequests []Event `json:"pendingRequests,omitempty"`
	Queued          int     `json:"queued,omitempty"` // invokes waiting in the member's queue
	ActiveRunID     string  `json:"activeRunId,omitempty"`
	Cancelling      bool    `json:"cancelling,omitempty"` // stop requested; clicking again force-kills session
	WorktreePath    string  `json:"worktreePath,omitempty"`
	WorktreeBranch  string  `json:"worktreeBranch,omitempty"`
	Task            string  `json:"task,omitempty"`     // one-line preview of the running task
	Sleeping        bool    `json:"sleeping,omitempty"` // idle parallel instance whose agent is not running
}

// SpaceDispatchEntry describes one proposed or active task assigned to a member.
type SpaceDispatchEntry struct {
	RunID        string `json:"runId"`
	BotID        string `json:"botId"`
	BotName      string `json:"botName"`
	WorkerID     string `json:"workerId,omitempty"` // targeted parallel instance; empty for the main one
	InstanceName string `json:"instanceName,omitempty"`
	Task         string `json:"task"`
	Strategy     string `json:"strategy,omitempty"` // "" (queue) | "interrupt" | "spawn"
	// StrategyLocked marks a strategy the user picked, which must not be
	// downgraded to another one.
	StrategyLocked bool `json:"strategyLocked,omitempty"`
	// Handoff is background the Leader wrote for the target.
	Handoff string `json:"handoff,omitempty"`
	// sequential marks a task the Leader explicitly asked to queue.
	sequential bool
}

// SpacePendingDispatch holds a Leader's proposed dispatch batch waiting for user approval.
type SpacePendingDispatch struct {
	ID          string               `json:"id"`
	LeaderBotID string               `json:"leaderBotId"`
	LeaderName  string               `json:"leaderName"`
	CreatedAt   int64                `json:"createdAt"`
	Entries     []SpaceDispatchEntry `json:"entries"`
}

// SpaceQueuedTask is a read-only summary of one pending invoke waiting in a member's queue.
type SpaceQueuedTask struct {
	RunID        string `json:"runId"`
	BotID        string `json:"botId"`
	BotName      string `json:"botName"`
	WorkerID     string `json:"workerId,omitempty"`
	InstanceName string `json:"instanceName,omitempty"`
	Source       string `json:"source"`
	Preview      string `json:"preview"`
	DispatchedBy string `json:"dispatchedBy,omitempty"`
	Position     int    `json:"position"`
	MessageID    string `json:"messageId,omitempty"`
	TriggerSeq   int64  `json:"triggerSeq,omitempty"`
}

// SpaceRunLease tracks ownership and liveness of an active Space bot run on disk
// so restarts and background sweepers can reclaim orphaned/expired runs safely.
type SpaceRunLease struct {
	RunID       string `json:"runId"`
	BotID       string `json:"botId"`
	WorkerID    string `json:"workerId,omitempty"`
	BotName     string `json:"botName,omitempty"`
	BootID      string `json:"bootId"`
	BatchID     string `json:"batchId,omitempty"`
	Source      string `json:"source,omitempty"`
	StartedAt   int64  `json:"startedAt"`
	HeartbeatAt int64  `json:"heartbeatAt"`
	ExpiresAt   int64  `json:"expiresAt"`
}

// SpaceWorkerWorktree summarizes an isolated Git worktree allocated to a Space worker.
type SpaceWorkerWorktree struct {
	BotID       string               `json:"botId"`
	WorkerID    string               `json:"workerId,omitempty"`
	BotName     string               `json:"botName"`
	Path        string               `json:"path"`
	Repo        string               `json:"repo"`
	Branch      string               `json:"branch"`
	BaseBranch  string               `json:"baseBranch"`
	CommitCount int                  `json:"commitCount"`
	Files       []WorktreeFileChange `json:"files"`
	HasChanges  bool                 `json:"hasChanges"`
	Exists      bool                 `json:"exists"`
}

// SpaceResourceClaim represents a file or task-level claim held by a Space worker.
type SpaceResourceClaim struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`     // file | task
	Resource   string `json:"resource"` // normalized relative path or task key
	BotID      string `json:"botId"`
	WorkerID   string `json:"workerId,omitempty"`
	BotName    string `json:"botName,omitempty"`
	RunID      string `json:"runId,omitempty"`
	BatchID    string `json:"batchId,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	AcquiredAt int64  `json:"acquiredAt"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// SpaceArtifactRef identifies a large payload stored outside the event stream.
type SpaceArtifactRef struct {
	ArtifactID  string `json:"artifactId"`
	Path        string `json:"path"`
	MIMEType    string `json:"mimeType"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Compression string `json:"compression,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

// SpaceArtifact is the desktop/API representation of a lazily loaded artifact.
type SpaceArtifact struct {
	Ref  SpaceArtifactRef `json:"ref"`
	Data string           `json:"data"`
}

// SpaceStorageState identifies the authoritative transcript format for a session.
type SpaceStorageState string

const (
	SpaceStorageLegacy    SpaceStorageState = "legacy"
	SpaceStorageMigrating SpaceStorageState = "migrating"
	SpaceStorageV2        SpaceStorageState = "v2"
	SpaceStorageFailed    SpaceStorageState = "failed"
)

// SpaceSessionManifest is the small, authoritative entry point for a v2 session.
type SpaceSessionManifest struct {
	SchemaVersion      int                      `json:"schemaVersion"`
	SpaceID            string                   `json:"spaceId"`
	SessionID          string                   `json:"sessionId"`
	Name               string                   `json:"name"`
	Preview            string                   `json:"preview,omitempty"`
	Archived           bool                     `json:"archived,omitempty"`
	CreatedAt          int64                    `json:"createdAt"`
	UpdatedAt          int64                    `json:"updatedAt"`
	LatestSeq          int64                    `json:"latestSeq"`
	LatestItemID       string                   `json:"latestItemId,omitempty"`
	IndexHead          string                   `json:"indexHead,omitempty"`
	FirstPage          string                   `json:"firstPage,omitempty"`
	OpenRuns           []SpaceOpenRun           `json:"openRuns,omitempty"`
	PendingPermissions []SpacePendingPermission `json:"pendingPermissions,omitempty"`
	StorageState       SpaceStorageState        `json:"storageState"`
	PersistenceError   string                   `json:"persistenceError,omitempty"`
}

// SpaceShardRef points at a session-relative immutable or active shard.
type SpaceShardRef struct {
	Path          string          `json:"path"`
	Size          int64           `json:"size"`
	SHA256        string          `json:"sha256,omitempty"`
	Encoding      string          `json:"encoding"`
	SchemaVersion int             `json:"schemaVersion"`
	Sealed        bool            `json:"sealed"`
	Parts         []SpaceShardRef `json:"parts,omitempty"`
	Offset        int64           `json:"offset,omitempty"`
	Length        int64           `json:"length,omitempty"`
}

// SpaceIndexItem summarizes one independently displayable transcript item.
type SpaceIndexItem struct {
	ItemID               string        `json:"itemId"`
	Kind                 string        `json:"kind"` // user | bot_run | notice
	SeqStart             int64         `json:"seqStart"`
	SeqEnd               int64         `json:"seqEnd"`
	T                    int64         `json:"t"`
	UpdatedAt            int64         `json:"updatedAt"`
	BotID                string        `json:"botId,omitempty"`
	BotName              string        `json:"botName,omitempty"`
	WorkerID             string        `json:"workerId,omitempty"`
	InstanceName         string        `json:"instanceName,omitempty"`
	Preview              string        `json:"preview,omitempty"`
	Status               string        `json:"status,omitempty"`
	Shard                SpaceShardRef `json:"shard"`
	HasArtifacts         bool          `json:"hasArtifacts,omitempty"`
	TriggerMessageID     string        `json:"triggerMessageId,omitempty"`
	CancelledMessageIDs  []string      `json:"cancelledMessageIds,omitempty"`
	CancelledMessageSeqs []int64       `json:"cancelledMessageSeqs,omitempty"`
}

// SpaceIndexPage is a bounded, ordered page of top-level item summaries.
type SpaceIndexPage struct {
	PageID    string           `json:"pageId"`
	SpaceID   string           `json:"spaceId"`
	SessionID string           `json:"sessionId"`
	SeqStart  int64            `json:"seqStart"`
	SeqEnd    int64            `json:"seqEnd"`
	PrevPage  string           `json:"prevPage,omitempty"`
	NextPage  string           `json:"nextPage,omitempty"`
	Items     []SpaceIndexItem `json:"items"`
	Sealed    bool             `json:"sealed"`
	SHA256    string           `json:"sha256,omitempty"`
	Ref       SpaceShardRef    `json:"ref"`
}

// SpaceShard is the canonical event set for one index item.
type SpaceShard struct {
	Item   SpaceIndexItem `json:"item"`
	Events []Event        `json:"events"`
}

// SpaceToolDetailRef identifies a large tool payload stored outside the shard.
type SpaceToolDetailRef struct {
	ToolCallID string `json:"toolCallId"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
}

// SpaceToolDetail is the lazily loaded payload for one tool call.
type SpaceToolDetail struct {
	ToolCallID string         `json:"toolCallId"`
	Data       map[string]any `json:"data"`
}

// SpaceOpenRun is the bounded manifest summary of an unfinished bot run.
type SpaceOpenRun struct {
	RunID        string `json:"runId"`
	BotID        string `json:"botId,omitempty"`
	BotName      string `json:"botName,omitempty"`
	WorkerID     string `json:"workerId,omitempty"`
	InstanceName string `json:"instanceName,omitempty"`
	ItemID       string `json:"itemId"`
	SeqStart     int64  `json:"seqStart"`
	UpdatedAt    int64  `json:"updatedAt"`
}

// SpacePendingPermission keeps unresolved permissions independent of rendering.
type SpacePendingPermission struct {
	RequestID  string `json:"requestId"`
	RunID      string `json:"runId,omitempty"`
	BotID      string `json:"botId,omitempty"`
	WorkerID   string `json:"workerId,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Title      string `json:"title,omitempty"`
	UpdatedAt  int64  `json:"updatedAt"`
}

// SpaceIndexPageResult is a cursor-based index query response.
type SpaceIndexPageResult struct {
	Page          *SpaceIndexPage  `json:"page,omitempty"`
	Items         []SpaceIndexItem `json:"items"`
	LatestSeq     int64            `json:"latestSeq"`
	HasMore       bool             `json:"hasMore"`
	NextBeforeSeq int64            `json:"nextBeforeSeq,omitempty"`
}

// SpaceResumeResult returns complete canonical items changed after a cursor.
type SpaceResumeResult struct {
	LatestSeq     int64            `json:"latestSeq"`
	Items         []SpaceIndexItem `json:"items"`
	Shards        []SpaceShard     `json:"shards"`
	NextAfterSeq  int64            `json:"nextAfterSeq,omitempty"`
	Complete      bool             `json:"complete"`
	ResetRequired bool             `json:"resetRequired,omitempty"`
}

// SpaceDetail is a space with one session's paged transcript metadata and live member states.
type SpaceDetail struct {
	Space             Space                  `json:"space"`
	Session           SpaceSession           `json:"session"`
	Sessions          []SpaceSession         `json:"sessions"`
	Members           []SpaceMemberLive      `json:"members"`
	PendingDispatches []SpacePendingDispatch `json:"pendingDispatches,omitempty"`
	QueuedTasks       []SpaceQueuedTask      `json:"queuedTasks,omitempty"`
	Board             *SpaceSessionBoard     `json:"board,omitempty"`
	Manifest          *SpaceSessionManifest  `json:"manifest,omitempty"`
	IndexPage         *SpaceIndexPage        `json:"indexPage,omitempty"`
	Items             []SpaceIndexItem       `json:"items,omitempty"`
	LatestSeq         int64                  `json:"latestSeq"`
	IndexHead         string                 `json:"indexHead,omitempty"`
	HasMore           bool                   `json:"hasMore"`
	NextBeforeSeq     int64                  `json:"nextBeforeSeq,omitempty"`
	StorageState      SpaceStorageState      `json:"storageState,omitempty"`
	Events            []Event                `json:"events,omitempty"` // legacy/failed compatibility only
}

// SpaceMemberState tracks per-member ACP session and lazy sync cursors on disk.
type SpaceMemberState struct {
	BotID               string `json:"botId"`
	WorkerID            string `json:"workerId,omitempty"` // set for parallel instances only
	AcpSessionID        string `json:"acpSessionId,omitempty"`
	SessionCwd          string `json:"sessionCwd,omitempty"`
	WorktreePath        string `json:"worktreePath,omitempty"`
	WorktreeRepo        string `json:"worktreeRepo,omitempty"`
	WorktreeBranch      string `json:"worktreeBranch,omitempty"`
	WorktreeBase        string `json:"worktreeBase,omitempty"`
	LastSeenSeq         int64  `json:"lastSeenSeq"`
	SnapshotSeq         int64  `json:"snapshotSeq,omitempty"`
	PendingPeerDeltaSeq int64  `json:"pendingPeerDeltaSeq,omitempty"`
	SoulHash            string `json:"soulHash,omitempty"`
	MemoryHash          string `json:"memoryHash,omitempty"`
	SessionMemoryHash   string `json:"sessionMemoryHash,omitempty"`
	SessionBoardHash    string `json:"sessionBoardHash,omitempty"`
	RosterHash          string `json:"rosterHash,omitempty"`
	LeaderHash          string `json:"leaderHash,omitempty"`
	BotFilesHash        string `json:"botFilesHash,omitempty"`
	RulesHash           string `json:"rulesHash,omitempty"`
	// Closed marks a closed parallel instance, kept only for its worktree.
	Closed bool `json:"closed,omitempty"`
}

// BotFiles holds a bot's on-disk SOUL.md and MEMORY.md contents and paths.
type BotFiles struct {
	BotID      string `json:"botId"`
	Dir        string `json:"dir"`
	Soul       string `json:"soul"`
	Memory     string `json:"memory"`
	SoulPath   string `json:"soulPath"`
	MemoryPath string `json:"memoryPath"`
	// memoryReadOnly tells a parallel instance not to write the bot's MEMORY.md,
	// which its main instance owns.
	memoryReadOnly bool
}

// AgentOverride changes how a built-in agent launches.
type AgentOverride struct {
	Disabled bool              `json:"disabled,omitempty"`
	Command  string            `json:"command,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
}

// CustomAgent is any other program speaking ACP over stdio.
type CustomAgent struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

// AgentInfo is an agent the user may start a conversation with.
type AgentInfo struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Command      string            `json:"command"`
	Args         []string          `json:"args"`
	Env          map[string]string `json:"env,omitempty"`
	Homepage     string            `json:"homepage,omitempty"`
	Probe        string            `json:"probe"`
	LoginCommand string            `json:"loginCommand,omitempty"`
	// Available is whether the agent's CLI was found on the PATH.
	Available bool `json:"available"`
	// Resolved is where it was found.
	Resolved string `json:"resolved,omitempty"`
	Custom   bool   `json:"custom,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

type preset struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Command      string   `json:"command"`
	Args         []string `json:"args"`
	Probe        string   `json:"probe"`
	Homepage     string   `json:"homepage"`
	LoginCommand string   `json:"loginCommand,omitempty"`
}

// Meta describes a conversation in the sidebar.
type Meta struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	TitleLocked     bool   `json:"titleLocked,omitempty"`
	AgentID         string `json:"agentId"`
	AgentName       string `json:"agentName"`
	Cwd             string `json:"cwd"`
	Worktree        bool   `json:"worktree,omitempty"`
	WorktreeRepo    string `json:"worktreeRepo,omitempty"`
	WorktreeBranch  string `json:"worktreeBranch,omitempty"`
	WorktreeBase    string `json:"worktreeBase,omitempty"`
	BotID           string `json:"botId,omitempty"`
	BotName         string `json:"botName,omitempty"`
	ScheduleJobID   string `json:"scheduleJobId,omitempty"`
	ScheduleJobName string `json:"scheduleJobName,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	Pinned          bool   `json:"pinned,omitempty"`
	Archived        bool   `json:"archived,omitempty"`
	// AcpSessionID is the agent's own session id, to resume with session/load.
	AcpSessionID string `json:"acpSessionId,omitempty"`
	// ModelConfigID/ModelValue remember the model picked for this conversation.
	// ACP keeps the choice only in the live session, so it must be re-applied
	// whenever the session is opened fresh (restart, failed resume, new session).
	ModelConfigID   string `json:"modelConfigId,omitempty"`
	ModelValue      string `json:"modelValue,omitempty"`
	ThoughtConfigID string `json:"thoughtConfigId,omitempty"`
	ThoughtValue    string `json:"thoughtValue,omitempty"`
	// PendingHandoff marks that the conversation switched to another agent and
	// the next prompt should prepend a structured summary of prior turns.
	PendingHandoff bool   `json:"pendingHandoff,omitempty"`
	Preview        string `json:"preview,omitempty"`

	// PendingFork marks that the conversation was just forked: its transcript
	// was copied, but the ACP session is new, so the next prompt prepends the
	// copied turns as <fork-context>.
	PendingFork bool `json:"pendingFork,omitempty"`
	// PendingImport marks a conversation brought in from an .xchat package.
	// Its ACP session is new, so the first prompt prepends a bounded history
	// summary as <import-context> and then clears this marker.
	PendingImport bool `json:"pendingImport,omitempty"`
	// ImportedAt/ImportedFrom mark imported history for the sidebar and for
	// import provenance. ImportedCwd remembers the source working directory
	// even when it could not be mapped on this machine.
	ImportedAt   int64  `json:"importedAt,omitempty"`
	ImportedFrom string `json:"importedFrom,omitempty"`
	ImportedCwd  string `json:"importedCwd,omitempty"`
	// ForkedFrom is the parent conversation id and ForkedFromTurnID the turn
	// (user_message id) the fork was cut at. The parent is never modified, so
	// the pair survives even after the parent is deleted.
	ForkedFrom       string `json:"forkedFrom,omitempty"`
	ForkedFromTurnID string `json:"forkedFromTurnId,omitempty"`
	// Status is live state, not stored: idle | connecting | ready | running | error.
	Status string `json:"status"`
	// Pending is how many permission requests wait on the user.
	Pending int `json:"pending,omitempty"`
	// Ephemeral marks a btw (旁聊) thread: its meta and transcript live only in
	// memory. It is never written to index.json / conversations/, never listed
	// in Bootstrap, and disappears when its tab closes or the host exits.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// BtwParentID is the main conversation an ephemeral btw thread belongs to.
	BtwParentID string `json:"btwParentId,omitempty"`
	// TaskID / TaskCredentialID mark conversations created by the external
	// Agent-to-Machine gateway (RFC 0003). Non-gateway mutation APIs are
	// guarded while TaskID is set.
	TaskID           string `json:"taskId,omitempty"`
	TaskCredentialID string `json:"taskCredentialId,omitempty"`
}

// Conversation is a conversation with its transcript and live state.
type Conversation struct {
	Meta     Meta      `json:"meta"`
	Events   []Event   `json:"events"`
	Live     LiveState `json:"live"`
	Epoch    string    `json:"epoch"`
	Revision uint64    `json:"revision"`
}

// LiveState is what the connected agent session offers right now.
type LiveState struct {
	Status          string        `json:"status"`
	Error           string        `json:"error,omitempty"`
	AgentInfo       *AgentVersion `json:"agentInfo"`
	Capabilities    Capabilities  `json:"capabilities"`
	Modes           *Modes        `json:"modes"`
	ConfigOptions   []any         `json:"configOptions"`
	Commands        []Command     `json:"commands"`
	Usage           Event         `json:"usage,omitempty"`
	Resumed         bool          `json:"resumed"`
	TurnStartedAt   int64         `json:"turnStartedAt,omitempty"`
	PendingRequests []Event       `json:"pendingRequests,omitempty"`
	PendingSteer    []Block       `json:"pendingSteer,omitempty"`
}

// PendingPermission is a snapshot of an unresolved permission_request across
// Chat, Bot, or Space sessions, delivered in Bootstrap so the global
// notification panel can display and approve requests without opening each
// conversation first.
type PendingPermission struct {
	Scope          string `json:"scope"` // "chat" | "bot" | "space"
	ConversationID string `json:"conversationId,omitempty"`
	SpaceID        string `json:"spaceId,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	BotID          string `json:"botId,omitempty"`
	WorkerID       string `json:"workerId,omitempty"`
	BotName        string `json:"botName,omitempty"`
	Title          string `json:"title,omitempty"`
	AgentID        string `json:"agentId,omitempty"`
	AgentName      string `json:"agentName,omitempty"`
	RequestID      string `json:"requestId"`
	Event          Event  `json:"event"`
}

type AgentVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Capabilities struct {
	LoadSession     bool `json:"loadSession"`
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
	// Fork is ACP `session/fork`: a fresh session copied from an existing
	// session's full history. Only fork-capable agents offer btw (旁聊).
	Fork bool `json:"fork"`
}

type Modes struct {
	CurrentModeID  string `json:"currentModeId"`
	AvailableModes []Mode `json:"availableModes"`
}

type Mode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SkillInfo describes a local skill discovered from SKILL.md.
type SkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"` // "project" | "user"
	Path        string `json:"path,omitempty"`
}

// AgentUpdateProgress reports real-time progress while upgrading agents.
type AgentUpdateProgress struct {
	Stage     string `json:"stage"` // inspecting | upgrading | verifying | reshim | done
	AgentID   string `json:"agentId,omitempty"`
	AgentName string `json:"agentName,omitempty"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	Percent   int    `json:"percent"`
	Message   string `json:"message,omitempty"`
	// Line is one line of the running command's output, appended to the log
	// the page shows under the agent.
	Line   string             `json:"line,omitempty"`
	Result *AgentUpdateResult `json:"result,omitempty"`
}

// SpaceSessionDone reports that a space session has settled to idle after a run chain.
type SpaceSessionDone struct {
	Outcome string `json:"outcome"` // done | error
	BotID   string `json:"botId,omitempty"`
	BotName string `json:"botName,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Push is what the host tells the pages, as the "push" event.
type Push struct {
	Kind                   string                 `json:"kind"` // events | live | meta | removed | focus | settings | agent_update | term_out | term_exit | space_events | space_meta | space_live | space_done | space_board | space_session_removed | space_removed | editor_open | editor_sync | remote_status | schedule_update | transfer
	Seq                    uint64                 `json:"seq,omitempty"`
	PushEpoch              string                 `json:"pushEpoch,omitempty"`
	ConversationID         string                 `json:"conversationId,omitempty"`
	Epoch                  string                 `json:"epoch,omitempty"`
	Revision               uint64                 `json:"revision,omitempty"`
	SpaceID                string                 `json:"spaceId,omitempty"`
	SessionID              string                 `json:"sessionId,omitempty"`
	Events                 []Event                `json:"events,omitempty"`
	Live                   *LiveState             `json:"live,omitempty"`
	Meta                   *Meta                  `json:"meta,omitempty"`
	Space                  *Space                 `json:"space,omitempty"`
	SpaceMembers           []SpaceMemberLive      `json:"spaceMembers,omitempty"`
	SpacePendingDispatches []SpacePendingDispatch `json:"spacePendingDispatches,omitempty"`
	SpaceQueuedTasks       []SpaceQueuedTask      `json:"spaceQueuedTasks,omitempty"`
	SpaceDone              *SpaceSessionDone      `json:"spaceDone,omitempty"`
	SpaceBoard             *SpaceSessionBoard     `json:"spaceBoard,omitempty"`
	Settings               *Settings              `json:"settings,omitempty"`
	AgentUpdate            *AgentUpdateProgress   `json:"agentUpdate,omitempty"`
	TermOut                *TermOut               `json:"termOut,omitempty"`
	TermExit               *TermExit              `json:"termExit,omitempty"`
	EditorOpen             *EditorOpenRequest     `json:"editorOpen,omitempty"`
	EditorSync             *EditorSyncEvent       `json:"editorSync,omitempty"`
	RemoteStatus           *RemoteStatus          `json:"remoteStatus,omitempty"`
	ScheduleJob            *ScheduledJob          `json:"scheduleJob,omitempty"`
	ScheduleRemovedID      string                 `json:"scheduleRemovedId,omitempty"`
	Transfer               *TransferJob           `json:"transfer,omitempty"`
}

// EditorOpenRequest asks the detached desktop editor window to open or focus a file tab.
type EditorOpenRequest struct {
	Seq           int64  `json:"seq,omitempty"`
	Cwd           string `json:"cwd"`
	Path          string `json:"path"`
	Pin           bool   `json:"pin,omitempty"`
	Line          int    `json:"line,omitempty"`
	Column        int    `json:"column,omitempty"`
	Length        int    `json:"length,omitempty"`
	ReloadIfClean bool   `json:"reloadIfClean,omitempty"`
}

// EditorSyncEvent coordinates state between the main window and detached editor window.
type EditorSyncEvent struct {
	Action  string `json:"action"` // rename | delete | cwd | reload | saved | reveal | state | closed
	Cwd     string `json:"cwd,omitempty"`
	Path    string `json:"path,omitempty"`
	NewPath string `json:"newPath,omitempty"`
	Count   int    `json:"count,omitempty"`
	Active  string `json:"active,omitempty"`
}

// WorkspaceNode describes a file or directory for the workspace file tree.
type WorkspaceNode struct {
	Title     string          `json:"title"`
	Path      string          `json:"path"`
	IsDir     bool            `json:"isDir,omitempty"`
	Truncated bool            `json:"truncated,omitempty"` // directory children were not scanned; load on expand
	Notice    bool            `json:"notice,omitempty"`    // non-interactive hint row (e.g. omitted entries)
	GitStatus string          `json:"gitStatus,omitempty"` // M | A | R | U
	Children  []WorkspaceNode `json:"children,omitempty"`
}

// WorkspaceFileInfo describes a workspace file and its streaming HTTP preview URL.
type WorkspaceFileInfo struct {
	URL      string `json:"url"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	ModTime  int64  `json:"modTime"`
}

// WorkspaceSearchOptions controls content search across a workspace directory.
type WorkspaceSearchOptions struct {
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	WholeWord     bool   `json:"wholeWord,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	Include       string `json:"include,omitempty"`
	Exclude       string `json:"exclude,omitempty"`
}

// WorkspaceSearchMatch describes a single matching line inside a workspace file.
// Column is 1-based UTF-16 offset on the original line; Start/End are 0-based
// UTF-16 offsets inside Text (trimmed snippet) for exact JS highlight slicing.
type WorkspaceSearchMatch struct {
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Length int    `json:"length"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Text   string `json:"text"`
}

// WorkspaceSearchFile groups content search matches for one workspace-relative file.
type WorkspaceSearchFile struct {
	Path    string                 `json:"path"`
	Matches []WorkspaceSearchMatch `json:"matches"`
}

// WorkspaceSearchResult is returned by Host.WorkspaceSearch.
type WorkspaceSearchResult struct {
	Files        []WorkspaceSearchFile `json:"files"`
	TotalMatches int                   `json:"totalMatches"`
	TotalFiles   int                   `json:"totalFiles"`
	Truncated    bool                  `json:"truncated,omitempty"`
}

// TermInfo describes a newly spawned PTY terminal session.
type TermInfo struct {
	ID    string `json:"id"`
	Cwd   string `json:"cwd"`
	Shell string `json:"shell"`
}

// TermOut carries a base64-encoded chunk of raw PTY output.
type TermOut struct {
	ID   string `json:"id"`
	Data string `json:"data"`
}

// TermExit reports that a PTY terminal session exited.
type TermExit struct {
	ID       string `json:"id"`
	ExitCode int    `json:"exitCode"`
}

// SteerResult reports how a steer request was delivered to an active session.
//   - "immediate": session was idle so the message started a normal turn.
//   - "in_turn": delivered mid-turn via an ACP steer extension without cancelling.
//   - "turn_boundary": queued for non-destructive tool/turn-boundary injection.
type SteerResult struct {
	Mode         string `json:"mode"` // immediate | in_turn | turn_boundary
	Injected     bool   `json:"injected"`
	PendingCount int    `json:"pendingCount,omitempty"`
}

// PushReplayResult is returned by ReplayPushes when a reconnecting client catches
// up from a global Push seq cursor.
type PushReplayResult struct {
	PushEpoch string `json:"pushEpoch"`
	LatestSeq uint64 `json:"latestSeq"`
	OldestSeq uint64 `json:"oldestSeq"`
	Truncated bool   `json:"truncated"`
	Pushes    []Push `json:"pushes"`
}

// Bootstrap is everything the page needs to draw its first frame.
type Bootstrap struct {
	Version string `json:"version"`
	// ExecutableName is the file name the app was launched from (for example
	// Vane.exe or the legacy x-chat.exe on Windows). The page uses it to warn
	// installs still running the legacy name that a future major release may
	// drop that launcher.
	ExecutableName     string              `json:"executableName,omitempty"`
	Platform           string              `json:"platform"`
	Mode               string              `json:"mode"` // desktop | web
	Hostname           string              `json:"hostname,omitempty"`
	Home               string              `json:"home"`
	ScratchDir         string              `json:"scratchDir,omitempty"`
	PushSeq            uint64              `json:"pushSeq,omitempty"`
	PushEpoch          string              `json:"pushEpoch,omitempty"`
	Settings           Settings            `json:"settings"`
	Agents             []AgentInfo         `json:"agents"`
	Conversations      []Meta              `json:"conversations"`
	Spaces             []Space             `json:"spaces"`
	Schedules          []ScheduledJob      `json:"schedules"`
	PendingPermissions []PendingPermission `json:"pendingPermissions,omitempty"`
	NodeVersion        string              `json:"nodeVersion"`
	NodeError          string              `json:"nodeError,omitempty"`
}

// DirListing is one directory of the folder picker.
type DirListing struct {
	Path   string   `json:"path"`
	Parent string   `json:"parent"`
	Dirs   []string `json:"dirs"`
	IsRepo bool     `json:"isRepo"`
	// Roots are the volumes the picker can go back to above Path: a Windows
	// drive root has no Parent, so without these the user is stranded on one drive.
	Roots []string `json:"roots"`
}

// GitInfo describes the git repository and local branches for a directory.
type GitInfo struct {
	IsRepo   bool     `json:"isRepo"`
	Branch   string   `json:"branch"`
	Branches []string `json:"branches"`
}

type WorktreeFileChange struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type WorktreeInfo struct {
	Path         string `json:"path"`
	Branch       string `json:"branch"`
	IsMain       bool   `json:"isMain"`
	Dirty        bool   `json:"dirty"`
	ChangedCount int    `json:"changedCount"`
}

type WorktreeStatus struct {
	Exists       bool                 `json:"exists"`
	Dirty        bool                 `json:"dirty"`
	ChangedCount int                  `json:"changedCount"`
	AheadCount   int                  `json:"aheadCount"`
	Branch       string               `json:"branch"`
	BaseBranch   string               `json:"baseBranch"`
	ChangedFiles []WorktreeFileChange `json:"changedFiles"`
}

// Block is one piece of a user's message (ACP ContentBlock).
type Block = map[string]any

// RuntimeOverview is an on-demand snapshot of managed runtime entities
// (sidecar, ACP agent adapters, built-in terminals, managed child processes,
// active installs, and running scheduled jobs) displayed in the Overview panel.
type RuntimeOverview struct {
	CapturedAt     int64               `json:"capturedAt"`
	SidecarPID     int                 `json:"sidecarPid,omitempty"`
	SidecarAlive   bool                `json:"sidecarAlive"`
	SidecarMemory  int64               `json:"sidecarMemoryKb,omitempty"`
	SidecarCPU     float64             `json:"sidecarCpuPercent,omitempty"`
	Adapters       []RuntimeAdapter    `json:"adapters"`
	Terminals      []RuntimeTerminal   `json:"terminals"`
	Processes      []RuntimeProcess    `json:"processes"`
	BtwThreads     []RuntimeBtwThread  `json:"btwThreads,omitempty"`
	ActiveInstalls []string            `json:"activeInstalls,omitempty"`
	ActiveJobs     []RuntimeJobSummary `json:"activeJobs,omitempty"`
	Warnings       []string            `json:"warnings,omitempty"`
}

// RuntimeAdapter describes one live ACP agent adapter process cached by sidecar.
type RuntimeAdapter struct {
	Key         string   `json:"key"`
	AgentID     string   `json:"agentId"`
	AgentName   string   `json:"agentName"`
	Cwd         string   `json:"cwd,omitempty"`
	Command     string   `json:"command,omitempty"`
	PID         int      `json:"pid,omitempty"`
	StartedAt   int64    `json:"startedAt,omitempty"`
	Users       int      `json:"users"`
	Idle        bool     `json:"idle"`
	SessionKeys []string `json:"sessionKeys"`
	CPUPercent  float64  `json:"cpuPercent,omitempty"`
	MemoryKB    int64    `json:"memoryKb,omitempty"`
	ElapsedSec  int64    `json:"elapsedSec,omitempty"`
	Ports       []int    `json:"ports,omitempty"`
}

// RuntimeTerminal describes one live built-in PTY terminal owned by Host.
type RuntimeTerminal struct {
	ID        string `json:"id"`
	Cwd       string `json:"cwd"`
	Shell     string `json:"shell"`
	PID       int    `json:"pid,omitempty"`
	StartedAt int64  `json:"startedAt,omitempty"`
	Closed    bool   `json:"closed"`
}

// RuntimeProcess describes one OS child process discovered under the host's
// managed roots (sidecar / ACP agent adapters / built-in terminals).
type RuntimeProcess struct {
	PID        int     `json:"pid"`
	PPID       int     `json:"ppid"`
	OwnerKind  string  `json:"ownerKind"`            // "adapter" | "terminal" | "sidecar"
	OwnerID    string  `json:"ownerId"`              // adapter key, terminal id, or "sidecar"
	SessionKey string  `json:"sessionKey,omitempty"` // uniquely attributed session key when available
	Name       string  `json:"name"`
	Command    string  `json:"command"`
	CPUPercent float64 `json:"cpuPercent,omitempty"`
	MemoryKB   int64   `json:"memoryKb,omitempty"`
	ElapsedSec int64   `json:"elapsedSec,omitempty"`
	Ports      []int   `json:"ports,omitempty"`
	Internal   bool    `json:"internal,omitempty"` // internal helper such as space MCP bridge
}

// RuntimeBtwThread links an ephemeral in-memory btw (旁聊) thread to its parent conversation.
type RuntimeBtwThread struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId"`
	Status   string `json:"status"`
	AgentID  string `json:"agentId,omitempty"`
}

// RuntimeJobSummary describes an actively running scheduled job.
type RuntimeJobSummary struct {
	JobID          string `json:"jobId"`
	Name           string `json:"name"`
	BotID          string `json:"botId"`
	ConversationID string `json:"conversationId,omitempty"`
	StartedAt      int64  `json:"startedAt,omitempty"`
}

// ------------------------------------------------------------ Agent Gateway (RFC 0003)

// AgentAccessPolicy configures the desktop-managed external Agent gateway.
// Stored separately in agent_access.json (never inside Settings).
type AgentAccessPolicy struct {
	Enabled             bool     `json:"enabled"`
	AllowRoots          []string `json:"allowRoots"`
	AllowedAgentIDs     []string `json:"allowedAgentIds"`
	PermissionMode      string   `json:"permissionMode"` // "passthrough" (default) | "auto"
	MaxConcurrentTasks  int      `json:"maxConcurrentTasks"`
	MaxSubmitsPerMinute int      `json:"maxSubmitsPerMinute"`
}

// AgentCredentialView is the safe UI representation of an Agent credential
// (token hashes are never exposed outside Go).
type AgentCredentialView struct {
	CredentialID string `json:"credentialId"`
	Name         string `json:"name"`
	CreatedAt    int64  `json:"createdAt"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	RevokedAt    int64  `json:"revokedAt,omitempty"`
	LastUsedAt   int64  `json:"lastUsedAt,omitempty"`
	Status       string `json:"status"` // active | unverified | revoked | expired
}

// AgentCredentialCreateResult returns the newly minted plaintext token ONCE
// together with the host identity & endpoints for MCP/CLI configuration.
type AgentCredentialCreateResult struct {
	Credential AgentCredentialView `json:"credential"`
	Token      string              `json:"token"`
	HostPubKey string              `json:"hostPubKey"`
	DeviceID   string              `json:"deviceId"`
	Endpoints  []RemoteEndpoint    `json:"endpoints"`
}

// AgentAccessStatus summarizes the desktop Agent Access configuration and live state.
type AgentAccessStatus struct {
	Policy                   AgentAccessPolicy     `json:"policy"`
	Credentials              []AgentCredentialView `json:"credentials"`
	RemoteEnabled            bool                  `json:"remoteEnabled"`
	RemoteRunning            bool                  `json:"remoteRunning"`
	HostPubKey               string                `json:"hostPubKey"`
	DeviceID                 string                `json:"deviceId"`
	Endpoints                []RemoteEndpoint      `json:"endpoints"`
	ActiveConnections        int                   `json:"activeConnections"`
	DesktopOnly              bool                  `json:"desktopOnly"`
	TamperWarning            string                `json:"tamperWarning,omitempty"`
	PolicyTamperWarning      string                `json:"policyTamperWarning,omitempty"`
	CredentialsTamperWarning string                `json:"credentialsTamperWarning,omitempty"`
}

// SubmitTaskRequest is the AgentGateway.Submit payload (RFC 0003 Section 4).
type SubmitTaskRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	AgentID        string `json:"agentId"`
	Cwd            string `json:"cwd"`
	Prompt         string `json:"prompt"`
	SourceTaskID   string `json:"sourceTaskId,omitempty"`
	Worktree       bool   `json:"worktree,omitempty"`
}

// TaskPermissionOption describes one selectable ACP permission option.
type TaskPermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once | allow_always | reject_once | reject_always | ...
}

// TaskPendingPermission is one pending ACP permission request surfaced to the
// token holder for passthrough approval.
type TaskPendingPermission struct {
	RequestID       string                 `json:"requestId"`
	ToolCallTitle   string                 `json:"toolCallTitle,omitempty"`
	ToolCallKind    string                 `json:"toolCallKind,omitempty"`
	Command         string                 `json:"command,omitempty"`
	FilePath        string                 `json:"filePath,omitempty"`
	Detail          string                 `json:"detail,omitempty"`
	DetailTruncated bool                   `json:"detailTruncated,omitempty"`
	Options         []TaskPermissionOption `json:"options"`
	CreatedAt       int64                  `json:"createdAt"`
}

// TaskSnapshot is the caller-visible state of one external Agent task.
type TaskSnapshot struct {
	TaskID                   string                  `json:"taskId"`
	State                    string                  `json:"state"` // queued | running | waiting_permission | succeeded | failed | cancelled
	StopReason               string                  `json:"stopReason,omitempty"`
	ConversationID           string                  `json:"conversationId"`
	AgentID                  string                  `json:"agentId"`
	Cwd                      string                  `json:"cwd"`
	Worktree                 bool                    `json:"worktree,omitempty"`
	WorktreeRepo             string                  `json:"worktreeRepo,omitempty"`
	WorktreeBranch           string                  `json:"worktreeBranch,omitempty"`
	WorktreeBase             string                  `json:"worktreeBase,omitempty"`
	SourceTaskID             string                  `json:"sourceTaskId,omitempty"`
	CreatedAt                int64                   `json:"createdAt"`
	EndedAt                  int64                   `json:"endedAt,omitempty"`
	FinalText                string                  `json:"finalText,omitempty"`
	FinalTextTruncated       bool                    `json:"finalTextTruncated,omitempty"`
	ChangedFiles             []string                `json:"changedFiles"`
	ChangedFilesTruncated    bool                    `json:"changedFilesTruncated,omitempty"`
	ChangedFilesNote         string                  `json:"changedFilesNote,omitempty"`
	PendingRequests          []TaskPendingPermission `json:"pendingRequests"`
	PendingRequestsTotal     int                     `json:"pendingRequestsTotal,omitempty"`
	PendingRequestsTruncated bool                    `json:"pendingRequestsTruncated,omitempty"`
	Error                    string                  `json:"error,omitempty"`
	Revision                 uint64                  `json:"revision"`
}

// RespondPermissionResult reports whether the caller's permission decision won
// the host-level first-writer-wins race.
type RespondPermissionResult struct {
	Applied           bool   `json:"applied"`
	State             string `json:"state"`
	EffectiveOptionID string `json:"effectiveOptionId,omitempty"`
	ResolvedBy        string `json:"resolvedBy,omitempty"` // external | local | auto
}

// ListTasksRequest filters AgentGateway.List results for the caller credential.
type ListTasksRequest struct {
	State string `json:"state,omitempty"`
	Limit int    `json:"limit,omitempty"`
}
