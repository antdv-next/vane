<script lang="ts">
const MAX_HEIGHT_CACHE_ENTRIES = 512;
const heightCache = new Map<string, number>();

function readCachedHeight(content: string): number | undefined {
  const h = heightCache.get(content);
  if (h === undefined) return undefined;
  heightCache.delete(content);
  heightCache.set(content, h);
  return h;
}

function writeCachedHeight(content: string, h: number): void {
  if (!content || h <= 0) return;
  heightCache.delete(content);
  heightCache.set(content, h);
  while (heightCache.size > MAX_HEIGHT_CACHE_ENTRIES) {
    const oldest = heightCache.keys().next().value;
    if (oldest === undefined) break;
    heightCache.delete(oldest);
  }
}
</script>

<script setup lang="ts">
import type { MarkedConfig } from "@antdv-next/x-markdown";
import { Icon } from "@iconify/vue";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import TextBlock from "./TextBlock.vue";

const props = withDefaults(
  defineProps<{
    content: string;
    streaming: boolean;
    config?: MarkedConfig;
    spaceRunId?: string;
    expanded?: boolean;
    follow?: boolean;
    /** Only collapse when the rendered block exceeds this natural height (px). */
    thresholdPx?: number;
    /** Visible height while collapsed (px). */
    collapsedPx?: number;
  }>(),
  {
    expanded: false,
    follow: false,
    thresholdPx: 420,
    collapsedPx: 320,
  },
);

const emit = defineEmits<{
  (e: "update:expanded", value: boolean): void;
}>();

const rootRef = ref<HTMLElement | null>(null);
const innerRef = ref<HTMLElement | null>(null);
const cachedHeight = props.streaming ? undefined : readCachedHeight(props.content);
const naturalHeight = ref(cachedHeight ?? 0);
let observer: ResizeObserver | null = null;

function applyHeight(h: number) {
  if (h > 0 && Math.abs(h - naturalHeight.value) >= 1) {
    naturalHeight.value = h;
  }
  if (!props.streaming) writeCachedHeight(props.content, h);
}

function measure() {
  const el = innerRef.value;
  if (!el) return;
  applyHeight(el.scrollHeight);
}

const isCollapsible = computed(() => naturalHeight.value > props.thresholdPx);
const isCollapsed = computed(() => isCollapsible.value && !props.expanded);

const bodyStyle = computed(() =>
  isCollapsed.value ? { maxHeight: `${props.collapsedPx}px` } : undefined,
);

function expand() {
  emit("update:expanded", true);
}

function collapse() {
  const root = rootRef.value;
  const msgEl = root?.closest<HTMLElement>("[data-message-id]") ?? root;
  const vp = root?.closest<HTMLElement>("[data-space-viewport]");
  const shouldScrollBack = Boolean(
    !props.follow && msgEl && vp && msgEl.getBoundingClientRect().top < vp.getBoundingClientRect().top + 12,
  );
  emit("update:expanded", false);
  if (shouldScrollBack && msgEl && vp) {
    void nextTick(() => {
      const vpRect = vp.getBoundingClientRect();
      const msgRect = msgEl.getBoundingClientRect();
      const targetTop = Math.max(0, vp.scrollTop + msgRect.top - vpRect.top - 16);
      const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
      vp.scrollTo({ top: targetTop, behavior: reduced ? "auto" : "smooth" });
    });
  }
}

watch(
  () => [props.content, props.streaming],
  () => {
    void nextTick(measure);
  },
);

onMounted(() => {
  if (cachedHeight === undefined) measure();
  if (typeof ResizeObserver !== "undefined" && innerRef.value) {
    observer = new ResizeObserver((entries) => {
      const entry = entries[entries.length - 1];
      if (!entry) return;
      applyHeight(entry.borderBoxSize?.[0]?.blockSize ?? entry.contentRect.height);
    });
    observer.observe(innerRef.value);
  }
});

onBeforeUnmount(() => {
  observer?.disconnect();
  observer = null;
});
</script>

<template>
  <div ref="rootRef" class="xc-collapsible-text" :class="{ 'is-collapsed': isCollapsed }">
    <div class="xc-collapsible-body" :style="bodyStyle">
      <div ref="innerRef">
        <TextBlock
          :content="props.content"
          :streaming="props.streaming"
          :config="props.config"
          :space-run-id="props.spaceRunId"
        />
      </div>

      <div v-if="isCollapsed" class="xc-collapsible-fade" aria-hidden="true" />
    </div>

    <div v-if="isCollapsed" class="xc-collapsible-toggle-row is-overlay">
      <button type="button" class="xc-collapsible-btn" aria-expanded="false" @click="expand">
        <span v-if="props.streaming" class="xc-collapsible-live-dot" aria-hidden="true" />
        <span>展开全部</span>
        <Icon icon="lucide:chevron-down" :width="13" :height="13" />
      </button>
    </div>

    <div v-else-if="isCollapsible && props.expanded" class="xc-collapsible-toggle-row">
      <button type="button" class="xc-collapsible-btn is-expanded" aria-expanded="true" @click="collapse">
        <span>收起</span>
        <Icon icon="lucide:chevron-up" :width="13" :height="13" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.xc-collapsible-text {
  position: relative;
}

.xc-collapsible-body {
  position: relative;
}

.xc-collapsible-text.is-collapsed .xc-collapsible-body {
  overflow: hidden;
}

.xc-collapsible-fade {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 76px;
  pointer-events: none;
  background: linear-gradient(
    to bottom,
    color-mix(in srgb, var(--bg) 0%, transparent) 0%,
    color-mix(in srgb, var(--bg) 78%, transparent) 58%,
    var(--bg) 100%
  );
}

.xc-collapsible-toggle-row {
  display: flex;
  justify-content: center;
  margin-top: 6px;
}

.xc-collapsible-toggle-row.is-overlay {
  position: relative;
  z-index: 2;
  margin-top: -16px;
}

.xc-collapsible-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 12px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  background: color-mix(in srgb, var(--surface-strong, var(--modal-bg)) 92%, transparent);
  color: var(--text-2);
  font-size: 12px;
  font-weight: 540;
  line-height: 1;
  cursor: pointer;
  box-shadow: var(--shadow-card);
  backdrop-filter: blur(8px);
  -webkit-backdrop-filter: blur(8px);
  transition: color 0.14s var(--ease), border-color 0.14s var(--ease), background-color 0.14s var(--ease), transform 0.14s var(--ease);
}

.xc-collapsible-btn:hover {
  color: var(--text);
  border-color: color-mix(in srgb, var(--ink) 28%, var(--border-strong));
  background: var(--hover);
}

.xc-collapsible-btn:active {
  transform: scale(0.97);
}

.xc-collapsible-btn.is-expanded {
  height: 24px;
  padding: 0 10px;
  font-size: 11.5px;
  background: transparent;
  border-color: var(--border);
  box-shadow: none;
  color: var(--text-3);
}

.xc-collapsible-btn.is-expanded:hover {
  color: var(--text);
  background: var(--hover);
  border-color: var(--border-strong);
}

.xc-collapsible-live-dot {
  width: 5px;
  height: 5px;
  border-radius: 999px;
  background: var(--ok);
  flex: none;
  animation: xc-pulse 1.2s ease-in-out infinite;
}

@media (prefers-reduced-motion: reduce) {
  .xc-collapsible-live-dot {
    animation: none;
  }
}
</style>
