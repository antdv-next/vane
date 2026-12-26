<script setup lang="ts">
import { Icon } from "@iconify/vue";
import { Checkbox, Input, Select, Tooltip, message } from "antdv-next";
import { computed, ref, watch } from "vue";
import { api, inApp } from "../api";
import { patchSpaceBoard, refreshSpaceBoard, saveSpaceBoard } from "../store";
import type {
  SpaceBoardAcceptance,
  SpaceBoardDecision,
  SpaceBoardIssue,
  SpaceBoardPatch,
  SpaceBoardTask,
  SpaceMemberLive,
  SpaceSessionBoard,
} from "../types";
import BotAvatar from "./BotAvatar.vue";
import TextBlock from "./TextBlock.vue";

const props = defineProps<{
  spaceId: string;
  sessionId: string;
  board: SpaceSessionBoard | null;
  members: SpaceMemberLive[];
  botAvatarOf: (botId: string) => string;
  onSyncToChat: (summaryPrompt: string) => Promise<boolean>;
}>();

const emit = defineEmits<{
  openChat: [];
}>();

type ViewMode = "structured" | "raw";
const viewMode = ref<ViewMode>("structured");
const busy = ref(false);
const savingRaw = ref(false);
const sendingSync = ref(false);

// Raw Markdown editor state
const rawDraft = ref("");
const rawBaseHash = ref("");
const rawDirty = ref(false);
const rawExternalStale = ref(false);
const rawConflictError = ref(false);

// Batch sync log: records human decisions/verifications/checks made on the board
// so the user can review everything calmly and push one concise update to Leader.
const pendingSyncNotes = ref<string[]>([]);

// Inline editing / quick-add states
const editingGoal = ref(false);
const goalDraft = ref("");

const decisionRemarks = ref<Record<string, string>>({});
const issueRemarks = ref<Record<string, string>>({});
const expandedItems = ref<Set<string>>(new Set());

const addingTask = ref(false);
const newTaskTitle = ref("");
const newTaskOwner = ref("");
const newTaskNote = ref("");

const addingDecision = ref(false);
const newDecisionTitle = ref("");
const newDecisionSummary = ref("");
const newDecisionDetail = ref("");

const addingIssue = ref(false);
const newIssueTitle = ref("");
const newIssueOwner = ref("");
const newIssueDetail = ref("");

const addingAcceptance = ref(false);
const newAcceptanceTitle = ref("");
const newAcceptanceNote = ref("");

// Section scroll targets
const scrollContainerRef = ref<HTMLElement | null>(null);
const decisionsSectionRef = ref<HTMLElement | null>(null);
const issuesSectionRef = ref<HTMLElement | null>(null);
const tasksSectionRef = ref<HTMLElement | null>(null);
const acceptanceSectionRef = ref<HTMLElement | null>(null);

const data = computed(() => props.board?.data ?? null);
const summary = computed(() => props.board?.summary ?? {
  totalTasks: 0,
  doneTasks: 0,
  inProgressTasks: 0,
  blockedTasks: 0,
  pendingDecisions: 0,
  openIssues: 0,
  totalAcceptance: 0,
  doneAcceptance: 0,
  needsHuman: 0,
});

const hasAnyContent = computed(() => {
  const d = data.value;
  if (!d) return false;
  return Boolean(
    d.preamble?.trim() ||
    d.goal?.trim() ||
    d.tasks.length ||
    d.decisions.length ||
    d.issues.length ||
    d.acceptance.length ||
    d.extra?.trim() ||
    (d.sectionNotes && Object.values(d.sectionNotes).some((v) => v.trim())),
  );
});

const sortedDecisions = computed(() => {
  const list = data.value?.decisions ?? [];
  return [...list].sort((a, b) => {
    const rank = (s: string) => (s === "pending" ? 0 : s === "rejected" ? 1 : 2);
    return rank(a.status) - rank(b.status);
  });
});

const sortedIssues = computed(() => {
  const list = data.value?.issues ?? [];
  return [...list].sort((a, b) => {
    const rank = (s: string) => (s === "needs_verify" ? 0 : s === "open" ? 1 : 2);
    return rank(a.status) - rank(b.status);
  });
});

const allClearForCloseout = computed(() => {
  const s = summary.value;
  return (
    s.totalAcceptance > 0 &&
    s.doneAcceptance === s.totalAcceptance &&
    s.pendingDecisions === 0 &&
    s.openIssues === 0 &&
    s.blockedTasks === 0
  );
});

const memberByName = computed(() => {
  const map = new Map<string, SpaceMemberLive>();
  for (const m of props.members) {
    if (m.botName) map.set(m.botName.toLowerCase(), m);
    if (m.instanceName) map.set(m.instanceName.toLowerCase(), m);
    if (m.botId) map.set(m.botId.toLowerCase(), m);
  }
  return map;
});

function matchedMember(owner?: string): SpaceMemberLive | null {
  const key = owner?.trim().toLowerCase();
  if (!key) return null;
  return memberByName.value.get(key) ?? null;
}

const ownerOptions = computed(() => {
  const seen = new Set<string>();
  const opts: { label: string; value: string }[] = [];
  for (const m of props.members) {
    const name = m.instanceName || m.botName;
    if (!name || seen.has(name)) continue;
    seen.add(name);
    opts.push({ label: name, value: name });
  }
  if (!seen.has("你")) {
    opts.push({ label: "你", value: "你" });
  }
  return opts;
});

const taskStatusOptions = [
  { value: "todo", label: "待开始" },
  { value: "in_progress", label: "进行中" },
  { value: "blocked", label: "阻塞" },
  { value: "review", label: "待复核" },
  { value: "done", label: "已完成" },
];

watch(
  () => `${props.spaceId}/${props.sessionId}`,
  () => {
    pendingSyncNotes.value = [];
    editingGoal.value = false;
    rawDirty.value = false;
    rawExternalStale.value = false;
    rawConflictError.value = false;
    rawDraft.value = props.board?.markdown ?? "";
    rawBaseHash.value = props.board?.hash ?? "";
    decisionRemarks.value = {};
    issueRemarks.value = {};
    expandedItems.value = new Set();
    addingTask.value = false;
    addingDecision.value = false;
    addingIssue.value = false;
    addingAcceptance.value = false;
    if (props.spaceId && props.sessionId && !props.board) {
      void refreshSpaceBoard(props.spaceId, props.sessionId).catch(() => {});
    }
  },
  { immediate: true },
);

watch(
  () => [props.board?.markdown, props.board?.hash] as const,
  ([nextMd, nextHash]) => {
    if (nextMd === undefined) return;
    if (!rawDirty.value) {
      rawDraft.value = nextMd;
      rawBaseHash.value = nextHash ?? "";
      rawExternalStale.value = false;
      rawConflictError.value = false;
    } else if (nextHash && rawBaseHash.value && nextHash !== rawBaseHash.value) {
      rawExternalStale.value = true;
    } else if (nextMd !== rawDraft.value) {
      rawExternalStale.value = true;
    }
  },
);

