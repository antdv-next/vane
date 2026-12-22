<script setup lang="ts">
import { Icon } from "@iconify/vue";
import { computed, ref } from "vue";
import type { SpaceDispatchRunState } from "../theme-keys";
import { spaceActorLabel } from "../spaceInstances";
import { activeSpaceNumberedBots } from "../store";
import { spaceActorId } from "../transcript";
import type { SpaceDispatchEntry } from "../types";
import BotAvatar from "./BotAvatar.vue";

const props = withDefaults(
  defineProps<{
    dispatches: SpaceDispatchEntry[];
    resolveState: (runId?: string) => SpaceDispatchRunState | undefined;
    resolveAvatar: (botId: string) => string;
    resolveDuration?: (runId?: string) => string;
    hasReply: (runId?: string) => boolean;
    canJump?: boolean;
  }>(),
  {
    canJump: true,
  },
);

const emit = defineEmits<{
  jump: [runId: string];
  inspect: [actorId: string];
}>();

const nameOf = (entry: SpaceDispatchEntry) => spaceActorLabel(entry, activeSpaceNumberedBots.value);

const expanded = ref(false);
const expandedTasks = ref<Set<string>>(new Set());

interface EnrichedDispatch {
  key: string;
  entry: SpaceDispatchEntry;
  state: SpaceDispatchRunState;
  avatar: string;
  duration: string;
  replyReady: boolean;
}

const rows = computed<EnrichedDispatch[]>(() =>
  props.dispatches.map((d, idx) => ({
    key: d.runId || `${d.botId}-${idx}`,
    entry: d,
    state: props.resolveState(d.runId) ?? "pending",
    avatar: props.resolveAvatar(d.botId),
    duration: props.resolveDuration?.(d.runId) ?? "",
    replyReady: props.hasReply(d.runId),
  })),
);

const visibleAvatars = computed(() => rows.value.slice(0, 4));
const overflowCount = computed(() => Math.max(0, rows.value.length - 4));

const summary = computed(() => {
  const list = rows.value;
  const total = list.length;
  const doneRows = list.filter((r) => r.state === "done");
  const runningRows = list.filter((r) => r.state === "running");
  const failedRows = list.filter((r) => r.state === "failed");
  const pendingRows = list.filter((r) => r.state === "pending");

  if (total === 1) {
    const only = list[0];
    if (only.state === "done") {
      return {
        lead: `${nameOf(only.entry)} 已回复`,
        leadAccent: true,
        tail: only.duration ? `· ${only.duration}` : "",
        hasError: false,
      };
    }
    if (only.state === "running") {
      return {
        lead: `已通知 ${nameOf(only.entry)}`,
        leadAccent: false,
        tail: "· 处理中…",
        hasError: false,
      };
    }
    if (only.state === "failed") {
      return {
        lead: `${nameOf(only.entry)} 执行失败`,
        leadAccent: false,
        tail: "",
        hasError: true,
      };
    }
    return {
      lead: `已通知 ${nameOf(only.entry)}`,
      leadAccent: false,
      tail: "· 排队中",
      hasError: false,
    };
  }

  const parts: string[] = [];
  if (runningRows.length > 0) {
    const names = runningRows
      .slice(0, 2)
      .map((r) => nameOf(r.entry))
      .join("、");
    parts.push(`${names}${runningRows.length > 2 ? ` 等 ${runningRows.length} 人` : ""} 处理中`);
  }
  if (failedRows.length > 0) {
    const names = failedRows
      .slice(0, 2)
      .map((r) => nameOf(r.entry))
      .join("、");
    parts.push(`${names} 失败`);
  }
  if (pendingRows.length > 0) {
    parts.push(`${pendingRows.length} 人排队`);
  }

  if (doneRows.length > 0) {
    return {
      lead: `${doneRows.length} 条回复`,
      leadAccent: true,
      tail: parts.length > 0 ? `· ${parts.join("，")}` : "· 全部已完成",
      hasError: failedRows.length > 0 && runningRows.length === 0,
    };
  }

  return {
    lead: `已通知 ${total} 位成员`,
    leadAccent: false,
    tail: parts.length > 0 ? `· ${parts.join("，")}` : "",
    hasError: failedRows.length > 0 && runningRows.length === 0,
  };
});

const singleJumpRunId = computed(() => {
  if (!props.canJump || rows.value.length !== 1) return "";
  const only = rows.value[0];
  return only.replyReady && only.entry.runId ? only.entry.runId : "";
});

const STATE_LABEL: Record<SpaceDispatchRunState, string> = {
  pending: "排队中",
  running: "处理中…",
  done: "已回复",
  failed: "执行失败",
};

function isLongTask(text: string): boolean {
  return text.length > 90 || text.includes("\n");
}

function toggleTaskExpand(key: string) {
  const next = new Set(expandedTasks.value);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  expandedTasks.value = next;
}
</script>

