<script setup lang="ts">
import {
  DeleteOutlined,
  FolderOpenOutlined,
  MenuUnfoldOutlined,
  MoreOutlined,
  PushpinFilled,
  PushpinOutlined,
  SettingOutlined,
  WarningOutlined,
} from "@antdv-next/icons";
import { Actions, ActionsCopy, Bubble, FileCard, Sender } from "@antdv-next/x";
import type { ItemType as ActionItemType, SenderRef } from "@antdv-next/x";
import type { SlotConfigType } from "@antdv-next/x/dist/sender/interface";
import { Icon } from "@iconify/vue";
import { Checkbox, Dropdown, Image, Modal, Tooltip, message } from "antdv-next";
import { computed, h, nextTick, onBeforeUnmount, onMounted, provide, ref, shallowRef, watch } from "vue";
import { api, inApp, spaceArtifactUrl } from "../api";
import { bindAttachmentFile } from "../attachmentPreview";
import { createSpaceMarkdownConfig } from "../markdown";
import { createImeGuard, handleImeKeydownForSender, isSenderEditorTarget } from "../imeGuard";
import { scheduleScrollSenderCaretIntoView } from "../senderScroll";
import { sendKeyShortcutLabel, senderSubmitTypeFor, shouldSubmitOnKeydown } from "../sendKey";
import {
  LEADER_BOT_ID,
  activeSpace,
  activeSpaceBoard,
  activeSpaceMembersLive,
  activeSpaceNumberedBots,
  activeSpacePendingDispatches,
  activeSpaceQueuedTasks,
  activeSpaceSession,
  activeSpaceTranscript,
  activeSpaceTranscriptState,
  approveSpaceDispatch,
  archiveSpace,
  botById,
  cancelSpaceBot,
  cancelSpaceQueuedTask,
  cancelSpaceSession,
  deleteSpace,
  ensureSpaceItem,
  hasTrafficLights,
  interruptSpaceQueuedTask,
  spawnSpaceQueuedTask,
  isMac,
  loadSpaceOlder,
  openSpaceBotInspect,
  openSpaceDialog,
  pinSpace,
  rejectSpaceDispatch,
  respondSpace,
  selectSpace,
  sendSpace,
  sendSpaceWithStrategy,
  setSpaceCwd,
  steerSpaceQueuedTask,
  store,
} from "../store";
import { spaceActorLabel } from "../spaceInstances";
import {
  isInternalQueuedTask,
  isSpaceUserMessageHidden,
  isUserQueuedTask,
  spaceMessageVisibility,
  spaceQueuePreviewText,
  spaceQueueSourceLabel,
} from "../spaceQueue";
import { spaceMarkdownKey, type SpaceDispatchRunState, type SpaceMentionInfo } from "../theme-keys";
import { useThinkingPhrase } from "../thinkingPhrases";
import {
  extractPendingSpaceDispatch,
  spaceActorId,
  spaceActorName,
  type SpaceActorRef,
  spaceBotAnswerText,
  stripSpaceDispatchBlocks,
  stripStreamingSpaceDispatch,
  userText,
  type Segment,
  type SpaceItem,
} from "../transcript";
import type { Block, PermissionOption, SpaceDispatchEntry, SpaceIndexItem, SpaceMemberLive, SpaceMention, SpaceSendStrategy } from "../types";
import { useDelayedFlag } from "../useDelayedFlag";
import AttachmentDeck from "./AttachmentDeck.vue";
import BotAvatar from "./BotAvatar.vue";
import ProjectDialog from "./ProjectDialog.vue";
import PlanCard from "./PlanCard.vue";
import SpaceAvatarStack, { type SpaceStackAvatar } from "./SpaceAvatarStack.vue";
import SpaceBoardPanel from "./SpaceBoardPanel.vue";
import SpaceCollapsibleText from "./SpaceCollapsibleText.vue";
import SpaceDispatchBar from "./SpaceDispatchBar.vue";
import SpaceMessageRail from "./SpaceMessageRail.vue";
import SpaceStopButton from "./SpaceStopButton.vue";
import SpaceTranscriptScroller from "./SpaceTranscriptScroller.vue";
import TextBlock from "./TextBlock.vue";
import ToolTimeline from "./ToolTimeline.vue";
import WindowControls from "./WindowControls.vue";

const space = computed(() => activeSpace.value!);
const session = computed(() => activeSpaceSession.value);
const sessionId = computed(() => store.activeSpaceSessionId ?? "");
const sessionBoard = activeSpaceBoard;
const boardSummary = computed(() => sessionBoard.value?.summary ?? null);

type SpaceLayoutMode = "board" | "split" | "chat";
const SPACE_LAYOUT_KEY = "vane.space.layoutMode";
const SPACE_SPLIT_RATIO_KEY = "vane.space.boardSplitRatio";

function loadInitialSpaceLayout(): { mode: SpaceLayoutMode; saved: boolean } {
  try {
    const saved = localStorage.getItem(SPACE_LAYOUT_KEY);
    if (saved === "board" || saved === "split" || saved === "chat") return { mode: saved, saved: true };
  } catch {
    /* ignore */
  }
  return { mode: "split", saved: false };
}

function loadInitialSplitRatio(): number {
  try {
    const raw = Number(localStorage.getItem(SPACE_SPLIT_RATIO_KEY));
    if (Number.isFinite(raw) && raw >= 32 && raw <= 72) return raw;
  } catch {
    /* ignore */
  }
  return 54;
}

const initialLayout = loadInitialSpaceLayout();
const spaceLayoutMode = ref<SpaceLayoutMode>(initialLayout.mode);
const hasSavedSpaceLayout = ref<boolean>(initialLayout.saved);
const boardSplitRatio = ref<number>(loadInitialSplitRatio());
const spaceContainerRef = ref<HTMLElement | null>(null);
const containerWidth = ref(1200);
const draggingBoardSplit = ref(false);
let spaceContainerRO: ResizeObserver | null = null;

const canSplitLayout = computed(() => containerWidth.value >= 880);
const effectiveSpaceLayout = computed<SpaceLayoutMode>(() => {
  if (spaceLayoutMode.value === "split" && !canSplitLayout.value) {
    return hasSavedSpaceLayout.value ? "board" : "chat";
  }
  return spaceLayoutMode.value;
});
const showBoardPane = computed(() => effectiveSpaceLayout.value === "board" || effectiveSpaceLayout.value === "split");
const showChatPane = computed(() => effectiveSpaceLayout.value === "chat" || effectiveSpaceLayout.value === "split");

function setSpaceLayoutMode(mode: SpaceLayoutMode) {
  spaceLayoutMode.value = mode;
  hasSavedSpaceLayout.value = true;
  try {
    localStorage.setItem(SPACE_LAYOUT_KEY, mode);
  } catch {
    /* ignore */
  }
}

function onBoardSplitPointerDown(e: PointerEvent) {
  if (!spaceContainerRef.value) return;
  e.preventDefault();
  draggingBoardSplit.value = true;
  const rect = spaceContainerRef.value.getBoundingClientRect();
  const onMove = (ev: PointerEvent) => {
    if (rect.width <= 0) return;
    const pct = ((ev.clientX - rect.left) / rect.width) * 100;
    const clamped = Math.min(72, Math.max(32, Math.round(pct * 10) / 10));
    boardSplitRatio.value = clamped;
  };
  const onUp = () => {
    draggingBoardSplit.value = false;
    window.removeEventListener("pointermove", onMove);
    window.removeEventListener("pointerup", onUp);
    try {
      localStorage.setItem(SPACE_SPLIT_RATIO_KEY, String(boardSplitRatio.value));
    } catch {
      /* ignore */
    }
  };
  window.addEventListener("pointermove", onMove);
  window.addEventListener("pointerup", onUp);
}

async function onBoardSyncToChat(summaryPrompt: string): Promise<boolean> {
  const sid = sessionId.value;
  if (!sid || !summaryPrompt.trim()) return false;
  try {
    await sendSpace(space.value.id, sid, [{ type: "text", text: summaryPrompt }], undefined, { preserveDraft: true });
    message.success("已将任务板批复发送给团队");
    return true;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
    return false;
  }
}

onMounted(() => {
  if (typeof ResizeObserver !== "undefined" && spaceContainerRef.value) {
    containerWidth.value = spaceContainerRef.value.clientWidth || 1200;
    spaceContainerRO = new ResizeObserver((entries) => {
      for (const entry of entries) {
        containerWidth.value = entry.contentRect.width;
      }
    });
    spaceContainerRO.observe(spaceContainerRef.value);
  }
});

onBeforeUnmount(() => {
  spaceContainerRO?.disconnect();
  spaceContainerRO = null;
});
const transcript = computed(() => activeSpaceTranscript.value);
const transcriptState = computed(() => activeSpaceTranscriptState.value);
const paged = computed(() => transcriptState.value?.mode === "v2");
const items = computed(() => paged.value ? transcriptState.value?.items ?? [] : transcript.value?.items ?? []);
const queuedTasks = activeSpaceQueuedTasks;
const userQueuedTasks = computed(() => queuedTasks.value.filter(isUserQueuedTask));
const messageVisibility = computed(() =>
  spaceMessageVisibility({
    queuedTasks: userQueuedTasks.value,
    summaries: paged.value ? transcriptState.value?.index ?? [] : items.value.map(summaryOf),
    startedMessageIds: transcriptState.value?.liveStartedMessageIds ?? [],
    cancelledMessageIds: transcriptState.value?.liveCancelledMessageIds ?? [],
    cancelledMessageSeqs: transcriptState.value?.liveCancelledMessageSeqs ?? [],
  }),
);
const renderEntries = computed(() => {
  const visibility = messageVisibility.value;
  if (!paged.value) {
    return items.value
      .map((item) => ({ item, summary: summaryOf(item) }))
      .filter((entry) => !isSpaceUserMessageHidden(entry.summary, visibility))
      .map((entry, index) => ({ ...entry, index }));
  }
  const indexList = transcriptState.value?.index ?? [];
  const byId = new Map(items.value.map((item) => [item.id, item]));
  return indexList
    .map((summary) => {
      const item = byId.get(summary.itemId);
      return { item, summary };
    })
    .filter((entry) => !isSpaceUserMessageHidden(entry.summary, visibility))
    .map((entry, index) => ({ ...entry, index }));
});
const loadingHistory = computed(() => Boolean(store.spaceLoading[space.value.id]) && renderEntries.value.length === 0);
function summaryOf(item: SpaceItem): SpaceIndexItem {
  const kind = item.kind;
  const t = itemTimestamp(item);
  return {
    itemId: item.id,
    kind,
    seqStart: item.kind === "user" && item.seq !== undefined ? item.seq : t,
    seqEnd: item.kind === "user" && item.seq !== undefined ? item.seq : t,
    t,
    updatedAt: 0,
    ...(item.kind === "bot_run"
      ? {
          botId: item.botId,
          botName: item.botName,
          workerId: item.workerId,
          instanceName: item.instanceName,
          ...(item.triggerMessageId ? { triggerMessageId: item.triggerMessageId } : {}),
        }
      : {}),
    ...(item.kind === "notice"
      ? {
          ...(item.cancelledMessageIds ? { cancelledMessageIds: item.cancelledMessageIds } : {}),
          ...(item.cancelledMessageSeqs ? { cancelledMessageSeqs: item.cancelledMessageSeqs } : {}),
        }
      : {}),
    shard: { path: "", size: 0, encoding: "", schemaVersion: 0, sealed: false },
  };
}
const scrollerItemIds = computed(() => renderEntries.value.map((entry) => entry.item?.id ?? entry.summary.itemId));
const scrollerItemIndexById = computed(() => {
  const map = new Map<string, number>();
  const ids = scrollerItemIds.value;
  for (let i = 0; i < ids.length; i++) map.set(ids[i], i);
  return map;
});
const scrollerEstimates = computed(() => renderEntries.value.map((entry) => entry.summary.kind === "bot_run" ? 220 : entry.summary.kind === "user" ? 100 : 60));
const entryById = computed(() => new Map(renderEntries.value.map((entry) => [entry.item?.id ?? entry.summary.itemId, entry])));
const botRunById = computed(() => {
  const map = new Map<string, Extract<SpaceItem, { kind: "bot_run" }>>();
  for (const it of items.value) {
    if (it.kind === "bot_run") map.set(it.id, it);
  }
  return map;
});
const isDedicatedLeaderSpace = computed(
  () => space.value.leaderMode === "agent" || (!space.value.leaderMode && Boolean(space.value.leaderAgentId)),
);
const membersLive = activeSpaceMembersLive;
/** Displayed name; spaceActorName stays the one that messages and mentions use. */
const actorLabel = (ref: SpaceActorRef) => spaceActorLabel(ref, activeSpaceNumberedBots.value);
const emptyStateAvatars = computed<SpaceStackAvatar[]>(() =>
  membersLive.value.filter((m) => !m.workerId).map((m) => ({
    avatar: botAvatarOf(m.botId),
    name: m.botName,
  })),
);
const pendingDispatches = activeSpacePendingDispatches;
const expandedBubbleQueues = ref(new Set<string>());

function internalQueuedTasksFor(actorId: string) {
  return queuedTasks.value.filter((q) => spaceActorId(q) === actorId && isInternalQueuedTask(q));
}

function toggleBubbleQueue(runId: string) {
  const next = new Set(expandedBubbleQueues.value);
  if (next.has(runId)) next.delete(runId);
  else next.add(runId);
  expandedBubbleQueues.value = next;
}

const leadMember = computed(() => membersLive.value.find((m) => m.isLead) ?? membersLive.value[0] ?? null);
// History reads are usually instant, so hold the loading card back briefly
// instead of flashing it for a frame on fast opens.
const historyLoadingVisible = useDelayedFlag(loadingHistory);
const runningMembers = computed(() =>
  membersLive.value.filter((m) => m.status === "running" || m.status === "connecting"),
);
const anyCancelling = computed(() => runningMembers.value.some((m) => Boolean(m.cancelling)));
const isMemberCancelling = (actorId: string) =>
  runningMembers.value.some((m) => spaceActorId(m) === actorId && Boolean(m.cancelling));
const anyRunning = computed(() => runningMembers.value.length > 0 || Boolean(transcriptState.value?.openRuns.length));
const hasActiveWork = computed(
  () => anyRunning.value || queuedTasks.value.length > 0 || pendingDispatches.value.length > 0,
);
const hasDraftContent = computed(() => Boolean(draft.value.trim()) || attachedFiles.value.length > 0);
type SpaceDeckKind = "permission" | "dispatch" | "queue" | "files";
const activeDeck = ref<SpaceDeckKind | null>(null);
const dispatchSelectedMap = ref<Record<string, Record<string, boolean>>>({});
const dispatchBusyId = ref<string | null>(null);
const interrupting = ref(false);

watch(
  pendingDispatches,
  (list) => {
    const next: Record<string, Record<string, boolean>> = {};
    for (const pd of list) {
      const prev = dispatchSelectedMap.value[pd.id] ?? {};
      const sel: Record<string, boolean> = {};
      for (const e of pd.entries) {
        sel[e.runId] = prev[e.runId] !== undefined ? prev[e.runId] : true;
      }
      next[pd.id] = sel;
    }
    dispatchSelectedMap.value = next;
  },
  { immediate: true },
);

function selectedDispatchRunIds(dispatchId: string, entries: { runId?: string }[]): string[] {
  const map = dispatchSelectedMap.value[dispatchId];
  if (!map) return entries.map((e) => e.runId || "").filter(Boolean);
  return entries.filter((e) => e.runId && map[e.runId] !== false).map((e) => e.runId!);
}

function toggleDispatchEntry(dispatchId: string, runId: string, checked: boolean) {
  const cur = dispatchSelectedMap.value[dispatchId] ?? {};
  dispatchSelectedMap.value = {
    ...dispatchSelectedMap.value,
    [dispatchId]: { ...cur, [runId]: checked },
  };
}

function queueSourceLabel(source: string, dispatchedBy?: string): string {
  return spaceQueueSourceLabel(source, dispatchedBy);
}
const artifactImageUrls = ref<Record<string, string>>({});
const artifactImagePending = new Set<string>();

watch(
  () => `${space.value.id}/${sessionId.value}`,
  () => {
    artifactImageUrls.value = {};
    artifactImagePending.clear();
    railActiveId.value = "";
  },
);

function artifactImageKey(spaceId: string, sessionId: string, artifactId: string) {
  return `${spaceId}/${sessionId}/${artifactId}`;
}

function imageSrc(img: Extract<Block, { type: "image" }>) {
  if (img.data) return `data:${img.mimeType};base64,${img.data}`;
  const artifactId = img.artifactRef?.artifactId;
  if (!artifactId) return "";
  if (!inApp) return spaceArtifactUrl(space.value.id, sessionId.value, artifactId);
  return artifactImageUrls.value[artifactImageKey(space.value.id, sessionId.value, artifactId)] ?? "";
}

watch(
  items,
  (nextItems) => {
    for (const item of nextItems) {
      if (item.kind !== "user") continue;
      for (const block of item.blocks) {
        if (block.type !== "image" || block.data || !block.artifactRef || !inApp) continue;
        const artifactId = block.artifactRef.artifactId;
        const key = artifactImageKey(space.value.id, sessionId.value, artifactId);
        if (artifactImageUrls.value[key] || artifactImagePending.has(key)) continue;
        artifactImagePending.add(key);
        void api
          .getSpaceArtifact(space.value.id, sessionId.value, artifactId)
          .then((artifact) => {
            if (artifactImageKey(space.value.id, sessionId.value, artifactId) !== key) return;
            artifactImageUrls.value = {
              ...artifactImageUrls.value,
              [key]: `data:${block.mimeType};base64,${artifact.data}`,
            };
          })
          .catch(() => {})
          .finally(() => artifactImagePending.delete(key));
      }
    }
  },
  { immediate: true },
);

interface SpaceScrollerHandle {
  viewportElement: HTMLDivElement | null;
  contentElement: HTMLDivElement | null;
  scrollToEnd(behavior?: ScrollBehavior): void;
  scrollToItemStart(id: string, smooth?: boolean): Promise<void> | void;
}
const scroller = ref<SpaceScrollerHandle | null>(null);
const following = ref(true);
const canScroll = ref(false);
const deleteOpen = ref(false);

const draft = computed({
  get: () => (sessionId.value ? store.spaceDrafts[sessionId.value] ?? "" : ""),
  set: (v: string) => {
    if (sessionId.value) store.spaceDrafts[sessionId.value] = v;
  },
});



// Stable Sender props & IME composition guard
const senderRef = ref<SenderRef | null>(null);
const senderAutoSize = { minRows: 1, maxRows: 10 };
const senderSubmitType = computed(() => senderSubmitTypeFor(store.settings?.sendKey));
const sendKeyHint = computed(() => sendKeyShortcutLabel(store.settings?.sendKey, isMac.value));
const SEND_STRATEGIES: Record<
  SpaceSendStrategy,
  { label: string; action: string; icon: string; description: string; tooltip: string }
