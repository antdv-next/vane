<script setup lang="ts">
import {
  AudioOutlined,
  ExpandOutlined,
  MinusOutlined,
  PlusOutlined,
} from "@antdv-next/icons";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import {
  clampImagePan,
  clampImageScale,
  computeImageFitScale,
  wheelDeltaToZoomFactor,
  zoomAroundPoint,
  type ImagePan,
  type ImageViewportSize,
} from "../imageViewport";
import type { WorkspaceFileInfo } from "../types";
import TextBlock from "./TextBlock.vue";

export type RichPreviewKind = "image" | "svg" | "markdown" | "pdf" | "audio" | "video";

const props = defineProps<{
  kind: RichPreviewKind;
  filename: string;
  fileInfo: WorkspaceFileInfo | null;
  textContent: string;
}>();

const zoom = ref<number | "fit">("fit");
const pan = ref<ImagePan>({ x: 0, y: 0 });
const bgMode = ref<"checker" | "light" | "dark">("checker");
const naturalSize = ref<ImageViewportSize | null>(null);
const viewportSize = ref<ImageViewportSize>({ w: 0, h: 0 });
const mediaError = ref("");

const stageRef = ref<HTMLElement | null>(null);
const dragging = ref(false);
const interacting = ref(false);
let activePointerId: number | null = null;
let dragStartX = 0;
let dragStartY = 0;
let dragOriginPan: ImagePan = { x: 0, y: 0 };
let wheelIdleTimer: ReturnType<typeof setTimeout> | null = null;
let resizeObserver: ResizeObserver | null = null;

// Safe SVG Blob URL so live edits preview immediately without executing embedded scripts.
const svgBlobUrl = ref("");

function revokeSvgUrl() {
  if (svgBlobUrl.value) {
    URL.revokeObjectURL(svgBlobUrl.value);
    svgBlobUrl.value = "";
  }
}

watch(
  () => [props.kind, props.textContent] as const,
  ([kind, text]) => {
    revokeSvgUrl();
    if (kind === "svg" && text) {
      const blob = new Blob([text], { type: "image/svg+xml;charset=utf-8" });
      svgBlobUrl.value = URL.createObjectURL(blob);
    }
  },
  { immediate: true },
);

watch(
  () => [props.filename, props.kind, props.fileInfo?.url] as const,
  () => {
    zoom.value = "fit";
    pan.value = { x: 0, y: 0 };
    naturalSize.value = null;
    mediaError.value = "";
    dragging.value = false;
    activePointerId = null;
  },
);

function syncViewportSize() {
  const el = stageRef.value;
  if (!el) return;
  const rect = el.getBoundingClientRect();
  viewportSize.value = { w: rect.width, h: rect.height };
  if (naturalSize.value) {
    pan.value = clampImagePan(pan.value, viewportSize.value, naturalSize.value, effectiveScale.value);
  }
}

function attachResizeObserver(el: HTMLElement | null) {
  resizeObserver?.disconnect();
  resizeObserver = null;
  if (!el || typeof ResizeObserver === "undefined") return;
  syncViewportSize();
  resizeObserver = new ResizeObserver(() => syncViewportSize());
  resizeObserver.observe(el);
}

watch(stageRef, (el) => attachResizeObserver(el));

onMounted(() => {
  attachResizeObserver(stageRef.value);
});

onBeforeUnmount(() => {
  revokeSvgUrl();
  resizeObserver?.disconnect();
  if (wheelIdleTimer) clearTimeout(wheelIdleTimer);
});

const imageSrc = computed(() => {
  if (props.kind === "svg") {
    return svgBlobUrl.value || props.fileInfo?.url || "";
  }
  return props.fileInfo?.url || "";
});

const fitScale = computed(() => {
  if (!naturalSize.value) return 1;
  return computeImageFitScale(viewportSize.value, naturalSize.value, 40);
});

const effectiveScale = computed(() => (zoom.value === "fit" ? fitScale.value : zoom.value));

const isMoved = computed(() => zoom.value !== "fit" || Math.abs(pan.value.x) > 0.5 || Math.abs(pan.value.y) > 0.5);