<template>
  <div v-if="rows.length > 0" class="mt-2 mb-1">
    <!-- Feishu-style Lightweight Thread / Collaboration Bar -->
    <div class="inline-flex items-center gap-1 max-w-full flex-wrap">
      <button
        type="button"
        class="inline-flex items-center gap-2 max-w-full min-h-[28px] py-[3px] pl-[6px] pr-[9px] -ml-[6px] rounded-[9px] border border-solid text-[12px] leading-[1.4] cursor-pointer transition-colors duration-140 ease-xc"
        :class="
          expanded
            ? 'bg-hover/80 border-line text-ink'
            : 'bg-transparent border-transparent text-ink-2 hover:bg-hover/70 hover:border-line'
        "
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <!-- Stacked Mini Avatars with Corner Status Dots -->
        <span class="flex items-center -space-x-[5px] flex-none">
          <span
            v-for="r in visibleAvatars"
            :key="r.key"
            class="relative w-[20px] h-[20px] grid place-items-center"
          >
            <span class="w-[18px] h-[18px] rounded-full overflow-hidden grid place-items-center">
              <BotAvatar :avatar="r.avatar" :name="r.entry.botName" :size="17" :halo="false" />
            </span>
            <i
              class="absolute -bottom-[1px] -right-[1px] w-[7px] h-[7px] rounded-full border border-solid border-modal"
              :class="
                r.state === 'running'
                  ? 'bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]'
                  : r.state === 'done'
                    ? 'bg-ok'
                    : r.state === 'failed'
                      ? 'bg-err'
                      : 'bg-ink-3/65'
              "
            />
          </span>
          <span
            v-if="overflowCount > 0"
            class="relative w-[20px] h-[20px] rounded-full bg-hover border border-solid border-line-strong grid place-items-center text-[10px] fw-600 text-ink-2"
          >
            +{{ overflowCount }}
          </span>
        </span>

        <!-- Conversational Status Text -->
        <span class="flex items-center gap-1.5 min-w-0 truncate">
          <span
            class="fw-560 flex-none"
            :class="
              summary.hasError
                ? 'text-err'
                : summary.leadAccent
                  ? 'text-mention'
                  : 'text-ink'
            "
          >
            {{ summary.lead }}
          </span>
          <span v-if="summary.tail" class="text-ink-3 truncate">{{ summary.tail }}</span>
        </span>

        <Icon
          icon="lucide:chevron-right"
          :width="12"
          :height="12"
          class="text-ink-3 flex-none transition-transform duration-160 ease-xc"
          :class="{ 'rotate-90 text-ink-2': expanded }"
        />
      </button>

      <!-- 1-click shortcut when a single member has already replied -->
      <button
        v-if="singleJumpRunId && !expanded"
        type="button"
        class="inline-flex items-center gap-0.5 h-[24px] px-2 rounded-[7px] border-0 bg-transparent text-[11.5px] fw-530 text-mention cursor-pointer transition-colors hover:bg-mention-bg"
        @click="emit('jump', singleJumpRunId)"
      >
        <span>看回复</span>
        <Icon icon="lucide:arrow-up-right" :width="11" :height="11" />
      </button>
    </div>

    <!-- Lightweight Inline Indented Task List (Feishu Thread Peek) -->
    <div
      v-if="expanded"
      class="mt-1.5 ml-1 pl-3 border-0 border-l-2 border-solid border-l-line flex flex-col gap-1.5 py-0.5"
    >
      <div
        v-for="r in rows"
        :key="r.key"
        class="flex items-start gap-2 min-w-0 py-[2px] text-[12px] leading-relaxed"
      >
        <button
          type="button"
          class="inline-flex items-center gap-1.5 flex-none p-0 border-0 bg-transparent cursor-pointer text-ink hover:text-mention transition-colors"
          title="查看成员执行过程"
          @click="emit('inspect', spaceActorId(r.entry))"
        >
          <span class="w-[18px] h-[18px] grid place-items-center overflow-hidden flex-none">
            <BotAvatar :avatar="r.avatar" :name="r.entry.botName" :size="16" :halo="false" />
          </span>
          <span class="fw-580">{{ nameOf(r.entry) }}</span>
        </button>

        <div class="flex-1 min-w-0 text-ink-2">
          <div
            class="break-words"
            :class="expandedTasks.has(r.key) ? 'whitespace-pre-wrap' : 'line-clamp-2'"
          >
            {{ r.entry.task }}
          </div>
          <button
            v-if="isLongTask(r.entry.task)"
            type="button"
            class="mt-0.5 p-0 border-0 bg-transparent text-[11px] text-ink-3 hover:text-ink cursor-pointer"
            @click="toggleTaskExpand(r.key)"
          >
            {{ expandedTasks.has(r.key) ? "收起" : "展开任务" }}
          </button>
        </div>

        <div class="flex items-center gap-2 flex-none pt-[1px]">
          <span
            class="inline-flex items-center gap-1 text-[11px] fw-530"
            :class="
              r.state === 'running'
                ? 'text-ok'
                : r.state === 'done'
                  ? 'text-ink-3'
                  : r.state === 'failed'
                    ? 'text-err'
                    : 'text-ink-3'
            "
          >
            <i
              class="w-[5px] h-[5px] rounded-full"
              :class="
                r.state === 'running'
                  ? 'bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]'
                  : r.state === 'done'
                    ? 'bg-ok/80'
                    : r.state === 'failed'
                      ? 'bg-err'
                      : 'bg-ink-3/55'
              "
            />
            <span>{{ STATE_LABEL[r.state] }}</span>
            <span v-if="r.duration && r.state === 'done'" class="font-mono text-[10.5px] text-ink-3">
              {{ r.duration }}
            </span>
          </span>

          <button
            v-if="props.canJump && r.replyReady && r.entry.runId"
            type="button"
            class="inline-flex items-center gap-0.5 px-1.5 py-[1px] rounded-[5px] border-0 bg-transparent text-[11.5px] fw-530 text-mention cursor-pointer hover:bg-mention-bg transition-colors"
            @click="emit('jump', r.entry.runId!)"
          >
            <span>看回复</span>
            <Icon icon="lucide:arrow-up-right" :width="11" :height="11" />
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