> = {
  queue: {
    label: "排队",
    action: "排队发送",
    icon: "lucide:list-plus",
    description: "等目标完成当前任务后执行",
    tooltip: "不打断当前执行，排队发送",
  },
  interrupt: {
    label: "打断目标",
    action: "打断目标并发送",
    icon: "lucide:zap",
    description: "只停止目标当前任务，立即执行",
    tooltip: "只打断 @ 的成员（未 @ 时为超管）的当前任务并立即执行，其他成员与已有排队不受影响",
  },
  spawn: {
    label: "新开并行",
    action: "新开并行实例并发送",
    icon: "lucide:git-branch-plus",
    description: "由目标的新实例执行，不影响现有任务",
    tooltip: "为 @ 的成员新开一个并行实例执行（未 @ 时由超管选择成员），现有任务继续进行",
  },
};
// Applies to the next message only, so anything but queueing is a deliberate pick.
const sendStrategy = ref<SpaceSendStrategy>("queue");
const strategyMenuOpen = ref(false);
const strategyMenu = computed(() => ({
  selectable: true,
  selectedKeys: [sendStrategy.value],
  items: (Object.keys(SEND_STRATEGIES) as SpaceSendStrategy[]).map((key) => ({
    key,
    label: `${SEND_STRATEGIES[key].label}：${SEND_STRATEGIES[key].description}`,
  })),
  onClick: ({ key }: { key: string | number }) => {
    sendStrategy.value = key as SpaceSendStrategy;
    strategyMenuOpen.value = false;
  },
}));
// A new instance asked for in the member panel is honoured even while nobody is
// busy, when messages otherwise carry no strategy.
const spawnRequested = ref(false);
const strategyActive = computed(() => hasActiveWork.value || spawnRequested.value);
watch(strategyActive, (active) => {
  if (!active) sendStrategy.value = "queue";
});
watch([() => space.value.id, sessionId], () => {
  sendStrategy.value = "queue";
  strategyMenuOpen.value = false;
  spawnRequested.value = false;
});
watch(
  () => store.spaceSpawnRequest,
  (req) => {
    if (!req) return;
    store.spaceSpawnRequest = null;
    if (req.sessionId !== sessionId.value) return;
    const tag = `@${req.botName}`;
    const hasRoleMention = tokenizeDraft(draft.value).some((s) => {
      if (s.type !== "tag") return false;
      const label = String(s.props?.label ?? "");
      return label === tag || label.startsWith(`${tag} #`);
    });
    if (!hasRoleMention) insertMentionName(req.botName);
    spawnRequested.value = true;
    sendStrategy.value = "spawn";
  },
);
const sendTooltip = computed(() => {
  if (!strategyActive.value || !hasDraftContent.value) return `发送 (${sendKeyHint.value})`;
  return `${SEND_STRATEGIES[sendStrategy.value].tooltip} (${sendKeyHint.value})`;
});
const senderPlaceholder = "发消息，@ 提及成员";
const composing = ref(false);
const imeGuard = createImeGuard();

function onCompositionStart() {
  composing.value = true;
  imeGuard.onCompositionStart();
}

function onCompositionEnd() {
  composing.value = false;
  imeGuard.onCompositionEnd();
  updateMentionTrigger(draft.value);
  scheduleScrollSenderCaretIntoView(senderRef.value?.nativeElement);
}

const attachedFiles = ref<Block[]>([]);
watch(hasDraftContent, (filled) => {
  if (!filled) spawnRequested.value = false;
});
const fileInput = ref<HTMLInputElement | null>(null);
const draggingFiles = ref(false);
let dragDepth = 0;

// @ Mention autocomplete state (supports Space Super-Admin Leader Bot and Worker Bots)
interface MentionTarget {
  id: string;
  name: string;
  description?: string;
  avatar?: string;
  agentId?: string;
  agentName?: string;
  isLead: boolean;
  /** Shown instead of the name when the member has several instances. */
  label?: string;
  state?: string;
  /** Member name: instances share their member's avatar. */
  avatarName?: string;
}

const mentionOpen = ref(false);
const mentionQuery = ref("");
const mentionIndex = ref(0);
const mentionRange = ref<{ start: number; end: number } | null>(null);

const mentionTargets = computed<MentionTarget[]>(() => {
  const list: MentionTarget[] = [];
  if (isDedicatedLeaderSpace.value && space.value.leaderAgentId) {
    const a = store.agents.find((x) => x.id === space.value.leaderAgentId);
    list.push({
      id: LEADER_BOT_ID,
      name: space.value.leaderName || "超管",
      description: `空间超管 · ${a?.name || space.value.leaderAgentId}`,
      avatar: space.value.leaderAvatar || "",
      agentId: space.value.leaderAgentId,
      agentName: a?.name || space.value.leaderAgentId,
      isLead: true,
    });
  }
  for (const id of space.value.memberBotIds ?? []) {
    const b = botById(id);
    if (!b) continue;
    const a = store.agents.find((x) => x.id === b.agentId);
    list.push({
      id: b.id,
      name: b.name,
      description: b.description || a?.name || b.agentId,
      avatar: b.avatar,
      agentId: b.agentId,
      agentName: a?.name || b.agentId,
      isLead: !isDedicatedLeaderSpace.value && b.id === space.value.leadBotId,
    });
  }
  return list;
});

// Prose and drafts may also mention a parallel instance ("@前端 #2").
const proseMentionTargets = computed<MentionTarget[]>(() => [
  ...mentionTargets.value,
  ...membersLive.value
    .filter((m) => m.workerId)
    .map((m) => ({
      id: spaceActorId(m),
      name: spaceActorName(m),
      avatar: botAvatarOf(m.botId),
      description: botById(m.botId)?.description,
      isLead: false,
    })),
]);

const INSTANCE_STATE: Record<string, string> = { running: "运行中", connecting: "连接中", error: "出错" };

// Members with parallel instances are listed once per instance.
const mentionChoices = computed<MentionTarget[]>(() =>
  mentionTargets.value.flatMap((t) => {
    const instances = membersLive.value.filter((m) => m.botId === t.id);
    if (instances.length < 2) return [t];
    return instances.map((m) => ({
      ...t,
      id: spaceActorId(m),
      name: spaceActorName(m),
      label: actorLabel(m),
      avatarName: m.botName,
      state: INSTANCE_STATE[m.status] ?? (m.sleeping ? "休眠中" : "空闲"),
      description: m.task || t.description,
    }));
  }),
);

const filteredMentionTargets = computed(() => {
  const q = mentionQuery.value.trim().toLowerCase();
  const list = mentionChoices.value;
  if (!q) return list;
  return list.filter(
    (b) =>
      b.name.toLowerCase().includes(q) ||
      (b.label ?? "").toLowerCase().replace(/\s/g, "").includes(q) ||
      b.id.toLowerCase().includes(q) ||
      (b.description ?? "").toLowerCase().includes(q),
  );
});

watch(filteredMentionTargets, (list) => {
  if (mentionIndex.value >= list.length) mentionIndex.value = 0;
});

function getTextBeforeCaretInSender(): string | null {
  const root = senderRef.value?.nativeElement;
  if (!root) return null;
  const editable = root.querySelector<HTMLElement>(".ProseMirror") ?? root;
  const sel = window.getSelection();
  if (!sel || sel.rangeCount === 0) return null;
  const range = sel.getRangeAt(0);
  if (!range.collapsed || !editable.contains(range.startContainer)) return null;

  const startEl =
    range.startContainer.nodeType === Node.ELEMENT_NODE
      ? (range.startContainer as HTMLElement)
      : range.startContainer.parentElement;
  if (startEl?.closest("[data-slot-key]")) return "";

  if (range.startContainer.nodeType === Node.TEXT_NODE) {
    return (range.startContainer.textContent ?? "").slice(0, range.startOffset);
  }
  let acc = "";
  const children = range.startContainer.childNodes;
  for (let i = Math.min(range.startOffset, children.length) - 1; i >= 0; i--) {
    const node = children[i];
    if (node.nodeType === Node.TEXT_NODE) {
      acc = (node.textContent ?? "") + acc;
    } else if (node.nodeType === Node.ELEMENT_NODE) {
      const el = node as HTMLElement;
      if (el.tagName === "BR" || el.hasAttribute("data-slot-key") || el.querySelector("[data-slot-key]")) {
        break;
      }
      acc = (el.textContent ?? "") + acc;
    } else {
      break;
    }
  }
  return acc;
}

function updateMentionTrigger(val: string) {
  const textBefore = getTextBeforeCaretInSender() ?? val;
  // Match backend parseSpaceMentions: allow '@' at start or after any non-[A-Za-z0-9_] char
  // (spaces, CJK, punctuation), so typing '@' anywhere in the input works without triggering on emails.
  const match = /(?:^|[^A-Za-z0-9_])@([^\s@]*)$/.exec(textBefore);
  if (!match) {
    mentionOpen.value = false;
    mentionRange.value = null;
    return;
  }
  const query = match[1] ?? "";
  const atPos = textBefore.lastIndexOf("@");
  mentionQuery.value = query;
  mentionRange.value = { start: atPos, end: textBefore.length };
  mentionOpen.value = filteredMentionTargets.value.length > 0;
  mentionIndex.value = 0;
}

function onDraftChange(val: string) {
  draft.value = val;
  lastEditorValue = val;
  if (!composing.value) {
    updateMentionTrigger(val);
  }
  scheduleScrollSenderCaretIntoView(senderRef.value?.nativeElement);
}

function onComposerSelectionChange(e?: KeyboardEvent) {
  if (e) {
    imeGuard.onKeyup();
    scheduleScrollSenderCaretIntoView(senderRef.value?.nativeElement);
  }
  if (composing.value) return;
  if (e && (e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === "Enter" || e.key === "Tab" || e.key === "Escape")) {
    return;
  }
  updateMentionTrigger(draft.value);
}

// @ 提及在 Sender 里以 tag 标识渲染：slot 模式（ProseMirror 受控）。
// 仅在外部重置/切会话/发送清空时更新 draftSlots，普通打字不回写，避免触发 NodeView 重绘抖动。
const draftSlots = shallowRef<SlotConfigType[]>([]);
let lastEditorValue: string | null = null;

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function tokenizeDraft(val: string): SlotConfigType[] {
  if (!val) return [];
  const names = [...new Set(proseMentionTargets.value.map((t) => t.name).filter(Boolean))].sort(
    (a, b) => b.length - a.length,
  );
  if (!names.length) return [{ type: "text", value: val }];
  const re = new RegExp(`(^|[^A-Za-z0-9_])@(${names.map(escapeRegExp).join("|")})(?=$|[\\s\\u3000])`, "g");
  const segs: SlotConfigType[] = [];
  let last = 0;
  let idx = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(val))) {
    const pre = val.slice(last, m.index) + (m[1] ?? "");
    const prevIsTag = segs.length > 0 && segs[segs.length - 1].type === "tag";
    if (pre && !(prevIsTag && /^[\s\u3000]+$/.test(pre))) {
      segs.push({ type: "text", value: prevIsTag ? pre.replace(/^[ \u3000]/, "") : pre });
    }
    const name = m[2];
    segs.push({
      type: "tag",
      key: `mention-${idx++}`,
      props: { label: `@${name}`, value: `@${name}` },
      formatResult: () => `@${name} `,
    });
    last = m.index + m[0].length;
  }
  const rest = val.slice(last);
  const lastIsTag = segs.length > 0 && segs[segs.length - 1].type === "tag";
  const cleanRest = lastIsTag ? rest.replace(/^[ \u3000]/, "") : rest;
  if (cleanRest) segs.push({ type: "text", value: cleanRest });
  return segs;
}

watch(
  draft,
  (val) => {
    if (val === lastEditorValue) {
      lastEditorValue = null;
      return;
    }
    draftSlots.value = tokenizeDraft(val);
  },
  { immediate: true },
);

// Reset transient UI state when switching space or session
watch([() => space.value.id, sessionId], () => {
  following.value = true;
  jumpRequestSeq++;
  jumpLockUntil = 0;
  lastVisibleItemIds.value = [];
  expandedTextBlocks.value = new Set();
  expandedWorkerQuotes.value = new Set();
  mentionOpen.value = false;
  mentionRange.value = null;
  attachedFiles.value = [];
  activeDeck.value = null;
  draggingFiles.value = false;
  dragDepth = 0;
  lastEditorValue = null;
  draftSlots.value = tokenizeDraft(draft.value);
  void nextTick(() => updateScrollable());
});