function toggleExpanded(key: string) {
  const next = new Set(expandedItems.value);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  expandedItems.value = next;
}

function recordSyncNote(note: string) {
  const clean = note.trim();
  if (!clean) return;
  pendingSyncNotes.value = [...pendingSyncNotes.value, clean];
}

async function applyPatch(patch: SpaceBoardPatch, syncNote?: string): Promise<boolean> {
  if (!props.spaceId || !props.sessionId) return false;
  busy.value = true;
  try {
    await patchSpaceBoard(props.spaceId, props.sessionId, patch);
    if (syncNote) recordSyncNote(syncNote);
    return true;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
    return false;
  } finally {
    busy.value = false;
  }
}

async function onRefresh() {
  if (!props.spaceId || !props.sessionId) return;
  busy.value = true;
  try {
    const b = await refreshSpaceBoard(props.spaceId, props.sessionId);
    if (!rawDirty.value) {
      rawDraft.value = b.markdown;
      rawBaseHash.value = b.hash;
      rawExternalStale.value = false;
      rawConflictError.value = false;
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busy.value = false;
  }
}

async function onRevealBoardFile() {
  const p = props.board?.path;
  if (!p) return;
  if (inApp) {
    try {
      await api.reveal(p);
    } catch (e) {
      message.error(e instanceof Error ? e.message : String(e));
    }
    return;
  }
  try {
    await navigator.clipboard.writeText(p);
    message.success("已复制 BOARD.md 路径");
  } catch {
    message.info(p);
  }
}

function startEditGoal() {
  goalDraft.value = data.value?.goal ?? "";
  editingGoal.value = true;
}

async function saveGoal() {
  const next = goalDraft.value.trim();
  if (next === (data.value?.goal ?? "").trim()) {
    editingGoal.value = false;
    return;
  }
  if (await applyPatch({ goal: next }, next ? `更新会话目标与范围` : undefined)) {
    editingGoal.value = false;
  }
}

async function onUpdateTaskStatus(task: SpaceBoardTask, status: string) {
  if (status === task.status) return;
  const label = taskStatusOptions.find((o) => o.value === status)?.label ?? status;
  await applyPatch(
    { tasks: [{ id: task.id, status }] },
    `任务 ${task.id}（${task.title}）状态调整为「${label}」`,
  );
}

async function onRemoveTask(task: SpaceBoardTask) {
  await applyPatch({ tasks: [{ id: task.id, remove: true }] }, `移除任务 ${task.id}（${task.title}）`);
}

async function onAddTask() {
  const title = newTaskTitle.value.trim();
  if (!title) return;
  const owner = newTaskOwner.value.trim();
  const note = newTaskNote.value.trim();
  const ok = await applyPatch(
    { tasks: [{ title, owner: owner || undefined, status: "todo", note: note || undefined }] },
    `新增任务「${title}」${owner ? `（负责人：${owner}）` : ""}`,
  );
  if (ok) {
    addingTask.value = false;
    newTaskTitle.value = "";
    newTaskOwner.value = "";
    newTaskNote.value = "";
  }
}

async function onResolveDecision(d: SpaceBoardDecision, status: "approved" | "rejected" | "pending") {
  const remark = (decisionRemarks.value[d.id] ?? "").trim();
  const resolution =
    status === "pending"
      ? ""
      : remark || (status === "approved" ? "已批准" : "已驳回");
  const ok = await applyPatch(
    { decisions: [{ id: d.id, status, resolution }] },
    status === "pending"
      ? `重开审批项 ${d.id}（${d.title}）`
      : `${status === "approved" ? "批准" : "驳回"} ${d.id}（${d.title}）${remark ? `：${remark}` : ""}`,
  );
  if (ok && status !== "pending") {
    const next = { ...decisionRemarks.value };
    delete next[d.id];
    decisionRemarks.value = next;
  }
}

async function onRemoveDecision(d: SpaceBoardDecision) {
  await applyPatch({ decisions: [{ id: d.id, remove: true }] });
}

async function onAddDecision() {
  const title = newDecisionTitle.value.trim();
  if (!title) return;
  const summaryText = newDecisionSummary.value.trim();
  const detailText = newDecisionDetail.value.trim();
  const ok = await applyPatch(
    {
      decisions: [
        {
          title,
          status: "pending",
          summary: summaryText || undefined,
          detail: detailText || undefined,
        },
      ],
    },
    `新增待审批事项「${title}」`,
  );
  if (ok) {
    addingDecision.value = false;
    newDecisionTitle.value = "";
    newDecisionSummary.value = "";
    newDecisionDetail.value = "";
  }
}

async function onUpdateIssue(iss: SpaceBoardIssue, status: "open" | "needs_verify" | "verified") {
  const remark = (issueRemarks.value[iss.id] ?? "").trim();
  const verification =
    status === "verified"
      ? remark || "已复核通过"
      : remark || (status === "open" ? "需重新处理" : "");
  const ok = await applyPatch(
    { issues: [{ id: iss.id, status, verification }] },
    status === "verified"
      ? `复核通过 ${iss.id}（${iss.title}）${remark ? `：${remark}` : ""}`
      : status === "open"
        ? `打回问题 ${iss.id}（${iss.title}）重查${remark ? `：${remark}` : ""}`
        : `标记 ${iss.id}（${iss.title}）为待复核`,
  );
  if (ok && (status === "verified" || status === "open")) {
    const next = { ...issueRemarks.value };
    delete next[iss.id];
    issueRemarks.value = next;
  }
}

async function onRemoveIssue(iss: SpaceBoardIssue) {
  await applyPatch({ issues: [{ id: iss.id, remove: true }] });
}

async function onAddIssue() {
  const title = newIssueTitle.value.trim();
  if (!title) return;
  const owner = newIssueOwner.value.trim();
  const detail = newIssueDetail.value.trim();
  const ok = await applyPatch(
    {
      issues: [
        {
          title,
          owner: owner || undefined,
          status: "needs_verify",
          detail: detail || undefined,
        },
      ],
    },
    `登记待复核问题「${title}」`,
  );
  if (ok) {
    addingIssue.value = false;
    newIssueTitle.value = "";
    newIssueOwner.value = "";
    newIssueDetail.value = "";
  }
}

async function onToggleAcceptance(a: SpaceBoardAcceptance, checked: boolean) {
  await applyPatch(
    { acceptance: [{ id: a.id, checked }] },
    `${checked ? "验收通过" : "取消验收"} ${a.id}（${a.title}）`,
  );
}

async function onRemoveAcceptance(a: SpaceBoardAcceptance) {
  await applyPatch({ acceptance: [{ id: a.id, remove: true }] });
}

async function onAddAcceptance() {
  const title = newAcceptanceTitle.value.trim();
  if (!title) return;
  const note = newAcceptanceNote.value.trim();
  const ok = await applyPatch(
    { acceptance: [{ title, checked: false, note: note || undefined }] },
    `新增验收项「${title}」`,
  );
  if (ok) {
    addingAcceptance.value = false;
    newAcceptanceTitle.value = "";
    newAcceptanceNote.value = "";
  }
}

async function onSaveRawMarkdown(force = false) {
  if (!props.spaceId || !props.sessionId) return;
  savingRaw.value = true;
  try {
    const saved = await saveSpaceBoard(
      props.spaceId,
      props.sessionId,
      rawDraft.value,
      force ? "" : rawBaseHash.value,
    );
    rawBaseHash.value = saved.hash;
    rawDirty.value = false;
    rawExternalStale.value = false;
    rawConflictError.value = false;
    recordSyncNote("手动更新了会话任务板 BOARD.md");
    message.success(force ? "已强制覆盖保存 BOARD.md" : "已保存 BOARD.md");
  } catch (e) {
    const errMsg = e instanceof Error ? e.message : String(e);
    if (errMsg.includes("版本冲突")) {
      rawExternalStale.value = true;
      rawConflictError.value = true;
      void refreshSpaceBoard(props.spaceId, props.sessionId).catch(() => {});
    }
    message.error(errMsg);
  } finally {
    savingRaw.value = false;
  }
}

function onResetRawDraft() {
  rawDraft.value = props.board?.markdown ?? "";
  rawBaseHash.value = props.board?.hash ?? "";
  rawDirty.value = false;
  rawExternalStale.value = false;
  rawConflictError.value = false;
}

function onRawKeydown(e: KeyboardEvent) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
    e.preventDefault();
    void onSaveRawMarkdown(false);
  }
}

