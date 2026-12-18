<script setup lang="ts">
import { computed, ref, watch } from "vue";

export interface SpaceRailItem {
  id: string;
  title: string;
  description?: string;
  rowIndex: number;
}

const props = defineProps<{
  items: SpaceRailItem[];
  activeId: string;
  viewportHeight: number;
  visible: boolean;
}>();

const emit = defineEmits<{
  (e: "select", id: string): void;
}>();

const MAX_WINDOW_TICKS = 28;
const MIN_TICK_HEIGHT = 10;
const MAX_TICK_HEIGHT = 14;
const RAIL_SCALE_STEPS = [1, 0.68, 0.44];

const hoveredId = ref<string | null>(null);
const focusedId = ref<string | null>(null);
const manualStart = ref<number | null>(null);
let wheelAccum = 0;

const availableHeight = computed(() => Math.max(120, props.viewportHeight - 40));

const windowSize = computed(() => {
  const fitCount = Math.max(8, Math.floor((availableHeight.value * 0.78) / 11));
  return Math.min(MAX_WINDOW_TICKS, fitCount);
});

const isWindowed = computed(() => props.items.length > windowSize.value);

const maxWindowStart = computed(() => Math.max(0, props.items.length - windowSize.value));

const activeGlobalIndex = computed(() => {
  if (!props.items.length) return -1;
  const idx = props.items.findIndex((e) => e.id === props.activeId);
  return idx >= 0 ? idx : props.items.length - 1;
});

const autoWindowStart = computed(() => {
  if (!isWindowed.value) return 0;
  const center = activeGlobalIndex.value >= 0 ? activeGlobalIndex.value : props.items.length - 1;
  const half = Math.floor(windowSize.value / 2);
  return Math.min(maxWindowStart.value, Math.max(0, center - half));
});

const windowStart = computed(() => {
  if (!isWindowed.value) return 0;
  if (manualStart.value !== null) {
    return Math.min(maxWindowStart.value, Math.max(0, manualStart.value));
  }
  return autoWindowStart.value;
});

const visibleItems = computed(() => {
  if (!isWindowed.value) return props.items;
  return props.items.slice(windowStart.value, windowStart.value + windowSize.value);
});

const hasMoreAbove = computed(() => isWindowed.value && windowStart.value > 0);
const hasMoreBelow = computed(
  () => isWindowed.value && windowStart.value + visibleItems.value.length < props.items.length,
);

watch(
  () => props.activeId,
  () => {
    if (hoveredId.value === null) {
      manualStart.value = null;
      wheelAccum = 0;
    }
  },
);

watch(
  () => props.items.length,
  () => {
    if (manualStart.value !== null && manualStart.value > maxWindowStart.value) {
      manualStart.value = maxWindowStart.value;
    }
  },
);

const cardId = computed(() => hoveredId.value ?? focusedId.value ?? "");
const highlightedId = computed(() => cardId.value || props.activeId);

const cardVisibleIndex = computed(() => visibleItems.value.findIndex((e) => e.id === cardId.value));
const highlightedVisibleIndex = computed(() =>
  visibleItems.value.findIndex((e) => e.id === highlightedId.value),
);

const previewEntry = computed(() => {
  const idx = cardVisibleIndex.value;
  if (idx < 0) return null;
  return {
    item: visibleItems.value[idx],
    globalIndex: windowStart.value + idx,
  };
});

const itemHeight = computed(() => {
  const count = visibleItems.value.length;
  if (!count) return MAX_TICK_HEIGHT;
  const targetTrack = Math.min(availableHeight.value * 0.82, 380);
  return Math.min(MAX_TICK_HEIGHT, Math.max(MIN_TICK_HEIGHT, Math.floor(targetTrack / count)));
});

const previewTransform = computed(() => {
  const index = cardVisibleIndex.value;
  const count = visibleItems.value.length;
  const height = itemHeight.value;
  if (index < 0 || !count) return "translateY(0)";
  const rawY = (index + 0.5) * height - (count * height) / 2;
  const maxOffset = Math.max(0, (props.viewportHeight - 24) / 2 - 38);
  const clampedY = Math.min(maxOffset, Math.max(-maxOffset, rawY));
  return `translateY(${clampedY}px)`;
});

function tickScale(visibleIdx: number): number {
  const hi = highlightedVisibleIndex.value;
  if (hi < 0) return 0.25;
  return RAIL_SCALE_STEPS[Math.abs(visibleIdx - hi)] ?? 0.25;
}

function onPointerLeave() {
  hoveredId.value = null;
  manualStart.value = null;
  wheelAccum = 0;
}