function insertMentionName(targetName: string) {
  const replaceText = mentionOpen.value ? `@${mentionQuery.value}` : undefined;
  const prevRange = mentionRange.value;
  mentionOpen.value = false;
  mentionRange.value = null;

  if (senderRef.value?.insert) {
    const tagSlot: SlotConfigType = {
      type: "tag",
      key: `mention-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
      props: { label: `@${targetName}`, value: `@${targetName}` },
      formatResult: () => `@${targetName} `,
    };
    const insertSlot = senderRef.value.insert as (
      configs: SlotConfigType[] | string,
      position?: "cursor" | "start" | "end",
      replaceCharacters?: string,
      preventScroll?: boolean,
    ) => void;
    insertSlot([tagSlot], "cursor", replaceText, true);
    return;
  }

  const cur = draft.value;
  if (prevRange) {
    const before = cur.slice(0, prevRange.start);
    const after = cur.slice(prevRange.end);
    const sepAfter = after && !/^[\s\u3000]/.test(after) ? " " : "";
    draft.value = `${before}@${targetName}${sepAfter}${after}`;
  } else {
    const sep = cur && !/\s$/.test(cur) ? " " : "";
    draft.value = `${cur}${sep}@${targetName}`;
  }
  void nextTick(() => {
    senderRef.value?.focus({ cursor: "end", preventScroll: true });
  });
}

function openMentionPicker() {
  if (mentionOpen.value) {
    mentionOpen.value = false;
    mentionRange.value = null;
    return;
  }
  if (mentionTargets.value.length === 0) return;

  const textBefore = getTextBeforeCaretInSender() ?? draft.value;
  const alreadyAt = /(?:^|[^A-Za-z0-9_])@$/.test(textBefore);
  const needSpace = Boolean(textBefore) && /[A-Za-z0-9_]$/.test(textBefore);
  const toInsert = alreadyAt ? "" : needSpace ? " @" : "@";

  if (senderRef.value?.insert) {
    const root = senderRef.value.nativeElement;
    const editable = root?.querySelector<HTMLElement>(".ProseMirror") ?? root ?? null;
    const editorFocused = Boolean(editable && document.activeElement && editable.contains(document.activeElement));
    if (!editorFocused) {
      senderRef.value.focus({ cursor: "end", preventScroll: true });
    }
    if (toInsert) {
      const insertText = senderRef.value.insert as (
        configs: SlotConfigType[] | string,
        position?: "cursor" | "start" | "end",
        replaceCharacters?: string,
        preventScroll?: boolean,
      ) => void;
      insertText(toInsert, "cursor", undefined, true);
    }
  } else if (toInsert) {
    draft.value = `${draft.value}${toInsert}`;
    void nextTick(() => {
      senderRef.value?.focus({ cursor: "end", preventScroll: true });
    });
  }

  mentionQuery.value = "";
  mentionIndex.value = 0;
  mentionOpen.value = true;
  const atPos = Math.max(0, draft.value.lastIndexOf("@"));
  mentionRange.value = { start: atPos, end: draft.value.length };
}

function onComposerKeydownCapture(e: KeyboardEvent) {
  if (!isSenderEditorTarget(e.target)) return;
  const ime = imeGuard.consumeKeydown(e);
  if (ime.active) {
    if (handleImeKeydownForSender(e, ime) === false && ime.postComposition) {
      e.stopPropagation();
    }
    return;
  }
  if (mentionOpen.value && filteredMentionTargets.value.length > 0) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      e.stopPropagation();
      mentionIndex.value = (mentionIndex.value + 1) % filteredMentionTargets.value.length;
      return;
    }
    if (e.key === "ArrowUp") {
      e.preventDefault();
      e.stopPropagation();
      mentionIndex.value =
        (mentionIndex.value - 1 + filteredMentionTargets.value.length) % filteredMentionTargets.value.length;
      return;
    }
    if (e.key === "Enter" || e.key === "Tab") {
      e.preventDefault();
      e.stopPropagation();
      const chosen = filteredMentionTargets.value[mentionIndex.value];
      if (chosen) insertMentionName(chosen.name);
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      mentionOpen.value = false;
      return;
    }
  }
  // Intercept submit in capture phase before prosemirror-view's Safari/WKWebView
  // 200ms post-composition Enter guard silently drops keydown prior to onKeyDown.
  if (shouldSubmitOnKeydown(store.settings?.sendKey, e, isMac.value)) {
    e.preventDefault();
    e.stopPropagation();
    if (!e.repeat) void onSendClick();
  }
}

function onComposerKeydown(e: KeyboardEvent): void | false {
  const ime = imeGuard.consumeKeydown(e);
  if (ime.active) {
    return handleImeKeydownForSender(e, ime);
  }
  if (mentionOpen.value && filteredMentionTargets.value.length > 0) {
    if (e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === "Enter" || e.key === "Tab" || e.key === "Escape") {
      e.preventDefault();
      return false;
    }
  }
  if (shouldSubmitOnKeydown(store.settings?.sendKey, e, isMac.value)) {
    e.preventDefault();
    if (!e.repeat) void onSendClick();
    return false;
  }
  return;
}

interface PendingSpacePerm {
  runId: string;
  botId: string;
  botName: string;
  workerId?: string;
  /** Member name: instances share their member's avatar. */
  avatarName: string;
  requestId: string;
  title: string;
  detail?: string;
  options?: PermissionOption[];
  itemId?: string;
}

const lastVisibleItemIds = ref<string[]>([]);

function ensureVisibleItems(ids: string[]) {
  lastVisibleItemIds.value = ids;
  if (!paged.value || !sessionId.value) return;
  for (const id of ids) void ensureSpaceItem(space.value.id, sessionId.value, id);
}

watch(
  [paged, () => space.value.id, sessionId, () => transcriptState.value?.version],
  () => {
    if (!paged.value || !sessionId.value) return;
    const validVisible = lastVisibleItemIds.value.filter((id) => entryById.value.has(id));
    const ids = validVisible.length > 0 ? validVisible : scrollerItemIds.value.slice(-12);
    for (const id of ids) {
      const entry = entryById.value.get(id);
      if (entry && !entry.item) {
        void ensureSpaceItem(space.value.id, sessionId.value, id);
      }
    }
  },
  { immediate: true },
);

function permissionOptions(p: PendingSpacePerm): PermissionOption[] {
  return p.options ?? [];
}

async function loadPermissionDetail(p: PendingSpacePerm) {
  if (!p.itemId) return;
  await ensureSpaceItem(space.value.id, sessionId.value, p.itemId);
}

const pendingPerms = computed<PendingSpacePerm[]>(() => {
  if (paged.value) {
    return (transcriptState.value?.pendingPermissions ?? []).map((p) => {
      let seg: Extract<Segment, { kind: "permission" }> | undefined;
      for (const it of items.value) {
        if (it.kind !== "bot_run") continue;
        seg = it.segments.find((s): s is Extract<Segment, { kind: "permission" }> => s.kind === "permission" && s.requestId === p.requestId);
        if (seg) break;
      }
      const run = items.value.find((it): it is Extract<SpaceItem, { kind: "bot_run" }> => it.kind === "bot_run" && it.id === p.runId);
      return {
        runId: p.runId ?? "",
        botId: p.botId ?? "",
        botName: (run && actorLabel(run)) || spaceActorId(p) || p.requestId,
        workerId: p.workerId,
        avatarName: run?.botName ?? "",
        requestId: p.requestId,
        title: p.title || seg?.toolCall?.title || seg?.toolCall?.kind || "需要你的确认",
        detail: seg?.toolCall?.locations?.[0]?.path,
        options: seg?.options,
        itemId: p.runId,
      };
    });
  }
  const list: PendingSpacePerm[] = [];
  for (const it of items.value) {
    if (it.kind !== "bot_run") continue;
    for (const seg of it.segments) {
      if (seg.kind === "permission" && !seg.resolved) {
        list.push({
          runId: it.id,
          botId: it.botId,
          botName: actorLabel(it),
          workerId: it.workerId,
          avatarName: it.botName,
          requestId: seg.requestId,
          title: seg.toolCall?.title || seg.toolCall?.kind || "需要你的确认",
          detail: seg.toolCall?.locations?.[0]?.path,
          options: seg.options,
        });
      }
    }
  }
  return list;
});

const availableDeckCards = computed<SpaceDeckKind[]>(() => {
  const list: SpaceDeckKind[] = [];
  if (pendingPerms.value.length > 0) list.push("permission");
  if (pendingDispatches.value.length > 0) list.push("dispatch");
  if (userQueuedTasks.value.length > 0) list.push("queue");
  if (attachedFiles.value.length > 0) list.push("files");
  return list;
});

const effectiveDeck = computed<SpaceDeckKind | null>(() => {
  const avail = availableDeckCards.value;
  if (!avail.length) return null;
  if (activeDeck.value && avail.includes(activeDeck.value)) return activeDeck.value;
  return avail[0];
});

const backDeckCards = computed<SpaceDeckKind[]>(() =>
  availableDeckCards.value.filter((k) => k !== effectiveDeck.value),
);

function backDeckPosClass(idx: number): string {
  const fromFront = backDeckCards.value.length - 1 - idx;
  if (fromFront === 0) return "w-[95%] z-2";
  if (fromFront === 1) return "w-[90%] -mb-[10px] z-1 opacity-88";
  return "w-[85%] -mb-[10px] z-0 opacity-78";
}

function selectDeck(kind: SpaceDeckKind) {
  activeDeck.value = kind;
}

watch(
  () => pendingPerms.value.length,
  (len, prev) => {
    if (len > (prev ?? 0)) activeDeck.value = "permission";
  },
);
watch(
  () => pendingDispatches.value.length,
  (len, prev) => {
    if (len > (prev ?? 0) && activeDeck.value !== "permission") activeDeck.value = "dispatch";
  },
);
watch(
  () => userQueuedTasks.value.length,
  (len, prev) => {
    if (len > (prev ?? 0) && activeDeck.value !== "permission" && activeDeck.value !== "dispatch") {
      activeDeck.value = "queue";
    }
  },
);
watch(
  () => attachedFiles.value.length,
  (len, prev) => {
    if (len > (prev ?? 0) && activeDeck.value !== "permission" && activeDeck.value !== "dispatch") {
      activeDeck.value = "files";
    }
  },
);

const currentPerm = computed(() => pendingPerms.value[0] ?? null);
const isAllowPermOption = (o: PermissionOption) => o.kind.includes("allow");
const permRejects = computed(() =>
  currentPerm.value ? permissionOptions(currentPerm.value).filter((o) => !isAllowPermOption(o)) : [],
);
const permAllows = computed(() =>
  currentPerm.value ? permissionOptions(currentPerm.value).filter(isAllowPermOption) : [],
);

function permOptionLabel(o: PermissionOption): string {
  if (o.kind === "allow_once") return "允许一次";
  if (o.kind === "allow_always") return "本会话允许";
  if (o.kind === "reject_once") return "拒绝";
  if (o.kind === "reject_always") return "始终拒绝";
  return o.name;
}

/** A task that will spawn has no instance yet, so it goes by the member's name. */
function dispatchTargetName(e: SpaceDispatchEntry): string {
  return e.strategy === "spawn" ? e.botName : actorLabel(e);
}

const currentDispatch = computed(() => pendingDispatches.value[0] ?? null);
const pendingDispatchTotal = computed(() =>
  pendingDispatches.value.reduce((sum, pd) => sum + pd.entries.length, 0),
);
const currentDispatchSelectedIds = computed(() => {
  const pd = currentDispatch.value;
  if (!pd) return [];
  return selectedDispatchRunIds(pd.id, pd.entries);
});
const dispatchSummaryText = computed(() => {
  const pd = currentDispatch.value;
  if (!pd) return "";
  const targets = [...new Set(pd.entries.map((e) => `@${dispatchTargetName(e)}`))].join("、");
  return `${pd.leaderName} 提议派发给 ${targets}`;
});
const filesSummary = computed(() => {
  const list = attachedFiles.value;
  if (!list.length) return "";
  const imgs = list.filter((a) => a.type === "image").length;
  const files = list.length - imgs;
  if (imgs && files) return `${imgs} 张图片、${files} 个文件`;
  if (imgs) return `${imgs} 张图片`;
  return `${files} 个文件`;
});

/* ---------- 顶部成员状态条（多成员横向平滑滚动 + 边缘渐隐 + 滚轮横向映射） ---------- */
interface MemberStripStatusView {
  text: string;
  tone: "" | "ok" | "warn" | "err";
  running: boolean;
}

const memberStripRef = ref<HTMLElement | null>(null);
const memberStripCanLeft = ref(false);
const memberStripCanRight = ref(false);
let memberStripRo: ResizeObserver | null = null;

function updateMemberStripScroll() {
  const el = memberStripRef.value;
  if (!el) {
    memberStripCanLeft.value = false;
    memberStripCanRight.value = false;
    return;
  }
  memberStripCanLeft.value = el.scrollLeft > 4;
  memberStripCanRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 4;
}

function scrollMemberStrip(dir: -1 | 1) {
  const el = memberStripRef.value;
  if (!el) return;
  const step = Math.max(180, Math.round(el.clientWidth * 0.6));
  el.scrollBy({ left: dir * step, behavior: "smooth" });
}

function onMemberStripWheel(e: WheelEvent) {
  const el = memberStripRef.value;
  if (!el || el.scrollWidth <= el.clientWidth) return;
  if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
    e.preventDefault();
    el.scrollLeft += e.deltaY;
    updateMemberStripScroll();
  }
}

watch(
  () => [membersLive.value.length, space.value.id],
  () => {
    void nextTick(() => updateMemberStripScroll());
  },
  { immediate: true },
);

onMounted(() => {
  updateMemberStripScroll();
  if (typeof ResizeObserver !== "undefined") {
    memberStripRo = new ResizeObserver(() => updateMemberStripScroll());
    if (memberStripRef.value) memberStripRo.observe(memberStripRef.value);
  }
});

watch(memberStripRef, (el, prev) => {
  if (prev && memberStripRo) memberStripRo.unobserve(prev);
  if (el && memberStripRo) memberStripRo.observe(el);
  void nextTick(() => updateMemberStripScroll());
});

onBeforeUnmount(() => {
  memberStripRo?.disconnect();
  memberStripRo = null;
});

function memberStripStatus(m: SpaceMemberLive): MemberStripStatusView {
  const running = m.status === "running" || m.status === "connecting";
  if (m.cancelling) return { text: "停止中", tone: "err", running: true };
  const actorId = spaceActorId(m);
  const permCount = pendingPerms.value.filter((p) => spaceActorId(p) === actorId).length || (m.pending ?? 0);
  if (permCount > 0) return { text: `待权限 ${permCount}`, tone: "warn", running };
  if (running) return { text: "执行中", tone: "ok", running: true };
  const dispatchCount = pendingDispatches.value.reduce(
    (n, pd) => n + pd.entries.filter((e) => spaceActorId(e) === actorId).length,
    0,
  );
  if (dispatchCount > 0) return { text: `待确认 ${dispatchCount}`, tone: "warn", running: false };
  const queuedCount = queuedTasks.value.filter((q) => spaceActorId(q) === actorId).length || (m.queued ?? 0);
  if (queuedCount > 0) return { text: `排队 ${queuedCount}`, tone: "", running: false };
  if (m.status === "error") return { text: "出错", tone: "err", running: false };
  return { text: "空闲", tone: "", running: false };
}

function onMemberStripClick(m: SpaceMemberLive) {
  const actorId = spaceActorId(m);
  const hasPerm = pendingPerms.value.some((p) => spaceActorId(p) === actorId);
  if (hasPerm) {
    activeDeck.value = "permission";
    if (m.activeRunId) scrollToItemStart(m.activeRunId, true, true);
    return;
  }
  const hasDispatch = pendingDispatches.value.some((pd) => pd.entries.some((e) => spaceActorId(e) === actorId));
  if (hasDispatch) {
    activeDeck.value = "dispatch";
    return;
  }
  if (m.activeRunId) {
    scrollToItemStart(m.activeRunId, true, true);
    return;
  }
  const entries = renderEntries.value;
  for (let i = entries.length - 1; i >= 0; i--) {
    const entry = entries[i];
    if (spaceActorId(entry.item?.kind === "bot_run" ? entry.item : entry.summary) === actorId) {
      scrollToItemStart(entry.item?.id ?? entry.summary.itemId, true, true);
      return;
    }
  }
  const hasQueued = queuedTasks.value.some((q) => spaceActorId(q) === actorId);
  if (hasQueued) {
    activeDeck.value = "queue";
    return;
  }
  insertMentionName(spaceActorName(m));
}

async function onRespondPerm(p: PendingSpacePerm, optionId: string) {
  try {
    await respondSpace(space.value.id, store.activeSpaceSessionId ?? "", spaceActorId(p), p.requestId, optionId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onStopBot(botId: string, botName: string) {
  if (!sessionId.value) return;
  try {
    await cancelSpaceBot(space.value.id, sessionId.value, botId);
    message.success(`已停止 @${botName}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onStopAll() {
  if (!sessionId.value) return;
  const wasCancelling = anyCancelling.value;
  try {
    await cancelSpaceSession(space.value.id, sessionId.value);
    message.success(wasCancelling ? "已强制终止卡住的成员会话" : "已发送停止信号（若未响应可再次点击强制终止）");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onApproveDispatch(dispatchId: string, entries: { runId?: string }[]) {
  if (!sessionId.value || dispatchBusyId.value) return;
  const runIds = selectedDispatchRunIds(dispatchId, entries);
  if (runIds.length === 0) {
    message.warning("请至少勾选 1 项要执行的任务，或点击「驳回」");
    return;
  }
  dispatchBusyId.value = dispatchId;
  try {
    await approveSpaceDispatch(space.value.id, sessionId.value, dispatchId, runIds);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    dispatchBusyId.value = null;
  }
}

async function onRejectDispatch(dispatchId: string, withDraftReason = false) {
  if (!sessionId.value || dispatchBusyId.value) return;
  const reason = withDraftReason ? (senderRef.value?.getValue?.().value ?? draft.value).trim() : "";
  if (withDraftReason && !reason) {
    message.warning("请先在下方输入框填写修改方向或驳回意见");
    return;
  }
  dispatchBusyId.value = dispatchId;
  try {
    if (withDraftReason) {
      lastEditorValue = "";
      draftSlots.value = [];
      draft.value = "";
      senderRef.value?.clear?.();
    }
    await rejectSpaceDispatch(space.value.id, sessionId.value, dispatchId, reason);
  } catch (e) {
    if (withDraftReason && reason) draft.value = reason;
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    dispatchBusyId.value = null;
  }
}

async function onCancelQueued(botId: string, runId: string) {
  if (!sessionId.value) return;
  try {
    await cancelSpaceQueuedTask(space.value.id, sessionId.value, botId, runId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onSteerQueued(botId: string, runId: string) {
  if (!sessionId.value) return;
  try {
    await steerSpaceQueuedTask(space.value.id, sessionId.value, botId, runId);
    message.success("已置顶，将在当前回合结束后优先执行");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onInterruptQueued(botId: string, runId: string) {
  if (!sessionId.value) return;
  try {
    await interruptSpaceQueuedTask(space.value.id, sessionId.value, botId, runId);
    message.success("已打断该成员的当前任务，准备执行此项");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onSpawnQueued(actorId: string, runId: string) {
  if (!sessionId.value) return;
  try {
    await spawnSpaceQueuedTask(space.value.id, sessionId.value, actorId, runId);
    message.success("已转到新的并行实例执行");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function doSend(msgFromSender?: string) {
  const strategy: SpaceSendStrategy = strategyActive.value ? sendStrategy.value : "queue";
  const interrupt = strategy === "interrupt";
  if (interrupt && interrupting.value) return;
  const raw =
    typeof msgFromSender === "string"
      ? msgFromSender
      : (senderRef.value?.getValue?.().value ?? draft.value);
  const text = raw.trim();
  const files = [...attachedFiles.value];
  if (!text && files.length === 0) return;
  const blocks: Block[] = [];
  if (text) blocks.push({ type: "text", text });
  for (const f of files) blocks.push(f);
  mentionOpen.value = false;
  mentionRange.value = null;
  attachedFiles.value = [];
  lastEditorValue = "";
  draftSlots.value = [];
  draft.value = "";
  senderRef.value?.clear?.();
  following.value = true;
  if (interrupt) interrupting.value = true;
  try {
    if (strategy !== "queue") {
      await sendSpaceWithStrategy(space.value.id, store.activeSpaceSessionId ?? "", blocks, strategy);
    } else {
      await sendSpace(space.value.id, store.activeSpaceSessionId ?? "", blocks);
    }
    sendStrategy.value = "queue";
  } catch (e) {
    // Restore draft if sending fails
    if (text) draft.value = text;
    if (files.length) attachedFiles.value = files;
    if (strategy === "spawn") {
      spawnRequested.value = true;
      sendStrategy.value = "spawn";
    }
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    if (interrupt) interrupting.value = false;
  }
}

function onSenderSubmit(msgFromSender?: string) {
  if (mentionOpen.value) return;
  void doSend(msgFromSender);
}

function onSendClick() {
  mentionOpen.value = false;
  void doSend();
}

async function addFiles(fileList: FileList | File[] | null) {
  if (!fileList?.length) return;
  const list = Array.from(fileList);
  const added: Block[] = [];
  for (const file of list) {
    if (file.type.startsWith("image/") && file.size < 8 * 1024 * 1024) {
      const dataUrl = await new Promise<string>((resolve, reject) => {
        const r = new FileReader();
        r.onload = () => resolve(String(r.result));
        r.onerror = reject;
        r.readAsDataURL(file);
      }).catch(() => "");
      const comma = dataUrl.indexOf(",");
      if (comma > 0) {
        const block: Block = {
          type: "image",
          mimeType: file.type,
          data: dataUrl.slice(comma + 1),
          uri: `file://${file.name}`,
        };
        bindAttachmentFile(block, file);
        added.push(block);
      }
    } else {
      const block: Block = {
        type: "resource_link",
        uri: `file://${file.name}`,
        name: file.name,
        mimeType: file.type,
        size: file.size,
      };
      bindAttachmentFile(block, file);
      added.push(block);
    }
  }
  if (added.length > 0) {
    attachedFiles.value = [...attachedFiles.value, ...added];
  }
}

function onFileInputChange(e: Event) {
  const el = e.target as HTMLInputElement;
  const files = el.files ? Array.from(el.files) : [];
  el.value = "";
  if (files.length > 0) void addFiles(files);
}

function openFilePicker() {
  fileInput.value?.click();
}

function onPasteFile(files: FileList) {
  void addFiles(files);
}

function onDragEnter(e: DragEvent) {
  if (!e.dataTransfer?.types?.includes("Files")) return;
  dragDepth++;
  draggingFiles.value = true;
}

function onDragLeave() {
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) draggingFiles.value = false;
}

function onDropFiles(e: DragEvent) {
  dragDepth = 0;
  draggingFiles.value = false;
  if (e.dataTransfer?.files?.length) {
    void addFiles(e.dataTransfer.files);
  }
}

let jumpLockUntil = 0;
let jumpRequestSeq = 0;

function onFollowUpdate(next: boolean) {
  if (next && performance.now() < jumpLockUntil) return;
  following.value = next;
}

function pauseFollowOnTimelineInteract(target: EventTarget | null) {
  const el = target instanceof Element ? target : null;
  if (!el?.closest(".xc-tool-timeline")) return;
  jumpLockUntil = performance.now() + 450;
  following.value = false;
}

function onScrollerPointerDown(e: PointerEvent) {
  pauseFollowOnTimelineInteract(e.target);
}

function onScrollerKeyDown(e: KeyboardEvent) {
  if (e.key === "Enter" || e.key === " ") {
    pauseFollowOnTimelineInteract(e.target);
  }
}

function flashLocatedMessage(id: string) {
  const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
  if (reducedMotion) return;
  const content = scroller.value?.contentElement;
  if (!content) return;
  const el = Array.from(content.querySelectorAll<HTMLElement>("[data-message-id]")).find(
    (node) => node.getAttribute("data-message-id") === id,
  );
  if (!el) return;
  el.classList.remove("xc-locate-flash");
  void el.offsetWidth;
  el.classList.add("xc-locate-flash");
  window.setTimeout(() => el.classList.remove("xc-locate-flash"), 1300);
}

function scrollToItemStart(itemId: string | number, smooth = true, highlight = false) {
  const handle = scroller.value;
  if (!handle) return;
  const id = String(itemId);
  const seq = ++jumpRequestSeq;
  const needsHydrate = paged.value && Boolean(sessionId.value) && !entryById.value.get(id)?.item;
  const idx = scrollerItemIndexById.value.get(id) ?? -1;
  if (idx >= 0 && idx < scrollerItemIds.value.length - 1) {
    // Pause follow mode before jumping away from the trailing edge so resize
    // callbacks cannot snap back to scrollToEnd mid-jump.
    following.value = false;
  }

  void Promise.resolve(handle.scrollToItemStart(id, smooth)).then(() => {
    if (seq !== jumpRequestSeq) return;
    updateScrollable();
    if (!needsHydrate && highlight) {
      flashLocatedMessage(id);
    }
  });

  if (needsHydrate) {
    void ensureSpaceItem(space.value.id, sessionId.value, id).then(async () => {
      if (seq !== jumpRequestSeq) return;
      await nextTick();
      if (seq !== jumpRequestSeq) return;
      await scroller.value?.scrollToItemStart(id, false);
      if (seq !== jumpRequestSeq) return;
      updateScrollable();
      if (highlight) {
        window.setTimeout(() => flashLocatedMessage(id), 40);
      }
    });
  }
}

function onRailItemSelect(id: string | number) {
  const sid = String(id);
  railActiveId.value = sid;
  railLockUntil = performance.now() + 400;
  void nextTick(() => scrollToItemStart(sid, true));
}

const scrollerItems = computed(() => {
  const out: { id: string; title: string; description?: string; rowIndex: number }[] = [];
  for (const entry of renderEntries.value) {
    if (entry.summary.kind !== "user") continue;
    const it = entry.item;
    if (it && it.kind === "user") {
      const raw = userText(it.blocks).replace(/\s+/g, " ").trim();
      const snippet = raw ? (raw.length > 34 ? `${raw.slice(0, 34)}…` : raw) : "[图片消息]";
      const mentionHint = it.mentions?.length
        ? it.mentions.map((m) => `@${m.botName}`).join(" ")
        : timeOnlyText(it.t);
      out.push({ id: it.id, title: `你：${snippet}`, description: mentionHint || undefined, rowIndex: entry.index });
    } else {
      const raw = (entry.summary.preview || "").replace(/\s+/g, " ").trim();
      const snippet = raw ? (raw.length > 34 ? `${raw.slice(0, 34)}…` : raw) : "[消息]";
      out.push({
        id: entry.summary.itemId,
        title: `你：${snippet}`,
        description: timeOnlyText(entry.summary.t) || undefined,
        rowIndex: entry.index,
      });
    }
  }
  return out;
});

const railActiveId = ref("");
const railViewportHeight = ref(0);
let railLockUntil = 0;

const railVisible = computed(() => canScroll.value && scrollerItems.value.length > 1);

function updateRailActive() {
  const vp = scroller.value?.viewportElement;
  const content = scroller.value?.contentElement;
  const list = scrollerItems.value;
  if (!vp || !content || list.length === 0) {
    railActiveId.value = "";
    return;
  }
  railViewportHeight.value = vp.clientHeight;
  if (performance.now() < railLockUntil) return;
  if (vp.scrollTop <= 56) {
    railActiveId.value = list[0].id;
    return;
  }
  if (vp.scrollHeight - vp.scrollTop - vp.clientHeight <= 56) {
    railActiveId.value = list[list.length - 1].id;
    return;
  }
  const vpRect = vp.getBoundingClientRect();
  const center = vpRect.top + vpRect.height / 2;
  const nodes = Array.from(content.querySelectorAll<HTMLElement>("[data-rail-item]"));
  if (nodes.length > 0) {
    let nearestId = list[0].id;
    let nearestDist = Number.POSITIVE_INFINITY;
    for (const node of nodes) {
      const id = node.getAttribute("data-message-id");
      if (!id) continue;
      const rect = node.getBoundingClientRect();
      const dist = Math.abs(rect.top + rect.height / 2 - center);
      if (dist < nearestDist) {
        nearestDist = dist;
        nearestId = id;
      }
    }
    railActiveId.value = nearestId;
    return;
  }
  const virtualNodes = Array.from(content.querySelectorAll<HTMLElement>("[data-virtual-id]"));
  let centerRowId = "";
  let nearestDist = Number.POSITIVE_INFINITY;
  for (const node of virtualNodes) {
    const id = node.getAttribute("data-virtual-id");
    if (!id) continue;
    const rect = node.getBoundingClientRect();
    const dist = Math.abs(rect.top + rect.height / 2 - center);
    if (dist < nearestDist) {
      nearestDist = dist;
      centerRowId = id;
    }
  }
  const centerRowIdx = centerRowId ? (scrollerItemIndexById.value.get(centerRowId) ?? -1) : -1;
  if (centerRowIdx >= 0) {
    let match = list[0];
    for (const entry of list) {
      if (entry.rowIndex <= centerRowIdx) match = entry;
      else break;
    }
    railActiveId.value = match.id;
  }
}

function updateScrollable() {
  const vp = scroller.value?.viewportElement;
  if (!vp) {
    canScroll.value = false;
    return;
  }
  railViewportHeight.value = vp.clientHeight;
  canScroll.value = vp.scrollHeight - vp.clientHeight > 40;
  updateRailActive();
}

watch(
  () => (paged.value ? transcriptState.value?.version : transcript.value?.version),
  () => {
    void nextTick(() => updateScrollable());
  },
);

function mentionsMe(run: Extract<SpaceItem, { kind: "bot_run" }>): boolean {
  const text = spaceBotAnswerText(run);
  if (!text) return false;
  return /(?:^|[\s，。！？、；：(（【])@(?:你|用户)(?=$|[\s，。！？、；：)）】])/.test(text);
}

function botAvatarOf(botId: string): string {
  if (botId === LEADER_BOT_ID) return space.value.leaderAvatar || "";
  return botById(botId)?.avatar || "";
}

const memberStatusById = computed(() => {
  const map = new Map<string, string>();
  for (const m of membersLive.value) map.set(spaceActorId(m), m.status);
  return map;
});

function memberStatusOf(actorId: string): string {
  return memberStatusById.value.get(actorId) ?? "idle";
}

function isRunStreaming(run: Extract<SpaceItem, { kind: "bot_run" }>): boolean {
  return !run.end;
}

type SpaceRenderBlock =
  | { kind: "process"; id: string; segments: Segment[]; isLast: boolean }
  | { kind: "text"; id: string; text: string; isLast: boolean }
  | { kind: "plan"; id: string; entries: Extract<Segment, { kind: "plan" }>["entries"] }
  | { kind: "permission"; id: string; seg: Extract<Segment, { kind: "permission" }> }
  | { kind: "dispatch"; id: string; dispatches: Extract<Segment, { kind: "dispatch" }>["dispatches"] }
  | { kind: "notice"; id: string; level: Extract<Segment, { kind: "notice" }>["level"]; text: string };

function renderBlocksOf(run: Extract<SpaceItem, { kind: "bot_run" }>): SpaceRenderBlock[] {
  const segs = run.segments;
  const blocks: SpaceRenderBlock[] = [];
  let buf: Segment[] = [];

  const flushBuf = (isLast: boolean) => {
    if (!buf.length) return;
    blocks.push({ kind: "process", id: `proc-${buf[0].id}`, segments: buf, isLast });
    buf = [];
  };

  for (let i = 0; i < segs.length; i++) {
    const seg = segs[i];
    if (seg.kind === "thought" || seg.kind === "tools") {
      buf.push(seg);
    } else if (seg.kind === "text") {
      const cleaned = cleanSegmentText(seg, isRunStreaming(run) && i === segs.length - 1);
      if (cleaned) {
        flushBuf(false);
        blocks.push({ kind: "text", id: seg.id, text: cleaned, isLast: i === segs.length - 1 });
      }
    } else if (seg.kind === "plan") {
      if (seg.entries.length > 0) {
        flushBuf(false);
        blocks.push({ kind: "plan", id: seg.id, entries: seg.entries });
      }
    } else if (seg.kind === "permission") {
      if (!seg.resolved) {
        flushBuf(false);
        blocks.push({ kind: "permission", id: seg.id, seg });
      }
    } else if (seg.kind === "dispatch") {
      if (seg.dispatches.length > 0) {
        flushBuf(false);
        blocks.push({ kind: "dispatch", id: seg.id, dispatches: seg.dispatches });
      }
    } else if (seg.kind === "notice") {
      flushBuf(false);
      blocks.push({ kind: "notice", id: seg.id, level: seg.level, text: seg.text });
    }
  }
  flushBuf(true);
  return blocks;
}

function pendingDispatchNamesOf(run: Extract<SpaceItem, { kind: "bot_run" }>): string[] | null {
  if (!isRunStreaming(run)) return null;
  if (run.segments.some((s) => s.kind === "dispatch" && s.dispatches.length > 0)) return null;
  for (let i = run.segments.length - 1; i >= 0; i--) {
    const seg = run.segments[i];
    if (seg.kind !== "text") continue;
    const rawTargets = extractPendingSpaceDispatch(seg.text);
    if (rawTargets === null) return null;
    const resolved: string[] = [];
    const seen = new Set<string>();
    for (const raw of rawTargets) {
      const match = mentionTargets.value.find(
        (t) => t.id === raw || t.name === raw || t.name.toLowerCase() === raw.toLowerCase(),
      );
      const display = match?.name || raw;
      if (display && !seen.has(display)) {
        seen.add(display);
        resolved.push(display);
      }
    }
    return resolved;
  }
  return null;
}

function hasRunVisibleOutput(run: Extract<SpaceItem, { kind: "bot_run" }>): boolean {
  return renderBlocksOf(run).length > 0 || pendingDispatchNamesOf(run) !== null;
}

const anyRunWaiting = computed(() =>
  items.value.some((it) => it.kind === "bot_run" && !it.end && !hasRunVisibleOutput(it)),
);
const waitingPhrase = useThinkingPhrase(anyRunWaiting);

function runDurationText(run: Extract<SpaceItem, { kind: "bot_run" }>): string {
  const d = run.end?.durationMs;
  if (!d || d < 1000) return "";
  const s = Math.round(d / 1000);
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`;
}

function cleanSegmentText(seg: Extract<Segment, { kind: "text" }>, streaming = false): string {
  return streaming ? stripStreamingSpaceDispatch(seg.text) : stripSpaceDispatchBlocks(seg.text);
}

function userActionItems(text: string): ActionItemType[] {
  return [
    {
      key: "copy",
      label: "复制消息",
      actionRender: () => h(ActionsCopy, { text }),
    },
  ];
}

function botActionItems(run: Extract<SpaceItem, { kind: "bot_run" }>): ActionItemType[] {
  const reply = spaceBotAnswerText(run);
  if (!reply) return [];
  return [
    {
      key: "copy",
      label: "复制回复",
      actionRender: () => h(ActionsCopy, { text: reply }),
    },
  ];
}

function dispatchRunState(runId?: string): SpaceDispatchRunState | undefined {
  if (!runId) return undefined;
  const run = botRunById.value.get(runId);
  if (!run) return "pending";
  if (!run.end) return "running";
  return run.end.stopReason === "end_turn" ? "done" : "failed";
}

function dispatchRunDuration(runId?: string): string {
  const run = dispatchWorkerRun(runId);
  return run ? runDurationText(run) : "";
}

// Stable MarkedConfig for Space prose @mentions (rebuilt only when roster names change).
const spaceMentionKey = computed(() =>
  proseMentionTargets.value
    .map((t) => t.name.trim())
    .filter(Boolean)
    .sort()
    .join("\u0000"),
);
const spaceMarkdownConfig = computed(() =>
  createSpaceMarkdownConfig(spaceMentionKey.value ? spaceMentionKey.value.split("\u0000") : []),
);

provide(spaceMarkdownKey, {
  resolveMention(name: string, runId?: string): SpaceMentionInfo | null {
    if (name === "你" || name === "用户") {
      return { kind: "you", name };
    }
    const target =
      proseMentionTargets.value.find((t) => t.name === name) ??
      proseMentionTargets.value.find((t) => t.name.toLowerCase() === name.toLowerCase());
    if (!target) return null;

    let task: string | undefined;
    let state: SpaceDispatchRunState | undefined;
    let replyRunId: string | undefined;

    if (runId) {
      const ownerRun = botRunById.value.get(runId);
      if (ownerRun) {
        for (let i = ownerRun.segments.length - 1; i >= 0; i--) {
          const seg = ownerRun.segments[i];
          if (seg.kind !== "dispatch") continue;
          const entry =
            seg.dispatches.find((d) => spaceActorId(d) === target.id) ??
            seg.dispatches.find((d) => d.botId === target.id);
          if (entry) {
            task = entry.task;
            state = dispatchRunState(entry.runId);
            replyRunId = entry.runId && (dispatchWorkerRun(entry.runId) || entryById.value.has(entry.runId)) ? entry.runId : undefined;
            break;
          }
        }
      }
    }

    if (!state) {
      const live = memberStatusOf(target.id);
      if (live === "running" || live === "connecting") state = "running";
    }

    return {
      kind: "member",
      name: target.name,
      botId: target.id,
      avatar: target.avatar || botAvatarOf(target.id),
      description: target.description,
      task,
      state,
      replyRunId,
    };
  },
  onSelectMention(info: SpaceMentionInfo) {
    if (info.replyRunId) {
      scrollToItemStart(info.replyRunId, true, true);
      return;
    }
    if (info.botId) {
      openSpaceBotInspect(info.botId);
    }
  },
});

const expandedWorkerQuotes = ref<Set<string>>(new Set());
const expandedTextBlocks = ref<Set<string>>(new Set());

function setTextBlockExpanded(key: string, expanded: boolean) {
  const next = new Set(expandedTextBlocks.value);
  if (expanded) next.add(key);
  else next.delete(key);
  expandedTextBlocks.value = next;
}

function toggleWorkerQuote(runId: string) {
  const next = new Set(expandedWorkerQuotes.value);
  if (next.has(runId)) next.delete(runId);
  else next.add(runId);
  expandedWorkerQuotes.value = next;
}

const dispatchTaskByRunId = computed(() => {
  const map = new Map<string, string>();
  for (const it of items.value) {
    if (it.kind !== "bot_run") continue;
    for (const seg of it.segments) {
      if (seg.kind !== "dispatch") continue;
      for (const d of seg.dispatches) {
        if (d.runId && d.task) map.set(d.runId, d.task);
      }
    }
  }
  return map;
});

function workerTaskOf(run: Extract<SpaceItem, { kind: "bot_run" }>): string {
  const full = dispatchTaskByRunId.value.get(run.id);
  if (full && full.length >= (run.task?.length ?? 0)) return full;
  return run.task ?? "";
}

function isLongTaskQuote(task: string): boolean {
  return task.length > 64 || task.includes("\n");
}

function quoteSenderName(run: Extract<SpaceItem, { kind: "bot_run" }>): string {
  if (run.dispatchedBy) return run.dispatchedBy;
  if (run.source === "handoff") return "空间成员";
  return leadMember.value?.botName || "超管";
}

const dispatchOriginByRunId = computed(() => {
  const map = new Map<string, string>();
  const lastRunByBotName = new Map<string, string>();
  for (const it of items.value) {
    if (it.kind !== "bot_run") continue;
    if (!map.has(it.id) && it.dispatchedBy) {
      const fallback = lastRunByBotName.get(it.dispatchedBy);
      if (fallback) map.set(it.id, fallback);
    }
    for (const seg of it.segments) {
      if (seg.kind !== "dispatch") continue;
      for (const d of seg.dispatches) {
        if (d.runId) map.set(d.runId, it.id);
      }
    }
    lastRunByBotName.set(spaceActorName(it), it.id);
  }
  return map;
});

function dispatchOriginRunId(run: Extract<SpaceItem, { kind: "bot_run" }>): string {
  return dispatchOriginByRunId.value.get(run.id) ?? "";
}

// ---- Slack-style rows, date dividers & compact grouping --------------------



function itemTimestamp(it: SpaceItem): number {
  return it.kind === "bot_run" ? it.startedAt : it.t;
}

function dayKey(t?: number): string {
  if (!t) return "";
  const d = new Date(t);
  return `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`;
}

function dayLabel(t?: number): string {
  if (!t) return "";
  const d = new Date(t);
  const now = new Date();
  const startToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const startTarget = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const diffDays = Math.round((startToday - startTarget) / 86_400_000);
  if (diffDays === 0) return "今天";
  if (diffDays === 1) return "昨天";
  const sameYear = d.getFullYear() === now.getFullYear();
  return sameYear
    ? `${d.getMonth() + 1}月${d.getDate()}日`
    : `${d.getFullYear()}年${d.getMonth() + 1}月${d.getDate()}日`;
}

function showDateDivider(idx: number): boolean {
  const cur = renderEntries.value[idx];
  if (!cur) return false;
  const curKey = dayKey(cur.summary.t || itemTimestampForSummary(cur.summary));
  if (!curKey) return false;
  if (idx === 0) return true;
  const prev = renderEntries.value[idx - 1];
  return curKey !== dayKey(prev.summary.t || itemTimestampForSummary(prev.summary));
}

function itemTimestampForSummary(summary: SpaceIndexItem): number {
  return summary.t || summary.seqStart;
}



function timeOnlyText(t?: number): string {
  if (!t) return "";
  const d = new Date(t);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

function toolCallCount(run: Extract<SpaceItem, { kind: "bot_run" }>): number {
  return run.segments.reduce((n, s) => (s.kind === "tools" ? n + s.calls.length : n), 0);
}



function dispatchWorkerRun(runId?: string): Extract<SpaceItem, { kind: "bot_run" }> | null {
  if (!runId) return null;
  return botRunById.value.get(runId) ?? null;
}

interface MentionPart {
  text: string;
  botName?: string;
  botId?: string;
}

function splitMentionParts(text: string, mentions?: SpaceMention[]): MentionPart[] {
  if (!text) return [];
  const names = (mentions ?? [])
    .filter((m) => m.botName)
    .map((m) => ({ botId: spaceActorId(m), name: m.botName }))
    .sort((a, b) => b.name.length - a.name.length);
  if (names.length === 0) return [{ text }];
  const out: MentionPart[] = [];
  let buf = "";
  let rest = text;
  while (rest) {
    let hit: { botId: string; name: string } | null = null;
    for (const n of names) {
      if (rest.startsWith("@" + n.name)) {
        hit = n;
        break;
      }
    }
    if (hit) {
      if (buf) {
        out.push({ text: buf });
        buf = "";
      }
      out.push({ text: "@" + hit.name, botName: hit.name, botId: hit.botId });
      rest = rest.slice(hit.name.length + 1);
    } else {
      buf += rest[0];
      rest = rest.slice(1);
    }
  }
  if (buf) out.push({ text: buf });
  return out;
}

const folderOpen = ref(false);

const shortSpaceCwd = computed(() => {
  const p = space.value.cwd?.trim() || "";
  if (!p) return "";
  const norm = p.replace(/\\/g, "/").replace(/\/+$/, "");
  return norm.split("/").filter(Boolean).pop() || p;
});

async function onPickSpaceCwd(picked: string) {
  const next = picked.trim();
  if (next === (space.value.cwd ?? "").trim()) return;
  try {
    await setSpaceCwd(space.value.id, next);
    message.success(next ? "工作目录已更新" : "已恢复使用会话独立工作区");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function revealSpaceCwd() {
  const p = space.value.cwd?.trim() || session.value?.workspaceDir?.trim() || space.value.workspaceDir?.trim() || "";
  if (!p) return;
  try {
    await api.reveal(p);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

const cwdMenu = computed(() => ({
  items: [
    {
      key: "change",
      label: "更换工作目录…",
      icon: h(FolderOpenOutlined),
    },
    ...(inApp
      ? [
          {
            key: "reveal",
            label: "在文件夹中显示",
            icon: h(Icon, { icon: "lucide:external-link", width: 13, height: 13 }),
          },
        ]
      : []),
    { type: "divider" as const },
    {
      key: "clear",
      label: "解除绑定（恢复独立工作区）",
      icon: h(Icon, { icon: "lucide:unlink", width: 13, height: 13 }),
    },
  ],
  onClick: ({ key }: { key: string }) => {
    if (key === "change") folderOpen.value = true;
    if (key === "reveal") void revealSpaceCwd();
    if (key === "clear") void onPickSpaceCwd("");
  },
}));

const moreMenu = computed(() => ({
  items: [
    {
      key: "settings",
      label: "空间设定",
      icon: h(SettingOutlined),
    },
    {
      key: "diagnostics",
      label: "复制诊断信息",
      icon: h(WarningOutlined),
    },
    {
      key: "pin",
      label: space.value.pinned ? "取消置顶" : "置顶空间",
      icon: space.value.pinned ? h(PushpinFilled) : h(PushpinOutlined),
    },
    {
      key: "archive",
      label: space.value.archived ? "取消归档" : "归档空间",
      icon: h(Icon, { icon: space.value.archived ? "lucide:archive-arrow-up" : "lucide:archive-arrow-down", width: 13, height: 13 }),
    },
    { type: "divider" as const },
    {
      key: "delete",
      label: "删除协作空间",
      danger: true,
      icon: h(DeleteOutlined),
    },
  ],
  onClick: ({ key }: { key: string }) => {
    if (key === "settings") openSpaceDialog(space.value.id);
    if (key === "diagnostics") void copyDiagnostics();
    if (key === "pin") void pinSpace(space.value.id, !space.value.pinned);
    if (key === "archive") {
      const nextArchived = !space.value.archived;
      void archiveSpace(space.value.id, nextArchived).then(() => {
        if (nextArchived) void selectSpace(null, false);
        message.success(nextArchived ? "已归档" : "已恢复");
      });
    }
    if (key === "delete") deleteOpen.value = true;
  },
}));

async function copyDiagnostics() {
  const lines: string[] = [];
  const hm = (t?: number) => (t ? new Date(t).toLocaleTimeString("zh-CN", { hour12: false }) : "-");
  lines.push(`# 协作空间诊断 ${new Date().toLocaleString("zh-CN", { hour12: false })}`);
  lines.push(`空间: ${space.value.name} (${space.value.id})`);
  if (session.value) {
    lines.push(`会话: ${session.value.name} (${session.value.id})`);
  }
  lines.push(`Leader模式: ${space.value.leaderMode || "bot"} · Lead: ${leadMember.value?.botName ?? "-"}`);
  const effectiveWorkDir = space.value.cwd || session.value?.workspaceDir || space.value.workspaceDir || space.value.dir || "-";
  lines.push(`工作目录: ${effectiveWorkDir}${space.value.cwd ? " (已绑定工作目录)" : " (会话独立工作区)"}`);
  if (session.value?.dir) {
    lines.push(`会话目录: ${session.value.dir}`);
  }
  lines.push(`空间资料目录: ${space.value.dir || "-"}`);
  lines.push("");
  lines.push("## 成员实时状态");
  for (const m of membersLive.value) {
    lines.push(
      `- @${spaceActorName(m)} (${spaceActorId(m)}) agent=${m.agentId} status=${m.status}` +
        `${m.pending ? ` pending=${m.pending}` : ""}` +
        `${m.queued ? ` queued=${m.queued}` : ""}` +
        `${m.activeRunId ? ` activeRun=${m.activeRunId}` : ""}` +
        `${m.error ? ` error="${m.error}"` : ""}`,
    );
  }
  lines.push("");
  lines.push("## 未结束的 run");
  const open = items.value.filter((it): it is Extract<SpaceItem, { kind: "bot_run" }> => it.kind === "bot_run" && !it.end);
  if (open.length === 0) lines.push("- （无）");
  for (const r of open) {
    lines.push(`- ${spaceActorName(r)} run=${r.id} src=${r.source ?? "-"} 开始=${hm(r.startedAt)} 工具=${toolCallCount(r)}步`);
  }
  lines.push("");
  lines.push("## 最近消息轨迹（新→旧）");
  for (const it of [...items.value].reverse().slice(0, 30)) {
    if (it.kind === "user") {
      lines.push(`[${hm(it.t)}] 用户: ${userText(it.blocks).slice(0, 100)}`);
    } else if (it.kind === "bot_run") {
      const end = it.end
        ? `end=${it.end.stopReason}${it.end.error ? `(${it.end.error.slice(0, 80)})` : ""} @${hm(it.end.t)}`
        : "end=（未结束）";
      lines.push(`[${hm(it.startedAt)}] ${spaceActorName(it)}: ${end} · 回复=${spaceBotAnswerText(it).length}字 · 工具=${toolCallCount(it)}步`);
    } else {
      lines.push(`[${hm(it.t)}] 通知(${it.level}): ${it.text.slice(0, 120)}`);
    }
  }
  try {
    await navigator.clipboard.writeText(lines.join("\n"));
    message.success("已复制空间诊断信息，可直接发给 Agent 分析");
  } catch {
    message.error("复制失败");
  }
}

async function confirmDelete() {
  deleteOpen.value = false;
  try {
    await deleteSpace(space.value.id);
    message.success("已删除协作空间");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}
</script>

<template>
  <div class="flex h-full min-h-0 min-w-0 w-full">
    <div class="flex-1 min-w-0 flex flex-col h-full min-h-0 relative">
      <!-- Slack-style Channel Top Bar -->
      <header class="xc-chat-topbar flex-none h-titlebar flex items-center gap-2 pl-[16px] pr-3 bg-sidebar glass border-0 border-b border-solid border-line relative z-12">
        <div class="flex items-center gap-2 min-w-0 flex-1 overflow-hidden drag" :class="{ 'pl-[66px]': hasTrafficLights && store.sidebarCollapsed }">
          <Tooltip v-if="store.sidebarCollapsed" :title="`展开侧栏 (${isMac ? '⌘' : 'Ctrl'} B)`" :mouse-enter-delay="0.4">
            <button class="icon-btn text-[14px] no-drag" @click="store.sidebarCollapsed = false">
              <MenuUnfoldOutlined />
            </button>
          </Tooltip>

          <div class="flex items-center gap-1.5 min-w-0 flex-1 overflow-hidden">
            <!-- # Channel Name -->
            <button
              type="button"
              class="inline-flex items-center gap-1 h-[28px] px-1.5 -ml-1.5 rounded-[7px] border-0 bg-transparent text-ink text-[14px] font-semibold tracking-[-0.018em] cursor-pointer transition-colors hover:bg-hover max-w-[200px] min-w-0 flex-[0_1_auto] no-drag"
              title="点击查看空间设定"
              @click="openSpaceDialog(space.id)"
            >
              <Icon icon="lucide:hash" :width="14.5" :height="14.5" class="text-ink-3 flex-none" />
              <span class="truncate">{{ space.name }}</span>
            </button>

            <!-- Bound Project Working Directory Chip -->
            <Dropdown v-if="space.cwd" :menu="cwdMenu" :trigger="['click']" placement="bottomLeft">
              <Tooltip :title="`绑定工作目录：${space.cwd}`" :mouse-enter-delay="0.4">
                <button
                  type="button"
                  class="xc-cwd-chip inline-flex items-center gap-[5px] h-[22px] px-[7px] rounded-[6px] border-0 bg-transparent text-[11px] text-ink-3 max-w-[200px] min-w-0 flex-[0_1_auto] cursor-pointer font-mono transition-colors duration-140 hover:bg-hover hover:text-ink-2 no-drag"
                >
                  <FolderOpenOutlined class="flex-none" />
                  <span class="xc-cwd-text truncate">{{ shortSpaceCwd }}</span>
                </button>
              </Tooltip>
            </Dropdown>
            <Tooltip v-else title="当前使用空间独立工作区，点击绑定本地工作目录" :mouse-enter-delay="0.4">
              <button
                type="button"
                class="inline-flex items-center gap-[4px] h-[22px] px-[7px] rounded-[6px] border border-dashed border-line bg-transparent text-[11px] text-ink-3 flex-none cursor-pointer transition-colors duration-140 hover:bg-hover hover:border-line-strong hover:text-ink-2 no-drag"
                @click="folderOpen = true"
              >
                <FolderOpenOutlined class="text-[11px] flex-none" />
                <span>绑定目录</span>
              </button>
            </Tooltip>

            <!-- Dispatch Approval Mode Badge -->
            <Tooltip
              v-if="space.approveDispatch"
              title="已开启「派发前需我确认」：超管派发任务前会暂停等你批准（点击前往设置）"
              :mouse-enter-delay="0.35"
            >
              <button
                type="button"
                class="inline-flex items-center gap-[4px] h-[22px] px-[7px] rounded-[6px] border border-solid border-warn/35 bg-warn-soft text-[11px] fw-540 text-warn flex-none cursor-pointer transition-colors hover:opacity-85 no-drag"
                @click="openSpaceDialog(space.id)"
              >
                <Icon icon="lucide:shield-check" :width="11.5" :height="11.5" class="flex-none" />
                <span>派发审批</span>
              </button>
            </Tooltip>

            <!-- Topic Description -->
            <span
              v-if="space.description"
              class="hidden lg:inline text-[11.5px] text-ink-3 truncate ml-1 min-w-0 flex-1"
              :title="space.description"
            >
              {{ space.description }}
            </span>


          </div>
        </div>

        <!-- Right Controls: First-class Board/Split/Chat Switcher + Workspace Panel Toggle + More -->
        <div class="flex items-center gap-[4px] flex-none no-drag">
          <div
            class="inline-flex items-center p-[2px] rounded-[8px] bg-surface-2 border border-solid border-line mr-1"
            role="tablist"
            aria-label="协作空间视图切换"
          >
            <Tooltip title="任务板视图（BOARD.md 一等工作台）" :mouse-enter-delay="0.35">
              <button
                type="button"
                role="tab"
                :aria-selected="effectiveSpaceLayout === 'board'"
                class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 text-[11.5px] fw-540 cursor-pointer transition-all"
                :class="effectiveSpaceLayout === 'board' ? 'bg-surface-strong text-ink shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
                @click="setSpaceLayoutMode('board')"
              >
                <Icon icon="lucide:clipboard-list" :width="12" :height="12" />
                <span>任务板</span>
                <span
                  v-if="boardSummary && boardSummary.needsHuman > 0"
                  class="px-1 min-w-[15px] h-[15px] rounded-full bg-warn-soft text-warn text-[10px] font-mono fw-600 inline-flex items-center justify-center"
                >
                  {{ boardSummary.needsHuman }}
                </span>
              </button>
            </Tooltip>
            <Tooltip v-if="canSplitLayout" title="分屏视图（左侧任务板 · 右侧群聊）" :mouse-enter-delay="0.35">
              <button
                type="button"
                role="tab"
                :aria-selected="effectiveSpaceLayout === 'split'"
                class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 text-[11.5px] fw-540 cursor-pointer transition-all"
                :class="effectiveSpaceLayout === 'split' ? 'bg-surface-strong text-ink shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
                @click="setSpaceLayoutMode('split')"
              >
                <Icon icon="lucide:columns-2" :width="12" :height="12" />
                <span>分屏</span>
              </button>
            </Tooltip>
            <Tooltip title="纯群聊过程流" :mouse-enter-delay="0.35">
              <button
                type="button"
                role="tab"
                :aria-selected="effectiveSpaceLayout === 'chat'"
                class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 text-[11.5px] fw-540 cursor-pointer transition-all"
                :class="effectiveSpaceLayout === 'chat' ? 'bg-surface-strong text-ink shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
                @click="setSpaceLayoutMode('chat')"
              >
                <Icon icon="lucide:message-square" :width="12" :height="12" />
                <span>群聊</span>
                <span
                  v-if="pendingPerms.length + pendingDispatchTotal > 0"
                  class="w-[6px] h-[6px] rounded-full bg-warn"
                />
              </button>
            </Tooltip>
          </div>

          <Tooltip :title="`成员、文件与终端面板 (${isMac ? '⌘' : 'Ctrl'} J)`" :mouse-enter-delay="0.35">
            <button
              class="icon-btn text-[14px]"
              :class="{ 'text-ink': store.workspaceOpen }"
              aria-label="切换工作区面板"
              @click="store.workspaceOpen = !store.workspaceOpen"
            >
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[15px] h-[15px] block">
                <rect width="18" height="18" x="3" y="3" rx="2" />
                <path d="M15 3v18" />
              </svg>
            </button>
          </Tooltip>

          <Dropdown :menu="moreMenu" :trigger="['click']" placement="bottomRight">
            <button class="icon-btn text-[14px]"><MoreOutlined /></button>
          </Dropdown>
          <WindowControls />
        </div>
      </header>

      <!-- Member Status Strip (scrollable with edge fades & wheel support) -->
      <div
        v-if="membersLive.length > 0"
        class="group/strip flex-none relative border-0 border-b border-solid border-line bg-sidebar/45 min-w-0 z-11"
      >
        <div
          ref="memberStripRef"
          class="xc-member-strip flex items-center gap-0.5 px-3 py-1.5 overflow-x-auto overflow-y-hidden scroll-smooth min-w-0"
          :class="{
            'xc-member-strip-fade-both': memberStripCanLeft && memberStripCanRight,
            'xc-member-strip-fade-l': memberStripCanLeft && !memberStripCanRight,
            'xc-member-strip-fade-r': !memberStripCanLeft && memberStripCanRight,
          }"
          @scroll="updateMemberStripScroll"
          @wheel="onMemberStripWheel"
        >
          <Tooltip
            v-for="m in membersLive"
            :key="spaceActorId(m)"
            :title="`${actorLabel(m)}${m.isLead ? '（超管）' : ''}${m.agentName || m.agentId ? ` · ${m.agentName || m.agentId}` : ''}`"
            :mouse-enter-delay="0.3"
          >
            <button
              type="button"
              class="inline-flex items-center gap-1.5 h-[28px] pl-[4px] pr-2 rounded-[8px] border border-solid border-transparent bg-transparent whitespace-nowrap flex-none cursor-pointer transition-colors hover:bg-hover hover:border-line"
              @click="onMemberStripClick(m)"
            >
              <span class="relative inline-flex flex-none">
                <BotAvatar
                  :avatar="botAvatarOf(m.botId)"
                  :name="m.botName"
                  :size="20"
                  :state="memberStripStatus(m).running ? 'working' : m.status === 'error' ? 'sad' : 'idle'"
                  :animated="memberStripStatus(m).running"
                  :halo="false"
                />
                <span v-if="memberStripStatus(m).running" class="xc-live-dot xc-live-dot-sm" aria-label="执行中" />
              </span>
              <span class="text-[12px]" :class="memberStripStatus(m).running ? 'text-ink fw-540' : 'text-ink-2'">{{ actorLabel(m) }}</span>
              <span
                class="text-[11px] font-mono"
                :class="
                  memberStripStatus(m).tone === 'ok'
                    ? 'text-ok'
                    : memberStripStatus(m).tone === 'warn'
                      ? 'text-warn'
                      : memberStripStatus(m).tone === 'err'
                        ? 'text-err'
                        : 'text-ink-3'
                "
              >{{ memberStripStatus(m).text }}</span>
            </button>
          </Tooltip>
        </div>

        <button
          v-if="memberStripCanLeft"
          type="button"
          class="absolute left-1 top-1/2 -translate-y-1/2 z-2 w-[22px] h-[22px] p-0 rounded-full border border-solid border-line-strong bg-surface-strong/95 glass-sm shadow-card text-ink-2 inline-grid place-items-center cursor-pointer opacity-0 transition-all duration-140 group-hover/strip:opacity-100 hover:bg-surface-strong hover:text-ink"
          aria-label="向左滚动成员栏"
          @click="scrollMemberStrip(-1)"
        >
          <Icon icon="lucide:chevron-left" :width="13" :height="13" />
        </button>
        <button
          v-if="memberStripCanRight"
          type="button"
          class="absolute right-1 top-1/2 -translate-y-1/2 z-2 w-[22px] h-[22px] p-0 rounded-full border border-solid border-line-strong bg-surface-strong/95 glass-sm shadow-card text-ink-2 inline-grid place-items-center cursor-pointer opacity-0 transition-all duration-140 group-hover/strip:opacity-100 hover:bg-surface-strong hover:text-ink"
          aria-label="向右滚动成员栏"
          @click="scrollMemberStrip(1)"
        >
          <Icon icon="lucide:chevron-right" :width="13" :height="13" />
        </button>
      </div>

      <!-- Compact Board Status Strip when Chat-Only Mode is active -->
      <div
        v-if="!showBoardPane && boardSummary && (boardSummary.totalTasks > 0 || boardSummary.needsHuman > 0 || boardSummary.totalAcceptance > 0)"
        class="flex-none flex items-center justify-between gap-2 px-3.5 py-1.5 border-0 border-b border-solid border-line bg-surface-2/60 text-[11.5px] z-10"
      >
        <div class="flex items-center gap-2 min-w-0 overflow-x-auto">
          <span class="inline-flex items-center gap-1 text-ink fw-560 flex-none">
            <Icon icon="lucide:clipboard-list" :width="12.5" :height="12.5" />
            <span>BOARD.md</span>
          </span>
          <span v-if="boardSummary.pendingDecisions > 0" class="px-1.5 py-[1px] rounded-[5px] bg-warn-soft text-warn fw-540 font-mono flex-none">
            待审批 {{ boardSummary.pendingDecisions }}
          </span>
          <span v-if="boardSummary.openIssues > 0" class="px-1.5 py-[1px] rounded-[5px] bg-err-soft text-err fw-540 font-mono flex-none">
            未解决问题 {{ boardSummary.openIssues }}
          </span>
          <span class="text-ink-2 font-mono flex-none">
            任务 {{ boardSummary.doneTasks }}/{{ boardSummary.totalTasks }}
          </span>
          <span v-if="boardSummary.totalAcceptance > 0" class="text-ink-2 font-mono flex-none">
            验收 {{ boardSummary.doneAcceptance }}/{{ boardSummary.totalAcceptance }}
          </span>
        </div>
        <button
          type="button"
          class="h-[22px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink text-[11px] fw-540 cursor-pointer hover:bg-hover flex-none"
          @click="setSpaceLayoutMode(canSplitLayout ? 'split' : 'board')"
        >
          打开任务板
        </button>
      </div>

      <!-- Main Body: First-Class Session Board + Secondary Group Chat -->
      <div ref="spaceContainerRef" class="flex-1 min-h-0 min-w-0 flex relative overflow-hidden">
        <!-- First-Class Session Board Pane (BOARD.md) -->
        <div
          v-if="showBoardPane"
          class="min-h-0 min-w-0 flex flex-col"
          :class="showChatPane ? 'flex-none' : 'flex-1'"
          :style="showChatPane ? { width: `${boardSplitRatio}%` } : undefined"
        >
          <SpaceBoardPanel
            :space-id="space.id"
            :session-id="sessionId"
            :board="sessionBoard"
            :members="membersLive"
            :bot-avatar-of="botAvatarOf"
            :on-sync-to-chat="onBoardSyncToChat"
            @open-chat="setSpaceLayoutMode(canSplitLayout ? 'split' : 'chat')"
          />
        </div>

        <!-- Resizable Split Divider -->
        <div
          v-if="showBoardPane && showChatPane"
          class="w-[5px] -mx-[2px] flex-none relative z-10 cursor-col-resize group/split select-none"
          title="拖拽调整任务板与群聊宽度"
          @pointerdown="onBoardSplitPointerDown"
        >
          <div
            class="absolute inset-y-0 left-1/2 -translate-x-1/2 w-[1px] transition-all"
            :class="draggingBoardSplit ? 'w-[2px] bg-ink/45' : 'bg-line group-hover/split:w-[2px] group-hover/split:bg-ink/30'"
          />
        </div>

        <!-- Secondary Group Chat Pane (Feed + Composer) -->
        <div v-if="showChatPane" class="flex-1 min-h-0 min-w-0 relative flex flex-col">
          <!-- Slack-style Channel Feed -->
          <div class="flex-1 min-h-0 relative flex flex-col">
        <div
          v-if="loadingHistory"
          class="absolute inset-0 z-5 flex items-center justify-center px-5 pointer-events-none"
        >
          <div
            v-if="historyLoadingVisible"
            class="flex flex-col items-center gap-3 -mt-6 px-6 py-5 rounded-[16px] bg-surface glass-sm border border-solid border-line shadow-card animate-xc-bubble-in"
          >
            <BotAvatar
              v-if="leadMember"
              :avatar="botAvatarOf(leadMember.botId)"
              :name="leadMember.botName"
              :size="48"
              :halo="false"
              state="loading"
              animated
              interactive
            />
            <div
              v-else
              class="relative w-12 h-12 rounded-[14px] bg-modal border border-solid border-line-strong grid place-items-center text-ink overflow-hidden"
            >
              <Icon icon="lucide:atom" :width="22" :height="22" />
              <span
                class="absolute -inset-[4px] rounded-[16px] border border-solid border-line-strong opacity-60 animate-[xc-pulse_1.6s_ease-in-out_infinite]"
                aria-hidden="true"
              />
            </div>
            <div class="flex flex-col items-center gap-1 text-center">
              <div class="flex items-center gap-2 text-[13.5px] fw-560 text-ink tracking-[-0.01em]">
                <span class="shimmer-text">正在载入会话</span>
              </div>
              <span v-if="space.name" class="text-[11.5px] text-ink-3 max-w-[260px] truncate">{{ space.name }}</span>
            </div>
          </div>
        </div>

        <!-- Clean Centered Empty State -->
        <div
          v-else-if="scrollerItemIds.length === 0"
          class="absolute inset-0 z-5 flex items-center justify-center px-6 pointer-events-none"
        >
          <div class="max-w-[420px] w-full flex flex-col items-center text-center gap-3.5 -mt-8 animate-xc-bubble-in pointer-events-auto">
            <SpaceAvatarStack
              :avatars="emptyStateAvatars"
              :size="68"
              state="happy"
              animated
              interactive
              class="shadow-card"
            />

            <div class="flex flex-col items-center gap-1">
              <h2 class="m-0 text-[16px] font-semibold tracking-[-0.02em] text-ink">{{ space.name }}</h2>
              <p class="m-0 text-[12px] text-ink-3 max-w-[340px] truncate">
                {{ space.description || "输入内容开始协作" }}
              </p>
            </div>
          </div>
        </div>

        <SpaceTranscriptScroller
          ref="scroller"
          :key="`${space.id}:${sessionId}`"
          :item-ids="scrollerItemIds"
          :estimates="scrollerEstimates"
          :follow="following"
          :rail-visible="railVisible"
          :cache-key="`${space.id}:${sessionId}`"
          class="flex-1 min-h-0"
          @pointerdown.capture="onScrollerPointerDown"
          @keydown.capture="onScrollerKeyDown"
          @update:follow="onFollowUpdate"
          @scroll="updateScrollable"
          @load-older="loadSpaceOlder(space.id, sessionId)"
          @visible-items="ensureVisibleItems"
        >
          <template #before>
            <div v-if="transcriptState?.hasMore" class="flex justify-center py-2">
              <button
                type="button"
                class="h-7 px-3 rounded-full border border-solid border-line bg-surface text-[11.5px] text-ink-2 cursor-pointer disabled:opacity-50"
                :disabled="transcriptState.loadingOlder"
                @click="loadSpaceOlder(space.id, sessionId)"
              >
                {{ transcriptState.loadingOlder ? "正在加载更早的消息…" : "加载更早的消息" }}
              </button>
            </div>
            <div v-if="transcriptState?.error" class="px-3 py-1 text-center text-[11.5px] text-err">{{ transcriptState.error }}</div>
          </template>
          <template #default="{ item: itemId, index: idx }">
            <template v-for="entry in (entryById.get(itemId) ? [entryById.get(itemId)!] : [])" :key="entry.summary.itemId">
            <div v-if="!entry.item" class="py-2" aria-busy="true">
              <div v-if="entry.summary.kind === 'notice'" class="flex justify-center my-1.5 px-3">
                <span class="xc-skel-bar h-[24px] w-[180px] rounded-full" />
              </div>
              <div v-else-if="entry.summary.kind === 'user'" class="flex items-start justify-end gap-2.5 pt-2 pb-1">
                <div class="w-[min(340px,68%)] rounded-[16px] rounded-tr-[6px] bg-surface/80 border border-solid border-line px-4 py-3 flex flex-col gap-2">
                  <span class="xc-skel-bar h-[13px] w-[88%] rounded-[6px]" />
                  <span class="xc-skel-bar h-[13px] w-[54%] rounded-[6px]" />
                </div>
                <div class="mt-[5px] w-8 h-8 rounded-full inline-flex items-center justify-center overflow-hidden flex-none bg-surface border border-solid border-line text-ink-3 opacity-70">
                  <img v-if="store.userAvatar" :src="store.userAvatar" alt="我" class="w-full h-full object-cover block" />
                  <Icon v-else icon="lucide:user" :width="15" :height="15" />
                </div>
              </div>
              <div v-else class="flex items-start gap-2.5 pt-2 pb-1">
                <div class="w-8 h-8 flex-none opacity-75">
                  <BotAvatar
                    v-if="entry.summary.botId"
                    :avatar="botAvatarOf(entry.summary.botId)"
                    :name="entry.summary.botName || ''"
                    :size="32"
                    :halo="false"
                  />
                  <span v-else class="xc-skel-bar block w-8 h-8 rounded-[10px]" />
                </div>
                <div class="flex-1 min-w-0 max-w-[680px] flex flex-col gap-2.5">
                  <div class="flex items-center gap-2 h-8">
                    <span v-if="entry.summary.botName" class="text-[12.5px] fw-560 text-ink-3">{{ actorLabel(entry.summary) }}</span>
                    <span v-else class="xc-skel-bar h-[13px] w-[76px] rounded-[5px]" />
                    <span v-if="entry.summary.t" class="text-[11px] font-mono text-ink-3/70">{{ timeOnlyText(entry.summary.t) }}</span>
                  </div>
                  <div class="flex flex-col gap-2">
                    <span class="xc-skel-bar h-[13px] w-[84%] rounded-[6px]" />
                    <span class="xc-skel-bar h-[13px] w-[94%] rounded-[6px]" />
                    <span class="xc-skel-bar h-[13px] w-[58%] rounded-[6px]" />
                  </div>
                </div>
              </div>
            </div>
            <template v-else>
            <template v-for="item in [entry.item]" :key="item.id">
            <!-- Slack Date Divider -->
            <div
              v-if="showDateDivider(idx)"
                class="flex items-center gap-3 my-3 px-2 select-none"
              >
                <div class="flex-1 h-[1px] bg-line" />
                <span class="px-3 py-[2px] rounded-full border border-solid border-line bg-surface/90 text-[11px] fw-560 text-ink-2 shadow-card">
                  {{ dayLabel(itemTimestamp(item)) }}
                </span>
                <div class="flex-1 h-[1px] bg-line" />
              </div>

              <!-- System Notice -->
              <div
                v-if="item.kind === 'notice'"
                class="flex justify-center my-1.5 px-3"
              >
                <span
                  class="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-[11.5px] border border-solid"
                  :class="
                    item.level === 'error'
                      ? 'bg-err-soft text-err border-err/25'
                      : item.level === 'warn'
                        ? 'bg-warn-soft text-warn border-warn/25'
                        : 'bg-hover text-ink-3 border-line'
                  "
                >
                  {{ item.text }}
                </span>
              </div>

              <!-- Right-Aligned User Message Bubble (@antdv-next/x Bubble) -->
              <div
                v-else-if="item.kind === 'user'"
                :data-message-id="item.id"
                data-rail-item
                class="mine group/msg pt-2 pb-1"
              >
                <Bubble
                  placement="end"
                  variant="filled"
                  shape="corner"
                  class="xc-user-bubble w-full"
                  :content="userText(item.blocks) || ' '"
                >
                  <template #avatar>
                    <div class="mt-[5px] w-8 h-8 rounded-full inline-flex items-center justify-center overflow-hidden flex-none bg-surface glass-sm border border-solid border-line-strong shadow-card text-ink-2">
                      <img v-if="store.userAvatar" :src="store.userAvatar" alt="我" class="w-full h-full object-cover block" />
                      <Icon v-else icon="lucide:user" :width="15" :height="15" />
                    </div>
                  </template>

                  <template #content>
                    <div class="flex flex-col gap-2">
                      <div
                        v-if="item.blocks.some((b) => b.type === 'image')"
                        class="xc-turn-imgs flex gap-[6px] flex-wrap justify-start"
                      >
                        <Image
                          v-for="(img, imgIdx) in item.blocks.filter((b): b is Extract<Block, { type: 'image' }> => b.type === 'image')"
                          :key="imgIdx"
                          :src="imageSrc(img)"
                          alt="附件图片"
                        />
                      </div>
                      <div
                        v-if="item.blocks.some((b) => b.type === 'resource_link')"
                        class="flex gap-[6px] flex-wrap justify-start"
                      >
                        <FileCard
                          v-for="(l, linkIdx) in item.blocks.filter((b): b is Extract<Block, { type: 'resource_link' }> => b.type === 'resource_link')"
                          :key="linkIdx"
                          :name="l.name"
                          :byte="l.size"
                          size="small"
                          class="max-w-[240px]"
                        />
                      </div>
                      <div v-if="userText(item.blocks)" class="user-text whitespace-pre-wrap break-words">
                        <template v-for="(part, pi) in splitMentionParts(userText(item.blocks), item.mentions)" :key="pi">
                          <button
                            v-if="part.botName"
                            type="button"
                            class="xc-mention-pill inline-flex items-center px-1.5 py-[1px] mx-[1px] rounded-[5px] border-0 text-[13px] fw-580 cursor-pointer align-baseline"
                            @click="insertMentionName(part.botName)"
                          >@{{ part.botName }}</button>
                          <template v-else>{{ part.text }}</template>
                        </template>
                      </div>
                    </div>
                  </template>

                  <template v-if="userText(item.blocks)" #footer>
                    <div class="flex items-center justify-end gap-1.5 h-[26px] opacity-0 group-hover/msg:opacity-100">
                      <span class="text-[11px] font-mono text-ink-3">{{ timeOnlyText(item.t) }}</span>
                      <Actions :items="userActionItems(userText(item.blocks))" variant="borderless" class="xc-actions" />
                    </div>
                  </template>
                </Bubble>
              </div>

              <!-- Left-Aligned Bot Message Bubble (@antdv-next/x Bubble) -->
              <div
                v-else-if="item.kind === 'bot_run'"
                :data-message-id="item.id"
                class="group/msg min-w-0 pt-2 pb-1"
              >
                <Bubble
                  placement="start"
                  variant="borderless"
                  class="xc-agent-bubble w-full"
                  :content="spaceBotAnswerText(item) || ' '"
                >
                  <template #avatar>
                    <div class="relative w-8 h-8 flex-none">
                      <BotAvatar
                        :avatar="botAvatarOf(item.botId)"
                        :name="item.botName"
                        :size="32"
                        :state="
                          isRunStreaming(item)
                            ? 'working'
                            : item.end?.stopReason === 'error'
                              ? 'sad'
                              : 'idle'
                        "
                        :animated="isRunStreaming(item)"
                        :halo="false"
                        interactive
                      />
                      <span
                        v-if="item.isLead"
                        class="absolute -top-1 -left-1 z-10 w-[14px] h-[14px] rounded-full bg-modal border border-solid border-warn/60 grid place-items-center text-warn shadow-card"
                        title="空间超管"
                      >
                        <Icon icon="lucide:crown" :width="8" :height="8" />
                      </span>
                      <span
                        v-if="isRunStreaming(item)"
                        class="xc-live-dot"
                        aria-label="执行中"
                      />
                    </div>
                  </template>

                  <template #header>
                    <div class="flex items-center gap-1.5 flex-wrap min-h-8 leading-none">
                      <span class="text-[12.5px] fw-580 text-ink-2">{{ actorLabel(item) }}</span>
                      <span
                        v-if="item.isLead"
                        class="inline-flex items-center gap-0.5 px-1.5 h-[16px] rounded-[4px] bg-warn-soft text-warn text-[10px] fw-600"
                      >
                        超管
                      </span>
                      <span
                        v-else
                        class="inline-flex items-center px-1.5 h-[16px] rounded-[4px] bg-hover text-ink-3 text-[9.5px] fw-600 tracking-[0.02em]"
                      >
                        BOT
                      </span>
                      <span
                        v-if="item.agentName"
                        class="text-[10.5px] text-ink-3 px-1.5 py-[1px] rounded bg-hover border border-solid border-line"
                      >
                        {{ item.agentName }}
                      </span>
                      <span
                        v-if="mentionsMe(item)"
                        class="inline-flex items-center gap-0.5 px-1.5 h-[16px] rounded-[4px] bg-warn-soft text-warn text-[10px] fw-600"
                      >
                        @了你
                      </span>
                      <span class="text-[11px] font-mono text-ink-3">{{ timeOnlyText(item.startedAt) }}</span>
                      <template v-if="isRunStreaming(item)">
                        <span
                          class="inline-flex items-center gap-1 h-[21px] px-2 ml-0.5 rounded-full border border-solid border-line bg-surface text-[11px] text-ok fw-530"
                        >
                          <span class="w-[5px] h-[5px] rounded-full bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]" />
                          <span>执行中</span>
                        </span>
                        <SpaceStopButton
                          variant="inline"
                          :label="isMemberCancelling(spaceActorId(item)) ? '强制停止' : '停止'"
                          :cancelling="isMemberCancelling(spaceActorId(item))"
                          @stop="onStopBot(spaceActorId(item), actorLabel(item))"
                        />
                      </template>
                    </div>
                  </template>

                  <template #content>
                    <div class="min-w-0">
                      <!-- Feishu-style Single-Line Dispatched / Handed-off Task Quote -->
                      <div
                        v-if="(item.source === 'dispatch' || item.source === 'handoff') && workerTaskOf(item)"
                        class="mb-2"
                      >
                        <div
                          v-if="!expandedWorkerQuotes.has(item.id)"
                          class="flex items-center gap-2 pl-2.5 pr-2 py-[3px] border-0 border-l-[2.5px] border-solid border-l-line-strong rounded-r-[6px] text-[12px] text-ink-3 leading-relaxed transition-colors duration-130"
                          :class="dispatchOriginRunId(item) ? 'cursor-pointer hover:bg-hover/65 hover:text-ink-2' : 'bg-hover/35'"
                          :title="dispatchOriginRunId(item) ? '点击回跳至派发消息' : workerTaskOf(item)"
                          @click="dispatchOriginRunId(item) && scrollToItemStart(dispatchOriginRunId(item), true, true)"
                        >
                          <span class="truncate flex-1 min-w-0">
                            <span class="text-ink-2 fw-540">{{ quoteSenderName(item) }}：</span>{{ workerTaskOf(item).replace(/\s+/g, " ") }}
                          </span>
                          <button
                            v-if="isLongTaskQuote(workerTaskOf(item))"
                            type="button"
                            class="flex-none p-0 border-0 bg-transparent text-[11.5px] fw-530 text-mention cursor-pointer hover:underline"
                            @click.stop="toggleWorkerQuote(item.id)"
                          >
                            全文
                          </button>
                        </div>

                        <div
                          v-else
                          class="pl-2.5 pr-2.5 py-1.5 border-0 border-l-[2.5px] border-solid border-l-line-strong bg-hover/40 rounded-r-[7px] text-[12px]"
                        >
                          <div class="flex items-center justify-between gap-2 mb-1 text-[11.5px] text-ink-3">
                            <span class="fw-540 text-ink-2">
                              {{ quoteSenderName(item) }} 的{{ item.source === "handoff" ? "移交" : "指派" }}任务
                            </span>
                            <div class="flex items-center gap-2 flex-none">
                              <button
                                v-if="dispatchOriginRunId(item)"
                                type="button"
                                class="inline-flex items-center gap-0.5 p-0 border-0 bg-transparent text-[11.5px] text-ink-3 hover:text-ink cursor-pointer"
                                @click="scrollToItemStart(dispatchOriginRunId(item), true, true)"
                              >
                                <span>回跳派发</span>
                                <Icon icon="lucide:arrow-up" :width="11" :height="11" />
                              </button>
                              <button
                                type="button"
                                class="p-0 border-0 bg-transparent text-[11.5px] fw-530 text-mention cursor-pointer hover:underline"
                                @click="toggleWorkerQuote(item.id)"
                              >
                                收起
                              </button>
                            </div>
                          </div>
                          <TextBlock
                            :content="workerTaskOf(item)"
                            :streaming="false"
                            class-name="xc-md-task"
                            :config="spaceMarkdownConfig"
                          />
                        </div>
                      </div>

                      <!-- Segments: Process (inline expandable), Markdown Text, Plans, Dispatches, Permissions -->
                      <template v-for="block in renderBlocksOf(item)" :key="block.id">
                        <ToolTimeline
                          v-if="block.kind === 'process'"
                          :segments="block.segments"
                          :live="isRunStreaming(item) && block.isLast"
                          :space-id="space.id"
                          :session-id="sessionId || undefined"
                        />

                        <div v-else-if="block.kind === 'text'" class="mb-[6px]">
                          <SpaceCollapsibleText
                            :content="block.text"
                            :streaming="isRunStreaming(item) && block.isLast"
                            :config="spaceMarkdownConfig"
                            :space-run-id="item.id"
                            :expanded="expandedTextBlocks.has(`${item.id}:${block.id}`)"
                            :follow="following"
                            @update:expanded="(v) => setTextBlockExpanded(`${item.id}:${block.id}`, v)"
                          />
                        </div>

                        <PlanCard v-else-if="block.kind === 'plan'" :entries="block.entries" class="my-1.5" />

                        <div
                          v-else-if="block.kind === 'permission'"
                          class="my-1.5 inline-flex items-center gap-1.5 max-w-full px-2.5 py-1 rounded-[7px] border border-solid border-warn/35 bg-warn-soft/35 text-[11.5px] text-ink"
                        >
                          <Icon icon="lucide:key-round" :width="12" :height="12" class="text-warn flex-none" />
                          <span class="truncate">{{ block.seg.toolCall?.title || "权限请求" }}</span>
                          <span class="flex-none text-[10.5px] fw-600 text-warn">等待下方确认</span>
                        </div>

                        <!-- Feishu-style Lightweight Collaboration Reply Bar -->
                        <SpaceDispatchBar
                          v-else-if="block.kind === 'dispatch'"
                          :dispatches="block.dispatches"
                          :resolve-state="dispatchRunState"
                          :resolve-avatar="botAvatarOf"
                          :resolve-duration="dispatchRunDuration"
                          :has-reply="(id) => Boolean(dispatchWorkerRun(id) || (id && entryById.has(id)))"
                          @jump="(id) => scrollToItemStart(id, true, true)"
                          @inspect="openSpaceBotInspect"
                        />

                        <div
                          v-else-if="block.kind === 'notice'"
                          class="notice flex items-center gap-[7px] text-[12.5px] mt-[6px] mb-[8px]"
                          :class="
                            block.level === 'error'
                              ? 'text-err bg-err-soft rounded-[8px] px-[10px] py-[7px]'
                              : block.level === 'warn'
                                ? 'text-warn'
                                : 'text-ink-2'
                          "
                        >
                          {{ block.text }}
                        </div>
                      </template>

                      <!-- Subtle Streaming <dispatch> Notification Cue -->
                      <template
                        v-for="pendingNames in (pendingDispatchNamesOf(item) !== null ? [pendingDispatchNamesOf(item)!] : [])"
                        :key="'pending-dispatch'"
                      >
                        <div class="mt-1.5 mb-1 inline-flex items-center gap-2 text-[12px] text-ink-3">
                          <span class="inline-flex items-center gap-[3px] text-mention">
                            <i class="xc-typing-dot" />
                            <i class="xc-typing-dot" />
                            <i class="xc-typing-dot" />
                          </span>
                          <span v-if="pendingNames.length > 0">
                            正在通知
                            <span class="text-mention fw-540">
                              {{ pendingNames.map((n) => `@${n}`).join("、") }}
                            </span>
                            接手任务…
                          </span>
                          <span v-else>正在通知成员接手任务…</span>
                        </div>
                      </template>

                      <div
                        v-if="isRunStreaming(item) && !hasRunVisibleOutput(item)"
                        class="mb-1"
                      >
                        <button
                          type="button"
                          class="inline-flex items-center gap-[6px] max-w-full py-[3px] pr-2 pl-[6px] -ml-[6px] rounded-[8px] border-0 bg-transparent text-[12.5px] font-medium leading-[20px] text-ink-2 cursor-pointer transition-colors duration-140 ease-xc hover:bg-hover hover:text-ink"
                          title="点击查看执行过程"
                          @click="openSpaceBotInspect(spaceActorId(item))"
                        >
                          <span class="shimmer-text">{{ waitingPhrase }}</span>
                          <svg
                            viewBox="0 0 24 24"
                            fill="none"
                            stroke="currentColor"
                            stroke-width="2.2"
                            stroke-linecap="round"
                            stroke-linejoin="round"
                            class="w-[11px] h-[11px] text-ink-3 flex-none"
                            aria-hidden="true"
                          >
                            <polyline points="9 18 15 12 9 6" />
                          </svg>
                        </button>
                      </div>

                      <!-- Inline internal-queue cue on active run bubble (e.g. Leader callbacks waiting to summarize) -->
                      <template
                        v-for="pendingInternal in (isRunStreaming(item) && internalQueuedTasksFor(spaceActorId(item)).length > 0 ? [internalQueuedTasksFor(spaceActorId(item))] : [])"
                        :key="'internal-queue'"
                      >
                        <div class="mt-1.5 mb-1 max-w-full rounded-[9px] border border-solid border-line bg-surface/70 px-2.5 py-1.5 text-[11.5px] text-ink-2">
                          <div class="flex items-center gap-1.5 min-w-0">
                            <Icon icon="lucide:clock" :width="12" :height="12" class="text-ink-3 flex-none" />
                            <button
                              type="button"
                              class="flex-1 min-w-0 border-0 p-0 bg-transparent flex items-center gap-1.5 text-left cursor-pointer text-[11.5px] text-ink-2 hover:text-ink"
                              @click="toggleBubbleQueue(item.id)"
                            >
                              <span class="fw-540 text-ink flex-none">
                                另有 {{ pendingInternal.length }} 项待处理
                              </span>
                              <span class="truncate text-ink-3">
                                · {{ spaceQueuePreviewText(pendingInternal[0]) }}
                              </span>
                              <Icon
                                :icon="expandedBubbleQueues.has(item.id) ? 'lucide:chevron-up' : 'lucide:chevron-down'"
                                :width="12"
                                :height="12"
                                class="text-ink-3 flex-none ml-auto"
                              />
                            </button>
                            <Tooltip v-if="pendingInternal.length === 1 && !expandedBubbleQueues.has(item.id)" title="取消该待处理项" :mouse-enter-delay="0.25">
                              <button
                                type="button"
                                class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer flex-none transition-colors hover:bg-err-soft hover:text-err"
                                aria-label="取消待处理项"
                                @click.stop="onCancelQueued(spaceActorId(pendingInternal[0]), pendingInternal[0].runId)"
                              >
                                <Icon icon="lucide:x" :width="11" :height="11" />
                              </button>
                            </Tooltip>
                          </div>
                          <div
                            v-if="expandedBubbleQueues.has(item.id)"
                            class="mt-1.5 pt-1.5 border-0 border-t border-solid border-line/70 flex flex-col gap-1"
                          >
                            <div
                              v-for="qt in pendingInternal"
                              :key="qt.runId"
                              class="flex items-center gap-1.5 min-w-0 text-[11.5px]"
                            >
                              <span class="px-1 py-[0.5px] rounded-[4px] bg-hover text-ink-3 text-[10px] flex-none">
                                {{ queueSourceLabel(qt.source, qt.dispatchedBy) }}
                              </span>
                              <span class="flex-1 min-w-0 truncate text-ink-2" :title="spaceQueuePreviewText(qt)">
                                {{ spaceQueuePreviewText(qt) }}
                              </span>
                              <Tooltip title="取消此待处理项" :mouse-enter-delay="0.25">
                                <button
                                  type="button"
                                  class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer flex-none transition-colors hover:bg-err-soft hover:text-err"
                                  aria-label="取消"
                                  @click.stop="onCancelQueued(spaceActorId(qt), qt.runId)"
                                >
                                  <Icon icon="lucide:x" :width="11" :height="11" />
                                </button>
                              </Tooltip>
                            </div>
                          </div>
                        </div>
                      </template>

                      <div
                        v-if="item.end && item.end.stopReason !== 'end_turn' && item.end.stopReason !== 'cancelled'"
                        class="notice flex items-center gap-[7px] text-[12.5px] mt-[6px] mb-[4px] text-err bg-err-soft rounded-[8px] px-[10px] py-[7px]"
                      >
                        <WarningOutlined />
                        <span>{{ item.end.error || `回合结束：${item.end.stopReason}` }}</span>
                      </div>
                      <div
                        v-else-if="item.end?.stopReason === 'cancelled'"
                        class="notice flex items-center gap-[6px] text-[11.5px] text-ink-3 mt-[4px]"
                      >
                        <Icon icon="lucide:ban" :width="11.5" :height="11.5" />
                        <span>已停止生成</span>
                      </div>
                    </div>
                  </template>

                  <template v-if="!isRunStreaming(item) && botActionItems(item).length > 0" #footer>
                    <div
                      class="flex items-center gap-1 h-[26px] group-hover/msg:opacity-100"
                      :class="idx === renderEntries.length - 1 ? 'opacity-72' : 'opacity-0'"
                    >
                      <Actions :items="botActionItems(item)" variant="borderless" class="xc-actions" />
                      <span v-if="runDurationText(item)" class="text-[11px] text-ink-3 ml-1 font-mono">{{ runDurationText(item) }}</span>
                    </div>
                  </template>
                </Bubble>
              </div>
            </template>
            </template>
            </template>
          </template>
          <template #after>
            <div class="h-3 flex-none" />
          </template>
        </SpaceTranscriptScroller>
        <button
          v-if="canScroll && !following"
          type="button"
          class="absolute bottom-3 left-1/2 -translate-x-1/2 z-10 inline-flex items-center gap-1 h-8 px-3 rounded-full border border-solid border-line-strong bg-surface-strong glass shadow-pop text-[12px] text-ink cursor-pointer transition-colors duration-140 hover:bg-hover whitespace-nowrap"
          @click="following = true; scroller?.scrollToEnd()"
        >
          <Icon icon="lucide:arrow-down" :width="13" :height="13" />
          <span>回到最新消息</span>
        </button>
        <SpaceMessageRail
          :items="scrollerItems"
          :active-id="railActiveId"
          :viewport-height="railViewportHeight"
          :visible="railVisible"
          @select="onRailItemSelect"
        />
      </div>

      <!-- Slack-style Bottom Composer Area -->
      <div class="flex-none relative px-3 sm:px-4 pb-[max(12px,env(safe-area-inset-bottom))] pt-1 bg-transparent z-10">
        <div class="max-w-[960px] mx-auto relative">
          <!-- @ Mention Autocomplete Popup (solid opaque surface) -->
          <div
            v-if="mentionOpen && filteredMentionTargets.length > 0"
            class="absolute left-0 bottom-full mb-2 w-[310px] max-h-[250px] overflow-y-auto rounded-[11px] bg-modal border border-solid border-line-strong shadow-pop p-1.5 z-30 flex flex-col gap-0.5"
          >
            <div class="px-2 py-1 text-[10.5px] text-ink-3 flex items-center justify-between">
              <span>提及空间成员</span>
              <span class="font-mono">↑↓ Enter</span>
            </div>
            <button
              v-for="(t, idx) in filteredMentionTargets"
              :key="t.id"
              type="button"
              class="w-full px-2 py-1.5 rounded-[8px] border-0 flex items-center gap-2.5 text-left cursor-pointer transition-colors"
              :class="idx === mentionIndex ? 'bg-active text-ink' : 'bg-transparent text-ink-2 hover:bg-hover hover:text-ink'"
              @mousedown.prevent="insertMentionName(t.name)"
              @mouseenter="mentionIndex = idx"
            >
              <div class="relative flex-none">
                <span class="w-[26px] h-[26px] grid place-items-center">
                  <BotAvatar :avatar="t.avatar" :name="t.avatarName || t.name" :size="22" :halo="false" />
                </span>
                <span
                  class="absolute -right-[1.5px] -bottom-[1.5px] w-[7px] h-[7px] rounded-full border border-solid border-modal"
                  :class="memberStatusOf(t.id) === 'running' || memberStatusOf(t.id) === 'ready' ? 'bg-ok' : 'bg-ink-3/50'"
                />
              </div>
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-1.5">
                  <span class="text-[12.5px] fw-580 truncate">{{ t.label || t.name }}</span>
                  <span v-if="t.state" class="text-[10.5px] flex-none" :class="t.state === '运行中' ? 'text-ok' : 'text-ink-3'">（{{ t.state }}）</span>
                  <span
                    v-if="t.isLead"
                    class="inline-flex items-center gap-0.5 px-1 h-[15px] rounded-[4px] bg-warn-soft text-warn text-[9.5px] fw-600"
                  >
                    超管
                  </span>
                </div>
                <div v-if="t.description" class="text-[10.5px] text-ink-3 truncate">{{ t.description }}</div>
              </div>
            </button>
          </div>

          <!-- Layer 0: Back-Deck Peeking Cards (matching Chat Composer.vue) -->
          <div v-if="backDeckCards.length" class="flex flex-col items-center relative z-1 -mb-[10px]">
            <button
              v-for="(kind, idx) in backDeckCards"
              :key="kind"
              type="button"
              class="group/peek flex items-center gap-2 h-[38px] px-[14px] pb-2 border border-solid border-b-0 rounded-t-[14px] glass text-ink-2 text-[12px] cursor-pointer transition-all duration-200 ease-xc hover:-translate-y-[2px] hover:text-ink"
              :class="[
                backDeckPosClass(idx),
                kind === 'permission' || kind === 'dispatch'
                  ? 'border-[color-mix(in_srgb,var(--warn)_36%,var(--border-strong))] bg-[color-mix(in_srgb,var(--warn-soft)_45%,var(--surface-2))] hover:bg-[color-mix(in_srgb,var(--warn-soft)_65%,var(--surface))]'
                  : 'border-line-strong bg-surface-2 hover:bg-surface',
              ]"
              @click="selectDeck(kind)"
            >
              <template v-if="kind === 'permission' && currentPerm">
                <span class="w-[6px] h-[6px] rounded-full flex-none bg-warn animate-xc-pulse-fast" />
                <span class="fw-560 text-ink flex-none">权限请求{{ pendingPerms.length > 1 ? ` (${pendingPerms.length})` : '' }}</span>
                <span class="flex-1 min-w-0 text-left text-ink-2 truncate">@{{ currentPerm.botName }} · {{ currentPerm.title }}</span>
                <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
              </template>
              <template v-else-if="kind === 'dispatch' && currentDispatch">
                <span class="w-[6px] h-[6px] rounded-full flex-none bg-warn animate-xc-pulse-fast" />
                <span class="fw-560 text-ink flex-none">派发审批 ({{ pendingDispatchTotal }})</span>
                <span class="flex-1 min-w-0 text-left text-ink-2 truncate">{{ dispatchSummaryText }}</span>
                <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
              </template>
              <template v-else-if="kind === 'queue' && userQueuedTasks.length">
                <span class="w-[6px] h-[6px] rounded-full flex-none bg-ink-solid opacity-70" />
                <span class="fw-560 text-ink flex-none">待发消息 ({{ userQueuedTasks.length }})</span>
                <span class="flex-1 min-w-0 text-left text-ink-2 truncate">@{{ actorLabel(userQueuedTasks[0]) }} · {{ spaceQueuePreviewText(userQueuedTasks[0]) }}</span>
                <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
              </template>
              <template v-else-if="kind === 'files' && attachedFiles.length">
                <span class="w-[6px] h-[6px] rounded-full flex-none bg-ink-solid opacity-70" />
                <span class="fw-560 text-ink flex-none">附件 ({{ attachedFiles.length }})</span>
                <span class="flex-1 min-w-0 text-left text-ink-2 truncate">{{ filesSummary }}</span>
                <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
              </template>
            </button>
          </div>

          <!-- Layer 1: Unified Deck + Sender Glass Shell (matching Chat Composer.vue) -->
          <div
            class="relative z-2 rounded-[20px] transition-shadow duration-160"
            :class="[
              effectiveDeck !== null ? 'border border-solid glass shadow-composer' : '',
              effectiveDeck === 'permission' || effectiveDeck === 'dispatch'
                ? 'border-[color-mix(in_srgb,var(--warn)_38%,var(--border-strong))] bg-[color-mix(in_srgb,var(--warn-soft)_32%,var(--surface-2))]'
                : effectiveDeck !== null
                  ? 'border-line-strong bg-surface-2'
                  : '',
              draggingFiles ? 'ring-2 ring-inset ring-[color-mix(in_srgb,var(--ink)_36%,transparent)]' : '',
            ]"
            @dragenter.prevent="onDragEnter"
            @dragover.prevent
            @dragleave="onDragLeave"
            @drop.prevent="onDropFiles"
          >
            <!-- Active Front Card: Permission Approval -->
            <div v-if="effectiveDeck === 'permission' && currentPerm" class="px-[14px] py-[11px]">
              <div class="flex items-center gap-[10px] min-w-0 flex-wrap sm:flex-nowrap">
                <span class="w-7 h-7 rounded-[8px] inline-grid place-items-center flex-none bg-[color-mix(in_srgb,var(--warn)_15%,transparent)] text-warn" aria-hidden="true">
                  <Icon icon="lucide:shield-alert" :width="15" :height="15" />
                </span>
                <div
                  class="flex-1 min-w-0"
                  :class="currentPerm.runId ? 'cursor-pointer' : ''"
                  @click="currentPerm.runId && scrollToItemStart(currentPerm.runId, true, true)"
                >
                  <div class="flex items-center gap-[6px] min-w-0">
                    <span class="inline-flex items-center gap-1 h-[19px] pl-[3px] pr-[6px] rounded-[6px] bg-surface-strong/80 border border-solid border-line text-[11px] fw-560 text-ink flex-none">
                      <BotAvatar :avatar="botAvatarOf(currentPerm.botId)" :name="currentPerm.avatarName" :size="14" state="notifying" :halo="false" />
                      <span>{{ currentPerm.botName }}</span>
                    </span>
                    <span class="text-[13px] fw-580 text-ink truncate">{{ currentPerm.title }}</span>
                    <span v-if="pendingPerms.length > 1" class="text-[10.5px] leading-4 px-[5px] rounded-[5px] bg-[color-mix(in_srgb,var(--warn)_18%,transparent)] text-warn flex-none font-mono">1 / {{ pendingPerms.length }}</span>
                  </div>
                  <div v-if="currentPerm.detail" class="text-[11px] text-ink-3 mt-[2px] truncate font-mono" :title="currentPerm.detail">
                    {{ currentPerm.detail }}
                  </div>
                </div>
                <div class="inline-flex items-center gap-[6px] flex-none flex-wrap">
                  <button
                    v-if="!permissionOptions(currentPerm).length && currentPerm.itemId"
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-line-strong bg-surface-strong text-ink-2 whitespace-nowrap transition-all duration-140 hover:bg-hover hover:text-ink"
                    @click="loadPermissionDetail(currentPerm)"
                  >
                    加载权限详情
                  </button>
                  <button
                    v-for="o in permRejects"
                    :key="o.optionId"
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-line-strong bg-surface-strong text-ink-2 whitespace-nowrap transition-all duration-140 hover:text-err hover:border-[color-mix(in_srgb,var(--err)_35%,var(--border-strong))] hover:bg-err-soft"
                    @click="onRespondPerm(currentPerm, o.optionId)"
                  >
                    {{ permOptionLabel(o) }}
                  </button>
                  <button
                    v-if="permRejects.length === 0"
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-line-strong bg-surface-strong text-ink-2 whitespace-nowrap transition-all duration-140 hover:text-err hover:border-[color-mix(in_srgb,var(--err)_35%,var(--border-strong))] hover:bg-err-soft"
                    @click="onRespondPerm(currentPerm, '')"
                  >
                    拒绝
                  </button>
                  <button
                    v-for="o in permAllows"
                    :key="o.optionId"
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid whitespace-nowrap transition-all duration-140"
                    :class="
                      o.kind === 'allow_always'
                        ? 'border-line-strong bg-surface-strong text-ink hover:bg-hover hover:border-[color-mix(in_srgb,var(--ink)_28%,var(--border-strong))]'
                        : 'bg-ink-solid border-ink-solid text-ink-inv hover:opacity-88'
                    "
                    @click="onRespondPerm(currentPerm, o.optionId)"
                  >
                    {{ permOptionLabel(o) }}
                  </button>
                </div>
              </div>
            </div>

            <!-- Active Front Card: Dispatch Approval -->
            <div v-else-if="effectiveDeck === 'dispatch' && currentDispatch" class="px-[14px] py-[11px]">
              <div class="flex items-center gap-[10px] min-w-0 flex-wrap sm:flex-nowrap">
                <span class="w-7 h-7 rounded-[8px] inline-grid place-items-center flex-none bg-[color-mix(in_srgb,var(--warn)_15%,transparent)] text-warn" aria-hidden="true">
                  <Icon icon="lucide:git-branch-plus" :width="15" :height="15" />
                </span>
                <div class="flex-1 min-w-0">
                  <div class="flex items-center gap-[6px] min-w-0">
                    <span class="inline-flex items-center gap-1 h-[19px] pl-[3px] pr-[6px] rounded-[6px] bg-surface-strong/80 border border-solid border-line text-[11px] fw-560 text-ink flex-none">
                      <BotAvatar :avatar="botAvatarOf(currentDispatch.leaderBotId)" :name="currentDispatch.leaderName" :size="14" state="notifying" :halo="false" />
                      <span>{{ currentDispatch.leaderName }}</span>
                    </span>
                    <span class="text-[13px] fw-580 text-ink truncate">提议派发 {{ currentDispatch.entries.length }} 项任务</span>
                    <span class="text-[10.5px] leading-4 px-[5px] rounded-[5px] bg-[color-mix(in_srgb,var(--warn)_18%,transparent)] text-warn flex-none font-mono">
                      已选 {{ currentDispatchSelectedIds.length }}/{{ currentDispatch.entries.length }}
                    </span>
                    <span v-if="pendingDispatches.length > 1" class="text-[10.5px] leading-4 px-[5px] rounded-[5px] bg-hover text-ink-3 flex-none font-mono">
                      1 / {{ pendingDispatches.length }}
                    </span>
                  </div>
                </div>
                <div class="inline-flex items-center gap-[6px] flex-none flex-wrap">
                  <button
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-line-strong bg-surface-strong text-ink-2 whitespace-nowrap transition-all duration-140 hover:text-err hover:border-[color-mix(in_srgb,var(--err)_35%,var(--border-strong))] hover:bg-err-soft disabled:opacity-45"
                    :disabled="dispatchBusyId === currentDispatch.id"
                    @click="onRejectDispatch(currentDispatch.id, false)"
                  >
                    驳回
                  </button>
                  <button
                    v-if="hasDraftContent"
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-[color-mix(in_srgb,var(--warn)_42%,var(--border-strong))] bg-warn-soft text-warn whitespace-nowrap transition-all duration-140 hover:opacity-88 disabled:opacity-45"
                    :disabled="dispatchBusyId === currentDispatch.id"
                    @click="onRejectDispatch(currentDispatch.id, true)"
                  >
                    驳回并按下方意见重做
                  </button>
                  <button
                    type="button"
                    class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-ink-solid bg-ink-solid text-ink-inv whitespace-nowrap transition-all duration-140 hover:not-disabled:opacity-88 disabled:opacity-45 disabled:cursor-not-allowed"
                    :disabled="dispatchBusyId === currentDispatch.id || currentDispatchSelectedIds.length === 0"
                    @click="onApproveDispatch(currentDispatch.id, currentDispatch.entries)"
                  >
                    批准执行
                  </button>
                </div>
              </div>

              <div class="mt-2.5 flex flex-col gap-1.5 max-h-[156px] overflow-y-auto pr-0.5">
                <label
                  v-for="entry in currentDispatch.entries"
                  :key="entry.runId"
                  class="flex items-center gap-2 px-2.5 py-[6px] rounded-[9px] border border-solid border-line/85 bg-surface-strong/75 cursor-pointer transition-colors duration-140 hover:border-line-strong hover:bg-surface-strong"
                >
                  <Checkbox
                    :checked="dispatchSelectedMap[currentDispatch.id]?.[entry.runId] !== false"
                    @change="(e) => toggleDispatchEntry(currentDispatch.id, entry.runId, Boolean(e.target.checked))"
                  />
                  <BotAvatar :avatar="botAvatarOf(entry.botId)" :name="entry.botName" :size="18" :halo="false" />
                  <span class="text-[12px] fw-580 text-ink flex-none">@{{ dispatchTargetName(entry) }}</span>
                  <span
                    v-if="entry.strategy && entry.strategy !== 'queue' && SEND_STRATEGIES[entry.strategy]"
                    class="text-[10.5px] leading-[16px] px-1.5 rounded-[4px] bg-hover text-ink-3 flex-none"
                  >{{ SEND_STRATEGIES[entry.strategy].label }}</span>
                  <span class="text-[12px] text-ink-2 truncate min-w-0 flex-1" :title="entry.task">{{ entry.task }}</span>
                </label>
              </div>
            </div>

            <!-- Active Front Card: User Queued Messages -->
            <div v-else-if="effectiveDeck === 'queue' && userQueuedTasks.length" class="px-3 py-2">
              <div class="w-full flex flex-col gap-1 max-h-[124px] overflow-y-auto">
                <div
                  v-for="(qt, qi) in userQueuedTasks"
                  :key="`${spaceActorId(qt)}:${qt.runId}`"
                  class="flex items-center gap-2 min-h-[28px] py-[2px] pl-[6px] pr-1 rounded-[7px] transition-colors duration-140 ease-xc hover:bg-hover"
                >
                  <span class="w-[17px] h-[17px] rounded-[5px] bg-hover border border-solid border-line text-ink-3 text-[10.5px] inline-grid place-items-center flex-none font-mono">{{ qi + 1 }}</span>
                  <BotAvatar :avatar="botAvatarOf(qt.botId)" :name="qt.botName" :size="16" :halo="false" />
                  <span class="text-[12px] fw-560 text-ink flex-none">@{{ actorLabel(qt) }}</span>
                  <span class="text-[10.5px] leading-[16px] px-1.5 rounded-[4px] bg-hover text-ink-3 flex-none">
                    {{ queueSourceLabel(qt.source, qt.dispatchedBy) }}
                  </span>
                  <span class="flex-1 min-w-0 text-[12px] text-ink-2 truncate" :title="spaceQueuePreviewText(qt)">{{ spaceQueuePreviewText(qt) }}</span>
                  <div class="inline-flex items-center gap-[2px] flex-none">
                    <Tooltip title="置顶：不打断，下一轮先执行此项" :mouse-enter-delay="0.25">
                      <button
                        type="button"
                        class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-ink-solid hover:text-ink-inv"
                        aria-label="置顶"
                        @click.stop="onSteerQueued(spaceActorId(qt), qt.runId)"
                      >
                        <Icon icon="lucide:arrow-up-to-line" :width="12.5" :height="12.5" />
                      </button>
                    </Tooltip>
                    <Tooltip title="立即打断该成员的当前任务，执行此项" :mouse-enter-delay="0.25">
                      <button
                        type="button"
                        class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-ink-solid hover:text-ink-inv"
                        aria-label="立即打断执行"
                        @click.stop="onInterruptQueued(spaceActorId(qt), qt.runId)"
                      >
                        <Icon icon="lucide:zap" :width="12.5" :height="12.5" />
                      </button>
                    </Tooltip>
                    <!-- The Leader is always a single instance -->
                    <Tooltip v-if="qt.botId !== leadMember?.botId" title="新开并行：转到该成员的新实例，立即执行此项" :mouse-enter-delay="0.25">
                      <button
                        type="button"
                        class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-ink-solid hover:text-ink-inv"
                        aria-label="新开并行执行"
                        @click.stop="onSpawnQueued(spaceActorId(qt), qt.runId)"
                      >
                        <Icon icon="lucide:git-branch-plus" :width="12.5" :height="12.5" />
                      </button>
                    </Tooltip>
                    <Tooltip title="取消此排队任务" :mouse-enter-delay="0.25">
                      <button
                        type="button"
                        class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-err-soft hover:text-err"
                        aria-label="取消"
                        @click.stop="onCancelQueued(spaceActorId(qt), qt.runId)"
                      >
                        <Icon icon="lucide:x" :width="12.5" :height="12.5" />
                      </button>
                    </Tooltip>
                  </div>
                </div>
              </div>
            </div>

            <!-- Active Front Card: Attached Files / Images Tray -->
            <AttachmentDeck
              v-else-if="effectiveDeck === 'files' && attachedFiles.length > 0"
              :blocks="attachedFiles"
              @remove="(idx) => attachedFiles.splice(idx, 1)"
              @add="openFilePicker"
            />

            <!-- Layer 2: Main Sender Card -->
            <div
              class="relative z-2 border border-solid border-line-strong glass rounded-[18px] transition-all duration-180 ease-xc overflow-hidden focus-within:bg-surface-strong focus-within:border-[color-mix(in_srgb,var(--ink)_28%,var(--border-strong))] focus-within:shadow-[var(--shadow-composer),0_0_0_3px_var(--accent-soft)]"
              :class="effectiveDeck !== null ? 'mx-[-1px] mb-[-1px] bg-surface-strong shadow-[0_-2px_12px_rgba(0,0,0,0.1),var(--glass-rim)]' : 'bg-surface shadow-composer'"
              @keydown.capture="onComposerKeydownCapture"
              @keyup="onComposerSelectionChange"
              @mouseup="onComposerSelectionChange()"
              @compositionstart.capture="onCompositionStart"
              @compositionend.capture="onCompositionEnd"
            >
            <Sender
              ref="senderRef"
              class="xc-sender xc-space-sender"
              :slot-config="draftSlots"
              :loading="false"
              :placeholder="senderPlaceholder"
              :submit-type="senderSubmitType"
              :auto-size="senderAutoSize"
              :on-change="onDraftChange"
              :on-submit="onSenderSubmit"
              :on-paste-file="onPasteFile"
              :on-key-down="onComposerKeydown"
            >
              <template #suffix><span class="hidden" /></template>
              <template #footer>
                <div class="flex items-center gap-[6px] min-h-8 min-w-0">
                  <Tooltip title="添加图片或文件（支持拖拽 / 粘贴）" :mouse-enter-delay="0.3">
                    <button
                      type="button"
                      class="inline-grid place-items-center w-7 h-7 border border-solid border-transparent rounded-[8px] bg-transparent text-ink-2 cursor-pointer transition-colors duration-140 hover:bg-hover hover:border-line hover:text-ink p-0 flex-none"
                      aria-label="添加附件"
                      @click.stop="openFilePicker"
                    >
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" class="w-[15px] h-[15px] flex-none">
                        <path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48" />
                      </svg>
                    </button>
                  </Tooltip>
                  <Tooltip title="提及协作成员 (@)" :mouse-enter-delay="0.3">
                    <button
                      type="button"
                      class="inline-grid place-items-center w-7 h-7 border border-solid border-transparent rounded-[8px] bg-transparent text-ink-2 cursor-pointer transition-colors duration-140 hover:bg-hover hover:border-line hover:text-ink p-0 flex-none"
                      aria-label="提及协作成员"
                      @mousedown.prevent.stop="openMentionPicker"
                      @mouseup.stop
                    >
                      <Icon icon="lucide:at-sign" :width="15" :height="15" />
                    </button>
                  </Tooltip>

                  <span class="flex-1" />

                  <div class="inline-flex items-center gap-[6px] flex-none">
                    <!-- Stop everything: fixed-size, independent from the send strategy -->
                    <Tooltip
                      v-if="anyRunning || queuedTasks.length > 0"
                      :title="anyCancelling ? '仍在停止中，再次点击将强制终止卡住的会话' : '停止全部正在运行与排队的成员（再次点击可强停）'"
                      :mouse-enter-delay="0.25"
                    >
                      <SpaceStopButton
                        variant="round"
                        :label="anyCancelling ? '强制停止' : '停止全部'"
                        :running="anyRunning"
                        :cancelling="anyCancelling"
                        @stop="onStopAll"
                      />
                    </Tooltip>

                    <!-- Send, with the strategy picker attached while the target may be busy -->
                    <div
                      v-if="!anyRunning || hasDraftContent"
                      class="inline-flex items-center h-[30px] rounded-full overflow-hidden flex-none"
                      :class="hasDraftContent ? 'bg-ink-solid text-ink-inv' : 'bg-hover text-ink-3 opacity-65'"
                    >
                      <Tooltip :title="sendTooltip" :mouse-enter-delay="0.3">
                        <button
                          type="button"
                          class="h-full border-0 bg-transparent text-inherit inline-flex items-center justify-center gap-1.5 cursor-pointer text-[12px] fw-560 transition-opacity duration-140 hover:not-disabled:opacity-85 disabled:cursor-not-allowed"
                          :class="strategyActive && hasDraftContent ? 'pl-3 pr-2' : 'w-[30px] p-0'"
                          :aria-label="strategyActive && hasDraftContent ? SEND_STRATEGIES[sendStrategy].action : '发送'"
                          :disabled="!hasDraftContent || interrupting"
                          @click="onSendClick"
                        >
                          <template v-if="strategyActive && hasDraftContent">
                            <Icon :icon="SEND_STRATEGIES[sendStrategy].icon" :width="13" :height="13" class="flex-none" />
                            <span>{{ interrupting ? "打断中…" : SEND_STRATEGIES[sendStrategy].label }}</span>
                          </template>
                          <svg v-else viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" class="w-[14px] h-[14px]">
                            <line x1="12" y1="19" x2="12" y2="5" />
                            <polyline points="5 12 12 5 19 12" />
                          </svg>
                        </button>
                      </Tooltip>
                      <Dropdown
                        v-if="strategyActive && hasDraftContent"
                        v-model:open="strategyMenuOpen"
                        :menu="strategyMenu"
                        :trigger="['click']"
                        placement="topRight"
                      >
                        <button
                          type="button"
                          class="h-full w-[24px] p-0 pr-1 border-0 bg-transparent text-inherit inline-grid place-items-center cursor-pointer opacity-75 transition-opacity duration-140 hover:opacity-100"
                          aria-label="选择发送策略"
                          :disabled="interrupting"
                        >
                          <Icon icon="lucide:chevron-up" :width="12" :height="12" />
                        </button>
                      </Dropdown>
                    </div>
                  </div>
                </div>
              </template>
            </Sender>
            </div>
          </div>

        </div>
      </div>
        </div>
      </div>
    </div>

    <input ref="fileInput" type="file" multiple hidden @change="onFileInputChange" />

    <Modal
      :open="deleteOpen"
      title="删除这个协作空间？"
      :width="380"
      centered
      ok-text="删除"
      cancel-text="取消"
      :ok-button-props="{ danger: true }"
      @ok="confirmDelete"
      @cancel="deleteOpen = false"
    >
      <p class="m-0 text-[13px] text-ink-2">
        将删除「{{ space.name }}」的全部会话、聊天记录、空间资料目录（SOUL.md / MEMORY.md / ROSTER.md）以及各会话独立工作区中的全部文件。
      </p>
      <p v-if="space.cwd" class="m-0 mt-2 text-[12px] text-ink-3">
        已绑定的工作目录 <code class="font-mono text-ink-2">{{ space.cwd }}</code> 不会被删除。
      </p>
    </Modal>

    <ProjectDialog v-model:open="folderOpen" :value="space.cwd || ''" @pick="onPickSpaceCwd" />

  </div>
</template>

<style scoped>
.xc-mention-pill {
  background: var(--mention-bg);
  color: var(--mention-text);
  transition: background-color 0.14s var(--ease);
}
.xc-mention-pill:hover {
  background: var(--mention-hover);
}

.xc-member-strip {
  scrollbar-width: none;
  -ms-overflow-style: none;
}
.xc-member-strip::-webkit-scrollbar {
  display: none;
}
.xc-member-strip-fade-l {
  mask-image: linear-gradient(to right, transparent 0, #000 28px, #000 100%);
  -webkit-mask-image: linear-gradient(to right, transparent 0, #000 28px, #000 100%);
}
.xc-member-strip-fade-r {
  mask-image: linear-gradient(to right, #000 0, #000 calc(100% - 28px), transparent 100%);
  -webkit-mask-image: linear-gradient(to right, #000 0, #000 calc(100% - 28px), transparent 100%);
}
.xc-member-strip-fade-both {
  mask-image: linear-gradient(to right, transparent 0, #000 28px, #000 calc(100% - 28px), transparent 100%);
  -webkit-mask-image: linear-gradient(to right, transparent 0, #000 28px, #000 calc(100% - 28px), transparent 100%);
}

/* 运行中的 bot：头像右下角的高保真绿色呼吸灯（常亮镂空描边 + 微高光核心 + 单向柔和脉冲波） */
.xc-live-dot {
  position: absolute;
  right: 0;
  bottom: 0;
  z-index: 2;
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: radial-gradient(
    circle at 35% 30%,
    color-mix(in srgb, #ffffff 36%, var(--ok)),
    var(--ok) 68%
  );
  box-shadow: 0 0 0 2px var(--bg);
  pointer-events: none;
}
.xc-live-dot::before {
  content: "";
  position: absolute;
  inset: -1.5px;
  border-radius: 999px;
  background: var(--ok);
  filter: blur(2.5px);
  opacity: 0.22;
  animation: xc-live-glow 2.4s ease-in-out infinite;
}
.xc-live-dot::after {
  content: "";
  position: absolute;
  inset: 0;
  border-radius: 999px;
  border: 1.5px solid var(--ok);
  opacity: 0;
  transform: scale(1);
  animation: xc-live-ripple 2.4s cubic-bezier(0.22, 1, 0.36, 1) infinite;
}
.xc-live-dot-sm {
  right: -1px;
  bottom: -1px;
  width: 6.5px;
  height: 6.5px;
  box-shadow: 0 0 0 1.5px var(--bg);
}
.xc-live-dot-sm::after {
  border-width: 1.25px;
  animation-name: xc-live-ripple-sm;
}

@keyframes xc-live-glow {
  0%,
  100% {
    opacity: 0.16;
    transform: scale(0.95);
  }
  45% {
    opacity: 0.44;
    transform: scale(1.18);
  }
}

@keyframes xc-live-ripple {
  0% {
    opacity: 0.62;
    transform: scale(1);
  }
  68% {
    opacity: 0;
    transform: scale(2.35);
  }
  100% {
    opacity: 0;
    transform: scale(2.35);
  }
}

@keyframes xc-live-ripple-sm {
  0% {
    opacity: 0.58;
    transform: scale(1);
  }
  68% {
    opacity: 0;
    transform: scale(2.05);
  }
  100% {
    opacity: 0;
    transform: scale(2.05);
  }
}

.xc-skel-bar {
  display: block;
  background: linear-gradient(
    90deg,
    color-mix(in srgb, var(--ink) 5%, transparent) 25%,
    color-mix(in srgb, var(--ink) 11%, transparent) 50%,
    color-mix(in srgb, var(--ink) 5%, transparent) 75%
  );
  background-size: 200% 100%;
  animation: xc-skel-shimmer 1.5s ease-in-out infinite;
}

@keyframes xc-skel-shimmer {
  0% {
    background-position: 200% 0;
  }
  100% {
    background-position: -200% 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .xc-live-dot::before,
  .xc-live-dot::after,
  .xc-skel-bar {
    animation: none;
  }
  .xc-live-dot::after {
    opacity: 0;
  }
}
</style>
