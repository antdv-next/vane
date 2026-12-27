<script setup lang="ts">
import {
  ApiOutlined,
  AppstoreOutlined,
  BellOutlined,
  BgColorsOutlined,
  CloseOutlined,
  CloudServerOutlined,
  CodeOutlined,
  DeleteOutlined,
  EditOutlined,
  InfoCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  RobotOutlined,
  SettingOutlined,
  SwapOutlined,
} from "@antdv-next/icons";
import { Button, Dropdown, Input, Modal, Select, Skeleton, Slider, Switch, Tag, Tooltip, message } from "antdv-next";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { agentAdminAvailable } from "../agentAdmin";
import { api, inApp } from "../api";
import { LOGO_COLOR_PRESETS, logoColorPresetOf, normalizeLogoColor, type LogoColorValue } from "../logoColor";
import { creditOf, flattenModels, isFreeCredit, resolveModelLabel } from "../modelOptions";
import { sendTestNotification } from "../notify";
import { SEND_KEY_MODES, normalizeSendKey, sendKeyOptionLabel } from "../sendKey";
import {
  CHAT_WIDTH_DEFAULT,
  CHAT_WIDTH_MAX,
  CHAT_WIDTH_MIN,
  isMac,
  onAgentUpdate,
  probeModels,
  refreshAgents,
  refreshModels,
  saveSettings,
  store,
} from "../store";
import type { AgentUpdateChannel, AgentUpdateResult, CustomAgent, Settings } from "../types";
import AgentAccessPane from "./AgentAccessPane.vue";
import ProviderIcon from "./ProviderIcon.vue";
import RemoteSettingsPane from "./RemoteSettingsPane.vue";
import TerminalSettingsPane from "./TerminalSettingsPane.vue";
import TransferPane from "./TransferPane.vue";
import VaneLogo from "./VaneLogo.vue";

const props = defineProps<{ open: boolean }>();
const emit = defineEmits<{ "update:open": [boolean] }>();

const tab = ref("agents");
const local = ref<Settings | null>(null);
const saving = ref(false);
const editingCmd = ref<Record<string, boolean>>({});

// Agent CLI updater state (per-agent progressive inspection & update)
const resultsById = ref<Record<string, AgentUpdateResult>>({});
const reportWarnings = ref<string[]>([]);
const inspectingAll = ref(false);
const inspectingIds = ref<Record<string, boolean>>({});
const upgradingAll = ref(false);
const upgradingIds = ref<Record<string, boolean>>({});
const installingIds = ref<Record<string, boolean>>({});
const cancellingIds = ref<Record<string, boolean>>({});
const cancellingBatch = ref(false);
const installErrorById = ref<Record<string, string>>({});
const opStartedAt = ref<Record<string, number>>({});
const lastLogAt = ref<Record<string, number>>({});
const nowTick = ref(Date.now());
let tickTimer: number | null = null;
const uninstallingIds = ref<Record<string, boolean>>({});
const uninstallTarget = ref<AgentUpdateResult | null>(null);
const miseBump = ref(true);

watch(
  () => props.open,
  (open) => {
    if (open && store.settings) {
      local.value = JSON.parse(JSON.stringify(store.settings)) as Settings;
      local.value.chatModels = local.value.chatModels ?? {};
      local.value.customAgents = local.value.customAgents ?? [];
      local.value.recentDirs = local.value.recentDirs ?? [];
      local.value.themeBackground = local.value.themeBackground === "solid" ? "solid" : "acrylic";
      local.value.logoColor = normalizeLogoColor(local.value.logoColor);
      local.value.fileViewerMode = local.value.fileViewerMode === "floating" ? "floating" : "docked";
      local.value.sendKey = normalizeSendKey(local.value.sendKey);
      local.value.chatWidth = local.value.chatWidth ?? 0;
      local.value.terminal = { ...(local.value.terminal ?? {}) };
      if (store.settingsTab) {
        tab.value = store.settingsTab;
        store.settingsTab = "";
      }
      store.settingsActiveTab = tab.value;
      store.themePreview = null;
      store.terminalPreview = null;
      editingCmd.value = {};
      void refreshAgents();
      if (tab.value === "updates" && inspectedCount.value === 0 && !inspectingAll.value) {
        void inspectUpdates();
      }
    } else if (!open) {
      store.themePreview = null;
      store.terminalPreview = null;
    }
  },
  { immediate: true },
);

function pickThemeMode(mode: Settings["theme"]) {
  if (!local.value) return;
  local.value.theme = mode;
  store.themePreview = { ...(store.themePreview ?? {}), theme: mode };
}

function pickThemeBackground(bg: "acrylic" | "solid") {
  if (!local.value) return;
  local.value.themeBackground = bg;
  store.themePreview = { ...(store.themePreview ?? {}), themeBackground: bg };
}

const currentLogoColor = computed<LogoColorValue>(() => normalizeLogoColor(local.value?.logoColor));
const currentLogoPreset = computed(() => logoColorPresetOf(currentLogoColor.value));

function pickLogoColor(color: LogoColorValue) {
  if (!local.value) return;
  const next = normalizeLogoColor(color);
  local.value.logoColor = next;
  store.themePreview = { ...(store.themePreview ?? {}), logoColor: next };
}

const CHAT_WIDTH_PRESETS = [
  { label: "紧凑", value: 720 },
  { label: "标准", value: CHAT_WIDTH_DEFAULT },
  { label: "宽松", value: 1080 },
];

const currentChatWidth = computed(() => {
  const v = local.value?.chatWidth ?? 0;
  return v > 0 ? Math.min(CHAT_WIDTH_MAX, Math.max(CHAT_WIDTH_MIN, v)) : CHAT_WIDTH_DEFAULT;
});

function pickChatWidth(px: number) {
  if (!local.value) return;
  const next = Math.min(CHAT_WIDTH_MAX, Math.max(CHAT_WIDTH_MIN, Math.round(px)));
  local.value.chatWidth = next;
  store.themePreview = { ...(store.themePreview ?? {}), width: next };
}

function onWidthSlide(value: number | number[]) {
  if (typeof value === "number") pickChatWidth(value);
}

watch(tab, (next) => {
  store.settingsActiveTab = next;
  if (props.open && next === "updates" && inspectedCount.value === 0 && !inspectingAll.value) {
    void inspectUpdates();
  }
});

const MANAGED_AGENT_SPECS = [
  { id: "claude-code", agent: "Claude Code" },
  { id: "codex", agent: "Codex" },
  { id: "antigravity", agent: "Antigravity" },
  { id: "opencode", agent: "OpenCode" },
  { id: "pi", agent: "Pi" },
  { id: "oh-my-pi", agent: "Oh My Pi" },
  { id: "codebuddy", agent: "CodeBuddy" },
  { id: "qoder", agent: "Qoder" },
  { id: "grok", agent: "Grok Build" },
  { id: "dsh", agent: "DeepSeek Harness" },
  { id: "command-code", agent: "Command Code" },
];

const agents = computed(() => store.agents);
const REPO_URL = "https://github.com/antdv-next/vane";
const ISSUES_URL = `${REPO_URL}/issues`;
const DOWNLOAD_URL = "https://github.com/antdv-next/vane/releases/latest";
// Installs that upgraded in-app before the rebrand are still launched from
// x-chat.exe. mygo's updater keeps the running exe's name across updates, so
// those installs need the installer once to switch to the Vane.exe launcher.
const legacyLauncher = computed(() => {
  const name = store.boot?.executableName?.toLowerCase() ?? "";
  return (
    store.boot?.mode === "desktop" &&
    store.boot.platform === "windows" &&
    name === "x-chat.exe"
  );
});
const managedRows = computed(() =>
  MANAGED_AGENT_SPECS.map((spec) => {
    const known = store.agents.find((a) => a.id === spec.id);
    const result = resultsById.value[spec.id] ?? null;
    return {
      id: spec.id,
      agent: result?.agent || known?.name || spec.agent,
      knownAvailable: Boolean(known?.available),
      result,
    };
  }),
);
const inspectedCount = computed(() =>
  MANAGED_AGENT_SPECS.reduce(
    (acc, spec) => acc + (!inspectingIds.value[spec.id] && resultsById.value[spec.id] ? 1 : 0),
    0,
  ),
);
const agentOpVersion: Record<string, number> = {};
function bumpAgentVersion(id: string): number {
  const next = (agentOpVersion[id] ?? 0) + 1;
  agentOpVersion[id] = next;
  return next;
}
const inspectedResults = computed(() =>
  MANAGED_AGENT_SPECS.map((s) => resultsById.value[s.id]).filter((r): r is AgentUpdateResult => Boolean(r)),
);
const outdatedCount = computed(() =>
  inspectedResults.value.filter((r) => r.status === "outdated").length,
);
const failedCount = computed(() =>
  inspectedResults.value.filter((r) => r.status === "failed").length,
);
const retryableResults = computed(() =>
  inspectedResults.value.filter((r) => r.status === "outdated" || r.status === "failed"),
);
const batchActionLabel = computed(() => {
  if (outdatedCount.value === 0 && failedCount.value > 0) return `重试失败 (${failedCount.value})`;
  return `全部更新 (${retryableResults.value.length})`;
});
const anyUpgrading = computed(
  () =>
    upgradingAll.value ||
    Object.values(upgradingIds.value).some(Boolean) ||
    Object.values(installingIds.value).some(Boolean) ||
    Object.values(uninstallingIds.value).some(Boolean),
);
const batchProgress = computed(() => (upgradingAll.value ? store.agentUpdateProgress : null));
const activeBatchId = computed(() =>
  upgradingAll.value &&
  store.agentUpdateProgress?.stage !== "done" &&
  !store.agentUpdateProgress?.result
    ? store.agentUpdateProgress?.agentId ?? ""
    : "",
);

function isAgentUpdating(id: string): boolean {
  return (
    Boolean(upgradingIds.value[id]) ||
    Boolean(installingIds.value[id]) ||
    Boolean(uninstallingIds.value[id]) ||
    activeBatchId.value === id
  );
}

function busyLabelOf(id: string): string {
  if (installingIds.value[id]) return "安装中…";
  if (uninstallingIds.value[id]) return "卸载中…";
  return "更新中…";
}

function progressOf(id: string) {
  return store.agentUpdateProgressById[id] ?? null;
}

function logsOf(id: string): string[] {
  return store.agentUpdateLogsById[id] ?? [];
}

/** Newest line last, but rendered in a flex-col-reverse box so it stays pinned to the bottom. */
function reversedLogsOf(id: string): string[] {
  return [...logsOf(id)].reverse();
}

function installErrorOf(id: string): string {
  return installErrorById.value[id] ?? "";
}

