import { reactive } from "vue";

export type WorkspacePanelTabKind =
  | "new"
  | "overview"
  | "files"
  | "search"
  | "changes"
  | "notifications"
  | "btw"
  | "trajectory"
  | "bots"
  | "botPanel"
  | "terminal";

export type SingletonPanelTabKind =
  | "overview"
  | "files"
  | "search"
  | "changes"
  | "notifications"
  | "btw"
  | "trajectory"
  | "bots"
  | "botPanel";
export type WorkspaceNavMode = "chat" | "bot" | "space";

export interface WorkspacePanelTab {
  id: string;
  kind: WorkspacePanelTabKind;
  /** Set when kind === "terminal". */
  termId?: string;
  termCwd?: string;
  termTitle?: string;
  termShell?: string;
  termExited?: boolean;
}

const STORAGE_KEY = "x-chat.workspacePanelTabs.v1";
const PERSISTABLE_KINDS = new Set<WorkspacePanelTabKind>([
  "new",
  "overview",
  "files",
  "search",
  "notifications",
  "trajectory",
  "bots",
  "botPanel",
]);

let seq = 0;
function nextTabId(prefix: string): string {
  seq += 1;
  return `${prefix}-${seq}`;
}

export function folderLabelFor(cwd: string, fallback = "终端"): string {
  const clean = (cwd || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
  if (!clean) return fallback;
  const parts = clean.split("/").filter(Boolean);
  return parts[parts.length - 1] || clean;
}

function makeNewTab(): WorkspacePanelTab {
  return { id: nextTabId("new"), kind: "new" };
}

function makeSingletonTab(kind: SingletonPanelTabKind): WorkspacePanelTab {
  return { id: `singleton:${kind}`, kind };
}

interface StoredTabSnapshot {
  kinds: WorkspacePanelTabKind[];
  activeKind?: WorkspacePanelTabKind;
}

function isSingletonKind(k: WorkspacePanelTabKind): k is SingletonPanelTabKind {
  return (
    k === "overview" ||
    k === "files" ||
    k === "search" ||
    k === "changes" ||
    k === "notifications" ||
    k === "btw" ||
    k === "trajectory" ||
    k === "bots" ||
    k === "botPanel"
  );
}

function loadInitialTabs(): { tabs: WorkspacePanelTab[]; activeId: string } {
  if (typeof localStorage !== "undefined") {
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      if (raw) {
        const parsed = JSON.parse(raw) as Partial<StoredTabSnapshot>;
        if (Array.isArray(parsed.kinds) && parsed.kinds.length > 0) {
          const seenSingletons = new Set<string>();
          const restored: WorkspacePanelTab[] = [];
          for (const k of parsed.kinds) {
            if (!PERSISTABLE_KINDS.has(k)) continue;
            if (k === "new") {
              if (!restored.some((t) => t.kind === "new")) {
                restored.push(makeNewTab());
              }
            } else if (isSingletonKind(k)) {
              if (seenSingletons.has(k)) continue;
              seenSingletons.add(k);
              restored.push(makeSingletonTab(k));
            }
          }
          if (restored.length > 0) {
            const active =
              (parsed.activeKind && restored.find((t) => t.kind === parsed.activeKind)) || restored[0];
            return { tabs: restored, activeId: active.id };
          }
        }
      }
    } catch {
      /* ignore corrupt storage */
    }
  }
  const initial = makeNewTab();
  return { tabs: [initial], activeId: initial.id };
}

function persistTabs() {
  if (typeof localStorage === "undefined") return;
  try {
    const kinds: WorkspacePanelTabKind[] = [];
    for (const t of workspaceTabs.tabs) {
      if (PERSISTABLE_KINDS.has(t.kind)) {
        kinds.push(t.kind);
      }
    }
    const active = workspaceTabs.tabs.find((t) => t.id === workspaceTabs.activeId);
    const activeKind = active && PERSISTABLE_KINDS.has(active.kind) ? active.kind : kinds[0];
    const payload: StoredTabSnapshot = {
      kinds: kinds.length > 0 ? kinds : ["new"],
      activeKind: activeKind ?? "new",
    };
    localStorage.setItem(STORAGE_KEY, JSON.stringify(payload));
  } catch {
    /* ignore storage quota errors */
  }
}

