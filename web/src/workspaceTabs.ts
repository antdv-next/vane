import { reactive } from "vue";

export type WorkspacePanelTabKind =
  | "new"
  | "files"
  | "search"
  | "changes"
  | "bots"
  | "botPanel"
  | "terminal"
  | "file";

export type SingletonPanelTabKind = "files" | "search" | "changes" | "bots" | "botPanel";
export type WorkspaceNavMode = "chat" | "bot" | "space";

export interface WorkspacePanelTab {
  id: string;
  kind: WorkspacePanelTabKind;
  /** Set when kind === "file". */
  filePath?: string;
  /** Set when kind === "terminal". */
  termCwd?: string;
  termTitle?: string;
  termShell?: string;
  termExited?: boolean;
}

const STORAGE_KEY = "x-chat.workspacePanelTabs.v1";
const PERSISTABLE_KINDS = new Set<WorkspacePanelTabKind>(["new", "files", "search", "changes", "bots", "botPanel"]);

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

function makeFileTab(filePath: string): WorkspacePanelTab {
  return { id: nextTabId("file"), kind: "file", filePath };
}

interface StoredTabSnapshot {
  kinds: WorkspacePanelTabKind[];
  activeKind?: WorkspacePanelTabKind;
}

function isSingletonKind(k: WorkspacePanelTabKind): k is SingletonPanelTabKind {
  return k === "files" || k === "search" || k === "changes" || k === "bots" || k === "botPanel";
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
  patch: { title?: string; cwd?: string; shell?: string; exited?: boolean },
) {
  const tab = workspaceTabs.tabs.find((t) => t.id === id && t.kind === "terminal");
  if (!tab) return;
  if (patch.title !== undefined) tab.termTitle = patch.title;
  if (patch.cwd !== undefined) tab.termCwd = patch.cwd;
  if (patch.shell !== undefined) tab.termShell = patch.shell;
  if (patch.exited !== undefined) tab.termExited = patch.exited;
}

export function openFilePanelTab(
  filePath: string,
  opts?: { replaceTabId?: string; replacePreviewPath?: string | null },
): WorkspacePanelTab {
  const existing = workspaceTabs.tabs.find((t) => t.kind === "file" && t.filePath === filePath);
  if (existing) {
    removeBlankNewTab(opts?.replaceTabId);
    workspaceTabs.activeId = existing.id;
    persistTabs();
    return existing;
  }

  const created = makeFileTab(filePath);
  if (opts?.replacePreviewPath) {
    const previewIdx = workspaceTabs.tabs.findIndex(
      (t) => t.kind === "file" && t.filePath === opts.replacePreviewPath,
    );
    if (previewIdx >= 0) {
      workspaceTabs.tabs.splice(previewIdx, 1, created);
      removeBlankNewTab(opts?.replaceTabId);
      workspaceTabs.activeId = created.id;
      persistTabs();
      return created;
    }
  }

  const replaceIdx = opts?.replaceTabId
    ? workspaceTabs.tabs.findIndex((t) => t.id === opts.replaceTabId && t.kind === "new")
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

/**
 * Keeps `kind === "file"` panel tabs synchronized with `workspaceEditor.tabs` when
 * docked mode is active (handles open, preview replacement, rename, delete, cwd change).
 */
export function syncFileTabsWithEditor(
  editorPaths: string[],
  activeEditorPath: string | null,
  opts?: { activateActive?: boolean; replaceActiveNewTab?: boolean },
) {
  const pathSet = new Set(editorPaths);
  const activeBefore = getActivePanelTab();
  const replaceNewId =
    opts?.replaceActiveNewTab && activeBefore?.kind === "new" ? activeBefore.id : undefined;

  // Remove file tabs whose backing editor tab is gone
  const activeWasRemovedFile =
    activeBefore?.kind === "file" && (!activeBefore.filePath || !pathSet.has(activeBefore.filePath));
  const prevIdx = workspaceTabs.tabs.findIndex((t) => t.id === workspaceTabs.activeId);

  // If exactly one old file tab disappeared and one new editor path appeared (preview replacement or rename),
  // swap it in-place so the tab stays at the same position in the tab strip.
  const existingFilePaths = new Set(
    workspaceTabs.tabs.filter((t) => t.kind === "file" && t.filePath).map((t) => t.filePath!),
  );
  const removedPaths = [...existingFilePaths].filter((p) => !pathSet.has(p));
  const addedPaths = editorPaths.filter((p) => !existingFilePaths.has(p));

  if (removedPaths.length === 1 && addedPaths.length === 1) {
    const swapIdx = workspaceTabs.tabs.findIndex(
      (t) => t.kind === "file" && t.filePath === removedPaths[0],
    );
    if (swapIdx >= 0) {
      workspaceTabs.tabs[swapIdx].filePath = addedPaths[0];
      if (opts?.activateActive && activeEditorPath === addedPaths[0]) {
        removeBlankNewTab(replaceNewId);
        workspaceTabs.activeId = workspaceTabs.tabs[swapIdx].id;
      }
      ensureNonEmpty();
      persistTabs();
      return;
    }
  }

  workspaceTabs.tabs = workspaceTabs.tabs.filter(
    (t) => t.kind !== "file" || (t.filePath !== undefined && pathSet.has(t.filePath)),
  );

  // Append any newly opened editor paths not yet present as panel tabs
  let usedReplaceNew = false;
  for (const p of addedPaths) {
    const created = makeFileTab(p);
    if (!usedReplaceNew && replaceNewId) {
      const idx = workspaceTabs.tabs.findIndex((t) => t.id === replaceNewId && t.kind === "new");
      if (idx >= 0) {
        workspaceTabs.tabs.splice(idx, 1, created);
        usedReplaceNew = true;
        continue;
      }
    }
    workspaceTabs.tabs.push(created);
  }

  if (opts?.activateActive && activeEditorPath) {
    const target = workspaceTabs.tabs.find((t) => t.kind === "file" && t.filePath === activeEditorPath);
    if (target) {
      if (!usedReplaceNew && replaceNewId) {
        removeBlankNewTab(replaceNewId);
      }
      workspaceTabs.activeId = target.id;
    }
  } else if (activeWasRemovedFile) {
    const next = workspaceTabs.tabs[Math.min(prevIdx, workspaceTabs.tabs.length - 1)] ?? null;
    workspaceTabs.activeId = next?.id ?? "";
  }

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
      else if (k === "files" || k === "search" || k === "changes" || k === "bots" || k === "botPanel") {
        workspaceTabs.tabs.push(makeSingletonTab(k));
      }
    }
    workspaceTabs.activeId = workspaceTabs.tabs[0]?.id ?? "";
  }
  ensureNonEmpty();
}
