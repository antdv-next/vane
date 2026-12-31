<script setup lang="ts">
import { Conversations } from "@antdv-next/x";
import type { ConversationItemType } from "@antdv-next/x";
import {
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  InfoCircleOutlined,
  PushpinFilled,
  PushpinOutlined,
  SettingOutlined,
} from "@antdv-next/icons";
import { Button, Checkbox, Dropdown, Empty, Input, Modal, Tooltip, message } from "antdv-next";
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import rawLucide from "virtual:iconify-lucide";
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch, type VNode } from "vue";
import { inApp } from "../api";
import { activeRemoteHost, remoteState } from "../remote/hosts";
import {
  archiveSpace,
  archiveSpaceSession,
  botById,
  deleteSpace,
  deleteSpaceSession,
  hasTrafficLights,
  hideProjectDir,
  isArchived,
  isDark,
  isMac,
  newConversation,
  newConversationInDir,
  newSpaceSession,
  openBotChat,
  openBotPanel,
  openBots,
  openSpaceDialog,
  pin,
  pinProjectDir,
  pinSpace,
  remove,
  removeWorktree,
  rename,
  renameSpaceSession,
  reorderProjectDirs,
  refreshHost,
  select,
  selectSpace,
  selectSpaceSession,
  setArchived,
  setNavMode,
  setProjectSort,
  setTheme,
  setUserAvatar,
  sortedMetas,
  sortedSpaces,
  spaceOutcomeOf,
  store,
  switchToRemoteHost,
  type NavMode,
  type ProjectSort,
} from "../store";
import { stateForLiveStatus } from "../botAvatar";
import { TOOL_KIND_META, activeToolCall, toolKindMeta } from "../toolKinds";
import type { Meta, Space, SpaceSession } from "../types";
import BotAvatar from "./BotAvatar.vue";
import CommandMenu, { type CommandMenuItem } from "./CommandMenu.vue";
import ForkIcon from "./ForkIcon.vue";
import NotifBell from "./NotifBell.vue";
import ProjectDialog from "./ProjectDialog.vue";
import ProviderIcon from "./ProviderIcon.vue";
import RemoteHostSwitcher from "./RemoteHostSwitcher.vue";
import SpaceAvatarStack, { type SpaceStackAvatar } from "./SpaceAvatarStack.vue";

addCollection(rawLucide as unknown as IconifyJSON);

const lucideIcon = (icon: `lucide:${string}`, size = 14, className?: string) =>
  h(Icon, { icon, width: size, height: size, class: className });

const activeRemote = computed(() => activeRemoteHost());
const canReturnLocal = computed(() => inApp || remoteState.hasLocalHost);
const remoteBannerState = computed(() => {
  switch (remoteState.connStatus) {
    case "connected":
      return { dot: "bg-ok", box: "bg-ok-soft border-[color-mix(in_srgb,var(--ok)_24%,transparent)]", label: remoteState.connRoute || "E2EE 已加密" };
    case "error":
      return { dot: "bg-err", box: "bg-err-soft border-[color-mix(in_srgb,var(--err)_28%,transparent)]", label: "连接断开" };
    default:
      return { dot: "bg-warn animate-pulse", box: "bg-warn-soft border-[color-mix(in_srgb,var(--warn)_28%,transparent)]", label: "重连中…" };
  }
});