const zoomPercent = computed(() => {
  if (zoom.value === "fit") return "适应";
  return `${Math.round(zoom.value * 100)}%`;
});

function setZoomCentered(nextScale: number) {
  const oldScale = effectiveScale.value;
  const clamped = clampImageScale(nextScale);
  const nextPan = zoomAroundPoint(pan.value, oldScale, clamped, 0, 0);
  zoom.value = Math.round(clamped * 1000) / 1000;
  pan.value = clampImagePan(nextPan, viewportSize.value, naturalSize.value, zoom.value);
}

function zoomIn() {
  setZoomCentered(effectiveScale.value * 1.25);
}

function zoomOut() {
  setZoomCentered(effectiveScale.value / 1.25);
}

function resetView() {
  zoom.value = "fit";
  pan.value = { x: 0, y: 0 };
}

function toggleFit() {
  if (isMoved.value) {
    resetView();
  } else {
    zoom.value = fitScale.value < 0.99 ? 1 : 2;
    pan.value = { x: 0, y: 0 };
  }
}

function onWheelZoom(e: WheelEvent) {
  if (mediaError.value || !imageSrc.value) return;
  e.preventDefault();
  const el = stageRef.value;
  if (!el) return;
  const rect = el.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return;

  interacting.value = true;
  if (wheelIdleTimer) clearTimeout(wheelIdleTimer);
  wheelIdleTimer = setTimeout(() => {
    interacting.value = false;
  }, 140);

  const oldScale = effectiveScale.value;
  const factor = wheelDeltaToZoomFactor(e.deltaY, e.deltaMode, e.ctrlKey || e.metaKey);
  const newScale = clampImageScale(oldScale * factor);
  if (Math.abs(newScale - oldScale) < 1e-4) return;

  const cursorX = e.clientX - (rect.left + rect.width / 2);
  const cursorY = e.clientY - (rect.top + rect.height / 2);
  const nextPan = zoomAroundPoint(pan.value, oldScale, newScale, cursorX, cursorY);

  zoom.value = Math.round(newScale * 1000) / 1000;
  pan.value = clampImagePan(nextPan, { w: rect.width, h: rect.height }, naturalSize.value, zoom.value);
}

function onPointerDown(e: PointerEvent) {
  if (mediaError.value || !imageSrc.value) return;
  if (e.button !== 0 && e.button !== 1) return;
  const el = stageRef.value;
  if (!el) return;
  e.preventDefault();
  activePointerId = e.pointerId;
  dragging.value = true;
  interacting.value = true;
  dragStartX = e.clientX;
  dragStartY = e.clientY;
  dragOriginPan = { x: pan.value.x, y: pan.value.y };
  try {
    el.setPointerCapture(e.pointerId);
  } catch {
    // Ignore pointer capture errors on synthetic events.
  }
}

function onPointerMove(e: PointerEvent) {
  if (!dragging.value || e.pointerId !== activePointerId) return;
  const dx = e.clientX - dragStartX;
  const dy = e.clientY - dragStartY;
  const nextPan = { x: dragOriginPan.x + dx, y: dragOriginPan.y + dy };
  pan.value = clampImagePan(nextPan, viewportSize.value, naturalSize.value, effectiveScale.value);
}

function endDrag(e: PointerEvent) {
  if (!dragging.value || e.pointerId !== activePointerId) return;
  const el = stageRef.value;
  if (el) {
    try {
      if (el.hasPointerCapture(e.pointerId)) el.releasePointerCapture(e.pointerId);
    } catch {
      // Ignore release errors.
    }
  }
  dragging.value = false;
  interacting.value = false;
  activePointerId = null;
}

function onDoubleClick(e: MouseEvent) {
  if (mediaError.value || !imageSrc.value) return;
  if (isMoved.value) {
    resetView();
    return;
  }
  const el = stageRef.value;
  if (!el) return;
  const rect = el.getBoundingClientRect();
  const oldScale = effectiveScale.value;
  const targetScale = fitScale.value < 0.99 ? 1 : 2;
  const cursorX = e.clientX - (rect.left + rect.width / 2);
  const cursorY = e.clientY - (rect.top + rect.height / 2);
  const nextPan = zoomAroundPoint(pan.value, oldScale, targetScale, cursorX, cursorY);
  zoom.value = targetScale;
  pan.value = clampImagePan(nextPan, { w: rect.width, h: rect.height }, naturalSize.value, targetScale);
}

