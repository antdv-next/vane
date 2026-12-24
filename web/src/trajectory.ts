// Projects a chat's HostEvent[] into a dsh-style trajectory: Turn -> Step ->
// Record. The same projection runs over live pushes and compacted archive
// events, so the right-hand trajectory panel looks identical while streaming
// and after a reload.
import type { HostEvent, PermissionOption, PlanEntry, ToolCall } from "./types";

export type TrajectoryRecordKind =
  | "user"
  | "assistant"
  | "thought"
  | "tool"
  | "subtool"
  | "permission"
  | "plan"
  | "notice"
  | "usage"
  | "system"
  | "context";

export interface TrajectoryRecord {
  id: string;
  kind: TrajectoryRecordKind;
  turnIndex: number;
  stepIndex: number;
  startedAt: number;
  endedAt?: number;
  durationMs?: number;
  text?: string;
  toolCall?: ToolCall;
  parentToolCallId?: string;
  permission?: {
    requestId: string;
    options: PermissionOption[];
    resolved?: { optionId: string | null; auto?: boolean };
  };
  plan?: PlanEntry[];
  usage?: Record<string, unknown>;
  level?: "info" | "warn" | "error";
  /** Source tag used by the toolbar's source filter. */
  source: string;
  status?: "pending" | "in_progress" | "completed" | "failed" | "resolved" | "rejected";
}

export interface TrajectoryStep {
  id: string;
  index: number;
  turnIndex: number;
  startedAt: number;
  endedAt?: number;
  recordIds: string[];
}

export interface TrajectoryTurn {
  id: string;
  index: number;
  startedAt: number;
  endedAt?: number;
  durationMs?: number;
  stopReason?: string;
  error?: string;
  usage?: Record<string, unknown>;
  steps: TrajectoryStep[];
  recordIds: string[];
}

export interface Trajectory {
  turns: TrajectoryTurn[];
  records: Record<string, TrajectoryRecord>;
  /** All record ids in chronological order. */
  order: string[];
  version: number;
}

let seq = 0;
const rid = () => `tr${++seq}`;

export function emptyTrajectory(): Trajectory {
  return { turns: [], records: {}, order: [], version: 0 };
}

function currentTurn(tr: Trajectory, t: number): TrajectoryTurn {
  const last = tr.turns[tr.turns.length - 1];
  if (last && !last.endedAt) return last;
  const turn: TrajectoryTurn = {
    id: rid(),
    index: tr.turns.length + 1,
    startedAt: t,
    steps: [],
    recordIds: [],
  };
  tr.turns.push(turn);
  return turn;
}

function currentStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
  const last = turn.steps[turn.steps.length - 1];
  if (last) return last;
  const step: TrajectoryStep = {
    id: rid(),
    index: turn.steps.length + 1,
    turnIndex: turn.index,
    startedAt: t,
    recordIds: [],
  };
  turn.steps.push(step);
  return step;
}

function nextStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
  const prev = turn.steps[turn.steps.length - 1];
  if (prev) prev.endedAt = t;
  const step: TrajectoryStep = {
    id: rid(),
    index: turn.steps.length + 1,
    turnIndex: turn.index,
    startedAt: t,
    recordIds: [],
  };
  turn.steps.push(step);
  return step;
}

function addRecord(
  tr: Trajectory,
  turn: TrajectoryTurn,
  step: TrajectoryStep,
  rec: Omit<TrajectoryRecord, "id" | "turnIndex" | "stepIndex">,
): TrajectoryRecord {
  const full: TrajectoryRecord = {
    ...rec,
    id: rid(),
    turnIndex: turn.index,
    stepIndex: step.index,
  };
  tr.records[full.id] = full;
  tr.order.push(full.id);
  turn.recordIds.push(full.id);
  step.recordIds.push(full.id);
  return full;
}

function lastRecord(tr: Trajectory, turn: TrajectoryTurn): TrajectoryRecord | undefined {
  const id = turn.recordIds[turn.recordIds.length - 1];
  return id ? tr.records[id] : undefined;
}

function stepHasTools(tr: Trajectory, step: TrajectoryStep): boolean {
  return step.recordIds.some((id) => {
    const k = tr.records[id]?.kind;
    return k === "tool" || k === "subtool";
  });
}

function terminalStatus(status?: string): boolean {
  return status === "completed" || status === "failed" || status === "cancelled";
}