async function reconnectCurrentRemote() {
  if (!activeRemote.value) return;
  try {
    await switchToRemoteHost(activeRemote.value.deviceId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function returnToLocalHost() {
  try {
    await switchToRemoteHost(null);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

const renaming = ref<Meta | null>(null);
const newTitle = ref("");
const renameInput = ref<{ focus: () => void } | null>(null);
const toDelete = ref<Meta | null>(null);
const deleteWithWorktree = ref(true);
const deleteWithBranch = ref(false);
const deleteBusy = ref(false);
const showArchived = ref(false);
const showArchivedBots = ref(false);
const refreshing = ref(false);
const refreshTooltip = computed(() => {
  if (store.navMode === "bot") return "刷新 Bot 会话";
  if (store.navMode === "space") return "刷新协作空间";
  return "刷新工作目录与会话";
});

async function onRefreshList() {
  if (refreshing.value) return;
  refreshing.value = true;
  try {
    await refreshHost();
    message.success("已刷新");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    refreshing.value = false;
  }
}

// A row is unusable when the Bot that owns it is gone: settings.bots is the only
// source of truth, and a removed Bot leaves its conversations behind.
function isBotDeleted(botId?: string): boolean {
  if (!botId || !store.settings) return false;
  return !botById(botId);
}

function isRowDisabled(m?: Meta | null): boolean {
  return Boolean(m?.botId) && isBotDeleted(m?.botId);
}

function isSpaceGone(spaceId: string): boolean {
  return !store.spaces[spaceId];
}

// Chat toolbar: section collapse and project picker
const collapsedSections = ref<Set<string>>(new Set());
const projectPickerOpen = ref(false);

function onPickProjectDir(path: string) {
  projectPickerOpen.value = false;
  newConversationInDir(path);
}

// Multi-select state for batch archive / delete
const selecting = ref(false);
const selectedIds = ref<Set<string>>(new Set());
const lastSelectedId = ref<string | null>(null);
const batchArchiveOpen = ref(false);
const batchDeleteOpen = ref(false);
const batchDeleteWithWorktree = ref(true);
const batchDeleteWithBranch = ref(false);
const batchBusy = ref(false);

const convCtx = ref<{ open: boolean; x: number; y: number; meta: Meta | null }>({
  open: false,
  x: 0,
  y: 0,
  meta: null,
});

const ssMenu = reactive({
  open: false,
  x: 0,
  y: 0,
  spaceId: null as string | null,
  sessionId: null as string | null,
});

function closeSpaceSessionMenu() {
  ssMenu.open = false;
}

function closeConvCtx() {
  if (convCtx.value.open) convCtx.value.open = false;
  closeSpaceSessionMenu();
}

function onListContextMenu(e: MouseEvent) {
  if (e.shiftKey) return;
  const target = e.target as HTMLElement | null;
  const itemEl = target?.closest(".antd-conversations-item");
  const id = itemEl?.querySelector<HTMLElement>("[data-conv-id]")?.dataset.convId;
  if (!id) return;
  const m = store.metas[id];
  if (!m) return;
  e.preventDefault();
  e.stopPropagation();
  const menuW = 152;
  const menuH = isRowDisabled(m) ? 64 : isArchived(m.id) ? 128 : 160;
  convCtx.value = {
    open: true,
    x: Math.min(e.clientX, window.innerWidth - menuW - 8),
    y: Math.min(e.clientY, window.innerHeight - menuH - 8),
    meta: m,
  };
}

function enterSelectMode(initialId?: string) {
  selecting.value = true;
  if (initialId) {
    const next = new Set(selectedIds.value);
    next.add(initialId);
    selectedIds.value = next;
    lastSelectedId.value = initialId;
  }
}

function exitSelectMode() {
  selecting.value = false;
  selectedIds.value = new Set();
  lastSelectedId.value = null;
  batchArchiveOpen.value = false;
  batchDeleteOpen.value = false;
}

function toggleItemSelected(id: string, range = false) {
  if (isRowDisabled(store.metas[id])) return;
  const list = visibleMetas.value;
  const next = new Set(selectedIds.value);
  if (range && lastSelectedId.value) {
    const a = list.findIndex((m) => m.id === lastSelectedId.value);
    const b = list.findIndex((m) => m.id === id);
    if (a !== -1 && b !== -1) {
      const [start, end] = a < b ? [a, b] : [b, a];
      for (let i = start; i <= end; i++) next.add(list[i].id);
      selectedIds.value = next;
      lastSelectedId.value = id;
      return;
    }
  }
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedIds.value = next;
  lastSelectedId.value = id;
}

function onListClickCapture(e: MouseEvent) {
  if (e.button !== 0) return;
  const target = e.target as HTMLElement | null;
  if (!selecting.value && target?.closest(".antd-conversations-menu-icon")) return;
  const itemEl = target?.closest(".antd-conversations-item");
  const id = itemEl?.querySelector<HTMLElement>("[data-conv-id]")?.dataset.convId;
  if (!id || isRowDisabled(store.metas[id])) return;
  const modKey = isMac.value ? e.metaKey : e.ctrlKey;
  if (selecting.value) {
    e.preventDefault();
    e.stopPropagation();
    toggleItemSelected(id, e.shiftKey);
    return;
  }
  if (modKey || e.shiftKey) {
    e.preventDefault();
    e.stopPropagation();
    selecting.value = true;
    if (e.shiftKey && store.activeId && visibleMetas.value.some((m) => m.id === store.activeId)) {
      lastSelectedId.value = store.activeId;
      toggleItemSelected(id, true);
    } else {
      toggleItemSelected(id, false);
    }
  }
}

function onConvCtxAction(action: "pin" | "rename" | "archive" | "delete" | "select") {
  const m = convCtx.value.meta;
  closeConvCtx();
  if (!m) return;
  if (action !== "delete" && isRowDisabled(m)) return;
  if (action === "select") {
    enterSelectMode(m.id);
    return;
  }
  if (action === "pin") void pin(m.id, !m.pinned);
  if (action === "rename") void startRename(m);
  if (action === "archive") void toggleArchive(m);
  if (action === "delete") toDelete.value = m;
}

function onCtxKeydown(e: KeyboardEvent) {
  if (e.key === "Escape") {
    const busy = Boolean(renaming.value || toDelete.value || batchArchiveOpen.value || batchDeleteOpen.value);
    if (convCtx.value.open || ssMenu.open) {
      closeConvCtx();
    } else if (!busy && selecting.value) {
      exitSelectMode();
    }
    return;
  }
  if (selecting.value && (isMac.value ? e.metaKey : e.ctrlKey) && e.key.toLowerCase() === "a") {
    const tag = (document.activeElement as HTMLElement | null)?.tagName;
    if (tag !== "INPUT" && tag !== "TEXTAREA" && !(document.activeElement as HTMLElement | null)?.isContentEditable) {
      e.preventDefault();
      toggleSelectAll();
    }
  }
}

onMounted(() => {
  window.addEventListener("pointerdown", closeConvCtx);
  window.addEventListener("blur", closeConvCtx);
  window.addEventListener("keydown", onCtxKeydown);
});
onBeforeUnmount(() => {
  window.removeEventListener("pointerdown", closeConvCtx);
  window.removeEventListener("blur", closeConvCtx);
  window.removeEventListener("keydown", onCtxKeydown);
});

const NO_PROJECT_KEY = "__no_project__";
const BOT_GROUP_PREFIX = "__bot__:";
const PROJECT_MORE_PREFIX = "__proj_more__:";
const PROJECT_EMPTY_PREFIX = "__proj_empty__:";
const BOT_MORE_PREFIX = "__bot_more__:";
const BOT_EMPTY_PREFIX = "__bot_empty__:";
const ARCHIVE_GROUP = "已归档";
const GROUP_PREVIEW_LIMIT = 6;
const COLLAPSED_PROJECTS_KEY = "x-chat.collapsedProjects";
const COLLAPSED_BOTS_KEY = "x-chat.collapsedBots";

const expandedAllProjects = ref<Set<string>>(new Set());

function isProjectShowAll(groupKey: string): boolean {
  return expandedAllProjects.value.has(groupKey);
}

function toggleProjectShowAll(groupKey: string) {
  const next = new Set(expandedAllProjects.value);
  if (next.has(groupKey)) next.delete(groupKey);
  else next.add(groupKey);
  expandedAllProjects.value = next;
}

function isSectionCollapsed(key: string) {
  return collapsedSections.value.has(key);
}

function toggleSection(key: string) {
  const next = new Set(collapsedSections.value);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  collapsedSections.value = next;
}

function collapseAllProjects() {
  const next = new Set(collapsedProjects.value);
  for (const k of projectGroupKeys.value) {
    if (projectHasChats(k)) next.add(k);
  }
  persistCollapsedProjects(next);
}

const isProjectMode = computed(() => !showArchived.value);

const collapsedProjects = ref<Set<string>>((() => {
  try {
    const raw = JSON.parse(localStorage.getItem(COLLAPSED_PROJECTS_KEY) || "[]") as unknown;
    return new Set(Array.isArray(raw) ? raw.filter((x): x is string => typeof x === "string") : []);
  } catch {
    return new Set<string>();
  }
})());

function persistCollapsedProjects(next: Set<string>) {
  collapsedProjects.value = next;
  try {
    localStorage.setItem(COLLAPSED_PROJECTS_KEY, JSON.stringify([...next]));
  } catch {
    /* ignore storage errors */
  }
}

function normalizeProjectPath(p: string): string {
  const trimmed = p.trim().replace(/\\/g, "/");
  if (!trimmed) return "";
  if (trimmed === "/" || /^[a-zA-Z]:\/?$/.test(trimmed)) {
    return trimmed.replace(/\/?$/, "/");
  }
  return trimmed.replace(/\/+$/, "");
}

function projectPathOf(m: Meta): string {
  return normalizeProjectPath(m.worktreeRepo || m.cwd || "");
}

function projectKeyOf(m: Meta): string {
  if (m.botId) return `${BOT_GROUP_PREFIX}${m.botId}`;
  return projectPathOf(m) || NO_PROJECT_KEY;
}

function formatDisplayPath(p: string): string {
  const norm = normalizeProjectPath(p);
  const home = normalizeProjectPath(store.boot?.home ?? "");
  if (home && norm === home) return "~";
  if (home && norm.startsWith(`${home}/`)) return `~${norm.slice(home.length)}`;
  return norm;
}

const archivedCount = computed(() => sortedMetas.value.filter((m) => !m.botId && isArchived(m.id)).length);
const archivedBotCount = computed(() => sortedMetas.value.filter((m) => Boolean(m.botId) && isArchived(m.id)).length);

const archiveViewOn = computed(() => (store.navMode === "bot" ? showArchivedBots.value : showArchived.value));
const archiveViewCount = computed(() => (store.navMode === "bot" ? archivedBotCount.value : archivedCount.value));

function exitArchiveViewIfEmpty() {
  if (!archiveViewOn.value || archiveViewCount.value > 0) return;
  if (store.navMode === "bot") showArchivedBots.value = false;
  else showArchived.value = false;
}

function hasConversationContent(m: Meta): boolean {
  if (m.preview) return true;
  const status = store.lives[m.id]?.status ?? m.status;
  if (status === "running") return true;
  if ((store.transcripts[m.id]?.turns.length ?? 0) > 0) return true;
  if (m.title && m.title !== "新对话") return true;
  return false;
}

type ConvStatusKind = "need" | "run" | "err" | "unseen" | "done";

const filtered = computed(() => {
  const list = sortedMetas.value
    .filter((m) => !m.botId)
    .filter((m) => (showArchived.value ? isArchived(m.id) : !isArchived(m.id) && hasConversationContent(m)));

  return list.sort((a, b) => b.updatedAt - a.updatedAt);
});

// Folders pinned/chatted before the 工作目录 list existed still belong to the section.
const pinnedProjects = computed(
  () => new Set((store.settings?.pinnedProjects ?? []).map(normalizeProjectPath)),
);
const hiddenProjects = computed(
  () => new Set((store.settings?.hiddenProjects ?? []).map(normalizeProjectPath)),
);

// Directories added in the 工作目录 dialog; they stay listed even with no chats yet.
const addedProjectDirs = computed(() => {
  const seen = new Set<string>();
  const list: string[] = [];
  for (const raw of store.settings?.recentDirs ?? []) {
    const key = normalizeProjectPath(raw);
    if (!key || hiddenProjects.value.has(key) || seen.has(key)) continue;
    seen.add(key);
    list.push(raw.trim());
  }
  return list;
});

const projectMetaInfo = computed(() => {
  const rawPathByKey = new Map<string, string>();
  for (const m of filtered.value) {
    if (m.botId) continue;
    const raw = (m.worktreeRepo || m.cwd || "").trim();
    const key = normalizeProjectPath(raw);
    if (!key || hiddenProjects.value.has(key)) continue;
    if (!rawPathByKey.has(key)) {
      rawPathByKey.set(key, raw);
    }
  }
  for (const raw of addedProjectDirs.value) {
    const key = normalizeProjectPath(raw);
    if (!rawPathByKey.has(key)) rawPathByKey.set(key, raw);
  }
  const keys = [...rawPathByKey.keys()];
  const baseCount = new Map<string, number>();
  for (const k of keys) {
    const base = shortDir(k);
    baseCount.set(base, (baseCount.get(base) ?? 0) + 1);
  }
  const labelByKey = new Map<string, string>();
  const twoSegCount = new Map<string, number>();
  for (const k of keys) {
    const base = shortDir(k);
    if ((baseCount.get(base) ?? 0) <= 1) {
      labelByKey.set(k, base);
    } else {
      const segs = formatDisplayPath(k).split("/").filter(Boolean);
      const two = segs.length >= 2 ? `${segs[segs.length - 2]}/${segs[segs.length - 1]}` : formatDisplayPath(k);
      twoSegCount.set(two, (twoSegCount.get(two) ?? 0) + 1);
      labelByKey.set(k, two);
    }
  }
  for (const k of keys) {
    const lbl = labelByKey.get(k);
    if (lbl && (twoSegCount.get(lbl) ?? 0) > 1) {
      labelByKey.set(k, formatDisplayPath(k));
    }
  }
  return { rawPathByKey, labelByKey };
});

// Project folders: pinned chats stay inside their folder and sort first, like the playground.
const projectSort = computed<ProjectSort>(() => (store.settings?.projectSort === "manual" ? "manual" : "recent"));
const projectOrderRank = computed(() => {
  const rank = new Map<string, number>();
  for (const [i, key] of (store.settings?.projectOrder ?? []).entries()) {
    const clean = normalizeProjectPath(key);
    if (clean && !rank.has(clean)) rank.set(clean, i);
  }
  return rank;
});

// A removed folder keeps its chats reachable: they fall back to the 最近 section.
function projectBucketKeyOf(m: Meta): string {
  const key = projectKeyOf(m);
  return key !== NO_PROJECT_KEY && hiddenProjects.value.has(key) ? NO_PROJECT_KEY : key;
}

const projectBuckets = computed(() => {
  const buckets = new Map<string, Meta[]>();
  if (!isProjectMode.value) return buckets;
  for (const m of filtered.value) {
    const key = projectBucketKeyOf(m);
    let bucket = buckets.get(key);
    if (!bucket) {
      bucket = [];
      buckets.set(key, bucket);
    }
    bucket.push(m);
  }
  for (const raw of addedProjectDirs.value) {
    const key = normalizeProjectPath(raw);
    if (!buckets.has(key)) buckets.set(key, []);
  }
  for (const bucket of buckets.values()) {
    bucket.sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)) || b.updatedAt - a.updatedAt);
  }
  return buckets;
});

const projectGroupKeys = computed(() => {
  if (!isProjectMode.value) return [];
  const latest = (list: Meta[]) => list.reduce((n, m) => Math.max(n, m.updatedAt), -1);
  const entries = [...projectBuckets.value.entries()].filter(([key]) => key !== NO_PROJECT_KEY);
  if (projectSort.value === "manual") {
    // Manual order wins over activity. Folders the user has not dragged yet
    // (new ones) queue up at the end in name order so the list stays stable.
    const rank = projectOrderRank.value;
    const rankOf = (key: string) => rank.get(key) ?? Number.MAX_SAFE_INTEGER;
    return entries
      .sort((a, b) => rankOf(a[0]) - rankOf(b[0]) || a[0].localeCompare(b[0]))
      .map(([key]) => key);
  }
  return entries
    .sort(
      (a, b) =>
        Number(pinnedProjects.value.has(b[0])) - Number(pinnedProjects.value.has(a[0])) ||
        latest(b[1]) - latest(a[1]) ||
        a[0].localeCompare(b[0]),
    )
    .map(([key]) => key);
});

function projectHasChats(key: string): boolean {
  return (projectBuckets.value.get(key)?.length ?? 0) > 0;
}

// Folders that only hold an added project (no chats yet) stay closed: there is
// nothing to reveal, and an open icon would promise rows that are not there.
const expandedProjectKeys = computed(() => {
  if (!isProjectMode.value) return [];
  return projectGroupKeys.value.filter((k) => !collapsedProjects.value.has(k) && projectHasChats(k));
});

function onProjectExpand(nextExpandedKeys: string[]) {
  const expandedSet = new Set(nextExpandedKeys);
  const next = new Set(collapsedProjects.value);
  let showAllChanged = false;
  const nextShowAll = new Set(expandedAllProjects.value);
  for (const k of projectGroupKeys.value) {
    // Empty projects are absent from expandedKeys by design, so "not expanded"
    // says nothing about them; leave their stored state alone until they have
    // chats to reveal.
    if (!projectHasChats(k)) continue;
    if (expandedSet.has(k)) {
      next.delete(k);
    } else {
      next.add(k);
      if (nextShowAll.delete(k)) showAllChanged = true;
    }
  }
  persistCollapsedProjects(next);
  if (showAllChanged) expandedAllProjects.value = nextShowAll;
}

function startNewInProject(groupKey: string) {
  if (collapsedProjects.value.has(groupKey)) {
    const next = new Set(collapsedProjects.value);
    next.delete(groupKey);
    persistCollapsedProjects(next);
  }
  const dir = projectMetaInfo.value.rawPathByKey.get(groupKey) ?? groupKey;
  newConversationInDir(dir);
}

const openProjectMenuKey = ref<string | null>(null);

function isProjectPinned(group: string): boolean {
  return pinnedProjects.value.has(group);
}

function projectMenuFor(group: string, displayName: string) {
  const pinned = isProjectPinned(group);
  const item = (key: string, icon: () => unknown, label: string, danger = false) => ({
    key,
    danger,
    label: h("span", { class: "menu-item" }, [
      h("span" as never, { class: ["menu-icon", { "menu-icon-danger": danger }] }, [icon() as never]),
      label,
    ]),
  });
  return {
    items: [
      item("pin", () => (pinned ? h(PushpinFilled) : h(PushpinOutlined)), pinned ? "取消置顶" : "置顶到最顶部"),
      { type: "divider" as const },
      item("remove", () => h(DeleteOutlined), "移除工作目录", true),
    ],
    onClick: ({ key }: { key: string }) => {
      if (openProjectMenuKey.value === group) openProjectMenuKey.value = null;
      if (key === "pin") void toggleProjectPin(group, displayName);
      if (key === "remove") void removeProjectFolder(group, displayName);
    },
  };
}

async function toggleProjectPin(group: string, displayName: string) {
  const next = !isProjectPinned(group);
  try {
    await pinProjectDir(group, next);
    message.success(next ? `已置顶 ${displayName}` : `已取消置顶 ${displayName}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function removeProjectFolder(group: string, displayName: string) {
  try {
    await hideProjectDir(group);
    message.success(`已移除 ${displayName}，对话保留在「最近」中`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

// How project folders sort. It lives in the toolbar as a shortcut for 设置 › 通用.
const projectViewOpen = ref(false);

const projectViewMenu = computed(() => {
  const leaf = (key: string, icon: `lucide:${string}`, label: string, checked: boolean) => ({
    key,
    label: h("span", { class: "menu-item" }, [
      h("span", { class: "menu-icon" }, [lucideIcon(icon, 13)]),
      label,
      checked ? h("span", { class: "menu-check" }, [lucideIcon("lucide:check", 12)]) : null,
    ]),
  });
  const parent = (key: string, icon: `lucide:${string}`, label: string, children: unknown[]) => ({
    key,
    label: h("span", { class: "menu-item" }, [
      h("span", { class: "menu-icon" }, [lucideIcon(icon, 13)]),
      label,
    ]),
    children,
  });
  return {
    items: [
      parent("sort", "lucide:arrow-up-down", "聊天排序方式", [
        leaf("sort-recent", "lucide:clock", "最近更新", projectSort.value === "recent"),
        leaf("sort-manual", "lucide:grip-vertical", "手动排序", projectSort.value === "manual"),
      ]),
    ],
    onClick: ({ key }: { key: string }) => {
      // Choosing inside a submenu does not close the parent dropdown, so the
      // next click on the trigger would only cancel the stale open state.
      projectViewOpen.value = false;
      if (key === "sort-recent") void chooseProjectSort("recent");
      else if (key === "sort-manual") void chooseProjectSort("manual");
    },
  };
});

async function chooseProjectSort(next: ProjectSort) {
  if (next === projectSort.value) return;
  try {
    // Seed from what is on screen, but only when the folders are visible.
    const order = next === "manual" && projectGroupKeys.value.length ? projectGroupKeys.value : undefined;
    await setProjectSort(next, order);
    message.success(next === "manual" ? "已切换为手动排序，拖动文件夹调整顺序" : "已切换为最近更新排序");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

// Manual project sorting: pointer drag on the sticky folder rows lets users
// reorder folders even while heads are stacked at the top of the list.
const draggingFolderKey = ref<string | null>(null);
const dragOverFolderIndex = ref<number>(-1);
const dragOverPosition = ref<"before" | "after">("before");
let suppressFolderClick = false;
let activeFolderDrag: {
  key: string;
  fromIdx: number;
  startX: number;
  startY: number;
  offsetX: number;
  offsetY: number;
  started: boolean;
  insertSlot: number;
  rowEl: HTMLElement;
  ghostEl: HTMLElement | null;
} | null = null;

function cleanupFolderDrag() {
  if (activeFolderDrag?.ghostEl) {
    activeFolderDrag.ghostEl.remove();
  }
  activeFolderDrag = null;
  draggingFolderKey.value = null;
  dragOverFolderIndex.value = -1;
  window.removeEventListener("pointermove", onFolderPointerMove);
  window.removeEventListener("pointerup", onFolderPointerUp);
  window.removeEventListener("pointercancel", onFolderPointerCancel);
}

function updateFolderDragTarget(clientY: number) {
  const drag = activeFolderDrag;
  const scroller = chatScrollEl.value;
  if (!drag || !scroller) return;
  const rows = Array.from(scroller.querySelectorAll<HTMLElement>(":scope > .xc-folder-sticky-row"));
  if (!rows.length) return;
  let slot = rows.length;
  let overIdx = rows.length - 1;
  let overPos: "before" | "after" = "after";
  for (let i = 0; i < rows.length; i++) {
    const rect = rows[i].getBoundingClientRect();
    const mid = rect.top + rect.height / 2;
    if (clientY < mid) {
      slot = i;
      overIdx = i;
      overPos = "before";
      break;
    }
  }
  drag.insertSlot = slot;
  const targetIdx = slot > drag.fromIdx ? slot - 1 : slot;
  if (targetIdx === drag.fromIdx) {
    dragOverFolderIndex.value = -1;
  } else {
    dragOverFolderIndex.value = overIdx;
    dragOverPosition.value = overPos;
  }
}

function onFolderPointerMove(e: PointerEvent) {
  const drag = activeFolderDrag;
  if (!drag) return;
  if (!drag.started) {
    if (Math.hypot(e.clientX - drag.startX, e.clientY - drag.startY) < 5) return;
    drag.started = true;
    draggingFolderKey.value = drag.key;
    suppressFolderClick = true;
    const head = drag.rowEl.querySelector<HTMLElement>(".xc-folder-head");
    if (head) {
      const rect = head.getBoundingClientRect();
      const ghost = document.createElement("div");
      ghost.className = "xc-folder-drag-ghost";
      ghost.style.position = "fixed";
      ghost.style.left = "0";
      ghost.style.top = "0";
      ghost.style.width = `${rect.width}px`;
      ghost.style.pointerEvents = "none";
      ghost.style.zIndex = "9999";
      ghost.appendChild(head.cloneNode(true));
      document.body.appendChild(ghost);
      drag.ghostEl = ghost;
    }
  }
  if (drag.ghostEl) {
    drag.ghostEl.style.transform = `translate3d(${Math.round(e.clientX - drag.offsetX)}px, ${Math.round(e.clientY - drag.offsetY)}px, 0)`;
  }
  const scroller = chatScrollEl.value;
  if (scroller) {
    const sRect = scroller.getBoundingClientRect();
    const edge = 28;
    if (e.clientY < sRect.top + edge) scroller.scrollTop -= 8;
    else if (e.clientY > sRect.bottom - edge) scroller.scrollTop += 8;
  }
  updateFolderDragTarget(e.clientY);
}

function onFolderPointerUp() {
  const drag = activeFolderDrag;
  if (!drag) return;
  const { started, fromIdx, insertSlot } = drag;
  cleanupFolderDrag();
  if (started) {
    const toIdx = insertSlot > fromIdx ? insertSlot - 1 : insertSlot;
    if (toIdx !== fromIdx) moveProjectFolder(fromIdx, toIdx);
    requestAnimationFrame(() => {
      suppressFolderClick = false;
    });
  }
}

function onFolderPointerCancel() {
  const wasStarted = Boolean(activeFolderDrag?.started);
  cleanupFolderDrag();
  if (wasStarted) {
    requestAnimationFrame(() => {
      suppressFolderClick = false;
    });
  }
}

function onFolderPointerDown(e: PointerEvent, key: string, idx: number) {
  if (projectSort.value !== "manual" || e.button !== 0) return;
  const target = e.target as HTMLElement | null;
  if (target?.closest(".xc-folder-acts, button")) return;
  const rowEl = e.currentTarget as HTMLElement | null;
  if (!rowEl) return;
  const rect = rowEl.getBoundingClientRect();
  activeFolderDrag = {
    key,
    fromIdx: idx,
    startX: e.clientX,
    startY: e.clientY,
    offsetX: e.clientX - rect.left,
    offsetY: e.clientY - rect.top,
    started: false,
    insertSlot: idx,
    rowEl,
    ghostEl: null,
  };
  window.addEventListener("pointermove", onFolderPointerMove);
  window.addEventListener("pointerup", onFolderPointerUp);
  window.addEventListener("pointercancel", onFolderPointerCancel);
}

onBeforeUnmount(cleanupFolderDrag);

const mountedProjectFolders = ref<Set<string>>(new Set());

function isProjectFolderExpanded(groupKey: string): boolean {
  return projectHasChats(groupKey) && !collapsedProjects.value.has(groupKey);
}

function isProjectFolderMounted(groupKey: string): boolean {
  return isProjectFolderExpanded(groupKey) || mountedProjectFolders.value.has(groupKey);
}

watch(
  expandedProjectKeys,
  (keys) => {
    let changed = false;
    for (const k of keys) {
      if (!mountedProjectFolders.value.has(k)) {
        changed = true;
        break;
      }
    }
    if (!changed) return;
    const next = new Set(mountedProjectFolders.value);
    for (const k of keys) next.add(k);
    mountedProjectFolders.value = next;
  },
  { immediate: true },
);

function onProjectFolderClick(groupKey: string) {
  if (suppressFolderClick) return;
  if (!projectHasChats(groupKey)) return;
  const expanded = new Set(expandedProjectKeys.value);
  if (expanded.has(groupKey)) expanded.delete(groupKey);
  else expanded.add(groupKey);
  onProjectExpand([...expanded]);
}

function onProjectFolderKeydown(e: KeyboardEvent, groupKey: string) {
  if (e.target !== e.currentTarget) return;
  e.preventDefault();
  onProjectFolderClick(groupKey);
}

const ProjectFolderLabel = defineComponent({
  name: "ProjectFolderLabel",
  props: {
    group: { type: String, required: true },
  },
  setup(props) {
    return () => renderProjectGroupLabel(props.group);
  },
});

function moveProjectFolder(from: number, to: number) {
  const keys = [...projectGroupKeys.value];
  if (from < 0 || to < 0 || from === to || from >= keys.length || to >= keys.length) return;
  const [moved] = keys.splice(from, 1);
  if (!moved) return;
  keys.splice(to, 0, moved);
  void persistProjectOrder(keys);
}

async function persistProjectOrder(keys: string[]) {
  try {
    await reorderProjectDirs(keys);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function isConversationCompleted(m: Meta): boolean {
  if ((m.pending ?? 0) > 0) return false;
  const status = store.lives[m.id]?.status ?? m.status;
  if (status === "running" || status === "connecting" || status === "error") return false;
  return store.turnOutcome[m.id] === "unseen";
}

function projectCompletedCount(group: string): number {
  const list = projectBuckets.value.get(group);
  if (!list?.length) return 0;
  let count = 0;
  for (const m of list) {
    if (isConversationCompleted(m)) count++;
  }
  return count;
}

function renderProjectGroupLabel(group: string) {
  const open = projectHasChats(group) && !collapsedProjects.value.has(group);
  const displayName = projectMetaInfo.value.labelByKey.get(group) ?? shortDir(group);
  const canAdd = !selecting.value;
  const pinned = isProjectPinned(group);
  const completedCount = projectCompletedCount(group);

  return h(
    "div",
    {
      class: ["xc-folder-head", { "is-open": open }],
      title: completedCount > 0 ? `${formatDisplayPath(group)} · 有 ${completedCount} 条已完成的对话` : formatDisplayPath(group),
    },
    [
      h("span", { class: "xc-folder-ic-wrap" }, [
        lucideIcon(open ? "lucide:folder-open" : "lucide:folder", 14, "xc-folder-ic"),
        completedCount > 0
          ? h("span", {
              class: "xc-folder-done-dot",
              title: `有 ${completedCount} 条已完成的对话`,
              "aria-label": `有 ${completedCount} 条已完成的对话`,
            })
          : null,
      ]),
      h("span", { class: "xc-folder-name" }, displayName),
      pinned ? lucideIcon("lucide:pin", 10, "xc-folder-pin") : null,
      canAdd
        ? h("span", { class: ["xc-folder-acts", { "is-open": openProjectMenuKey.value === group }] }, [
            h(
              Tooltip,
              { title: `在 ${displayName} 中新建对话`, mouseEnterDelay: 0.35 },
              {
                default: () =>
                  h(
                    "button",
                    {
                      type: "button",
                      class: "xc-conv-mini-btn",
                      "aria-label": `在 ${displayName} 中新建对话`,
                      onClick: (e: MouseEvent) => {
                        e.stopPropagation();
                        e.preventDefault();
                        startNewInProject(group);
                      },
                    },
                    [lucideIcon("lucide:plus", 12.5)],
                  ),
              },
            ),
            h(
              Dropdown,
              {
                menu: projectMenuFor(group, displayName),
                trigger: ["click"],
                placement: "bottomRight",
                destroyOnHidden: true,
                onOpenChange: (next: boolean) => {
                  if (next) openProjectMenuKey.value = group;
                  else if (openProjectMenuKey.value === group) openProjectMenuKey.value = null;
                },
              },
              {
                default: () =>
                  h(
                    "button",
                    {
                      type: "button",
                      class: "xc-conv-mini-btn",
                      "aria-label": `管理 ${displayName}`,
                      onClick: (e: MouseEvent) => {
                        e.stopPropagation();
                        e.preventDefault();
                      },
                    },
                    [lucideIcon("lucide:ellipsis", 12.5)],
                  ),
              },
            ),
          ])
        : null,
    ],
  );
}

function renderArchiveGroupLabel(group: string) {
  return h("div", { class: "xc-sec-head is-static" }, [
    lucideIcon("lucide:archive", 11, "xc-sec-ic"),
    h("span", { class: "xc-sec-title" }, group),
  ]);
}

const groupableConfig = computed(() => {
  if (!isProjectMode.value) {
    return {
      label: renderArchiveGroupLabel,
      collapsible: false as const,
    };
  }
  return {
    label: renderProjectGroupLabel,
    collapsible: true as const,
    expandedKeys: expandedProjectKeys.value,
    onExpand: onProjectExpand,
  };
});

const items = computed<ConversationItemType[]>(() => {
  if (!isProjectMode.value) {
    return filtered.value.map((m) => ({
      key: m.id,
      label: m.title,
      group: ARCHIVE_GROUP,
      "data-meta": m,
    }));
  }
  const out: ConversationItemType[] = [];
  for (const key of projectGroupKeys.value) {
    const list = projectBuckets.value.get(key) ?? [];
    const showAll = isProjectShowAll(key);
    const hasMore = list.length > GROUP_PREVIEW_LIMIT;
    const shown = hasMore && !showAll ? list.slice(0, GROUP_PREVIEW_LIMIT) : list;
    for (const m of shown) {
      out.push({
        key: m.id,
        label: m.title,
        group: key,
        "data-meta": m,
      });
    }
    if (hasMore) {
      const remaining = list.length - GROUP_PREVIEW_LIMIT;
      out.push({
        key: `${PROJECT_MORE_PREFIX}${key}`,
        label: showAll ? "收起" : `展开全部 (还有 ${remaining} 条)`,
        group: key,
        class: "xc-conv-more-item",
        "data-more-group": key,
        "data-more-expanded": showAll,
        "data-more-remaining": remaining,
      } as ConversationItemType);
    }
    // A group without items never renders its header, so a fresh project keeps one hidden row.
    if (!list.length) {
      out.push({
        key: `${PROJECT_EMPTY_PREFIX}${key}`,
        label: "",
        group: key,
        class: "xc-conv-empty-item",
      } as ConversationItemType);
    }
  }
  for (const m of projectBuckets.value.get(NO_PROJECT_KEY) ?? []) {
    out.push({
      key: m.id,
      label: m.title,
      group: NO_PROJECT_KEY,
      "data-meta": m,
    });
  }
  return out;
});

function onConvActiveChange(key: string) {
  if (key.startsWith(PROJECT_MORE_PREFIX)) {
    toggleProjectShowAll(key.slice(PROJECT_MORE_PREFIX.length));
    return;
  }
  if (key.startsWith(PROJECT_EMPTY_PREFIX)) return;
  if (!selecting.value) void select(key);
}

const projectSectionItems = computed(() =>
  items.value.filter((it) => (it as unknown as { group?: string }).group !== NO_PROJECT_KEY),
);

const projectFolderItemsMap = computed(() => {
  const map = new Map<string, ConversationItemType[]>();
  if (!isProjectMode.value) return map;
  for (const key of projectGroupKeys.value) {
    const list = projectBuckets.value.get(key) ?? [];
    if (!list.length) {
      map.set(key, []);
      continue;
    }
    const showAll = isProjectShowAll(key);
    const hasMore = list.length > GROUP_PREVIEW_LIMIT;
    const shown = hasMore && !showAll ? list.slice(0, GROUP_PREVIEW_LIMIT) : list;
    const rows: ConversationItemType[] = shown.map((m) => ({
      key: m.id,
      label: m.title,
      "data-meta": m,
    }));
    if (hasMore) {
      const remaining = list.length - GROUP_PREVIEW_LIMIT;
      rows.push({
        key: `${PROJECT_MORE_PREFIX}${key}`,
        label: showAll ? "收起" : `展开全部 (还有 ${remaining} 条)`,
        class: "xc-conv-more-item",
        "data-more-group": key,
        "data-more-expanded": showAll,
        "data-more-remaining": remaining,
      } as ConversationItemType);
    }
    map.set(key, rows);
  }
  return map;
});

const recentSectionItems = computed(() =>
  items.value
    .filter((it) => (it as unknown as { group?: string }).group === NO_PROJECT_KEY)
    .map((it) => ({ ...it, group: undefined }) as ConversationItemType),
);

const projectSectionCount = computed(() =>
  projectGroupKeys.value.reduce((n, key) => n + (projectBuckets.value.get(key)?.length ?? 0), 0),
);

const recentSectionCount = computed(() => projectBuckets.value.get(NO_PROJECT_KEY)?.length ?? 0);

// Stacked sticky geometry for the chat sidebar:
// 工作目录 pins at top: 0, each folder docks right underneath the previous
// folder as its conversations finish scrolling (staying pinned instead of
// scrolling away), and 最近 docks beneath the stacked folders. If a tiny window
// or very large folder count would otherwise push 最近 off-screen, clamp only
// the overflowing tail so chats remain reachable.
const SEC_HEAD_H = 26;
const FOLDER_HEAD_H = 30;
const MIN_SCROLL_VIEWPORT_H = 112;

const chatScrollEl = ref<HTMLElement | null>(null);
const botScrollEl = ref<HTMLElement | null>(null);
const spaceScrollEl = ref<HTMLElement | null>(null);
const chatScrollHeight = ref(0);
let chatScrollRO: ResizeObserver | null = null;
let stuckFrame = 0;

const stickyLayout = computed(() => {
  const folderCount = isSectionCollapsed("projects") ? 0 : projectGroupKeys.value.length;
  const unclampedRecentTop = SEC_HEAD_H + folderCount * FOLDER_HEAD_H;
  const vh = chatScrollHeight.value;
  if (vh <= 0 || folderCount === 0) {
    return {
      recentTop: unclampedRecentTop,
      maxFolderTop: unclampedRecentTop - FOLDER_HEAD_H,
    };
  }
  const maxRecentTop = Math.max(SEC_HEAD_H, vh - SEC_HEAD_H - MIN_SCROLL_VIEWPORT_H);
  if (unclampedRecentTop <= maxRecentTop) {
    return {
      recentTop: unclampedRecentTop,
      maxFolderTop: unclampedRecentTop - FOLDER_HEAD_H,
    };
  }
  const maxFullFolders = Math.max(1, Math.floor((maxRecentTop - SEC_HEAD_H) / FOLDER_HEAD_H));
  const clampedRecentTop = SEC_HEAD_H + maxFullFolders * FOLDER_HEAD_H;
  return {
    recentTop: clampedRecentTop,
    maxFolderTop: SEC_HEAD_H + (maxFullFolders - 1) * FOLDER_HEAD_H,
  };
});

function folderStickyTop(idx: number): number {
  const raw = SEC_HEAD_H + idx * FOLDER_HEAD_H;
  return Math.min(raw, Math.max(SEC_HEAD_H, stickyLayout.value.maxFolderTop));
}

function folderStickyStyle(idx: number) {
  return {
    top: `${folderStickyTop(idx)}px`,
    zIndex: 10 + Math.min(idx, 480),
  };
}

const recentStickyTop = computed(() => stickyLayout.value.recentTop);
const recentStickyStyle = computed(() => ({
  top: `${recentStickyTop.value}px`,
  zIndex: 499,
}));

function refreshStuckHeads() {
  const chatScroller = chatScrollEl.value;
  if (chatScroller) {
    const stickyEls = Array.from(
      chatScroller.querySelectorAll<HTMLElement>(":scope > .xc-sec-head.is-sticky, :scope > .xc-folder-sticky-row"),
    );
    const scrolled = chatScroller.scrollTop > 0;
    // Phase 1 (DOM reads only): batch geometry measurements to avoid forced synchronous layouts.
    const scrollerTop = scrolled ? chatScroller.getBoundingClientRect().top : 0;
    const measurements = stickyEls.map((el) => {
      if (!scrolled) return { el, stuck: false, bottom: 0 };
      const stickyTop = parseFloat(el.style.top) || parseFloat(getComputedStyle(el).top) || 0;
      const rect = el.getBoundingClientRect();
      return {
        el,
        stuck: rect.top - scrollerTop <= stickyTop + 0.5,
        bottom: rect.bottom,
      };
    });
    const stuckItems = measurements.filter((m) => m.stuck);
    const stackBottom = stuckItems.length
      ? Math.max(0, Math.round(stuckItems[stuckItems.length - 1].bottom - scrollerTop))
      : 0;
    // Phase 2 (DOM writes only).
    for (const { el, stuck } of measurements) {
      el.classList.toggle("is-stuck", stuck);
      el.classList.remove("is-stuck-last", "is-stuck-has-next");
    }
    for (let i = 0; i < stuckItems.length; i++) {
      stuckItems[i].el.classList.add(i === stuckItems.length - 1 ? "is-stuck-last" : "is-stuck-has-next");
    }
    chatScroller.style.setProperty("--sticky-stack-h", `${stackBottom}px`);
  }

  // Bot and Space panels pin each group head within its own group container.
  // Batch all geometry reads before mutating classes to avoid layout thrashing.
  const pendingWrites: Array<{ el: HTMLElement; stuck: boolean }> = [];
  for (const scroller of [botScrollEl.value, spaceScrollEl.value]) {
    if (!scroller) continue;
    const targets = scroller.querySelectorAll<HTMLElement>(
      ".xc-sec-head.is-sticky, .xc-convs.is-sticky-bots .antd-conversations-group-title, .xc-space-head",
    );
    const scrolled = scroller.scrollTop > 0;
    if (!scrolled) {
      for (const el of targets) pendingWrites.push({ el, stuck: false });
      continue;
    }
    for (const el of targets) {
      const box = el.parentElement;
      if (!box) {
        pendingWrites.push({ el, stuck: false });
        continue;
      }
      const style = getComputedStyle(box);
      const restTop =
        box.getBoundingClientRect().top +
        (parseFloat(style.borderTopWidth) || 0) +
        (parseFloat(style.paddingTop) || 0);
      pendingWrites.push({ el, stuck: el.getBoundingClientRect().top > restTop + 0.5 });
    }
  }
  for (const { el, stuck } of pendingWrites) {
    el.classList.toggle("is-stuck", stuck);
  }
}

function scheduleStuckRefresh() {
  if (stuckFrame) return;
  stuckFrame = requestAnimationFrame(() => {
    stuckFrame = 0;
    refreshStuckHeads();
  });
}

function onChatListScroll() {
  closeConvCtx();
  scheduleStuckRefresh();
}

function onBotListScroll() {
  closeConvCtx();
  scheduleStuckRefresh();
}

function onSpaceListScroll() {
  scheduleStuckRefresh();
}

watch(
  chatScrollEl,
  (el) => {
    chatScrollRO?.disconnect();
    chatScrollRO = null;
    if (!el) {
      chatScrollHeight.value = 0;
      return;
    }
    chatScrollHeight.value = el.clientHeight;
    if (typeof ResizeObserver !== "undefined") {
      chatScrollRO = new ResizeObserver((entries) => {
        const h = entries[0]?.contentRect.height ?? el.clientHeight;
        if (Math.abs(h - chatScrollHeight.value) >= 1) {
          chatScrollHeight.value = h;
          scheduleStuckRefresh();
        }
      });
      chatScrollRO.observe(el);
    }
  },
  { flush: "post" },
);

onMounted(() => nextTick(refreshStuckHeads));
onBeforeUnmount(() => {
  chatScrollRO?.disconnect();
  chatScrollRO = null;
  if (stuckFrame) {
    cancelAnimationFrame(stuckFrame);
    stuckFrame = 0;
  }
});

const visibleMetas = computed(() => {
  if (store.navMode === "bot") {
    if (showArchivedBots.value) return visibleArchivedBotMetas.value;
    const out: Meta[] = [];
    for (const key of botGroupKeys.value) {
      if (collapsedBots.value.has(key)) continue;
      const list = botBuckets.value.get(key) ?? [];
      out.push(...(isBotShowAll(key) ? list : list.slice(0, GROUP_PREVIEW_LIMIT)));
    }
    return out;
  }
  if (!isProjectMode.value) {
    return filtered.value;
  }
  const out: Meta[] = [];
  if (!collapsedSections.value.has("projects")) {
    for (const key of projectGroupKeys.value) {
      if (collapsedProjects.value.has(key)) continue;
      const list = projectBuckets.value.get(key) ?? [];
      out.push(...(expandedAllProjects.value.has(key) ? list : list.slice(0, GROUP_PREVIEW_LIMIT)));
    }
  }
  if (!collapsedSections.value.has("recent")) {
    out.push(...(projectBuckets.value.get(NO_PROJECT_KEY) ?? []));
  }
  return out;
});

const visibleSelectedIds = computed(() =>
  visibleMetas.value.filter((m) => selectedIds.value.has(m.id)).map((m) => m.id),
);
const selectedCount = computed(() => visibleSelectedIds.value.length);
const allVisibleSelected = computed(
  () => visibleMetas.value.length > 0 && selectedCount.value === visibleMetas.value.length,
);
const someVisibleSelected = computed(
  () => selectedCount.value > 0 && selectedCount.value < visibleMetas.value.length,
);
const selectedMetasPreview = computed(() =>
  visibleMetas.value.filter((m) => selectedIds.value.has(m.id)).slice(0, 3),
);
const selectedWorktreeCount = computed(() =>
  visibleMetas.value.filter((m) => selectedIds.value.has(m.id) && m.worktree).length,
);

function toggleSelectAll() {
  if (allVisibleSelected.value) {
    const next = new Set(selectedIds.value);
    for (const m of visibleMetas.value) next.delete(m.id);
    selectedIds.value = next;
  } else {
    const next = new Set(selectedIds.value);
    for (const m of visibleMetas.value) next.add(m.id);
    selectedIds.value = next;
  }
}

watch(showArchived, () => {
  if (selecting.value) exitSelectMode();
});

const activeEligibleMeta = computed(() => {
  const m = store.activeId ? store.metas[store.activeId] : undefined;
  return m && !isArchived(m.id) && hasConversationContent(m) ? m : null;
});

// Rank inside the folder as rendered, so selecting a row past the preview limit reveals it.
function rankInProject(key: string, id: string): number {
  const list = sortedMetas.value
    .filter((m) => !m.botId && !isArchived(m.id) && hasConversationContent(m) && projectKeyOf(m) === key)
    .sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)) || b.updatedAt - a.updatedAt);
  return list.findIndex((m) => m.id === id);
}

// Watch group eligibility, not list/rank changes, so manual collapse survives metadata updates.
watch(
  [
    () => store.activeId,
    () => {
      const m = activeEligibleMeta.value;
      return m && !m.botId ? projectBucketKeyOf(m) : null;
    },
    () => store.ready && store.navMode === "chat" && isProjectMode.value,
  ],
  ([id, key, visible]) => {
    if (!id || !key || !visible || key === NO_PROJECT_KEY) return;
    if (collapsedProjects.value.has(key)) {
      const next = new Set(collapsedProjects.value);
      next.delete(key);
      persistCollapsedProjects(next);
    }
    if (rankInProject(key, id) >= GROUP_PREVIEW_LIMIT && !expandedAllProjects.value.has(key)) {
      const next = new Set(expandedAllProjects.value);
      next.add(key);
      expandedAllProjects.value = next;
    }
  },
  { immediate: true },
);

watch(
  () => filtered.value.length,
  (len) => {
    if (len === 0 && selecting.value) exitSelectMode();
  },
);

function ago(t: number) {
  const s = Math.max(1, Math.round((Date.now() - t) / 1000));
  if (s < 60) return "刚刚";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d`;
  return new Date(t).toLocaleDateString("zh-CN", { month: "numeric", day: "numeric" });
}

function shortDir(cwd: string) {
  const norm = normalizeProjectPath(cwd);
  const home = normalizeProjectPath(store.boot?.home ?? "");
  if (home && norm === home) return "~";
  return norm.split("/").filter(Boolean).pop() || norm;
}

async function copyPath(path: string) {
  if (!path) return;
  try {
    await navigator.clipboard.writeText(path);
    message.success("已复制目录路径");
  } catch {
    message.error("复制失败");
  }
}

function statusBadgeFor(m: Meta) {
  const status = store.lives[m.id]?.status ?? m.status;
  const outcome = store.turnOutcome[m.id];
  const badge = (key: string, mod: string, title: string, icon: string) =>
    h("span", { key, class: ["st-badge", mod], title, "aria-label": title }, [lucideIcon(icon as `lucide:${string}`, 11)]);

  // Live badge shares one outer key across connecting/running so the loading
  // ring keeps spinning uninterrupted while only the inner tool icon swaps.
  const liveRing = (title: string, innerKey: string, inner: VNode | null) =>
    h("span", { key: "live", class: "st-badge is-ring", title, "aria-label": title }, [
      h("svg", { class: "st-ring", viewBox: "0 0 20 20", width: 20, height: 20, "aria-hidden": "true" }, [
        h("circle", { class: "st-ring-track", cx: 10, cy: 10, r: 8.25 }),
        h("circle", { class: "st-ring-arc", cx: 10, cy: 10, r: 8.25 }),
      ]),
      inner ? h("span", { key: innerKey, class: "st-ring-icon" }, [inner]) : null,
    ]);

  // Key non-live variants so Vue unmounts the old badge rather than patching
  // the same <span> in place, which leaves stale background pixels in WKWebView.
  if ((m.pending ?? 0) > 0) {
    return badge("need", "is-need", "需要你的确认", "lucide:shield-alert");
  }
  if (store.lives[m.id]?.status === "connecting") {
    return liveRing("连接中", "connecting", null);
  }
  if (status === "running") {
    const call = activeToolCall(store.transcripts[m.id]);
    if (call) {
      const meta = toolKindMeta(call.kind);
      const icon = call.kind && TOOL_KIND_META[call.kind] && call.kind !== "think"
        ? lucideIcon(meta.icon as `lucide:${string}`, 9)
        : null;
      return liveRing(meta.activeText, meta.icon, icon);
    }
    return liveRing("正在生成回复", "thinking", null);
  }
  if (status === "error" || outcome === "error") {
    return badge("err", "is-err", "执行出错", "lucide:circle-alert");
  }
  if (outcome === "unseen") {
    return badge("unseen", "is-unseen", "任务已完成", "lucide:check");
  }
  return null;
}

// Single-line rows shared by every panel: agent icon, title, pin, status pill, time column.
function renderConvRow(item: ConversationItemType) {
  const extra = item as unknown as {
    "data-more-group"?: string;
    "data-more-expanded"?: boolean;
    "data-more-remaining"?: number;
    "data-meta"?: Meta;
  };
  if (extra["data-more-group"]) {
    return h("div", { class: "xc-conv-more-label" }, [
      h("span", extra["data-more-expanded"] ? "收起" : `展开全部 (还有 ${extra["data-more-remaining"] ?? 0} 条)`),
    ]);
  }
  const m = extra["data-meta"];
  if (!m) return h("span");
  const checked = selecting.value && selectedIds.value.has(m.id);
  const disabled = isRowDisabled(m);
  const dir = m.worktree ? `wt:${m.worktreeBranch || shortDir(m.cwd)}` : shortDir(m.cwd);
  const isScheduledRun = Boolean(m.scheduleJobId);
  const scheduledName = m.scheduleJobName || "";

  const badge = statusBadgeFor(m);
  const badgeTitle = badge?.props?.title ? String(badge.props.title) : "";

  return h(
    "div",
    {
      class: ["conv", "conv-line", { "is-unread": store.turnOutcome[m.id] === "unseen", "is-disabled": disabled, "has-badge": Boolean(badge) }],
      "data-conv-id": m.id,
      "data-selected": checked ? "true" : void 0,
      "data-disabled": disabled ? "true" : void 0,
      "aria-disabled": disabled ? "true" : void 0,
      title: disabled
        ? "所属 Bot 已删除，无法打开或恢复"
        : [
              isScheduledRun ? (scheduledName ? `定时任务 · ${scheduledName}` : "定时任务") : "",
              m.botName,
              m.agentName,
              dir,
              badgeTitle || ago(m.updatedAt),
            ]
            .filter(Boolean)
            .join(" · "),
    },
    [
      selecting.value
        ? h(
            "span",
            {
              class: ["conv-check", { "is-checked": checked }],
              role: "checkbox",
              "aria-checked": checked,
            },
            checked ? [lucideIcon("lucide:check", 11, "conv-check-ic")] : [],
          )
        : isScheduledRun
          ? h(
              "span",
              {
                class: "conv-logo inline-grid place-items-center text-ink-3",
                title: scheduledName ? `定时任务 · ${scheduledName}` : "定时任务",
                "aria-label": "定时任务",
              },
              [lucideIcon("lucide:clock", 12.5)],
            )
          : h(ProviderIcon, { id: m.agentId, name: m.agentName, size: 13, class: "conv-logo" }),
      m.pinned ? lucideIcon("lucide:pin", 11, "conv-pin") : null,
      m.forkedFrom
        ? h("span", { class: "conv-fork-mark", title: "分叉自另一个对话", "aria-label": "分叉" }, [h(ForkIcon, { size: 11 })])
        : null,
      m.importedAt
        ? h(
            "span",
            {
              class: "conv-fork-mark",
              title: m.importedCwd ? `从迁移包导入 · 原工作目录：${m.importedCwd}` : "从迁移包导入的对话",
              "aria-label": "导入的对话",
            },
            [lucideIcon("lucide:download", 11)],
          )
        : null,
      h("span", { class: "conv-title" }, m.title || "新对话"),
      badge ? h("span", { class: "conv-badge-wrap" }, [badge]) : h("span", { class: "conv-time mono" }, ago(m.updatedAt)),
    ],
  );
}

// antd calls labelRender with (item, info), so the wrapper stays single-arg.
function chatLabelRender(item: ConversationItemType) {
  return renderConvRow(item);
}

async function toggleArchive(m: Meta) {
  if (isRowDisabled(m)) {
    message.warning("所属 Bot 已删除，无法恢复");
    return;
  }
  const next = !isArchived(m.id);
  try {
    await setArchived(m.id, next);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
    return;
  }
  if (next && store.activeId === m.id && !archiveViewOn.value) {
    void select(null);
  }
  exitArchiveViewIfEmpty();
  message.success(next ? "已归档" : "已恢复到对话列表");
}

const checkSquareIcon = () => lucideIcon("lucide:square-check", 13);

function menuFor(value: ConversationItemType) {
  const m = (value as unknown as { "data-meta"?: Meta })["data-meta"];
  if (!m) return undefined as never;
  const archived = isArchived(m.id);
  const disabled = isRowDisabled(m);
  const item = (key: string, icon: () => unknown, label: string, danger = false) => ({
    key,
    danger,
    label: h("span", { class: "menu-item" }, [
      h("span" as never, { class: ["menu-icon", { "menu-icon-danger": danger }] }, [icon() as never]),
      label,
    ]),
  });
  return {
    items: [
      ...(disabled
        ? []
        : [
            ...(archived ? [] : [item("pin", () => (m.pinned ? h(PushpinFilled) : h(PushpinOutlined)), m.pinned ? "取消置顶" : "置顶")]),
            item("rename", () => h(EditOutlined), "重命名"),
            item("archive", () => lucideIcon(archived ? "lucide:archive-arrow-up" : "lucide:archive-arrow-down", 13), archived ? "取消归档" : "归档"),
            item("select", checkSquareIcon, "多选"),
            { type: "divider" as const },
          ]),
      item("delete", () => h(DeleteOutlined), "删除对话", true),
    ],
    onClick: ({ key }: { key: string }) => {
      if (key === "delete") {
        toDelete.value = m;
        return;
      }
      if (disabled) return;
      if (key === "select") {
        enterSelectMode(m.id);
        return;
      }
      if (key === "pin") void pin(m.id, !m.pinned);
      if (key === "rename") void startRename(m);
      if (key === "archive") void toggleArchive(m);
    },
  };
}

async function startRename(m: Meta) {
  renaming.value = m;
  newTitle.value = m.title;
  await nextTick();
  renameInput.value?.focus();
}

async function confirmRename() {
  const m = renaming.value;
  renaming.value = null;
  if (m && newTitle.value.trim() && newTitle.value.trim() !== m.title) {
    await rename(m.id, newTitle.value.trim());
  }
}

watch(toDelete, (m) => {
  if (m) {
    deleteWithWorktree.value = Boolean(m.worktree);
    deleteWithBranch.value = false;
  }
});

watch(batchDeleteOpen, (open) => {
  if (open) {
    batchDeleteWithWorktree.value = selectedWorktreeCount.value > 0;
    batchDeleteWithBranch.value = false;
  }
});

async function confirmDelete() {
  const m = toDelete.value;
  if (!m || deleteBusy.value) return;
  deleteBusy.value = true;
  try {
    if (m.worktree && deleteWithWorktree.value) {
      await removeWorktree(m.id, true, deleteWithBranch.value);
    }
    toDelete.value = null;
    await remove(m.id);
    message.success("已删除");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    deleteBusy.value = false;
  }
}

async function confirmBatchArchive() {
  const ids = [...visibleSelectedIds.value];
  batchArchiveOpen.value = false;
  if (!ids.length || batchBusy.value) return;
  const targetArchived = !archiveViewOn.value;
  batchBusy.value = true;
  try {
    const results = await Promise.allSettled(ids.map((id) => setArchived(id, targetArchived)));
    const okCount = results.filter((r) => r.status === "fulfilled").length;
    const failCount = results.length - okCount;
    if (targetArchived && store.activeId && ids.includes(store.activeId)) {
      void select(null);
    }
    exitSelectMode();
    exitArchiveViewIfEmpty();
    if (failCount === 0) {
      message.success(targetArchived ? `已归档 ${okCount} 个对话` : `已恢复 ${okCount} 个对话`);
    } else {
      message.warning(`已完成 ${okCount} 个，${failCount} 个失败`);
    }
  } finally {
    batchBusy.value = false;
  }
}

async function confirmBatchDelete() {
  const ids = [...visibleSelectedIds.value];
  const removeWts = batchDeleteWithWorktree.value;
  const removeBranches = removeWts && batchDeleteWithBranch.value;
  batchDeleteOpen.value = false;
  if (!ids.length || batchBusy.value) return;
  batchBusy.value = true;
  try {
    const results = await Promise.allSettled(
      ids.map(async (id) => {
        if (removeWts && store.metas[id]?.worktree) {
          await removeWorktree(id, true, removeBranches);
        }
        await remove(id);
      }),
    );
    const okCount = results.filter((r) => r.status === "fulfilled").length;
    const failCount = results.length - okCount;
    exitSelectMode();
    exitArchiveViewIfEmpty();
    if (failCount === 0) {
      message.success(`已删除 ${okCount} 个对话`);
    } else {
      message.warning(`已删除 ${okCount} 个，${failCount} 个失败`);
    }
  } finally {
    batchBusy.value = false;
  }
}

function toggleTheme() {
  void setTheme(isDark.value ? "light" : "dark").catch(() => {});
}

async function onAvatarPick(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  if (!file.type.startsWith("image/")) {
    message.error("请选择图片文件");
    return;
  }
  try {
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        const img = new window.Image();
        img.onload = () => {
          const size = 160;
          const canvas = document.createElement("canvas");
          canvas.width = size;
          canvas.height = size;
          const ctx = canvas.getContext("2d");
          if (!ctx) {
            resolve(String(reader.result));
            return;
          }
          const side = Math.min(img.width, img.height);
          const sx = (img.width - side) / 2;
          const sy = (img.height - side) / 2;
          ctx.drawImage(img, sx, sy, side, side, 0, 0, size, size);
          resolve(canvas.toDataURL("image/webp", 0.9));
        };
        img.onerror = reject;
        img.src = String(reader.result);
      };
      reader.onerror = reject;
      reader.readAsDataURL(file);
    });
    setUserAvatar(dataUrl);
    message.success("头像已保存到本地");
  } catch {
    message.error("读取头像图片失败");
  }
}

const avatarMenu = computed(() => ({
  items: [
    {
      key: "upload",
      label: h(
        "label",
        {
          for: "avatar-file-input",
          class: "block cursor-pointer",
          onClick: (event: MouseEvent) => event.stopPropagation(),
        },
        store.userAvatar ? "更换本地头像" : "上传本地头像",
      ),
      extra: h(
        Tooltip,
        {
          title: "头像仅保存在本机",
          placement: "top",
          align: { offset: [0, -22] },
          motion: { name: "" },
          trigger: ["hover", "focus"],
          mouseEnterDelay: 0.35,
        },
        {
          default: () =>
            h(
              "span",
              {
                class: "inline-grid place-items-center text-ink-2 cursor-help",
                tabindex: 0,
                role: "img",
                "aria-label": "头像仅保存在本机",
                onClick: (event: MouseEvent) => event.stopPropagation(),
              },
              [h(InfoCircleOutlined, { "aria-hidden": "true" })],
            ),
        },
      ),
    },
    ...(store.userAvatar ? [{ key: "reset", label: "恢复默认头像", danger: true }] : []),
  ],
  onClick: ({ key }: { key: string }) => {
    if (key === "reset") {
      setUserAvatar("");
      message.success("已恢复默认头像");
    }
  },
}));

const needsNode = computed(() => Boolean(store.boot?.nodeError));
const bots = computed(() => store.settings?.bots ?? []);
const showArchivedSpaces = ref(false);
const spaceToDelete = ref<Space | null>(null);

watch([showArchivedBots, showArchivedSpaces], () => {
  if (selecting.value) exitSelectMode();
});

const navTabs: { mode: NavMode; icon: string; label: string }[] = [
  { mode: "chat", icon: "lucide:messages-circle", label: "普通对话" },
  { mode: "bot", icon: "lucide:bot", label: "AI Bot" },
  { mode: "space", icon: "lucide:atom", label: "协作空间" },
];

// Aggregated cross-mode badges for top mode switcher icons
const anyBotsStatus = computed<"need" | "run" | null>(() => {
  let running = false;
  for (const b of bots.value) {
    const badge = botLiveBadge(b.id);
    if (badge === "need") return "need";
    if (badge === "run") running = true;
  }
  return running ? "run" : null;
});

const anySpacesStatus = computed<"need" | "run" | null>(() => {
  let running = false;
  for (const sp of sortedSpaces.value) {
    if (sp.archived) continue;
    if ((sp.pending ?? 0) > 0) return "need";
    if (sp.status === "running") running = true;
  }
  return running ? "run" : null;
});

function modeBadge(mode: NavMode): "need" | "run" | null {
  if (mode === "bot") return anyBotsStatus.value;
  if (mode === "space") return anySpacesStatus.value;
  return null;
}

function switchMode(mode: NavMode) {
  if (selecting.value) exitSelectMode();
  setNavMode(mode);
}

watch(
  () => store.navMode,
  () => {
    if (selecting.value) exitSelectMode();
  },
);

function botMetasOf(botId: string): Meta[] {
  return sortedMetas.value
    .filter((m) => !isArchived(m.id) && m.botId === botId && (Boolean(m.scheduleJobId) || hasConversationContent(m)))
    .sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)) || b.updatedAt - a.updatedAt);
}