function onImgLoad(e: Event) {
  mediaError.value = "";
  const img = e.target as HTMLImageElement | null;
  if (img && img.naturalWidth > 0 && img.naturalHeight > 0) {
    naturalSize.value = { w: img.naturalWidth, h: img.naturalHeight };
  }
  syncViewportSize();
}

function onMediaError(msg: string) {
  mediaError.value = msg;
}

const formattedSize = computed(() => {
  const bytes = props.fileInfo?.size;
  if (bytes == null || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
});

const displayName = computed(() => props.filename.split("/").pop() || props.filename);

const imgStyle = computed(() => {
  const transform = `translate3d(${pan.value.x}px, ${pan.value.y}px, 0) scale(${effectiveScale.value})`;
  if (naturalSize.value && viewportSize.value.w > 0 && viewportSize.value.h > 0) {
    return {
      width: `${naturalSize.value.w}px`,
      height: `${naturalSize.value.h}px`,
      maxWidth: "none",
      maxHeight: "none",
      transform,
      transformOrigin: "center center",
    };
  }
  return {
    maxWidth: zoom.value === "fit" ? "calc(100% - 40px)" : "none",
    maxHeight: zoom.value === "fit" ? "calc(100% - 40px)" : "none",
    width: "auto",
    height: "auto",
    transform,
    transformOrigin: "center center",
  };
});
</script>

<template>
  <!-- Image & SVG preview -->
  <div v-if="kind === 'image' || kind === 'svg'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
    <div
      ref="stageRef"
      class="flex-1 min-h-0 overflow-hidden flex items-center justify-center relative select-none touch-none"
      :class="[
        {
          'ws-pv-checker': bgMode === 'checker',
          'bg-[#ffffff]': bgMode === 'light',
          'bg-[#14161a]': bgMode === 'dark',
        },
        !mediaError && imageSrc ? (dragging ? 'cursor-grabbing' : 'cursor-grab') : '',
      ]"
      @wheel.prevent="onWheelZoom"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="endDrag"
      @pointercancel="endDrag"
      @dblclick="onDoubleClick"
    >
      <div v-if="mediaError" class="ws-pv-state err">
        <span>{{ mediaError }}</span>
      </div>
      <img
        v-else-if="imageSrc"
        :src="imageSrc"
        :alt="displayName"
        class="block select-none object-contain rounded-[4px] flex-none will-change-transform"
        :class="{ 'ws-pv-img-smooth': !interacting }"
        :style="imgStyle"
        draggable="false"
        @load="onImgLoad"
        @error="onMediaError('图片加载失败或格式不受当前浏览器支持')"
      />
    </div>

    <div class="flex-none flex items-center justify-between gap-2 px-3 py-[6px] border-0 border-t border-solid border-line bg-surface-2 text-[11px] text-ink-3">
      <div class="inline-flex items-center gap-2 min-w-0 truncate font-mono">
        <span v-if="naturalSize">{{ naturalSize.w }} × {{ naturalSize.h }}</span>
        <span v-if="naturalSize && formattedSize" class="opacity-40">·</span>
        <span v-if="formattedSize">{{ formattedSize }}</span>
        <span v-if="naturalSize || formattedSize" class="hidden md:inline opacity-40">·</span>
        <span class="hidden md:inline font-sans opacity-80">滚轮缩放 · 拖动平移 · 双击复原</span>
      </div>

      <div class="inline-flex items-center gap-2 flex-none">
        <div class="ws-pv-seg" role="group" aria-label="背景切换">
          <button
            type="button"
            class="ws-pv-seg-btn"
            :class="{ active: bgMode === 'checker' }"
            title="透明棋盘格背景"
            @click="bgMode = 'checker'"
          >
            透明
          </button>
          <button
            type="button"
            class="ws-pv-seg-btn"
            :class="{ active: bgMode === 'light' }"
            title="浅色背景"
            @click="bgMode = 'light'"
          >
            浅色
          </button>
          <button
            type="button"
            class="ws-pv-seg-btn"
            :class="{ active: bgMode === 'dark' }"
            title="深色背景"
            @click="bgMode = 'dark'"
          >
            深色
          </button>
        </div>

        <div class="inline-flex items-center gap-[2px]">
          <button type="button" class="ws-pv-icon-btn" title="缩小" @click="zoomOut">
            <MinusOutlined />
          </button>
          <button
            type="button"
            class="ws-pv-btn min-w-[46px] justify-center font-mono"
            title="切换适应窗口 / 100%"
            @click="toggleFit"
          >
            {{ zoomPercent }}
          </button>
          <button type="button" class="ws-pv-icon-btn" title="放大" @click="zoomIn">
            <PlusOutlined />
          </button>
          <button
            v-if="isMoved"
            type="button"
            class="ws-pv-icon-btn"
            title="重置视图（适应窗口）"
            @click="resetView"
          >
            <ExpandOutlined />
          </button>
        </div>
      </div>
    </div>
  </div>

  <!-- Markdown preview -->
  <div v-else-if="kind === 'markdown'" class="flex-1 min-h-0 overflow-y-auto px-8 py-6 pb-12 select-text">
    <div class="max-w-[820px] mx-auto">
      <TextBlock :content="textContent" :streaming="false" />
    </div>
  </div>

  <!-- PDF preview -->
  <div v-else-if="kind === 'pdf'" class="flex-1 min-h-0 flex flex-col overflow-hidden bg-surface-2">
    <iframe
      v-if="fileInfo?.url"
      :src="fileInfo.url"
      :title="displayName"
      class="flex-1 w-full h-full border-0"
    />
  </div>

  <!-- Video preview (HTTP Range streaming) -->
  <div v-else-if="kind === 'video'" class="flex-1 min-h-0 flex flex-col overflow-hidden bg-[#0c0d10]">
    <div class="flex-1 min-h-0 flex items-center justify-center p-4 overflow-hidden">
      <div v-if="mediaError" class="ws-pv-state err">
        <span>{{ mediaError }}</span>
      </div>
      <video
        v-else-if="fileInfo?.url"
        :key="fileInfo.url"
        :src="fileInfo.url"
        controls
        playsinline
        preload="metadata"
        class="max-w-full max-h-full rounded-[6px] outline-none"
        @error="onMediaError('视频解码失败或当前浏览器不支持该编码格式')"
      />
    </div>
    <div v-if="formattedSize" class="flex-none flex items-center justify-between px-3 py-[6px] border-0 border-t border-solid border-line bg-surface-2 text-[11px] text-ink-3 font-mono">
      <span>{{ fileInfo?.mimeType }}</span>
      <span>{{ formattedSize }}</span>
    </div>
  </div>

  <!-- Audio preview (HTTP Range streaming) -->
  <div v-else-if="kind === 'audio'" class="flex-1 min-h-0 flex flex-col items-center justify-center p-6 gap-4">
    <div class="w-full max-w-[420px] rounded-[12px] border border-solid border-line bg-surface-2 p-5 flex flex-col items-center gap-3 shadow-sm">
      <div class="w-11 h-11 rounded-full bg-hover flex items-center justify-center text-[18px] text-ink-2">
        <AudioOutlined />
      </div>
      <div class="text-[13px] font-medium text-ink truncate max-w-full" :title="displayName">
        {{ displayName }}
      </div>
      <div v-if="formattedSize" class="text-[11px] text-ink-3 font-mono">
        {{ fileInfo?.mimeType }} · {{ formattedSize }}
      </div>
      <div v-if="mediaError" class="text-[12px] text-err text-center">
        {{ mediaError }}
      </div>
      <audio
        v-else-if="fileInfo?.url"
        :key="fileInfo.url"
        :src="fileInfo.url"
        controls
        preload="metadata"
        class="w-full mt-1"
        @error="onMediaError('音频解码失败或当前浏览器不支持该格式')"
      />
    </div>
  </div>
</template>

<style scoped>
@media (prefers-reduced-motion: no-preference) {
  .ws-pv-img-smooth {
    transition: transform 0.14s cubic-bezier(0.22, 1, 0.36, 1);
  }
}
</style>
