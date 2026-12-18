<script setup lang="ts">
import { Popover } from "antdv-next";
import { computed, inject, ref, useAttrs, useSlots, type VNode } from "vue";
import {
  markdownRunIdKey,
  spaceMarkdownKey,
  type SpaceDispatchRunState,
} from "../theme-keys";
import BotAvatar from "./BotAvatar.vue";

defineOptions({ inheritAttrs: false });

const attrs = useAttrs();
const slots = useSlots();
const spaceCtx = inject(spaceMarkdownKey, null);
const runIdRef = inject(markdownRunIdKey, null);

function textOf(nodes: VNode[]): string {
  return nodes
    .map((n) => {
      if (typeof n.children === "string") return n.children;
      if (Array.isArray(n.children)) return textOf(n.children as VNode[]);
      return "";
    })
    .join("");
}

const mentionName = computed(() => {
  const raw = typeof attrs["data-raw"] === "string" ? attrs["data-raw"].trim() : "";
  if (raw) return raw;
  return textOf(slots.default?.() ?? []).replace(/^@/, "").trim();
});

const info = computed(() => {
  if (!spaceCtx || !mentionName.value) return null;
  return spaceCtx.resolveMention(mentionName.value, runIdRef?.value || undefined);
});

const STATE_LABEL: Record<SpaceDispatchRunState, string> = {
  pending: "排队中",
  running: "处理中…",
  done: "已回复",
  failed: "执行失败",
};

const open = ref(false);

function onClick() {
  if (!spaceCtx || !info.value) return;
  open.value = false;
  spaceCtx.onSelectMention(info.value);
}
</script>

<template>
  <span v-if="!info">@{{ mentionName }}</span>
  <span v-else-if="info.kind === 'you'" class="xc-md-mention-you">@{{ info.name }}</span>
  <Popover
    v-else
    v-model:open="open"
    trigger="hover"
    placement="topLeft"
    :mouse-enter-delay="0.22"
    :arrow="false"
  >
    <template #content>
      <div class="w-[270px] max-w-[300px] flex flex-col gap-2 text-[12px]">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-1.5 min-w-0">
            <span class="w-5 h-5 grid place-items-center overflow-hidden flex-none">
              <BotAvatar :avatar="info.avatar" :name="info.name" :size="18" :halo="false" />
            </span>
            <span class="fw-600 text-ink truncate">{{ info.name }}</span>
          </div>
          <span
            v-if="info.state"
            class="inline-flex items-center gap-1 text-[11px] fw-530 flex-none"
            :class="
              info.state === 'running'
                ? 'text-ok'
                : info.state === 'done'
                  ? 'text-ok'
                  : info.state === 'failed'
                    ? 'text-err'
                    : 'text-ink-3'
            "
          >
            <i
              class="w-[5px] h-[5px] rounded-full"
              :class="
                info.state === 'running'
                  ? 'bg-ok animate-[xc-pulse_1.2s_ease-in-out_infinite]'
                  : info.state === 'done'
                    ? 'bg-ok'
                    : info.state === 'failed'
                      ? 'bg-err'
                      : 'bg-ink-3/60'
              "
            />
            <span>{{ STATE_LABEL[info.state] }}</span>
          </span>
        </div>

        <div
          v-if="info.task"
          class="max-h-[140px] overflow-y-auto whitespace-pre-wrap break-words text-ink-2 leading-relaxed"
        >
          {{ info.task }}
        </div>
        <div
          v-else-if="info.description"
          class="text-ink-3 leading-relaxed break-words"
        >
          {{ info.description }}
        </div>

        <button
          type="button"
          class="self-start inline-flex items-center px-1.5 py-0.5 -ml-1.5 rounded-[6px] border-0 bg-transparent text-[11px] fw-530 text-mention cursor-pointer transition-colors hover:bg-mention-bg"
          @click.stop="onClick"
        >
          {{ info.replyRunId ? "点击直达 TA 的回复 ↓" : "点击查看成员执行过程" }}
        </button>
      </div>
    </template>
    <button type="button" class="xc-md-mention" @click.stop="onClick">
      @{{ info.name }}
    </button>
  </Popover>
</template>
