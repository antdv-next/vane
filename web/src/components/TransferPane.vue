<script setup lang="ts">
import {
  CheckCircleOutlined,
  CloudDownloadOutlined,
  CloudUploadOutlined,
  ExportOutlined,
  FileZipOutlined,
  FolderOpenOutlined,
  ImportOutlined,
  InfoCircleOutlined,
  ReloadOutlined,
  SearchOutlined,
  StopOutlined,
  WarningOutlined,
} from "@antdv-next/icons";
import { Button, Checkbox, Input, Modal, Spin, message } from "antdv-next";
import { computed, nextTick, onBeforeUnmount, onMounted, onUpdated, reactive, ref, watch } from "vue";
import { api, inApp } from "../api";
import { isRemoteActive } from "../remote/hosts";
import { select, store } from "../store";
import type {
  TransferCandidate,
  TransferFeatures,
  TransferInspection,
  TransferJob,
  TransferPreview,
} from "../types";
import {
  buildTransferRows,
  filterTransferItems,
  formatTransferBytes,
  formatTransferDate,
  formatTransferDateTime,
  groupTransferItems,
  selectedCountForGroup,
  selectedTransferIDs,
  setTransferSelection,
  transferMatchesQuery,
  visibleTransferRows,
  type TransferPickItem,
  type TransferRow,
} from "../transfer";
import FolderPicker from "./FolderPicker.vue";
import ProviderIcon from "./ProviderIcon.vue";

type Direction = "import" | "export";
type ImportStage = "pick" | "browse" | "options" | "job";
type ExportStage = "browse" | "job";

interface TransferPickView extends TransferPickItem {
  exportable?: boolean;
  reason?: string;
  agentAvailable?: boolean;
  cwdAvailable?: boolean;
  archived?: boolean;
  botName?: string;
  eventCount?: number;
  turnCount?: number;
}

const direction = ref<Direction>("import");
const importStage = ref<ImportStage>("pick");
const exportStage = ref<ExportStage>("browse");
const features = ref<TransferFeatures | null>(null);
const candidates = ref<TransferCandidate[]>([]);
const inspection = ref<TransferInspection | null>(null);
const loading = ref(false);
const loadError = ref("");
const query = ref("");
const agentFilter = ref("all");
const exportOnlyUsable = ref(false);

const importSelected = reactive<Record<string, true>>({});
const exportSelected = reactive<Record<string, true>>({});
const currentSelected = computed(() => (direction.value === "import" ? importSelected : exportSelected));

const previewOpen = ref(false);
const previewLoading = ref(false);
const previewError = ref("");
const preview = ref<TransferPreview | null>(null);
const previewTitle = ref("");

const fileInput = ref<HTMLInputElement | null>(null);
const dragActive = ref(false);
const picking = ref(false);
const uploading = ref(false);
let uploadAbort = false;
const uploadPercent = ref(0);
const uploadError = ref("");
const startingImport = ref(false);
const startingExport = ref(false);
let pendingImportCleanupJobId = "";
// Import and export keep independent latest-job slots. A background push for
// one direction must never replace the result being viewed in the other.
const importJob = ref<TransferJob | null>(null);
const exportJob = ref<TransferJob | null>(null);
const activeJob = computed(() => (direction.value === "import" ? importJob.value : exportJob.value));
const cancelling = ref(false);
const saving = ref(false);
const savePercent = ref(0);
const savedPath = ref("");
const savedError = ref("");

const cwdPickerOpen = ref(false);
const cwdPickerTarget = ref("");
const cwdMap = reactive<Record<string, string>>({});
const continueImport = ref(true);

const viewport = ref<HTMLElement | null>(null);
const scrollTop = ref(0);
const viewportHeight = ref(320);
let resizeObserver: ResizeObserver | null = null;
let observedViewport: HTMLElement | null = null;

const nativeFiles = computed(() => Boolean(features.value?.nativeFiles && inApp && !isRemoteActive()));
const importItems = computed<TransferPickView[]>(() => inspection.value?.conversations ?? []);
const exportItems = computed<TransferPickView[]>(() => candidates.value);
const currentItems = computed<TransferPickView[]>(() =>
  direction.value === "import" ? importItems.value : exportItems.value,
);

const queryBaseItems = computed(() => {
  const source =
    direction.value === "export" && exportOnlyUsable.value
      ? currentItems.value.filter((item) => item.exportable !== false)
      : currentItems.value;
  return source.filter((item) => transferMatchesQuery(item, query.value));
});

const agentChips = computed(() =>
  groupTransferItems(queryBaseItems.value).map((group) => ({
    key: group.key,
    label: group.label,
    agentId: group.items[0]?.agentId ?? "",
    count: group.items.length,
  })),
);
const filteredItems = computed(() => filterTransferItems(queryBaseItems.value, "", agentFilter.value));
const rows = computed(() => buildTransferRows(filteredItems.value, agentFilter.value === "all"));
const virtual = computed(() => visibleTransferRows(rows.value, scrollTop.value, viewportHeight.value));

watch([direction, query, agentFilter, exportOnlyUsable], () => {
  if (agentFilter.value !== "all" && !agentChips.value.some((c) => c.key === agentFilter.value)) {
    agentFilter.value = "all";
  }
  resetScroll();
});

const selectedIDs = computed(() => selectedTransferIDs(currentSelected.value));
const selectedCount = computed(() => selectedIDs.value.length);
const selectedItems = computed(() => currentItems.value.filter((item) => currentSelected.value[item.id]));
const selectedBytes = computed(() => selectedItems.value.reduce((sum, item) => sum + (Number(item.bytes) || 0), 0));
const selectedImportItems = computed(() => importItems.value.filter((item) => importSelected[item.id]));

const listActive = computed(() =>
  direction.value === "import" ? importStage.value === "browse" : exportStage.value === "browse",
);
const jobVisible = computed(() => {
  const j = activeJob.value;
  if (!j) return false;
  if (direction.value === "import") return importStage.value === "job";
  return exportStage.value === "job";
});

const missingCwdGroups = computed(() => {
  const counts = new Map<string, number>();
  for (const item of selectedImportItems.value) {
    const cwd = item.cwd?.trim() || "";
    if (cwd && item.cwdAvailable === false) counts.set(cwd, (counts.get(cwd) || 0) + 1);
  }
  return [...counts.entries()].map(([cwd, count]) => ({
    cwd,
    count,
    countLabel: `${count} 条`,
    mapped: cwdMap[cwd] || "",
  }));
});
const existingCwdGroups = computed(() => {
  const counts = new Map<string, number>();
  for (const item of selectedImportItems.value) {
    const cwd = item.cwd?.trim() || "";
    if (cwd && item.cwdAvailable !== false) counts.set(cwd, (counts.get(cwd) || 0) + 1);
  }
  return [...counts.entries()].map(([cwd, count]) => ({
    cwd,
    count,
    countLabel: `${count} 条`,
    mapped: cwdMap[cwd] || "",
  }));
});
const unmappedCwdCount = computed(() => missingCwdGroups.value.filter((g) => !g.mapped).length);
const canStartImport = computed(
  () => selectedImportItems.value.length > 0 && !startingImport.value && !(continueImport.value && unmappedCwdCount.value > 0),
);
const exportedCount = computed(() => {
  const j = activeJob.value;
  if (!j) return 0;
  return Math.max(0, j.total - (j.failures?.length || 0));
});

