<script setup lang="ts">
import { ThinkingOrb } from "@antdv-next/x-pro";
import type { ThinkingOrbActivity } from "@antdv-next/x-pro";
import { message } from "antdv-next";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { api, inApp, spaceArtifactUrl } from "../api";
import { isSubagentToolCall } from "../overview";
import { activeMeta, activeSpace, openWorkspaceFile } from "../store";
import { vScrollFade } from "../scrollFade";
import { useThinkingPhrase } from "../thinkingPhrases";
import type { Segment } from "../transcript";
import type { SpaceToolDetail, ToolCall } from "../types";
import DiffView from "./DiffView.vue";
import TextBlock from "./TextBlock.vue";
import ToolTrace from "./ToolTrace.vue";
import type { TraceStatus, TraceStep } from "./ToolTrace.vue";

/**
 * Turns a turn's reasoning and tool calls into the shared `ToolTrace`:
 * a summary row, then one row per step in the order the agent ran them.
 * All data work (artifacts, tool details, diffs) stays here; the row grammar
 * lives in ToolTrace.
 */
const props = defineProps<{
  segments: Segment[];
  live: boolean;
  /**
   * `expand` (default): inline collapsible trace (Chat & Bot detail dialog).
   * `open`: compact clickable status row that emits `open` instead of expanding inline (Space main feed).
   */
  clickMode?: "expand" | "open";
  spaceId?: string;
  sessionId?: string;
}>();

const emit = defineEmits<{
  open: [];
}>();

const KIND_META: Record<string, { label: string; activeText: string; icon: string }> = {
  read: { label: "读取", activeText: "正在读取文件", icon: "lucide:file-text" },
  edit: { label: "编辑", activeText: "正在编辑代码", icon: "lucide:file-pen-line" },
  delete: { label: "删除", activeText: "正在清理文件", icon: "lucide:trash-2" },
  move: { label: "移动", activeText: "正在调整文件", icon: "lucide:move" },
  search: { label: "搜索", activeText: "正在搜索内容", icon: "lucide:search" },
  execute: { label: "执行", activeText: "正在执行命令", icon: "lucide:terminal" },
  think: { label: "分析", activeText: "正在深入分析", icon: "lucide:lightbulb" },
  fetch: { label: "抓取", activeText: "正在获取资料", icon: "lucide:globe" },
  switch_mode: { label: "切换模式", activeText: "正在切换模式", icon: "lucide:git-branch" },
};

const KIND_ACTIVITY: Record<string, ThinkingOrbActivity> = {
  read: "searching",
  search: "searching",
  fetch: "searching",
  execute: "working",
  edit: "working",
  move: "working",
  delete: "working",
  switch_mode: "working",
  think: "thinking",
};

type TimelineItem =
  | { kind: "thought"; id: string; text: string; live: boolean; durationSec?: number }
  | { kind: "tool"; id: string; call: ToolCall };

type TraceStepModel = TraceStep & { item: TimelineItem };

const fileName = (p: string) => p.split(/[\\/]/).filter(Boolean).pop() ?? p;

function commandOf(call: ToolCall): string {
  if (call.kind !== "execute" || !call.rawInput) return "";
  const raw = call.rawInput as { command?: unknown; cmd?: unknown };
  if (typeof raw.command === "string") return raw.command.trim();
  if (typeof raw.cmd === "string") return raw.cmd.trim();
  return "";
}

function titleOf(call: ToolCall): string {
  const t = (call.title ?? "").trim();
  if (t) return t;
  const cmd = commandOf(call);
  if (cmd) return cmd;
  return call.kind ? (KIND_META[call.kind]?.label ?? call.kind) : "工具调用";
}

function pathOf(call: ToolCall): string {
  return call.locations?.[0]?.path || diffsOf(call)[0]?.path || "";
}

function openLocation(path?: string) {
  if (!path) return;
  const cwd = activeMeta.value?.cwd || activeSpace.value?.cwd || "";
  if (openWorkspaceFile(path, cwd)) return;
  if (inApp) {
    void api.openLink(path, cwd).catch((err) => message.error(err instanceof Error ? err.message : String(err)));
  }
}

