<script setup lang="ts">
import { Icon } from "@iconify/vue";
import { Checkbox, Input, Select, Tooltip, message } from "antdv-next";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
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
const openIssueRemarkIds = ref<Set<string>>(new Set());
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
const panelRootRef = ref<HTMLElement | null>(null);
const scrollContainerRef = ref<HTMLElement | null>(null);
const decisionsSectionRef = ref<HTMLElement | null>(null);
const issuesSectionRef = ref<HTMLElement | null>(null);
const tasksSectionRef = ref<HTMLElement | null>(null);
const acceptanceSectionRef = ref<HTMLElement | null>(null);
const panelWidth = ref(800);
let panelResizeObserver: ResizeObserver | null = null;

const isCompact = computed(() => panelWidth.value < 580);
const isNarrow = computed(() => panelWidth.value < 440);
const isWide = computed(() => panelWidth.value >= 1040);

onMounted(() => {
  if (typeof ResizeObserver !== "undefined" && panelRootRef.value) {
    panelWidth.value = panelRootRef.value.clientWidth || 800;
    panelResizeObserver = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width;
      if (w && w > 0) panelWidth.value = w;
    });
    panelResizeObserver.observe(panelRootRef.value);
  }
});

onBeforeUnmount(() => {
  panelResizeObserver?.disconnect();
  panelResizeObserver = null;
});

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

const pendingDecisionItems = computed(() => (data.value?.decisions ?? []).filter((d) => d.status === "pending"));
const resolvedDecisionItems = computed(() => (data.value?.decisions ?? []).filter((d) => d.status !== "pending"));
const showResolvedDecisions = ref(false);
const activeDecisionId = ref<string | null>(null);
const recentDecisionIds = ref<string[]>([]);
const openRemarkIds = ref<Set<string>>(new Set());
const openDetailIds = ref<Set<string>>(new Set());

// Keep just-resolved items in place so the queue doesn't jump, and collapse older resolved items below.
const queueDecisionItems = computed(() => {
  const recent = new Set(recentDecisionIds.value);
  return (data.value?.decisions ?? []).filter((d) => d.status === "pending" || recent.has(d.id));
});
const archivedDecisionItems = computed(() => {
  const recent = new Set(recentDecisionIds.value);
  return resolvedDecisionItems.value.filter((d) => !recent.has(d.id));
});

watch(
  pendingDecisionItems,
  (list) => {
    if (activeDecisionId.value && list.some((d) => d.id === activeDecisionId.value)) return;
    activeDecisionId.value = list[0]?.id ?? null;
  },
  { immediate: true },
);

const activeIssueItems = computed(() => {
  const list = (data.value?.issues ?? []).filter((i) => i.status !== "verified");
  return [...list].sort((a, b) => (a.status === "needs_verify" ? 0 : 1) - (b.status === "needs_verify" ? 0 : 1));
});
const verifiedIssueItems = computed(() => (data.value?.issues ?? []).filter((i) => i.status === "verified"));
const showResolvedIssues = ref(false);