const initial = loadInitialTabs();

export const workspaceTabs = reactive({
  tabs: initial.tabs as WorkspacePanelTab[],
  activeId: initial.activeId as string,
  /** Incremented whenever a new tab should receive focus on its search input. */
  newTabFocusSeq: 0,
});

function ensureNonEmpty() {
  if (workspaceTabs.tabs.length === 0) {
    const fresh = makeNewTab();
    workspaceTabs.tabs.push(fresh);
    workspaceTabs.activeId = fresh.id;
    workspaceTabs.newTabFocusSeq += 1;
    return;
  }
  if (!workspaceTabs.tabs.some((t) => t.id === workspaceTabs.activeId)) {
    workspaceTabs.activeId = workspaceTabs.tabs[0].id;
  }
}

function removeBlankNewTab(tabId?: string) {
  if (!tabId || workspaceTabs.tabs.length <= 1) return;
  const idx = workspaceTabs.tabs.findIndex((t) => t.id === tabId && t.kind === "new");
  if (idx >= 0) {
    workspaceTabs.tabs.splice(idx, 1);
  }
}

export function getActivePanelTab(): WorkspacePanelTab | null {
  return workspaceTabs.tabs.find((t) => t.id === workspaceTabs.activeId) ?? null;
}

export function isTabVisibleInMode(tab: WorkspacePanelTab, mode: WorkspaceNavMode): boolean {
  if (tab.kind === "bots" && mode !== "space") return false;
  if (tab.kind === "botPanel" && mode !== "bot") return false;
  if (tab.kind === "btw" && mode !== "chat") return false;
  if (tab.kind === "trajectory" && mode === "space") return false;
  if (tab.kind === "changes" && mode === "space") return false;
  return true;
}

export function getVisiblePanelTabs(mode: WorkspaceNavMode): WorkspacePanelTab[] {
  return workspaceTabs.tabs.filter((t) => isTabVisibleInMode(t, mode));
}

/**
 * Guarantees the right-side workspace panel always has at least one visible tab
 * and a visible active tab for the given navigation mode — even when persisted
 * or remaining tabs belong to another mode (e.g. `botPanel` or `bots`).
 */
export function ensureVisibleTabForMode(
  mode: WorkspaceNavMode,
  opts?: { preferBotPanel?: boolean },
): WorkspacePanelTab {
  const cur = getActivePanelTab();
  if (mode === "bot" && opts?.preferBotPanel) {
    if (!cur || !isTabVisibleInMode(cur, mode) || cur.kind === "new") {
      return openSingletonTab("botPanel", cur?.kind === "new" ? cur.id : undefined);
    }
  }
  const visible = getVisiblePanelTabs(mode);
  if (visible.length === 0) {
    return mode === "bot" && opts?.preferBotPanel ? openSingletonTab("botPanel") : openNewTab();
  }
  if (!cur || !isTabVisibleInMode(cur, mode)) {
    selectPanelTab(visible[0].id);
    return visible[0];
  }
  return cur;
}

export function selectPanelTab(id: string) {
  const found = workspaceTabs.tabs.find((t) => t.id === id);
  if (!found) return;
  workspaceTabs.activeId = found.id;
  if (found.kind === "new") {
    workspaceTabs.newTabFocusSeq += 1;
  }
  persistTabs();
}

export function openNewTab(): WorkspacePanelTab {
  const current = getActivePanelTab();
  if (current?.kind === "new") {
    workspaceTabs.newTabFocusSeq += 1;
    return current;
  }
  const tab = makeNewTab();
  workspaceTabs.tabs.push(tab);
  workspaceTabs.activeId = tab.id;
  workspaceTabs.newTabFocusSeq += 1;
  persistTabs();
  return tab;
}

export function openSingletonTab(kind: SingletonPanelTabKind, replaceTabId?: string): WorkspacePanelTab {
  const existing = workspaceTabs.tabs.find((t) => t.kind === kind);
  if (existing) {
    removeBlankNewTab(replaceTabId);
    workspaceTabs.activeId = existing.id;
    persistTabs();
    return existing;
  }
  const created = makeSingletonTab(kind);
  const replaceIdx = replaceTabId
    ? workspaceTabs.tabs.findIndex((t) => t.id === replaceTabId && t.kind === "new")
    : -1;
  if (replaceIdx >= 0) {
    workspaceTabs.tabs.splice(replaceIdx, 1, created);
  } else {
    workspaceTabs.tabs.push(created);
  }
  workspaceTabs.activeId = created.id;
  persistTabs();
  return created;
}

