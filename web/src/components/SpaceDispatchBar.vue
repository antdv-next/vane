<script setup lang="ts">
import { computed } from "vue";
import type { SpaceDispatchRunState } from "../theme-keys";
import { spaceActorLabel } from "../spaceInstances";
import { activeSpaceNumberedBots } from "../store";
import { spaceActorId } from "../transcript";
import type { SpaceDispatchEntry } from "../types";
import BotAvatar from "./BotAvatar.vue";

const props = defineProps<{
  dispatches: SpaceDispatchEntry[];
  resolveState: (runId?: string) => SpaceDispatchRunState | undefined;
  resolveAvatar: (botId: string) => string;
  resolveDuration?: (runId?: string) => string;
  hasReply: (runId?: string) => boolean;
}>();

const emit = defineEmits<{
  jump: [runId: string];
  inspect: [actorId: string];
}>();

const nameOf = (entry: SpaceDispatchEntry) => spaceActorLabel(entry, activeSpaceNumberedBots.value);

interface EnrichedDispatch {
  key: string;
  entry: SpaceDispatchEntry;
  state: SpaceDispatchRunState;
  avatar: string;
  jumpRunId?: string;
  lead: string;
  tail: string;
}

const rows = computed<EnrichedDispatch[]>(() =>
  props.dispatches.map((d, idx) => {
    const state = props.resolveState(d.runId) ?? "pending";
    const duration = props.resolveDuration?.(d.runId) ?? "";
    const name = nameOf(d);
    const summary =
      state === "done"
        ? { lead: `${name} 已回复`, tail: duration ? `· ${duration}` : "" }
        : state === "running"
          ? { lead: `已通知 ${name}`, tail: "· 处理中…" }
          : state === "failed"
            ? { lead: `${name} 执行失败`, tail: "" }
            : { lead: `已通知 ${name}`, tail: "· 排队中" };
    const replyReady = props.hasReply(d.runId);
    return {
      key: d.runId || `${d.botId}-${idx}`,
      entry: d,
      state,
      avatar: props.resolveAvatar(d.botId),
      jumpRunId: replyReady && d.runId ? d.runId : undefined,
      ...summary,
    };
  }),
);

function open(r: EnrichedDispatch) {
  if (r.jumpRunId) emit("jump", r.jumpRunId);
  else emit("inspect", spaceActorId(r.entry));
}

function dotClass(state: SpaceDispatchRunState): string {
  if (state === "running") return "bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]";
  if (state === "done") return "bg-ok";
  if (state === "failed") return "bg-err";
  return "bg-ink-3/65";
}
</script>

<template>
  <div v-if="rows.length > 0" class="-ml-[6px] mt-2 mb-1 flex items-center gap-x-2 gap-y-1 flex-wrap">
    <button
      v-for="r in rows"
      :key="r.key"
      type="button"
      class="inline-flex items-center gap-2 max-w-full min-w-0 min-h-[28px] py-[3px] pl-[6px] pr-[9px] rounded-[9px] border border-solid border-transparent bg-transparent text-[12px] leading-[1.4] cursor-pointer transition-colors duration-140 ease-xc hover:bg-hover/70 hover:border-line"
      :title="r.jumpRunId ? '跳转到回复' : '查看成员执行过程'"
      @click="open(r)"
    >
      <span class="relative w-[20px] h-[20px] grid place-items-center flex-none">
        <span class="w-[18px] h-[18px] rounded-full overflow-hidden grid place-items-center">
          <BotAvatar :avatar="r.avatar" :name="r.entry.botName" :size="17" :halo="false" />
        </span>
        <i
          class="absolute -bottom-[1px] -right-[1px] w-[7px] h-[7px] rounded-full border border-solid border-modal"
          :class="dotClass(r.state)"
        />
      </span>

      <span class="flex items-center gap-1.5 min-w-0 truncate">
        <span
          class="fw-560 flex-none"
          :class="
            r.state === 'failed'
              ? 'text-err'
              : r.state === 'done'
                ? 'text-mention'
                : 'text-ink'
          "
        >
          {{ r.lead }}
        </span>
        <span v-if="r.tail" class="text-ink-3 truncate">{{ r.tail }}</span>
      </span>
    </button>
  </div>
</template>
