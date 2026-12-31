<script setup lang="ts">
import {
  AimOutlined,
  BorderOutlined,
  CloseOutlined,
  ExportOutlined,
  LayoutOutlined,
  LinkOutlined,
  LoadingOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MinusOutlined,
  PushpinFilled,
  PushpinOutlined,
  SaveOutlined,
  SwitcherOutlined,
  UndoOutlined,
} from "@antdv-next/icons";
import { App, Spin, Tooltip, message } from "antdv-next";
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { api, inApp } from "../api";
import { defineSkeletonAsyncComponent } from "../asyncComponent";
import { renderFileIcon } from "../fileIcons";
import { isDark, isMac, revealWorkspaceFileInTree, setFileViewerMode, store } from "../store";
import {
  activeEditorTab,
  clearAllEditorTabs,
  isBinaryMediaKind,
  isTabDirty,
  languageLabelFor,
  pinEditorTab,
  removeEditorTab,
  removeEditorTabs,
  revertEditorTab,
  saveEditorTab,
  setActiveEditorTab,
  supportsDualMode,
  updateEditorTabDraft,
  workspaceEditor,
  type EditorTab,
} from "../workspaceEditor";
import WindowControls from "./WindowControls.vue";

const CodeEditor = defineSkeletonAsyncComponent(() => import("./CodeEditor.vue"), "editor");
const FilePreview = defineSkeletonAsyncComponent(() => import("./FilePreview.vue"), "editor");

const props = withDefaults(
  defineProps<{
    /** When true, fills a dedicated native OS window (`/?window=editor`) instead of an in-page floating panel. */
    standalone?: boolean;
    /** When true, renders docked inline inside the right WorkspacePanel instead of floating. */
    docked?: boolean;
    /** When true, omits the internal editor tab strip (used when WorkspacePanel renders unified top-level tabs). */
    hideTabBar?: boolean;
    /** In docked unified-tab mode, indicates whether this editor pane is currently visible/active. */
    active?: boolean;
    /** In docked mode, whether the adjacent explorer/search sidebar is collapsed. */
    explorerCollapsed?: boolean;
  }>(),
  { standalone: false, docked: false, hideTabBar: false, active: true, explorerCollapsed: false },
);

const emit = defineEmits<{
  toggleExplorer: [];
}>();

const editorVisible = computed(
  () => props.standalone || (workspaceEditor.open && (!props.docked || props.active)),
);
const editorDark = ref(isDark.value);
watch([isDark, editorVisible], ([dark, visible]) => {
  if (visible) editorDark.value = dark;
});

const isFloating = computed(() => !props.standalone && !props.docked);

const BOUNDS_KEY = "x-chat.floatingEditorBounds";
const MIN_W = 420;
const MIN_H = 300;
const VIEW_PAD = 10;

const { modal } = App.useApp();
const alwaysOnTop = ref(false);

interface WindowBounds {
  x: number;
  y: number;
  w: number;
  h: number;
}

const viewport = reactive({
  w: typeof window !== "undefined" ? window.innerWidth : 1280,
  h: typeof window !== "undefined" ? window.innerHeight : 800,
});

const sidebarWidth = computed(() => (store.sidebarCollapsed ? 0 : 272));
const effectiveWorkspaceWidth = computed(() => {
  if (!store.workspaceOpen) return 0;
  const avail = Math.max(320, viewport.w - sidebarWidth.value);
  const minChat = Math.min(340, Math.floor(avail * 0.42));
  const maxW = Math.max(220, avail - minChat);
  return Math.min(store.workspaceWidth, maxW);
});

function computeDefaultBounds(): WindowBounds {
  const leftEdge = sidebarWidth.value;
  const rightEdge = viewport.w - effectiveWorkspaceWidth.value;
  const availW = Math.max(MIN_W, rightEdge - leftEdge);
  const w = Math.min(820, Math.max(MIN_W, Math.round(availW - 44)));
  const h = Math.min(640, Math.max(MIN_H, Math.round(viewport.h - 92)));
  const x = Math.max(VIEW_PAD, Math.round(leftEdge + (availW - w) / 2));
  const y = Math.max(24, Math.round((viewport.h - h) / 2));
  return clampBounds({ x, y, w, h });
}

function clampBounds(b: WindowBounds): WindowBounds {
  const maxW = Math.max(MIN_W, viewport.w - VIEW_PAD * 2);
  const maxH = Math.max(MIN_H, viewport.h - VIEW_PAD * 2);
  const w = Math.min(maxW, Math.max(MIN_W, Math.round(b.w)));
  const h = Math.min(maxH, Math.max(MIN_H, Math.round(b.h)));
  const minVisibleX = 160;
  const x = Math.min(viewport.w - minVisibleX, Math.max(VIEW_PAD - w + minVisibleX, Math.round(b.x)));
  const y = Math.min(viewport.h - 48, Math.max(VIEW_PAD, Math.round(b.y)));
  return { x, y, w, h };
}

