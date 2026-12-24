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
import { applyViewportScroll, nudgeWebKitPaint, resolveJumpBehavior } from "../scrollJump";
import { clampVirtualScrollTop, virtualItemScrollTop, virtualRows } from "../spaceVirtual";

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
let jumpGen = 0;
let activeJumpId: string | null = null;
let jumpClearTimer: ReturnType<typeof setTimeout> | null = null;
let lastEmittedVisible: string[] = [];
let anchor: { id: string; offset: number } | null = null;

function clearActiveJump() {
  if (jumpClearTimer !== null) {
    clearTimeout(jumpClearTimer);
    jumpClearTimer = null;
  }
  activeJumpId = null;
}

function markActiveJump(id: string) {
  clearActiveJump();
  activeJumpId = id;
  jumpClearTimer = setTimeout(() => {
    activeJumpId = null;
    jumpClearTimer = null;
  }, 500);
}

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

function syncMountedHeights(anchor = false): boolean {
  if (nodes.size === 0) return false;
  const vp = viewport.value;
  const indexMap = idToIndex.value;
  const curScrollTop = effectiveScrollTop.value;
  const oldOffsets = anchor ? new Map(layout.value.rows.map((row) => [row.item, row.top])) : null;
  let nextHeights: Record<string, number> | null = null;
  let deltaAbove = 0;
  for (const [id, node] of nodes) {
    if (!node.isConnected) continue;
    const height = node.getBoundingClientRect().height;
    if (!Number.isFinite(height) || height <= 0) continue;
    const idx = indexMap.get(id);
    const previous = heights.value[id] ?? (idx !== undefined ? props.estimates[idx] : undefined) ?? 160;
    if (Math.abs(height - previous) < 1) continue;
    if (!nextHeights) nextHeights = { ...heights.value };
    nextHeights[id] = height;
    if (oldOffsets && (oldOffsets.get(id) ?? Infinity) < curScrollTop) deltaAbove += height - previous;
  }
  if (!nextHeights) return false;
  heights.value = nextHeights;
  if (anchor && vp && deltaAbove && !props.follow && !activeJumpId && !(deltaAbove < 0 && atBottom())) {
    adjusting = true;
    vp.scrollTop += deltaAbove;
    adjusting = false;
  }
  return true;
}

function verifyWindowCoversViewport() {
  if (unmounted || props.itemIds.length === 0) return;
  const vp = viewport.value;
  if (!vp || vp.clientHeight <= 0) return;
  const vpRect = vp.getBoundingClientRect();
  for (const node of nodes.values()) {
    if (!node.isConnected) continue;
    const rect = node.getBoundingClientRect();
    if (rect.bottom > vpRect.top && rect.top < vpRect.bottom) return;
  }
  syncMountedHeights(false);
  scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, vp.scrollTop);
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
  const shouldAnchor = !activeJumpId && Math.abs(vp.scrollTop - effectiveScrollTop.value) <= viewportHeight.value;
  syncMountedHeights(shouldAnchor);
  scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, vp.scrollTop);
  if (!activeJumpId) emit("update:follow", atBottom());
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
    if (unmounted || activeJumpId !== null) return;
    scrollToEnd(behavior);
  });
}

function setNode(id: string, el: unknown) {
  const node = el as HTMLElement | null;
  if (node) {
    const previous = nodes.get(id);
    if (previous && previous !== node) observer?.unobserve(previous);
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
    const targetEl = entry.target as HTMLElement;
    if (!targetEl.isConnected) continue;
    const id = targetEl.dataset.virtualId;
    if (!id) continue;
    const height = entry.borderBoxSize?.[0]?.blockSize ?? entry.contentRect.height;
    if (!Number.isFinite(height) || height <= 0) continue;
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
  if (activeJumpId) {
    const targetId = activeJumpId;
    const gen = jumpGen;
    void nextTick(() => {
      if (unmounted || gen !== jumpGen || activeJumpId !== targetId) return;
      const curVp = viewport.value;
      if (!curVp) return;
      const node = nodes.get(targetId);
      if (node?.isConnected) {
        const maxTop = Math.max(0, curVp.scrollHeight - curVp.clientHeight);
        const rawTarget = curVp.scrollTop + node.getBoundingClientRect().top - curVp.getBoundingClientRect().top - 16;
        const targetTop = Math.round(Math.min(maxTop, Math.max(0, rawTarget)));
        if (Math.abs(targetTop - curVp.scrollTop) > 1) {
          adjusting = true;
          curVp.scrollTop = targetTop;
          nudgeWebKitPaint(curVp, content.value);
          requestAnimationFrame(() => {
            if (gen === jumpGen) adjusting = false;
          });
        }
      }
      scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, curVp.scrollTop);
      verifyWindowCoversViewport();
    });
    return;
  }
  if (deltaAbove && !(deltaAbove < 0 && atBottom())) {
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
  const gen = ++jumpGen;
  clearActiveJump();
  if (vp.clientHeight > 0) viewportHeight.value = vp.clientHeight;
  syncMountedHeights(false);
  const resolved = resolveJumpBehavior(behavior === "smooth");
  const targetVirtualTop = Math.max(0, totalHeight.value - Math.max(1, viewportHeight.value));
  scrollTop.value = targetVirtualTop;
  adjusting = true;
  if (resolved === "auto") {
    vp.scrollTop = Math.round(vp.scrollHeight);
  } else {
    vp.scrollTo({ top: Math.round(vp.scrollHeight), behavior: "smooth" });
  }
  void nextTick(() => {
    if (unmounted || gen !== jumpGen) return;
    const curVp = viewport.value;
    if (curVp) {
      if (resolved === "auto") {
        curVp.scrollTop = Math.round(curVp.scrollHeight);
        nudgeWebKitPaint(curVp, content.value);
      }
      scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, curVp.scrollTop);
      verifyWindowCoversViewport();
    }
    requestAnimationFrame(() => {
      if (gen === jumpGen) adjusting = false;
    });
  });
  emit("update:follow", true);
}

