// The page's way to the Go host: mygo bindings inside the desktop app,
// HTTP + server-sent events in a browser (x-chat serve), or E2EE WebSocket
// when controlling a remote desktop host.
import { call as mygoCall, isMyGo, on as mygoOn } from "mygo-runtime";
import {
  fetchEncryptedWorkspaceBlobURL,
  getActiveRemoteConnection,
  isRemoteActive,
  subscribeRemotePush,
} from "./remote/hosts";
import type {
  ActivePairSession,
  AgentAccessPolicy,
  AgentAccessStatus,
  AgentCredentialCreateResult,
  AgentInfo,
  AgentUpdateChannel,
  AgentUpdateOptions,
  AgentUpdateReport,
  AgentUpdateResult,
  Block,
  Bootstrap,
  BotFiles,
  ConfigOption,
  Conversation,
  DirListing,
  EditorOpenRequest,
  EditorSyncEvent,
  ExternalImportRequest,
  ExternalSessionsResult,
  GitInfo,
  LiveState,
  Meta,
  Push,
  PushReplayResult,
  RemoteStatus,
  RemoteWebhook,
  RuntimeOverview,
  ScheduledJob,
  ScheduledJobInput,
  ScheduleRun,
  Settings,
  SkillInfo,
  Space,
  SpaceArtifact,
  SpaceBoardPatch,
  SpaceDetail,
  SpaceIndexPage,
  SpaceIndexPageResult,
  SpaceResourceClaim,
  SpaceResumeResult,
  SpaceSession,
  SpaceSessionBoard,
  SpaceSessionFiles,
  SpaceShard,
  SpaceToolDetail,
  SpaceWorkerWorktree,
  SteerResult,
  SpaceFiles,
  SpaceInput,
  TermInfo,
  TransferArchiveInfo,
  TransferCandidate,
  TransferChunk,
  TransferExportRequest,
  TransferFeatures,
  TransferImportRequest,
  TransferInspection,
  TransferJob,
  TransferPreview,
  TransferPreviewRequest,
  WorkspaceFileInfo,
  WorkspaceNode,
  WorkspaceSearchOptions,
  WorkspaceSearchResult,
  WorktreeInfo,
  WorktreeStatus,
  SpaceSendStrategy,
} from "./types";

export const inApp = isMyGo();

export function spaceArtifactUrl(spaceId: string, sessionId: string, artifactId: string): string {
  return `api/space/artifact/${encodeURIComponent(spaceId)}/${encodeURIComponent(sessionId)}/${encodeURIComponent(artifactId)}`;
}

async function request<T>(method: string, args: unknown[], signal?: AbortSignal): Promise<T> {
  const remoteConn = getActiveRemoteConnection();
  if (remoteConn) return remoteConn.call<T>(method, args, signal);
  if (inApp) return mygoCall<T>(`Host.${method}`, ...args);
  const res = await fetch(`api/call/${method}`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(args),
    credentials: "same-origin",
    signal,
  });
  const body = (await res.json().catch(() => ({ error: `HTTP ${res.status}` }))) as { result?: T; error?: string };
  if (!res.ok || body.error) throw new Error(body.error ?? `HTTP ${res.status}`);
  return body.result as T;
}

async function call<T>(method: string, ...args: unknown[]): Promise<T> {
  return request<T>(method, args);
}

