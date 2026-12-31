// App state: one reactive store, fed by the host's pushes.
import { computed, markRaw, reactive, ref, watch } from "vue";
import { api, inApp, subscribe } from "./api";
import {
  connectSavedHost,
  disconnectRemote,
  isRemoteActive,
  remoteState,
  setLocalHostContext,
} from "./remote/hosts";
import {
  editorDisplayMode,
  emitEditorFileSaved,
  handleIncomingEditorOpen,
  isDetachedEditorWindow,
  openEditorFile,
  reloadActiveCleanTabLocal,
  setEditorDisplayModeLocal,
  syncEditorCwdLocal,
  syncEditorDeleteLocal,
  syncEditorRenameLocal,
  workspaceEditor,
  type FileViewerMode,
} from "./workspaceEditor";
import { openSingletonTab, showFilesTab, workspaceTabs } from "./workspaceTabs";
import { initNotifications, notifyNeedYou, notifySpaceNeedYou, notifySpaceRunDone, notifyTurnDone } from "./notify";
import {
  findModelOption,
  findThoughtOption,
  flattenModels,
  flattenThoughtOptions,
  mergeCachedConfigOption,
} from "./modelOptions";
import {
  ALLOWED_LOGO_COLORS,
  LOGO_COLOR_STORAGE_KEY,
  applyLogoColorToDocument,
  normalizeLogoColor,
  type LogoColorValue,
} from "./logoColor";
import { numberedSpaceBots, spaceActorLabel } from "./spaceInstances";
import { SpaceTranscriptSession } from "./spaceTranscript";
import { resolveTerminalConfig } from "./terminalConfig";
import { applyTrajectory, emptyTrajectory, type Trajectory } from "./trajectory";
import {
  apply,
  applySpace,
  emptySpaceTranscript,
  emptyTranscript,
  spaceActorId,
  spaceActorName,
  type SpaceTranscript,
  type Transcript,
} from "./transcript";
import type {
  AgentInfo,
  AgentUpdateProgress,
  Block,
  Bootstrap,
  ChatModelPref,
  ConfigOption,
  HostEvent,
  LiveState,
  Meta,
  PendingPermission,
  Push,
  RemoteStatus,
  TransferJob,
  ScheduledJob,
  ScheduledJobInput,
  Settings,
  Space,
  SpaceBoardPatch,
  SpaceInput,
  SpaceMemberLive,
  SpacePendingDispatch,
  SpaceQueuedTask,
  SpaceSessionBoard,
  TerminalSettings,
  SpaceSendStrategy,
} from "./types";

export type NavMode = "chat" | "bot" | "space";
export type WorkspaceTab = "files" | "changes" | "terminal" | "bots";
export type WorkspaceFileMode = "tree" | "search";

export interface QueuedMessage {
  id: string;
  blocks: Block[];
  createdAt: number;
}

const idleLive = (): LiveState => ({
  status: "idle",
  agentInfo: null,
  capabilities: { loadSession: false, image: false, audio: false, embeddedContext: false, fork: false },
  modes: null,
  configOptions: [],
  commands: [],
  resumed: false,
});

const initialStoredCwd = localStorage.getItem("x-chat.cwd");
const initialNavMode = ((): NavMode => {
  const v = localStorage.getItem("x-chat.navMode");
  if (v === "bot" || v === "space") return v;
  return "chat";
})();

export const store = reactive({
  ready: false,
  bootError: "",
  boot: null as Bootstrap | null,
  settings: null as Settings | null,
  agents: [] as AgentInfo[],
  navMode: initialNavMode as NavMode,
  metas: {} as Record<string, Meta>,
  transcripts: {} as Record<string, Transcript>,
  trajectories: {} as Record<string, Trajectory>,
  lives: {} as Record<string, LiveState>,
  drafts: {} as Record<string, string>,
  /** In-memory-only btw (旁聊) threads: main conversation id → ephemeral thread id. */
  btwThreads: {} as Record<string, string>,
  /** Unsent btw composer text, in memory only, keyed by main conversation id. */
  btwDrafts: {} as Record<string, string>,
  /** Per-conversation draft attachments (images & files) in the composer. */
  draftAttachments: {} as Record<string, Block[]>,
  /** Per-conversation queued follow-up messages while a turn is running. */
  queues: {} as Record<string, QueuedMessage[]>,
  /** The open conversation; null shows the new-conversation screen. */
  activeId: null as string | null,
  /** Persistent bot scheduled jobs */
  schedules: [] as ScheduledJob[],
  /** Unresolved permission_request snapshots across Chat, Bot, and Space sessions. */
  pendingPermissions: [] as PendingPermission[],
  /** Multi-bot collaboration spaces */
  spaces: {} as Record<string, Space>,
  activeSpaceId: null as string | null,
  spaceTranscripts: {} as Record<string, SpaceTranscript>,
  /** Session-scoped paged state; marked raw so Vue never proxies host promises/caches. */
  spaceTranscriptSessions: {} as Record<string, SpaceTranscriptSession>,
  spaceMembers: {} as Record<string, SpaceMemberLive[]>,
  spacePendingDispatches: {} as Record<string, SpacePendingDispatch[]>,
  spaceQueuedTasks: {} as Record<string, SpaceQueuedTask[]>,
  spaceBoards: {} as Record<string, SpaceSessionBoard>,
  spaceDrafts: {} as Record<string, string>,
  spaceLoading: {} as Record<string, boolean>,
  spaceOutcome: {} as Record<string, "done" | "unseen" | "error">,
  /** Session of the currently open space (transcripts/members/drafts are keyed by session id). */
  activeSpaceSessionId: null as string | null,
  spaceDialogOpen: false,
  spaceDialogEditId: null as string | null,
  /**
   * Instance id (spaceActorId) or allSpaceInstancesId() whose execution detail
   * modal is open in SpaceBotList (shared so SpaceView can trigger it).
   */
  spaceInspectBotId: null as string | null,
  /** Optional specific runId to highlight/scroll to when opening SpaceBotList inspect dialog. */
  spaceInspectRunId: null as string | null,
  /** Set by the member panel to have the composer address a new parallel instance of a member. */
  spaceSpawnRequest: null as { sessionId: string; botName: string } | null,
  /** Bot ID currently inspected in the right-side BotWorkspacePanel. */
  botPanelBotId: null as string | null,
  /** When true, BotWorkspacePanel shows the Bot picker list before entering a specific Bot. */
  botPanelPicker: false,
  /** Working directory currently shown in the UI; "" means no workspace attached. */
  currentCwd: initialStoredCwd ?? "",
  /** Whether the user has an explicit working-directory preference (including ""). */
  cwdInitialized: initialStoredCwd !== null,
  /** Optional one-shot agent hint when opening NewChat from an existing conversation. */
  preferredAgentId: "" as string,
  loading: {} as Record<string, boolean>,
  sidebarCollapsed: (typeof window !== "undefined" && window.innerWidth <= 768) || localStorage.getItem("x-chat.sidebar") === "0",
  workspaceOpen: typeof window !== "undefined" && window.innerWidth <= 768 ? false : localStorage.getItem("x-chat.workspaceOpen") === "1",
  workspaceTab: ((): WorkspaceTab => {
    const v = localStorage.getItem("x-chat.workspaceTab");
    if (v === "changes" || v === "terminal" || v === "bots") return v;
    return "files";
  })(),
  workspaceWidth: Math.min(1100, Math.max(260, Number(localStorage.getItem("x-chat.workspaceWidth.v3")) || 440)),
  /** Wider resting width used while the docked file preview split is visible. */
  workspaceDockedWidth: Math.min(
    1100,
    Math.max(360, Number(localStorage.getItem("x-chat.workspaceDockedWidth.v2")) || 520),
  ),
  workspaceExpanded: localStorage.getItem("x-chat.workspaceExpanded") === "1",
  /** True while the right panel width is animating. Chat column stays frozen so the transcript does not reflow each frame. */
  workspaceLayoutAnimating: false,
  workspaceFileMode: "tree" as WorkspaceFileMode,
  /** In space mode, toggles the right Files pane between the working directory, active session directory, and space metadata directory. */
  spaceFileScope: "workspace" as "workspace" | "session" | "meta",
  workspaceSearchFocusSeq: 0,
  /** Pending file to reveal and highlight in the WorkspacePanel file tree. */
  workspaceReveal: null as { path: string[]; seq: number } | null,
  /** Pending diff snapshot target to focus in the WorkspacePanel changes tab. */
  workspaceChangeTarget: null as { turnId: string; filePath?: string; seq: number } | null,
  /** Pending tool call target to select and scroll to in TrajectoryPanel. */
  trajectoryFocusTarget: null as { toolCallId: string; seq: number } | null,
  settingsOpen: false,
  settingsTab: "agents" as string,
  /** Currently active tab inside SettingsDialog (used to suppress overlapping global toasts). */
  settingsActiveTab: "agents" as string,
  botsOpen: false,
  commandMenuOpen: false,
  userAvatar: localStorage.getItem("x-chat.userAvatar") || "",
  /** Tracks turn completion outcomes per conversation for sidebar status badges. */
  turnOutcome: {} as Record<string, "done" | "unseen" | "error">,
  /** Pending model/thought choices held during initial connect + setConfig so ChatView never flashes back to agent defaults. */
  startingModels: {} as Record<string, string>,
  startingThoughts: {} as Record<string, string>,
  /** Dismissed error notification keys ("conv:<id>" / "space:<sessionId>"); cleared on new errors or recovery. */
  dismissedErrorNotifs: {} as Record<string, true>,
  /** Cached ACP model lists per agentId so New Chat, Bot and Space can pick models before connecting. */
  cachedModels: (() => {
    try {
      return JSON.parse(localStorage.getItem("x-chat.agentModels") || "{}") as Record<string, ConfigOption>;
    } catch {
      return {};
    }
  })(),
  /** Cached ACP thinking/reasoning effort options per agentId. */
  cachedThoughts: (() => {
    try {
      return JSON.parse(localStorage.getItem("x-chat.agentThoughts") || "{}") as Record<string, ConfigOption>;
    } catch {
      return {};
    }
  })(),
  probingModels: {} as Record<string, boolean>,
  probeErrors: {} as Record<string, string>,
  agentUpdateProgress: null as AgentUpdateProgress | null,
  agentUpdateProgressById: {} as Record<string, AgentUpdateProgress>,
  /** Output lines of a running install, keyed by agent id. */
  agentUpdateLogsById: {} as Record<string, string[]>,
  /** Most recent conversation import/export job, kept while settings is closed. */
  transferJob: null as TransferJob | null,
  /** Live preview override while editing theme settings before saving. */
  themePreview: null as {
    theme?: Settings["theme"];
    themeBackground?: "acrylic" | "solid";
    logoColor?: LogoColorValue;
    width?: number;
  } | null,
  /** Live preview override while editing terminal settings before saving. */
  terminalPreview: null as TerminalSettings | null,
  /** Live remote-control status of the local desktop host. */
  remoteStatus: null as RemoteStatus | null,
  /** True when opened as a standalone static web/PWA client with no local host connected yet. */
  remoteStandby: false,
});

export function resolveChatModel(agentId: string, explicit?: ChatModelPref | null): ChatModelPref | null {
  if (explicit?.value) return explicit;
  const fixed = store.settings?.chatModels?.[agentId];
  if (fixed?.value) return fixed;
  const cached = store.cachedModels[agentId];
  const pref = getChatPreferredModel(agentId);
  if (pref && (!flattenModels(cached).length || flattenModels(cached).some((m) => m.value === pref.value))) {
    return { configId: cached?.id || pref.configId, value: pref.value };
  }
  return cached?.currentValue ? { configId: cached.id, value: String(cached.currentValue) } : null;
}

export function chatModelWarning(agentId: string, model?: ChatModelPref | null): string {
  if (!model?.value) return "";
  if (store.probingModels[agentId]) return "正在获取模型列表…";
  if (store.probeErrors[agentId]) return `模型列表不可用：${store.probeErrors[agentId]}`;
  const option = store.cachedModels[agentId];
  if (!flattenModels(option).length) return `模型列表不可用，尚未验证 ${model.value}；请获取或刷新模型列表`;
  if (option?.id !== model.configId || !flattenModels(option).some((m) => m.value === model.value)) {
    return `配置的模型 ${model.value} 已不在可用列表中，请重新选择或清除固定默认`;
  }
  return "";
}

const CHAT_MODELS_STORAGE_KEY = "x-chat.chatModels";
const CHAT_THOUGHTS_STORAGE_KEY = "x-chat.chatThoughts";

function readChatModelPrefs(): Record<string, ChatModelPref> {
  try {
    return JSON.parse(localStorage.getItem(CHAT_MODELS_STORAGE_KEY) || "{}") as Record<string, ChatModelPref>;
  } catch {
    return {};
  }
}

export function getChatPreferredModel(agentId: string): ChatModelPref | null {
  if (!agentId) return null;
  const hit = readChatModelPrefs()[agentId];
  return hit?.value ? hit : null;
}

export function setChatPreferredModel(agentId: string, configId: string, value: string) {
  if (!agentId || !value) return;
  const prefs = readChatModelPrefs();
  prefs[agentId] = { configId: configId || "model", value };
  try {
    localStorage.setItem(CHAT_MODELS_STORAGE_KEY, JSON.stringify(prefs));
  } catch {
    /* ignore quota errors */
  }
}

function readChatThoughtPrefs(): Record<string, string> {
  try {
    return JSON.parse(localStorage.getItem(CHAT_THOUGHTS_STORAGE_KEY) || "{}") as Record<string, string>;
  } catch {
    return {};
  }
}

export function getChatPreferredEffort(agentId: string): string {
  if (!agentId) return "";
  return readChatThoughtPrefs()[agentId] || "";
}

export function setChatPreferredEffort(agentId: string, value: string) {
  if (!agentId) return;
  const prefs = readChatThoughtPrefs();
  if (value) {
    prefs[agentId] = value;
  } else {
    delete prefs[agentId];
  }
  try {
    localStorage.setItem(CHAT_THOUGHTS_STORAGE_KEY, JSON.stringify(prefs));
  } catch {
    /* ignore quota errors */
  }
}

function captureModels(agentId: string | undefined, configOptions: ConfigOption[] | undefined, updateDefault = false) {
  if (!agentId) return;
  const opt = findModelOption(configOptions);
  if (updateDefault && !opt?.options?.length) {
    delete store.cachedModels[agentId];
    try { localStorage.setItem("x-chat.agentModels", JSON.stringify(store.cachedModels)); } catch { /* quota */ }
  }
  if (opt?.options?.length) {
    store.cachedModels[agentId] = mergeCachedConfigOption(store.cachedModels[agentId], opt, updateDefault);
    try {
      localStorage.setItem("x-chat.agentModels", JSON.stringify(store.cachedModels));
    } catch {
      /* ignore quota errors */
    }
  }
  const thoughtOpt = findThoughtOption(configOptions);
  if (thoughtOpt?.options?.length) {
    store.cachedThoughts[agentId] = mergeCachedConfigOption(store.cachedThoughts[agentId], thoughtOpt, updateDefault);
    try {
      localStorage.setItem("x-chat.agentThoughts", JSON.stringify(store.cachedThoughts));
    } catch {
      /* ignore quota errors */
    }
  }
}

export function setUserAvatar(dataUrl: string) {
  store.userAvatar = dataUrl;
  if (dataUrl) {
    localStorage.setItem("x-chat.userAvatar", dataUrl);
  } else {
    localStorage.removeItem("x-chat.userAvatar");
  }
}

export function isArchived(id: string): boolean {
  return Boolean(store.metas[id]?.archived);
}

export async function setArchived(id: string, archived: boolean) {
  store.metas[id] = await api.archive(id, archived);
}

watch(
  () => store.navMode,
  (v) => localStorage.setItem("x-chat.navMode", v),
);
watch(
  () => [store.navMode, store.activeSpaceId] as const,
  () => {
    store.spaceFileScope = "workspace";
  },
);
watch(
  () => store.navMode,
  (mode) => {
    // 空间模式下右侧面板默认展示 Bot 列表；离开空间模式回到文件视图。
    if (mode === "space") store.workspaceTab = "bots";
    else if (store.workspaceTab === "bots") store.workspaceTab = "files";
  },
  { immediate: true },
);
const mobileMql = typeof window !== "undefined" ? window.matchMedia("(max-width: 768px)") : null;
export const isMobile = ref(Boolean(mobileMql?.matches));
if (mobileMql) {
  const onMobileChange = (e: MediaQueryListEvent) => {
    isMobile.value = e.matches;
    if (e.matches) {
      store.sidebarCollapsed = true;
      store.workspaceOpen = false;
    }
  };
  mobileMql.addEventListener("change", onMobileChange);
}

export function closeSidebarOnMobile() {
  if (isMobile.value && !store.sidebarCollapsed) {
    store.sidebarCollapsed = true;
  }
}

