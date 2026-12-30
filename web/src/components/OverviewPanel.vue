<script setup lang="ts">
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import rawLucide from "virtual:iconify-lucide";
import { Button, Modal, Segmented, Tooltip, message } from "antdv-next";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { api, inApp } from "../api";
import {
  extractToolCommand,
  extractTurnActivities,
  formatElapsedSec,
  formatMemoryKB,
  matchSharedAdapterProcessSession,
  parseSpaceSessionKey,
  type CommandActivity,
  type SubagentActivity,
} from "../overview";
import { isRemoteActive } from "../remote/hosts";
import { spaceActorLabel } from "../spaceInstances";
import {
  activeMeta,
  activeSpace,
  approveSpaceDispatch,
  botById,
  cancel,
  cancelSpaceBot,
  cancelSpaceSession,
  openWorkspaceTrajectory,
  rejectSpaceDispatch,
  respond,
  respondSpace,
  select,
  selectSpaceSession,
  store,
} from "../store";
import { spaceActorId } from "../transcript";
import type {
  Meta,
  PendingPermission,
  PermissionOption,
  RuntimeAdapter,
  RuntimeOverview,
  RuntimeProcess,
  RuntimeTerminal,
  Space,
  SpaceMemberLive,
  SpacePendingDispatch,
  ToolCall,
} from "../types";
import { focusTerminalTabByTermId, folderLabelFor, openSingletonTab } from "../workspaceTabs";
import BotAvatar from "./BotAvatar.vue";
import ProviderIcon from "./ProviderIcon.vue";

addCollection(rawLucide as unknown as IconifyJSON);

const props = defineProps<{
  open: boolean;
}>();

type ScopeMode = "current" | "global";

const scopeMode = ref<ScopeMode>("global");
const scopeOptions = [
  { label: "当前", value: "current" },
  { label: "全局", value: "global" },
];

const snapshot = ref<RuntimeOverview | null>(null);
const loading = ref(false);
const fetchError = ref("");
const runtimeExpanded = ref(false);
const expandedSubagents = ref<Set<string>>(new Set());
const busyKeys = ref<Record<string, boolean>>({});

function toggleSubagentExpand(toolCallId: string) {
  const next = new Set(expandedSubagents.value);
  if (next.has(toolCallId)) next.delete(toolCallId);
  else next.add(toolCallId);
  expandedSubagents.value = next;
}
const nowTick = ref(Date.now());

let pollTimer: ReturnType<typeof setInterval> | null = null;
let tickTimer: ReturnType<typeof setInterval> | null = null;
let inflight = false;

async function fetchSnapshot(manual = false) {
  if (inflight) return;
  inflight = true;
  if (manual || !snapshot.value) loading.value = true;
  try {
    snapshot.value = await api.runtimeOverview();
    fetchError.value = "";
  } catch (e) {
    fetchError.value = e instanceof Error ? e.message : String(e);
  } finally {
    loading.value = false;
    inflight = false;
  }
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
  if (tickTimer) {
    clearInterval(tickTimer);
    tickTimer = null;
  }
}

function startPolling() {
  stopPolling();
  void fetchSnapshot();
  pollTimer = setInterval(() => {
    if (typeof document !== "undefined" && document.hidden) return;
    void fetchSnapshot();
  }, 2000);
  tickTimer = setInterval(() => {
    nowTick.value = Date.now();
  }, 1000);
}

watch(
  () => props.open,
  (isOpen) => {
    if (isOpen) startPolling();
    else stopPolling();
  },
  { immediate: true },
);

onMounted(() => {
  if (props.open && !pollTimer) startPolling();
});

onBeforeUnmount(() => {
  stopPolling();
});

function setBusy(key: string, val: boolean) {
  if (val) busyKeys.value = { ...busyKeys.value, [key]: true };
  else {
    const next = { ...busyKeys.value };
    delete next[key];
    busyKeys.value = next;
  }
}

// ------------------------------------------------ Current context matching

const currentConvId = computed(() => (store.navMode !== "space" ? store.activeId || "" : ""));
const currentSpaceId = computed(() => (store.navMode === "space" ? store.activeSpaceId || "" : ""));
const currentSpaceSessionId = computed(() =>
  store.navMode === "space" ? store.activeSpaceSessionId || "" : "",
);

function matchesCurrentSessionKey(sessionKey?: string): boolean {
  if (!sessionKey) return false;
  const parsed = parseSpaceSessionKey(sessionKey);
  if (parsed.kind === "space") {
    return (
      Boolean(currentSpaceId.value) &&
      parsed.spaceId === currentSpaceId.value &&
      (!currentSpaceSessionId.value || parsed.sessionId === currentSpaceSessionId.value)
    );
  }
  if (parsed.kind === "btw") {
    const btw = snapshot.value?.btwThreads?.find((b) => b.id === sessionKey || b.id === parsed.btwId);
    return Boolean(currentConvId.value && btw && btw.parentId === currentConvId.value);
  }
  return Boolean(currentConvId.value && parsed.conversationId === currentConvId.value);
}

// ------------------------------------------------ 1. Attention (Pending)

interface PendingDispatchCard {
  spaceId: string;
  sessionId: string;
  spaceName: string;
  sessionName: string;
  dispatch: SpacePendingDispatch;
}

const pendingPerms = computed<PendingPermission[]>(() => {
  const all = store.pendingPermissions;
  if (scopeMode.value === "global") return all;
  return all.filter((p) => {
    if (p.scope === "space") {
      return p.spaceId === currentSpaceId.value && (!currentSpaceSessionId.value || p.sessionId === currentSpaceSessionId.value);
    }
    return Boolean(currentConvId.value && p.conversationId === currentConvId.value);
  });
});

const pendingDispatches = computed<PendingDispatchCard[]>(() => {
  const out: PendingDispatchCard[] = [];
  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    if (scopeMode.value === "current" && sp.id !== currentSpaceId.value) continue;
    for (const sess of sp.sessions ?? []) {
      if (sess.archived) continue;
      if (scopeMode.value === "current" && currentSpaceSessionId.value && sess.id !== currentSpaceSessionId.value) {
        continue;
      }
      for (const dispatch of store.spacePendingDispatches[sess.id] ?? []) {
        out.push({
          spaceId: sp.id,
          sessionId: sess.id,
          spaceName: sp.name,
          sessionName: sess.name || "默认会话",
          dispatch,
        });
      }
    }
  }
  return out.sort((a, b) => (b.dispatch.createdAt ?? 0) - (a.dispatch.createdAt ?? 0));
});

const attentionCount = computed(() => pendingPerms.value.length + pendingDispatches.value.length);

function permKey(p: PendingPermission): string {
  return `${p.scope}:${p.conversationId ?? ""}:${p.spaceId ?? ""}:${p.sessionId ?? ""}:${p.botId ?? ""}:${p.requestId}`;
}

function permToolCall(p: PendingPermission): ToolCall | undefined {
  return p.event.type === "permission_request" ? p.event.toolCall : undefined;
}

function permOptions(p: PendingPermission): PermissionOption[] {
  return p.event.type === "permission_request" ? (p.event.options ?? []) : [];
}

function permOptionLabel(o: PermissionOption): string {
  if (o.kind === "allow_once") return "允许一次";
  if (o.kind === "allow_always") return "本会话允许";
  if (o.kind === "reject_once") return "拒绝";
  if (o.kind === "reject_always") return "始终拒绝";
  return o.name;
}