// Bot folders mirror the chat project folders: collapsed groups persist, each group
// previews six rows, and the rest sits behind a "展开全部" pseudo item.
const collapsedBots = ref<Set<string>>((() => {
  try {
    const raw = JSON.parse(localStorage.getItem(COLLAPSED_BOTS_KEY) || "[]") as unknown;
    return new Set(Array.isArray(raw) ? raw.filter((x): x is string => typeof x === "string") : []);
  } catch {
    return new Set<string>();
  }
})());

function persistCollapsedBots(next: Set<string>) {
  collapsedBots.value = next;
  try {
    localStorage.setItem(COLLAPSED_BOTS_KEY, JSON.stringify([...next]));
  } catch {
    /* ignore storage errors */
  }
}

const expandedAllBotIds = ref<Set<string>>(new Set());

function isBotShowAll(botId: string): boolean {
  return expandedAllBotIds.value.has(botId);
}

function toggleBotShowAll(botId: string) {
  const next = new Set(expandedAllBotIds.value);
  if (next.has(botId)) next.delete(botId);
  else next.add(botId);
  expandedAllBotIds.value = next;
}

const botBuckets = computed(() => {
  const buckets = new Map<string, Meta[]>();
  for (const b of bots.value) buckets.set(b.id, botMetasOf(b.id));
  return buckets;
});