function onWheel(e: WheelEvent) {
  if (!isWindowed.value) return;
  e.preventDefault();
  wheelAccum += e.deltaY;
  const stepPx = 18;
  const deltaSteps = wheelAccum > 0 ? Math.floor(wheelAccum / stepPx) : Math.ceil(wheelAccum / stepPx);
  if (deltaSteps === 0) return;
  wheelAccum -= deltaSteps * stepPx;
  const base = manualStart.value ?? autoWindowStart.value;
  const nextStart = Math.min(maxWindowStart.value, Math.max(0, base + deltaSteps));
  manualStart.value = nextStart;
  if (hoveredId.value) {
    const prevVisIdx = Math.max(0, cardVisibleIndex.value);
    const nextList = props.items.slice(nextStart, nextStart + windowSize.value);
    const clampedVisIdx = Math.min(nextList.length - 1, prevVisIdx);
    if (nextList[clampedVisIdx]) {
      hoveredId.value = nextList[clampedVisIdx].id;
    }
  }
}

function onSelect(id: string) {
  manualStart.value = null;
  wheelAccum = 0;
  emit("select", id);
}
</script>

<template>
  <template v-if="visible">
    <nav
      class="xc-rail-nav hidden md:flex absolute inset-y-3 right-2 w-[28px] z-10 flex-col justify-center items-end"
      aria-label="消息导航"
      @pointerleave="onPointerLeave"
      @focusout="focusedId = null"
      @wheel="onWheel"
    >
      <div
        class="flex flex-col items-end w-full"
        :class="{
          'xc-rail-fade-both': hasMoreAbove && hasMoreBelow,
          'xc-rail-fade-top': hasMoreAbove && !hasMoreBelow,
          'xc-rail-fade-bottom': !hasMoreAbove && hasMoreBelow,
        }"
      >
        <button
          v-for="(entry, idx) in visibleItems"
          :key="entry.id"
          type="button"
          class="relative flex items-center justify-end w-full p-0 border-0 bg-transparent cursor-pointer transition-colors duration-180"
          :class="
            entry.id === activeId
              ? 'text-ink'
              : entry.id === highlightedId
                ? 'text-ink-2'
                : 'text-ink-3/45 hover:text-ink-2'
          "
          :style="{ height: `${itemHeight}px` }"
          :aria-current="entry.id === activeId ? 'location' : undefined"
          :aria-label="`第 ${windowStart + idx + 1} / ${items.length} 条消息`"
          @pointerenter="hoveredId = entry.id"
          @focus="focusedId = entry.id"
          @click="onSelect(entry.id)"
        >
          <span
            class="block w-[16px] h-[2px] rounded-full bg-current origin-right transition-transform duration-180 ease-[cubic-bezier(0.16,1,0.3,1)]"
            :style="{ transform: `scaleX(${tickScale(idx)})` }"
            aria-hidden="true"
          />
        </button>
      </div>
    </nav>

    <div
      class="hidden md:flex absolute inset-y-3 right-[40px] z-11 items-center justify-end w-[256px] pointer-events-none"
      aria-hidden="true"
    >
      <div
        class="w-full min-w-0 transition-transform duration-180 ease-[cubic-bezier(0.16,1,0.3,1)] will-change-transform"
        :style="{ transform: previewTransform }"
      >
        <div
          v-if="previewEntry"
          class="w-full max-w-full min-w-0 box-border overflow-hidden px-3 py-2 rounded-[10px] border border-solid border-line-strong bg-surface-strong glass shadow-pop"
        >
          <div class="flex items-baseline justify-between gap-2">
            <div class="text-[13px] font-semibold leading-[1.4] text-ink truncate min-w-0">
              {{ previewEntry.item.title }}
            </div>
            <span class="text-[10.5px] font-mono text-ink-3 flex-none">
              {{ previewEntry.globalIndex + 1 }}/{{ items.length }}
            </span>
          </div>
          <div
            v-if="previewEntry.item.description"
            class="mt-0.5 text-[12px] leading-[1.4] text-ink-2 line-clamp-2 break-words"
          >
            {{ previewEntry.item.description }}
          </div>
        </div>
      </div>
    </div>
  </template>
</template>

<style scoped>
.xc-rail-fade-top {
  mask-image: linear-gradient(to bottom, transparent 0, #000 26px, #000 100%);
  -webkit-mask-image: linear-gradient(to bottom, transparent 0, #000 26px, #000 100%);
}
.xc-rail-fade-bottom {
  mask-image: linear-gradient(to bottom, #000 0, #000 calc(100% - 26px), transparent 100%);
  -webkit-mask-image: linear-gradient(to bottom, #000 0, #000 calc(100% - 26px), transparent 100%);
}
.xc-rail-fade-both {
  mask-image: linear-gradient(to bottom, transparent 0, #000 26px, #000 calc(100% - 26px), transparent 100%);
  -webkit-mask-image: linear-gradient(to bottom, transparent 0, #000 26px, #000 calc(100% - 26px), transparent 100%);
}
</style>
