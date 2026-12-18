import { computed, reactive, ref } from "vue";
import { api, inApp } from "./api";
import type { RichPreviewKind } from "./components/FilePreview.vue";
import type { EditorOpenRequest, WorkspaceFileInfo } from "./types";
import { showFilesTab } from "./workspaceTabs";

export type FileViewerMode = "docked" | "floating";

export const isDetachedEditorWindow =
  typeof window !== "undefined" && new URLSearchParams(window.location.search).get("window") === "editor";

const storedMode = typeof localStorage !== "undefined" ? localStorage.getItem("x-chat.fileViewerMode") : null;
export const editorDisplayMode = ref<FileViewerMode>(storedMode === "floating" ? "floating" : "docked");

/** In desktop floating mode, the main window delegates code viewing to a separate native OS window. */
export const useNativeEditorWindow = computed(
  () => inApp && !isDetachedEditorWindow && editorDisplayMode.value === "floating",
);

export function setEditorDisplayModeLocal(mode: FileViewerMode) {
  const next: FileViewerMode = mode === "floating" ? "floating" : "docked";
  if (editorDisplayMode.value === next) return;
  const prevNative = useNativeEditorWindow.value;
  editorDisplayMode.value = next;
  try {
    localStorage.setItem("x-chat.fileViewerMode", next);
  } catch {
    /* ignore quota errors */
  }
  const nowNative = useNativeEditorWindow.value;
  if (!prevNative && nowNative && workspaceEditor.open && workspaceEditor.cwd && workspaceEditor.activePath) {
    const cwd = workspaceEditor.cwd;
    const active = workspaceEditor.activePath;
    const openPaths = workspaceEditor.tabs.map((t) => ({ path: t.path, pin: !t.preview }));
    workspaceEditor.open = false;
    for (const item of openPaths) {
      if (item.path !== active) {
        void api.editorOpen({ cwd, path: item.path, pin: item.pin }).catch(() => {});
      }
    }
    workspaceEditor.remoteActivePath = active;
    void api.editorOpen({ cwd, path: active, pin: true }).catch(() => {});
    workspaceEditor.tabs = [];
    workspaceEditor.activePath = null;
  } else if (prevNative && !nowNative && workspaceEditor.remoteCount > 0) {
    const active = workspaceEditor.remoteActivePath;
    const cwd = workspaceEditor.cwd;
    void api.editorClose().catch(() => {});
    workspaceEditor.remoteCount = 0;
    workspaceEditor.remoteActivePath = null;
    if (cwd && active) {
      openEditorFileLocal(cwd, active, { pin: true });
    }
  }
}

export type PreviewKind = RichPreviewKind | "code";

export interface EditorJumpTarget {
  line: number;
  column?: number;
  length?: number;
  seq: number;
}

export interface EditorTab {
  path: string;
  preview: boolean;
  kind: PreviewKind;
  viewMode: "preview" | "source";
  loading: boolean;
  loadError: string;
  sourceLoadError: string;
  draft: string;
  originalContent: string;
  fileInfo: WorkspaceFileInfo | null;
  saving: boolean;
  loadSeq: number;
  jumpTarget: EditorJumpTarget | null;
}

export interface OpenEditorOptions {
  pin?: boolean;
  line?: number;
  column?: number;
  length?: number;
  reloadIfClean?: boolean;
}

const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "avif", "ico", "bmp"]);
const AUDIO_EXTS = new Set(["mp3", "wav", "ogg", "m4a", "flac", "aac", "opus"]);
const VIDEO_EXTS = new Set(["mp4", "m4v", "webm", "mov", "ogv"]);
const MARKDOWN_EXTS = new Set(["md", "markdown", "mdx"]);

export function detectPreviewKind(relPath: string): PreviewKind {
  const lower = relPath.toLowerCase();
  const dot = lower.lastIndexOf(".");
  if (dot < 0) return "code";
  const ext = lower.slice(dot + 1);
  if (IMAGE_EXTS.has(ext)) return "image";
  if (ext === "svg") return "svg";
  if (MARKDOWN_EXTS.has(ext)) return "markdown";
  if (ext === "pdf") return "pdf";
  if (AUDIO_EXTS.has(ext)) return "audio";
  if (VIDEO_EXTS.has(ext)) return "video";
  return "code";
}

