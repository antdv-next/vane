<script lang="ts">
const MAX_HEIGHT_CACHE_ENTRIES = 12;
const heightCache = new Map<string, { width: number; heights: Record<string, number> }>();

function cachedHeights(key?: string): { width: number; heights: Record<string, number> } | undefined {
  if (!key) return undefined;
  const cached = heightCache.get(key);
  if (!cached) return undefined;
  heightCache.delete(key);
  heightCache.set(key, cached);
  return { width: cached.width, heights: { ...cached.heights } };
}

function storeCachedHeights(key: string | undefined, width: number, heights: Record<string, number>): void {
  if (!key) return;
  heightCache.delete(key);
  heightCache.set(key, { width, heights: { ...heights } });
  while (heightCache.size > MAX_HEIGHT_CACHE_ENTRIES) {
    const oldest = heightCache.keys().next().value;
    if (oldest === undefined) break;
    heightCache.delete(oldest);
  }
}
</script>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { clampVirtualScrollTop, virtualRows } from "../spaceVirtual";

const props = withDefaults(defineProps<{
  itemIds: string[];
  estimates: number[];
  follow?: boolean;
  overscan?: number;
  railVisible?: boolean;
  cacheKey?: string;
}>(), { follow: false, overscan: 480, railVisible: false });
const emit = defineEmits<{
  (e: "update:follow", value: boolean): void;
  (e: "scroll", viewport: HTMLDivElement): void;
  (e: "load-older"): void;
  (e: "visible-items", ids: string[]): void;
}>();

const viewport = ref<HTMLDivElement | null>(null);
const content = ref<HTMLDivElement | null>(null);
const scrollTop = ref(0);
const viewportHeight = ref(800);
const restoredHeights = cachedHeights(props.cacheKey);
const heights = ref<Record<string, number>>(restoredHeights?.heights ?? {});
const restoredWidth = restoredHeights?.width ?? 0;
let cachedWidth = restoredWidth;
watch(
  heights,
  (next) => storeCachedHeights(props.cacheKey, cachedWidth, next),
  { flush: "sync" },
);
const nodes = new Map<string, HTMLElement>();
let observer: ResizeObserver | null = null;
let adjusting = false;
let unmounted = false;
let pendingEndScroll = false;
let scrollRaf = 0;
let lastEmittedVisible: string[] = [];
let anchor: { id: string; offset: number } | null = null;

const idToIndex = computed(() => {
  const map = new Map<string, number>();
  const ids = props.itemIds;
  for (let i = 0; i < ids.length; i++) map.set(ids[i], i);
  return map;
});
const heightsForIds = computed(() => props.itemIds.map((id, index) => heights.value[id] || props.estimates[index] || 160));
const totalHeight = computed(() => heightsForIds.value.reduce((sum, h) => sum + Math.max(1, h), 0));
if (props.follow) scrollTop.value = Math.max(0, totalHeight.value - Math.max(1, viewportHeight.value));
const effectiveScrollTop = computed(() => clampVirtualScrollTop(totalHeight.value, viewportHeight.value, scrollTop.value));
const layout = computed(() => virtualRows(props.itemIds, heightsForIds.value, effectiveScrollTop.value, viewportHeight.value, props.overscan));
const rowHeight = (id: string, index: number) => heights.value[id] || props.estimates[index] || 160;
watch(
  () => layout.value.rows,
  (rows) => {
    const same =
      rows.length === lastEmittedVisible.length &&
      rows.every((r, i) => r.item === lastEmittedVisible[i]);
    if (same) return;
    const ids = rows.map((r) => r.item);
    lastEmittedVisible = ids;
    emit("visible-items", ids);
  },
  { immediate: true },
);

function atBottom(): boolean {
  const vp = viewport.value;
  return Boolean(vp && vp.scrollHeight - vp.scrollTop - vp.clientHeight < 56);
}

