<script setup lang="ts">
import {
  CheckOutlined,
  CloseOutlined,
  DeleteOutlined,
  DownOutlined,
  EditOutlined,
  ExportOutlined,
  FileAddOutlined,
  FileTextOutlined,
  FolderAddOutlined,
  FolderOpenOutlined,
  FolderOutlined,
  LinkOutlined,
  ReloadOutlined,
  SearchOutlined,
} from "@antdv-next/icons";
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import rawLucide from "virtual:iconify-lucide";
import { App, Dropdown, Input, Modal, Spin, Tooltip, Tree, message } from "antdv-next";
import { computed, defineAsyncComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { VNodeChild } from "vue";
import { api, inApp } from "../api";
import { defineSkeletonAsyncComponent } from "../asyncComponent";
import { renderFileIcon } from "../fileIcons";
import {
  activeSpace,
  activeSpaceSession,
  closeAllBtwThreads,
  fileViewerMode,
  globalNotifCount,
  globalPendingCount,
  globalRunningCount,
  openWorkspaceNotifications,
  revealWorkspaceFileInTree,
  store,
} from "../store";
import type { WorkspaceNode } from "../types";
import {
  hasDirtyTabUnder,
  onEditorFileSaved,
  openEditorFile,
  reloadActiveCleanTab,
  syncEditorCwd,
  syncEditorDelete,
  syncEditorRename,
  workspaceEditor,
} from "../workspaceEditor";
import {
  closeAllPanelTabs,
  closePanelTab,
  closePanelTabs,
  ensureVisibleTabForMode,
  getVisiblePanelTabs,
  openNewTab,
  openSingletonTab,
  openTerminalTab,
  selectPanelTab,
  updateTerminalTabMeta,
  workspaceTabs,
  type SingletonPanelTabKind,
  type WorkspacePanelTab,
} from "../workspaceTabs";
import WorkspaceNewTab from "./WorkspaceNewTab.vue";

addCollection(rawLucide as unknown as IconifyJSON);

const BotWorkspacePanel = defineSkeletonAsyncComponent(() => import("./BotWorkspacePanel.vue"), "panel");
const FloatingCodeWindow = defineAsyncComponent(() => import("./FloatingCodeWindow.vue"));
const SingleTerminalPane = defineSkeletonAsyncComponent(() => import("./SingleTerminalPane.vue"), "panel");
const SpaceBotList = defineSkeletonAsyncComponent(() => import("./SpaceBotList.vue"), "panel");
const TrajectoryPanel = defineSkeletonAsyncComponent(() => import("./TrajectoryPanel.vue"), "panel");
const WorkspaceChangesPane = defineSkeletonAsyncComponent(() => import("./WorkspaceChangesPane.vue"), "panel");
const WorkspaceSearchPane = defineSkeletonAsyncComponent(() => import("./WorkspaceSearchPane.vue"), "panel");
const NotificationPanel = defineSkeletonAsyncComponent(() => import("./NotificationPanel.vue"), "panel");
const OverviewPanel = defineSkeletonAsyncComponent(() => import("./OverviewPanel.vue"), "panel");
const BtwPanel = defineSkeletonAsyncComponent(() => import("./BtwPanel.vue"), "panel");

const DirectoryTree = Tree.DirectoryTree;

interface TreeNodeItem {
  key: string;
  title: VNodeChild;
  isLeaf: boolean;
  selectable?: boolean;
  disabled?: boolean;
  icon: (props: { expanded?: boolean }) => VNodeChild;
  children?: TreeNodeItem[];
}

const props = defineProps<{
  open: boolean;
  cwd: string;
}>();

const emit = defineEmits<{ close: [] }>();

const { modal } = App.useApp();
const tabStripRef = ref<HTMLElement | null>(null);
const treeContainerRef = ref<HTMLElement | null>(null);
const tree = ref<WorkspaceNode[]>([]);
const loadingTree = ref(false);
const treeError = ref("");
const filterText = ref("");
const selectedKeys = ref<string[]>([]);
const expandedKeys = ref<string[]>([]);

const isDockedMode = computed(() => fileViewerMode.value === "docked");
const visibleTabs = computed<WorkspacePanelTab[]>(() => getVisiblePanelTabs(store.navMode));

const activeTab = computed<WorkspacePanelTab | null>(
  () => visibleTabs.value.find((t) => t.id === workspaceTabs.activeId) ?? visibleTabs.value[0] ?? null,
);

/** In docked mode the open preview lives inside the Files module as a split pane. */
const showDockedEditor = computed(
  () =>
    isDockedMode.value &&
    activeTab.value?.kind === "files" &&
    workspaceEditor.open &&
    workspaceEditor.tabs.length > 0,
);
const isDockedSplit = showDockedEditor;

const terminalTabs = computed<WorkspacePanelTab[]>(() =>
  workspaceTabs.tabs.filter((t) => t.kind === "terminal"),
);

const hasFilesTab = computed(() => workspaceTabs.tabs.some((t) => t.kind === "files"));
const hasSearchTab = computed(() => workspaceTabs.tabs.some((t) => t.kind === "search"));
const hasChangesTab = computed(() => workspaceTabs.tabs.some((t) => t.kind === "changes"));
const hasNotificationsTab = computed(() => workspaceTabs.tabs.some((t) => t.kind === "notifications"));
const hasOverviewTab = computed(() => workspaceTabs.tabs.some((t) => t.kind === "overview"));
const hasBtwTab = computed(() => workspaceTabs.tabs.some((t) => t.kind === "btw"));
const hasTrajectoryTab = computed(
  () => store.navMode !== "space" && workspaceTabs.tabs.some((t) => t.kind === "trajectory"),
);
const hasBotsTab = computed(() => store.navMode === "space" && workspaceTabs.tabs.some((t) => t.kind === "bots"));
const hasBotPanelTab = computed(() => store.navMode === "bot" && workspaceTabs.tabs.some((t) => t.kind === "botPanel"));

// Closing the btw tab (button, middle click, Close All, …) discards every
// in-memory btw thread; reopening the tab starts from a clean slate.
watch(hasBtwTab, (open, was) => {
  if (was && !open) void closeAllBtwThreads();
});

// Switching to a conversation whose agent has no session/fork capability
// removes the btw tab too: unsupported agents get no btw surface at all.
const btwUnsupported = computed(() => {
  if (store.navMode !== "chat" || !store.activeId) return false;
  const live = store.lives[store.activeId];
  return Boolean(
    live &&
      live.status !== "idle" &&
      live.status !== "connecting" &&
      live.capabilities?.fork !== true,
  );
});
watch(btwUnsupported, (bad) => {
  if (!bad) return;
  const tab = workspaceTabs.tabs.find((t) => t.kind === "btw");
  if (!tab) return;
  void closeAllBtwThreads();
  closePanelTab(tab.id);
});

// Changes diffs belong to the active conversation only; close any leftover
// changes tab when switching conversations or entering space mode so opening
// the panel never lands on an empty "变更" tab.
watch(
  () => [store.activeId, store.navMode] as const,
  (_next, prev) => {
    if (!prev) return;
    store.workspaceChangeTarget = null;
    const tab = workspaceTabs.tabs.find((t) => t.kind === "changes");
    if (tab) closePanelTab(tab.id);
  },
);

// Always keep at least one visible, active tab for the current mode — including on
// initial panel mount/open when restored tabs belong to another mode (e.g. botPanel/bots),
// and after closing the last visible tab while another mode's tab remains hidden.
watch(
  () => [props.open, store.navMode, visibleTabs.value.length] as const,
  ([, mode], prev) => {
    const modeChanged = !prev || prev[1] !== mode;
    ensureVisibleTabForMode(mode, { preferBotPanel: modeChanged });
  },
  { immediate: true },
);

// Keep the active tab scrolled into view inside the top-level tab strip.
watch(
  activeTab,
  async (tab) => {
    if (!tab) return;
    await nextTick();
    const strip = tabStripRef.value;
    if (!strip) return;
    const el = strip.querySelector<HTMLElement>(`[data-ws-tab-id="${CSS.escape(tab.id)}"]`);
    el?.scrollIntoView({ block: "nearest", inline: "nearest" });
  },
  { immediate: true },
);

watch(
  () => workspaceEditor.activePath,
  (activePath) => {
    if (activePath) {
      selectedKeys.value = [activePath];
    }
  },
);

// Tab display helpers
const terminalDisplayTitles = computed(() => {
  const counts = new Map<string, number>();
  const labels = new Map<string, string>();
  for (const t of terminalTabs.value) {
    const base = t.termTitle || "终端";
    const n = (counts.get(base) ?? 0) + 1;
    counts.set(base, n);
    labels.set(t.id, n === 1 ? base : `${base} ${n}`);
  }
  return labels;
});

function panelTabLabel(tab: WorkspacePanelTab): string {
  switch (tab.kind) {
    case "new":
      return "新标签页";
    case "overview":
      return "运行总览";
    case "files":
      return "文件";
    case "search":
      return "搜索";
    case "changes":
      return "变更";
    case "notifications":
      return "通知";
    case "btw":
      return "旁聊";
    case "trajectory":
      return "调用轨迹";
    case "bots":
      return "成员 Bot";
    case "botPanel":
      return "Bot 面板";
    case "terminal":
      return terminalDisplayTitles.value.get(tab.id) || tab.termTitle || "终端";
  }
}

function panelTabTitleAttr(tab: WorkspacePanelTab): string {
  if (tab.kind === "terminal") {
    const dir = tab.termCwd || props.cwd;
    return tab.termShell ? `${dir} (${tab.termShell})` : dir || "终端";
  }
  if (tab.kind === "notifications") {
    return globalPendingCount.value > 0
      ? `通知中心 · ${globalPendingCount.value} 项待审批`
      : globalNotifCount.value > 0
        ? `通知中心 · ${globalNotifCount.value} 条未读`
        : "通知中心";
  }
  if (tab.kind === "overview") {
    return globalRunningCount.value > 0
      ? `运行总览 · ${globalRunningCount.value} 个运行中`
      : "运行总览 · Agent / 子 Agent / 进程";
  }
  if (tab.kind === "btw") {
    return "旁聊 · 临时问答，不写入对话";
  }
  return panelTabLabel(tab);
}

function onTabClick(tab: WorkspacePanelTab) {
  selectPanelTab(tab.id);
}

function onTabKeydown(e: KeyboardEvent, idx: number) {
  const list = visibleTabs.value;
  if (!list.length) return;
  let nextIdx = -1;
  if (e.key === "ArrowRight") nextIdx = (idx + 1) % list.length;
  else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + list.length) % list.length;
  else if (e.key === "Home") nextIdx = 0;
  else if (e.key === "End") nextIdx = list.length - 1;
  if (nextIdx < 0) return;
  e.preventDefault();
  const next = list[nextIdx];
  selectPanelTab(next.id);
  void nextTick(() => {
    const el = tabStripRef.value?.querySelector<HTMLElement>(`[data-ws-tab-id="${CSS.escape(next.id)}"]`);
    el?.focus();
  });
}