const taskFilter = ref<"all" | "active" | "done">("all");
const activeTaskItems = computed(() => {
  const list = data.value?.tasks ?? [];
  const rank = (s: string) => {
    switch (s) {
      case "in_progress":
        return 0;
      case "blocked":
        return 1;
      case "review":
        return 2;
      case "todo":
        return 3;
      default:
        return 4;
    }
  };
  return list
    .map((t, idx) => ({ t, idx }))
    .filter(({ t }) => t.status !== "done")
    .sort((a, b) => rank(a.t.status) - rank(b.t.status) || a.idx - b.idx)
    .map(({ t }) => t);
});
const doneTaskItems = computed(() => (data.value?.tasks ?? []).filter((t) => t.status === "done"));
const visibleTaskItems = computed(() => {
  if (taskFilter.value === "active") return activeTaskItems.value;
  if (taskFilter.value === "done") return doneTaskItems.value;
  return [...activeTaskItems.value, ...doneTaskItems.value];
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
  { value: "review", label: "评审中" },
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
    openIssueRemarkIds.value = new Set();
    expandedItems.value = new Set();
    recentDecisionIds.value = [];
    openRemarkIds.value = new Set();
    openDetailIds.value = new Set();
    showResolvedDecisions.value = false;
    showResolvedIssues.value = false;
    taskFilter.value = "all";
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

async function onResolveDecision(d: SpaceBoardDecision, status: "approved" | "rejected" | "pending"): Promise<boolean> {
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
  if (!ok) return false;
  if (status !== "pending") {
    const next = { ...decisionRemarks.value };
    delete next[d.id];
    decisionRemarks.value = next;
    const nextRemarksOpen = new Set(openRemarkIds.value);
    nextRemarksOpen.delete(d.id);
    openRemarkIds.value = nextRemarksOpen;
    if (!recentDecisionIds.value.includes(d.id)) {
      recentDecisionIds.value = [...recentDecisionIds.value, d.id];
    }
  }
  return true;
}

async function onReopenDecision(d: SpaceBoardDecision) {
  const ok = await onResolveDecision(d, "pending");
  if (!ok) return;
  recentDecisionIds.value = recentDecisionIds.value.filter((id) => id !== d.id);
  activeDecisionId.value = d.id;
}

function toggleDecisionRemark(id: string) {
  const next = new Set(openRemarkIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  openRemarkIds.value = next;
}

function toggleDecisionDetail(id: string) {
  const next = new Set(openDetailIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  openDetailIds.value = next;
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
    const nextOpen = new Set(openIssueRemarkIds.value);
    nextOpen.delete(iss.id);
    openIssueRemarkIds.value = nextOpen;
  }
}

function toggleIssueRemark(id: string) {
  const next = new Set(openIssueRemarkIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  openIssueRemarkIds.value = next;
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
      if (pendingSyncNotes.value.length === 0) {
        recentDecisionIds.value = [];
      }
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
  const container = scrollContainerRef.value;
  if (!el || !container) return;
  const top = el.getBoundingClientRect().top - container.getBoundingClientRect().top + container.scrollTop - 10;
  container.scrollTo({ top, behavior: "smooth" });
}

function taskStatusTone(status: string): string {
  switch (status) {
    case "done":
      return "is-done";
    case "in_progress":
      return "is-progress";
    case "blocked":
      return "is-blocked";
    case "review":
      return "is-review";
    default:
      return "is-todo";
  }
}

function taskStatusDot(status: string): string {
  switch (status) {
    case "done":
      return "dot-ok";
    case "in_progress":
      return "dot-progress";
    case "blocked":
      return "dot-err";
    case "review":
      return "dot-warn";
    default:
      return "dot-muted";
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
  <section ref="panelRootRef" class="flex flex-col h-full min-h-0 min-w-0 bg-bg" :class="{ 'is-compact': isCompact, 'is-narrow': isNarrow }">
    <!-- Board Top Header -->
    <div class="flex-none flex items-center justify-between gap-2 px-4 py-2 border-0 border-b border-solid border-line bg-sidebar">
      <div class="flex items-baseline gap-2.5 min-w-0 flex-1">
        <span class="text-[13px] fw-600 text-ink whitespace-nowrap flex-none">任务板</span>
        <Tooltip
          v-if="!isCompact"
          :title="board?.path ? `${board.path}${inApp ? '（点击在文件夹中显示）' : '（点击复制路径）'}` : 'BOARD.md'"
          :mouse-enter-delay="0.35"
        >
          <button type="button" class="board-path-link" @click="onRevealBoardFile">BOARD.md</button>
        </Tooltip>
        <span v-if="!isCompact && board?.updatedAt" class="text-[11px] text-ink-3 font-mono truncate">
          更新于 {{ formatUpdatedAt(board.updatedAt) }}
        </span>
      </div>

      <div class="flex items-center gap-1.5 flex-none">
        <Tooltip v-if="isCompact" :title="inApp ? '在文件夹中显示 BOARD.md' : '复制 BOARD.md 路径'" :mouse-enter-delay="0.35">
          <button type="button" class="icon-btn" aria-label="BOARD.md 文件路径" @click="onRevealBoardFile">
            <Icon icon="lucide:file-code-2" :width="13.5" :height="13.5" />
          </button>
        </Tooltip>
        <div class="board-view-switch inline-flex items-center">
          <button type="button" :class="{ active: viewMode === 'structured' }" @click="viewMode = 'structured'">看板</button>
          <button type="button" :class="{ active: viewMode === 'raw' }" @click="viewMode = 'raw'">
            Markdown
            <span v-if="rawDirty" class="w-1.5 h-1.5 rounded-full bg-warn inline-block ml-1" />
          </button>
        </div>

        <Tooltip title="从磁盘重新加载 BOARD.md" :mouse-enter-delay="0.35">
          <button type="button" class="icon-btn" :disabled="busy" aria-label="刷新任务板" @click="onRefresh">
            <Icon icon="lucide:refresh-cw" :width="13" :height="13" :class="{ 'animate-spin': busy }" />
          </button>
        </Tooltip>
      </div>
    </div>

    <!-- Status Anchor Strip -->
    <div class="board-anchor-strip flex-none flex items-center gap-4 px-4 py-1.5 border-0 border-b border-solid border-line overflow-x-auto text-[11.5px]">
      <button
        type="button"
        class="board-anchor-item"
        title="需要你批准或驳回的方案/决策数量（点击跳转到审批区）"
        @click="scrollToSection('decisions')"
      >
        <span>待审批</span>
        <strong :class="summary.pendingDecisions > 0 ? 'text-warn' : 'text-ink-3'">{{ summary.pendingDecisions }}</strong>
      </button>
      <button
        type="button"
        class="board-anchor-item"
        title="尚未解决的问题总数（包含「待复核」和「待处理」，点击跳转到问题区）"
        @click="scrollToSection('issues')"
      >
        <span>未解决问题</span>
        <strong :class="summary.openIssues > 0 ? 'text-ink' : 'text-ink-3'">{{ summary.openIssues }}</strong>
      </button>
      <button
        type="button"
        class="board-anchor-item"
        title="任务完成进度：已完成 / 总数（点击跳转到任务区）"
        @click="scrollToSection('tasks')"
      >
        <span>任务进度</span>
        <strong class="text-ink">{{ summary.doneTasks }}/{{ summary.totalTasks }}</strong>
      </button>
      <button
        v-if="summary.blockedTasks > 0"
        type="button"
        class="board-anchor-item"
        title="被卡住、因等待前置方案或依赖而暂停的任务数量（点击定位到任务区）"
        @click="scrollToSection('tasks')"
      >
        <span class="text-err">任务受阻</span>
        <strong class="text-err">{{ summary.blockedTasks }}</strong>
      </button>
      <button
        type="button"
        class="board-anchor-item"
        title="验收清单已勾选 / 总项数（点击跳转到验收区）"
        @click="scrollToSection('acceptance')"
      >
        <span>验收</span>
        <strong class="text-ink">{{ summary.doneAcceptance }}/{{ summary.totalAcceptance }}</strong>
      </button>
    </div>

    <!-- Batch Human Review / Sync Bar -->
    <div v-if="pendingSyncNotes.length > 0" class="board-sync-bar flex-none flex items-center justify-between gap-2 px-4 py-2 flex-wrap">
      <div class="text-[12px] text-ink-2">
        已记录 <strong class="font-mono text-ink">{{ pendingSyncNotes.length }}</strong> 项批复/修改并写入 BOARD.md
      </div>
      <div class="flex items-center gap-2 flex-none ml-auto">
        <button type="button" class="board-text-btn" @click="pendingSyncNotes = []; recentDecisionIds = []">清空</button>
        <button type="button" class="board-btn board-btn-primary" :disabled="sendingSync" @click="onSendSyncToChat">
          {{ sendingSync ? "发送中…" : "发送批复给团队继续" }}
        </button>
      </div>
    </div>

    <!-- Raw Markdown Editor View -->
    <div v-if="viewMode === 'raw'" class="flex-1 min-h-0 flex flex-col p-3 gap-2">
      <div v-if="rawExternalStale || rawConflictError" class="board-warn-banner flex-none flex items-center justify-between gap-2 px-3 py-1.5 flex-wrap">
        <span class="text-[12px] text-warn">
          {{
            rawConflictError
              ? "保存受阻：磁盘上的 BOARD.md 已被团队更新，直接保存会覆盖最新改动。"
              : "团队已更新磁盘上的 BOARD.md，当前编辑器存在未保存修改。"
          }}
        </span>
        <div class="flex items-center gap-1.5 flex-none ml-auto">
          <button type="button" class="board-btn board-btn-ghost h-[22px] text-[11px]" @click="onResetRawDraft">加载最新</button>
          <button
            type="button"
            class="board-btn h-[22px] text-[11px] bg-err-soft text-err"
            :disabled="savingRaw"
            @click="onSaveRawMarkdown(true)"
          >
            仍要覆盖保存
          </button>
        </div>
      </div>
      <textarea
        v-model="rawDraft"
        class="flex-1 min-h-0 w-full resize-none rounded-[12px] border border-solid border-line-strong bg-surface p-3.5 text-[12.5px] leading-[1.65] font-mono text-ink outline-none focus:border-ink"
        spellcheck="false"
        placeholder="# 会话任务板"
        @input="rawDirty = rawDraft !== (board?.markdown ?? '')"
        @keydown="onRawKeydown"
      />
      <div class="flex-none flex items-center justify-between gap-2 flex-wrap">
        <span class="text-[11px] text-ink-3">
          标准 Markdown 文件，人类与 Agent 共享读写（{{ inApp ? "⌘/Ctrl+S" : "Ctrl+S" }} 保存）
        </span>
        <div class="flex items-center gap-1.5">
          <button v-if="rawDirty" type="button" class="board-btn board-btn-ghost" @click="onResetRawDraft">放弃修改</button>
          <button
            type="button"
            class="board-btn board-btn-primary"
            :disabled="!rawDirty || savingRaw || rawExternalStale"
            @click="onSaveRawMarkdown(false)"
          >
            {{ savingRaw ? "保存中…" : "保存 BOARD.md" }}
          </button>
        </div>
      </div>
    </div>

    <!-- Structured Workbench View -->
    <div v-else ref="scrollContainerRef" class="board-scroller flex-1 min-h-0 overflow-y-auto overflow-x-hidden px-4 py-4">
      <div class="mx-auto w-full max-w-[1440px]">
        <div v-if="allClearForCloseout" class="board-ok-note mb-3 text-[12px] text-ok">
          所有审批、问题与验收清单均已完成，本会话可以收尾。
        </div>

        <div class="board-sheet">
          <div class="board-grid" :class="{ 'is-wide': isWide, 'has-extra': Boolean(data?.extra) }">
            <!-- Goal & Scope -->
            <div class="board-section board-goal">
              <div class="flex items-center justify-between gap-2 mb-2">
                <div class="board-sec-title">目标与范围</div>
                <button v-if="!editingGoal" type="button" class="board-text-btn" @click="startEditGoal">编辑</button>
              </div>

              <div v-if="editingGoal" class="space-y-2">
                <textarea
                  v-model="goalDraft"
                  rows="3"
                  class="board-textarea"
                  placeholder="写清本会话的核心目标、边界条件与预期交付物…"
                  @keydown.meta.enter="saveGoal"
                  @keydown.ctrl.enter="saveGoal"
                />
                <div class="flex justify-end gap-1.5">
                  <button type="button" class="board-btn board-btn-ghost" @click="editingGoal = false">取消</button>
                  <button type="button" class="board-btn board-btn-primary" @click="saveGoal">保存</button>
                </div>
              </div>
              <div v-else-if="data?.goal" class="board-goal-body text-[12.5px] text-ink-2 leading-[1.7]">
                <TextBlock :content="data.goal" :streaming="false" />
              </div>
              <div v-else class="text-[12px] text-ink-3 leading-[1.6]">
                {{
                  hasAnyContent
                    ? "尚未填写本会话目标，点击右侧「编辑」补充。"
                    : "在群聊下达需求后，超管会将任务、审批与验收清单整理到这里；也可以直接编辑 BOARD.md。"
                }}
              </div>
              <div v-if="data?.preamble" class="mt-2 pt-2 border-0 border-t border-solid border-line text-[12px] text-ink-2">
                <TextBlock :content="data.preamble" :streaming="false" />
              </div>
            </div>

            <!-- Left column stack on wide screens -->
            <div class="board-stack-main">
              <!-- Tasks & Progress -->
              <div ref="tasksSectionRef" class="board-section board-tasks">
                <div class="flex flex-wrap items-center justify-between gap-2 mb-1.5">
                  <div class="board-sec-title">
                    <span>任务</span>
                    <span v-if="summary.totalTasks > 0" class="board-sec-count">{{ summary.doneTasks }}/{{ summary.totalTasks }}</span>
                  </div>
                  <div class="flex items-center gap-3 flex-none ml-auto">
                    <div v-if="summary.totalTasks > 0" class="board-filter-tabs">
                      <button type="button" :class="{ active: taskFilter === 'all' }" @click="taskFilter = 'all'">全部</button>
                      <button type="button" :class="{ active: taskFilter === 'active' }" @click="taskFilter = 'active'">未完成</button>
                      <button type="button" :class="{ active: taskFilter === 'done' }" @click="taskFilter = 'done'">已完成</button>
                    </div>
                    <button type="button" class="board-text-btn" @click="addingTask = !addingTask">添加任务</button>
                  </div>
                </div>

                <div v-if="addingTask" class="board-add-form">
                  <div class="flex flex-wrap gap-2">
                    <Input v-model:value="newTaskTitle" size="small" class="flex-1 min-w-[160px]" placeholder="任务标题" @press-enter="onAddTask" />
                    <Select v-model:value="newTaskOwner" size="small" class="w-[120px]" placeholder="负责人" allow-clear :options="ownerOptions" />
                  </div>
                  <Input v-model:value="newTaskNote" size="small" placeholder="交付物或补充说明（可选）" @press-enter="onAddTask" />
                  <div class="flex justify-end gap-1.5">
                    <button type="button" class="board-btn board-btn-ghost" @click="addingTask = false">取消</button>
                    <button type="button" class="board-btn board-btn-primary" :disabled="!newTaskTitle.trim()" @click="onAddTask">添加</button>
                  </div>
                </div>

                <div v-if="visibleSectionNote('tasks')" class="board-note">
                  <TextBlock :content="visibleSectionNote('tasks')" :streaming="false" />
                </div>

                <div v-if="visibleTaskItems.length === 0 && !visibleSectionNote('tasks')" class="board-empty">
                  {{ data?.tasks.length ? "当前筛选下没有任务条目。" : "暂无任务条目，拆解后将按 T1 / T2… 自动汇总于此。" }}
                </div>

                <div v-else-if="visibleTaskItems.length" class="board-list">
                  <div v-for="t in visibleTaskItems" :key="t.id" class="board-task-row group/row">
                    <div class="task-row-inner flex items-start gap-2">
                      <span class="task-id">{{ t.id }}</span>

                      <div class="min-w-0 flex-1">
                        <div class="flex items-start gap-2">
                          <span class="task-dot mt-[7px]" :class="taskStatusDot(t.status)" />
                          <span
                            class="flex-1 min-w-0 break-words text-[12.5px] leading-[20px] fw-450"
                            :class="t.status === 'done' ? 'text-ink-3' : 'text-ink'"
                          >
                            {{ t.title }}
                          </span>
                        </div>
                        <div v-if="t.owner || t.note || t.detail" class="mt-0.5 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] text-ink-3 leading-[18px] pl-[14px]">
                          <span v-if="t.owner" class="owner-text">
                            <BotAvatar
                              v-if="matchedMember(t.owner)"
                              :avatar="botAvatarOf(matchedMember(t.owner)!.botId)"
                              :name="t.owner"
                              :size="13"
                              :halo="false"
                            />
                            <span>{{ t.owner }}</span>
                          </span>
                          <span v-if="t.note" class="break-words min-w-0">{{ t.note }}</span>
                          <button
                            v-if="t.detail"
                            type="button"
                            class="inline-flex items-center border-0 bg-transparent p-0 text-[11px] text-ink-3 cursor-pointer hover:text-ink underline decoration-[var(--border-strong)] underline-offset-[3px]"
                            @click="toggleExpanded(`task:${t.id}`)"
                          >
                            <span>{{ expandedItems.has(`task:${t.id}`) ? "收起详情" : "查看详情" }}</span>
                          </button>
                        </div>
                        <div v-if="t.detail && expandedItems.has(`task:${t.id}`)" class="mt-1.5 ml-[14px] text-[12px] text-ink-2">
                          <TextBlock :content="t.detail" :streaming="false" />
                        </div>
                      </div>

                      <div class="task-controls flex items-center gap-0.5 flex-none">
                        <button
                          type="button"
                          class="task-del-btn opacity-0 group-hover/row:opacity-100 focus-visible:opacity-100 icon-btn"
                          title="删除任务"
                          @click="onRemoveTask(t)"
                        >
                          <Icon icon="lucide:x" :width="12" :height="12" />
                        </button>
                        <Select
                          :value="t.status"
                          size="small"
                          class="task-status-select"
                          :class="taskStatusTone(t.status)"
                          :options="taskStatusOptions"
                          @change="(val) => onUpdateTaskStatus(t, String(val))"
                        />
                      </div>
                    </div>
                  </div>
                </div>
              </div>

              <!-- Acceptance & Closeout Checklist -->
              <div ref="acceptanceSectionRef" class="board-section board-acceptance">
                <div class="flex items-center justify-between gap-2 mb-1.5">
                  <div class="board-sec-title">
                    <span>验收</span>
                    <span v-if="summary.totalAcceptance > 0" class="board-sec-count">{{ summary.doneAcceptance }}/{{ summary.totalAcceptance }}</span>
                  </div>
                  <button type="button" class="board-text-btn" @click="addingAcceptance = !addingAcceptance">添加验收项</button>
                </div>

                <div v-if="addingAcceptance" class="board-add-form">
                  <Input v-model:value="newAcceptanceTitle" size="small" placeholder="验收项（如：单测通过 / 文档更新 / UI 截图确认）" @press-enter="onAddAcceptance" />
                  <Input v-model:value="newAcceptanceNote" size="small" placeholder="交付物路径或验证命令（可选）" @press-enter="onAddAcceptance" />
                  <div class="flex justify-end gap-1.5">
                    <button type="button" class="board-btn board-btn-ghost" @click="addingAcceptance = false">取消</button>
                    <button type="button" class="board-btn board-btn-primary" :disabled="!newAcceptanceTitle.trim()" @click="onAddAcceptance">添加</button>
                  </div>
                </div>

                <div v-if="visibleSectionNote('acceptance')" class="board-note">
                  <TextBlock :content="visibleSectionNote('acceptance')" :streaming="false" />
                </div>

                <div v-if="!data?.acceptance.length && !visibleSectionNote('acceptance')" class="board-empty">
                  暂无验收项，进入收尾阶段时可在此逐项核验签收。
                </div>

                <div v-else-if="data?.acceptance.length" class="board-list">
                  <div v-for="a in data.acceptance" :key="a.id" class="board-acc-row group/acc flex items-start gap-2.5">
                    <Checkbox
                      :checked="a.checked"
                      class="mt-[1px]"
                      @change="(e) => onToggleAcceptance(a, Boolean(e.target.checked))"
                    />
                    <div class="min-w-0 flex-1">
                      <div class="flex flex-wrap items-baseline gap-x-2 text-[12.5px] leading-[1.5]">
                        <span class="font-mono text-[11px] text-ink-3">{{ a.id }}</span>
                        <span :class="a.checked ? 'text-ink-3' : 'text-ink'">{{ a.title }}</span>
                      </div>
                      <div v-if="a.note" class="text-[11px] text-ink-3 mt-0.5 font-mono break-all">{{ a.note }}</div>
                      <div v-if="a.detail" class="mt-1 text-[12px] text-ink-2">
                        <TextBlock :content="a.detail" :streaming="false" />
                      </div>
                    </div>
                    <button
                      type="button"
                      class="opacity-0 group-hover/acc:opacity-100 focus-visible:opacity-100 icon-btn flex-none"
                      title="删除验收项"
                      @click="onRemoveAcceptance(a)"
                    >
                      <Icon icon="lucide:x" :width="12" :height="12" />
                    </button>
                  </div>
                </div>
              </div>
            </div>

            <!-- Right column stack on wide screens -->
            <div class="board-stack-side">
              <!-- Decisions & Approvals -->
              <div ref="decisionsSectionRef" class="board-section board-decisions">
                <div class="flex items-center justify-between gap-2 mb-1.5">
                  <div class="board-sec-title">
                    <span>审批</span>
                    <span v-if="summary.pendingDecisions > 0" class="board-sec-count text-warn">{{ summary.pendingDecisions }}</span>
                    <span v-else-if="data?.decisions.length" class="board-sec-count">0</span>
                  </div>
                  <button type="button" class="board-text-btn" @click="addingDecision = !addingDecision">新增审批</button>
                </div>

                <div v-if="addingDecision" class="board-add-form">
                  <Input v-model:value="newDecisionTitle" size="small" placeholder="需要你决策的事项标题" @press-enter="onAddDecision" />
                  <Input v-model:value="newDecisionSummary" size="small" placeholder="一句话选项或推荐方案（可选）" />
                  <textarea v-model="newDecisionDetail" rows="2" class="board-textarea" placeholder="背景、选项利弊详情（可选，支持 Markdown）" />
                  <div class="flex justify-end gap-1.5">
                    <button type="button" class="board-btn board-btn-ghost" @click="addingDecision = false">取消</button>
                    <button type="button" class="board-btn board-btn-primary" :disabled="!newDecisionTitle.trim()" @click="onAddDecision">添加</button>
                  </div>
                </div>

                <div v-if="visibleSectionNote('decisions')" class="board-note">
                  <TextBlock :content="visibleSectionNote('decisions')" :streaming="false" />
                </div>

                <div v-if="!data?.decisions.length && !visibleSectionNote('decisions')" class="board-empty">
                  暂无需要你审批的方案或决策。
                </div>

                <div v-if="queueDecisionItems.length" class="board-list">
                  <template v-for="d in queueDecisionItems" :key="d.id">
                    <!-- Just-resolved row stays in place -->
                    <div v-if="d.status !== 'pending'" class="dec-done-row group/dec">
                      <div class="flex items-start gap-2 w-full min-w-0">
                        <div class="min-w-0 flex-1">
                          <div class="flex items-baseline gap-2 min-w-0">
                            <span class="mono-id">{{ d.id }}</span>
                            <span
                              class="text-[12px] text-ink-3"
                              :class="openDetailIds.has(d.id) ? 'break-words' : 'truncate'"
                              :title="d.title"
                            >{{ d.title }}</span>
                          </div>
                          <div
                            v-if="!openDetailIds.has(d.id)"
                            class="mt-0.5 pl-[24px] text-[11px] text-ink-3 truncate"
                            :title="d.resolution || ''"
                          >
                            <span :class="d.status === 'approved' ? 'text-ok' : 'text-err'">{{ d.status === "approved" ? "已批准" : "已驳回" }}</span>
                            <template v-if="d.resolution && d.resolution !== (d.status === 'approved' ? '已批准' : '已驳回')"> · {{ d.resolution }}</template>
                          </div>
                        </div>
                        <div class="flex items-center gap-1 flex-none">
                          <button type="button" class="board-text-btn" @click="toggleDecisionDetail(d.id)">
                            {{ openDetailIds.has(d.id) ? "收起" : "查看详情" }}
                          </button>
                          <button type="button" class="board-text-btn" title="撤销本次批复，重新打开审批" @click="onReopenDecision(d)">重新审批</button>
                        </div>
                      </div>
                      <div v-if="openDetailIds.has(d.id)" class="mt-1.5 pl-[24px] space-y-1.5 text-[12px] text-ink-2">
                        <div class="leading-[1.6] break-words">
                          <span :class="d.status === 'approved' ? 'text-ok' : 'text-err'" class="fw-500">{{ d.status === "approved" ? "已批准" : "已驳回" }}</span>
                          <template v-if="d.resolution && d.resolution !== (d.status === 'approved' ? '已批准' : '已驳回')">：{{ d.resolution }}</template>
                        </div>
                        <div v-if="d.summary" class="text-ink-2 leading-[1.6] break-words">{{ d.summary }}</div>
                        <div v-if="d.detail" class="text-ink-3 leading-[1.6]">
                          <TextBlock :content="d.detail" :streaming="false" />
                        </div>
                      </div>
                    </div>

                    <!-- Collapsed pending row -->
                    <button
                      v-else-if="activeDecisionId !== d.id"
                      type="button"
                      class="dec-collapsed-row group/dec"
                      @click="activeDecisionId = d.id"
                    >
                      <span class="mono-id">{{ d.id }}</span>
                      <span class="dec-collapsed-title">{{ d.title }}</span>
                      <Icon icon="lucide:chevron-right" :width="13" :height="13" class="text-ink-3 flex-none" />
                    </button>

                    <!-- Active expanded decision -->
                    <div v-else class="dec-active-block">
                      <div class="flex items-start justify-between gap-2">
                        <div class="flex items-baseline gap-2 min-w-0 flex-1">
                          <button type="button" class="mono-id bg-transparent border-0 p-0 cursor-pointer flex-none" title="收起" @click="activeDecisionId = null">{{ d.id }}</button>
                          <span class="text-[13px] fw-550 text-ink leading-[1.55] break-words">{{ d.title }}</span>
                        </div>
                        <button type="button" class="icon-btn del-mini opacity-0 group-hover/dec:opacity-100 focus-visible:opacity-100 dec-del-btn" title="删除此审批项" @click="onRemoveDecision(d)">
                          <Icon icon="lucide:x" :width="12" :height="12" />
                        </button>
                      </div>

                      <div v-if="d.summary" class="mt-1.5 pl-[24px] text-[12.5px] text-ink-2 leading-[1.65] break-words">{{ d.summary }}</div>

                      <div v-if="d.detail" class="mt-1.5 pl-[24px]">
                        <button type="button" class="board-text-btn" @click="toggleDecisionDetail(d.id)">
                          {{ openDetailIds.has(d.id) ? "收起方案详情" : "查看背景与方案对比" }}
                        </button>
                        <div v-if="openDetailIds.has(d.id)" class="mt-1.5 text-[12px] text-ink-2 leading-[1.65]">
                          <TextBlock :content="d.detail" :streaming="false" />
                        </div>
                      </div>

                      <div class="dec-action-bar">
                        <template v-if="!openRemarkIds.has(d.id)">
                          <button type="button" class="board-btn board-btn-primary" @click="onResolveDecision(d, 'approved')">批准</button>
                          <button type="button" class="board-btn board-btn-ghost decision-reject-ghost" @click="onResolveDecision(d, 'rejected')">驳回</button>
                          <button
                            type="button"
                            class="board-btn board-btn-ghost ml-auto"
                            :class="{ 'has-filled-remark': !!decisionRemarks[d.id]?.trim() }"
                            @click="toggleDecisionRemark(d.id)"
                          >
                            <Icon icon="lucide:pen-line" :width="12" :height="12" />
                            <span>{{ decisionRemarks[d.id]?.trim() ? "已填批复 · 修改" : "填写批复意见" }}</span>
                          </button>
                        </template>
                        <template v-else>
                          <textarea
                            v-model="decisionRemarks[d.id]"
                            class="board-textarea"
                            rows="2"
                            placeholder="填写批复意见或驳回原因（可选，填写后点击下方批准或驳回）"
                          />
                          <div class="mt-2 flex items-center gap-2">
                            <button type="button" class="board-btn board-btn-primary" @click="onResolveDecision(d, 'approved')">批准</button>
                            <button type="button" class="board-btn board-btn-ghost decision-reject-ghost" @click="onResolveDecision(d, 'rejected')">驳回</button>
                            <button type="button" class="board-text-btn ml-auto" @click="toggleDecisionRemark(d.id)">收起意见框</button>
                          </div>
                        </template>
                      </div>
                    </div>
                  </template>
                </div>

                <div
                  v-if="summary.pendingDecisions === 0 && pendingSyncNotes.length > 0 && recentDecisionIds.length > 0"
                  class="dec-sync-footer"
                >
                  <span class="text-[11.5px] text-ink-3">批复已写入 BOARD.md</span>
                  <button type="button" class="board-btn board-btn-primary" :disabled="sendingSync" @click="onSendSyncToChat">
                    {{ sendingSync ? "发送中…" : "发给团队继续" }}
                  </button>
                </div>

                <div v-if="archivedDecisionItems.length" class="board-sub-collapse">
                  <button type="button" class="board-collapse-btn" @click="showResolvedDecisions = !showResolvedDecisions">
                    <Icon :icon="showResolvedDecisions ? 'lucide:chevron-down' : 'lucide:chevron-right'" :width="12" :height="12" />
                    <span>已处理</span>
                    <span class="font-mono text-ink-3">{{ archivedDecisionItems.length }}</span>
                  </button>
                  <div v-if="showResolvedDecisions" class="mt-1">
                    <div v-for="d in archivedDecisionItems" :key="d.id" class="dec-archived-row">
                      <div class="flex items-start justify-between gap-2 w-full min-w-0">
                        <div class="min-w-0 flex-1">
                          <div class="flex items-baseline gap-2 min-w-0 text-[12px]">
                            <span class="mono-id">{{ d.id }}</span>
                            <span class="flex-none" :class="d.status === 'approved' ? 'text-ok' : 'text-err'">{{ d.status === "approved" ? "批准" : "驳回" }}</span>
                            <span
                              class="text-ink-2"
                              :class="openDetailIds.has(d.id) ? 'break-words' : 'truncate'"
                              :title="d.title"
                            >{{ d.title }}</span>
                          </div>
                          <div v-if="d.resolution && !openDetailIds.has(d.id)" class="mt-0.5 pl-[24px] text-[11px] text-ink-3 truncate" :title="d.resolution">{{ d.resolution }}</div>
                        </div>
                        <div class="flex items-center gap-1 flex-none">
                          <button type="button" class="board-text-btn" @click="toggleDecisionDetail(d.id)">
                            {{ openDetailIds.has(d.id) ? "收起" : "详情" }}
                          </button>
                          <button type="button" class="board-text-btn" @click="onReopenDecision(d)">重开</button>
                          <button type="button" class="icon-btn del-mini" title="删除" @click="onRemoveDecision(d)">
                            <Icon icon="lucide:x" :width="11.5" :height="11.5" />
                          </button>
                        </div>
                      </div>
                      <div v-if="openDetailIds.has(d.id)" class="mt-1.5 pl-[24px] space-y-1.5 text-[12px] text-ink-2">
                        <div v-if="d.resolution" class="leading-[1.6] break-words">
                          <span class="text-ink-3">批复结论：</span>{{ d.resolution }}
                        </div>
                        <div v-if="d.summary" class="text-ink-2 leading-[1.6] break-words">{{ d.summary }}</div>
                        <div v-if="d.detail" class="text-ink-3 leading-[1.6]">
                          <TextBlock :content="d.detail" :streaming="false" />
                        </div>
                      </div>
                    </div>
                  </div>
                </div>
              </div>

              <!-- Issues & Re-Verification -->
              <div ref="issuesSectionRef" class="board-section board-issues">
                <div class="flex items-center justify-between gap-2 mb-1.5">
                  <div class="board-sec-title">
                    <span>问题</span>
                    <span v-if="summary.openIssues > 0" class="board-sec-count">{{ summary.openIssues }}</span>
                  </div>
                  <button type="button" class="board-text-btn" @click="addingIssue = !addingIssue">登记问题</button>
                </div>

                <div v-if="addingIssue" class="board-add-form">
                  <div class="flex flex-wrap gap-2">
                    <Input v-model:value="newIssueTitle" size="small" class="flex-1 min-w-[160px]" placeholder="遇到的问题或待复核点" @press-enter="onAddIssue" />
                    <Select v-model:value="newIssueOwner" size="small" class="w-[120px]" placeholder="负责人" allow-clear :options="ownerOptions" />
                  </div>
                  <textarea v-model="newIssueDetail" rows="2" class="board-textarea" placeholder="影响范围、复现条件或待核验依据（可选）" />
                  <div class="flex justify-end gap-1.5">
                    <button type="button" class="board-btn board-btn-ghost" @click="addingIssue = false">取消</button>
                    <button type="button" class="board-btn board-btn-primary" :disabled="!newIssueTitle.trim()" @click="onAddIssue">添加</button>
                  </div>
                </div>

                <div v-if="visibleSectionNote('issues')" class="board-note">
                  <TextBlock :content="visibleSectionNote('issues')" :streaming="false" />
                </div>

                <div v-if="!data?.issues.length && !visibleSectionNote('issues')" class="board-empty">
                  暂无待处理的问题。
                </div>

                <div v-if="activeIssueItems.length" class="board-list">
                  <div v-for="iss in activeIssueItems" :key="iss.id" class="issue-row group/iss">
                    <div class="flex items-center gap-2 min-w-0 text-[11px]">
                      <span class="w-1.5 h-1.5 rounded-full flex-none" :class="iss.status === 'needs_verify' ? 'bg-warn' : 'bg-err'" />
                      <span class="mono-id">{{ iss.id }}</span>
                      <span
                        :class="iss.status === 'needs_verify' ? 'text-warn' : 'text-err'"
                        :title="iss.status === 'needs_verify' ? 'Agent 已给出处理结果，等你验证确认' : '尚未解决的问题，等你处理或安排成员跟进'"
                      >
                        {{ iss.status === "needs_verify" ? "待复核" : "待处理" }}
                      </span>
                      <span v-if="iss.owner" class="text-ink-3 truncate">· {{ iss.owner }}</span>
                      <button type="button" class="icon-btn del-mini ml-auto opacity-0 group-hover/iss:opacity-100 focus-visible:opacity-100" title="删除" @click="onRemoveIssue(iss)">
                        <Icon icon="lucide:x" :width="11.5" :height="11.5" />
                      </button>
                    </div>
                    <div class="mt-1 text-[12.5px] fw-500 text-ink leading-[1.5] break-words">{{ iss.title }}</div>
                    <div v-if="iss.detail" class="mt-1 text-[12px] text-ink-3 leading-[1.6]">
                      <TextBlock :content="iss.detail" :streaming="false" />
                    </div>
                    <div v-if="iss.verification" class="mt-1.5 pl-2.5 border-0 border-l border-solid border-line-strong text-[11.5px] text-ink-2">
                      {{ iss.verification }}
                    </div>

                    <div class="mt-2.5 flex flex-wrap items-center gap-2">
                      <template v-if="!openIssueRemarkIds.has(iss.id)">
                        <button type="button" class="board-btn board-btn-primary" title="确认这个问题已修好" @click="onUpdateIssue(iss, 'verified')">复核通过</button>
                        <button
                          v-if="iss.status === 'needs_verify'"
                          type="button"
                          class="board-btn board-btn-ghost"
                          @click="onUpdateIssue(iss, 'open')"
                        >
                          打回重查
                        </button>
                        <button
                          type="button"
                          class="board-btn board-btn-ghost ml-auto"
                          :class="{ 'has-filled-remark': !!issueRemarks[iss.id]?.trim() }"
                          @click="toggleIssueRemark(iss.id)"
                        >
                          <Icon icon="lucide:pen-line" :width="12" :height="12" />
                          <span>{{ issueRemarks[iss.id]?.trim() ? "已填意见 · 修改" : "填写复核意见" }}</span>
                        </button>
                      </template>
                      <template v-else>
                        <textarea
                          v-model="issueRemarks[iss.id]"
                          class="board-textarea w-full"
                          rows="2"
                          placeholder="填写复核结果或打回原因（可选，填写后点击下方按钮）"
                        />
                        <div class="w-full flex items-center gap-2">
                          <button type="button" class="board-btn board-btn-primary" title="确认这个问题已修好" @click="onUpdateIssue(iss, 'verified')">复核通过</button>
                          <button
                            v-if="iss.status === 'needs_verify'"
                            type="button"
                            class="board-btn board-btn-ghost"
                            @click="onUpdateIssue(iss, 'open')"
                          >
                            打回重查
                          </button>
                          <button type="button" class="board-text-btn ml-auto" @click="toggleIssueRemark(iss.id)">收起意见框</button>
                        </div>
                      </template>
                    </div>
                  </div>
                </div>

                <div v-if="verifiedIssueItems.length" class="board-sub-collapse">
                  <button type="button" class="board-collapse-btn" @click="showResolvedIssues = !showResolvedIssues">
                    <Icon :icon="showResolvedIssues ? 'lucide:chevron-down' : 'lucide:chevron-right'" :width="12" :height="12" />
                    <span>已复核</span>
                    <span class="font-mono text-ink-3">{{ verifiedIssueItems.length }}</span>
                  </button>
                  <div v-if="showResolvedIssues" class="mt-1">
                    <div v-for="iss in verifiedIssueItems" :key="iss.id" class="dec-archived-row">
                      <div class="flex items-start justify-between gap-2 w-full min-w-0">
                        <div class="min-w-0 flex-1">
                          <div class="flex items-baseline gap-2 min-w-0 text-[12px]">
                            <span class="mono-id">{{ iss.id }}</span>
                            <span class="text-ok flex-none">已复核</span>
                            <span
                              class="text-ink-3"
                              :class="expandedItems.has(`issue:${iss.id}`) ? 'break-words' : 'truncate'"
                              :title="iss.title"
                            >{{ iss.title }}</span>
                            <span v-if="iss.owner" class="text-[11px] text-ink-3 flex-none">· {{ iss.owner }}</span>
                          </div>
                          <div
                            v-if="iss.verification && !expandedItems.has(`issue:${iss.id}`)"
                            class="mt-0.5 pl-[24px] text-[11px] text-ink-3 truncate"
                            :title="iss.verification"
                          >{{ iss.verification }}</div>
                        </div>
                        <div class="flex items-center gap-1 flex-none">
                          <button type="button" class="board-text-btn" @click="toggleExpanded(`issue:${iss.id}`)">
                            {{ expandedItems.has(`issue:${iss.id}`) ? "收起" : "详情" }}
                          </button>
                          <button type="button" class="board-text-btn" @click="onUpdateIssue(iss, 'needs_verify')">重开</button>
                          <button type="button" class="icon-btn del-mini" title="删除" @click="onRemoveIssue(iss)">
                            <Icon icon="lucide:x" :width="11.5" :height="11.5" />
                          </button>
                        </div>
                      </div>
                      <div v-if="expandedItems.has(`issue:${iss.id}`)" class="mt-1.5 pl-[24px] space-y-1.5 text-[12px] text-ink-2">
                        <div v-if="iss.verification" class="leading-[1.6] break-words">
                          <span class="text-ink-3">复核说明：</span>{{ iss.verification }}
                        </div>
                        <div v-if="iss.detail" class="text-ink-3 leading-[1.6]">
                          <TextBlock :content="iss.detail" :streaming="false" />
                        </div>
                      </div>
                    </div>
                  </div>
                </div>
              </div>
            </div>

            <!-- Extra custom Markdown sections -->
            <div v-if="data?.extra" class="board-section board-extra">
              <div class="flex items-center justify-between gap-2 mb-2">
                <span class="board-sec-title">其他记录</span>
                <button type="button" class="board-text-btn" @click="viewMode = 'raw'">在 Markdown 中编辑</button>
              </div>
              <div class="text-[12.5px] text-ink-2">
                <TextBlock :content="data.extra" :streaming="false" />
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
/* Uno theme tokens are CSS vars, so use color-mix instead of /opacity classes. */
.board-scroller {
  scroll-padding-top: 16px;
  background: var(--bg);
}

.board-path-link {
  border: 0;
  background: transparent;
  padding: 0;
  font-family: var(--mono);
  font-size: 11px;
  color: var(--text-3);
  cursor: pointer;
  flex: none;
}
.board-path-link:hover {
  color: var(--text);
}

.board-view-switch {
  border-radius: 6px;
  padding: 1px;
  background: var(--surface-2);
}
.board-view-switch button {
  height: 22px;
  padding: 0 8px;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--text-3);
  font-size: 11.5px;
  cursor: pointer;
  white-space: nowrap;
}
.board-view-switch button.active {
  background: var(--surface-strong);
  color: var(--text);
  font-weight: 500;
}

.board-anchor-strip {
  scrollbar-width: none;
  background: var(--bg);
  color: var(--text-3);
}
.board-anchor-strip::-webkit-scrollbar {
  display: none;
}
.board-anchor-item {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  border: 0;
  background: transparent;
  padding: 2px 0;
  color: inherit;
  font-size: 11.5px;
  cursor: pointer;
  white-space: nowrap;
  flex: none;
}
.board-anchor-item strong {
  font-weight: 550;
  font-variant-numeric: tabular-nums;
}
.board-anchor-item:hover span,
.board-anchor-item:hover strong {
  text-decoration: underline;
  text-underline-offset: 3px;
}

.board-sync-bar {
  border-bottom: 1px solid var(--border);
  background: var(--surface-2);
}
.board-warn-banner {
  border-radius: 8px;
  border: 1px solid color-mix(in srgb, var(--warn) 28%, var(--border));
  background: var(--warn-soft);
}
.board-ok-note {
  padding: 0 2px;
}

/* One sheet of paper: flat sections separated by hairlines */
.board-sheet {
  border-radius: 10px;
  border: 1px solid var(--border);
  background: var(--surface-strong);
}
.board-section {
  min-width: 0;
  padding: 16px 18px;
}
.board-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  align-items: start;
}
.board-goal {
  order: 0;
  grid-column: 1 / -1;
}
.board-stack-main,
.board-stack-side {
  display: contents;
}
.board-tasks { order: 1; }
.board-decisions { order: 2; }
.board-issues { order: 3; }
.board-acceptance { order: 4; }
.board-extra {
  order: 5;
  grid-column: 1 / -1;
}
/* Single-column dividers between ordered items */
.board-goal { border-bottom: 1px solid var(--border); }
.board-tasks,
.board-decisions,
.board-issues,
.board-acceptance {
  border-bottom: 1px solid var(--border);
}
.board-grid:not(.is-wide):not(.has-extra) .board-acceptance {
  border-bottom: 0;
}
.board-extra {
  border-bottom: 0;
}

.board-grid.is-wide {
  grid-template-columns: minmax(0, 1.5fr) minmax(0, 1fr);
}
.board-grid.is-wide > .board-goal {
  grid-column: 1 / -1;
  grid-row: 1;
}
.board-grid.is-wide .board-stack-main {
  display: flex;
  flex-direction: column;
  min-width: 0;
  grid-column: 1;
  grid-row: 2;
  border-right: 1px solid var(--border);
  align-self: stretch;
}
.board-grid.is-wide .board-stack-side {
  display: flex;
  flex-direction: column;
  min-width: 0;
  grid-column: 2;
  grid-row: 2;
  align-self: stretch;
}
/* Stack columns: remove bottom border from last visible child */
.board-grid.is-wide .board-stack-main > .board-section:last-child,
.board-grid.is-wide .board-stack-side > .board-section:last-child {
  border-bottom: 0;
}
.board-grid.is-wide > .board-extra {
  grid-column: 1 / -1;
  grid-row: 3;
  border-top: 1px solid var(--border);
  border-bottom: 0;
}

/* Section headers: plain type, no icons or pill badges */
.board-sec-title {
  display: flex;
  align-items: baseline;
  gap: 7px;
  min-width: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.board-sec-count {
  font-size: 12px;
  font-weight: 500;
  color: var(--text-3);
  font-variant-numeric: tabular-nums;
}
.board-text-btn {
  display: inline-flex;
  align-items: center;
  border: 0;
  background: transparent;
  padding: 2px 4px;
  border-radius: 4px;
  font-size: 11.5px;
  font-weight: 450;
  color: var(--text-3);
  cursor: pointer;
  white-space: nowrap;
}
.board-text-btn:hover {
  background: var(--hover);
  color: var(--text);
}

.board-filter-tabs {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.board-filter-tabs button {
  border: 0;
  background: transparent;
  padding: 2px 0;
  font-size: 11.5px;
  color: var(--text-3);
  cursor: pointer;
  white-space: nowrap;
}
.board-filter-tabs button:hover {
  color: var(--text);
}
.board-filter-tabs button.active {
  color: var(--text);
  font-weight: 550;
}

.board-add-form {
  margin: 6px 0 10px;
  padding: 10px;
  border-radius: 8px;
  background: var(--surface-2);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.board-textarea {
  width: 100%;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: var(--surface-strong);
  padding: 6px 9px;
  font-size: 12px;
  color: var(--text);
  outline: none;
  resize: vertical;
}
.board-textarea:focus {
  border-color: var(--border-strong);
}
.board-note {
  margin: 6px 0;
  font-size: 12px;
  color: var(--text-2);
}
.board-empty {
  font-size: 12px;
  color: var(--text-3);
  padding: 6px 0 2px;
}

/* Hairline lists */
.board-list {
  margin: 0 -8px;
}
.board-task-row {
  padding: 9px 8px;
  border-bottom: 1px solid var(--border);
  border-radius: 4px;
}
.board-task-row:last-child {
  border-bottom-color: transparent;
}
.board-task-row:hover {
  background: var(--hover);
}
.task-id,
.mono-id {
  font-family: var(--mono);
  font-size: 11px;
  font-weight: 500;
  color: var(--text-3);
  flex: none;
}
.task-id {
  width: 22px;
  margin-top: 1px;
}
.task-dot {
  width: 6px;
  height: 6px;
  border-radius: 9999px;
  flex: none;
}
.dot-ok { background: var(--ok); }
.dot-progress { background: var(--mention-text); }
.dot-err { background: var(--err); }
.dot-warn { background: var(--warn); }
.dot-muted { background: var(--text-3); }

.owner-text {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--text-2);
}

/* Status select: borderless colored text, hover-only chrome */
.task-status-select.ant-select {
  width: 76px;
  height: 24px !important;
  padding: 0 6px !important;
  border-radius: 5px !important;
  background: transparent !important;
  border-color: transparent !important;
  box-shadow: none !important;
  font-size: 11.5px;
}
.task-status-select.ant-select:hover {
  background: var(--active) !important;
}
.task-status-select :deep(.ant-select-content) {
  font-size: 11.5px !important;
  font-weight: 500;
  color: inherit !important;
}
.task-status-select :deep(.ant-select-suffix) {
  font-size: 10px;
  color: inherit;
  opacity: 0.6;
}
.task-status-select.is-todo.ant-select { color: var(--text-3); }
.task-status-select.is-progress.ant-select { color: var(--mention-text); }
.task-status-select.is-blocked.ant-select { color: var(--err); }
.task-status-select.is-review.ant-select { color: var(--warn); }
.task-status-select.is-done.ant-select { color: var(--text-3); }

.task-del-btn {
  width: 22px !important;
  height: 22px !important;
  min-width: 0 !important;
  color: var(--text-3);
}
.task-del-btn:hover {
  color: var(--text);
}

/* Acceptance */
.board-acc-row {
  padding: 8px;
  border-bottom: 1px solid var(--border);
  border-radius: 4px;
}
.board-acc-row:last-child {
  border-bottom-color: transparent;
}
.board-acc-row:hover {
  background: var(--hover);
}

/* Decisions queue */
.dec-collapsed-row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 10px 8px;
  border: 0;
  border-bottom: 1px solid var(--border);
  border-radius: 4px;
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.dec-collapsed-row:hover {
  background: var(--hover);
}
.dec-collapsed-title {
  flex: 1;
  min-width: 0;
  font-size: 12.5px;
  font-weight: 450;
  color: var(--text-2);
  line-height: 1.45;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.dec-collapsed-row:hover .dec-collapsed-title {
  color: var(--text);
}
.dec-active-block {
  padding: 11px 10px 12px;
  margin: 0 0 2px;
  border-radius: 8px;
  background: var(--surface-2);
}
.dec-del-btn {
  width: 22px;
  height: 22px;
  opacity: 0.5;
  color: var(--text-3);
}
.dec-active-block:hover .dec-del-btn,
.dec-del-btn:hover {
  opacity: 1;
}
.dec-action-bar {
  margin-top: 10px;
  padding-left: 24px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.dec-action-bar textarea {
  flex: 0 0 100%;
}
.decision-reject-ghost:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--err) 35%, var(--border));
  background: var(--err-soft);
  color: var(--err);
}
.board-btn.has-filled-remark {
  border-color: color-mix(in srgb, var(--mention-text) 35%, var(--border));
  color: var(--mention-text);
}
.dec-done-row {
  display: flex;
  flex-direction: column;
  padding: 8px;
  border-bottom: 1px solid var(--border);
}
.dec-done-row:hover {
  background: var(--hover);
}
.dec-sync-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--border);
}
.dec-archived-row {
  display: flex;
  flex-direction: column;
  padding: 6px 8px;
  border-radius: 5px;
}
.dec-archived-row:hover {
  background: var(--hover);
}
.board-sub-collapse {
  margin-top: 8px;
  padding-top: 6px;
}

/* Issues */
.issue-row {
  padding: 11px 8px 12px;
  border-bottom: 1px solid var(--border);
  border-radius: 4px;
}
.issue-row:last-child {
  border-bottom-color: transparent;
}
.issue-row:hover {
  background: var(--hover);
}

.board-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  height: 26px;
  padding: 0 11px;
  border-radius: 6px;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
  border: 1px solid transparent;
  transition: opacity 0.14s var(--ease), background-color 0.14s var(--ease), color 0.14s var(--ease);
}
.board-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.board-btn-plain {
  border-color: transparent;
  background: transparent;
  color: var(--text-2);
}
.board-btn-plain:hover:not(:disabled) {
  background: var(--hover);
  color: var(--text);
}
.board-btn-ghost {
  border-color: var(--border);
  background: var(--surface-strong);
  color: var(--text-2);
}
.board-btn-ghost:hover:not(:disabled) {
  background: var(--hover);
  color: var(--text);
}
.board-btn-primary {
  border-color: var(--ink);
  background: var(--ink);
  color: var(--ink-inv);
}
.board-btn-primary:hover:not(:disabled) {
  opacity: 0.86;
}

.board-collapse-btn {
  display: flex;
  align-items: center;
  gap: 4px;
  border: 0;
  background: transparent;
  padding: 2px 0;
  color: var(--text-3);
  font-size: 11.5px;
  font-weight: 500;
  cursor: pointer;
}
.board-collapse-btn:hover {
  color: var(--text);
}
.del-mini {
  width: 22px;
  height: 22px;
  min-width: 0 !important;
  color: var(--text-3);
}
.del-mini:hover {
  color: var(--err);
  background: var(--err-soft);
}

/* Compact / narrow panel adjustments */
.is-compact .board-anchor-strip {
  gap: 12px;
  padding-left: 12px;
  padding-right: 12px;
}
.is-compact .board-section {
  padding: 14px 12px;
}
.is-narrow .task-row-inner {
  flex-wrap: wrap;
}
.is-narrow .task-row-inner > .min-w-0 {
  flex: 1 1 calc(100% - 30px);
}
.is-narrow .task-controls {
  margin-left: auto;
  margin-top: 2px;
}
.is-narrow .dec-action-bar {
  padding-left: 0;
}
</style>
