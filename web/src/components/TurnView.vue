<script setup lang="ts">
import { Actions, ActionsCopy, Bubble, BubbleDivider, FileCard } from "@antdv-next/x";
import { ThinkingOrb } from "@antdv-next/x-pro";
import type { ItemType as ActionItemType } from "@antdv-next/x";
import { ReloadOutlined, WarningOutlined } from "@antdv-next/icons";
import { Image } from "antdv-next";
import { computed, h, ref } from "vue";
import { parseInjectedPrompt } from "../promptContext";
import { stateForTurn } from "../botAvatar";
import { activeMeta, store } from "../store";
import { useThinkingPhrase } from "../thinkingPhrases";
import { answerText, splitSkillPrefix, userText, type Segment, type Turn } from "../transcript";
import { extractTurnDiffs } from "../turnDiffs";
import type { Block, PlanEntry } from "../types";
import BotAvatar from "./BotAvatar.vue";
import ForkIcon from "./ForkIcon.vue";
import PlanCard from "./PlanCard.vue";
import ProviderIcon from "./ProviderIcon.vue";
import TaskDurationDivider, { type TaskRunStatus } from "./TaskDurationDivider.vue";
import TextBlock from "./TextBlock.vue";
import ToolTimeline from "./ToolTimeline.vue";
import TurnDiffCard from "./TurnDiffCard.vue";

const props = defineProps<{
  turn: Turn;
  conversationId: string;
  agentId?: string;
  agentName?: string;
  botName?: string;
  botAvatar?: string;
  live: boolean;
  isLast?: boolean;
  pendingPerm?: boolean;
  canRetry: boolean;
  canFork?: boolean;
}>();

const showBotContext = ref(false);

const emit = defineEmits<{ retry: [blocks: Block[]]; fork: [turnId: string] }>();

const text = computed(() => answerText(props.turn));
const userBlocks = computed(() => props.turn.user?.blocks ?? []);
const userPrompt = computed(() => userText(userBlocks.value));
const parsedPromptContext = computed(() => parseInjectedPrompt(userPrompt.value));
const displayUserPrompt = computed(() => parsedPromptContext.value.task || userPrompt.value);
const userSkill = computed(() => splitSkillPrefix(displayUserPrompt.value));
const contextDividerContent = computed(() =>
  h(
    "button",
    {
      type: "button",
      class:
        "inline-flex items-center gap-1.5 border-0 bg-transparent p-0 text-[11.5px] text-ink-3 cursor-pointer transition-colors hover:text-ink-2",
      onClick: () => {
        showBotContext.value = !showBotContext.value;
      },
    },
    [
      h(
        "span",
        parsedPromptContext.value.kind === "handoff"
          ? `已自动衔接前文上下文给 ${props.agentName || "当前 Agent"}`
          : parsedPromptContext.value.kind === "fork"
            ? "已把分叉前的对话作为上下文带入"
            : parsedPromptContext.value.kind === "import"
              ? "已把导入前的对话历史作为上下文带入"
              : `已加载「${props.botName || "Bot"}」人设与长期记忆`,
      ),
      h("span", { class: "text-[11px] opacity-70" }, showBotContext.value ? "收起" : "查看"),
    ],
  ),
);
const userImages = computed(() =>
  userBlocks.value.filter((b): b is Extract<Block, { type: "image" }> => b.type === "image"),
);
const links = computed(() =>
  userBlocks.value.filter((b): b is Extract<Block, { type: "resource_link" }> => b.type === "resource_link"),
);

const ended = computed(() => Boolean(props.turn.end));
const streaming = computed(() => props.live && !ended.value);
const failed = computed(
  () => Boolean(props.turn.end && props.turn.end.stopReason !== "end_turn" && props.turn.end.stopReason !== "cancelled"),
);
const botState = computed(() =>
  stateForTurn({
    turn: props.turn,
    streaming: streaming.value,
    failed: failed.value,
    isLast: Boolean(props.isLast),
    pendingPerm: Boolean(props.pendingPerm),
  }),
);
const toolCallCount = computed(() =>
  props.turn.segments.reduce((n, seg) => (seg.kind === "tools" ? n + seg.calls.length : n), 0),
);

