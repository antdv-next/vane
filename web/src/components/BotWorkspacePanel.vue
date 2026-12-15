<script setup lang="ts">
import { CloseOutlined } from "@antdv-next/icons";
import { Icon } from "@iconify/vue";
import { App, Input, Modal, Popover, Select, Spin, Switch, Tooltip, message } from "antdv-next";
import { computed, ref, watch } from "vue";
import { api, inApp } from "../api";
import { randomBotAvatar, resolveBotAvatar } from "../botAvatar";
import {
  creditOf,
  effortTierOf,
  flattenModels,
  flattenThoughtOptions,
  isFreeCredit,
  resolveModelLabel,
  resolveThoughtLabel,
} from "../modelOptions";
import {
  agentById,
  botById,
  deleteSchedule,
  isPiAgent,
  loadConversation,
  openBots,
  probeModels,
  refreshModels,
  refreshSchedules,
  respond,
  runScheduleNow,
  saveSchedule,
  saveSettings,
  schedulesOfBot,
  select,
  sortedMetas,
  store,
  toggleSchedule,
} from "../store";
import type {
  Bot,
  BotFiles,
  Meta,
  PermissionOption,
  ScheduledJob,
  ScheduledJobInput,
  ScheduleMisfirePolicy,
  ScheduleNotifyPolicy,
  SchedulePermissionPolicy,
  ScheduleSessionPolicy,
} from "../types";
import BotAvatar from "./BotAvatar.vue";
import BotAvatarPicker from "./BotAvatarPicker.vue";
import ProviderIcon from "./ProviderIcon.vue";
import TextBlock from "./TextBlock.vue";

const { modal } = App.useApp();

// --------------------------------------------------------------- Bot Selection

const bots = computed<Bot[]>(() => store.settings?.bots ?? []);
const botSwitcherOpen = ref(false);
const pickerQuery = ref("");

const filteredPickerBots = computed<Bot[]>(() => {
  const q = pickerQuery.value.trim().toLowerCase();
  if (!q) return bots.value;
  return bots.value.filter(
    (b) =>
      b.name.toLowerCase().includes(q) ||
      (b.description || "").toLowerCase().includes(q) ||
      (agentById(b.agentId)?.name || b.agentId).toLowerCase().includes(q),
  );
});

const activeBot = computed<Bot | null>(() => {
  if (store.botPanelBotId) {
    const found = botById(store.botPanelBotId);
    if (found) return found;
  }
  if (!store.botPanelPicker) {
    const activeConv = store.activeId ? store.metas[store.activeId] : null;
    if (activeConv?.botId) {
      const found = botById(activeConv.botId);
      if (found) return found;
    }
    return bots.value[0] ?? null;
  }
  return null;
});

const showPicker = computed(() => bots.value.length > 0 && (store.botPanelPicker || !activeBot.value));

function enterBot(botId: string) {
  const proceed = () => {
    activeDoc.value = null;
    store.botPanelBotId = botId;
    store.botPanelPicker = false;
    botSwitcherOpen.value = false;
  };
  if (activeDoc.value) guardDocUnsaved(proceed);
  else proceed();
}

function backToPicker() {
  const proceed = () => {
    activeDoc.value = null;
    botSwitcherOpen.value = false;
    pickerQuery.value = "";
    store.botPanelPicker = true;
    store.botPanelBotId = null;
  };
  if (activeDoc.value) guardDocUnsaved(proceed);
  else proceed();
}

const isPi = computed(() => (activeBot.value ? isPiAgent(activeBot.value.agentId) : false));

const enabledAgents = computed(() =>
  [...store.agents]
    .filter((a) => a.available && !store.settings?.agents?.[a.id]?.disabled)
    .sort((a, b) => Number(b.available) - Number(a.available)),
);


// Lazily probe models for the active bot's agent (and all bots when in picker mode)
watch(
  () => [activeBot.value?.agentId, showPicker.value, bots.value.map((b) => b.agentId).join(",")] as const,
  () => {
    const ids = new Set<string>();
    if (activeBot.value?.agentId) ids.add(activeBot.value.agentId);
    if (showPicker.value) {
      for (const b of bots.value) {
        if (b.agentId) ids.add(b.agentId);
      }
    }
    for (const agentId of ids) {
      if (!store.cachedModels[agentId] && !store.probingModels[agentId]) {
        void probeModels(agentId, "");
      }
    }
  },
  { immediate: true },
);

// --------------------------------------------------------------- Live Session Status Helpers

function botTaskRunsOf(botId: string): Meta[] {
  return sortedMetas.value.filter(
    (m) => m.botId === botId && Boolean(m.scheduleJobId) && !m.archived,
  );
}

function botPendingCount(botId: string): number {
  return sortedMetas.value.filter((m) => m.botId === botId && !m.archived && (m.pending ?? 0) > 0).length;
}

function botRunningCount(botId: string): number {
  return sortedMetas.value.filter((m) => {
    if (m.botId !== botId || m.archived) return false;
    const st = store.lives[m.id]?.status ?? m.status;
    return st === "running" || st === "connecting";
  }).length;
}

function botModelTextOf(b: Bot): string {
  if (b.modelValue) return resolveModelLabel(store.cachedModels[b.agentId], b.modelValue);
  const cur = store.cachedModels[b.agentId]?.currentValue;
  return typeof cur === "string" && cur ? resolveModelLabel(store.cachedModels[b.agentId], cur) : "默认模型";
}

function latestRunForJob(job: ScheduledJob): Meta | null {
  const b = activeBot.value;
  if (!b) return null;
  let best: Meta | null = null;
  for (const m of sortedMetas.value) {
    if (m.botId !== b.id || m.scheduleJobId !== job.id || m.archived) continue;
    if (!best || m.createdAt > best.createdAt) best = m;
  }
  if (best) return best;
  if (job.lastConversationId) {
    const fallback = store.metas[job.lastConversationId];
    if (fallback && !fallback.archived) return fallback;
  }
  return null;
}

function runStatusOf(m: Meta): "need" | "run" | "err" | "done" {
  if ((m.pending ?? 0) > 0) return "need";
  const st = store.lives[m.id]?.status ?? m.status;
  if (st === "running" || st === "connecting") return "run";
  if (st === "error" || store.turnOutcome[m.id] === "error") return "err";
  return "done";
}

function runStatusLabel(m: Meta): string {
  const s = runStatusOf(m);
  if (s === "need") return "待审批";
  if (s === "run") return "运行中";
  if (s === "err") return "出错";
  return "完成";
}

function runStatusDotClass(m: Meta): string {
  const s = runStatusOf(m);
  if (s === "need") return "bg-warn animate-xc-pulse";
  if (s === "run") return "bg-ok animate-xc-pulse";
  if (s === "err") return "bg-err";
  return "bg-ok/75";
}