const jobHasFailures = computed(() => Boolean(activeJob.value?.failures?.length));
const jobTitle = computed(() => {
  const j = activeJob.value;
  if (!j) return "";
  if (j.kind === "import") {
    if (j.status === "running") return "正在导入对话";
    if (j.status === "done" && jobHasFailures.value) return "部分导入完成";
    if (j.status === "done") return "导入完成";
    if (j.status === "cancelled") return "已取消导入";
    return "导入失败";
  }
  if (j.status === "running") return "正在生成迁移包";
  if (j.status === "done" && jobHasFailures.value) return "部分导出完成";
  if (j.status === "done") return "导出完成";
  if (j.status === "cancelled") return "已取消导出";
  return "导出失败";
});

function resetScroll() {
  scrollTop.value = 0;
  if (viewport.value) viewport.value.scrollTop = 0;
}

function observeViewport() {
  const el = viewport.value;
  if (el === observedViewport) return;
  resizeObserver?.disconnect();
  resizeObserver = null;
  observedViewport = el;
  if (!el) return;
  viewportHeight.value = Math.max(120, el.clientHeight);
  if (typeof ResizeObserver !== "undefined") {
    resizeObserver = new ResizeObserver(() => {
      if (observedViewport === el) viewportHeight.value = Math.max(120, el.clientHeight);
    });
    resizeObserver.observe(el);
  }
}

function onViewportScroll(ev: Event) {
  scrollTop.value = (ev.target as HTMLElement).scrollTop;
}

function rowGroupItems(row: TransferRow<TransferPickView>): TransferPickView[] {
  return row.kind === "group" ? row.items : [];
}

function rowItem(row: TransferRow<TransferPickView>): TransferPickView {
  if (row.kind === "item") return row.item;
  return {
    id: "",
    title: "",
    agentId: "",
    agentName: "",
    createdAt: 0,
    updatedAt: 0,
    bytes: 0,
  };
}

function canSelect(item: TransferPickView): boolean {
  return direction.value === "import" ? true : item.exportable !== false;
}

function toggleItem(item: TransferPickView, checked: boolean) {
  if (!canSelect(item)) return;
  setTransferSelection(currentSelected.value, [item.id], checked);
}

function groupSelectedCount(group: TransferPickView[]): number {
  return selectedCountForGroup(group, currentSelected.value);
}

function groupAllSelected(group: TransferPickView[]): boolean {
  const selectable = group.filter(canSelect);
  return selectable.length > 0 && selectable.every((item) => Boolean(currentSelected.value[item.id]));
}

function groupSomeSelected(group: TransferPickView[]): boolean {
  return group.some((item) => canSelect(item) && Boolean(currentSelected.value[item.id]));
}

function toggleGroup(group: TransferPickView[], checked: boolean) {
  setTransferSelection(
    currentSelected.value,
    group.filter(canSelect).map((item) => item.id),
    checked,
  );
}

function clearSelection() {
  setTransferSelection(currentSelected.value, [...selectedIDs.value], false);
}

function agentFilterLabel() {
  return agentChips.value.find((c) => c.key === agentFilter.value)?.label || "";
}

async function loadCandidates() {
  loading.value = true;
  loadError.value = "";
  try {
    const list = await api.listTransferCandidates();
    candidates.value = list;
    // Drop stale selections left by a deleted conversation or one that began
    // running while the picker was open.
    const valid = new Set(list.filter((c) => c.exportable).map((c) => c.id));
    for (const id of Object.keys(exportSelected)) {
      if (!valid.has(id)) delete exportSelected[id];
    }
    await nextTick();
    observeViewport();
  } catch (e) {
    loadError.value = errorText(e);
  } finally {
    loading.value = false;
  }
}

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/**
 * A push can beat the RPC return (and a fast job can already be done by then).
 * Always adopt the newest same-job snapshot from the store instead of letting
 * a stale "running" return overwrite it.
 */
function adoptJob(job: TransferJob) {
  const latest = store.transferJob;
  const chosen = latest && latest.id === job.id && latest.updatedAt >= job.updatedAt ? latest : job;
  if (chosen.kind === "import") importJob.value = chosen;
  else exportJob.value = chosen;
}

function discardInspectionSource() {
  const token = inspection.value?.token;
  inspection.value = null;
  if (token) {
    void api.discardTransferSource(token).catch(() => {});
  }
}

function resetImportFlow() {
  discardInspectionSource();
  importStage.value = "pick";
  for (const id of Object.keys(importSelected)) delete importSelected[id];
  for (const key of Object.keys(cwdMap)) delete cwdMap[key];
  continueImport.value = true;
  query.value = "";
  agentFilter.value = "all";
  uploadError.value = "";
  uploadPercent.value = 0;
  loadError.value = "";
}

function resetExportView() {
  exportStage.value = "browse";
  query.value = "";
  agentFilter.value = "all";
  savedPath.value = "";
  savedError.value = "";
  savePercent.value = 0;
  void loadCandidates();
}

function changeDirection(next: Direction) {
  direction.value = next;
  query.value = "";
  agentFilter.value = "all";
  if (next === "export") void loadCandidates();
}

function loadInspection(insp: TransferInspection) {
  discardInspectionSource();
  inspection.value = insp;
  for (const id of Object.keys(importSelected)) delete importSelected[id];
  for (const key of Object.keys(cwdMap)) delete cwdMap[key];
  continueImport.value = true;
  query.value = "";
  agentFilter.value = "all";
  importStage.value = "browse";
  uploadError.value = "";
  loadError.value = "";
  nextTick(observeViewport);
}

async function pickNativeImport() {
  if (picking.value || uploading.value) return;
  picking.value = true;
  uploadError.value = "";
  try {
    const insp = await api.pickTransferFile();
    if (insp?.token) loadInspection(insp);
  } catch (e) {
    const msg = errorText(e);
    uploadError.value = msg;
    message.error(msg);
  } finally {
    picking.value = false;
  }
}

function chooseBrowserImport() {
  if (picking.value || uploading.value) return;
  uploadError.value = "";
  fileInput.value?.click();
}

function onImportInputChange(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (file) void uploadImportFile(file);
}

function onDropFile(ev: DragEvent) {
  dragActive.value = false;
  if (picking.value || uploading.value) return;
  const file = ev.dataTransfer?.files?.[0];
  if (file) void uploadImportFile(file);
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = "";
  const step = 0x8000;
  for (let i = 0; i < bytes.length; i += step) {
    binary += String.fromCharCode(...bytes.subarray(i, Math.min(bytes.length, i + step)));
  }
  return btoa(binary);
}