function loadStoredBounds(): WindowBounds | null {
  try {
    const raw = localStorage.getItem(BOUNDS_KEY);
    if (!raw) return null;
    const p = JSON.parse(raw) as Partial<WindowBounds>;
    if (
      typeof p.x === "number" &&
      typeof p.y === "number" &&
      typeof p.w === "number" &&
      typeof p.h === "number" &&
      Number.isFinite(p.x) &&
      Number.isFinite(p.y) &&
      Number.isFinite(p.w) &&
      Number.isFinite(p.h)
    ) {
      return clampBounds({ x: p.x, y: p.y, w: p.w, h: p.h });
    }
  } catch {
    /* ignore corrupt storage */
  }
  return null;
}

const bounds = reactive<WindowBounds>(loadStoredBounds() ?? computeDefaultBounds());
let boundsInitialized = Boolean(loadStoredBounds());

function persistBounds() {
  try {
    localStorage.setItem(BOUNDS_KEY, JSON.stringify({ x: bounds.x, y: bounds.y, w: bounds.w, h: bounds.h }));
  } catch {
    /* ignore quota errors */
  }
}

watch(
  () => workspaceEditor.open,
  (isOpen) => {
    if (!isOpen || !isFloating.value) return;
    if (!boundsInitialized) {
      Object.assign(bounds, computeDefaultBounds());
      boundsInitialized = true;
    } else {
      Object.assign(bounds, clampBounds(bounds));
    }
  },
  { immediate: true },
);

const windowStyle = computed(() => {
  if (!isFloating.value) return undefined;
  if (workspaceEditor.maximized) {
    const left = sidebarWidth.value + VIEW_PAD;
    const right = effectiveWorkspaceWidth.value + VIEW_PAD;
    const width = Math.max(MIN_W, viewport.w - left - right);
    const height = Math.max(MIN_H, viewport.h - VIEW_PAD * 2);
    return {
      left: `${Math.min(left, viewport.w - width - VIEW_PAD)}px`,
      top: `${VIEW_PAD}px`,
      width: `${width}px`,
      height: `${height}px`,
    };
  }
  return {
    left: `${bounds.x}px`,
    top: `${bounds.y}px`,
    width: `${bounds.w}px`,
    height: `${bounds.h}px`,
  };
});

// In-page dragging & 8-direction resizing (web mode only; desktop native OS window drags natively)
const interacting = ref<"drag" | "resize" | null>(null);
let dragStartX = 0;
let dragStartY = 0;
let startBounds: WindowBounds = { x: 0, y: 0, w: 0, h: 0 };
let resizeDir = "";

function onHeaderPointerDown(e: PointerEvent) {
  if (!isFloating.value || e.button !== 0) return;
  const target = e.target as HTMLElement | null;
  if (target?.closest("button, [role='tab'], input, .xc-tab-strip-item")) return;
  e.preventDefault();

  if (workspaceEditor.maximized) {
    const ratioX = Math.max(0.15, Math.min(0.85, e.clientX / Math.max(1, viewport.w)));
    workspaceEditor.maximized = false;
    bounds.x = Math.round(e.clientX - bounds.w * ratioX);
    bounds.y = Math.max(VIEW_PAD, Math.round(e.clientY - 18));
    Object.assign(bounds, clampBounds(bounds));
  }

  interacting.value = "drag";
  dragStartX = e.clientX;
  dragStartY = e.clientY;
  startBounds = { ...bounds };
  window.addEventListener("pointermove", onPointerMove);
  window.addEventListener("pointerup", onPointerUp);
}

function onResizePointerDown(dir: string, e: PointerEvent) {
  if (!isFloating.value || e.button !== 0 || workspaceEditor.maximized) return;
  e.preventDefault();
  e.stopPropagation();
  interacting.value = "resize";
  resizeDir = dir;
  dragStartX = e.clientX;
  dragStartY = e.clientY;
  startBounds = { ...bounds };
  window.addEventListener("pointermove", onPointerMove);
  window.addEventListener("pointerup", onPointerUp);
}

function onPointerMove(e: PointerEvent) {
  const dx = e.clientX - dragStartX;
  const dy = e.clientY - dragStartY;

  if (interacting.value === "drag") {
    const next = clampBounds({
      x: startBounds.x + dx,
      y: startBounds.y + dy,
      w: startBounds.w,
      h: startBounds.h,
    });
    bounds.x = next.x;
    bounds.y = next.y;
    return;
  }

  if (interacting.value === "resize") {
    let { x, y, w, h } = startBounds;
    const maxW = viewport.w - VIEW_PAD * 2;
    const maxH = viewport.h - VIEW_PAD * 2;

    if (resizeDir.includes("e")) {
      w = Math.max(MIN_W, Math.min(maxW, startBounds.w + dx));
    }
    if (resizeDir.includes("s")) {
      h = Math.max(MIN_H, Math.min(maxH, startBounds.h + dy));
    }
    if (resizeDir.includes("w")) {
      const clampedW = Math.max(MIN_W, Math.min(startBounds.x + startBounds.w - VIEW_PAD, startBounds.w - dx));
      x = startBounds.x + (startBounds.w - clampedW);
      w = clampedW;
    }
    if (resizeDir.includes("n")) {
      const clampedH = Math.max(MIN_H, Math.min(startBounds.y + startBounds.h - VIEW_PAD, startBounds.h - dy));
      y = startBounds.y + (startBounds.h - clampedH);
      h = clampedH;
    }

    bounds.x = Math.round(x);
    bounds.y = Math.round(y);
    bounds.w = Math.round(w);
    bounds.h = Math.round(h);
  }
}

