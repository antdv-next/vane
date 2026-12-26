<script setup lang="ts">
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import { Dropdown } from "antdv-next";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import {
  extractCodebuddySystemPrompts,
  parseClaudeJsonl,
  parseCodebuddyJsonl,
  parseCodexJsonl,
  parseCommandCodeJsonl,
  parseDshJsonl,
  parseGrokJsonl,
  parseOpenCodeJsonl,
  parsePiJsonl,
  parseQoderJsonl,
  type ClaudeTrajectory,
} from "../../../packages/claude-trajectory/src/index";
import { api } from "../api";
import { applyViewportScroll, nudgeWebKitPaint } from "../scrollJump";
import { store } from "../store";
import { trajectoryStats, type TrajectoryRecord } from "../trajectory";
import type { ToolCall } from "../types";
import rawLucide from "virtual:iconify-lucide";

addCollection(rawLucide as unknown as IconifyJSON);

const props = defineProps<{ open: boolean }>();

type SourceFilter = "all" | "user" | "assistant" | "tool" | "permission" | "plan" | "notice" | "system";

interface Row {
  id: string;
  type: "turn" | "record";
  label: string;
  turnIndex: number;
  startedAt: number;
  endedAt?: number;
  durationMs?: number;
  record?: TrajectoryRecord;
}

const ROW_H = 38;
const OVERSCAN = 10;

const logTrajectory = ref<ClaudeTrajectory | null>(null);
const logMeta = ref<{ model?: string; totalCostUSD?: number; totalDuration?: number } | null>(null);
const liveRunning = computed(
  () => (store.activeId ? store.lives[store.activeId]?.status === "running" : false),
);
const liveTrajectory = computed(() =>
  store.activeId ? store.trajectories[store.activeId] ?? null : null,
);
const usingLog = computed(
  () => Boolean(logTrajectory.value) && (!liveRunning.value || !liveTrajectory.value),
);
const trajectory = computed(() =>
  usingLog.value ? logTrajectory.value : liveTrajectory.value ?? logTrajectory.value,
);
const stats = computed(() => (trajectory.value ? trajectoryStats(trajectory.value) : null));

const activeMeta = computed(() => (store.activeId ? store.metas[store.activeId] ?? null : null));
type LogAgentKind =
  | "codebuddy"
  | "claude"
  | "qoder"
  | "codex"
  | "pi"
  | "oh-my-pi"
  | "command-code"
  | "dsh"
  | "grok"
  | "opencode";

const LOG_BADGES: Record<LogAgentKind, string> = {
  codebuddy: "CodeBuddy 日志",
  claude: "Claude Code 日志",
  qoder: "Qoder 日志",
  codex: "Codex 日志",
  pi: "Pi 日志",
  "oh-my-pi": "Oh My Pi 日志",
  "command-code": "Command Code 日志",
  dsh: "DSH 日志",
  grok: "Grok 日志",
  opencode: "OpenCode 日志",
};

function detectLogAgentKind(agentId: string, agentName: string): LogAgentKind | "" {
  const id = agentId.trim().toLowerCase();
  if (id.includes("codebuddy")) return "codebuddy";
  if (id.includes("qoder")) return "qoder";
  if (id.includes("command") && id.includes("code")) return "command-code";
  if (id.includes("claude")) return "claude";
  if (id.includes("oh-my-pi") || id.includes("ohmy") || id === "omp") return "oh-my-pi";
  if (id === "pi" || id.startsWith("pi-")) return "pi";
  if (id.includes("codex")) return "codex";
  if (id === "dsh" || id.startsWith("dsh-")) return "dsh";
  if (id.includes("grok")) return "grok";
  if (id.includes("opencode")) return "opencode";

  const s = `${agentId} ${agentName}`.toLowerCase();
  if (s.includes("codebuddy")) return "codebuddy";
  if (s.includes("qoder")) return "qoder";
  if (s.includes("command code") || s.includes("command-code")) return "command-code";
  if (s.includes("claude")) return "claude";
  if (s.includes("oh-my-pi") || s.includes("oh my pi")) return "oh-my-pi";
  if (/(^|[^a-z])pi([^a-z]|$)/.test(s)) return "pi";
  if (s.includes("codex")) return "codex";
  if (s.includes("dsh")) return "dsh";
  if (s.includes("grok")) return "grok";
  if (s.includes("opencode")) return "opencode";
  return "";
}

const logAgentKind = computed<LogAgentKind | "">(() => {
  const m = activeMeta.value;
  if (!m || !m.acpSessionId) return "";
  return detectLogAgentKind(m.agentId ?? "", m.agentName ?? "");
});
const logBadge = computed(() => (logAgentKind.value ? LOG_BADGES[logAgentKind.value] : ""));

let logLoadSeq = 0;
async function loadAgentTrajectory() {
  const m = activeMeta.value;
  const kind = logAgentKind.value;
  const generation = ++logLoadSeq;
  logTrajectory.value = null;
  logMeta.value = null;
  if (!m || !kind || !props.open) return;
  try {
    const raw = await api.sessionTrajectory(m.agentId, m.acpSessionId || "");
    if (generation !== logLoadSeq || !raw) return;
    let parsed: ClaudeTrajectory;
    if (kind === "codebuddy") {
      let systemPrompt = "";
      try {
        const payload = await api.sessionPromptPayload(m.agentId, m.acpSessionId || "");
        if (payload) systemPrompt = extractCodebuddySystemPrompts(payload).join("\n\n");
      } catch {
        // Trace payload is optional; the session JSONL alone still renders.
      }
      if (generation !== logLoadSeq) return;
      parsed = parseCodebuddyJsonl(raw, { systemPrompt });
    } else if (kind === "claude") {
      parsed = parseClaudeJsonl(raw);
    } else if (kind === "qoder") {
      parsed = parseQoderJsonl(raw);
    } else if (kind === "codex") {
      parsed = parseCodexJsonl(raw);
    } else if (kind === "pi" || kind === "oh-my-pi") {
      parsed = parsePiJsonl(raw);
    } else if (kind === "command-code") {
      parsed = parseCommandCodeJsonl(raw);
    } else if (kind === "dsh") {
      parsed = parseDshJsonl(raw);
    } else if (kind === "grok") {
      parsed = parseGrokJsonl(raw);
    } else if (kind === "opencode") {
      parsed = parseOpenCodeJsonl(raw);
    } else {
      return;
    }
    if (!parsed.turns.length) {
      // Unreadable or still-empty session log: keep the ACP event-level trajectory.
      return;
    }
    logTrajectory.value = parsed;
    logMeta.value = {
      model: parsed.meta.model,
      totalCostUSD: parsed.meta.totalCostUSD,
      totalDuration: parsed.meta.totalDuration,
    };
  } catch {
    // No readable agent log: keep the ACP event-level trajectory.
  }
}