function clearInstallLog(id: string) {
  delete store.agentUpdateLogsById[id];
  const next = { ...installErrorById.value };
  delete next[id];
  installErrorById.value = next;
}

function formatElapsed(startedAt?: number): string {
  if (!startedAt) return "";
  const secs = Math.max(0, Math.floor((nowTick.value - startedAt) / 1000));
  const m = Math.floor(secs / 60);
  const s = secs % 60;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

function isQuietDownloading(id: string): boolean {
  const stage = progressOf(id)?.stage;
  if (stage !== "installing" && stage !== "upgrading") return false;
  const last = lastLogAt.value[id] ?? opStartedAt.value[id];
  return Boolean(last && nowTick.value - last >= 12_000);
}

function isIndeterminateStage(id: string): boolean {
  const stage = progressOf(id)?.stage;
  return stage === "installing" || stage === "upgrading";
}

function canCancelRow(id: string): boolean {
  return Boolean(installingIds.value[id] || upgradingIds.value[id]);
}

async function copyLogs(id: string) {
  const lines = logsOf(id);
  if (!lines.length) return;
  try {
    await navigator.clipboard.writeText(lines.join("\n"));
    message.success("已复制日志");
  } catch {
    message.error("复制失败");
  }
}

watch(
  anyUpgrading,
  (active) => {
    if (active && tickTimer === null) {
      nowTick.value = Date.now();
      tickTimer = window.setInterval(() => {
        nowTick.value = Date.now();
      }, 1000);
    } else if (!active && tickTimer !== null) {
      window.clearInterval(tickTimer);
      tickTimer = null;
    }
  },
  { immediate: true },
);

const unsubAgentUpdate = onAgentUpdate((p) => {
  if (p.agentId) {
    if (!opStartedAt.value[p.agentId] && (p.stage === "installing" || p.stage === "upgrading")) {
      opStartedAt.value = { ...opStartedAt.value, [p.agentId]: Date.now() };
    }
    if (p.line) {
      lastLogAt.value = { ...lastLogAt.value, [p.agentId]: Date.now() };
    }
  }
  if (!p.result) return;
  const updated = p.result;
  if (p.stage === "inspecting") {
    if (isAgentUpdating(updated.id)) return;
    patchReportResult(updated);
    if (inspectingIds.value[updated.id]) {
      inspectingIds.value = { ...inspectingIds.value, [updated.id]: false };
    }
    if (updated.status === "up-to-date" || updated.status === "ahead" || updated.status === "updated") {
      delete store.agentUpdateLogsById[updated.id];
    }
    return;
  }
  patchReportResult(updated);
  if (updated.status === "updated") {
    clearInstallLog(updated.id);
    if (upgradingAll.value) void refreshAgents();
  } else if (updated.status === "failed") {
    const errMsg = `${updated.agent} 更新失败：${updated.note || "请检查终端输出"}`;
    installErrorById.value = { ...installErrorById.value, [updated.id]: errMsg };
  }
  if (!upgradingIds.value[updated.id] && !installingIds.value[updated.id] && !uninstallingIds.value[updated.id]) {
    delete store.agentUpdateProgressById[updated.id];
    if (opStartedAt.value[updated.id]) {
      const nextStarted = { ...opStartedAt.value };
      delete nextStarted[updated.id];
      opStartedAt.value = nextStarted;
    }
    if (lastLogAt.value[updated.id]) {
      const nextLast = { ...lastLogAt.value };
      delete nextLast[updated.id];
      lastLogAt.value = nextLast;
    }
  }
});

onBeforeUnmount(() => {
  unsubAgentUpdate();
  store.themePreview = null;
  store.terminalPreview = null;
  if (tickTimer !== null) {
    window.clearInterval(tickTimer);
    tickTimer = null;
  }
});

function footerNoteOf(r: AgentUpdateResult): string {
  if (!r.note) return "";
  // Avoid duplicating the same failure summary when it is already shown in the log card's error bar.
  if (r.status === "failed" && installErrorOf(r.id)) return "";
  return r.note;
}

async function inspectOne(agentId: string) {
  if (inspectingIds.value[agentId] || isAgentUpdating(agentId)) return;
  const ver = bumpAgentVersion(agentId);
  inspectingIds.value = { ...inspectingIds.value, [agentId]: true };
  try {
    const report = await api.inspectAgentUpdates({ only: [agentId], bump: miseBump.value });
    if (agentOpVersion[agentId] !== ver) return;
    const hit = report.results?.[0];
    if (hit) {
      patchReportResult(hit);
      if (hit.status === "up-to-date" || hit.status === "ahead" || hit.status === "updated") {
        clearInstallLog(hit.id);
      }
    }
    if (report.warnings?.length) {
      reportWarnings.value = Array.from(new Set([...reportWarnings.value, ...report.warnings]));
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    if (agentOpVersion[agentId] === ver) {
      inspectingIds.value = { ...inspectingIds.value, [agentId]: false };
    }
  }
}

async function inspectUpdates() {
  if (inspectingAll.value) return;
  inspectingAll.value = true;
  const snapVersions: Record<string, number> = {};
  const nextInspecting: Record<string, boolean> = { ...inspectingIds.value };
  for (const spec of MANAGED_AGENT_SPECS) {
    if (!isAgentUpdating(spec.id) && !inspectingIds.value[spec.id]) {
      snapVersions[spec.id] = bumpAgentVersion(spec.id);
      nextInspecting[spec.id] = true;
    }
  }
  inspectingIds.value = nextInspecting;
  try {
    const report = await api.inspectAgentUpdates({ bump: miseBump.value });
    const merged = { ...resultsById.value };
    const nextErrors = { ...installErrorById.value };
    for (const r of report.results ?? []) {
      const snap = snapVersions[r.id];
      if (snap === undefined || agentOpVersion[r.id] !== snap || isAgentUpdating(r.id)) {
        continue;
      }
      merged[r.id] = r;
      delete nextErrors[r.id];
      if (r.status === "up-to-date" || r.status === "ahead" || r.status === "updated") {
        delete store.agentUpdateLogsById[r.id];
      }
    }
    resultsById.value = merged;
    installErrorById.value = nextErrors;
    reportWarnings.value = report.warnings ?? [];
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    inspectingAll.value = false;
    const cleared = { ...inspectingIds.value };
    for (const [id, snap] of Object.entries(snapVersions)) {
      if (agentOpVersion[id] === snap) {
        cleared[id] = false;
      }
    }
    inspectingIds.value = cleared;
  }
}

async function upgradeOne(item: AgentUpdateResult) {
  if (upgradingIds.value[item.id] || upgradingAll.value) return;
  bumpAgentVersion(item.id);
  upgradingIds.value = { ...upgradingIds.value, [item.id]: true };
  clearInstallLog(item.id);
  const started = Date.now();
  opStartedAt.value = { ...opStartedAt.value, [item.id]: started };
  lastLogAt.value = { ...lastLogAt.value, [item.id]: started };
  store.agentUpdateProgressById[item.id] = {
    stage: "inspecting",
    agentId: item.id,
    agentName: item.agent,
    completed: 0,
    total: 1,
    percent: 10,
    message: item.status === "failed" ? "准备重试更新…" : "准备更新…",
  };
  try {
    const res = await api.upgradeAgents({ only: [item.id], bump: miseBump.value });
    const updated = res.results?.[0];
    if (updated) {
      patchReportResult(updated);
    }
    if (res.warnings?.length) {
      reportWarnings.value = Array.from(new Set([...reportWarnings.value, ...res.warnings]));
    }
    if (updated?.status === "updated") {
      message.success(`${item.agent} 已更新到 ${updated.current ?? updated.target ?? "最新版"}`);
      clearInstallLog(item.id);
      void refreshAgents();
    } else if (updated?.status === "up-to-date" || updated?.status === "ahead") {
      clearInstallLog(item.id);
      if (updated.note) message.info(`${item.agent}：${updated.note}`);
      else message.success(`${item.agent} 已是最新版本`);
      void refreshAgents();
    } else if (updated?.status === "failed") {
      const errMsg = `${item.agent} 更新失败：${updated.note || "请检查终端输出"}`;
      installErrorById.value = { ...installErrorById.value, [item.id]: errMsg };
      message.error(errMsg);
    } else if (updated?.note) {
      message.info(`${item.agent}：${updated.note}`);
    }
  } catch (e) {
    const text = e instanceof Error ? e.message : String(e);
    if (text.includes("已取消")) {
      message.info(text);
    } else {
      installErrorById.value = { ...installErrorById.value, [item.id]: text };
      message.error(text);
    }
  } finally {
    upgradingIds.value = { ...upgradingIds.value, [item.id]: false };
    delete store.agentUpdateProgressById[item.id];
    const nextStarted = { ...opStartedAt.value };
    delete nextStarted[item.id];
    opStartedAt.value = nextStarted;
    const nextLast = { ...lastLogAt.value };
    delete nextLast[item.id];
    lastLogAt.value = nextLast;
  }
}

async function upgradeAll() {
  if (upgradingAll.value) return;
  const targets = retryableResults.value;
  if (targets.length === 0) return;
  // Single remaining item: reuse the row-level flow so progress and cancel stay on that card.
  if (targets.length === 1) {
    await upgradeOne(targets[0]);
    return;
  }
  const targetIds = targets.map((r) => r.id);
  upgradingAll.value = true;
  opStartedAt.value = { ...opStartedAt.value, __batch__: Date.now() };
  for (const id of targetIds) {
    clearInstallLog(id);
  }
  store.agentUpdateProgress = {
    stage: "inspecting",
    completed: 0,
    total: targetIds.length,
    percent: 4,
    message: outdatedCount.value === 0 ? "准备重试失败项…" : "准备更新…",
  };
  try {
    const res = await api.upgradeAgents({ only: targetIds, bump: miseBump.value });
    const merged = { ...resultsById.value };
    for (const r of res.results ?? []) {
      merged[r.id] = r;
    }
    resultsById.value = merged;
    if (res.warnings?.length) {
      reportWarnings.value = Array.from(new Set([...reportWarnings.value, ...res.warnings]));
    }
    for (const r of res.results ?? []) {
      if (r.status === "updated" || r.status === "up-to-date" || r.status === "ahead") {
        clearInstallLog(r.id);
      } else if (r.status === "failed") {
        installErrorById.value = {
          ...installErrorById.value,
          [r.id]: `${r.agent} 更新失败：${r.note || "请检查终端输出"}`,
        };
      }
    }
    if (res.summary.updated > 0 && res.summary.failed > 0) {
      message.warning(`已更新 ${res.summary.updated} 个，${res.summary.failed} 个失败，可点击重试`);
      void refreshAgents();
    } else if (res.summary.updated > 0) {
      message.success(`已更新 ${res.summary.updated} 个 Agent`);
      void refreshAgents();
    } else if (res.summary.failed > 0) {
      message.error(`${res.summary.failed} 个 Agent 更新失败，可点击重试`);
    } else {
      message.info("没有需要更新的 Agent");
    }
  } catch (e) {
    const text = e instanceof Error ? e.message : String(e);
    if (text.includes("已取消")) message.info(text);
    else message.error(text);
  } finally {
    upgradingAll.value = false;
    cancellingBatch.value = false;
    for (const r of Object.values(resultsById.value)) {
      if (!upgradingIds.value[r.id] && !installingIds.value[r.id] && !uninstallingIds.value[r.id]) {
        delete store.agentUpdateProgressById[r.id];
      }
    }
    const nextStarted = { ...opStartedAt.value };
    delete nextStarted.__batch__;
    const nextLast = { ...lastLogAt.value };
    for (const id of Object.keys(nextStarted)) {
      if (!upgradingIds.value[id] && !installingIds.value[id] && !uninstallingIds.value[id]) {
        delete nextStarted[id];
      }
    }
    for (const id of Object.keys(nextLast)) {
      if (!upgradingIds.value[id] && !installingIds.value[id] && !uninstallingIds.value[id]) {
        delete nextLast[id];
      }
    }
    opStartedAt.value = nextStarted;
    lastLogAt.value = nextLast;
  }
}

async function cancelBatchUpgrade() {
  if (cancellingBatch.value) return;
  cancellingBatch.value = true;
  try {
    await api.cancelAgentInstall(activeBatchId.value || "");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    cancellingBatch.value = false;
  }
}

function patchReportResult(updated: AgentUpdateResult) {
  resultsById.value = { ...resultsById.value, [updated.id]: updated };
}

function installMenuFor(item: AgentUpdateResult) {
  const chs = item.installChannels ?? [];
  return {
    items: chs.map((ch) => ({
      key: ch,
      label: `通过 ${ch === "brew" ? "Homebrew" : ch} 安装`,
    })),
    onClick: ({ key }: { key: string }) => {
      void installOne(item, key as AgentUpdateChannel);
    },
  };
}

async function installOne(item: AgentUpdateResult, channel: AgentUpdateChannel) {
  if (isAgentUpdating(item.id) || upgradingAll.value) return;
  bumpAgentVersion(item.id);
  installingIds.value = { ...installingIds.value, [item.id]: true };
  clearInstallLog(item.id);
  const started = Date.now();
  opStartedAt.value = { ...opStartedAt.value, [item.id]: started };
  lastLogAt.value = { ...lastLogAt.value, [item.id]: started };
  store.agentUpdateProgressById[item.id] = {
    stage: "installing",
    agentId: item.id,
    agentName: item.agent,
    completed: 0,
    total: 1,
    percent: 12,
    message: `准备通过 ${channel} 安装 ${item.agent}…`,
  };
  try {
    const updated = await api.installAgent(item.id, channel);
    if (updated) patchReportResult(updated);
    message.success(`${item.agent} 已通过 ${channel} 安装完成`);
    clearInstallLog(item.id);
    void refreshAgents();
  } catch (e) {
    const text = e instanceof Error ? e.message : String(e);
    if (text.includes("已取消")) {
      message.info(text);
    } else {
      // Keep the log on screen: it is the only place that says why it failed.
      installErrorById.value = { ...installErrorById.value, [item.id]: text };
      message.error(text);
    }
  } finally {
    installingIds.value = { ...installingIds.value, [item.id]: false };
    delete store.agentUpdateProgressById[item.id];
    const nextStarted = { ...opStartedAt.value };
    delete nextStarted[item.id];
    opStartedAt.value = nextStarted;
    const nextLast = { ...lastLogAt.value };
    delete nextLast[item.id];
    lastLogAt.value = nextLast;
  }
}

async function cancelInstall(id: string) {
  if (cancellingIds.value[id]) return;
  cancellingIds.value = { ...cancellingIds.value, [id]: true };
  try {
    await api.cancelAgentInstall(id);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    cancellingIds.value = { ...cancellingIds.value, [id]: false };
  }
}

async function confirmUninstall() {
  const item = uninstallTarget.value;
  uninstallTarget.value = null;
  if (!item || isAgentUpdating(item.id) || upgradingAll.value) return;
  bumpAgentVersion(item.id);
  uninstallingIds.value = { ...uninstallingIds.value, [item.id]: true };
  store.agentUpdateProgressById[item.id] = {
    stage: "uninstalling",
    agentId: item.id,
    agentName: item.agent,
    completed: 0,
    total: 1,
    percent: 15,
    message: `准备卸载 ${item.agent}…`,
  };
  try {
    const updated = await api.uninstallAgent(item.id);
    if (updated) patchReportResult(updated);
    if (updated && updated.status !== "not-installed") {
      message.warning(
        `${item.agent} 已从 ${channelText(item.channel)} 移除，但 PATH 上仍检测到其他安装（${updated.path || channelText(updated.channel)}）`,
      );
    } else {
      message.success(`${item.agent} 已卸载`);
    }
    void refreshAgents();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    uninstallingIds.value = { ...uninstallingIds.value, [item.id]: false };
    delete store.agentUpdateProgressById[item.id];
  }
}

function statusText(status: AgentUpdateResult["status"]): string {
  switch (status) {
    case "updated":
      return "已更新";
    case "up-to-date":
      return "已是最新";
    case "ahead":
      return "高于最新";
    case "outdated":
      return "可更新";
    case "skipped":
      return "已跳过";
    case "failed":
      return "失败";
    case "not-installed":
      return "未安装";
  }
}

function channelText(ch?: AgentUpdateResult["channel"]): string {
  if (!ch) return "";
  if (ch === "unknown") return "未知渠道";
  return ch;
}

async function checkUpdates() {
  try {
    await api.checkUpdates();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function openExternalUrl(url: string) {
  if (!inApp) {
    window.open(url, "_blank", "noopener");
    return;
  }
  try {
    await api.openLink(url, "");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function testNotify() {
  try {
    await sendTestNotification(local.value?.notifySound !== false);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function save() {
  if (!local.value) return;
  saving.value = true;
  const prevAgents = store.settings?.agents ?? {};
  const nextAgents = local.value.agents ?? {};
  try {
    await saveSettings({ ...local.value, bots: store.settings?.bots ?? [] });
    // Clear cached model lists for any agent whose launch command/args/env changed.
    const allIds = new Set([...Object.keys(prevAgents), ...Object.keys(nextAgents)]);
    for (const id of allIds) {
      const a = prevAgents[id];
      const b = nextAgents[id];
      if (
        (a?.command ?? "") !== (b?.command ?? "") ||
        JSON.stringify(a?.args ?? []) !== JSON.stringify(b?.args ?? []) ||
        JSON.stringify(a?.env ?? {}) !== JSON.stringify(b?.env ?? {})
      ) {
        delete store.cachedModels[id];
        delete store.probeErrors[id];
      }
    }
    store.themePreview = null;
    store.terminalPreview = null;
    message.success("已保存");
    emit("update:open", false);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    saving.value = false;
  }
}

function addCustom() {
  if (!local.value) return;
  const agent: CustomAgent = { id: "", name: "", command: "", args: [], env: {} };
  local.value.customAgents = [...(local.value.customAgents ?? []), agent];
}

function removeCustom(i: number) {
  local.value?.customAgents?.splice(i, 1);
}

const overrideOf = (id: string) => local.value?.agents?.[id] ?? {};
function setOverride(id: string, patch: Record<string, unknown>) {
  if (!local.value) return;
  local.value.agents = { ...(local.value.agents ?? {}), [id]: { ...(local.value.agents?.[id] ?? {}), ...patch } };
}

function toggleCmdEditor(id: string) {
  editingCmd.value[id] = !editingCmd.value[id];
}

// Per-agent default startup model for normal Chats (strictly isolated from Bots & Spaces).
function modelOptionsFor(agentId: string) {
  const cfg = store.cachedModels[agentId];
  const opts = [
    { value: "", label: "跟随 Agent 默认模型", credit: null as string | null },
    ...flattenModels(cfg).map((m) => ({
      value: m.value,
      label: m.label,
      credit: creditOf(m.description),
    })),
  ];
  const cur = local.value?.chatModels?.[agentId]?.value ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({ value: cur, label: resolveModelLabel(cfg, cur), credit: null });
  }
  return opts;
}

function ensureModelsLoaded(agentId: string) {
  const known = store.agents.find((a) => a.id === agentId);
  if (!known?.available) return;
  if (!store.cachedModels[agentId] && !store.probingModels[agentId]) {
    void probeModels(agentId, "");
  }
}

async function onRefreshAgentModels(agentId: string) {
  try {
    await refreshModels(agentId, "");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function setChatDefaultModel(agentId: string, value: string) {
  if (!local.value) return;
  const next = { ...(local.value.chatModels ?? {}) };
  if (!value) {
    delete next[agentId];
  } else {
    const configId = store.cachedModels[agentId]?.id || next[agentId]?.configId || "model";
    next[agentId] = { configId, value };
  }
  local.value.chatModels = next;
}

// CodeBuddy China / International site selector (stored in agents.codebuddy.env).
type CodeBuddySite = "auto" | "internal" | "intl";

function codebuddySiteOf(): CodeBuddySite {
  const env = overrideOf("codebuddy").env;
  if (!env || !Object.prototype.hasOwnProperty.call(env, "CODEBUDDY_INTERNET_ENVIRONMENT")) {
    return "auto";
  }
  const v = (env.CODEBUDDY_INTERNET_ENVIRONMENT ?? "").trim().toLowerCase();
  return v === "internal" || v === "cn" || v === "china" ? "internal" : "intl";
}

function setCodebuddySite(site: CodeBuddySite) {
  const prev = codebuddySiteOf();
  const curEnv = { ...(overrideOf("codebuddy").env ?? {}) };
  if (site === "auto") {
    delete curEnv.CODEBUDDY_INTERNET_ENVIRONMENT;
  } else if (site === "internal") {
    curEnv.CODEBUDDY_INTERNET_ENVIRONMENT = "internal";
  } else {
    curEnv.CODEBUDDY_INTERNET_ENVIRONMENT = "";
  }
  setOverride("codebuddy", { env: curEnv });
  if (prev !== site && local.value?.chatModels?.codebuddy) {
    const nextModels = { ...local.value.chatModels };
    delete nextModels.codebuddy;
    local.value.chatModels = nextModels;
  }
}

const navGroups = [
  {
    label: "Agent",
    items: [
      { key: "agents", label: "ACP 供应商", desc: "启停内置 Agent、覆盖启动命令或添加自定义 ACP 命令", icon: ApiOutlined },
      { key: "updates", label: "Agent 管理", desc: "按本机环境安装、原渠道升级或卸载 Agent", icon: AppstoreOutlined },
    ],
  },
  {
    label: "应用",
    items: [
      { key: "general", label: "通用", desc: "文件预览、发送快捷键与运行环境", icon: SettingOutlined },
      { key: "transfer", label: "导入与导出", desc: "按 Agent 勾选迁移聊天会话，保留完整记录", icon: SwapOutlined },
      { key: "appearance", label: "外观", desc: "浅色深色、背景质感、Logo 配色与会话宽度", icon: BgColorsOutlined },
      { key: "terminal", label: "终端", desc: "终端字体、字号、行高、光标样式与默认 Shell", icon: CodeOutlined },
      { key: "notify", label: "通知", desc: "站内汇总、待确认提醒、会话完成通知与提示音", icon: BellOutlined },
      { key: "remote", label: "远程控制", desc: "零服务器端到端加密远程访问、扫码配对与手机审批通知", icon: CloudServerOutlined },
      { key: "about", label: "关于", desc: "版本信息与软件更新", icon: InfoCircleOutlined },
    ],
  },
] as const;

const agentAccessNav = {
  key: "agentAccess",
  label: "Agent 接入",
  desc: "让其他机器上的 Agent 凭凭证连接本机",
  icon: RobotOutlined,
} as const;

// Managed on this machine only: hidden in a browser and while a remote host is active.
type NavItem = (typeof navGroups)[number]["items"][number] | typeof agentAccessNav;
const visibleNavGroups = computed(() =>
  navGroups.map((g) => {
    const items: NavItem[] = [];
    for (const item of g.items) {
      items.push(item);
      if (item.key === "remote" && agentAdminAvailable()) items.push(agentAccessNav);
    }
    return { label: g.label, items };
  }),
);

watch(agentAdminAvailable, (available) => {
  if (!available && tab.value === "agentAccess") tab.value = "remote";
});

const activeNav = computed(() => {
  for (const g of visibleNavGroups.value) {
    const hit = g.items.find((i) => i.key === tab.value);
    if (hit) return hit;
  }
  return navGroups[0].items[0];
});
</script>

<template>
  <Modal
    :open="props.open"
    :width="780"
    :footer="null"
    :closable="false"
    wrap-class-name="xc-settings-modal"
    centered
    @cancel="emit('update:open', false)"
  >
    <div
      class="flex flex-col md:flex-row min-h-0 w-full overflow-hidden h-[min(88dvh,640px)] md:h-[min(74dvh,580px)] md:min-h-[460px]"
    >
      <!-- Left Navigation Sidebar (horizontal pill bar on mobile) -->
      <aside class="w-full md:w-[180px] flex-none bg-hover border-0 border-b md:border-b-0 md:border-r border-solid border-line flex flex-col p-2.5 md:p-3 select-none">
        <div class="px-1.5 md:px-2 pt-0.5 pb-2 md:pb-2.5 flex items-center justify-between gap-2">
          <span class="text-[13.5px] font-semibold text-ink tracking-[-0.01em]">设置</span>
          <button
            type="button"
            class="md:hidden inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-active hover:text-ink"
            aria-label="关闭设置"
            @click="emit('update:open', false)"
          >
            <CloseOutlined class="text-[13px]" />
          </button>
        </div>

        <nav class="flex-1 min-h-0 overflow-x-auto md:overflow-x-visible md:overflow-y-auto flex flex-row md:flex-col gap-1.5 md:gap-3.5 pb-0.5 md:pb-0" aria-label="设置分类">
          <div v-for="group in visibleNavGroups" :key="group.label" class="flex flex-row md:flex-col gap-1 md:gap-0.5 flex-none">
            <div class="hidden md:block px-2 pb-1 text-[10.5px] fw-560 text-ink-3 uppercase tracking-[0.04em]">
              {{ group.label }}
            </div>
            <button
              v-for="item in group.items"
              :key="item.key"
              type="button"
              class="w-auto md:w-full h-[32px] px-2.5 border-0 rounded-[8px] flex items-center gap-1.5 md:gap-2 text-left text-[12.5px] whitespace-nowrap cursor-pointer transition-all duration-140 flex-none"
              :class="
                tab === item.key
                  ? 'bg-modal text-ink fw-580 shadow-card'
                  : 'bg-transparent text-ink-2 font-normal hover:bg-active hover:text-ink'
              "
              :aria-current="tab === item.key ? 'page' : undefined"
              @click="tab = item.key"
            >
              <component :is="item.icon" class="text-[13.5px] flex-none" :class="tab === item.key ? 'text-ink' : 'text-ink-3'" />
              <span class="md:flex-1 truncate">{{ item.label }}</span>
              <span
                v-if="item.key === 'updates' && outdatedCount > 0"
                class="px-1.5 h-[17px] rounded-full bg-warn-soft text-warn text-[10.5px] font-mono inline-flex items-center justify-center flex-none"
              >
                {{ outdatedCount }}
              </span>
              <span
                v-else-if="item.key === 'updates' && failedCount > 0"
                class="px-1.5 h-[17px] rounded-full bg-err-soft text-err text-[10.5px] font-mono inline-flex items-center justify-center flex-none"
              >
                {{ failedCount }}
              </span>
              <span
                v-else-if="item.key === 'remote' && (store.remoteStatus?.pendingPairs?.length ?? 0) > 0"
                class="px-1.5 h-[17px] rounded-full bg-warn-soft text-warn text-[10.5px] font-mono inline-flex items-center justify-center flex-none"
              >
                {{ store.remoteStatus?.pendingPairs?.length }}
              </span>
              <span
                v-else-if="item.key === 'remote' && store.remoteStatus?.running"
                class="w-[7px] h-[7px] rounded-full bg-ok flex-none"
              />
            </button>
          </div>
        </nav>

        <div class="hidden md:flex pt-2.5 mt-2 border-0 border-t border-solid border-line px-2 items-center gap-1.5">
          <VaneLogo :size="16" class="flex-none" />
          <div class="text-[11px] font-mono text-ink-3 truncate">Vane {{ store.boot?.version || "" }}</div>
        </div>
      </aside>

      <!-- Right Content Pane -->
      <div class="flex-1 min-w-0 min-h-0 flex flex-col bg-modal">
        <header class="hidden md:flex flex-none h-[54px] px-5 border-0 border-b border-solid border-line items-center justify-between gap-3">
          <div class="min-w-0">
            <div class="text-[14px] font-semibold text-ink leading-tight">{{ activeNav.label }}</div>
            <div class="text-[11.5px] text-ink-3 truncate mt-[2px]">{{ activeNav.desc }}</div>
          </div>
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
            aria-label="关闭设置"
            @click="emit('update:open', false)"
          >
            <CloseOutlined class="text-[12.5px]" />
          </button>
        </header>

        <div
          class="flex-1 min-h-0"
          :class="tab === 'transfer' ? 'overflow-hidden' : 'overflow-y-auto px-5 py-4'"
        >
          <!-- ACP Providers -->
          <div v-if="tab === 'agents'" class="flex flex-col gap-2.5">
            <div class="flex items-center justify-between gap-2">
              <span class="text-[11.5px] text-ink-3">默认启动模型仅作用于普通对话，不影响 Bot 与协作空间配置</span>
              <button
                type="button"
                class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-2 cursor-pointer text-[12px] px-1.5 py-[2px] rounded-[6px] flex-none transition-colors duration-120 hover:bg-hover hover:text-ink"
                @click="refreshAgents"
              >
                <ReloadOutlined /> 重新检测
              </button>
            </div>

          <div v-if="agents.length === 0" class="flex flex-col gap-[7px]">
            <div
              v-for="n in 4"
              :key="n"
              class="border border-solid border-line rounded-[10px] px-3 py-2.5 bg-hover"
            >
              <Skeleton active :title="{ width: n % 2 === 0 ? '36%' : '42%' }" :paragraph="{ rows: 1, width: '72%' }" />
            </div>
          </div>
          <div v-else class="flex flex-col gap-[7px]">
            <div
              v-for="a in agents"
              :key="a.id"
              class="border border-solid border-line rounded-[10px] px-3 py-2.5 bg-hover transition-colors duration-140 hover:border-line-strong"
            >
              <div class="flex items-center gap-2">
                <span class="w-6 h-6 rounded-[7px] bg-modal border border-solid border-line inline-flex items-center justify-center flex-none">
                  <ProviderIcon :id="a.id" :name="a.name" :size="15" />
                </span>
                <span class="text-[13px] fw-550 text-ink">{{ a.name }}</span>
                <Tag v-if="a.custom" :bordered="false" class="m-0 text-[10.5px] leading-[18px]">自定义</Tag>
                <span class="inline-flex items-center gap-[5px] text-[11.5px]" :class="a.available ? 'text-ok' : 'text-ink-3'">
                  <i class="w-[5px] h-[5px] rounded-full" :class="a.available ? 'bg-ok opacity-100' : 'bg-ink-3 opacity-55'" />
                  {{ a.available ? "已就绪" : "未安装" }}
                </span>
                <span class="flex-1" />
                <Tooltip v-if="!a.custom" title="自定义启动命令">
                  <button
                    type="button"
                    class="inline-grid place-items-center w-6 h-6 border-0 p-0 rounded-[6px] cursor-pointer text-[12px] transition-colors duration-120"
                    :class="
                      editingCmd[a.id] || Boolean(overrideOf(a.id).command)
                        ? 'bg-active text-ink'
                        : 'bg-transparent text-ink-3 hover:bg-active hover:text-ink'
                    "
                    @click="toggleCmdEditor(a.id)"
                  >
                    <EditOutlined />
                  </button>
                </Tooltip>
                <Switch
                  v-if="!a.custom"
                  size="small"
                  :checked="!overrideOf(a.id).disabled"
                  @change="(v: unknown) => setOverride(a.id, { disabled: !v })"
                />
              </div>

              <!-- Per-agent startup model & CodeBuddy site config -->
              <div
                v-if="a.available || a.id === 'codebuddy' || Boolean(local?.chatModels?.[a.id]?.value)"
                class="mt-2 pt-2 border-0 border-t border-dashed border-line flex flex-col gap-2"
              >
                <div class="flex items-center justify-between gap-2">
                  <div class="flex items-center gap-1 text-[11.5px] text-ink-2 flex-none">
                    <span>默认启动模型</span>
                    <Tooltip v-if="a.available" title="刷新该 Agent 的可用模型列表">
                      <button
                        type="button"
                        class="inline-grid place-items-center w-5 h-5 border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-active hover:text-ink disabled:opacity-45 disabled:cursor-not-allowed"
                        :disabled="Boolean(store.probingModels[a.id])"
                        @click="onRefreshAgentModels(a.id)"
                      >
                        <ReloadOutlined :spin="Boolean(store.probingModels[a.id])" class="text-[11px]" />
                      </button>
                    </Tooltip>
                  </div>
                  <Select
                    :value="local?.chatModels?.[a.id]?.value || ''"
                    size="small"
                    class="w-[230px]"
                    :loading="Boolean(store.probingModels[a.id])"
                    :options="modelOptionsFor(a.id)"
                    placeholder="跟随 Agent 默认模型"
                    @focus="ensureModelsLoaded(a.id)"
                    @open-change="(open: boolean) => open && ensureModelsLoaded(a.id)"
                    @change="(v: unknown) => setChatDefaultModel(a.id, String(v ?? ''))"
                  >
                    <template #optionRender="{ option }">
                      <div class="flex items-center justify-between gap-2 min-w-0">
                        <span class="truncate">{{ option.label }}</span>
                        <span
                          v-if="option.data?.credit"
                          class="text-[10.5px] font-mono px-1 rounded flex-none"
                          :class="isFreeCredit(option.data.credit) ? 'bg-ok-soft text-ok' : 'bg-hover text-ink-3'"
                        >
                          {{ isFreeCredit(option.data.credit) ? "免费" : option.data.credit }}
                        </span>
                      </div>
                    </template>
                  </Select>
                </div>

                <div v-if="a.id === 'codebuddy'" class="flex items-center justify-between gap-2">
                  <Tooltip title="自动模式会读取终端环境变量与 ~/.codebuddy/settings.json；若无法自动区分国内站/国际站，可在此手动指定">
                    <span class="text-[11.5px] text-ink-2 flex-none cursor-help">登录环境</span>
                  </Tooltip>
                  <div
                    class="inline-flex items-center gap-[2px] p-[2px] rounded-[7px] bg-modal border border-solid border-line-strong"
                    role="radiogroup"
                    aria-label="CodeBuddy 登录环境"
                  >
                    <button
                      v-for="opt in [
                        { value: 'auto', label: '自动' },
                        { value: 'internal', label: '国内站' },
                        { value: 'intl', label: '国际站' },
                      ]"
                      :key="opt.value"
                      type="button"
                      role="radio"
                      :aria-checked="codebuddySiteOf() === opt.value"
                      class="h-[22px] px-2.5 border-0 rounded-[5px] text-[11.5px] cursor-pointer whitespace-nowrap transition-colors"
                      :class="
                        codebuddySiteOf() === opt.value
                          ? 'bg-ink-solid text-ink-inv fw-560'
                          : 'bg-transparent text-ink-2 hover:text-ink'
                      "
                      @click="setCodebuddySite(opt.value as CodeBuddySite)"
                    >
                      {{ opt.label }}
                    </button>
                  </div>
                </div>
              </div>

              <div v-if="!a.custom && (editingCmd[a.id] || overrideOf(a.id).command)" class="mt-2">
                <Input
                  size="small"
                  class="font-mono"
                  placeholder="覆盖启动命令（留空使用默认）"
                  :value="overrideOf(a.id).command ?? ''"
                  @change="(e: Event) => setOverride(a.id, { command: (e.target as HTMLInputElement).value, args: [] })"
                />
              </div>
            </div>
          </div>

          <div class="mt-1 pt-2 border-0 border-t border-solid border-line">
            <div class="flex items-center justify-between mb-1">
              <span class="text-[12px] fw-550 text-ink-2">自定义 Agent</span>
              <Button size="small" type="text" @click="addCustom">
                <template #icon><PlusOutlined /></template>
                添加
              </Button>
            </div>
            <div v-for="(c, i) in local?.customAgents ?? []" :key="i" class="flex gap-[6px] mt-[6px]">
              <Input v-model:value="c.name" placeholder="名称" size="small" class="w-[110px]" />
              <Input v-model:value="c.command" placeholder="命令" size="small" class="font-mono flex-1" />
              <Input
                :value="(c.args ?? []).join(' ')"
                placeholder="参数"
                size="small"
                class="font-mono flex-1"
                @change="(e: Event) => (c.args = (e.target as HTMLInputElement).value.split(/\s+/).filter(Boolean))"
              />
              <Button size="small" type="text" danger @click="removeCustom(i)">
                <template #icon><DeleteOutlined /></template>
              </Button>
            </div>
          </div>
          </div>

          <!-- Agent Updates -->
          <div v-else-if="tab === 'updates'" class="flex flex-col gap-2.5">
            <section class="flex flex-col gap-2.5">
            <div class="flex items-center justify-between gap-2">
              <div class="min-w-0">
                <div class="flex items-center gap-2">
                  <span class="text-[13px] fw-550 text-ink">版本与安装</span>
                  <span
                    v-if="inspectingAll"
                    class="text-[11px] font-mono text-ink-3 px-1.5 py-[1px] rounded-full bg-hover border border-solid border-line"
                  >
                    已检测 {{ inspectedCount }}/{{ MANAGED_AGENT_SPECS.length }}
                  </span>
                </div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">每个 Agent 独立检测与更新，检测完成即可直接操作</div>
              </div>
            <div class="inline-flex items-center gap-2 flex-none">
              <Tooltip title="开启后允许 mise upgrade --bump 改写全局 config.toml 中钉死的版本号">
                <label class="inline-flex items-center gap-[5px] text-[11.5px] text-ink-3 cursor-pointer">
                  <span>mise bump</span>
                  <Switch v-model:checked="miseBump" size="small" :disabled="anyUpgrading" />
                </label>
              </Tooltip>
              <button
                type="button"
                class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-2 cursor-pointer text-[12px] px-1.5 py-[2px] rounded-[6px] transition-colors duration-120 hover:not-disabled:bg-hover hover:not-disabled:text-ink disabled:opacity-50 disabled:cursor-not-allowed"
                :disabled="inspectingAll || anyUpgrading"
                @click="inspectUpdates"
              >
                <ReloadOutlined :spin="inspectingAll" /> 全部检测
              </button>
              <Button
                v-if="retryableResults.length > 0"
                size="small"
                type="primary"
                :loading="upgradingAll"
                :disabled="inspectingAll || anyUpgrading"
                @click="upgradeAll"
              >
                {{ batchActionLabel }}
              </Button>
            </div>
          </div>

          <div
            v-if="upgradingAll && batchProgress"
            class="px-[11px] py-[9px] rounded-[10px] border border-solid border-line-strong bg-surface-2 flex flex-col gap-[6px]"
          >
            <div class="flex items-center justify-between gap-2 text-[12px]">
              <span class="text-ink font-medium truncate">{{ batchProgress.message || "正在批量更新 Agent…" }}</span>
              <div class="inline-flex items-center gap-2 flex-none">
                <span class="text-[11px] text-ink-3 font-mono">
                  <template v-if="batchProgress.total > 0">{{ batchProgress.completed }}/{{ batchProgress.total }} · </template>
                  <template v-if="opStartedAt.__batch__">{{ formatElapsed(opStartedAt.__batch__) }} · </template>
                  {{ batchProgress.percent }}%
                </span>
                <button
                  type="button"
                  class="border-0 bg-transparent p-0 text-[11px] text-ink-3 cursor-pointer transition-colors duration-120 hover:text-err disabled:opacity-50 disabled:cursor-not-allowed"
                  :disabled="cancellingBatch"
                  @click="cancelBatchUpgrade"
                >
                  {{ cancellingBatch ? "取消中…" : "取消" }}
                </button>
              </div>
            </div>
            <div class="h-[5px] rounded-full bg-hover overflow-hidden">
              <div
                class="h-full rounded-full bg-ink-solid transition-[width] duration-350 ease-xc"
                :style="{ width: `${Math.max(4, Math.min(100, batchProgress.percent))}%` }"
              />
            </div>
          </div>

          <div class="flex flex-col gap-[6px]">
            <div
              v-for="row in managedRows"
              :key="row.id"
              class="border border-solid rounded-[10px] px-[10px] py-2 bg-hover transition-colors duration-140 hover:border-line-strong"
              :class="isAgentUpdating(row.id) ? 'border-line-strong' : 'border-line'"
            >
              <div class="flex items-center gap-2">
                <span class="w-6 h-6 rounded-[7px] bg-modal border border-solid border-line inline-flex items-center justify-center flex-none">
                  <ProviderIcon :id="row.id" :name="row.agent" :size="15" />
                </span>
                <span class="text-[13px] fw-550 text-ink min-w-0 max-w-[190px] truncate">{{ row.agent }}</span>
                <Tag v-if="row.result?.channel" :bordered="false" class="m-0 text-[10.5px] leading-[18px] font-mono">
                  {{ channelText(row.result.channel) }}
                </Tag>

                <!-- Per-row status indicator -->
                <span v-if="isAgentUpdating(row.id)" class="inline-flex items-center gap-[5px] text-[11.5px] text-ink-2">
                  <i class="w-[5px] h-[5px] rounded-full bg-ink-solid opacity-100 animate-[xc-pulse_1.2s_ease-in-out_infinite]" />
                  {{ busyLabelOf(row.id) }}
                </span>
                <span v-else-if="inspectingIds[row.id]" class="inline-flex items-center gap-[5px] text-[11.5px] text-ink-3">
                  <i class="w-[5px] h-[5px] rounded-full bg-ink-3 opacity-70 animate-xc-pulse-fast" />
                  检测中…
                </span>
                <span
                  v-else-if="row.result"
                  class="inline-flex items-center gap-[5px] text-[11.5px]"
                  :class="
                    row.result.status === 'up-to-date' || row.result.status === 'ahead' || row.result.status === 'updated'
                      ? 'text-ok'
                      : row.result.status === 'outdated' || row.result.status === 'skipped'
                        ? 'text-warn'
                        : row.result.status === 'failed'
                          ? 'text-err'
                          : 'text-ink-3'
                  "
                >
                  <i
                    class="w-[5px] h-[5px] rounded-full"
                    :class="
                      row.result.status === 'up-to-date' || row.result.status === 'ahead' || row.result.status === 'updated'
                        ? 'bg-ok opacity-100'
                        : row.result.status === 'outdated' || row.result.status === 'skipped'
                          ? 'bg-warn opacity-100'
                          : row.result.status === 'failed'
                            ? 'bg-err opacity-100'
                            : 'bg-ink-3 opacity-55'
                    "
                  />
                  {{ statusText(row.result.status) }}
                </span>
                <span
                  v-else
                  class="inline-flex items-center gap-[5px] text-[11.5px]"
                  :class="row.knownAvailable ? 'text-ink-2' : 'text-ink-3'"
                >
                  <i class="w-[5px] h-[5px] rounded-full" :class="row.knownAvailable ? 'bg-ok opacity-80' : 'bg-ink-3 opacity-55'" />
                  {{ row.knownAvailable ? "已安装 · 待检测" : "未检测" }}
                </span>

                <span class="flex-1" />
                <span v-if="row.result?.current" class="text-[11.5px] text-ink-2 whitespace-nowrap font-mono">
                  {{ row.result.current }}
                  <template v-if="row.result.target && row.result.target !== row.result.current"> → {{ row.result.target }}</template>
                </span>

                <!-- Per-row independent inspect button -->
                <Button
                  v-if="!row.result"
                  size="small"
                  :loading="Boolean(inspectingIds[row.id])"
                  :disabled="isAgentUpdating(row.id)"
                  @click="inspectOne(row.id)"
                >
                  {{ inspectingIds[row.id] ? "检测中" : "检测" }}
                </Button>
                <Tooltip v-else title="重新检测此 Agent">
                  <button
                    type="button"
                    class="inline-grid place-items-center w-6 h-6 border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[12px] transition-colors duration-120 hover:not-disabled:bg-active hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
                    :disabled="Boolean(inspectingIds[row.id]) || isAgentUpdating(row.id)"
                    @click="inspectOne(row.id)"
                  >
                    <ReloadOutlined :spin="Boolean(inspectingIds[row.id])" />
                  </button>
                </Tooltip>

                <template v-if="row.result">
                  <Button
                    v-if="row.result.status === 'outdated' || row.result.status === 'failed'"
                    size="small"
                    :type="row.result.status === 'failed' ? 'default' : 'primary'"
                    :loading="Boolean(upgradingIds[row.id])"
                    :disabled="upgradingAll || Boolean(inspectingIds[row.id]) || isAgentUpdating(row.id)"
                    @click="upgradeOne(row.result)"
                  >
                    {{ row.result.status === "failed" ? "重试" : "更新" }}
                  </Button>
                  <template v-if="row.result.status === 'not-installed'">
                    <Dropdown
                      v-if="row.result.installChannels && row.result.installChannels.length > 1"
                      :menu="installMenuFor(row.result)"
                      :trigger="['click']"
                      placement="bottomRight"
                      :disabled="upgradingAll || Boolean(inspectingIds[row.id]) || isAgentUpdating(row.id)"
                    >
                      <Button
                        size="small"
                        :loading="Boolean(installingIds[row.id])"
                        :disabled="upgradingAll || Boolean(inspectingIds[row.id])"
                      >
                        {{ installErrorOf(row.id) ? "重试安装 ▾" : "安装 ▾" }}
                      </Button>
                    </Dropdown>
                    <Button
                      v-else-if="row.result.installChannels && row.result.installChannels.length === 1"
                      size="small"
                      :loading="Boolean(installingIds[row.id])"
                      :disabled="upgradingAll || Boolean(inspectingIds[row.id]) || isAgentUpdating(row.id)"
                      @click="installOne(row.result, row.result.installChannels[0])"
                    >
                      {{ installErrorOf(row.id) ? "重试安装" : "安装" }} ({{ channelText(row.result.installChannels[0]) }})
                    </Button>
                    <Tooltip v-else title="未检测到可用的包管理器（mise / npm / pnpm / bun / brew）">
                      <Button size="small" disabled>无可用环境</Button>
                    </Tooltip>
                  </template>
                  <Tooltip v-if="row.result.canUninstall" :title="`通过 ${channelText(row.result.channel)} 卸载`">
                    <button
                      type="button"
                      class="inline-grid place-items-center w-6 h-6 border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer text-[12px] transition-colors duration-120 hover:not-disabled:bg-err-soft hover:not-disabled:text-err disabled:opacity-40 disabled:cursor-not-allowed"
                      :disabled="upgradingAll || Boolean(inspectingIds[row.id]) || isAgentUpdating(row.id)"
                      @click="uninstallTarget = row.result"
                    >
                      <DeleteOutlined />
                    </button>
                  </Tooltip>
                </template>
              </div>

              <div v-if="isAgentUpdating(row.id)" class="mt-[7px] pt-[6px] border-0 border-t border-dashed border-line flex flex-col gap-[5px]">
                <div class="flex items-center justify-between gap-2 text-[11px]">
                  <span class="text-ink-2 truncate">
                    {{ progressOf(row.id)?.message || "正在处理…" }}
                    <span v-if="isQuietDownloading(row.id)" class="text-ink-3">（大包下载/解压中，请稍候…）</span>
                  </span>
                  <div class="inline-flex items-center gap-2 flex-none">
                    <span v-if="opStartedAt[row.id]" class="text-ink-3 font-mono">
                      已用时 {{ formatElapsed(opStartedAt[row.id]) }}
                    </span>
                    <span v-if="!isIndeterminateStage(row.id)" class="text-ink-3 font-mono">
                      {{ progressOf(row.id)?.percent ?? 12 }}%
                    </span>
                    <button
                      v-if="canCancelRow(row.id)"
                      type="button"
                      class="flex-none border-0 bg-transparent p-0 text-[11px] text-ink-3 cursor-pointer transition-colors duration-120 hover:text-err disabled:opacity-50 disabled:cursor-not-allowed"
                      :disabled="Boolean(cancellingIds[row.id])"
                      @click="cancelInstall(row.id)"
                    >
                      {{ cancellingIds[row.id] ? "取消中…" : "取消" }}
                    </button>
                  </div>
                </div>
                <div class="h-[3.5px] rounded-full bg-hover overflow-hidden">
                  <div
                    v-if="isIndeterminateStage(row.id)"
                    class="h-full w-full rounded-full bg-[linear-gradient(90deg,transparent_0%,var(--ink)_45%,transparent_90%)] bg-[length:200%_100%] animate-[xc-shimmer_1.4s_linear_infinite]"
                  />
                  <div
                    v-else
                    class="h-full rounded-full bg-ink-solid transition-[width] duration-350 ease-xc"
                    :style="{ width: `${Math.max(8, Math.min(100, progressOf(row.id)?.percent ?? 12))}%` }"
                  />
                </div>
              </div>

              <div
                v-if="logsOf(row.id).length > 0 || installErrorOf(row.id)"
                class="mt-[7px] rounded-[8px] border border-solid border-line bg-code-bg overflow-hidden"
              >
                <div class="flex items-center justify-between gap-2 px-2 py-[5px] border-0 border-b border-solid border-line">
                  <span class="text-[10.5px] text-ink-3">
                    执行日志<template v-if="logsOf(row.id).length > 0"> · {{ logsOf(row.id).length }} 行</template>
                  </span>
                  <div class="inline-flex items-center gap-2.5">
                    <button
                      v-if="logsOf(row.id).length > 0"
                      type="button"
                      class="border-0 bg-transparent p-0 text-[10.5px] text-ink-3 cursor-pointer transition-colors duration-120 hover:text-ink"
                      @click="copyLogs(row.id)"
                    >
                      复制
                    </button>
                    <button
                      v-if="!isAgentUpdating(row.id)"
                      type="button"
                      class="border-0 bg-transparent p-0 text-[10.5px] text-ink-3 cursor-pointer transition-colors duration-120 hover:text-ink"
                      @click="clearInstallLog(row.id)"
                    >
                      清空
                    </button>
                  </div>
                </div>
                <div class="max-h-[170px] overflow-auto px-2 py-1.5 flex flex-col-reverse selectable">
                  <div
                    v-for="(line, idx) in reversedLogsOf(row.id)"
                    :key="idx"
                    class="font-mono text-[11px] leading-[1.55] text-ink-2 whitespace-pre-wrap break-all"
                  >
                    {{ line }}
                  </div>
                </div>
                <div
                  v-if="installErrorOf(row.id)"
                  class="px-2 py-1.5 border-0 border-t border-solid border-line text-[11px] text-err leading-[1.45] break-all selectable"
                >
                  {{ installErrorOf(row.id) }}
                </div>
              </div>

              <div
                v-if="row.result && (footerNoteOf(row.result) || (row.result.shadowed && row.result.shadowed.length > 0))"
                class="mt-[6px] pt-[6px] border-0 border-t border-dashed border-line flex flex-col gap-[3px] text-[11.5px] text-ink-3 leading-[1.45]"
              >
                <div v-if="footerNoteOf(row.result)" :class="row.result.status === 'failed' ? 'text-err break-all selectable' : 'text-ink-2'">
                  {{ footerNoteOf(row.result) }}
                </div>
                <div v-if="row.result.shadowed && row.result.shadowed.length > 0" class="text-ink-3 break-all">
                  另检测到未生效安装：{{ row.result.shadowed.map((s) => `${s.channel} (${s.path})`).join("；") }}
                </div>
              </div>
            </div>

            <div
              v-if="reportWarnings.length > 0"
              class="mt-1 px-[10px] py-2 rounded-[8px] bg-hover border border-solid border-line text-[11.5px] text-ink-3 flex flex-col gap-[2px]"
            >
              <div v-for="(w, idx) in reportWarnings" :key="idx">{{ w }}</div>
            </div>
          </div>
            </section>
          </div>

          <!-- Appearance -->
          <div v-else-if="tab === 'appearance' && local" class="flex flex-col gap-5">
          <section class="flex flex-col gap-2.5">
            <div>
              <div class="text-[13px] fw-550 text-ink">外观模式</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">切换浅色、深色或跟随系统外观，点击可实时预览</div>
            </div>
            <div class="grid grid-cols-3 gap-2.5" role="radiogroup" aria-label="外观模式">
              <button
                type="button"
                class="group flex flex-col gap-2 p-2.5 rounded-[11px] border border-solid text-left cursor-pointer transition-all duration-150 ease-xc"
                :class="
                  local.theme === 'system'
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                @click="pickThemeMode('system')"
              >
                <div class="h-[54px] w-full rounded-[7px] overflow-hidden border border-solid border-line flex">
                  <div class="w-1/2 h-full bg-[#f4f6fa] p-1.5 flex flex-col gap-1">
                    <span class="w-7 h-1.5 rounded-full bg-[#14161c]/20" />
                    <span class="w-10 h-1.5 rounded-full bg-[#14161c]/12" />
                    <span class="mt-auto w-full h-3 rounded-[4px] bg-white border border-solid border-[#0f172a]/10" />
                  </div>
                  <div class="w-1/2 h-full bg-[#111215] p-1.5 flex flex-col gap-1">
                    <span class="w-7 h-1.5 rounded-full bg-white/25" />
                    <span class="w-10 h-1.5 rounded-full bg-white/14" />
                    <span class="mt-auto w-full h-3 rounded-[4px] bg-[#1e2128] border border-solid border-white/10" />
                  </div>
                </div>
                <div class="flex items-center justify-between gap-1 px-0.5">
                  <span class="text-[12.5px] fw-540 text-ink">跟随系统</span>
                  <span
                    class="w-3.5 h-3.5 rounded-full border border-solid inline-grid place-items-center flex-none transition-colors"
                    :class="local.theme === 'system' ? 'bg-ink-solid border-ink-solid text-ink-inv' : 'border-line-strong bg-transparent'"
                  >
                    <svg v-if="local.theme === 'system'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" class="w-2 h-2">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  </span>
                </div>
              </button>

              <button
                type="button"
                class="group flex flex-col gap-2 p-2.5 rounded-[11px] border border-solid text-left cursor-pointer transition-all duration-150 ease-xc"
                :class="
                  local.theme === 'light'
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                @click="pickThemeMode('light')"
              >
                <div class="h-[54px] w-full rounded-[7px] overflow-hidden border border-solid border-[#0f172a]/10 bg-[#f7f7f8] flex">
                  <div class="w-[30%] h-full bg-[#eef0f3] border-0 border-r border-solid border-[#0f172a]/8 p-1.5 flex flex-col gap-1">
                    <span class="w-full h-1.5 rounded-full bg-[#14161c]/18" />
                    <span class="w-3/4 h-1.5 rounded-full bg-[#14161c]/10" />
                  </div>
                  <div class="flex-1 h-full bg-white p-1.5 flex flex-col gap-1">
                    <span class="w-10 h-1.5 rounded-full bg-[#14161c]/22" />
                    <span class="w-14 h-1.5 rounded-full bg-[#14161c]/10" />
                    <span class="mt-auto w-full h-3 rounded-[4px] bg-[#f7f7f8] border border-solid border-[#0f172a]/8" />
                  </div>
                </div>
                <div class="flex items-center justify-between gap-1 px-0.5">
                  <span class="text-[12.5px] fw-540 text-ink">浅色</span>
                  <span
                    class="w-3.5 h-3.5 rounded-full border border-solid inline-grid place-items-center flex-none transition-colors"
                    :class="local.theme === 'light' ? 'bg-ink-solid border-ink-solid text-ink-inv' : 'border-line-strong bg-transparent'"
                  >
                    <svg v-if="local.theme === 'light'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" class="w-2 h-2">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  </span>
                </div>
              </button>

              <button
                type="button"
                class="group flex flex-col gap-2 p-2.5 rounded-[11px] border border-solid text-left cursor-pointer transition-all duration-150 ease-xc"
                :class="
                  local.theme === 'dark'
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                @click="pickThemeMode('dark')"
              >
                <div class="h-[54px] w-full rounded-[7px] overflow-hidden border border-solid border-white/10 bg-[#111215] flex">
                  <div class="w-[30%] h-full bg-[#16181d] border-0 border-r border-solid border-white/8 p-1.5 flex flex-col gap-1">
                    <span class="w-full h-1.5 rounded-full bg-white/22" />
                    <span class="w-3/4 h-1.5 rounded-full bg-white/12" />
                  </div>
                  <div class="flex-1 h-full bg-[#111215] p-1.5 flex flex-col gap-1">
                    <span class="w-10 h-1.5 rounded-full bg-white/28" />
                    <span class="w-14 h-1.5 rounded-full bg-white/12" />
                    <span class="mt-auto w-full h-3 rounded-[4px] bg-[#1e2128] border border-solid border-white/10" />
                  </div>
                </div>
                <div class="flex items-center justify-between gap-1 px-0.5">
                  <span class="text-[12.5px] fw-540 text-ink">深色</span>
                  <span
                    class="w-3.5 h-3.5 rounded-full border border-solid inline-grid place-items-center flex-none transition-colors"
                    :class="local.theme === 'dark' ? 'bg-ink-solid border-ink-solid text-ink-inv' : 'border-line-strong bg-transparent'"
                  >
                    <svg v-if="local.theme === 'dark'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" class="w-2 h-2">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  </span>
                </div>
              </button>
            </div>
          </section>

          <section class="flex flex-col gap-2.5 pt-4 border-0 border-t border-solid border-line">
            <div>
              <div class="text-[13px] fw-550 text-ink">背景风格</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">不习惯弥散光晕和毛玻璃时，可切换为纯净纯色背景</div>
            </div>
            <div class="grid grid-cols-2 gap-3" role="radiogroup" aria-label="背景风格">
              <button
                type="button"
                class="flex flex-col gap-2 p-2.5 rounded-[11px] border border-solid text-left cursor-pointer transition-all duration-150 ease-xc"
                :class="
                  local.themeBackground === 'solid'
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                @click="pickThemeBackground('solid')"
              >
                <div class="h-[66px] w-full rounded-[8px] overflow-hidden border border-solid border-line bg-modal flex">
                  <div class="w-[32%] h-full bg-hover border-0 border-r border-solid border-line p-2 flex flex-col gap-1.5">
                    <span class="w-full h-1.5 rounded-full bg-ink/20" />
                    <span class="w-2/3 h-1.5 rounded-full bg-ink/12" />
                  </div>
                  <div class="flex-1 h-full bg-modal p-2 flex flex-col justify-between">
                    <div class="flex flex-col gap-1">
                      <span class="w-16 h-1.5 rounded-full bg-ink/24" />
                      <span class="w-24 h-1.5 rounded-full bg-ink/12" />
                    </div>
                    <span class="w-full h-4 rounded-[5px] bg-hover border border-solid border-line-strong" />
                  </div>
                </div>
                <div class="flex items-center justify-between gap-2 px-0.5">
                  <div class="min-w-0">
                    <div class="text-[12.5px] fw-550 text-ink">纯净纯色</div>
                    <div class="text-[11px] text-ink-3 mt-[1px]">无渐变光晕与模糊，简洁专注</div>
                  </div>
                  <span
                    class="w-3.5 h-3.5 rounded-full border border-solid inline-grid place-items-center flex-none transition-colors"
                    :class="local.themeBackground === 'solid' ? 'bg-ink-solid border-ink-solid text-ink-inv' : 'border-line-strong bg-transparent'"
                  >
                    <svg v-if="local.themeBackground === 'solid'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" class="w-2 h-2">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  </span>
                </div>
              </button>

              <button
                type="button"
                class="flex flex-col gap-2 p-2.5 rounded-[11px] border border-solid text-left cursor-pointer transition-all duration-150 ease-xc"
                :class="
                  local.themeBackground !== 'solid'
                    ? 'border-ink-solid bg-active shadow-card'
                    : 'border-line bg-hover hover:border-line-strong'
                "
                @click="pickThemeBackground('acrylic')"
              >
                <div class="relative h-[66px] w-full rounded-[8px] overflow-hidden border border-solid border-line bg-bg flex">
                  <span class="absolute w-16 h-16 rounded-full blur-[16px] -top-4 -left-2 bg-[#7db3ff]/55" />
                  <span class="absolute w-16 h-16 rounded-full blur-[16px] -bottom-5 right-0 bg-[#baa8ff]/45" />
                  <div class="relative z-1 w-[32%] h-full bg-sidebar border-0 border-r border-solid border-line p-2 flex flex-col gap-1.5">
                    <span class="w-full h-1.5 rounded-full bg-ink/20" />
                    <span class="w-2/3 h-1.5 rounded-full bg-ink/12" />
                  </div>
                  <div class="relative z-1 flex-1 h-full p-2 flex flex-col justify-between">
                    <div class="flex flex-col gap-1">
                      <span class="w-16 h-1.5 rounded-full bg-ink/24" />
                      <span class="w-24 h-1.5 rounded-full bg-ink/12" />
                    </div>
                    <span class="w-full h-4 rounded-[5px] bg-surface-strong border border-solid border-line-strong" />
                  </div>
                </div>
                <div class="flex items-center justify-between gap-2 px-0.5">
                  <div class="min-w-0">
                    <div class="text-[12.5px] fw-550 text-ink">弥散渐变</div>
                    <div class="text-[11px] text-ink-3 mt-[1px]">柔和光晕与亚克力毛玻璃质感</div>
                  </div>
                  <span
                    class="w-3.5 h-3.5 rounded-full border border-solid inline-grid place-items-center flex-none transition-colors"
                    :class="local.themeBackground !== 'solid' ? 'bg-ink-solid border-ink-solid text-ink-inv' : 'border-line-strong bg-transparent'"
                  >
                    <svg v-if="local.themeBackground !== 'solid'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" class="w-2 h-2">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  </span>
                </div>
              </button>
            </div>
          </section>

          <section class="flex flex-col gap-2.5 pt-4 border-0 border-t border-solid border-line">
            <div>
              <div class="text-[13px] fw-550 text-ink">Logo 配色</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">自定义 Vane 标志颜色，同步应用于应用图标、启动页与标签页，点击可实时预览</div>
            </div>
            <div class="rounded-[11px] border border-solid border-line bg-hover px-3.5 py-3 flex items-center justify-between gap-3 flex-wrap">
              <div class="flex items-center gap-2.5 min-w-0">
                <VaneLogo :size="36" class="flex-none shadow-card" />
                <div class="min-w-0">
                  <div class="text-[13px] fw-600 text-ink leading-tight">Vane</div>
                  <div class="text-[11px] text-ink-3 mt-[2px]">{{ currentLogoPreset.label }} · {{ currentLogoPreset.enLabel }}</div>
                </div>
              </div>
              <div class="flex items-center gap-1.5 flex-wrap" role="radiogroup" aria-label="Logo 配色">
                <button
                  v-for="preset in LOGO_COLOR_PRESETS"
                  :key="preset.id"
                  type="button"
                  role="radio"
                  :aria-checked="currentLogoColor === preset.value"
                  :title="`${preset.label} (${preset.enLabel})`"
                  class="h-[30px] px-2.5 rounded-full border border-solid text-[12px] inline-flex items-center gap-1.5 cursor-pointer transition-all duration-150 ease-xc"
                  :class="
                    currentLogoColor === preset.value
                      ? 'border-ink-solid bg-active text-ink fw-560 shadow-card'
                      : 'border-line bg-modal text-ink-2 hover:border-line-strong hover:text-ink'
                  "
                  @click="pickLogoColor(preset.value)"
                >
                  <span
                    class="w-[11px] h-[11px] rounded-full flex-none border border-solid [forced-color-adjust:none]"
                    :class="preset.id === 'default' ? 'border-line-strong' : 'border-black/15'"
                    :style="{ backgroundColor: preset.swatch }"
                    aria-hidden="true"
                  />
                  <span>{{ preset.label }}</span>
                </button>
              </div>
            </div>
          </section>

          <section class="flex flex-col gap-2.5 pt-4 border-0 border-t border-solid border-line">
            <div>
              <div class="text-[13px] fw-550 text-ink">会话宽度</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">消息区与输入框的最大宽度，拖动滑块可实时预览</div>
            </div>
            <div class="flex items-center gap-2 flex-wrap">
              <button
                v-for="p in CHAT_WIDTH_PRESETS"
                :key="p.value"
                type="button"
                class="h-[30px] px-3 rounded-[8px] border border-solid text-[12px] cursor-pointer transition-colors duration-140 ease-xc"
                :class="
                  currentChatWidth === p.value
                    ? 'border-ink-solid bg-active text-ink fw-560 shadow-card'
                    : 'border-line bg-hover text-ink-2 hover:border-line-strong'
                "
                @click="pickChatWidth(p.value)"
              >
                {{ p.label }}
              </button>
              <span class="ml-auto text-[11.5px] font-mono text-ink-3">{{ currentChatWidth }}px</span>
            </div>
            <Slider
              :value="currentChatWidth"
              :min="CHAT_WIDTH_MIN"
              :max="CHAT_WIDTH_MAX"
              :step="20"
              @change="onWidthSlide"
            />
          </section>
          </div>

          <!-- General Preferences -->
          <div v-else-if="tab === 'general' && local" class="flex flex-col gap-1">

          <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
            <div class="flex-1 min-w-0">
              <div class="text-[13px] fw-530">文件预览方式</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">默认在「文件」标签页内分栏打开，也可切换为浮层 / 独立窗口</div>
            </div>
            <div class="inline-flex items-center gap-[2px] p-[3px] rounded-[9px] bg-hover border border-solid border-line-strong flex-none" role="radiogroup" aria-label="文件预览方式">
              <button
                type="button"
                class="h-[26px] px-[11px] border-0 rounded-[6px] text-[12px] cursor-pointer whitespace-nowrap transition-all duration-160 ease-xc"
                :class="
                  local.fileViewerMode !== 'floating'
                    ? 'bg-ink-solid text-ink-inv fw-580 shadow-[0_1px_4px_rgba(0,0,0,0.24)]'
                    : 'bg-transparent text-ink-2 font-medium hover:text-ink hover:bg-surface-2'
                "
                @click="local.fileViewerMode = 'docked'"
              >
                右侧内嵌
              </button>
              <button
                type="button"
                class="h-[26px] px-[11px] border-0 rounded-[6px] text-[12px] cursor-pointer whitespace-nowrap transition-all duration-160 ease-xc"
                :class="
                  local.fileViewerMode === 'floating'
                    ? 'bg-ink-solid text-ink-inv fw-580 shadow-[0_1px_4px_rgba(0,0,0,0.24)]'
                    : 'bg-transparent text-ink-2 font-medium hover:text-ink hover:bg-surface-2'
                "
                @click="local.fileViewerMode = 'floating'"
              >
                浮层窗口
              </button>
            </div>
          </section>

          <section class="flex flex-col sm:flex-row sm:items-center gap-2.5 sm:gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
            <div class="flex-1 min-w-0">
              <div class="text-[13px] fw-530">发送快捷键</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">
                输入框内按 Enter、Shift + Enter 或 {{ isMac ? "⌘ + Enter" : "Ctrl + Enter" }} 发送
              </div>
            </div>
            <div class="inline-flex items-center gap-[2px] p-[3px] rounded-[9px] bg-hover border border-solid border-line-strong flex-none self-start sm:self-auto" role="radiogroup" aria-label="发送快捷键">
              <button
                v-for="mode in SEND_KEY_MODES"
                :key="mode"
                type="button"
                role="radio"
                :aria-checked="normalizeSendKey(local.sendKey) === mode"
                class="h-[26px] px-[10px] border-0 rounded-[6px] text-[12px] cursor-pointer whitespace-nowrap transition-all duration-160 ease-xc"
                :class="
                  normalizeSendKey(local.sendKey) === mode
                    ? 'bg-ink-solid text-ink-inv fw-580 shadow-[0_1px_4px_rgba(0,0,0,0.24)]'
                    : 'bg-transparent text-ink-2 font-medium hover:text-ink hover:bg-surface-2'
                "
                @click="local.sendKey = mode"
              >
                {{ sendKeyOptionLabel(mode, isMac) }}
              </button>
            </div>
          </section>

          <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
            <div class="flex-1 min-w-0">
              <div class="text-[13px] fw-530">Node.js 路径</div>
              <div class="text-[11.5px] text-ink-3 mt-[1px]">
                {{ store.boot?.nodeError || `当前 ${store.boot?.nodeVersion || "未检测到"}，留空默认读 PATH` }}
              </div>
            </div>
            <Input v-model:value="local.nodePath" size="small" placeholder="默认 PATH" class="font-mono w-[210px]" />
          </section>
          </div>

          <!-- Notifications -->
          <div v-else-if="tab === 'notify' && local" class="flex flex-col gap-1">
            <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">站内通知</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">在侧栏铃铛里汇总待确认、失败与已完成的会话，关闭后不再显示铃铛</div>
              </div>
              <Switch v-model:checked="local.notifyInApp" size="small" />
            </section>
          <template v-if="store.boot?.mode === 'desktop'">
            <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">待确认通知（Need You）</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">窗口在后台或切到其他对话时，Agent 等待确认立即发出系统通知</div>
              </div>
              <Switch v-model:checked="local.notifyNeedYou" size="small" />
            </section>

            <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">会话完成通知</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">窗口在后台或非当前对话完成回复、执行出错时发出系统通知</div>
              </div>
              <Switch v-model:checked="local.notifyTurnDone" size="small" />
            </section>

            <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">通知提示音</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">系统桌面通知附带提示音</div>
              </div>
              <div class="inline-flex items-center gap-[10px] flex-none">
                <Button
                  size="small"
                  :disabled="!local.notifyNeedYou && !local.notifyTurnDone"
                  @click="testNotify"
                >
                  测试通知
                </Button>
                <Switch
                  v-model:checked="local.notifySound"
                  size="small"
                  :disabled="!local.notifyNeedYou && !local.notifyTurnDone"
                />
              </div>
            </section>
          </template>
          <div v-else class="rounded-[10px] border border-solid border-line bg-hover px-3.5 py-3 text-[11.5px] text-ink-3 leading-[1.6]">
            桌面通知仅在桌面应用中可用，浏览器访问时会改为应用内提醒。
          </div>
          </div>

          <!-- About -->
          <div v-else-if="tab === 'about'" class="flex flex-col gap-4">
            <div class="rounded-[12px] border border-solid border-line bg-hover px-4 py-3.5 flex items-center gap-3.5">
              <VaneLogo :size="44" :decorative="false" class="flex-none shadow-card" />
              <div class="min-w-0 flex-1">
                <div class="text-[14px] fw-600 text-ink leading-tight">Vane</div>
                <div class="text-[11.5px] text-ink-3 mt-[3px] font-mono">v{{ store.boot?.version || "—" }}</div>
              </div>
            </div>

            <section v-if="store.boot?.mode === 'desktop'" class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">软件更新</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">每日自动检查一次，发现新版本会弹窗提示</div>
              </div>
              <Button size="small" @click="checkUpdates">检查更新</Button>
            </section>

            <div
              v-if="legacyLauncher"
              class="rounded-[10px] border border-solid border-warn bg-warn-soft/35 px-3.5 py-3 text-[11.5px] text-ink-2 leading-[1.65]"
            >
              <div class="flex items-center gap-1.5 text-[12.5px] fw-600 text-warn">
                <InfoCircleOutlined />
                <span>请改用 Vane 启动</span>
              </div>
              <div class="mt-1.5">
                检测到你仍通过旧启动器 <code class="font-mono">x-chat.exe</code> 运行本应用。自 0.1.0 起已停止对
                <code class="font-mono">x-chat.exe</code> 的应用内自动更新兼容，请下载并安装最新版 Vane 安装器，改用
                <code class="font-mono">Vane.exe</code> 启动（本地配置与历史记录会自动保留）。
              </div>
              <Button class="mt-2" size="small" @click="openExternalUrl(DOWNLOAD_URL)">下载安装器</Button>
            </div>

            <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">官方地址</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px] font-mono">{{ REPO_URL }}</div>
              </div>
              <Button size="small" @click="openExternalUrl(REPO_URL)">打开仓库</Button>
            </section>

            <section class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line last-of-type:border-b-0">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">问题反馈</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px] font-mono">{{ ISSUES_URL }}</div>
              </div>
              <Button size="small" @click="openExternalUrl(ISSUES_URL)">提交问题</Button>
            </section>

            <section class="flex items-center gap-[14px] py-[10px]">
              <div class="flex-1 min-w-0">
                <div class="text-[13px] fw-530">构建</div>
                <div class="text-[11.5px] text-ink-3 mt-[1px]">基于 antdv-next、@antdv-next/x 与 @antdv-next/x-pro 构建</div>
              </div>
            </section>
          </div>

          <TerminalSettingsPane v-else-if="tab === 'terminal' && local" :local="local" />
          <RemoteSettingsPane v-else-if="tab === 'remote' && local" :local="local" />
          <AgentAccessPane v-else-if="tab === 'agentAccess' && local && agentAdminAvailable()" :local="local" />
          <TransferPane v-else-if="tab === 'transfer'" />
          <div v-else-if="!local" class="flex flex-col gap-4 py-1">
            <Skeleton active :title="{ width: '32%' }" :paragraph="{ rows: 3, width: ['90%', '76%', '62%'] }" />
            <Skeleton active :title="{ width: '28%' }" :paragraph="{ rows: 2, width: ['84%', '68%'] }" />
          </div>
        </div>

        <footer v-if="tab !== 'transfer' && tab !== 'agentAccess'" class="flex-none px-5 py-3 border-0 border-t border-solid border-line flex items-center justify-end gap-2 bg-modal">
          <Button size="small" @click="emit('update:open', false)">取消</Button>
          <Button size="small" type="primary" :loading="saving" @click="save">保存</Button>
        </footer>
      </div>
    </div>
  </Modal>

  <Modal
    :open="Boolean(uninstallTarget)"
    :title="`卸载 ${uninstallTarget?.agent ?? ''}？`"
    :width="380"
    centered
    ok-text="确认卸载"
    ok-type="danger"
    cancel-text="取消"
    @ok="confirmUninstall"
    @cancel="uninstallTarget = null"
  >
    <p class="text-ink-2 m-0">
      将通过原安装渠道 <b>{{ channelText(uninstallTarget?.channel) }}</b> 卸载 {{ uninstallTarget?.agent }}，不会删除你的历史对话记录。
    </p>
  </Modal>
</template>