const turnDiffFiles = computed(() => extractTurnDiffs(props.turn.segments, activeMeta.value?.cwd));

const taskDurationMs = computed<number | undefined>(() => {
  const d = props.turn.end?.durationMs;
  if (typeof d === "number" && d >= 0) return d;
  if (props.turn.end && props.turn.startedAt) {
    return Math.max(0, props.turn.end.t - props.turn.startedAt);
  }
  return undefined;
});

const taskStatus = computed<TaskRunStatus>(() => {
  const reason = props.turn.end?.stopReason;
  if (reason === "cancelled") return "cancelled";
  if (reason === "max_tokens") return "truncated";
  if (failed.value) return "error";
  return "done";
});

const showTaskDuration = computed(() => {
  if (!hasAgentContent.value || streaming.value || !ended.value) return false;
  if (props.turn.end?.stopReason === "notice") return false;
  return true;
});

type RenderBlock =
  | { kind: "plan"; id: string; entries: PlanEntry[] }
  | { kind: "process"; id: string; segments: Segment[]; isLast: boolean }
  | { kind: "text"; id: string; text: string; isLast: boolean }
  | { kind: "notice"; id: string; level: "info" | "warn" | "error"; text: string; agentId?: string; agentName?: string };

interface SwitchNoticeEntry {
  label: string;
  providerId: string;
  providerName?: string;
}

interface ParsedSwitchNotice {
  prefix: string;
  from?: SwitchNoticeEntry;
  to: SwitchNoticeEntry;
  suffix?: string;
}

function isSwitchNotice(text: string): boolean {
  return text.startsWith("模型已切换") || text.startsWith("已切换供应商");
}

function parseSteerNotice(text: string): { hint: string; content: string } | null {
  const prefix = "已提交中途引导（将在当前回合结束后注入）：";
  if (text.startsWith(prefix)) {
    return {
      hint: "将在当前回合结束后注入",
      content: text.slice(prefix.length).trim(),
    };
  }
  if (text.startsWith("已提交中途引导")) {
    return {
      hint: "将在当前回合边界自动注入",
      content: "",
    };
  }
  return null;
}

function parseSwitchNotice(seg: { text: string; agentId?: string; agentName?: string }): ParsedSwitchNotice | null {
  const text = seg.text;
  const fallbackId = seg.agentId || props.agentId || "";
  const fallbackName = seg.agentName || props.agentName;

  if (text.startsWith("模型已切换：")) {
    const body = text.slice("模型已切换：".length).trim();
    const arrow = body.indexOf(" → ");
    if (arrow !== -1) {
      return {
        prefix: "模型已切换：",
        from: { label: body.slice(0, arrow).trim(), providerId: fallbackId, providerName: fallbackName },
        to: { label: body.slice(arrow + " → ".length).trim(), providerId: fallbackId, providerName: fallbackName },
      };
    }
    if (body) {
      return {
        prefix: "模型已切换：",
        to: { label: body, providerId: fallbackId, providerName: fallbackName },
      };
    }
  }

  if (text.startsWith("模型已切换为 ")) {
    const toLabel = text.slice("模型已切换为 ".length).trim();
    if (toLabel) {
      return {
        prefix: "模型已切换为",
        to: { label: toLabel, providerId: fallbackId, providerName: fallbackName },
      };
    }
  }

  if (text.startsWith("已切换供应商：")) {
    const body = text.slice("已切换供应商：".length).trim();
    const noteIdx = body.indexOf("（");
    const core = noteIdx !== -1 ? body.slice(0, noteIdx).trim() : body;
    const suffix = noteIdx !== -1 ? body.slice(noteIdx) : undefined;
    const arrow = core.indexOf(" → ");
    if (arrow !== -1) {
      const fromName = core.slice(0, arrow).trim();
      const toName = core.slice(arrow + " → ".length).trim();
      return {
        prefix: "已切换供应商：",
        from: { label: fromName, providerId: fromName, providerName: fromName },
        to: { label: toName, providerId: toName, providerName: toName },
        suffix,
      };
    }
  }

  return null;
}