function syncMountedHeights(anchor = false) {
  if (nodes.size === 0) return;
  const vp = viewport.value;
  const indexMap = idToIndex.value;
  const curScrollTop = effectiveScrollTop.value;
  const oldOffsets = anchor ? new Map(layout.value.rows.map((row) => [row.item, row.top])) : null;
  let nextHeights: Record<string, number> | null = null;
  let deltaAbove = 0;
  for (const [id, node] of nodes) {
    if (!node.isConnected) continue;
    const height = node.getBoundingClientRect().height;
    if (height <= 0) continue;
    const idx = indexMap.get(id);
    const previous = heights.value[id] ?? (idx !== undefined ? props.estimates[idx] : undefined) ?? 160;
    if (Math.abs(height - previous) < 1) continue;
    if (!nextHeights) nextHeights = { ...heights.value };
    nextHeights[id] = height;
    if (oldOffsets && (oldOffsets.get(id) ?? Infinity) < curScrollTop) deltaAbove += height - previous;
  }
  if (!nextHeights) return;
  heights.value = nextHeights;
  if (anchor && vp && deltaAbove && !props.follow) {
    adjusting = true;
    vp.scrollTop += deltaAbove;
    adjusting = false;
  }
}

function flushScroll() {
  scrollRaf = 0;
  if (unmounted) return;
  const vp = viewport.value;
  if (!vp) return;
  if (adjusting) {
    scrollRaf = requestAnimationFrame(flushScroll);
    return;
  }
  syncMountedHeights(true);
  scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, vp.scrollTop);
  emit("update:follow", atBottom());
  emit("scroll", vp);
  if (vp.scrollTop < 500) emit("load-older");
}

function onScroll() {
  if (unmounted || scrollRaf) return;
  scrollRaf = requestAnimationFrame(flushScroll);
}

function measure() {
  const vp = viewport.value;
  if (!vp) return;
  if (vp.clientHeight > 0) viewportHeight.value = vp.clientHeight;
  syncMountedHeights();
  scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, vp.scrollTop);
}

function scheduleScrollToEnd(behavior: ScrollBehavior = "auto") {
  if (pendingEndScroll) return;
  pendingEndScroll = true;
  void nextTick(() => {
    pendingEndScroll = false;
    if (unmounted) return;
    scrollToEnd(behavior);
  });
}

function setNode(id: string, el: unknown) {
  const node = el as HTMLElement | null;
  if (node) {
    nodes.set(id, node);
    observer?.observe(node);
  } else {
    const previous = nodes.get(id);
    if (previous) observer?.unobserve(previous);
    nodes.delete(id);
  }
}

function onResize(entries: ResizeObserverEntry[]) {
  const vp = viewport.value;
  if (!vp) return;
  let viewportResized = false;
  let deltaAbove = 0;
  const curScrollTop = effectiveScrollTop.value;
  const oldFirst = layout.value.rows.find((row) => row.top + row.height > curScrollTop);
  const oldTop = oldFirst?.top ?? 0;
  const oldOffsets = new Map(layout.value.rows.map((row) => [row.item, row.top]));
  const indexMap = idToIndex.value;
  let nextHeights: Record<string, number> | null = null;
  let changedCount = 0;
  for (const entry of entries) {
    if (entry.target === vp) {
      const nextHeight = vp.clientHeight;
      if (nextHeight > 0 && Math.abs(nextHeight - viewportHeight.value) >= 1) {
        viewportHeight.value = nextHeight;
        viewportResized = true;
      }
      const nextWidth = vp.clientWidth;
      if (nextWidth > 0) cachedWidth = nextWidth;
      continue;
    }
    const id = (entry.target as HTMLElement).dataset.virtualId;
    if (!id) continue;
    const height = entry.borderBoxSize?.[0]?.blockSize ?? entry.contentRect.height;
    const idx = indexMap.get(id);
    const previous = (nextHeights ?? heights.value)[id] || (idx !== undefined ? props.estimates[idx] : undefined) || 160;
    if (Math.abs(height - previous) < 1) continue;
    if (!nextHeights) nextHeights = { ...heights.value };
    nextHeights[id] = height;
    changedCount++;
    if ((oldOffsets.get(id) ?? Infinity) < curScrollTop) deltaAbove += height - previous;
  }
  if (!changedCount) {
    if (viewportResized) {
      if (props.follow) scheduleScrollToEnd("auto");
      emit("scroll", vp);
    }
    return;
  }
  if (nextHeights) heights.value = nextHeights;
  if (props.follow) {
    // Wait for Vue to patch the new heights/spacers before reading vp.scrollHeight;
    // reading stale scrollHeight synchronously could overshoot totalHeight and blank out the window.
    scrollTop.value = Math.max(0, totalHeight.value - Math.max(1, viewportHeight.value));
    scheduleScrollToEnd("auto");
    return;
  }
  if (deltaAbove) {
    adjusting = true;
    vp.scrollTop += deltaAbove;
    adjusting = false;
  } else if (oldFirst && oldTop) {
    const clampedTop = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, curScrollTop);
    const next = virtualRows(props.itemIds, heightsForIds.value, clampedTop, viewportHeight.value, props.overscan);
    const nextRow = next.rows.find((r) => r.item === oldFirst.item);
    if (nextRow && nextRow.top !== oldTop) {
      adjusting = true;
      vp.scrollTop += nextRow.top - oldTop;
      adjusting = false;
    }
  }
  scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, vp.scrollTop);
}