function applyToolCall(tr: Trajectory, e: Extract<HostEvent, { type: "tool_call" | "tool_call_update" }>, t: number) {
  const turn = currentTurn(tr, t);
  const call = e.toolCall;
  const existingId = tr.order.find((id) => tr.records[id]?.toolCall?.toolCallId === call.toolCallId);
  const existing = existingId ? tr.records[existingId] : undefined;

  if (existing && existing.toolCall) {
    const merged: ToolCall = { ...existing.toolCall, ...call };
    const startedAt = merged.startedAt ?? existing.startedAt ?? t;
    const endedAt = merged.endedAt ?? (terminalStatus(merged.status) ? t : existing.endedAt);
    const durationMs =
      merged.durationMs ??
      (endedAt !== undefined ? Math.max(0, endedAt - startedAt) : undefined);
    existing.toolCall = {
      ...merged,
      startedAt,
      ...(endedAt !== undefined ? { endedAt } : {}),
      ...(durationMs !== undefined ? { durationMs } : {}),
    };
    existing.status = merged.status;
    existing.startedAt = startedAt;
    existing.endedAt = endedAt;
    existing.durationMs = durationMs;
    existing.source = `tool:${merged.kind || "tool"}`;
    if (merged.parentToolCallId) {
      existing.parentToolCallId = merged.parentToolCallId;
      existing.kind = "subtool";
    }
    return;
  }

  const step = stepHasTools(tr, currentStep(turn, t)) ? nextStep(turn, t) : currentStep(turn, t);
  const startedAt = call.startedAt ?? t;
  const endedAt = call.endedAt ?? (terminalStatus(call.status) ? t : undefined);
  const durationMs =
    call.durationMs ?? (endedAt !== undefined ? Math.max(0, endedAt - startedAt) : undefined);
  const parentToolCallId = call.parentToolCallId;
  addRecord(tr, turn, step, {
    kind: parentToolCallId ? "subtool" : "tool",
    startedAt,
    endedAt,
    durationMs,
    toolCall: {
      ...call,
      startedAt,
      ...(endedAt !== undefined ? { endedAt } : {}),
      ...(durationMs !== undefined ? { durationMs } : {}),
    } as ToolCall,
    parentToolCallId,
    source: `tool:${call.kind || "tool"}`,
    status: call.status,
  });
}

function applyTextLike(
  tr: Trajectory,
  kind: "assistant" | "thought",
  text: string,
  t: number,
) {
  if (!text) return;
  const turn = currentTurn(tr, t);
  const last = lastRecord(tr, turn);
  if (last && last.kind === kind && last.endedAt === undefined) {
    last.text = (last.text ?? "") + text;
    return;
  }
  if (kind === "assistant" && last?.kind === "thought" && last.endedAt === undefined) {
    closeRecord(last, t);
  }
  const step = stepHasTools(tr, currentStep(turn, t)) ? nextStep(turn, t) : currentStep(turn, t);
  addRecord(tr, turn, step, {
    kind,
    startedAt: t,
    text,
    source: "assistant",
  });
}

function closeRecord(rec: TrajectoryRecord, t: number) {
  rec.endedAt = t;
  rec.durationMs = Math.max(0, t - rec.startedAt);
  if (rec.toolCall) {
    rec.toolCall.endedAt = t;
    rec.toolCall.durationMs = rec.durationMs;
  }
}

function applyPermissionResolved(tr: Trajectory, requestId: string, optionId: string | null, auto?: boolean) {
  for (let i = tr.order.length - 1; i >= 0; i--) {
    const rec = tr.records[tr.order[i]];
    if (rec?.kind === "permission" && rec.permission?.requestId === requestId) {
      rec.permission.resolved = { optionId, auto };
      rec.status = optionId ? "resolved" : "rejected";
      return;
    }
  }
}