function ago(t: number): string {
  const s = Math.max(1, Math.round((Date.now() - t) / 1000));
  if (s < 60) return "刚刚";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d`;
  return new Date(t).toLocaleDateString("zh-CN", { month: "numeric", day: "numeric" });
}

// --------------------------------------------------------------- Pinned Pending Approvals

const activeBotPendingRuns = computed<Meta[]>(() => {
  const b = activeBot.value;
  if (!b) return [];
  return botTaskRunsOf(b.id).filter((m) => (m.pending ?? 0) > 0);
});

const activeBotRunningCount = computed(() =>
  activeBot.value ? botRunningCount(activeBot.value.id) : 0,
);

watch(
  () => activeBotPendingRuns.value.map((m) => m.id).join(","),
  () => {
    for (const m of activeBotPendingRuns.value) {
      if (!store.transcripts[m.id] && !store.loading[m.id]) {
        void loadConversation(m.id).catch(() => {});
      }
    }
  },
  { immediate: true },
);

interface PendingApprovalItem {
  convId: string;
  convTitle: string;
  taskName: string;
  requestId: string;
  toolTitle: string;
  inputSummary: string;
  options: PermissionOption[];
}

function summarizeInput(raw: unknown): string {
  if (!raw || typeof raw !== "object") return "";
  const obj = raw as Record<string, unknown>;
  for (const key of ["command", "cmd", "path", "file_path", "url", "query"]) {
    const v = obj[key];
    if (typeof v === "string" && v.trim()) return v.trim();
  }
  try {
    const s = JSON.stringify(raw);
    return s.length > 140 ? `${s.slice(0, 140)}…` : s;
  } catch {
    return "";
  }
}

const allPendingApprovals = computed<PendingApprovalItem[]>(() => {
  const out: PendingApprovalItem[] = [];
  for (const m of activeBotPendingRuns.value) {
    const tr = store.transcripts[m.id];
    if (!tr) continue;
    for (const turn of tr.turns) {
      for (const seg of turn.segments) {
        if (seg.kind !== "permission" || seg.resolved) continue;
        out.push({
          convId: m.id,
          convTitle: m.title || m.scheduleJobName || "定时任务",
          taskName: m.scheduleJobName || "定时任务",
          requestId: seg.requestId,
          toolTitle: seg.toolCall?.title || seg.toolCall?.kind || "执行敏感操作",
          inputSummary: summarizeInput(seg.toolCall?.rawInput),
          options: seg.options ?? [],
        });
      }
    }
  }
  return out;
});

const respondingKey = ref<string | null>(null);

function isRejectOption(opt: PermissionOption): boolean {
  const k = (opt.kind || "").toLowerCase();
  return k.includes("reject") || k.includes("deny") || k.includes("cancel");
}

function isAllowAlwaysOption(opt: PermissionOption): boolean {
  return (opt.kind || "").toLowerCase().includes("always");
}

function requestApprovalConfirm(item: PendingApprovalItem, opt: PermissionOption) {
  const reject = isRejectOption(opt);
  const label = opt.name || (reject ? "拒绝" : "允许");
  modal.confirm({
    centered: true,
    title: reject ? "确认拒绝该权限请求？" : `确认「${label}」该操作？`,
    content: [
      `任务：${item.convTitle}`,
      `操作：${item.toolTitle}`,
      item.inputSummary ? `参数：${item.inputSummary}` : "",
    ]
      .filter(Boolean)
      .join("\n"),
    okText: `确认${label}`,
    cancelText: "取消",
    okButtonProps: { danger: reject },
    onOk: async () => {
      const key = `${item.convId}:${item.requestId}`;
      respondingKey.value = key;
      try {
        await respond(item.convId, item.requestId, opt.optionId);
        message.success(`已${label}`);
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
      } finally {
        if (respondingKey.value === key) respondingKey.value = null;
      }
    },
  });
}

// --------------------------------------------------------------- Direct Bot Parameter Editing

const savingBotPatch = ref(false);
const avatarPopoverOpen = ref(false);
const avatarFileInput = ref<HTMLInputElement | null>(null);
const previewAvatarRef = ref<InstanceType<typeof BotAvatar> | null>(null);

const draftName = ref("");
const draftDesc = ref("");

watch(
  () => [activeBot.value?.id, activeBot.value?.name, activeBot.value?.description] as const,
  ([, name, desc]) => {
    draftName.value = name ?? "";
    draftDesc.value = desc ?? "";
  },
  { immediate: true },
);

const identityDirty = computed(() => {
  const b = activeBot.value;
  if (!b) return false;
  return draftName.value.trim() !== (b.name || "") || draftDesc.value.trim() !== (b.description || "");
});

async function patchActiveBot(patch: Partial<Bot>, successMsg?: string) {
  const b = activeBot.value;
  if (!b || !store.settings) return;
  savingBotPatch.value = true;
  try {
    const nextBots = (store.settings.bots ?? []).map((item) =>
      item.id === b.id ? { ...item, ...patch } : item,
    );
    await saveSettings({ bots: nextBots });
    if (successMsg) message.success(successMsg);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    savingBotPatch.value = false;
  }
}

async function saveIdentityIfDirty() {
  if (!identityDirty.value) return;
  const name = draftName.value.trim();
  if (!name) {
    draftName.value = activeBot.value?.name ?? "";
    message.warning("Bot 名称不能为空");
    return;
  }
  await patchActiveBot({ name, description: draftDesc.value.trim() }, "已保存");
}

function onAvatarSelect(avatar: string) {
  previewAvatarRef.value?.bounce(0.75);
  previewAvatarRef.value?.burst(10);
  void patchActiveBot({ avatar }, "已更新头像");
}

function rollActiveAvatar() {
  const b = activeBot.value;
  if (!b) return;
  const resolved = resolveBotAvatar(b.avatar, b.name || "Bot");
  const currentChar = resolved.kind === "aora" ? resolved.spec.character : undefined;
  previewAvatarRef.value?.bounce(0.85);
  previewAvatarRef.value?.burst(8);
  void patchActiveBot({ avatar: randomBotAvatar(currentChar) });
}

function triggerAvatarUpload() {
  avatarPopoverOpen.value = false;
  avatarFileInput.value?.click();
}

async function onAvatarFileChange(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  if (!file.type.startsWith("image/")) {
    message.warning("请选择图片文件");
    return;
  }
  try {
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onerror = () => reject(new Error("读取图片失败"));
      reader.onload = () => {
        const img = new Image();
        img.onerror = () => reject(new Error("图片解析失败"));
        img.onload = () => {
          const size = 160;
          const canvas = document.createElement("canvas");
          canvas.width = size;
          canvas.height = size;
          const ctx = canvas.getContext("2d");
          if (!ctx) {
            reject(new Error("无法创建画布"));
            return;
          }
          const minSide = Math.min(img.width, img.height);
          const sx = (img.width - minSide) / 2;
          const sy = (img.height - minSide) / 2;
          ctx.drawImage(img, sx, sy, minSide, minSide, 0, 0, size, size);
          resolve(canvas.toDataURL("image/webp", 0.88));
        };
        img.src = String(reader.result || "");
      };
      reader.readAsDataURL(file);
    });
    await patchActiveBot({ avatar: dataUrl }, "已上传头像");
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

async function onAgentChange(agentId: string) {
  const b = activeBot.value;
  if (!b || b.agentId === agentId) return;
  await patchActiveBot(
    {
      agentId,
      modelConfigId: "",
      modelValue: "",
      thoughtConfigId: "",
      thoughtValue: "",
    },
    `已切换为 ${agentById(agentId)?.name || agentId}`,
  );
  if (!store.cachedModels[agentId] && !store.probingModels[agentId]) {
    void probeModels(agentId, "");
  }
}

type AutoAllowChoice = "inherit" | "allow" | "ask";

const autoAllowChoice = computed<AutoAllowChoice>(() => {
  if (isPi.value) return "allow";
  const v = activeBot.value?.autoAllow;
  if (v === true) return "allow";
  if (v === false) return "ask";
  return "inherit";
});

const autoAllowHint = computed(() => {
  if (isPi.value) return "Pi / Oh My Pi Agent 仅支持完全权限模式";
  if (autoAllowChoice.value === "allow") return "对话与定时任务自动放行工具调用，无需审批";
  if (autoAllowChoice.value === "ask") return "敏感操作暂停并等待二次确认";
  return `当前跟随全局设置（${store.settings?.autoAllow ? "自动允许" : "人工确认"}）`;
});

function onAutoAllowChange(choice: AutoAllowChoice) {
  if (isPi.value || autoAllowChoice.value === choice) return;
  const val: boolean | null = choice === "allow" ? true : choice === "ask" ? false : null;
  void patchActiveBot({ autoAllow: val }, "已更新权限");
}

const modelOptions = computed(() => {
  const agentId = activeBot.value?.agentId;
  if (!agentId) return [];
  const list = flattenModels(store.cachedModels[agentId]);
  const opts: { value: string; label: string; credit: string | null }[] = [
    { value: "", label: "跟随 Agent 默认模型", credit: null },
    ...list.map((m) => ({
      value: m.value,
      label: m.label || m.value,
      credit: creditOf(m.description),
    })),
  ];
  const cur = activeBot.value?.modelValue ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({
      value: cur,
      label: resolveModelLabel(store.cachedModels[agentId], cur),
      credit: null,
    });
  }
  return opts;
});

const thoughtOptions = computed(() => {
  const agentId = activeBot.value?.agentId;
  if (!agentId) return [];
  const cfg = store.cachedThoughts[agentId] ?? null;
  const list = flattenThoughtOptions(cfg);
  const opts: { value: string; label: string }[] = [
    { value: "", label: "跟随 Agent 默认" },
    ...list.map((o) => ({ value: o.value, label: o.label || o.value })),
  ];
  const cur = activeBot.value?.thoughtValue ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({ value: cur, label: resolveThoughtLabel(cfg, cur) });
  }
  return opts;
});

function onModelChange(val: string) {
  const b = activeBot.value;
  if (!b) return;
  const cfgId = val ? store.cachedModels[b.agentId]?.id || "model" : "";
  void patchActiveBot({ modelConfigId: cfgId, modelValue: val || "" }, "已更新模型");
}

function onThoughtChange(val: string) {
  const b = activeBot.value;
  if (!b) return;
  const cfgId = val ? store.cachedThoughts[b.agentId]?.id || "thought_level" : "";
  void patchActiveBot({ thoughtConfigId: cfgId, thoughtValue: val || "" }, "已更新思考强度");
}

async function onRefreshModels() {
  const agentId = activeBot.value?.agentId;
  if (!agentId || store.probingModels[agentId]) return;
  try {
    await refreshModels(agentId, "");
    message.success("已刷新模型列表");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

type BotDocKind = "soul" | "memory";
const activeDoc = ref<BotDocKind | null>(null);
const docMode = ref<"view" | "edit">("view");
const docFiles = ref<BotFiles | null>(null);
const docLoading = ref(false);
const docSaving = ref(false);
const draftSoul = ref("");
const draftMemory = ref("");

const activeDocFilename = computed(() => (activeDoc.value === "memory" ? "MEMORY.md" : "SOUL.md"));

const activeDocDirty = computed(() => {
  if (!docFiles.value || !activeDoc.value) return false;
  return activeDoc.value === "soul"
    ? draftSoul.value !== docFiles.value.soul
    : draftMemory.value !== docFiles.value.memory;
});

const activeDocText = computed({
  get: () => (activeDoc.value === "memory" ? draftMemory.value : draftSoul.value),
  set: (v: string) => {
    if (activeDoc.value === "memory") draftMemory.value = v;
    else draftSoul.value = v;
  },
});

watch(
  () => activeBot.value?.id,
  () => {
    activeDoc.value = null;
    docFiles.value = null;
    draftSoul.value = "";
    draftMemory.value = "";
  },
);

function guardDocUnsaved(onProceed: () => void) {
  if (!activeDocDirty.value) {
    onProceed();
    return;
  }
  modal.confirm({
    centered: true,
    title: "放弃未保存的修改？",
    content: `${activeDocFilename.value} 有尚未保存的改动，离开将丢失这些更改。`,
    okText: "放弃更改",
    cancelText: "继续编辑",
    okButtonProps: { danger: true },
    onOk: () => {
      if (docFiles.value) {
        draftSoul.value = docFiles.value.soul;
        draftMemory.value = docFiles.value.memory;
      }
      onProceed();
    },
  });
}

async function loadBotDocFiles(botId: string) {
  docLoading.value = true;
  try {
    const f = await api.getBotFiles(botId);
    if (activeBot.value?.id !== botId) return;
    docFiles.value = f;
    draftSoul.value = f.soul;
    draftMemory.value = f.memory;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    docLoading.value = false;
  }
}

async function openBotDoc(kind: BotDocKind, mode: "view" | "edit" = "view") {
  const b = activeBot.value;
  if (!b) return;
  activeDoc.value = kind;
  docMode.value = mode;
  botSwitcherOpen.value = false;
  await loadBotDocFiles(b.id);
}

function closeBotDoc() {
  guardDocUnsaved(() => {
    activeDoc.value = null;
  });
}

async function reloadActiveDoc() {
  const b = activeBot.value;
  if (!b || docLoading.value) return;
  await loadBotDocFiles(b.id);
  message.success("已重新读取");
}

async function saveActiveDoc() {
  const b = activeBot.value;
  if (!b || !docFiles.value || docSaving.value || !activeDocDirty.value) return;
  docSaving.value = true;
  try {
    const saved = await api.saveBotFiles(b.id, draftSoul.value, draftMemory.value);
    docFiles.value = saved;
    draftSoul.value = saved.soul;
    draftMemory.value = saved.memory;
    message.success(`已保存 ${activeDocFilename.value}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    docSaving.value = false;
  }
}