function onTabStripWheel(e: WheelEvent) {
  const strip = tabStripRef.value;
  if (!strip || strip.scrollWidth <= strip.clientWidth) return;
  if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
    e.preventDefault();
    strip.scrollLeft += e.deltaY;
  }
}

// Closing every visible tab leaves nothing to show, so the panel itself collapses.
// Hidden tabs (Bots outside space mode) must not keep it open.
function closesEveryVisibleTab(ids: string[]): boolean {
  const visible = visibleTabs.value;
  return visible.length > 0 && visible.every((t) => ids.includes(t.id));
}

function commitCloseTabs(tabsToClose: WorkspacePanelTab[]) {
  if (!tabsToClose.length) return;
  const ids = tabsToClose.map((t) => t.id);
  const closesAll = closesEveryVisibleTab(ids);
  closePanelTabs(ids);
  if (closesAll) emit("close");
}

function requestCloseTab(tab: WorkspacePanelTab) {
  const closesAll = closesEveryVisibleTab([tab.id]);
  closePanelTab(tab.id);
  if (closesAll) emit("close");
}

function requestCloseTabsBatch(tabsToClose: WorkspacePanelTab[]) {
  if (!tabsToClose.length) return;
  commitCloseTabs(tabsToClose);
}

function requestCloseAllTabs() {
  closeAllPanelTabs();
  emit("close");
}

// Tab context menu
const tabCtx = ref<{ open: boolean; x: number; y: number; tabId: string }>({
  open: false,
  x: 0,
  y: 0,
  tabId: "",
});
const tabCtxTarget = computed(() => visibleTabs.value.find((t) => t.id === tabCtx.value.tabId) ?? null);
const tabCtxIndex = computed(() => visibleTabs.value.findIndex((t) => t.id === tabCtx.value.tabId));

function closeTabCtx() {
  if (tabCtx.value.open) tabCtx.value.open = false;
}

function onTabContextMenu(tab: WorkspacePanelTab, e: MouseEvent) {
  if (e.shiftKey) return;
  e.preventDefault();
  e.stopPropagation();
  const menuW = 168;
  const menuH = 180;
  tabCtx.value = {
    open: true,
    x: Math.max(8, Math.min(e.clientX, window.innerWidth - menuW - 8)),
    y: Math.max(8, Math.min(e.clientY, window.innerHeight - menuH - 8)),
    tabId: tab.id,
  };
}

function onTabCtxAction(action: "close" | "closeOthers" | "closeRight" | "closeAll") {
  const target = tabCtxTarget.value;
  const idx = tabCtxIndex.value;
  closeTabCtx();
  if (!target) return;

  if (action === "close") {
    requestCloseTab(target);
    return;
  }
  if (action === "closeOthers") {
    const others = visibleTabs.value.filter((t) => t.id !== target.id);
    requestCloseTabsBatch(others);
    return;
  }
  if (action === "closeRight") {
    if (idx < 0) return;
    const right = visibleTabs.value.slice(idx + 1);
    requestCloseTabsBatch(right);
    return;
  }
  if (action === "closeAll") {
    requestCloseAllTabs();
  }
}

// New Tab Launcher handlers
function onLauncherOpenTool(kind: SingletonPanelTabKind) {
  if (kind === "notifications") {
    // Keep the blank new tab in the strip and open notifications beside it.
    openWorkspaceNotifications();
    return;
  }
  if (kind === "botPanel") {
    store.botPanelPicker = true;
    store.botPanelBotId = null;
  }
  const cur = activeTab.value;
  openSingletonTab(kind, cur?.kind === "new" ? cur.id : undefined);
  if (kind === "search") {
    store.workspaceSearchFocusSeq += 1;
  }
}

function onLauncherOpenTerminal() {
  const cur = activeTab.value;
  // props.cwd is activeWorkspaceCwd: in Space mode, it resolves to sp.cwd (bound project dir) first,
  // falling back to sp.workspaceDir / sp.dir when unbound.
  openTerminalTab(props.cwd, cur?.kind === "new" ? cur.id : undefined);
}

function onLauncherOpenFile(relPath: string) {
  if (!filesCwd.value || !relPath) return;
  openEditorFile(filesCwd.value, relPath, { pin: true });
}

// Space file scope (workspace vs active session directory vs space meta directory)
const SPACE_META_HIDDEN = new Set(["sessions", "sessions.json", "transcript.json", "state.json"]);
const SPACE_SESSION_HIDDEN = new Set([
  "session.json",
  "index",
  "shards",
  "locators",
  "artifacts",
  "tool-details",
  "migration",
  "migration.json",
  "state.json",
  "runtime.json",
  "transcript.json",
  "active",
]);

const canSwitchSpaceScope = computed(() => store.navMode === "space" && Boolean(activeSpace.value?.dir));
const isSpaceMetaScope = computed(() => canSwitchSpaceScope.value && store.spaceFileScope === "meta");
const isSpaceSessionScope = computed(
  () => canSwitchSpaceScope.value && store.spaceFileScope === "session" && Boolean(activeSpaceSession.value?.dir),
);
const filesCwd = computed(() => {
  if (isSpaceMetaScope.value) return activeSpace.value?.dir || "";
  if (isSpaceSessionScope.value) return activeSpaceSession.value?.dir || "";
  return props.cwd;
});

const workspaceScopeLabel = computed(() => {
  if (store.navMode === "space" && activeSpace.value && !activeSpace.value.cwd) {
    return "会话工作区";
  }
  const parts = props.cwd.replace(/\\/g, "/").split("/").filter(Boolean);
  return parts[parts.length - 1] || props.cwd || "~";
});

