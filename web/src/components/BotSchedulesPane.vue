<script setup lang="ts">
import {
  ClockCircleOutlined,
  DeleteOutlined,
  DownOutlined,
  EditOutlined,
  HistoryOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  RightOutlined,
  WarningOutlined,
} from "@antdv-next/icons";
import { App, Button, Input, InputNumber, Modal, Select, Switch, Tooltip, message } from "antdv-next";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import {
  botById,
  deleteSchedule,
  isPiAgent,
  listScheduleRuns,
  refreshSchedules,
  runScheduleNow,
  saveSchedule,
  schedulesOfBot,
  toggleSchedule,
} from "../store";
import type {
  ScheduleMisfirePolicy,
  ScheduleNotifyPolicy,
  SchedulePermissionPolicy,
  ScheduleRun,
  ScheduleSessionPolicy,
  ScheduledJob,
  ScheduledJobInput,
} from "../types";

const props = defineProps<{
  botId: string;
  botName: string;
}>();

const emit = defineEmits<{
  "open-conversation": [conversationId: string];
}>();

const { modal } = App.useApp();

type ScheduleMode = "daily" | "interval" | "cron" | "once";

const jobs = computed(() => schedulesOfBot(props.botId));
const refreshing = ref(false);
const togglingIds = ref<Record<string, boolean>>({});
const runningIds = ref<Record<string, boolean>>({});

// Expandable run history per job
const expandedHistoryIds = ref<Record<string, boolean>>({});
const runsByJob = ref<Record<string, ScheduleRun[]>>({});
const loadingRuns = ref<Record<string, boolean>>({});

// Editor modal state
const editorOpen = ref(false);
const saving = ref(false);
const editingId = ref("");
const formName = ref("");
const formEnabled = ref(true);
const formMode = ref<ScheduleMode>("daily");
const formDailyTime = ref("09:00");
const formIntervalNum = ref<number>(30);
const formIntervalUnit = ref<"m" | "h">("m");
const formCronExpr = ref("0 9 * * 1-5");
const formOnceAt = ref("");
const formTimezone = ref("");
const formPrompt = ref("");
const formSessionPolicy = ref<ScheduleSessionPolicy>("new_session");
const formMisfirePolicy = ref<ScheduleMisfirePolicy>("skip");
const formNotifyPolicy = ref<ScheduleNotifyPolicy>("on_error");
const formPermissionPolicy = ref<SchedulePermissionPolicy>("inherit");
const formTimeoutSec = ref<number>(600);
const formMaxFailures = ref<number>(3);

let refreshSeq = 0;
const pendingTimers = new Set<number>();

onBeforeUnmount(() => {
  for (const id of pendingTimers) {
    window.clearTimeout(id);
  }
  pendingTimers.clear();
});

watch(
  () => props.botId,
  (id) => {
    expandedHistoryIds.value = {};
    if (id) void onRefresh();
  },
  { immediate: true },
);

// Auto-refresh expanded run histories when a job's status/lastRunAt updates via push.
watch(
  () => jobs.value.map((j) => `${j.id}:${j.lastStatus ?? ""}:${j.lastRunAt ?? 0}`).join("|"),
  () => {
    for (const jobId of Object.keys(expandedHistoryIds.value)) {
      if (expandedHistoryIds.value[jobId]) {
        void loadRuns(jobId);
      }
    }
  },
);

async function onRefresh() {
  const botId = props.botId;
  if (!botId) return;
  const seq = ++refreshSeq;
  refreshing.value = true;
  try {
    await refreshSchedules(botId);
    if (seq !== refreshSeq) return;
    for (const jobId of Object.keys(expandedHistoryIds.value)) {
      if (expandedHistoryIds.value[jobId]) {
        void loadRuns(jobId);
      }
    }
  } catch (e) {
    if (seq === refreshSeq) {
      message.error(e instanceof Error ? e.message : String(e));
    }
  } finally {
    if (seq === refreshSeq) {
      refreshing.value = false;
    }
  }
}