watch(
  () => [logAgentKind.value, activeMeta.value?.acpSessionId, props.open],
  () => void loadAgentTrajectory(),
  { immediate: true },
);

watch(
  () => (store.activeId ? store.lives[store.activeId]?.status : ""),
  (status, prev) => {
    if (prev === "running" && status !== "running" && logAgentKind.value) {
      void loadAgentTrajectory();
    }
  },
);

const query = ref("");
const sourceFilter = ref<SourceFilter>("all");
const collapsedTurns = ref<Set<number>>(new Set());
const collapsedCalls = ref<Set<string>>(new Set());
const selectedId = ref<string | null>(null);
const inspectorTab = ref<"summary" | "input" | "output" | "timing">("summary");

const scroller = ref<HTMLElement | null>(null);
const overview = ref<HTMLElement | null>(null);
const scrollTop = ref(0);
const viewportH = ref(360);
const following = ref(true);
const selection = ref<{ start: number; end: number } | null>(null);
const domain = ref<{ start: number; end: number } | null>(null);
const hoverBar = ref<{ id: string; title: string; duration: string; clock: string; x: number } | null>(null);
let dragStart: number | null = null;
let resizeObserver: ResizeObserver | null = null;

const records = computed<TrajectoryRecord[]>(() => {
  const tr = trajectory.value;
  if (!tr) return [];
  return tr.order.map((id) => tr.records[id]).filter(Boolean);
});

const fullDomain = computed(() => {
  const list = records.value;
  if (!list.length) return { start: 0, end: 1 };
  let min = Infinity;
  let max = -Infinity;
  for (const rec of list) {
    min = Math.min(min, rec.startedAt);
    max = Math.max(max, rec.endedAt ?? rec.startedAt);
  }
  if (!Number.isFinite(min) || max <= min) return { start: min, end: min + 1 };
  return { start: min, end: max };
});

const activeDomain = computed(() => domain.value ?? fullDomain.value);

const sourceOptions: { value: SourceFilter; label: string }[] = [
  { value: "all", label: "全部来源" },
  { value: "user", label: "用户" },
  { value: "assistant", label: "助手 / 思考" },
  { value: "tool", label: "工具调用" },
  { value: "permission", label: "权限" },
  { value: "plan", label: "计划" },
  { value: "notice", label: "提示" },
  { value: "system", label: "系统 / 上下文" },
];

const activeSourceLabel = computed(
  () => sourceOptions.find((o) => o.value === sourceFilter.value)?.label ?? "全部来源",
);

const sourceMenu = computed(() => ({
  items: sourceOptions.map((o) => ({ key: o.value, label: o.label })),
  onClick: ({ key }: { key: string | number }) => {
    sourceFilter.value = String(key) as SourceFilter;
  },
}));

const hasFilter = computed(
  () =>
    Boolean(query.value.trim()) ||
    sourceFilter.value !== "all" ||
    Boolean(selection.value),
);

function clearFilters() {
  query.value = "";
  sourceFilter.value = "all";
  selection.value = null;
  domain.value = null;
}

function matchesSource(rec: TrajectoryRecord): boolean {
  const f = sourceFilter.value;
  if (f === "all") return true;
  if (f === "assistant") return rec.kind === "assistant" || rec.kind === "thought";
  if (f === "tool") return rec.kind === "tool" || rec.kind === "subtool";
  if (f === "system") return rec.kind === "system" || rec.kind === "context";
  return rec.source === f || rec.kind === f;
}

function matchesQuery(rec: TrajectoryRecord): boolean {
  const q = query.value.trim().toLowerCase();
  if (!q) return true;
  const parts = [
    rec.text ?? "",
    rec.toolCall?.title ?? "",
    rec.toolCall?.kind ?? "",
    rec.toolCall?.toolCallId ?? "",
    stringify(rec.toolCall?.rawInput),
    stringify(rec.toolCall?.rawOutput),
  ];
  return parts.some((p) => p.toLowerCase().includes(q));
}

function intersectsSelection(rec: TrajectoryRecord): boolean {
  const sel = selection.value;
  if (!sel) return true;
  const end = rec.endedAt ?? rec.startedAt;
  return rec.startedAt <= sel.end && end >= sel.start;
}

function visibleRecord(rec: TrajectoryRecord): boolean {
  return matchesSource(rec) && matchesQuery(rec) && intersectsSelection(rec);
}

const visibleTurns = computed(() => {
  const tr = trajectory.value;
  if (!tr) return [];
  const out: { turn: (typeof tr.turns)[number]; records: TrajectoryRecord[] }[] = [];
  for (const turn of tr.turns) {
    const turnRecords = turn.recordIds
      .map((id) => tr.records[id])
      .filter((r): r is TrajectoryRecord => Boolean(r) && visibleRecord(r));
    if (turnRecords.length) out.push({ turn, records: turnRecords });
  }
  return out;
});

const visibleTurnIndices = computed<number[]>(() => visibleTurns.value.map((entry) => entry.turn.index));

const allTurnsCollapsed = computed(
  () =>
    visibleTurnIndices.value.length > 0 &&
    visibleTurnIndices.value.every((idx) => collapsedTurns.value.has(idx)),
);