watch(() => props.itemIds, (next, previous) => {
  if (next.length === 0) {
    heights.value = {};
    scrollTop.value = 0;
    anchor = null;
    return;
  }
  const prepended =
    previous.length > 0 &&
    next.length > previous.length &&
    previous.every((id, i) => next[i + next.length - previous.length] === id);
  if (prepended) {
    const vp = viewport.value;
    if (vp && !props.follow && !atBottom()) {
      const firstId = previous.find((id) => {
        const node = nodes.get(id);
        if (!node) return false;
        const rect = node.getBoundingClientRect();
        return rect.bottom > vp.getBoundingClientRect().top;
      });
      const offset = firstId ? (nodes.get(firstId)?.getBoundingClientRect().top ?? 0) - vp.getBoundingClientRect().top : 0;
      anchor = { id: firstId ?? previous[0], offset };
      // Spacer height changes only after Vue patches; restore in updated.
      nextTick(restoreAnchor);
    }
  }
  const alive = new Set(next);
  for (const id of Object.keys(heights.value)) if (!alive.has(id)) delete heights.value[id];
  if (props.follow && (previous.length === 0 || next[next.length - 1] !== previous[previous.length - 1])) {
    scrollTop.value = Math.max(0, totalHeight.value - Math.max(1, viewportHeight.value));
    scheduleScrollToEnd("auto");
  } else {
    scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, scrollTop.value);
  }
});

function restoreAnchor() {
  const vp = viewport.value;
  if (!vp || !anchor) return;
  const node = nodes.get(anchor.id);
  if (!node) return;
  const top = node.getBoundingClientRect().top - vp.getBoundingClientRect().top;
  if (Math.abs(top - anchor.offset) > 1) {
    adjusting = true;
    vp.scrollTop += top - anchor.offset;
    adjusting = false;
    scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, vp.scrollTop);
  }
  anchor = null;
}

function scrollToEnd(behavior: ScrollBehavior = "auto") {
  const vp = viewport.value;
  if (!vp) return;
  if (vp.clientHeight > 0) viewportHeight.value = vp.clientHeight;
  syncMountedHeights();
  const targetVirtualTop = Math.max(0, totalHeight.value - Math.max(1, viewportHeight.value));
  scrollTop.value = targetVirtualTop;
  adjusting = true;
  if (behavior === "auto") {
    vp.scrollTop = vp.scrollHeight;
  } else {
    vp.scrollTo({ top: vp.scrollHeight, behavior });
  }
  void nextTick(() => {
    if (unmounted) return;
    const curVp = viewport.value;
    if (curVp) {
      if (behavior === "auto") curVp.scrollTop = curVp.scrollHeight;
      scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, curVp.scrollTop);
    }
    requestAnimationFrame(() => {
      adjusting = false;
    });
  });
  emit("update:follow", true);
}