watch(
  () => store.sidebarCollapsed,
  (v) => {
    if (!isMobile.value) localStorage.setItem("x-chat.sidebar", v ? "0" : "1");
  },
);
watch(
  () => store.workspaceOpen,
  (v) => {
    if (!isMobile.value) localStorage.setItem("x-chat.workspaceOpen", v ? "1" : "0");
    if (v && isMobile.value) store.sidebarCollapsed = true;
  },
);
watch(
  () => store.settingsOpen,
  (open) => {
    if (open) closeSidebarOnMobile();
  },
);
watch(
  () => store.workspaceTab,
  (v) => localStorage.setItem("x-chat.workspaceTab", v),
);
watch(
  () => store.workspaceWidth,
  (v) => localStorage.setItem("x-chat.workspaceWidth.v3", String(Math.round(v))),
);
watch(
  () => store.workspaceDockedWidth,
  (v) => localStorage.setItem("x-chat.workspaceDockedWidth.v2", String(Math.round(v))),
);
watch(
  () => store.workspaceExpanded,
  (v) => localStorage.setItem("x-chat.workspaceExpanded", v ? "1" : "0"),
);
watch(
  () => store.currentCwd,
  (v) => {
    store.cwdInitialized = true;
    localStorage.setItem("x-chat.cwd", v);
  },
);

function normalizeSlashPath(p: string): string {
  const parts = p.replace(/\\/g, "/").split("/");
  const isAbs = p.startsWith("/") || /^[a-zA-Z]:\//.test(p.replace(/\\/g, "/"));
  const drive = /^[a-zA-Z]:\//.test(p.replace(/\\/g, "/")) ? parts.shift()! : "";
  const stack: string[] = [];
  for (const seg of parts) {
    if (!seg || seg === ".") continue;
    if (seg === "..") {
      if (stack.length && stack[stack.length - 1] !== "..") stack.pop();
      else if (!isAbs) stack.push("..");
    } else {
      stack.push(seg);
    }
  }
  if (drive) return `${drive}/${stack.join("/")}`;
  return (isAbs ? "/" : "") + stack.join("/");
}

/**
 * Resolves a local file link or path (file://, absolute, ~/, or relative, with optional :line:col)
 * into a workspace-relative path inside `cwd`. Returns null if it is a web URL or outside `cwd`.
 */
