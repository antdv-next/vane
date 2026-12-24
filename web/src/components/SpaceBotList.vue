<script setup lang="ts">
import { CloseOutlined, WarningOutlined } from "@antdv-next/icons";
import { Actions, ActionsCopy, Bubble } from "@antdv-next/x";
import type { ItemType as ActionItemType } from "@antdv-next/x";
import { MessageScroller } from "@antdv-next/x-pro";
import type { MessageScrollerItem, MessageScrollerRef } from "@antdv-next/x-pro";
import { Icon } from "@iconify/vue";
import { Modal, Segmented, Tooltip, message } from "antdv-next";
import { computed, h, nextTick, provide, ref, watch } from "vue";
import { stateForLiveStatus } from "../botAvatar";
import { createSpaceMarkdownConfig } from "../markdown";
import { applyViewportScroll, nudgeWebKitPaint } from "../scrollJump";
import { effortTierOf, resolveModelLabel, resolveThoughtLabel } from "../modelOptions";
import {
  LEADER_BOT_ID,
  activeSpace,
  activeSpaceMembersLive,
  activeSpaceNumberedBots,
  activeSpaceQueuedTasks,
  activeSpaceTranscript,
  botById,
  cancelSpaceBot,
  cancelSpaceQueuedTask,
  cancelSpaceSession,
  closeSpaceWorker,
  interruptSpaceQueuedTask,
  openSpaceDialog,
  probeModels,
  spawnSpaceQueuedTask,
  steerSpaceQueuedTask,
  store,
} from "../store";
import {
  allSpaceInstancesBot,
  allSpaceInstancesId,
  groupSpaceInstances,
  spaceActorLabel,
  spaceInstanceSlot,
  spaceInstancesOf,
  type SpaceInstanceGroup,
} from "../spaceInstances";
import { spaceQueuePreviewText, spaceQueueSourceLabel } from "../spaceQueue";
import { spaceMarkdownKey, type SpaceDispatchRunState, type SpaceMentionInfo } from "../theme-keys";
import { useThinkingPhrase } from "../thinkingPhrases";
import {
  extractPendingSpaceDispatch,
  spaceActorId,
  spaceActorName,
  spaceBotAnswerText,
  splitSkillPrefix,
  stripSpaceDispatchBlocks,
  stripStreamingSpaceDispatch,
  userText,
  type Segment,
  type SpaceActorRef,
  type SpaceItem,
} from "../transcript";
import type { SpaceMemberLive, SpaceQueuedTask } from "../types";
import BotAvatar from "./BotAvatar.vue";
import SpaceStopButton from "./SpaceStopButton.vue";
import PlanCard from "./PlanCard.vue";
import ProviderIcon from "./ProviderIcon.vue";
import SpaceDispatchBar from "./SpaceDispatchBar.vue";
import TextBlock from "./TextBlock.vue";
import ToolTimeline from "./ToolTimeline.vue";

const space = computed(() => activeSpace.value);
const sessionId = computed(() => store.activeSpaceSessionId);
const leadMember = computed(() => activeSpaceMembersLive.value.find((m) => m.isLead) ?? null);
const workerMembers = computed(() => activeSpaceMembersLive.value.filter((m) => !m.isLead));
const memberGroups = computed(() => groupSpaceInstances(workerMembers.value));
const totalCount = computed(() => memberGroups.value.length + (leadMember.value ? 1 : 0));
const labelOf = (ref: SpaceActorRef) => spaceActorLabel(ref, activeSpaceNumberedBots.value);
const isBusy = (m: SpaceMemberLive) => m.status === "running" || m.status === "connecting";
const busyCount = (g: SpaceInstanceGroup<SpaceMemberLive>) => g.instances.filter(isBusy).length;
const anyCancelling = computed(() => activeSpaceMembersLive.value.some((m) => Boolean(m.cancelling)));
const runningCount = computed(
  () => activeSpaceMembersLive.value.filter((m) => m.status === "running" || m.status === "connecting").length,
);

const expandedQueues = ref(new Set<string>());

function queuedFor(m: SpaceMemberLive): SpaceQueuedTask[] {
  const actorId = spaceActorId(m);
  return activeSpaceQueuedTasks.value.filter((q) => spaceActorId(q) === actorId);
}

function visibleQueuedFor(m: SpaceMemberLive): SpaceQueuedTask[] {
  const list = queuedFor(m);
  if (list.length <= 2 || expandedQueues.value.has(spaceActorId(m))) return list;
  return list.slice(0, 2);
}

function toggleQueueExpand(actorId: string) {
  const next = new Set(expandedQueues.value);
  if (next.has(actorId)) next.delete(actorId);
  else next.add(actorId);
  expandedQueues.value = next;
}

function isSystemQueueTask(qt: SpaceQueuedTask): boolean {
  return qt.source === "callback" || qt.source === "summarize";
}