export const api = {
  bootstrap: () => call<Bootstrap>("Bootstrap"),
  /** Re-reads settings/Bots and collaboration spaces from disk on the host. */
  refresh: () => call<Bootstrap>("Refresh"),
  replayPushes: (afterSeq: number, pushEpoch = "") => call<PushReplayResult>("ReplayPushes", afterSeq, pushEpoch),
  agents: () => call<AgentInfo[]>("Agents"),
  inspectAgentUpdates: (opts: AgentUpdateOptions = {}) => call<AgentUpdateReport>("InspectAgentUpdates", opts),
  upgradeAgents: (opts: AgentUpdateOptions = {}) => call<AgentUpdateReport>("UpgradeAgents", opts),
  installAgent: (agentId: string, channel: AgentUpdateChannel) => call<AgentUpdateResult>("InstallAgent", agentId, channel),
  cancelAgentInstall: (agentId: string) => call<void>("CancelAgentInstall", agentId),
  uninstallAgent: (agentId: string) => call<AgentUpdateResult>("UninstallAgent", agentId),
  checkUpdates: () => call<void>("CheckUpdates"),
  sessionTrajectory: (agentId: string, sessionId: string) => call<string>("SessionTrajectory", agentId, sessionId),
  sessionPromptPayload: (agentId: string, sessionId: string) =>
    call<string>("SessionPromptPayload", agentId, sessionId),
  probeModels: (agentId: string, cwd: string) => call<ConfigOption[]>("ProbeModels", agentId, cwd),
  refreshModels: (agentId: string, cwd: string) => call<ConfigOption[]>("RefreshModels", agentId, cwd),
  create: (agentId: string, cwd: string) => call<Meta>("Create", agentId, cwd),
  /** Returns the in-memory-only btw (旁聊) thread attached to a conversation. */
  btwOpen: (parentId: string) => call<Meta>("BtwOpen", parentId),
  /** Discards a btw thread and its agent session (never persisted). */
  btwClose: (id: string) => call<void>("BtwClose", id),
  createWorktree: (agentId: string, repoDir: string, baseBranch = "", branchName = "", detach = false) =>
    call<Meta>("CreateWorktree", agentId, repoDir, baseBranch, branchName, detach),
  attachWorktree: (agentId: string, wtPath: string) => call<Meta>("AttachWorktree", agentId, wtPath),
  listWorktrees: (repoDir: string) => call<WorktreeInfo[]>("ListWorktrees", repoDir),
  worktreeStatus: (id: string) => call<WorktreeStatus>("WorktreeStatus", id),
  mergeWorktree: (id: string, strategy: "merge" | "squash", commitMsg = "", cleanup = false) =>
    call<void>("MergeWorktree", id, strategy, commitMsg, cleanup),
  removeWorktree: (id: string, force = false, deleteBranch = false) =>
    call<void>("RemoveWorktree", id, force, deleteBranch),
  removeWorktreeByPath: (wtPath: string, deleteBranch = false) =>
    call<void>("RemoveWorktreeByPath", wtPath, deleteBranch),
  open: (id: string) => call<Conversation>("Open", id),
  connect: (id: string) => call<LiveState>("Connect", id),
  send: (id: string, blocks: Block[], idempotencyKey = "") => call<void>("Send", id, blocks, idempotencyKey),
  steer: (id: string, blocks: Block[], idempotencyKey = "") => call<SteerResult>("Steer", id, blocks, idempotencyKey),
  interrupt: (id: string, blocks: Block[], idempotencyKey = "") => call<void>("Interrupt", id, blocks, idempotencyKey),
  cancel: (id: string) => call<void>("Cancel", id),
  respond: (id: string, requestId: string, optionId: string) => call<void>("Respond", id, requestId, optionId),
  setMode: (id: string, modeId: string) => call<void>("SetMode", id, modeId),
  setConfig: (id: string, configId: string, value: string | boolean) => call<void>("SetConfig", id, configId, value),
  switchAgent: (id: string, agentId: string, modelConfigId = "", modelValue = "") =>
    call<Meta>("SwitchAgent", id, agentId, modelConfigId, modelValue),
  forkConversation: (id: string, turnId: string) => call<Meta>("ForkConversation", id, turnId),
  rename: (id: string, title: string) => call<Meta>("Rename", id, title),
  pin: (id: string, pinned: boolean) => call<Meta>("Pin", id, pinned),
  archive: (id: string, archived: boolean) => call<Meta>("Archive", id, archived),
  remove: (id: string) => call<void>("Delete", id),
  saveSettings: (s: Settings) => call<Settings>("SaveSettings", s),
  startBot: (botId: string, promptOverride = "") => call<Meta>("StartBot", botId, promptOverride),
  openBotChat: (botId: string) => call<Meta>("OpenBotChat", botId),
  getBotFiles: (botId: string) => call<BotFiles>("GetBotFiles", botId),
  saveBotFiles: (botId: string, soul: string, memory: string) => call<BotFiles>("SaveBotFiles", botId, soul, memory),
  listSchedules: (botId = "") => call<ScheduledJob[]>("ListSchedules", botId),
  saveSchedule: (input: ScheduledJobInput) => call<ScheduledJob>("SaveSchedule", input),
  deleteSchedule: (id: string) => call<void>("DeleteSchedule", id),
  toggleSchedule: (id: string, enabled: boolean) => call<ScheduledJob>("ToggleSchedule", id, enabled),
  runScheduleNow: (id: string) => call<ScheduleRun>("RunScheduleNow", id),
  createSpace: (input: SpaceInput) => call<Space>("CreateSpace", input),
  updateSpace: (id: string, input: SpaceInput) => call<Space>("UpdateSpace", id, input),
  setSpaceCwd: (id: string, cwd: string) => call<Space>("SetSpaceCwd", id, cwd),
  deleteSpace: (id: string) => call<void>("DeleteSpace", id),
  openSpace: (id: string, sessionId?: string) => call<SpaceDetail>("OpenSpace", id, sessionId ?? ""),
  getSpaceIndexPage: (spaceId: string, sessionId: string, pageId: string) =>
    call<SpaceIndexPageResult>("GetSpaceIndexPage", spaceId, sessionId, pageId),
  getSpaceIndexPageBySeq: (spaceId: string, sessionId: string, beforeSeq: number) =>
    call<SpaceIndexPageResult>("GetSpaceIndexPageBySeq", spaceId, sessionId, beforeSeq),
  getSpaceShard: (spaceId: string, sessionId: string, itemId: string) =>
    call<SpaceShard>("GetSpaceShard", spaceId, sessionId, itemId),
  getSpaceToolDetail: (spaceId: string, sessionId: string, toolCallId: string) =>
    call<SpaceToolDetail>("GetSpaceToolDetail", spaceId, sessionId, toolCallId),
  resumeSpaceStream: (spaceId: string, sessionId: string, afterSeq: number) =>
    call<SpaceResumeResult>("ResumeSpaceStream", spaceId, sessionId, afterSeq),
  getSpaceArtifact: (id: string, sessionId: string, artifactId: string) =>
    call<SpaceArtifact>("GetSpaceArtifact", id, sessionId, artifactId),
  sendSpace: (id: string, sessionId: string, blocks: Block[], idempotencyKey = "") =>
    call<void>("SendSpace", id, sessionId, blocks, idempotencyKey),
  sendSpaceWithOptions: (
    id: string,
    sessionId: string,
    blocks: Block[],
    opts: { strategy?: SpaceSendStrategy; idempotencyKey?: string },
  ) => call<void>("SendSpaceWithOptions", id, sessionId, blocks, opts),
  steerSpace: (id: string, sessionId: string, blocks: Block[], idempotencyKey = "") =>
    call<SteerResult>("SteerSpace", id, sessionId, blocks, idempotencyKey),
  interruptSpace: (id: string, sessionId: string, blocks: Block[], idempotencyKey = "") =>
    call<void>("InterruptSpace", id, sessionId, blocks, idempotencyKey),
  approveSpaceDispatch: (id: string, sessionId: string, dispatchId: string, runIds: string[] = []) =>
    call<void>("ApproveSpaceDispatch", id, sessionId, dispatchId, runIds),
  rejectSpaceDispatch: (id: string, sessionId: string, dispatchId: string, reason = "") =>
    call<void>("RejectSpaceDispatch", id, sessionId, dispatchId, reason),
  cancelSpaceQueuedTask: (id: string, sessionId: string, botId: string, runId: string) =>
    call<void>("CancelSpaceQueuedTask", id, sessionId, botId, runId),
  steerSpaceQueuedTask: (id: string, sessionId: string, botId: string, runId: string) =>
    call<void>("SteerSpaceQueuedTask", id, sessionId, botId, runId),
  interruptSpaceQueuedTask: (id: string, sessionId: string, botId: string, runId: string) =>
    call<void>("InterruptSpaceQueuedTask", id, sessionId, botId, runId),
  spawnSpaceQueuedTask: (id: string, sessionId: string, workerId: string, runId: string) =>
    call<void>("SpawnSpaceQueuedTask", id, sessionId, workerId, runId),
  resumeSpaceRuntime: (id: string, sessionId: string) =>
    call<number>("ResumeSpaceRuntime", id, sessionId),
  spaceWorktrees: (id: string, sessionId: string) =>
    call<SpaceWorkerWorktree[]>("SpaceWorktrees", id, sessionId),
  mergeSpaceWorktree: (
    id: string,
    sessionId: string,
    botId: string,
    strategy: "merge" | "squash" = "merge",
    commitMsg = "",
    cleanup = true,
  ) => call<void>("MergeSpaceWorktree", id, sessionId, botId, strategy, commitMsg, cleanup),
  cleanupSpaceWorktrees: (id: string, sessionId: string, botId = "", force = false) =>
    call<void>("CleanupSpaceWorktrees", id, sessionId, botId, force),
  spaceClaims: (id: string, sessionId: string) =>
    call<SpaceResourceClaim[]>("SpaceClaims", id, sessionId),
  releaseSpaceClaim: (id: string, sessionId: string, claimId: string) =>
    call<void>("ReleaseSpaceClaim", id, sessionId, claimId),
  cancelSpaceSession: (id: string, sessionId: string) => call<void>("CancelSpaceSession", id, sessionId),
  cancelSpaceBot: (id: string, sessionId: string, botId: string) => call<void>("CancelSpaceBot", id, sessionId, botId),
  closeSpaceWorker: (id: string, sessionId: string, workerId: string) =>
    call<void>("CloseSpaceWorker", id, sessionId, workerId),
  respondSpace: (id: string, sessionId: string, botId: string, requestId: string, optionId: string) =>
    call<void>("RespondSpace", id, sessionId, botId, requestId, optionId),
  newSpaceSession: (id: string, name?: string) => call<SpaceSession>("NewSpaceSession", id, name ?? ""),
  renameSpaceSession: (id: string, sessionId: string, name: string) =>
    call<void>("RenameSpaceSession", id, sessionId, name),
  archiveSpaceSession: (id: string, sessionId: string, archived: boolean) =>
    call<void>("ArchiveSpaceSession", id, sessionId, archived),
  deleteSpaceSession: (id: string, sessionId: string) => call<void>("DeleteSpaceSession", id, sessionId),
  defaultSpaceLeaderPrompt: () => call<string>("DefaultSpaceLeaderPrompt"),
  getSpaceFiles: (id: string) => call<SpaceFiles>("GetSpaceFiles", id),
  saveSpaceFiles: (id: string, soul: string, memory: string, leader: string) =>
    call<SpaceFiles>("SaveSpaceFiles", id, soul, memory, leader),
  getSpaceSessionFiles: (id: string, sessionId: string) =>
    call<SpaceSessionFiles>("GetSpaceSessionFiles", id, sessionId),
  saveSpaceSessionMemory: (id: string, sessionId: string, memory: string) =>
    call<SpaceSessionFiles>("SaveSpaceSessionMemory", id, sessionId, memory),
  getSpaceSessionBoard: (id: string, sessionId: string) =>
    call<SpaceSessionBoard>("GetSpaceSessionBoard", id, sessionId),
  saveSpaceSessionBoard: (id: string, sessionId: string, markdown: string, baseHash = "") =>
    call<SpaceSessionBoard>("SaveSpaceSessionBoard", id, sessionId, markdown, baseHash),
  patchSpaceSessionBoard: (id: string, sessionId: string, patch: SpaceBoardPatch) =>
    call<SpaceSessionBoard>("PatchSpaceSessionBoard", id, sessionId, patch),
  pinSpace: (id: string, pinned: boolean) => call<Space>("PinSpace", id, pinned),
  archiveSpace: (id: string, archived: boolean) => call<Space>("ArchiveSpace", id, archived),
  listDir: (path: string) => call<DirListing>("ListDir", path),
  listSkills: (cwd: string) => call<SkillInfo[]>("ListSkills", cwd),
  gitInfo: (path: string) => call<GitInfo>("GitInfo", path),
  gitCheckout: (path: string, branch: string) => call<GitInfo>("GitCheckout", path, branch),
  gitCreateBranch: (path: string, branch: string) => call<GitInfo>("GitCreateBranch", path, branch),
  gitDeleteBranch: (path: string, branch: string, force = false) => call<GitInfo>("GitDeleteBranch", path, branch, force),
  pickFolder: () => call<string>("PickFolder"),
  reveal: (path: string) => call<void>("Reveal", path),
  openLink: (target: string, cwd: string) => call<void>("OpenLink", target, cwd),
  notify: (conversationId: string, title: string, subtitle: string, body: string, sound: boolean) =>
    call<void>("Notify", conversationId, title, subtitle, body, sound),
  workspaceTree: (cwd: string) => call<WorkspaceNode[]>("WorkspaceTree", cwd),
  workspaceListDir: (cwd: string, relPath: string) =>
    call<WorkspaceNode[]>("WorkspaceListDir", cwd, relPath),
  workspaceReadFile: (cwd: string, relPath: string) => call<string>("WorkspaceReadFile", cwd, relPath),
  workspaceWriteFile: (cwd: string, relPath: string, content: string) =>
    call<void>("WorkspaceWriteFile", cwd, relPath, content),
  workspaceFileInfo: async (cwd: string, relPath: string): Promise<WorkspaceFileInfo> => {
    const info = await call<WorkspaceFileInfo>("WorkspaceFileInfo", cwd, relPath);
    if (isRemoteActive() && info.size <= 16 * 1024 * 1024) {
      try {
        const blobUrl = await fetchEncryptedWorkspaceBlobURL(cwd, relPath, info.modTime);
        return { ...info, url: blobUrl };
      } catch {
        return info;
      }
    }
    return info;
  },
  workspaceCreate: (cwd: string, relPath: string, isDir: boolean) =>
    call<void>("WorkspaceCreate", cwd, relPath, isDir),
  workspaceRename: (cwd: string, oldRelPath: string, newRelPath: string) =>
    call<void>("WorkspaceRename", cwd, oldRelPath, newRelPath),
  workspaceDelete: (cwd: string, relPath: string) => call<void>("WorkspaceDelete", cwd, relPath),
  workspaceSearch: (
    cwd: string,
    query: string,
    opts: WorkspaceSearchOptions = {},
    signal?: AbortSignal,
  ) => request<WorkspaceSearchResult>("WorkspaceSearch", [cwd, query, opts], signal),
  editorOpen: (req: EditorOpenRequest) => call<void>("EditorOpen", req),
  editorTakePending: () => call<EditorOpenRequest[]>("EditorTakePending"),
  editorSync: (ev: EditorSyncEvent) => call<void>("EditorSync", ev),
  editorShow: () => call<void>("EditorShow"),
  editorClose: () => call<void>("EditorClose"),
  editorSetAlwaysOnTop: (v: boolean) => call<void>("EditorSetAlwaysOnTop", v),
  editorSetDirty: (v: boolean) => call<void>("EditorSetDirty", v),
  termCreate: (cwd: string, cols: number, rows: number) => call<TermInfo>("TermCreate", cwd, cols, rows),
  termWrite: (id: string, data: string) => call<void>("TermWrite", id, data),
  termResize: (id: string, cols: number, rows: number) => call<void>("TermResize", id, cols, rows),
  termClose: (id: string) => call<void>("TermClose", id),
  runtimeOverview: () => call<RuntimeOverview>("RuntimeOverview"),
  killRuntimeProcess: (pid: number, force = false, expectedCommand = "") =>
    call<void>("KillRuntimeProcess", pid, force, expectedCommand),
  reclaimIdleAdapter: (adapterKey: string) => call<void>("ReclaimIdleAdapter", adapterKey),
  remoteStatus: () => call<RemoteStatus>("RemoteStatus"),
  remoteStartPair: () => call<ActivePairSession>("RemoteStartPair"),
  remoteCancelPair: () => call<void>("RemoteCancelPair"),
  remoteApprovePair: (id: string) => call<void>("RemoteApprovePair", id),
  remoteRejectPair: (id: string) => call<void>("RemoteRejectPair", id),
  remoteRevokeClient: (pubKey: string) => call<void>("RemoteRevokeClient", pubKey),
  remoteStartTunnel: () => call<RemoteStatus>("RemoteStartTunnel"),
  remoteStopTunnel: () => call<RemoteStatus>("RemoteStopTunnel"),
  remoteTestWebhook: (w: RemoteWebhook) => call<void>("RemoteTestWebhook", w),
  transferFeatures: () => call<TransferFeatures>("TransferFeatures"),
  listTransferCandidates: () => call<TransferCandidate[]>("ListTransferCandidates"),
  pickTransferFile: () => call<TransferInspection>("PickTransferFile"),
  beginTransferUpload: (name: string, size: number) => call<string>("BeginTransferUpload", name, size),
  writeTransferUpload: (id: string, offset: number, data: string) =>
    call<void>("WriteTransferUpload", id, offset, data),
  finishTransferUpload: (id: string) => call<TransferInspection>("FinishTransferUpload", id),
  listTransferJobs: () => call<TransferJob[]>("ListTransferJobs"),
  cancelTransferJob: (id: string) => call<void>("CancelTransferJob", id),
  listExternalSessions: (source = "all") => call<ExternalSessionsResult>("ListExternalSessions", source),
  previewExternalSession: (id: string) => call<TransferPreview>("PreviewExternalSession", id),
  startExternalImport: (req: ExternalImportRequest) => call<TransferJob>("StartExternalImport", req),
  previewTransferConversation: (req: TransferPreviewRequest) =>
    call<TransferPreview>("PreviewTransferConversation", req),
  startTransferImport: (req: TransferImportRequest) => call<TransferJob>("StartTransferImport", req),
  startTransferExport: (req: TransferExportRequest) => call<TransferJob>("StartTransferExport", req),
  transferArchiveInfo: (token: string) => call<TransferArchiveInfo>("TransferArchiveInfo", token),
  readTransferArchive: (token: string, offset: number, maxBytes: number) =>
    call<TransferChunk>("ReadTransferArchive", token, offset, maxBytes),
  saveTransferArchive: (token: string) => call<string>("SaveTransferArchive", token),
  discardTransferArchive: (token: string) => call<void>("DiscardTransferArchive", token),
  discardTransferSource: (token: string) => call<void>("DiscardTransferSource", token),
  discardTransferUpload: (id: string) => call<void>("DiscardTransferUpload", id),
};