function renderSwitchItem(entry: SwitchNoticeEntry) {
  return h("span", { class: "inline-flex items-center gap-[5px] text-ink-2" }, [
    h(ProviderIcon, { id: entry.providerId, name: entry.providerName, size: 13 }),
    h("span", { class: "tracking-[0.01em]" }, entry.label),
  ]);
}

function renderNoticeDividerBody(seg: { text: string; level: "info" | "warn" | "error"; agentId?: string; agentName?: string }) {
  const parsed = parseSwitchNotice(seg);
  if (!parsed) {
    return h(
      "div",
      {
        class: [
          "inline-flex items-center gap-1.5 text-[11.5px] leading-[16px]",
          seg.level === "error" ? "text-err" : seg.level === "warn" ? "text-warn" : "text-ink-3",
        ],
      },
      [h("span", { class: "tracking-[0.01em]" }, seg.text)],
    );
  }
  const children = [h("span", { class: "tracking-[0.01em] text-ink-3" }, parsed.prefix)];
  if (parsed.from) {
    children.push(renderSwitchItem(parsed.from));
    children.push(h("span", { class: "text-ink-3 opacity-60 px-[1px]" }, "→"));
  }
  children.push(renderSwitchItem(parsed.to));
  if (parsed.suffix) {
    children.push(h("span", { class: "tracking-[0.01em] text-ink-3" }, parsed.suffix));
  }
  return h(
    "div",
    { class: "inline-flex items-center justify-center flex-wrap gap-x-1.5 gap-y-1 text-[11.5px] leading-[16px] text-ink-3" },
    children,
  );
}

const isStandaloneNotice = computed(
  () =>
    !props.turn.user &&
    props.turn.end?.stopReason === "notice" &&
    props.turn.segments.length > 0 &&
    props.turn.segments.every((s) => s.kind === "notice"),
);
const standaloneNotices = computed(() =>
  isStandaloneNotice.value
    ? props.turn.segments.filter((s): s is Extract<Segment, { kind: "notice" }> => s.kind === "notice")
    : [],
);

// Model / provider switch notices emitted right after sending a message (before any
// agent output arrives) render as full-width dividers above the agent bubble, matching
// standalone switch dividers visually both live and after reload.
const leadingSwitchCount = computed(() => {
  if (isStandaloneNotice.value) return 0;
  let n = 0;
  for (const seg of props.turn.segments) {
    if (seg.kind === "notice" && isSwitchNotice(seg.text)) n++;
    else break;
  }
  return n;
});
const leadingSwitchNotices = computed(() =>
  props.turn.segments
    .slice(0, leadingSwitchCount.value)
    .filter((s): s is Extract<Segment, { kind: "notice" }> => s.kind === "notice"),
);

const renderBlocks = computed<RenderBlock[]>(() => {
  const segs = props.turn.segments;
  const blocks: RenderBlock[] = [];
  let buf: Segment[] = [];
  let pendingPlan: { id: string; entries: PlanEntry[] } | null = null;

  const flushBuf = (isLast: boolean) => {
    if (pendingPlan) {
      blocks.push({ kind: "plan", id: pendingPlan.id, entries: pendingPlan.entries });
      pendingPlan = null;
    }
    if (!buf.length) return;
    blocks.push({ kind: "process", id: `proc-${buf[0].id}`, segments: buf, isLast });
    buf = [];
  };

  for (let i = leadingSwitchCount.value; i < segs.length; i++) {
    const seg = segs[i];
    if (seg.kind === "thought" || seg.kind === "tools") {
      buf.push(seg);
    } else if (seg.kind === "plan") {
      if (seg.entries.length > 0) {
        pendingPlan = { id: seg.id, entries: seg.entries };
      }
    } else if (seg.kind === "text") {
      flushBuf(false);
      blocks.push({ kind: "text", id: seg.id, text: seg.text, isLast: i === segs.length - 1 });
    } else if (seg.kind === "notice") {
      flushBuf(false);
      blocks.push({ kind: "notice", id: seg.id, level: seg.level, text: seg.text, agentId: seg.agentId, agentName: seg.agentName });
    }
  }
  flushBuf(true);
  return blocks;
});