export function supportsDualMode(kind: PreviewKind): boolean {
  return kind === "svg" || kind === "markdown";
}

export function isBinaryMediaKind(kind: PreviewKind): boolean {
  return kind === "image" || kind === "pdf" || kind === "audio" || kind === "video";
}

export function isTabDirty(tab: EditorTab | null | undefined): boolean {
  if (!tab) return false;
  return (
    !isBinaryMediaKind(tab.kind) &&
    !tab.loading &&
    !tab.loadError &&
    !tab.sourceLoadError &&
    tab.draft !== tab.originalContent
  );
}

export function languageLabelFor(relPath: string): string {
  const base = (relPath.split("/").pop() || relPath).toLowerCase();
  if (base === "dockerfile" || base.startsWith("dockerfile.")) return "Dockerfile";
  if (base === "makefile") return "Makefile";
  const dot = base.lastIndexOf(".");
  const ext = dot >= 0 ? base.slice(dot + 1) : "";
  switch (ext) {
    case "ts":
    case "mts":
    case "cts":
      return "TypeScript";
    case "tsx":
      return "TypeScript JSX";
    case "js":
    case "mjs":
    case "cjs":
      return "JavaScript";
    case "jsx":
      return "JavaScript JSX";
    case "vue":
      return "Vue";
    case "go":
      return "Go";
    case "rs":
      return "Rust";
    case "py":
    case "pyi":
      return "Python";
    case "json":
    case "jsonc":
    case "json5":
      return "JSON";
    case "md":
    case "markdown":
    case "mdx":
      return "Markdown";
    case "css":
      return "CSS";
    case "scss":
    case "sass":
      return "SCSS";
    case "less":
      return "Less";
    case "html":
    case "htm":
      return "HTML";
    case "yaml":
    case "yml":
      return "YAML";
    case "toml":
      return "TOML";
    case "sql":
      return "SQL";
    case "xml":
    case "plist":
      return "XML";
    case "svg":
      return "SVG";
    case "sh":
    case "bash":
    case "zsh":
      return "Shell";
    case "pdf":
      return "PDF";
    case "png":
    case "jpg":
    case "jpeg":
    case "gif":
    case "webp":
    case "avif":
    case "ico":
    case "bmp":
      return "Image";
    case "mp4":
    case "m4v":
    case "webm":
    case "mov":
    case "ogv":
      return "Video";
    case "mp3":
    case "wav":
    case "ogg":
    case "m4a":
    case "flac":
    case "aac":
    case "opus":
      return "Audio";
    default:
      return ext ? ext.toUpperCase() : "Plain Text";
  }
}

export const workspaceEditor = reactive({
  cwd: "",
  open: false,
  maximized: false,
  tabs: [] as EditorTab[],
  activePath: null as string | null,
  /** Incremented every time openEditorFileLocal is called so docked panel tabs can re-activate even if activePath did not change. */
  openSeq: 0,
  /** Mirrored state in the main desktop window when using the detached native OS window. */
  remoteCount: 0,
  remoteActivePath: null as string | null,
});

export const activeEditorTab = computed<EditorTab | null>(() => {
  if (!workspaceEditor.activePath) return null;
  return workspaceEditor.tabs.find((t) => t.path === workspaceEditor.activePath) ?? null;
});

let jumpSeq = 0;
let lastAppliedOpenSeq = 0;
const savedListeners = new Set<(cwd: string, relPath: string) => void>();

export function onEditorFileSaved(fn: (cwd: string, relPath: string) => void): () => void {
  savedListeners.add(fn);
  return () => savedListeners.delete(fn);
}

export function emitEditorFileSaved(cwd: string, relPath: string) {
  for (const fn of savedListeners) fn(cwd, relPath);
}

function broadcastDetachedState() {
  if (!isDetachedEditorWindow) return;
  void api
    .editorSync({
      action: "state",
      cwd: workspaceEditor.cwd,
      count: workspaceEditor.tabs.length,
      active: workspaceEditor.activePath ?? "",
    })
    .catch(() => {});
  const dirty = workspaceEditor.tabs.some((t) => isTabDirty(t));
  void api.editorSetDirty(dirty).catch(() => {});
}

