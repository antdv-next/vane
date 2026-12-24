<script setup lang="ts">
import {
  BulbOutlined,
  CheckCircleOutlined,
  CheckOutlined,
  CloseOutlined,
  CloudDownloadOutlined,
  CloudUploadOutlined,
  CodeOutlined,
  CopyOutlined,
  DownOutlined,
  ExportOutlined,
  FileZipOutlined,
  FolderOpenOutlined,
  ImportOutlined,
  InfoCircleOutlined,
  LaptopOutlined,
  ReloadOutlined,
  SearchOutlined,
  StopOutlined,
  ToolOutlined,
  WarningOutlined,
} from "@antdv-next/icons";
import { Button, Checkbox, Input, Modal, Spin, message } from "antdv-next";
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { api, inApp } from "../api";
import { isRemoteActive } from "../remote/hosts";
import { select, store } from "../store";
import type {
  ExternalSessionSummary,
  TransferAgentSource,
  TransferCandidate,
  TransferExportTarget,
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
import TextBlock from "./TextBlock.vue";

type Direction = "import" | "export";
type ImportMode = "agent" | "zip";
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
  sourceId?: string;
  nativeId?: string;
}

const direction = ref<Direction>("import");
const importMode = ref<ImportMode>("agent");
const importStage = ref<ImportStage>("browse");
const exportStage = ref<ExportStage>("browse");
const exportTarget = ref<TransferExportTarget>("claude-code");

const features = ref<TransferFeatures | null>(null);
const candidates = ref<TransferCandidate[]>([]);
const inspection = ref<TransferInspection | null>(null);

const externalSources = ref<TransferAgentSource[]>([]);
const externalSessions = ref<ExternalSessionSummary[]>([]);
const externalLoading = ref(false);
const externalError = ref("");

const initializing = ref(true);
const loading = ref(false);
const loadError = ref("");
const query = ref("");
const agentFilter = ref("all");
const exportOnlyUsable = ref(false);

const agentImportSelected = reactive<Record<string, true>>({});
const zipImportSelected = reactive<Record<string, true>>({});
const exportSelected = reactive<Record<string, true>>({});

const currentSelected = computed(() => {
  if (direction.value === "export") return exportSelected;
  return importMode.value === "agent" ? agentImportSelected : zipImportSelected;
});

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

const importJob = ref<TransferJob | null>(null);
const exportJob = ref<TransferJob | null>(null);
const activeJob = computed(() => (direction.value === "import" ? importJob.value : exportJob.value));
const cancelling = ref(false);
const saving = ref(false);
const savePercent = ref(0);
const savedPath = ref("");
const savedError = ref("");
const copiedCmd = ref("");

const cwdPickerOpen = ref(false);
const cwdPickerTarget = ref("");
const cwdMap = reactive<Record<string, string>>({});
const continueImport = ref(true);
const importTargetAgentId = ref("");

const viewport = ref<HTMLElement | null>(null);
const scrollTop = ref(0);
const viewportHeight = ref(320);
let resizeObserver: ResizeObserver | null = null;
let observedViewport: HTMLElement | null = null;

const nativeFiles = computed(() => Boolean(features.value?.nativeFiles && inApp && !isRemoteActive()));
const canRevealLocal = computed(() => Boolean(inApp && !isRemoteActive()));

const agentImportItems = computed<TransferPickView[]>(() => externalSessions.value);
const zipImportItems = computed<TransferPickView[]>(() => inspection.value?.conversations ?? []);
const importItems = computed<TransferPickView[]>(() =>
  importMode.value === "agent" ? agentImportItems.value : zipImportItems.value,
);
const exportItems = computed<TransferPickView[]>(() => candidates.value);
const currentItems = computed<TransferPickView[]>(() =>
  direction.value === "import" ? importItems.value : exportItems.value,
);

const availableTargetAgents = computed(() =>
  store.agents.filter((a) => !a.disabled && a.available),
);

const EXPORT_TARGET_META: Record<TransferExportTarget, { name: string; shortHint: string; isZip: boolean }> = {
  "claude-code": { name: "Claude Code", shortHint: "claude --resume", isZip: false },
  codex: { name: "Codex", shortHint: "codex resume", isZip: false },
  pi: { name: "Pi", shortHint: "pi --session", isZip: false },
  "oh-my-pi": { name: "Oh My Pi", shortHint: "omp --session", isZip: false },
  codebuddy: { name: "CodeBuddy", shortHint: "codebuddy --resume", isZip: false },
  qoder: { name: "Qoder", shortHint: "qodercli --resume", isZip: false },
  "command-code": { name: "Command Code", shortHint: "command-code --resume", isZip: false },
  zip: { name: ".xchat 迁移包", shortHint: "跨设备 ZIP 归档", isZip: true },
};

function exportTargetName(target?: string): string {
  if (!target || target === "zip") return "迁移包";
  return EXPORT_TARGET_META[target as TransferExportTarget]?.name || target;
}

const sortedExternalSources = computed(() => {
  return [...externalSources.value].sort((a, b) => {
    const aHas = a.sessionCount > 0 ? 1 : 0;
    const bHas = b.sessionCount > 0 ? 1 : 0;
    if (aHas !== bHas) return bHas - aHas;
    if (a.sessionCount !== b.sessionCount) return b.sessionCount - a.sessionCount;
    const aDet = a.detected ? 1 : 0;
    const bDet = b.detected ? 1 : 0;
    if (aDet !== bDet) return bDet - aDet;
    return 0;
  });
});

const exportTargetOptions = computed(() => {
  const srcById = new Map(externalSources.value.map((s) => [s.id, s]));
  const nativeIds: TransferExportTarget[] = [
    "claude-code",
    "codex",
    "pi",
    "oh-my-pi",
    "codebuddy",
    "qoder",
    "command-code",
  ];
  const nativeOpts = nativeIds
    .map((id) => ({
      id,
      name: EXPORT_TARGET_META[id].name,
      shortHint: EXPORT_TARGET_META[id].shortHint,
      detected: srcById.get(id)?.detected ?? false,
      isZip: false,
    }))
    .sort((a, b) => Number(b.detected) - Number(a.detected));
  return [
    ...nativeOpts,
    {
      id: "zip" as TransferExportTarget,
      name: EXPORT_TARGET_META.zip.name,
      shortHint: EXPORT_TARGET_META.zip.shortHint,
      detected: true,
      isZip: true,
    },
  ];
});

const exportActionLabel = computed(() => {
  if (exportTarget.value === "zip") return "打包为 .xchat";
  return `导出到 ${exportTargetName(exportTarget.value)}`;
});