const hasAnswer = computed(() => text.value.length > 0);
const hasAgentOutput = computed(() =>
  props.turn.segments.slice(leadingSwitchCount.value).some((s) => s.kind !== "notice" || !isSwitchNotice(s.text)),
);
const hasAgentContent = computed(
  () => props.turn.segments.length > leadingSwitchCount.value || streaming.value || failed.value,
);
const waitingPhrase = useThinkingPhrase(
  computed(() => streaming.value && !hasAnswer.value && !hasAgentOutput.value),
);

// A turn can be forked once it finished normally: a running, failed or
// cancelled turn would copy an incomplete answer into the new chat.
// `end.error` can arrive with stopReason "end_turn" (an agent that reports
// the failure in _meta); the host refuses those, so do not offer them.
// Mirrors the host's forkTurnHasOutput: a turn that produced nothing but a
// notice (a failed agent, e.g. pi returning a bare end_turn) has nothing worth
// copying, and the host would refuse it anyway.
const hasForkableOutput = computed(() =>
  props.turn.segments.some(
    (s) =>
      (s.kind === "text" && s.text.trim() !== "") ||
      (s.kind === "tools" && s.calls.length > 0) ||
      s.kind === "plan",
  ),
);
const canForkTurn = computed(
  () =>
    Boolean(props.canFork) && Boolean(props.turn.user) &&
    props.turn.end?.stopReason === "end_turn" && !props.turn.end.error &&
    hasForkableOutput.value,
);

const actionItems = computed<ActionItemType[]>(() => {
  const items: ActionItemType[] = [];
  if (hasAnswer.value) {
    items.push({
      key: "copy",
      label: "复制回答",
      actionRender: () => h(ActionsCopy, { text: text.value }),
    });
  }
  if (canForkTurn.value) {
    items.push({
      key: "fork",
      label: "分叉",
      icon: h(ForkIcon),
      onItemClick: () => emit("fork", props.turn.id),
    });
  }
  if (props.canRetry && props.turn.user) {
    items.push({
      key: "retry",
      label: "重新发送",
      icon: h(ReloadOutlined),
      onItemClick: () => {
        if (props.turn.user) emit("retry", props.turn.user.blocks);
      },
    });
  }
  return items;
});
</script>