/** DiffView already offers an open-in-tree button, so only plain reads need one here. */
function openPathOf(call: ToolCall): string {
  const path = call.locations?.[0]?.path;
  return path && !hasDiff(call) ? path : "";
}

function diffsOf(call: ToolCall) {
  return (call.content ?? []).filter(
    (c): c is Extract<NonNullable<ToolCall["content"]>[number], { type: "diff" }> => c.type === "diff",
  );
}

function textOutputOf(call: ToolCall): string {
  const text: string[] = [];
  for (const c of call.content ?? []) {
    if (c.type === "content" && c.content.type === "text") {
      const artifactId = c.content.artifactRef?.artifactId;
      const fullText = artifactId ? artifactTexts.value[artifactKey(artifactId)] : undefined;
      const value = fullText ?? c.content.text;
      if (value) text.push(value);
    }
  }
  return text.join("\n").trim().slice(0, 6000);
}

function hasTextOutput(call: ToolCall): boolean {
  for (const c of call.content ?? []) {
    if (c.type === "content" && c.content.type === "text" && c.content.text?.trim()) {
      return true;
    }
  }
  return false;
}

function artifactStateOf(call: ToolCall): "loading" | "error" | undefined {
  for (const content of call.content ?? []) {
    if (content.type !== "content" || content.content.type !== "text") continue;
    const artifactId = content.content.artifactRef?.artifactId;
    if (artifactId && artifactStates.value[artifactKey(artifactId)]) {
      return artifactStates.value[artifactKey(artifactId)];
    }
  }
  return undefined;
}

function hasDiff(call: ToolCall): boolean {
  for (const c of call.content ?? []) {
    if (c.type === "diff") return true;
  }
  return false;
}

function rawInputJsonOf(call: ToolCall): string {
  if (call.rawInput == null) return "";
  if (hasDiff(call) || hasTextOutput(call)) return "";
  if (call.kind === "execute" && commandOf(call)) return "";
  try {
    return JSON.stringify(call.rawInput, null, 2).slice(0, 3000);
  } catch {
    return "";
  }
}

function hasDetail(call: ToolCall): boolean {
  if (call.detailRef || hasDiff(call) || hasTextOutput(call)) return true;
  if (call.kind === "execute" && (commandOf(call) || titleOf(call).length > 60)) return true;
  if (call.rawInput != null) {
    if (typeof call.rawInput === "object") {
      return Object.keys(call.rawInput as Record<string, unknown>).length > 0;
    }
    return true;
  }
  return false;
}

