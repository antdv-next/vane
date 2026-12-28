import type { Dropdown } from "antdv-next";
import { reactive, shallowRef, watch } from "vue";
import { isRemoteActive, remoteState } from "./remote/hosts";
import { rename, select, store } from "./store";

export type ChatHeaderMenu = NonNullable<InstanceType<typeof Dropdown>["$props"]["menu"]>;

/** The active conversation's ⋮ menu, published by ChatView so it can live in the top tab bar. */
export const activeChatMenu = shallowRef<ChatHeaderMenu | null>(null);

export const tabRename = reactive({ id: null as string | null, draft: "" });

export function startTabRename(id: string, title: string) {
  tabRename.id = id;
  tabRename.draft = title;
}

export function cancelTabRename() {
  tabRename.id = null;
  tabRename.draft = "";
}

export async function commitTabRename() {
  const id = tabRename.id;
  if (!id) return;
  const draft = tabRename.draft.trim();
  tabRename.id = null;
  tabRename.draft = "";
  const meta = store.metas[id];
  if (!meta || !draft || draft === meta.title) return;
  await rename(id, draft);
}

const STORAGE_KEY = "x-chat.openChatTabs.v1";

function currentHostId(): string | null {
  return isRemoteActive() ? (remoteState.activeHostId ?? null) : null;
}

export function chatTabsStorageKey(hostId: string | null = currentHostId()): string {
  return hostId ? `${STORAGE_KEY}:${hostId}` : STORAGE_KEY;
}

function loadIds(key = chatTabsStorageKey()): string[] {
  try {
    const raw = JSON.parse(localStorage.getItem(key) || "[]");
    return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === "string") : [];
  } catch {
    return [];
  }
}

let loadedKey = chatTabsStorageKey();

export const chatTabs = reactive({
  ids: loadIds(loadedKey),
});

function syncHostScope() {
  const nextKey = chatTabsStorageKey();
  if (nextKey === loadedKey) return;
  loadedKey = nextKey;
  cancelTabRename();
  chatTabs.ids = loadIds(nextKey);
}

function persist() {
  try {
    localStorage.setItem(loadedKey, JSON.stringify(chatTabs.ids));
  } catch {
    // localStorage may be full or unavailable; tabs still work in memory.
  }
}

export function isTabbableId(id: string): boolean {
  const meta = store.metas[id];
  return Boolean(meta && !meta.ephemeral);
}

export function openChatTab(id: string) {
  syncHostScope();
  if (!isTabbableId(id)) return;
  if (!chatTabs.ids.includes(id)) {
    chatTabs.ids.push(id);
    persist();
  }
}

export function setChatTabs(ids: string[]) {
  syncHostScope();
  chatTabs.ids = Array.from(new Set(ids)).filter(isTabbableId);
  persist();
}

export function pruneChatTabs() {
  syncHostScope();
  const next = chatTabs.ids.filter(isTabbableId);
  if (next.length !== chatTabs.ids.length) {
    chatTabs.ids = next;
    persist();
  }
}

export function closeChatTab(id: string) {
  syncHostScope();
  const idx = chatTabs.ids.indexOf(id);
  if (idx < 0) return;
  const wasActive = store.activeId === id;
  chatTabs.ids.splice(idx, 1);
  if (tabRename.id === id) cancelTabRename();
  persist();
  if (wasActive) {
    const nextId = chatTabs.ids[idx] ?? chatTabs.ids[idx - 1] ?? null;
    void select(nextId);
  }
}

export function closeOtherChatTabs(id: string) {
  syncHostScope();
  if (!chatTabs.ids.includes(id)) return;
  const activeRemoved = store.activeId !== id;
  chatTabs.ids = [id];
  if (tabRename.id && tabRename.id !== id) cancelTabRename();
  persist();
  if (activeRemoved) void select(id);
}

export function closeChatTabsToRight(id: string) {
  syncHostScope();
  const idx = chatTabs.ids.indexOf(id);
  if (idx < 0) return;
  const removed = chatTabs.ids.slice(idx + 1);
  if (!removed.length) return;
  chatTabs.ids = chatTabs.ids.slice(0, idx + 1);
  if (tabRename.id && removed.includes(tabRename.id)) cancelTabRename();
  persist();
  if (store.activeId && removed.includes(store.activeId)) void select(id);
}

export function moveChatTab(fromId: string, toId: string) {
  syncHostScope();
  if (fromId === toId) return;
  const from = chatTabs.ids.indexOf(fromId);
  const to = chatTabs.ids.indexOf(toId);
  if (from < 0 || to < 0) return;
  const next = [...chatTabs.ids];
  const [moved] = next.splice(from, 1);
  next.splice(to, 0, moved);
  chatTabs.ids = next;
  persist();
}

export function activateChatTab(id: string) {
  syncHostScope();
  if (!chatTabs.ids.includes(id) || !isTabbableId(id)) return;
  void select(id);
}

export function resetChatTabsForTest() {
  loadedKey = chatTabsStorageKey();
  chatTabs.ids = loadIds(loadedKey);
  cancelTabRename();
  activeChatMenu.value = null;
}

let initialized = false;

/** Keeps open tabs in sync with global select(), host switching, and conversation deletion without touching store.ts. */
export function initChatTabsSync() {
  if (initialized) return;
  initialized = true;
  watch(
    () => [remoteState.activeHostId, remoteState.connStatus] as const,
    () => {
      syncHostScope();
    },
    { flush: "sync" },
  );
  watch(
    () => (store.activeId ? store.metas[store.activeId] : undefined),
    (meta) => {
      if (meta && !meta.ephemeral) openChatTab(meta.id);
    },
    { immediate: true },
  );
  watch(
    () => (store.ready ? Object.keys(store.metas).join("\0") : null),
    (keys) => {
      if (keys !== null) pruneChatTabs();
    },
  );
}