function base64ToBytes(data: string): Uint8Array {
  const binary = atob(data);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

async function uploadImportFile(file: File) {
  if (uploading.value) return;
  uploading.value = true;
  uploadAbort = false;
  uploadPercent.value = 0;
  uploadError.value = "";
  let uploadID = "";
  let finished = false;
  try {
    uploadID = await api.beginTransferUpload(file.name, file.size);
    const chunk = 512 * 1024;
    for (let offset = 0; offset < file.size; offset += chunk) {
      if (uploadAbort) return;
      const end = Math.min(file.size, offset + chunk);
      const buf = await file.slice(offset, end).arrayBuffer();
      await api.writeTransferUpload(uploadID, offset, bytesToBase64(new Uint8Array(buf)));
      if (uploadAbort) return;
      uploadPercent.value = Math.floor((end / file.size) * 100);
    }
    const insp = await api.finishTransferUpload(uploadID);
    finished = true;
    if (uploadAbort) {
      void api.discardTransferSource(insp.token).catch(() => {});
      return;
    }
    loadInspection(insp);
  } catch (e) {
    if (uploadAbort) return;
    const msg = errorText(e);
    uploadError.value = msg;
    message.error(msg);
  } finally {
    uploading.value = false;
    if (!finished && uploadID) {
      void api.discardTransferUpload(uploadID).catch(() => {});
    }
  }
}

function goImportOptions() {
  if (!selectedCount.value) return;
  importStage.value = "options";
}

function backToImportBrowse() {
  importStage.value = "browse";
}

function openCwdPicker(cwd: string) {
  cwdPickerTarget.value = cwd;
  cwdPickerOpen.value = true;
}

function onCwdPicked(path: string) {
  const source = cwdPickerTarget.value;
  cwdPickerOpen.value = false;
  if (source && path) cwdMap[source] = path;
}

function clearCwdMapping(cwd: string) {
  delete cwdMap[cwd];
}

async function startImport() {
  if (!inspection.value || !canStartImport.value) return;
  startingImport.value = true;
  try {
    const job = await api.startTransferImport({
      token: inspection.value.token,
      ids: selectedImportItems.value.map((item) => item.id),
      continue: continueImport.value,
      cwdMap: { ...cwdMap },
    });
    pendingImportCleanupJobId = job.id;
    adoptJob(job);
    if (importJob.value?.id === pendingImportCleanupJobId && importJob.value.status !== "running") {
      pendingImportCleanupJobId = "";
      discardInspectionSource();
    }
    cancelling.value = false;
    savedPath.value = "";
    savedError.value = "";
    savePercent.value = 0;
    importStage.value = "job";
  } catch (e) {
    message.error(errorText(e));
  } finally {
    startingImport.value = false;
  }
}

async function startExport() {
  if (!selectedIDs.value.length || startingExport.value) return;
  if (!candidates.value.some((c) => selectedIDs.value.includes(c.id))) return;
  startingExport.value = true;
  try {
    const job = await api.startTransferExport({ ids: selectedIDs.value });
    adoptJob(job);
    cancelling.value = false;
    savedPath.value = "";
    savedError.value = "";
    savePercent.value = 0;
    exportStage.value = "job";
  } catch (e) {
    message.error(errorText(e));
  } finally {
    startingExport.value = false;
  }
}

async function cancelJob() {
  const job = activeJob.value;
  if (!job || job.status !== "running" || cancelling.value) return;
  cancelling.value = true;
  try {
    await api.cancelTransferJob(job.id);
  } catch (e) {
    cancelling.value = false;
    message.error(errorText(e));
  }
}

function continueImportAfter() {
  resetImportFlow();
}

function continueExportAfter() {
  resetExportView();
}

async function openImportedConversation(id: string) {
  store.settingsOpen = false;
  await select(id);
}

async function openPreview(item: TransferPickView) {
  previewTitle.value = item.title;
  previewOpen.value = true;
  previewLoading.value = true;
  preview.value = null;
  previewError.value = "";
  try {
    const res = await api.previewTransferConversation({
      conversationId: item.id,
      package: direction.value === "import",
      token: direction.value === "import" ? inspection.value?.token : undefined,
    });
    previewTitle.value = res.title || item.title;
    preview.value = res;
  } catch (e) {
    previewError.value = errorText(e);
  } finally {
    previewLoading.value = false;
  }
}

interface TransferWritable {
  write(data: Uint8Array): Promise<void>;
  close(): Promise<void>;
  abort?(): Promise<void>;
}

interface TransferSaveHandle {
  createWritable(): Promise<TransferWritable>;
}

type TransferSavePicker = (options: {
  suggestedName?: string;
  types?: { description?: string; accept: Record<string, string[]> }[];
}) => Promise<TransferSaveHandle>;

function triggerBlobDownload(blob: Blob, fileName: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = fileName || "x-chat-export.xchat";
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

async function saveExportArchive() {
  const job = activeJob.value;
  if (!job || job.kind !== "export" || job.status !== "done" || !job.downloadToken || saving.value) return;
  const token = job.downloadToken;
  saving.value = true;
  savedError.value = "";
  savedPath.value = "";
  savePercent.value = 0;
  try {
    if (nativeFiles.value) {
      const path = await api.saveTransferArchive(token);
      if (!path) return; // Cancelled in the native save dialog.
      savedPath.value = path;
      await api.discardTransferArchive(token).catch(() => {});
      message.success("迁移包已保存");
    } else {
      const fileName = job.fileName || "x-chat-export.xchat";
      const picker = (window as unknown as { showSaveFilePicker?: TransferSavePicker }).showSaveFilePicker;
      let writable: TransferWritable | null = null;
      if (typeof picker === "function") {
        try {
          const handle = await picker({
            suggestedName: fileName,
            types: [{ description: "x-chat 会话迁移包", accept: { "application/zip": [".xchat"] } }],
          });
          writable = await handle.createWritable();
        } catch (e) {
          if ((e as { name?: string })?.name === "AbortError") return;
          throw e;
        }
      }
      const usedPicker = Boolean(writable);
      const parts: BlobPart[] = [];
      let offset = 0;
      try {
        for (;;) {
          const chunk = await api.readTransferArchive(token, offset, 512 * 1024);
          const raw = base64ToBytes(chunk.data);
          if (raw.length) {
            if (writable) await writable.write(raw);
            else parts.push(raw.slice().buffer);
            offset += raw.length;
            if (chunk.size > 0) savePercent.value = Math.min(100, Math.floor((offset / chunk.size) * 100));
          }
          if (chunk.eof) break;
          if (!raw.length) throw new Error("读取导出文件时没有读到数据");
        }
        if (writable) {
          await writable.close();
          writable = null;
        } else {
          triggerBlobDownload(new Blob(parts, { type: "application/zip" }), fileName);
        }
      } catch (e) {
        if (writable) {
          try {
            await writable.abort?.();
          } catch {
            // Preserve the original error.
          }
        }
        throw e;
      }
      savePercent.value = 100;
      savedPath.value = `${usedPicker ? "浏览器保存" : "浏览器下载"} · ${fileName}`;
      await api.discardTransferArchive(token).catch(() => {});
      message.success(usedPicker ? "迁移包已保存" : "已开始下载迁移包");
    }
  } catch (e) {
    const msg = errorText(e);
    savedError.value = msg;
    message.error(msg);
  } finally {
    saving.value = false;
  }
}

function onGlobalKeydown(ev: KeyboardEvent) {
  if (ev.key === "Escape" && previewOpen.value) previewOpen.value = false;
}

watch(
  () => store.transferJob,
  (job) => {
    if (!job) return;
    const cur = job.kind === "import" ? importJob.value : exportJob.value;
    if (!cur || job.id === cur.id || job.startedAt >= cur.startedAt) {
      adoptJob(job);
    }
    if (job.status !== "running") cancelling.value = false;
  },
);

// Per-job save/cancel UI state resets when the visible job changes, including
// when switching directions to an older import/export result.
watch(
  () => activeJob.value?.id,
  () => {
    cancelling.value = false;
    saving.value = false;
    savedPath.value = "";
    savedError.value = "";
    savePercent.value = 0;
  },
);

watch(
  () => importJob.value?.status,
  (status) => {
    if (!status || status === "running") return;
    if (direction.value === "import") cancelling.value = false;
    if (pendingImportCleanupJobId && importJob.value?.id === pendingImportCleanupJobId) {
      pendingImportCleanupJobId = "";
      discardInspectionSource();
    }
  },
);

watch(
  () => exportJob.value?.status,
  (status, prev) => {
    if (!status || status === "running") return;
    if (direction.value === "export") cancelling.value = false;
    if (status === "done" && prev === "running") {
      void loadCandidates();
    }
  },
);

watch(
  importStage,
  async (stage) => {
    if (stage === "browse" || stage === "options") {
      await nextTick();
      observeViewport();
    }
  },
);

watch(
  exportStage,
  async (stage) => {
    if (stage === "browse") {
      await nextTick();
      observeViewport();
    }
  },
);

onMounted(async () => {
  window.addEventListener("keydown", onGlobalKeydown);
  loading.value = true;
  try {
    features.value = await api.transferFeatures();
    const jobs = await api.listTransferJobs();
    const latestImport = jobs.find((job) => job.kind === "import");
    const latestExport = jobs.find((job) => job.kind === "export");
    importJob.value = latestImport ?? null;
    exportJob.value = latestExport ?? null;
    // Surface any still-running job even when the other direction was started
    // later; finished jobs only take over the stage when they are the latest.
    if (latestImport?.status === "running") importStage.value = "job";
    if (latestExport?.status === "running") exportStage.value = "job";
    const latest = jobs[0];
    if (latest) {
      direction.value = latest.kind;
      if (latest.kind === "import") importStage.value = "job";
      else exportStage.value = "job";
    }
    await loadCandidates();
    await nextTick();
    observeViewport();
  } catch (e) {
    loadError.value = errorText(e);
  } finally {
    loading.value = false;
  }
});

onUpdated(async () => {
  await nextTick();
  observeViewport();
});

onBeforeUnmount(() => {
  uploadAbort = true;
  window.removeEventListener("keydown", onGlobalKeydown);
  resizeObserver?.disconnect();
  resizeObserver = null;
  observedViewport = null;
  discardInspectionSource();
});
</script>

<template>
  <div class="flex h-full min-h-0 flex-col bg-modal select-none">
    <!-- Direction switch -->
    <div class="flex-none px-5 pt-2.5 pb-2.5 border-0 border-b border-solid border-line flex items-center gap-3 flex-wrap">
      <div
        class="inline-flex items-center gap-[2px] p-[3px] rounded-[9px] bg-hover border border-solid border-line-strong flex-none"
        role="tablist"
        aria-label="会话迁移方向"
      >
        <button
          type="button"
          role="tab"
          :aria-selected="direction === 'import'"
          class="h-[27px] px-3 border-0 rounded-[6px] text-[12px] cursor-pointer inline-flex items-center gap-1.5 whitespace-nowrap transition-all duration-140"
          :class="
            direction === 'import'
              ? 'bg-ink-solid text-ink-inv fw-580 shadow-[0_1px_4px_rgba(0,0,0,0.2)]'
              : 'bg-transparent text-ink-2 font-medium hover:bg-active hover:text-ink'
          "
          @click="changeDirection('import')"
        >
          <ImportOutlined /> 导入
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="direction === 'export'"
          class="h-[27px] px-3 border-0 rounded-[6px] text-[12px] cursor-pointer inline-flex items-center gap-1.5 whitespace-nowrap transition-all duration-140"
          :class="
            direction === 'export'
              ? 'bg-ink-solid text-ink-inv fw-580 shadow-[0_1px_4px_rgba(0,0,0,0.2)]'
              : 'bg-transparent text-ink-2 font-medium hover:bg-active hover:text-ink'
          "
          @click="changeDirection('export')"
        >
          <ExportOutlined /> 导出
        </button>
      </div>
      <div class="text-[11.5px] text-ink-3 leading-[1.45] min-w-0 flex-1">
        <template v-if="direction === 'import'">导入导出的 <span class="font-mono">.xchat</span> 迁移包，按 Agent 勾选要导入的会话；不读取各 Agent 的原生历史。</template>
        <template v-else>勾选要迁移的 x-chat 会话；完整记录与工具输出会打包，不包含登录凭证。</template>
      </div>
    </div>

    <!-- Import: choose a package -->
    <section
      v-if="direction === 'import' && importStage === 'pick'"
      class="flex-1 min-h-0 overflow-y-auto px-5 py-5"
    >
      <div class="mx-auto max-w-[720px] flex flex-col gap-3.5">
        <div
          class="rounded-[14px] border border-dashed px-5 py-7 text-center transition-colors duration-140"
          :class="dragActive ? 'border-ink-solid bg-active' : 'border-line-strong bg-hover'"
          @dragover.prevent="dragActive = true"
          @dragleave.prevent="dragActive = false"
          @drop.prevent="onDropFile"
        >
          <div class="w-12 h-12 mx-auto rounded-[13px] bg-modal border border-solid border-line inline-grid place-items-center shadow-card text-ink-2">
            <CloudUploadOutlined class="text-[22px]" />
          </div>
          <div class="mt-3 text-[14px] fw-600 text-ink">选择 x-chat 会话迁移包</div>
          <div class="mt-1 text-[12px] text-ink-3 leading-[1.6] max-w-[430px] mx-auto">
            选择或拖入一个 <span class="font-mono">.xchat</span> 文件。读取包内摘要后，可以按 Agent 查看并勾选需要导入的会话。
          </div>
          <div class="mt-4 flex items-center justify-center gap-2">
            <Button
              type="primary"
              size="middle"
              :loading="picking"
              :disabled="uploading"
              @click="nativeFiles ? pickNativeImport() : chooseBrowserImport()"
            >
              <template #icon><FolderOpenOutlined /></template>
              {{ nativeFiles ? "选择迁移文件" : "选择文件上传" }}
            </Button>
          </div>
          <input
            ref="fileInput"
            type="file"
            accept=".xchat,application/zip"
            class="hidden"
            @change="onImportInputChange"
          />
          <div v-if="uploading" class="mt-4 max-w-[360px] mx-auto text-left">
            <div class="flex items-center justify-between text-[11.5px] text-ink-2 mb-1.5">
              <span class="inline-flex items-center gap-1.5"><Spin size="small" /> 正在上传迁移包</span>
              <span class="font-mono text-ink-3">{{ uploadPercent }}%</span>
            </div>
            <div class="h-[5px] rounded-full bg-active overflow-hidden">
              <div class="h-full rounded-full bg-ink-solid transition-[width] duration-150" :style="{ width: `${Math.max(2, uploadPercent)}%` }" />
            </div>
          </div>
          <div v-if="uploadError" class="mt-3 inline-flex items-start gap-1.5 text-left text-[11.5px] text-err max-w-[460px]">
            <WarningOutlined class="mt-[2px] flex-none" />
            <span>{{ uploadError }}</span>
          </div>
        </div>
        <div class="rounded-[11px] border border-solid border-line bg-modal px-3.5 py-3 flex items-start gap-2.5">
          <InfoCircleOutlined class="text-ink-3 mt-[2px] flex-none text-[13px]" />
          <div class="text-[11.5px] text-ink-3 leading-[1.65]">
            迁移包来自另一台机器的「设置 → 导入与导出 → 导出」。导入只创建新的本地会话，不会覆盖已有对话，也不会把原 Agent 的原生会话 ID 带过来。
            如果你需要从本机 Claude Code、Codex 等各自的聊天记录直接导入，那需要另外的 Agent 适配，目前这里不读取它们。
          </div>
        </div>
      </div>
    </section>

    <!-- Import: choose options for selected conversations -->
    <template v-if="direction === 'import' && importStage === 'options' && inspection">
      <section class="flex-1 min-h-0 overflow-y-auto px-5 py-4">
        <div class="mx-auto max-w-[720px] flex flex-col gap-4">
          <div class="flex items-start gap-2">
            <button
              type="button"
              class="mt-[2px] inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 cursor-pointer hover:bg-hover hover:text-ink flex-none"
              aria-label="返回勾选列表"
              @click="backToImportBrowse"
            >
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 18l-6-6 6-6" /></svg>
            </button>
            <div class="min-w-0">
              <div class="text-[13.5px] fw-600 text-ink">导入选项</div>
              <div class="text-[11.5px] text-ink-3 mt-[2px]">
                将把 <span class="text-ink fw-560">{{ selectedImportItems.length }} 条</span>对话写入本机，全部使用新的本地 ID。
              </div>
            </div>
          </div>

          <section class="flex flex-col gap-2">
            <div class="text-[12px] fw-560 text-ink">导入后怎么用</div>
            <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <button
                type="button"
                class="text-left rounded-[11px] border border-solid p-3 cursor-pointer transition-all duration-140"
                :class="
                  continueImport
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                role="radio"
                :aria-checked="continueImport"
                @click="continueImport = true"
              >
                <div class="flex items-center gap-2">
                  <span class="inline-grid place-items-center w-3.5 h-3.5 rounded-full border border-solid flex-none" :class="continueImport ? 'border-ink-solid' : 'border-line-strong'">
                    <span v-if="continueImport" class="w-[7px] h-[7px] rounded-full bg-ink-solid" />
                  </span>
                  <span class="text-[12.5px] fw-580 text-ink">基于历史继续</span>
                  <span class="ml-auto text-[10px] px-1.5 leading-[17px] rounded-[5px] bg-ok-soft text-ok">推荐</span>
                </div>
                <div class="mt-1.5 text-[11.5px] text-ink-3 leading-[1.55]">
                  导入后可接着聊。第一次发送会携带最近最多 20 轮的摘要，这是一个新的 Agent 会话，不是原会话的逐字续接。
                </div>
              </button>
              <button
                type="button"
                class="text-left rounded-[11px] border border-solid p-3 cursor-pointer transition-all duration-140"
                :class="
                  !continueImport
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                role="radio"
                :aria-checked="!continueImport"
                @click="continueImport = false"
              >
                <div class="flex items-center gap-2">
                  <span class="inline-grid place-items-center w-3.5 h-3.5 rounded-full border border-solid flex-none" :class="!continueImport ? 'border-ink-solid' : 'border-line-strong'">
                    <span v-if="!continueImport" class="w-[7px] h-[7px] rounded-full bg-ink-solid" />
                  </span>
                  <span class="text-[12.5px] fw-580 text-ink">仅保存历史</span>
                </div>
                <div class="mt-1.5 text-[11.5px] text-ink-3 leading-[1.55]">
                  导入后用于查看和备份。之后再发送消息会开启一个不带这段前文的空白会话。
                </div>
              </button>
            </div>
          </section>

          <section v-if="missingCwdGroups.length" class="flex flex-col gap-2">
            <div class="flex items-center justify-between gap-2">
              <div class="text-[12px] fw-560 text-ink">工作目录映射</div>
              <div class="text-[11px] text-ink-3">这些原目录在本机不存在</div>
            </div>
            <div
              v-for="group in missingCwdGroups"
              :key="group.cwd"
              class="rounded-[10px] border border-solid border-line bg-hover px-3 py-2.5 flex items-center gap-2.5"
            >
              <FolderOpenOutlined class="text-ink-3 flex-none" />
              <div class="min-w-0 flex-1">
                <div class="text-[11.5px] text-ink-2 font-mono truncate" :title="group.cwd">{{ group.cwd }}</div>
                <div class="text-[11px] text-ink-3 mt-[2px]">
                  {{ group.count }} 条已选对话 ·
                  <span v-if="group.mapped" class="text-ok">已映射到 <span class="font-mono">{{ group.mapped }}</span></span>
                  <span v-else-if="continueImport" class="text-warn">继续前需要选择本机目录</span>
                  <span v-else>仅保存历史时可暂不映射，导入后保留原路径记录</span>
                </div>
              </div>
              <Button size="small" @click="openCwdPicker(group.cwd)">{{ group.mapped ? "更换目录" : "选择目录" }}</Button>
            </div>
            <div
              v-if="continueImport && unmappedCwdCount > 0"
              class="rounded-[9px] border border-solid border-warn bg-warn-soft px-3 py-2 text-[11.5px] text-warn leading-[1.55]"
            >
              还有 {{ unmappedCwdCount }} 个原目录没有映射。请为它们选择本机目录，或改用“仅保存历史”。这样不会让 Agent 在错误目录里继续执行。
            </div>
          </section>

          <section v-if="existingCwdGroups.length" class="flex flex-col gap-2">
            <div class="flex items-center justify-between gap-2">
              <div class="text-[12px] fw-560 text-ink">本机已存在的工作目录</div>
              <div class="text-[11px] text-ink-3">默认沿用原目录，也可改映射到其他目录</div>
            </div>
            <div
              v-for="group in existingCwdGroups"
              :key="group.cwd"
              class="rounded-[10px] border border-solid border-line bg-hover px-3 py-2.5 flex items-center gap-2.5"
            >
              <FolderOpenOutlined class="text-ink-3 flex-none" />
              <div class="min-w-0 flex-1">
                <div class="text-[11.5px] text-ink-2 font-mono truncate" :title="group.cwd">{{ group.cwd }}</div>
                <div class="text-[11px] text-ink-3 mt-[2px]">
                  {{ group.count }} 条已选对话 ·
                  <span v-if="group.mapped" class="text-ok">已改映射到 <span class="font-mono">{{ group.mapped }}</span></span>
                  <span v-else>将沿用本机同名目录</span>
                </div>
              </div>
              <div class="flex items-center gap-1.5 flex-none">
                <Button v-if="group.mapped" size="small" @click="clearCwdMapping(group.cwd)">恢复原目录</Button>
                <Button size="small" @click="openCwdPicker(group.cwd)">{{ group.mapped ? "更换目录" : "改映射" }}</Button>
              </div>
            </div>
          </section>

          <div class="rounded-[10px] bg-hover border border-solid border-line px-3 py-2.5 text-[11.5px] text-ink-3 leading-[1.6]">
            原文件的附件路径、工具输出和代码引用都会完整保留为历史文本；工作区里的文件本身不会被打包。需要文件的话，请另行迁移仓库。
          </div>
        </div>
      </section>
      <footer class="flex-none px-5 py-3 border-0 border-t border-solid border-line flex items-center gap-2 bg-modal">
        <Button size="small" @click="backToImportBrowse">上一步</Button>
        <div class="flex-1 text-[11px] text-ink-3 min-w-0 truncate">
          已选 {{ selectedImportItems.length }} 条 · 约 {{ formatTransferBytes(selectedBytes) }} · {{ continueImport ? "基于历史继续" : "仅保存历史" }}
        </div>
        <Button
          type="primary"
          size="small"
          :disabled="!canStartImport"
          :loading="startingImport"
          @click="startImport"
        >
          导入所选 {{ selectedImportItems.length }} 条
        </Button>
      </footer>
    </template>

    <!-- Shared picker: package import or local export candidates -->
    <template v-if="listActive">
      <div v-if="direction === 'import' && inspection" class="flex-none px-5 pt-3.5 flex items-start gap-2.5">
        <span class="w-8 h-8 rounded-[9px] bg-hover border border-solid border-line inline-grid place-items-center flex-none text-ink-2">
          <FileZipOutlined class="text-[15px]" />
        </span>
        <div class="min-w-0 flex-1">
          <div class="text-[12.5px] fw-560 text-ink truncate" :title="inspection.name">{{ inspection.name }}</div>
          <div class="text-[11px] text-ink-3 mt-[2px] truncate">
            {{ formatTransferDateTime(inspection.exportedAt) }} 导出 · x-chat {{ inspection.appVersion || "未知版本" }} ·
            {{ inspection.conversations.length }} 条会话 · {{ formatTransferBytes(inspection.size) }}
          </div>
        </div>
        <Button size="small" :disabled="uploading || picking" @click="resetImportFlow()">重新选择</Button>
      </div>
      <div v-else-if="direction === 'export'" class="flex-none px-5 pt-3.5 flex items-start gap-2.5">
        <div class="min-w-0 flex-1">
          <div class="text-[12.5px] fw-560 text-ink">选择要导出的会话</div>
          <div class="text-[11px] text-ink-3 mt-[2px] leading-[1.5]">
            导出会生成一个 <span class="font-mono">.xchat</span> 文件。列表只读取标题、大小等摘要，不会把所有聊天正文一次加载进来。
          </div>
        </div>
        <button
          type="button"
          class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-2 cursor-pointer text-[12px] px-1.5 py-1 rounded-[6px] flex-none hover:bg-hover hover:text-ink disabled:opacity-45"
          :disabled="loading"
          @click="loadCandidates"
        >
          <ReloadOutlined :spin="loading" /> 刷新
        </button>
      </div>

      <div class="flex-none px-5 pt-3 flex items-center gap-2">
        <Input
          v-model:value="query"
          size="small"
          allow-clear
          :placeholder="direction === 'import' ? '搜索包里的会话标题、Agent、目录…' : '搜索会话标题、Agent、目录…'"
          class="max-w-[310px]"
        >
          <template #prefix><SearchOutlined class="text-ink-3" /></template>
        </Input>
        <Checkbox v-if="direction === 'export'" v-model:checked="exportOnlyUsable" class="flex-none">
          <span class="text-[11.5px] text-ink-2">仅看可导出</span>
        </Checkbox>
        <span class="flex-1" />
        <span class="text-[11px] text-ink-3 whitespace-nowrap flex-none">{{ filteredItems.length }} 条</span>
      </div>

      <div class="flex-none flex items-center gap-1.5 px-5 py-2.5 overflow-x-auto xc-transfer-scrollbar">
        <button
          type="button"
          class="h-[25px] px-2.5 rounded-[7px] border border-solid text-[11.5px] whitespace-nowrap cursor-pointer transition-colors duration-120 inline-flex items-center gap-1.5 flex-none"
          :class="
            agentFilter === 'all'
              ? 'border-ink-solid bg-active text-ink fw-560'
              : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
          "
          @click="agentFilter = 'all'"
        >
          全部 <span class="text-[10.5px] font-mono opacity-65">{{ queryBaseItems.length }}</span>
        </button>
        <button
          v-for="chip in agentChips"
          :key="chip.key"
          type="button"
          class="h-[25px] px-2.5 rounded-[7px] border border-solid text-[11.5px] whitespace-nowrap cursor-pointer transition-colors duration-120 inline-flex items-center gap-1.5 flex-none"
          :class="
            agentFilter === chip.key
              ? 'border-ink-solid bg-active text-ink fw-560'
              : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
          "
          @click="agentFilter = chip.key"
        >
          <ProviderIcon :id="chip.agentId" :name="chip.label" :size="13" />
          {{ chip.label }} <span class="text-[10.5px] font-mono opacity-65">{{ chip.count }}</span>
        </button>
      </div>

      <div class="flex-1 min-h-0 relative border-0 border-t border-solid border-line">
        <div
          v-if="loading && !candidates.length"
          class="absolute inset-0 grid place-items-center text-ink-3 text-[12px] gap-2 content-center justify-items-center"
        >
          <Spin size="small" /> 正在读取会话列表…
        </div>
        <div v-else-if="direction === 'export' && loadError" class="absolute inset-0 grid place-items-center">
          <div class="text-center px-6">
            <div class="text-[12.5px] text-err">{{ loadError }}</div>
            <Button size="small" class="mt-3" @click="loadCandidates()">重试</Button>
          </div>
        </div>
        <div
          v-else-if="!currentItems.length"
          class="absolute inset-0 grid place-items-center"
        >
          <div class="text-center px-6 max-w-[380px]">
            <div class="w-10 h-10 mx-auto rounded-[12px] bg-hover border border-solid border-line inline-grid place-items-center text-ink-3">
              <FileZipOutlined />
            </div>
            <div class="mt-2.5 text-[12.5px] fw-560 text-ink">{{ direction === 'import' ? '这个迁移包里没有会话' : '还没有可以导出的会话' }}</div>
            <div class="mt-1 text-[11.5px] text-ink-3 leading-[1.55]">先创建一些普通对话，再回来导出。</div>
          </div>
        </div>
        <div
          v-else-if="!filteredItems.length"
          class="absolute inset-0 grid place-items-center"
        >
          <div class="text-center px-6 max-w-[360px]">
            <div class="text-[12.5px] fw-560 text-ink">没有匹配的会话</div>
            <div class="mt-1 text-[11.5px] text-ink-3 leading-[1.55]">
              试试换个关键词，或切回“全部”{{ direction === 'export' && exportOnlyUsable ? "，也可以取消“仅看可导出”" : "" }}。
            </div>
            <Button
              size="small"
              class="mt-3"
              @click="query = ''; agentFilter = 'all'; if (direction === 'export') exportOnlyUsable = false"
            >
              清除筛选
            </Button>
          </div>
        </div>
        <div
          v-else
          ref="viewport"
          class="absolute inset-0 overflow-y-auto overscroll-contain xc-transfer-scrollbar"
          @scroll.passive="onViewportScroll"
        >
          <div :style="{ height: `${virtual.totalHeight}px`, position: 'relative' }">
            <template v-for="entry in virtual.rows" :key="entry.row.key">
              <div
                v-if="entry.row.kind === 'group'"
                class="absolute left-0 right-0 px-5"
                :style="{ top: `${entry.top}px`, height: `${entry.row.height}px` }"
              >
                <div class="h-full flex items-center gap-2 border-0 border-b border-solid border-line bg-hover px-2.5">
                  <Checkbox
                    :checked="groupAllSelected(entry.row.items)"
                    :indeterminate="!groupAllSelected(entry.row.items) && groupSomeSelected(entry.row.items)"
                    :disabled="!entry.row.items.some(canSelect)"
                    :aria-label="`全选 ${entry.row.label}`"
                    @update:checked="(checked: any) => toggleGroup(rowGroupItems(entry.row), Boolean(checked))"
                  />
                  <ProviderIcon :id="entry.row.agentId" :name="entry.row.label" :size="14" />
                  <span class="text-[12px] fw-580 text-ink truncate">{{ entry.row.label }}</span>
                  <span class="text-[11px] text-ink-3 font-mono flex-none">{{ entry.row.items.length }} 条</span>
                  <span
                    v-if="groupSelectedCount(entry.row.items) > 0"
                    class="text-[10.5px] text-ink-2 bg-active border border-solid border-line rounded-[5px] px-1.5 leading-[17px] flex-none"
                  >
                    已选 {{ groupSelectedCount(entry.row.items) }}
                  </span>
                  <span class="flex-1" />
                  <span class="text-[10.5px] text-ink-3 hidden sm:inline">勾选本组</span>
                </div>
              </div>
              <div
                v-else
                class="absolute left-0 right-0 px-5"
                :style="{ top: `${entry.top}px`, height: `${entry.row.height}px` }"
              >
                <div
                  class="h-full flex items-center gap-2.5 border-0 border-b border-solid border-line transition-colors duration-120"
                  :class="[
                    !canSelect(entry.row.item) ? 'opacity-55' : 'hover:bg-hover',
                    currentSelected[entry.row.item.id] ? 'bg-active' : '',
                  ]"
                >
                  <Checkbox
                    :checked="Boolean(currentSelected[entry.row.item.id])"
                    :disabled="!canSelect(entry.row.item)"
                    :aria-label="`选择 ${entry.row.item.title}`"
                    class="flex-none"
                    @update:checked="(checked: any) => toggleItem(rowItem(entry.row), Boolean(checked))"
                  />
                  <span class="w-7 h-7 rounded-[8px] bg-modal border border-solid border-line inline-grid place-items-center flex-none">
                    <ProviderIcon
                      :id="entry.row.item.agentId"
                      :name="entry.row.item.agentName"
                      :size="15"
                    />
                  </span>
                  <div class="min-w-0 flex-1">
                    <div class="flex items-center gap-1.5 min-w-0">
                      <span class="text-[12.5px] fw-560 text-ink truncate" :title="entry.row.item.title">{{ entry.row.item.title }}</span>
                      <span
                        v-if="entry.row.item.archived"
                        class="text-[10px] text-ink-3 bg-hover border border-solid border-line rounded-[4px] px-1 leading-[16px] flex-none"
                      >
                        已归档
                      </span>
                      <span
                        v-if="entry.row.item.botName"
                        class="text-[10px] text-ink-3 bg-hover border border-solid border-line rounded-[4px] px-1 leading-[16px] flex-none max-w-[110px] truncate"
                        :title="`Bot：${entry.row.item.botName}`"
                      >
                        Bot · {{ entry.row.item.botName }}
                      </span>
                      <span
                        v-if="entry.row.item.agentAvailable === false"
                        class="text-[10px] text-warn bg-warn-soft border border-solid border-warn rounded-[4px] px-1 leading-[16px] flex-none"
                      >
                        未安装 · 仅可查看
                      </span>
                      <span
                        v-else-if="direction === 'import' && entry.row.item.cwd && entry.row.item.cwdAvailable === false"
                        class="text-[10px] text-warn bg-warn-soft border border-solid border-warn rounded-[4px] px-1 leading-[16px] flex-none"
                      >
                        目录需映射
                      </span>
                      <span
                        v-else-if="direction === 'export' && entry.row.item.exportable === false"
                        class="text-[10px] text-warn bg-warn-soft border border-solid border-warn rounded-[4px] px-1 leading-[16px] flex-none"
                      >
                        暂不可导出
                      </span>
                    </div>
                    <div class="mt-[3px] text-[11px] text-ink-3 leading-[1.35] truncate flex items-center gap-1.5 min-w-0">
                      <span v-if="entry.row.item.reason" class="text-err truncate">{{ entry.row.item.reason }}</span>
                      <template v-else>
                        <span class="truncate">{{ entry.row.item.preview || "（还没有用户消息）" }}</span>
                        <span v-if="entry.row.item.cwd" class="opacity-60 truncate font-mono hidden md:inline" :title="entry.row.item.cwd">· {{ entry.row.item.cwd }}</span>
                      </template>
                    </div>
                  </div>
                  <div class="flex-none text-right leading-tight min-w-[86px]">
                    <div class="text-[10.5px] text-ink-3 font-mono">{{ formatTransferDate(entry.row.item.updatedAt) }}</div>
                    <div class="mt-[4px] flex items-center justify-end gap-2">
                      <span class="text-[10.5px] text-ink-3 font-mono">{{ formatTransferBytes(entry.row.item.bytes) }}</span>
                      <button
                        type="button"
                        class="border-0 bg-transparent p-0 text-[11px] text-ink-2 cursor-pointer rounded-[4px] px-1 py-0.5 hover:bg-active hover:text-ink"
                        @click.stop="openPreview(entry.row.item)"
                      >
                        查看
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            </template>
          </div>
          <div class="h-2" />
        </div>
      </div>

      <footer class="flex-none px-5 py-3 border-0 border-t border-solid border-line flex items-center gap-2.5 bg-modal">
        <div class="text-[12px] text-ink-2 min-w-0 truncate">
          <template v-if="selectedCount">
            已选 <span class="fw-600 text-ink">{{ selectedCount }}</span> 条
            <span class="text-ink-3"> · 约 {{ formatTransferBytes(selectedBytes) }}</span>
            <span v-if="agentFilter !== 'all'" class="text-ink-3"> · {{ agentFilterLabel() }}</span>
          </template>
          <template v-else>
            <span class="text-ink-3">未选择会话 · 默认不勾选任何记录</span>
          </template>
        </div>
        <button
          v-if="selectedCount"
          type="button"
          class="border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer px-1.5 py-1 rounded-[5px] hover:bg-hover hover:text-ink flex-none"
          @click="clearSelection"
        >
          清空
        </button>
        <span class="flex-1" />
        <Button
          v-if="direction === 'import'"
          type="primary"
          size="small"
          :disabled="!selectedCount"
          @click="goImportOptions"
        >
          下一步
        </Button>
        <Button
          v-else
          type="primary"
          size="small"
          :disabled="!selectedCount || startingExport"
          :loading="startingExport"
          @click="startExport"
        >
          导出所选
        </Button>
      </footer>
    </template>

    <!-- Import/export job progress and result -->
    <section v-if="jobVisible && activeJob" class="flex-1 min-h-0 overflow-y-auto px-5 py-5">
      <div class="mx-auto max-w-[720px] flex flex-col gap-3.5">
        <div class="rounded-[13px] border border-solid border-line bg-hover p-4">
          <div class="flex items-start gap-3">
            <span
              class="w-9 h-9 rounded-[10px] border border-solid inline-grid place-items-center flex-none bg-modal"
              :class="
                activeJob.status === 'done' && !jobHasFailures
                  ? 'border-ok text-ok'
                  : activeJob.status === 'running'
                    ? 'border-line text-ink-2'
                    : 'border-warn text-warn'
              "
            >
              <Spin v-if="activeJob.status === 'running'" size="small" />
              <CheckCircleOutlined v-else-if="activeJob.status === 'done' && !jobHasFailures" class="text-[17px]" />
              <WarningOutlined v-else class="text-[16px]" />
            </span>
            <div class="min-w-0 flex-1">
              <div class="text-[13.5px] fw-600 text-ink">{{ jobTitle }}</div>
              <div class="mt-1 text-[11.5px] text-ink-3 leading-[1.55]">
                {{ activeJob.error || activeJob.message || (activeJob.status === "running" ? "任务正在后台运行…" : "") }}
              </div>
            </div>
          </div>

          <div v-if="activeJob.status === 'running'" class="mt-4">
            <div class="h-[6px] rounded-full bg-active overflow-hidden">
              <div
                class="h-full rounded-full bg-ink-solid transition-[width] duration-200"
                :style="{ width: `${Math.max(3, Math.min(100, activeJob.percent))}%` }"
              />
            </div>
            <div class="mt-2 flex items-center gap-2 text-[11px] text-ink-3">
              <span class="font-mono">{{ activeJob.completed }}/{{ activeJob.total }} · {{ activeJob.percent }}%</span>
              <span v-if="activeJob.current" class="truncate">· {{ activeJob.current }}</span>
              <span class="flex-1" />
              <span class="hidden sm:inline">可以关闭设置，任务会在后台继续</span>
            </div>
            <div class="mt-3 flex items-center gap-2">
              <Button size="small" :loading="cancelling" @click="cancelJob">
                <template #icon><StopOutlined /></template>
                {{ cancelling ? "正在停止…" : "停止后续任务" }}
              </Button>
              <span class="text-[10.5px] text-ink-3">当前正在处理的一条会先完成，已完成的不会回滚</span>
            </div>
          </div>

          <div v-if="activeJob.kind === 'export' && activeJob.status === 'done'" class="mt-4 pt-3.5 border-0 border-t border-dashed border-line">
            <div class="rounded-[10px] border border-solid border-line bg-modal px-3 py-3 flex items-center gap-2.5">
              <span class="w-8 h-8 rounded-[8px] bg-hover inline-grid place-items-center flex-none text-ink-2">
                <FileZipOutlined class="text-[15px]" />
              </span>
              <div class="min-w-0 flex-1">
                <div class="text-[12px] fw-560 text-ink truncate" :title="activeJob.fileName">{{ activeJob.fileName }}</div>
                <div class="mt-[2px] text-[11px] text-ink-3 font-mono">
                  {{ formatTransferBytes(activeJob.fileSize || 0) }} · {{ exportedCount }} 条会话
                </div>
              </div>
              <Button
                type="primary"
                size="small"
                :loading="saving"
                :disabled="!activeJob.downloadToken || Boolean(savedPath)"
                @click="saveExportArchive"
              >
                <template #icon><CloudDownloadOutlined /></template>
                {{ saving ? "正在准备…" : savedPath ? (nativeFiles ? "已保存" : "已下载") : nativeFiles ? "保存到…" : "下载迁移包" }}
              </Button>
            </div>
            <div v-if="saving && !nativeFiles" class="mt-3">
              <div class="h-[5px] rounded-full bg-active overflow-hidden">
                <div class="h-full rounded-full bg-ink-solid transition-[width] duration-120" :style="{ width: `${Math.max(3, savePercent)}%` }" />
              </div>
              <div class="mt-1.5 text-[11px] text-ink-3 font-mono">正在读取迁移包 {{ savePercent }}%</div>
            </div>
            <div v-if="savedPath" class="mt-2.5 rounded-[8px] bg-ok-soft px-2.5 py-2 text-[11.5px] text-ok break-all">
              已保存：<span class="font-mono">{{ savedPath }}</span>
            </div>
            <div v-if="savedError" class="mt-2.5 text-[11.5px] text-err">{{ savedError }}</div>
            <div class="mt-2 text-[11px] text-ink-3 leading-[1.55]">
              文件未加密，包含完整聊天内容与工具输出；请按敏感文件保管。导出文件保存在本机临时位置，应用退出后会清理，下载或保存后可继续创建新的导出。
            </div>
          </div>
        </div>

        <div v-if="activeJob.importedTitles?.length" class="rounded-[11px] border border-solid border-line bg-modal px-3.5 py-3">
          <div class="text-[12px] fw-560 text-ink">导入结果</div>
          <div class="mt-2 flex flex-col gap-1.5">
            <div
              v-for="(title, i) in activeJob.importedTitles"
              :key="activeJob.importedIds?.[i] || `${title}-${i}`"
              class="flex items-center gap-2 text-[11.5px] text-ink-2 min-w-0"
            >
              <CheckCircleOutlined class="text-ok flex-none" />
              <span class="truncate" :title="title">{{ title }}</span>
            </div>
          </div>
        </div>

        <div v-if="activeJob.failures?.length" class="rounded-[11px] border border-solid border-err bg-err-soft px-3.5 py-3">
          <div class="text-[12px] fw-560 text-err">有 {{ activeJob.failures.length }} 条没有完成</div>
          <div class="mt-2 flex flex-col gap-2">
            <div v-for="failure in activeJob.failures" :key="`${failure.id}-${failure.error}`" class="min-w-0">
              <div class="text-[11.5px] fw-560 text-ink truncate">{{ failure.title || failure.id }}</div>
              <div class="mt-[2px] text-[11px] text-err leading-[1.5] break-words">{{ failure.error }}</div>
            </div>
          </div>
        </div>

        <div class="flex items-center gap-2 flex-wrap">
          <template v-if="activeJob.kind === 'import'">
            <Button v-if="activeJob.status === 'done' && activeJob.importedIds?.length" type="primary" size="small" @click="openImportedConversation(activeJob.importedIds[0])">
              打开第一条导入的对话
            </Button>
            <Button v-if="activeJob.status !== 'running'" size="small" @click="continueImportAfter">继续导入</Button>
          </template>
          <template v-else>
            <Button v-if="activeJob.status !== 'running'" size="small" @click="continueExportAfter">继续导出</Button>
          </template>
          <span class="flex-1" />
          <span v-if="activeJob.kind === 'import' && activeJob.status === 'done'" class="text-[11px] text-ink-3">新会话已出现在侧边栏，并带有导入来源标记</span>
        </div>
      </div>
    </section>

    <FolderPicker v-model:open="cwdPickerOpen" @pick="onCwdPicked" />

    <!-- Lazy transcript preview -->
    <Modal
      v-model:open="previewOpen"
      :width="680"
      centered
      :footer="null"
      :title="previewTitle"
      wrap-class-name="xc-settings-modal"
      destroy-on-close
    >
      <div class="min-h-[150px] max-h-[460px] overflow-y-auto xc-transfer-scrollbar">
        <div v-if="previewLoading" class="h-[180px] grid place-items-center">
          <Spin size="small" />
        </div>
        <div v-else-if="previewError" class="rounded-[10px] border border-solid border-err bg-err-soft px-3.5 py-3 text-[12px] text-err">
          {{ previewError }}
        </div>
        <template v-else-if="preview">
          <div class="flex items-center gap-2 flex-wrap text-[11.5px] text-ink-3 pb-3 border-0 border-b border-solid border-line">
            <ProviderIcon :id="preview.agentId" :name="preview.agentName" :size="14" />
            <span class="text-ink-2">{{ preview.agentName || preview.agentId || "未知 Agent" }}</span>
            <span>· 共 {{ preview.turnCount }} 轮对话</span>
            <span v-if="preview.truncated">· 只预览最近 6 轮</span>
            <span v-if="preview.cwd" class="font-mono truncate max-w-full" :title="preview.cwd">· {{ preview.cwd }}</span>
          </div>
          <div v-if="!preview.messages.length" class="py-10 text-center text-[12px] text-ink-3">这条对话里没有可预览的消息</div>
          <div v-else class="flex flex-col gap-3 pt-3.5">
            <div v-for="(msg, i) in preview.messages" :key="i" class="flex flex-col gap-1">
              <div class="text-[11px] fw-560" :class="msg.role === 'user' ? 'text-ink-2' : 'text-ink-3'">
                {{ msg.role === "user" ? "用户" : `助手${msg.agentName ? ` · ${msg.agentName}` : ""}` }}
              </div>
              <div
                class="rounded-[10px] border border-solid px-3 py-2 text-[12px] leading-[1.65] whitespace-pre-wrap break-words select-text"
                :class="
                  msg.role === 'user'
                    ? 'border-line bg-hover text-ink'
                    : 'border-line bg-modal text-ink-2'
                "
              >{{ msg.text }}</div>
            </div>
          </div>
          <div class="mt-4 pt-2.5 border-0 border-t border-dashed border-line text-[11px] text-ink-3 leading-[1.55]">
            这里只显示摘要和消息节选；完整记录仍保留在迁移包或本地会话中，导入后会在对话页完整回放。
          </div>
        </template>
        <div v-if="!previewLoading && !previewError && !preview" class="py-10 text-center text-[12px] text-ink-3">暂无预览</div>
      </div>
    </Modal>
  </div>
</template>

<style scoped>
.xc-transfer-scrollbar {
  scrollbar-width: thin;
  scrollbar-color: var(--border-strong, rgba(127, 127, 127, 0.25)) transparent;
}
.xc-transfer-scrollbar::-webkit-scrollbar {
  width: 6px;
  height: 6px;
}
.xc-transfer-scrollbar::-webkit-scrollbar-thumb {
  background: var(--border-strong, rgba(127, 127, 127, 0.25));
  border-radius: 999px;
}
.xc-transfer-scrollbar::-webkit-scrollbar-track {
  background: transparent;
}
</style>