export async function loadTabContent(tab: EditorTab) {
  const cwd = workspaceEditor.cwd;
  if (!cwd || !tab.path) return;
  const seq = ++tab.loadSeq;
  const kind = detectPreviewKind(tab.path);
  tab.kind = kind;
  tab.loading = true;
  tab.loadError = "";
  tab.sourceLoadError = "";
  tab.draft = "";
  tab.originalContent = "";
  tab.fileInfo = null;

  try {
    if (isBinaryMediaKind(kind)) {
      const info = await api.workspaceFileInfo(cwd, tab.path);
      if (seq !== tab.loadSeq || workspaceEditor.cwd !== cwd) return;
      tab.fileInfo = info;
    } else if (kind === "svg") {
      const [infoRes, textRes] = await Promise.allSettled([
        api.workspaceFileInfo(cwd, tab.path),
        api.workspaceReadFile(cwd, tab.path),
      ]);
      if (seq !== tab.loadSeq || workspaceEditor.cwd !== cwd) return;
      if (infoRes.status === "fulfilled") {
        tab.fileInfo = infoRes.value;
      }
      if (textRes.status === "fulfilled") {
        tab.originalContent = textRes.value;
        tab.draft = textRes.value;
      } else {
        tab.sourceLoadError = textRes.reason instanceof Error ? textRes.reason.message : String(textRes.reason);
      }
      if (infoRes.status === "rejected" && textRes.status === "rejected") {
        tab.loadError = infoRes.reason instanceof Error ? infoRes.reason.message : String(infoRes.reason);
      }
    } else {
      const text = await api.workspaceReadFile(cwd, tab.path);
      if (seq !== tab.loadSeq || workspaceEditor.cwd !== cwd) return;
      tab.originalContent = text;
      tab.draft = text;
    }
  } catch (e) {
    if (seq !== tab.loadSeq || workspaceEditor.cwd !== cwd) return;
    tab.loadError = e instanceof Error ? e.message : String(e);
  } finally {
    if (seq === tab.loadSeq) {
      tab.loading = false;
      broadcastDetachedState();
    }
  }
}

export function openEditorFileLocal(cwd: string, relPath: string, opts: OpenEditorOptions = {}) {
  if (!cwd || !relPath) return;
  if (workspaceEditor.cwd !== cwd) {
    workspaceEditor.cwd = cwd;
    workspaceEditor.tabs = [];
    workspaceEditor.activePath = null;
  }

  const jump: EditorJumpTarget | null =
    opts.line && opts.line > 0
      ? { line: opts.line, column: opts.column, length: opts.length, seq: ++jumpSeq }
      : null;

  const existing = workspaceEditor.tabs.find((t) => t.path === relPath);
  if (existing) {
    if (opts.pin) existing.preview = false;
    if (jump) {
      existing.jumpTarget = jump;
      if (supportsDualMode(existing.kind)) {
        existing.viewMode = "source";
      }
    }
    workspaceEditor.activePath = existing.path;
    workspaceEditor.open = true;
    workspaceEditor.openSeq += 1;
    broadcastDetachedState();
    if (opts.reloadIfClean && !isTabDirty(existing) && !existing.loading) {
      void loadTabContent(existing);
    }
    return;
  }

  const kind = detectPreviewKind(relPath);
  const tab: EditorTab = reactive({
    path: relPath,
    preview: !opts.pin,
    kind,
    viewMode: jump ? "source" : supportsDualMode(kind) ? "preview" : "source",
    loading: false,
    loadError: "",
    sourceLoadError: "",
    draft: "",
    originalContent: "",
    fileInfo: null,
    saving: false,
    loadSeq: 0,
    jumpTarget: jump,
  });

  if (!opts.pin) {
    const previewIdx = workspaceEditor.tabs.findIndex((t) => t.preview && !isTabDirty(t));
    if (previewIdx >= 0) {
      workspaceEditor.tabs.splice(previewIdx, 1, tab);
    } else {
      workspaceEditor.tabs.push(tab);
    }
  } else {
    workspaceEditor.tabs.push(tab);
  }

  workspaceEditor.activePath = tab.path;
  workspaceEditor.open = true;
  workspaceEditor.openSeq += 1;
  broadcastDetachedState();
  void loadTabContent(tab);
}