async function answerPerm(p: PendingPermission, optionId: string) {
  const key = permKey(p);
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    if (p.scope === "space") {
      if (!p.spaceId || !p.sessionId || !p.botId) return;
      await respondSpace(p.spaceId, p.sessionId, spaceActorId(p), p.requestId, optionId);
    } else if (p.conversationId) {
      await respond(p.conversationId, p.requestId, optionId);
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

async function handleApproveDispatch(card: PendingDispatchCard) {
  const key = `disp:${card.dispatch.id}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await approveSpaceDispatch(card.spaceId, card.sessionId, card.dispatch.id);
    message.success("已批准派发");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

async function handleRejectDispatch(card: PendingDispatchCard) {
  const key = `disp:${card.dispatch.id}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await rejectSpaceDispatch(card.spaceId, card.sessionId, card.dispatch.id);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

// ------------------------------------------------ 2. Agents & Subagents

interface ChatRuntimeRow {
  meta: Meta;
  status: string;
  turnStartedAt?: number;
  activeToolTitle: string;
  subagents: SubagentActivity[];
  activeCommands: CommandActivity[];
  btwStatus?: string;
  isCurrent: boolean;
}

const chatRows = computed<ChatRuntimeRow[]>(() => {
  const btwByParent = new Map<string, string>();
  for (const b of snapshot.value?.btwThreads ?? []) {
    btwByParent.set(b.parentId, b.status);
  }

  const out: ChatRuntimeRow[] = [];
  for (const m of Object.values(store.metas)) {
    if (m.archived || m.ephemeral) continue;
    const live = store.lives[m.id];
    const status = live?.status ?? m.status ?? "idle";
    const isCurrent = m.id === currentConvId.value;
    const isBusy = status === "running" || status === "connecting";
    const activities = extractTurnActivities(store.transcripts[m.id]);
    const hasBtw = btwByParent.has(m.id);

    if (scopeMode.value === "current") {
      if (!isCurrent) continue;
    } else {
      if (!isBusy && !hasBtw && status !== "error") continue;
    }

    out.push({
      meta: m,
      status,
      turnStartedAt: live?.turnStartedAt,
      activeToolTitle: activities.activeToolTitle,
      subagents: activities.subagents,
      activeCommands: activities.activeCommands,
      btwStatus: btwByParent.get(m.id),
      isCurrent,
    });
  }

  out.sort((a, b) => {
    const rank = (s: string) => (s === "running" ? 0 : s === "connecting" ? 1 : s === "error" ? 2 : 3);
    const diff = rank(a.status) - rank(b.status);
    if (diff !== 0) return diff;
    if (a.status === "running" || a.status === "connecting") {
      const ta = a.turnStartedAt ?? a.meta.createdAt ?? 0;
      const tb = b.turnStartedAt ?? b.meta.createdAt ?? 0;
      if (tb !== ta) return tb - ta;
      return a.meta.id.localeCompare(b.meta.id);
    }
    const ud = (b.meta.updatedAt ?? 0) - (a.meta.updatedAt ?? 0);
    return ud !== 0 ? ud : a.meta.id.localeCompare(b.meta.id);
  });
  return out;
});

function rowActivityText(row: ChatRuntimeRow): string {
  if (row.activeToolTitle) return row.activeToolTitle;
  if (row.status === "connecting") return "建立连接中…";
  if (row.status === "running") return "处理中…";
  return "";
}

function visibleRowCommands(row: ChatRuntimeRow): CommandActivity[] {
  const title = rowActivityText(row);
  return row.activeCommands.filter((cmd) => {
    const label = (cmd.command || cmd.title).trim();
    return Boolean(label) && label !== title;
  });
}

interface SpaceWorkerRow {
  member: SpaceMemberLive;
  label: string;
  queuedCount: number;
}

interface SpaceRuntimeCard {
  space: Space;
  sessionId: string;
  sessionName: string;
  busyCount: number;
  queuedCount: number;
  workers: SpaceWorkerRow[];
  isCurrent: boolean;
}

const spaceCards = computed<SpaceRuntimeCard[]>(() => {
  const out: SpaceRuntimeCard[] = [];
  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    if (scopeMode.value === "current" && sp.id !== currentSpaceId.value) continue;

    const sessions = (sp.sessions ?? []).filter((s) => !s.archived);
    let matchedSession = false;

    for (const sess of sessions) {
      if (scopeMode.value === "current" && currentSpaceSessionId.value && sess.id !== currentSpaceSessionId.value) {
        continue;
      }
      const members = store.spaceMembers[sess.id] ?? [];
      const queued = store.spaceQueuedTasks[sess.id] ?? [];
      const busy = members.filter((m) => m.status === "running" || m.status === "connecting");
      const hasError = members.some((m) => m.status === "error");

      if (scopeMode.value === "global" && busy.length === 0 && queued.length === 0 && !hasError) {
        continue;
      }

      matchedSession = true;
      const numbered = new Set<string>();
      const counts = new Map<string, number>();
      for (const m of members) {
        counts.set(m.botId, (counts.get(m.botId) ?? 0) + 1);
      }
      for (const [bid, c] of counts) {
        if (c > 1) numbered.add(bid);
      }

      const visibleMembers =
        scopeMode.value === "current"
          ? members
          : members.filter(
              (m) =>
                m.status === "running" ||
                m.status === "connecting" ||
                m.status === "error" ||
                queued.some((q) => spaceActorId(q) === spaceActorId(m)),
            );

      const workers: SpaceWorkerRow[] = visibleMembers.map((m) => {
        const aid = spaceActorId(m);
        return {
          member: m,
          label: spaceActorLabel(m, numbered),
          queuedCount: queued.filter((q) => spaceActorId(q) === aid).length,
        };
      });

      out.push({
        space: sp,
        sessionId: sess.id,
        sessionName: sess.name || "默认会话",
        busyCount: busy.length,
        queuedCount: queued.length,
        workers,
        isCurrent: sp.id === currentSpaceId.value && sess.id === currentSpaceSessionId.value,
      });
    }

    // Fallback when a Space is marked running in Bootstrap before its session detail is opened.
    if (!matchedSession && scopeMode.value === "global") {
      const runningIds = sp.runningBotIds ?? [];
      if (runningIds.length > 0 || sp.status === "running" || sp.status === "connecting") {
        const sessId = sp.activeSessionId || sessions[0]?.id || "";
        const sessName = sessions.find((s) => s.id === sessId)?.name || "默认会话";
        out.push({
          space: sp,
          sessionId: sessId,
          sessionName: sessName,
          busyCount: Math.max(1, runningIds.length),
          queuedCount: 0,
          workers: runningIds.map((bid) => ({
            member: {
              botId: bid,
              botName: botById(bid)?.name || (bid === "__leader__" ? sp.leaderName || "超管" : bid),
              agentId: "",
              agentName: "",
              isLead: bid === "__leader__",
              status: "running",
            },
            label: botById(bid)?.name || (bid === "__leader__" ? sp.leaderName || "超管" : bid),
            queuedCount: 0,
          })),
          isCurrent: sp.id === currentSpaceId.value,
        });
      }
    }
  }
  return out.sort((a, b) => b.busyCount - a.busyCount || b.queuedCount - a.queuedCount);
});

// ------------------------------------------------ 3. Processes, Terminals, Runtime

function describeSessionKey(sessionKey?: string): string {
  if (!sessionKey) return "";
  const parsed = parseSpaceSessionKey(sessionKey);
  if (parsed.kind === "space") {
    const sp = store.spaces[parsed.spaceId];
    const bot = botById(parsed.actorId.split("~")[0] ?? "");
    const actor = parsed.actorId === "__leader__" ? sp?.leaderName || "超管" : bot?.name || parsed.actorId;
    return sp ? `${sp.name} · ${actor}` : `空间 · ${actor}`;
  }
  if (parsed.kind === "btw") {
    const btw = snapshot.value?.btwThreads?.find((b) => b.id === sessionKey || b.id === parsed.btwId);
    const parent = btw ? store.metas[btw.parentId] : undefined;
    return parent ? `旁聊 · ${parent.title || "对话"}` : "旁聊";
  }
  const m = store.metas[parsed.conversationId];
  return m ? m.title || "新对话" : "";
}

const adapterByKey = computed(() => {
  const map = new Map<string, RuntimeAdapter>();
  for (const a of snapshot.value?.adapters ?? []) {
    map.set(a.key, a);
  }
  return map;
});

const terminalById = computed(() => {
  const map = new Map<string, RuntimeTerminal>();
  for (const t of snapshot.value?.terminals ?? []) {
    map.set(t.id, t);
  }
  return map;
});

function processMatchesCurrent(proc: RuntimeProcess): boolean {
  if (proc.sessionKey) return matchesCurrentSessionKey(proc.sessionKey);
  if (proc.ownerKind === "adapter") {
    const adapter = adapterByKey.value.get(proc.ownerId);
    if (!adapter) return false;
    return adapter.sessionKeys.some((k) => matchesCurrentSessionKey(k));
  }
  if (proc.ownerKind === "terminal") {
    const term = terminalById.value.get(proc.ownerId);
    const cwd = activeMeta.value?.cwd || activeSpace.value?.workspaceDir || activeSpace.value?.cwd || "";
    return Boolean(term && cwd && term.cwd === cwd);
  }
  return false;
}

const visibleWorkProcesses = computed<RuntimeProcess[]>(() => {
  const list = (snapshot.value?.processes ?? []).filter((p) => !p.internal);
  if (scopeMode.value === "global") return list;
  return list.filter(processMatchesCurrent);
});

const internalProcesses = computed<RuntimeProcess[]>(() =>
  (snapshot.value?.processes ?? []).filter((p) => p.internal),
);

const visibleTerminals = computed<RuntimeTerminal[]>(() => {
  const list = (snapshot.value?.terminals ?? []).filter((t) => !t.closed);
  if (scopeMode.value === "global") return list;
  const cwd = activeMeta.value?.cwd || activeSpace.value?.workspaceDir || activeSpace.value?.cwd || "";
  if (!cwd) return list;
  const matched = list.filter((t) => t.cwd === cwd);
  return matched.length > 0 ? matched : list;
});

const visibleAdapters = computed<RuntimeAdapter[]>(() => {
  const list = snapshot.value?.adapters ?? [];
  if (scopeMode.value === "global") return list;
  return list.filter((a) => a.sessionKeys.some((k) => matchesCurrentSessionKey(k)));
});

const terminalChildCounts = computed(() => {
  const counts = new Map<string, number>();
  for (const p of snapshot.value?.processes ?? []) {
    if (p.ownerKind === "terminal" && !p.internal) {
      counts.set(p.ownerId, (counts.get(p.ownerId) ?? 0) + 1);
    }
  }
  return counts;
});

const activeCommandsBySession = computed(() => {
  const map = new Map<string, string[]>();
  // Always scan ALL conversations regardless of scopeMode so shared-adapter
  // heuristic attribution never misattributes sibling sessions under "current".
  for (const id of Object.keys(store.metas)) {
    const acts = extractTurnActivities(store.transcripts[id]);
    if (acts.activeCommands.length > 0) {
      map.set(
        id,
        acts.activeCommands.map((c) => c.command || c.title).filter(Boolean),
      );
    }
  }
  // Include active Space worker execute commands too.
  for (const sp of Object.values(store.spaces)) {
    for (const sess of sp.sessions ?? []) {
      const items = store.spaceTranscriptSessions[sess.id]?.state.items ?? store.spaceTranscripts[sess.id]?.items ?? [];
      for (const item of items) {
        if (item.kind !== "bot_run" || item.end) continue;
        const cmds: string[] = [];
        for (const seg of item.segments) {
          if (seg.kind !== "tools") continue;
          for (const call of seg.calls) {
            if ((call.status === "in_progress" || call.status === "pending") && call.kind === "execute") {
              const cmd = extractToolCommand(call) || call.title || "";
              if (cmd) cmds.push(cmd);
            }
          }
        }
        if (cmds.length > 0) {
          const key = `space:${sp.id}:${sess.id}:${spaceActorId(item)}`;
          const prev = map.get(key);
          map.set(key, prev ? [...prev, ...cmds] : cmds);
        }
      }
    }
  }
  return map;
});

function resolvedProcessSession(proc: RuntimeProcess): { sessionKey: string; heuristic: boolean } | null {
  if (proc.sessionKey) return { sessionKey: proc.sessionKey, heuristic: false };
  if (proc.ownerKind === "adapter") {
    const adapter = adapterByKey.value.get(proc.ownerId);
    if (!adapter || adapter.sessionKeys.length === 0) return null;
    if (adapter.sessionKeys.length === 1) {
      return { sessionKey: adapter.sessionKeys[0], heuristic: false };
    }
    const guessed = matchSharedAdapterProcessSession(
      proc.command,
      adapter.sessionKeys,
      activeCommandsBySession.value,
    );
    if (guessed) return { sessionKey: guessed, heuristic: true };
  }
  return null;
}

function processOwnerLabel(proc: RuntimeProcess): string {
  const resolved = resolvedProcessSession(proc);
  if (resolved) {
    const label = describeSessionKey(resolved.sessionKey);
    if (label) return resolved.heuristic ? `推测归属 · ${label}` : label;
  }
  if (proc.ownerKind === "adapter") {
    const a = adapterByKey.value.get(proc.ownerId);
    if (a) {
      if (a.sessionKeys.length > 1) return `${a.agentName}（共享 ${a.sessionKeys.length} 会话）`;
      return a.agentName || a.agentId;
    }
    return "Agent";
  }
  if (proc.ownerKind === "terminal") {
    const t = terminalById.value.get(proc.ownerId);
    return t ? `终端 · ${folderLabelFor(t.cwd, t.shell)}` : "内置终端";
  }
  return "Sidecar";
}

function jumpToSessionKey(sessionKey: string) {
  const parsed = parseSpaceSessionKey(sessionKey);
  if (parsed.kind === "space") {
    void jumpToSpace(parsed.spaceId, parsed.sessionId, parsed.actorId);
  } else if (parsed.kind === "btw") {
    const btw = snapshot.value?.btwThreads?.find((b) => b.id === sessionKey || b.id === parsed.btwId);
    if (btw?.parentId) openBtw(btw.parentId);
  } else if (parsed.conversationId) {
    void jumpToChat(parsed.conversationId);
  }
}

// ------------------------------------------------ 4. Background Jobs

const activeJobs = computed(() => snapshot.value?.activeJobs ?? []);
const activeInstalls = computed(() => snapshot.value?.activeInstalls ?? []);
const hasBackgroundJobs = computed(() => activeJobs.value.length > 0 || activeInstalls.value.length > 0);

// ------------------------------------------------ Actions

async function jumpToChat(id: string) {
  const m = store.metas[id];
  if (!m) return;
  store.navMode = m.botId ? "bot" : "chat";
  await select(id);
}

async function jumpToTrajectory(id: string, toolCallId?: string) {
  await jumpToChat(id);
  openWorkspaceTrajectory(toolCallId);
}

async function jumpToSpace(spaceId: string, sessionId: string, inspectActorId?: string) {
  store.navMode = "space";
  await selectSpaceSession(spaceId, sessionId);
  if (inspectActorId) {
    store.spaceInspectBotId = inspectActorId;
  }
}

async function stopChat(id: string) {
  const key = `stop:chat:${id}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await cancel(id);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

async function stopSpaceWorker(spaceId: string, sessionId: string, actorId: string) {
  const key = `stop:sp:${sessionId}:${actorId}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await cancelSpaceBot(spaceId, sessionId, actorId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

async function stopSpaceAll(spaceId: string, sessionId: string) {
  const key = `stop:spall:${sessionId}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await cancelSpaceSession(spaceId, sessionId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

const isWindowsHost = computed(() => store.boot?.platform === "windows");

const canOpenLocalPort = computed(() => {
  if (isRemoteActive()) return false;
  if (inApp) return true;
  if (typeof window === "undefined") return true;
  const host = window.location.hostname;
  return host === "localhost" || host === "127.0.0.1" || host === "::1" || host === "[::1]";
});

function openPort(port: number) {
  if (!canOpenLocalPort.value) {
    message.info(`端口 :${port} 监听在宿主机本机，远程访问模式下无法直接从当前设备打开`);
    return;
  }
  const url = `http://localhost:${port}`;
  if (inApp) {
    void api.openLink(url, "").catch((e) => message.error(e instanceof Error ? e.message : String(e)));
  } else {
    window.open(url, "_blank", "noopener");
  }
}

function confirmKillProcess(proc: RuntimeProcess, force = false) {
  const effectiveForce = isWindowsHost.value ? true : force;
  Modal.confirm({
    centered: true,
    title: effectiveForce ? `强制终止进程 ${proc.name}？` : `终止进程 ${proc.name}？`,
    content: `PID ${proc.pid} · ${proc.command.slice(0, 140)}`,
    okText: effectiveForce ? "强制终止" : "终止",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: async () => {
      const key = `kill:${proc.pid}`;
      setBusy(key, true);
      try {
        await api.killRuntimeProcess(proc.pid, effectiveForce, proc.command);
        message.success(`已向进程 ${proc.pid} 发送终止信号`);
        setTimeout(() => void fetchSnapshot(), 350);
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy(key, false);
      }
    },
  });
}

async function reclaimAdapter(adapter: RuntimeAdapter) {
  const key = `reclaim:${adapter.key}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await api.reclaimIdleAdapter(adapter.key);
    message.success(`已回收空闲 ${adapter.agentName} 进程`);
    await fetchSnapshot();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

function focusTerminal(term: RuntimeTerminal) {
  if (!focusTerminalTabByTermId(term.id)) {
    message.info("该终端未绑定当前窗口标签页");
  }
}

async function closeTerminal(term: RuntimeTerminal) {
  const key = `term:${term.id}`;
  if (busyKeys.value[key]) return;
  setBusy(key, true);
  try {
    await api.termClose(term.id);
    await fetchSnapshot();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    setBusy(key, false);
  }
}

async function cancelInstall(agentId: string) {
  try {
    await api.cancelAgentInstall(agentId === "batch" ? "" : agentId);
    message.success("已取消安装任务");
    await fetchSnapshot();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function openBtw(parentId: string) {
  void jumpToChat(parentId).then(() => {
    openSingletonTab("btw");
  });
}

function statusDotClass(status: string): string {
  if (status === "running" || status === "in_progress") return "bg-ok animate-pulse";
  if (status === "connecting" || status === "pending") return "bg-warn animate-pulse";
  if (status === "error" || status === "failed") return "bg-err";
  if (status === "completed") return "bg-ok";
  return "bg-ink-3 opacity-50";
}

function statusText(status: string): string {
  if (status === "running") return "运行中";
  if (status === "connecting") return "连接中";
  if (status === "error") return "异常";
  if (status === "ready") return "就绪";
  return "空闲";
}

function elapsedSince(startedAt?: number): string {
  if (!startedAt) return "";
  return formatElapsedSec(Math.max(0, Math.floor((nowTick.value - startedAt) / 1000)));
}

const totalActiveAgents = computed(
  () =>
    chatRows.value.filter((r) => r.status === "running" || r.status === "connecting").length +
    spaceCards.value.reduce((acc, c) => acc + c.busyCount, 0),
);

const lastCapturedLabel = computed(() => {
  const ts = snapshot.value?.capturedAt;
  if (!ts) return "";
  const d = new Date(ts);
  return d.toLocaleTimeString("zh-CN", { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
});
</script>

<template>
  <div class="flex-1 min-h-0 flex flex-col overflow-hidden bg-transparent">
    <!-- Top Toolbar -->
    <div class="flex-none flex items-center justify-between gap-2 px-3 py-2 border-0 border-b border-solid border-line bg-surface-2">
      <Segmented v-model:value="scopeMode" :options="scopeOptions" size="small" />

      <div class="flex items-center gap-1.5 min-w-0">
        <span
          v-if="lastCapturedLabel"
          class="hidden sm:inline text-[10.5px] font-mono tabular-nums text-ink-3 truncate"
          title="每 2 秒按需刷新进程与端口快照"
        >
          {{ lastCapturedLabel }}
        </span>
        <Tooltip title="立即刷新" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
            aria-label="刷新运行总览"
            @click="fetchSnapshot(true)"
          >
            <Icon
              icon="lucide:refresh-cw"
              :width="13"
              :height="13"
              :class="{ 'animate-spin': loading }"
            />
          </button>
        </Tooltip>
      </div>
    </div>

    <!-- Summary Strip -->
    <div class="flex-none grid grid-cols-3 gap-1.5 px-3 py-2 border-0 border-b border-solid border-line bg-sidebar/30">
      <div class="rounded-[8px] px-2.5 py-1.5 bg-surface border border-solid border-line">
        <div class="text-[10.5px] text-ink-3">活跃 Agent</div>
        <div class="flex items-baseline gap-1.5 mt-0.5">
          <span class="text-[15px] font-mono font-semibold" :class="totalActiveAgents > 0 ? 'text-ok' : 'text-ink'">
            {{ totalActiveAgents }}
          </span>
          <span v-if="attentionCount > 0" class="text-[10.5px] font-mono text-warn">
            · {{ attentionCount }} 待办
          </span>
        </div>
      </div>

      <div class="rounded-[8px] px-2.5 py-1.5 bg-surface border border-solid border-line">
        <div class="text-[10.5px] text-ink-3">工作进程</div>
        <div class="flex items-baseline gap-1.5 mt-0.5">
          <span class="text-[15px] font-mono font-semibold text-ink">
            {{ visibleWorkProcesses.length }}
          </span>
          <span class="text-[10.5px] text-ink-3">
            / {{ visibleTerminals.length }} 终端
          </span>
        </div>
      </div>

      <div class="rounded-[8px] px-2.5 py-1.5 bg-surface border border-solid border-line">
        <div class="text-[10.5px] text-ink-3">Agent 运行时</div>
        <div class="flex items-baseline gap-1.5 mt-0.5">
          <span class="text-[15px] font-mono font-semibold text-ink">
            {{ visibleAdapters.length }}
          </span>
          <span v-if="snapshot?.sidecarMemoryKb" class="text-[10.5px] font-mono text-ink-3 truncate">
            {{ formatMemoryKB(snapshot.sidecarMemoryKb) }}
          </span>
        </div>
      </div>
    </div>

    <!-- Scrollable Body -->
    <div class="flex-1 min-h-0 overflow-y-auto [scrollbar-gutter:stable] px-3 py-2.5 flex flex-col gap-3.5">
      <div
        v-if="fetchError"
        class="rounded-[9px] px-2.5 py-2 bg-err-soft text-err text-[11.5px] flex items-center gap-2"
      >
        <Icon icon="lucide:shield-alert" :width="14" :height="14" class="flex-none" />
        <span class="flex-1 min-w-0 truncate">采集运行时快照失败：{{ fetchError }}</span>
      </div>

      <div
        v-if="snapshot?.warnings && snapshot.warnings.length > 0"
        class="rounded-[9px] px-2.5 py-2 bg-warn-soft text-warn text-[11.5px] flex flex-col gap-1"
      >
        <div v-for="(w, idx) in snapshot.warnings" :key="idx" class="flex items-start gap-1.5">
          <Icon icon="lucide:shield-alert" :width="13" :height="13" class="flex-none mt-[1px]" />
          <span class="flex-1 min-w-0 break-words">{{ w }}</span>
        </div>
      </div>

      <!-- 1. Attention / Pending -->
      <section v-if="attentionCount > 0" class="flex flex-col gap-2">
        <div class="flex items-center justify-between text-[11px] font-semibold text-warn px-0.5">
          <span class="inline-flex items-center gap-1.5">
            <Icon icon="lucide:shield-alert" :width="13" :height="13" />
            <span>待介入</span>
          </span>
          <span class="font-mono text-[10.5px] px-1.5 py-[1px] rounded-full bg-warn-soft text-warn">
            {{ attentionCount }}
          </span>
        </div>

        <!-- Pending Permissions -->
        <div
          v-for="p in pendingPerms"
          :key="permKey(p)"
          class="rounded-[10px] border border-solid border-[color-mix(in_srgb,var(--warn)_30%,transparent)] bg-warn-soft/50 p-2.5 flex flex-col gap-2"
        >
          <div class="flex items-start justify-between gap-2 min-w-0">
            <button
              type="button"
              class="min-w-0 flex-1 text-left border-0 p-0 bg-transparent cursor-pointer group"
              @click="p.scope === 'space' && p.spaceId && p.sessionId ? jumpToSpace(p.spaceId, p.sessionId) : p.conversationId ? jumpToChat(p.conversationId) : undefined"
            >
              <div class="text-[12px] font-medium text-ink truncate group-hover:underline">
                {{ p.title || p.botName || "待确认权限" }}
              </div>
              <div class="text-[11px] text-ink-2 truncate mt-0.5">
                {{ permToolCall(p)?.title || "请求执行操作" }}
              </div>
            </button>
            <span class="text-[10px] px-1.5 py-[1px] rounded-[5px] bg-surface text-ink-3 flex-none">
              {{ p.scope === "space" ? "空间" : p.scope === "bot" ? "Bot" : "对话" }}
            </span>
          </div>

          <div class="flex flex-wrap items-center gap-1.5">
            <Button
              v-for="opt in permOptions(p)"
              :key="opt.optionId"
              size="small"
              :type="opt.kind.startsWith('allow') ? 'primary' : 'default'"
              :loading="Boolean(busyKeys[permKey(p)])"
              @click="answerPerm(p, opt.optionId)"
            >
              {{ permOptionLabel(opt) }}
            </Button>
          </div>
        </div>

        <!-- Pending Space Dispatches -->
        <div
          v-for="card in pendingDispatches"
          :key="card.dispatch.id"
          class="rounded-[10px] border border-solid border-[color-mix(in_srgb,var(--warn)_30%,transparent)] bg-warn-soft/50 p-2.5 flex flex-col gap-2"
        >
          <div class="flex items-start justify-between gap-2 min-w-0">
            <button
              type="button"
              class="min-w-0 flex-1 text-left border-0 p-0 bg-transparent cursor-pointer group"
              @click="jumpToSpace(card.spaceId, card.sessionId)"
            >
              <div class="text-[12px] font-medium text-ink truncate group-hover:underline">
                {{ card.spaceName }} · {{ card.sessionName }}
              </div>
              <div class="text-[11px] text-ink-2 truncate mt-0.5">
                待确认派发 {{ card.dispatch.entries.length }} 项子任务
              </div>
            </button>
            <span class="text-[10px] px-1.5 py-[1px] rounded-[5px] bg-surface text-ink-3 flex-none">
              派发
            </span>
          </div>
          <div class="flex items-center gap-1.5">
            <Button
              size="small"
              type="primary"
              :loading="Boolean(busyKeys[`disp:${card.dispatch.id}`])"
              @click="handleApproveDispatch(card)"
            >
              批准派发
            </Button>
            <Button
              size="small"
              :loading="Boolean(busyKeys[`disp:${card.dispatch.id}`])"
              @click="handleRejectDispatch(card)"
            >
              取消
            </Button>
          </div>
        </div>
      </section>

      <!-- 2. Active Agents & Subagents -->
      <section class="flex flex-col gap-2">
        <div class="flex items-center justify-between text-[11px] font-semibold text-ink-2 px-0.5">
          <span class="inline-flex items-center gap-1.5">
            <Icon icon="lucide:bot" :width="13" :height="13" />
            <span>活跃 Agent 与子 Agent</span>
          </span>
          <span class="font-mono text-[10.5px] text-ink-3">
            {{ chatRows.length + spaceCards.length }}
          </span>
        </div>

        <div
          v-if="chatRows.length === 0 && spaceCards.length === 0"
          class="rounded-[10px] border border-dashed border-line px-3 py-4 text-center text-[11.5px] text-ink-3"
        >
          {{ scopeMode === "current" ? "当前未选中活跃对话或协作空间" : "当前没有正在运行的 Agent 或子任务" }}
        </div>

        <!-- Space Cards (Leader + Parallel Workers) -->
        <div
          v-for="card in spaceCards"
          :key="`${card.space.id}:${card.sessionId}`"
          class="rounded-[10px] border border-solid border-line bg-surface p-2.5 flex flex-col gap-2"
        >
          <div class="flex items-center justify-between gap-2 min-w-0">
            <button
              type="button"
              class="min-w-0 flex-1 flex items-center gap-1.5 text-left border-0 p-0 bg-transparent cursor-pointer group"
              @click="jumpToSpace(card.space.id, card.sessionId)"
            >
              <Icon icon="lucide:orbit" :width="13.5" :height="13.5" class="flex-none text-ink-2" />
              <span class="text-[12px] font-medium text-ink truncate group-hover:underline">
                {{ card.space.name }}
              </span>
              <span class="text-[11px] text-ink-3 truncate">· {{ card.sessionName }}</span>
            </button>
            <div class="flex items-center gap-1 flex-none">
              <span
                v-if="card.busyCount > 0"
                class="text-[10px] font-mono px-1.5 py-[1px] rounded-full bg-ok-soft text-ok"
              >
                {{ card.busyCount }} 运行
              </span>
              <span
                v-if="card.queuedCount > 0"
                class="text-[10px] font-mono px-1.5 py-[1px] rounded-full bg-hover text-ink-3"
              >
                {{ card.queuedCount }} 排队
              </span>
              <Tooltip v-if="card.busyCount > 0" title="停止整个会话" :mouse-enter-delay="0.35">
                <button
                  type="button"
                  class="w-[22px] h-[22px] inline-flex items-center justify-center flex-none border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer hover:bg-err-soft hover:text-err"
                  :disabled="Boolean(busyKeys[`stop:spall:${card.sessionId}`])"
                  @click="stopSpaceAll(card.space.id, card.sessionId)"
                >
                  <svg viewBox="0 0 24 24" width="14" height="14" class="block flex-none" fill="currentColor" aria-hidden="true">
                    <path fill-rule="evenodd" clip-rule="evenodd" d="M12 2a10 10 0 1 1 0 20 10 10 0 1 1 0-20ZM9.5 8.2h5A1.3 1.3 0 0 1 15.8 9.5v5a1.3 1.3 0 0 1-1.3 1.3h-5A1.3 1.3 0 0 1 8.2 14.5v-5A1.3 1.3 0 0 1 9.5 8.2Z" />
                  </svg>
                </button>
              </Tooltip>
            </div>
          </div>

          <!-- Workers Tree -->
          <div v-if="card.workers.length > 0" class="flex flex-col gap-1 pl-2 border-0 border-l-2 border-solid border-line">
            <div
              v-for="w in card.workers"
              :key="spaceActorId(w.member)"
              class="flex items-center justify-between gap-2 py-1 px-1.5 rounded-[7px] hover:bg-hover/70"
            >
              <button
                type="button"
                class="min-w-0 flex-1 flex items-center gap-1.5 text-left border-0 p-0 bg-transparent cursor-pointer"
                @click="jumpToSpace(card.space.id, card.sessionId, spaceActorId(w.member))"
              >
                <span class="w-[6px] h-[6px] rounded-full flex-none" :class="statusDotClass(w.member.status)" />
                <Icon
                  v-if="w.member.isLead"
                  icon="lucide:crown"
                  :width="11.5"
                  :height="11.5"
                  class="flex-none text-warn"
                />
                <span class="text-[11.5px] font-medium text-ink truncate">{{ w.label }}</span>
                <span v-if="w.member.agentName || w.member.agentId" class="text-[10.5px] text-ink-3 truncate">
                  {{ w.member.agentName || w.member.agentId }}
                </span>
              </button>

              <div class="flex items-center gap-1 flex-none">
                <span v-if="w.queuedCount > 0" class="text-[10px] font-mono text-ink-3">
                  +{{ w.queuedCount }}
                </span>
                <span class="text-[10.5px] text-ink-3">{{ statusText(w.member.status) }}</span>
                <Tooltip
                  v-if="w.member.status === 'running' || w.member.status === 'connecting'"
                  title="停止该成员"
                  :mouse-enter-delay="0.35"
                >
                  <button
                    type="button"
                    class="w-[20px] h-[20px] inline-flex items-center justify-center flex-none border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer hover:bg-err-soft hover:text-err"
                    @click="stopSpaceWorker(card.space.id, card.sessionId, spaceActorId(w.member))"
                  >
                    <svg viewBox="0 0 24 24" width="13" height="13" class="block flex-none" fill="currentColor" aria-hidden="true">
                      <path fill-rule="evenodd" clip-rule="evenodd" d="M12 2a10 10 0 1 1 0 20 10 10 0 1 1 0-20ZM9.5 8.2h5A1.3 1.3 0 0 1 15.8 9.5v5a1.3 1.3 0 0 1-1.3 1.3h-5A1.3 1.3 0 0 1 8.2 14.5v-5A1.3 1.3 0 0 1 9.5 8.2Z" />
                    </svg>
                  </button>
                </Tooltip>
              </div>
            </div>
          </div>
        </div>

        <!-- Single Chat & Bot Rows (with Nested Subagents & Btw) -->
        <div
          v-for="row in chatRows"
          :key="row.meta.id"
          class="rounded-[10px] border border-solid border-line bg-surface p-2.5 flex flex-col gap-1.5"
        >
          <div class="flex items-center justify-between gap-2 min-w-0">
            <button
              type="button"
              class="min-w-0 flex-1 flex items-center gap-1.5 text-left border-0 p-0 bg-transparent cursor-pointer group"
              @click="jumpToChat(row.meta.id)"
            >
              <span class="w-[6px] h-[6px] rounded-full flex-none" :class="statusDotClass(row.status)" />
              <BotAvatar
                v-if="row.meta.botId"
                :avatar="botById(row.meta.botId)?.avatar"
                :name="row.meta.botName || row.meta.title"
                :size="16"
                :halo="false"
                class="flex-none"
              />
              <ProviderIcon
                v-else
                :id="row.meta.agentId"
                :name="row.meta.agentName"
                :size="13"
                class="flex-none opacity-85"
              />
              <span class="text-[12px] font-medium text-ink truncate group-hover:underline">
                {{ row.meta.title || "新对话" }}
              </span>
            </button>

            <div class="flex items-center gap-1 flex-none">
              <span
                v-if="row.status === 'running' && row.turnStartedAt"
                class="text-[10.5px] font-mono tabular-nums min-w-[44px] text-right text-ink-3"
              >
                {{ elapsedSince(row.turnStartedAt) }}
              </span>
              <span v-else class="text-[10.5px] min-w-[44px] text-right text-ink-3">{{ statusText(row.status) }}</span>
              <Tooltip title="打开调用轨迹" :mouse-enter-delay="0.35">
                <button
                  type="button"
                  class="w-[20px] h-[20px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
                  @click="jumpToTrajectory(row.meta.id)"
                >
                  <Icon icon="lucide:route" :width="11.5" :height="11.5" />
                </button>
              </Tooltip>
              <Tooltip
                v-if="row.status === 'running' || row.status === 'connecting'"
                title="停止当前回合"
                :mouse-enter-delay="0.35"
              >
                <button
                  type="button"
                  class="w-[20px] h-[20px] inline-flex items-center justify-center flex-none border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer hover:bg-err-soft hover:text-err"
                  :disabled="Boolean(busyKeys[`stop:chat:${row.meta.id}`])"
                  @click="stopChat(row.meta.id)"
                >
                  <svg viewBox="0 0 24 24" width="13" height="13" class="block flex-none" fill="currentColor" aria-hidden="true">
                    <path fill-rule="evenodd" clip-rule="evenodd" d="M12 2a10 10 0 1 1 0 20 10 10 0 1 1 0-20ZM9.5 8.2h5A1.3 1.3 0 0 1 15.8 9.5v5a1.3 1.3 0 0 1-1.3 1.3h-5A1.3 1.3 0 0 1 8.2 14.5v-5A1.3 1.3 0 0 1 9.5 8.2Z" />
                  </svg>
                </button>
              </Tooltip>
            </div>
          </div>

          <div
            v-if="rowActivityText(row)"
            class="h-[18px] leading-[18px] text-[11px] text-ink-2 truncate pl-3 flex items-center gap-1.5"
          >
            <Icon icon="lucide:zap" :width="11" :height="11" class="flex-none text-ok opacity-80" />
            <span class="truncate">{{ rowActivityText(row) }}</span>
          </div>

          <!-- Active Execute Commands -->
          <div
            v-for="cmd in visibleRowCommands(row)"
            :key="cmd.toolCallId"
            class="text-[10.5px] font-mono text-ink-2 bg-surface-2 rounded-[6px] px-2 py-1 truncate flex items-center gap-1.5"
          >
            <Icon icon="lucide:square-terminal" :width="11" :height="11" class="flex-none text-ink-3" />
            <span class="truncate">{{ cmd.command || cmd.title }}</span>
          </div>

          <!-- Nested Subagents & Btw -->
          <div
            v-if="row.subagents.length > 0 || row.btwStatus"
            class="flex flex-col gap-1 pl-2 mt-0.5 border-0 border-l-2 border-solid border-line"
          >
            <div v-for="sub in row.subagents" :key="sub.toolCallId" class="flex flex-col gap-0.5">
              <div class="flex items-center justify-between gap-1.5 py-1 px-1.5 rounded-[7px] hover:bg-hover/70">
                <button
                  type="button"
                  class="w-[16px] h-[16px] inline-grid place-items-center border-0 p-0 rounded-[4px] bg-transparent text-ink-3 cursor-pointer hover:bg-active hover:text-ink flex-none"
                  :aria-expanded="expandedSubagents.has(sub.toolCallId)"
                  :title="expandedSubagents.has(sub.toolCallId) ? '收起子步骤' : '展开子步骤'"
                  @click.stop="toggleSubagentExpand(sub.toolCallId)"
                >
                  <Icon
                    :icon="expandedSubagents.has(sub.toolCallId) ? 'lucide:chevron-down' : 'lucide:chevron-right'"
                    :width="11"
                    :height="11"
                  />
                </button>

                <button
                  type="button"
                  class="min-w-0 flex-1 flex items-center gap-1.5 border-0 p-0 bg-transparent text-left cursor-pointer"
                  @click="jumpToTrajectory(row.meta.id, sub.toolCallId)"
                >
                  <span class="w-[5.5px] h-[5.5px] rounded-full flex-none" :class="statusDotClass(sub.status)" />
                  <span class="text-[11px] font-medium text-ink truncate">{{ sub.title }}</span>
                  <span v-if="sub.summary" class="text-[10.5px] text-ink-3 truncate">
                    · {{ sub.summary }}
                  </span>
                </button>

                <div class="flex items-center gap-1.5 flex-none text-[10px] font-mono tabular-nums text-ink-3">
                  <span v-if="sub.childCount > 0">{{ sub.childCount }} 步</span>
                  <span v-if="sub.startedAt && (sub.status === 'in_progress' || sub.status === 'pending')" class="min-w-[36px] text-right">
                    {{ elapsedSince(sub.startedAt) }}
                  </span>
                </div>
              </div>

              <!-- Expandable Subagent Tool Chain -->
              <div
                v-if="expandedSubagents.has(sub.toolCallId)"
                class="flex flex-col gap-0.5 pl-4 ml-2 border-0 border-l border-solid border-line"
              >
                <div
                  v-if="sub.children.length === 0"
                  class="text-[10.5px] text-ink-3 py-1 px-1.5"
                >
                  {{
                    sub.status === "in_progress" || sub.status === "pending"
                      ? "运行中（完成后同步完整轨迹）"
                      : "未上报独立子步骤，点击主节点可查看完整轨迹"
                  }}
                </div>
                <button
                  v-for="ch in sub.children"
                  :key="ch.toolCallId"
                  type="button"
                  class="w-full flex items-center justify-between gap-2 py-0.5 px-1.5 rounded-[5px] border-0 bg-transparent text-left cursor-pointer hover:bg-hover/70"
                  @click="jumpToTrajectory(row.meta.id, ch.toolCallId)"
                >
                  <div class="min-w-0 flex-1 flex items-center gap-1.5">
                    <span class="w-[4.5px] h-[4.5px] rounded-full flex-none" :class="statusDotClass(ch.status)" />
                    <span class="text-[10.5px] text-ink-2 truncate">{{ ch.title }}</span>
                    <span v-if="ch.command" class="text-[10px] font-mono text-ink-3 truncate">
                      {{ ch.command }}
                    </span>
                  </div>
                  <Icon icon="lucide:arrow-up-right" :width="10" :height="10" class="flex-none text-ink-3 opacity-60" />
                </button>
              </div>
            </div>

            <button
              v-if="row.btwStatus"
              type="button"
              class="w-full flex items-center justify-between gap-2 py-1 px-1.5 rounded-[7px] border-0 bg-transparent text-left cursor-pointer hover:bg-hover/70"
              @click="openBtw(row.meta.id)"
            >
              <div class="min-w-0 flex-1 flex items-center gap-1.5">
                <span class="w-[5.5px] h-[5.5px] rounded-full flex-none" :class="statusDotClass(row.btwStatus)" />
                <Icon icon="lucide:message-circle-more" :width="11.5" :height="11.5" class="flex-none text-ink-3" />
                <span class="text-[11px] text-ink-2 truncate">旁聊线程</span>
              </div>
              <span class="text-[10px] text-ink-3 flex-none">{{ statusText(row.btwStatus) }}</span>
            </button>
          </div>
        </div>
      </section>

      <!-- 3. Processes & Terminals -->
      <section class="flex flex-col gap-2">
        <div class="flex items-center justify-between text-[11px] font-semibold text-ink-2 px-0.5">
          <span class="inline-flex items-center gap-1.5">
            <Icon icon="lucide:square-terminal" :width="13" :height="13" />
            <span>进程与终端</span>
          </span>
          <span class="font-mono text-[10.5px] text-ink-3">
            {{ visibleWorkProcesses.length + visibleTerminals.length }}
          </span>
        </div>

        <!-- Managed Child Processes (Commands, Dev Servers, MCP) -->
        <div
          v-if="visibleWorkProcesses.length === 0 && visibleTerminals.length === 0"
          class="rounded-[10px] border border-dashed border-line px-3 py-3.5 text-center text-[11.5px] text-ink-3"
        >
          暂无运行中的子进程或内置终端
        </div>

        <div
          v-for="proc in visibleWorkProcesses"
          :key="proc.pid"
          class="rounded-[10px] border border-solid border-line bg-surface p-2.5 flex flex-col gap-1.5"
        >
          <div class="flex items-center justify-between gap-2 min-w-0">
            <div class="min-w-0 flex-1 flex items-center gap-1.5">
              <span class="w-[6px] h-[6px] rounded-full bg-ok flex-none" />
              <span class="text-[12px] font-mono font-medium text-ink truncate">{{ proc.name }}</span>
              <span class="text-[10px] font-mono text-ink-3 flex-none">#{{ proc.pid }}</span>
            </div>

            <div class="flex items-center gap-1 flex-none">
              <span v-if="proc.memoryKb" class="text-[10px] font-mono text-ink-3">
                {{ formatMemoryKB(proc.memoryKb) }}
              </span>
              <span v-if="proc.elapsedSec" class="text-[10px] font-mono text-ink-3">
                · {{ formatElapsedSec(proc.elapsedSec) }}
              </span>
              <Tooltip v-if="!isWindowsHost" title="终止该进程（SIGTERM）" :mouse-enter-delay="0.35">
                <button
                  type="button"
                  class="w-[20px] h-[20px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer hover:bg-err-soft hover:text-err"
                  :disabled="Boolean(busyKeys[`kill:${proc.pid}`])"
                  @click="confirmKillProcess(proc, false)"
                >
                  <Icon icon="lucide:x" :width="11.5" :height="11.5" />
                </button>
              </Tooltip>
              <Tooltip :title="isWindowsHost ? '终止该进程（taskkill /F /T）' : '强制终止该进程（SIGKILL）'" :mouse-enter-delay="0.35">
                <button
                  type="button"
                  class="w-[20px] h-[20px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer hover:bg-err-soft hover:text-err"
                  :disabled="Boolean(busyKeys[`kill:${proc.pid}`])"
                  @click="confirmKillProcess(proc, true)"
                >
                  <Icon icon="lucide:ban" :width="10.5" :height="10.5" />
                </button>
              </Tooltip>
            </div>
          </div>

          <div class="text-[10.5px] font-mono text-ink-3 truncate" :title="proc.command">
            {{ proc.command }}
          </div>

          <div class="flex flex-wrap items-center justify-between gap-1.5">
            <button
              v-if="resolvedProcessSession(proc)"
              type="button"
              class="text-[10px] px-1.5 py-[1px] rounded-[5px] border-0 bg-surface-2 text-ink-2 truncate max-w-[200px] cursor-pointer hover:bg-hover hover:text-ink"
              @click="jumpToSessionKey(resolvedProcessSession(proc)!.sessionKey)"
            >
              {{ processOwnerLabel(proc) }}
            </button>
            <span v-else class="text-[10px] px-1.5 py-[1px] rounded-[5px] bg-surface-2 text-ink-3 truncate max-w-[200px]">
              {{ processOwnerLabel(proc) }}
            </span>

            <div v-if="proc.ports && proc.ports.length > 0" class="flex flex-wrap items-center gap-1">
              <button
                v-for="port in proc.ports"
                :key="port"
                type="button"
                class="inline-flex items-center gap-1 h-[18px] px-1.5 rounded-[5px] border-0 bg-ok-soft text-ok text-[10px] font-mono cursor-pointer hover:opacity-85"
                :class="{ 'opacity-65': !canOpenLocalPort }"
                :title="canOpenLocalPort ? `打开 http://localhost:${port}` : `宿主机本机端口 :${port}（远程模式下不可直达）`"
                @click="openPort(port)"
              >
                <Icon icon="lucide:globe" :width="10" :height="10" />
                <span>:{{ port }}</span>
                <Icon icon="lucide:external-link" :width="9.5" :height="9.5" />
              </button>
            </div>
          </div>
        </div>

        <!-- Built-in Terminals -->
        <div
          v-for="term in visibleTerminals"
          :key="term.id"
          class="rounded-[10px] border border-solid border-line bg-surface-2 px-2.5 py-2 flex items-center justify-between gap-2"
        >
          <button
            type="button"
            class="min-w-0 flex-1 flex items-center gap-1.5 text-left border-0 p-0 bg-transparent cursor-pointer group"
            @click="focusTerminal(term)"
          >
            <span class="w-[6px] h-[6px] rounded-full bg-ok flex-none" />
            <Icon icon="lucide:square-terminal" :width="12.5" :height="12.5" class="flex-none text-ink-2" />
            <span class="text-[11.5px] font-medium text-ink truncate group-hover:underline">
              {{ folderLabelFor(term.cwd, term.shell) }}
            </span>
            <span class="text-[10.5px] font-mono text-ink-3 flex-none">{{ term.shell }}</span>
            <span
              v-if="terminalChildCounts.get(term.id)"
              class="text-[10px] font-mono px-1.5 rounded-full bg-hover text-ink-2 flex-none"
            >
              {{ terminalChildCounts.get(term.id) }} 子进程
            </span>
          </button>

          <div class="flex items-center gap-1 flex-none">
            <span v-if="term.pid" class="text-[10px] font-mono text-ink-3">#{{ term.pid }}</span>
            <Tooltip title="关闭终端" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="w-[20px] h-[20px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer hover:bg-err-soft hover:text-err"
                :disabled="Boolean(busyKeys[`term:${term.id}`])"
                @click="closeTerminal(term)"
              >
                <Icon icon="lucide:x" :width="11" :height="11" />
              </button>
            </Tooltip>
          </div>
        </div>

        <!-- Collapsible Low-Level Runtime (Sidecar + Cached Adapters + Internal Helpers) -->
        <div class="rounded-[10px] border border-solid border-line bg-surface-2/60 overflow-hidden">
          <button
            type="button"
            class="w-full flex items-center justify-between px-2.5 py-1.5 border-0 bg-transparent text-[11px] text-ink-3 cursor-pointer hover:bg-hover/60 hover:text-ink-2"
            @click="runtimeExpanded = !runtimeExpanded"
          >
            <span class="inline-flex items-center gap-1.5">
              <Icon
                :icon="runtimeExpanded ? 'lucide:chevron-down' : 'lucide:chevron-right'"
                :width="12"
                :height="12"
              />
              <span>底层运行时（Sidecar · Agent 进程）</span>
            </span>
            <span class="font-mono text-[10px]">
              {{ visibleAdapters.length + (snapshot?.sidecarAlive ? 1 : 0) + internalProcesses.length }}
            </span>
          </button>

          <div v-if="runtimeExpanded" class="px-2.5 pb-2 pt-1 flex flex-col gap-1.5 border-0 border-t border-solid border-line">
            <div
              v-if="visibleAdapters.length + (snapshot?.sidecarAlive ? 1 : 0) + internalProcesses.length === 0"
              class="py-2 text-center text-[11px] text-ink-3"
            >
              暂无底层运行时进程
            </div>

            <div v-if="snapshot?.sidecarAlive" class="flex items-center justify-between gap-2 text-[11px] py-0.5">
              <div class="flex items-center gap-1.5 min-w-0">
                <span class="w-[5.5px] h-[5.5px] rounded-full bg-ok flex-none" />
                <span class="font-mono text-ink truncate">acp-hub sidecar</span>
                <span v-if="snapshot.sidecarPid" class="text-[10px] font-mono text-ink-3">#{{ snapshot.sidecarPid }}</span>
              </div>
              <span v-if="snapshot.sidecarMemoryKb" class="text-[10px] font-mono text-ink-3 flex-none">
                {{ formatMemoryKB(snapshot.sidecarMemoryKb) }}
              </span>
            </div>

            <div
              v-for="a in visibleAdapters"
              :key="a.key"
              class="flex items-center justify-between gap-2 text-[11px] py-1 px-1.5 rounded-[7px] bg-surface border border-solid border-line"
            >
              <div class="min-w-0 flex-1 flex flex-col">
                <div class="flex items-center gap-1.5 min-w-0">
                  <span
                    class="w-[5.5px] h-[5.5px] rounded-full flex-none"
                    :class="a.idle ? 'bg-ink-3 opacity-50' : 'bg-ok'"
                  />
                  <span class="font-medium text-ink truncate">{{ a.agentName || a.agentId }}</span>
                  <span v-if="a.pid" class="text-[10px] font-mono text-ink-3 flex-none">#{{ a.pid }}</span>
                  <span v-if="a.idle" class="text-[9.5px] px-1 rounded-[4px] bg-hover text-ink-3 flex-none">空闲</span>
                </div>
                <div class="text-[10px] font-mono text-ink-3 truncate mt-0.5">
                  {{ a.sessionKeys.length }} 会话
                  <template v-if="a.memoryKb"> · {{ formatMemoryKB(a.memoryKb) }}</template>
                  <template v-if="a.cwd"> · {{ folderLabelFor(a.cwd, a.cwd) }}</template>
                </div>
              </div>

              <Tooltip v-if="a.idle" title="回收空闲进程" :mouse-enter-delay="0.35">
                <button
                  type="button"
                  class="px-1.5 h-[20px] rounded-[5px] border border-solid border-line bg-transparent text-[10px] text-ink-2 cursor-pointer hover:bg-hover hover:text-ink"
                  :disabled="Boolean(busyKeys[`reclaim:${a.key}`])"
                  @click="reclaimAdapter(a)"
                >
                  回收
                </button>
              </Tooltip>
            </div>

            <div
              v-for="proc in internalProcesses"
              :key="`int:${proc.pid}`"
              class="flex items-center justify-between gap-2 text-[10.5px] text-ink-3 py-0.5 px-1"
            >
              <span class="font-mono truncate">{{ proc.name }} #{{ proc.pid }}</span>
              <span class="font-mono flex-none">{{ formatMemoryKB(proc.memoryKb) }}</span>
            </div>
          </div>
        </div>
      </section>

      <!-- 4. Background Jobs -->
      <section v-if="hasBackgroundJobs" class="flex flex-col gap-2">
        <div class="flex items-center justify-between text-[11px] font-semibold text-ink-2 px-0.5">
          <span class="inline-flex items-center gap-1.5">
            <Icon icon="lucide:clock" :width="13" :height="13" />
            <span>后台任务</span>
          </span>
        </div>

        <div
          v-for="job in activeJobs"
          :key="job.jobId"
          class="rounded-[10px] border border-solid border-line bg-surface p-2.5 flex items-center justify-between gap-2"
        >
          <button
            type="button"
            class="min-w-0 flex-1 flex items-center gap-1.5 text-left border-0 p-0 bg-transparent cursor-pointer group"
            @click="job.conversationId ? jumpToChat(job.conversationId) : undefined"
          >
            <span class="w-[6px] h-[6px] rounded-full bg-ok animate-pulse flex-none" />
            <span class="text-[12px] font-medium text-ink truncate group-hover:underline">
              {{ job.name }}
            </span>
          </button>
          <span v-if="job.startedAt" class="text-[10.5px] font-mono text-ink-3 flex-none">
            {{ elapsedSince(job.startedAt) }}
          </span>
        </div>

        <div
          v-for="agentId in activeInstalls"
          :key="agentId"
          class="rounded-[10px] border border-solid border-line bg-surface p-2.5 flex items-center justify-between gap-2"
        >
          <div class="min-w-0 flex-1 flex items-center gap-1.5">
            <Icon icon="lucide:loader-2" :width="12.5" :height="12.5" class="animate-spin text-ok flex-none" />
            <span class="text-[12px] text-ink truncate">
              正在安装/更新：{{ agentId === "batch" ? "全部 Agent" : agentId }}
            </span>
          </div>
          <button
            type="button"
            class="px-2 h-[22px] rounded-[6px] border border-solid border-line bg-transparent text-[10.5px] text-ink-2 cursor-pointer hover:bg-err-soft hover:text-err"
            @click="cancelInstall(agentId)"
          >
            取消
          </button>
        </div>
      </section>
    </div>
  </div>
</template>