function onPointerUp() {
  if (!interacting.value) return;
  interacting.value = null;
  window.removeEventListener("pointermove", onPointerMove);
  window.removeEventListener("pointerup", onPointerUp);
  persistBounds();
}

function toggleMaximize() {
  if (!isFloating.value) return;
  workspaceEditor.maximized = !workspaceEditor.maximized;
}

function minimizeWindow() {
  workspaceEditor.open = false;
}

function switchToDocked() {
  void setFileViewerMode("docked");
}

async function toggleAlwaysOnTop() {
  const next = !alwaysOnTop.value;
  try {
    await api.editorSetAlwaysOnTop(next);
    alwaysOnTop.value = next;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

// Tab helpers & disambiguated parent folders for duplicate basenames
const tabStripRef = ref<HTMLElement | null>(null);

function basename(p: string): string {
  return p.split("/").pop() || p;
}

function parentHint(p: string): string {
  const idx = p.lastIndexOf("/");
  if (idx < 0) return "";
  const dir = p.slice(0, idx);
  const segs = dir.split("/");
  return segs.length > 2 ? `…/${segs.slice(-2).join("/")}` : dir;
}

const duplicateNames = computed(() => {
  const counts = new Map<string, number>();
  for (const t of workspaceEditor.tabs) {
    const b = basename(t.path);
    counts.set(b, (counts.get(b) ?? 0) + 1);
  }
  const dups = new Set<string>();
  for (const [name, c] of counts) {
    if (c > 1) dups.add(name);
  }
  return dups;
});

watch(
  () => workspaceEditor.activePath,
  async (path) => {
    if (props.standalone) {
      document.title = path ? `${basename(path)} — Vane` : "代码编辑器 — Vane";
    }
    if (!path) return;
    await nextTick();
    const strip = tabStripRef.value;
    if (!strip) return;
    const activeEl = strip.querySelector<HTMLElement>(`[data-tab-path="${CSS.escape(path)}"]`);
    activeEl?.scrollIntoView({ block: "nearest", inline: "nearest" });
  },
  { immediate: true },
);

function onTabStripWheel(e: WheelEvent) {
  const strip = tabStripRef.value;
  if (!strip || strip.scrollWidth <= strip.clientWidth) return;
  if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
    e.preventDefault();
    strip.scrollLeft += e.deltaY;
  }
}

// Dirty-aware closing
function confirmAndClosePaths(paths: string[], title: string, content: string) {
  const dirty = workspaceEditor.tabs.filter((t) => paths.includes(t.path) && isTabDirty(t));
  if (!dirty.length) {
    removeEditorTabs(paths);
    return;
  }
  modal.confirm({
    centered: true,
    title,
    content,
    okText: "放弃更改并关闭",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: () => removeEditorTabs(paths),
  });
}

function requestCloseTab(tab: EditorTab) {
  if (!isTabDirty(tab)) {
    removeEditorTab(tab.path);
    return;
  }
  modal.confirm({
    centered: true,
    title: "放弃未保存的更改？",
    content: `文件「${basename(tab.path)}」有未保存的编辑，关闭将丢失这些更改。`,
    okText: "放弃并关闭",
    cancelText: "继续编辑",
    okButtonProps: { danger: true },
    onOk: () => removeEditorTab(tab.path),
  });
}

function requestCloseWindow() {
  const dirtyCount = workspaceEditor.tabs.filter((t) => isTabDirty(t)).length;
  if (dirtyCount === 0) {
    clearAllEditorTabs();
    return;
  }
  modal.confirm({
    centered: true,
    title: "关闭所有标签页？",
    content: `当前有 ${dirtyCount} 个文件存在未保存的更改，关闭窗口将丢弃这些编辑。`,
    okText: "全部关闭",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: () => clearAllEditorTabs(),
  });
}

function revealInTree(relPath: string) {
  if (props.standalone) {
    void api.editorSync({ action: "reveal", cwd: workspaceEditor.cwd, path: relPath }).catch(() => {});
    return;
  }
  if (props.docked && props.explorerCollapsed) {
    emit("toggleExplorer");
  }
  revealWorkspaceFileInTree(relPath);
}

// Tab right-click context menu
const tabCtx = ref<{ open: boolean; x: number; y: number; path: string }>({
  open: false,
  x: 0,
  y: 0,
  path: "",
});

const tabCtxTarget = computed(() => workspaceEditor.tabs.find((t) => t.path === tabCtx.value.path) ?? null);
const tabCtxIndex = computed(() => workspaceEditor.tabs.findIndex((t) => t.path === tabCtx.value.path));

function closeTabCtx() {
  if (tabCtx.value.open) tabCtx.value.open = false;
}

function onTabContextMenu(tab: EditorTab, e: MouseEvent) {
  if (e.shiftKey) return;
  e.preventDefault();
  e.stopPropagation();
  const menuW = 168;
  const menuH = 264;
  tabCtx.value = {
    open: true,
    x: Math.max(8, Math.min(e.clientX, viewport.w - menuW - 8)),
    y: Math.max(8, Math.min(e.clientY, viewport.h - menuH - 8)),
    path: tab.path,
  };
}

async function onTabCtxAction(action: "pin" | "close" | "closeOthers" | "closeRight" | "closeAll" | "copyPath" | "reveal") {
  const target = tabCtxTarget.value;
  const idx = tabCtxIndex.value;
  closeTabCtx();
  if (!target) return;

  if (action === "pin") {
    pinEditorTab(target.path);
    return;
  }
  if (action === "close") {
    requestCloseTab(target);
    return;
  }
  if (action === "closeOthers") {
    const others = workspaceEditor.tabs.filter((t) => t.path !== target.path).map((t) => t.path);
    confirmAndClosePaths(others, "关闭其他标签页？", "部分其他标签页包含未保存的更改，确定放弃并关闭吗？");
    return;
  }
  if (action === "closeRight") {
    if (idx < 0) return;
    const right = workspaceEditor.tabs.slice(idx + 1).map((t) => t.path);
    confirmAndClosePaths(right, "关闭右侧标签页？", "右侧部分标签页包含未保存的更改，确定放弃并关闭吗？");
    return;
  }
  if (action === "closeAll") {
    requestCloseWindow();
    return;
  }
  if (action === "copyPath") {
    try {
      await navigator.clipboard.writeText(target.path);
      message.success("已复制相对路径");
    } catch {
      message.error("复制失败");
    }
    return;
  }
  if (action === "reveal") {
    revealInTree(target.path);
  }
}

// Active file actions
const activeTab = computed(() => activeEditorTab.value);
const activeDirty = computed(() => isTabDirty(activeTab.value));
const activeBinary = computed(() => Boolean(activeTab.value && isBinaryMediaKind(activeTab.value.kind)));
const activeDualMode = computed(() => Boolean(activeTab.value && supportsDualMode(activeTab.value.kind)));
const showSourceActions = computed(() => {
  const t = activeTab.value;
  if (!t) return false;
  return (
    !isBinaryMediaKind(t.kind) &&
    !t.loading &&
    !t.loadError &&
    !t.sourceLoadError &&
    (!supportsDualMode(t.kind) || t.viewMode === "source" || isTabDirty(t))
  );
});

const breadcrumbs = computed(() => (activeTab.value?.path ?? "").split("/").filter(Boolean));
const workspaceFolderName = computed(() => {
  const parts = workspaceEditor.cwd.replace(/\\/g, "/").split("/").filter(Boolean);
  return parts[parts.length - 1] || "";
});
const activeLineCount = computed(() => {
  const text = activeTab.value?.draft ?? "";
  if (!text) return 0;
  return text.split("\n").length;
});
const activeCharCount = computed(() => (activeTab.value?.draft ?? "").length);
const showDualModeToggle = computed(
  () => activeDualMode.value && !activeTab.value?.loading && !activeTab.value?.loadError,
);
const cursorInfo = ref<{ line: number; col: number; lines: number }>({ line: 1, col: 1, lines: 1 });

watch(
  () => activeTab.value?.path,
  () => {
    cursorInfo.value = { line: 1, col: 1, lines: 1 };
  },
);

const formattedActiveSize = computed(() => {
  const bytes = activeTab.value?.fileInfo?.size;
  if (bytes == null || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
});

const anyDirtyTab = computed(() => workspaceEditor.tabs.some((t) => isTabDirty(t)));

async function handleSaveActive() {
  const tab = activeTab.value;
  if (!tab || !isTabDirty(tab) || tab.saving) return;
  try {
    const ok = await saveEditorTab(tab.path);
    if (ok) message.success(`已保存 ${basename(tab.path)}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function handleRevertActive() {
  const tab = activeTab.value;
  if (!tab || !isTabDirty(tab)) return;
  modal.confirm({
    centered: true,
    title: "撤回未保存的更改？",
    content: `确定将「${basename(tab.path)}」恢复到上次保存时的内容吗？`,
    okText: "撤回",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: () => revertEditorTab(tab.path),
  });
}

async function handleCopyRelPath() {
  const tab = activeTab.value;
  if (!tab) return;
  try {
    await navigator.clipboard.writeText(tab.path);
    message.success("已复制相对路径");
  } catch {
    message.error("复制失败");
  }
}

async function handleOpenExternal() {
  const tab = activeTab.value;
  if (!tab || !workspaceEditor.cwd) return;
  if (inApp) {
    try {
      await api.openLink(tab.path, workspaceEditor.cwd);
    } catch (e) {
      message.error(e instanceof Error ? e.message : String(e));
    }
    return;
  }
  if (tab.fileInfo?.url) {
    window.open(tab.fileInfo.url, "_blank", "noopener");
  }
}

function onWindowResize() {
  viewport.w = window.innerWidth;
  viewport.h = window.innerHeight;
  if (!props.standalone) {
    Object.assign(bounds, clampBounds(bounds));
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === "Escape") {
    if (tabCtx.value.open) {
      closeTabCtx();
      return;
    }
  }
  if (!props.standalone && !workspaceEditor.open) return;
  if (props.docked && !props.active) return;
  const mod = navigator.platform.includes("Mac") ? e.metaKey : e.ctrlKey;
  const key = e.key.toLowerCase();
  if (mod && key === "s" && activeDirty.value) {
    e.preventDefault();
    void handleSaveActive();
  } else if (props.standalone && mod && key === "w" && activeTab.value) {
    e.preventDefault();
    requestCloseTab(activeTab.value);
  }
}

onMounted(() => {
  window.addEventListener("resize", onWindowResize);
  window.addEventListener("pointerdown", closeTabCtx);
  window.addEventListener("blur", closeTabCtx);
  window.addEventListener("keydown", onKeydown);
});

onBeforeUnmount(() => {
  window.removeEventListener("resize", onWindowResize);
  window.removeEventListener("pointermove", onPointerMove);
  window.removeEventListener("pointerup", onPointerUp);
  window.removeEventListener("pointerdown", closeTabCtx);
  window.removeEventListener("blur", closeTabCtx);
  window.removeEventListener("keydown", onKeydown);
});
</script>

<template>
  <Teleport to="body" :disabled="props.standalone || props.docked">
    <!-- Multi-Tab Code & Preview Window (native OS window when standalone, docked in WorkspacePanel when docked, or in-page floating window) -->
    <section
      v-if="props.standalone || (workspaceEditor.open && workspaceEditor.tabs.length > 0)"
      :class="
        props.standalone
          ? 'w-full h-100dvh flex flex-col overflow-hidden bg-modal relative z-1'
          : props.docked
            ? 'w-full h-full min-h-0 flex flex-col overflow-hidden bg-modal relative'
            : [
                'xc-float-win fixed z-[900] flex flex-col overflow-hidden rounded-[13px] border border-solid border-line-strong shadow-pop',
                interacting ? 'select-none transition-none' : 'transition-[box-shadow] duration-150',
              ]
      "
      :style="windowStyle"
      :role="isFloating ? 'dialog' : undefined"
      :aria-modal="isFloating ? 'false' : undefined"
      aria-label="代码编辑器窗口"
      @contextmenu.stop
    >
      <!-- 8-direction resize handles (in-page floating mode only) -->
      <template v-if="isFloating && !workspaceEditor.maximized">
        <div class="xc-rz xc-rz-n" @pointerdown="onResizePointerDown('n', $event)" />
        <div class="xc-rz xc-rz-s" @pointerdown="onResizePointerDown('s', $event)" />
        <div class="xc-rz xc-rz-e" @pointerdown="onResizePointerDown('e', $event)" />
        <div class="xc-rz xc-rz-w" @pointerdown="onResizePointerDown('w', $event)" />
        <div class="xc-rz xc-rz-ne" @pointerdown="onResizePointerDown('ne', $event)" />
        <div class="xc-rz xc-rz-nw" @pointerdown="onResizePointerDown('nw', $event)" />
        <div class="xc-rz xc-rz-se" @pointerdown="onResizePointerDown('se', $event)" />
        <div class="xc-rz xc-rz-sw" @pointerdown="onResizePointerDown('sw', $event)" />
      </template>

      <!-- Top Tab Bar -->
      <header
        v-if="!props.hideTabBar"
        class="xc-float-tabbar flex-none h-[38px] flex items-stretch border-0 border-b border-solid border-line bg-surface-2 select-none"
        :class="
          props.standalone
            ? 'drag'
            : props.docked
              ? ''
              : interacting === 'drag'
                ? 'cursor-grabbing'
                : 'cursor-grab'
        "
        @pointerdown="onHeaderPointerDown"
        @dblclick.self="toggleMaximize"
      >
        <!-- Toggle adjacent file tree / search sidebar button (docked mode) -->
        <div
          v-if="props.docked"
          class="flex-none flex items-center px-[6px] border-0 border-r border-solid border-line"
        >
          <Tooltip :title="props.explorerCollapsed ? '展开文件树' : '收起文件树'" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[12px] transition-colors duration-120 hover:bg-hover hover:text-ink"
              @click="emit('toggleExplorer')"
            >
              <MenuUnfoldOutlined v-if="props.explorerCollapsed" />
              <MenuFoldOutlined v-else />
            </button>
          </Tooltip>
        </div>

        <!-- Dedicated macOS traffic lights zone -->
        <div
          v-if="props.standalone && isMac"
          class="w-[78px] flex-none border-0 border-r border-solid border-line"
        />

        <div
          ref="tabStripRef"
          class="xc-float-tabs flex-1 min-w-0 flex items-stretch overflow-x-auto overflow-y-hidden"
          role="tablist"
          aria-label="已打开的文件标签"
          @wheel="onTabStripWheel"
          @dblclick.self="toggleMaximize"
        >
          <div
            v-for="tab in workspaceEditor.tabs"
            :key="tab.path"
            :data-tab-path="tab.path"
            role="tab"
            :aria-selected="tab.path === workspaceEditor.activePath"
            class="xc-tab-strip-item no-drag group/tab relative flex-none max-w-[220px] min-w-[104px] flex items-center gap-[7px] pl-[12px] pr-[8px] border-0 border-r border-solid border-line text-[12px] cursor-pointer transition-colors duration-120"
            :class="
              tab.path === workspaceEditor.activePath
                ? 'is-active bg-modal text-ink font-medium'
                : 'bg-transparent text-ink-3 hover:bg-hover hover:text-ink-2'
            "
            :title="tab.preview ? `${tab.path}（预览标签，双击固定）` : tab.path"
            @click="setActiveEditorTab(tab.path)"
            @dblclick.stop="pinEditorTab(tab.path)"
            @auxclick.middle.prevent.stop="requestCloseTab(tab)"
            @contextmenu="onTabContextMenu(tab, $event)"
          >
            <component :is="renderFileIcon(tab.path, false, false, 14)" class="flex-none" />
            <span class="truncate leading-[18px]" :class="{ italic: tab.preview }">
              {{ basename(tab.path) }}
            </span>
            <span
              v-if="duplicateNames.has(basename(tab.path)) && parentHint(tab.path)"
              class="text-[10.5px] text-ink-3 opacity-75 truncate max-w-[72px] font-mono"
            >
              {{ parentHint(tab.path) }}
            </span>

            <button
              type="button"
              class="no-drag ml-auto flex-none w-[18px] h-[18px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent cursor-pointer transition-colors duration-120 hover:bg-active"
              :title="isTabDirty(tab) ? '关闭（有未保存更改）' : '关闭标签'"
              @click.stop="requestCloseTab(tab)"
            >
              <span
                v-if="isTabDirty(tab)"
                class="w-[6px] h-[6px] rounded-full bg-warn group-hover/tab:hidden"
              />
              <CloseOutlined
                class="text-[9.5px] text-ink-3 group-hover/tab:text-ink"
                :class="
                  isTabDirty(tab)
                    ? 'hidden group-hover/tab:inline-block'
                    : tab.path === workspaceEditor.activePath
                      ? 'opacity-65 hover:opacity-100'
                      : 'opacity-0 group-hover/tab:opacity-100'
                "
              />
            </button>

            <!-- VS Code-style bottom active indicator -->
            <span
              v-if="tab.path === workspaceEditor.activePath"
              class="pointer-events-none absolute left-0 right-0 bottom-0 h-[2px] bg-ink rounded-t-[1px]"
            />
          </div>
        </div>

        <!-- Window Controls -->
        <div
          class="no-drag flex-none flex items-center gap-[3px] px-[8px]"
          :class="props.standalone ? '' : 'border-0 border-l border-solid border-line bg-surface-2'"
        >
          <template v-if="props.standalone">
            <Tooltip :title="alwaysOnTop ? '取消窗口置顶' : '窗口置顶（浮于其他窗口上方）'" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="inline-grid place-items-center w-[26px] h-[26px] border-0 p-0 rounded-[7px] cursor-pointer text-[12.5px] transition-colors duration-120"
                :class="
                  alwaysOnTop
                    ? 'bg-active text-ink'
                    : 'bg-transparent text-ink-3 hover:bg-hover hover:text-ink'
                "
                :aria-pressed="alwaysOnTop"
                @click="toggleAlwaysOnTop"
              >
                <PushpinFilled v-if="alwaysOnTop" />
                <PushpinOutlined v-else />
              </button>
            </Tooltip>
            <WindowControls />
          </template>
          <template v-else-if="props.docked">
            <Tooltip title="关闭所有标签" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-err-soft hover:text-err"
                @click="requestCloseWindow"
              >
                <CloseOutlined />
              </button>
            </Tooltip>
          </template>
          <template v-else>
            <Tooltip title="停靠到右侧面板" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
                @click="switchToDocked"
              >
                <LayoutOutlined />
              </button>
            </Tooltip>
            <Tooltip title="最小化（保留标签）" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
                @click="minimizeWindow"
              >
                <MinusOutlined />
              </button>
            </Tooltip>
            <Tooltip :title="workspaceEditor.maximized ? '还原窗口大小' : '展开至主区域'" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
                @click="toggleMaximize"
              >
                <SwitcherOutlined v-if="workspaceEditor.maximized" />
                <BorderOutlined v-else />
              </button>
            </Tooltip>
            <Tooltip title="关闭所有标签" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-err-soft hover:text-err"
                @click="requestCloseWindow"
              >
                <CloseOutlined />
              </button>
            </Tooltip>
          </template>
        </div>
      </header>

      <!-- Empty state (standalone window while loading initial file) -->
      <div v-if="!activeTab" class="flex-1 min-h-0 flex flex-col items-center justify-center gap-2 text-[12.5px] text-ink-3">
        <Spin v-if="!store.ready" size="small" />
        <span>{{ store.ready ? "从右侧文件树或内容查找中选择文件打开" : "正在准备编辑器…" }}</span>
      </div>

      <template v-else>
        <!-- Sub-header: VS Code Breadcrumb & Grouped File Actions -->
        <div
          class="flex-none h-[34px] flex items-center justify-between gap-3 px-[14px] border-0 border-b border-solid border-line bg-modal"
        >
          <div class="flex items-center gap-1.5 min-w-0 flex-1 overflow-hidden">
            <button
              type="button"
              class="inline-flex items-center gap-[5px] min-w-0 border-0 py-[2px] px-[4px] -ml-[4px] rounded-[5px] bg-transparent text-ink-3 hover:bg-hover hover:text-ink text-[11.5px] cursor-pointer truncate transition-colors duration-120"
              :title="`${activeTab.path}（点击复制相对路径）`"
              @click="handleCopyRelPath"
            >
              <template v-if="workspaceFolderName">
                <span class="text-ink-3 opacity-75 truncate max-w-[140px]">{{ workspaceFolderName }}</span>
                <span class="opacity-40 flex-none text-[12px] leading-none">›</span>
              </template>
              <template v-for="(seg, idx) in breadcrumbs" :key="`${idx}-${seg}`">
                <span v-if="idx > 0" class="opacity-40 flex-none text-[12px] leading-none">›</span>
                <component
                  v-if="idx === breadcrumbs.length - 1"
                  :is="renderFileIcon(activeTab.path, false, false, 13)"
                  class="flex-none"
                />
                <span
                  class="truncate font-mono"
                  :class="idx === breadcrumbs.length - 1 ? 'text-ink-2 font-medium' : 'text-ink-3'"
                >
                  {{ seg }}
                </span>
              </template>
            </button>
            <span v-if="activeDirty" class="flex-none text-[11px] font-medium text-warn">• 未保存</span>
          </div>

          <div class="flex-none inline-flex items-center gap-[6px]">
            <div
              v-if="showDualModeToggle"
              class="ws-pv-seg"
              role="tablist"
              aria-label="预览模式"
            >
              <button
                type="button"
                role="tab"
                :aria-selected="activeTab.viewMode === 'preview'"
                class="ws-pv-seg-btn"
                :class="{ active: activeTab.viewMode === 'preview' }"
                @click="activeTab.viewMode = 'preview'"
              >
                预览
              </button>
              <button
                type="button"
                role="tab"
                :aria-selected="activeTab.viewMode === 'source'"
                class="ws-pv-seg-btn"
                :class="{ active: activeTab.viewMode === 'source' }"
                @click="activeTab.viewMode = 'source'"
              >
                源码
              </button>
            </div>

            <span v-if="showDualModeToggle" class="w-[1px] h-[14px] bg-line mx-[2px] flex-none" />

            <Tooltip title="在主窗口文件树中定位" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="ws-pv-icon-btn"
                @click="revealInTree(activeTab.path)"
              >
                <AimOutlined />
              </button>
            </Tooltip>

            <Tooltip
              v-if="inApp || (activeBinary && activeTab.fileInfo?.url)"
              :title="inApp ? '在访达中显示' : '在新标签页打开'"
              :mouse-enter-delay="0.35"
            >
              <button type="button" class="ws-pv-icon-btn" @click="handleOpenExternal">
                <ExportOutlined />
              </button>
            </Tooltip>

            <Tooltip v-if="activeDirty" title="撤回更改" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="ws-pv-icon-btn"
                :disabled="activeTab.saving"
                @click="handleRevertActive"
              >
                <UndoOutlined />
              </button>
            </Tooltip>

            <Tooltip
              v-if="showSourceActions"
              :title="activeTab.saving ? '保存中…' : isMac ? '保存 (⌘S)' : '保存 (Ctrl+S)'"
              :mouse-enter-delay="0.35"
            >
              <button
                type="button"
                class="ws-pv-icon-btn"
                :class="{ '!bg-ink-solid !text-ink-inv hover:opacity-90': activeDirty }"
                :disabled="!activeDirty || activeTab.saving"
                :aria-label="activeTab.saving ? '保存中…' : '保存'"
                @click="handleSaveActive"
              >
                <LoadingOutlined v-if="activeTab.saving" />
                <SaveOutlined v-else />
              </button>
            </Tooltip>
          </div>
        </div>

        <!-- Main Editor / Rich Preview Area -->
        <div
          class="flex-1 min-h-0 flex flex-col overflow-hidden bg-transparent"
          :class="{ 'pointer-events-none': Boolean(interacting) }"
        >
          <div v-if="activeTab.loading" class="ws-pv-state">
            <Spin size="small" />
            <span class="ws-pv-state-text">正在加载文件…</span>
          </div>
          <div v-else-if="activeTab.loadError" class="ws-pv-state err">
            <span>{{ activeTab.loadError }}</span>
          </div>
          <FilePreview
            v-else-if="activeTab.kind !== 'code' && (!activeDualMode || activeTab.viewMode === 'preview')"
            :key="`pv-${activeTab.path}`"
            :kind="activeTab.kind"
            :filename="activeTab.path"
            :file-info="activeTab.fileInfo"
            :text-content="activeTab.draft"
          />
          <div v-else-if="activeTab.sourceLoadError" class="ws-pv-state err">
            <span>{{ activeTab.sourceLoadError }}</span>
          </div>
          <CodeEditor
            v-else
            :key="`ed-${activeTab.path}`"
            :model-value="activeTab.draft"
            :filename="activeTab.path"
            :dark="editorDark"
            :jump-target="activeTab.jumpTarget"
            @update:model-value="(v) => updateEditorTabDraft(activeTab!.path, v)"
            @save="handleSaveActive"
            @cursor="(info) => (cursorInfo = info)"
          />
        </div>

        <!-- Thin VS Code-style Status Footer -->
        <footer
          class="flex-none h-[26px] flex items-center justify-between gap-3 px-[14px] border-0 border-t border-solid border-line bg-surface-2 text-[11px] text-ink-3 select-none"
        >
          <div class="inline-flex items-center gap-2 min-w-0 truncate">
            <span class="font-medium text-ink-2">{{ languageLabelFor(activeTab.path) }}</span>
            <Tooltip v-if="activeTab.preview" title="双击标签或点击此处固定为常驻标签" :mouse-enter-delay="0.3">
              <button
                type="button"
                class="inline-flex items-center h-[18px] px-[6px] border border-solid border-line rounded-[4px] bg-transparent text-ink-3 hover:bg-hover hover:text-ink text-[10.5px] leading-none cursor-pointer italic transition-colors duration-120"
                @click="pinEditorTab(activeTab.path)"
              >
                预览标签 · 固定
              </button>
            </Tooltip>
          </div>

          <div class="inline-flex items-center gap-3 flex-none font-mono text-ink-3">
            <template v-if="!activeBinary && !activeTab.loading && !activeTab.loadError && (!activeDualMode || activeTab.viewMode === 'source')">
              <span>Ln {{ cursorInfo.line }}, Col {{ cursorInfo.col }}</span>
              <span class="opacity-75">{{ cursorInfo.lines }} 行</span>
              <span>UTF-8</span>
            </template>
            <template v-else-if="!activeBinary && !activeTab.loading && !activeTab.loadError">
              <span>{{ activeLineCount }} 行</span>
              <span class="opacity-75">{{ activeCharCount }} 字符</span>
              <span>UTF-8</span>
            </template>
            <template v-else-if="formattedActiveSize">
              <span v-if="activeTab.fileInfo?.mimeType" class="opacity-75">{{ activeTab.fileInfo.mimeType }}</span>
              <span>{{ formattedActiveSize }}</span>
            </template>
          </div>
        </footer>
      </template>
    </section>

    <!-- Minimized Dock Pill (in-page floating mode only) -->
    <div
      v-else-if="isFloating && !workspaceEditor.open && workspaceEditor.tabs.length > 0"
      class="xc-float-pill fixed bottom-[18px] z-[880] flex items-center gap-1 pl-[10px] pr-[5px] h-[34px] rounded-full bg-surface-strong glass border border-solid border-line-strong shadow-pop select-none animate-xc-rise"
      :style="{ right: `${effectiveWorkspaceWidth + 18}px` }"
    >
      <button
        type="button"
        class="inline-flex items-center gap-[6px] border-0 p-0 bg-transparent text-ink text-[12px] cursor-pointer max-w-[240px]"
        title="展开代码悬浮窗"
        @click="workspaceEditor.open = true"
      >
        <component
          v-if="activeTab"
          :is="renderFileIcon(activeTab.path, false, false, 14)"
          class="flex-none"
        />
        <span class="truncate font-medium">
          {{ activeTab ? basename(activeTab.path) : "代码编辑器" }}
        </span>
        <span
          v-if="workspaceEditor.tabs.length > 1"
          class="flex-none px-[5px] py-[1px] rounded-full bg-hover text-[10.5px] text-ink-2 font-mono"
        >
          {{ workspaceEditor.tabs.length }}
        </span>
        <span v-if="anyDirtyTab" class="w-[6px] h-[6px] rounded-full bg-warn flex-none" title="有未保存的更改" />
      </button>
      <button
        type="button"
        class="inline-grid place-items-center w-[22px] h-[22px] border-0 p-0 rounded-full bg-transparent text-ink-3 cursor-pointer text-[10px] transition-colors duration-120 hover:bg-hover hover:text-ink"
        title="关闭所有标签"
        @click="requestCloseWindow"
      >
        <CloseOutlined />
      </button>
    </div>

    <!-- Tab Context Menu -->
    <div
      v-if="tabCtx.open && tabCtxTarget"
      class="fixed z-[2100] min-w-[160px] p-[5px] rounded-[11px] bg-surface-strong glass border border-solid border-line-strong shadow-pop flex flex-col gap-[2px] select-none"
      :style="{ left: `${tabCtx.x}px`, top: `${tabCtx.y}px` }"
      @pointerdown.stop
      @contextmenu.prevent.stop
    >
      <button
        v-if="tabCtxTarget.preview"
        type="button"
        class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
        @click="onTabCtxAction('pin')"
      >
        <PushpinOutlined class="text-[13px] text-ink-3" />
        <span>固定标签</span>
      </button>
      <button
        type="button"
        class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
        @click="onTabCtxAction('close')"
      >
        <CloseOutlined class="text-[12px] text-ink-3" />
        <span>关闭</span>
      </button>
      <button
        v-if="workspaceEditor.tabs.length > 1"
        type="button"
        class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
        @click="onTabCtxAction('closeOthers')"
      >
        <span class="w-[13px]" />
        <span>关闭其他标签</span>
      </button>
      <button
        v-if="tabCtxIndex >= 0 && tabCtxIndex < workspaceEditor.tabs.length - 1"
        type="button"
        class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
        @click="onTabCtxAction('closeRight')"
      >
        <span class="w-[13px]" />
        <span>关闭右侧标签</span>
      </button>
      <button
        type="button"
        class="w-full border-0 bg-transparent text-err text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-err-soft"
        @click="onTabCtxAction('closeAll')"
      >
        <span class="w-[13px]" />
        <span>关闭全部标签</span>
      </button>
      <div class="h-[1px] bg-line my-[3px] mx-[6px]" />
      <button
        type="button"
        class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
        @click="onTabCtxAction('copyPath')"
      >
        <LinkOutlined class="text-[13px] text-ink-3" />
        <span>复制相对路径</span>
      </button>
      <button
        type="button"
        class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
        @click="onTabCtxAction('reveal')"
      >
        <AimOutlined class="text-[13px] text-ink-3" />
        <span>在文件树中定位</span>
      </button>
    </div>
  </Teleport>
</template>
