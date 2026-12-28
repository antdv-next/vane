// Types shared with the Go host (internal/host/types.go).

export type Status = "idle" | "connecting" | "ready" | "running" | "error";

export interface AgentOverride {
  disabled?: boolean;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
}

export interface CustomAgent {
  id: string;
  name: string;
  command: string;
  args: string[];
  env?: Record<string, string>;
}

export interface Bot {
  id: string;
  name: string;
  description?: string;
  avatar?: string;
  agentId: string;
  modelConfigId?: string;
  modelValue?: string;
  thoughtConfigId?: string;
  thoughtValue?: string;
  schedule?: string;
  prompt?: string;
  enabled: boolean;
  autoAllow?: boolean | null;
}

export type ScheduleSessionPolicy = "new_session" | "reuse_session";
export type ScheduleMisfirePolicy = "skip" | "run_once";
export type ScheduleNotifyPolicy = "on_error" | "always" | "never";
export type ScheduleRunStatus = "" | "running" | "ok" | "error" | "timeout" | "skipped_overlap" | "cancelled";

export interface ScheduledJob {
  id: string;
  targetType?: "bot" | "space";
  botId: string;
  name: string;
  enabled: boolean;
  schedule: string;
  timezone?: string;
  prompt: string;
  titleFormat?: string;
  sessionPolicy?: ScheduleSessionPolicy;
  misfirePolicy?: ScheduleMisfirePolicy;
  notifyPolicy?: ScheduleNotifyPolicy;
  timeoutSec?: number;
  maxConsecutiveFailures: number;
  nextRunAt?: number;
  lastRunAt?: number;
  lastStatus?: ScheduleRunStatus;
  lastError?: string;
  lastConversationId?: string;
  reuseConversationId?: string;
  consecutiveFailures?: number;
  autoPaused?: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface ScheduledJobInput {
  id?: string;
  targetType?: "bot" | "space";
  botId: string;
  name: string;
  enabled: boolean;
  schedule: string;
  timezone?: string;
  prompt: string;
  titleFormat?: string;
  sessionPolicy?: ScheduleSessionPolicy;
  misfirePolicy?: ScheduleMisfirePolicy;
  notifyPolicy?: ScheduleNotifyPolicy;
  timeoutSec?: number;
  maxConsecutiveFailures?: number;
}

export interface ScheduleRun {
  id: string;
  jobId: string;
  botId: string;
  trigger: "schedule" | "manual" | "misfire";
  status: Exclude<ScheduleRunStatus, "">;
  conversationId?: string;
  startedAt: number;
  finishedAt?: number;
  durationMs?: number;
  error?: string;
  summary?: string;
}

export interface SpaceMemberOverride {
  agentId?: string;
  modelConfigId?: string;
  modelValue?: string;
  thoughtConfigId?: string;
  thoughtValue?: string;
}

export interface Space {
  id: string;
  name: string;
  description?: string;
  cwd?: string;
  dir?: string;
  workspaceDir?: string;
  leaderMode?: "agent" | "bot";
  leaderName?: string;
  leaderAvatar?: string;
  leaderAgentId?: string;
  leaderModelConfigId?: string;
  leaderModelValue?: string;
  leaderThoughtConfigId?: string;
  leaderThoughtValue?: string;
  leadBotId?: string;
  memberBotIds: string[];
  memberOverrides?: Record<string, SpaceMemberOverride>;
  autoAllow?: boolean | null;
  approveDispatch?: boolean;
  worktreeMode?: "" | "auto" | "isolated" | "shared";
  /** Parallel instances of one member per session; unset means the default (3). */
  maxRoleWorkers?: number;
  /** Parallel instances per session, the Leader excluded; unset means the default (8). */
  maxSessionWorkers?: number;
  createdAt: number;
  updatedAt: number;
  pinned?: boolean;
  archived?: boolean;
  preview?: string;
  activeSessionId?: string;
  status: Status;
  runningBotIds?: string[];
  pending?: number;
  sessions?: SpaceSession[];
}

export interface SpaceSession {
  id: string;
  name: string;
  preview?: string;
  archived?: boolean;
  createdAt: number;
  updatedAt: number;
  dir?: string;
  workspaceDir?: string;
  boardSummary?: SpaceBoardSummary | null;
}

export interface SpaceBoardTask {
  id: string;
  title: string;
  owner?: string;
  status: "todo" | "in_progress" | "blocked" | "review" | "done" | string;
  note?: string;
  detail?: string;
}

export interface SpaceBoardDecision {
  id: string;
  title: string;
  status: "pending" | "approved" | "rejected" | string;
  summary?: string;
  detail?: string;
  resolution?: string;
}

export interface SpaceBoardIssue {
  id: string;
  title: string;
  status: "open" | "needs_verify" | "verified" | string;
  owner?: string;
  detail?: string;
  verification?: string;
}

export interface SpaceBoardAcceptance {
  id: string;
  title: string;
  checked: boolean;
  note?: string;
  detail?: string;
}

export interface SpaceBoardData {
  title?: string;
  preamble?: string;
  goal?: string;
  tasks: SpaceBoardTask[];
  decisions: SpaceBoardDecision[];
  issues: SpaceBoardIssue[];
  acceptance: SpaceBoardAcceptance[];
  sectionNotes?: Record<string, string>;
  extra?: string;
}

export interface SpaceBoardSummary {
  totalTasks: number;
  doneTasks: number;
  inProgressTasks: number;
  blockedTasks: number;
  pendingDecisions: number;
  openIssues: number;
  totalAcceptance: number;
  doneAcceptance: number;
  needsHuman: number;
}

export interface SpaceSessionBoard {
  spaceId: string;
  sessionId: string;
  path: string;
  markdown: string;
  hash: string;
  revision?: number;
  updatedAt: number;
  data: SpaceBoardData;
  summary: SpaceBoardSummary;
}

export interface SpaceBoardTaskPatch {
  id?: string;
  title?: string;
  owner?: string;
  status?: string;
  note?: string;
  detail?: string;
  remove?: boolean;
}

export interface SpaceBoardDecisionPatch {
  id?: string;
  title?: string;
  status?: string;
  summary?: string;
  detail?: string;
  resolution?: string;
  remove?: boolean;
}

export interface SpaceBoardIssuePatch {
  id?: string;
  title?: string;
  owner?: string;
  status?: string;
  detail?: string;
  verification?: string;
  remove?: boolean;
}

export interface SpaceBoardAcceptancePatch {
  id?: string;
  title?: string;
  checked?: boolean;
  note?: string;
  detail?: string;
  remove?: boolean;
}

export interface SpaceBoardPatch {
  goal?: string;
  tasks?: SpaceBoardTaskPatch[];
  decisions?: SpaceBoardDecisionPatch[];
  issues?: SpaceBoardIssuePatch[];
  acceptance?: SpaceBoardAcceptancePatch[];
}

export interface SpaceInput {
  name: string;
  description?: string;
  cwd?: string;
  leaderMode?: "agent" | "bot";
  leaderName?: string;
  leaderAvatar?: string;
  leaderAgentId?: string;
  leaderModelConfigId?: string;
  leaderModelValue?: string;
  leaderThoughtConfigId?: string;
  leaderThoughtValue?: string;
  leadBotId?: string;
  memberBotIds: string[];
  memberOverrides?: Record<string, SpaceMemberOverride>;
  autoAllow?: boolean | null;
  approveDispatch?: boolean;
  worktreeMode?: "" | "auto" | "isolated" | "shared";
  /** Parallel instances of one member per session; unset means the default (3). */
  maxRoleWorkers?: number;
  /** Parallel instances per session, the Leader excluded; unset means the default (8). */
  maxSessionWorkers?: number;
  leaderPrompt?: string | null;
}

export interface SpaceFiles {
  spaceId: string;
  dir: string;
  soul: string;
  memory: string;
  roster: string;
  leader: string;
  soulPath: string;
  memoryPath: string;
  rosterPath: string;
  leaderPath: string;
}

export interface SpaceSessionFiles {
  spaceId: string;
  sessionId: string;
  dir: string;
  workspaceDir: string;
  memory: string;
  memoryPath: string;
  board?: string;
  boardPath?: string;
}

export interface SpaceMemberLive {
  botId: string;
  botName: string;
  workerId?: string;
  instanceName?: string;
  agentId: string;
  agentName: string;
  model?: string;
  modelValue?: string;
  thought?: string;
  thoughtValue?: string;
  isLead: boolean;
  status: Status;
  error?: string;
  pending?: number;
  pendingRequests?: HostEvent[];
  queued?: number;
  activeRunId?: string;
  cancelling?: boolean;
  worktreePath?: string;
  worktreeBranch?: string;
  /** One-line preview of the running task. */
  task?: string;
  /** Idle parallel instance whose agent was shut down; it resumes with the next task. */
  sleeping?: boolean;
}

export interface SpaceWorkerWorktree {
  botId: string;
  workerId?: string;
  botName: string;
  path: string;
  repo: string;
  branch: string;
  baseBranch: string;
  commitCount: number;
  files: WorktreeFileChange[];
  hasChanges: boolean;
  exists: boolean;
}

export interface SpaceResourceClaim {
  id: string;
  kind: "file" | "task";
  resource: string;
  botId: string;
  workerId?: string;
  botName?: string;
  runId?: string;
  batchId?: string;
  worktree?: string;
  acquiredAt: number;
  expiresAt: number;
}

export interface SpacePendingDispatch {
  id: string;
  leaderBotId: string;
  leaderName: string;
  createdAt: number;
  entries: (SpaceDispatchEntry & { runId: string })[];
}

export interface SpaceQueuedTask {
  runId: string;
  botId: string;
  botName: string;
  workerId?: string;
  instanceName?: string;
  source: string;
  preview: string;
  dispatchedBy?: string;
  position: number;
  messageId?: string;
  triggerSeq?: number;
}

export interface SpaceMention {
  botId: string;
  botName: string;
  workerId?: string;
}

export interface SpaceDispatchEntry {
  runId?: string;
  botId: string;
  botName: string;
  workerId?: string;
  instanceName?: string;
  task: string;
  strategy?: SpaceSendStrategy;
}

/** How a space message treats a target that is already working. */
export type SpaceSendStrategy = "queue" | "interrupt" | "spawn";

export type SpaceEvent = {
  t?: number;
  seq?: number;
  eventId?: string;
  itemId?: string;
  runId?: string;
  botId?: string;
  botName?: string;
  workerId?: string;
  instanceName?: string;
} & (
  | { type: "user_message"; id: string; blocks: Block[]; mentions?: SpaceMention[]; strategy?: SpaceSendStrategy }
  | {
      type: "bot_run_start";
      runId: string;
      botId: string;
      botName: string;
      agentId?: string;
      agentName?: string;
      isLead?: boolean;
      source?: string;
      task?: string;
      dispatchedBy?: string;
      triggerMessageId?: string;
    }
  | {
      type: "bot_run_end";
      runId: string;
      botId: string;
      botName: string;
      stopReason: string;
      error?: string;
      durationMs?: number;
    }
  | {
      type: "space_dispatch";
      runId: string;
      botId: string;
      botName: string;
      batchId?: string;
      dispatches: SpaceDispatchEntry[];
    }
  | { type: "message_delta"; text: string }
  | { type: "thought_delta"; text: string }
  | { type: "tool_call" | "tool_call_update"; toolCall: ToolCall }
  | { type: "plan"; entries: PlanEntry[] }
  | {
      type: "permission_request";
      requestId: string;
      toolCall?: ToolCall;
      options: PermissionOption[];
      resolved?: { optionId: string | null; auto?: boolean };
    }
  | { type: "permission_resolved"; requestId: string; optionId: string | null; auto?: boolean }
  | {
      type: "notice";
      level: "info" | "warn" | "error";
      text: string;
      agentId?: string;
      agentName?: string;
      cancelledMessageIds?: string[];
      cancelledMessageSeqs?: number[];
    }
  | { type: "agent_error"; message: string }
);

export type SpaceStorageState = "legacy" | "migrating" | "v2" | "failed";

export interface SpaceShardRef {
  path: string;
  size: number;
  sha256?: string;
  encoding: string;
  schemaVersion: number;
  sealed: boolean;
  parts?: SpaceShardRef[];
  offset?: number;
  length?: number;
}

export interface SpaceIndexItem {
  itemId: string;
  kind: "user" | "bot_run" | "notice";
  seqStart: number;
  seqEnd: number;
  t: number;
  updatedAt: number;
  botId?: string;
  botName?: string;
  workerId?: string;
  instanceName?: string;
  preview?: string;
  status?: string;
  shard: SpaceShardRef;
  hasArtifacts?: boolean;
  triggerMessageId?: string;
  cancelledMessageIds?: string[];
  cancelledMessageSeqs?: number[];
}

export interface SpaceIndexPage {
  pageId: string;
  spaceId: string;
  sessionId: string;
  seqStart: number;
  seqEnd: number;
  prevPage?: string;
  nextPage?: string;
  items: SpaceIndexItem[];
  sealed: boolean;
  sha256?: string;
  ref: SpaceShardRef;
}

export interface SpaceShard {
  item: SpaceIndexItem;
  events: SpaceEvent[];
}

export interface SpaceToolDetail {
  toolCallId: string;
  data: Record<string, unknown>;
}

export interface SpaceOpenRun {
  runId: string;
  botId?: string;
  botName?: string;
  workerId?: string;
  instanceName?: string;
  itemId: string;
  seqStart: number;
  updatedAt: number;
}

export interface SpacePendingPermission {
  requestId: string;
  runId?: string;
  botId?: string;
  workerId?: string;
  toolCallId?: string;
  title?: string;
  updatedAt: number;
}

export interface SpaceSessionManifest {
  schemaVersion: number;
  spaceId: string;
  sessionId: string;
  name: string;
  preview?: string;
  archived?: boolean;
  createdAt: number;
  updatedAt: number;
  latestSeq: number;
  latestItemId?: string;
  indexHead?: string;
  firstPage?: string;
  openRuns?: SpaceOpenRun[];
  pendingPermissions?: SpacePendingPermission[];
  storageState: SpaceStorageState;
  persistenceError?: string;
}

export interface SpaceIndexPageResult {
  page?: SpaceIndexPage;
  items: SpaceIndexItem[];
  latestSeq: number;
  hasMore: boolean;
  nextBeforeSeq: number;
}

export interface SpaceResumeResult {
  latestSeq: number;
  items: SpaceIndexItem[];
  shards: SpaceShard[];
  nextAfterSeq: number;
  complete: boolean;
  resetRequired?: boolean;
}

export interface SpaceDetail {
  space: Space;
  session: SpaceSession;
  sessions: SpaceSession[];
  events?: SpaceEvent[] | null;
  members: SpaceMemberLive[];
  pendingDispatches?: SpacePendingDispatch[];
  queuedTasks?: SpaceQueuedTask[];
  board?: SpaceSessionBoard | null;
  manifest?: SpaceSessionManifest | null;
  indexPage?: SpaceIndexPage | null;
  items?: SpaceIndexItem[];
  latestSeq: number;
  indexHead?: string;
  hasMore: boolean;
  nextBeforeSeq: number;
  storageState?: SpaceStorageState;
}

export interface BotFiles {
  botId: string;
  dir: string;
  soul: string;
  memory: string;
  soulPath: string;
  memoryPath: string;
}

export interface ChatModelPref {
  configId: string;
  value: string;
}

export type SendKeyMode = "enter" | "modEnter" | "cmdEnter";

export type TerminalCursorStyle = "bar" | "block" | "underline";

export interface TerminalSettings {
  fontFamily?: string;
  fontSize?: number;
  lineHeight?: number;
  cursorStyle?: TerminalCursorStyle;
  cursorBlink?: boolean;
  scrollback?: number;
  shell?: string;
}

export interface Settings {
  theme: "system" | "light" | "dark";
  themeBackground?: "acrylic" | "solid";
  logoColor?: string;
  fileViewerMode?: "docked" | "floating";
  chatWidth?: number;
  sendKey: SendKeyMode;
  autoAllow: boolean;
  notifyNeedYou: boolean;
  notifyTurnDone: boolean;
  notifySound: boolean;
  notifyInApp: boolean;
  defaultAgent: string;
  chatModels?: Record<string, ChatModelPref>;
  recentDirs: string[] | null;
  pinnedProjects?: string[] | null;
  hiddenProjects?: string[] | null;
  projectSort?: "recent" | "manual";
  projectOrder?: string[] | null;
  nodePath?: string;
  agents: Record<string, AgentOverride>;
  customAgents: CustomAgent[] | null;
  bots?: Bot[] | null;
  remote?: RemoteSettings;
  terminal?: TerminalSettings;
}

export type RemoteWebhookPreset = "bark" | "ntfy" | "feishu" | "dingtalk" | "wecom" | "telegram" | "custom";

export interface RemoteWebhook {
  id: string;
  name: string;
  preset: RemoteWebhookPreset;
  url: string;
  secret?: string;
  enabled: boolean;
  onNeedYou: boolean;
  onTurnDone: boolean;
  includeDetails?: boolean;
}

export type RemoteAccessMode = "lan" | "cloudflared" | "custom" | "relay";

export interface RemoteSettings {
  enabled: boolean;
  mode?: RemoteAccessMode;
  lanHost?: string;
  deviceName?: string;
  listenAddr?: string;
  customUrl?: string;
  relayUrl?: string;
  relayToken?: string;
  cloudflaredEnabled?: boolean;
  webAppUrl?: string;
  webhooks?: RemoteWebhook[];
}

export type RemoteEndpointKind = "lan" | "tailscale" | "cloudflared" | "custom" | "relay";

export interface RemoteEndpoint {
  kind: RemoteEndpointKind;
  label: string;
  url: string;
  priority: number;
}

export interface AuthorizedClient {
  pubKey: string;
  fingerprint: string;
  name: string;
  pairedAt: number;
  lastSeenAt?: number;
  online?: boolean;
}

export interface PendingPair {
  id: string;
  pubKey: string;
  fingerprint: string;
  name: string;
  remoteAddr?: string;
  createdAt: number;
}

export interface ActivePairSession {
  code: string;
  expiresAt: number;
  payload: string;
  shareUrl?: string;
}

export interface RemoteStatus {
  enabled: boolean;
  running: boolean;
  error?: string;
  deviceId: string;
  deviceName: string;
  hostPubKey: string;
  fingerprint: string;
  listenAddr?: string;
  endpoints: RemoteEndpoint[];
  tunnelStatus?: "off" | "starting" | "running" | "error";
  tunnelUrl?: string;
  tunnelError?: string;
  cloudflaredFound: boolean;
  tailscaleFound: boolean;
  relayStatus?: "off" | "connecting" | "connected" | "error";
  relayError?: string;
  connectedClients: number;
  authorizedClients: AuthorizedClient[];
  pendingPairs: PendingPair[];
  activePair?: ActivePairSession | null;
}

export interface SavedRemoteHost {
  deviceId: string;
  deviceName: string;
  hostPubKey: string;
  fingerprint: string;
  endpoints: RemoteEndpoint[];
  addedAt: number;
  lastConnectedAt?: number;
}

export interface RemotePairPayload {
  v: number;
  deviceId: string;
  deviceName: string;
  hostPubKey: string;
  pairCode: string;
  endpoints: RemoteEndpoint[];
}

export interface AgentInfo {
  id: string;
  name: string;
  description: string;
  command: string;
  args: string[];
  env?: Record<string, string>;
  homepage?: string;
  probe: string;
  available: boolean;
  resolved?: string;
  custom?: boolean;
  disabled?: boolean;
}

export interface Meta {
  id: string;
  title: string;
  titleLocked?: boolean;
  agentId: string;
  agentName: string;
  cwd: string;
  worktree?: boolean;
  worktreeRepo?: string;
  worktreeBranch?: string;
  worktreeBase?: string;
  botId?: string;
  botName?: string;
  scheduleJobId?: string;
  scheduleJobName?: string;
  createdAt: number;
  updatedAt: number;
  pinned?: boolean;
  archived?: boolean;
  acpSessionId?: string;
  modelConfigId?: string;
  modelValue?: string;
  thoughtConfigId?: string;
  thoughtValue?: string;
  pendingHandoff?: boolean;
  /** Set by a fork: the next prompt prepends the copied turns as <fork-context>. */
  pendingFork?: boolean;
  /** Set by an import: the next prompt prepends the bounded history as <import-context>. */
  pendingImport?: boolean;
  /** Import provenance: when it arrived, which source conversation it came from. */
  importedAt?: number;
  importedFrom?: string;
  /** Original working directory, retained even when it could not be mapped locally. */
  importedCwd?: string;
  /** Parent conversation id and the turn (user_message id) the fork was cut at. */
  forkedFrom?: string;
  forkedFromTurnId?: string;
  preview?: string;
  status: Status;
  pending?: number;
  /** In-memory-only btw (旁聊) thread; never listed as a conversation. */
  ephemeral?: boolean;
  /** Main conversation id an ephemeral btw thread belongs to. */
  btwParentId?: string;
  /** External Agent gateway task provenance (RFC 0003). */
  taskId?: string;
  taskCredentialId?: string;
}

export interface Mode {
  id: string;
  name: string;
  description?: string;
}

export interface ConfigSelectOption {
  value: string;
  name: string;
  description?: string | null;
}

export interface ConfigOption {
  id: string;
  name: string;
  description?: string | null;
  category?: string | null;
  type: "select" | "boolean";
  currentValue: string | boolean;
  options?: ConfigSelectOption[] | { group: string; name: string; options: ConfigSelectOption[] }[];
}

export interface Usage {
  costUsd?: number;
  contextWindow?: { used: number; total: number };
  inputTokens?: number;
  outputTokens?: number;
}

export interface LiveState {
  status: Status;
  error?: string;
  agentInfo: { name: string; version: string } | null;
  capabilities: { loadSession: boolean; image: boolean; audio: boolean; embeddedContext: boolean; fork: boolean };
  modes: { currentModeId: string; availableModes: Mode[] } | null;
  configOptions: ConfigOption[];
  commands: { name: string; description?: string }[] | null;
  usage?: Usage;
  resumed: boolean;
  turnStartedAt?: number;
  pendingRequests?: HostEvent[];
  pendingSteer?: Block[];
}

export interface PendingPermission {
  scope: "chat" | "bot" | "space";
  conversationId?: string;
  spaceId?: string;
  sessionId?: string;
  botId?: string;
  workerId?: string;
  botName?: string;
  title?: string;
  agentId?: string;
  agentName?: string;
  requestId: string;
  event: HostEvent;
}

export interface SkillInfo {
  name: string;
  description?: string;
  source: "project" | "user";
  path?: string;
}

export interface SpaceArtifactRef {
  artifactId: string;
  path?: string;
  mimeType: string;
  size: number;
  sha256: string;
  compression?: string;
  preview?: string;
}

export interface SpaceArtifact {
  ref: SpaceArtifactRef;
  data: string;
}

export type Block =
  | { type: "text"; text: string }
  | { type: "image"; data?: string; mimeType: string; uri?: string; artifactRef?: SpaceArtifactRef }
  | { type: "resource_link"; uri: string; name: string; mimeType?: string; size?: number }
  | { type: "resource"; resource: { uri: string; text: string; mimeType?: string } };

export interface ToolCall {
  toolCallId: string;
  status: "pending" | "in_progress" | "completed" | "failed";
  kind?: string;
  title?: string;
  rawInput?: unknown;
  rawOutput?: unknown;
  detailRef?: string;
  content?: ToolContent[];
  locations?: { path: string; line?: number | null }[];
  /** Epoch ms of the first tool_call / tool_call_update frame. */
  startedAt?: number;
  /** Epoch ms of the terminal frame; falls back to turn_end when absent. */
  endedAt?: number;
  durationMs?: number;
  /** Set when a tool call is nested under another tool call. */
  parentToolCallId?: string;
}

export type ToolContent =
  | { type: "content"; content: { type: string; text?: string; data?: string; mimeType?: string; artifactRef?: SpaceArtifactRef; textTruncated?: boolean } }
  | { type: "diff"; path: string; oldText?: string | null; newText: string }
  | { type: "terminal"; terminalId: string };

export interface PermissionOption {
  optionId: string;
  name: string;
  kind: string;
}

export interface PlanEntry {
  content: string;
  priority: "high" | "medium" | "low";
  status: "pending" | "in_progress" | "completed";
}

/** One entry of a transcript, as the host stores and pushes it. */
export type HostEvent = { t?: number } & (
  | { type: "user_message"; id: string; blocks: Block[]; agentId?: string; agentName?: string }
  | { type: "message_delta"; text: string }
  | { type: "thought_delta"; text: string }
  | { type: "tool_call" | "tool_call_update"; toolCall: ToolCall }
  | { type: "plan"; entries: PlanEntry[] }
  | {
      type: "permission_request";
      requestId: string;
      toolCall?: ToolCall;
      options: PermissionOption[];
      resolved?: { optionId: string | null; auto?: boolean };
    }
  | { type: "permission_resolved"; requestId: string; optionId: string | null; auto?: boolean }
  | { type: "turn_end"; stopReason: string; error?: string; durationMs?: number; usage?: Record<string, unknown> }
  | { type: "notice"; level: "info" | "warn" | "error"; text: string; agentId?: string; agentName?: string }
  | { type: "agent_error"; message: string }
  | { type: "session_info"; title?: string }
  | { type: "usage"; usage: Record<string, unknown> }
  | { type: "mode_update" | "commands_update" | "config_update" | "raw"; [k: string]: unknown }
);

export interface Conversation {
  /** Host-store lifetime and append-batch watermark; not persisted. */
  epoch: string;
  revision: number;
  meta: Meta;
  events: HostEvent[] | null;
  live: LiveState;
}

export interface SteerResult {
  mode: "immediate" | "in_turn" | "turn_boundary";
  injected?: boolean;
  pendingCount?: number;
}

export interface PushReplayResult {
  pushEpoch: string;
  latestSeq: number;
  oldestSeq: number;
  truncated: boolean;
  pushes: Push[];
}

export interface Bootstrap {
  version: string;
  /** File name the app was launched from, e.g. Vane.exe or the legacy x-chat.exe. */
  executableName?: string;
  platform: string;
  mode: "desktop" | "web";
  hostname?: string;
  home: string;
  scratchDir?: string;
  pushSeq?: number;
  pushEpoch?: string;
  settings: Settings;
  agents: AgentInfo[];
  conversations: Meta[] | null;
  spaces?: Space[] | null;
  schedules?: ScheduledJob[] | null;
  pendingPermissions?: PendingPermission[] | null;
  nodeVersion: string;
  nodeError?: string;
}

export interface DirListing {
  path: string;
  parent: string;
  dirs: string[];
  isRepo: boolean;
  roots: string[];
}

export interface GitInfo {
  isRepo: boolean;
  branch: string;
  branches: string[];
}

export interface WorktreeFileChange {
  path: string;
  status: "M" | "A" | "D" | "R" | "?";
}

export interface WorktreeInfo {
  path: string;
  branch: string;
  isMain: boolean;
  dirty: boolean;
  changedCount: number;
}

export interface WorktreeStatus {
  exists: boolean;
  dirty: boolean;
  changedCount: number;
  aheadCount: number;
  branch: string;
  baseBranch: string;
  changedFiles: WorktreeFileChange[];
}

export interface AgentUpdateProgress {
  stage: "inspecting" | "upgrading" | "installing" | "uninstalling" | "verifying" | "reshim" | "done";
  agentId?: string;
  agentName?: string;
  completed: number;
  total: number;
  percent: number;
  message?: string;
  /** One line of the running command's output. */
  line?: string;
  result?: AgentUpdateResult;
}

export interface WorkspaceNode {
  title: string;
  path: string;
  /** Whether this node is a directory even when its children are not loaded yet. */
  isDir?: boolean;
  /** Directory children were not scanned; fetch them on expand. */
  truncated?: boolean;
  /** Non-interactive hint row (e.g. omitted entries in a very large directory). */
  notice?: boolean;
  gitStatus?: "M" | "A" | "R" | "U";
  children?: WorkspaceNode[];
}

export interface WorkspaceFileInfo {
  url: string;
  mimeType: string;
  size: number;
  modTime: number;
}

export interface WorkspaceSearchOptions {
  caseSensitive?: boolean;
  wholeWord?: boolean;
  regex?: boolean;
  include?: string;
  exclude?: string;
}

export interface WorkspaceSearchMatch {
  line: number;
  column: number;
  length: number;
  start: number;
  end: number;
  text: string;
}

export interface WorkspaceSearchFile {
  path: string;
  matches: WorkspaceSearchMatch[];
}

export interface WorkspaceSearchResult {
  files: WorkspaceSearchFile[];
  totalMatches: number;
  totalFiles: number;
  truncated?: boolean;
}

export interface TermInfo {
  id: string;
  cwd: string;
  shell: string;
}

export interface TermOut {
  id: string;
  data: string;
}

export interface TermExit {
  id: string;
  exitCode: number;
}

export interface EditorOpenRequest {
  seq?: number;
  cwd: string;
  path: string;
  pin?: boolean;
  line?: number;
  column?: number;
  length?: number;
  reloadIfClean?: boolean;
}

export interface EditorSyncEvent {
  action: "rename" | "delete" | "cwd" | "reload" | "saved" | "reveal" | "state" | "closed";
  cwd?: string;
  path?: string;
  newPath?: string;
  count?: number;
  active?: string;
}

export interface SpaceSessionDone {
  outcome: "done" | "error";
  botId?: string;
  botName?: string;
  error?: string;
}

export interface TransferFeatures {
  nativeFiles: boolean;
}

export interface TransferCandidate {
  id: string;
  title: string;
  agentId: string;
  agentName: string;
  cwd?: string;
  preview?: string;
  createdAt: number;
  updatedAt: number;
  bytes: number;
  archived?: boolean;
  botName?: string;
  agentAvailable: boolean;
  exportable: boolean;
  reason?: string;
}

export interface TransferConversationSummary {
  id: string;
  title: string;
  agentId: string;
  agentName: string;
  cwd?: string;
  preview?: string;
  createdAt: number;
  updatedAt: number;
  bytes: number;
  eventCount: number;
  turnCount: number;
  archived?: boolean;
  botName?: string;
  agentAvailable: boolean;
  cwdAvailable: boolean;
}

export interface TransferInspection {
  token: string;
  name: string;
  size: number;
  exportedAt: number;
  appVersion: string;
  conversations: TransferConversationSummary[];
}

export interface TransferImportRequest {
  token: string;
  ids: string[];
  continue: boolean;
  cwdMap?: Record<string, string>;
}

export type TransferExportTarget =
  | "zip"
  | "claude-code"
  | "codex"
  | "pi"
  | "oh-my-pi"
  | "codebuddy"
  | "qoder"
  | "command-code";

export interface TransferExportRequest {
  ids: string[];
  target?: TransferExportTarget;
}

export interface TransferExportedSession {
  sourceId: string;
  title: string;
  targetAgentId: string;
  targetAgentName: string;
  nativeSessionId: string;
  path: string;
  cwd?: string;
  resumeCommand?: string;
}

export interface TransferAgentSource {
  id: string;
  name: string;
  dir: string;
  detected: boolean;
  sessionCount: number;
  canImport: boolean;
  canExport: boolean;
}

export interface ExternalSessionSummary {
  id: string;
  sourceId: string;
  nativeId: string;
  title: string;
  agentId: string;
  agentName: string;
  cwd?: string;
  preview?: string;
  createdAt: number;
  updatedAt: number;
  bytes: number;
  turnCount: number;
  agentAvailable: boolean;
  cwdAvailable: boolean;
}

export interface ExternalSessionsResult {
  sources: TransferAgentSource[];
  sessions: ExternalSessionSummary[];
}

export interface ExternalImportRequest {
  ids: string[];
  continue: boolean;
  targetAgentId?: string;
  cwdMap?: Record<string, string>;
}

export interface TransferFailure {
  id: string;
  title?: string;
  error: string;
}

export interface TransferJob {
  id: string;
  kind: "import" | "export";
  source?: "zip" | "agent";
  target?: TransferExportTarget;
  status: "running" | "done" | "cancelled" | "error";
  completed: number;
  total: number;
  percent: number;
  current?: string;
  message?: string;
  error?: string;
  startedAt: number;
  updatedAt: number;
  importedIds?: string[];
  importedTitles?: string[];
  exportedSessions?: TransferExportedSession[];
  failures?: TransferFailure[];
  downloadToken?: string;
  fileName?: string;
  fileSize?: number;
}

export interface TransferPreviewMessage {
  role: "user" | "assistant";
  agentName?: string;
  text: string;
  thinking?: string;
  tools?: string[];
}

export interface TransferPreview {
  id: string;
  title: string;
  agentId: string;
  agentName: string;
  cwd?: string;
  turnCount: number;
  messages: TransferPreviewMessage[];
  truncated?: boolean;
  sourceName?: string;
  resumeCommand?: string;
  sourcePath?: string;
}

export interface TransferPreviewRequest {
  token?: string;
  conversationId: string;
  package: boolean;
}

export interface TransferChunk {
  data: string;
  size: number;
  eof: boolean;
}

export interface TransferArchiveInfo {
  token: string;
  fileName: string;
  size: number;
}

type PushEnvelope = {
  seq?: number;
  pushEpoch?: string;
};

export type Push = PushEnvelope & (
  | { kind: "events"; conversationId: string; epoch: string; revision: number; events: HostEvent[] }
  | { kind: "live"; conversationId: string; live: LiveState }
  | { kind: "meta"; conversationId: string; meta: Meta }
  | { kind: "removed"; conversationId: string }
  | { kind: "focus"; conversationId: string }
  | { kind: "settings"; settings: Settings }
  | { kind: "agent_update"; agentUpdate: AgentUpdateProgress }
  | { kind: "term_out"; termOut: TermOut }
  | { kind: "term_exit"; termExit: TermExit }
  | { kind: "space_events"; spaceId: string; sessionId?: string; events: SpaceEvent[]; latestSeq?: number }
  | { kind: "space_meta"; spaceId: string; space: Space }
  | {
      kind: "space_live";
      spaceId: string;
      sessionId?: string;
      spaceMembers: SpaceMemberLive[];
      spacePendingDispatches?: SpacePendingDispatch[];
      spaceQueuedTasks?: SpaceQueuedTask[];
    }
  | { kind: "space_done"; spaceId: string; sessionId?: string; spaceDone: SpaceSessionDone }
  | { kind: "space_board"; spaceId: string; sessionId?: string; spaceBoard: SpaceSessionBoard }
  | { kind: "space_session_removed"; spaceId: string; sessionId: string }
  | { kind: "space_removed"; spaceId: string }
  | { kind: "editor_open"; editorOpen: EditorOpenRequest }
  | { kind: "editor_sync"; editorSync: EditorSyncEvent }
  | { kind: "remote_status"; remoteStatus: RemoteStatus }
  | { kind: "schedule_update"; scheduleJob?: ScheduledJob; scheduleRemovedId?: string }
  | { kind: "transfer"; transfer: TransferJob }
);

export type AgentUpdateChannel = "mise" | "npm" | "bun" | "pnpm" | "brew" | "native" | "unknown";

export type AgentUpdateStatus =
  | "up-to-date"
  | "ahead"
  | "outdated"
  | "skipped"
  | "updated"
  | "failed"
  | "not-installed";

export interface AgentUpdateOptions {
  only?: string[];
  bump?: boolean;
  minimumReleaseAge?: string;
}

export interface AgentUpdateShadowed {
  channel: AgentUpdateChannel;
  path: string;
}

export interface AgentUpdateResult {
  id: string;
  agent: string;
  bin: string;
  status: AgentUpdateStatus;
  channel?: AgentUpdateChannel;
  identity?: string;
  path?: string;
  current?: string;
  target?: string;
  command?: string[];
  note?: string;
  shadowed?: AgentUpdateShadowed[];
  installChannels?: AgentUpdateChannel[];
  canUninstall?: boolean;
}

export interface AgentUpdateSummary {
  total: number;
  updated: number;
  upToDate: number;
  outdated: number;
  skipped: number;
  notInstalled: number;
  failed: number;
}

export interface AgentUpdateReport {
  mise?: { bin: string; version: string };
  availableChannels?: AgentUpdateChannel[];
  results: AgentUpdateResult[];
  summary: AgentUpdateSummary;
  warnings?: string[];
}

export interface RuntimeAdapter {
  key: string;
  agentId: string;
  agentName: string;
  cwd?: string;
  command?: string;
  pid?: number;
  startedAt?: number;
  users: number;
  idle: boolean;
  sessionKeys: string[];
  cpuPercent?: number;
  memoryKb?: number;
  elapsedSec?: number;
  ports?: number[];
}

export interface RuntimeTerminal {
  id: string;
  cwd: string;
  shell: string;
  pid?: number;
  startedAt?: number;
  closed: boolean;
}

export interface RuntimeProcess {
  pid: number;
  ppid: number;
  ownerKind: "adapter" | "terminal" | "sidecar" | string;
  ownerId: string;
  sessionKey?: string;
  name: string;
  command: string;
  cpuPercent?: number;
  memoryKb?: number;
  elapsedSec?: number;
  ports?: number[];
  internal?: boolean;
}

export interface RuntimeBtwThread {
  id: string;
  parentId: string;
  status: Status;
  agentId?: string;
}

export interface RuntimeJobSummary {
  jobId: string;
  name: string;
  botId: string;
  conversationId?: string;
  startedAt?: number;
}

export interface RuntimeOverview {
  capturedAt: number;
  sidecarPid?: number;
  sidecarAlive: boolean;
  sidecarMemoryKb?: number;
  sidecarCpuPercent?: number;
  adapters: RuntimeAdapter[];
  terminals: RuntimeTerminal[];
  processes: RuntimeProcess[];
  btwThreads?: RuntimeBtwThread[];
  activeInstalls?: string[];
  activeJobs?: RuntimeJobSummary[];
  warnings?: string[];
}

export interface AgentAccessPolicy {
  enabled: boolean;
  allowRoots: string[];
  allowedAgentIds: string[];
  permissionMode: "passthrough" | "auto";
  maxConcurrentTasks: number;
  maxSubmitsPerMinute: number;
}

export interface AgentCredentialView {
  credentialId: string;
  name: string;
  createdAt: number;
  expiresAt?: number;
  revokedAt?: number;
  lastUsedAt?: number;
  status: "active" | "unverified" | "revoked" | "expired" | string;
}

export interface AgentCredentialCreateResult {
  credential: AgentCredentialView;
  token: string;
  hostPubKey: string;
  deviceId: string;
  endpoints: RemoteEndpoint[];
}

export interface AgentAccessStatus {
  policy: AgentAccessPolicy;
  credentials: AgentCredentialView[];
  remoteEnabled: boolean;
  remoteRunning: boolean;
  hostPubKey: string;
  deviceId: string;
  endpoints: RemoteEndpoint[];
  activeConnections: number;
  desktopOnly: boolean;
  tamperWarning?: string;
  policyTamperWarning?: string;
  credentialsTamperWarning?: string;
}