<template>
  <div
    class="xc-turn pt-[6px] pb-1 [&+.xc-turn]:pt-[18px]"
  >
    <!-- Bot / Handoff context divider bubble (outside user bubble, clean & non-intrusive) -->
    <div v-if="parsedPromptContext.context" class="mb-3">
      <BubbleDivider
        :content="contextDividerContent"
        :divider-props="{ plain: true, style: { margin: '4px 0' } }"
      />
      <div
        v-if="showBotContext"
        class="mx-auto max-w-[680px] mt-1.5 rounded-[10px] border border-solid border-line bg-hover px-3 py-2 text-[11px] font-mono leading-[1.55] text-ink-3 whitespace-pre-wrap break-words max-h-[240px] overflow-y-auto selectable"
      >
        {{ parsedPromptContext.context }}
      </div>
    </div>

    <!-- User Bubble with local custom avatar -->
    <div v-if="turn.user" class="mine mb-3 animate-xc-bubble-in">
      <Bubble
        placement="end"
        variant="filled"
        shape="corner"
        class="xc-user-bubble w-full"
        :content="displayUserPrompt || ' '"
      >
        <template #avatar>
          <div class="mt-[5px] w-8 h-8 rounded-full inline-flex items-center justify-center overflow-hidden flex-none bg-surface glass-sm border border-solid border-line-strong shadow-card text-ink-2">
            <img v-if="store.userAvatar" :src="store.userAvatar" alt="用户头像" class="w-full h-full object-cover block" />
            <!-- Lucide User -->
            <svg
              v-else
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              class="w-[15px] h-[15px]"
            >
              <path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2" />
              <circle cx="12" cy="7" r="4" />
            </svg>
          </div>
        </template>

        <template #content>
          <div class="flex flex-col gap-2">
            <div v-if="userImages.length" class="xc-turn-imgs flex gap-[6px] flex-wrap justify-start">
              <Image
                v-for="(img, i) in userImages"
                :key="i"
                :src="`data:${img.mimeType};base64,${img.data}`"
                alt="附件图片"
              />
            </div>
            <div v-if="links.length" class="flex gap-[6px] flex-wrap justify-start">
              <FileCard
                v-for="(l, i) in links"
                :key="i"
                :name="l.name"
                :byte="l.size"
                size="small"
                class="max-w-[240px]"
              />
            </div>
            <div v-if="userSkill.skill || userSkill.rest" class="user-text whitespace-pre-wrap break-words"><span
              v-if="userSkill.skill"
              class="xc-skill-chip"
              :class="{ 'mr-1.5': Boolean(userSkill.rest) }"
            ><span class="xc-skill-label mono"><span class="xc-skill-slash">/</span><span class="xc-skill-name">{{ userSkill.skill }}</span></span></span>{{ userSkill.rest }}</div>
          </div>
        </template>
      </Bubble>
    </div>

    <!-- Standalone system notice divider (e.g. model switched / session reset) -->
    <div v-if="isStandaloneNotice" class="flex flex-col gap-1.5 my-1">
      <div
        v-for="seg in standaloneNotices"
        :key="seg.id"
        class="flex items-center gap-3.5 select-none animate-xc-bubble-in"
      >
        <div class="flex-1 min-w-[16px] h-[1px] bg-gradient-to-r from-transparent via-[var(--border)] to-[var(--border)] opacity-75" />
        <component :is="renderNoticeDividerBody(seg)" />
        <div class="flex-1 min-w-[16px] h-[1px] bg-gradient-to-l from-transparent via-[var(--border)] to-[var(--border)] opacity-75" />
      </div>
    </div>

    <!-- Leading model/provider switch notices emitted before agent output starts -->
    <div v-if="leadingSwitchNotices.length > 0" class="flex flex-col gap-1.5 my-2.5">
      <div
        v-for="seg in leadingSwitchNotices"
        :key="seg.id"
        class="flex items-center gap-3.5 select-none animate-xc-bubble-in"
      >
        <div class="flex-1 min-w-[16px] h-[1px] bg-gradient-to-r from-transparent via-[var(--border)] to-[var(--border)] opacity-75" />
        <component :is="renderNoticeDividerBody(seg)" />
        <div class="flex-1 min-w-[16px] h-[1px] bg-gradient-to-l from-transparent via-[var(--border)] to-[var(--border)] opacity-75" />
      </div>
    </div>

    <!-- Agent Bubble with XMarkdown rendering and @antdv-next/x Actions -->
    <div v-if="!isStandaloneNotice && hasAgentContent" class="group/turn min-w-0 animate-xc-bubble-in">
      <Bubble
        placement="start"
        variant="borderless"
        class="xc-agent-bubble w-full"
        :content="text || ' '"
      >
        <template #avatar>
          <BotAvatar
            v-if="botName"
            :avatar="botAvatar"
            :name="botName"
            :size="32"
            :state="botState"
            :animated="streaming"
            :halo="false"
            interactive
          />
          <div
            v-else
            class="w-8 h-8 rounded-full inline-flex items-center justify-center overflow-hidden flex-none bg-surface glass-sm border border-solid border-line-strong shadow-card text-ink-2"
            :title="agentName || 'Agent'"
          >
            <ProviderIcon :id="agentId || ''" :name="agentName" :size="17" />
          </div>
        </template>

        <template #header>
          <div class="flex items-center gap-[7px] h-8 leading-none">
            <span class="text-[12.5px] fw-580 text-ink-2">{{ botName || agentName || "Agent" }}</span>
            <span
              v-if="botName && agentName"
              class="text-[10.5px] text-ink-3 px-1.5 py-[1px] rounded bg-hover border border-solid border-line"
            >
              {{ agentName }}
            </span>
            <span v-if="streaming" class="inline-flex items-center gap-[5px] text-[11px] text-ink-3">
              <span class="w-[5px] h-[5px] rounded-full bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]" />
              <span>处理中</span>
            </span>
          </div>
        </template>

        <template #content>
          <div class="min-w-0">
            <template v-for="block in renderBlocks" :key="block.id">
              <PlanCard
                v-if="block.kind === 'plan'"
                :entries="block.entries"
              />
              <ToolTimeline
                v-else-if="block.kind === 'process'"
                :segments="block.segments"
                :live="streaming && block.isLast"
              />
              <div
                v-else-if="block.kind === 'notice' && isSwitchNotice(block.text)"
                class="flex items-center gap-3 my-2.5 select-none animate-xc-bubble-in"
              >
                <div class="flex-1 min-w-[16px] h-[1px] bg-gradient-to-r from-transparent via-[var(--border)] to-[var(--border)] opacity-75" />
                <component :is="renderNoticeDividerBody(block)" />
                <div class="flex-1 min-w-[16px] h-[1px] bg-gradient-to-l from-transparent via-[var(--border)] to-[var(--border)] opacity-75" />
              </div>
              <div
                v-else-if="block.kind === 'notice' && parseSteerNotice(block.text)"
                class="my-2 rounded-[10px] border border-solid border-line bg-hover px-3 py-2 flex flex-col gap-1 animate-xc-bubble-in"
              >
                <div class="flex items-center gap-1.5 text-[11px] leading-[16px]">
                  <span class="w-[6px] h-[6px] rounded-full bg-ok flex-none" />
                  <span class="fw-580 text-ink-2">中途引导</span>
                  <span class="text-ink-3">· {{ parseSteerNotice(block.text)!.hint }}</span>
                </div>
                <div
                  v-if="parseSteerNotice(block.text)!.content"
                  class="text-[12.5px] leading-[1.5] text-ink whitespace-pre-wrap break-words selectable"
                >
                  {{ parseSteerNotice(block.text)!.content }}
                </div>
              </div>
              <div
                v-else-if="block.kind === 'notice'"
                class="notice flex items-center gap-[7px] text-[12.5px] mt-[6px] mb-[10px]"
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
              <div v-else-if="block.kind === 'text'" class="mb-[6px]">
                <TextBlock :content="block.text" :streaming="streaming && block.isLast" />
              </div>
            </template>

            <div v-if="streaming && !hasAnswer && !hasAgentOutput" class="flex items-center gap-[6px] -ml-2 px-2 pt-[3px] pb-[6px] text-[12.5px] font-medium leading-[20px] text-ink-2">
              <ThinkingOrb :size="16" activity="thinking" aria-hidden="true" class="flex-none" />
              <span class="shimmer-text">{{ waitingPhrase }}</span>
            </div>

            <div v-if="failed" class="notice flex items-center gap-[7px] text-[12.5px] mt-[6px] mb-[10px] text-err bg-err-soft rounded-[8px] px-[10px] py-[7px]">
              <WarningOutlined />
              <span>
                {{
                  turn.end?.error ||
                  (turn.end?.stopReason === "max_tokens" ? "回答超长被截断" : `回合结束：${turn.end?.stopReason}`)
                }}
              </span>
            </div>
            <div v-else-if="turn.end?.stopReason === 'cancelled' && !streaming" class="notice flex items-center gap-[7px] text-[12.5px] text-ink-2 mt-[6px] mb-[10px]">
              已停止生成
            </div>

            <!-- GPT-style end-of-turn edited files snapshot card -->
            <TurnDiffCard
              v-if="!streaming && turnDiffFiles.length > 0"
              :turn-id="turn.id"
              :files="turnDiffFiles"
            />
          </div>
        </template>

        <template v-if="!streaming && actionItems.length > 0 && (hasAnswer || failed || canForkTurn)" #footer>
          <div
            class="flex items-center gap-1 h-[26px] group-hover/turn:opacity-100"
            :class="canForkTurn ? 'opacity-72' : isLast ? 'opacity-72' : 'opacity-0'"
          >
            <Actions :items="actionItems" variant="borderless" class="xc-actions" />
          </div>
        </template>
      </Bubble>
    </div>

    <!-- Codex-style per-turn task duration & status divider -->
    <TaskDurationDivider
      v-if="showTaskDuration"
      :status="taskStatus"
      :duration-ms="taskDurationMs"
      :tool-count="toolCallCount"
    />
  </div>
</template>