function scrollToItemStart(id: string, smooth = true, attempt = 0) {
  const vp = viewport.value;
  if (!vp) return;
  if (attempt === 0) syncMountedHeights();
  const index = props.itemIds.indexOf(id);
  if (index < 0) return;
  const maxTop = Math.max(0, vp.scrollHeight - vp.clientHeight);
  const existingNode = nodes.get(id);
  if (existingNode) {
    const targetTop = Math.min(
      maxTop,
      Math.max(0, vp.scrollTop + existingNode.getBoundingClientRect().top - vp.getBoundingClientRect().top - 16),
    );
    const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
    vp.scrollTo({ top: targetTop, behavior: smooth && !reduced ? "smooth" : "auto" });
    if (maxTop - targetTop > 56) emit("update:follow", false);
    return;
  }
  const offsets = virtualRows(props.itemIds, heightsForIds.value, scrollTop.value, viewportHeight.value, props.overscan);
  let top = 0;
  for (let i = 0; i < index; i++) {
    top += rowHeight(props.itemIds[i], i);
  }
  const targetTop = Math.max(0, top - 16);
  const clampedTarget = Math.min(maxTop, targetTop);
  const farAway = clampedTarget < scrollTop.value - viewportHeight.value || clampedTarget > scrollTop.value + viewportHeight.value;
  if (farAway && attempt < 2) {
    vp.scrollTo({ top: clampedTarget, behavior: "auto" });
    scrollTop.value = vp.scrollTop;
    void nextTick(() => scrollToItemStart(id, smooth, attempt + 1));
    return;
  }
  const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
  vp.scrollTo({ top: clampedTarget, behavior: smooth && !reduced ? "smooth" : "auto" });
  if (offsets.total - top > vp.clientHeight + 56) emit("update:follow", false);
}

onMounted(() => {
  observer = new ResizeObserver(onResize);
  const vp = viewport.value;
  if (vp) {
    observer.observe(vp);
    const width = vp.clientWidth;
    if (width > 0) {
      cachedWidth = width;
      if (restoredWidth > 0 && Math.abs(width - restoredWidth) > 1) heights.value = {};
    }
  }
  for (const node of nodes.values()) observer.observe(node);
  measure();
  if (props.follow) scrollToEnd();
  else if (anchor) nextTick(restoreAnchor);
});
onBeforeUnmount(() => {
  unmounted = true;
  storeCachedHeights(props.cacheKey, cachedWidth, heights.value);
  if (scrollRaf) {
    cancelAnimationFrame(scrollRaf);
    scrollRaf = 0;
  }
  observer?.disconnect();
});

defineExpose({ viewportElement: viewport, contentElement: content, scrollToEnd, scrollToItemStart, measure });
</script>

<template>
  <div
    ref="viewport"
    class="xc-space-viewport flex-1 min-h-0 overflow-y-auto overflow-x-hidden relative"
    :class="{ 'is-rail-visible': props.railVisible }"
    data-space-viewport
    @scroll.passive="onScroll"
  >
    <div ref="content" class="max-w-[960px] mx-auto w-full px-3 pt-3 pb-4 min-h-full flex flex-col">
      <slot name="before" />
      <div :style="{ height: `${layout.top}px` }" class="flex-none" aria-hidden="true" />
      <div
        v-for="row in layout.rows"
        :key="String(row.item)"
        :ref="(el) => setNode(String(row.item), el)"
        :data-virtual-id="row.item"
        class="flex-none"
      >
        <slot :item="row.item" :index="row.index" />
      </div>
      <div :style="{ height: `${layout.bottom}px` }" class="flex-none" aria-hidden="true" />
      <slot name="after" />
    </div>
  </div>
</template>

<style scoped>
@media (min-width: 768px) {
  .xc-space-viewport.is-rail-visible {
    scrollbar-width: none;
    -ms-overflow-style: none;
    padding-inline-end: 40px;
  }
  .xc-space-viewport.is-rail-visible::-webkit-scrollbar {
    display: none;
  }
}
</style>