export function openEditorFile(cwd: string, relPath: string, opts: OpenEditorOptions = {}) {
  if (!cwd || !relPath) return;
  if (useNativeEditorWindow.value) {
    workspaceEditor.cwd = cwd;
    workspaceEditor.remoteActivePath = relPath;
    void api
      .editorOpen({
        cwd,
        path: relPath,
        pin: opts.pin,
        line: opts.line,
        column: opts.column,
        length: opts.length,
        reloadIfClean: opts.reloadIfClean,
      })
      .catch(() => {});
    return;
  }
  openEditorFileLocal(cwd, relPath, opts);
  if (!isDetachedEditorWindow && editorDisplayMode.value === "docked") {
    // Docked previews live inside the Files module instead of opening their
    // own top-level tab, so make sure that module is the active one.
    showFilesTab();
  }
}

export function handleIncomingEditorOpen(req: EditorOpenRequest) {
  if (!isDetachedEditorWindow || !req?.cwd || !req?.path) return;
  if (req.seq && req.seq <= lastAppliedOpenSeq) return;
  if (req.seq) lastAppliedOpenSeq = req.seq;
  openEditorFileLocal(req.cwd, req.path, {
    pin: req.pin,
    line: req.line,
    column: req.column,
    length: req.length,
    reloadIfClean: req.reloadIfClean,
  });
}

export function setActiveEditorTab(relPath: string) {
  const found = workspaceEditor.tabs.find((t) => t.path === relPath);
  if (!found) return;
  workspaceEditor.activePath = found.path;
  workspaceEditor.open = true;
  broadcastDetachedState();
}

export function pinEditorTab(relPath: string) {
  const found = workspaceEditor.tabs.find((t) => t.path === relPath);
  if (found) found.preview = false;
}

export function updateEditorTabDraft(relPath: string, nextValue: string) {
  const found = workspaceEditor.tabs.find((t) => t.path === relPath);
  if (!found) return;
  const wasDirty = isTabDirty(found);
  found.draft = nextValue;
  if (found.draft !== found.originalContent && found.preview) {
    found.preview = false;
  }
  if (isDetachedEditorWindow && wasDirty !== isTabDirty(found)) {
    broadcastDetachedState();
  }
}

export function revertEditorTab(relPath: string) {
  const found = workspaceEditor.tabs.find((t) => t.path === relPath);
  if (!found) return;
  found.draft = found.originalContent;
  broadcastDetachedState();
}

export async function saveEditorTab(relPath: string): Promise<boolean> {
  const tab = workspaceEditor.tabs.find((t) => t.path === relPath);
  const cwd = workspaceEditor.cwd;
  if (!tab || !cwd || !isTabDirty(tab) || tab.saving) return false;
  tab.saving = true;
  try {
    await api.workspaceWriteFile(cwd, tab.path, tab.draft);
    tab.originalContent = tab.draft;
    tab.preview = false;
    emitEditorFileSaved(cwd, tab.path);
    if (isDetachedEditorWindow) {
      void api.editorSync({ action: "saved", cwd, path: tab.path }).catch(() => {});
      broadcastDetachedState();
    }
    return true;
  } finally {
    tab.saving = false;
  }
}

export function removeEditorTab(relPath: string) {
  const idx = workspaceEditor.tabs.findIndex((t) => t.path === relPath);
  if (idx < 0) return;
  workspaceEditor.tabs.splice(idx, 1);
  if (workspaceEditor.activePath === relPath) {
    const next = workspaceEditor.tabs[idx] ?? workspaceEditor.tabs[idx - 1] ?? null;
    workspaceEditor.activePath = next?.path ?? null;
  }
  if (workspaceEditor.tabs.length === 0) {
    workspaceEditor.open = false;
    workspaceEditor.maximized = false;
    broadcastDetachedState();
    if (isDetachedEditorWindow) {
      void api.editorClose().catch(() => {});
    }
    return;
  }
  broadcastDetachedState();
}