const shortFolder = computed(() => {
  if (isSpaceMetaScope.value) return "空间资料";
  if (isSpaceSessionScope.value) return "会话资料";
  return workspaceScopeLabel.value;
});

const spaceScopeMenu = computed(() => {
  const cur = isSpaceMetaScope.value ? "meta" : isSpaceSessionScope.value ? "session" : "workspace";
  const makeLabel = (title: string, desc: string, active: boolean) =>
    h("div", { class: "flex items-center justify-between gap-3 min-w-[184px] py-[1px]" }, [
      h("div", { class: "flex flex-col min-w-0" }, [
        h("span", { class: ["text-[12px] leading-[1.3] truncate", active ? "text-ink fw-580" : "text-ink-2"] }, title),
        h("span", { class: "text-[10.5px] text-ink-3 font-mono truncate" }, desc),
      ]),
      active ? h(CheckOutlined, { class: "text-[11px] text-ink flex-none" }) : h("span", { class: "w-[11px] flex-none" }),
    ]);
  const wsTitle = activeSpace.value?.cwd ? "工作目录" : "会话工作区";
  const wsDesc = activeSpace.value?.cwd ? workspaceScopeLabel.value : "workspace/";
  const items = [
    {
      key: "workspace",
      icon: h(FolderOutlined),
      label: makeLabel(wsTitle, wsDesc, cur === "workspace"),
    },
    ...(activeSpaceSession.value?.dir
      ? [
          {
            key: "session",
            icon: h(FolderOpenOutlined),
            label: makeLabel("会话资料", "会话 MEMORY / workspace", cur === "session"),
          },
        ]
      : []),
    {
      key: "meta",
      icon: h(FileTextOutlined),
      label: makeLabel("空间资料", "SOUL / LEADER / 总 MEMORY", cur === "meta"),
    },
  ];
  return {
    items,
    onClick: ({ key }: { key: string }) => {
      if (key === "workspace" || key === "session" || key === "meta") {
        store.spaceFileScope = key;
      }
    },
  };
});

// Panel width & expand toggle
const viewportWidth = ref(typeof window !== "undefined" ? window.innerWidth : 1200);
const availableMainWidth = computed(() => Math.max(320, viewportWidth.value - (store.sidebarCollapsed ? 0 : 272)));
const maxWorkspaceWidth = computed(() => {
  const avail = availableMainWidth.value;
  const minChat = avail >= 800 ? 520 : Math.max(280, Math.floor(avail * 0.45));
  return Math.max(240, avail - minChat);
});
const expandedWidth = computed(() =>
  Math.min(maxWorkspaceWidth.value, Math.max(540, Math.round(availableMainWidth.value * 0.62))),
);
const effectiveWidth = computed(() => {
  const desired = store.workspaceExpanded
    ? expandedWidth.value
    : isDockedSplit.value
      ? store.workspaceDockedWidth
      : store.workspaceWidth;
  return Math.min(desired, maxWorkspaceWidth.value);
});

function toggleExpandPanel() {
  store.workspaceExpanded = !store.workspaceExpanded;
}

/** In docked split mode, allows collapsing/resizing the left explorer pane. */
const dockedExplorerCollapsed = ref(false);
const dockedExplorerWidth = ref(
  Math.min(320, Math.max(144, Number(localStorage.getItem("x-chat.dockedExplorerWidth.v2")) || 180)),
);
const effectiveDockedExplorerWidth = computed(() => {
  const maxW = Math.min(320, Math.max(144, Math.floor(effectiveWidth.value * 0.44)));
  return Math.min(dockedExplorerWidth.value, maxW);
});
const resizingExplorer = ref(false);
let explorerStartX = 0;
let explorerStartW = 0;

function onExplorerResizeStart(e: PointerEvent) {
  e.preventDefault();
  resizingExplorer.value = true;
  explorerStartX = e.clientX;
  explorerStartW = effectiveDockedExplorerWidth.value;
  window.addEventListener("pointermove", onExplorerResizeMove);
  window.addEventListener("pointerup", onExplorerResizeEnd);
}

function onExplorerResizeMove(e: PointerEvent) {
  const delta = e.clientX - explorerStartX;
  const maxW = Math.min(320, Math.max(144, Math.floor(effectiveWidth.value * 0.44)));
  dockedExplorerWidth.value = Math.min(maxW, Math.max(144, Math.round(explorerStartW + delta)));
}

function onExplorerResizeEnd() {
  resizingExplorer.value = false;
  window.removeEventListener("pointermove", onExplorerResizeMove);
  window.removeEventListener("pointerup", onExplorerResizeEnd);
  try {
    localStorage.setItem("x-chat.dockedExplorerWidth.v2", String(dockedExplorerWidth.value));
  } catch {
    /* ignore quota errors */
  }
}

// File tree logic
function nodeIsDir(n: WorkspaceNode): boolean {
  return n.isDir === true || Array.isArray(n.children);
}

function filterNodes(nodes: WorkspaceNode[], q: string): WorkspaceNode[] {
  const out: WorkspaceNode[] = [];
  for (const n of nodes) {
    if (n.notice) continue;
    const matchSelf = n.title.toLowerCase().includes(q);
    if (nodeIsDir(n)) {
      const sub = n.children ? (matchSelf ? n.children : filterNodes(n.children, q)) : [];
      if (matchSelf || sub.length > 0) {
        out.push({ ...n, children: n.children ? sub : n.children });
      }
    } else if (matchSelf) {
      out.push(n);
    }
  }
  return out;
}

function collectDirKeys(nodes: WorkspaceNode[], parentPath = "", out: string[] = []): string[] {
  for (const n of nodes) {
    if (n.notice) continue;
    const relPath = parentPath ? `${parentPath}/${n.path}` : n.path;
    if (nodeIsDir(n)) {
      out.push(relPath);
      if (n.children) collectDirKeys(n.children, relPath, out);
    }
  }
  return out;
}

function decorateTreeNodes(nodes: WorkspaceNode[], parentPath = ""): TreeNodeItem[] {
  return nodes.map((n) => {
    if (n.notice) {
      return {
        key: `${parentPath}\0notice`,
        title: h("span", { class: "text-[11px] text-ink-3 italic select-none" }, n.title),
        isLeaf: true,
        selectable: false,
        disabled: true,
        icon: () => null,
      };
    }
    const isDir = nodeIsDir(n);
    const relPath = parentPath ? `${parentPath}/${n.path}` : n.path;
    const status = n.gitStatus;
    const title: VNodeChild = h(
      "span",
      {
        class: status ? ["ws-tree-label", `is-git-${status.toLowerCase()}`] : "ws-tree-label",
        title: relPath,
        "data-ws-path": relPath,
        "data-ws-dir": isDir ? "1" : undefined,
      },
      [
        h("span", { class: "ws-tree-name" }, n.title),
        status && !isDir ? h("span", { class: "ws-tree-git-tag" }, status) : null,
      ],
    );
    return {
      key: relPath,
      title,
      isLeaf: !isDir,
      icon: (nodeProps: { expanded?: boolean }) => renderFileIcon(relPath, isDir, Boolean(nodeProps?.expanded), 15),
      children: isDir && !n.truncated && n.children ? decorateTreeNodes(n.children, relPath) : undefined,
    };
  });
}

const filteredRawTree = computed<WorkspaceNode[]>(() => {
  const q = filterText.value.trim().toLowerCase();
  return q ? filterNodes(tree.value, q) : tree.value;
});

const treeData = computed<TreeNodeItem[]>(() => decorateTreeNodes(filteredRawTree.value));

const effectiveExpandedKeys = computed<string[]>(() => {
  if (filterText.value.trim()) {
    return collectDirKeys(filteredRawTree.value);
  }
  return expandedKeys.value;
});

const loadingDirs = new Map<string, Promise<void>>();

function loadDirChildren(relPath: string): Promise<void> {
  const targetCwd = filesCwd.value;
  if (!relPath || !targetCwd) return Promise.resolve();
  const key = `${targetCwd}\0${relPath}`;
  const pending = loadingDirs.get(key);
  if (pending) return pending;
  const node = findWorkspaceNode(relPath);
  if (!node || !nodeIsDir(node) || !node.truncated) return Promise.resolve();
  const task = Promise.resolve().then(async () => {
    try {
      const children = await api.workspaceListDir(targetCwd, relPath);
      if (filesCwd.value !== targetCwd) return;
      const current = findWorkspaceNode(relPath);
      if (!current) return;
      current.children = children;
      current.truncated = false;
    } catch (e) {
      if (filesCwd.value === targetCwd) {
        message.error(e instanceof Error ? e.message : String(e));
      }
    } finally {
      loadingDirs.delete(key);
    }
  });
  loadingDirs.set(key, task);
  return task;
}