function normalizeThought(raw: string): string {
  return (raw ?? "")
    .replace(/\r\n/g, "\n")
    .replace(/\*\*\s*\*\*/g, "**\n**")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

const timelineItems = computed<TimelineItem[]>(() => {
  const out: TimelineItem[] = [];
  for (const seg of props.segments) {
    if (seg.kind === "thought") {
      const hasText = Boolean(seg.text && seg.text.trim().length > 0);
      const isLiveThought = props.live && !seg.endedAt;
      if (!hasText && !isLiveThought) continue;
      const durationSec = seg.endedAt ? Math.max(1, Math.round((seg.endedAt - seg.startedAt) / 1000)) : undefined;
      out.push({ kind: "thought", id: seg.id, text: seg.text, live: isLiveThought, durationSec });
    } else if (seg.kind === "tools") {
      for (const call of seg.calls) {
        out.push({ kind: "tool", id: call.toolCallId, call });
      }
    }
  }
  return out;
});

const allToolCalls = computed<ToolCall[]>(() => {
  const list: ToolCall[] = [];
  for (const item of timelineItems.value) {
    if (item.kind === "tool") list.push(item.call);
  }
  return list;
});

const thoughtCount = computed(() => timelineItems.value.filter((i) => i.kind === "thought").length);
const totalThoughtSeconds = computed(() => {
  let ms = 0;
  for (const seg of props.segments) {
    if (seg.kind === "thought" && seg.endedAt && seg.endedAt > seg.startedAt) {
      ms += seg.endedAt - seg.startedAt;
    }
  }
  return ms > 0 ? Math.max(1, Math.round(ms / 1000)) : 0;
});

const failedCount = computed(() => allToolCalls.value.filter((c) => c.status === "failed").length);

const activeTool = computed<ToolCall | null>(() => {
  if (!props.live) return null;
  for (let i = allToolCalls.value.length - 1; i >= 0; i--) {
    const c = allToolCalls.value[i];
    if (c.status === "pending" || c.status === "in_progress") return c;
  }
  return null;
});

const isProcessing = computed(() => Boolean(props.live));
// Keep phrase rotation running steadily across the whole turn instead of
// restarting on every brief gap between tool calls.
const thinkingPhrase = useThinkingPhrase(isProcessing, 2600);

const MIN_STATUS_DWELL_MS = 1000;
const INTERLEAVE_TOOL_MS = 3200;
const INTERLEAVE_GENERAL_MS = 2200;

const showGeneralInterleave = ref(false);
const rawStatus = computed<{ text: string; activity: ThinkingOrbActivity }>(() => {
  const tool = activeTool.value;
  if (tool && !showGeneralInterleave.value) {
    return {
      text: (tool.kind && KIND_META[tool.kind]?.activeText) || "正在调用工具",
      activity: (tool.kind && KIND_ACTIVITY[tool.kind]) || "working",
    };
  }
  return { text: thinkingPhrase.value, activity: "thinking" };
});

const displayedStatus = ref(rawStatus.value);
const statusActivity = computed<ThinkingOrbActivity>(() =>
  isProcessing.value ? displayedStatus.value.activity : "thinking",
);
let lastStatusChangeAt = 0;
let dwellTimer: ReturnType<typeof setTimeout> | null = null;
let interleaveTimer: ReturnType<typeof setTimeout> | null = null;

function clearStatusTimers() {
  if (dwellTimer !== null) {
    clearTimeout(dwellTimer);
    dwellTimer = null;
  }
  if (interleaveTimer !== null) {
    clearTimeout(interleaveTimer);
    interleaveTimer = null;
  }
}

function scheduleInterleave() {
  if (interleaveTimer !== null) {
    clearTimeout(interleaveTimer);
    interleaveTimer = null;
  }
  if (!isProcessing.value) {
    showGeneralInterleave.value = false;
    return;
  }
  const delay = showGeneralInterleave.value ? INTERLEAVE_GENERAL_MS : INTERLEAVE_TOOL_MS;
  interleaveTimer = setTimeout(() => {
    interleaveTimer = null;
    if (!isProcessing.value) return;
    if (activeTool.value) {
      showGeneralInterleave.value = !showGeneralInterleave.value;
    } else {
      showGeneralInterleave.value = false;
    }
    scheduleInterleave();
  }, delay);
}

watch(
  isProcessing,
  (live) => {
    clearStatusTimers();
    showGeneralInterleave.value = false;
    if (live) {
      displayedStatus.value = rawStatus.value;
      lastStatusChangeAt = Date.now();
      scheduleInterleave();
    }
  },
  { immediate: true },
);

watch(rawStatus, (next) => {
  if (!isProcessing.value || next.text === displayedStatus.value.text) return;
  const elapsed = Date.now() - lastStatusChangeAt;
  if (elapsed >= MIN_STATUS_DWELL_MS) {
    if (dwellTimer !== null) {
      clearTimeout(dwellTimer);
      dwellTimer = null;
    }
    displayedStatus.value = next;
    lastStatusChangeAt = Date.now();
    return;
  }
  if (dwellTimer !== null) clearTimeout(dwellTimer);
  dwellTimer = setTimeout(() => {
    dwellTimer = null;
    if (!isProcessing.value) return;
    displayedStatus.value = rawStatus.value;
    lastStatusChangeAt = Date.now();
  }, MIN_STATUS_DWELL_MS - elapsed);
});

onBeforeUnmount(clearStatusTimers);

const onlyThought = computed(
  () => thoughtCount.value > 0 && allToolCalls.value.length === 0,
);

/** A turn that is nothing but one thought shows the thought itself instead of a one-step trace. */
const singleThought = computed(() => {
  if (timelineItems.value.length !== 1) return undefined;
  const item = timelineItems.value[0];
  return item.kind === "thought" ? item : undefined;
});

const summaryStatus = computed<TraceStatus | undefined>(() => (isProcessing.value ? "running" : undefined));

const headerTitle = computed(() => {
  const tools = allToolCalls.value.length;

  if (isProcessing.value) {
    const stepSuffix = tools > 1 ? ` · 第 ${tools} 步` : "";
    return `${displayedStatus.value.text}${stepSuffix}`;
  }

  if (onlyThought.value) {
    return totalThoughtSeconds.value > 0 ? `已思考 ${totalThoughtSeconds.value} 秒` : "思考过程";
  }

  const parts = [`已完成 ${timelineItems.value.length} 个步骤`];
  if (totalThoughtSeconds.value > 0) {
    parts.push(`思考 ${totalThoughtSeconds.value} 秒`);
  }
  if (tools > 0) {
    parts.push(`工具调用 ${tools} 次`);
  }
  return parts.join(" · ");
});

const subtoolCountByParent = computed(() => {
  const counts = new Map<string, number>();
  for (const c of allToolCalls.value) {
    if (c.parentToolCallId) {
      counts.set(c.parentToolCallId, (counts.get(c.parentToolCallId) ?? 0) + 1);
    }
  }
  return counts;
});

function iconOf(item: TimelineItem): string {
  if (item.kind === "thought") return "lucide:brain";
  const call = item.call;
  if (call.status === "failed") return "lucide:x";
  if (!call.parentToolCallId && isSubagentToolCall(call, new Set(subtoolCountByParent.value.keys()))) {
    return "lucide:bot";
  }
  return (call.kind && KIND_META[call.kind]?.icon) || "lucide:wrench";
}

function stepOf(item: TimelineItem): TraceStepModel {
  const icon = iconOf(item);
  if (item.kind === "thought") {
    return {
      id: item.id,
      icon,
      verb: "思考",
      desc: item.durationSec ? `${item.durationSec}s` : undefined,
      status: item.live ? "running" : undefined,
      detail: Boolean(normalizeThought(item.text)),
      item,
    };
  }
  const call = item.call;
  const kind = call.kind ?? "";
  const childCount = subtoolCountByParent.value.get(call.toolCallId) ?? 0;
  const isSubagent = !call.parentToolCallId && isSubagentToolCall(call, new Set(subtoolCountByParent.value.keys()));
  const label = isSubagent ? "子 Agent" : KIND_META[kind]?.label;
  const path = pathOf(call);
  const status: TraceStatus | undefined =
    call.status === "failed"
      ? "error"
      : props.live && (call.status === "pending" || call.status === "in_progress")
        ? "running"
        : undefined;
  const title = titleOf(call);
  const code = kind === "execute" ? commandOf(call) || title : path ? fileName(path) : !label ? title : "";
  const line = call.locations?.[0]?.line;
  const plain = !code && title !== label ? title : "";
  const desc = line ? `行 ${line}` : childCount > 0 ? `${childCount} 步` : undefined;
  return {
    id: item.id,
    icon,
    verb: label ?? "调用工具",
    code: code || undefined,
    text: plain || undefined,
    note: status === "error" ? "失败" : undefined,
    desc,
    status,
    detail: hasDetail(call),
    indent: Boolean(call.parentToolCallId),
    item,
  };
}

/** One row per step, in the order the agent ran them. */
const traceSteps = computed<TraceStepModel[]>(() =>
  singleThought.value ? [] : timelineItems.value.map(stepOf),
);

// Expanded steps, mirrored from ToolTrace so artifacts load on demand.
const expandedKeys = ref<Set<string>>(new Set());
const artifactTexts = ref<Record<string, string>>({});
const artifactStates = ref<Record<string, "loading" | "error">>({});
const artifactPending = new Set<string>();
const toolDetails = ref<Record<string, SpaceToolDetail["data"]>>({});
const toolDetailStates = ref<Record<string, "loading" | "error">>({});
const toolDetailPending = new Set<string>();

function onStepExpand(id: string, open: boolean) {
  const next = new Set(expandedKeys.value);
  if (open) next.add(id);
  else next.delete(id);
  expandedKeys.value = next;
}

function artifactKey(artifactId: string) {
  return `${props.spaceId ?? ""}/${props.sessionId ?? ""}/${artifactId}`;
}

function loadToolArtifacts(call: ToolCall) {
  if (!props.spaceId || !props.sessionId) return;
  for (const content of call.content ?? []) {
    if (content.type !== "content" || content.content.type !== "text") continue;
    const artifactId = content.content.artifactRef?.artifactId;
    if (!artifactId) continue;
    const key = artifactKey(artifactId);
    if (key in artifactTexts.value || key in artifactStates.value || artifactPending.has(key)) continue;
    artifactPending.add(key);
    artifactStates.value = { ...artifactStates.value, [key]: "loading" };
    const request = inApp
      ? api.getSpaceArtifact(props.spaceId, props.sessionId, artifactId).then((artifact) => {
          const bytes = Uint8Array.from(atob(artifact.data), (char) => char.charCodeAt(0));
          return new TextDecoder().decode(bytes);
        })
      : fetch(spaceArtifactUrl(props.spaceId, props.sessionId, artifactId)).then((response) => {
          if (!response.ok) throw new Error(`HTTP ${response.status}`);
          return response.text();
        });
    void request
      .then((text) => {
        artifactTexts.value = { ...artifactTexts.value, [key]: text };
        const states = { ...artifactStates.value };
        delete states[key];
        artifactStates.value = states;
      })
      .catch(() => {
        artifactStates.value = { ...artifactStates.value, [key]: "error" };
      })
      .finally(() => artifactPending.delete(key));
  }
}

function toolDetailKey(toolCallId: string) {
  return `${props.spaceId ?? ""}/${props.sessionId ?? ""}/${toolCallId}`;
}

function toolDetailStateOf(call: ToolCall): "loading" | "error" | undefined {
  return toolDetailStates.value[toolDetailKey(call.toolCallId)];
}

function loadToolDetail(call: ToolCall) {
  if (!call.detailRef || !props.spaceId || !props.sessionId) return;
  const id = call.toolCallId;
  const key = toolDetailKey(id);
  if (key in toolDetails.value || key in toolDetailStates.value || toolDetailPending.has(key)) return;
  toolDetailPending.add(key);
  toolDetailStates.value = { ...toolDetailStates.value, [key]: "loading" };
  void api.getSpaceToolDetail(props.spaceId, props.sessionId, id)
    .then((detail) => {
      toolDetails.value = { ...toolDetails.value, [key]: detail.data };
      const states = { ...toolDetailStates.value };
      delete states[key];
      toolDetailStates.value = states;
    })
    .catch(() => {
      toolDetailStates.value = { ...toolDetailStates.value, [key]: "error" };
    })
    .finally(() => {
      toolDetailPending.delete(key);
    });
}

function toolDetailOutput(call: ToolCall): string {
  const detail = toolDetails.value[toolDetailKey(call.toolCallId)];
  if (!detail) return "";
  if (typeof detail.rawOutput === "string" && detail.rawOutput) return detail.rawOutput;
  if (Array.isArray(detail.content)) {
    const texts = detail.content
      .map((entry) => {
        if (typeof entry === "string") return entry;
        if (entry && typeof entry === "object" && typeof (entry as { text?: unknown }).text === "string") {
          return (entry as { text: string }).text;
        }
        return "";
      })
      .filter(Boolean);
    if (texts.length) return texts.join("\n");
  } else if (typeof detail.content === "string" && detail.content) {
    return detail.content;
  }
  const value = detail.rawOutput ?? detail.content ?? detail.rawInput;
  if (typeof value === "string") return value;
  if (value == null) return "";
  try { return JSON.stringify(value, null, 2); } catch { return String(value); }
}

function loadExpandedArtifacts() {
  for (const item of timelineItems.value) {
    if (item.kind === "tool" && expandedKeys.value.has(item.id)) {
      loadToolArtifacts(item.call);
      loadToolDetail(item.call);
    }
  }
}

watch([expandedKeys, allToolCalls, () => props.spaceId, () => props.sessionId], loadExpandedArtifacts);
</script>

<template>
  <div v-if="timelineItems.length" class="xc-tool-timeline mb-2">
    <ToolTrace
      :summary="headerTitle"
      :summary-alert="failedCount > 0 ? `${failedCount} 步失败` : undefined"
      :summary-status="summaryStatus"
      :steps="traceSteps"
      :mode="props.clickMode"
      @open="emit('open')"
      @expand="onStepExpand"
    >
      <template #icon>
        <ThinkingOrb :size="20" :activity="statusActivity" :paused="!isProcessing" aria-hidden="true" />
      </template>

      <!-- Single pure-thought turn: show the thought itself, no one-step trace -->
      <div v-if="singleThought" v-scroll-fade class="xc-scroll-fade max-h-[280px] overflow-y-auto break-words selectable">
        <TextBlock
          v-if="normalizeThought(singleThought.text)"
          :content="normalizeThought(singleThought.text)"
          :streaming="singleThought.live"
          class-name="xc-md-reasoning"
        />
      </div>

      <template #detail="{ step }">
        <div
          v-if="step.item.kind === 'thought'"
          v-scroll-fade
          class="xc-scroll-fade max-h-[240px] overflow-y-auto break-words selectable"
        >
          <TextBlock
            v-if="normalizeThought(step.item.text)"
            :content="normalizeThought(step.item.text)"
            :streaming="step.item.live"
            class-name="xc-md-reasoning"
          />
        </div>
        <div v-else class="flex flex-col gap-[6px]">
          <div
            v-if="step.item.call.kind === 'execute' && (commandOf(step.item.call) || titleOf(step.item.call))"
            class="flex items-start gap-[7px] px-[10px] py-[7px] rounded-[8px] bg-surface-2 border border-solid border-line text-[11.5px] leading-[1.55] text-ink break-all font-mono selectable"
          >
            <span class="text-ink-3 select-none flex-none">$</span>
            <span class="flex-1 min-w-0 whitespace-pre-wrap">
              {{ commandOf(step.item.call) || titleOf(step.item.call) }}
            </span>
          </div>

          <DiffView
            v-for="(d, di) in diffsOf(step.item.call)"
            :key="di"
            :old-text="d.oldText"
            :new-text="d.newText"
            :path="d.path"
          />

          <button
            v-if="openPathOf(step.item.call)"
            type="button"
            class="self-start max-w-full truncate border-0 bg-transparent px-1 py-[1px] -ml-1 rounded-[5px] text-[11.5px] text-ink-3 font-mono cursor-pointer text-left transition-colors duration-140 ease-xc hover:text-ink hover:bg-hover hover:underline hover:underline-offset-2"
            :title="`在文件树中打开：${openPathOf(step.item.call)}`"
            @click="openLocation(openPathOf(step.item.call))"
          >
            {{ openPathOf(step.item.call) }}
          </button>

          <div
            v-if="artifactStateOf(step.item.call) || toolDetailStateOf(step.item.call)"
            class="text-[11px] text-ink-3 px-[10px]"
          >
            {{ (artifactStateOf(step.item.call) || toolDetailStateOf(step.item.call)) === "loading" ? "正在加载完整输出…" : "完整输出加载失败，当前显示预览" }}
          </div>
          <pre
            v-if="toolDetailOutput(step.item.call)"
            class="m-0 max-h-[260px] overflow-auto text-[11.5px] leading-[1.55] bg-code-bg border border-solid border-line rounded-[8px] px-[10px] py-2 text-ink-2 whitespace-pre-wrap break-words font-mono selectable"
          >{{ toolDetailOutput(step.item.call) }}</pre>
          <pre
            v-else-if="textOutputOf(step.item.call)"
            class="m-0 max-h-[260px] overflow-auto text-[11.5px] leading-[1.55] bg-code-bg border border-solid border-line rounded-[8px] px-[10px] py-2 text-ink-2 whitespace-pre-wrap break-words font-mono selectable"
          >{{ textOutputOf(step.item.call) }}</pre>
          <pre
            v-else-if="rawInputJsonOf(step.item.call)"
            class="m-0 max-h-[260px] overflow-auto text-[11.5px] leading-[1.55] bg-code-bg border border-solid border-line rounded-[8px] px-[10px] py-2 text-ink-2 whitespace-pre-wrap break-words font-mono selectable"
          >{{ rawInputJsonOf(step.item.call) }}</pre>
        </div>
      </template>
    </ToolTrace>
  </div>
</template>