const botGroupKeys = computed(() => {
  const latest = (list: Meta[]) => list.reduce((n, m) => Math.max(n, m.updatedAt), -1);
  return [...botBuckets.value.entries()].sort((a, b) => latest(b[1]) - latest(a[1])).map(([key]) => key);
});

const expandedBotKeys = computed(() => botGroupKeys.value.filter((k) => !collapsedBots.value.has(k)));

function onBotExpand(nextExpandedKeys: string[]) {
  const expandedSet = new Set(nextExpandedKeys);
  const next = new Set(collapsedBots.value);
  let showAllChanged = false;
  const nextShowAll = new Set(expandedAllBotIds.value);
  for (const k of botGroupKeys.value) {
    if (expandedSet.has(k)) {
      next.delete(k);
    } else {
      next.add(k);
      if (nextShowAll.delete(k)) showAllChanged = true;
    }
  }
  persistCollapsedBots(next);
  if (showAllChanged) expandedAllBotIds.value = nextShowAll;
}

const botItems = computed<ConversationItemType[]>(() => {
  const out: ConversationItemType[] = [];
  for (const key of botGroupKeys.value) {
    const list = botBuckets.value.get(key) ?? [];
    const showAll = isBotShowAll(key);
    const hasMore = list.length > GROUP_PREVIEW_LIMIT;
    const shown = hasMore && !showAll ? list.slice(0, GROUP_PREVIEW_LIMIT) : list;
    for (const m of shown) {
      out.push({ key: m.id, label: m.title, group: key, "data-meta": m });
    }
    if (hasMore) {
      const remaining = list.length - GROUP_PREVIEW_LIMIT;
      out.push({
        key: `${BOT_MORE_PREFIX}${key}`,
        label: showAll ? "收起" : `展开全部 (还有 ${remaining} 条)`,
        group: key,
        class: "xc-conv-more-item",
        "data-more-group": key,
        "data-more-expanded": showAll,
        "data-more-remaining": remaining,
      } as ConversationItemType);
    }
    // A group without items never renders its header, so an empty Bot keeps one hidden row.
    if (!list.length) {
      out.push({
        key: `${BOT_EMPTY_PREFIX}${key}`,
        label: "",
        group: key,
        class: "xc-conv-empty-item",
      } as ConversationItemType);
    }
  }
  return out;
});

interface ArchivedBotGroup {
  botId: string;
  name: string;
  deleted: boolean;
  metas: Meta[];
}

const archivedBotMetas = computed<Meta[]>(() =>
  sortedMetas.value
    .filter((m) => Boolean(m.botId) && isArchived(m.id))
    .sort((a, b) => b.updatedAt - a.updatedAt),
);

const archivedBotGroups = computed<ArchivedBotGroup[]>(() => {
  const byBot = new Map<string, Meta[]>();
  for (const m of archivedBotMetas.value) {
    const botId = m.botId as string;
    const list = byBot.get(botId);
    if (list) list.push(m);
    else byBot.set(botId, [m]);
  }
  return [...byBot.entries()]
    .map(([botId, metas]) => ({
      botId,
      name: botById(botId)?.name ?? metas[0].botName ?? "已删除的 Bot",
      deleted: isBotDeleted(botId),
      metas,
    }))
    .sort((a, b) => b.metas[0].updatedAt - a.metas[0].updatedAt);
});

const archivedBotItems = computed<ConversationItemType[]>(() =>
  archivedBotMetas.value.map((m) => ({ key: m.id, label: m.title, group: ARCHIVE_GROUP, "data-meta": m })),
);

const visibleArchivedBotMetas = computed<Meta[]>(() =>
  archivedBotGroups.value.filter((g) => !g.deleted).flatMap((g) => g.metas),
);

function onBotActiveChange(key: string) {
  if (key.startsWith(BOT_MORE_PREFIX)) {
    toggleBotShowAll(key.slice(BOT_MORE_PREFIX.length));
    return;
  }
  if (key.startsWith(BOT_EMPTY_PREFIX)) return;
  if (selecting.value) return;
  if (isRowDisabled(store.metas[key])) return;
  void select(key);
}

function botLiveBadge(botId: string): "need" | "run" | "unseen" | null {
  let hasRun = false;
  let hasUnseen = false;
  for (const m of sortedMetas.value) {
    if (isArchived(m.id) || m.botId !== botId) continue;
    if ((m.pending ?? 0) > 0) return "need";
    const st = store.lives[m.id]?.status ?? m.status;
    if (st === "running" || st === "connecting") hasRun = true;
    if (store.turnOutcome[m.id] === "unseen") hasUnseen = true;
  }
  if (hasRun) return "run";
  if (hasUnseen) return "unseen";
  return null;
}

function botAvatarState(botId: string) {
  const badge = botLiveBadge(botId);
  if (badge === "need") return "notifying";
  if (badge === "run") return "working";
  if (badge === "unseen") return "happy";
  return "idle";
}

function renderBotGroupLabel(group: string) {
  const bot = botById(group);
  const name = bot?.name ?? "已删除的 Bot";
  const open = !collapsedBots.value.has(group);
  const badge = botLiveBadge(group);

  const act = (icon: `lucide:${string}`, label: string, onClick: () => void) =>
    h(
      Tooltip,
      { title: label, mouseEnterDelay: 0.35 },
      {
        default: () =>
          h(
            "button",
            {
              type: "button",
              class: "xc-conv-mini-btn",
              "aria-label": label,
              onClick: (e: MouseEvent) => {
                e.stopPropagation();
                e.preventDefault();
                onClick();
              },
            },
            [lucideIcon(icon, 12.5)],
          ),
      },
    );

  return h("div", { class: ["xc-folder-head", "xc-bot-head", { "is-open": open }], title: bot?.description || name }, [
    h("span", { class: "xc-bot-ava" }, [
      h(BotAvatar, { avatar: bot?.avatar, name, size: 20, state: botAvatarState(group), halo: false }),
      badge ? h("i", { class: ["xc-bot-live", badge === "need" ? "is-need" : "is-run"] }) : null,
    ]),
    h("span", { class: "xc-folder-name" }, name),
    selecting.value
      ? null
      : h("span", { class: "xc-folder-acts" }, [
          act("lucide:plus", `与「${name}」新对话`, () => void startBotConversation(group)),
          act("lucide:sliders-horizontal", `配置「${name}」`, () => openBotPanel({ botId: group })),
        ]),
    lucideIcon("lucide:chevron-down", 11, open ? "xc-chevron is-open" : "xc-chevron"),
  ]);
}

const botGroupableConfig = computed(() => ({
  label: renderBotGroupLabel,
  collapsible: true as const,
  expandedKeys: expandedBotKeys.value,
  onExpand: onBotExpand,
}));

const archivedBotGroupable = {
  label: renderArchiveGroupLabel,
  collapsible: false as const,
};

function rankInBot(botId: string, id: string): number {
  return sortedMetas.value
    .filter((m) => !isArchived(m.id) && m.botId === botId && (Boolean(m.scheduleJobId) || hasConversationContent(m)))
    .sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)) || b.updatedAt - a.updatedAt)
    .findIndex((m) => m.id === id);
}

watch(
  [
    () => store.activeId,
    () => {
      const m = activeEligibleMeta.value;
      return m?.botId && botById(m.botId) ? m.botId : null;
    },
    () => store.ready && store.navMode === "bot" && !showArchivedBots.value,
  ],
  ([id, botId, visible]) => {
    if (!id || !botId || !visible) return;
    if (collapsedBots.value.has(botId)) {
      const next = new Set(collapsedBots.value);
      next.delete(botId);
      persistCollapsedBots(next);
    }
    if (rankInBot(botId, id) >= GROUP_PREVIEW_LIMIT && !expandedAllBotIds.value.has(botId)) {
      const nextAll = new Set(expandedAllBotIds.value);
      nextAll.add(botId);
      expandedAllBotIds.value = nextAll;
    }
  },
  { immediate: true },
);