/**
 * Local desktop-only AgentAdmin bindings (RFC 0003).
 * Intentionally bypasses `request()` so calls NEVER route to `/api/call/*` or
 * to a remote host connection: managing Agent credentials & policy is strictly
 * allowed on the local desktop process when NOT controlling a remote machine.
 */
export function isLocalDesktopAgentAdminAvailable(): boolean {
  return inApp && !isRemoteActive();
}

async function callLocalAgentAdmin<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!inApp) {
    throw new Error("Phase 1 仅支持在本地桌面端管理 Agent 接入策略与凭证");
  }
  if (isRemoteActive()) {
    throw new Error("远程控制模式下不允许管理 Agent 接入，请在目标机器的本地桌面端配置");
  }
  return mygoCall<T>(`AgentAdmin.${method}`, ...args);
}

export const agentAdmin = {
  status: () => callLocalAgentAdmin<AgentAccessStatus>("Status"),
  savePolicy: (policy: AgentAccessPolicy, enableRemote = false) =>
    callLocalAgentAdmin<AgentAccessStatus>("SavePolicy", policy, enableRemote),
  createCredential: (name: string, ttlHours = 0) =>
    callLocalAgentAdmin<AgentCredentialCreateResult>("CreateCredential", name, ttlHours),
  confirmCredential: (credentialId: string) =>
    callLocalAgentAdmin<AgentAccessStatus>("ConfirmCredential", credentialId),
  revokeCredential: (credentialId: string) =>
    callLocalAgentAdmin<AgentAccessStatus>("RevokeCredential", credentialId),
  revokeAllCredentials: () => callLocalAgentAdmin<AgentAccessStatus>("RevokeAllCredentials"),
};