async function loadExpandedTruncatedDirs() {
  const cwd = filesCwd.value;
  if (!cwd) return;
  const keys = [...expandedKeys.value].sort((a, b) => a.split("/").length - b.split("/").length);
  for (const key of keys) {
    if (filesCwd.value !== cwd) return;
    if (!expandedKeys.value.includes(key)) continue;
    const node = findWorkspaceNode(key);
    if (node && nodeIsDir(node) && node.truncated) await loadDirChildren(key);
  }
}

function onTreeExpand(keys: (string | number)[]) {
  if (filterText.value.trim()) return;
  expandedKeys.value = keys.map(String);
  void loadExpandedTruncatedDirs();
}

function onTreeNodeClick(_e: MouseEvent, node: { key?: string | number; isLeaf?: boolean; disabled?: boolean }) {
  const relPath = String(node.key ?? "");
  if (!relPath || !node.isLeaf || node.disabled || !filesCwd.value) return;
  selectedKeys.value = [relPath];
  openEditorFile(filesCwd.value, relPath, { pin: false });
}

function onTreeNodeDblClick(_e: MouseEvent, node: { key?: string | number; isLeaf?: boolean; disabled?: boolean }) {
  const relPath = String(node.key ?? "");
  if (!relPath || !node.isLeaf || node.disabled || !filesCwd.value) return;
  selectedKeys.value = [relPath];
  openEditorFile(filesCwd.value, relPath, { pin: true });
}

async function loadTree() {
  const targetCwd = filesCwd.value;
  const metaScope = isSpaceMetaScope.value;
  const sessionScope = isSpaceSessionScope.value;
  if (!targetCwd) {
    tree.value = [];
    return;
  }
  loadingTree.value = true;
  treeError.value = "";
  try {
    const nodes = await api.workspaceTree(targetCwd);
    if (filesCwd.value !== targetCwd) return;
    if (metaScope) {
      tree.value = nodes.filter((n) => {
        if (SPACE_META_HIDDEN.has(n.title)) return false;
        // Hide empty legacy space-level workspace/ folders, keeping non-empty legacy files accessible.
        if (n.title === "workspace" && nodeIsDir(n) && !n.truncated && (!n.children || n.children.length === 0)) {
          return false;
        }
        return true;
      });
    } else if (sessionScope) {
      tree.value = nodes.filter((n) => !SPACE_SESSION_HIDDEN.has(n.title));
    } else {
      tree.value = nodes;
    }
    void loadExpandedTruncatedDirs();
  } catch (e) {
    if (filesCwd.value !== targetCwd) return;
    treeError.value = e instanceof Error ? e.message : String(e);
    tree.value = [];
  } finally {
    loadingTree.value = false;
  }
}

function treeHasPath(nodes: WorkspaceNode[], segments: string[]): boolean {
  let list: WorkspaceNode[] | undefined = nodes;
  for (let i = 0; i < segments.length; i++) {
    const hit: WorkspaceNode | undefined = list?.find((n) => n.path === segments[i] || n.title === segments[i]);
    if (!hit) return false;
    if (i === segments.length - 1) return true;
    list = hit.children;
  }
  return false;
}

function parentDirOf(relPath: string): string {
  const idx = relPath.lastIndexOf("/");
  return idx >= 0 ? relPath.slice(0, idx) : "";
}

function expandAncestors(relPath: string, includeSelf = false) {
  const segs = relPath.split("/").filter(Boolean);
  const limit = includeSelf ? segs.length : segs.length - 1;
  if (limit <= 0) return;
  const merged = new Set(expandedKeys.value);
  for (let i = 0; i < limit; i++) {
    merged.add(segs.slice(0, i + 1).join("/"));
  }
  expandedKeys.value = Array.from(merged);
}

async function revealInTree(segments: string[]) {
  if (!segments.length) return;
  filterText.value = "";
  const rel = segments.join("/");
  expandAncestors(rel, false);
  selectedKeys.value = [rel];
  if (filesCwd.value && !loadingTree.value && !treeHasPath(tree.value, segments)) {
    await loadTree();
  }
  if (filesCwd.value) {
    for (let i = 0; i < segments.length - 1; i++) {
      const prefix = segments.slice(0, i + 1).join("/");
      const node = findWorkspaceNode(prefix);
      if (!node) break;
      if (nodeIsDir(node) && node.truncated) await loadDirChildren(prefix);
    }
  }
  await nextTick();
  const el = treeContainerRef.value?.querySelector<HTMLElement>(`[data-ws-path="${CSS.escape(rel)}"]`);
  el?.scrollIntoView({ block: "nearest" });
}

watch(
  () => [props.open, filesCwd.value, activeTab.value?.kind] as const,
  ([open, cwd, tabKind], prev) => {
    const cwdChanged = prev && prev[1] !== cwd;
    if (cwdChanged) {
      closeFileCtx();
      syncEditorCwd(cwd);
      selectedKeys.value = [];
      expandedKeys.value = [];
      filterText.value = "";
      tree.value = [];
    }
    if (open && (tabKind === "files" || tabKind === "new") && (cwdChanged || tree.value.length === 0)) {
      void loadTree();
    }
  },
  { immediate: true },
);

watch(
  () => store.workspaceReveal,
  (req) => {
    if (!req?.path.length) return;
    const segments = req.path;
    store.workspaceReveal = null;
    void revealInTree(segments);
  },
  { immediate: true },
);

// Context menu & file mutations
type FileCtxAction =
  | "newFile"
  | "newFolder"
  | "rename"
  | "delete"
  | "copyPath"
  | "copyName"
  | "reveal"
  | "openExternal"
  | "refresh";

const fileCtx = ref<{ open: boolean; x: number; y: number; relPath: string; isDir: boolean }>({
  open: false,
  x: 0,
  y: 0,
  relPath: "",
  isDir: false,
});

type EntryModalMode = "newFile" | "newFolder" | "rename";
const entryModal = ref<{
  open: boolean;
  mode: EntryModalMode;
  parentDir: string;
  targetRelPath: string;
  targetIsDir: boolean;
  value: string;
  submitting: boolean;
}>({
  open: false,
  mode: "newFile",
  parentDir: "",
  targetRelPath: "",
  targetIsDir: false,
  value: "",
  submitting: false,
});
const entryInputRef = ref<{ focus?: () => void; input?: HTMLInputElement } | null>(null);

const entryModalTitle = computed(() => {
  if (entryModal.value.mode === "newFile") return "新建文件";
  if (entryModal.value.mode === "newFolder") return "新建文件夹";
  return entryModal.value.targetIsDir ? "重命名文件夹" : "重命名文件";
});

const entryModalPlaceholder = computed(() => {
  if (entryModal.value.mode === "newFile") return "例如 index.ts 或 sub/file.ts";
  if (entryModal.value.mode === "newFolder") return "例如 components 或 a/b";
  return "输入新名称";
});

function openEntryModal(mode: EntryModalMode, relPath: string, isDir: boolean) {
  const parentDir = mode === "rename" ? parentDirOf(relPath) : isDir ? relPath : parentDirOf(relPath);
  const initial = mode === "rename" ? relPath.split("/").pop() || relPath : "";
  entryModal.value = {
    open: true,
    mode,
    parentDir,
    targetRelPath: relPath,
    targetIsDir: isDir,
    value: initial,
    submitting: false,
  };
  void nextTick(() => {
    const el = entryInputRef.value?.input;
    if (el) {
      el.focus();
      if (mode === "rename") {
        const dot = !isDir ? initial.lastIndexOf(".") : -1;
        el.setSelectionRange(0, dot > 0 ? dot : initial.length);
      }
    } else {
      entryInputRef.value?.focus?.();
    }
  });
}