// Stable sidebar agent groups for Export & ZIP import (not collapsed by search query)
const exportSidebarAgents = computed(() => {
  const base = exportOnlyUsable.value
    ? candidates.value.filter((item) => item.exportable !== false)
    : candidates.value;
  return groupTransferItems(base).map((group) => ({
    key: group.key,
    label: group.label,
    agentId: group.items[0]?.agentId ?? "",
    count: group.items.length,
  }));
});

const zipSidebarAgents = computed(() =>
  groupTransferItems(zipImportItems.value).map((group) => ({
    key: group.key,
    label: group.label,
    agentId: group.items[0]?.agentId ?? "",
    count: group.items.length,
  })),
);

const queryBaseItems = computed(() => {
  const source =
    direction.value === "export" && exportOnlyUsable.value
      ? currentItems.value.filter((item) => item.exportable !== false)
      : currentItems.value;
  return source.filter((item) => transferMatchesQuery(item, query.value));
});

const filteredItems = computed(() => filterTransferItems(queryBaseItems.value, "", agentFilter.value));
const rows = computed(() =>
  buildTransferRows(filteredItems.value, agentFilter.value === "all"),
);
const virtual = computed(() => visibleTransferRows(rows.value, scrollTop.value, viewportHeight.value));

watch([direction, importMode, query, agentFilter, exportOnlyUsable], () => {
  resetScroll();
});

const rightHeaderTitle = computed(() => {
  if (direction.value === "import") {
    if (importMode.value === "zip") {
      return inspection.value?.name || ".xchat 迁移包";
    }
    if (agentFilter.value === "all") return "全部本机 Agent 会话";
    return externalSources.value.find((s) => s.id === agentFilter.value)?.name || "本机 Agent 会话";
  }
  const targetName = exportTargetOptions.value.find((t) => t.id === exportTarget.value)?.name || "";
  if (agentFilter.value === "all") return `导出到 ${targetName}`;
  const filterName = exportSidebarAgents.value.find((c) => c.key === agentFilter.value)?.label || "";
  return filterName ? `${filterName} · 导出到 ${targetName}` : `导出到 ${targetName}`;
});

const selectedIDs = computed(() => selectedTransferIDs(currentSelected.value));
const selectedCount = computed(() => selectedIDs.value.length);
const selectedItems = computed(() => currentItems.value.filter((item) => currentSelected.value[item.id]));
const selectedBytes = computed(() => selectedItems.value.reduce((sum, item) => sum + (Number(item.bytes) || 0), 0));
const selectedImportItems = computed(() => importItems.value.filter((item) => currentSelected.value[item.id]));

const listActive = computed(() => {
  if (direction.value === "export") return exportStage.value === "browse";
  if (importStage.value !== "browse") return false;
  return importMode.value === "agent" || Boolean(inspection.value);
});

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
    mapped: cwdMap[cwd] || "",
  }));
});

const unmappedCwdCount = computed(() => missingCwdGroups.value.filter((g) => !g.mapped).length);
const canStartImport = computed(
  () =>
    selectedImportItems.value.length > 0 &&
    !startingImport.value &&
    !(continueImport.value && unmappedCwdCount.value > 0),
);

const exportedCount = computed(() => {
  const j = activeJob.value;
  if (!j) return 0;
  if (j.exportedSessions?.length) return j.exportedSessions.length;
  return Math.max(0, j.total - (j.failures?.length || 0));
});

const isAgentExportJob = computed(() => {
  const j = activeJob.value;
  return Boolean(j && j.kind === "export" && j.target && j.target !== "zip");
});