/** Subscribes to the host's pushes. `onReconnect` runs when a dropped stream requires full snapshot reload. */
export function subscribe(listener: (p: Push) => void, onReconnect: () => void): () => void {
  if (isRemoteActive()) return subscribeRemotePush(listener, onReconnect);
  if (inApp) return mygoOn<Push>("push", listener);
  let source: EventSource | null = null;
  let closed = false;
  let retry = 500;
  let opened = false;
  let lastSeq = 0;
  let lastEpoch = "";
  let retryTimer: ReturnType<typeof setTimeout> | null = null;
  const connect = () => {
    if (closed) return;
    let url = "api/push";
    if (lastSeq > 0) {
      const qs = new URLSearchParams({ afterSeq: String(lastSeq) });
      if (lastEpoch) qs.set("pushEpoch", lastEpoch);
      url = `api/push?${qs.toString()}`;
    }
    const current = new EventSource(url, { withCredentials: true });
    source = current;
    const active = () => !closed && source === current;
    current.onopen = () => {
      if (!active()) return;
      const reconnect = opened;
      opened = true;
      retry = 500;
      // When the stream has an active global seq cursor, the server replays
      // missed frames automatically unless it emits an explicit `reset` event.
      if (reconnect && lastSeq === 0) onReconnect();
    };
    if (typeof current.addEventListener === "function") {
      current.addEventListener("reset", () => {
        if (!active()) return;
        lastSeq = 0;
        lastEpoch = "";
        onReconnect();
      });
    }
    current.onmessage = (e) => {
      if (!active()) return;
      try {
        const p = JSON.parse(e.data) as Push;
        if (typeof p.seq === "number" && p.seq > 0) {
          if (p.pushEpoch && lastEpoch && p.pushEpoch !== lastEpoch) {
            lastSeq = 0;
          }
          if (p.pushEpoch) lastEpoch = p.pushEpoch;
          if (p.seq <= lastSeq) return;
          lastSeq = p.seq;
        }
        listener(p);
      } catch {
        /* a malformed frame is skipped */
      }
    };
    current.onerror = () => {
      if (!active()) return;
      source = null;
      current.close();
      retryTimer = setTimeout(() => {
        retryTimer = null;
        connect();
      }, retry);
      retry = Math.min(retry * 2, 8000);
    };
  };
  connect();
  return () => {
    closed = true;
    if (retryTimer !== null) clearTimeout(retryTimer);
    retryTimer = null;
    source?.close();
    source = null;
  };
}