async function startBotConversation(botId: string) {
  try {
    if (collapsedBots.value.has(botId)) {
      const next = new Set(collapsedBots.value);
      next.delete(botId);
      persistCollapsedBots(next);
    }
    await openBotChat(botId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

// ------------------------------------------------------ Space (协作空间) sidebar helpers

const archivedSpacesCount = computed(() => sortedSpaces.value.filter((s) => Boolean(s.archived)).length);

const archivedSpaceSessionsTotal = computed(() =>
  sortedSpaces.value.reduce((n, sp) => n + archivedSpaceSessions(sp).length, 0),
);

const archivedSpaceBadgeCount = computed(() => archivedSpaceSessionsTotal.value + archivedSpacesCount.value);

function exitSpaceArchiveViewIfEmpty() {
  if (showArchivedSpaces.value && archivedSpaceBadgeCount.value === 0) showArchivedSpaces.value = false;
}

const visibleSpaces = computed(() =>
  sortedSpaces.value.filter((sp) =>
    showArchivedSpaces.value
      ? Boolean(sp.archived) || archivedSpaceSessions(sp).length > 0
      : !sp.archived,
  ),
);

const openSpaceMenuId = ref<string | null>(null);

function onSpaceMenuOpenChange(spaceId: string, open: boolean) {
  if (open) {
    openSpaceMenuId.value = spaceId;
  } else if (openSpaceMenuId.value === spaceId) {
    openSpaceMenuId.value = null;
  }
}

function spaceHasStatusDot(sp: Space): boolean {
  return (sp.pending ?? 0) > 0 || sp.status === "running" || spaceOutcomeOf(sp) === "unseen";
}

function spaceStackAvatars(sp: Space): SpaceStackAvatar[] {
  const out: SpaceStackAvatar[] = [];
  if (sp.leaderMode === "agent" || (!sp.leaderMode && Boolean(sp.leaderAgentId))) {
    out.push({ avatar: sp.leaderAvatar, name: sp.leaderName || "Leader" });
  }
  for (const bid of sp.memberBotIds ?? []) {
    const bot = botById(bid);
    out.push({ avatar: bot?.avatar, name: bot?.name || bid });
  }
  return out;
}

function spaceMenuFor(sp: Space) {
  const item = (key: string, icon: () => unknown, label: string, danger = false) => ({
    key,
    danger,
    label: h("span", { class: "menu-item" }, [
      h("span" as never, { class: ["menu-icon", { "menu-icon-danger": danger }] }, [icon() as never]),
      label,
    ]),
  });
  const archived = Boolean(sp.archived);
  return {
    items: [
      item("settings", () => h(SettingOutlined), "空间设定"),
      ...(archived
        ? []
        : [item("pin", () => (sp.pinned ? h(PushpinFilled) : h(PushpinOutlined)), sp.pinned ? "取消置顶" : "置顶空间")]),
      item("archive", () => lucideIcon(archived ? "lucide:archive-arrow-up" : "lucide:archive-arrow-down", 13), archived ? "取消归档" : "归档空间"),
      { type: "divider" as const },
      item("delete", () => h(DeleteOutlined), "删除协作空间", true),
    ],
    onClick: ({ key }: { key: string }) => {
      if (openSpaceMenuId.value === sp.id) openSpaceMenuId.value = null;
      if (key === "settings") openSpaceDialog(sp.id);
      if (key === "pin") void pinSpace(sp.id, !sp.pinned);
      if (key === "archive") {
        const nextArchived = !sp.archived;
        void archiveSpace(sp.id, nextArchived).then(() => {
          if (nextArchived && store.activeSpaceId === sp.id) void selectSpace(null, false);
          exitSpaceArchiveViewIfEmpty();
          message.success(nextArchived ? "已归档" : "已恢复");
        });
      }
      if (key === "delete") spaceToDelete.value = sp;
    },
  };
}

const spaceMenus = computed(() => {
  const map: Record<string, ReturnType<typeof spaceMenuFor>> = {};
  for (const sp of visibleSpaces.value) {
    map[sp.id] = spaceMenuFor(sp);
  }
  return map;
});

async function confirmDeleteSpaceItem() {
  const sp = spaceToDelete.value;
  spaceToDelete.value = null;
  if (!sp) return;
  try {
    await deleteSpace(sp.id);
    exitSpaceArchiveViewIfEmpty();
    message.success("已删除协作空间");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

// ------------------------------------------------------------ 空间会话列表（仿 Bot 模式展开）

const expandedSpaceIds = ref<Set<string>>(new Set());
const expandedAllSpaceIds = ref<Set<string>>(new Set());

function isSpaceExpanded(id: string): boolean {
  return expandedSpaceIds.value.has(id);
}

function isSpaceShowAll(spaceId: string): boolean {
  return expandedAllSpaceIds.value.has(spaceId);
}

function toggleSpaceShowAll(spaceId: string) {
  const next = new Set(expandedAllSpaceIds.value);
  if (next.has(spaceId)) next.delete(spaceId);
  else next.add(spaceId);
  expandedAllSpaceIds.value = next;
}

function toggleSpaceRow(id: string) {
  const next = new Set(expandedSpaceIds.value);
  if (next.has(id)) {
    next.delete(id);
    if (expandedAllSpaceIds.value.has(id)) {
      const nextAll = new Set(expandedAllSpaceIds.value);
      nextAll.delete(id);
      expandedAllSpaceIds.value = nextAll;
    }
  } else {
    next.add(id);
  }
  expandedSpaceIds.value = next;
}

const DEFAULT_SPACE_SESSION_NAME_RE = /^会话 \d+$/;

function hasSpaceSessionContent(s: SpaceSession): boolean {
  if (s.preview) return true;
  if ((store.spaceTranscripts[s.id]?.items.length ?? 0) > 0) return true;
  if ((store.spaceMembers[s.id] ?? []).some((m) => m.status === "running" || m.status === "connecting")) return true;
  if (s.name && !DEFAULT_SPACE_SESSION_NAME_RE.test(s.name)) return true;
  return false;
}

function spaceSessionStatusKind(s: SpaceSession): ConvStatusKind {
  const members = store.spaceMembers[s.id] ?? [];
  if (members.some((m) => (m.pending ?? 0) > 0) || (store.spacePendingDispatches[s.id] ?? []).length > 0) return "need";
  if (members.some((m) => m.status === "running" || m.status === "connecting")) return "run";
  const outcome = store.spaceOutcome[s.id];
  if (outcome === "error" || members.some((m) => m.status === "error")) return "err";
  if (outcome === "unseen") return "unseen";
  return "done";
}

function spaceSessionActiveAvatars(sp: Space, s: SpaceSession) {
  const seen = new Set<string>();
  const out: { botId: string; name: string; avatar?: string }[] = [];
  for (const m of store.spaceMembers[s.id] ?? []) {
    if (m.status !== "running" && m.status !== "connecting") continue;
    if (seen.has(m.botId)) continue;
    seen.add(m.botId);
    const memberAvatar = botById(m.botId)?.avatar;
    out.push({
      botId: m.botId,
      name: m.botName || m.botId,
      avatar: m.isLead ? sp.leaderAvatar || memberAvatar : memberAvatar,
    });
  }
  return out;
}

function rawActiveSpaceSessions(sp: Space) {
  return (sp.sessions ?? []).filter((s) => !s.archived);
}

function activeSpaceSessions(sp: Space) {
  return rawActiveSpaceSessions(sp)
    .filter(hasSpaceSessionContent)
    .sort((a, b) => b.updatedAt - a.updatedAt);
}

function visibleActiveSpaceSessions(sp: Space) {
  const all = activeSpaceSessions(sp);
  if (all.length <= GROUP_PREVIEW_LIMIT || isSpaceShowAll(sp.id)) return all;
  return all.slice(0, GROUP_PREVIEW_LIMIT);
}

function archivedSpaceSessions(sp: Space) {
  return (sp.sessions ?? [])
    .filter((s) => Boolean(s.archived))
    .sort((a, b) => b.updatedAt - a.updatedAt);
}

// An archived space carries all of its sessions into the archive, so its live
// sessions stay reachable there instead of disappearing with the group.
function archivedViewSessions(sp: Space): SpaceSession[] {
  return (sp.sessions ?? [])
    .filter((s) => (s.archived ? true : Boolean(sp.archived) && hasSpaceSessionContent(s)))
    .sort((a, b) => b.updatedAt - a.updatedAt);
}

function visibleArchivedViewSessions(sp: Space): SpaceSession[] {
  const all = archivedViewSessions(sp);
  if (all.length <= GROUP_PREVIEW_LIMIT || isSpaceShowAll(sp.id)) return all;
  return all.slice(0, GROUP_PREVIEW_LIMIT);
}

function onSelectSpaceSession(spaceId: string, sessionId: string) {
  if (isSpaceGone(spaceId)) return;
  void selectSpaceSession(spaceId, sessionId);
}

function onRestoreSpaceSession(spaceId: string, sessionId: string) {
  if (isSpaceGone(spaceId)) return;
  void onToggleArchiveSpaceSession(spaceId, sessionId, false);
}

watch(
  [() => store.activeSpaceId, () => store.activeSpaceSessionId],
  ([id, sid]) => {
    if (!id) return;
    if (!expandedSpaceIds.value.has(id)) toggleSpaceRow(id);
    if (!sid) return;
    const sp = store.spaces[id];
    if (!sp) return;
    const idx = activeSpaceSessions(sp).findIndex((s) => s.id === sid);
    if (idx >= GROUP_PREVIEW_LIMIT && !expandedAllSpaceIds.value.has(id)) {
      const nextAll = new Set(expandedAllSpaceIds.value);
      nextAll.add(id);
      expandedAllSpaceIds.value = nextAll;
    }
  },
  { immediate: true },
);

async function onNewSpaceSession(sp: Space) {
  try {
    await newSpaceSession(sp.id);
    await selectSpace(sp.id);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

const spaceSessionToArchive = ref<{ spaceId: string; sessionId: string; name: string } | null>(null);

async function onToggleArchiveSpaceSession(spaceId: string, sessionId: string, nextArchived: boolean) {
  try {
    await archiveSpaceSession(spaceId, sessionId, nextArchived);
    exitSpaceArchiveViewIfEmpty();
    message.success(nextArchived ? "已归档会话" : "已恢复会话");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function confirmArchiveSpaceSession() {
  const target = spaceSessionToArchive.value;
  spaceSessionToArchive.value = null;
  if (!target) return;
  await onToggleArchiveSpaceSession(target.spaceId, target.sessionId, true);
}

const spaceSessionToDelete = ref<{ spaceId: string; sessionId: string; name: string } | null>(null);

async function confirmDeleteSpaceSession() {
  const target = spaceSessionToDelete.value;
  spaceSessionToDelete.value = null;
  if (!target) return;
  try {
    await deleteSpaceSession(target.spaceId, target.sessionId);
    exitSpaceArchiveViewIfEmpty();
    message.success("已删除会话");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

const SS_MENU_W = 152;
const SS_MENU_H = 152;

function openSpaceSessionMenuAt(sp: Space, s: SpaceSession, x: number, y: number) {
  ssMenu.spaceId = sp.id;
  ssMenu.sessionId = s.id;
  ssMenu.x = Math.max(8, Math.min(x, window.innerWidth - SS_MENU_W - 8));
  ssMenu.y = Math.max(8, Math.min(y, window.innerHeight - SS_MENU_H - 8));
  ssMenu.open = true;
}

function toggleSpaceSessionMenuFromButton(sp: Space, s: SpaceSession, e: MouseEvent) {
  if (ssMenu.open && ssMenu.sessionId === s.id) {
    closeSpaceSessionMenu();
    return;
  }
  const rect = (e.currentTarget as HTMLElement | null)?.getBoundingClientRect();
  if (!rect) return;
  openSpaceSessionMenuAt(sp, s, rect.right - SS_MENU_W, rect.bottom + 4);
}

function onSpaceSessionContextMenu(sp: Space, s: SpaceSession, e: MouseEvent) {
  if (e.shiftKey) return;
  e.preventDefault();
  e.stopPropagation();
  openSpaceSessionMenuAt(sp, s, e.clientX, e.clientY);
}

function ssMenuTarget(): { sp: Space; s: SpaceSession } | null {
  const sp = ssMenu.spaceId ? store.spaces[ssMenu.spaceId] : null;
  const s = sp?.sessions?.find((item) => item.id === ssMenu.sessionId);
  return sp && s ? { sp, s } : null;
}

const spaceSessionToRename = ref<{ spaceId: string; sessionId: string; name: string } | null>(null);
const sessionRenameDraft = ref("");
const sessionRenameInput = ref<{ focus: () => void } | null>(null);

function startRenameSpaceSession(sp: Space, s: SpaceSession) {
  spaceSessionToRename.value = { spaceId: sp.id, sessionId: s.id, name: s.name };
  sessionRenameDraft.value = s.name;
  void nextTick(() => sessionRenameInput.value?.focus());
}

async function confirmRenameSpaceSession() {
  const target = spaceSessionToRename.value;
  spaceSessionToRename.value = null;
  const name = sessionRenameDraft.value.trim();
  if (!target || !name || name === target.name) return;
  try {
    await renameSpaceSession(target.spaceId, target.sessionId, name);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function onSpaceSessionMenuAction(action: "rename" | "archive" | "delete") {
  const target = ssMenuTarget();
  closeSpaceSessionMenu();
  if (!target) return;
  const { sp, s } = target;
  if (action === "rename") {
    startRenameSpaceSession(sp, s);
  } else if (action === "archive") {
    if (s.archived) onRestoreSpaceSession(sp.id, s.id);
    else spaceSessionToArchive.value = { spaceId: sp.id, sessionId: s.id, name: s.name };
  } else if (action === "delete") {
    spaceSessionToDelete.value = { spaceId: sp.id, sessionId: s.id, name: s.name };
  }
}

function renderSpaceSessionRow(sp: Space, s: SpaceSession) {
  const active = store.activeSpaceId === sp.id && store.activeSpaceSessionId === s.id;
  const menuOpenHere = ssMenu.open && ssMenu.sessionId === s.id;
  const avatars = spaceSessionActiveAvatars(sp, s);
  const kind = spaceSessionStatusKind(s);
  const titleTip = s.preview ? `${s.name} — ${s.preview}` : s.name;

  const rightRest: ReturnType<typeof h>[] = [];
  if (!s.archived && s.boardSummary && s.boardSummary.pendingDecisions > 0) {
    rightRest.push(
      h("span", { key: "bd-pending", class: "px-1 h-[15px] rounded-[4px] bg-warn-soft text-warn text-[9.5px] font-mono fw-600 inline-flex items-center flex-none", title: `任务板有 ${s.boardSummary.pendingDecisions} 项待审批` }, `审${s.boardSummary.pendingDecisions}`),
    );
  } else if (!s.archived && s.boardSummary && s.boardSummary.openIssues > 0) {
    rightRest.push(
      h("span", { key: "bd-issues", class: "px-1 h-[15px] rounded-[4px] bg-err-soft text-err text-[9.5px] font-mono fw-600 inline-flex items-center flex-none", title: `任务板有 ${s.boardSummary.openIssues} 项未解决问题` }, `核${s.boardSummary.openIssues}`),
    );
  }

  if (avatars.length > 0) {
    const shown = avatars.slice(0, 3);
    rightRest.push(
      h(
        "div",
        {
          key: "avatars",
          class: "ss-avatars",
          title: kind === "need" ? "有成员等待确认" : `${avatars.map((a) => a.name).join("、")} 正在协作`,
        },
        [
          ...shown.map((a, i) =>
            h("span", { key: a.botId, class: "ss-avatar-item" }, [
              h(BotAvatar, { avatar: a.avatar, name: a.name, size: 18, halo: false, interactive: false, animated: false }),
            ]),
          ),
          avatars.length > shown.length ? h("span", { key: "more", class: "ss-avatar-more" }, `+${avatars.length - shown.length}`) : null,
          kind === "need" ? h("span", { key: "need", class: "ss-need-dot" }) : null,
        ],
      ),
    );
  } else if (kind === "need") {
    rightRest.push(
      h("span", { key: "need-badge", class: "st-badge is-need", title: "有成员等待确认" }, [lucideIcon("lucide:shield-alert", 11)]),
    );
  } else if (kind === "err") {
    rightRest.push(
      h("span", { key: "err-badge", class: "st-badge is-err", title: "执行出错" }, [lucideIcon("lucide:circle-alert", 11)]),
    );
  } else if (kind === "unseen") {
    rightRest.push(
      h("span", { key: "unseen-badge", class: "st-badge is-unseen", title: "有新回复" }, [lucideIcon("lucide:check", 11)]),
    );
  } else {
    rightRest.push(h("span", { key: "time", class: "ss-time font-mono" }, ago(s.updatedAt)));
  }

  return h(
    "div",
    {
      key: s.id,
      role: "button",
      tabindex: 0,
      class: [
        "ss-row",
        "group/ss",
        "relative",
        "w-full",
        "border-0",
        "pl-[14px]",
        "pr-2",
        "h-[26px]",
        "rounded-[8px]",
        "flex",
        "items-center",
        "gap-1.5",
        "text-left",
        "cursor-pointer",
        "transition-colors",
        "duration-130",
        active
          ? "bg-surface text-ink shadow-card border border-solid border-line"
          : s.archived
            ? "bg-transparent text-ink-3 hover:bg-hover hover:text-ink border border-solid border-transparent opacity-80 hover:opacity-100"
            : "bg-transparent text-ink-2 hover:bg-hover hover:text-ink border border-solid border-transparent",
        { "is-menu-open": menuOpenHere },
      ],
      title: titleTip,
      onClick: (e: MouseEvent) => {
        e.stopPropagation();
        onSelectSpaceSession(sp.id, s.id);
      },
      onKeydown: (e: KeyboardEvent) => {
        if (e.key === "Enter" && e.target === e.currentTarget) {
          e.preventDefault();
          onSelectSpaceSession(sp.id, s.id);
        }
      },
      onContextmenu: (e: MouseEvent) => onSpaceSessionContextMenu(sp, s, e),
    },
    [
      h(Icon, {
        icon: s.archived ? "lucide:archive" : "lucide:hash",
        width: 11.5,
        height: 11.5,
        class: `flex-none ${active ? "text-ink-2" : "text-ink-3/75"}`,
      }),
      h(
        "span",
        { class: ["ss-title", "flex-1", "min-w-0", "truncate", "text-[12px]", active ? "text-ink fw-560" : ""] },
        s.name,
      ),
      h("span", { class: "ss-rest" }, rightRest),
      h(
        "span",
        { class: ["ss-more-slot", { "is-open": menuOpenHere }] },
        [
          h(
            "button",
            {
              type: "button",
              class: "ss-more-btn",
              "aria-label": "会话操作",
              title: "会话操作",
              onPointerdown: (e: PointerEvent) => e.stopPropagation(),
              onClick: (e: MouseEvent) => {
                e.stopPropagation();
                toggleSpaceSessionMenuFromButton(sp, s, e);
              },
            },
            [lucideIcon("lucide:ellipsis", 13)],
          ),
        ],
      ),
    ],
  );
}

const SpaceSessionRowItem = Object.assign(
  (props: { sp: Space; session: SpaceSession }) => renderSpaceSessionRow(props.sp, props.session),
  { props: ["sp", "session"] },
);

// ------------------------------------------------------ Command menu (⌘K)
const COMMAND_TABS = [
  { value: "all", label: "全部" },
  { value: "session", label: "会话" },
  { value: "action", label: "操作" },
];
const commandTab = ref("all");
const commandMenuOpen = computed({
  get: () => store.commandMenuOpen,
  set: (open: boolean) => {
    store.commandMenuOpen = open;
  },
});
const commandMenuMounted = ref(store.commandMenuOpen);
watch(commandMenuOpen, (open) => {
  if (open) commandMenuMounted.value = true;
});
const EMPTY_COMMAND_ITEMS: CommandMenuItem[] = [];
const EMPTY_COMMAND_SUGGESTIONS: string[] = [];
const modKey = (key: string) => (isMac.value ? `⌘${key}` : `Ctrl+${key}`);

const commandSessions = computed<CommandMenuItem[]>(() => {
  if (store.navMode === "space") {
    return sortedSpaces.value
      .flatMap((sp) => (sp.sessions ?? []).map((s) => ({ sp, s })))
      .sort((a, b) => b.s.updatedAt - a.s.updatedAt)
      .map(({ sp, s }) => {
        const archived = Boolean(s.archived || sp.archived);
        return {
          value: `space:${sp.id}:${s.id}`,
          label: s.name || "未命名会话",
          description: [archived ? "已归档" : "", s.preview].filter(Boolean).join(" · "),
          icon: archived ? "lucide:archive" : "lucide:hash",
          trailing: ago(s.updatedAt),
          keywords: [sp.name, sp.description ?? "", ...(sp.memberBotIds ?? []).map((id) => botById(id)?.name ?? "")],
          group: sp.name,
          onSelect: () => onSelectSpaceSession(sp.id, s.id),
        };
      });
  }

  const wantBot = store.navMode === "bot";
  return sortedMetas.value
    .filter((m) => Boolean(m.botId) === wantBot)
    .filter((m) => isArchived(m.id) || Boolean(m.scheduleJobId) || hasConversationContent(m))
    .map((m) => {
      const archived = isArchived(m.id);
      const dir = shortDir(m.worktreeRepo || m.cwd);
      const botName = m.botId ? botById(m.botId)?.name ?? m.botName ?? "已删除的 Bot" : "";
      return {
        value: `conv:${m.id}`,
        label: m.title || "新对话",
        description: [archived ? "已归档" : "", wantBot ? botName : dir, m.agentName].filter(Boolean).join(" · "),
        iconComponent: ProviderIcon,
        iconProps: { id: m.agentId, name: m.agentName, size: 15 },
        trailing: ago(m.updatedAt),
        keywords: [m.cwd, m.worktreeRepo ?? "", m.agentName, botName],
        group: wantBot ? botName : dir || "未关联工作目录",
        disabled: isRowDisabled(m),
        onSelect: () => void select(m.id),
      };
    });
});

const commandActions = computed<CommandMenuItem[]>(() => {
  const out: CommandMenuItem[] = [];
  if (store.navMode === "chat") {
    out.push({
      value: "act:new-chat",
      label: "新对话",
      description: "在默认目录开始",
      icon: "lucide:square-pen",
      shortcut: modKey("N"),
      group: "操作",
      onSelect: () => newConversation(),
    });
  } else if (store.navMode === "bot") {
    out.push({
      value: "act:new-bot",
      label: "新建 Bot",
      description: "创建一个人设",
      icon: "lucide:bot",
      group: "操作",
      onSelect: () => openBots(),
    });
  } else {
    out.push({
      value: "act:new-space",
      label: "新建协作空间",
      icon: "lucide:orbit",
      group: "操作",
      onSelect: () => openSpaceDialog(null),
    });
  }

  const archiveOn = store.navMode === "space" ? showArchivedSpaces.value : archiveViewOn.value;
  out.push({
    value: "act:archive-view",
    label: archiveOn ? "返回列表" : "查看归档",
    icon: "lucide:archive",
    group: "操作",
    onSelect: () => {
      if (store.navMode === "space") showArchivedSpaces.value = !showArchivedSpaces.value;
      else if (store.navMode === "bot") showArchivedBots.value = !showArchivedBots.value;
      else showArchived.value = !showArchived.value;
    },
  });
  out.push({
    value: "act:settings",
    label: "打开设置",
    icon: "lucide:settings",
    shortcut: modKey(","),
    group: "操作",
    onSelect: () => {
      store.settingsOpen = true;
    },
  });
  out.push({
    value: "act:theme",
    label: "切换主题",
    description: isDark.value ? "当前深色" : "当前浅色",
    icon: "lucide:moon",
    group: "操作",
    onSelect: toggleTheme,
  });
  for (const tab of navTabs) {
    if (tab.mode === store.navMode) continue;
    out.push({
      value: `act:mode-${tab.mode}`,
      label: `切换到${tab.label}`,
      icon: tab.icon,
      group: "切换模式",
      onSelect: () => switchMode(tab.mode),
    });
  }
  return out;
});

const commandItems = computed<CommandMenuItem[]>(() => {
  if (commandTab.value === "session") return commandSessions.value;
  if (commandTab.value === "action") return commandActions.value;
  return [...commandSessions.value, ...commandActions.value];
});

const commandSuggestions = computed(() => commandSessions.value.slice(0, 3).map((it) => it.value));

// Recompute pinned heads when list contents or expansion change (mode switch,
// group collapse, archived views) — scroll events alone miss those.
watch(
  () => [
    store.navMode,
    projectGroupKeys.value.join("|"),
    projectSectionItems.value.length,
    recentSectionItems.value.length,
    expandedProjectKeys.value.join("|"),
    [...collapsedSections.value].join("|"),
    botItems.value.length,
    expandedBotKeys.value.join("|"),
    [...collapsedBots.value].join("|"),
    visibleSpaces.value.length,
    [...expandedSpaceIds.value].join("|"),
    showArchivedSpaces.value,
    showArchivedBots.value,
  ],
  refreshStuckHeads,
  { flush: "post" },
);
</script>

<template>
  <aside class="xc-sidebar group w-[272px] h-full flex-none flex flex-col relative min-h-0">
    <!-- Top Titlebar: 3-Mode Icon Switcher (Chat / Bot / Space) + Collapse Sidebar -->
    <div
      class="h-titlebar flex-none flex items-center gap-[2px] pr-[10px] drag"
      :class="hasTrafficLights ? 'pl-[76px]' : 'pl-[10px]'"
    >
      <div class="flex-1 min-w-[8px]" />
      <div
        class="inline-flex items-center gap-[2px] no-drag"
        role="tablist"
        aria-label="工作台模式切换"
      >
        <Tooltip
          v-for="tab in navTabs"
          :key="tab.mode"
          :title="tab.label"
          :mouse-enter-delay="0.35"
        >
          <button
            type="button"
            role="tab"
            :aria-selected="store.navMode === tab.mode"
            :aria-label="tab.label"
            class="relative inline-grid place-items-center w-[28px] h-[26px] border-0 p-0 rounded-[8px] cursor-pointer transition-all duration-150 ease-xc active:scale-[0.94]"
            :class="
              store.navMode === tab.mode
                ? 'bg-active text-ink'
                : 'bg-transparent text-ink-3 hover:text-ink hover:bg-hover'
            "
            @click="switchMode(tab.mode)"
          >
            <Icon :icon="tab.icon" :width="15.5" :height="15.5" class="[&_*]:[stroke-width:1.85]" />
            <span
              v-if="modeBadge(tab.mode)"
              class="absolute top-[3px] right-[3px] w-[5.5px] h-[5.5px] rounded-full border border-solid border-[var(--bg)]"
              :class="modeBadge(tab.mode) === 'need' ? 'bg-warn' : 'bg-ok'"
            />
          </button>
        </Tooltip>
      </div>

      <span class="w-[1px] h-[14px] bg-line mx-[2px] flex-none" aria-hidden="true" />

      <Tooltip :title="`收起侧栏 (${isMac ? '⌘' : 'Ctrl'} B)`" :mouse-enter-delay="0.4">
        <button
          type="button"
          class="inline-grid place-items-center w-[28px] h-[26px] border-0 p-0 rounded-[8px] bg-transparent text-ink-3 cursor-pointer transition-all duration-150 ease-xc hover:bg-hover hover:text-ink active:scale-[0.94] no-drag"
          aria-label="收起侧栏"
          @click="store.sidebarCollapsed = true"
        >
          <Icon icon="lucide:panel-left-close" :width="15.5" :height="15.5" class="[&_*]:[stroke-width:1.85]" />
        </button>
      </Tooltip>
    </div>

    <!-- ==================== MODE 1: CHAT ==================== -->
    <template v-if="store.navMode === 'chat'">
      <div class="flex-none px-[10px] pt-[2px]">
        <Button block class="xc-conv-new" @click="newConversation()">
          <Icon icon="lucide:square-pen" :width="14" :height="14" class="flex-none" />
          <span>新对话</span>
          <span class="kbd">{{ isMac ? "⌘N" : "Ctrl+N" }}</span>
        </Button>
      </div>

      <div class="xc-conv-toolbar">
        <Tooltip :title="`搜索 (${isMac ? '⌘' : 'Ctrl'} K)`" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            aria-label="搜索"
            @click="commandMenuOpen = true"
          >
            <Icon icon="lucide:search" :width="15" :height="15" />
          </Button>
        </Tooltip>

        <Tooltip :title="refreshTooltip" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            aria-label="刷新列表"
            :disabled="refreshing"
            @click="onRefreshList"
          >
            <Icon
              icon="lucide:refresh-cw"
              :width="15"
              :height="15"
              :class="{ 'animate-xc-spin': refreshing }"
            />
          </Button>
        </Tooltip>

        <NotifBell />

        <Tooltip :title="showArchived ? '返回对话' : '归档'" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            :class="{ 'is-on': showArchived }"
            :aria-label="showArchived ? '返回对话' : '归档'"
            @click="showArchived = !showArchived"
          >
            <Icon icon="lucide:archive" :width="15" :height="15" />
            <span v-if="archivedCount" class="xc-conv-badge is-soft">{{ archivedCount }}</span>
          </Button>
        </Tooltip>
      </div>

      <div v-if="selecting" class="flex-none flex items-center gap-[5px] pl-[18px] pr-[10px] pt-[2px] pb-[6px]">
        <button
          type="button"
          class="inline-flex items-center gap-[7px] border-0 bg-transparent py-[3px] px-[4px] -ml-[4px] rounded-[7px] text-[12px] text-ink-2 cursor-pointer transition-colors duration-130 hover:bg-hover hover:text-ink"
          @click="toggleSelectAll"
        >
          <span
            class="conv-check"
            :class="{ 'is-checked': allVisibleSelected || someVisibleSelected }"
          >
            <Icon v-if="allVisibleSelected" icon="lucide:check" :width="11" :height="11" class="conv-check-ic" />
            <Icon v-else-if="someVisibleSelected" icon="lucide:minus" :width="11" :height="11" class="conv-check-ic" />
          </span>
          <span>{{ allVisibleSelected ? '取消全选' : '全选' }}</span>
        </button>
        <span class="text-[11px] text-ink-3 font-mono">{{ selectedCount }}/{{ visibleMetas.length }}</span>
        <div class="ml-auto inline-flex items-center gap-[2px]">
          <Tooltip :title="archiveViewOn ? `取消归档 (${selectedCount})` : `归档 (${selectedCount})`" :mouse-enter-delay="0.3">
            <button
              type="button"
              class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 text-[13px] cursor-pointer transition-colors duration-140 hover:not-disabled:bg-hover hover:not-disabled:text-ink disabled:opacity-35 disabled:cursor-not-allowed"
              :disabled="selectedCount === 0 || batchBusy"
              :aria-label="archiveViewOn ? '取消归档' : '归档'"
              @click="batchArchiveOpen = true"
            >
              <Icon v-if="archiveViewOn" icon="lucide:archive-arrow-up" :width="13.5" :height="13.5" />
              <Icon v-else icon="lucide:archive-arrow-down" :width="13.5" :height="13.5" />
            </button>
          </Tooltip>
          <Tooltip :title="`删除 (${selectedCount})`" :mouse-enter-delay="0.3">
            <button
              type="button"
              class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-err text-[13px] cursor-pointer transition-colors duration-140 hover:not-disabled:bg-err-soft disabled:opacity-35 disabled:cursor-not-allowed"
              :disabled="selectedCount === 0 || batchBusy"
              aria-label="删除"
              @click="batchDeleteOpen = true"
            >
              <DeleteOutlined />
            </button>
          </Tooltip>
          <button
            type="button"
            class="h-[24px] px-2 border-0 rounded-[6px] bg-hover text-ink-2 text-[11px] cursor-pointer transition-colors hover:bg-active hover:text-ink"
            @click="exitSelectMode"
          >
            完成
          </button>
        </div>
      </div>

      <div
        ref="chatScrollEl"
        class="xc-sidebar-scroll xc-chat-scroll flex-1 min-h-0 pl-[10px] pr-[3px] pb-[12px]"
        :class="{ 'flex flex-col': !items.length }"
        @click.capture="onListClickCapture"
        @contextmenu="onListContextMenu"
        @scroll="onChatListScroll"
        @transitionend="scheduleStuckRefresh"
      >
        <template v-if="isProjectMode">
          <div
            class="xc-sec-head is-projects is-sticky"
            :class="{ 'is-acts-open': projectViewOpen }"
            @click="toggleSection('projects')"
          >
            <Icon
              icon="lucide:chevron-down"
              :width="11"
              :height="11"
              class="xc-chevron flex-none"
              :class="{ 'is-open': !isSectionCollapsed('projects') }"
            />
            <span class="xc-sec-title">工作目录</span>
            <span class="xc-sec-count">{{ projectSectionCount }}</span>
            <span class="xc-sec-acts" :class="{ 'is-open': projectViewOpen }" @click.stop>
              <Tooltip title="全部收起" :mouse-enter-delay="0.3">
                <Button type="text" size="small" class="xc-conv-mini" aria-label="全部收起" @click="collapseAllProjects">
                  <Icon icon="lucide:chevrons-up" :width="13" :height="13" />
                </Button>
              </Tooltip>
              <Tooltip title="添加工作目录" :mouse-enter-delay="0.3">
                <Button type="text" size="small" class="xc-conv-mini" aria-label="添加工作目录" @click="projectPickerOpen = true">
                  <Icon icon="lucide:plus" :width="13" :height="13" />
                </Button>
              </Tooltip>
              <Dropdown
                v-model:open="projectViewOpen"
                :menu="projectViewMenu"
                :trigger="['click']"
                placement="bottomRight"
                :destroy-on-hidden="true"
              >
                <Tooltip title="聊天排序方式" :mouse-enter-delay="0.3">
                  <Button type="text" size="small" class="xc-conv-mini" aria-label="聊天排序方式">
                    <Icon icon="lucide:sliders-horizontal" :width="13" :height="13" />
                  </Button>
                </Tooltip>
              </Dropdown>
            </span>
          </div>

          <template v-if="!isSectionCollapsed('projects')">
            <template v-if="projectGroupKeys.length">
              <template v-for="(groupKey, idx) in projectGroupKeys" :key="groupKey">
                <div
                  role="button"
                  tabindex="0"
                  class="xc-folder-sticky-row"
                  :class="{
                    'is-manual-sort': projectSort === 'manual',
                    'is-dragging-source': draggingFolderKey === groupKey,
                    'is-drop-before': dragOverFolderIndex === idx && dragOverPosition === 'before',
                    'is-drop-after': dragOverFolderIndex === idx && dragOverPosition === 'after',
                  }"
                  :style="folderStickyStyle(idx)"
                  :aria-expanded="isProjectFolderExpanded(groupKey)"
                  :data-folder-key="groupKey"
                  @click="onProjectFolderClick(groupKey)"
                  @keydown.enter="onProjectFolderKeydown($event, groupKey)"
                  @keydown.space="onProjectFolderKeydown($event, groupKey)"
                  @pointerdown="onFolderPointerDown($event, groupKey, idx)"
                >
                  <ProjectFolderLabel :group="groupKey" />
                </div>

                <div
                  v-if="projectHasChats(groupKey) && isProjectFolderMounted(groupKey)"
                  class="xc-collapse xc-folder-body"
                  :class="{
                    'is-open': isProjectFolderExpanded(groupKey),
                    'is-dragging-source': draggingFolderKey === groupKey,
                  }"
                >
                  <div class="xc-collapse-inner">
                    <Conversations
                      :items="projectFolderItemsMap.get(groupKey) ?? []"
                      :active-key="selecting ? undefined : (store.activeId ?? undefined)"
                      :label-render="chatLabelRender"
                      :menu="selecting ? undefined : menuFor"
                      class="xc-convs xc-chat-convs xc-folder-convs"
                      :class="{ 'is-selecting': selecting }"
                      @active-change="onConvActiveChange"
                    />
                  </div>
                </div>
              </template>
            </template>
            <div v-else-if="items.length" class="xc-sec-empty">还没有关联目录的对话</div>
          </template>

          <div class="xc-sec-divider" aria-hidden="true" />
          <div
            class="xc-sec-head is-recent is-sticky"
            :style="recentStickyStyle"
            @click="toggleSection('recent')"
          >
            <Icon
              icon="lucide:chevron-down"
              :width="11"
              :height="11"
              class="xc-chevron flex-none"
              :class="{ 'is-open': !isSectionCollapsed('recent') }"
            />
            <span class="xc-sec-title">最近</span>
            <span class="xc-sec-count">{{ recentSectionCount }}</span>
            <span class="xc-sec-acts" @click.stop>
              <Tooltip title="新建对话" :mouse-enter-delay="0.3">
                <Button
                  type="text"
                  size="small"
                  class="xc-conv-mini"
                  aria-label="新建对话"
                  @click="newConversationInDir('')"
                >
                  <Icon icon="lucide:plus" :width="13" :height="13" />
                </Button>
              </Tooltip>
            </span>
          </div>
          <div class="xc-collapse xc-recent-body" :class="{ 'is-open': !isSectionCollapsed('recent') }">
            <div class="xc-collapse-inner">
              <Conversations
                v-if="recentSectionItems.length"
                :items="recentSectionItems"
                :active-key="selecting ? undefined : (store.activeId ?? undefined)"
                :label-render="chatLabelRender"
                :menu="selecting ? undefined : menuFor"
                class="xc-convs xc-chat-convs xc-recent-convs"
                :class="{ 'is-selecting': selecting }"
                @active-change="onConvActiveChange"
              />
              <div v-else-if="items.length" class="xc-sec-empty">没有未关联工作目录的对话</div>
            </div>
          </div>

          <div
            v-if="!items.length"
            class="flex-1 flex flex-col items-center justify-center gap-2 py-10 px-[14px] text-center"
          >
            <Empty :image="Empty.PRESENTED_IMAGE_SIMPLE" :description="false" class="xc-conv-empty" />
            <div class="text-[12.5px] text-ink-3">还没有对话记录</div>
          </div>
        </template>

        <Conversations
          v-else-if="items.length"
          :items="items"
          :active-key="selecting ? undefined : (store.activeId ?? undefined)"
          :label-render="chatLabelRender"
          :menu="selecting ? undefined : menuFor"
          :groupable="groupableConfig"
          class="xc-convs xc-chat-convs"
          :class="{ 'is-selecting': selecting, 'is-project-mode': isProjectMode }"
          @active-change="onConvActiveChange"
        />
        <div
          v-else
          class="flex-1 flex flex-col items-center justify-center gap-2 py-10 px-[14px] text-center"
        >
          <Empty :image="Empty.PRESENTED_IMAGE_SIMPLE" :description="false" class="xc-conv-empty" />
          <div class="text-[12.5px] text-ink-3">
            {{ showArchived ? "还没有归档的对话" : "还没有对话记录" }}
          </div>
        </div>
      </div>

      <ProjectDialog v-model:open="projectPickerOpen" @pick="onPickProjectDir" />
    </template>

    <!-- ==================== MODE 2: AI BOT PANEL ==================== -->
    <template v-else-if="store.navMode === 'bot'">
      <div class="px-[10px] pt-[2px] pb-2 flex flex-col gap-[6px]">
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            class="flex-1 h-[34px] flex items-center gap-2 px-[10px] rounded-[9px] border border-solid border-transparent bg-[color-mix(in_srgb,var(--ink)_4.5%,transparent)] text-ink text-[13px] fw-530 whitespace-nowrap cursor-pointer transition-all duration-140 ease-xc hover:bg-surface hover:border-line active:scale-[0.99]"
            @click="openBots()"
          >
            <Icon icon="lucide:bot" :width="14.5" :height="14.5" class="text-ink-2 flex-none" />
            <span>新建 Bot</span>
            <Icon icon="lucide:plus" :width="13" :height="13" class="ml-auto text-ink-3" />
          </button>
        </div>
      </div>

      <div class="xc-conv-toolbar">
        <Tooltip :title="`搜索 (${isMac ? '⌘' : 'Ctrl'} K)`" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            aria-label="搜索"
            @click="commandMenuOpen = true"
          >
            <Icon icon="lucide:search" :width="15" :height="15" />
          </Button>
        </Tooltip>

        <Tooltip :title="refreshTooltip" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            aria-label="刷新列表"
            :disabled="refreshing"
            @click="onRefreshList"
          >
            <Icon
              icon="lucide:refresh-cw"
              :width="15"
              :height="15"
              :class="{ 'animate-xc-spin': refreshing }"
            />
          </Button>
        </Tooltip>

        <NotifBell />

        <Tooltip :title="showArchivedBots ? '返回 Bot' : '归档'" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            :class="{ 'is-on': showArchivedBots }"
            :aria-label="showArchivedBots ? '返回 Bot' : '归档'"
            @click="showArchivedBots = !showArchivedBots"
          >
            <Icon icon="lucide:archive" :width="15" :height="15" />
            <span v-if="archivedBotCount" class="xc-conv-badge is-soft">{{ archivedBotCount }}</span>
          </Button>
        </Tooltip>
      </div>

      <div v-if="selecting" class="flex-none flex items-center gap-[5px] pl-[18px] pr-[10px] pt-[2px] pb-[6px]">
        <button
          type="button"
          class="inline-flex items-center gap-[7px] border-0 bg-transparent py-[3px] px-[4px] -ml-[4px] rounded-[7px] text-[12px] text-ink-2 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
          @click="toggleSelectAll"
        >
          <span class="conv-check" :class="{ 'is-checked': allVisibleSelected || someVisibleSelected }">
            <Icon v-if="allVisibleSelected" icon="lucide:check" :width="11" :height="11" class="conv-check-ic" />
            <Icon v-else-if="someVisibleSelected" icon="lucide:minus" :width="11" :height="11" class="conv-check-ic" />
          </span>
          <span>{{ allVisibleSelected ? '取消全选' : '全选' }}</span>
        </button>
        <span class="text-[11px] text-ink-3 font-mono">{{ selectedCount }}/{{ visibleMetas.length }}</span>
        <div class="ml-auto inline-flex items-center gap-[2px]">
          <Tooltip :title="archiveViewOn ? `取消归档 (${selectedCount})` : `归档 (${selectedCount})`" :mouse-enter-delay="0.3">
            <button
              type="button"
              class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 text-[13px] cursor-pointer transition-colors duration-140 hover:not-disabled:bg-hover hover:not-disabled:text-ink disabled:opacity-35 disabled:cursor-not-allowed"
              :disabled="selectedCount === 0 || batchBusy"
              :aria-label="archiveViewOn ? '取消归档' : '归档'"
              @click="batchArchiveOpen = true"
            >
              <Icon v-if="archiveViewOn" icon="lucide:archive-arrow-up" :width="13.5" :height="13.5" />
              <Icon v-else icon="lucide:archive-arrow-down" :width="13.5" :height="13.5" />
            </button>
          </Tooltip>
          <Tooltip :title="`删除 (${selectedCount})`" :mouse-enter-delay="0.3">
            <button
              type="button"
              class="inline-grid place-items-center w-[24px] h-[24px] border-0 p-0 rounded-[6px] bg-transparent text-err text-[13px] cursor-pointer hover:not-disabled:bg-err-soft disabled:opacity-35"
              :disabled="selectedCount === 0 || batchBusy"
              @click="batchDeleteOpen = true"
            >
              <DeleteOutlined />
            </button>
          </Tooltip>
          <button
            type="button"
            class="h-[24px] px-2 border-0 rounded-[6px] bg-hover text-ink-2 text-[11px] cursor-pointer hover:bg-active hover:text-ink"
            @click="exitSelectMode"
          >
            完成
          </button>
        </div>
      </div>

      <div
        ref="botScrollEl"
        class="xc-sidebar-scroll flex-1 min-h-0 px-2 pb-[10px]"
        :class="{ 'flex flex-col': showArchivedBots ? archivedBotGroups.length === 0 : bots.length === 0 }"
        @click.capture="onListClickCapture"
        @contextmenu="onListContextMenu"
        @scroll="onBotListScroll"
      >
        <template v-if="showArchivedBots">
          <Conversations
            v-if="archivedBotItems.length"
            :items="archivedBotItems"
            :active-key="selecting ? undefined : (store.activeId ?? undefined)"
            :label-render="chatLabelRender"
            :menu="selecting ? undefined : menuFor"
            :groupable="archivedBotGroupable"
            class="xc-convs xc-chat-convs xc-bot-convs"
            :class="{ 'is-selecting': selecting }"
            @active-change="onBotActiveChange"
          />

          <div v-else class="flex-1 flex flex-col items-center justify-center gap-2 py-10 px-[14px] text-center">
            <Icon icon="lucide:archive" :width="22" :height="22" class="text-ink-3 opacity-50" />
            <div class="text-[12.5px] text-ink-3">还没有归档的 Bot 会话</div>
          </div>
        </template>

        <template v-else>
          <Conversations
            v-if="bots.length > 0"
            :items="botItems"
            :active-key="selecting ? undefined : (store.activeId ?? undefined)"
            :label-render="chatLabelRender"
            :menu="selecting ? undefined : menuFor"
            :groupable="botGroupableConfig"
            class="xc-convs xc-chat-convs xc-bot-convs is-project-mode is-sticky-bots"
            :class="{ 'is-selecting': selecting }"
            @active-change="onBotActiveChange"
          />

          <div v-else class="flex-1 flex flex-col items-center justify-center gap-2 py-10 px-[14px] text-center">
            <Icon icon="lucide:bot" :width="22" :height="22" class="text-ink-3 opacity-50" />
            <div class="text-[12.5px] text-ink-3">还没有创建任何 Bot</div>
            <button
              class="border border-solid border-line bg-surface text-ink-2 text-[11.5px] rounded-[7px] px-[10px] py-[4px] cursor-pointer hover:text-ink hover:border-line-strong"
              @click="openBots()"
            >
              + 创建第一个 Bot
            </button>
          </div>
        </template>
      </div>
    </template>

    <!-- ==================== MODE 3: SPACE (协作空间) PANEL ==================== -->
    <template v-else>
      <div class="px-[10px] pt-[2px] pb-2 flex flex-col gap-[6px]">
        <button
          type="button"
          class="w-full h-[34px] flex items-center gap-2 px-[10px] rounded-[9px] border border-solid border-transparent bg-[color-mix(in_srgb,var(--ink)_4.5%,transparent)] text-ink text-[13px] fw-530 whitespace-nowrap cursor-pointer transition-all duration-140 ease-xc hover:bg-surface hover:border-line active:scale-[0.99]"
          @click="openSpaceDialog(null)"
        >
          <Icon icon="lucide:orbit" :width="14.5" :height="14.5" class="text-ink-2 flex-none" />
          <span>新建协作空间</span>
          <Icon icon="lucide:plus" :width="13" :height="13" class="ml-auto text-ink-3" />
        </button>
      </div>

      <div class="xc-conv-toolbar">
        <Tooltip :title="`搜索 (${isMac ? '⌘' : 'Ctrl'} K)`" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            aria-label="搜索"
            @click="commandMenuOpen = true"
          >
            <Icon icon="lucide:search" :width="15" :height="15" />
          </Button>
        </Tooltip>

        <Tooltip :title="refreshTooltip" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            aria-label="刷新列表"
            :disabled="refreshing"
            @click="onRefreshList"
          >
            <Icon
              icon="lucide:refresh-cw"
              :width="15"
              :height="15"
              :class="{ 'animate-xc-spin': refreshing }"
            />
          </Button>
        </Tooltip>

        <NotifBell />

        <Tooltip :title="showArchivedSpaces ? '返回协作空间' : '归档'" :mouse-enter-delay="0.3">
          <Button
            type="text"
            class="xc-conv-tb"
            :class="{ 'is-on': showArchivedSpaces }"
            :aria-label="showArchivedSpaces ? '返回协作空间' : '归档'"
            @click="showArchivedSpaces = !showArchivedSpaces"
          >
            <Icon icon="lucide:archive" :width="15" :height="15" />
            <span v-if="archivedSpaceBadgeCount" class="xc-conv-badge is-soft">{{ archivedSpaceBadgeCount }}</span>
          </Button>
        </Tooltip>
      </div>

      <div
        ref="spaceScrollEl"
        class="xc-sidebar-scroll flex-1 min-h-0 px-2 pb-[10px]"
        :class="{ 'flex flex-col': visibleSpaces.length === 0 }"
        @scroll="onSpaceListScroll"
      >
        <div class="xc-sec" :class="{ 'flex flex-col flex-1': visibleSpaces.length === 0 }">
        <div v-if="showArchivedSpaces && visibleSpaces.length > 0" class="xc-sec-head is-static">
          <Icon icon="lucide:archive" :width="11" :height="11" class="xc-sec-ic" />
          <span class="xc-sec-title">{{ ARCHIVE_GROUP }}</span>
        </div>
        <div v-if="visibleSpaces.length > 0" class="flex flex-col gap-1.5">
          <div v-for="sp in visibleSpaces" :key="sp.id" class="flex flex-col gap-[2px]">
            <!-- Space Group Header: Stacked Bot Avatars + Name (full row toggles collapse) -->
            <div
              role="button"
              tabindex="0"
              class="xc-space-head group/sp min-h-[36px] px-2 py-1.5 rounded-[9px] flex items-center gap-2 cursor-pointer select-none transition-colors duration-140"
              :class="[
                store.activeSpaceId === sp.id || openSpaceMenuId === sp.id
                  ? 'bg-hover/90 text-ink'
                  : 'bg-transparent text-ink-2 hover:bg-hover hover:text-ink',
                { 'is-active': store.activeSpaceId === sp.id || openSpaceMenuId === sp.id },
              ]"
              :aria-expanded="isSpaceExpanded(sp.id)"
              @click="toggleSpaceRow(sp.id)"
              @keydown.enter.prevent="toggleSpaceRow(sp.id)"
            >
              <SpaceAvatarStack :avatars="spaceStackAvatars(sp)" :size="30" />

              <div
                class="flex-1 min-w-0 flex flex-col"
                :class="
                  openSpaceMenuId === sp.id
                    ? '!pr-[44px]'
                    : 'group-hover/sp:pr-[44px] group-focus-within/sp:pr-[44px]'
                "
              >
                <span
                  class="truncate text-[12.5px] fw-600 leading-[1.3]"
                  :class="store.activeSpaceId === sp.id ? 'text-ink' : ''"
                >
                  {{ sp.name }}
                </span>
                <span
                  v-if="sp.cwd"
                  class="truncate text-[10px] font-mono text-ink-3 leading-[1.25] mt-[1px]"
                  :title="`工作目录：${sp.cwd}`"
                >
                  {{ shortDir(sp.cwd) }}
                </span>
              </div>

              <!-- Compact Pin & Status Indicator (fades out on hover / open menu; never uses display:none) -->
              <div
                v-if="sp.pinned || spaceHasStatusDot(sp)"
                class="flex-none flex items-center gap-1 pointer-events-none transition-opacity duration-140 group-hover/sp:opacity-0 group-focus-within/sp:opacity-0"
                :class="{ 'opacity-0': openSpaceMenuId === sp.id }"
              >
                <PushpinFilled v-if="sp.pinned" class="text-[10px] text-ink-3 flex-none" />
                <span
                  v-if="(sp.pending ?? 0) > 0"
                  class="w-[7px] h-[7px] rounded-full bg-warn animate-xc-pulse flex-none"
                  title="有成员等待确认"
                />
                <span
                  v-else-if="sp.status === 'running'"
                  class="w-[7px] h-[7px] rounded-full bg-ok animate-xc-pulse flex-none"
                  title="协作进行中"
                />
                <span
                  v-else-if="spaceOutcomeOf(sp) === 'unseen'"
                  class="w-[7px] h-[7px] rounded-full bg-ok flex-none"
                  title="有新回复"
                />
              </div>

              <span class="w-[14px] h-[14px] inline-grid place-items-center text-ink-3 flex-none">
                <Icon
                  icon="lucide:chevron-down"
                  :width="11"
                  :height="11"
                  class="xc-chevron"
                  :class="{ 'is-open': isSpaceExpanded(sp.id) }"
                />
              </span>

              <!-- Hover Actions: always mounted in layout so Tooltip & Dropdown anchors never collapse to (0,0) -->
              <div
                class="absolute right-[26px] top-1/2 -translate-y-1/2 flex items-center gap-[1px] transition-opacity duration-140"
                :class="
                  openSpaceMenuId === sp.id
                    ? 'opacity-100 pointer-events-auto'
                    : 'opacity-0 pointer-events-none group-hover/sp:opacity-100 group-hover/sp:pointer-events-auto group-focus-within/sp:opacity-100 group-focus-within/sp:pointer-events-auto'
                "
              >
                <Tooltip title="新建会话" :mouse-enter-delay="0.3">
                  <button
                    type="button"
                    class="w-5 h-5 rounded-[5px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-active hover:text-ink"
                    aria-label="新建会话"
                    @click.stop="onNewSpaceSession(sp)"
                  >
                    <Icon icon="lucide:plus" :width="13" :height="13" />
                  </button>
                </Tooltip>
                <Dropdown
                  :menu="spaceMenus[sp.id]"
                  :trigger="['click']"
                  placement="bottomRight"
                  destroy-on-hidden
                  @open-change="(open: boolean) => onSpaceMenuOpenChange(sp.id, open)"
                >
                  <button
                    type="button"
                    class="w-5 h-5 rounded-[5px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-active hover:text-ink"
                    :class="{ 'bg-active text-ink': openSpaceMenuId === sp.id }"
                    aria-label="空间操作"
                    @click.stop
                  >
                    <Icon icon="lucide:ellipsis" :width="13" :height="13" />
                  </button>
                </Dropdown>
              </div>
            </div>

            <!-- Space Sessions List -->
            <div class="xc-collapse" :class="{ 'is-open': isSpaceExpanded(sp.id) }">
              <div class="xc-collapse-inner pt-[2px] pb-[2px] flex flex-col gap-[1px]">
                <template v-if="showArchivedSpaces">
                  <template v-if="archivedViewSessions(sp).length > 0">
                    <SpaceSessionRowItem
                      v-for="s in visibleArchivedViewSessions(sp)"
                      :key="s.id"
                      :sp="sp"
                      :session="s"
                    />
                    <button
                      v-if="archivedViewSessions(sp).length > GROUP_PREVIEW_LIMIT"
                      type="button"
                      class="xc-group-more-btn"
                      @click.stop="toggleSpaceShowAll(sp.id)"
                    >
                      {{
                        isSpaceShowAll(sp.id)
                          ? "收起"
                          : `展开全部 (还有 ${archivedViewSessions(sp).length - GROUP_PREVIEW_LIMIT} 条)`
                      }}
                    </button>
                  </template>
                  <div v-else class="xc-sec-empty">这个空间没有归档的会话</div>
                </template>

                <template v-else>
                  <template v-if="activeSpaceSessions(sp).length > 0">
                    <SpaceSessionRowItem
                      v-for="s in visibleActiveSpaceSessions(sp)"
                      :key="s.id"
                      :sp="sp"
                      :session="s"
                    />
                    <button
                      v-if="activeSpaceSessions(sp).length > GROUP_PREVIEW_LIMIT"
                      type="button"
                      class="xc-group-more-btn"
                      @click.stop="toggleSpaceShowAll(sp.id)"
                    >
                      {{
                        isSpaceShowAll(sp.id)
                          ? "收起"
                          : `展开全部 (还有 ${activeSpaceSessions(sp).length - GROUP_PREVIEW_LIMIT} 条)`
                      }}
                    </button>
                  </template>
                </template>
              </div>
            </div>
          </div>
        </div>

        <div v-else class="flex-1 flex flex-col items-center justify-center gap-2 py-10 px-[14px] text-center">
          <Icon icon="lucide:orbit" :width="22" :height="22" class="text-ink-3 opacity-50" />
          <div class="text-[12.5px] text-ink-3">
            {{ showArchivedSpaces ? "还没有归档的协作空间或会话" : "还没有协作空间" }}
          </div>
          <button
            v-if="!showArchivedSpaces"
            class="border border-solid border-line bg-surface text-ink-2 text-[11.5px] rounded-[7px] px-[10px] py-[4px] cursor-pointer hover:text-ink hover:border-line-strong"
            @click="openSpaceDialog(null)"
          >
            + 创建协作空间
          </button>
        </div>
        </div>

      </div>
    </template>

    <div class="flex-none px-[10px] pt-2 pb-[10px] border-0 border-t border-solid border-line flex flex-col gap-[6px]">
      <div
        v-if="activeRemote"
        role="status"
        aria-live="polite"
        class="rounded-[9px] border border-solid px-[9px] py-[6px] flex items-center gap-2 min-w-0"
        :class="remoteBannerState.box"
      >
        <span class="w-[6px] h-[6px] rounded-full flex-none" :class="remoteBannerState.dot" />
        <div class="min-w-0 flex-1 leading-tight">
          <div class="text-[11.5px] font-medium text-ink truncate">远程 · {{ activeRemote.deviceName }}</div>
          <div class="text-[10px] text-ink-3 truncate">{{ remoteBannerState.label }}</div>
        </div>
        <div class="flex items-center gap-1 flex-none">
          <button
            v-if="remoteState.connStatus === 'error'"
            type="button"
            class="px-1.5 h-[22px] rounded-[6px] border border-solid border-line bg-surface text-ink text-[10.5px] cursor-pointer hover:bg-hover"
            @click="reconnectCurrentRemote"
          >
            重连
          </button>
          <button
            v-if="canReturnLocal"
            type="button"
            class="px-1.5 h-[22px] rounded-[6px] border border-solid border-line bg-surface text-ink-2 hover:text-ink text-[10.5px] cursor-pointer hover:bg-hover"
            @click="returnToLocalHost"
          >
            本机
          </button>
        </div>
      </div>

      <button
        v-if="needsNode"
        class="flex items-center gap-2 border border-solid border-[color-mix(in_srgb,var(--err)_30%,transparent)] bg-err-soft text-err rounded-[9px] px-[9px] py-[6px] text-[12px] cursor-pointer text-left"
        @click="store.settingsOpen = true"
      >
        <span class="w-[6px] h-[6px] rounded-full flex-none bg-err" />
        <span>未检测到 Node.js</span>
      </button>
      <div class="flex items-center gap-[5px]">
        <Dropdown :menu="avatarMenu" :trigger="['click']" placement="topLeft" root-class="xc-avatar-dropdown">
          <button
            class="group/avatar relative w-7 h-7 p-0 rounded-full border border-solid border-line-strong bg-surface text-ink-2 grid place-items-center overflow-hidden cursor-pointer flex-none shadow-card transition-colors duration-140 ease-xc hover:border-ink-solid"
            aria-label="用户头像"
          >
            <img v-if="store.userAvatar" :src="store.userAvatar" alt="用户头像" class="w-full h-full object-cover block" />
            <!-- Lucide User -->
            <svg
              v-else
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              class="w-[14px] h-[14px]"
            >
              <path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2" />
              <circle cx="12" cy="7" r="4" />
            </svg>
            <span
              class="absolute inset-0 grid place-items-center bg-[rgba(15,23,42,0.56)] text-white opacity-0 transition-opacity duration-140 group-hover/avatar:opacity-100"
              aria-hidden="true"
            >
              <!-- Lucide Camera -->
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="w-3 h-3">
                <path d="M14.5 4h-5L7 7H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2h-3l-2.5-3z" />
                <circle cx="12" cy="13" r="3" />
              </svg>
            </span>
          </button>
        </Dropdown>
        <input id="avatar-file-input" type="file" accept="image/*" hidden @change="onAvatarPick" />

        <span class="flex-1" />

        <RemoteHostSwitcher />

        <Tooltip
          :title="
            !remoteState.activeHostId && (store.remoteStatus?.pendingPairs?.length ?? 0) > 0
              ? `设置 · 有 ${store.remoteStatus?.pendingPairs?.length} 个待确认配对`
              : `设置 (${isMac ? '⌘' : 'Ctrl'} ,)`
          "
          :mouse-enter-delay="0.35"
        >
          <button
            class="relative inline-grid place-items-center w-7 h-7 rounded-[8px] border border-solid border-transparent bg-transparent text-ink-3 cursor-pointer transition-all duration-140 ease-xc hover:bg-hover hover:border-line hover:text-ink active:scale-[0.94] p-0"
            aria-label="设置"
            @click="store.settingsOpen = true"
          >
            <!-- Lucide Settings -->
            <svg
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.85"
              stroke-linecap="round"
              stroke-linejoin="round"
              class="w-[15px] h-[15px] block"
            >
              <circle cx="12" cy="12" r="3" />
              <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
            </svg>
            <span
              v-if="!remoteState.activeHostId && (store.remoteStatus?.pendingPairs?.length ?? 0) > 0"
              class="absolute top-[3px] right-[3px] w-[7px] h-[7px] rounded-full bg-warn ring-[1.5px] ring-[var(--bg-sidebar)]"
              aria-hidden="true"
            />
          </button>
        </Tooltip>

        <Tooltip :title="isDark ? '切换到浅色模式' : '切换到深色模式'" :mouse-enter-delay="0.35">
          <button
            class="inline-grid place-items-center w-7 h-7 rounded-[8px] border border-solid border-transparent bg-transparent text-ink-3 cursor-pointer transition-all duration-140 ease-xc hover:bg-hover hover:border-line hover:text-ink active:scale-[0.94] p-0"
            aria-label="切换主题"
            @click="toggleTheme"
          >
            <!-- Lucide Sun (shown in dark mode) -->
            <svg
              v-if="isDark"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.85"
              stroke-linecap="round"
              stroke-linejoin="round"
              class="w-[15px] h-[15px] block"
            >
              <circle cx="12" cy="12" r="4" />
              <path d="M12 2v2" />
              <path d="M12 20v2" />
              <path d="m4.93 4.93 1.41 1.41" />
              <path d="m17.66 17.66 1.41 1.41" />
              <path d="M2 12h2" />
              <path d="M20 12h2" />
              <path d="m6.34 17.66-1.41 1.41" />
              <path d="m19.07 4.93-1.41 1.41" />
            </svg>
            <!-- Lucide Moon (shown in light mode) -->
            <svg
              v-else
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.85"
              stroke-linecap="round"
              stroke-linejoin="round"
              class="w-[15px] h-[15px] block"
            >
              <path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z" />
            </svg>
          </button>
        </Tooltip>
      </div>
    </div>

    <Modal
      :open="Boolean(renaming)"
      title="重命名对话"
      :width="380"
      centered
      ok-text="保存"
      cancel-text="取消"
      @ok="confirmRename"
      @cancel="renaming = null"
    >
      <Input ref="renameInput" v-model:value="newTitle" :maxlength="120" @press-enter="confirmRename" />
    </Modal>
    <Modal
      :open="Boolean(toDelete)"
      title="删除这个对话？"
      :width="400"
      centered
      ok-text="删除"
      ok-type="primary"
      :ok-button-props="{ danger: true }"
      cancel-text="取消"
      :confirm-loading="deleteBusy"
      @ok="confirmDelete"
      @cancel="toDelete = null"
    >
      <div class="flex flex-col gap-3 pt-1">
        <p class="text-[12.5px] text-ink-2 leading-[1.55] m-0">
          「{{ toDelete?.title }}」的记录会从本机删除，无法恢复。agent 那边的会话不受影响。
        </p>
        <div
          v-if="toDelete?.worktree"
          class="rounded-[10px] bg-surface-2 border border-solid border-line px-3 py-2.5 flex flex-col gap-2"
        >
          <Checkbox v-model:checked="deleteWithWorktree">
            <span class="text-[12.5px] text-ink">同时删除关联的 Worktree 目录</span>
          </Checkbox>
          <div v-if="deleteWithWorktree" class="pl-6 flex flex-col gap-1.5">
            <Checkbox v-if="toDelete.worktreeBranch" v-model:checked="deleteWithBranch">
              <span class="text-[12px] text-ink-2">
                同时删除分支 <code class="font-mono text-ink">{{ toDelete.worktreeBranch }}</code>
              </span>
            </Checkbox>
            <div class="flex items-start gap-1.5">
              <span class="font-mono text-[11px] text-ink-3 break-all leading-[1.45] flex-1">
                {{ toDelete.cwd }}
              </span>
              <Tooltip title="复制目录路径" :mouse-enter-delay="0.3">
                <button
                  type="button"
                  class="inline-grid place-items-center w-5 h-5 border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors duration-120 hover:bg-hover hover:text-ink"
                  aria-label="复制目录路径"
                  @click="copyPath(toDelete.cwd)"
                >
                  <CopyOutlined class="text-[11px]" />
                </button>
              </Tooltip>
            </div>
            <div class="text-[11px] text-ink-3 leading-[1.4]">
              若该目录存在未提交的代码改动，删除后将无法恢复。
            </div>
          </div>
        </div>
      </div>
    </Modal>
    <Modal
      :open="batchArchiveOpen"
      :title="archiveViewOn ? `取消归档选中的 ${selectedCount} 个对话？` : `归档选中的 ${selectedCount} 个对话？`"
      :width="380"
      centered
      :ok-text="archiveViewOn ? '取消归档' : '归档'"
      cancel-text="取消"
      :confirm-loading="batchBusy"
      @ok="confirmBatchArchive"
      @cancel="batchArchiveOpen = false"
    >
      <div class="flex flex-col gap-2">
        <p class="text-ink-2 m-0">
          {{ archiveViewOn ? '这些对话会恢复到主对话列表。' : '归档后会从主对话列表隐藏，可随时在「已归档」中恢复。' }}
        </p>
        <ul v-if="selectedMetasPreview.length" class="m-0 pl-4 text-[12px] text-ink-3 flex flex-col gap-[3px]">
          <li v-for="m in selectedMetasPreview" :key="m.id" class="truncate">{{ m.title || '新对话' }}</li>
          <li v-if="selectedCount > selectedMetasPreview.length" class="list-none -ml-4 text-ink-3">等共 {{ selectedCount }} 个对话</li>
        </ul>
      </div>
    </Modal>
    <Modal
      :open="batchDeleteOpen"
      :title="`删除选中的 ${selectedCount} 个对话？`"
      :width="400"
      centered
      ok-text="删除"
      ok-type="primary"
      :ok-button-props="{ danger: true }"
      cancel-text="取消"
      :confirm-loading="batchBusy"
      @ok="confirmBatchDelete"
      @cancel="batchDeleteOpen = false"
    >
      <div class="flex flex-col gap-3 pt-1">
        <p class="text-[12.5px] text-ink-2 leading-[1.55] m-0">
          这些对话的记录会从本机永久删除，无法恢复。agent 那边的会话不受影响。
        </p>
        <ul v-if="selectedMetasPreview.length" class="m-0 pl-4 text-[12px] text-ink-3 flex flex-col gap-[3px]">
          <li v-for="m in selectedMetasPreview" :key="m.id" class="truncate">{{ m.title || '新对话' }}</li>
          <li v-if="selectedCount > selectedMetasPreview.length" class="list-none -ml-4 text-ink-3">等共 {{ selectedCount }} 个对话</li>
        </ul>
        <div
          v-if="selectedWorktreeCount > 0"
          class="rounded-[10px] bg-surface-2 border border-solid border-line px-3 py-2.5 flex flex-col gap-1.5"
        >
          <Checkbox v-model:checked="batchDeleteWithWorktree">
            <span class="text-[12.5px] text-ink">同时删除关联的 {{ selectedWorktreeCount }} 个 Worktree 目录</span>
          </Checkbox>
          <Checkbox v-if="batchDeleteWithWorktree" v-model:checked="batchDeleteWithBranch" class="pl-6">
            <span class="text-[12px] text-ink-2">同时删除关联分支</span>
          </Checkbox>
        </div>
      </div>
    </Modal>

    <Modal
      :open="Boolean(spaceToDelete)"
      title="删除这个协作空间？"
      :width="380"
      centered
      ok-text="删除"
      cancel-text="取消"
      :ok-button-props="{ danger: true }"
      @ok="confirmDeleteSpaceItem"
      @cancel="spaceToDelete = null"
    >
      <p class="m-0 text-[13px] text-ink-2">
        将删除「{{ spaceToDelete?.name }}」的全部会话、聊天记录、空间资料目录（SOUL.md / MEMORY.md / ROSTER.md）以及各会话独立工作区中的全部文件，各个 Bot 本身不受影响。
      </p>
      <p v-if="spaceToDelete?.cwd" class="m-0 mt-2 text-[12px] text-ink-3">
        已绑定的工作目录 <code class="font-mono text-ink-2">{{ spaceToDelete.cwd }}</code> 不会被删除。
      </p>
    </Modal>

    <Modal
      :open="Boolean(spaceSessionToRename)"
      title="重命名会话"
      :width="380"
      centered
      ok-text="保存"
      cancel-text="取消"
      @ok="confirmRenameSpaceSession"
      @cancel="spaceSessionToRename = null"
    >
      <Input ref="sessionRenameInput" v-model:value="sessionRenameDraft" :maxlength="80" @press-enter="confirmRenameSpaceSession" />
    </Modal>

    <Modal
      :open="Boolean(spaceSessionToArchive)"
      title="归档这个会话？"
      :width="380"
      centered
      ok-text="归档"
      cancel-text="取消"
      @ok="confirmArchiveSpaceSession"
      @cancel="spaceSessionToArchive = null"
    >
      <p class="m-0 text-[13px] text-ink-2">
        归档后「{{ spaceSessionToArchive?.name }}」将从活跃列表隐藏，可随时在「已归档」中查看或恢复。
      </p>
    </Modal>

    <Modal
      :open="Boolean(spaceSessionToDelete)"
      title="删除这个会话？"
      :width="380"
      centered
      ok-text="删除"
      cancel-text="取消"
      :ok-button-props="{ danger: true }"
      @ok="confirmDeleteSpaceSession"
      @cancel="spaceSessionToDelete = null"
    >
      <p class="m-0 text-[13px] text-ink-2">
        将删除会话「{{ spaceSessionToDelete?.name }}」及其聊天记录、会话任务板（BOARD.md）、会话记忆（MEMORY.md）与会话独立工作区中的文件，空间成员与空间总记忆不受影响。
      </p>
    </Modal>

    <Teleport to="body">
      <div
        v-if="convCtx.open && convCtx.meta"
        class="fixed z-[2100] min-w-[146px] p-[5px] rounded-[11px] bg-modal border border-solid border-line-strong shadow-pop flex flex-col gap-[2px] select-none"
        :style="{ left: `${convCtx.x}px`, top: `${convCtx.y}px` }"
        @pointerdown.stop
        @contextmenu.prevent
      >
        <button
          v-if="!isArchived(convCtx.meta.id)"
          class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
          @click="onConvCtxAction('pin')"
        >
          <PushpinFilled v-if="convCtx.meta.pinned" class="text-[13px] text-ink-3" />
          <PushpinOutlined v-else class="text-[13px] text-ink-3" />
          <span>{{ convCtx.meta.pinned ? '取消置顶' : '置顶' }}</span>
        </button>
        <button
          class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
          @click="onConvCtxAction('rename')"
        >
          <EditOutlined class="text-[13px] text-ink-3" />
          <span>重命名</span>
        </button>
        <button
          class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
          @click="onConvCtxAction('archive')"
        >
          <Icon v-if="isArchived(convCtx.meta.id)" icon="lucide:archive-arrow-up" :width="13" :height="13" class="text-ink-3" />
          <Icon v-else icon="lucide:archive-arrow-down" :width="13" :height="13" class="text-ink-3" />
          <span>{{ isArchived(convCtx.meta.id) ? '取消归档' : '归档' }}</span>
        </button>
        <button
          class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
          @click="onConvCtxAction('select')"
        >
          <Icon icon="lucide:square-check" :width="13" :height="13" class="text-ink-3" />
          <span>多选</span>
        </button>
        <div class="h-[1px] bg-line my-[3px] mx-[6px]" />
        <button
          class="w-full border-0 bg-transparent text-err text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-err-soft"
          @click="onConvCtxAction('delete')"
        >
          <DeleteOutlined class="text-[13px] text-err" />
          <span>删除对话</span>
        </button>
      </div>
    </Teleport>

    <Teleport to="body">
      <div
        v-if="ssMenu.open"
        class="ss-ctx-menu fixed z-[2100] min-w-[146px] p-[5px] rounded-[11px] bg-modal border border-solid border-line-strong shadow-pop flex flex-col gap-[2px] select-none"
        :style="{ left: `${ssMenu.x}px`, top: `${ssMenu.y}px` }"
        @pointerdown.stop
        @contextmenu.prevent
      >
        <button
          type="button"
          class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
          @click="onSpaceSessionMenuAction('rename')"
        >
          <EditOutlined class="text-[13px] text-ink-3" />
          <span>重命名</span>
        </button>
        <button
          type="button"
          class="w-full border-0 bg-transparent text-ink text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-hover"
          @click="onSpaceSessionMenuAction('archive')"
        >
          <Icon :icon="ssMenuTarget()?.s.archived ? 'lucide:archive-arrow-up' : 'lucide:archive'" :width="13" :height="13" class="text-ink-3" />
          <span>{{ ssMenuTarget()?.s.archived ? '恢复会话' : '归档会话' }}</span>
        </button>
        <div class="h-[1px] bg-line my-[3px] mx-[6px]" />
        <button
          type="button"
          class="w-full border-0 bg-transparent text-err text-[12.5px] text-left px-[10px] py-[6px] rounded-[7px] cursor-pointer inline-flex items-center gap-2 transition-colors duration-120 hover:bg-err-soft"
          @click="onSpaceSessionMenuAction('delete')"
        >
          <DeleteOutlined class="text-[13px] text-err" />
          <span>删除会话</span>
        </button>
      </div>
    </Teleport>

    <CommandMenu
      v-if="commandMenuMounted"
      v-model:open="commandMenuOpen"
      v-model:tab="commandTab"
      :items="commandMenuOpen ? commandItems : EMPTY_COMMAND_ITEMS"
      :tabs="COMMAND_TABS"
      :suggestions="commandMenuOpen ? commandSuggestions : EMPTY_COMMAND_SUGGESTIONS"
    />
  </aside>
</template>