async function onSendSyncToChat() {
  if (pendingSyncNotes.value.length === 0 || sendingSync.value) return;
  const snapshot = [...pendingSyncNotes.value];
  const lines = [
    "已在会话任务板（BOARD.md）完成以下更新与批复：",
    ...snapshot.map((n) => `- ${n}`),
    "",
    "请以最新的 BOARD.md 为准继续推进并及时同步任务板状态。",
  ];
  sendingSync.value = true;
  try {
    const ok = await props.onSyncToChat(lines.join("\n"));
    if (ok) {
      // Remove only the sent snapshot so any edits added while awaiting stay preserved.
      pendingSyncNotes.value = pendingSyncNotes.value.slice(snapshot.length);
    }
  } finally {
    sendingSync.value = false;
  }
}

function scrollToSection(section: "decisions" | "issues" | "tasks" | "acceptance") {
  viewMode.value = "structured";
  const el =
    section === "decisions"
      ? decisionsSectionRef.value
      : section === "issues"
        ? issuesSectionRef.value
        : section === "tasks"
          ? tasksSectionRef.value
          : acceptanceSectionRef.value;
  el?.scrollIntoView({ behavior: "smooth", block: "start" });
}

function taskStatusTone(status: string): string {
  switch (status) {
    case "done":
      return "text-ok bg-ok-soft border-ok/30";
    case "in_progress":
      return "text-mention-text bg-mention-bg border-mention-text/25";
    case "blocked":
      return "text-err bg-err-soft border-err/30";
    case "review":
      return "text-warn bg-warn-soft border-warn/30";
    default:
      return "text-ink-3 bg-hover border-line";
  }
}

function taskStatusDot(status: string): string {
  switch (status) {
    case "done":
      return "bg-ok";
    case "in_progress":
      return "bg-mention-text";
    case "blocked":
      return "bg-err";
    case "review":
      return "bg-warn";
    default:
      return "bg-ink-3/50";
  }
}

function visibleSectionNote(kind: "tasks" | "decisions" | "issues" | "acceptance"): string {
  const raw = data.value?.sectionNotes?.[kind]?.trim() ?? "";
  if (!raw) return "";
  const visible = raw.replace(/<!--[\s\S]*?-->/g, "").trim();
  return visible;
}

function formatUpdatedAt(ts?: number): string {
  if (!ts) return "";
  const d = new Date(ts);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}
</script>