const rows = computed<Row[]>(() => {
  const out: Row[] = [];
  for (const { turn, records: turnRecords } of visibleTurns.value) {
    const turnStart = turnRecords[0].startedAt;
    const turnEnd = turnRecords.reduce((m, r) => Math.max(m, r.endedAt ?? r.startedAt), turnStart);
    const turnFolded = collapsedTurns.value.has(turn.index);
    out.push({
      id: `turn:${turn.id}`,
      type: "turn",
      label: `Turn ${turn.index}`,
      turnIndex: turn.index,
      startedAt: turnStart,
      endedAt: turnEnd,
      durationMs: turnEnd - turnStart,
    });
    if (turnFolded) continue;

    for (const rec of turnRecords) {
      if (rec.parentToolCallId && collapsedCalls.value.has(rec.parentToolCallId)) {
        continue;
      }
      out.push({
        id: rec.id,
        type: "record",
        label: recTitle(rec),
        turnIndex: turn.index,
        startedAt: rec.startedAt,
        endedAt: rec.endedAt,
        durationMs: rec.durationMs,
        record: rec,
      });
    }
  }
  return out;
});

const visible = computed(() => {
  const total = rows.value.length;
  if (!total) return { start: 0, end: 0, items: [] };
  const start = Math.min(
    Math.max(0, Math.floor(scrollTop.value / ROW_H) - OVERSCAN),
    Math.max(0, total - 1),
  );
  const end = Math.max(start + 1, Math.min(total, Math.ceil((scrollTop.value + viewportH.value) / ROW_H) + OVERSCAN));
  return { start, end, items: rows.value.slice(start, end) };
});

const turnRowIndices = computed(() => {
  const out: number[] = [];
  for (let i = 0; i < rows.value.length; i++) {
    if (rows.value[i]?.type === "turn") out.push(i);
  }
  return out;
});

// Virtual scrolling can't use CSS sticky (rows live in a translated window),
// so the current Turn header is rendered above the scroller once the real
// header scrolls past the top.
const stickyTurn = computed<Row | null>(() => {
  const list = rows.value;
  const turns = turnRowIndices.value;
  if (!list.length || !turns.length || scrollTop.value <= 0) return null;
  const first = Math.min(list.length - 1, Math.floor(scrollTop.value / ROW_H));
  let lo = 0;
  let hi = turns.length - 1;
  let hit = -1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (turns[mid] <= first) {
      hit = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  if (hit < 0) return null;
  const turnRowIdx = turns[hit];
  const row = list[turnRowIdx];
  return row && turnRowIdx * ROW_H < scrollTop.value ? row : null;
});

const bars = computed(() => {
  const dom = activeDomain.value;
  const span = Math.max(1, dom.end - dom.start);
  return records.value.map((rec) => {
    const end = rec.endedAt ?? rec.startedAt;
    const left = Math.max(0, Math.min(100, ((rec.startedAt - dom.start) / span) * 100));
    const width = Math.max(0.7, Math.min(100 - left, ((Math.max(end, rec.startedAt + 1) - rec.startedAt) / span) * 100));
    const failed = rec.toolCall?.status === "failed" || rec.level === "error";
    const tone = failed
      ? "bg-err"
      : rec.kind === "tool" || rec.kind === "subtool"
        ? "bg-brand-deepseek"
        : rec.kind === "assistant"
          ? "bg-accent"
          : rec.kind === "thought"
            ? "bg-ink-3 opacity-50"
            : rec.kind === "system" || rec.kind === "permission"
              ? "bg-warn"
              : rec.kind === "context" || rec.kind === "plan"
                ? "bg-ok"
                : "bg-ink-2 opacity-50";
    return {
      id: rec.id,
      left,
      width,
      kind: rec.kind,
      tone,
      lane: rec.kind === "tool" || rec.kind === "subtool" ? "tool" : "other",
      title: recTitle(rec),
      duration: fmtDuration(rec.durationMs),
      clock: fmtClock(rec.startedAt),
      selected: selectedId.value === rec.id,
    };
  });
});

/** Icon tint per record kind — state colours (failed/running) still win. */
function recTone(rec: TrajectoryRecord): string {
  if (rec.toolCall?.status === "failed" || rec.level === "error") return "text-err";
  if (rec.toolCall?.status === "in_progress") return "text-warn";
  switch (rec.kind) {
    case "tool":
    case "subtool":
      return "text-brand-deepseek";
    case "assistant":
      return "text-accent";
    case "permission":
    case "system":
      return "text-warn";
    case "plan":
    case "context":
      return "text-ok";
    default:
      return "text-ink-3";
  }
}

const selected = computed<TrajectoryRecord | null>(() =>
  selectedId.value && trajectory.value ? trajectory.value.records[selectedId.value] ?? null : null,
);

function recTitle(rec: TrajectoryRecord): string {
  switch (rec.kind) {
    case "user":
      return "USER";
    case "thought":
      return "THINKING";
    case "assistant":
      return "ASSISTANT";
    case "tool":
    case "subtool":
      return rec.toolCall?.title || rec.toolCall?.kind || "TOOL";
    case "permission":
      return "PERMISSION";
    case "plan":
      return "PLAN";
    case "notice":
      return "NOTICE";
    case "system":
      return "SYSTEM";
    case "context":
      return "CONTEXT";
    case "usage":
      return "USAGE";
    default:
      return "RECORD";
  }
}

function recIcon(rec: TrajectoryRecord): string {
  switch (rec.kind) {
    case "user":
      return "lucide:user";
    case "thought":
      return "lucide:brain";
    case "assistant":
      return "lucide:sparkles";
    case "tool":
    case "subtool":
      return "lucide:wrench";
    case "permission":
      return "lucide:shield-check";
    case "plan":
      return "lucide:list-checks";
    case "notice":
      return "lucide:info";
    case "system":
      return "lucide:terminal";
    case "context":
      return "lucide:file-text";
    case "usage":
      return "lucide:gauge";
    default:
      return "lucide:circle";
  }
}

function recSummary(rec: TrajectoryRecord): string {
  if (rec.kind === "tool" || rec.kind === "subtool") {
    const out = rec.toolCall?.rawOutput ?? rec.toolCall?.content;
    const s = stringify(out).replace(/\s+/g, " ").trim();
    return s ? s.slice(0, 140) : (stringify(rec.toolCall?.rawInput).replace(/\s+/g, " ").trim().slice(0, 140) || "");
  }
  if (rec.kind === "permission") {
    if (!rec.permission?.resolved) return "等待确认";
    const chosen = rec.permission.resolved.optionId;
    return chosen ? `已选择 ${chosen}` : "已拒绝";
  }
  if (rec.kind === "plan") {
    return `${rec.plan?.length ?? 0} 项`;
  }
  return (rec.text ?? "").replace(/\s+/g, " ").trim().slice(0, 140);
}

const subCallCounts = computed(() => {
  const counts = new Map<string, number>();
  for (const { records: turnRecords } of visibleTurns.value) {
    for (const rec of turnRecords) {
      if (!rec.parentToolCallId) continue;
      counts.set(rec.parentToolCallId, (counts.get(rec.parentToolCallId) ?? 0) + 1);
    }
  }
  return counts;
});

const parentCallIds = computed<string[]>(() => Array.from(subCallCounts.value.keys()));

const allCallsCollapsed = computed(
  () =>
    parentCallIds.value.length > 0 &&
    parentCallIds.value.every((id) => collapsedCalls.value.has(id)),
);

function subCallCount(callId?: string): number {
  return callId ? subCallCounts.value.get(callId) ?? 0 : 0;
}

function stringify(value: unknown): string {
  if (value === undefined || value === null) return "";
  if (typeof value === "string") return value;
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

function pretty(value: unknown): string {
  if (value === undefined || value === null) return "";
  if (typeof value === "string") return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

function fmtDuration(ms?: number): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms)) return "";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

function fmtClock(ms?: number): string {
  if (!ms) return "";
  const d = new Date(ms);
  return d.toLocaleTimeString("zh-CN", { hour12: false });
}

function fmtTokens(n: number): string {
  return n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n);
}