async function scrollToItemStart(id: string, smooth = true) {
  const vp = viewport.value;
  if (!vp) return;
  const index = props.itemIds.indexOf(id);
  if (index < 0) return;
  if (vp.clientHeight > 0) viewportHeight.value = vp.clientHeight;
  pendingEndScroll = false;
  const gen = ++jumpGen;
  markActiveJump(id);

  const existingNode = nodes.get(id);
  if (existingNode?.isConnected && resolveJumpBehavior(smooth) === "smooth") {
    const maxTop = Math.max(0, vp.scrollHeight - vp.clientHeight);
    const targetTop = Math.round(
      Math.min(
        maxTop,
        Math.max(0, vp.scrollTop + existingNode.getBoundingClientRect().top - vp.getBoundingClientRect().top - 16),
      ),
    );
    if (Math.abs(targetTop - vp.scrollTop) <= viewportHeight.value) {
      applyViewportScroll(vp, targetTop, { smooth: true, content: content.value });
      emit("update:follow", maxTop - targetTop <= 56);
      return;
    }
  }

  adjusting = true;
  try {
    for (let pass = 0; pass < 3; pass++) {
      if (unmounted || gen !== jumpGen) return;
      const curVp = viewport.value;
      if (!curVp) return;
      syncMountedHeights(false);
      const idx = props.itemIds.indexOf(id);
      if (idx < 0) return;
      const virtualTarget = virtualItemScrollTop(heightsForIds.value, idx, viewportHeight.value, 16);
      scrollTop.value = virtualTarget;
      await nextTick();
      if (unmounted || gen !== jumpGen) return;

      const heightsChanged = syncMountedHeights(false);
      if (heightsChanged) {
        await nextTick();
        if (unmounted || gen !== jumpGen) return;
      }

      const node = nodes.get(id);
      if (node?.isConnected) {
        const maxTop = Math.max(0, curVp.scrollHeight - curVp.clientHeight);
        const rawTarget = curVp.scrollTop + node.getBoundingClientRect().top - curVp.getBoundingClientRect().top - 16;
        const targetTop = Math.round(Math.min(maxTop, Math.max(0, rawTarget)));
        curVp.scrollTop = targetTop;
        scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, curVp.scrollTop);
        await nextTick();
        if (unmounted || gen !== jumpGen) return;

        // Re-check after DOM patch in case spacers shifted when scrollTop.value updated.
        const postNode = nodes.get(id);
        if (postNode?.isConnected) {
          const postMaxTop = Math.max(0, curVp.scrollHeight - curVp.clientHeight);
          const postDelta = postNode.getBoundingClientRect().top - curVp.getBoundingClientRect().top - 16;
          const postTarget = Math.round(Math.min(postMaxTop, Math.max(0, curVp.scrollTop + postDelta)));
          if (Math.abs(postTarget - curVp.scrollTop) > 2) {
            curVp.scrollTop = postTarget;
            scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, curVp.scrollTop);
            await nextTick();
            if (unmounted || gen !== jumpGen) return;
          }
          break;
        }
      }
    }

    if (unmounted || gen !== jumpGen) return;
    const finalVp = viewport.value;
    if (finalVp) {
      scrollTop.value = clampVirtualScrollTop(totalHeight.value, viewportHeight.value, finalVp.scrollTop);
      await nextTick();
      if (unmounted || gen !== jumpGen) return;
      verifyWindowCoversViewport();
      nudgeWebKitPaint(finalVp, content.value);
      emit("update:follow", atBottom());
      emit("scroll", finalVp);
    }
  } finally {
    if (gen === jumpGen) {
      requestAnimationFrame(() => {
        if (gen === jumpGen) adjusting = false;
      });
    }
  }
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
  clearActiveJump();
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
    @wheel.passive="clearActiveJump"
    @touchstart.passive="clearActiveJump"
    @pointerdown.passive="clearActiveJump"
  >
    <div ref="content" class="max-w-[960px] mx-auto w-full px-3 pt-3 pb-4 min-h-full flex flex-col">
      <slot name="before" />
      <div :style="{ height: `${Math.round(layout.top)}px` }" class="flex-none" aria-hidden="true" />
      <div
        v-for="row in layout.rows"
        :key="String(row.item)"
        :ref="(el) => setNode(String(row.item), el)"
        :data-virtual-id="row.item"
        class="flex-none"
      >
        <slot :item="row.item" :index="row.index" />
      </div>
      <div :style="{ height: `${Math.round(layout.bottom)}px` }" class="flex-none" aria-hidden="true" />
      <slot name="after" />
    </div>
  </div>
</template>

<style scoped>
.xc-space-viewport {
  overflow-anchor: none;
  isolation: isolate;
}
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