async function onCancelQueued(qt: SpaceQueuedTask) {
  if (!space.value || !sessionId.value) return;
  try {
    await cancelSpaceQueuedTask(space.value.id, sessionId.value, spaceActorId(qt), qt.runId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onSteerQueued(qt: SpaceQueuedTask) {
  if (!space.value || !sessionId.value) return;
  try {
    await steerSpaceQueuedTask(space.value.id, sessionId.value, spaceActorId(qt), qt.runId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onInterruptQueued(qt: SpaceQueuedTask) {
  if (!space.value || !sessionId.value) return;
  try {
    await interruptSpaceQueuedTask(space.value.id, sessionId.value, spaceActorId(qt), qt.runId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function onSpawnQueued(qt: SpaceQueuedTask) {
  if (!space.value || !sessionId.value) return;
  try {
    await spawnSpaceQueuedTask(space.value.id, sessionId.value, spaceActorId(qt), qt.runId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

// Floating chat-style execution detail modal: all runs of one instance in this
// session, or of every instance of a member together.
const inspectBotId = computed<string | null>({
  get: () => store.spaceInspectBotId,
  set: (v) => {
    store.spaceInspectBotId = v;
  },
});
const inspectScroller = ref<MessageScrollerRef | null>(null);
const inspectFollowing = ref(true);
const inspectCanScroll = ref(false);
let inspectJumpLockUntil = 0;

const INSPECT_INITIAL_TURNS = 10;
const INSPECT_LOAD_MORE_STEP = 15;
const inspectRenderLimit = ref(INSPECT_INITIAL_TURNS);

type BotRunItem = Extract<SpaceItem, { kind: "bot_run" }>;

const botRuns = computed(() =>
  (activeSpaceTranscript.value?.items ?? []).filter((it): it is BotRunItem => it.kind === "bot_run"),
);

/** Set while the dialog shows every instance of this member. */
const inspectAllBotId = computed(() => (inspectBotId.value ? allSpaceInstancesBot(inspectBotId.value) : null));

const inspectMember = computed<SpaceMemberLive | null>(() => {
  const id = inspectBotId.value;
  if (!id) return null;
  const members = activeSpaceMembersLive.value;
  const mainOf = (botId: string) => members.find((m) => m.botId === botId && !m.workerId) ?? null;
  if (inspectAllBotId.value) return mainOf(inspectAllBotId.value);
  const live = members.find((m) => spaceActorId(m) === id);
  if (live) return live;
  // A closed instance has no live row any more, but its runs can still be read.
  const run = botRuns.value.find((it) => spaceActorId(it) === id);
  const main = run && mainOf(run.botId);
  if (!run || !main) return null;
  const { botId, botName, agentId, agentName, model, modelValue, thought, thoughtValue } = main;
  return {
    botId, botName, agentId, agentName, model, modelValue, thought, thoughtValue,
    workerId: run.workerId, instanceName: run.instanceName, isLead: false, status: "idle",
  };
});

// The dialog is owned by the user's click (inspectBotId), not by the derived
// live row: keep the last known member so roster/live-list churn (pushes
// rebuild that list several times per second while a bot runs) can neither
// close the modal nor blank its body mid-stream.
const inspectMemberStable = ref<SpaceMemberLive | null>(null);
watch(
  inspectMember,
  (m) => {
    if (m) inspectMemberStable.value = m;
    else if (!inspectBotId.value) inspectMemberStable.value = null;
  },
  { immediate: true },
);
const inspectDisplay = computed<SpaceMemberLive | null>(() => inspectMember.value ?? inspectMemberStable.value);

const inspectInstances = computed(() =>
  inspectDisplay.value ? spaceInstancesOf(inspectDisplay.value.botId, activeSpaceMembersLive.value, botRuns.value) : [],
);
const inspectScopeOptions = computed(() =>
  inspectInstances.value.length < 2
    ? []
    : [
        { label: "全部", value: allSpaceInstancesId(inspectInstances.value[0].botId ?? "") },
        ...inspectInstances.value.map((ref) => ({ label: `#${spaceInstanceSlot(ref)}`, value: spaceActorId(ref) })),
      ],
);
const inspectBusyCount = computed(
  () => activeSpaceMembersLive.value.filter((m) => m.botId === inspectAllBotId.value && isBusy(m)).length,
);

interface InspectTurn {
  run: BotRunItem;
  promptText: string;
  promptFrom: "user" | "lead" | "system";
  promptSenderName: string;
  promptTime?: number;
}

function runsOfActor(actorId: string): BotRunItem[] {
  return botRuns.value.filter((it) => spaceActorId(it) === actorId);
}

const dispatchTaskByRunId = computed(() => {
  const map = new Map<string, string>();
  const all = activeSpaceTranscript.value?.items ?? [];
  for (const it of all) {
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

const inspectTurns = computed<InspectTurn[]>(() => {
  if (!inspectDisplay.value) return [];
  const all = activeSpaceTranscript.value?.items ?? [];
  const allBotId = inspectAllBotId.value;
  const actorId = spaceActorId(inspectDisplay.value);
  const fullTasks = dispatchTaskByRunId.value;
  const out: InspectTurn[] = [];

  for (let i = 0; i < all.length; i++) {
    const it = all[i];
    if (it.kind !== "bot_run" || (allBotId ? it.botId !== allBotId : spaceActorId(it) !== actorId)) continue;

    if (it.source === "dispatch") {
      const fullTask = fullTasks.get(it.id);
      const taskText = fullTask && fullTask.length >= (it.task?.length ?? 0) ? fullTask : it.task;
      if (taskText) {
        out.push({
          run: it,
          promptText: taskText,
          promptFrom: "lead",
          promptSenderName: it.dispatchedBy || leadMember.value?.botName || "超管",
          promptTime: it.startedAt,
        });
        continue;
      }
    }

    if (it.source === "handoff") {
      out.push({
        run: it,
        promptText: it.task || "成员通过 space_wake 请求你接手",
        promptFrom: "system",
        promptSenderName: it.dispatchedBy || "空间成员",
        promptTime: it.startedAt,
      });
      continue;
    }

    if (it.source === "callback") {
      out.push({
        run: it,
        promptText: "成员子任务已全部执行完毕，请汇总结果并回应用户",
        promptFrom: "system",
        promptSenderName: "系统汇总",
        promptTime: it.startedAt,
      });
      continue;
    }

    // For mention / lead runs, locate the nearest preceding user message in the transcript
    let userPrompt = "";
    let userTime: number | undefined;
    for (let j = i - 1; j >= 0; j--) {
      const prev = all[j];
      if (prev.kind === "user") {
        userPrompt = userText(prev.blocks).trim();
        userTime = prev.t;
        break;
      }
    }
    out.push({
      run: it,
      promptText: userPrompt,
      promptFrom: "user",
      promptSenderName: "你",
      promptTime: userTime ?? it.startedAt,
    });
  }
  return out;
});

const inspectStreaming = computed(() => inspectTurns.value.some((t) => !t.run.end));
const inspectHiddenCount = computed(() => Math.max(0, inspectTurns.value.length - inspectRenderLimit.value));
const visibleInspectTurns = computed(() =>
  inspectHiddenCount.value > 0 ? inspectTurns.value.slice(inspectHiddenCount.value) : inspectTurns.value,
);

const inspectScrollerItems = computed<MessageScrollerItem[]>(() =>
  inspectTurns.value.map((turn, i) => {
    const prompt = turn.promptText.replace(/\s+/g, " ").trim();
    const reply = spaceBotAnswerText(turn.run).replace(/\s+/g, " ").trim();
    const fallbackTitle = turn.promptSenderName ? `${turn.promptSenderName} · 第 ${i + 1} 条` : `第 ${i + 1} 条记录`;
    const fallbackDesc = !turn.run.end ? "执行中…" : timeOnlyText(turn.run.startedAt) || undefined;
    return {
      id: turn.run.id,
      title: prompt ? (prompt.length > 36 ? `${prompt.slice(0, 36)}…` : prompt) : fallbackTitle,
      description: reply ? (reply.length > 56 ? `${reply.slice(0, 56)}…` : reply) : fallbackDesc,
    };
  }),
);

function onInspectFollowUpdate(next: boolean) {
  if (next && performance.now() < inspectJumpLockUntil) return;
  inspectFollowing.value = next;
}

function pauseInspectFollowOnTimelineInteract(target: EventTarget | null) {
  const el = target instanceof Element ? target : null;
  if (!el?.closest(".xc-tool-timeline")) return;
  inspectJumpLockUntil = performance.now() + 450;
  inspectFollowing.value = false;
  inspectScroller.value?.setFollowing(false);
}

function onInspectScrollerPointerDown(e: PointerEvent) {
  pauseInspectFollowOnTimelineInteract(e.target);
}

function onInspectScrollerKeyDown(e: KeyboardEvent) {
  if (e.key === "Enter" || e.key === " ") {
    pauseInspectFollowOnTimelineInteract(e.target);
  }
}

async function loadOlderInspectTurns(count = INSPECT_LOAD_MORE_STEP) {
  if (inspectHiddenCount.value <= 0) return;
  const vp = inspectScroller.value?.viewportElement;
  const prevHeight = vp?.scrollHeight ?? 0;
  const prevTop = vp?.scrollTop ?? 0;
  inspectRenderLimit.value += count;
  await nextTick();
  if (vp) {
    const delta = vp.scrollHeight - prevHeight;
    if (delta > 0) vp.scrollTop = prevTop + delta;
  }
  updateInspectScrollable();
}

async function ensureInspectTurnRendered(runId: string | number) {
  const id = String(runId);
  const idx = inspectTurns.value.findIndex((t) => t.run.id === id);
  if (idx >= 0 && idx < inspectHiddenCount.value) {
    inspectRenderLimit.value = inspectTurns.value.length - idx;
    await nextTick();
  }
}

function scrollToInspectTurnStart(runId: string | number, smooth = true) {
  const vp = inspectScroller.value?.viewportElement;
  const content = inspectScroller.value?.contentElement;
  if (!vp || !content) return;
  const id = String(runId);
  const turnEl = Array.from(content.querySelectorAll<HTMLElement>("[data-message-id]")).find(
    (el) => el.getAttribute("data-message-id") === id,
  );
  if (!turnEl) return;
  const anchorEl = turnEl.querySelector<HTMLElement>(".mine") ?? turnEl;
  const vpRect = vp.getBoundingClientRect();
  const elRect = anchorEl.getBoundingClientRect();
  const maxTop = Math.max(0, vp.scrollHeight - vp.clientHeight);
  const targetTop = Math.min(maxTop, Math.max(0, vp.scrollTop + elRect.top - vpRect.top - 16));
  const atBottom = maxTop - targetTop <= 56;
  const behavior = applyViewportScroll(vp, targetTop, { smooth, content });

  if (!atBottom) {
    inspectJumpLockUntil = performance.now() + (behavior === "smooth" ? 400 : 100);
    inspectFollowing.value = false;
    inspectScroller.value?.setFollowing(false);
  } else {
    inspectJumpLockUntil = 0;
  }
}

let inspectJumpSeq = 0;

function onInspectRailItemSelect(id: string | number) {
  const seq = ++inspectJumpSeq;
  void ensureInspectTurnRendered(id)
    .then(() => nextTick())
    .then(() => {
      if (seq !== inspectJumpSeq) return;
      scrollToInspectTurnStart(id, false);
    });
}

function openInspect(m: SpaceMemberLive) {
  if (!canInspect(m)) return;
  inspectBotId.value = spaceActorId(m);
  inspectRenderLimit.value = INSPECT_INITIAL_TURNS;
  inspectJumpLockUntil = 0;
  inspectJumpSeq++;
  inspectFollowing.value = true;
  void nextTick(() => {
    inspectScroller.value?.scrollToEnd({ behavior: "auto" });
    if (inspectScroller.value?.viewportElement) {
      nudgeWebKitPaint(inspectScroller.value.viewportElement, inspectScroller.value.contentElement);
    }
    updateInspectScrollable();
  });
}

function canInspect(m: SpaceMemberLive): boolean {
  return isBusy(m) || runsOfActor(spaceActorId(m)).length > 0;
}

function openInspectGroup(g: SpaceInstanceGroup<SpaceMemberLive>) {
  if (g.instances.some(canInspect)) inspectBotId.value = allSpaceInstancesId(g.botId);
}

function updateInspectScrollable() {
  const vp = inspectScroller.value?.viewportElement;
  if (!vp) {
    inspectCanScroll.value = false;
    return;
  }
  const scrollable = vp.scrollHeight - vp.clientHeight > 40;
  inspectCanScroll.value = scrollable;
  if (!scrollable && !inspectFollowing.value) {
    inspectFollowing.value = true;
  }
}

watch(
  () => [inspectBotId.value, activeSpaceTranscript.value?.version, inspectTurns.value.length],
  () => {
    if (!inspectBotId.value) return;
    void nextTick(() => updateInspectScrollable());
  },
);

watch(
  inspectBotId,
  (id, prev) => {
    if (!id || id === prev) return;
    inspectRenderLimit.value = INSPECT_INITIAL_TURNS;
    inspectJumpLockUntil = 0;
    inspectJumpSeq++;
    inspectFollowing.value = true;
    void nextTick(() => {
      inspectScroller.value?.scrollToEnd({ behavior: "auto" });
      if (inspectScroller.value?.viewportElement) {
        nudgeWebKitPaint(inspectScroller.value.viewportElement, inspectScroller.value.contentElement);
      }
      updateInspectScrollable();
    });
  },
);

// Watch the primitive IDs via separate getters so `space_meta` pushes replacing
// `store.spaces[id]` (same space id, new object ref) never close the dialog.
watch(
  [() => store.activeSpaceId, () => store.activeSpaceSessionId],
  ([nextSpace, nextSess], [prevSpace, prevSess]) => {
    if (nextSpace !== prevSpace || nextSess !== prevSess) {
      inspectBotId.value = null;
    }
  },
);

type InspectRenderBlock =
  | { kind: "process"; id: string; segments: Segment[]; isLast: boolean }
  | { kind: "plan"; id: string; entries: Extract<Segment, { kind: "plan" }>["entries"] }
  | { kind: "text"; id: string; text: string; isLast: boolean }
  | { kind: "dispatch"; id: string; dispatches: Extract<Segment, { kind: "dispatch" }>["dispatches"] }
  | { kind: "notice"; id: string; level: Extract<Segment, { kind: "notice" }>["level"]; text: string };

function renderInspectBlocks(run: BotRunItem): InspectRenderBlock[] {
  const segs = run.segments;
  const blocks: InspectRenderBlock[] = [];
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
    } else if (seg.kind === "plan") {
      if (seg.entries.length > 0) {
        flushBuf(false);
        blocks.push({ kind: "plan", id: seg.id, entries: seg.entries });
      }
    } else if (seg.kind === "text") {
      const cleaned = cleanText(seg, !run.end && i === segs.length - 1);
      if (cleaned) {
        flushBuf(false);
        blocks.push({ kind: "text", id: seg.id, text: cleaned, isLast: i === segs.length - 1 });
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

function inspectPendingDispatchNames(run: BotRunItem): string[] | null {
  if (run.end) return null;
  if (run.segments.some((s) => s.kind === "dispatch" && s.dispatches.length > 0)) return null;
  for (let i = run.segments.length - 1; i >= 0; i--) {
    const seg = run.segments[i];
    if (seg.kind !== "text") continue;
    const rawTargets = extractPendingSpaceDispatch(seg.text);
    if (rawTargets === null) return null;
    const resolved: string[] = [];
    const seen = new Set<string>();
    for (const raw of rawTargets) {
      const match = activeSpaceMembersLive.value.find(
        (m) => m.botId === raw || m.botName === raw || m.botName.toLowerCase() === raw.toLowerCase(),
      );
      const display = match?.botName || raw;
      if (display && !seen.has(display)) {
        seen.add(display);
        resolved.push(display);
      }
    }
    return resolved;
  }
  return null;
}

function hasInspectRunOutput(run: BotRunItem): boolean {
  return renderInspectBlocks(run).length > 0 || inspectPendingDispatchNames(run) !== null;
}

const inspectWaitingPhrase = useThinkingPhrase(
  computed(() => Boolean(inspectBotId.value) && inspectTurns.value.some((t) => !t.run.end && !hasInspectRunOutput(t.run))),
);

function cleanText(seg: Extract<Segment, { kind: "text" }>, streaming = false): string {
  return streaming ? stripStreamingSpaceDispatch(seg.text) : stripSpaceDispatchBlocks(seg.text);
}

function inspectDispatchRun(runId?: string): BotRunItem | null {
  if (!runId) return null;
  const all = activeSpaceTranscript.value?.items ?? [];
  const found = all.find((it): it is BotRunItem => it.kind === "bot_run" && it.id === runId);
  return found ?? null;
}

function inspectDispatchState(runId?: string): SpaceDispatchRunState | undefined {
  if (!runId) return undefined;
  const run = inspectDispatchRun(runId);
  if (!run) return "pending";
  if (!run.end) return "running";
  return run.end.stopReason === "end_turn" ? "done" : "failed";
}

function inspectDispatchDuration(runId?: string): string {
  const run = inspectDispatchRun(runId);
  return run ? runDurationText(run) : "";
}

const inspectMentionKey = computed(() =>
  activeSpaceMembersLive.value
    .map((m) => spaceActorName(m).trim())
    .filter(Boolean)
    .sort()
    .join("\u0000"),
);
const inspectMarkdownConfig = computed(() =>
  createSpaceMarkdownConfig(inspectMentionKey.value ? inspectMentionKey.value.split("\u0000") : []),
);

provide(spaceMarkdownKey, {
  resolveMention(name: string, runId?: string): SpaceMentionInfo | null {
    if (name === "你" || name === "用户") {
      return { kind: "you", name };
    }
    const member =
      activeSpaceMembersLive.value.find((m) => spaceActorName(m) === name) ??
      activeSpaceMembersLive.value.find((m) => spaceActorName(m).toLowerCase() === name.toLowerCase());
    if (!member) return null;

    let task: string | undefined;
    let state: SpaceDispatchRunState | undefined;
    if (runId) {
      const ownerRun = inspectDispatchRun(runId);
      if (ownerRun) {
        for (let i = ownerRun.segments.length - 1; i >= 0; i--) {
          const seg = ownerRun.segments[i];
          if (seg.kind !== "dispatch") continue;
          const entry =
            seg.dispatches.find((d) => spaceActorId(d) === spaceActorId(member)) ??
            seg.dispatches.find((d) => !member.workerId && d.botId === member.botId);
          if (entry) {
            task = entry.task;
            state = inspectDispatchState(entry.runId);
            break;
          }
        }
      }
    }
    if (!state && (member.status === "running" || member.status === "connecting")) {
      state = "running";
    }

    return {
      kind: "member",
      name: spaceActorName(member),
      botId: spaceActorId(member),
      avatar: avatarOf(member.botId),
      description: botById(member.botId)?.description,
      task,
      state,
    };
  },
  onSelectMention(info: SpaceMentionInfo) {
    if (info.botId) inspectBotId.value = info.botId;
  },
});

function timeOnlyText(t?: number): string {
  if (!t) return "";
  const d = new Date(t);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

function runDurationText(run: BotRunItem): string {
  const d = run.end?.durationMs;
  if (!d || d < 1000) return "";
  const s = Math.round(d / 1000);
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`;
}

function runActionItems(run: BotRunItem): ActionItemType[] {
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

// Lazily probe model metadata for member agents that have not been cached yet,
// so default model names render cleanly even before a session connects.
watch(
  () => [space.value?.id, activeSpaceMembersLive.value.map((m) => m.agentId).join(",")],
  () => {
    const seen = new Set<string>();
    for (const m of activeSpaceMembersLive.value) {
      if (!m.agentId || seen.has(m.agentId)) continue;
      seen.add(m.agentId);
      if (!store.cachedModels[m.agentId] && !store.probingModels[m.agentId]) {
        void probeModels(m.agentId, space.value?.cwd || "");
      }
    }
  },
  { immediate: true },
);

function avatarOf(botId: string): string {
  if (botId === LEADER_BOT_ID) return space.value?.leaderAvatar || "";
  return botById(botId)?.avatar || "";
}

function providerNameOf(m: SpaceMemberLive): string {
  if (m.agentName) return m.agentName;
  if (!m.agentId) return "";
  return store.agents.find((a) => a.id === m.agentId)?.name || m.agentId;
}

function memberAgentOverridden(m: SpaceMemberLive): boolean {
  if (m.botId === LEADER_BOT_ID) return false;
  const bot = botById(m.botId);
  return Boolean(bot && m.agentId && m.agentId !== bot.agentId);
}

function modelLabelOf(m: SpaceMemberLive): string {
  const overrideVal = space.value?.memberOverrides?.[m.botId]?.modelValue || "";
  const agentOverridden = memberAgentOverridden(m);
  const configured =
    m.botId === LEADER_BOT_ID
      ? space.value?.leaderModelValue || ""
      : overrideVal || (agentOverridden ? "" : botById(m.botId)?.modelValue || "");
  const primary = m.modelValue || configured || m.model || "";
  if (primary) {
    return m.agentId ? resolveModelLabel(store.cachedModels[m.agentId], primary) : primary;
  }
  if (agentOverridden) return "Agent 默认";
  const cachedCur = m.agentId ? store.cachedModels[m.agentId]?.currentValue : undefined;
  if (typeof cachedCur === "string" && cachedCur) {
    return resolveModelLabel(store.cachedModels[m.agentId], cachedCur);
  }
  return "默认模型";
}

function thoughtInfoOf(m: SpaceMemberLive): { value: string; label: string; tier: string } | null {
  const overrideVal = space.value?.memberOverrides?.[m.botId]?.thoughtValue || "";
  const agentOverridden = memberAgentOverridden(m);
  const configured =
    m.botId === LEADER_BOT_ID
      ? space.value?.leaderThoughtValue || ""
      : overrideVal || (agentOverridden ? "" : botById(m.botId)?.thoughtValue || "");
  const raw = m.thoughtValue || configured || m.thought || "";
  if (!raw) return null;
  const label = m.agentId ? resolveThoughtLabel(store.cachedThoughts[m.agentId], raw) : raw;
  return { value: raw, label, tier: effortTierOf(raw) };
}

function presenceDotClass(m: SpaceMemberLive): string {
  if (m.pending && m.pending > 0) return "bg-warn animate-xc-pulse";
  if (m.status === "running" || m.status === "connecting") return "bg-ok animate-xc-pulse";
  if (m.status === "error") return "bg-err";
  if (m.status === "ready") return "bg-ok";
  return "bg-ink-3/50";
}

function statusText(m: SpaceMemberLive): string {
  if (m.cancelling) return "停止中…";
  if (m.pending && m.pending > 0) return "待确认权限";
  if (m.sleeping) return "休眠中";
  switch (m.status) {
    case "running":
      return "执行中";
    case "connecting":
      return "连接中";
    case "error":
      return "执行出错";
    case "ready":
      return "在线";
    default:
      return "待命";
  }
}

function statusTone(m: SpaceMemberLive): string {
  if (m.cancelling) return "text-err";
  if (m.pending && m.pending > 0) return "text-warn";
  if (m.status === "running" || m.status === "connecting") return "text-ok";
  if (m.status === "error") return "text-err";
  return "text-ink-3";
}

function canStop(m: SpaceMemberLive): boolean {
  return m.status === "running" || m.status === "connecting" || (m.queued ?? 0) > 0;
}

async function onStopBot(botId: string, name: string) {
  if (!space.value || !sessionId.value) return;
  try {
    await cancelSpaceBot(space.value.id, sessionId.value, botId);
    message.success(`已停止 @${name}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

/** Same rule as the host: nothing running, queued or waiting for the user. */
function canClose(m: SpaceMemberLive): boolean {
  return Boolean(m.workerId) && !canStop(m) && !m.pending;
}

const closingIds = ref(new Set<string>());

async function onCloseWorker(m: SpaceMemberLive) {
  const id = m.workerId;
  if (!id || !space.value || !sessionId.value || closingIds.value.has(id)) return;
  closingIds.value.add(id);
  try {
    await closeSpaceWorker(space.value.id, sessionId.value, id);
    message.success(`已关闭 ${labelOf(m)}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    closingIds.value.delete(id);
  }
}

function requestSpawn(g: SpaceInstanceGroup<SpaceMemberLive>) {
  if (sessionId.value) store.spaceSpawnRequest = { sessionId: sessionId.value, botName: g.main.botName };
}

async function onStopAll() {
  if (!space.value || !sessionId.value) return;
  try {
    await cancelSpaceSession(space.value.id, sessionId.value);
    message.success("已停止全部成员");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}
</script>

<template>
  <div v-if="space" class="flex-1 min-h-0 flex flex-col">
    <!-- Header -->
    <div class="flex-none flex items-center gap-2 px-3.5 py-2.5 border-0 border-b border-solid border-line">
      <div class="flex items-center gap-1.5 min-w-0">
        <span class="text-[12.5px] fw-600 text-ink">频道成员</span>
        <span class="text-[11px] font-mono text-ink-3 px-1.5 py-[1px] rounded-full bg-hover">{{ totalCount }}</span>
      </div>
      <span class="flex-1" />
      <SpaceStopButton
        v-if="runningCount > 0"
        variant="pill"
        :label="anyCancelling ? '强制停止' : `停止全部 (${runningCount})`"
        :cancelling="anyCancelling"
        @stop="onStopAll"
      />
    </div>

    <!-- Grouped Member List -->
    <div class="flex-1 min-h-0 overflow-y-auto px-2.5 py-2 flex flex-col gap-3">
      <!-- Lead Section -->
      <div v-if="leadMember" class="flex flex-col gap-1">
        <div class="px-1.5 flex items-center gap-1.5 text-[10.5px] fw-600 uppercase tracking-[0.04em] text-ink-3">
          <Icon icon="lucide:crown" :width="11" :height="11" class="text-warn" />
          <span>空间超管</span>
        </div>
        <div
          class="group/card flex items-start gap-2.5 px-2 py-2 rounded-[10px] border border-solid transition-colors duration-130"
          :class="[
            canStop(leadMember)
              ? 'bg-ok-soft/35 border-ok/25 hover:border-ok/45'
              : 'bg-surface/55 border-line/70 hover:bg-hover/70',
            canInspect(leadMember) ? 'cursor-pointer' : '',
          ]"
          :title="canInspect(leadMember) ? '点击查看全部思维链与详细对话记录' : undefined"
          @click="openInspect(leadMember)"
        >
          <div class="relative flex-none mt-[1px]">
            <div class="w-[32px] h-[32px] grid place-items-center overflow-visible">
              <BotAvatar
                :avatar="avatarOf(leadMember.botId)"
                :name="leadMember.botName"
                :size="28"
                :state="stateForLiveStatus(leadMember.status, (leadMember.pending ?? 0) > 0)"
                :halo="false"
              />
            </div>
            <span
              class="absolute -right-[2px] -bottom-[2px] w-[9px] h-[9px] rounded-full border-2 border-solid border-[var(--bg-sidebar)]"
              :class="presenceDotClass(leadMember)"
            />
          </div>

          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-1.5 min-w-0">
              <span class="text-[13px] fw-600 text-ink truncate">{{ leadMember.botName }}</span>
              <span class="px-1.5 h-[16px] rounded-[4px] bg-warn-soft text-warn text-[9.5px] fw-600 inline-flex items-center flex-none">
                超管
              </span>
            </div>
            <div class="flex items-center gap-1.5 mt-0.5 text-[11px] leading-[15px] min-w-0">
              <span :class="statusTone(leadMember)" class="flex-none fw-520">{{ statusText(leadMember) }}</span>
              <span v-if="(leadMember.queued ?? 0) > 0" class="text-ink-3 flex-none">· 排队 {{ leadMember.queued }}</span>
            </div>
            <div
              class="flex items-center gap-1.5 mt-1 text-[11px] leading-[15px] text-ink-3 min-w-0"
              :title="`${providerNameOf(leadMember)} · ${modelLabelOf(leadMember)}`"
            >
              <ProviderIcon
                v-if="leadMember.agentId"
                :id="leadMember.agentId"
                :name="providerNameOf(leadMember)"
                :size="12"
                class="flex-none opacity-85"
              />
              <span class="flex-none text-ink-2">{{ providerNameOf(leadMember) }}</span>
              <span class="opacity-50 flex-none">·</span>
              <span class="font-mono text-[10.5px] text-ink-3 truncate">{{ modelLabelOf(leadMember) }}</span>
              <template v-if="thoughtInfoOf(leadMember)">
                <span class="opacity-50 flex-none">·</span>
                <span
                  class="inline-flex items-center gap-1 flex-none text-[10.5px] text-ink-3"
                  :title="`思考强度：${thoughtInfoOf(leadMember)!.label}`"
                >
                  <span class="effort-dot !w-[5.5px] !h-[5.5px]" :class="`tier-${thoughtInfoOf(leadMember)!.tier}`" />
                  <span>{{ thoughtInfoOf(leadMember)!.label }}</span>
                </span>
              </template>
            </div>
            <div v-if="leadMember.task" class="mt-1 text-[11px] leading-[15px] text-ink-2 truncate" :title="leadMember.task">
              {{ leadMember.task }}
            </div>
            <div
              v-if="queuedFor(leadMember).length > 0"
              class="mt-1.5 pt-1.5 border-0 border-t border-solid border-line/70 flex flex-col gap-1"
              @click.stop
            >
              <div
                v-for="qt in visibleQueuedFor(leadMember)"
                :key="qt.runId"
                class="group/qrow flex items-center gap-1.5 min-w-0 rounded-[6px] px-1.5 py-[3px] bg-hover/65 text-[11px] leading-[15px]"
              >
                <span class="px-1 py-[0.5px] rounded-[4px] bg-surface border border-solid border-line/80 text-ink-3 text-[9.5px] flex-none">
                  {{ spaceQueueSourceLabel(qt.source, qt.dispatchedBy) }}
                </span>
                <span class="flex-1 min-w-0 truncate text-ink-2" :title="spaceQueuePreviewText(qt)">
                  {{ spaceQueuePreviewText(qt) }}
                </span>
                <div class="inline-flex items-center gap-[1px] flex-none">
                  <Tooltip v-if="queuedFor(leadMember).length > 1" title="置顶：下一轮优先执行" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                      aria-label="置顶"
                      @click="onSteerQueued(qt)"
                    >
                      <Icon icon="lucide:arrow-up-to-line" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                  <Tooltip v-if="!isSystemQueueTask(qt)" title="立即打断当前轮执行" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                      aria-label="立即打断执行"
                      @click="onInterruptQueued(qt)"
                    >
                      <Icon icon="lucide:zap" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                  <Tooltip title="取消此待处理项" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-err-soft hover:text-err"
                      aria-label="取消"
                      @click="onCancelQueued(qt)"
                    >
                      <Icon icon="lucide:x" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                </div>
              </div>
              <button
                v-if="queuedFor(leadMember).length > 2"
                type="button"
                class="self-start border-0 bg-transparent px-1 py-0 text-[10.5px] text-ink-3 cursor-pointer hover:text-ink"
                @click="toggleQueueExpand(spaceActorId(leadMember))"
              >
                {{ expandedQueues.has(spaceActorId(leadMember)) ? "收起待办" : `展开其余 ${queuedFor(leadMember).length - 2} 项` }}
              </button>
            </div>
          </div>

          <div class="flex items-center gap-1 flex-none mt-0.5">
            <Tooltip v-if="canInspect(leadMember)" title="查看思维链与详细记录" :mouse-enter-delay="0.3">
              <span class="inline-grid place-items-center w-[22px] h-[22px] rounded-[6px] text-ink-3 opacity-0 group-hover/card:opacity-100 transition-opacity hover:bg-hover hover:text-ink">
                <Icon icon="lucide:eye" :width="12.5" :height="12.5" />
              </span>
            </Tooltip>
            <Tooltip
              v-if="canStop(leadMember)"
              :title="`停止 ${leadMember.botName}${(leadMember.queued ?? 0) > 0 ? '（含排队任务）' : ''}`"
              :mouse-enter-delay="0.35"
            >
              <SpaceStopButton
                :label="`停止 ${leadMember.botName}`"
                :cancelling="Boolean(leadMember.cancelling)"
                @stop="onStopBot(leadMember.botId, leadMember.botName)"
              />
            </Tooltip>
          </div>
        </div>
      </div>

      <!-- Worker Members Section -->
      <div class="flex flex-col gap-1">
        <div class="px-1.5 flex items-center justify-between text-[10.5px] fw-600 uppercase tracking-[0.04em] text-ink-3">
          <span>协作成员 · {{ memberGroups.length }}</span>
        </div>

        <template v-for="g in memberGroups" :key="g.botId">
        <!-- Several instances: member header + one row per instance -->
        <div
          v-if="g.instances.length > 1"
          class="rounded-[10px] border border-solid px-2 py-2 transition-colors duration-130"
          :class="g.instances.some(canStop) ? 'bg-ok-soft/35 border-ok/25' : 'bg-surface/55 border-line/70'"
        >
          <div class="flex items-center gap-2.5 min-w-0">
            <button
              type="button"
              class="flex-1 min-w-0 flex items-center gap-2.5 p-0 border-0 bg-transparent text-left"
              :class="g.instances.some(canInspect) ? 'cursor-pointer' : 'cursor-default'"
              :title="g.instances.some(canInspect) ? '查看全部实例的执行记录' : undefined"
              @click="openInspectGroup(g)"
            >
              <span class="w-[30px] h-[30px] grid place-items-center flex-none">
                <BotAvatar
                  :avatar="avatarOf(g.botId)"
                  :name="g.main.botName"
                  :size="26"
                  :state="stateForLiveStatus(busyCount(g) > 0 ? 'running' : g.main.status, g.instances.some((m) => (m.pending ?? 0) > 0))"
                  :halo="false"
                />
              </span>
              <span class="min-w-0 flex-1">
                <span class="flex items-center gap-1.5 min-w-0">
                  <span class="text-[12.5px] fw-580 text-ink truncate">{{ g.main.botName }}</span>
                  <span
                    class="px-1.5 h-[15px] rounded-full bg-hover text-[10px] font-mono inline-flex items-center flex-none"
                    :class="busyCount(g) > 0 ? 'text-ok' : 'text-ink-3'"
                    :title="`${g.instances.length} 个实例，${busyCount(g)} 个执行中`"
                  >
                    {{ busyCount(g) }}/{{ g.instances.length }}
                  </span>
                </span>
                <span
                  class="flex items-center gap-1.5 mt-0.5 text-[11px] leading-[15px] text-ink-3 min-w-0"
                  :title="`${providerNameOf(g.main)} · ${modelLabelOf(g.main)}`"
                >
                  <ProviderIcon v-if="g.main.agentId" :id="g.main.agentId" :name="providerNameOf(g.main)" :size="12" class="flex-none opacity-85" />
                  <span class="flex-none text-ink-2">{{ providerNameOf(g.main) }}</span>
                  <span class="opacity-50 flex-none">·</span>
                  <span class="font-mono text-[10.5px] truncate">{{ modelLabelOf(g.main) }}</span>
                </span>
              </span>
            </button>
            <Tooltip :title="`新开一个 ${g.main.botName} 并行实例`" :mouse-enter-delay="0.3">
              <button
                type="button"
                class="inline-grid place-items-center w-[22px] h-[22px] p-0 border-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
                :aria-label="`新开 ${g.main.botName} 并行实例`"
                @click="requestSpawn(g)"
              >
                <Icon icon="lucide:plus" :width="13" :height="13" />
              </button>
            </Tooltip>
          </div>

          <div class="mt-1.5 ml-[14px] flex flex-col">
            <div
              v-for="(m, i) in g.instances"
              :key="spaceActorId(m)"
              class="group/row relative flex items-start gap-1.5 pl-[18px] pr-0.5 py-1 rounded-[7px] transition-colors duration-130"
              :class="canInspect(m) ? 'cursor-pointer hover:bg-hover/70' : ''"
              :title="canInspect(m) ? '点击查看该实例的执行记录' : undefined"
              @click="openInspect(m)"
            >
              <!-- Tree rail -->
              <span class="absolute left-0 top-0 w-px bg-line-strong" :class="i === g.instances.length - 1 ? 'h-[13px]' : 'h-full'" aria-hidden="true" />
              <span class="absolute left-0 top-[12px] w-[11px] h-px bg-line-strong" aria-hidden="true" />
              <span class="mt-[6px] w-[6.5px] h-[6.5px] rounded-full flex-none" :class="presenceDotClass(m)" aria-hidden="true" />
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-1.5 text-[11.5px] leading-[18px] min-w-0">
                  <span class="font-mono fw-580 text-ink flex-none">#{{ spaceInstanceSlot(m) }}</span>
                  <span :class="statusTone(m)" class="flex-none text-[11px]">{{ statusText(m) }}</span>
                  <span v-if="(m.queued ?? 0) > 0" class="text-[11px] text-ink-3 flex-none">· 排队 {{ m.queued }}</span>
                </div>
                <div v-if="m.task" class="text-[11px] leading-[15px] text-ink-2 truncate" :title="m.task">{{ m.task }}</div>
                <div
                  v-if="m.worktreeBranch"
                  class="mt-0.5 inline-flex items-center gap-1 max-w-full h-[16px] px-1.5 rounded-[4px] bg-hover text-ink-3 text-[10px] font-mono"
                  :title="`Worktree 分支 ${m.worktreeBranch}\n${m.worktreePath ?? ''}`"
                >
                  <Icon icon="lucide:git-branch" :width="10" :height="10" class="flex-none" />
                  <span class="truncate">{{ m.worktreeBranch }}</span>
                </div>
                <div
                  v-if="queuedFor(m).length > 0"
                  class="mt-1 flex flex-col gap-1"
                  @click.stop
                >
                  <div
                    v-for="qt in visibleQueuedFor(m)"
                    :key="qt.runId"
                    class="flex items-center gap-1.5 min-w-0 rounded-[6px] px-1.5 py-[2.5px] bg-hover/65 text-[10.5px] leading-[14px]"
                  >
                    <span class="px-1 py-[0.5px] rounded-[4px] bg-surface border border-solid border-line/80 text-ink-3 text-[9.5px] flex-none">
                      {{ spaceQueueSourceLabel(qt.source, qt.dispatchedBy) }}
                    </span>
                    <span class="flex-1 min-w-0 truncate text-ink-2" :title="spaceQueuePreviewText(qt)">
                      {{ spaceQueuePreviewText(qt) }}
                    </span>
                    <div class="inline-flex items-center gap-[1px] flex-none">
                      <Tooltip v-if="queuedFor(m).length > 1" title="置顶：下一轮优先执行" :mouse-enter-delay="0.25">
                        <button
                          type="button"
                          class="w-[17px] h-[17px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                          aria-label="置顶"
                          @click="onSteerQueued(qt)"
                        >
                          <Icon icon="lucide:arrow-up-to-line" :width="10.5" :height="10.5" />
                        </button>
                      </Tooltip>
                      <Tooltip v-if="!isSystemQueueTask(qt)" title="立即打断当前任务执行" :mouse-enter-delay="0.25">
                        <button
                          type="button"
                          class="w-[17px] h-[17px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                          aria-label="立即打断执行"
                          @click="onInterruptQueued(qt)"
                        >
                          <Icon icon="lucide:zap" :width="10.5" :height="10.5" />
                        </button>
                      </Tooltip>
                      <Tooltip v-if="!isSystemQueueTask(qt)" title="新开并行实例执行" :mouse-enter-delay="0.25">
                        <button
                          type="button"
                          class="w-[17px] h-[17px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                          aria-label="新开并行执行"
                          @click="onSpawnQueued(qt)"
                        >
                          <Icon icon="lucide:git-branch-plus" :width="10.5" :height="10.5" />
                        </button>
                      </Tooltip>
                      <Tooltip title="取消此排队任务" :mouse-enter-delay="0.25">
                        <button
                          type="button"
                          class="w-[17px] h-[17px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-err-soft hover:text-err"
                          aria-label="取消"
                          @click="onCancelQueued(qt)"
                        >
                          <Icon icon="lucide:x" :width="10.5" :height="10.5" />
                        </button>
                      </Tooltip>
                    </div>
                  </div>
                  <button
                    v-if="queuedFor(m).length > 2"
                    type="button"
                    class="self-start border-0 bg-transparent px-1 py-0 text-[10px] text-ink-3 cursor-pointer hover:text-ink"
                    @click="toggleQueueExpand(spaceActorId(m))"
                  >
                    {{ expandedQueues.has(spaceActorId(m)) ? "收起待办" : `展开其余 ${queuedFor(m).length - 2} 项` }}
                  </button>
                </div>
              </div>
              <Tooltip
                v-if="canStop(m)"
                :title="`停止 ${labelOf(m)}${(m.queued ?? 0) > 0 ? '（含排队任务）' : ''}`"
                :mouse-enter-delay="0.35"
              >
                <SpaceStopButton
                  :label="`停止 ${labelOf(m)}`"
                  :cancelling="Boolean(m.cancelling)"
                  @stop="onStopBot(spaceActorId(m), labelOf(m))"
                />
              </Tooltip>
              <Tooltip
                v-else-if="canClose(m)"
                title="关闭该空闲实例（未合入的 Worktree 会保留）"
                :mouse-enter-delay="0.35"
              >
                <button
                  type="button"
                  class="inline-grid place-items-center w-[22px] h-[22px] p-0 border-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink disabled:opacity-45"
                  :aria-label="`关闭 ${labelOf(m)}`"
                  :disabled="closingIds.has(m.workerId ?? '')"
                  @click.stop="onCloseWorker(m)"
                >
                  <Icon icon="lucide:x" :width="12.5" :height="12.5" />
                </button>
              </Tooltip>
            </div>
          </div>
        </div>

        <!-- Single instance: compact card -->
        <div
          v-for="m in g.instances.length > 1 ? [] : g.instances"
          :key="spaceActorId(m)"
          class="group/card flex items-start gap-2.5 px-2 py-2 rounded-[10px] border border-solid transition-colors duration-130"
          :class="[
            canStop(m)
              ? 'bg-ok-soft/35 border-ok/25 hover:border-ok/45'
              : 'border-transparent hover:bg-hover/60',
            canInspect(m) ? 'cursor-pointer' : '',
          ]"
          :title="canInspect(m) ? '点击查看全部思维链与详细对话记录' : undefined"
          @click="openInspect(m)"
        >
          <div class="relative flex-none mt-[1px]">
            <div class="w-[30px] h-[30px] grid place-items-center overflow-visible">
              <BotAvatar
                :avatar="avatarOf(m.botId)"
                :name="m.botName"
                :size="26"
                :state="stateForLiveStatus(m.status, (m.pending ?? 0) > 0)"
                :halo="false"
              />
            </div>
            <span
              class="absolute -right-[2px] -bottom-[2px] w-[8.5px] h-[8.5px] rounded-full border-2 border-solid border-[var(--bg-sidebar)]"
              :class="presenceDotClass(m)"
            />
          </div>

          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-1.5 min-w-0">
              <span class="text-[12.5px] fw-580 text-ink truncate">{{ m.botName }}</span>
              <span class="px-1 h-[15px] rounded-[4px] bg-hover text-ink-3 text-[9.5px] fw-560 inline-flex items-center flex-none">
                BOT
              </span>
            </div>
            <div class="flex items-center gap-1.5 mt-0.5 text-[11px] leading-[15px] min-w-0">
              <span :class="statusTone(m)" class="flex-none fw-520">{{ statusText(m) }}</span>
              <span v-if="(m.queued ?? 0) > 0" class="text-ink-3 flex-none">· 排队 {{ m.queued }}</span>
            </div>
            <div
              class="flex items-center gap-1.5 mt-1 text-[11px] leading-[15px] text-ink-3 min-w-0"
              :title="`${providerNameOf(m)} · ${modelLabelOf(m)}`"
            >
              <ProviderIcon
                v-if="m.agentId"
                :id="m.agentId"
                :name="providerNameOf(m)"
                :size="12"
                class="flex-none opacity-85"
              />
              <span class="flex-none text-ink-2">{{ providerNameOf(m) }}</span>
              <span class="opacity-50 flex-none">·</span>
              <span class="font-mono text-[10.5px] text-ink-3 truncate">{{ modelLabelOf(m) }}</span>
              <template v-if="thoughtInfoOf(m)">
                <span class="opacity-50 flex-none">·</span>
                <span
                  class="inline-flex items-center gap-1 flex-none text-[10.5px] text-ink-3"
                  :title="`思考强度：${thoughtInfoOf(m)!.label}`"
                >
                  <span class="effort-dot !w-[5.5px] !h-[5.5px]" :class="`tier-${thoughtInfoOf(m)!.tier}`" />
                  <span>{{ thoughtInfoOf(m)!.label }}</span>
                </span>
              </template>
            </div>
            <div v-if="m.task" class="mt-1 text-[11px] leading-[15px] text-ink-2 truncate" :title="m.task">{{ m.task }}</div>
            <div
              v-if="m.worktreeBranch"
              class="mt-1 inline-flex items-center gap-1 max-w-full h-[16px] px-1.5 rounded-[4px] bg-hover text-ink-3 text-[10px] font-mono"
              :title="`Worktree 分支 ${m.worktreeBranch}\n${m.worktreePath ?? ''}`"
            >
              <Icon icon="lucide:git-branch" :width="10" :height="10" class="flex-none" />
              <span class="truncate">{{ m.worktreeBranch }}</span>
            </div>
            <div
              v-if="queuedFor(m).length > 0"
              class="mt-1.5 pt-1.5 border-0 border-t border-solid border-line/70 flex flex-col gap-1"
              @click.stop
            >
              <div
                v-for="qt in visibleQueuedFor(m)"
                :key="qt.runId"
                class="flex items-center gap-1.5 min-w-0 rounded-[6px] px-1.5 py-[3px] bg-hover/65 text-[11px] leading-[15px]"
              >
                <span class="px-1 py-[0.5px] rounded-[4px] bg-surface border border-solid border-line/80 text-ink-3 text-[9.5px] flex-none">
                  {{ spaceQueueSourceLabel(qt.source, qt.dispatchedBy) }}
                </span>
                <span class="flex-1 min-w-0 truncate text-ink-2" :title="spaceQueuePreviewText(qt)">
                  {{ spaceQueuePreviewText(qt) }}
                </span>
                <div class="inline-flex items-center gap-[1px] flex-none">
                  <Tooltip v-if="queuedFor(m).length > 1" title="置顶：下一轮优先执行" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                      aria-label="置顶"
                      @click="onSteerQueued(qt)"
                    >
                      <Icon icon="lucide:arrow-up-to-line" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                  <Tooltip v-if="!isSystemQueueTask(qt)" title="立即打断当前任务执行" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                      aria-label="立即打断执行"
                      @click="onInterruptQueued(qt)"
                    >
                      <Icon icon="lucide:zap" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                  <Tooltip v-if="!isSystemQueueTask(qt)" title="新开并行实例执行" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-surface hover:text-ink"
                      aria-label="新开并行执行"
                      @click="onSpawnQueued(qt)"
                    >
                      <Icon icon="lucide:git-branch-plus" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                  <Tooltip title="取消此排队任务" :mouse-enter-delay="0.25">
                    <button
                      type="button"
                      class="w-[18px] h-[18px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-err-soft hover:text-err"
                      aria-label="取消"
                      @click="onCancelQueued(qt)"
                    >
                      <Icon icon="lucide:x" :width="11" :height="11" />
                    </button>
                  </Tooltip>
                </div>
              </div>
              <button
                v-if="queuedFor(m).length > 2"
                type="button"
                class="self-start border-0 bg-transparent px-1 py-0 text-[10.5px] text-ink-3 cursor-pointer hover:text-ink"
                @click="toggleQueueExpand(spaceActorId(m))"
              >
                {{ expandedQueues.has(spaceActorId(m)) ? "收起待办" : `展开其余 ${queuedFor(m).length - 2} 项` }}
              </button>
            </div>
          </div>

          <div class="flex items-center gap-1 flex-none mt-0.5">
            <Tooltip v-if="canInspect(m)" title="查看思维链与详细记录" :mouse-enter-delay="0.3">
              <span class="inline-grid place-items-center w-[22px] h-[22px] rounded-[6px] text-ink-3 opacity-0 group-hover/card:opacity-100 transition-opacity hover:bg-hover hover:text-ink">
                <Icon icon="lucide:eye" :width="12.5" :height="12.5" />
              </span>
            </Tooltip>
            <Tooltip
              v-if="canStop(m)"
              :title="`停止 ${m.botName}${(m.queued ?? 0) > 0 ? '（含排队任务）' : ''}`"
              :mouse-enter-delay="0.35"
            >
              <SpaceStopButton
                :label="`停止 ${m.botName}`"
                :cancelling="Boolean(m.cancelling)"
                @stop="onStopBot(spaceActorId(m), m.botName)"
              />
            </Tooltip>
          </div>
        </div>
        </template>

        <div
          v-if="memberGroups.length === 0"
          class="rounded-[10px] border border-dashed border-line px-3 py-4 text-center text-[11.5px] text-ink-3"
        >
          暂无其他协作成员，点击下方管理按钮邀请 Bot 加入空间
        </div>
      </div>
    </div>

    <!-- Footer -->
    <div class="flex-none px-3 py-2 border-0 border-t border-solid border-line flex items-center justify-end gap-2">
      <button
        type="button"
        class="inline-flex items-center gap-1 h-[26px] px-2.5 rounded-[7px] border border-solid border-line bg-surface/70 text-[11.5px] fw-530 text-ink-2 cursor-pointer transition-colors hover:bg-surface hover:border-line-strong hover:text-ink flex-none"
        @click="openSpaceDialog(space.id)"
      >
        <Icon icon="lucide:user-plus" :width="12" :height="12" />
        <span>管理成员</span>
      </button>
    </div>

    <!-- Floating Chat-Style Bot Execution Detail Dialog (All Turns + Reasoning Chain + Tool Calls) -->
    <Modal
      :open="Boolean(inspectBotId)"
      :width="740"
      :footer="null"
      :closable="false"
      wrap-class-name="xc-settings-modal"
      centered
      @cancel="inspectBotId = null"
    >
      <div v-if="inspectDisplay" class="flex flex-col h-[min(82dvh,680px)] min-h-[420px] bg-modal overflow-hidden">
        <!-- Modal Header -->
        <header class="flex-none px-5 py-3 border-0 border-b border-solid border-line flex items-center justify-between gap-3">
          <div class="flex items-center gap-2.5 min-w-0">
            <div class="w-[34px] h-[34px] grid place-items-center flex-none">
              <BotAvatar
                :avatar="avatarOf(inspectDisplay.botId)"
                :name="inspectDisplay.botName"
                :size="28"
                :state="stateForLiveStatus(inspectDisplay.status, (inspectDisplay.pending ?? 0) > 0)"
                :animated="inspectStreaming"
                :halo="false"
              />
            </div>
            <div class="min-w-0">
              <div class="flex items-center gap-1.5">
                <span class="text-[14px] fw-600 text-ink truncate">{{ inspectAllBotId ? inspectDisplay.botName : labelOf(inspectDisplay) }}</span>
                <span
                  v-if="inspectDisplay.isLead"
                  class="px-1.5 h-[16px] rounded-[4px] bg-warn-soft text-warn text-[9.5px] fw-600 inline-flex items-center flex-none"
                >
                  超管
                </span>
                <span
                  v-else
                  class="px-1 h-[15px] rounded-[4px] bg-hover text-ink-3 text-[9.5px] fw-560 inline-flex items-center flex-none"
                >
                  BOT
                </span>
                <span
                  v-if="inspectAllBotId"
                  class="text-[11px] fw-530 ml-1"
                  :class="inspectBusyCount > 0 ? 'text-ok' : 'text-ink-3'"
                >
                  {{ inspectBusyCount > 0 ? `${inspectBusyCount} 个实例执行中` : "全部空闲" }}
                </span>
                <span
                  v-else
                  class="inline-flex items-center gap-1 text-[11px] fw-530 ml-1"
                  :class="statusTone(inspectDisplay)"
                >
                  <i class="w-[5.5px] h-[5.5px] rounded-full" :class="presenceDotClass(inspectDisplay)" />
                  <span>{{ statusText(inspectDisplay) }}</span>
                </span>
                <span v-if="inspectTurns.length > 0" class="text-[10.5px] font-mono text-ink-3 ml-1">
                  · {{ inspectTurns.length }} 条记录
                </span>
              </div>
              <div class="flex items-center gap-1.5 mt-0.5 text-[11px] text-ink-3">
                <ProviderIcon
                  v-if="inspectDisplay.agentId"
                  :id="inspectDisplay.agentId"
                  :name="providerNameOf(inspectDisplay)"
                  :size="11.5"
                  class="flex-none opacity-85"
                />
                <span class="text-ink-2">{{ providerNameOf(inspectDisplay) }}</span>
                <span class="opacity-45">·</span>
                <span class="font-mono text-[10.5px]">{{ modelLabelOf(inspectDisplay) }}</span>
              </div>
            </div>
          </div>

          <div class="flex items-center gap-1.5 flex-none">
            <Segmented
              v-if="inspectScopeOptions.length > 0"
              size="small"
              :value="inspectBotId ?? undefined"
              :options="inspectScopeOptions"
              @change="(v) => (inspectBotId = String(v))"
            />
            <SpaceStopButton
              v-if="!inspectAllBotId && canStop(inspectDisplay)"
              variant="pill"
              :label="inspectDisplay.cancelling ? '强制停止' : '停止'"
              :cancelling="Boolean(inspectDisplay.cancelling)"
              @stop="onStopBot(spaceActorId(inspectDisplay), labelOf(inspectDisplay))"
            />
            <button
              type="button"
              class="inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              aria-label="关闭"
              @click="inspectBotId = null"
            >
              <CloseOutlined class="text-[12.5px]" />
            </button>
          </div>
        </header>

        <!-- Chat-Style Scrollable History of All Turns for this Bot -->
        <MessageScroller
          ref="inspectScroller"
          :key="`${space.id}:${sessionId}:${inspectBotId ?? spaceActorId(inspectDisplay)}`"
          :follow="inspectFollowing"
          :smooth="false"
          class="flex-1 min-h-0"
          :busy="inspectStreaming"
          :navigation="inspectScrollerItems.length > 1 ? 'rail' : undefined"
          :items="inspectScrollerItems"
          item-selector="[data-message-id]"
          :back-to-bottom="inspectCanScroll"
          @pointerdown.capture="onInspectScrollerPointerDown"
          @keydown.capture="onInspectScrollerKeyDown"
          @update:follow="onInspectFollowUpdate"
          @rail-item-select="onInspectRailItemSelect"
          @scroll="updateInspectScrollable"
        >
          <div class="px-5 py-4 flex flex-col gap-4">
            <template v-if="inspectTurns.length > 0">
              <div v-if="inspectHiddenCount > 0" class="flex items-center justify-center gap-2 pt-1 pb-1">
                <button
                  type="button"
                  class="h-7 px-3 rounded-full border border-solid border-line-strong bg-surface text-ink-2 text-[12px] cursor-pointer transition-colors duration-140 hover:bg-surface-strong hover:text-ink"
                  @click="loadOlderInspectTurns()"
                >
                  展开更早的 {{ Math.min(inspectHiddenCount, INSPECT_LOAD_MORE_STEP) }} 条（共剩余 {{ inspectHiddenCount }} 条）
                </button>
                <button
                  v-if="inspectHiddenCount > INSPECT_LOAD_MORE_STEP"
                  type="button"
                  class="h-7 px-3 rounded-full border border-solid border-transparent bg-transparent text-ink-3 text-[12px] cursor-pointer transition-colors duration-140 hover:bg-hover hover:text-ink-2"
                  @click="loadOlderInspectTurns(inspectHiddenCount)"
                >
                  全部展开
                </button>
              </div>
              <div
                v-for="(turn, ti) in visibleInspectTurns"
                :key="turn.run.id"
                :data-message-id="turn.run.id"
                class="flex flex-col gap-2"
              >
                <!-- Right-Aligned Trigger / Task Prompt Bubble -->
                <div v-if="turn.promptText" class="mine">
                  <Bubble
                    placement="end"
                    variant="filled"
                    shape="corner"
                    class="xc-user-bubble w-full"
                    :content="turn.promptText"
                  >
                    <template #avatar>
                      <div
                        v-if="turn.promptFrom === 'lead' && leadMember"
                        class="mt-[5px] w-8 h-8 inline-flex items-center justify-center overflow-hidden flex-none"
                        :title="turn.promptSenderName"
                      >
                        <BotAvatar :avatar="avatarOf(leadMember.botId)" :name="leadMember.botName" :size="26" :halo="false" />
                      </div>
                      <div
                        v-else
                        class="mt-[5px] w-8 h-8 rounded-full inline-flex items-center justify-center overflow-hidden flex-none bg-surface border border-solid border-line-strong shadow-card text-ink-2"
                      >
                        <img v-if="turn.promptFrom === 'user' && store.userAvatar" :src="store.userAvatar" alt="我" class="w-full h-full object-cover block" />
                        <Icon v-else-if="turn.promptFrom === 'system'" icon="lucide:git-merge" :width="14" :height="14" />
                        <Icon v-else icon="lucide:user" :width="15" :height="15" />
                      </div>
                    </template>
                    <template #header>
                      <div class="flex items-center justify-end gap-1.5 text-[11px] text-ink-3 mb-0.5">
                        <span>{{ turn.promptFrom === "lead" ? `${turn.promptSenderName} 派发` : turn.promptSenderName }}</span>
                        <span v-if="turn.promptTime" class="font-mono">{{ timeOnlyText(turn.promptTime) }}</span>
                      </div>
                    </template>
                    <template #content>
                      <div class="user-text whitespace-pre-wrap break-words"><span
                        v-if="splitSkillPrefix(turn.promptText).skill"
                        class="xc-skill-chip"
                        :class="{ 'mr-1.5': Boolean(splitSkillPrefix(turn.promptText).rest) }"
                      ><span class="xc-skill-label mono"><span class="xc-skill-slash">/</span><span class="xc-skill-name">{{ splitSkillPrefix(turn.promptText).skill }}</span></span></span>{{ splitSkillPrefix(turn.promptText).rest }}</div>
                    </template>
                  </Bubble>
                </div>

                <!-- Left-Aligned Bot Full Detailed Response Bubble (Reasoning + Tools + Output) -->
                <div class="group/msg min-w-0">
                  <Bubble
                    placement="start"
                    variant="borderless"
                    class="xc-agent-bubble w-full"
                    :content="spaceBotAnswerText(turn.run) || ' '"
                  >
                    <template #avatar>
                      <BotAvatar
                        :avatar="avatarOf(inspectDisplay.botId)"
                        :name="inspectDisplay.botName"
                        :size="32"
                        :state="
                          !turn.run.end
                            ? 'working'
                            : turn.run.end.stopReason === 'error'
                              ? 'sad'
                              : 'idle'
                        "
                        :animated="!turn.run.end"
                        :halo="false"
                        interactive
                      />
                    </template>

                    <template #header>
                      <div class="flex items-center gap-1.5 flex-wrap min-h-8 leading-none">
                        <span class="text-[12.5px] fw-580 text-ink-2">{{ labelOf(turn.run) }}</span>
                        <span class="text-[11px] font-mono text-ink-3">{{ timeOnlyText(turn.run.startedAt) }}</span>
                        <span v-if="!turn.run.end" class="inline-flex items-center gap-1 text-[11px] text-ok fw-530">
                          <span class="w-[5px] h-[5px] rounded-full bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]" />
                          <span>执行中</span>
                        </span>
                      </div>
                    </template>

                    <template #content>
                      <div class="min-w-0">
                        <template v-for="block in renderInspectBlocks(turn.run)" :key="block.id">
                          <ToolTimeline
                            v-if="block.kind === 'process'"
                            :segments="block.segments"
                            :live="!turn.run.end && block.isLast"
                            :space-id="space.id"
                            :session-id="sessionId ?? undefined"
                          />
                          <PlanCard v-else-if="block.kind === 'plan'" :entries="block.entries" class="my-1.5" />
                          <div v-else-if="block.kind === 'text'" class="mb-[6px]">
                            <TextBlock
                              :content="block.text"
                              :streaming="!turn.run.end && block.isLast"
                              :config="inspectMarkdownConfig"
                              :space-run-id="turn.run.id"
                            />
                          </div>
                          <SpaceDispatchBar
                            v-else-if="block.kind === 'dispatch'"
                            :dispatches="block.dispatches"
                            :resolve-state="inspectDispatchState"
                            :resolve-avatar="avatarOf"
                            :resolve-duration="inspectDispatchDuration"
                            :has-reply="(id) => Boolean(inspectDispatchRun(id))"
                            :can-jump="false"
                            @inspect="(actorId) => (inspectBotId = actorId)"
                          />
                          <div
                            v-else-if="block.kind === 'notice'"
                            class="flex items-center gap-[7px] text-[12px] my-1"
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

                        <div
                          v-if="inspectPendingDispatchNames(turn.run) !== null"
                          class="mt-1.5 mb-1 inline-flex items-center gap-2 text-[12px] text-ink-3"
                        >
                          <span class="inline-flex items-center gap-[3px] text-mention">
                            <i class="xc-typing-dot" />
                            <i class="xc-typing-dot" />
                            <i class="xc-typing-dot" />
                          </span>
                          <span v-if="inspectPendingDispatchNames(turn.run)!.length > 0">
                            正在通知
                            <span class="text-mention fw-540">
                              {{ inspectPendingDispatchNames(turn.run)!.map((n) => `@${n}`).join("、") }}
                            </span>
                            接手任务…
                          </span>
                          <span v-else>正在通知成员接手任务…</span>
                        </div>

                        <div
                          v-if="!turn.run.end && !hasInspectRunOutput(turn.run)"
                          class="flex items-center text-[13px] text-ink-3 pt-[2px] pb-[6px]"
                        >
                          <span class="shimmer-text">{{ inspectWaitingPhrase }}</span>
                        </div>

                        <div
                          v-if="turn.run.end && turn.run.end.stopReason !== 'end_turn' && turn.run.end.stopReason !== 'cancelled'"
                          class="flex items-center gap-[7px] text-[12.5px] mt-1 text-err bg-err-soft rounded-[8px] px-[10px] py-[7px]"
                        >
                          <WarningOutlined />
                          <span>{{ turn.run.end.error || `回合结束：${turn.run.end.stopReason}` }}</span>
                        </div>
                        <div
                          v-else-if="turn.run.end?.stopReason === 'cancelled'"
                          class="flex items-center gap-[6px] text-[11.5px] text-ink-3 mt-1"
                        >
                          <Icon icon="lucide:ban" :width="11.5" :height="11.5" />
                          <span>已停止生成</span>
                        </div>
                      </div>
                    </template>

                    <template v-if="turn.run.end && runActionItems(turn.run).length > 0" #footer>
                      <div
                        class="flex items-center gap-1 h-[26px] group-hover/msg:opacity-100"
                        :class="ti === visibleInspectTurns.length - 1 ? 'opacity-72' : 'opacity-0'"
                      >
                        <Actions :items="runActionItems(turn.run)" variant="borderless" class="xc-actions" />
                        <span v-if="runDurationText(turn.run)" class="text-[11px] text-ink-3 ml-1 font-mono">{{ runDurationText(turn.run) }}</span>
                      </div>
                    </template>
                  </Bubble>
                </div>
              </div>
            </template>

            <div
              v-else
              class="flex items-center justify-center gap-2 text-[13px] text-ink-3 py-12"
            >
              <span class="inline-flex gap-[3px]">
                <i class="w-[4.5px] h-[4.5px] rounded-full bg-ink-3 animate-[xc-pulse_1.2s_ease-in-out_infinite]" />
                <i class="w-[4.5px] h-[4.5px] rounded-full bg-ink-3 animate-[xc-pulse_1.2s_ease-in-out_infinite] [animation-delay:0.15s]" />
                <i class="w-[4.5px] h-[4.5px] rounded-full bg-ink-3 animate-[xc-pulse_1.2s_ease-in-out_infinite] [animation-delay:0.3s]" />
              </span>
              <span class="shimmer-text">正在建立连接…</span>
            </div>
          </div>
        </MessageScroller>
      </div>
    </Modal>
  </div>
</template>