function toggleTurn(index: number) {
  const next = new Set(collapsedTurns.value);
  if (next.has(index)) next.delete(index);
  else next.add(index);
  collapsedTurns.value = next;
}

function toggleAllTurns() {
  if (!visibleTurnIndices.value.length) return;
  if (allTurnsCollapsed.value) {
    collapsedTurns.value = new Set();
  } else {
    collapsedTurns.value = new Set(visibleTurnIndices.value);
  }
}

function toggleCall(callId: string) {
  const next = new Set(collapsedCalls.value);
  if (next.has(callId)) next.delete(callId);
  else next.add(callId);
  collapsedCalls.value = next;
}

function toggleAllCalls() {
  if (!parentCallIds.value.length) return;
  if (allCallsCollapsed.value) {
    collapsedCalls.value = new Set();
  } else {
    collapsedCalls.value = new Set(parentCallIds.value);
  }
}

function rowClasses(row: Row): string[] {
  if (row.type === "turn") return ["border-line-strong bg-surface-2 cursor-pointer hover:bg-hover"];
  return [
    "border-line cursor-pointer group hover:bg-hover",
    selectedId.value === row.id ? "bg-active" : "",
  ];
}

function selectRow(row: Row) {
  if (row.type === "turn") {
    toggleTurn(row.turnIndex);
    return;
  }
  if (!row.record) return;
  selectedId.value = selectedId.value === row.id ? null : row.id;
  inspectorTab.value = "summary";
}

function closeInspector() {
  selectedId.value = null;
}

function onScroll(e: Event) {
  const el = e.target as HTMLElement;
  scrollTop.value = el.scrollTop;
  viewportH.value = el.clientHeight;
  following.value = el.scrollTop + el.clientHeight >= el.scrollHeight - 24;
}

function scrollToTail() {
  const el = scroller.value;
  if (!el) return;
  following.value = true;
  el.scrollTop = el.scrollHeight;
  nudgeWebKitPaint(el);
  scrollTop.value = el.scrollTop;
  if (el.clientHeight > 0) viewportH.value = el.clientHeight;
}

function scrollToTop() {
  const el = scroller.value;
  if (!el) return;
  following.value = false;
  applyViewportScroll(el, 0, { smooth: true });
}

async function resetFollowing() {
  following.value = true;
  await nextTick();
  scrollToTail();
}

async function syncScrollFromDom() {
  await nextTick();
  const el = scroller.value;
  if (!el || el.clientHeight === 0) return;
  viewportH.value = el.clientHeight;
  if (Math.abs(el.scrollTop - scrollTop.value) > 1) {
    scrollTop.value = el.scrollTop;
  }
  following.value = el.scrollTop + el.clientHeight >= el.scrollHeight - 24;
}

watch(
  () => [trajectory.value?.version, rows.value.length, props.open],
  async () => {
    if (!props.open) return;
    await nextTick();
    if (following.value) {
      scrollToTail();
    } else {
      await syncScrollFromDom();
    }
  },
);

// Filters / collapsing change the list height; keep the virtual window in
// sync with the browser's clamped scrollTop instead of rendering a blank page.
watch(
  () => rows.value.length,
  async () => {
    if (!rows.value.length) return;
    await nextTick();
    await syncScrollFromDom();
  },
);

watch(usingLog, () => {
  selectedId.value = null;
});

async function focusTrajectoryToolCall(toolCallId: string) {
  if (!toolCallId || !props.open) return;
  const targetRec = records.value.find((rec) => rec.toolCall?.toolCallId === toolCallId);
  if (!targetRec) return;

  // Clear active filters/collapses that could hide the target record.
  if (query.value) query.value = "";
  if (sourceFilter.value !== "all" && sourceFilter.value !== "tool") sourceFilter.value = "all";
  if (domain.value) domain.value = null;
  if (collapsedTurns.value.has(targetRec.turnIndex)) {
    const nextTurns = new Set(collapsedTurns.value);
    nextTurns.delete(targetRec.turnIndex);
    collapsedTurns.value = nextTurns;
  }
  if (targetRec.parentToolCallId && collapsedCalls.value.has(targetRec.parentToolCallId)) {
    const nextCalls = new Set(collapsedCalls.value);
    nextCalls.delete(targetRec.parentToolCallId);
    collapsedCalls.value = nextCalls;
  }

  selectedId.value = targetRec.id;
  inspectorTab.value = "summary";
  await nextTick();

  const rowIdx = rows.value.findIndex((r) => r.type === "record" && r.id === targetRec.id);
  const el = scroller.value;
  if (rowIdx >= 0 && el) {
    following.value = false;
    const targetTop = Math.max(0, rowIdx * ROW_H - Math.floor(viewportH.value / 3));
    applyViewportScroll(el, targetTop, { smooth: true });
    scrollTop.value = targetTop;
  }
  store.trajectoryFocusTarget = null;
}

watch(
  () => store.activeId,
  () => {
    store.trajectoryFocusTarget = null;
  },
);