export function removeEditorTabs(paths: string[]) {
  const set = new Set(paths);
  if (!set.size) return;
  const activeWasRemoved = workspaceEditor.activePath !== null && set.has(workspaceEditor.activePath);
  const prevIdx = workspaceEditor.activePath
    ? workspaceEditor.tabs.findIndex((t) => t.path === workspaceEditor.activePath)
    : -1;
  workspaceEditor.tabs = workspaceEditor.tabs.filter((t) => !set.has(t.path));
  if (activeWasRemoved) {
    const next = workspaceEditor.tabs[Math.min(prevIdx, workspaceEditor.tabs.length - 1)] ?? null;
    workspaceEditor.activePath = next?.path ?? null;
  }
  if (workspaceEditor.tabs.length === 0) {
    workspaceEditor.open = false;
    workspaceEditor.maximized = false;
    broadcastDetachedState();
    if (isDetachedEditorWindow) {
      void api.editorClose().catch(() => {});
    }
    return;
  }
  broadcastDetachedState();
}

export function clearAllEditorTabs() {
  workspaceEditor.tabs = [];
  workspaceEditor.activePath = null;
  workspaceEditor.open = false;
  workspaceEditor.maximized = false;
  broadcastDetachedState();
  if (isDetachedEditorWindow) {
    void api.editorClose().catch(() => {});
  }
}

export function syncEditorCwdLocal(cwd: string) {
  if (workspaceEditor.cwd === cwd) return;
  workspaceEditor.cwd = cwd;
  clearAllEditorTabs();
}

export function syncEditorCwd(cwd: string) {
  if (useNativeEditorWindow.value) {
    if (workspaceEditor.remoteCount > 0) {
      void api.editorSync({ action: "cwd", cwd }).catch(() => {});
    }
    return;
  }
  syncEditorCwdLocal(cwd);
}

export function hasDirtyTabUnder(relPath: string): boolean {
  const prefix = `${relPath}/`;
  return workspaceEditor.tabs.some(
    (t) => (t.path === relPath || t.path.startsWith(prefix)) && isTabDirty(t),
  );
}

export function syncEditorRenameLocal(oldRel: string, newRel: string) {
  const oldPrefix = `${oldRel}/`;
  for (const tab of workspaceEditor.tabs) {
    if (tab.path === oldRel) {
      tab.path = newRel;
      tab.kind = detectPreviewKind(newRel);
    } else if (tab.path.startsWith(oldPrefix)) {
      tab.path = `${newRel}/${tab.path.slice(oldPrefix.length)}`;
      tab.kind = detectPreviewKind(tab.path);
    }
  }
  if (workspaceEditor.activePath === oldRel) {
    workspaceEditor.activePath = newRel;
  } else if (workspaceEditor.activePath?.startsWith(oldPrefix)) {
    workspaceEditor.activePath = `${newRel}/${workspaceEditor.activePath.slice(oldPrefix.length)}`;
  }
  broadcastDetachedState();
}

export function syncEditorRename(oldRel: string, newRel: string) {
  if (useNativeEditorWindow.value) {
    if (workspaceEditor.remoteCount > 0) {
      void api.editorSync({ action: "rename", path: oldRel, newPath: newRel }).catch(() => {});
    }
    return;
  }
  syncEditorRenameLocal(oldRel, newRel);
}

export function syncEditorDeleteLocal(relPath: string) {
  const prefix = `${relPath}/`;
  const affected = workspaceEditor.tabs
    .filter((t) => t.path === relPath || t.path.startsWith(prefix))
    .map((t) => t.path);
  removeEditorTabs(affected);
}

export function syncEditorDelete(relPath: string) {
  if (useNativeEditorWindow.value) {
    if (workspaceEditor.remoteCount > 0) {
      void api.editorSync({ action: "delete", path: relPath }).catch(() => {});
    }
    return;
  }
  syncEditorDeleteLocal(relPath);
}

export function reloadActiveCleanTabLocal() {
  const tab = activeEditorTab.value;
  if (tab && !isTabDirty(tab) && !tab.loading) {
    void loadTabContent(tab);
  }
}

export function reloadActiveCleanTab() {
  if (useNativeEditorWindow.value) {
    if (workspaceEditor.remoteCount > 0) {
      void api.editorSync({ action: "reload" }).catch(() => {});
    }
    return;
  }
  reloadActiveCleanTabLocal();
}
