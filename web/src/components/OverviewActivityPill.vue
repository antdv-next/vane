<script setup lang="ts">
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import rawLucide from "virtual:iconify-lucide";
import { Tooltip } from "antdv-next";
import { computed } from "vue";
import {
  globalPendingCount,
  globalRunningCount,
  overviewOpen,
  toggleOverviewPanel,
} from "../store";

addCollection(rawLucide as unknown as IconifyJSON);

const hasActivity = computed(() => globalRunningCount.value > 0 || globalPendingCount.value > 0);

const tooltipText = computed(() => {
  const parts: string[] = [];
  if (globalRunningCount.value > 0) parts.push(`${globalRunningCount.value} 个运行中`);
  if (globalPendingCount.value > 0) parts.push(`${globalPendingCount.value} 项待确认`);
  if (parts.length === 0) return "运行总览（子 Agent · 进程 · 终端）";
  return `运行总览 · ${parts.join(" · ")}`;
});
</script>

<template>
  <Tooltip :title="tooltipText" :mouse-enter-delay="0.35">
    <button
      type="button"
      class="no-drag inline-flex items-center gap-1.5 h-[28px] rounded-[8px] border border-solid text-[11.5px] cursor-pointer transition-all duration-140 select-none"
      :class="[
        hasActivity ? 'px-2' : 'w-[28px] justify-center p-0',
        overviewOpen
          ? 'bg-surface border-line-strong text-ink shadow-card'
          : hasActivity
            ? 'bg-surface-2 border-line text-ink-2 hover:bg-hover hover:text-ink hover:border-line-strong'
            : 'bg-transparent border-transparent text-ink-3 hover:bg-hover hover:text-ink',
      ]"
      aria-label="切换运行总览面板"
      :aria-pressed="overviewOpen"
      @click="toggleOverviewPanel()"
    >
      <span
        v-if="globalRunningCount > 0"
        class="w-[6px] h-[6px] rounded-full bg-ok animate-pulse flex-none"
      />
      <Icon
        v-else
        icon="lucide:activity"
        :width="14.5"
        :height="14.5"
        class="flex-none"
        :class="globalPendingCount > 0 ? 'text-warn' : ''"
      />

      <template v-if="hasActivity">
        <span v-if="globalRunningCount > 0" class="font-mono text-[11px] font-medium text-ink leading-none">
          {{ globalRunningCount }}
        </span>
        <span
          v-if="globalPendingCount > 0"
          class="inline-flex items-center gap-0.5 px-1.5 h-[16px] rounded-full bg-warn-soft text-warn font-mono text-[10px] font-medium leading-none"
        >
          {{ globalPendingCount > 99 ? "99+" : globalPendingCount }}
        </span>
      </template>
    </button>
  </Tooltip>
</template>