async function loadRuns(jobId: string) {
  loadingRuns.value[jobId] = true;
  try {
    runsByJob.value[jobId] = await listScheduleRuns(jobId, 20);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    loadingRuns.value[jobId] = false;
  }
}

function toggleHistory(jobId: string) {
  const next = !expandedHistoryIds.value[jobId];
  expandedHistoryIds.value[jobId] = next;
  if (next) void loadRuns(jobId);
}

function defaultOnceTime(): string {
  const d = new Date(Date.now() + 60 * 60 * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function parseGoDurationToMinutes(raw: string): number | null {
  const re = /(\d+(?:\.\d+)?)(h|m|s)/g;
  let totalSec = 0;
  let matchedLen = 0;
  for (const m of raw.matchAll(re)) {
    const val = Number(m[1]);
    if (!Number.isFinite(val)) return null;
    if (m[2] === "h") totalSec += val * 3600;
    else if (m[2] === "m") totalSec += val * 60;
    else totalSec += val;
    matchedLen += m[0].length;
  }
  if (matchedLen !== raw.length || totalSec < 60) return null;
  return Math.max(1, Math.round(totalSec / 60));
}

function parseSpecIntoForm(spec: string) {
  const s = (spec || "").trim();
  const lower = s.toLowerCase();
  if (lower.startsWith("daily ")) {
    formMode.value = "daily";
    formDailyTime.value = s.slice(6).trim() || "09:00";
    return;
  }
  if (lower.startsWith("every ")) {
    const raw = s.slice(6).trim().toLowerCase().replace(/\s+/g, "");
    const m = raw.match(/^(\d+)([mh])$/);
    if (m) {
      formMode.value = "interval";
      formIntervalNum.value = Math.max(1, Number(m[1]));
      formIntervalUnit.value = m[2] === "h" ? "h" : "m";
      return;
    }
    const mins = parseGoDurationToMinutes(raw);
    if (mins !== null) {
      formMode.value = "interval";
      if (mins % 60 === 0) {
        formIntervalNum.value = mins / 60;
        formIntervalUnit.value = "h";
      } else {
        formIntervalNum.value = mins;
        formIntervalUnit.value = "m";
      }
      return;
    }
  }
  if (lower.startsWith("at ")) {
    formMode.value = "once";
    formOnceAt.value = s.slice(3).trim() || defaultOnceTime();
    return;
  }
  if (s.split(/\s+/).length === 5) {
    formMode.value = "cron";
    formCronExpr.value = s;
    return;
  }
  formMode.value = "daily";
  formDailyTime.value = "09:00";
}

function buildScheduleSpec(): string {
  switch (formMode.value) {
    case "daily":
      return `daily ${formDailyTime.value.trim() || "09:00"}`;
    case "interval":
      return `every ${Math.max(1, Math.round(formIntervalNum.value || 30))}${formIntervalUnit.value}`;
    case "cron":
      return formCronExpr.value.trim();
    case "once": {
      const target = formOnceAt.value.trim();
      return target ? `at ${target}` : "";
    }
  }
}

function resetScheduleModeFields() {
  formMode.value = "daily";
  formDailyTime.value = "09:00";
  formIntervalNum.value = 30;
  formIntervalUnit.value = "m";
  formCronExpr.value = "0 9 * * 1-5";
  formOnceAt.value = defaultOnceTime();
}

function openCreate() {
  editingId.value = "";
  formName.value = "";
  formEnabled.value = true;
  resetScheduleModeFields();
  formTimezone.value = "";
  formPrompt.value = "";
  formSessionPolicy.value = "new_session";
  formMisfirePolicy.value = "skip";
  formNotifyPolicy.value = "on_error";
  formPermissionPolicy.value = "inherit";
  formTimeoutSec.value = 600;
  formMaxFailures.value = 3;
  editorOpen.value = true;
}

const currentBotPermSummary = computed(() => {
  const bot = botById(props.botId);
  if (!bot) return "跟随全局权限";
  if (isPiAgent(bot.agentId) || bot.autoAllow === true) return "完全权限（后台自动执行）";
  if (bot.autoAllow === false) return "人工确认（遇需审批权限会暂停并推送通知）";
  return "跟随全局权限";
});

function openEdit(job: ScheduledJob) {
  editingId.value = job.id;
  formName.value = job.name;
  formEnabled.value = job.enabled;
  resetScheduleModeFields();
  parseSpecIntoForm(job.schedule);
  formTimezone.value = job.timezone || "";
  formPrompt.value = job.prompt || "";
  formSessionPolicy.value = job.sessionPolicy || "new_session";
  formMisfirePolicy.value = job.misfirePolicy || "skip";
  formNotifyPolicy.value = job.notifyPolicy || "on_error";
  formPermissionPolicy.value = job.permissionPolicy === "deny_and_abort" ? "deny_and_abort" : "inherit";
  formTimeoutSec.value = job.timeoutSec || 600;
  formMaxFailures.value = job.maxConsecutiveFailures ?? 3;
  editorOpen.value = true;
}

async function onSave() {
  const name = formName.value.trim();
  if (!name) {
    message.warning("请输入定时任务名称");
    return;
  }
  const schedule = buildScheduleSpec().trim();
  if (!schedule || schedule === "at") {
    message.warning("请填写有效的调度规则");
    return;
  }
  saving.value = true;
  try {
    const input: ScheduledJobInput = {
      id: editingId.value || undefined,
      botId: props.botId,
      name,
      enabled: formEnabled.value,
      schedule,
      timezone: formTimezone.value.trim() || undefined,
      prompt: formPrompt.value.trim(),
      sessionPolicy: formSessionPolicy.value,
      misfirePolicy: formMisfirePolicy.value,
      notifyPolicy: formNotifyPolicy.value,
      permissionPolicy: formPermissionPolicy.value,
      timeoutSec: formTimeoutSec.value || 600,
      maxConsecutiveFailures: formMaxFailures.value ?? 3,
    };
    await saveSchedule(input);
    editorOpen.value = false;
    message.success(editingId.value ? "定时任务已更新" : "定时任务已创建");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    saving.value = false;
  }
}

async function onToggle(job: ScheduledJob, enabled: boolean) {
  if (togglingIds.value[job.id]) return;
  togglingIds.value[job.id] = true;
  try {
    await toggleSchedule(job.id, enabled);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    togglingIds.value[job.id] = false;
  }
}

async function onRunNow(job: ScheduledJob) {
  if (runningIds.value[job.id]) return;
  runningIds.value[job.id] = true;
  try {
    const run = await runScheduleNow(job.id);
    message.success(`已触发「${job.name}」执行`);
    if (expandedHistoryIds.value[job.id]) {
      if (run?.id) {
        const existing = runsByJob.value[job.id] ?? [];
        runsByJob.value[job.id] = [run, ...existing.filter((r) => r.id !== run.id)].slice(0, 20);
      }
      const timerId = window.setTimeout(() => {
        pendingTimers.delete(timerId);
        if (expandedHistoryIds.value[job.id]) {
          void loadRuns(job.id);
        }
      }, 400);
      pendingTimers.add(timerId);
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    runningIds.value[job.id] = false;
  }
}

function onDelete(job: ScheduledJob) {
  modal.confirm({
    centered: true,
    title: `删除定时任务「${job.name}」？`,
    content: "删除后将停止后续调度并清理该任务的执行记录，已产生的历史会话不会被删除。",
    okText: "确认删除",
    cancelText: "取消",
    okButtonProps: { danger: true },
    onOk: async () => {
      try {
        await deleteSchedule(job.id);
        delete expandedHistoryIds.value[job.id];
        delete runsByJob.value[job.id];
        message.success("已删除定时任务");
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
      }
    },
  });
}

function formatTime(ms?: number): string {
  if (!ms) return "—";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function formatDuration(ms?: number): string {
  if (!ms || ms < 0) return "";
  if (ms < 1000) return `${ms}ms`;
  const sec = Math.round(ms / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rem = sec % 60;
  return rem ? `${min}m${rem}s` : `${min}m`;
}

function statusBadge(job: ScheduledJob): { label: string; cls: string } {
  if (job.lastStatus === "running") {
    return { label: "运行中", cls: "bg-ok-soft text-ok" };
  }
  if (job.autoPaused) {
    return { label: "熔断暂停", cls: "bg-err-soft text-err" };
  }
  if (!job.enabled) {
    return { label: "已暂停", cls: "bg-hover text-ink-3" };
  }
  return { label: "已启用", cls: "bg-ok-soft text-ok" };
}

function runStatusMeta(status: ScheduleRun["status"]): { label: string; cls: string } {
  switch (status) {
    case "ok":
      return { label: "成功", cls: "bg-ok-soft text-ok" };
    case "running":
      return { label: "运行中", cls: "bg-warn-soft text-warn" };
    case "timeout":
      return { label: "超时", cls: "bg-err-soft text-err" };
    case "error":
      return { label: "失败", cls: "bg-err-soft text-err" };
    case "skipped_overlap":
      return { label: "跳过重叠", cls: "bg-hover text-ink-3" };
    case "cancelled":
      return { label: "已中止", cls: "bg-hover text-ink-3" };
    default:
      return { label: status || "未知", cls: "bg-hover text-ink-3" };
  }
}

function triggerLabel(t: ScheduleRun["trigger"]): string {
  if (t === "manual") return "手动";
  if (t === "misfire") return "补跑";
  return "定时";
}

function policySummary(job: ScheduledJob): string {
  const parts: string[] = [];
  parts.push(job.sessionPolicy === "reuse_session" ? "复用会话" : "独立会话");
  if (job.permissionPolicy === "deny_and_abort") parts.push("遇权限中止");
  if (job.misfirePolicy === "run_once") parts.push("休眠补跑");
  return parts.join(" · ");
}

const cronPresets = [
  { label: "工作日 09:00", expr: "0 9 * * 1-5" },
  { label: "每小时整点", expr: "0 * * * *" },
  { label: "每周一 10:00", expr: "0 10 * * 1" },
  { label: "每天 08:30", expr: "30 8 * * *" },
];
</script>

<template>
  <div class="flex-1 min-h-0 overflow-y-auto px-5 py-4 flex flex-col gap-3.5">
    <!-- Top toolbar -->
    <div class="flex items-center justify-between gap-2">
      <div class="min-w-0">
        <div class="text-[13px] fw-600 text-ink flex items-center gap-1.5">
          <ClockCircleOutlined class="text-ink-2 text-[13px]" />
          <span>定时任务</span>
          <span class="text-[11px] font-mono text-ink-3 px-1.5 rounded-full bg-hover">{{ jobs.length }}</span>
        </div>
        <div class="text-[11px] text-ink-3 mt-[2px]">
          按 Cron / 间隔 / 一次性时间自动唤醒「{{ props.botName }}」执行任务，支持休眠容错与失败熔断
        </div>
      </div>

      <div class="flex items-center gap-1.5 flex-none">
        <Tooltip title="刷新任务状态">
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-line bg-modal text-ink-2 cursor-pointer transition-colors hover:border-line-strong hover:text-ink"
            :disabled="refreshing"
            aria-label="刷新任务"
            @click="onRefresh"
          >
            <ReloadOutlined class="text-[12px]" :spin="refreshing" />
          </button>
        </Tooltip>
        <Button size="small" type="primary" @click="openCreate">
          <template #icon><PlusOutlined /></template>
          新建任务
        </Button>
      </div>
    </div>

    <!-- Empty state -->
    <div
      v-if="jobs.length === 0"
      class="rounded-[12px] border border-dashed border-line bg-hover/25 px-5 py-8 flex flex-col items-center justify-center text-center gap-2.5"
    >
      <span class="w-10 h-10 rounded-[12px] bg-modal border border-solid border-line grid place-items-center text-ink-3">
        <ClockCircleOutlined class="text-[18px]" />
      </span>
      <div class="text-[13px] fw-560 text-ink">尚未配置定时任务</div>
      <div class="text-[11.5px] text-ink-3 max-w-[360px]">
        可以为该 Bot 添加多个定时任务，例如每日晨报汇总、定期巡检代码仓库或定时提醒。
      </div>
      <Button size="small" type="primary" class="mt-1" @click="openCreate">
        <template #icon><PlusOutlined /></template>
        创建第一个定时任务
      </Button>
    </div>

    <!-- Job list -->
    <div v-else class="flex flex-col gap-2.5">
      <div
        v-for="job in jobs"
        :key="job.id"
        class="rounded-[12px] border border-solid border-line bg-hover/30 p-3.5 flex flex-col gap-2.5 transition-colors hover:border-line-strong"
      >
        <!-- Row 1: Title + Status + Switch -->
        <div class="flex items-start justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2 flex-wrap">
              <span class="text-[13px] fw-600 text-ink truncate max-w-[260px]">{{ job.name }}</span>
              <span
                class="inline-flex items-center px-1.5 py-[1px] rounded-full text-[10.5px] fw-560 flex-none"
                :class="statusBadge(job).cls"
              >
                {{ statusBadge(job).label }}
              </span>
              <span class="text-[11px] font-mono text-ink-2 px-1.5 py-[1px] rounded-[5px] bg-modal border border-solid border-line">
                {{ job.schedule }}
              </span>
            </div>

            <div class="flex items-center flex-wrap gap-x-2.5 gap-y-0.5 text-[11px] text-ink-3 mt-1">
              <span v-if="job.enabled && job.nextRunAt">下次执行：{{ formatTime(job.nextRunAt) }}</span>
              <span v-else-if="!job.enabled">已停止调度</span>
              <span v-if="job.lastRunAt">· 上次：{{ formatTime(job.lastRunAt) }}</span>
              <span>· {{ policySummary(job) }}</span>
            </div>
          </div>

          <div class="flex items-center gap-2 flex-none">
            <Switch
              size="small"
              :checked="job.enabled"
              :loading="Boolean(togglingIds[job.id])"
              @change="(v: unknown) => onToggle(job, Boolean(v))"
            />
          </div>
        </div>

        <!-- Prompt preview -->
        <div
          v-if="job.prompt"
          class="text-[12px] text-ink-2 bg-modal/70 border border-solid border-line/70 rounded-[8px] px-2.5 py-1.5 line-clamp-2 whitespace-pre-wrap"
        >
          {{ job.prompt }}
        </div>

        <!-- Error / Auto-paused banner -->
        <div
          v-if="job.lastError && (job.lastStatus === 'error' || job.lastStatus === 'timeout' || job.autoPaused)"
          class="flex items-start gap-1.5 text-[11.5px] text-err bg-err-soft/70 rounded-[8px] px-2.5 py-1.5"
        >
          <WarningOutlined class="text-[12px] mt-[2px] flex-none" />
          <span class="min-w-0 break-words">
            <template v-if="job.autoPaused">连续失败 {{ job.consecutiveFailures }} 次已自动暂停：</template>
            {{ job.lastError }}
          </span>
        </div>

        <!-- Row 3: Actions -->
        <div class="flex items-center justify-between gap-2 pt-1 border-0 border-t border-solid border-line/70">
          <div class="flex items-center gap-1">
            <button
              type="button"
              class="inline-flex items-center gap-1 h-[24px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-2 cursor-pointer transition-colors hover:bg-modal hover:text-ink"
              @click="toggleHistory(job.id)"
            >
              <HistoryOutlined class="text-[11.5px]" />
              <span>执行记录</span>
              <DownOutlined v-if="expandedHistoryIds[job.id]" class="text-[9px] text-ink-3" />
              <RightOutlined v-else class="text-[9px] text-ink-3" />
            </button>

            <button
              v-if="job.lastConversationId"
              type="button"
              class="inline-flex items-center gap-1 h-[24px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-2 cursor-pointer transition-colors hover:bg-modal hover:text-ink"
              @click="emit('open-conversation', job.lastConversationId)"
            >
              <span>最近会话</span>
            </button>
          </div>

          <div class="flex items-center gap-1">
            <Tooltip title="立即执行一次">
              <button
                type="button"
                class="inline-flex items-center gap-1 h-[24px] px-2 rounded-[6px] border border-solid border-line bg-modal text-[11.5px] text-ink-2 cursor-pointer transition-colors hover:border-line-strong hover:text-ink disabled:opacity-50"
                :disabled="Boolean(runningIds[job.id]) || job.lastStatus === 'running'"
                @click="onRunNow(job)"
              >
                <PlayCircleOutlined class="text-[11.5px]" />
                <span>立即运行</span>
              </button>
            </Tooltip>

            <Tooltip title="编辑任务">
              <button
                type="button"
                class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-modal hover:text-ink"
                aria-label="编辑任务"
                @click="openEdit(job)"
              >
                <EditOutlined class="text-[12px]" />
              </button>
            </Tooltip>

            <Tooltip title="删除任务">
              <button
                type="button"
                class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-err-soft hover:text-err"
                aria-label="删除任务"
                @click="onDelete(job)"
              >
                <DeleteOutlined class="text-[12px]" />
              </button>
            </Tooltip>
          </div>
        </div>

        <!-- Expandable Run History -->
        <div
          v-if="expandedHistoryIds[job.id]"
          class="rounded-[8px] border border-solid border-line bg-modal px-3 py-2 flex flex-col gap-1.5"
        >
          <div class="flex items-center justify-between text-[11px] text-ink-3">
            <span>最近执行记录（最多保留 100 条）</span>
            <button
              type="button"
              class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-3 text-[11px] cursor-pointer px-1 hover:text-ink"
              :disabled="Boolean(loadingRuns[job.id])"
              @click="loadRuns(job.id)"
            >
              <ReloadOutlined :spin="Boolean(loadingRuns[job.id])" /> 刷新
            </button>
          </div>

          <div v-if="loadingRuns[job.id] && !(runsByJob[job.id]?.length)" class="text-[11.5px] text-ink-3 py-2 text-center">
            加载中…
          </div>
          <div v-else-if="!(runsByJob[job.id]?.length)" class="text-[11.5px] text-ink-3 py-2 text-center">
            暂无执行记录
          </div>
          <div v-else class="flex flex-col divide-y divide-line/60 max-h-[200px] overflow-y-auto">
            <div
              v-for="r in runsByJob[job.id]"
              :key="r.id"
              class="py-1.5 flex flex-col gap-1 text-[11.5px]"
            >
              <div class="flex items-center justify-between gap-2">
                <div class="flex items-center gap-1.5 min-w-0">
                  <span
                    class="inline-flex items-center px-1.5 py-[0.5px] rounded text-[10px] fw-560 flex-none"
                    :class="runStatusMeta(r.status).cls"
                  >
                    {{ runStatusMeta(r.status).label }}
                  </span>
                  <span class="text-[10.5px] text-ink-3 flex-none">{{ triggerLabel(r.trigger) }}</span>
                  <span class="text-ink-2 font-mono text-[11px] flex-none">{{ formatTime(r.startedAt) }}</span>
                  <span v-if="r.durationMs" class="text-[10.5px] text-ink-3 font-mono flex-none">
                    {{ formatDuration(r.durationMs) }}
                  </span>
                </div>
                <button
                  v-if="r.conversationId"
                  type="button"
                  class="border-0 bg-transparent p-0 text-[11px] text-ink-2 cursor-pointer flex-none hover:text-ink hover:underline underline-offset-2"
                  @click="emit('open-conversation', r.conversationId)"
                >
                  查看会话
                </button>
              </div>
              <div v-if="r.error" class="text-[11px] text-err break-words">{{ r.error }}</div>
              <div v-else-if="r.summary" class="text-[11px] text-ink-3 line-clamp-2">{{ r.summary }}</div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Create / Edit Modal -->
    <Modal
      :open="editorOpen"
      :title="editingId ? '编辑定时任务' : '新建定时任务'"
      :width="520"
      centered
      :confirm-loading="saving"
      ok-text="保存"
      cancel-text="取消"
      @ok="onSave"
      @cancel="editorOpen = false"
    >
      <div class="flex flex-col gap-3.5 pt-2">
        <div class="flex flex-col gap-1">
          <label class="text-[12px] fw-560 text-ink">任务名称 <span class="text-err">*</span></label>
          <Input v-model:value="formName" placeholder="例如：每日代码变更晨报、依赖安全巡检…" />
        </div>

        <!-- Schedule mode -->
        <div class="flex flex-col gap-2">
          <label class="text-[12px] fw-560 text-ink">触发规则 <span class="text-err">*</span></label>
          <div class="inline-flex items-center gap-[2px] p-[2px] rounded-[8px] bg-hover border border-solid border-line self-start">
            <button
              v-for="opt in [
                { value: 'daily', label: '每天定时' },
                { value: 'interval', label: '固定间隔' },
                { value: 'cron', label: 'Cron 表达式' },
                { value: 'once', label: '一次性' },
              ]"
              :key="opt.value"
              type="button"
              class="h-[24px] px-2.5 border-0 rounded-[6px] text-[11.5px] cursor-pointer transition-colors"
              :class="formMode === opt.value ? 'bg-ink-solid text-ink-inv fw-560' : 'bg-transparent text-ink-2 hover:text-ink'"
              @click="formMode = opt.value as ScheduleMode"
            >
              {{ opt.label }}
            </button>
          </div>

          <div v-if="formMode === 'daily'" class="flex items-center gap-2">
            <span class="text-[12px] text-ink-2">每天</span>
            <Input v-model:value="formDailyTime" class="w-[120px] font-mono" placeholder="09:00" />
            <span class="text-[11px] text-ink-3">24 小时制（HH:MM）</span>
          </div>

          <div v-else-if="formMode === 'interval'" class="flex items-center gap-2">
            <span class="text-[12px] text-ink-2">每隔</span>
            <InputNumber v-model:value="formIntervalNum" :min="1" :max="10080" class="w-[100px]" />
            <Select
              v-model:value="formIntervalUnit"
              class="w-[90px]"
              :options="[
                { value: 'm', label: '分钟' },
                { value: 'h', label: '小时' },
              ]"
            />
          </div>

          <div v-else-if="formMode === 'cron'" class="flex flex-col gap-1.5">
            <Input v-model:value="formCronExpr" class="font-mono" placeholder="分 时 日 月 周，例如 0 9 * * 1-5" />
            <div class="flex items-center flex-wrap gap-1.5">
              <button
                v-for="p in cronPresets"
                :key="p.expr"
                type="button"
                class="h-[22px] px-2 rounded-[6px] border border-solid border-line bg-hover/60 text-[11px] text-ink-2 cursor-pointer hover:border-line-strong hover:text-ink"
                @click="formCronExpr = p.expr"
              >
                {{ p.label }}
              </button>
            </div>
          </div>

          <div v-else class="flex flex-col gap-1">
            <Input v-model:value="formOnceAt" class="font-mono" placeholder="YYYY-MM-DD HH:MM，例如 2026-12-15 09:00" />
            <span class="text-[11px] text-ink-3">到达指定时间执行一次后自动停用</span>
          </div>
        </div>

        <!-- Prompt -->
        <div class="flex flex-col gap-1">
          <label class="text-[12px] fw-560 text-ink">任务指令（Prompt）</label>
          <Input.TextArea
            v-model:value="formPrompt"
            :auto-size="{ minRows: 3, maxRows: 6 }"
            placeholder="告诉 Bot 触发时要做什么（留空则使用 Bot 默认唤醒提示）"
          />
        </div>

        <!-- Policies grid -->
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div class="flex flex-col gap-1">
            <label class="text-[12px] fw-560 text-ink">会话策略</label>
            <Select
              v-model:value="formSessionPolicy"
              size="small"
              :options="[
                { value: 'new_session', label: '每次新建独立会话' },
                { value: 'reuse_session', label: '复用固定会话（保留上下文）' },
              ]"
            />
          </div>

          <div class="flex flex-col gap-1">
            <label class="text-[12px] fw-560 text-ink">后台权限策略</label>
            <Select
              v-model:value="formPermissionPolicy"
              size="small"
              :options="[
                { value: 'inherit', label: '跟随 Bot 权限' },
                { value: 'deny_and_abort', label: '遇需审批权限直接中止' },
              ]"
            />
          </div>

          <div class="sm:col-span-2 text-[11px] text-ink-3 leading-[1.45] px-0.5">
            定时任务受 Bot 自身权限控制：当前为 <span class="text-ink-2 fw-550">{{ currentBotPermSummary }}</span>（可在 Bot「配置」中修改）。
          </div>

          <div class="flex flex-col gap-1">
            <label class="text-[12px] fw-560 text-ink">完成通知</label>
            <Select
              v-model:value="formNotifyPolicy"
              size="small"
              :options="[
                { value: 'on_error', label: '仅失败/超时时通知' },
                { value: 'always', label: '每次完成都通知' },
                { value: 'never', label: '静默执行（不通知）' },
              ]"
            />
          </div>

          <div class="flex flex-col gap-1">
            <label class="text-[12px] fw-560 text-ink">休眠错过策略</label>
            <Select
              v-model:value="formMisfirePolicy"
              size="small"
              :options="[
                { value: 'skip', label: '错过直接跳过，等下次' },
                { value: 'run_once', label: '电脑唤醒后补跑一次' },
              ]"
            />
          </div>
        </div>

        <!-- Advanced disclosure -->
        <details class="xc-disclosure rounded-[10px] border border-solid border-line bg-hover/30 px-3 py-2.5">
          <summary class="text-[12px] text-ink-2">
            <DownOutlined class="xc-disclosure-chevron text-[10px] text-ink-3 flex-none" />
            <span class="fw-560 text-ink">高级设置</span>
            <span class="text-[11px] text-ink-3 ml-1.5">时区 · 超时 · 连续失败熔断</span>
          </summary>
          <div class="pt-2.5 mt-2 border-0 border-t border-solid border-line flex flex-col gap-2.5">
            <div class="flex items-center justify-between gap-3">
              <span class="text-[12px] text-ink-2 flex-none">时区</span>
              <Input
                v-model:value="formTimezone"
                size="small"
                class="w-[220px] font-mono"
                placeholder="留空跟随本地，如 Asia/Shanghai"
              />
            </div>
            <div class="flex items-center justify-between gap-3">
              <span class="text-[12px] text-ink-2 flex-none">单次超时（秒）</span>
              <InputNumber v-model:value="formTimeoutSec" size="small" :min="30" :max="7200" class="w-[120px]" />
            </div>
            <div class="flex items-center justify-between gap-3">
              <span class="text-[12px] text-ink-2 flex-none">连续失败自动暂停（0=关闭）</span>
              <InputNumber v-model:value="formMaxFailures" size="small" :min="0" :max="20" class="w-[120px]" />
            </div>
          </div>
        </details>

        <div class="flex items-center justify-between pt-1">
          <span class="text-[12px] text-ink-2">保存后立即启用调度</span>
          <Switch v-model:checked="formEnabled" size="small" />
        </div>
      </div>
    </Modal>
  </div>
</template>