const jobHasFailures = computed(() => Boolean(activeJob.value?.failures?.length));
const jobTitle = computed(() => {
  const j = activeJob.value;
  if (!j) return "";
  if (j.kind === "import") {
    if (j.status === "running") return j.source === "agent" ? "正在从本机 Agent 导入" : "正在导入迁移包";
    if (j.status === "done" && jobHasFailures.value) return "部分导入完成";
    if (j.status === "done") return "导入完成";
    if (j.status === "cancelled") return "已取消导入";
    return "导入失败";
  }
  const targetLabel = exportTargetName(j.target);
  if (j.status === "running") return j.target && j.target !== "zip" ? `正在导出到 ${targetLabel}` : "正在生成迁移包";
  if (j.status === "done" && jobHasFailures.value) return "部分导出完成";
  if (j.status === "done") return j.target && j.target !== "zip" ? `已导出到 ${targetLabel}` : "迁移包已生成";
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

function selectImportAgentSource(sourceId: string) {
  importMode.value = "agent";
  agentFilter.value = sourceId;
  if (importStage.value !== "job" || importJob.value?.status !== "running") {
    importStage.value = "browse";
  }
  if (!externalSessions.value.length && !externalLoading.value) {
    void loadExternalSessions();
  } else {
    nextTick(observeViewport);
  }
}

function selectImportZipMode(filterKey = "all") {
  importMode.value = "zip";
  agentFilter.value = filterKey;
  if (importStage.value !== "job" || importJob.value?.status !== "running") {
    importStage.value = inspection.value ? "browse" : "pick";
  }
  nextTick(observeViewport);
}

function selectExportTarget(target: TransferExportTarget) {
  exportTarget.value = target;
  if (exportStage.value === "job" && exportJob.value?.status !== "running") {
    exportStage.value = "browse";
    nextTick(observeViewport);
  }
}

function selectExportAgentFilter(key: string) {
  agentFilter.value = key;
  if (exportStage.value === "job" && exportJob.value?.status !== "running") {
    exportStage.value = "browse";
    nextTick(observeViewport);
  }
}

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

async function loadExternalSessions() {
  externalLoading.value = true;
  externalError.value = "";
  try {
    const res = await api.listExternalSessions("all");
    externalSources.value = res.sources ?? [];
    externalSessions.value = res.sessions ?? [];
    const valid = new Set(externalSessions.value.map((s) => s.id));
    for (const id of Object.keys(agentImportSelected)) {
      if (!valid.has(id)) delete agentImportSelected[id];
    }
    await nextTick();
    observeViewport();
  } catch (e) {
    externalError.value = errorText(e);
  } finally {
    externalLoading.value = false;
  }
}

async function loadCandidates() {
  loading.value = true;
  loadError.value = "";
  try {
    const list = await api.listTransferCandidates();
    candidates.value = list;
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

function resetZipImportFlow() {
  discardInspectionSource();
  for (const id of Object.keys(zipImportSelected)) delete zipImportSelected[id];
  for (const key of Object.keys(cwdMap)) delete cwdMap[key];
  continueImport.value = true;
  query.value = "";
  agentFilter.value = "all";
  uploadError.value = "";
  uploadPercent.value = 0;
  importMode.value = "zip";
  importStage.value = "pick";
}

function resetImportAfterJob() {
  for (const id of Object.keys(agentImportSelected)) delete agentImportSelected[id];
  for (const id of Object.keys(zipImportSelected)) delete zipImportSelected[id];
  for (const key of Object.keys(cwdMap)) delete cwdMap[key];
  continueImport.value = true;
  importTargetAgentId.value = "";
  query.value = "";
  agentFilter.value = "all";
  if (importMode.value === "agent") {
    importStage.value = "browse";
    void loadExternalSessions();
  } else {
    resetZipImportFlow();
  }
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
  if (next === "export") {
    void loadCandidates();
  } else if (importMode.value === "agent" && importStage.value === "browse" && !externalSessions.value.length) {
    void loadExternalSessions();
  }
}

function loadInspection(insp: TransferInspection) {
  discardInspectionSource();
  inspection.value = insp;
  for (const id of Object.keys(zipImportSelected)) delete zipImportSelected[id];
  for (const key of Object.keys(cwdMap)) delete cwdMap[key];
  continueImport.value = true;
  query.value = "";
  agentFilter.value = "all";
  importMode.value = "zip";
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
  if (!canStartImport.value) return;
  startingImport.value = true;
  try {
    let job: TransferJob;
    if (importMode.value === "agent") {
      job = await api.startExternalImport({
        ids: selectedImportItems.value.map((item) => item.id),
        continue: continueImport.value,
        targetAgentId: importTargetAgentId.value || undefined,
        cwdMap: { ...cwdMap },
      });
    } else {
      if (!inspection.value) return;
      job = await api.startTransferImport({
        token: inspection.value.token,
        ids: selectedImportItems.value.map((item) => item.id),
        continue: continueImport.value,
        cwdMap: { ...cwdMap },
      });
      pendingImportCleanupJobId = job.id;
    }
    adoptJob(job);
    if (
      pendingImportCleanupJobId &&
      importJob.value?.id === pendingImportCleanupJobId &&
      importJob.value.status !== "running"
    ) {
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
    const job = await api.startTransferExport({
      ids: selectedIDs.value,
      target: exportTarget.value,
    });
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

async function openImportedConversation(id: string) {
  store.settingsOpen = false;
  await select(id);
}

async function copyResumeCommand(cmd: string) {
  try {
    await navigator.clipboard.writeText(cmd);
    copiedCmd.value = cmd;
    message.success("已复制恢复命令");
    setTimeout(() => {
      if (copiedCmd.value === cmd) copiedCmd.value = "";
    }, 2000);
  } catch {
    message.error("复制失败，请手动复制");
  }
}

async function revealExportedFile(path: string) {
  try {
    await api.reveal(path);
  } catch (e) {
    message.error(errorText(e));
  }
}

async function openPreview(item: TransferPickView) {
  previewTitle.value = item.title;
  previewOpen.value = true;
  previewLoading.value = true;
  preview.value = null;
  previewError.value = "";
  try {
    let res: TransferPreview;
    if (direction.value === "import" && importMode.value === "agent") {
      res = await api.previewExternalSession(item.id);
    } else {
      res = await api.previewTransferConversation({
        conversationId: item.id,
        package: direction.value === "import",
        token: direction.value === "import" ? inspection.value?.token : undefined,
      });
    }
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
  a.download = fileName || "vane-export.xchat";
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
      if (!path) return;
      savedPath.value = path;
      await api.discardTransferArchive(token).catch(() => {});
      message.success("迁移包已保存");
    } else {
      const fileName = job.fileName || "vane-export.xchat";
      const picker = (window as unknown as { showSaveFilePicker?: TransferSavePicker }).showSaveFilePicker;
      let writable: TransferWritable | null = null;
      if (typeof picker === "function") {
        try {
          const handle = await picker({
            suggestedName: fileName,
            types: [{ description: "Vane 会话迁移包", accept: { "application/zip": [".xchat"] } }],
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
      void loadExternalSessions();
    }
  },
);

watch([importStage, exportStage, importMode, direction], async () => {
  await nextTick();
  observeViewport();
});

watch(viewport, observeViewport);

onMounted(async () => {
  window.addEventListener("keydown", onGlobalKeydown);
  try {
    const [feat, jobs] = await Promise.all([api.transferFeatures(), api.listTransferJobs()]);
    features.value = feat;
    const latestImport = jobs.find((job) => job.kind === "import");
    const latestExport = jobs.find((job) => job.kind === "export");
    importJob.value = latestImport ?? null;
    exportJob.value = latestExport ?? null;
    if (latestImport?.status === "running") importStage.value = "job";
    if (latestExport?.status === "running") exportStage.value = "job";
    await Promise.all([loadExternalSessions(), loadCandidates()]);
  } catch (e) {
    const msg = errorText(e);
    if (!externalError.value) externalError.value = msg;
    if (!loadError.value) loadError.value = msg;
  } finally {
    initializing.value = false;
  }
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
    <!-- Top bar: direction switch -->
    <div class="flex-none px-4 py-2.5 border-0 border-b border-solid border-line flex items-center gap-3">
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
      <div class="text-[11.5px] text-ink-3 leading-[1.45] min-w-0 flex-1 truncate">
        <template v-if="direction === 'import'">
          从左侧选择本机 Agent 或 .xchat 迁移包，在右侧勾选要导入的会话
        </template>
        <template v-else>
          在左侧选择导出目标与筛选来源，在右侧勾选要导出的 Vane 会话
        </template>
      </div>
      <button
        type="button"
        class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-2 cursor-pointer text-[11.5px] px-2 py-1 rounded-[6px] flex-none hover:bg-hover hover:text-ink disabled:opacity-45"
        :disabled="initializing || (direction === 'import' ? externalLoading : loading)"
        @click="direction === 'import' ? loadExternalSessions() : loadCandidates()"
      >
        <ReloadOutlined :spin="direction === 'import' ? externalLoading : loading" />
        {{ direction === "import" ? "重新扫描" : "刷新" }}
      </button>
    </div>

    <!-- Master-Detail Split Body: Left Agent/Source/Target Rail + Right Records Pane -->
    <div class="flex-1 min-h-0 flex">
      <!-- Left Sidebar -->
      <aside class="w-[172px] flex-none border-0 border-r border-solid border-line bg-hover/40 flex flex-col min-h-0 overflow-y-auto xc-transfer-scrollbar p-2 gap-3">
        <!-- Import sidebar -->
        <template v-if="direction === 'import'">
          <div class="flex flex-col gap-1">
            <div class="px-2 pb-1 text-[10.5px] fw-600 tracking-[0.04em] text-ink-3 uppercase">
              本机 Agent
            </div>
            <button
              type="button"
              class="w-full text-left px-2.5 py-2 rounded-[9px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
              :class="
                importMode === 'agent' && agentFilter === 'all'
                  ? 'border-line-strong bg-modal text-ink fw-580 shadow-card'
                  : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
              "
              @click="selectImportAgentSource('all')"
            >
              <span class="w-6 h-6 rounded-[7px] bg-hover border border-solid border-line inline-grid place-items-center flex-none text-ink-2">
                <LaptopOutlined class="text-[12px]" />
              </span>
              <span class="text-[12px] truncate flex-1">全部本机</span>
              <span class="text-[10.5px] font-mono text-ink-3 flex-none">{{ externalSessions.length }}</span>
            </button>

            <button
              v-for="src in sortedExternalSources"
              :key="src.id"
              type="button"
              class="w-full text-left px-2.5 py-2 rounded-[9px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
              :class="[
                importMode === 'agent' && agentFilter === src.id
                  ? 'border-line-strong bg-modal text-ink fw-580 shadow-card'
                  : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink',
                !src.detected && src.sessionCount === 0 && !(importMode === 'agent' && agentFilter === src.id) ? 'opacity-65' : '',
              ]"
              @click="selectImportAgentSource(src.id)"
            >
              <span class="w-6 h-6 rounded-[7px] bg-modal border border-solid border-line inline-grid place-items-center flex-none">
                <ProviderIcon :id="src.id" :name="src.name" :size="14" />
              </span>
              <div class="min-w-0 flex-1">
                <div class="text-[12px] truncate leading-tight">{{ src.name }}</div>
                <div v-if="!src.detected && src.sessionCount === 0" class="text-[10px] text-ink-3 mt-[2px] truncate">
                  未检测到
                </div>
              </div>
              <span
                class="text-[10.5px] font-mono px-1.5 leading-[17px] rounded-[5px] flex-none"
                :class="src.sessionCount > 0 ? 'bg-hover text-ink-2' : 'text-ink-3'"
              >
                {{ src.sessionCount }}
              </span>
            </button>
          </div>

          <div class="flex flex-col gap-1">
            <div class="px-2 pb-1 text-[10.5px] fw-600 tracking-[0.04em] text-ink-3 uppercase">
              迁移文件
            </div>
            <button
              type="button"
              class="w-full text-left px-2.5 py-2 rounded-[9px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
              :class="
                importMode === 'zip' && agentFilter === 'all'
                  ? 'border-line-strong bg-modal text-ink fw-580 shadow-card'
                  : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
              "
              @click="selectImportZipMode('all')"
            >
              <span class="w-6 h-6 rounded-[7px] bg-hover border border-solid border-line inline-grid place-items-center flex-none text-ink-2">
                <FileZipOutlined class="text-[12px]" />
              </span>
              <div class="min-w-0 flex-1">
                <div class="text-[12px] truncate leading-tight">.xchat 迁移包</div>
                <div v-if="inspection" class="text-[10px] text-ink-3 mt-[2px] truncate" :title="inspection.name">
                  {{ inspection.name }}
                </div>
              </div>
              <span v-if="inspection" class="text-[10.5px] font-mono text-ink-3 flex-none">
                {{ inspection.conversations.length }}
              </span>
            </button>

            <!-- Sub-filters when a .xchat archive is loaded -->
            <template v-if="importMode === 'zip' && inspection && zipSidebarAgents.length > 1">
              <button
                v-for="chip in zipSidebarAgents"
                :key="chip.key"
                type="button"
                class="w-full text-left pl-6 pr-2.5 py-1.5 rounded-[8px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
                :class="
                  agentFilter === chip.key
                    ? 'border-line-strong bg-modal text-ink fw-560'
                    : 'border-transparent bg-transparent text-ink-3 hover:bg-hover hover:text-ink'
                "
                @click="selectImportZipMode(chip.key)"
              >
                <ProviderIcon :id="chip.agentId" :name="chip.label" :size="13" />
                <span class="text-[11.5px] truncate flex-1">{{ chip.label }}</span>
                <span class="text-[10px] font-mono opacity-75 flex-none">{{ chip.count }}</span>
              </button>
            </template>
          </div>
        </template>

        <!-- Export sidebar -->
        <template v-else>
          <div class="flex flex-col gap-1">
            <div class="px-2 pb-1 text-[10.5px] fw-600 tracking-[0.04em] text-ink-3 uppercase">
              导出目标
            </div>
            <button
              v-for="opt in exportTargetOptions"
              :key="opt.id"
              type="button"
              role="radio"
              :aria-checked="exportTarget === opt.id"
              class="w-full text-left px-2.5 py-2 rounded-[9px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
              :class="
                exportTarget === opt.id
                  ? 'border-ink-solid bg-modal text-ink fw-580 shadow-card'
                  : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
              "
              @click="selectExportTarget(opt.id)"
            >
              <span class="w-6 h-6 rounded-[7px] bg-hover border border-solid border-line inline-grid place-items-center flex-none text-ink-2">
                <FileZipOutlined v-if="opt.isZip" class="text-[12px]" />
                <ProviderIcon v-else :id="opt.id" :name="opt.name" :size="14" />
              </span>
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-1.5 min-w-0">
                  <span class="text-[12px] truncate leading-tight">{{ opt.name }}</span>
                  <span
                    v-if="!opt.isZip && opt.detected"
                    class="w-[6px] h-[6px] rounded-full bg-ok flex-none"
                    title="本机目录已就绪"
                  />
                </div>
                <div class="text-[10px] text-ink-3 mt-[2px] truncate font-mono">{{ opt.shortHint }}</div>
              </div>
            </button>
          </div>

          <div class="flex flex-col gap-1">
            <div class="px-2 pb-1 text-[10.5px] fw-600 tracking-[0.04em] text-ink-3 uppercase">
              按 Agent 筛选
            </div>
            <button
              type="button"
              class="w-full text-left px-2.5 py-1.5 rounded-[8px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
              :class="
                agentFilter === 'all'
                  ? 'border-line-strong bg-modal text-ink fw-580 shadow-card'
                  : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
              "
              @click="selectExportAgentFilter('all')"
            >
              <span class="text-[12px] truncate flex-1">全部会话</span>
              <span class="text-[10.5px] font-mono text-ink-3 flex-none">
                {{ exportOnlyUsable ? candidates.filter((c) => c.exportable !== false).length : candidates.length }}
              </span>
            </button>
            <button
              v-for="chip in exportSidebarAgents"
              :key="chip.key"
              type="button"
              class="w-full text-left px-2.5 py-1.5 rounded-[8px] border border-solid cursor-pointer flex items-center gap-2 transition-all duration-120"
              :class="
                agentFilter === chip.key
                  ? 'border-line-strong bg-modal text-ink fw-580 shadow-card'
                  : 'border-transparent bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
              "
              @click="selectExportAgentFilter(chip.key)"
            >
              <ProviderIcon :id="chip.agentId" :name="chip.label" :size="14" />
              <span class="text-[12px] truncate flex-1">{{ chip.label }}</span>
              <span class="text-[10.5px] font-mono text-ink-3 flex-none">{{ chip.count }}</span>
            </button>
          </div>
        </template>
      </aside>

      <!-- Right Content Area -->
      <main class="flex-1 min-w-0 min-h-0 flex flex-col bg-modal">
        <!-- Import (ZIP mode): choose a package -->
        <section
          v-if="direction === 'import' && importMode === 'zip' && importStage === 'pick'"
          class="flex-1 min-h-0 overflow-y-auto px-5 py-6 flex flex-col justify-center"
        >
          <div class="mx-auto w-full max-w-[560px] flex flex-col gap-3.5">
            <div
              class="rounded-[14px] border border-dashed px-5 py-8 text-center transition-colors duration-140"
              :class="dragActive ? 'border-ink-solid bg-active' : 'border-line-strong bg-hover'"
              @dragover.prevent="dragActive = true"
              @dragleave.prevent="dragActive = false"
              @drop.prevent="onDropFile"
            >
              <div class="w-12 h-12 mx-auto rounded-[13px] bg-modal border border-solid border-line inline-grid place-items-center shadow-card text-ink-2">
                <CloudUploadOutlined class="text-[22px]" />
              </div>
              <div class="mt-3 text-[14px] fw-600 text-ink">导入 .xchat 会话迁移包</div>
              <div class="mt-1 text-[12px] text-ink-3 leading-[1.6] max-w-[400px] mx-auto">
                选择或拖入一个 <span class="font-mono">.xchat</span> 文件，读取包内摘要后勾选需要导入的会话。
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
              <div v-if="uploading" class="mt-4 max-w-[340px] mx-auto text-left">
                <div class="flex items-center justify-between text-[11.5px] text-ink-2 mb-1.5">
                  <span class="inline-flex items-center gap-1.5"><Spin size="small" /> 正在上传迁移包</span>
                  <span class="font-mono text-ink-3">{{ uploadPercent }}%</span>
                </div>
                <div class="h-[5px] rounded-full bg-active overflow-hidden">
                  <div class="h-full rounded-full bg-ink-solid transition-[width] duration-150" :style="{ width: `${Math.max(2, uploadPercent)}%` }" />
                </div>
              </div>
              <div v-if="uploadError" class="mt-3 inline-flex items-start gap-1.5 text-left text-[11.5px] text-err max-w-[420px]">
                <WarningOutlined class="mt-[2px] flex-none" />
                <span>{{ uploadError }}</span>
              </div>
            </div>
            <div class="rounded-[11px] border border-solid border-line bg-hover/50 px-3.5 py-2.5 flex items-start gap-2.5">
              <InfoCircleOutlined class="text-ink-3 mt-[2px] flex-none text-[13px]" />
              <div class="text-[11.5px] text-ink-3 leading-[1.6]">
                迁移包用于跨设备备份和还原；如需直接读取本机 Claude Code、Codex、Pi、Oh My Pi、CodeBuddy、Qoder、OpenCode、Gemini CLI 等原生聊天记录，直接在左侧点击对应 Agent 即可。
              </div>
            </div>
          </div>
        </section>

        <!-- Import: options stage -->
        <template v-else-if="direction === 'import' && importStage === 'options'">
          <section class="flex-1 min-h-0 overflow-y-auto px-5 py-4 xc-transfer-scrollbar">
            <div class="mx-auto max-w-[640px] flex flex-col gap-4">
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
                    将把 <span class="text-ink fw-560">{{ selectedImportItems.length }} 条</span>{{ importMode === "agent" ? "本机 Agent 会话" : "迁移包会话" }}写入 Vane，不会修改原 Agent 本地文件。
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
                      导入后可接着聊，首次发送会携带最近最多 20 轮上下文摘要。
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
                      仅用于归档查阅，后续再发消息会开启不带前文的空白会话。
                    </div>
                  </button>
                </div>
              </section>

              <section v-if="importMode === 'agent' && availableTargetAgents.length" class="flex flex-col gap-2">
                <div class="flex items-center justify-between gap-2">
                  <div class="text-[12px] fw-560 text-ink">导入后使用的 Agent</div>
                  <div class="text-[11px] text-ink-3">默认沿用原 Agent，也可改用其他已安装 Agent</div>
                </div>
                <div class="flex items-center gap-1.5 flex-wrap">
                  <button
                    type="button"
                    class="h-[30px] px-2.5 rounded-[8px] border border-solid text-[11.5px] cursor-pointer inline-flex items-center gap-1.5 transition-colors duration-120"
                    :class="
                      importTargetAgentId === ''
                        ? 'border-ink-solid bg-active text-ink fw-580'
                        : 'border-line bg-hover text-ink-2 hover:border-line-strong hover:text-ink'
                    "
                    @click="importTargetAgentId = ''"
                  >
                    沿用原 Agent
                  </button>
                  <button
                    v-for="ag in availableTargetAgents"
                    :key="ag.id"
                    type="button"
                    class="h-[30px] px-2.5 rounded-[8px] border border-solid text-[11.5px] cursor-pointer inline-flex items-center gap-1.5 transition-colors duration-120"
                    :class="
                      importTargetAgentId === ag.id
                        ? 'border-ink-solid bg-active text-ink fw-580'
                        : 'border-line bg-hover text-ink-2 hover:border-line-strong hover:text-ink'
                    "
                    @click="importTargetAgentId = ag.id"
                  >
                    <ProviderIcon :id="ag.id" :name="ag.name" :size="14" />
                    {{ ag.name }}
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
                      {{ group.count }} 条已选 ·
                      <span v-if="group.mapped" class="text-ok">已映射到 <span class="font-mono">{{ group.mapped }}</span></span>
                      <span v-else-if="continueImport" class="text-warn">继续前需要选择本机目录</span>
                      <span v-else>仅保存历史时可暂不映射</span>
                    </div>
                  </div>
                  <Button size="small" @click="openCwdPicker(group.cwd)">{{ group.mapped ? "更换目录" : "选择目录" }}</Button>
                </div>
                <div
                  v-if="continueImport && unmappedCwdCount > 0"
                  class="rounded-[9px] border border-solid border-warn bg-warn-soft px-3 py-2 text-[11.5px] text-warn leading-[1.55]"
                >
                  还有 {{ unmappedCwdCount }} 个原目录没有映射。请为它们选择本机目录，或改用“仅保存历史”。
                </div>
              </section>

              <section v-if="existingCwdGroups.length" class="flex flex-col gap-2">
                <div class="flex items-center justify-between gap-2">
                  <div class="text-[12px] fw-560 text-ink">本机已存在的工作目录</div>
                  <div class="text-[11px] text-ink-3">默认沿用原目录，也可改映射</div>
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
                      {{ group.count }} 条已选 ·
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
            </div>
          </section>
          <footer class="flex-none px-4 py-2.5 border-0 border-t border-solid border-line flex items-center gap-2 bg-modal">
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

        <!-- Job progress & result -->
        <section v-else-if="jobVisible && activeJob" class="flex-1 min-h-0 overflow-y-auto px-5 py-5 xc-transfer-scrollbar">
          <div class="mx-auto max-w-[640px] flex flex-col gap-3.5">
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
                </div>
                <div class="mt-3">
                  <Button size="small" :loading="cancelling" @click="cancelJob">
                    <template #icon><StopOutlined /></template>
                    {{ cancelling ? "正在停止…" : "停止后续任务" }}
                  </Button>
                </div>
              </div>

              <!-- Export to Local Agent result list -->
              <div
                v-if="isAgentExportJob && activeJob.exportedSessions?.length"
                class="mt-4 pt-3.5 border-0 border-t border-dashed border-line flex flex-col gap-2.5"
              >
                <div
                  v-for="sess in activeJob.exportedSessions"
                  :key="sess.nativeSessionId"
                  class="rounded-[10px] border border-solid border-line bg-modal p-3 flex flex-col gap-2"
                >
                  <div class="flex items-center gap-2 min-w-0">
                    <ProviderIcon :id="sess.targetAgentId" :name="sess.targetAgentName" :size="15" />
                    <span class="text-[12.5px] fw-580 text-ink truncate flex-1" :title="sess.title">{{ sess.title }}</span>
                    <button
                      v-if="canRevealLocal"
                      type="button"
                      class="inline-flex items-center gap-1 border border-solid border-line bg-hover rounded-[6px] px-2 py-0.5 text-[11px] text-ink-2 cursor-pointer hover:border-line-strong hover:text-ink flex-none"
                      @click="revealExportedFile(sess.path)"
                    >
                      <FolderOpenOutlined /> 在访达中显示
                    </button>
                  </div>
                  <div
                    v-if="sess.resumeCommand"
                    class="rounded-[8px] bg-hover border border-solid border-line px-2.5 py-1.5 flex items-center gap-2"
                  >
                    <code class="text-[11px] font-mono text-ink-2 truncate flex-1 select-text">{{ sess.resumeCommand }}</code>
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 border-0 bg-transparent text-[11px] text-ink-2 cursor-pointer px-1.5 py-0.5 rounded-[5px] hover:bg-active hover:text-ink flex-none"
                      @click="copyResumeCommand(sess.resumeCommand)"
                    >
                      <CheckOutlined v-if="copiedCmd === sess.resumeCommand" class="text-ok" />
                      <CopyOutlined v-else />
                      {{ copiedCmd === sess.resumeCommand ? "已复制" : "复制命令" }}
                    </button>
                  </div>
                  <div class="text-[10.5px] text-ink-3 font-mono truncate" :title="sess.path">
                    {{ sess.path }}
                  </div>
                </div>
              </div>

              <!-- Export to ZIP archive download card -->
              <div
                v-if="activeJob.kind === 'export' && !isAgentExportJob && activeJob.status === 'done'"
                class="mt-4 pt-3.5 border-0 border-t border-dashed border-line"
              >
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
              </div>
            </div>

            <div v-if="activeJob.importedTitles?.length" class="rounded-[11px] border border-solid border-line bg-modal px-3.5 py-3">
              <div class="text-[12px] fw-560 text-ink">已导入到 Vane 的会话</div>
              <div class="mt-2 flex flex-col gap-1.5">
                <div
                  v-for="(title, i) in activeJob.importedTitles"
                  :key="activeJob.importedIds?.[i] || `${title}-${i}`"
                  class="flex items-center gap-2 text-[11.5px] text-ink-2 min-w-0"
                >
                  <CheckCircleOutlined class="text-ok flex-none" />
                  <span class="truncate flex-1" :title="title">{{ title }}</span>
                  <button
                    v-if="activeJob.importedIds?.[i]"
                    type="button"
                    class="border-0 bg-transparent text-[11px] text-ink-2 cursor-pointer px-1.5 py-0.5 rounded-[5px] hover:bg-hover hover:text-ink flex-none"
                    @click="openImportedConversation(activeJob.importedIds[i])"
                  >
                    打开
                  </button>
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
                <Button
                  v-if="activeJob.status === 'done' && activeJob.importedIds?.length"
                  type="primary"
                  size="small"
                  @click="openImportedConversation(activeJob.importedIds[0])"
                >
                  打开第一条导入的对话
                </Button>
                <Button v-if="activeJob.status !== 'running'" size="small" @click="resetImportAfterJob">继续导入</Button>
              </template>
              <template v-else>
                <Button v-if="activeJob.status !== 'running'" size="small" @click="resetExportView">继续导出</Button>
              </template>
              <span class="flex-1" />
              <span v-if="activeJob.kind === 'import' && activeJob.status === 'done'" class="text-[11px] text-ink-3">
                新会话已添加到左侧对话列表
              </span>
            </div>
          </div>
        </section>

        <!-- Browse stage: Header + Virtualized Session Records + Footer -->
        <template v-else-if="listActive">
          <div class="flex-none px-4 py-2.5 border-0 border-b border-solid border-line flex items-center gap-2.5 flex-wrap">
            <div class="min-w-0 flex items-center gap-2">
              <span class="text-[12.5px] fw-600 text-ink truncate" :title="rightHeaderTitle">{{ rightHeaderTitle }}</span>
              <span class="text-[11px] text-ink-3 font-mono flex-none">{{ filteredItems.length }} 条</span>
              <Button
                v-if="direction === 'import' && importMode === 'zip' && inspection"
                size="small"
                :disabled="uploading || picking"
                @click="resetZipImportFlow()"
              >
                换文件
              </Button>
            </div>
            <span class="flex-1" />
            <Checkbox v-if="direction === 'export'" v-model:checked="exportOnlyUsable" class="flex-none">
              <span class="text-[11.5px] text-ink-2">仅看可导出</span>
            </Checkbox>
            <Input
              v-model:value="query"
              size="small"
              allow-clear
              placeholder="搜索标题、内容、目录…"
              class="w-[168px] sm:w-[190px]"
            >
              <template #prefix><SearchOutlined class="text-ink-3" /></template>
            </Input>
          </div>

          <!-- Virtualized session list -->
          <div class="flex-1 min-h-0 relative">
            <div
              v-if="initializing || (direction === 'import' && importMode === 'agent' && externalLoading && !externalSessions.length) || (direction === 'export' && loading && !candidates.length)"
              class="absolute inset-0 grid place-items-center text-ink-3 text-[12px] gap-2 content-center justify-items-center"
            >
              <Spin size="small" />
              {{ direction === "import" ? "正在扫描本机 Agent 会话…" : "正在读取会话列表…" }}
            </div>
            <div
              v-else-if="(direction === 'import' && importMode === 'agent' && externalError) || (direction === 'export' && loadError)"
              class="absolute inset-0 grid place-items-center"
            >
              <div class="text-center px-6">
                <div class="text-[12.5px] text-err">{{ direction === "import" ? externalError : loadError }}</div>
                <Button size="small" class="mt-3" @click="direction === 'import' ? loadExternalSessions() : loadCandidates()">重试</Button>
              </div>
            </div>
            <div v-else-if="!currentItems.length" class="absolute inset-0 grid place-items-center">
              <div class="text-center px-6 max-w-[360px]">
                <div class="w-10 h-10 mx-auto rounded-[12px] bg-hover border border-solid border-line inline-grid place-items-center text-ink-3">
                  <LaptopOutlined v-if="direction === 'import' && importMode === 'agent'" />
                  <FileZipOutlined v-else />
                </div>
                <div class="mt-2.5 text-[12.5px] fw-560 text-ink">
                  <template v-if="direction === 'import' && importMode === 'agent'">未在本机发现可导入的 Agent 会话</template>
                  <template v-else-if="direction === 'import'">这个迁移包里没有会话</template>
                  <template v-else>还没有可以导出的会话</template>
                </div>
                <div class="mt-1 text-[11.5px] text-ink-3 leading-[1.55]">
                  <template v-if="direction === 'import' && importMode === 'agent'">
                    未在常见本机 Agent 会话目录中发现记录；你也可以在左侧选择「.xchat 迁移包」从文件导入。
                  </template>
                  <template v-else>先创建一些普通对话，再回来导出。</template>
                </div>
              </div>
            </div>
            <div v-else-if="!filteredItems.length" class="absolute inset-0 grid place-items-center">
              <div class="text-center px-6 max-w-[320px]">
                <div class="text-[12.5px] fw-560 text-ink">没有匹配的会话</div>
                <div class="mt-1 text-[11.5px] text-ink-3 leading-[1.55]">
                  试试换个关键词，或在左侧切换其他 Agent。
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
                    class="absolute left-0 right-0 px-4"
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
                    class="absolute left-0 right-0 px-4"
                    :style="{ top: `${entry.top}px`, height: `${entry.row.height}px` }"
                  >
                    <div
                      class="h-full flex items-center gap-2.5 px-1.5 border-0 border-b border-solid border-line transition-colors duration-120"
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
                            v-if="entry.row.item.turnCount && entry.row.item.turnCount > 0"
                            class="text-[10px] text-ink-3 bg-hover border border-solid border-line rounded-[4px] px-1 leading-[16px] flex-none font-mono"
                          >
                            {{ entry.row.item.turnCount }} 轮
                          </span>
                          <span
                            v-if="entry.row.item.archived"
                            class="text-[10px] text-ink-3 bg-hover border border-solid border-line rounded-[4px] px-1 leading-[16px] flex-none"
                          >
                            已归档
                          </span>
                          <span
                            v-if="entry.row.item.botName"
                            class="text-[10px] text-ink-3 bg-hover border border-solid border-line rounded-[4px] px-1 leading-[16px] flex-none max-w-[100px] truncate"
                            :title="`Bot：${entry.row.item.botName}`"
                          >
                            Bot · {{ entry.row.item.botName }}
                          </span>
                          <span
                            v-if="direction === 'import' && entry.row.item.cwd && entry.row.item.cwdAvailable === false"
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
                            <span v-if="entry.row.item.cwd" class="opacity-60 truncate font-mono hidden lg:inline" :title="entry.row.item.cwd">· {{ entry.row.item.cwd }}</span>
                          </template>
                        </div>
                      </div>
                      <div class="flex-none text-right leading-tight min-w-[82px]">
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

          <!-- Bottom action bar -->
          <footer class="flex-none px-4 py-2.5 border-0 border-t border-solid border-line flex items-center gap-2.5 bg-modal">
            <div class="text-[12px] text-ink-2 min-w-0 truncate">
              <template v-if="selectedCount">
                已选 <span class="fw-600 text-ink">{{ selectedCount }}</span> 条
                <span class="text-ink-3"> · 约 {{ formatTransferBytes(selectedBytes) }}</span>
              </template>
              <template v-else>
                <span class="text-ink-3">勾选右侧会话进行{{ direction === "import" ? "导入" : "导出" }}</span>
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
              {{ exportActionLabel }}
            </Button>
          </footer>
        </template>
      </main>
    </div>

    <FolderPicker v-model:open="cwdPickerOpen" @pick="onCwdPicked" />

    <!-- Lazy transcript preview -->
    <Modal
      v-model:open="previewOpen"
      :width="720"
      centered
      :footer="null"
      :closable="false"
      wrap-class-name="xc-settings-modal"
      destroy-on-close
    >
      <div class="flex flex-col max-h-[min(82dvh,680px)] min-h-[260px] bg-modal overflow-hidden">
        <!-- Header -->
        <header class="flex-none px-5 pt-4 pb-3.5 border-0 border-b border-solid border-line">
          <div class="flex items-start justify-between gap-3">
            <h2
              class="m-0 text-[15px] fw-600 text-ink leading-[1.45] line-clamp-2 min-w-0 flex-1 break-words"
              :title="previewTitle"
            >
              {{ previewTitle || "会话预览" }}
            </h2>
            <button
              type="button"
              class="w-7 h-7 -mt-0.5 -mr-1 rounded-[8px] border-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink flex-none"
              aria-label="关闭预览"
              @click="previewOpen = false"
            >
              <CloseOutlined class="text-[13px]" />
            </button>
          </div>

          <div
            v-if="preview"
            class="mt-2.5 flex items-center gap-2 flex-wrap text-[11.5px] text-ink-3"
          >
            <span class="inline-flex items-center gap-1.5 rounded-full border border-solid border-line bg-hover px-2 py-0.5 text-ink-2">
              <ProviderIcon :id="preview.agentId" :name="preview.agentName" :size="13" />
              <span class="fw-540">{{ preview.agentName || preview.agentId || "未知 Agent" }}</span>
            </span>
            <span class="rounded-full border border-solid border-line bg-hover/60 px-2 py-0.5 text-ink-3">
              共 {{ preview.turnCount }} 轮对话
            </span>
            <span
              v-if="preview.truncated"
              class="rounded-full border border-solid border-line bg-hover/60 px-2 py-0.5 text-ink-3"
            >
              仅预览最近 6 轮
            </span>
            <button
              v-if="preview.cwd && canRevealLocal"
              type="button"
              class="inline-flex items-center gap-1 min-w-0 max-w-full rounded-full border border-solid border-transparent bg-transparent px-1.5 py-0.5 text-[11.5px] font-mono text-ink-3 cursor-pointer transition-colors hover:border-line hover:bg-hover hover:text-ink-2"
              :title="`在文件管理器中打开：${preview.cwd}`"
              @click="revealExportedFile(preview.cwd)"
            >
              <FolderOpenOutlined class="text-[11px] flex-none" />
              <span class="truncate">{{ preview.cwd }}</span>
            </button>
            <span
              v-else-if="preview.cwd"
              class="inline-flex items-center gap-1 min-w-0 max-w-full font-mono text-ink-3"
              :title="preview.cwd"
            >
              <FolderOpenOutlined class="text-[11px] flex-none" />
              <span class="truncate">{{ preview.cwd }}</span>
            </span>
          </div>
        </header>

        <!-- Resume command strip -->
        <div
          v-if="!previewLoading && !previewError && preview?.resumeCommand"
          class="flex-none px-5 py-2.5 border-0 border-b border-solid border-line bg-hover/40"
        >
          <div class="flex items-center justify-between gap-2 mb-1.5">
            <span class="inline-flex items-center gap-1.5 text-[11px] fw-560 text-ink-2">
              <CodeOutlined class="text-[12px] text-ink-3" />
              终端继续此会话（Resume 命令）
            </span>
            <button
              v-if="preview.sourcePath && canRevealLocal"
              type="button"
              class="inline-flex items-center gap-1 border-0 bg-transparent px-1.5 py-0.5 rounded-[5px] text-[11px] text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink-2"
              :title="preview.sourcePath"
              @click="revealExportedFile(preview.sourcePath)"
            >
              <FolderOpenOutlined class="text-[11px]" /> 定位会话文件
            </button>
          </div>
          <div class="rounded-[9px] border border-solid border-line bg-modal pl-3 pr-2 py-1.5 flex items-center gap-2">
            <code
              class="text-[11.5px] font-mono text-ink flex-1 min-w-0 overflow-x-auto whitespace-nowrap xc-transfer-scrollbar select-text py-0.5"
              :title="preview.resumeCommand"
            >{{ preview.resumeCommand }}</code>
            <button
              type="button"
              class="inline-flex items-center gap-1 rounded-[6px] border border-solid border-line bg-hover px-2.5 py-1 text-[11.5px] fw-540 text-ink-2 cursor-pointer transition-colors hover:border-line-strong hover:text-ink flex-none"
              @click="copyResumeCommand(preview.resumeCommand)"
            >
              <CheckOutlined v-if="copiedCmd === preview.resumeCommand" class="text-ok" />
              <CopyOutlined v-else />
              {{ copiedCmd === preview.resumeCommand ? "已复制" : "复制命令" }}
            </button>
          </div>
        </div>

        <!-- Scrollable transcript body -->
        <div class="flex-1 min-h-0 overflow-y-auto overscroll-contain px-5 py-4 xc-transfer-scrollbar">
          <div v-if="previewLoading" class="h-[200px] grid place-items-center">
            <Spin size="small" />
          </div>
          <div v-else-if="previewError" class="rounded-[10px] border border-solid border-err bg-err-soft px-3.5 py-3 text-[12px] text-err">
            {{ previewError }}
          </div>
          <template v-else-if="preview">
            <div v-if="!preview.messages.length" class="py-12 text-center text-[12px] text-ink-3">
              这条对话里没有可预览的消息
            </div>
            <div v-else class="flex flex-col gap-4">
              <div v-for="(msg, i) in preview.messages" :key="i" class="flex flex-col gap-1.5">
                <div class="flex items-center gap-1.5 px-0.5 text-[11.5px] fw-560" :class="msg.role === 'user' ? 'text-ink-2' : 'text-ink-3'">
                  <template v-if="msg.role === 'user'">
                    <span>用户</span>
                  </template>
                  <template v-else>
                    <ProviderIcon :id="preview.agentId" :name="msg.agentName || preview.agentName" :size="13" />
                    <span>助手{{ msg.agentName || preview.agentName ? ` · ${msg.agentName || preview.agentName}` : "" }}</span>
                  </template>
                </div>

                <!-- User bubble -->
                <div
                  v-if="msg.role === 'user'"
                  class="rounded-[12px] border border-solid border-line bg-hover/75 px-3.5 py-2.5 text-[12.5px] leading-[1.65] text-ink whitespace-pre-wrap break-words select-text"
                >{{ msg.text }}</div>

                <!-- Assistant card: tools + collapsible thinking + markdown answer -->
                <div
                  v-else
                  class="rounded-[12px] border border-solid border-line bg-modal px-3.5 py-3 flex flex-col gap-2.5"
                >
                  <div v-if="msg.tools?.length" class="flex items-center gap-1.5 flex-wrap">
                    <span class="inline-flex items-center gap-1 text-[11px] text-ink-3 mr-0.5">
                      <ToolOutlined class="text-[11px]" /> 工具
                    </span>
                    <span
                      v-for="(tool, ti) in msg.tools"
                      :key="ti"
                      class="rounded-[6px] border border-solid border-line bg-hover px-2 py-0.5 text-[11px] font-mono text-ink-2 max-w-[260px] truncate"
                      :title="tool"
                    >{{ tool }}</span>
                  </div>

                  <details
                    v-if="msg.thinking"
                    class="xc-disclosure rounded-[9px] border border-solid border-line bg-hover/45 px-3 py-2"
                  >
                    <summary class="text-[11.5px] text-ink-3 hover:text-ink-2 transition-colors">
                      <DownOutlined class="xc-disclosure-chevron text-[10px] text-ink-3 flex-none" />
                      <BulbOutlined class="text-[11.5px] flex-none" />
                      <span class="fw-540">思考过程</span>
                      <span class="text-[10.5px] font-mono text-ink-3 ml-1">({{ msg.thinking.length }} 字)</span>
                    </summary>
                    <div class="mt-2 pt-2 border-0 border-t border-dashed border-line text-[11.5px] leading-[1.65] text-ink-3 whitespace-pre-wrap break-words select-text max-h-[240px] overflow-y-auto xc-transfer-scrollbar">{{ msg.thinking }}</div>
                  </details>

                  <TextBlock
                    v-if="msg.text"
                    :content="msg.text"
                    :streaming="false"
                    class-name="text-[12.5px] leading-[1.68] text-ink select-text break-words"
                  />
                  <div v-else-if="!msg.thinking && !msg.tools?.length" class="text-[12px] text-ink-3">
                    （空回复）
                  </div>
                </div>
              </div>
            </div>
          </template>
          <div v-if="!previewLoading && !previewError && !preview" class="py-12 text-center text-[12px] text-ink-3">暂无预览</div>
        </div>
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