watch(
  () => props.open,
  (isOpen) => {
    if (!isOpen) store.trajectoryFocusTarget = null;
  },
);

watch(
  () => [store.trajectoryFocusTarget?.seq, props.open, records.value.length] as const,
  ([seq, isOpen]) => {
    if (!seq || !isOpen || !store.trajectoryFocusTarget) return;
    void focusTrajectoryToolCall(store.trajectoryFocusTarget.toolCallId);
  },
  { immediate: true },
);

watch(
  () => store.activeId,
  () => {
    selectedId.value = null;
    selection.value = null;
    domain.value = null;
    collapsedTurns.value = new Set();
    collapsedCalls.value = new Set();
    following.value = true;
    scrollTop.value = 0;
    if (scroller.value) scroller.value.scrollTop = 0;
  },
);

function overviewRatio(ev: PointerEvent | WheelEvent): number {
  const el = overview.value;
  if (!el) return 0;
  const rect = el.getBoundingClientRect();
  return Math.max(0, Math.min(1, (ev.clientX - rect.left) / Math.max(1, rect.width)));
}

function onOverviewDown(ev: PointerEvent) {
  if (ev.button !== 0) return;
  dragStart = overviewRatio(ev);
  selection.value = null;
}

function onOverviewMove(ev: PointerEvent) {
  const dom = activeDomain.value;
  const r = overviewRatio(ev);
  if (dragStart !== null) {
    const a = Math.min(dragStart, r);
    const b = Math.max(dragStart, r);
    if (b - a > 0.005) {
      selection.value = {
        start: dom.start + a * (dom.end - dom.start),
        end: dom.start + b * (dom.end - dom.start),
      };
    }
  }
  const hit = bars.value.find((b) => r >= b.left / 100 && r <= (b.left + b.width) / 100);
  if (hit) {
    hoverBar.value = {
      id: hit.id,
      title: hit.title,
      duration: hit.duration,
      clock: hit.clock,
      x: r * 100,
    };
  } else {
    hoverBar.value = null;
  }
}

function onOverviewUp() {
  dragStart = null;
}

function onOverviewWheel(ev: WheelEvent) {
  ev.preventDefault();
  const dom = activeDomain.value;
  const span = dom.end - dom.start;
  const factor = ev.deltaY < 0 ? 0.82 : 1.22;
  const nextSpan = Math.max(1, Math.min(fullDomain.value.end - fullDomain.value.start, span * factor));
  const anchor = overviewRatio(ev);
  const anchorT = dom.start + anchor * span;
  let start = anchorT - anchor * nextSpan;
  let end = start + nextSpan;
  const full = fullDomain.value;
  if (start < full.start) {
    start = full.start;
    end = start + nextSpan;
  }
  if (end > full.end) {
    end = full.end;
    start = Math.max(full.start, end - nextSpan);
  }
  domain.value = { start, end };
}

function clearOverviewRange() {
  selection.value = null;
  domain.value = null;
}

onMounted(() => {
  const el = scroller.value;
  if (el && typeof ResizeObserver !== "undefined") {
    resizeObserver = new ResizeObserver(() => {
      // Hidden tabs (v-show) report 0 height; keep the last real viewport so
      // reopening the panel doesn't render an empty window.
      if (el.clientHeight > 0) viewportH.value = el.clientHeight;
    });
    resizeObserver.observe(el);
  }
});

onBeforeUnmount(() => {
  resizeObserver?.disconnect();
});
</script>