function normalizeEntryInput(raw: string, allowNested: boolean): string | null {
  const cleaned = raw.trim().replace(/\\/g, "/").replace(/^\/+|\/+$/g, "");
  if (!cleaned) {
    message.warning("名称不能为空");
    return null;
  }
  const segs = cleaned.split("/");
  if (!allowNested && segs.length > 1) {
    message.warning("名称不能包含路径分隔符 /");
    return null;
  }
  for (const seg of segs) {
    if (!seg || seg === "." || seg === "..") {
      message.warning("名称包含无效路径段");
      return null;
    }
    if (seg === ".git") {
      message.warning("不允许使用 .git 作为名称");
      return null;
    }
  }
  return segs.join("/");
}

async function submitEntryModal() {
  const m = entryModal.value;
  const cwd = filesCwd.value;
  if (!m.open || m.submitting || !cwd) return;
  const allowNested = m.mode !== "rename";
  const normInput = normalizeEntryInput(m.value, allowNested);
  if (!normInput) return;

  const nextRel = m.parentDir ? `${m.parentDir}/${normInput}` : normInput;
  if (m.mode === "rename" && nextRel === m.targetRelPath) {
    m.open = false;
    return;
  }

  m.submitting = true;
  try {
    if (m.mode === "newFile" || m.mode === "newFolder") {
      const isDir = m.mode === "newFolder";
      await api.workspaceCreate(cwd, nextRel, isDir);
      m.open = false;
      if (filesCwd.value !== cwd) return;
      await loadTree();
      if (filesCwd.value !== cwd) return;
      expandAncestors(nextRel, isDir);
      if (!isDir) {
        selectedKeys.value = [nextRel];
        openEditorFile(cwd, nextRel, { pin: true });
      }
      message.success(isDir ? `已新建文件夹 ${normInput}` : `已新建文件 ${normInput}`);
      return;
    }

    const oldRel = m.targetRelPath;
    if (hasDirtyTabUnder(oldRel)) {
      message.warning("请先保存已打开文件的更改再重命名");
      return;
    }
    await api.workspaceRename(cwd, oldRel, nextRel);
    m.open = false;
    if (filesCwd.value !== cwd) return;

    const oldPrefix = `${oldRel}/`;
    expandedKeys.value = expandedKeys.value.map((p) => {
      if (p === oldRel) return nextRel;
      if (p.startsWith(oldPrefix)) return `${nextRel}/${p.slice(oldPrefix.length)}`;
      return p;
    });
    selectedKeys.value = selectedKeys.value.map((p) => {
      if (p === oldRel) return nextRel;
      if (p.startsWith(oldPrefix)) return `${nextRel}/${p.slice(oldPrefix.length)}`;
      return p;
    });
    syncEditorRename(oldRel, nextRel);

    await loadTree();
    message.success(`已重命名为 ${normInput}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    m.submitting = false;
  }
}

function confirmDeleteEntry(relPath: string, isDir: boolean) {
  const cwd = filesCwd.value;
  if (!cwd || !relPath) return;
  modal.confirm({
    centered: true,
    title: isDir ? "删除文件夹？" : "删除文件？",
    content: isDir
      ? `确定永久删除文件夹「${relPath}」及其所有子文件吗？此操作无法撤销。`
      : `确定永久删除文件「${relPath}」吗？此操作无法撤销。`,
    okText: "删除",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: async () => {
      try {
        await api.workspaceDelete(cwd, relPath);
        if (filesCwd.value !== cwd) return;
        const prefix = `${relPath}/`;
        selectedKeys.value = selectedKeys.value.filter((p) => p !== relPath && !p.startsWith(prefix));
        expandedKeys.value = expandedKeys.value.filter((p) => p !== relPath && !p.startsWith(prefix));
        syncEditorDelete(relPath);
        await loadTree();
        message.success(`已删除 ${relPath.split("/").pop() || relPath}`);
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
      }
    },
  });
}

function closeFileCtx() {
  if (fileCtx.value.open) fileCtx.value.open = false;
}

function findWorkspaceNode(relPath: string): WorkspaceNode | null {
  let list: WorkspaceNode[] | undefined = tree.value;
  let found: WorkspaceNode | undefined;
  for (const seg of relPath.split("/").filter(Boolean)) {
    found = list?.find((n) => n.path === seg || n.title === seg);
    if (!found) return null;
    list = found.children;
  }
  return found ?? null;
}

function onTreeContextMenu(e: MouseEvent) {
  if (e.shiftKey) return;
  const target = e.target as HTMLElement | null;
  const row = target?.closest<HTMLElement>(".ant-tree-treenode, [role='treeitem']");
  const pathEl =
    target?.closest<HTMLElement>("[data-ws-path]") ??
    row?.querySelector<HTMLElement>("[data-ws-path]");
  const relPath = pathEl?.dataset.wsPath ?? "";
  e.preventDefault();
  e.stopPropagation();
  const isDir = !relPath || pathEl?.dataset.wsDir === "1" || Boolean(findWorkspaceNode(relPath)?.children);
  const actionCount = relPath ? 7 + (inApp ? 1 : 0) + (isDir ? 0 : 1) : 3;
  fileCtx.value = {
    open: true,
    x: Math.max(8, Math.min(e.clientX, window.innerWidth - 168 - 8)),
    y: Math.max(8, Math.min(e.clientY, window.innerHeight - (actionCount * 32 + 32) - 8)),
    relPath,
    isDir,
  };
}

function onGlobalKeydown(e: KeyboardEvent) {
  if (e.key === "Escape") {
    closeFileCtx();
    closeTabCtx();
  }
}

async function onFileCtxAction(action: FileCtxAction) {
  const { relPath, isDir } = fileCtx.value;
  closeFileCtx();

  if (action === "newFile" || action === "newFolder") {
    openEntryModal(action, relPath, isDir);
    return;
  }

  if (action === "refresh") {
    void refreshFiles();
    return;
  }

  if (!relPath) return;

  if (action === "rename") {
    if (hasDirtyTabUnder(relPath)) {
      message.warning("请先保存已打开文件的更改再重命名");
      return;
    }
    openEntryModal("rename", relPath, isDir);
    return;
  }

  if (action === "delete") {
    confirmDeleteEntry(relPath, isDir);
    return;
  }

  if (action === "copyPath" || action === "copyName") {
    const text = action === "copyPath" ? relPath : relPath.split("/").pop() || relPath;
    try {
      await navigator.clipboard.writeText(text);
      message.success(action === "copyPath" ? "已复制相对路径" : "已复制文件名");
    } catch {
      message.error("复制失败");
    }
    return;
  }

  if (action === "reveal") {
    const base = filesCwd.value.replace(/\\/g, "/").replace(/\/+$/, "");
    const abs = base ? `${base}/${relPath}` : relPath;
    try {
      await api.reveal(abs);
    } catch (e) {
      message.error(e instanceof Error ? e.message : String(e));
    }
    return;
  }

  if (action === "openExternal") {
    try {
      if (inApp) {
        await api.openLink(relPath, filesCwd.value);
      } else {
        const info = await api.workspaceFileInfo(filesCwd.value, relPath);
        if (info.url) window.open(info.url, "_blank", "noopener");
      }
    } catch (e) {
      message.error(e instanceof Error ? e.message : String(e));
    }
  }
}

// Smooth open/close & expand width animations (disabled during manual drag-resize)
const animating = ref(false);
const openCloseAnimating = ref(false);
let animTimer: ReturnType<typeof setTimeout> | null = null;

function triggerWidthAnimation(isOpenClose: boolean) {
  if (resizing.value) return;
  animating.value = true;
  if (isOpenClose) openCloseAnimating.value = true;
  if (animTimer) clearTimeout(animTimer);
  animTimer = setTimeout(() => {
    animating.value = false;
    openCloseAnimating.value = false;
    animTimer = null;
  }, 260);
}

watch(
  () => props.open,
  () => triggerWidthAnimation(true),
);

watch(
  () => store.workspaceExpanded,
  () => {
    if (!props.open) return;
    triggerWidthAnimation(false);
  },
);

watch(isDockedSplit, () => {
  if (!props.open) return;
  triggerWidthAnimation(false);
});

// Drag-to-resize left edge
const resizing = ref(false);
let startX = 0;
let startW = 0;

function onResizeStart(e: PointerEvent) {
  e.preventDefault();
  if (animTimer) {
    clearTimeout(animTimer);
    animTimer = null;
  }
  animating.value = false;
  openCloseAnimating.value = false;
  resizing.value = true;
  startX = e.clientX;
  startW = effectiveWidth.value;
  if (store.workspaceExpanded) {
    if (isDockedSplit.value) store.workspaceDockedWidth = startW;
    else store.workspaceWidth = startW;
    store.workspaceExpanded = false;
  }
  window.addEventListener("pointermove", onResizeMove);
  window.addEventListener("pointerup", onResizeEnd);
}

function onResizeMove(e: PointerEvent) {
  const delta = startX - e.clientX;
  const maxW = Math.min(1100, maxWorkspaceWidth.value);
  const minW = Math.min(isDockedSplit.value ? 360 : 260, maxW);
  const next = Math.min(maxW, Math.max(minW, startW + delta));
  if (isDockedSplit.value) store.workspaceDockedWidth = next;
  else store.workspaceWidth = next;
}

function onResizeEnd() {
  resizing.value = false;
  window.removeEventListener("pointermove", onResizeMove);
  window.removeEventListener("pointerup", onResizeEnd);
}

function onWindowResize() {
  viewportWidth.value = window.innerWidth;
}

function closeAllMenus() {
  closeFileCtx();
  closeTabCtx();
}

let unsubSaved: (() => void) | null = null;

onMounted(() => {
  window.addEventListener("resize", onWindowResize);
  window.addEventListener("pointerdown", closeAllMenus);
  window.addEventListener("blur", closeAllMenus);
  window.addEventListener("keydown", onGlobalKeydown);
  unsubSaved = onEditorFileSaved((savedCwd) => {
    if (savedCwd === filesCwd.value && props.open && hasFilesTab.value) {
      void loadTree();
    }
  });
});

onBeforeUnmount(() => {
  if (animTimer) clearTimeout(animTimer);
  unsubSaved?.();
  window.removeEventListener("resize", onWindowResize);
  window.removeEventListener("pointermove", onResizeMove);
  window.removeEventListener("pointerup", onResizeEnd);
  window.removeEventListener("pointermove", onExplorerResizeMove);
  window.removeEventListener("pointerup", onExplorerResizeEnd);
  window.removeEventListener("pointerdown", closeAllMenus);
  window.removeEventListener("blur", closeAllMenus);
  window.removeEventListener("keydown", onGlobalKeydown);
});

async function refreshFiles() {
  await loadTree();
  reloadActiveCleanTab();
  if (!treeError.value) message.success("已刷新文件列表");
}
</script>

<template>
  <aside
    class="xc-workspace-slot flex-none h-full min-h-0 relative overflow-hidden glass border-0 border-l border-solid z-8"
    :class="[
      resizing ? 'select-none transition-none' : '',
      animating
        ? props.open
          ? 'transition-[width,background-color,border-color,opacity] ease-xc duration-240'
          : 'transition-[width,background-color,border-color,opacity] ease-xc duration-220'
        : 'transition-none',
      props.open
        ? 'is-open bg-sidebar border-l-line opacity-100'
        : 'bg-transparent border-l-transparent opacity-0 pointer-events-none',
    ]"
    :style="{ width: props.open ? `${effectiveWidth}px` : '0px' }"
  >
    <div
      class="xc-workspace-inner w-full h-full min-h-0 flex flex-col relative"
      :style="openCloseAnimating || !props.open ? { width: `${effectiveWidth}px` } : undefined"
    >
      <div
        v-if="props.open"
        class="hidden md:block group/resizer absolute top-0 bottom-0 -left-[3px] w-[6px] cursor-col-resize z-20"
        title="拖动调整宽度"
        @pointerdown="onResizeStart"
      >
        <span
          class="absolute top-0 bottom-0 left-[2px] w-[2px] transition-colors duration-140"
          :class="resizing ? 'bg-line-strong' : 'bg-transparent group-hover/resizer:bg-line-strong'"
        />
      </div>

      <!-- Unified Browser-style Multi-Tab Header -->
      <header class="flex-none h-titlebar flex items-center gap-1.5 px-2 border-0 border-b border-solid border-line select-none">
        <div class="flex-1 min-w-0 flex items-center gap-1">
          <div
            ref="tabStripRef"
            class="xc-ws-tabstrip flex items-center gap-1 min-w-0 overflow-x-auto overflow-y-hidden"
            role="tablist"
            aria-label="工作区标签页"
            @wheel="onTabStripWheel"
          >
            <div
              v-for="(tab, idx) in visibleTabs"
              :key="tab.id"
              :data-ws-tab-id="tab.id"
              role="tab"
              :tabindex="tab.id === activeTab?.id ? 0 : -1"
              :aria-selected="tab.id === activeTab?.id"
              class="xc-ws-tab group/wtab flex-none max-w-[196px] h-[30px] pl-2.5 pr-1.5 rounded-[9px] border border-solid inline-flex items-center gap-1.5 text-[12px] cursor-pointer transition-colors duration-130"
              :class="
                tab.id === activeTab?.id
                  ? 'is-active bg-surface border-line text-ink font-medium shadow-card'
                  : 'bg-transparent border-transparent text-ink-3 hover:bg-hover hover:text-ink-2'
              "
              :title="panelTabTitleAttr(tab)"
              @click="onTabClick(tab)"
              @keydown="onTabKeydown($event, idx)"
              @auxclick.middle.prevent.stop="requestCloseTab(tab)"
              @contextmenu="onTabContextMenu(tab, $event)"
            >
              <!-- Tab Leading Icon -->
              <template v-if="tab.kind === 'terminal'">
                <span
                  class="w-[6px] h-[6px] rounded-full flex-none"
                  :class="tab.termExited ? 'bg-ink-3 opacity-60' : 'bg-ok'"
                />
                <Icon icon="lucide:square-terminal" :width="13.5" :height="13.5" class="flex-none opacity-80" />
              </template>
              <Icon
                v-else-if="tab.kind === 'overview'"
                icon="lucide:activity"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-85"
                :class="globalRunningCount > 0 ? 'text-ok' : ''"
              />
              <Icon
                v-else-if="tab.kind === 'files'"
                icon="lucide:folder"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else-if="tab.kind === 'search'"
                icon="lucide:search"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else-if="tab.kind === 'changes'"
                icon="lucide:file-diff"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else-if="tab.kind === 'notifications'"
                :icon="globalPendingCount > 0 ? 'lucide:bell-ring' : 'lucide:bell'"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
                :class="globalPendingCount > 0 ? 'text-warn' : ''"
              />
              <Icon
                v-else-if="tab.kind === 'trajectory'"
                icon="lucide:route"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else-if="tab.kind === 'bots'"
                icon="lucide:bot"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else-if="tab.kind === 'btw'"
                icon="lucide:message-circle-more"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else-if="tab.kind === 'botPanel'"
                icon="lucide:calendar-clock"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-80"
              />
              <Icon
                v-else
                icon="lucide:plus"
                :width="13.5"
                :height="13.5"
                class="flex-none opacity-75"
              />

              <!-- Tab Title -->
              <span class="min-w-0 truncate leading-[18px]">
                {{ panelTabLabel(tab) }}
              </span>
              <span
                v-if="tab.kind === 'notifications' && globalNotifCount > 0"
                class="flex-none min-w-[16px] h-[16px] px-1 rounded-full inline-flex items-center justify-center text-[9.5px] font-mono leading-none"
                :class="globalPendingCount > 0 ? 'bg-warn-soft text-warn' : 'bg-hover text-ink-3'"
              >
                {{ globalNotifCount > 99 ? "99+" : globalNotifCount }}
              </span>
              <span
                v-else-if="tab.kind === 'overview' && globalRunningCount > 0"
                class="flex-none min-w-[16px] h-[16px] px-1 rounded-full inline-flex items-center justify-center text-[9.5px] font-mono leading-none bg-ok-soft text-ok"
              >
                {{ globalRunningCount > 99 ? "99+" : globalRunningCount }}
              </span>
              <!-- Close Button -->
              <button
                type="button"
                tabindex="-1"
                class="ml-0.5 flex-none w-[18px] h-[18px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent cursor-pointer transition-colors duration-120 hover:bg-active"
                :aria-label="`关闭 ${panelTabLabel(tab)}`"
                title="关闭标签"
                @click.stop="requestCloseTab(tab)"
              >
                <Icon
                  icon="lucide:x"
                  :width="11.5"
                  :height="11.5"
                  class="text-ink-3 group-hover/wtab:text-ink"
                  :class="
                    tab.id === activeTab?.id
                      ? 'opacity-65 hover:opacity-100'
                      : 'opacity-0 group-hover/wtab:opacity-100'
                  "
                />
              </button>
            </div>
          </div>

          <!-- New Tab Button (outside tablist per ARIA tabs spec) -->
          <Tooltip title="新建标签页" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="flex-none inline-grid place-items-center w-[28px] h-[28px] border-0 p-0 rounded-[8px] bg-transparent text-ink-3 cursor-pointer transition-colors duration-120 hover:bg-hover hover:text-ink active:scale-[0.94]"
              aria-label="新建标签页"
              @click="openNewTab()"
            >
              <Icon icon="lucide:plus" :width="14.5" :height="14.5" />
            </button>
          </Tooltip>
        </div>

        <!-- Right Panel Controls: Expand Width + Collapse Panel -->
        <div class="inline-flex items-center gap-[2px] flex-none">
          <Tooltip :title="store.workspaceExpanded ? '还原面板宽度' : '展开面板宽度'" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="hidden md:inline-grid place-items-center w-[26px] h-[26px] border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer transition-colors duration-120 hover:bg-hover hover:text-ink active:scale-[0.94]"
              :aria-label="store.workspaceExpanded ? '还原面板宽度' : '展开面板宽度'"
              @click="toggleExpandPanel"
            >
              <Icon :icon="store.workspaceExpanded ? 'lucide:minimize-2' : 'lucide:maximize-2'" :width="14" :height="14" />
            </button>
          </Tooltip>
          <Tooltip title="收起面板" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="inline-grid place-items-center w-[26px] h-[26px] border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer transition-colors duration-120 hover:bg-hover hover:text-ink active:scale-[0.94]"
              aria-label="收起面板"
              @click="emit('close')"
            >
              <Icon icon="lucide:panel-right-close" :width="15" :height="15" class="[&_*]:[stroke-width:1.85]" />
            </button>
          </Tooltip>
        </div>
      </header>

      <!-- Tab Content Area -->
      <div class="flex-1 min-h-0 flex flex-col overflow-hidden">
        <!-- New Tab Launcher -->
        <WorkspaceNewTab
          v-show="activeTab?.kind === 'new'"
          :cwd="props.cwd"
          :files-cwd="filesCwd"
          :active="props.open && activeTab?.kind === 'new'"
          :tree="tree"
          :loading-tree="loadingTree"
          @open-tool="onLauncherOpenTool"
          @open-terminal="onLauncherOpenTerminal"
          @open-file="onLauncherOpenFile"
          @ensure-tree="loadTree"
        />

        <!-- Trajectory Tab (chat mode only) -->
        <div v-if="hasTrajectoryTab" v-show="activeTab?.kind === 'trajectory'" class="flex-1 min-h-0 flex flex-col">
          <TrajectoryPanel :open="props.open && activeTab?.kind === 'trajectory'" />
        </div>

        <!-- Bots Tab (space mode only) -->
        <div v-if="hasBotsTab" v-show="activeTab?.kind === 'bots'" class="flex-1 min-h-0 flex flex-col">
          <SpaceBotList />
        </div>

        <!-- Bot Workspace Panel Tab (bot mode only) -->
        <div v-if="hasBotPanelTab" v-show="activeTab?.kind === 'botPanel'" class="flex-1 min-h-0 flex flex-col">
          <BotWorkspacePanel />
        </div>

        <!-- Files Tab: explorer + docked preview split, or explorer alone in floating mode -->
        <div v-if="hasFilesTab" v-show="activeTab?.kind === 'files'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
          <div
            v-if="!filesCwd"
            class="flex-1 flex flex-col items-center justify-center gap-2 text-[12.5px] text-ink-3 p-6 text-center"
          >
            <FolderOutlined class="text-[20px] opacity-45" />
            <span>当前对话未指定工作目录</span>
          </div>
          <template v-else>
            <div class="flex-1 min-h-0 flex flex-row overflow-hidden">
              <!-- Explorer column -->
              <div
                v-show="!showDockedEditor || !dockedExplorerCollapsed"
                class="min-h-0 flex flex-col overflow-hidden relative"
                :class="
                  showDockedEditor
                    ? 'flex-none border-0 border-r border-solid border-line'
                    : 'flex-1 min-w-0'
                "
                :style="showDockedEditor ? { width: `${effectiveDockedExplorerWidth}px` } : undefined"
              >
                <!-- Compact Explorer Toolbar -->
                <div class="flex-none h-[34px] flex items-center justify-between gap-2 px-2.5 border-0 border-b border-solid border-line bg-surface-2">
              <Dropdown
                v-if="canSwitchSpaceScope"
                :menu="spaceScopeMenu"
                :trigger="['click']"
                placement="bottomLeft"
              >
                <button
                  type="button"
                  class="inline-flex items-center gap-1 min-w-0 max-w-[180px] h-[24px] px-1.5 -ml-1 rounded-[6px] border-0 bg-transparent text-[11.5px] font-mono text-ink-2 cursor-pointer transition-colors duration-140 hover:bg-hover hover:text-ink"
                  aria-label="切换文件目录视角"
                >
                  <span class="truncate">{{ shortFolder }}</span>
                  <DownOutlined class="text-[9px] text-ink-3 flex-none" />
                </button>
              </Dropdown>
              <Tooltip v-else :title="filesCwd" :mouse-enter-delay="0.35">
                <span class="min-w-0 truncate text-[11.5px] font-mono text-ink-2">
                  {{ shortFolder }}
                </span>
              </Tooltip>

              <div class="inline-flex items-center gap-[2px] flex-none">
                <Tooltip title="新建文件" :mouse-enter-delay="0.35">
                  <button
                    type="button"
                    class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[12.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
                    aria-label="新建文件"
                    @click="openEntryModal('newFile', '', true)"
                  >
                    <FileAddOutlined />
                  </button>
                </Tooltip>
                <Tooltip title="新建文件夹" :mouse-enter-delay="0.35">
                  <button
                    type="button"
                    class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[12.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
                    aria-label="新建文件夹"
                    @click="openEntryModal('newFolder', '', true)"
                  >
                    <FolderAddOutlined />
                  </button>
                </Tooltip>
                <Tooltip title="刷新目录" :mouse-enter-delay="0.35">
                  <button
                    type="button"
                    class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[12px] transition-colors duration-120 hover:not-disabled:bg-hover hover:not-disabled:text-ink disabled:opacity-45 disabled:cursor-not-allowed"
                    :disabled="loadingTree || !filesCwd"
                    aria-label="刷新目录"
                    @click="refreshFiles"
                  >
                    <ReloadOutlined :spin="loadingTree" />
                  </button>
                </Tooltip>
              </div>
            </div>

            <!-- Filename Filter -->
            <div class="flex-none h-[34px] flex items-center gap-[6px] px-2.5 border-0 border-b border-solid border-line bg-modal">
              <SearchOutlined class="text-[11.5px] text-ink-3 flex-none" />
              <input
                v-model="filterText"
                type="text"
                class="flex-1 min-w-0 border-0 outline-none bg-transparent text-ink text-[12px] leading-[18px] placeholder:text-ink-3 focus-visible:shadow-none"
                placeholder="过滤文件名…"
                @keydown.esc="filterText = ''"
              />
              <button
                v-if="filterText"
                type="button"
                class="inline-grid place-items-center w-4 h-4 border-0 p-0 rounded-full bg-hover text-ink-3 text-[9px] cursor-pointer hover:bg-active hover:text-ink"
                @click="filterText = ''"
              >
                <CloseOutlined />
              </button>
            </div>

            <div v-if="treeError" class="flex-1 flex flex-col items-center justify-center gap-2 text-[12.5px] text-err p-6 text-center">
              {{ treeError }}
            </div>
            <div v-else-if="loadingTree && tree.length === 0" class="flex-1 flex flex-col items-center justify-center gap-2 text-[12.5px] text-ink-3 p-6 text-center">
              <Spin size="small" />
              <span>正在读取工作目录文件…</span>
            </div>
            <div
              v-else-if="treeData.length === 0"
              class="flex-1 flex flex-col items-center justify-center gap-2 text-[12px] text-ink-3 p-6 text-center"
            >
              <span>{{ filterText.trim() ? "没有匹配的文件名" : "当前目录为空" }}</span>
            </div>
            <div
              v-else
              ref="treeContainerRef"
              class="xc-ws-tree flex-1 min-h-0 overflow-y-auto overflow-x-hidden"
              @contextmenu="onTreeContextMenu"
            >
              <DirectoryTree
                :tree-data="treeData"
                :expanded-keys="effectiveExpandedKeys"
                :selected-keys="selectedKeys"
                :show-icon="true"
                :block-node="true"
                expand-action="click"
                @expand="onTreeExpand"
                @click="onTreeNodeClick"
                @dblclick="onTreeNodeDblClick"
              />
            </div>

                <!-- Drag handle between explorer and docked preview -->
                <div
                  v-if="showDockedEditor"
                  class="group/exrz absolute top-0 bottom-0 -right-[3px] w-[6px] cursor-col-resize z-20"
                  title="拖动调整文件树宽度"
                  @pointerdown="onExplorerResizeStart"
                >
                  <span
                    class="absolute top-0 bottom-0 left-[2px] w-[2px] transition-colors duration-140"
                    :class="resizingExplorer ? 'bg-line-strong' : 'bg-transparent group-hover/exrz:bg-line-strong'"
                  />
                </div>
              </div>

              <!-- Docked preview column (docked mode only; floating mode keeps the preview in its floating window) -->
              <div
                v-if="showDockedEditor"
                class="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden bg-modal"
                :class="{ 'pointer-events-none select-none': resizingExplorer }"
              >
                <FloatingCodeWindow
                  docked
                  :active="props.open && activeTab?.kind === 'files'"
                  :explorer-collapsed="dockedExplorerCollapsed"
                  @toggle-explorer="dockedExplorerCollapsed = !dockedExplorerCollapsed"
                />
              </div>
            </div>
          </template>
        </div>

        <!-- Content Search Tab (kept mounted with v-show so query & results persist) -->
        <div v-if="hasSearchTab" v-show="activeTab?.kind === 'search'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
          <WorkspaceSearchPane
            :cwd="filesCwd"
            :active="props.open && activeTab?.kind === 'search'"
          />
        </div>

        <!-- Changes Tab (Turn Diff Snapshots) -->
        <div v-if="hasChangesTab" v-show="activeTab?.kind === 'changes'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
          <WorkspaceChangesPane :cwd="props.cwd" />
        </div>

        <!-- Notifications Tab (global approvals & activity) -->
        <div v-if="hasNotificationsTab" v-show="activeTab?.kind === 'notifications'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
          <NotificationPanel />
        </div>

        <!-- Overview Tab (live agents, subagents, managed processes, terminals) -->
        <div v-if="hasOverviewTab" v-show="activeTab?.kind === 'overview'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
          <OverviewPanel :open="props.open && activeTab?.kind === 'overview'" />
        </div>

        <!-- Btw Tab (ephemeral in-memory side chat for the active conversation) -->
        <div v-if="hasBtwTab" v-show="activeTab?.kind === 'btw'" class="flex-1 min-h-0 flex flex-col overflow-hidden">
          <BtwPanel />
        </div>

        <!-- Top-level Terminal Tabs (each tab owns an independent PTY, kept alive with v-show) -->
        <div
          v-for="t in terminalTabs"
          :key="t.id"
          v-show="activeTab?.id === t.id"
          class="flex-1 min-h-0 flex flex-col overflow-hidden"
        >
          <SingleTerminalPane
            :cwd="t.termCwd ?? props.cwd"
            :visible="props.open && activeTab?.id === t.id"
            @ready="(info) => updateTerminalTabMeta(t.id, { termId: info.id, title: info.title, cwd: info.cwd, shell: info.shell, exited: false })"
            @exit="() => updateTerminalTabMeta(t.id, { exited: true })"
          />
        </div>

      </div>

      <!-- Tab Right-Click Context Menu -->
      <Teleport to="body">
        <div
          v-if="tabCtx.open && tabCtxTarget"
          class="fixed z-[2100] min-w-[160px] p-[5px] rounded-[11px] bg-surface-strong glass border border-solid border-line-strong shadow-pop flex flex-col gap-[2px] select-none"
          :style="{ left: `${tabCtx.x}px`, top: `${tabCtx.y}px` }"
          @pointerdown.stop
          @contextmenu.prevent.stop
        >
          <button
            type="button"
            class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
            @click="onTabCtxAction('close')"
          >
            <CloseOutlined class="text-[12px] text-ink-3" />
            <span>关闭</span>
          </button>
          <button
            v-if="visibleTabs.length > 1"
            type="button"
            class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
            @click="onTabCtxAction('closeOthers')"
          >
            <span class="w-[13px]" />
            <span>关闭其他标签</span>
          </button>
          <button
            v-if="tabCtxIndex >= 0 && tabCtxIndex < visibleTabs.length - 1"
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
        </div>
      </Teleport>

      <!-- File Tree Context Menu -->
      <Teleport to="body">
        <div
          v-if="fileCtx.open"
          class="fixed z-[2100] min-w-[156px] p-[5px] rounded-[11px] bg-surface-strong glass border border-solid border-line-strong shadow-pop flex flex-col gap-[2px] select-none"
          :style="{ left: `${fileCtx.x}px`, top: `${fileCtx.y}px` }"
          @pointerdown.stop
          @contextmenu.prevent.stop
        >
          <button
            type="button"
            class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
            @click="onFileCtxAction('newFile')"
          >
            <FileAddOutlined class="text-[13px] text-ink-3" />
            <span>新建文件</span>
          </button>
          <button
            type="button"
            class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
            @click="onFileCtxAction('newFolder')"
          >
            <FolderAddOutlined class="text-[13px] text-ink-3" />
            <span>新建文件夹</span>
          </button>
          <template v-if="fileCtx.relPath">
            <div class="h-[1px] bg-line my-[3px] mx-[6px]" />
            <button
              type="button"
              class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
              @click="onFileCtxAction('rename')"
            >
              <EditOutlined class="text-[13px] text-ink-3" />
              <span>重命名</span>
            </button>
            <button
              type="button"
              class="w-full border-0 bg-transparent text-err text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-err-soft"
              @click="onFileCtxAction('delete')"
            >
              <DeleteOutlined class="text-[13px]" />
              <span>删除</span>
            </button>
            <div class="h-[1px] bg-line my-[3px] mx-[6px]" />
            <button
              type="button"
              class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
              @click="onFileCtxAction('copyPath')"
            >
              <LinkOutlined class="text-[13px] text-ink-3" />
              <span>复制相对路径</span>
            </button>
            <button
              type="button"
              class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
              @click="onFileCtxAction('copyName')"
            >
              <FileTextOutlined class="text-[13px] text-ink-3" />
              <span>复制文件名</span>
            </button>
            <button
              v-if="inApp"
              type="button"
              class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
              @click="onFileCtxAction('reveal')"
            >
              <FolderOpenOutlined class="text-[13px] text-ink-3" />
              <span>在访达中显示</span>
            </button>
            <button
              v-if="!fileCtx.isDir"
              type="button"
              class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
              @click="onFileCtxAction('openExternal')"
            >
              <ExportOutlined class="text-[13px] text-ink-3" />
              <span>{{ inApp ? "用默认程序打开" : "在新标签页打开" }}</span>
            </button>
          </template>
          <div class="h-[1px] bg-line my-[3px] mx-[6px]" />
          <button
            type="button"
            class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
            @click="onFileCtxAction('refresh')"
          >
            <ReloadOutlined class="text-[13px] text-ink-3" />
            <span>刷新目录</span>
          </button>
        </div>
      </Teleport>

      <Modal
        :open="entryModal.open"
        :title="entryModalTitle"
        :width="380"
        :confirm-loading="entryModal.submitting"
        ok-text="确定"
        cancel-text="取消"
        centered
        @ok="submitEntryModal"
        @cancel="entryModal.open = false"
      >
        <div class="flex flex-col gap-2 pt-1">
          <div class="text-[11.5px] text-ink-3 font-mono truncate" :title="entryModal.parentDir || shortFolder">
            位置：{{ entryModal.parentDir ? `${shortFolder}/${entryModal.parentDir}` : shortFolder }}
          </div>
          <Input
            ref="entryInputRef"
            v-model:value="entryModal.value"
            :placeholder="entryModalPlaceholder"
            :disabled="entryModal.submitting"
            @press-enter="submitEntryModal"
          />
        </div>
      </Modal>
    </div>
  </aside>
</template>