/** Selects the Files module, replacing an active blank new tab in place. */
export function showFilesTab() {
  const cur = workspaceTabs.tabs.find((t) => t.id === workspaceTabs.activeId);
  openSingletonTab("files", cur?.kind === "new" ? cur.id : undefined);
}

export function openTerminalTab(cwd: string, replaceTabId?: string): WorkspacePanelTab {
  const created: WorkspacePanelTab = {
    id: nextTabId("term"),
    kind: "terminal",
    termCwd: cwd,
    termTitle: folderLabelFor(cwd, "终端"),
    termExited: false,
  };
  const replaceIdx = replaceTabId
    ? workspaceTabs.tabs.findIndex((t) => t.id === replaceTabId && t.kind === "new")
    : -1;
  if (replaceIdx >= 0) {
    workspaceTabs.tabs.splice(replaceIdx, 1, created);
  } else {
    workspaceTabs.tabs.push(created);
  }
  workspaceTabs.activeId = created.id;
  persistTabs();
  return created;
}

export function updateTerminalTabMeta(
  id: string,
  patch: { termId?: string; title?: string; cwd?: string; shell?: string; exited?: boolean },
) {
  const tab = workspaceTabs.tabs.find((t) => t.id === id && t.kind === "terminal");
  if (!tab) return;
  if (patch.termId !== undefined) tab.termId = patch.termId;
  if (patch.title !== undefined) tab.termTitle = patch.title;
  if (patch.cwd !== undefined) tab.termCwd = patch.cwd;
  if (patch.shell !== undefined) tab.termShell = patch.shell;
  if (patch.exited !== undefined) tab.termExited = patch.exited;
}

export function focusTerminalTabByTermId(termId: string): boolean {
  if (!termId) return false;
  const tab = workspaceTabs.tabs.find((t) => t.kind === "terminal" && t.termId === termId);
  if (!tab) return false;
  selectPanelTab(tab.id);
  return true;
}

export function closePanelTab(id: string): WorkspacePanelTab | null {
  const idx = workspaceTabs.tabs.findIndex((t) => t.id === id);
  if (idx < 0) return null;
  const [removed] = workspaceTabs.tabs.splice(idx, 1);
  if (workspaceTabs.activeId === id) {
    const next = workspaceTabs.tabs[idx] ?? workspaceTabs.tabs[idx - 1] ?? null;
    workspaceTabs.activeId = next?.id ?? "";
  }
  ensureNonEmpty();
  persistTabs();
  return removed;
}

export function closePanelTabs(ids: string[]) {
  const set = new Set(ids);
  if (!set.size) return;
  const activeWasRemoved = set.has(workspaceTabs.activeId);
  const prevIdx = workspaceTabs.tabs.findIndex((t) => t.id === workspaceTabs.activeId);
  workspaceTabs.tabs = workspaceTabs.tabs.filter((t) => !set.has(t.id));
  if (activeWasRemoved) {
    const next = workspaceTabs.tabs[Math.min(prevIdx, workspaceTabs.tabs.length - 1)] ?? null;
    workspaceTabs.activeId = next?.id ?? "";
  }
  ensureNonEmpty();
  persistTabs();
}

export function closeAllPanelTabs() {
  workspaceTabs.tabs = [];
  workspaceTabs.activeId = "";
  ensureNonEmpty();
  persistTabs();
}

export function resetWorkspaceTabsForTest(initialKinds?: WorkspacePanelTabKind[]) {
  workspaceTabs.tabs = [];
  workspaceTabs.activeId = "";
  workspaceTabs.newTabFocusSeq = 0;
  if (initialKinds && initialKinds.length > 0) {
    for (const k of initialKinds) {
      if (k === "new") workspaceTabs.tabs.push(makeNewTab());
      else if (isSingletonKind(k)) {
        workspaceTabs.tabs.push(makeSingletonTab(k));
      }
    }
    workspaceTabs.activeId = workspaceTabs.tabs[0]?.id ?? "";
  }
  ensureNonEmpty();
}