export function resolveWorkspaceRelPath(target: string, cwd: string): string | null {
  let raw = target.trim();
  if (!raw || raw.startsWith("#")) return null;

  // Reject web or unsafe schemes, while allowing file:// and Windows drive letters (C:\...)
  const schemeMatch = raw.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
  if (schemeMatch) {
    const scheme = schemeMatch[1].toLowerCase();
    const isWinDrive = scheme.length === 1 && /^([a-zA-Z]):[\\/]/.test(raw);
    if (scheme === "file") {
      try {
        const u = new URL(raw);
        raw = decodeURIComponent(u.pathname);
        if (/^\/[a-zA-Z]:\//.test(raw)) raw = raw.slice(1);
      } catch {
        raw = raw.replace(/^file:\/\/(?:localhost)?/i, "");
        try {
          raw = decodeURIComponent(raw);
        } catch {
          /* keep raw */
        }
      }
    } else if (!isWinDrive) {
      return null;
    }
  }

  // Strip #L12 / :line / :line:col suffixes often attached by coding agents
  raw = raw.replace(/#.*$/, "").replace(/:\d+(?::\d+)?$/, "").trim();
  if (!raw) return null;

  const home = (store.boot?.home ?? "").replace(/\\/g, "/").replace(/\/+$/, "");
  const expand = (p: string) => {
    const s = p.replace(/\\/g, "/");
    if (home && (s === "~" || s.startsWith("~/"))) return home + s.slice(1);
    return s;
  };

  const baseCwd = normalizeSlashPath(expand(cwd.trim())).replace(/\/+$/, "");
  if (!baseCwd) return null;

  const expanded = expand(raw);
  const isAbs = expanded.startsWith("/") || /^[a-zA-Z]:\//.test(expanded);
  if (isAbs) {
    const clean = normalizeSlashPath(expanded);
    const isWin = /^[a-zA-Z]:\//.test(baseCwd);
    const prefix = baseCwd + "/";
    const matches = isWin
      ? clean.toLowerCase().startsWith(prefix.toLowerCase())
      : clean.startsWith(prefix);
    if (!matches) return null;
    const rel = clean.slice(prefix.length).replace(/^\/+/, "");
    return rel || null;
  }

  const rel = normalizeSlashPath(expanded);
  if (!rel || rel === "." || rel === ".." || rel.startsWith("../")) return null;
  return rel;
}

export interface SpaceLinkCandidate {
  scope: "workspace" | "session" | "meta";
  root: string;
  rel: string;
  target: string;
}

function normalizePathCompareKey(p: string): string {
  const norm = normalizeSlashPath(p.trim()).replace(/\/+$/, "");
  return /^[a-zA-Z]:\//.test(norm) ? norm.toLowerCase() : norm;
}

function isRelativeWorkspaceHref(href: string): boolean {
  const raw = href.trim();
  if (!raw || raw.startsWith("#")) return false;
  const noLoc = raw.replace(/#.*$/, "").replace(/:\d+(?::\d+)?$/, "").trim();
  if (!noLoc) return false;
  if (/^([a-zA-Z][a-zA-Z0-9+.-]*):/.test(noLoc)) return false;
  const slash = noLoc.replace(/\\/g, "/");
  return !slash.startsWith("/") && slash !== "~" && !slash.startsWith("~/");
}

function extractTargetSuffix(target: string): string {
  const raw = target.trim();
  const hashIdx = raw.indexOf("#");
  const beforeHash = hashIdx >= 0 ? raw.slice(0, hashIdx) : raw;
  const hashPart = hashIdx >= 0 ? raw.slice(hashIdx) : "";
  const colonMatch = beforeHash.match(/:\d+(?::\d+)?$/);
  return (colonMatch ? colonMatch[0] : "") + hashPart;
}

/**
 * Builds ordered candidate roots for resolving a link inside a collaboration space.
 * Every candidate's `root` matches the WorkspacePanel `filesCwd` of its `scope`
 * ("workspace" -> cwd, "session" -> sessionDir, "meta" -> spaceDir) so switching
 * `spaceFileScope` keeps the opened editor tab and file tree aligned.
 */
export function resolveSpaceLinkCandidates(
  href: string,
  dirs: { cwd: string; sessionDir: string; spaceDir: string },
): SpaceLinkCandidate[] {
  const candidates: SpaceLinkCandidate[] = [];
  const seenKeys = new Set<string>();
  const isRel = isRelativeWorkspaceHref(href);
  const suffix = isRel ? extractTargetSuffix(href) : "";
  const cwdKey = dirs.cwd ? normalizePathCompareKey(dirs.cwd) : "";
  const sessionKey = dirs.sessionDir ? normalizePathCompareKey(dirs.sessionDir) : "";
  const spaceKey = dirs.spaceDir ? normalizePathCompareKey(dirs.spaceDir) : "";

  const pushCandidate = (
    scope: SpaceLinkCandidate["scope"],
    root: string,
    rel: string,
    target: string,
  ) => {
    const key = `${normalizePathCompareKey(root)}\0${rel}`;
    if (seenKeys.has(key)) return;
    seenKeys.add(key);
    candidates.push({ scope, root, rel, target });
  };

  const addDirect = (scope: SpaceLinkCandidate["scope"], root: string) => {
    if (!root) return;
    const rel = resolveWorkspaceRelPath(href, root);
    if (!rel) return;
    pushCandidate(scope, root, rel, href);
  };

  const addWorkspaceSubdir = (scope: SpaceLinkCandidate["scope"], root: string) => {
    if (!root || !isRel) return;
    if (cwdKey && normalizePathCompareKey(`${root}/workspace`) === cwdKey) return;
    const rel = resolveWorkspaceRelPath(href, root);
    if (!rel || rel === "workspace" || rel.startsWith("workspace/")) return;
    const subRel = `workspace/${rel}`;
    pushCandidate(scope, root, subRel, `${subRel}${suffix}`);
  };

  addDirect("workspace", dirs.cwd);
  addWorkspaceSubdir("session", dirs.sessionDir);
  if (dirs.sessionDir && sessionKey !== cwdKey) {
    addDirect("session", dirs.sessionDir);
  }
  if (dirs.spaceDir && spaceKey !== cwdKey && spaceKey !== sessionKey) {
    addDirect("meta", dirs.spaceDir);
  }
  addWorkspaceSubdir("meta", dirs.spaceDir);

  return candidates;
}

let workspaceRevealSeq = 0;
let workspaceChangeSeq = 0;

function extractTargetLocation(target: string): { line?: number; column?: number } {
  const hashMatch = target.match(/#L(\d+)(?:C(\d+))?/i);
  if (hashMatch) {
    const line = Number(hashMatch[1]);
    const column = hashMatch[2] ? Number(hashMatch[2]) : undefined;
    return { line: line > 0 ? line : undefined, column: column && column > 0 ? column : undefined };
  }
  const colonMatch = target.replace(/#.*$/, "").match(/:(\d+)(?::(\d+))?$/);
  if (colonMatch) {
    const line = Number(colonMatch[1]);
    const column = colonMatch[2] ? Number(colonMatch[2]) : undefined;
    return { line: line > 0 ? line : undefined, column: column && column > 0 ? column : undefined };
  }
  return {};
}

export const fileViewerMode = computed<FileViewerMode>(() => editorDisplayMode.value);

export async function setFileViewerMode(mode: FileViewerMode) {
  const next: FileViewerMode = mode === "floating" ? "floating" : "docked";
  setEditorDisplayModeLocal(next);
  if (next === "docked" && workspaceEditor.tabs.length > 0 && workspaceEditor.open) {
    store.workspaceOpen = true;
    showFilesTab();
  }
  if (store.settings && store.settings.fileViewerMode !== next) {
    await saveSettings({ fileViewerMode: next }).catch(() => {});
  }
}

/** Opens a file inside the current workspace in the docked panel or floating code window. */
export function openWorkspaceFile(target: string, cwd?: string): boolean {
  const base = cwd ?? activeWorkspaceCwd.value;
  const rel = resolveWorkspaceRelPath(target, base);
  if (!rel) return false;
  const segments = rel.split("/").filter(Boolean);
  if (!segments.length) return false;
  const loc = extractTargetLocation(target);
  openEditorFile(base, segments.join("/"), {
    line: loc.line,
    column: loc.column,
    reloadIfClean: true,
  });
  if (editorDisplayMode.value === "docked") {
    store.workspaceOpen = true;
  } else if (store.workspaceOpen && workspaceTabs.tabs.some((t) => t.id === workspaceTabs.activeId && t.kind === "files")) {
    store.workspaceReveal = { path: segments, seq: ++workspaceRevealSeq };
  }
  return true;
}

/** Opens the right workspace panel to the Changes tab, optionally focusing a turn and file. */
export function openWorkspaceChanges(turnId?: string, filePath?: string) {
  store.workspaceOpen = true;
  openSingletonTab("changes");
  store.workspaceChangeTarget = {
    turnId: turnId ?? "",
    filePath,
    seq: ++workspaceChangeSeq,
  };
}

/** Opens the right workspace panel to the Explorer tree and highlights `relPath`. */
export function revealWorkspaceFileInTree(relPath: string) {
  const segments = relPath.split("/").filter(Boolean);
  if (!segments.length) return;
  store.workspaceOpen = true;
  openSingletonTab("files");
  store.workspaceReveal = { path: segments, seq: ++workspaceRevealSeq };
}

/** Opens the right workspace panel directly into Content Search tab and focuses the query box. */
export function openWorkspaceSearch() {
  store.workspaceOpen = true;
  openSingletonTab("search");
  store.workspaceSearchFocusSeq++;
}

type TermOutListener = (id: string, data: string) => void;
type TermExitListener = (id: string, exitCode: number) => void;
type AgentUpdateListener = (progress: AgentUpdateProgress) => void;
const termOutListeners = new Set<TermOutListener>();
const termExitListeners = new Set<TermExitListener>();
const agentUpdateListeners = new Set<AgentUpdateListener>();

export function onTermOut(fn: TermOutListener): () => void {
  termOutListeners.add(fn);
  return () => termOutListeners.delete(fn);
}

export function onTermExit(fn: TermExitListener): () => void {
  termExitListeners.add(fn);
  return () => termExitListeners.delete(fn);
}

export function onAgentUpdate(fn: AgentUpdateListener): () => void {
  agentUpdateListeners.add(fn);
  return () => agentUpdateListeners.delete(fn);
}

// ------------------------------------------------------------------ theme

const media = window.matchMedia("(prefers-color-scheme: dark)");
const systemDark = ref(media.matches);
media.addEventListener("change", (e) => (systemDark.value = e.matches));

// Settings arrive with the bootstrap round-trip, so until then both the theme
// and the background fall back to what the last run cached; index.html paints
// the same values before the bundle loads, so no frame shows another color.
function cached<T extends string>(key: string, allowed: readonly T[]): T | null {
  try {
    const raw = localStorage.getItem(key);
    const v = raw === null ? null : JSON.parse(raw);
    return allowed.includes(v) ? (v as T) : null;
  } catch {
    return null;
  }
}

export const isDark = computed(() => {
  const t = store.themePreview?.theme ?? store.settings?.theme ?? cached("x-chat.theme", ["light", "dark", "system"] as const) ?? "system";
  return t === "dark" || (t === "system" && systemDark.value);
});

/** Solid until the app is ready: the boot screen never shows the ambient layer. */
export const themeBackground = computed<"acrylic" | "solid">(() => {
  if (!store.ready) return "solid";
  return (store.themePreview?.themeBackground ?? store.settings?.themeBackground) === "acrylic" ? "acrylic" : "solid";
});

/** Default, minimum and maximum width (px) of the chat message column. */
export const CHAT_WIDTH_DEFAULT = 840;
export const CHAT_WIDTH_MIN = 560;
export const CHAT_WIDTH_MAX = 1400;

export const logoColor = computed<LogoColorValue>(() => {
  if (store.themePreview?.logoColor !== undefined) return normalizeLogoColor(store.themePreview.logoColor);
  if (store.settings) return normalizeLogoColor(store.settings.logoColor);
  return cached(LOGO_COLOR_STORAGE_KEY, ALLOWED_LOGO_COLORS) ?? "";
});

export const chatWidth = computed(() => {
  const raw = store.themePreview?.width ?? store.settings?.chatWidth ?? 0;
  return raw > 0 ? Math.min(CHAT_WIDTH_MAX, Math.max(CHAT_WIDTH_MIN, raw)) : CHAT_WIDTH_DEFAULT;
});

export const terminalConfig = computed(() =>
  resolveTerminalConfig(store.terminalPreview ?? store.settings?.terminal),
);

watch(
  chatWidth,
  (px) => {
    document.documentElement.style.setProperty("--content-width", `${px}px`);
  },
  { immediate: true },
);

let themeSwitchFrameA = 0;
let themeSwitchFrameB = 0;
let themeSwitchTimer: ReturnType<typeof setTimeout> | undefined;

function suppressTransitionsForFrame() {
  const cl = document.documentElement?.classList;
  if (!cl) return;
  cl.add("xc-theme-switching");
  if (themeSwitchFrameA && typeof cancelAnimationFrame === "function") {
    cancelAnimationFrame(themeSwitchFrameA);
    themeSwitchFrameA = 0;
  }
  if (themeSwitchFrameB && typeof cancelAnimationFrame === "function") {
    cancelAnimationFrame(themeSwitchFrameB);
    themeSwitchFrameB = 0;
  }
  if (themeSwitchTimer !== undefined) {
    clearTimeout(themeSwitchTimer);
    themeSwitchTimer = undefined;
  }
  const finish = () => {
    cl.remove("xc-theme-switching");
    themeSwitchFrameA = 0;
    themeSwitchFrameB = 0;
    themeSwitchTimer = undefined;
  };
  if (typeof requestAnimationFrame === "function") {
    // Hold through two animation frames so both the synchronous CSS-var flip and
    // post-flush antdv-next style updates paint without triggering hundreds of transitions.
    themeSwitchFrameA = requestAnimationFrame(() => {
      themeSwitchFrameA = 0;
      themeSwitchFrameB = requestAnimationFrame(finish);
    });
    themeSwitchTimer = setTimeout(finish, 180);
  } else {
    finish();
  }
}

watch(
  isDark,
  (dark, prev) => {
    if (prev !== undefined) suppressTransitionsForFrame();
    const root = document.documentElement;
    root.dataset.theme = dark ? "dark" : "light";
    root.style.colorScheme = dark ? "dark" : "light";
    root.style.removeProperty?.("background");
  },
  { immediate: true },
);

watch(
  themeBackground,
  (bg, prev) => {
    if (prev !== undefined) suppressTransitionsForFrame();
    document.documentElement.dataset.bg = bg;
  },
  { immediate: true },
);

watch(
  logoColor,
  (color) => {
    applyLogoColorToDocument(color);
  },
  { immediate: true },
);

watch(
  () => store.settings?.fileViewerMode,
  (mode) => {
    if (mode === "floating" || mode === "docked") {
      const wasDocked = editorDisplayMode.value === "docked";
      setEditorDisplayModeLocal(mode);
      if (mode === "docked" && !wasDocked && workspaceEditor.tabs.length > 0 && workspaceEditor.open) {
        store.workspaceOpen = true;
        showFilesTab();
      }
    }
  },
  { immediate: true },
);

// -------------------------------------------------------------- selectors

export const activeMeta = computed(() => (store.activeId ? store.metas[store.activeId] ?? null : null));
export const activeSpace = computed(() => (store.activeSpaceId ? store.spaces[store.activeSpaceId] ?? null : null));
export const activeSpaceTranscriptState = computed(() =>
  store.activeSpaceSessionId ? store.spaceTranscriptSessions[store.activeSpaceSessionId]?.state ?? null : null,
);
export const activeSpacePendingPermissions = computed(() => activeSpaceTranscriptState.value?.pendingPermissions ?? []);
export const activeSpaceOpenRuns = computed(() => activeSpaceTranscriptState.value?.openRuns ?? []);

export const activeSpaceTranscript = computed(() =>
  store.activeSpaceSessionId ? store.spaceTranscripts[store.activeSpaceSessionId] ?? null : null,
);
export const activeSpaceMembers = computed(() =>
  store.activeSpaceSessionId ? store.spaceMembers[store.activeSpaceSessionId] ?? [] : [],
);
export const activeSpacePendingDispatches = computed(() =>
  store.activeSpaceSessionId ? store.spacePendingDispatches[store.activeSpaceSessionId] ?? [] : [],
);
export const activeSpaceQueuedTasks = computed(() =>
  store.activeSpaceSessionId ? store.spaceQueuedTasks[store.activeSpaceSessionId] ?? [] : [],
);
export const activeSpaceBoard = computed(() =>
  store.activeSpaceSessionId ? store.spaceBoards[store.activeSpaceSessionId] ?? null : null,
);
export const activeSpaceSession = computed(() => {
  const sp = activeSpace.value;
  if (!sp || !store.activeSpaceSessionId) return null;
  return sp.sessions?.find((s) => s.id === store.activeSpaceSessionId) ?? null;
});
export const activeSpaceSessionDir = computed(() =>
  store.navMode === "space" ? activeSpaceSession.value?.dir || "" : "",
);
export const LEADER_BOT_ID = "__leader__";

// Live member rows for the active space; falls back to a static roster derived
// from space settings when no live push has arrived yet (e.g. right after open).
export const activeSpaceMembersLive = computed<SpaceMemberLive[]>(() => {
  const sp = activeSpace.value;
  if (!sp) return [];
  if (activeSpaceMembers.value.length > 0) return activeSpaceMembers.value;
  const dedicated = sp.leaderMode === "agent" || (!sp.leaderMode && Boolean(sp.leaderAgentId));
  const out: SpaceMemberLive[] = [];
  if (dedicated && sp.leaderAgentId) {
    const a = store.agents.find((x) => x.id === sp.leaderAgentId);
    out.push({
      botId: LEADER_BOT_ID,
      botName: sp.leaderName || "超管",
      agentId: sp.leaderAgentId,
      agentName: a?.name || sp.leaderAgentId,
      isLead: true,
      status: "idle" as const,
    });
  }
  for (const id of sp.memberBotIds ?? []) {
    const b = botById(id);
    const effectiveAgentId = sp.memberOverrides?.[id]?.agentId || b?.agentId || "";
    const agent = store.agents.find((x) => x.id === effectiveAgentId);
    out.push({
      botId: id,
      botName: b?.name || id,
      agentId: effectiveAgentId,
      agentName: agent?.name || effectiveAgentId,
      isLead: !dedicated && id === sp.leadBotId,
      status: "idle" as const,
    });
  }
  return out;
});
/** Members of the active session to number as "#1" / "#2", see spaceInstances.ts. */
export const activeSpaceNumberedBots = computed(() =>
  numberedSpaceBots(
    activeSpaceMembersLive.value,
    activeSpaceTranscriptState.value?.index ?? [],
    (activeSpaceTranscript.value?.items ?? []).filter((it) => it.kind === "bot_run"),
  ),
);
export function isInternalScratchDir(dir?: string | null): boolean {
  const raw = (dir ?? "").trim();
  const scratch = (store.boot?.scratchDir ?? "").trim();
  if (!raw || !scratch) return false;
  const a = normalizeProjectDir(raw);
  const b = normalizeProjectDir(scratch);
  if (!a || !b) return false;
  if (store.boot?.platform === "windows" || store.boot?.platform === "darwin") {
    return a.toLowerCase() === b.toLowerCase();
  }
  return a === b;
}

export function defaultRecentDir(): string {
  for (const d of store.settings?.recentDirs ?? []) {
    const trimmed = d.trim();
    if (trimmed && !isInternalScratchDir(trimmed)) return trimmed;
  }
  return "";
}

export const activeWorkspaceCwd = computed(() => {
  if (store.navMode === "space") {
    const sp = activeSpace.value;
    if (!sp) return "";
    return sp.cwd || activeSpaceSession.value?.workspaceDir || sp.workspaceDir || sp.dir || "";
  }
  if (activeMeta.value) {
    const cwd = activeMeta.value.cwd || "";
    return isInternalScratchDir(cwd) ? "" : cwd;
  }
  if (store.cwdInitialized) return isInternalScratchDir(store.currentCwd) ? "" : store.currentCwd || "";
  return (!isInternalScratchDir(store.currentCwd) && store.currentCwd) || defaultRecentDir();
});
export const activeLive = computed(() => (store.activeId ? store.lives[store.activeId] ?? idleLive() : idleLive()));
export function liveOf(id?: string | null): LiveState {
  return id ? store.lives[id] ?? idleLive() : idleLive();
}
export const activeTranscript = computed(() => (store.activeId ? store.transcripts[store.activeId] ?? null : null));

/**
 * Btw (旁聊) exists only for agents advertising ACP session/fork: the thread
 * forks the conversation's full ACP history instead of paying for a summary,
 * and unsupported agents get no btw entry at all.
 */
export const btwAvailable = computed(() => {
  if (store.navMode !== "chat" || !store.activeId) return false;
  const meta = store.metas[store.activeId];
  if (!meta || meta.ephemeral || !meta.acpSessionId) return false;
  return store.lives[store.activeId]?.capabilities?.fork === true;
});

export const sortedMetas = computed(() =>
  Object.values(store.metas)
    .filter((m) => !m.ephemeral)
    .sort((a, b) => b.updatedAt - a.updatedAt),
);

export const sortedSpaces = computed(() =>
  Object.values(store.spaces).sort(
    (a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)) || b.updatedAt - a.updatedAt,
  ),
);

export function agentById(id: string): AgentInfo | undefined {
  return store.agents.find((a) => a.id === id);
}

export const platform = computed(() => store.boot?.platform ?? "");
export const isMac = computed(() => platform.value === "darwin" || (!inApp && /Mac/.test(navigator.platform)));
export const hasTrafficLights = computed(() => inApp && isMac.value);

// ------------------------------------------------------------------ boot

function notifyCtxFor(conversationId: string) {
  return {
    conversationId,
    activeId: store.activeId,
    meta: store.metas[conversationId],
    settings: store.settings,
    onSelect: (id: string) => void select(id),
  };
}

// Revision identifies append batches, since Open can compact individual events.
interface ChatStream {
  epoch: string | null;
  retiredEpochs: Set<string>;
  revision: number | null;
  /** True for a freshly created empty chat whose first host push will start at revision 1. */
  fresh?: boolean;
  pending: Map<number, HostEvent[]>;
  liveVersion: number;
  metaVersion: number;
  load?: Promise<void>;
  retryTimer?: ReturnType<typeof setTimeout>;
}
let hostGeneration = 0;
let settingsVersion = 0;
const chatStreams = new Map<string, ChatStream>();
/** Raw (non-reactive) event logs per loaded conversation so Trajectory builds lazily on demand. */
const rawEventsById = new Map<string, HostEvent[]>();

function yieldToMain(): Promise<void> {
  const sched = (globalThis as { scheduler?: { yield?: () => Promise<void> } }).scheduler;
  if (sched && typeof sched.yield === "function") {
    return sched.yield();
  }
  return new Promise((resolve) => setTimeout(resolve, 0));
}

export function ensureTrajectory(id: string | null | undefined): Trajectory | null {
  if (!id) return null;
  const existing = store.trajectories[id];
  if (existing) return existing;
  const events = rawEventsById.get(id);
  if (!events) return null;
  const trj = emptyTrajectory();
  if (events.length) applyTrajectory(trj, events);
  store.trajectories[id] = trj;
  return store.trajectories[id];
}
function chatStream(id: string): ChatStream {
  let stream = chatStreams.get(id);
  if (!stream) {
    stream = { epoch: null, retiredEpochs: new Set(), revision: null, pending: new Map(), liveVersion: 0, metaVersion: 0 };
    chatStreams.set(id, stream);
  }
  return stream;
}
function setStreamEpoch(stream: ChatStream, epoch: string) {
  if (stream.epoch === epoch) return;
  const wasFresh = stream.epoch === null && Boolean(stream.fresh);
  if (stream.epoch !== null) stream.retiredEpochs.add(stream.epoch);
  stream.epoch = epoch;
  stream.retiredEpochs.delete(epoch);
  stream.fresh = false;
  stream.revision = wasFresh ? 0 : null;
  stream.pending.clear();
}
function seedFreshTranscript(id: string) {
  const stream = chatStream(id);
  if (stream.epoch === null && stream.revision === null && !stream.load) {
    if (!store.transcripts[id]) store.transcripts[id] = emptyTranscript();
    if (!rawEventsById.has(id)) rawEventsById.set(id, []);
    stream.fresh = true;
  }
}
function scheduleChatSync(id: string, stream: ChatStream) {
  const needed = stream.revision === null || stream.pending.size > 0;
  if (!needed && stream.retryTimer !== undefined) {
    clearTimeout(stream.retryTimer);
    stream.retryTimer = undefined;
  }
  if (!needed || stream.load || stream.retryTimer !== undefined || !store.transcripts[id]) return;
  const generation = hostGeneration;
  stream.retryTimer = setTimeout(() => {
    stream.retryTimer = undefined;
    if (generation === hostGeneration && chatStreams.get(id) === stream) void load(id).catch(() => {});
  }, 500);
}
function drainChatStream(id: string, stream: ChatStream) {
  const tr = store.transcripts[id];
  if (tr && !stream.load && stream.revision !== null) {
    while (stream.revision !== null && stream.pending.has(stream.revision + 1)) {
      const revision: number = stream.revision + 1;
      const events = stream.pending.get(revision)!;
      apply(tr, events);
      const rawList = rawEventsById.get(id);
      if (rawList) {
        rawList.push(...events);
      } else {
        rawEventsById.set(id, [...events]);
      }
      if (store.trajectories[id]) {
        applyTrajectory(store.trajectories[id], events);
      }
      stream.pending.delete(revision);
      stream.revision = revision;
    }
  }
  scheduleChatSync(id, stream);
}
function acceptChatPush(p: Extract<Push, { kind: "events" }>): boolean {
  const stream = chatStream(p.conversationId);
  if (stream.retiredEpochs.has(p.epoch)) return false;
  setStreamEpoch(stream, p.epoch);
  if ((stream.revision !== null && p.revision <= stream.revision) || stream.pending.has(p.revision)) return false;
  // Unopened chats only need notification deduplication; Open will include these persisted events.
  stream.pending.set(p.revision, store.transcripts[p.conversationId] || stream.load ? p.events : []);
  drainChatStream(p.conversationId, stream);
  return true;
}
function forgetChatStream(id: string) {
  const stream = chatStreams.get(id);
  if (stream?.retryTimer !== undefined) clearTimeout(stream.retryTimer);
  chatStreams.delete(id);
  delete store.loading[id];
}

let hostPushSeq = 0;
let hostPushEpoch = "";

function resetPushCursor() {
  hostPushSeq = 0;
  hostPushEpoch = "";
}

function notePushCursor(seq?: number, epoch?: string) {
  if (typeof seq !== "number" || seq <= 0) return;
  if (epoch && hostPushEpoch && epoch !== hostPushEpoch) {
    hostPushSeq = 0;
  }
  if (epoch) hostPushEpoch = epoch;
  if (seq > hostPushSeq) hostPushSeq = seq;
}

function onPush(p: Push) {
  if (typeof p.seq === "number" && p.seq > 0) {
    if (p.pushEpoch && hostPushEpoch && p.pushEpoch !== hostPushEpoch) {
      hostPushSeq = 0;
    }
    if (p.pushEpoch) hostPushEpoch = p.pushEpoch;
    if (p.seq <= hostPushSeq) return;
    hostPushSeq = p.seq;
  }
  switch (p.kind) {
    case "events": {
      if (!acceptChatPush(p)) return;
      // Btw turns stream into the ephemeral transcript but never take part in
      // global notifications, turn outcomes or the sidebar's unseen badges.
      if (store.metas[p.conversationId]?.ephemeral) return;
      // Only real, previously unseen pushes notify. Snapshot replay/draining
      // above only reduces transcripts and never emits notifications.
      // Requests auto-resolved within the same batch (the sidecar answers them
      // before flushing) must not fire "需要你的确认" toasts.
      const settled = new Set(
        p.events.filter((e) => e.type === "permission_resolved").map((e) => e.requestId),
      );
      for (const ev of p.events) {
        if (ev.type === "permission_request" && !ev.resolved && !settled.has(ev.requestId)) {
          const detail = ev.toolCall?.title || ev.toolCall?.kind;
          notifyNeedYou(notifyCtxFor(p.conversationId), detail);
        } else if (ev.type === "turn_end") {
          const reason = String((ev as { stopReason?: string }).stopReason ?? "");
          const isScheduledTurn = Boolean((ev as { scheduled?: boolean }).scheduled);
          const errMsg =
            (ev as { error?: string }).error || (reason === "max_tokens" ? "回答超长被截断" : undefined);
          if (reason === "error" || reason === "max_tokens" || reason === "refusal" || Boolean(errMsg)) {
            delete store.dismissedErrorNotifs[`conv:${p.conversationId}`];
            store.turnOutcome[p.conversationId] = "error";
            if (!isScheduledTurn) notifyTurnDone(notifyCtxFor(p.conversationId), "error", errMsg);
          } else if (reason === "end_turn") {
            delete store.dismissedErrorNotifs[`conv:${p.conversationId}`];
            store.turnOutcome[p.conversationId] = store.activeId === p.conversationId ? "done" : "unseen";
            if (!isScheduledTurn) notifyTurnDone(notifyCtxFor(p.conversationId), "done");
          }
        }
      }
      return;
    }
    case "live": {
      chatStream(p.conversationId).liveVersion++;
      const prev = store.lives[p.conversationId]?.status;
      const hadHostSteer = Boolean(store.lives[p.conversationId]?.pendingSteer?.length);
      store.lives[p.conversationId] = p.live;
      if (store.metas[p.conversationId]?.ephemeral) return;
      syncConversationPendingPermissions(p.conversationId, p.live.pendingRequests);
      captureModels(store.metas[p.conversationId]?.agentId, p.live.configOptions);
      if (p.live.status === "running") {
        delete store.turnOutcome[p.conversationId];
      delete store.startingModels[p.conversationId];
      delete store.startingThoughts[p.conversationId];
        delete store.dismissedErrorNotifs[`conv:${p.conversationId}`];
        manualStop.delete(p.conversationId);
      } else if (p.live.status === "error") {
        if (prev !== "error") delete store.dismissedErrorNotifs[`conv:${p.conversationId}`];
        store.turnOutcome[p.conversationId] = "error";
        steerPending.delete(p.conversationId);
      } else if (prev === "running" && (p.live.status === "ready" || p.live.status === "idle")) {
        delete store.dismissedErrorNotifs[`conv:${p.conversationId}`];
        if (!store.turnOutcome[p.conversationId]) {
          store.turnOutcome[p.conversationId] = store.activeId === p.conversationId ? "done" : "unseen";
        }
        const shouldSteer = steerPending.delete(p.conversationId);
        const wasManualStop = manualStop.delete(p.conversationId);
        // When the host already had a pendingSteer/interrupt queued, finishTurn
        // dispatches it directly; let that turn finish before draining frontend queues.
        if (!hadHostSteer && (shouldSteer || !wasManualStop)) {
          void drainQueue(p.conversationId);
        }
      }
      return;
    }
    case "meta":
      chatStream(p.conversationId).metaVersion++;
      store.metas[p.conversationId] = p.meta;
      if (p.meta.ephemeral && p.meta.btwParentId) {
        store.btwThreads[p.meta.btwParentId] = p.meta.id;
      }
      return;
    case "removed":
      forgetChatStream(p.conversationId);
      rawEventsById.delete(p.conversationId);
      delete store.metas[p.conversationId];
      delete store.transcripts[p.conversationId];
      delete store.trajectories[p.conversationId];
      delete store.lives[p.conversationId];
      delete store.turnOutcome[p.conversationId];
      delete store.startingModels[p.conversationId];
      delete store.startingThoughts[p.conversationId];
      delete store.dismissedErrorNotifs[`conv:${p.conversationId}`];
      delete store.queues[p.conversationId];
      delete store.drafts[p.conversationId];
      delete store.draftAttachments[p.conversationId];
      store.pendingPermissions = store.pendingPermissions.filter(
        (item) => item.conversationId !== p.conversationId,
      );
      steerPending.delete(p.conversationId);
      manualStop.delete(p.conversationId);
      for (const [parentId, tid] of Object.entries(store.btwThreads)) {
        if (tid === p.conversationId || parentId === p.conversationId) {
          delete store.btwThreads[parentId];
          delete store.btwDrafts[parentId];
        }
      }
      if (store.activeId === p.conversationId) {
        store.activeId = null;
      }
      return;
    case "focus":
      if (!p.conversationId) return;
      if (!store.ready) {
        pendingFocusTarget = p.conversationId;
        return;
      }
      applyFocusTarget(p.conversationId);
      return;
    case "settings":
      settingsVersion++;
      store.settings = p.settings;
      return;
    case "agent_update":
      // Streaming per-agent inspect completions only update the table via listeners;
      // avoid clobbering active upgrade/install progress bars.
      if (!(p.agentUpdate.stage === "inspecting" && p.agentUpdate.result)) {
        store.agentUpdateProgress = p.agentUpdate;
        if (p.agentUpdate.agentId) {
          store.agentUpdateProgressById[p.agentUpdate.agentId] = p.agentUpdate;
          if (p.agentUpdate.line) {
            const logs = store.agentUpdateLogsById[p.agentUpdate.agentId] ?? [];
            logs.push(p.agentUpdate.line);
            // Long installs can print thousands of lines; keep the tail.
            if (logs.length > 400) logs.splice(0, logs.length - 400);
            store.agentUpdateLogsById[p.agentUpdate.agentId] = logs;
          }
        }
      }
      for (const fn of agentUpdateListeners) fn(p.agentUpdate);
      return;
    case "term_out":
      for (const fn of termOutListeners) fn(p.termOut.id, p.termOut.data);
      return;
    case "term_exit":
      for (const fn of termExitListeners) fn(p.termExit.id, p.termExit.exitCode);
      return;
    case "space_events": {
      const sid = p.sessionId ?? "";
      const tr = sid ? store.spaceTranscripts[sid] : undefined;
      const existingSession = sid ? store.spaceTranscriptSessions[sid] : undefined;
      if (existingSession && p.events?.length) {
        existingSession.push(p.events);
      } else if (tr) {
        applySpace(tr, p.events);
      }
      const viewing =
        store.navMode === "space" &&
        store.activeSpaceId === p.spaceId &&
        store.activeSpaceSessionId === sid;
      const spaceName = store.spaces[p.spaceId]?.name || "协作空间";
      const settled = new Set(
        p.events.filter((e) => e.type === "permission_resolved").map((e) => e.requestId),
      );
      for (const ev of p.events) {
        if (ev.type === "permission_request" && !ev.resolved && !settled.has(ev.requestId)) {
          const detail = ev.toolCall?.title || ev.toolCall?.kind;
          notifySpaceNeedYou(
            { spaceId: p.spaceId, sessionId: sid, spaceName, botName: spaceActorName(ev), viewing, settings: store.settings },
            detail,
          );
        }
      }
      return;
    }
    case "space_done": {
      const sid = p.sessionId ?? "";
      const done = p.spaceDone;
      if (!done) return;
      const viewing =
        store.navMode === "space" &&
        store.activeSpaceId === p.spaceId &&
        store.activeSpaceSessionId === sid;
      const spaceName = store.spaces[p.spaceId]?.name || "协作空间";
      if (done.outcome === "error") {
        if (sid) {
          delete store.dismissedErrorNotifs[`space:${sid}`];
          store.spaceOutcome[sid] = "error";
        }
        notifySpaceRunDone(
          { spaceId: p.spaceId, sessionId: sid, spaceName, botName: done.botName, viewing, settings: store.settings },
          "error",
          done.error,
        );
      } else {
        if (sid) {
          delete store.dismissedErrorNotifs[`space:${sid}`];
          store.spaceOutcome[sid] = viewing ? "done" : "unseen";
        }
        notifySpaceRunDone(
          { spaceId: p.spaceId, sessionId: sid, spaceName, botName: done.botName, viewing, settings: store.settings },
          "done",
        );
      }
      return;
    }
    case "space_board": {
      const sid = p.sessionId ?? p.spaceBoard?.sessionId ?? "";
      if (sid && p.spaceBoard) {
        const prev = store.spaceBoards[sid];
        if (!shouldApplySpaceBoard(prev, p.spaceBoard)) return;
        store.spaceBoards[sid] = p.spaceBoard;
        const sp = store.spaces[p.spaceId];
        if (sp?.sessions) {
          const target = sp.sessions.find((s) => s.id === sid);
          if (target) {
            target.boardSummary = p.spaceBoard.summary;
          }
        }
      }
      return;
    }
    case "space_meta":
      store.spaces[p.spaceId] = p.space;
      if (p.space.status === "running" && p.space.activeSessionId) {
        delete store.spaceOutcome[p.space.activeSessionId];
        delete store.dismissedErrorNotifs[`space:${p.space.activeSessionId}`];
      }
      return;
    case "space_live":
      if (p.sessionId) {
        const prevMembers = store.spaceMembers[p.sessionId] ?? [];
        const nextMembers = p.spaceMembers ?? [];
        const prevErrorActors = new Set(
          prevMembers.filter((m) => m.status === "error").map((m) => spaceActorId(m)),
        );
        const hasNewError = nextMembers.some((m) => m.status === "error" && !prevErrorActors.has(spaceActorId(m)));
        const hasAnyError = nextMembers.some((m) => m.status === "error");
        if (hasNewError || !hasAnyError) {
          delete store.dismissedErrorNotifs[`space:${p.sessionId}`];
        }
        store.spaceMembers[p.sessionId] = nextMembers;
        store.spacePendingDispatches[p.sessionId] = p.spacePendingDispatches ?? [];
        store.spaceQueuedTasks[p.sessionId] = p.spaceQueuedTasks ?? [];
        syncSpacePendingPermissions(p.spaceId, p.sessionId, nextMembers);
      }
      return;
    case "space_session_removed": {
      const sid = p.sessionId;
      evictSpaceSession(sid);
      store.pendingPermissions = store.pendingPermissions.filter(
        (item) => !(item.scope === "space" && item.spaceId === p.spaceId && item.sessionId === sid),
      );
      const sp = store.spaces[p.spaceId];
      if (sp) {
        sp.sessions = (sp.sessions ?? []).filter((s) => s.id !== sid);
        if (sp.activeSessionId === sid) sp.activeSessionId = "";
      }
      if (store.activeSpaceId === p.spaceId && store.activeSpaceSessionId === sid) {
        const next = sp?.sessions?.find((s) => s.id === sp.activeSessionId && !s.archived);
        store.activeSpaceSessionId = next?.id ?? null;
        void loadSpace(p.spaceId, next?.id);
      }
      return;
    }
    case "space_removed": {
      for (const s of store.spaces[p.spaceId]?.sessions ?? []) {
        evictSpaceSession(s.id);
      }
      delete store.spaces[p.spaceId];
      store.pendingPermissions = store.pendingPermissions.filter(
        (item) => !(item.scope === "space" && item.spaceId === p.spaceId),
      );
      if (store.activeSpaceId === p.spaceId) {
        store.activeSpaceId = null;
        store.activeSpaceSessionId = null;
      }
      return;
    }
    case "editor_open":
      if (isDetachedEditorWindow && p.editorOpen) {
        handleIncomingEditorOpen(p.editorOpen);
      }
      return;
    case "editor_sync": {
      const ev = p.editorSync;
      if (!ev) return;
      if (isDetachedEditorWindow) {
        if (ev.action === "rename" && ev.path && ev.newPath) syncEditorRenameLocal(ev.path, ev.newPath);
        else if (ev.action === "delete" && ev.path) syncEditorDeleteLocal(ev.path);
        else if (ev.action === "cwd" && ev.cwd !== undefined) syncEditorCwdLocal(ev.cwd);
        else if (ev.action === "reload") reloadActiveCleanTabLocal();
        return;
      }
      if (ev.action === "saved" && ev.cwd && ev.path) {
        emitEditorFileSaved(ev.cwd, ev.path);
      } else if (ev.action === "reveal" && ev.path) {
        revealWorkspaceFileInTree(ev.path);
      } else if (ev.action === "state") {
        workspaceEditor.remoteCount = ev.count ?? 0;
        workspaceEditor.remoteActivePath = ev.active || null;
      } else if (ev.action === "closed") {
        workspaceEditor.remoteCount = 0;
        workspaceEditor.remoteActivePath = null;
      }
      return;
    }
    case "remote_status":
      store.remoteStatus = p.remoteStatus;
      return;
    case "transfer":
      store.transferJob = p.transfer ?? null;
      return;
    case "schedule_update":
      if (p.scheduleRemovedId) {
        store.schedules = store.schedules.filter((j) => j.id !== p.scheduleRemovedId);
      } else if (p.scheduleJob) {
        const idx = store.schedules.findIndex((j) => j.id === p.scheduleJob!.id);
        if (idx >= 0) store.schedules.splice(idx, 1, p.scheduleJob);
        else store.schedules.push(p.scheduleJob);
      }
      return;
  }
}

let reloadGeneration = 0;
async function reload(fetchBoot: () => Promise<Bootstrap> = api.bootstrap) {
  const generation = hostGeneration;
  const request = ++reloadGeneration;
  const settingsAtStart = settingsVersion;
  const versions = new Map([...chatStreams].map(([id, stream]) => [id, stream.metaVersion]));
  const boot = await fetchBoot();
  if (generation !== hostGeneration || request !== reloadGeneration) return;
  store.boot = boot;
  if (isInternalScratchDir(store.currentCwd)) store.currentCwd = "";
  notePushCursor(boot.pushSeq, boot.pushEpoch);
  if (settingsVersion === settingsAtStart) store.settings = boot.settings;
  store.agents = boot.agents ?? [];
  const ephemeralMetas: Record<string, Meta> = {};
  for (const [id, m] of Object.entries(store.metas)) {
    if (m.ephemeral) ephemeralMetas[id] = m;
  }
  const metas: Record<string, Meta> = {};
  for (const m of boot.conversations ?? []) metas[m.id] = m;
  for (const [id, stream] of chatStreams) {
    if (stream.metaVersion !== (versions.get(id) ?? 0) && store.metas[id]) metas[id] = store.metas[id];
  }
  // Bootstrap never lists ephemeral btw threads, but a transport reconnect
  // must not drop the ones already alive in this page.
  for (const [id, m] of Object.entries(ephemeralMetas)) metas[id] = m;
  store.metas = metas;
  const spaces: Record<string, Space> = {};
  for (const sp of boot.spaces ?? []) spaces[sp.id] = sp;
  store.spaces = spaces;
  store.schedules = boot.schedules ?? [];
  store.pendingPermissions = boot.pendingPermissions ?? [];
  // Every warm transcript may have missed batches, not only the active one.
  const ids = new Set(Object.keys(store.transcripts));
  if (store.activeId) ids.add(store.activeId);
  // Ephemeral btw threads exist only in the host process's memory. A transport
  // reconnect to the same host can reload them; after a host restart (serve
  // process replaced while the page stays open) Open fails with "对话不存在",
  // so drop those dead threads instead of failing the whole reload.
  const ephemeralIds = new Set(
    [...ids, ...Object.values(store.btwThreads)].filter((id) => metas[id]?.ephemeral),
  );
  await Promise.all(
    [...ids].filter((id) => metas[id] && !metas[id].ephemeral).map((id) => load(id)),
  );
  await Promise.all(
    [...ephemeralIds].map(async (id) => {
      try {
        await load(id);
      } catch {
        dropBtwThreadState(id);
      }
    }),
  );
  if (generation !== hostGeneration || request !== reloadGeneration) return;
  if (store.activeId && !metas[store.activeId]) store.activeId = null;
  const openSpace = store.activeSpaceId;
  // Keep paged space sessions warm across reconnects.
  if (openSpace && spaces[openSpace]) await resumeSpace(openSpace);
  else store.activeSpaceId = null;
}

/** Re-reads settings/Bots, conversation records, and spaces from disk on the host and refreshes the store. */
export async function refreshHost() {
  await reload(() => api.refresh());
}

async function migrateLegacyArchives() {
  const generation = hostGeneration;
  const raw = localStorage.getItem("x-chat.archivedIds");
  if (!raw) return;
  try {
    const ids = JSON.parse(raw) as unknown;
    if (Array.isArray(ids)) {
      for (const id of ids) {
        if (typeof id === "string" && store.metas[id] && !store.metas[id].archived) {
          const meta = await api.archive(id, true);
          if (generation !== hostGeneration) return;
          store.metas[id] = meta;
        }
      }
    }
    localStorage.removeItem("x-chat.archivedIds");
  } catch {
    localStorage.removeItem("x-chat.archivedIds");
  }
}

const PUSH_UNSUB_KEY = Symbol.for("x-chat.pushUnsub");
let subscriptionGeneration = 0;

function clearPushSubscription() {
  subscriptionGeneration++;
  const g = globalThis as Record<PropertyKey, unknown>;
  const prev = g[PUSH_UNSUB_KEY];
  if (typeof prev === "function") {
    try {
      (prev as () => void)();
    } catch {
      /* ignore teardown errors */
    }
    delete g[PUSH_UNSUB_KEY];
  }
}

export function dispose() {
  hostGeneration++;
  spaceSelectionGeneration++;
  clearPushSubscription();
  for (const id of chatStreams.keys()) forgetChatStream(id);
  for (const session of Object.values(store.spaceTranscriptSessions)) session.dispose();
  for (const id of Object.keys(spaceLoadChains)) delete spaceLoadChains[id];
  spaceSessionOrder.length = 0;
  store.spaceTranscriptSessions = {};
  store.spaceTranscripts = {};
  store.spaceLoading = {};
  store.loading = {};
  store.probingModels = {};
  startingIds.clear();
  pendingConfigOps.clear();
  forkingIds.clear();
  steerPending.clear();
  manualStop.clear();
  draining.clear();
}

export async function initEditorWindow() {
  dispose();
  const generation = hostGeneration;
  const subscription = subscriptionGeneration;
  const unsub = subscribe(
    (p) => {
      if (generation !== hostGeneration || subscription !== subscriptionGeneration) return;
      if (p.kind === "settings") {
        store.settings = p.settings;
      } else if (p.kind === "editor_open" || p.kind === "editor_sync") {
        onPush(p);
      }
    },
    () => {},
  );
  (globalThis as Record<PropertyKey, unknown>)[PUSH_UNSUB_KEY] = unsub;
  try {
    const boot = await api.bootstrap();
    if (generation !== hostGeneration) return;
    store.boot = boot;
    if (isInternalScratchDir(store.currentCwd)) store.currentCwd = "";
    store.settings = boot.settings;
    store.ready = true;
    const pending = await api.editorTakePending();
    if (generation !== hostGeneration) return;
    for (const req of pending) {
      handleIncomingEditorOpen(req);
    }
  } catch (e) {
    if (generation === hostGeneration) store.bootError = e instanceof Error ? e.message : String(e);
  }
}

function resetHostStateForSwitch() {
  dispose();
  store.ready = false;
  store.bootError = "";
  store.remoteStandby = false;
  store.boot = null;
  store.settings = null;
  store.agents = [];
  store.metas = {};
  store.transcripts = {};
  store.trajectories = {};
  rawEventsById.clear();
  store.lives = {};
  store.drafts = {};
  store.btwThreads = {};
  store.btwDrafts = {};
  btwOpening.clear();
  store.draftAttachments = {};
  store.queues = {};
  store.loading = {};
  store.schedules = [];
  store.pendingPermissions = [];
  store.spaces = {};
  store.spaceTranscripts = {};
  store.spaceTranscriptSessions = {};
  store.spaceMembers = {};
  store.spacePendingDispatches = {};
  store.spaceQueuedTasks = {};
  store.spaceDrafts = {};
  store.spaceLoading = {};
  store.activeId = null;
  store.activeSpaceId = null;
  store.activeSpaceSessionId = null;
  store.spaceDialogOpen = false;
  store.spaceDialogEditId = null;
  store.spaceInspectBotId = null;
  store.spaceInspectRunId = null;
  store.spaceSpawnRequest = null;
  store.botPanelBotId = null;
  store.botPanelPicker = false;
  store.turnOutcome = {};
  store.startingModels = {};
  store.startingThoughts = {};
  store.spaceOutcome = {};
  store.dismissedErrorNotifs = {};
  store.transferJob = null;
}

async function resumeOrReloadAfterReconnect(generation: number, subscription: number) {
  const isCurrent = () => generation === hostGeneration && subscription === subscriptionGeneration;
  if (hostPushSeq > 0 && typeof api.replayPushes === "function") {
    try {
      const res = await api.replayPushes(hostPushSeq, hostPushEpoch);
      if (!isCurrent()) return;
      if (res && !res.truncated) {
        for (const p of res.pushes ?? []) {
          if (!isCurrent()) return;
          onPush(p);
        }
        notePushCursor(res.latestSeq, res.pushEpoch);
        return;
      }
    } catch {
      // Fall back to full snapshot reload when replay fails.
    }
  }
  if (isCurrent()) await reload();
}

async function bootCurrentTransport(targetConvId = "") {
  clearPushSubscription();
  resetPushCursor();
  const generation = hostGeneration;
  const subscription = subscriptionGeneration;
  const current = () => generation === hostGeneration && subscription === subscriptionGeneration;
  const unsub = subscribe(
    (p) => { if (current()) onPush(p); },
    () => { if (current()) void resumeOrReloadAfterReconnect(generation, subscription).catch(() => {}); },
  );
  (globalThis as Record<PropertyKey, unknown>)[PUSH_UNSUB_KEY] = unsub;
  await reload();
  if (!current()) return;
  prewarmDefaultModels();
  await migrateLegacyArchives();
  if (!current()) return;
  if (targetConvId && store.metas[targetConvId]) {
    store.navMode = "chat";
    await select(targetConvId);
  } else if (store.navMode === "chat") {
    const last = localStorage.getItem("x-chat.active");
    if (last && store.metas[last] && !store.metas[last].botId) await select(last);
  }
  if (!current()) return;
  store.ready = true;
  if (pendingFocusTarget) {
    const focusTarget = pendingFocusTarget;
    pendingFocusTarget = null;
    applyFocusTarget(focusTarget);
  }
  store.remoteStandby = false;
  if (store.agents.length === 0) setTimeout(() => { if (current()) void refreshAgents(); }, 1500);
  if (!isRemoteActive()) {
    setLocalHostContext({
      hasLocalHost: true,
      deviceName: store.settings?.remote?.deviceName || store.boot?.hostname || "",
    });
    void refreshRemoteStatus();
  }
}

export async function refreshRemoteStatus() {
  if (isRemoteActive()) return;
  const generation = hostGeneration;
  try {
    const status = await api.remoteStatus();
    if (generation !== hostGeneration) return;
    store.remoteStatus = status;
    if (store.remoteStatus?.deviceName) {
      setLocalHostContext({ deviceName: store.remoteStatus.deviceName });
    }
  } catch {
    /* ignore if host is not ready */
  }
}

export async function switchToRemoteHost(deviceId: string | null, targetConvId = "") {
  resetHostStateForSwitch();
  const generation = hostGeneration;
  try {
    if (deviceId) {
      await connectSavedHost(deviceId);
    } else {
      disconnectRemote();
    }
    if (generation !== hostGeneration) return;
    await bootCurrentTransport(targetConvId);
  } catch (e) {
    if (generation !== hostGeneration) return;
    if (!inApp && !deviceId) {
      setLocalHostContext({ hasLocalHost: false });
      store.remoteStandby = true;
      store.bootError = "";
    } else if (deviceId) {
      // Keep the multi-host standby picker visible so users can retry, edit
      // endpoints, switch to another machine, or return to local immediately.
      store.remoteStandby = true;
      store.bootError = e instanceof Error ? e.message : String(e);
    } else {
      store.bootError = e instanceof Error ? e.message : String(e);
    }
  }
}

export async function completeRemotePairing() {
  resetHostStateForSwitch();
  const generation = hostGeneration;
  try {
    await bootCurrentTransport();
  } catch (e) {
    if (generation !== hostGeneration) return;
    store.remoteStandby = true;
    store.bootError = e instanceof Error ? e.message : String(e);
  }
}

export async function init() {
  const generation = hostGeneration;
  initNotifications();
  const deepHost = remoteState.deepLinkHostId;
  const deepConv = remoteState.deepLinkConvId;
  remoteState.deepLinkHostId = "";
  remoteState.deepLinkConvId = "";

  // When opened as a browser/PWA client, reconnect to the target or last active remote desktop if configured.
  if (!inApp) {
    const candidateHost = deepHost || remoteState.activeHostId;
    if (candidateHost && remoteState.hosts.some((h) => h.deviceId === candidateHost)) {
      try {
        await connectSavedHost(candidateHost);
        if (generation !== hostGeneration) return;
        await bootCurrentTransport(deepConv);
        return;
      } catch (e) {
        if (generation !== hostGeneration) return;
        store.remoteStandby = true;
        store.bootError = e instanceof Error ? e.message : String(e);
        return;
      }
    }
    if (remoteState.pendingURLPair) {
      store.remoteStandby = true;
      return;
    }
  }

  try {
    await bootCurrentTransport(deepConv);
  } catch (e) {
    if (generation !== hostGeneration) return;
    if (!inApp) {
      // Static web/PWA deployment with no same-origin Go backend: enter clean remote host picker.
      setLocalHostContext({ hasLocalHost: false });
      store.remoteStandby = true;
      store.bootError = "";
      return;
    }
    store.bootError = e instanceof Error ? e.message : String(e);
  }
}

if (import.meta.hot) {
  import.meta.hot.dispose(dispose);
}

export async function refreshAgents() {
  const generation = hostGeneration;
  const agents = await api.agents();
  if (generation === hostGeneration) store.agents = agents;
}

/** Start a background model probe only when no cache, probe or known error exists. */
export function prewarmModels(agentId: string, cwd = "") {
  if (!agentId || store.cachedModels[agentId]?.options?.length || store.probingModels[agentId] || store.probeErrors[agentId]) return;
  void probeModels(agentId, cwd);
}

/** Warm the default New Chat agent while booting so its first picker open is instant. */
function prewarmDefaultModels() {
  const preferred = store.preferredAgentId || store.settings?.defaultAgent || "";
  const available = store.agents.filter((a) => a.available && !a.disabled);
  const agentId = available.find((a) => a.id === preferred)?.id ?? available[0]?.id ?? store.agents[0]?.id ?? "";
  if (!agentId) return;
  const current = isInternalScratchDir(store.currentCwd) ? "" : store.currentCwd;
  const cwd = store.cwdInitialized ? current : current || defaultRecentDir();
  prewarmModels(agentId, cwd);
}

export async function probeModels(agentId: string, cwd = "", force = false) {
  if (!agentId || store.probingModels[agentId]) return;
  if (!force && store.cachedModels[agentId]?.options?.length) return;
  const agent = agentById(agentId);
  if (!agent?.available) return;
  const generation = hostGeneration;
  store.probingModels[agentId] = true;
  delete store.probeErrors[agentId];
  try {
    const opts = await api.probeModels(agentId, cwd);
    if (generation !== hostGeneration) return;
    captureModels(agentId, opts, true);
    if (!store.cachedModels[agentId]) store.probeErrors[agentId] = "Agent 暂未返回可用模型列表";
  } catch (e) {
    if (generation === hostGeneration) store.probeErrors[agentId] = e instanceof Error ? e.message : String(e);
  } finally {
    if (generation === hostGeneration) store.probingModels[agentId] = false;
  }
}

/** Re-read an agent's model list from a freshly spawned agent process; errors propagate to the caller. */
export async function refreshModels(agentId: string, cwd = "") {
  if (!agentId || store.probingModels[agentId]) return;
  const agent = agentById(agentId);
  if (!agent?.available) throw new Error("Agent 不可用，请先安装并启用");
  const generation = hostGeneration;
  store.probingModels[agentId] = true;
  delete store.probeErrors[agentId];
  try {
    const opts = await api.refreshModels(agentId, cwd);
    if (generation !== hostGeneration) throw new Error("主机已切换，请重新获取模型列表");
    captureModels(agentId, opts, true);
    if (!store.cachedModels[agentId]) throw new Error("Agent 暂未返回可用模型列表");
    // Also update the active conversation's live model option so refreshing inside an existing chat takes effect immediately.
    const freshModel = store.cachedModels[agentId];
    const activeId = store.activeId;
    if (freshModel && activeId && store.metas[activeId]?.agentId === agentId && store.lives[activeId]) {
      const liveOpts = store.lives[activeId].configOptions ?? [];
      const idx = liveOpts.findIndex(
        (o) => o.id === freshModel.id || o.category === "model" || (o.type === "select" && o.id.includes("model")),
      );
      if (idx >= 0) {
        const prevVal = liveOpts[idx].currentValue;
        liveOpts[idx] = { ...freshModel, currentValue: prevVal ?? freshModel.currentValue };
      } else {
        store.lives[activeId].configOptions = [...liveOpts, { ...freshModel }];
      }
    }
  } catch (e) {
    if (generation === hostGeneration) store.probeErrors[agentId] = e instanceof Error ? e.message : String(e);
    throw e;
  } finally {
    if (generation === hostGeneration) store.probingModels[agentId] = false;
  }
}

export function loadConversation(id: string): Promise<void> {
  return load(id);
}

function load(id: string): Promise<void> {
  const stream = chatStream(id);
  if (stream.load) return stream.load;
  const generation = hostGeneration;
  const epoch = stream.epoch;
  const liveVersion = stream.liveVersion;
  const metaVersion = stream.metaVersion;
  const current = () => generation === hostGeneration && chatStreams.get(id) === stream;
  store.loading[id] = true;
  // Defer the request until its load token is installed; pushes are buffered
  // even when the first Open has not produced a transcript yet.
  const task = Promise.resolve().then(async () => {
    if (!current()) return;
    const conv = await api.open(id);
    if (!current()) return;
    if (stream.epoch !== epoch && stream.epoch !== conv.epoch) return;
    // Open is authoritative when no newer epoch was observed since this
    // request started (even if a delayed frame briefly suggested an old epoch).
    setStreamEpoch(stream, conv.epoch);
    if (stream.revision !== null && conv.revision < stream.revision) return;
    const events = conv.events ?? [];
    const tr = emptyTranscript();
    if (events.length > 800) {
      let deadline = performance.now() + 50;
      for (let offset = 0; offset < events.length; offset += 400) {
        apply(tr, events.slice(offset, offset + 400));
        if (offset + 400 < events.length && performance.now() >= deadline) {
          await yieldToMain();
          if (!current()) return;
          if (stream.epoch !== epoch && stream.epoch !== conv.epoch) return;
          if (stream.revision !== null && conv.revision < stream.revision) return;
          deadline = performance.now() + 50;
        }
      }
    } else {
      apply(tr, events);
    }
    rawEventsById.set(id, events);
    stream.revision = conv.revision;
    for (const revision of stream.pending.keys()) {
      if (revision <= conv.revision) stream.pending.delete(revision);
    }
    store.transcripts[id] = tr;
    if (store.trajectories[id]) {
      const trj = emptyTrajectory();
      applyTrajectory(trj, events);
      store.trajectories[id] = trj;
    }
    if (stream.liveVersion === liveVersion) store.lives[id] = conv.live;
    if (stream.metaVersion === metaVersion) store.metas[id] = conv.meta;
    captureModels(store.metas[id]?.agentId, store.lives[id]?.configOptions);
  }).catch((error) => {
    if (current()) throw error;
  }).finally(() => {
    if (!current() || stream.load !== task) return;
    stream.load = undefined;
    store.loading[id] = false;
    drainChatStream(id, stream);
    // An epoch changed during the first Open, before a transcript existed.
    if (!store.transcripts[id] && stream.pending.size) {
      store.transcripts[id] = emptyTranscript();
      scheduleChatSync(id, stream);
    }
  });
  stream.load = task;
  return task;
}

// --------------------------------------------------------------- actions

let lastChatId: string | null = localStorage.getItem("x-chat.activeChat") || null;

function syncSelectionContext(m: Meta | null | undefined) {
  if (!m) return;
  if (m.botId) {
    if (store.navMode !== "bot") store.navMode = "bot";
    store.botPanelBotId = m.botId;
    store.botPanelPicker = false;
  } else {
    lastChatId = m.id;
    localStorage.setItem("x-chat.activeChat", m.id);
    if (store.navMode !== "chat") store.navMode = "chat";
    const nextCwd = m.worktreeRepo || m.cwd || "";
    store.currentCwd = isInternalScratchDir(nextCwd) ? "" : nextCwd;
  }
}

export async function select(id: string | null) {
  const generation = hostGeneration;
  store.activeId = id;
  if (id) {
    closeSidebarOnMobile();
    localStorage.setItem("x-chat.active", id);
    if (store.turnOutcome[id] === "unseen") store.turnOutcome[id] = "done";
    syncSelectionContext(store.metas[id]);
  } else {
    localStorage.removeItem("x-chat.active");
  }
  if (id && !store.transcripts[id]) await load(id);
  if (generation !== hostGeneration || store.activeId !== id) return;
  syncSelectionContext(id ? store.metas[id] : null);
}

export function newConversation() {
  store.navMode = "chat";
  lastChatId = null;
  localStorage.removeItem("x-chat.activeChat");
  closeSidebarOnMobile();
  void select(null);
}

export function newConversationInDir(dir: string, agentId?: string) {
  store.navMode = "chat";
  lastChatId = null;
  localStorage.removeItem("x-chat.activeChat");
  store.currentCwd = isInternalScratchDir(dir) ? "" : dir;
  if (agentId) store.preferredAgentId = agentId;
  closeSidebarOnMobile();
  void select(null);
}

export type PermissionMode = "supervised" | "auto" | "full";

const PERM_MODE_CANDIDATES: Record<PermissionMode, string[]> = {
  supervised: ["default", "read-only", "readonly", "ask", "supervised", "standard", "manual"],
  auto: ["acceptedits", "accept-edits", "accept_edits", "agent", "auto", "agent-auto-review", "workspace-write", "default"],
  full: [
    "bypasspermissions",
    "bypass-permissions",
    "bypass_permissions",
    "agent-full-access",
    "full-access",
    "full_access",
    "danger-full-access",
    "yolo",
    "dontask",
    "dont-ask",
    "acceptedits",
    "accept-edits",
    "agent",
  ],
};

function pickBestModeId(mode: PermissionMode, availableIds: string[]): string | null {
  if (!availableIds.length) return null;
  const byLower = new Map(availableIds.map((id) => [id.toLowerCase(), id]));
  for (const candidate of PERM_MODE_CANDIDATES[mode]) {
    const hit = byLower.get(candidate);
    if (hit) return hit;
  }
  return null;
}

export function resolvePermissionTarget(
  mode: PermissionMode,
  live: LiveState,
): { kind: "mode"; modeId: string } | { kind: "config"; configId: string; value: string } | null {
  const availableModes = live.modes?.availableModes ?? [];
  if (availableModes.length) {
    const target = pickBestModeId(
      mode,
      availableModes.map((m) => m.id),
    );
    if (target && target !== live.modes?.currentModeId) {
      return { kind: "mode", modeId: target };
    }
    return null;
  }
  const cfg = (live.configOptions ?? []).find((o) => o.category === "mode" || o.id === "mode");
  if (!cfg) return null;
  const raw = cfg.options ?? [];
  const values =
    Array.isArray(raw) && raw.length && "group" in (raw[0] as object)
      ? (raw as { options: { value: string }[] }[]).flatMap((g) => g.options.map((x) => x.value))
      : (raw as { value: string }[]).map((x) => x.value);
  const target = pickBestModeId(mode, values);
  if (target && target !== String(cfg.currentValue ?? "")) {
    return { kind: "config", configId: cfg.id, value: target };
  }
  return null;
}

export function currentPermissionMode(): PermissionMode {
  const saved = localStorage.getItem("x-chat.permMode") as PermissionMode | null;
  if (saved === "supervised" || saved === "auto" || saved === "full") return saved;
  return store.settings?.autoAllow ? "auto" : "supervised";
}

/** Pi / Oh My Pi only supports full access; the host forces the same policy. */
export function isPiAgent(agentId: string): boolean {
  // Built-in ids only, matched exactly ("omp" is Oh My Pi's binary name, not
  // an agent id); a custom agent must never inherit the forced policy.
  const id = (agentId ?? "").trim();
  return id === "pi" || id === "oh-my-pi";
}

export interface WorktreeLaunchOptions {
  enabled: boolean;
  baseBranch?: string;
  branchName?: string;
  detach?: boolean;
  existingPath?: string;
}

const startingIds = new Set<string>();
/** Forks in flight, keyed by `parentId:turnId`, so a double click makes one chat. */
const forkingIds = new Set<string>();

export function isStarting(id: string | undefined): boolean {
  return Boolean(id && startingIds.has(id));
}

export async function start(
  agentId: string,
  cwd: string,
  blocks: Block[],
  initialModel?: ChatModelPref | null,
  worktree?: WorktreeLaunchOptions | null,
  initialThought?: { configId?: string; value: string } | null,
) {
  const generation = hostGeneration;
  const assertHost = () => { if (generation !== hostGeneration) throw new Error("主机已切换，已取消发送"); };
  const fixed = store.settings?.chatModels?.[agentId];
  const preferred = resolveChatModel(agentId, initialModel);
  const meta =
    worktree?.enabled && (worktree.existingPath || cwd)
      ? worktree.existingPath
        ? await api.attachWorktree(agentId, worktree.existingPath)
        : await api.createWorktree(agentId, cwd, worktree.baseBranch ?? "", worktree.branchName ?? "", Boolean(worktree.detach))
      : await api.create(agentId, cwd);
  assertHost();
  const model = initialModel || fixed || (meta.modelValue ? { configId: meta.modelConfigId || "model", value: meta.modelValue } : preferred);
  const desiredStartEffort = initialThought?.value || getChatPreferredEffort(agentId);
  const requireModel = Boolean(initialModel?.value || fixed?.value || meta.modelValue);
  startingIds.add(meta.id);
  if (model?.value) store.startingModels[meta.id] = model.value;
  if (desiredStartEffort) store.startingThoughts[meta.id] = desiredStartEffort;
  try {
    if (!store.metas[meta.id]) store.metas[meta.id] = meta;
    seedFreshTranscript(meta.id);
    const existingLive = store.lives[meta.id];
    if (!existingLive || existingLive.status === "idle") {
      store.lives[meta.id] = { ...idleLive(), status: "connecting" };
    }
    await select(meta.id);
    assertHost();
    if (blocks.length || model?.value || initialThought?.value) {
      try {
        const live = await api.connect(meta.id);
        assertHost();
        if (store.lives[meta.id]?.status !== "running") {
          store.lives[meta.id] = live;
          captureModels(meta.agentId, live.configOptions);
        }
        if (model?.value) {
          const option =
            (live.configOptions ?? []).find((o) => o.id === model.configId) ??
            findModelOption(live.configOptions);
          const targetConfigId = option?.id || model.configId;
          if (requireModel && !flattenModels(option).some((m) => m.value === model.value)) {
            throw new Error(`模型 ${model.value} 不在 Agent 返回的可用模型列表中，请重新选择或清除固定默认`);
          }
          if (String(option?.currentValue ?? "") !== model.value) {
            await api.setConfig(meta.id, targetConfigId, model.value);
            assertHost();
            applyConfigOptionLocally(meta.id, targetConfigId, model.value);
          }
        }
        const latestLive = store.lives[meta.id] ?? live;
        const liveThought = findThoughtOption(latestLive.configOptions);
        const desiredEffort = initialThought?.value || getChatPreferredEffort(agentId);
        if (
          liveThought &&
          desiredEffort &&
          String(liveThought.currentValue ?? "") !== desiredEffort &&
          flattenThoughtOptions(liveThought).some((o) => o.value === desiredEffort)
        ) {
          const thoughtConfigId = initialThought?.configId || liveThought.id;
          await api.setConfig(meta.id, thoughtConfigId, desiredEffort).then(() => {
            if (generation === hostGeneration) applyConfigOptionLocally(meta.id, thoughtConfigId, desiredEffort);
          }).catch(() => {});
        }
        assertHost();
        if (!isPiAgent(agentId)) {
          const target = resolvePermissionTarget(currentPermissionMode(), store.lives[meta.id] ?? latestLive);
          if (target?.kind === "mode") {
            await api.setMode(meta.id, target.modeId).catch(() => {});
          } else if (target?.kind === "config") {
            await api.setConfig(meta.id, target.configId, target.value).catch(() => {});
          }
        }
      } catch (e) {
        assertHost();
        if (requireModel) throw new Error(`无法应用模型 ${model?.value}，消息未发送：${e instanceof Error ? e.message : String(e)}`);
        // Legacy local preferences remain best-effort; explicit/fixed defaults
        // must never silently send with another model.
      }
    }
    assertHost();
    if (blocks.length) await send(meta.id, blocks);
    return meta;
  } catch (e) {
    if (generation === hostGeneration) {
      store.lives[meta.id] = { ...(store.lives[meta.id] ?? idleLive()), status: "error", error: e instanceof Error ? e.message : String(e) };
      store.drafts[meta.id] = blocks.filter((b) => b.type === "text").map((b) => b.text).join("\n");
      store.draftAttachments[meta.id] = blocks.filter((b) => b.type !== "text");
    }
    throw e;
  } finally {
    if (generation === hostGeneration) {
      startingIds.delete(meta.id);
      delete store.startingModels[meta.id];
      delete store.startingThoughts[meta.id];
    }
  }
}

const steerPending = new Set<string>();
const manualStop = new Set<string>();
const draining = new Set<string>();
let queueSeq = 0;

export function enqueueMessage(id: string, blocks: Block[]) {
  if (!blocks.length) return;
  store.drafts[id] = "";
  const list = store.queues[id] ?? [];
  store.queues[id] = [...list, { id: `q-${Date.now()}-${++queueSeq}`, blocks, createdAt: Date.now() }];
}

export function removeQueued(id: string, queueId: string) {
  const list = store.queues[id];
  if (!list) return;
  store.queues[id] = list.filter((item) => item.id !== queueId);
}

export function popQueuedToDraft(id: string, queueId: string) {
  const list = store.queues[id];
  if (!list) return;
  const target = list.find((item) => item.id === queueId);
  if (!target) return;
  store.queues[id] = list.filter((item) => item.id !== queueId);
  const text = target.blocks
    .filter((b): b is Extract<Block, { type: "text" }> => b.type === "text")
    .map((b) => b.text)
    .join("\n");
  if (text) {
    store.drafts[id] = store.drafts[id] ? `${text}\n${store.drafts[id]}` : text;
  }
  const attachments = target.blocks.filter((b) => b.type !== "text");
  if (attachments.length) {
    store.draftAttachments[id] = [...attachments, ...(store.draftAttachments[id] ?? [])];
  }
}

let idempotencySeq = 0;

function newIdempotencyKey(prefix: string): string {
  const rand = typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
    ? crypto.randomUUID()
    : `${Date.now().toString(36)}-${++idempotencySeq}-${Math.random().toString(36).slice(2, 10)}`;
  return `${prefix}-${rand}`;
}

async function drainQueue(id: string) {
  if (draining.has(id)) return;
  const list = store.queues[id];
  if (!list?.length) return;
  if (store.lives[id]?.status === "running") return;
  const [next, ...rest] = list;
  store.queues[id] = rest;
  draining.add(id);
  try {
    await api.send(id, next.blocks, next.id);
  } catch {
    // Restore failed item to the front so the user doesn't lose it; retrying reuses next.id.
    store.queues[id] = [next, ...(store.queues[id] ?? [])];
  } finally {
    draining.delete(id);
  }
}

export async function steerQueued(id: string, queueId: string) {
  const list = store.queues[id];
  if (!list?.length) return;
  const idx = list.findIndex((item) => item.id === queueId);
  if (idx === -1) return;
  const [target] = list.splice(idx, 1);
  if (store.lives[id]?.status === "running" && typeof api.steer === "function") {
    store.queues[id] = [...list];
    try {
      const res = await api.steer(id, target.blocks, target.id);
      const cur = store.lives[id];
      if (res?.mode === "turn_boundary" && cur && !cur.pendingSteer?.length) {
        store.lives[id] = { ...cur, pendingSteer: [...target.blocks] };
      }
      return;
    } catch (e) {
      store.queues[id] = [target, ...(store.queues[id] ?? [])];
      throw e;
    }
  }
  store.queues[id] = [target, ...list];
  if (store.lives[id]?.status === "running") {
    steerPending.add(id);
    manualStop.delete(id);
    await api.cancel(id);
  } else {
    await drainQueue(id);
  }
}

/** Explicit interrupt: cancels the running turn and sends the queued item immediately after. */
export async function interruptQueued(id: string, queueId: string) {
  const list = store.queues[id];
  if (!list?.length) return;
  const idx = list.findIndex((item) => item.id === queueId);
  if (idx === -1) return;
  const [target] = list.splice(idx, 1);
  if (store.lives[id]?.status === "running" && typeof api.interrupt === "function") {
    store.queues[id] = [...list];
    manualStop.delete(id);
    try {
      await api.interrupt(id, target.blocks, target.id);
      return;
    } catch (e) {
      store.queues[id] = [target, ...(store.queues[id] ?? [])];
      throw e;
    }
  }
  store.queues[id] = [target, ...list];
  if (store.lives[id]?.status === "running") {
    steerPending.add(id);
    manualStop.delete(id);
    await api.cancel(id);
  } else {
    await drainQueue(id);
  }
}

/** Promotes a turn-boundary pending steer to an immediate cancel-and-send interrupt. */
export async function interruptPendingSteer(id: string) {
  const blocks = store.lives[id]?.pendingSteer;
  if (!blocks?.length) return;
  if (store.lives[id]?.status === "running" && typeof api.interrupt === "function") {
    manualStop.delete(id);
    await api.interrupt(id, blocks, "");
  }
}

export async function send(id: string, blocks: Block[], idempotencyKey?: string) {
  const generation = hostGeneration;
  store.drafts[id] = "";
  const pending = pendingConfigOps.get(id);
  if (pending) await pending;
  if (generation !== hostGeneration) return;
  await api.send(id, blocks, idempotencyKey || newIdempotencyKey("msg"));
}

export const cancel = (id: string) => {
  manualStop.add(id);
  steerPending.delete(id);
  return api.cancel(id);
};

// ------------------------------------------------------------------ btw (旁聊)
// An ephemeral thread lives only in memory and never shows up in the sidebar,
// Bootstrap or notifications. Its transcript/live state reuses the ordinary
// per-conversation maps keyed by the ephemeral id.

const btwOpening = new Map<string, Promise<string>>();

function dropBtwThreadState(id: string) {
  if (store.metas[id] && !store.metas[id].ephemeral) return;
  forgetChatStream(id);
  delete store.metas[id];
  delete store.transcripts[id];
  delete store.trajectories[id];
  delete store.lives[id];
  delete store.drafts[id];
  delete store.draftAttachments[id];
  delete store.turnOutcome[id];
  for (const [parentId, tid] of Object.entries(store.btwThreads)) {
    if (tid !== id) continue;
    delete store.btwThreads[parentId];
    delete store.btwDrafts[parentId];
  }
}

/** Returns (creating on first use) the ephemeral thread attached to parentId. */
export async function ensureBtwThread(parentId: string): Promise<string> {
  const known = store.btwThreads[parentId];
  if (known && store.metas[known]) {
    if (!store.transcripts[known]) {
      try {
        await load(known);
      } catch (error) {
        if (store.btwThreads[parentId] === known) dropBtwThreadState(known);
        throw error;
      }
    }
    return known;
  }
  const inflight = btwOpening.get(parentId);
  if (inflight) return inflight;
  const opening = (async () => {
    const generation = hostGeneration;
    const meta = await api.btwOpen(parentId);
    if (generation !== hostGeneration) throw new Error("连接已切换");
    store.metas[meta.id] = meta;
    store.btwThreads[parentId] = meta.id;
    if (!store.transcripts[meta.id]) store.transcripts[meta.id] = emptyTranscript();
    try {
      await load(meta.id);
    } catch (error) {
      if (store.btwThreads[parentId] === meta.id) delete store.btwThreads[parentId];
      throw error;
    }
    return meta.id;
  })();
  btwOpening.set(parentId, opening);
  try {
    return await opening;
  } finally {
    if (btwOpening.get(parentId) === opening) btwOpening.delete(parentId);
  }
}

/** Sends one user message into the parent conversation's ephemeral thread. */
export async function sendBtw(parentId: string, blocks: Block[], idempotencyKey?: string): Promise<void> {
  const id = await ensureBtwThread(parentId);
  await api.send(id, blocks, idempotencyKey || newIdempotencyKey("btw"));
}

/** Discards one conversation's btw thread (the next send starts a fresh one). */
export async function closeBtwThread(parentId: string): Promise<void> {
  const id = store.btwThreads[parentId];
  if (!id) return;
  delete store.btwThreads[parentId];
  delete store.btwDrafts[parentId];
  try {
    await api.btwClose(id);
  } finally {
    dropBtwThreadState(id);
  }
}

/** Called when the btw workspace tab closes: drop every in-memory thread. */
export async function closeAllBtwThreads(): Promise<void> {
  const ids = [...new Set(Object.values(store.btwThreads))];
  store.btwThreads = {};
  store.btwDrafts = {};
  btwOpening.clear();
  await Promise.allSettled(
    ids.map(async (id) => {
      try {
        await api.btwClose(id);
      } finally {
        dropBtwThreadState(id);
      }
    }),
  );
}

export const respond = (id: string, requestId: string, optionId: string) => api.respond(id, requestId, optionId);
export const setMode = (id: string, modeId: string) => api.setMode(id, modeId);
function applyConfigOptionLocally(id: string, configId: string, value: string | boolean) {
  const live = store.lives[id];
  if (live?.configOptions?.length) {
    const idx = live.configOptions.findIndex((o) => o.id === configId);
    if (idx >= 0 && live.configOptions[idx].currentValue !== value) {
      const next = [...live.configOptions];
      next[idx] = { ...next[idx], currentValue: value };
      store.lives[id] = { ...live, configOptions: next };
    }
  }
  if (typeof value === "string") {
    const m = store.metas[id];
    const opts = store.lives[id]?.configOptions;
    if (m) {
      const modelOpt = findModelOption(opts);
      const thoughtOpt = findThoughtOption(opts);
      if ((modelOpt && modelOpt.id === configId) || configId.toLowerCase().includes("model")) {
        store.metas[id] = { ...m, modelConfigId: configId, modelValue: value };
      } else if (
        (thoughtOpt && thoughtOpt.id === configId) ||
        /thought|reason|effort/i.test(configId)
      ) {
        store.metas[id] = { ...m, thoughtConfigId: configId, thoughtValue: value };
      }
    }
  }
}

const pendingConfigOps = new Map<string, Promise<void>>();

export function setConfig(id: string, configId: string, value: string | boolean): Promise<void> {
  const generation = hostGeneration;
  const prev = pendingConfigOps.get(id) ?? Promise.resolve();
  const run = prev
    .catch(() => {})
    .then(async () => {
      await api.setConfig(id, configId, value);
      if (generation === hostGeneration) {
        applyConfigOptionLocally(id, configId, value);
      }
    });
  const tracked = run
    .catch(() => {})
    .finally(() => {
      if (pendingConfigOps.get(id) === tracked) pendingConfigOps.delete(id);
    });
  pendingConfigOps.set(id, tracked);
  return run;
}
export async function switchAgent(id: string, agentId: string, modelConfigId = "", modelValue = "") {
  const meta = await api.switchAgent(id, agentId, modelConfigId, modelValue);
  store.metas[id] = meta;
  delete store.turnOutcome[id];
  // The old thread was forked from the previous agent's session; discard it.
  if (store.btwThreads[id]) void closeBtwThread(id).catch(() => {});
  return meta;
}

/**
 * Forks a conversation at one turn. The child is a fresh conversation that only
 * contains the turns up to that point; the parent is left exactly as it was.
 */
export async function forkConversation(id: string, turnId: string) {
  const key = `${id}:${turnId}`;
  if (forkingIds.has(key)) return null;
  forkingIds.add(key);
  const generation = hostGeneration;
  try {
    const meta = await api.forkConversation(id, turnId);
    // The host changed while the fork was in flight (remote switch): its meta
    // belongs to another store, so do not insert or select it here.
    if (generation !== hostGeneration) return null;
    store.metas[meta.id] = meta;
    await select(meta.id);
    return meta;
  } finally {
    forkingIds.delete(key);
  }
}
export const connect = (id: string) => api.connect(id);
export const listWorktrees = (repoDir: string) => api.listWorktrees(repoDir);
export const worktreeStatus = (id: string) => api.worktreeStatus(id);
export const mergeWorktree = (id: string, strategy: "merge" | "squash", commitMsg = "", cleanup = false) =>
  api.mergeWorktree(id, strategy, commitMsg, cleanup);
export const removeWorktree = (id: string, force = false, deleteBranch = false) =>
  api.removeWorktree(id, force, deleteBranch);
export const removeWorktreeByPath = (wtPath: string, deleteBranch = false) =>
  api.removeWorktreeByPath(wtPath, deleteBranch);

export async function rename(id: string, title: string) {
  store.metas[id] = await api.rename(id, title);
}

export async function pin(id: string, pinned: boolean) {
  store.metas[id] = await api.pin(id, pinned);
}

export async function remove(id: string) {
  await api.remove(id);
  delete store.metas[id];
  if (store.activeId === id) await select(null);
}

export function botById(id?: string) {
  if (!id) return undefined;
  return store.settings?.bots?.find((b) => b.id === id);
}

export function openBots() {
  closeSidebarOnMobile();
  store.botsOpen = true;
}

export async function startBot(botId: string, promptOverride = "") {
  const m = await api.startBot(botId, promptOverride);
  store.metas[m.id] = m;
  seedFreshTranscript(m.id);
  store.settingsOpen = false;
  store.botsOpen = false;
  store.navMode = "bot";
  await select(m.id);
  return m;
}

export interface OpenBotPanelOptions {
  botId?: string;
  picker?: boolean;
}

export function openBotPanel(opts?: OpenBotPanelOptions) {
  const o: OpenBotPanelOptions = opts ?? {};
  store.navMode = "bot";
  store.workspaceOpen = true;
  if (o.picker) {
    store.botPanelPicker = true;
    store.botPanelBotId = null;
  } else if (o.botId) {
    store.botPanelBotId = o.botId;
    store.botPanelPicker = false;
  }
  openSingletonTab("botPanel");
}

export async function openBotChat(botId: string) {
  const m = await api.openBotChat(botId);
  store.metas[m.id] = m;
  seedFreshTranscript(m.id);
  store.settingsOpen = false;
  store.botsOpen = false;
  store.navMode = "bot";
  await select(m.id);
  return m;
}

// --------------------------------------------------------------- schedules

export function schedulesOfBot(botId?: string): ScheduledJob[] {
  if (!botId) return [];
  return store.schedules
    .filter((j) => j.botId === botId)
    .sort((a, b) => Number(b.enabled) - Number(a.enabled) || b.updatedAt - a.updatedAt);
}

export async function refreshSchedules(botId = "") {
  const generation = hostGeneration;
  const list = await api.listSchedules(botId);
  if (generation !== hostGeneration) return list;
  if (!botId) {
    store.schedules = list;
  } else {
    const others = store.schedules.filter((j) => j.botId !== botId);
    store.schedules = [...others, ...list];
  }
  return list;
}

let pendingFocusTarget: string | null = null;

function applyFocusTarget(target: string) {
  if (target.startsWith("space:")) {
    const rest = target.slice("space:".length);
    const slash = rest.indexOf("/");
    const spaceId = slash >= 0 ? rest.slice(0, slash) : rest;
    const sessionId = slash >= 0 ? rest.slice(slash + 1) : "";
    if (spaceId && store.spaces[spaceId]) {
      if (sessionId) void selectSpaceSession(spaceId, sessionId);
      else void selectSpace(spaceId, true);
    }
    return;
  }
  if (store.metas[target]) {
    void select(target);
  }
}

function upsertScheduleIfFresh(job: ScheduledJob) {
  const idx = store.schedules.findIndex((j) => j.id === job.id);
  if (idx >= 0) {
    if (job.updatedAt >= (store.schedules[idx]?.updatedAt ?? 0)) {
      store.schedules.splice(idx, 1, job);
    }
  } else {
    store.schedules.push(job);
  }
}

export async function saveSchedule(input: ScheduledJobInput) {
  const generation = hostGeneration;
  const job = await api.saveSchedule(input);
  if (generation !== hostGeneration) return job;
  upsertScheduleIfFresh(job);
  return job;
}

export async function deleteSchedule(id: string) {
  const generation = hostGeneration;
  await api.deleteSchedule(id);
  if (generation !== hostGeneration) return;
  store.schedules = store.schedules.filter((j) => j.id !== id);
}

export async function toggleSchedule(id: string, enabled: boolean) {
  const generation = hostGeneration;
  const job = await api.toggleSchedule(id, enabled);
  if (generation !== hostGeneration) return job;
  upsertScheduleIfFresh(job);
  return job;
}

export const runScheduleNow = (id: string) => api.runScheduleNow(id);

// --------------------------------------------------------------- navigation & spaces

function syncConversationPendingPermissions(convId: string, reqs?: HostEvent[]) {
  const rest = store.pendingPermissions.filter((item) => item.conversationId !== convId);
  if (!reqs?.length) {
    if (rest.length !== store.pendingPermissions.length) {
      store.pendingPermissions = rest;
    }
    return;
  }
  const m = store.metas[convId];
  const scope: "chat" | "bot" = m?.botId ? "bot" : "chat";
  const next: PendingPermission[] = [];
  for (const ev of reqs) {
    if (ev.type !== "permission_request" || !ev.requestId) continue;
    next.push({
      scope,
      conversationId: convId,
      botId: m?.botId,
      botName: m?.botName,
      title: m?.title,
      agentId: m?.agentId,
      agentName: m?.agentName,
      requestId: ev.requestId,
      event: ev,
    });
  }
  store.pendingPermissions = [...next, ...rest];
}

function syncSpacePendingPermissions(spaceId: string, sessionId: string, members: SpaceMemberLive[]) {
  const rest = store.pendingPermissions.filter(
    (item) => !(item.scope === "space" && item.spaceId === spaceId && item.sessionId === sessionId),
  );
  const sp = store.spaces[spaceId];
  const sessName = sp?.sessions?.find((s) => s.id === sessionId)?.name;
  const title = sp ? (sessName ? `${sp.name} · ${sessName}` : sp.name) : "协作空间";
  const next: PendingPermission[] = [];
  const numbered = numberedSpaceBots(members);
  for (const member of members) {
    for (const ev of member.pendingRequests ?? []) {
      if (ev.type !== "permission_request" || !ev.requestId) continue;
      next.push({
        scope: "space",
        spaceId,
        sessionId,
        botId: member.botId,
        workerId: member.workerId,
        botName: spaceActorLabel(member, numbered),
        title,
        agentId: member.agentId,
        agentName: member.agentName,
        requestId: ev.requestId,
        event: ev,
      });
    }
  }
  if (!next.length && rest.length === store.pendingPermissions.length) return;
  store.pendingPermissions = [...next, ...rest];
}

let trajectoryFocusSeq = 0;

/** Opens the right workspace panel directly on the trajectory module (chat mode). */
export function openWorkspaceTrajectory(toolCallId?: string) {
  store.workspaceOpen = true;
  openSingletonTab("trajectory");
  if (toolCallId) {
    store.trajectoryFocusTarget = { toolCallId, seq: ++trajectoryFocusSeq };
  }
}

/** Global count of currently running agents/workers/scheduled jobs across the workbench. */
export const globalRunningCount = computed(() => {
  let n = 0;
  for (const m of Object.values(store.metas)) {
    if (m.archived || m.ephemeral) continue;
    const st = store.lives[m.id]?.status ?? m.status;
    if (st === "running" || st === "connecting") n += 1;
  }
  const countedSpaces = new Set<string>();
  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    let sessionBusy = 0;
    for (const s of sp.sessions ?? []) {
      if (s.archived) continue;
      const members = store.spaceMembers[s.id];
      if (members && members.length > 0) {
        const busy = members.filter((m) => m.status === "running" || m.status === "connecting").length;
        if (busy > 0) {
          sessionBusy += busy;
          countedSpaces.add(sp.id);
        }
      }
    }
    if (sessionBusy > 0) {
      n += sessionBusy;
    } else if (!countedSpaces.has(sp.id)) {
      const fallbackRunning = sp.runningBotIds?.length ?? 0;
      if (fallbackRunning > 0) n += fallbackRunning;
      else if (sp.status === "running" || sp.status === "connecting") n += 1;
    }
  }
  return n;
});

/** Whether the right workspace panel is showing the notifications module. */
export const notificationsOpen = computed(
  () =>
    store.workspaceOpen &&
    workspaceTabs.tabs.some((t) => t.id === workspaceTabs.activeId && t.kind === "notifications"),
);

/** Opens the right workspace panel directly on the notifications module. */
export function openWorkspaceNotifications() {
  store.workspaceOpen = true;
  // Notifications is a side module rather than a document: never consume a
  // blank "new" tab for it, so the launcher stays available next to it.
  openSingletonTab("notifications");
}

/**
 * Opens the notifications module as a workspace tab. Notifications live in the
 * unified right-panel tab strip, so closing it leaves the rest of the tabs alone.
 */
export function toggleNotifPanel(open?: boolean) {
  const next = open === undefined ? !notificationsOpen.value : open;
  if (next) {
    openWorkspaceNotifications();
  } else if (notificationsOpen.value) {
    store.workspaceOpen = false;
  }
}

export function isConvErrorNotifActive(m: Meta): boolean {
  const outcome = store.turnOutcome[m.id];
  const status = store.lives[m.id]?.status ?? m.status;
  return (status === "error" || outcome === "error") && !store.dismissedErrorNotifs[`conv:${m.id}`];
}

export function isSpaceErrorNotifActive(sessionId: string): boolean {
  const outcome = store.spaceOutcome[sessionId];
  const members = store.spaceMembers[sessionId] ?? [];
  return (outcome === "error" || members.some((m) => m.status === "error")) && !store.dismissedErrorNotifs[`space:${sessionId}`];
}

export function dismissGlobalActivityNotif(scope: "chat" | "bot" | "space", id: string) {
  if (!id) return;
  if (scope === "space") {
    const outcome = store.spaceOutcome[id];
    if (outcome === "unseen" || outcome === "error") store.spaceOutcome[id] = "done";
    if (store.spaceMembers[id]?.some((m) => m.status === "error")) {
      store.dismissedErrorNotifs[`space:${id}`] = true;
    }
    return;
  }
  const outcome = store.turnOutcome[id];
  if (outcome === "unseen" || outcome === "error") store.turnOutcome[id] = "done";
  const status = store.lives[id]?.status ?? store.metas[id]?.status;
  if (status === "error") {
    store.dismissedErrorNotifs[`conv:${id}`] = true;
  }
}

export function markAllGlobalNotifsRead() {
  for (const [id, outcome] of Object.entries(store.turnOutcome)) {
    if (outcome === "unseen" || outcome === "error") store.turnOutcome[id] = "done";
  }
  for (const m of Object.values(store.metas)) {
    if (m.archived || m.ephemeral) continue;
    const status = store.lives[m.id]?.status ?? m.status;
    if (status === "error") store.dismissedErrorNotifs[`conv:${m.id}`] = true;
  }
  for (const [id, outcome] of Object.entries(store.spaceOutcome)) {
    if (outcome === "unseen" || outcome === "error") store.spaceOutcome[id] = "done";
  }
  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    for (const s of sp.sessions ?? []) {
      if (s.archived) continue;
      if (store.spaceMembers[s.id]?.some((m) => m.status === "error")) {
        store.dismissedErrorNotifs[`space:${s.id}`] = true;
      }
    }
  }
}

export const globalPendingCount = computed(() => {
  let dispatches = 0;
  for (const list of Object.values(store.spacePendingDispatches)) {
    dispatches += list.length;
  }
  return store.pendingPermissions.length + dispatches;
});

export const globalNotifCount = computed(() => {
  let n = globalPendingCount.value;
  for (const m of Object.values(store.metas)) {
    if (m.archived || m.ephemeral) continue;
    const outcome = store.turnOutcome[m.id];
    if (outcome === "unseen" || isConvErrorNotifActive(m)) {
      n += 1;
    }
  }
  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    for (const s of sp.sessions ?? []) {
      if (s.archived) continue;
      const outcome = store.spaceOutcome[s.id];
      if (outcome === "unseen" || isSpaceErrorNotifActive(s.id)) {
        n += 1;
      }
    }
  }
  return n;
});

export function setNavMode(mode: NavMode) {
  store.navMode = mode;
  if (mode === "space") {
    void selectSpace(null, false);
    return;
  }
  const cur = store.activeId ? store.metas[store.activeId] : null;
  if (mode === "chat") {
    if (!cur || cur.botId) {
      const target =
        lastChatId && store.metas[lastChatId] && !store.metas[lastChatId].botId && !store.metas[lastChatId].archived
          ? lastChatId
          : null;
      void select(target);
    }
  } else if (mode === "bot") {
    void select(null);
  }
}

export function openSpaceDialog(editId: string | null = null) {
  closeSidebarOnMobile();
  store.spaceDialogEditId = editId;
  store.spaceDialogOpen = true;
}

/** Takes an instance id (spaceActorId) and optional runId to focus inside the inspect modal. */
export function openSpaceBotInspect(actorId: string, runId?: string | null) {
  store.spaceInspectBotId = actorId;
  store.spaceInspectRunId = runId ?? null;
}

// Loads are serialized per space: dropping a concurrent load used to swallow
// session switches (e.g. 新建会话 landing on the previous session's transcript).
const spaceLoadChains: Record<string, Promise<void>> = {};
let spaceSelectionGeneration = 0;
const spaceSessionOrder: string[] = [];

function trimSpaceSessionCache() {
  if (spaceSessionOrder.length <= 8) return;
  const kept: string[] = [];
  let excess = spaceSessionOrder.length - 8;
  for (const sid of spaceSessionOrder) {
    if (excess > 0 && sid !== store.activeSpaceSessionId) {
      store.spaceTranscriptSessions[sid]?.dispose();
      delete store.spaceTranscriptSessions[sid];
      delete store.spaceTranscripts[sid];
      excess--;
      continue;
    }
    kept.push(sid);
  }
  spaceSessionOrder.splice(0, spaceSessionOrder.length, ...kept);
}

function evictSpaceSession(sid: string) {
  const idx = spaceSessionOrder.indexOf(sid);
  if (idx >= 0) spaceSessionOrder.splice(idx, 1);
  store.spaceTranscriptSessions[sid]?.dispose();
  delete store.spaceTranscriptSessions[sid];
  delete store.spaceTranscripts[sid];
  delete store.spaceMembers[sid];
  delete store.spacePendingDispatches[sid];
  delete store.spaceQueuedTasks[sid];
  delete store.spaceBoards[sid];
  delete store.spaceDrafts[sid];
  delete store.spaceOutcome[sid];
  delete store.dismissedErrorNotifs[`space:${sid}`];
}

function touchSpaceSession(sid: string) {
  const idx = spaceSessionOrder.indexOf(sid);
  if (idx >= 0) spaceSessionOrder.splice(idx, 1);
  spaceSessionOrder.push(sid);
}

async function loadSpace(id: string, sessionId?: string, selectionGeneration = spaceSelectionGeneration) {
  const generation = hostGeneration;
  store.spaceLoading[id] = true;
  const run = (spaceLoadChains[id] ?? Promise.resolve())
    .catch(() => {})
    .then(async () => {
      if (generation !== hostGeneration) return;
      store.spaceLoading[id] = true;
      try {
        const detail = await api.openSpace(id, sessionId ?? "");
        if (generation !== hostGeneration) return;
        const sid = detail.session.id;
        const existing = store.spaceTranscriptSessions[sid];
        const warmV2 =
          existing?.spaceId === id &&
          existing.state.mode === "v2" &&
          detail.storageState === "v2" &&
          (existing.state.index.length > 0 || existing.state.latestSeq > 0);
        const session = warmV2 ? existing : (store.spaceTranscriptSessions[sid] = existing?.spaceId === id ? existing : markRaw(new SpaceTranscriptSession(id, sid)));
        touchSpaceSession(sid);
        if (warmV2) {
          session.flush();
          const upToDate =
            detail.latestSeq > 0 &&
            detail.latestSeq === session.state.latestSeq &&
            (!detail.indexHead || detail.indexHead === session.state.indexHead) &&
            session.state.items.length > 0;
          if (!upToDate) {
            await session.resume();
          }
          if (session.state.index.length > 0 && session.state.items.length === 0) {
            session.state.version++;
          }
        } else {
          await session.open(detail);
        }
        if (generation !== hostGeneration || store.spaceTranscriptSessions[sid] !== session) return;
        // Check after every await, including session.open/resume: selection can
        // change while the transcript catches up, even within the same space.
        store.spaceMembers[sid] = detail.members ?? [];
        store.spacePendingDispatches[sid] = detail.pendingDispatches ?? [];
        store.spaceQueuedTasks[sid] = detail.queuedTasks ?? [];
        if (detail.board) {
          store.spaceBoards[sid] = detail.board;
        }
        if (selectionGeneration === spaceSelectionGeneration && store.activeSpaceId === id) {
          store.spaces[id] = detail.space;
          store.activeSpaceSessionId = sid;
        }
        store.spaceTranscripts[sid] = session.state;
        trimSpaceSessionCache();
      } catch (error) {
        if (generation === hostGeneration) throw error;
      } finally {
        if (generation === hostGeneration && spaceLoadChains[id] === run) {
          store.spaceLoading[id] = false;
          delete spaceLoadChains[id];
        }
      }
    });
  spaceLoadChains[id] = run;
  return run;
}

async function resumeSpace(id: string) {
  const sid = store.activeSpaceSessionId ?? store.spaces[id]?.activeSessionId;
  if (sid && store.spaceTranscriptSessions[sid]) {
    const session = store.spaceTranscriptSessions[sid];
    session.flush();
    await session.resume();
    return;
  }
  await loadSpace(id, sid);
}

export async function loadSpaceOlder(spaceId: string, sessionId: string) {
  const session = store.spaceTranscriptSessions[sessionId];
  if (session?.spaceId === spaceId) await session.loadOlder();
}

export async function ensureSpaceItem(spaceId: string, sessionId: string, itemId: string) {
  const session = store.spaceTranscriptSessions[sessionId];
  if (session?.spaceId === spaceId) await session.ensureItem(itemId);
}

export async function selectSpace(id: string | null, switchMode = true) {
  const generation = ++spaceSelectionGeneration;
  if (switchMode && id) store.navMode = "space";
  store.activeSpaceId = id;
  if (id) {
    closeSidebarOnMobile();
    const sid = store.spaces[id]?.activeSessionId ?? "";
    store.activeSpaceSessionId = sid || null;
    if (sid && store.spaceOutcome[sid] === "unseen") store.spaceOutcome[sid] = "done";
  } else {
    store.activeSpaceSessionId = null;
  }
  if (id) {
    await loadSpace(id, undefined, generation);
  }
}

export async function selectSpaceSession(spaceId: string, sessionId: string) {
  closeSidebarOnMobile();
  const generation = ++spaceSelectionGeneration;
  store.activeSpaceId = spaceId;
  store.activeSpaceSessionId = sessionId;
  store.navMode = "space";
  if (store.spaceOutcome[sessionId] === "unseen") store.spaceOutcome[sessionId] = "done";
  await loadSpace(spaceId, sessionId, generation);
}

// Aggregated badge for the sidebar row: worst outcome across the space's sessions.
export function spaceOutcomeOf(sp: Space): "done" | "unseen" | "error" | undefined {
  let unseen = false;
  for (const s of sp.sessions ?? []) {
    const o = store.spaceOutcome[s.id];
    if (o === "error") return "error";
    if (o === "unseen") unseen = true;
  }
  return unseen ? "unseen" : undefined;
}

export async function newSpaceSession(spaceId: string, name?: string) {
  const sess = await api.newSpaceSession(spaceId, name);
  await loadSpace(spaceId, sess.id);
  return sess;
}

export async function renameSpaceSession(spaceId: string, sessionId: string, name: string) {
  await api.renameSpaceSession(spaceId, sessionId, name);
  const sp = store.spaces[spaceId];
  const target = sp?.sessions?.find((s) => s.id === sessionId);
  if (target) target.name = name;
}

export async function archiveSpaceSession(spaceId: string, sessionId: string, archived: boolean) {
  const generation = hostGeneration;
  await api.archiveSpaceSession(spaceId, sessionId, archived);
  if (generation !== hostGeneration) return;
  const sp = store.spaces[spaceId];
  const target = sp?.sessions?.find((s) => s.id === sessionId);
  if (target) target.archived = archived;
  if (archived && store.activeSpaceId === spaceId && store.activeSpaceSessionId === sessionId) {
    const next = sp?.sessions?.find((s) => s.id === sp.activeSessionId && s.id !== sessionId && !s.archived);
    await loadSpace(spaceId, next?.id);
  }
}

export async function deleteSpaceSession(spaceId: string, sessionId: string) {
  const generation = hostGeneration;
  await api.deleteSpaceSession(spaceId, sessionId);
  if (generation !== hostGeneration) return;
  const sp = store.spaces[spaceId];
  if (sp) {
    sp.sessions = (sp.sessions ?? []).filter((s) => s.id !== sessionId);
    if (sp.activeSessionId === sessionId) sp.activeSessionId = "";
  }
  evictSpaceSession(sessionId);
  if (store.activeSpaceId === spaceId && store.activeSpaceSessionId === sessionId) {
    const next = sp?.sessions?.find((s) => s.id === sp.activeSessionId && !s.archived);
    store.activeSpaceSessionId = next?.id ?? null;
    await loadSpace(spaceId, next?.id);
  }
}

export async function createSpace(input: SpaceInput) {
  const sp = await api.createSpace(input);
  store.spaces[sp.id] = sp;
  await selectSpace(sp.id, true);
  return sp;
}

export async function updateSpace(id: string, input: SpaceInput) {
  const sp = await api.updateSpace(id, input);
  store.spaces[sp.id] = sp;
  return sp;
}

export async function setSpaceCwd(id: string, cwd: string) {
  const sp = await api.setSpaceCwd(id, cwd);
  store.spaces[sp.id] = sp;
  return sp;
}

export async function deleteSpace(id: string) {
  await api.deleteSpace(id);
  for (const s of store.spaces[id]?.sessions ?? []) {
    evictSpaceSession(s.id);
  }
  delete store.spaces[id];
  if (store.activeSpaceId === id) {
    store.activeSpaceSessionId = null;
    await selectSpace(null, false);
  }
}

function shouldApplySpaceBoard(prev: SpaceSessionBoard | undefined, next: SpaceSessionBoard): boolean {
  if (!prev || prev.spaceId !== next.spaceId || prev.sessionId !== next.sessionId) return true;
  if (prev.revision && next.revision) {
    return next.revision >= prev.revision;
  }
  if (prev.updatedAt > 0 && next.updatedAt > 0 && next.updatedAt < prev.updatedAt) {
    return false;
  }
  return true;
}

export async function refreshSpaceBoard(spaceId: string, sessionId: string) {
  const board = await api.getSpaceSessionBoard(spaceId, sessionId);
  if (shouldApplySpaceBoard(store.spaceBoards[sessionId], board)) {
    store.spaceBoards[sessionId] = board;
    const sp = store.spaces[spaceId];
    const target = sp?.sessions?.find((s) => s.id === sessionId);
    if (target) target.boardSummary = board.summary;
  }
  return board;
}

export async function saveSpaceBoard(spaceId: string, sessionId: string, markdown: string, baseHash = "") {
  const board = await api.saveSpaceSessionBoard(spaceId, sessionId, markdown, baseHash);
  if (shouldApplySpaceBoard(store.spaceBoards[sessionId], board)) {
    store.spaceBoards[sessionId] = board;
    const sp = store.spaces[spaceId];
    const target = sp?.sessions?.find((s) => s.id === sessionId);
    if (target) target.boardSummary = board.summary;
  }
  return board;
}

export async function patchSpaceBoard(spaceId: string, sessionId: string, patch: SpaceBoardPatch) {
  const board = await api.patchSpaceSessionBoard(spaceId, sessionId, patch);
  if (shouldApplySpaceBoard(store.spaceBoards[sessionId], board)) {
    store.spaceBoards[sessionId] = board;
    const sp = store.spaces[spaceId];
    const target = sp?.sessions?.find((s) => s.id === sessionId);
    if (target) target.boardSummary = board.summary;
  }
  return board;
}

export async function sendSpace(
  spaceId: string,
  sessionId: string,
  blocks: Block[],
  idempotencyKey?: string,
  opts?: { preserveDraft?: boolean },
) {
  if (!opts?.preserveDraft) {
    store.spaceDrafts[sessionId] = "";
  }
  await api.sendSpace(spaceId, sessionId, blocks, idempotencyKey || newIdempotencyKey("smsg"));
}

export async function steerSpace(spaceId: string, sessionId: string, blocks: Block[], idempotencyKey?: string) {
  store.spaceDrafts[sessionId] = "";
  return api.steerSpace(spaceId, sessionId, blocks, idempotencyKey || newIdempotencyKey("ssteer"));
}

const SPACE_STRATEGY_KEY_PREFIX: Record<SpaceSendStrategy, string> = {
  queue: "smsg",
  interrupt: "sint",
  spawn: "sspawn",
};

export async function sendSpaceWithStrategy(
  spaceId: string,
  sessionId: string,
  blocks: Block[],
  strategy: SpaceSendStrategy,
  idempotencyKey?: string,
) {
  store.spaceDrafts[sessionId] = "";
  await api.sendSpaceWithOptions(spaceId, sessionId, blocks, {
    strategy,
    idempotencyKey: idempotencyKey || newIdempotencyKey(SPACE_STRATEGY_KEY_PREFIX[strategy]),
  });
}

export const approveSpaceDispatch = (spaceId: string, sessionId: string, dispatchId: string, runIds: string[] = []) =>
  api.approveSpaceDispatch(spaceId, sessionId, dispatchId, runIds);
export const rejectSpaceDispatch = (spaceId: string, sessionId: string, dispatchId: string, reason = "") =>
  api.rejectSpaceDispatch(spaceId, sessionId, dispatchId, reason);
export const cancelSpaceQueuedTask = (spaceId: string, sessionId: string, botId: string, runId: string) =>
  api.cancelSpaceQueuedTask(spaceId, sessionId, botId, runId);
export const steerSpaceQueuedTask = (spaceId: string, sessionId: string, botId: string, runId: string) =>
  api.steerSpaceQueuedTask(spaceId, sessionId, botId, runId);
export const interruptSpaceQueuedTask = (spaceId: string, sessionId: string, botId: string, runId: string) =>
  api.interruptSpaceQueuedTask(spaceId, sessionId, botId, runId);
export const spawnSpaceQueuedTask = (spaceId: string, sessionId: string, workerId: string, runId: string) =>
  api.spawnSpaceQueuedTask(spaceId, sessionId, workerId, runId);

export const cancelSpaceSession = (spaceId: string, sessionId: string) =>
  api.cancelSpaceSession(spaceId, sessionId);
export const cancelSpaceBot = (spaceId: string, sessionId: string, botId: string) =>
  api.cancelSpaceBot(spaceId, sessionId, botId);
export const closeSpaceWorker = (spaceId: string, sessionId: string, workerId: string) =>
  api.closeSpaceWorker(spaceId, sessionId, workerId);
export const respondSpace = (spaceId: string, sessionId: string, botId: string, requestId: string, optionId: string) =>
  api.respondSpace(spaceId, sessionId, botId, requestId, optionId);

export async function pinSpace(id: string, pinned: boolean) {
  store.spaces[id] = await api.pinSpace(id, pinned);
}

export async function archiveSpace(id: string, archived: boolean) {
  store.spaces[id] = await api.archiveSpace(id, archived);
}

let settingsSaveSeq = 0;

/** Optimistically switch theme immediately and persist in the background. */
export async function setTheme(theme: Settings["theme"]) {
  if (!store.settings) return;
  const prevTheme = store.settings.theme;
  store.settings = { ...store.settings, theme };
  try {
    localStorage.setItem("x-chat.theme", JSON.stringify(theme));
  } catch {
    /* ignore quota errors */
  }
  const seqAtStart = settingsSaveSeq + 1;
  try {
    await saveSettings({ theme });
  } catch (err) {
    if (store.settings && settingsSaveSeq === seqAtStart) {
      store.settings = { ...store.settings, theme: prevTheme };
    }
    throw err;
  }
}

export async function saveSettings(patch: Partial<Settings>) {
  if (!store.settings) return;
  const generation = hostGeneration;
  const seq = ++settingsSaveSeq;
  const prevAgents = store.settings.agents ?? {};
  const prevCustomAgents = store.settings.customAgents ?? [];
  const nextDraft = { ...store.settings, ...patch };
  const agentsChanged =
    JSON.stringify(prevAgents) !== JSON.stringify(nextDraft.agents ?? {}) ||
    JSON.stringify(prevCustomAgents) !== JSON.stringify(nextDraft.customAgents ?? []);
  const settings = await api.saveSettings(nextDraft);
  if (generation !== hostGeneration) throw new Error("主机已切换，请在当前主机重新保存设置");
  if (seq !== settingsSaveSeq) return;
  settingsVersion++;
  store.settings = settings;
  if (!agentsChanged) return;
  await refreshAgents();
  if (generation !== hostGeneration) return;
  const nextAgents = store.settings.agents ?? {};
  const ids = new Set([...Object.keys(prevAgents), ...Object.keys(nextAgents)]);
  let cacheDirty = false;
  const changed: string[] = [];
  for (const id of ids) {
    const a = prevAgents[id] ?? {};
    const b = nextAgents[id] ?? {};
    if (
      (a.command ?? "") !== (b.command ?? "") ||
      JSON.stringify(a.args ?? []) !== JSON.stringify(b.args ?? []) ||
      JSON.stringify(a.env ?? {}) !== JSON.stringify(b.env ?? {})
    ) {
      if (id in store.cachedModels) {
        delete store.cachedModels[id];
        cacheDirty = true;
      }
      delete store.probeErrors[id];
      changed.push(id);
    }
  }
  if (cacheDirty) {
    try {
      localStorage.setItem("x-chat.agentModels", JSON.stringify(store.cachedModels));
    } catch {
      /* ignore quota errors */
    }
  }
  for (const id of changed) {
    if (agentById(id)?.available) {
      void refreshModels(id).catch(() => {});
    }
  }
}

function normalizeProjectDir(p: string): string {
  const trimmed = p.trim().replace(/\\/g, "/");
  if (!trimmed) return "";
  if (trimmed === "/" || /^[a-zA-Z]:\/?$/.test(trimmed)) return trimmed.replace(/\/?$/, "/");
  return trimmed.replace(/\/+$/, "");
}

// Settings writes race with the host's own `settings` pushes, so project edits
// read the latest list when they run and never overlap each other.
let projectWrite: Promise<unknown> = Promise.resolve();

function queueProjectWrite(run: () => Promise<void>): Promise<void> {
  const next = projectWrite.then(run, run);
  projectWrite = next.catch(() => {});
  return next;
}

export function addProjectDir(dir: string): Promise<void> {
  const clean = normalizeProjectDir(dir);
  if (!clean || isInternalScratchDir(clean)) return Promise.resolve();
  return queueProjectWrite(async () => {
    if (!store.settings) return;
    const rest = (store.settings.recentDirs ?? []).map(normalizeProjectDir).filter((d) => d && d !== clean);
    const hidden = (store.settings.hiddenProjects ?? []).map(normalizeProjectDir).filter((d) => d && d !== clean);
    await saveSettings({ recentDirs: [clean, ...rest], hiddenProjects: hidden });
  });
}

export function pinProjectDir(dir: string, pinned: boolean): Promise<void> {
  const clean = normalizeProjectDir(dir);
  if (!clean) return Promise.resolve();
  return queueProjectWrite(async () => {
    if (!store.settings) return;
    const rest = (store.settings.pinnedProjects ?? []).map(normalizeProjectDir).filter((d) => d && d !== clean);
    const patch: Partial<Settings> = { pinnedProjects: pinned ? [clean, ...rest] : rest };
    // Manual order is authoritative there, so pinning has to move the folder
    // to the front of the stored order as well.
    if (pinned && store.settings.projectSort === "manual") {
      const order = (store.settings.projectOrder ?? []).map(normalizeProjectDir).filter((d) => d && d !== clean);
      patch.projectOrder = [clean, ...order];
    }
    await saveSettings(patch);
  });
}

// Hiding keeps the folder's chats in the sidebar: the page regroups them under 最近.
export function hideProjectDir(dir: string): Promise<void> {
  const clean = normalizeProjectDir(dir);
  if (!clean) return Promise.resolve();
  return queueProjectWrite(async () => {
    if (!store.settings) return;
    const drop = (list?: string[] | null) => (list ?? []).map(normalizeProjectDir).filter((d) => d && d !== clean);
    await saveSettings({
      hiddenProjects: [clean, ...drop(store.settings.hiddenProjects)],
      recentDirs: drop(store.settings.recentDirs),
      pinnedProjects: drop(store.settings.pinnedProjects),
      projectOrder: drop(store.settings.projectOrder),
    });
  });
}

export type ProjectSort = "recent" | "manual";

// Switching to manual seeds the stored order with the order on screen, so the
// folders do not jump the moment the mode changes.
export function setProjectSort(sort: ProjectSort, order?: string[]): Promise<void> {
  return queueProjectWrite(async () => {
    if (!store.settings) return;
    const patch: Partial<Settings> = { projectSort: sort };
    if (sort === "manual" && order) {
      patch.projectOrder = order.map(normalizeProjectDir).filter((d) => Boolean(d));
    }
    await saveSettings(patch);
  });
}

export function reorderProjectDirs(keys: string[]): Promise<void> {
  const clean = keys.map(normalizeProjectDir).filter((d) => Boolean(d));
  if (clean.length === 0) return Promise.resolve();
  return queueProjectWrite(async () => {
    if (!store.settings) return;
    await saveSettings({ projectOrder: clean });
  });
}