function resetActiveDoc() {
  if (!docFiles.value || !activeDoc.value) return;
  if (activeDoc.value === "soul") draftSoul.value = docFiles.value.soul;
  else draftMemory.value = docFiles.value.memory;
}

function onDocKeydown(e: KeyboardEvent) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
    e.preventDefault();
    void saveActiveDoc();
  }
}

async function revealBotDir() {
  const b = activeBot.value;
  if (!b) return;
  try {
    const files = await api.getBotFiles(b.id);
    await api.reveal(files.dir);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function confirmRemoveBot() {
  const b = activeBot.value;
  if (!b || !store.settings) return;
  modal.confirm({
    centered: true,
    title: `移除 Bot「${b.name}」？`,
    content: "移除后将停止该 Bot 的全部定时任务并从列表中删除；本地 SOUL.md 与 MEMORY.md 文件会被保留。",
    okText: "确认移除",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: async () => {
      const remaining = (store.settings?.bots ?? []).filter((item) => item.id !== b.id);
      await saveSettings({ bots: remaining });
      store.botPanelBotId = null;
      store.botPanelPicker = remaining.length > 0;
      message.success(`已移除 Bot「${b.name}」`);
    },
  });
}

// --------------------------------------------------------------- Scheduled Jobs (ScheduledJob)

watch(
  () => activeBot.value?.id,
  (id) => {
    if (id) void refreshSchedules(id).catch(() => {});
  },
  { immediate: true },
);

const jobs = computed<ScheduledJob[]>(() => schedulesOfBot(activeBot.value?.id));
const enabledJobsCount = computed(() => jobs.value.filter((j) => j.enabled).length);

const DEFAULT_TITLE_FORMAT = "{YYYY-MM-DD HH:mm:ss} {task}";

const TITLE_FORMAT_TOKENS = [
  { label: "YYYY-MM-DD HH:mm:ss", token: "{YYYY-MM-DD HH:mm:ss}" },
  { label: "YYYY-MM-DD", token: "{YYYY-MM-DD}" },
  { label: "HH:mm", token: "{HH:mm}" },
  { label: "任务名", token: "{task}" },
  { label: "Bot名", token: "{bot}" },
  { label: "计划", token: "{schedule}" },
];

const SCHEDULE_PRESETS = [
  { label: "每天 09:00", value: "daily 09:00" },
  { label: "每天 18:00", value: "daily 18:00" },
  { label: "工作日 09:30", value: "30 9 * * 1-5" },
  { label: "每 30 分钟", value: "every 30m" },
  { label: "每 2 小时", value: "every 2h" },
];

function formatTitlePreview(
  format: string,
  botName: string,
  taskName: string,
  schedule: string,
  date = new Date(),
): string {
  const tpl = (format || "").trim() || DEFAULT_TITLE_FORMAT;
  const pad = (n: number) => String(n).padStart(2, "0");
  const yyyy = String(date.getFullYear());
  const mm = pad(date.getMonth() + 1);
  const dd = pad(date.getDate());
  const hh = pad(date.getHours());
  const min = pad(date.getMinutes());
  const ss = pad(date.getSeconds());
  const resolvedTask = taskName.trim() || "示例任务";
  const resolvedBot = botName.trim() || "Bot";
  const resolvedSched = schedule.trim() || "daily 09:00";

  const replaceDateTokens = (s: string) =>
    s
      .replaceAll("YYYY", yyyy)
      .replaceAll("MM", mm)
      .replaceAll("DD", dd)
      .replaceAll("HH", hh)
      .replaceAll("mm", min)
      .replaceAll("ss", ss);

  let out = "";
  let i = 0;
  while (i < tpl.length) {
    if (tpl[i] === "{") {
      const end = tpl.indexOf("}", i + 1);
      if (end > i) {
        const inner = tpl.slice(i + 1, end);
        const key = inner.trim();
        if (key === "task" || key === "name") {
          out += resolvedTask;
        } else if (key === "bot") {
          out += resolvedBot;
        } else if (key === "schedule") {
          out += resolvedSched;
        } else {
          const replaced = replaceDateTokens(inner);
          out += replaced !== inner ? replaced : tpl.slice(i, end + 1);
        }
        i = end + 1;
        continue;
      }
    }
    const nextBrace = tpl.indexOf("{", i + 1);
    const chunk = nextBrace === -1 ? tpl.slice(i) : tpl.slice(i, nextBrace);
    out += replaceDateTokens(chunk);
    i = nextBrace === -1 ? tpl.length : nextBrace;
  }
  return out;
}

function describeSchedule(spec: string): string {
  const s = (spec || "").trim();
  if (!s) return "未设置计划";
  const low = s.toLowerCase();
  if (low.startsWith("daily ")) {
    return `每天 ${s.slice(6).trim()}`;
  }
  if (low.startsWith("every ")) {
    const raw = s.slice(6).trim();
    const m = raw.match(/^(\d+)([mh])$/i);
    if (m) {
      return m[2].toLowerCase() === "h" ? `每 ${m[1]} 小时` : `每 ${m[1]} 分钟`;
    }
    return `每 ${raw}`;
  }
  const fields = s.split(/\s+/);
  if (fields.length === 5) {
    if (
      fields[4] === "1-5" &&
      /^\d+$/.test(fields[0]) &&
      /^\d+$/.test(fields[1]) &&
      fields[2] === "*" &&
      fields[3] === "*"
    ) {
      return `工作日 ${fields[1].padStart(2, "0")}:${fields[0].padStart(2, "0")}`;
    }
    return `Cron · ${s}`;
  }
  return s;
}

const taskModal = ref<{
  open: boolean;
  editingId: string | null;
  name: string;
  schedule: string;
  prompt: string;
  titleFormat: string;
  enabled: boolean;
  sessionPolicy: ScheduleSessionPolicy;
  permissionPolicy: SchedulePermissionPolicy;
  misfirePolicy: ScheduleMisfirePolicy;
  notifyPolicy: ScheduleNotifyPolicy;
  timeoutSec: number;
  maxConsecutiveFailures: number;
  showAdvanced: boolean;
  submitting: boolean;
}>({
  open: false,
  editingId: null,
  name: "",
  schedule: "daily 09:00",
  prompt: "",
  titleFormat: DEFAULT_TITLE_FORMAT,
  enabled: true,
  sessionPolicy: "new_session",
  permissionPolicy: "deny_and_abort",
  misfirePolicy: "skip",
  notifyPolicy: "on_error",
  timeoutSec: 600,
  maxConsecutiveFailures: 3,
  showAdvanced: false,
  submitting: false,
});

function openCreateTaskModal() {
  taskModal.value = {
    open: true,
    editingId: null,
    name: "",
    schedule: "daily 09:00",
    prompt: "",
    titleFormat: DEFAULT_TITLE_FORMAT,
    enabled: true,
    sessionPolicy: "new_session",
    permissionPolicy: "deny_and_abort",
    misfirePolicy: "skip",
    notifyPolicy: "on_error",
    timeoutSec: 600,
    maxConsecutiveFailures: 3,
    showAdvanced: false,
    submitting: false,
  };
}

function openEditTaskModal(job: ScheduledJob) {
  taskModal.value = {
    open: true,
    editingId: job.id,
    name: job.name,
    schedule: job.schedule,
    prompt: job.prompt ?? "",
    titleFormat: job.titleFormat || DEFAULT_TITLE_FORMAT,
    enabled: job.enabled,
    sessionPolicy: job.sessionPolicy || "new_session",
    permissionPolicy: job.permissionPolicy || "deny_and_abort",
    misfirePolicy: job.misfirePolicy || "skip",
    notifyPolicy: job.notifyPolicy || "on_error",
    timeoutSec: job.timeoutSec ?? 600,
    maxConsecutiveFailures: job.maxConsecutiveFailures || 3,
    showAdvanced: false,
    submitting: false,
  };
}

function appendFormatToken(token: string) {
  const cur = taskModal.value.titleFormat;
  taskModal.value.titleFormat = cur ? `${cur}${cur.endsWith(" ") ? "" : " "}${token}` : token;
}

const taskModalTitlePreview = computed(() =>
  formatTitlePreview(
    taskModal.value.titleFormat,
    activeBot.value?.name ?? "Bot",
    taskModal.value.name,
    taskModal.value.schedule,
  ),
);

async function submitTaskModal() {
  const b = activeBot.value;
  if (!b || taskModal.value.submitting) return;
  const name = taskModal.value.name.trim();
  const schedule = taskModal.value.schedule.trim();
  if (!name) {
    message.warning("请填写任务名称");
    return;
  }
  if (!schedule) {
    message.warning("请填写定时计划（如 daily 09:00、every 30m 或 5 段 Cron）");
    return;
  }

  taskModal.value.submitting = true;
  try {
    const input: ScheduledJobInput = {
      ...(taskModal.value.editingId ? { id: taskModal.value.editingId } : {}),
      targetType: "bot",
      botId: b.id,
      name,
      schedule,
      prompt: taskModal.value.prompt.trim(),
      titleFormat: taskModal.value.titleFormat.trim() || DEFAULT_TITLE_FORMAT,
      enabled: taskModal.value.enabled,
      sessionPolicy: taskModal.value.sessionPolicy,
      permissionPolicy: taskModal.value.permissionPolicy,
      misfirePolicy: taskModal.value.misfirePolicy,
      notifyPolicy: taskModal.value.notifyPolicy,
      timeoutSec: Number(taskModal.value.timeoutSec) || 600,
      maxConsecutiveFailures: taskModal.value.maxConsecutiveFailures,
    };
    await saveSchedule(input);
    message.success(taskModal.value.editingId ? "已更新定时任务" : "已添加定时任务");
    taskModal.value.open = false;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    taskModal.value.submitting = false;
  }
}

const togglingJobId = ref<string | null>(null);

async function toggleJobEnabled(job: ScheduledJob, nextEnabled: boolean) {
  if (togglingJobId.value) return;
  togglingJobId.value = job.id;
  try {
    await toggleSchedule(job.id, nextEnabled);
    message.success(nextEnabled ? `已启用「${job.name}」` : `已暂停「${job.name}」`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    togglingJobId.value = null;
  }
}

function confirmDeleteJob(job: ScheduledJob) {
  modal.confirm({
    centered: true,
    title: `删除定时任务「${job.name}」？`,
    content: "删除后将停止该定时计划；历史会话记录仍保留在左侧 Bot 会话列表中。",
    okText: "删除",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: async () => {
      try {
        await deleteSchedule(job.id);
        message.success(`已删除「${job.name}」`);
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
      }
    },
  });
}

const runningJobId = ref<string | null>(null);

async function triggerJobNow(job: ScheduledJob) {
  if (runningJobId.value) return;
  runningJobId.value = job.id;
  try {
    const run = await runScheduleNow(job.id);
    message.success(`已触发「${job.name}」`);
    if (run?.conversationId) {
      await select(run.conversationId);
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    runningJobId.value = null;
  }
}

const PERMISSION_SEGMENTS: { key: AutoAllowChoice; label: string; icon: string }[] = [
  { key: "inherit", label: "跟随全局", icon: "lucide:sliders-horizontal" },
  { key: "allow", label: "完全权限", icon: "lucide:zap" },
  { key: "ask", label: "人工确认", icon: "lucide:shield-check" },
];
</script>

<template>
  <div class="flex-1 min-h-0 flex flex-col overflow-hidden select-none">
    <input
      ref="avatarFileInput"
      type="file"
      accept="image/*"
      class="hidden"
      @change="onAvatarFileChange"
    />

    <!-- STATE 1: Empty State -->
    <div
      v-if="bots.length === 0"
      class="flex-1 flex flex-col items-center justify-center gap-3.5 px-7 text-center"
    >
      <div class="w-11 h-11 rounded-[12px] bg-hover/80 border border-solid border-line grid place-items-center text-ink-3">
        <Icon icon="lucide:bot" :width="22" :height="22" />
      </div>
      <div class="flex flex-col gap-1">
        <div class="text-[13.5px] fw-600 text-ink">还没有创建 Bot</div>
        <div class="text-[12px] text-ink-3 max-w-[220px] leading-[1.55]">
          创建后可在此直接配置引擎、模型与定时任务
        </div>
      </div>
      <button
        type="button"
        class="h-[30px] px-3.5 rounded-[8px] border-0 bg-[var(--accent)] text-[var(--ink-inv)] text-[12px] fw-560 cursor-pointer transition-opacity hover:opacity-88 inline-flex items-center gap-1.5"
        @click="openBots()"
      >
        <Icon icon="lucide:plus" :width="13" :height="13" />
        <span>新建 Bot</span>
      </button>
    </div>

    <!-- STATE 2: Flat Bot Picker List -->
    <template v-else-if="showPicker">
      <header class="flex-none px-4 py-3 border-0 border-b border-solid border-line flex items-center justify-between gap-2">
        <div class="flex items-center gap-2 min-w-0">
          <span class="text-[13.5px] fw-600 text-ink tracking-[-0.015em]">选择 Bot</span>
          <span class="text-[10.5px] font-mono tabular-nums text-ink-3 px-1.5 py-[1px] rounded-full bg-hover">
            {{ bots.length }}
          </span>
        </div>
        <button
          type="button"
          class="inline-flex items-center gap-1 h-[26px] px-2.5 rounded-[7px] border-0 bg-[var(--accent)] text-[var(--ink-inv)] text-[11.5px] fw-560 cursor-pointer transition-opacity hover:opacity-88"
          @click="openBots()"
        >
          <Icon icon="lucide:plus" :width="12" :height="12" />
          <span>新建</span>
        </button>
      </header>

      <div v-if="bots.length > 4" class="flex-none px-3.5 pt-2.5">
        <Input
          v-model:value="pickerQuery"
          size="small"
          allow-clear
          placeholder="搜索 Bot…"
        />
      </div>

      <div class="flex-1 min-h-0 overflow-y-auto px-2 py-2 flex flex-col gap-0.5">
        <button
          v-for="b in filteredPickerBots"
          :key="b.id"
          type="button"
          class="group/pick w-full px-2.5 py-2 rounded-[9px] border-0 bg-transparent flex items-center gap-2.5 text-left cursor-pointer transition-colors hover:bg-hover/85"
          @click="enterBot(b.id)"
        >
          <div class="relative flex-none">
            <span class="w-[34px] h-[34px] rounded-[9px] bg-surface border border-solid border-line grid place-items-center">
              <BotAvatar
                :avatar="b.avatar"
                :name="b.name"
                :size="28"
                :state="
                  botPendingCount(b.id) > 0
                    ? 'notifying'
                    : botRunningCount(b.id) > 0
                      ? 'working'
                      : 'idle'
                "
                :animated="botRunningCount(b.id) > 0"
                :halo="false"
              />
            </span>
            <span
              v-if="botPendingCount(b.id) > 0 || botRunningCount(b.id) > 0"
              class="absolute -right-[2px] -bottom-[2px] w-[8px] h-[8px] rounded-full border-[1.5px] border-solid border-[var(--bg-sidebar)] animate-xc-pulse"
              :class="botPendingCount(b.id) > 0 ? 'bg-warn' : 'bg-ok'"
            />
          </div>

          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-1.5 min-w-0">
              <span class="text-[13px] fw-580 text-ink truncate">{{ b.name }}</span>
              <span
                v-if="botPendingCount(b.id) > 0"
                class="text-[10px] fw-580 px-1.5 py-[1px] rounded-full bg-warn-soft text-warn flex-none"
              >
                {{ botPendingCount(b.id) }} 待审批
              </span>
            </div>
            <div class="mt-0.5 flex items-center gap-1.5 text-[11px] text-ink-3 min-w-0">
              <ProviderIcon
                :id="b.agentId"
                :name="agentById(b.agentId)?.name || b.agentId"
                :size="11.5"
                class="flex-none opacity-85"
              />
              <span class="truncate">{{ agentById(b.agentId)?.name || b.agentId }}</span>
              <span class="opacity-35 flex-none">·</span>
              <span class="font-mono text-[10.5px] truncate">{{ botModelTextOf(b) }}</span>
              <template v-if="schedulesOfBot(b.id).length > 0">
                <span class="opacity-35 flex-none">·</span>
                <span class="tabular-nums flex-none">{{ schedulesOfBot(b.id).length }} 任务</span>
              </template>
            </div>
          </div>

          <Icon
            icon="lucide:chevron-right"
            :width="14"
            :height="14"
            class="flex-none text-ink-3/45 transition-transform group-hover/pick:translate-x-0.5 group-hover/pick:text-ink-2"
          />
        </button>

        <div
          v-if="filteredPickerBots.length === 0"
          class="py-10 text-center text-[12px] text-ink-3"
        >
          没有匹配的 Bot
        </div>
      </div>
    </template>

    <!-- STATE 3: Flat, Direct & Refined Single-Surface Inspector -->
    <template v-else-if="activeBot">
      <!-- Top Bar: Back + Breadcrumb + Context Icon Actions -->
      <header class="relative flex-none h-[46px] px-3 border-0 border-b border-solid border-line flex items-center justify-between gap-2">
        <nav class="flex items-center gap-1 min-w-0 flex-1" aria-label="Bot 导航">
          <Tooltip :title="activeDoc ? '返回 Bot 配置' : '返回 Bot 列表'" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center flex-none cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              :aria-label="activeDoc ? '返回 Bot 配置' : '返回 Bot 列表'"
              @click="activeDoc ? closeBotDoc() : backToPicker()"
            >
              <Icon icon="lucide:arrow-left" :width="14" :height="14" />
            </button>
          </Tooltip>

          <!-- Breadcrumb: Bots / BotName (/ SOUL.md | MEMORY.md) -->
          <div class="flex items-center gap-1 min-w-0 flex-1 text-[12.5px]">
            <button
              type="button"
              class="px-1.5 h-[24px] rounded-[6px] border-0 bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
              @click="backToPicker"
            >
              Bots
            </button>
            <span class="text-ink-3/40 flex-none text-[11px] select-none">/</span>

            <template v-if="!activeDoc">
              <button
                v-if="bots.length > 1"
                type="button"
                class="inline-flex items-center gap-1 min-w-0 max-w-full h-[26px] px-1.5 rounded-[6px] border-0 bg-transparent text-left cursor-pointer transition-colors hover:bg-hover"
                @click="botSwitcherOpen = !botSwitcherOpen"
              >
                <span class="text-[13px] fw-600 text-ink tracking-[-0.015em] truncate">
                  {{ activeBot.name }}
                </span>
                <Icon icon="lucide:chevrons-up-down" :width="11.5" :height="11.5" class="flex-none text-ink-3" />
              </button>
              <span v-else class="text-[13px] fw-600 text-ink tracking-[-0.015em] truncate px-1">
                {{ activeBot.name }}
              </span>
            </template>

            <template v-else>
              <button
                type="button"
                class="px-1.5 h-[24px] max-w-[92px] rounded-[6px] border-0 bg-transparent text-ink-3 truncate cursor-pointer transition-colors hover:bg-hover hover:text-ink"
                :title="activeBot.name"
                @click="closeBotDoc"
              >
                {{ activeBot.name }}
              </button>
              <span class="text-ink-3/40 flex-none text-[11px] select-none">/</span>
              <span class="inline-flex items-center gap-1 text-[12.5px] fw-600 text-ink font-mono truncate px-1">
                <span class="truncate">{{ activeDocFilename }}</span>
                <span v-if="activeDocDirty" class="w-[5.5px] h-[5.5px] rounded-full bg-warn flex-none" title="有未保存修改" />
              </span>
            </template>
          </div>
        </nav>

        <!-- Right Context Icon Toolbar -->
        <div v-if="!activeDoc" class="flex items-center gap-0.5 flex-none">
          <Tooltip title="人设 (SOUL.md)" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              aria-label="查看或编辑 SOUL.md"
              @click="openBotDoc('soul', 'view')"
            >
              <Icon icon="lucide:sparkles" :width="13.5" :height="13.5" />
            </button>
          </Tooltip>
          <Tooltip title="记忆 (MEMORY.md)" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              aria-label="查看或编辑 MEMORY.md"
              @click="openBotDoc('memory', 'view')"
            >
              <Icon icon="lucide:brain" :width="13.5" :height="13.5" />
            </button>
          </Tooltip>
          <span class="w-[1px] h-[13px] bg-line mx-0.5 flex-none" />
          <Tooltip v-if="inApp" title="打开本地目录" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              aria-label="打开本地目录"
              @click="revealBotDir"
            >
              <Icon icon="lucide:folder-open" :width="14" :height="14" />
            </button>
          </Tooltip>
          <Tooltip title="移除 Bot" :mouse-enter-delay="0.35">
            <button
              type="button"
              :disabled="savingBotPatch"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-err-soft hover:text-err disabled:opacity-45"
              aria-label="移除 Bot"
              @click="confirmRemoveBot"
            >
              <Icon icon="lucide:trash-2" :width="13.5" :height="13.5" />
            </button>
          </Tooltip>
        </div>

        <div v-else class="flex items-center gap-0.5 flex-none">
          <Tooltip :title="docMode === 'view' ? '编辑' : '预览'" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              :aria-label="docMode === 'view' ? '编辑' : '预览'"
              @click="docMode = docMode === 'view' ? 'edit' : 'view'"
            >
              <Icon :icon="docMode === 'view' ? 'lucide:pencil' : 'lucide:eye'" :width="13.5" :height="13.5" />
            </button>
          </Tooltip>
          <Tooltip title="从磁盘重新读取" :mouse-enter-delay="0.35">
            <button
              type="button"
              :disabled="docLoading"
              class="w-[26px] h-[26px] rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink disabled:opacity-45"
              aria-label="从磁盘重新读取"
              @click="reloadActiveDoc"
            >
              <Icon icon="lucide:refresh-cw" :width="13" :height="13" :class="{ 'animate-spin': docLoading }" />
            </button>
          </Tooltip>
          <button
            v-if="docMode === 'edit' || activeDocDirty"
            type="button"
            :disabled="!activeDocDirty || docSaving"
            class="ml-0.5 h-[24px] px-2 rounded-[6px] border-0 bg-[var(--accent)] text-[var(--ink-inv)] text-[11px] fw-560 inline-flex items-center gap-1 cursor-pointer transition-opacity hover:opacity-88 disabled:opacity-35 disabled:cursor-not-allowed"
            @click="saveActiveDoc"
          >
            <Icon :icon="docSaving ? 'lucide:loader-2' : 'lucide:check'" :width="11.5" :height="11.5" :class="{ 'animate-spin': docSaving }" />
            <span>保存</span>
          </button>
        </div>

        <!-- Switcher Dropdown -->
        <template v-if="botSwitcherOpen && !activeDoc">
          <div class="fixed inset-0 z-20" @click="botSwitcherOpen = false" />
          <div
            class="absolute left-3 top-[48px] z-30 w-[224px] p-1 rounded-[10px] border border-solid border-line-strong bg-modal shadow-pop flex flex-col gap-0.5"
          >
            <div class="px-2 py-1 flex items-center justify-between text-[10.5px] fw-560 text-ink-3">
              <span>切换 Bot</span>
              <button
                type="button"
                class="border-0 bg-transparent p-0 text-[10.5px] text-ink-2 cursor-pointer hover:text-ink"
                @click="openBots(); botSwitcherOpen = false"
              >
                + 新建
              </button>
            </div>
            <button
              v-for="b in bots"
              :key="b.id"
              type="button"
              class="w-full px-2 py-1.5 rounded-[7px] border-0 bg-transparent flex items-center gap-2 text-left cursor-pointer transition-colors"
              :class="b.id === activeBot.id ? 'bg-active text-ink' : 'text-ink-2 hover:bg-hover hover:text-ink'"
              @click="enterBot(b.id)"
            >
              <BotAvatar :avatar="b.avatar" :name="b.name" :size="18" :halo="false" class="flex-none" />
              <span class="text-[12px] fw-540 truncate flex-1">{{ b.name }}</span>
              <Icon v-if="b.id === activeBot.id" icon="lucide:check" :width="12.5" :height="12.5" class="flex-none" />
            </button>
          </div>
        </template>
      </header>

      <!-- Inline SOUL.md / MEMORY.md View & Edit Surface -->
      <div v-if="activeDoc" class="flex-1 min-h-0 flex flex-col overflow-hidden">
        <div v-if="docLoading && !docFiles" class="flex-1 grid place-items-center">
          <Spin size="small" />
        </div>

        <!-- Markdown Preview Mode -->
        <div
          v-else-if="docMode === 'view'"
          class="flex-1 min-h-0 overflow-y-auto px-4 py-3.5 select-text"
        >
          <TextBlock
            v-if="activeDocText.trim()"
            :content="activeDocText"
            :streaming="false"
            class-name="text-[12.5px] leading-[1.65]"
          />
          <div v-else class="py-10 flex flex-col items-center gap-2 text-center text-[12px] text-ink-3">
            <span>{{ activeDocFilename }} 暂无内容</span>
            <button
              type="button"
              class="h-[26px] px-2.5 rounded-[7px] border border-solid border-line bg-surface text-ink text-[11.5px] fw-540 inline-flex items-center gap-1 cursor-pointer transition-colors hover:border-line-strong hover:bg-hover"
              @click="docMode = 'edit'"
            >
              <Icon icon="lucide:pencil" :width="11.5" :height="11.5" />
              <span>开始编写</span>
            </button>
          </div>
        </div>

        <!-- Plaintext / Markdown Edit Mode -->
        <template v-else>
          <textarea
            v-model="activeDocText"
            class="flex-1 min-h-0 w-full px-4 py-3 border-0 bg-transparent text-ink font-mono text-[12px] leading-[1.65] outline-none resize-none select-text"
            :placeholder="activeDoc === 'soul' ? '定义 Bot 的角色、职责与行为边界…' : '记录跨会话沉淀的项目路径、偏好与结论…'"
            @keydown="onDocKeydown"
          />
          <div class="flex-none h-[32px] px-4 border-0 border-t border-solid border-line flex items-center justify-between text-[11px] text-ink-3">
            <span class="font-mono opacity-80">⌘S 保存</span>
            <div class="flex items-center gap-2">
              <button
                v-if="activeDocDirty"
                type="button"
                class="border-0 bg-transparent p-0 text-[11px] text-ink-3 cursor-pointer hover:text-ink"
                @click="resetActiveDoc"
              >
                重置
              </button>
              <span :class="activeDocDirty ? 'text-warn' : 'text-ink-3'">
                {{ activeDocDirty ? '未保存' : '已同步' }}
              </span>
            </div>
          </div>
        </template>
      </div>

      <!-- Single Flat Scroll Surface -->
      <div v-else class="flex-1 min-h-0 overflow-y-auto divide-y divide-[var(--border)]">
        <!-- Contextual Pending Approvals (Only when active) -->
        <section
          v-if="activeBotPendingRuns.length > 0"
          class="px-4 py-3 bg-warn-soft/35 flex flex-col gap-2"
        >
          <div class="flex items-center justify-between text-[11.5px] fw-600 text-warn">
            <span class="inline-flex items-center gap-1.5">
              <span class="w-[6px] h-[6px] rounded-full bg-warn animate-xc-pulse" />
              <span>待审批 ({{ allPendingApprovals.length || activeBotPendingRuns.length }})</span>
            </span>
            <span class="text-[10.5px] fw-400 opacity-80">二次确认</span>
          </div>

          <div
            v-if="allPendingApprovals.length === 0"
            class="flex items-center gap-2 py-1 text-[11.5px] text-ink-3"
          >
            <Spin size="small" />
            <span>加载审批详情…</span>
          </div>

          <div
            v-for="item in allPendingApprovals"
            :key="`${item.convId}:${item.requestId}`"
            class="flex flex-col gap-1.5 pt-1"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="min-w-0 flex-1 text-[12px] text-ink truncate" :title="item.toolTitle">
                <span class="text-warn fw-560">{{ item.taskName }}</span>
                <span class="mx-1 text-ink-3">/</span>
                <span class="fw-560">{{ item.toolTitle }}</span>
              </div>
              <button
                type="button"
                class="border-0 bg-transparent p-0 text-[11px] text-ink-3 hover:text-ink cursor-pointer flex-none inline-flex items-center gap-0.5"
                @click="void select(item.convId)"
              >
                <span>会话</span>
                <Icon icon="lucide:arrow-up-right" :width="11" :height="11" />
              </button>
            </div>
            <div
              v-if="item.inputSummary"
              class="font-mono text-[10.5px] text-ink-2 truncate select-text"
              :title="item.inputSummary"
            >
              {{ item.inputSummary }}
            </div>
            <div class="flex items-center flex-wrap gap-1.5 pt-0.5">
              <button
                v-for="opt in item.options"
                :key="opt.optionId"
                type="button"
                :disabled="respondingKey === `${item.convId}:${item.requestId}`"
                class="h-[24px] px-2.5 rounded-[6px] border border-solid text-[11px] fw-560 cursor-pointer transition-colors disabled:opacity-45"
                :class="
                  isRejectOption(opt)
                    ? 'border-err/25 bg-err-soft/70 text-err hover:bg-err hover:text-white hover:border-err'
                    : isAllowAlwaysOption(opt)
                      ? 'border-line-strong bg-surface text-ink-2 hover:bg-hover hover:text-ink'
                      : 'border-ok/30 bg-ok-soft text-ok hover:bg-ok hover:text-white hover:border-ok'
                "
                @click="requestApprovalConfirm(item, opt)"
              >
                {{ opt.name }}
              </button>
            </div>
          </div>
        </section>

        <!-- 1. Direct Identity Section (Avatar + Name + Description, auto-saves on blur/Enter) -->
        <section class="px-4 pt-3.5 pb-[30px] flex items-start gap-3">
          <div class="relative flex-none w-[52px] h-[52px]">
            <Popover
              v-model:open="avatarPopoverOpen"
              trigger="click"
              placement="bottomLeft"
              :arrow="false"
            >
              <template #content>
                <BotAvatarPicker
                  :avatar="activeBot.avatar"
                  :name="activeBot.name"
                  @select="onAvatarSelect"
                  @upload="triggerAvatarUpload"
                />
              </template>
              <Tooltip title="点击定制头像或上传图片" :mouse-enter-delay="0.35">
                <button
                  type="button"
                  class="relative group/ava w-[52px] h-[52px] rounded-[14px] border border-solid border-line bg-surface shadow-card grid place-items-center cursor-pointer transition-all hover:border-line-strong hover:scale-[1.02]"
                >
                  <BotAvatar
                    ref="previewAvatarRef"
                    :avatar="activeBot.avatar"
                    :name="activeBot.name"
                    :size="36"
                    :state="
                      activeBotPendingRuns.length > 0
                        ? 'notifying'
                        : activeBotRunningCount > 0
                          ? 'working'
                          : 'idle'
                    "
                    :animated="activeBotRunningCount > 0"
                    interactive
                    :halo="false"
                  />
                  <span
                    class="absolute inset-0 rounded-[13px] bg-black/32 text-white opacity-0 group-hover/ava:opacity-100 transition-opacity grid place-items-center"
                  >
                    <Icon icon="lucide:pencil" :width="13" :height="13" />
                  </span>
                </button>
              </Tooltip>
            </Popover>

            <Tooltip title="随机换个头像" :mouse-enter-delay="0.35">
              <button
                type="button"
                :disabled="savingBotPatch"
                class="absolute left-1/2 top-full -translate-x-1/2 mt-1.5 h-[20px] px-1.5 rounded-[5px] border-0 bg-transparent text-ink-3 text-[10.5px] whitespace-nowrap inline-flex items-center gap-0.5 cursor-pointer transition-colors hover:bg-hover hover:text-ink disabled:opacity-45"
                @click="rollActiveAvatar"
              >
                <Icon icon="lucide:shuffle" :width="10" :height="10" />
                <span>随机</span>
              </button>
            </Tooltip>
          </div>

          <div class="min-w-0 flex-1 flex flex-col gap-2.5">
            <Input
              v-model:value="draftName"
              size="small"
              :maxlength="40"
              placeholder="Bot 名称"
              class="fw-580 !text-[13px]"
              @blur="saveIdentityIfDirty"
              @press-enter="saveIdentityIfDirty"
            />
            <Input
              v-model:value="draftDesc"
              size="small"
              :maxlength="120"
              placeholder="一句话说明擅长什么，用于花名册与任务派发…"
              @blur="saveIdentityIfDirty"
              @press-enter="saveIdentityIfDirty"
            />

          </div>
        </section>

        <!-- 2. Scheduled Jobs (Flat Rows, Direct Inline Actions) -->
        <section class="px-4 py-3.5 flex flex-col gap-2">
          <div class="flex items-center justify-between gap-2">
            <div class="flex items-center gap-1.5">
              <Icon icon="lucide:clock" :width="12.5" :height="12.5" class="text-ink-3" />
              <span class="text-[12px] fw-600 text-ink">定时任务</span>
              <span
                v-if="jobs.length > 0"
                class="text-[10.5px] font-mono tabular-nums text-ink-3 px-1.5 py-[0.5px] rounded-full bg-hover"
              >
                {{ enabledJobsCount }}/{{ jobs.length }}
              </span>
            </div>
            <button
              type="button"
              class="inline-flex items-center gap-1 h-[24px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink text-[11px] fw-560 cursor-pointer transition-colors hover:border-line-strong hover:bg-hover"
              @click="openCreateTaskModal"
            >
              <Icon icon="lucide:plus" :width="11.5" :height="11.5" />
              <span>新建</span>
            </button>
          </div>

          <div
            v-if="jobs.length === 0"
            class="py-1.5 flex items-center justify-between gap-2 text-[11.5px] text-ink-3"
          >
            <span>暂无定时任务，执行记录会带时钟图标出现在左侧列表</span>
          </div>

          <div v-else class="flex flex-col divide-y divide-[var(--border)]">
            <div
              v-for="t in jobs"
              :key="t.id"
              class="group/task py-2.5 first:pt-1 last:pb-0.5 flex flex-col gap-1.5"
              :class="{ 'opacity-60 hover:opacity-100 transition-opacity': !t.enabled }"
            >
              <div class="flex items-center gap-2 min-w-0">
                <span
                  class="w-[6px] h-[6px] rounded-full flex-none"
                  :class="t.autoPaused ? 'bg-err' : t.enabled ? 'bg-ok' : 'bg-ink-3/45'"
                />
                <span class="text-[12.5px] fw-580 text-ink truncate flex-1" :title="t.name">
                  {{ t.name }}
                </span>
                <span
                  v-if="t.autoPaused"
                  class="text-[10px] px-1.5 py-[0.5px] rounded-full bg-err-soft text-err flex-none"
                  :title="t.lastError || '连续失败已自动暂停'"
                >
                  已暂停
                </span>

                <div class="flex items-center gap-0.5 flex-none">
                  <Tooltip title="立即运行" :mouse-enter-delay="0.3">
                    <button
                      type="button"
                      :disabled="runningJobId === t.id"
                      class="w-[22px] h-[22px] rounded-[6px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-ok-soft hover:text-ok disabled:opacity-45"
                      aria-label="立即运行"
                      @click="triggerJobNow(t)"
                    >
                      <Icon
                        :icon="runningJobId === t.id ? 'lucide:loader-2' : 'lucide:play'"
                        :width="11.5"
                        :height="11.5"
                        :class="{ 'animate-spin': runningJobId === t.id }"
                      />
                    </button>
                  </Tooltip>
                  <Tooltip title="编辑" :mouse-enter-delay="0.3">
                    <button
                      type="button"
                      class="w-[22px] h-[22px] rounded-[6px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-hover hover:text-ink"
                      aria-label="编辑任务"
                      @click="openEditTaskModal(t)"
                    >
                      <Icon icon="lucide:pencil" :width="11.5" :height="11.5" />
                    </button>
                  </Tooltip>
                  <Tooltip title="删除" :mouse-enter-delay="0.3">
                    <button
                      type="button"
                      class="w-[22px] h-[22px] rounded-[6px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-err-soft hover:text-err"
                      aria-label="删除任务"
                      @click="confirmDeleteJob(t)"
                    >
                      <Icon icon="lucide:trash-2" :width="11.5" :height="11.5" />
                    </button>
                  </Tooltip>
                  <Switch
                    size="small"
                    :checked="t.enabled"
                    :disabled="togglingJobId === t.id"
                    class="ml-1"
                    @change="(checked) => toggleJobEnabled(t, Boolean(checked))"
                  />
                </div>
              </div>

              <div class="pl-[14px] flex items-center justify-between gap-2 text-[11px] text-ink-3 min-w-0">
                <div class="flex items-center gap-1.5 min-w-0 flex-1">
                  <span class="inline-flex items-center gap-1 px-1.5 py-[1px] rounded-[5px] bg-hover/85 text-ink-2 text-[10.5px] flex-none">
                    {{ describeSchedule(t.schedule) }}
                  </span>
                  <span v-if="t.prompt" class="truncate">{{ t.prompt }}</span>
                </div>

                <button
                  v-if="latestRunForJob(t)"
                  type="button"
                  class="flex-none border-0 bg-transparent p-0 text-[10.5px] text-ink-3 hover:text-ink cursor-pointer inline-flex items-center gap-1 tabular-nums"
                  @click="void select(latestRunForJob(t)!.id)"
                >
                  <span class="w-[5px] h-[5px] rounded-full flex-none" :class="runStatusDotClass(latestRunForJob(t)!)" />
                  <span>{{ runStatusLabel(latestRunForJob(t)!) }} {{ ago(latestRunForJob(t)!.updatedAt) }}</span>
                  <Icon icon="lucide:arrow-up-right" :width="10.5" :height="10.5" />
                </button>
              </div>
            </div>
          </div>
        </section>

        <!-- 3. Engine & Model (Direct Provider Icon Pills + Rich Model/Thought Selects) -->
        <section class="px-4 py-3.5 flex flex-col gap-3">
          <div class="flex flex-col gap-2">
            <span class="text-[12px] fw-600 text-ink">执行引擎</span>
            <div class="flex flex-wrap gap-1.5">
              <button
                v-for="a in enabledAgents"
                :key="a.id"
                type="button"
                :disabled="savingBotPatch"
                class="inline-flex items-center gap-1.5 h-[29px] px-2.5 rounded-[8px] border border-solid text-[12px] cursor-pointer transition-all duration-130 disabled:opacity-55"
                :class="
                  activeBot.agentId === a.id
                    ? 'border-ink-solid bg-surface text-ink fw-580 shadow-card'
                    : a.available
                      ? 'border-line bg-hover/35 text-ink-2 hover:border-line-strong hover:bg-hover hover:text-ink'
                      : 'border-dashed border-line bg-transparent text-ink-3 opacity-55 hover:opacity-100'
                "
                @click="onAgentChange(a.id)"
              >
                <ProviderIcon :id="a.id" :name="a.name" :size="13.5" />
                <span>{{ a.name }}</span>
                <span v-if="!a.available" class="text-[10px] text-ink-3">未安装</span>
              </button>
            </div>
          </div>

          <div class="grid grid-cols-[60px_1fr] items-center gap-x-2.5 gap-y-2.5 pt-0.5">
            <span class="text-[12px] text-ink-2">默认模型</span>
            <div class="flex items-center gap-1 min-w-0">
              <Select
                size="small"
                :value="activeBot.modelValue || ''"
                :options="modelOptions"
                :loading="Boolean(store.probingModels[activeBot.agentId])"
                :disabled="savingBotPatch"
                class="flex-1 min-w-0"
                @change="(v) => onModelChange(String(v ?? ''))"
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
              <Tooltip title="刷新模型列表" :mouse-enter-delay="0.3">
                <button
                  type="button"
                  :disabled="Boolean(store.probingModels[activeBot.agentId])"
                  class="w-[24px] h-[24px] rounded-[6px] border border-solid border-transparent p-0 bg-transparent text-ink-3 inline-grid place-items-center flex-none cursor-pointer transition-colors hover:border-line hover:bg-hover hover:text-ink disabled:opacity-45"
                  aria-label="刷新模型列表"
                  @click="onRefreshModels"
                >
                  <Icon
                    icon="lucide:refresh-cw"
                    :width="12"
                    :height="12"
                    :class="{ 'animate-spin': Boolean(store.probingModels[activeBot.agentId]) }"
                  />
                </button>
              </Tooltip>
            </div>

            <template v-if="thoughtOptions.length > 0">
              <span class="text-[12px] text-ink-2">思考强度</span>
              <Select
                size="small"
                :value="activeBot.thoughtValue || ''"
                :options="thoughtOptions"
                :disabled="savingBotPatch"
                class="w-full"
                @change="(v) => onThoughtChange(String(v ?? ''))"
              >
                <template #optionRender="{ option }">
                  <div class="flex items-center gap-2 min-w-0">
                    <span
                      v-if="option.value"
                      class="effort-dot flex-none"
                      :class="`tier-${effortTierOf(String(option.value))}`"
                    />
                    <span class="truncate">{{ option.label }}</span>
                  </div>
                </template>
              </Select>
            </template>
          </div>
        </section>

        <!-- 4. Execution Permission (Direct 1-Row Segmented Control with Icons) -->
        <section class="px-4 pt-3.5 pb-5 flex flex-col gap-2">
          <span class="text-[12px] fw-600 text-ink">执行权限</span>

          <div class="grid grid-cols-3 gap-0.5 p-[3px] rounded-[9px] bg-hover/80 border border-solid border-line/70">
            <button
              v-for="seg in PERMISSION_SEGMENTS"
              :key="seg.key"
              type="button"
              :disabled="savingBotPatch || (isPi && seg.key !== 'allow')"
              class="h-[27px] rounded-[6.5px] border-0 text-[11.5px] inline-flex items-center justify-center gap-1 cursor-pointer transition-all disabled:opacity-40 disabled:cursor-not-allowed"
              :class="
                autoAllowChoice === seg.key
                  ? 'bg-surface text-ink fw-580 shadow-card'
                  : 'bg-transparent text-ink-3 fw-500 hover:text-ink-2'
              "
              @click="onAutoAllowChange(seg.key)"
            >
              <Icon :icon="seg.icon" :width="11.5" :height="11.5" class="opacity-80 flex-none" />
              <span>{{ seg.label }}</span>
            </button>
          </div>

          <div class="text-[11px] text-ink-3 leading-[1.45]">
            {{ autoAllowHint }}
          </div>
        </section>
      </div>
    </template>

    <!-- Frameless Create / Edit Scheduled Task Modal -->
    <Modal
      :open="taskModal.open"
      :width="480"
      :footer="null"
      :closable="false"
      wrap-class-name="xc-settings-modal"
      centered
      @cancel="taskModal.open = false"
    >
      <div class="bg-modal flex flex-col overflow-hidden">
        <header class="px-5 py-3.5 border-0 border-b border-solid border-line flex items-center justify-between gap-3">
          <h3 class="m-0 text-[14.5px] fw-600 text-ink tracking-[-0.015em]">
            {{ taskModal.editingId ? "编辑定时任务" : "新建定时任务" }}
          </h3>
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[8px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
            aria-label="关闭"
            @click="taskModal.open = false"
          >
            <CloseOutlined class="text-[12.5px]" />
          </button>
        </header>

        <div class="px-5 py-4 flex flex-col gap-3.5 max-h-[70dvh] overflow-y-auto">
          <div class="flex flex-col gap-1.5">
            <label class="text-[12px] fw-560 text-ink-2">任务名称</label>
            <Input
              v-model:value="taskModal.name"
              placeholder="例如：每日代码巡检、日报汇总"
              :maxlength="60"
            />
          </div>

          <div class="flex flex-col gap-1.5">
            <div class="flex items-center justify-between gap-2">
              <label class="text-[12px] fw-560 text-ink-2">执行计划</label>
              <span class="text-[11px] text-ink-3">{{ describeSchedule(taskModal.schedule) }}</span>
            </div>
            <div class="flex flex-wrap gap-1.5">
              <button
                v-for="p in SCHEDULE_PRESETS"
                :key="p.value"
                type="button"
                class="h-[24px] px-2 rounded-[6px] border border-solid text-[11px] cursor-pointer transition-colors"
                :class="
                  taskModal.schedule.trim() === p.value
                    ? 'border-[var(--accent)] bg-[var(--accent)] text-[var(--ink-inv)] fw-560'
                    : 'border-line bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
                "
                @click="taskModal.schedule = p.value"
              >
                {{ p.label }}
              </button>
            </div>
            <Input
              v-model:value="taskModal.schedule"
              placeholder="daily 09:00 / every 30m / 30 9 * * 1-5"
              class="font-mono text-[12px]"
            />
          </div>

          <div class="flex flex-col gap-1.5">
            <div class="flex items-center justify-between gap-2">
              <label class="text-[12px] fw-560 text-ink-2">会话标题格式</label>
              <button
                type="button"
                class="border-0 bg-transparent p-0 text-[11px] text-ink-3 cursor-pointer hover:text-ink"
                @click="taskModal.titleFormat = DEFAULT_TITLE_FORMAT"
              >
                恢复默认
              </button>
            </div>
            <Input
              v-model:value="taskModal.titleFormat"
              :placeholder="DEFAULT_TITLE_FORMAT"
              class="font-mono text-[12px]"
            />
            <div class="flex flex-wrap gap-1">
              <button
                v-for="tk in TITLE_FORMAT_TOKENS"
                :key="tk.token"
                type="button"
                class="h-[21px] px-1.5 rounded-[5px] border-0 bg-hover text-ink-2 text-[10.5px] font-mono cursor-pointer transition-colors hover:bg-active hover:text-ink"
                @click="appendFormatToken(tk.token)"
              >
                + {{ tk.label }}
              </button>
            </div>
            <div class="flex items-center gap-1.5 text-[11px] text-ink-3 pt-0.5">
              <Icon icon="lucide:clock" :width="11" :height="11" class="flex-none opacity-75" />
              <span class="font-mono tabular-nums text-ink-2 truncate">{{ taskModalTitlePreview }}</span>
            </div>
          </div>

          <div class="flex flex-col gap-1.5">
            <label class="text-[12px] fw-560 text-ink-2">任务指令（Prompt）</label>
            <Input.TextArea
              v-model:value="taskModal.prompt"
              :rows="3"
              placeholder="定时触发时发给 Bot 的具体执行指令…"
            />
          </div>

          <div class="flex items-center justify-between pt-1">
            <span class="text-[12px] fw-560 text-ink-2">启用该定时任务</span>
            <Switch v-model:checked="taskModal.enabled" size="small" />
          </div>

          <div class="border-0 border-t border-solid border-line pt-2.5 flex flex-col gap-2.5">
            <button
              type="button"
              class="w-full flex items-center justify-between border-0 bg-transparent p-0 text-[11.5px] fw-560 text-ink-2 cursor-pointer hover:text-ink"
              @click="taskModal.showAdvanced = !taskModal.showAdvanced"
            >
              <span>高级策略（会话、权限、超时与补偿）</span>
              <Icon
                icon="lucide:chevron-down"
                :width="12.5"
                :height="12.5"
                class="transition-transform duration-150"
                :class="{ 'rotate-180': taskModal.showAdvanced }"
              />
            </button>

            <div v-if="taskModal.showAdvanced" class="grid grid-cols-2 gap-2.5 pt-0.5">
              <div class="flex flex-col gap-1">
                <span class="text-[11px] text-ink-3">会话策略</span>
                <Select
                  size="small"
                  v-model:value="taskModal.sessionPolicy"
                  :options="[
                    { value: 'new_session', label: '每次新建会话' },
                    { value: 'reuse_session', label: '复用上次会话' },
                  ]"
                />
              </div>
              <div class="flex flex-col gap-1">
                <span class="text-[11px] text-ink-3">无人值守权限</span>
                <Select
                  size="small"
                  v-model:value="taskModal.permissionPolicy"
                  :options="[
                    { value: 'deny_and_abort', label: '拒绝并中止（安全）' },
                    { value: 'inherit', label: '继承 Bot 策略' },
                  ]"
                />
              </div>
              <div class="flex flex-col gap-1">
                <span class="text-[11px] text-ink-3">错过触发补偿</span>
                <Select
                  size="small"
                  v-model:value="taskModal.misfirePolicy"
                  :options="[
                    { value: 'skip', label: '跳过本次' },
                    { value: 'run_once', label: '唤醒后补跑一次' },
                  ]"
                />
              </div>
              <div class="flex flex-col gap-1">
                <span class="text-[11px] text-ink-3">完成通知</span>
                <Select
                  size="small"
                  v-model:value="taskModal.notifyPolicy"
                  :options="[
                    { value: 'on_error', label: '仅出错时通知' },
                    { value: 'always', label: '每次都通知' },
                    { value: 'never', label: '静默' },
                  ]"
                />
              </div>
            </div>
          </div>
        </div>

        <footer class="px-5 py-3 border-0 border-t border-solid border-line flex items-center justify-end gap-2">
          <button
            type="button"
            class="h-[30px] px-3 rounded-[7px] border border-solid border-line bg-transparent text-ink-2 text-[12px] fw-540 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
            @click="taskModal.open = false"
          >
            取消
          </button>
          <button
            type="button"
            :disabled="taskModal.submitting"
            class="h-[30px] px-3.5 rounded-[7px] border-0 bg-[var(--accent)] text-[var(--ink-inv)] text-[12px] fw-560 cursor-pointer transition-opacity hover:opacity-88 disabled:opacity-50 inline-flex items-center gap-1.5"
            @click="submitTaskModal"
          >
            <Icon v-if="taskModal.submitting" icon="lucide:loader-2" :width="13" :height="13" class="animate-spin" />
            <span>{{ taskModal.editingId ? "保存" : "创建" }}</span>
          </button>
        </footer>
      </div>
    </Modal>
  </div>
</template>