<template>
  <div class="flex-1 min-h-0 flex flex-col overflow-hidden bg-surface text-ink">
    <!-- Toolbar -->
    <div class="flex-none px-2.5 pt-2 pb-1.5 border-0 border-b border-solid border-line flex flex-col gap-1.5">
      <div class="flex items-center gap-1.5 min-w-0">
        <Icon icon="lucide:route" :width="14" :height="14" class="flex-none text-ink-2" />
        <span class="text-[12px] fw-600 truncate">调用轨迹</span>
        <span
          v-if="usingLog"
          class="px-1.5 py-[1px] rounded-full bg-accent-soft text-accent-text text-[9.5px] fw-500 flex-none"
          :title="logMeta?.model ? `模型 ${logMeta.model}` : `${logBadge}`"
        >
          {{ logBadge }}
        </span>
        <span v-else class="px-1.5 py-[1px] rounded-full bg-surface-2 text-ink-3 text-[9.5px] flex-none">ACP</span>
        <span v-if="stats" class="ml-auto text-[10px] font-mono text-ink-3 flex-none tabular-nums truncate">
          {{ stats.turns }}T · {{ stats.calls }}C · {{ fmtDuration(stats.durationMs) }}<template v-if="stats.contextUsed !== undefined"> · {{ fmtTokens(stats.contextUsed) }}<template v-if="stats.contextSize">/{{ fmtTokens(stats.contextSize) }}</template> ctx</template><template v-if="stats.costUsd !== undefined"> · ${{ stats.costUsd.toFixed(4) }}</template><template v-if="stats.credits !== undefined"> · {{ stats.credits.toFixed(2) }} cr</template>
        </span>
      </div>
      <div class="flex items-center gap-1.5">
        <div class="relative flex-1 min-w-0">
          <Icon
            icon="lucide:search"
            :width="12"
            :height="12"
            class="absolute left-2 top-1/2 -translate-y-1/2 text-ink-3 pointer-events-none"
          />
          <input
            v-model="query"
            type="text"
            placeholder="搜索轨迹…"
            class="w-full h-[27px] pl-7 pr-6 rounded-[7px] border border-solid border-line bg-surface-2 text-[11.5px] text-ink outline-none placeholder:text-ink-3 focus:border-line-strong transition-colors duration-120"
          />
          <button
            v-if="query"
            type="button"
            class="absolute right-1.5 top-1/2 -translate-y-1/2 inline-grid place-items-center w-[16px] h-[16px] border-0 p-0 rounded-full bg-transparent text-ink-3 cursor-pointer hover:bg-hover hover:text-ink"
            aria-label="清空搜索"
            @click="query = ''"
          >
            <Icon icon="lucide:x" :width="10" :height="10" />
          </button>
        </div>
        <Dropdown :menu="sourceMenu" :trigger="['click']" placement="bottomRight">
          <button
            type="button"
            class="h-[27px] px-2 inline-flex items-center gap-1 rounded-[7px] border border-solid border-line bg-surface-2 text-[11px] text-ink-2 cursor-pointer hover:bg-hover transition-colors duration-120 flex-none max-w-[112px]"
            aria-label="按来源筛选"
          >
            <span class="truncate">{{ activeSourceLabel }}</span>
            <Icon icon="lucide:chevron-down" :width="10" :height="10" class="opacity-50 flex-none" />
          </button>
        </Dropdown>
      </div>
      <div class="flex items-center gap-1 text-[10.5px] text-ink-3">
        <button
          type="button"
          :disabled="!visibleTurnIndices.length"
          class="inline-flex items-center gap-1 px-1.5 py-[2px] rounded-[5px] border border-solid cursor-pointer transition-colors duration-120 disabled:opacity-40 disabled:cursor-default"
          :class="allTurnsCollapsed ? 'border-line-strong bg-active text-ink' : 'border-transparent bg-transparent hover:bg-hover'"
          @click="toggleAllTurns"
        >
          <Icon :icon="allTurnsCollapsed ? 'lucide:chevrons-up-down' : 'lucide:chevrons-down-up'" :width="10" :height="10" />
          {{ allTurnsCollapsed ? "展开轮次" : "折叠轮次" }}
        </button>
        <button
          type="button"
          :disabled="!parentCallIds.length"
          class="inline-flex items-center gap-1 px-1.5 py-[2px] rounded-[5px] border border-solid cursor-pointer transition-colors duration-120 disabled:opacity-40 disabled:cursor-default"
          :class="allCallsCollapsed ? 'border-line-strong bg-active text-ink' : 'border-transparent bg-transparent hover:bg-hover'"
          @click="toggleAllCalls"
        >
          <Icon :icon="allCallsCollapsed ? 'lucide:chevrons-up-down' : 'lucide:chevrons-down-up'" :width="10" :height="10" />
          {{ allCallsCollapsed ? "展开子调用" : "折叠子调用" }}
        </button>
        <button
          v-if="selection || domain"
          type="button"
          class="px-1.5 py-[2px] rounded-[5px] border border-solid border-transparent bg-transparent hover:bg-hover cursor-pointer"
          @click="clearOverviewRange"
        >
          清除区间
        </button>
        <div class="ml-auto flex items-center gap-1">
          <button
            v-if="!following"
            type="button"
            class="inline-flex items-center gap-1 px-1.5 py-[2px] rounded-[5px] border border-solid border-line-strong bg-surface hover:bg-hover cursor-pointer text-ink-2"
            @click="resetFollowing"
          >
            <Icon icon="lucide:arrow-down" :width="10" :height="10" />
            最新
          </button>
          <button
            v-if="scrollTop > 4"
            type="button"
            class="inline-flex items-center gap-1 px-1.5 py-[2px] rounded-[5px] border border-solid border-transparent bg-transparent hover:bg-hover cursor-pointer"
            @click="scrollToTop"
          >
            <Icon icon="lucide:arrow-up" :width="10" :height="10" />
            顶部
          </button>
        </div>
      </div>
    </div>

    <!-- Timing overview -->
    <div
      ref="overview"
      class="flex-none relative h-[52px] border-0 border-b border-solid border-line bg-surface-2 select-none cursor-crosshair overflow-hidden"
      @pointerdown="onOverviewDown"
      @pointermove="onOverviewMove"
      @pointerup="onOverviewUp"
      @pointerleave="onOverviewUp"
      @wheel.prevent="onOverviewWheel"
      @contextmenu.prevent="clearOverviewRange"
    >
      <div class="absolute inset-y-0 left-1/4 w-px bg-line pointer-events-none" />
      <div class="absolute inset-y-0 left-1/2 w-px bg-line pointer-events-none" />
      <div class="absolute inset-y-0 left-3/4 w-px bg-line pointer-events-none" />
      <div
        v-for="bar in bars"
        :key="bar.id"
        class="absolute h-[6px] rounded-full pointer-events-none transition-[top] duration-120"
        :class="[
          bar.tone,
          bar.lane === 'other' ? 'top-[10px]' : 'top-[25px]',
          bar.selected ? 'ring-1 ring-ink' : '',
        ]"
        :style="{ left: `${bar.left}%`, width: `${bar.width}%` }"
      />
      <div
        v-if="selection"
        class="absolute inset-y-0 border-x border-solid border-ink-2 bg-active opacity-30 pointer-events-none"
        :style="{
          left: `${Math.max(0, Math.min(100, ((selection.start - activeDomain.start) / Math.max(1, activeDomain.end - activeDomain.start)) * 100))}%`,
          width: `${Math.max(0.5, ((selection.end - selection.start) / Math.max(1, activeDomain.end - activeDomain.start)) * 100)}%`,
        }"
      />
      <div
        v-if="hoverBar"
        class="absolute top-0 z-2 -translate-x-1/2 px-1.5 py-[2px] rounded-[6px] bg-surface-strong border border-solid border-line-strong shadow-pop text-[10px] text-ink whitespace-nowrap pointer-events-none"
        :style="{ left: `${Math.min(90, Math.max(10, hoverBar.x))}%` }"
      >
        {{ hoverBar.title }} · {{ hoverBar.duration || "运行中" }} · {{ hoverBar.clock }}
      </div>
      <div class="absolute bottom-[3px] left-2 right-2 flex items-center justify-between text-[8.5px] font-mono text-ink-3 pointer-events-none">
        <span>{{ fmtClock(activeDomain.start) }}</span>
        <span class="opacity-60">拖拽框选 / 滚轮缩放 / 右键重置</span>
        <span>{{ fmtClock(activeDomain.end) }}</span>
      </div>
    </div>

    <div class="flex-1 min-h-0 relative flex flex-col overflow-hidden">
    <!-- Inspector overlays the ledger so scroll position survives open/close -->
    <div
      v-if="selected"
      class="absolute inset-0 z-20 flex flex-col bg-surface"
    >
      <div class="flex-none flex items-center gap-1.5 px-2.5 py-2 border-0 border-b border-solid border-line bg-surface-2">
        <button
          type="button"
          class="inline-grid place-items-center w-[24px] h-[24px] border-0 rounded-[6px] bg-transparent text-ink-2 cursor-pointer hover:bg-hover"
          aria-label="返回轨迹列表"
          @click="closeInspector"
        >
          <Icon icon="lucide:arrow-left" :width="13" :height="13" />
        </button>
        <span
          class="w-[20px] h-[20px] rounded-[6px] bg-surface border border-solid border-line grid place-items-center flex-none"
          :class="recTone(selected)"
        >
          <Icon :icon="recIcon(selected)" :width="11" :height="11" />
        </span>
        <span class="min-w-0 truncate text-[11.5px] fw-600">{{ selected.kind === 'tool' || selected.kind === 'subtool' ? (selected.toolCall?.title || recTitle(selected)) : recTitle(selected) }}</span>
        <span v-if="selected.toolCall?.status" class="px-1.5 py-[1px] rounded-full bg-surface border border-solid border-line text-[9.5px] text-ink-3 flex-none">{{ selected.toolCall.status }}</span>
        <span class="ml-auto text-[10px] font-mono text-ink-3 flex-none tabular-nums">{{ fmtDuration(selected.durationMs) }}</span>
      </div>
      <div class="flex-none px-2.5 py-1.5 border-0 border-b border-solid border-line">
        <div class="inline-flex items-center gap-[2px] p-[2px] rounded-[8px] bg-surface-2 border border-solid border-line">
          <button
            v-for="tab in (['summary', 'input', 'output', 'timing'] as const)"
            :key="tab"
            type="button"
            class="px-2.5 py-[3px] rounded-[6px] border-0 text-[11px] cursor-pointer transition-colors duration-120"
            :class="inspectorTab === tab ? 'bg-surface text-ink fw-560 shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
            @click="inspectorTab = tab"
          >
            {{ { summary: '概述', input: '输入', output: '输出', timing: '时序' }[tab] }}
          </button>
        </div>
      </div>
      <div class="flex-1 min-h-0 overflow-auto px-2.5 py-2.5 text-[11.5px] leading-[1.65]">
        <template v-if="inspectorTab === 'summary'">
          <div
            v-if="selected.text"
            class="whitespace-pre-wrap break-words text-ink"
            :class="selected.kind === 'system' || selected.kind === 'context' ? 'font-mono text-[10.5px] leading-[1.7] text-ink-2' : ''"
          >{{ selected.text }}</div>
          <div v-else-if="selected.kind === 'plan'" class="flex flex-col gap-1">
            <div v-for="(entry, i) in selected.plan ?? []" :key="i" class="flex items-start gap-1.5">
              <span class="text-ink-3 font-mono">{{ i + 1 }}.</span>
              <span>{{ entry.content }}</span>
            </div>
          </div>
          <div v-else-if="selected.permission" class="flex flex-col gap-1">
            <div>状态：{{ selected.permission.resolved ? (selected.permission.resolved.optionId ? `已选择 ${selected.permission.resolved.optionId}` : "已拒绝") : "等待确认" }}</div>
            <div v-for="opt in selected.permission.options" :key="opt.optionId" class="text-ink-2">
              · {{ opt.name }} <span class="font-mono text-ink-3">({{ opt.optionId }})</span>
            </div>
          </div>
          <div v-else class="text-ink-2">{{ recSummary(selected) || "暂无摘要" }}</div>
        </template>
        <pre v-else-if="inspectorTab === 'input'" class="m-0 p-2.5 rounded-[8px] bg-surface-2 border border-solid border-line whitespace-pre-wrap break-all font-mono text-[11px] leading-[1.65] text-ink-2">{{ pretty(selected.toolCall?.rawInput) || "无输入" }}</pre>
        <pre v-else-if="inspectorTab === 'output'" class="m-0 p-2.5 rounded-[8px] bg-surface-2 border border-solid border-line whitespace-pre-wrap break-all font-mono text-[11px] leading-[1.65] text-ink-2">{{ pretty(selected.toolCall?.rawOutput ?? selected.toolCall?.content) || "无输出" }}</pre>
        <div v-else class="grid grid-cols-[56px_1fr] gap-x-2 gap-y-1.5 text-[11px]">
          <span class="text-ink-3">开始</span>
          <span class="font-mono text-ink-2">{{ new Date(selected.startedAt).toLocaleString("zh-CN", { hour12: false }) }}</span>
          <template v-if="selected.endedAt">
            <span class="text-ink-3">结束</span>
            <span class="font-mono text-ink-2">{{ new Date(selected.endedAt).toLocaleString("zh-CN", { hour12: false }) }}</span>
          </template>
          <span class="text-ink-3">耗时</span>
          <span class="font-mono text-ink-2">{{ fmtDuration(selected.durationMs) || "进行中" }}</span>
          <template v-if="selected.toolCall?.toolCallId">
            <span class="text-ink-3">ID</span>
            <span class="font-mono text-ink-2 break-all">{{ selected.toolCall.toolCallId }}</span>
          </template>
          <template v-if="selected.toolCall?.status">
            <span class="text-ink-3">状态</span>
            <span class="font-mono text-ink-2">{{ selected.toolCall.status }}</span>
          </template>
          <template v-if="stats?.contextUsed !== undefined">
            <span class="text-ink-3">上下文</span>
            <span class="font-mono text-ink-2">{{ stats.contextUsed }}<template v-if="stats.contextSize"> / {{ stats.contextSize }}</template> tokens</span>
          </template>
          <template v-if="stats?.costUsd !== undefined">
            <span class="text-ink-3">累计费用</span>
            <span class="font-mono text-ink-2">${{ stats.costUsd.toFixed(4) }}</span>
          </template>
          <template v-if="stats?.credits !== undefined">
            <span class="text-ink-3">额度消耗</span>
            <span class="font-mono text-ink-2">{{ stats.credits.toFixed(2) }} credits</span>
          </template>
          <template v-if="stats?.totalTokens">
            <span class="text-ink-3">Token</span>
            <span class="font-mono text-ink-2">{{ stats.inputTokens ?? 0 }} in / {{ stats.outputTokens ?? 0 }} out / {{ stats.totalTokens }} total</span>
          </template>
        </div>
      </div>
    </div>

    <!-- Turn-aware ledger -->
      <!-- Virtual sticky Turn header: shown once the real header scrolls out -->
      <div
        v-if="stickyTurn"
        class="absolute inset-x-0 top-0 flex items-center gap-1.5 px-2.5 border-0 border-b border-solid border-line-strong bg-surface-2 hover:bg-hover cursor-pointer z-[2]"
        :style="{ height: `${ROW_H}px` }"
        @click="toggleTurn(stickyTurn.turnIndex)"
      >
        <button
          type="button"
          class="inline-grid place-items-center w-[18px] h-[18px] border-0 p-0 rounded-[4px] bg-transparent text-ink-3 cursor-pointer hover:bg-hover"
          :aria-label="collapsedTurns.has(stickyTurn.turnIndex) ? '展开轮次' : '折叠轮次'"
          @click.stop="toggleTurn(stickyTurn.turnIndex)"
        >
          <Icon :icon="collapsedTurns.has(stickyTurn.turnIndex) ? 'lucide:chevron-right' : 'lucide:chevron-down'" :width="12" :height="12" />
        </button>
        <span class="w-[6px] h-[6px] rounded-full bg-ink-2 opacity-60 flex-none" />
        <span class="text-[11px] fw-650 tracking-[0.02em] text-ink uppercase">{{ stickyTurn.label }}</span>
        <span
          v-if="stickyTurn.durationMs !== undefined"
          class="ml-auto px-1.5 py-[1px] rounded-[4px] bg-surface border border-solid border-line text-[10px] font-mono text-ink-3 tabular-nums"
        >
          {{ fmtDuration(stickyTurn.durationMs) }}
        </span>
      </div>
      <div
        ref="scroller"
        class="flex-1 min-h-0 overflow-y-auto overflow-x-hidden"
        @scroll="onScroll"
      >
      <div v-if="!rows.length" class="h-full flex flex-col items-center justify-center gap-2 px-6 text-center text-ink-3 text-[12px]">
        <Icon :icon="hasFilter ? 'lucide:search-x' : 'lucide:route'" :width="22" :height="22" class="opacity-40" />
        <span>{{ hasFilter ? "没有匹配的记录" : "当前对话暂无调用轨迹" }}</span>
        <button
          v-if="hasFilter"
          type="button"
          class="px-2.5 py-1 rounded-[7px] border border-solid border-line bg-surface text-[11px] text-ink-2 cursor-pointer hover:bg-hover transition-colors duration-120"
          @click="clearFilters"
        >
          清除筛选
        </button>
      </div>
      <div v-else :style="{ height: `${rows.length * ROW_H}px`, position: 'relative' }">
        <div :style="{ transform: `translateY(${visible.start * ROW_H}px)` }">
        <div
          v-for="row in visible.items"
          :key="row.id"
          class="relative flex items-center gap-1.5 px-2.5 border-0 border-b border-solid"
          :style="{ height: `${ROW_H}px` }"
          :class="rowClasses(row)"
          @click="selectRow(row)"
        >
          <span
            v-if="row.type === 'record'"
            class="absolute left-0 top-[7px] bottom-[7px] w-[2px] rounded-full pointer-events-none transition-opacity duration-120"
            :class="selectedId === row.id ? 'bg-accent opacity-100' : 'bg-ink-3 opacity-0 group-hover:opacity-40'"
          />
          <template v-if="row.type === 'turn'">
            <button
              type="button"
              class="inline-grid place-items-center w-[18px] h-[18px] border-0 p-0 rounded-[4px] bg-transparent text-ink-3 cursor-pointer hover:bg-hover"
              :aria-label="collapsedTurns.has(row.turnIndex) ? '展开轮次' : '折叠轮次'"
              @click.stop="toggleTurn(row.turnIndex)"
            >
              <Icon :icon="collapsedTurns.has(row.turnIndex) ? 'lucide:chevron-right' : 'lucide:chevron-down'" :width="12" :height="12" />
            </button>
            <span class="w-[6px] h-[6px] rounded-full bg-ink-2 opacity-60 flex-none" />
            <span class="text-[11px] fw-650 tracking-[0.02em] text-ink uppercase">{{ row.label }}</span>
            <span
              v-if="row.durationMs !== undefined"
              class="ml-auto px-1.5 py-[1px] rounded-[4px] bg-surface border border-solid border-line text-[10px] font-mono text-ink-3 tabular-nums"
            >
              {{ fmtDuration(row.durationMs) }}
            </span>
          </template>
          <template v-else-if="row.record">
            <span
              class="w-[18px] flex-none flex justify-center"
              :class="row.record.kind === 'subtool' ? 'ml-3' : ''"
            >
              <Icon
                :icon="recIcon(row.record)"
                :width="12"
                :height="12"
                :class="recTone(row.record)"
              />
            </span>
            <span class="text-[10.5px] font-mono fw-560 text-ink-2 flex-none max-w-[38%] truncate">{{ row.label }}</span>
            <span class="min-w-0 flex-1 truncate text-[11.5px] text-ink-3">{{ recSummary(row.record) }}</span>
            <span
              v-if="row.record.kind === 'tool' && subCallCount(row.record.toolCall?.toolCallId) > 0"
              class="text-[10px] text-ink-3 flex-none"
            >
              +{{ subCallCount(row.record.toolCall?.toolCallId) }} 子调用
            </span>
            <span class="text-[10px] font-mono text-ink-3 flex-none tabular-nums">{{ fmtDuration(row.durationMs) }}</span>
            <button
              v-if="row.record.kind === 'tool' && subCallCount(row.record.toolCall?.toolCallId) > 0"
              type="button"
              class="inline-grid place-items-center w-[16px] h-[16px] border-0 p-0 rounded-[4px] bg-transparent text-ink-3 cursor-pointer hover:bg-active"
              :title="collapsedCalls.has(row.record.toolCall?.toolCallId ?? '') ? '展开子调用' : '折叠子调用'"
              @click.stop="row.record.toolCall?.toolCallId && toggleCall(row.record.toolCall.toolCallId)"
            >
              <Icon :icon="collapsedCalls.has(row.record.toolCall?.toolCallId ?? '') ? 'lucide:chevron-right' : 'lucide:chevron-down'" :width="10" :height="10" />
            </button>
          </template>
        </div>
        </div>
      </div>
      </div>
    </div>
  </div>
</template>