<template>
  <section class="flex flex-col h-full min-h-0 min-w-0 bg-bg/35">
    <!-- Board Top Header -->
    <div class="flex-none flex items-center justify-between gap-2 px-3.5 py-2 border-0 border-b border-solid border-line bg-sidebar/50">
      <div class="flex items-center gap-2 min-w-0">
        <span class="w-6 h-6 rounded-[7px] bg-surface-strong border border-solid border-line inline-grid place-items-center text-ink flex-none">
          <Icon icon="lucide:clipboard-list" :width="13.5" :height="13.5" />
        </span>
        <div class="flex items-center gap-1.5 min-w-0">
          <span class="text-[13px] fw-600 text-ink truncate">会话任务板</span>
          <Tooltip
            :title="board?.path ? `${board.path}${inApp ? '（点击在文件夹中显示）' : '（点击复制路径）'}` : 'BOARD.md'"
            :mouse-enter-delay="0.35"
          >
            <button
              type="button"
              class="inline-flex items-center gap-1 h-[20px] px-1.5 rounded-[5px] border border-solid border-line bg-surface-2 text-[10.5px] font-mono text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink-2 flex-none"
              @click="onRevealBoardFile"
            >
              <span>BOARD.md</span>
              <Icon icon="lucide:external-link" :width="10" :height="10" />
            </button>
          </Tooltip>
          <span v-if="board?.updatedAt" class="hidden sm:inline text-[10.5px] text-ink-3 font-mono flex-none">
            {{ formatUpdatedAt(board.updatedAt) }}
          </span>
        </div>
      </div>

      <div class="flex items-center gap-1.5 flex-none">
        <!-- Structured / Raw Markdown switcher -->
        <div class="inline-flex items-center p-[2px] rounded-[8px] bg-surface-2 border border-solid border-line">
          <button
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 text-[11.5px] fw-540 cursor-pointer transition-all"
            :class="viewMode === 'structured' ? 'bg-surface-strong text-ink shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
            @click="viewMode = 'structured'"
          >
            <Icon icon="lucide:clipboard-list" :width="11.5" :height="11.5" />
            <span>任务板</span>
          </button>
          <button
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 text-[11.5px] fw-540 cursor-pointer transition-all"
            :class="viewMode === 'raw' ? 'bg-surface-strong text-ink shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
            @click="viewMode = 'raw'"
          >
            <Icon icon="lucide:code-2" :width="11.5" :height="11.5" />
            <span>Markdown</span>
            <span v-if="rawDirty" class="w-1.5 h-1.5 rounded-full bg-warn" />
          </button>
        </div>

        <Tooltip title="从磁盘重新加载 BOARD.md" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="icon-btn text-[13px]"
            :disabled="busy"
            aria-label="刷新任务板"
            @click="onRefresh"
          >
            <Icon icon="lucide:refresh-cw" :width="13" :height="13" :class="{ 'animate-spin': busy }" />
          </button>
        </Tooltip>
      </div>
    </div>

    <!-- 4-Pillar Status Anchor Strip -->
    <div class="flex-none flex items-center gap-1.5 px-3.5 py-2 border-0 border-b border-solid border-line bg-surface-2/60 overflow-x-auto">
      <button
        type="button"
        class="inline-flex items-center gap-1.5 h-[24px] px-2 rounded-[7px] border border-solid text-[11.5px] fw-540 cursor-pointer whitespace-nowrap transition-colors"
        :class="
          summary.pendingDecisions > 0
            ? 'border-warn/40 bg-warn-soft text-warn hover:opacity-90'
            : 'border-line bg-surface text-ink-2 hover:bg-hover'
        "
        @click="scrollToSection('decisions')"
      >
        <Icon icon="lucide:shield-check" :width="12" :height="12" />
        <span>待审批</span>
        <span class="font-mono fw-600">{{ summary.pendingDecisions }}</span>
      </button>

      <button
        type="button"
        class="inline-flex items-center gap-1.5 h-[24px] px-2 rounded-[7px] border border-solid text-[11.5px] fw-540 cursor-pointer whitespace-nowrap transition-colors"
        :class="
          summary.openIssues > 0
            ? 'border-err/35 bg-err-soft text-err hover:opacity-90'
            : 'border-line bg-surface text-ink-2 hover:bg-hover'
        "
        @click="scrollToSection('issues')"
      >
        <Icon icon="lucide:alert-triangle" :width="12" :height="12" />
        <span>待复核</span>
        <span class="font-mono fw-600">{{ summary.openIssues }}</span>
      </button>

      <button
        type="button"
        class="inline-flex items-center gap-1.5 h-[24px] px-2 rounded-[7px] border border-solid text-[11.5px] fw-540 cursor-pointer whitespace-nowrap transition-colors"
        :class="
          summary.blockedTasks > 0
            ? 'border-err/35 bg-err-soft text-err hover:opacity-90'
            : 'border-line bg-surface text-ink-2 hover:bg-hover'
        "
        @click="scrollToSection('tasks')"
      >
        <Icon icon="lucide:list-checks" :width="12" :height="12" />
        <span>任务</span>
        <span class="font-mono fw-600">{{ summary.doneTasks }}/{{ summary.totalTasks }}</span>
        <span v-if="summary.blockedTasks > 0" class="text-[10.5px] px-1 rounded-[4px] bg-err/15">阻塞 {{ summary.blockedTasks }}</span>
      </button>

      <button
        type="button"
        class="inline-flex items-center gap-1.5 h-[24px] px-2 rounded-[7px] border border-solid text-[11.5px] fw-540 cursor-pointer whitespace-nowrap transition-colors"
        :class="
          summary.totalAcceptance > 0 && summary.doneAcceptance === summary.totalAcceptance
            ? 'border-ok/35 bg-ok-soft text-ok hover:opacity-90'
            : 'border-line bg-surface text-ink-2 hover:bg-hover'
        "
        @click="scrollToSection('acceptance')"
      >
        <Icon icon="lucide:check-circle-2" :width="12" :height="12" />
        <span>验收</span>
        <span class="font-mono fw-600">{{ summary.doneAcceptance }}/{{ summary.totalAcceptance }}</span>
      </button>
    </div>

    <!-- Batch Human Review / Sync Bar -->
    <div
      v-if="pendingSyncNotes.length > 0"
      class="flex-none flex items-center justify-between gap-2 px-3.5 py-2 border-0 border-b border-solid border-warn/30 bg-warn-soft/65"
    >
      <div class="flex items-center gap-2 min-w-0">
        <span class="w-2 h-2 rounded-full bg-warn flex-none" />
        <span class="text-[12px] text-ink truncate">
          已记录 <strong class="font-mono">{{ pendingSyncNotes.length }}</strong> 项批复/修改并写入 BOARD.md
        </span>
      </div>
      <div class="flex items-center gap-1.5 flex-none">
        <button
          type="button"
          class="h-[24px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink-2 text-[11.5px] cursor-pointer hover:bg-hover hover:text-ink"
          @click="pendingSyncNotes = []"
        >
          清空
        </button>
        <button
          type="button"
          class="inline-flex items-center gap-1 h-[24px] px-2.5 rounded-[6px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer transition-opacity hover:opacity-88 disabled:opacity-50 disabled:cursor-not-allowed"
          :disabled="sendingSync"
          @click="onSendSyncToChat"
        >
          <Icon icon="lucide:send" :width="11" :height="11" />
          <span>{{ sendingSync ? "发送中…" : "发送批复给团队继续" }}</span>
        </button>
      </div>
    </div>

    <!-- Raw Markdown Editor View -->
    <div v-if="viewMode === 'raw'" class="flex-1 min-h-0 flex flex-col p-3 gap-2">
      <div
        v-if="rawExternalStale || rawConflictError"
        class="flex-none flex items-center justify-between gap-2 px-3 py-1.5 rounded-[8px] border border-solid border-warn/35 bg-warn-soft text-[12px] text-warn flex-wrap"
      >
        <span>
          {{
            rawConflictError
              ? "保存受阻：磁盘上的 BOARD.md 已被团队更新，直接保存会覆盖最新改动。"
              : "团队已更新磁盘上的 BOARD.md，当前编辑器存在未保存修改。"
          }}
        </span>
        <div class="flex items-center gap-1.5 flex-none">
          <button
            type="button"
            class="h-[22px] px-2 rounded-[6px] border border-solid border-warn/40 bg-surface text-warn text-[11px] fw-540 cursor-pointer hover:opacity-85"
            @click="onResetRawDraft"
          >
            加载最新
          </button>
          <button
            type="button"
            class="h-[22px] px-2 rounded-[6px] border border-solid border-err/40 bg-err-soft text-err text-[11px] fw-540 cursor-pointer hover:opacity-85"
            :disabled="savingRaw"
            @click="onSaveRawMarkdown(true)"
          >
            仍要覆盖保存
          </button>
        </div>
      </div>
      <textarea
        v-model="rawDraft"
        class="flex-1 min-h-0 w-full resize-none rounded-[12px] border border-solid border-line-strong bg-surface p-3.5 text-[12.5px] leading-[1.65] font-mono text-ink outline-none focus:border-ink/40"
        spellcheck="false"
        placeholder="# 会话任务板"
        @input="rawDirty = rawDraft !== (board?.markdown ?? '')"
        @keydown="onRawKeydown"
      />
      <div class="flex-none flex items-center justify-between gap-2">
        <span class="text-[11px] text-ink-3">
          标准 Markdown 文件，人类与 Agent 共享读写（{{ inApp ? "⌘/Ctrl+S" : "Ctrl+S" }} 保存）
        </span>
        <div class="flex items-center gap-1.5">
          <button
            v-if="rawDirty"
            type="button"
            class="h-[27px] px-2.5 rounded-[8px] border border-solid border-line bg-surface text-ink-2 text-[12px] cursor-pointer hover:bg-hover hover:text-ink"
            @click="onResetRawDraft"
          >
            放弃修改
          </button>
          <button
            type="button"
            class="h-[27px] px-3 rounded-[8px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[12px] fw-560 cursor-pointer transition-opacity hover:opacity-88 disabled:opacity-45 disabled:cursor-not-allowed"
            :disabled="!rawDirty || savingRaw || rawExternalStale"
            @click="onSaveRawMarkdown(false)"
          >
            {{ savingRaw ? "保存中…" : "保存 BOARD.md" }}
          </button>
        </div>
      </div>
    </div>

    <!-- Structured First-Class Workbench View -->
    <div v-else ref="scrollContainerRef" class="flex-1 min-h-0 overflow-y-auto px-3.5 py-3 space-y-3">
      <!-- Closeout Completed Banner -->
      <div
        v-if="allClearForCloseout"
        class="flex items-center gap-2 px-3 py-2.5 rounded-[11px] border border-solid border-ok/35 bg-ok-soft text-ok text-[12.5px] fw-540"
      >
        <Icon icon="lucide:check-circle-2" :width="15" :height="15" class="flex-none" />
        <span>所有待审批、待复核问题与验收收尾清单已全部完成，本会话可以收尾。</span>
      </div>

      <!-- Optional Preamble Note (preserved between # Title and first ## section) -->
      <div v-if="data?.preamble" class="rounded-[12px] border border-solid border-line bg-surface p-3 shadow-card text-[12.5px] text-ink">
        <TextBlock :content="data.preamble" :streaming="false" />
      </div>

      <!-- 1. Goal & Scope -->
      <div class="rounded-[12px] border border-solid border-line bg-surface p-3 shadow-card">
        <div class="flex items-center justify-between gap-2 mb-2">
          <div class="flex items-center gap-1.5 text-[12.5px] fw-600 text-ink">
            <Icon icon="lucide:sparkles" :width="13.5" :height="13.5" class="text-ink-2" />
            <span>目标与范围</span>
          </div>
          <button
            v-if="!editingGoal"
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            @click="startEditGoal"
          >
            <Icon icon="lucide:edit-3" :width="11.5" :height="11.5" />
            <span>编辑</span>
          </button>
        </div>

        <div v-if="editingGoal" class="space-y-2">
          <textarea
            v-model="goalDraft"
            rows="3"
            class="w-full rounded-[8px] border border-solid border-line-strong bg-surface-strong p-2.5 text-[12.5px] leading-[1.6] text-ink outline-none focus:border-ink/40 resize-y"
            placeholder="写清本会话的核心目标、边界条件与预期交付物…"
            @keydown.meta.enter="saveGoal"
            @keydown.ctrl.enter="saveGoal"
          />
          <div class="flex justify-end gap-1.5">
            <button
              type="button"
              class="h-[25px] px-2.5 rounded-[7px] border border-solid border-line bg-surface-strong text-ink-2 text-[11.5px] cursor-pointer hover:bg-hover"
              @click="editingGoal = false"
            >
              取消
            </button>
            <button
              type="button"
              class="h-[25px] px-2.5 rounded-[7px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer hover:opacity-88"
              @click="saveGoal"
            >
              保存目标
            </button>
          </div>
        </div>
        <div v-else-if="data?.goal" class="text-[12.5px] text-ink leading-[1.6]">
          <TextBlock :content="data.goal" :streaming="false" />
        </div>
        <div v-else class="text-[12px] text-ink-3 leading-[1.6]">
          {{
            hasAnyContent
              ? "尚未填写本会话目标，点击右上角「编辑」补充。"
              : "在右侧群聊下达需求后，超管会自动将任务拆解、审批项、待复核问题与验收清单沉淀到这里；你也可以直接在此编辑 BOARD.md。"
          }}
        </div>
      </div>

      <!-- 2. Decisions & Approvals (High Priority for Human Attention) -->
      <div
        ref="decisionsSectionRef"
        class="rounded-[12px] border border-solid bg-surface p-3 shadow-card"
        :class="summary.pendingDecisions > 0 ? 'border-warn/40' : 'border-line'"
      >
        <div class="flex items-center justify-between gap-2 mb-2">
          <div class="flex items-center gap-1.5 text-[12.5px] fw-600 text-ink">
            <Icon icon="lucide:shield-check" :width="14" :height="14" :class="summary.pendingDecisions > 0 ? 'text-warn' : 'text-ink-2'" />
            <span>待审批与拍板</span>
            <span
              v-if="summary.pendingDecisions > 0"
              class="px-1.5 h-[18px] inline-flex items-center rounded-[5px] bg-warn-soft text-warn text-[11px] font-mono fw-600"
            >
              {{ summary.pendingDecisions }} 待处理
            </span>
          </div>
          <button
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            @click="addingDecision = !addingDecision"
          >
            <Icon icon="lucide:plus" :width="12" :height="12" />
            <span>新增</span>
          </button>
        </div>

        <!-- Add Decision Inline Form -->
        <div v-if="addingDecision" class="mb-2.5 p-2.5 rounded-[9px] border border-solid border-line bg-surface-2 space-y-2">
          <Input v-model:value="newDecisionTitle" size="small" placeholder="审批/拍板事项标题" @press-enter="onAddDecision" />
          <Input v-model:value="newDecisionSummary" size="small" placeholder="一句话选项或推荐方案（可选）" />
          <textarea
            v-model="newDecisionDetail"
            rows="2"
            class="w-full rounded-[6px] border border-solid border-line bg-surface px-2 py-1.5 text-[12px] text-ink outline-none resize-y"
            placeholder="背景、选项利弊详情（可选，支持 Markdown）"
          />
          <div class="flex justify-end gap-1.5">
            <button type="button" class="h-[24px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink-2 text-[11.5px] cursor-pointer" @click="addingDecision = false">取消</button>
            <button type="button" class="h-[24px] px-2.5 rounded-[6px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer" :disabled="!newDecisionTitle.trim()" @click="onAddDecision">添加</button>
          </div>
        </div>

        <div
          v-if="visibleSectionNote('decisions')"
          class="mb-2 px-2.5 py-1.5 rounded-[8px] border border-solid border-line bg-surface-2/50 text-[12px] text-ink-2"
        >
          <TextBlock :content="visibleSectionNote('decisions')" :streaming="false" />
        </div>

        <div v-if="sortedDecisions.length === 0 && !visibleSectionNote('decisions')" class="text-[12px] text-ink-3 py-1">
          暂无需要人工拍板或审批的事项。
        </div>

        <div v-else-if="sortedDecisions.length > 0" class="space-y-2">
          <div
            v-for="d in sortedDecisions"
            :key="d.id"
            class="group/card rounded-[10px] border border-solid p-2.5 transition-colors"
            :class="
              d.status === 'pending'
                ? 'border-warn/35 bg-warn-soft/28'
                : 'border-line bg-surface-2/60'
            "
          >
            <div class="flex items-start justify-between gap-2">
              <div class="flex items-start gap-2 min-w-0 flex-1">
                <span class="font-mono text-[11px] fw-600 px-1.5 h-[19px] inline-flex items-center rounded-[5px] bg-surface-strong border border-solid border-line text-ink-2 flex-none mt-[1px]">
                  {{ d.id }}
                </span>
                <div class="min-w-0 flex-1">
                  <div class="flex items-center gap-1.5 flex-wrap">
                    <span class="text-[12.5px] fw-580 text-ink">{{ d.title }}</span>
                    <span
                      class="text-[10.5px] px-1.5 h-[18px] inline-flex items-center rounded-[5px] border border-solid fw-540"
                      :class="
                        d.status === 'pending'
                          ? 'border-warn/35 bg-warn-soft text-warn'
                          : d.status === 'approved'
                            ? 'border-ok/35 bg-ok-soft text-ok'
                            : 'border-err/35 bg-err-soft text-err'
                      "
                    >
                      {{ d.status === "pending" ? "待审批" : d.status === "approved" ? "已批准" : "已驳回" }}
                    </span>
                  </div>
                  <div v-if="d.summary" class="text-[12px] text-ink-2 mt-1 leading-[1.5]">
                    {{ d.summary }}
                  </div>
                  <div v-if="d.detail" class="mt-1.5 pt-1.5 border-0 border-t border-solid border-line/70 text-[12px] text-ink-2">
                    <TextBlock :content="d.detail" :streaming="false" />
                  </div>
                  <div v-if="d.resolution && d.status !== 'pending'" class="mt-1.5 text-[11.5px] text-ink-2 bg-surface px-2 py-1 rounded-[6px] border border-solid border-line">
                    <span class="text-ink-3">批复结论：</span>{{ d.resolution }}
                  </div>
                </div>
              </div>
              <button
                type="button"
                class="opacity-0 group-hover/card:opacity-100 icon-btn text-[12px] text-ink-3 hover:text-err flex-none"
                title="删除"
                @click="onRemoveDecision(d)"
              >
                <Icon icon="lucide:trash-2" :width="12.5" :height="12.5" />
              </button>
            </div>

            <!-- Inline Human Approval Actions -->
            <div v-if="d.status === 'pending'" class="mt-2.5 pt-2 border-0 border-t border-solid border-warn/20 flex items-center gap-1.5 flex-wrap sm:flex-nowrap">
              <input
                v-model="decisionRemarks[d.id]"
                type="text"
                class="flex-1 min-w-[140px] h-[27px] px-2.5 rounded-[7px] border border-solid border-line-strong bg-surface-strong text-[12px] text-ink outline-none focus:border-ink/40"
                placeholder="批复意见或微调要求（可选）"
                @keydown.enter="onResolveDecision(d, 'approved')"
              />
              <button
                type="button"
                class="inline-flex items-center gap-1 h-[27px] px-2.5 rounded-[7px] border border-solid border-line-strong bg-surface-strong text-ink-2 text-[11.5px] fw-540 cursor-pointer hover:text-err hover:border-err/40 hover:bg-err-soft flex-none"
                @click="onResolveDecision(d, 'rejected')"
              >
                <Icon icon="lucide:x" :width="12" :height="12" />
                <span>驳回</span>
              </button>
              <button
                type="button"
                class="inline-flex items-center gap-1 h-[27px] px-2.5 rounded-[7px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer hover:opacity-88 flex-none"
                @click="onResolveDecision(d, 'approved')"
              >
                <Icon icon="lucide:check" :width="12" :height="12" />
                <span>批准</span>
              </button>
            </div>
            <div v-else class="mt-1.5 flex justify-end">
              <button
                type="button"
                class="h-[21px] px-2 rounded-[5px] border-0 bg-transparent text-[11px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
                @click="onResolveDecision(d, 'pending')"
              >
                重新打开审批
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- 3. Issues & Re-Verification -->
      <div
        ref="issuesSectionRef"
        class="rounded-[12px] border border-solid bg-surface p-3 shadow-card"
        :class="summary.openIssues > 0 ? 'border-err/30' : 'border-line'"
      >
        <div class="flex items-center justify-between gap-2 mb-2">
          <div class="flex items-center gap-1.5 text-[12.5px] fw-600 text-ink">
            <Icon icon="lucide:alert-triangle" :width="13.5" :height="13.5" :class="summary.openIssues > 0 ? 'text-err' : 'text-ink-2'" />
            <span>问题与待复核</span>
            <span
              v-if="summary.openIssues > 0"
              class="px-1.5 h-[18px] inline-flex items-center rounded-[5px] bg-err-soft text-err text-[11px] font-mono fw-600"
            >
              {{ summary.openIssues }} 未闭环
            </span>
          </div>
          <button
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            @click="addingIssue = !addingIssue"
          >
            <Icon icon="lucide:plus" :width="12" :height="12" />
            <span>登记</span>
          </button>
        </div>

        <div v-if="addingIssue" class="mb-2.5 p-2.5 rounded-[9px] border border-solid border-line bg-surface-2 space-y-2">
          <div class="flex gap-2">
            <Input v-model:value="newIssueTitle" size="small" class="flex-1" placeholder="遇到的问题或待复核点" @press-enter="onAddIssue" />
            <Select
              v-model:value="newIssueOwner"
              size="small"
              class="w-[120px]"
              placeholder="负责人"
              allow-clear
              :options="ownerOptions"
            />
          </div>
          <textarea
            v-model="newIssueDetail"
            rows="2"
            class="w-full rounded-[6px] border border-solid border-line bg-surface px-2 py-1.5 text-[12px] text-ink outline-none resize-y"
            placeholder="影响范围、复现条件或待核验依据（可选）"
          />
          <div class="flex justify-end gap-1.5">
            <button type="button" class="h-[24px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink-2 text-[11.5px] cursor-pointer" @click="addingIssue = false">取消</button>
            <button type="button" class="h-[24px] px-2.5 rounded-[6px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer" :disabled="!newIssueTitle.trim()" @click="onAddIssue">添加</button>
          </div>
        </div>

        <div
          v-if="visibleSectionNote('issues')"
          class="mb-2 px-2.5 py-1.5 rounded-[8px] border border-solid border-line bg-surface-2/50 text-[12px] text-ink-2"
        >
          <TextBlock :content="visibleSectionNote('issues')" :streaming="false" />
        </div>

        <div v-if="sortedIssues.length === 0 && !visibleSectionNote('issues')" class="text-[12px] text-ink-3 py-1">
          暂无未闭环的问题或待复核项。
        </div>

        <div v-else-if="sortedIssues.length > 0" class="space-y-2">
          <div
            v-for="iss in sortedIssues"
            :key="iss.id"
            class="group/card rounded-[10px] border border-solid p-2.5"
            :class="
              iss.status === 'verified'
                ? 'border-line bg-surface-2/50'
                : iss.status === 'needs_verify'
                  ? 'border-warn/35 bg-warn-soft/20'
                  : 'border-err/30 bg-err-soft/20'
            "
          >
            <div class="flex items-start justify-between gap-2">
              <div class="flex items-start gap-2 min-w-0 flex-1">
                <span class="font-mono text-[11px] fw-600 px-1.5 h-[19px] inline-flex items-center rounded-[5px] bg-surface-strong border border-solid border-line text-ink-2 flex-none mt-[1px]">
                  {{ iss.id }}
                </span>
                <div class="min-w-0 flex-1">
                  <div class="flex items-center gap-1.5 flex-wrap">
                    <span class="text-[12.5px] fw-560 text-ink" :class="{ 'line-through opacity-70': iss.status === 'verified' }">
                      {{ iss.title }}
                    </span>
                    <span
                      class="text-[10.5px] px-1.5 h-[18px] inline-flex items-center rounded-[5px] border border-solid fw-540"
                      :class="
                        iss.status === 'verified'
                          ? 'border-ok/35 bg-ok-soft text-ok'
                          : iss.status === 'needs_verify'
                            ? 'border-warn/35 bg-warn-soft text-warn'
                            : 'border-err/35 bg-err-soft text-err'
                      "
                    >
                      {{ iss.status === "verified" ? "已复核" : iss.status === "needs_verify" ? "待复核" : "待处理" }}
                    </span>
                    <span v-if="iss.owner" class="text-[11px] text-ink-3">@{{ iss.owner }}</span>
                  </div>
                  <div v-if="iss.detail" class="mt-1.5 text-[12px] text-ink-2">
                    <TextBlock :content="iss.detail" :streaming="false" />
                  </div>
                  <div v-if="iss.verification" class="mt-1.5 text-[11.5px] text-ink-2 bg-surface px-2 py-1 rounded-[6px] border border-solid border-line">
                    <span class="text-ink-3">复核说明：</span>{{ iss.verification }}
                  </div>
                </div>
              </div>
              <button
                type="button"
                class="opacity-0 group-hover/card:opacity-100 icon-btn text-[12px] text-ink-3 hover:text-err flex-none"
                title="删除"
                @click="onRemoveIssue(iss)"
              >
                <Icon icon="lucide:trash-2" :width="12.5" :height="12.5" />
              </button>
            </div>

            <div v-if="iss.status !== 'verified'" class="mt-2 pt-2 border-0 border-t border-solid border-line/60 flex items-center gap-1.5 flex-wrap sm:flex-nowrap">
              <input
                v-model="issueRemarks[iss.id]"
                type="text"
                class="flex-1 min-w-[140px] h-[26px] px-2.5 rounded-[7px] border border-solid border-line-strong bg-surface-strong text-[12px] text-ink outline-none focus:border-ink/40"
                placeholder="复核结果或打回意见（可选）"
                @keydown.enter="onUpdateIssue(iss, 'verified')"
              />
              <button
                v-if="iss.status === 'needs_verify'"
                type="button"
                class="h-[26px] px-2 rounded-[7px] border border-solid border-line-strong bg-surface-strong text-ink-2 text-[11.5px] cursor-pointer hover:text-err hover:bg-err-soft flex-none"
                @click="onUpdateIssue(iss, 'open')"
              >
                打回重查
              </button>
              <button
                type="button"
                class="inline-flex items-center gap-1 h-[26px] px-2.5 rounded-[7px] border border-solid border-ok/40 bg-ok-soft text-ok text-[11.5px] fw-560 cursor-pointer hover:opacity-88 flex-none"
                @click="onUpdateIssue(iss, 'verified')"
              >
                <Icon icon="lucide:check" :width="12" :height="12" />
                <span>标记已复核</span>
              </button>
            </div>
            <div v-else class="mt-1.5 flex justify-end">
              <button
                type="button"
                class="h-[21px] px-2 rounded-[5px] border-0 bg-transparent text-[11px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
                @click="onUpdateIssue(iss, 'needs_verify')"
              >
                重新打开
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- 4. Tasks & Progress -->
      <div ref="tasksSectionRef" class="rounded-[12px] border border-solid border-line bg-surface p-3 shadow-card">
        <div class="flex items-center justify-between gap-2 mb-2">
          <div class="flex items-center gap-1.5 text-[12.5px] fw-600 text-ink">
            <Icon icon="lucide:list-checks" :width="14" :height="14" class="text-ink-2" />
            <span>任务与进度</span>
            <span v-if="summary.totalTasks > 0" class="text-[11px] font-mono text-ink-3">
              {{ summary.doneTasks }}/{{ summary.totalTasks }}
            </span>
          </div>
          <button
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            @click="addingTask = !addingTask"
          >
            <Icon icon="lucide:plus" :width="12" :height="12" />
            <span>添加任务</span>
          </button>
        </div>

        <div v-if="addingTask" class="mb-2.5 p-2.5 rounded-[9px] border border-solid border-line bg-surface-2 space-y-2">
          <div class="flex gap-2">
            <Input v-model:value="newTaskTitle" size="small" class="flex-1" placeholder="任务标题" @press-enter="onAddTask" />
            <Select
              v-model:value="newTaskOwner"
              size="small"
              class="w-[120px]"
              placeholder="负责人"
              allow-clear
              :options="ownerOptions"
            />
          </div>
          <Input v-model:value="newTaskNote" size="small" placeholder="交付物或补充说明（可选）" @press-enter="onAddTask" />
          <div class="flex justify-end gap-1.5">
            <button type="button" class="h-[24px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink-2 text-[11.5px] cursor-pointer" @click="addingTask = false">取消</button>
            <button type="button" class="h-[24px] px-2.5 rounded-[6px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer" :disabled="!newTaskTitle.trim()" @click="onAddTask">添加</button>
          </div>
        </div>

        <div
          v-if="visibleSectionNote('tasks')"
          class="mb-2 px-2.5 py-1.5 rounded-[8px] border border-solid border-line bg-surface-2/50 text-[12px] text-ink-2"
        >
          <TextBlock :content="visibleSectionNote('tasks')" :streaming="false" />
        </div>

        <div v-if="!data?.tasks.length && !visibleSectionNote('tasks')" class="text-[12px] text-ink-3 py-1">
          暂无任务条目，拆解后将按 T1 / T2… 自动汇总于此。
        </div>

        <div v-else-if="data?.tasks.length" class="space-y-1.5">
          <div
            v-for="t in data.tasks"
            :key="t.id"
            class="group/row rounded-[9px] border border-solid border-line bg-surface-2/55 px-2.5 py-2 transition-colors hover:bg-surface-2"
          >
            <div class="flex items-start gap-2">
              <span class="font-mono text-[11px] fw-600 text-ink-3 mt-[3px] w-[26px] flex-none">{{ t.id }}</span>

              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-1.5 flex-wrap">
                  <span class="w-1.5 h-1.5 rounded-full flex-none" :class="taskStatusDot(t.status)" />
                  <span
                    class="text-[12.5px] fw-540 text-ink"
                    :class="{ 'line-through opacity-65': t.status === 'done' }"
                  >
                    {{ t.title }}
                  </span>
                  <span
                    v-if="t.owner"
                    class="inline-flex items-center gap-1 h-[19px] px-1.5 rounded-[5px] border border-solid border-line bg-surface text-[11px] text-ink-2"
                  >
                    <BotAvatar
                      v-if="matchedMember(t.owner)"
                      :avatar="botAvatarOf(matchedMember(t.owner)!.botId)"
                      :name="t.owner"
                      :size="13"
                      :halo="false"
                    />
                    <span>{{ t.owner }}</span>
                  </span>
                </div>
                <div v-if="t.note" class="text-[11.5px] text-ink-3 mt-0.5 leading-[1.45]">
                  {{ t.note }}
                </div>
                <button
                  v-if="t.detail"
                  type="button"
                  class="mt-1 inline-flex items-center gap-0.5 border-0 bg-transparent p-0 text-[11px] text-ink-3 cursor-pointer hover:text-ink"
                  @click="toggleExpanded(`task:${t.id}`)"
                >
                  <Icon
                    :icon="expandedItems.has(`task:${t.id}`) ? 'lucide:chevron-down' : 'lucide:chevron-right'"
                    :width="12"
                    :height="12"
                  />
                  <span>{{ expandedItems.has(`task:${t.id}`) ? "收起详情" : "查看详情" }}</span>
                </button>
                <div v-if="t.detail && expandedItems.has(`task:${t.id}`)" class="mt-1.5 text-[12px] text-ink-2">
                  <TextBlock :content="t.detail" :streaming="false" />
                </div>
              </div>

              <div class="flex items-center gap-1 flex-none">
                <select
                  :value="t.status"
                  class="h-[22px] px-1.5 rounded-[6px] border border-solid text-[11px] fw-540 cursor-pointer outline-none"
                  :class="taskStatusTone(t.status)"
                  @change="onUpdateTaskStatus(t, ($event.target as HTMLSelectElement).value)"
                >
                  <option v-for="opt in taskStatusOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
                </select>
                <button
                  type="button"
                  class="opacity-0 group-hover/row:opacity-100 icon-btn text-[12px] text-ink-3 hover:text-err"
                  title="删除任务"
                  @click="onRemoveTask(t)"
                >
                  <Icon icon="lucide:trash-2" :width="12" :height="12" />
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- 5. Acceptance & Closeout Checklist -->
      <div ref="acceptanceSectionRef" class="rounded-[12px] border border-solid border-line bg-surface p-3 shadow-card">
        <div class="flex items-center justify-between gap-2 mb-2">
          <div class="flex items-center gap-1.5 text-[12.5px] fw-600 text-ink">
            <Icon icon="lucide:check-circle-2" :width="14" :height="14" class="text-ok" />
            <span>验收与收尾清单</span>
            <span v-if="summary.totalAcceptance > 0" class="text-[11px] font-mono text-ink-3">
              {{ summary.doneAcceptance }}/{{ summary.totalAcceptance }}
            </span>
          </div>
          <button
            type="button"
            class="inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            @click="addingAcceptance = !addingAcceptance"
          >
            <Icon icon="lucide:plus" :width="12" :height="12" />
            <span>添加验收项</span>
          </button>
        </div>

        <!-- Progress bar when acceptance items exist -->
        <div v-if="summary.totalAcceptance > 0" class="h-[4px] w-full rounded-full bg-hover overflow-hidden mb-2.5">
          <div
            class="h-full bg-ok transition-all duration-240"
            :style="{ width: `${Math.round((summary.doneAcceptance / summary.totalAcceptance) * 100)}%` }"
          />
        </div>

        <div v-if="addingAcceptance" class="mb-2.5 p-2.5 rounded-[9px] border border-solid border-line bg-surface-2 space-y-2">
          <Input v-model:value="newAcceptanceTitle" size="small" placeholder="验收项（如：单测通过 / 文档更新 / UI 截图确认）" @press-enter="onAddAcceptance" />
          <Input v-model:value="newAcceptanceNote" size="small" placeholder="交付物路径或验证命令（可选）" @press-enter="onAddAcceptance" />
          <div class="flex justify-end gap-1.5">
            <button type="button" class="h-[24px] px-2 rounded-[6px] border border-solid border-line bg-surface text-ink-2 text-[11.5px] cursor-pointer" @click="addingAcceptance = false">取消</button>
            <button type="button" class="h-[24px] px-2.5 rounded-[6px] border border-solid border-ink-solid bg-ink-solid text-ink-inv text-[11.5px] fw-560 cursor-pointer" :disabled="!newAcceptanceTitle.trim()" @click="onAddAcceptance">添加</button>
          </div>
        </div>

        <div
          v-if="visibleSectionNote('acceptance')"
          class="mb-2 px-2.5 py-1.5 rounded-[8px] border border-solid border-line bg-surface-2/50 text-[12px] text-ink-2"
        >
          <TextBlock :content="visibleSectionNote('acceptance')" :streaming="false" />
        </div>

        <div v-if="!data?.acceptance.length && !visibleSectionNote('acceptance')" class="text-[12px] text-ink-3 py-1">
          暂无验收项，进入收尾阶段时可在此逐项核验签收。
        </div>

        <div v-else-if="data?.acceptance.length" class="space-y-1.5">
          <div
            v-for="a in data.acceptance"
            :key="a.id"
            class="group/acc flex items-start gap-2 rounded-[9px] border border-solid border-line bg-surface-2/50 px-2.5 py-2 hover:bg-surface-2"
          >
            <Checkbox
              :checked="a.checked"
              class="mt-[1px]"
              @change="(e) => onToggleAcceptance(a, Boolean(e.target.checked))"
            />
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-1.5 flex-wrap">
                <span class="font-mono text-[11px] text-ink-3">{{ a.id }}</span>
                <span class="text-[12.5px] text-ink" :class="{ 'line-through opacity-60': a.checked }">
                  {{ a.title }}
                </span>
              </div>
              <div v-if="a.note" class="text-[11.5px] text-ink-3 mt-0.5 font-mono">
                {{ a.note }}
              </div>
              <div v-if="a.detail" class="mt-1 text-[12px] text-ink-2">
                <TextBlock :content="a.detail" :streaming="false" />
              </div>
            </div>
            <button
              type="button"
              class="opacity-0 group-hover/acc:opacity-100 icon-btn text-[12px] text-ink-3 hover:text-err flex-none"
              title="删除验收项"
              @click="onRemoveAcceptance(a)"
            >
              <Icon icon="lucide:trash-2" :width="12" :height="12" />
            </button>
          </div>
        </div>
      </div>

      <!-- Extra custom Markdown sections if user/agent added any -->
      <div v-if="data?.extra" class="rounded-[12px] border border-solid border-line bg-surface p-3 shadow-card">
        <div class="flex items-center justify-between gap-2 mb-2">
          <span class="text-[12px] fw-600 text-ink-2">其他记录</span>
          <button
            type="button"
            class="h-[21px] px-2 rounded-[5px] border-0 bg-transparent text-[11px] text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            @click="viewMode = 'raw'"
          >
            在 Markdown 中编辑
          </button>
        </div>
        <div class="text-[12.5px] text-ink">
          <TextBlock :content="data.extra" :streaming="false" />
        </div>
      </div>
    </div>
  </section>
</template>