export function applyTrajectory(tr: Trajectory, events: HostEvent[]): void {
  for (const e of events) {
    const t = e.t ?? Date.now();
    switch (e.type) {
      case "user_message": {
        const prev = tr.turns[tr.turns.length - 1];
        if (prev && !prev.endedAt) {
          prev.endedAt = t;
          prev.durationMs = Math.max(0, t - prev.startedAt);
          prev.stopReason = "end_turn";
          for (const id of prev.recordIds) {
            const rec = tr.records[id];
            if (rec && rec.endedAt === undefined) closeRecord(rec, t);
          }
          const lastStep = prev.steps[prev.steps.length - 1];
          if (lastStep) lastStep.endedAt = t;
        }
        const turn = currentTurn(tr, t);
        const step = nextStep(turn, t);
        addRecord(tr, turn, step, {
          kind: "user",
          startedAt: t,
          text: e.blocks
            .filter((b): b is Extract<typeof b, { type: "text" }> => b.type === "text")
            .map((b) => b.text)
            .join(""),
          source: "user",
        });
        break;
      }
      case "thought_delta":
        applyTextLike(tr, "thought", e.text, t);
        break;
      case "message_delta":
        applyTextLike(tr, "assistant", e.text, t);
        break;
      case "tool_call":
      case "tool_call_update":
        applyToolCall(tr, e, t);
        break;
      case "plan": {
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        const last = lastRecord(tr, turn);
        if (last?.kind === "plan") {
          last.plan = e.entries;
          last.endedAt = t;
        } else {
          addRecord(tr, turn, step, {
            kind: "plan",
            startedAt: t,
            endedAt: t,
            plan: e.entries,
            source: "plan",
          });
        }
        break;
      }
      case "permission_request": {
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        const resolved = e.resolved
          ? { optionId: e.resolved.optionId, auto: e.resolved.auto }
          : undefined;
        addRecord(tr, turn, step, {
          kind: "permission",
          startedAt: t,
          endedAt: resolved ? t : undefined,
          toolCall: e.toolCall,
          permission: { requestId: e.requestId, options: e.options, resolved },
          source: "permission",
          status: resolved ? (resolved.optionId ? "resolved" : "rejected") : "pending",
        });
        break;
      }
      case "permission_resolved":
        applyPermissionResolved(tr, e.requestId, e.optionId, e.auto);
        break;
      case "usage": {
        const last = tr.turns[tr.turns.length - 1];
        if (last) last.usage = e.usage;
        break;
      }
      case "notice":
      case "agent_error": {
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        addRecord(tr, turn, step, {
          kind: "notice",
          startedAt: t,
          endedAt: t,
          text: e.type === "notice" ? e.text : e.message,
          level: e.type === "notice" ? e.level : "error",
          source: "notice",
        });
        break;
      }
      case "turn_end": {
        const turn = currentTurn(tr, t);
        turn.endedAt = t;
        turn.durationMs = e.durationMs ?? Math.max(0, t - turn.startedAt);
        turn.stopReason = e.stopReason;
        turn.error = e.error;
        if (e.usage) turn.usage = e.usage;
        const lastStep = turn.steps[turn.steps.length - 1];
        if (lastStep) lastStep.endedAt = t;
        for (const id of turn.recordIds) {
          const rec = tr.records[id];
          if (rec && rec.endedAt === undefined) closeRecord(rec, t);
        }
        break;
      }
      default:
        break;
    }
  }
  tr.version++;
}

export function buildTrajectory(events: HostEvent[]): Trajectory {
  const tr = emptyTrajectory();
  applyTrajectory(tr, events);
  return tr;
}

export interface TrajectoryStats {
  turns: number;
  calls: number;
  durationMs: number;
  inputTokens?: number;
  outputTokens?: number;
  totalTokens?: number;
  /** ACP usage_update: tokens currently in context / context window size. */
  contextUsed?: number;
  contextSize?: number;
  /** ACP usage_update: cumulative session cost in USD. */
  costUsd?: number;
  /** CodeBuddy rawUsage credit consumption. */
  credits?: number;
}

function usageNumber(usage: Record<string, unknown> | undefined, keys: string[]): number | undefined {
  if (!usage) return undefined;
  for (const key of keys) {
    const v = usage[key];
    if (typeof v === "number" && Number.isFinite(v)) return v;
  }
  return undefined;
}

export function trajectoryStats(tr: Trajectory): TrajectoryStats {
  let calls = 0;
  for (const id of tr.order) {
    const kind = tr.records[id]?.kind;
    if (kind === "tool" || kind === "subtool") calls++;
  }
  let inputTokens = 0;
  let outputTokens = 0;
  let totalTokens = 0;
  let hasTokenUsage = false;
  let contextUsed: number | undefined;
  let contextSize: number | undefined;
  let costUsd: number | undefined;
  let credits = 0;
  let hasCredits = false;
  for (const turn of tr.turns) {
    const u = turn.usage;
    if (!u) continue;
    const inp = usageNumber(u, ["inputTokens", "input_tokens"]);
    const out = usageNumber(u, ["outputTokens", "output_tokens"]);
    const tot = usageNumber(u, ["totalTokens", "total_tokens"]);
    if (inp !== undefined || out !== undefined || tot !== undefined) {
      hasTokenUsage = true;
      inputTokens += inp ?? 0;
      outputTokens += out ?? 0;
      totalTokens += tot ?? inp ?? out ?? 0;
    }
    const cw = u["contextWindow"] as Record<string, unknown> | undefined;
    const used = usageNumber(cw, ["used"]) ?? usageNumber(u, ["used"]);
    const size = usageNumber(cw, ["total", "size"]) ?? usageNumber(u, ["size"]);
    if (used !== undefined) contextUsed = used;
    if (size !== undefined) contextSize = size;
    const cost = usageNumber(u, ["costUsd", "totalCostUSD"]);
    if (cost !== undefined) costUsd = cost;
    const credit = usageNumber(u, ["credits", "credit"]);
    if (credit !== undefined) {
      hasCredits = true;
      credits += credit;
    }
  }
  const durationMs = tr.turns.reduce((sum, turn) => sum + (turn.durationMs ?? 0), 0);
  return {
    turns: tr.turns.length,
    calls,
    durationMs,
    inputTokens: hasTokenUsage ? inputTokens : undefined,
    outputTokens: hasTokenUsage ? outputTokens : undefined,
    totalTokens: hasTokenUsage ? totalTokens : undefined,
    contextUsed,
    contextSize,
    costUsd,
    credits: hasCredits ? credits : undefined,
  };
}
