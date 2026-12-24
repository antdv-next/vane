// Parses Claude Code's append-only session JSONL into x-chat's trajectory
// model. Zero framework/runtime dependencies: input is text, output is data.
import type {
  ClaudeSessionMeta,
  ClaudeTrajectory,
  TrajectoryRecord,
  TrajectoryStep,
  TrajectoryTurn,
} from "./types";

type Json = Record<string, any>;

let seq = 0;
const rid = () => `cj${++seq}`;

function parseLine(line: string): Json | null {
  if (!line.trim()) return null;
  try {
    const obj = JSON.parse(line);
    return obj && typeof obj === "object" ? (obj as Json) : null;
  } catch {
    return null;
  }
}

function toMs(ts: unknown): number {
  if (typeof ts === "number" && Number.isFinite(ts)) return ts;
  if (typeof ts === "string") {
    const n = Date.parse(ts);
    if (Number.isFinite(n)) return n;
  }
  return 0;
}

function textOf(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content
    .map((block) => (block && typeof block === "object" ? (block.text ?? block.thinking ?? "") : ""))
    .filter((v): v is string => typeof v === "string")
    .join("");
}

function toolKind(name: string): string {
  const lower = name.toLowerCase();
  if (/^(read|notebookread)$/.test(lower)) return "read";
  if (/^(edit|write|notebookedit)$/.test(lower)) return "edit";
  if (/^(bash|powershell)$/.test(lower)) return "execute";
  if (/^(grep|glob|toolsearch)$/.test(lower)) return "search";
  if (/^(task|agent)$/.test(lower)) return "think";
  return "tool";
}

function contextKind(blob: Json, body: string): "context" | "system" | null {
  const role = typeof blob.role === "string" ? blob.role : "";
  if (role === "system") return "system";
  if (role !== "user") return null;
  if (body.trimStart().startsWith("<system-reminder>")) return "context";
  if (/CLAUDE\.md|You are Claude Code/i.test(body)) return "context";
  return null;
}

function addRecord(
  tr: ClaudeTrajectory,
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

function currentTurn(tr: ClaudeTrajectory, t: number): TrajectoryTurn {
  const last = tr.turns[tr.turns.length - 1];
  if (last && last.endedAt === undefined) return last;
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

function mergeUsage(turn: TrajectoryTurn, usage: Json | undefined) {
  if (!usage || typeof usage !== "object") return;
  const prev = (turn.usage ?? {}) as Record<string, unknown>;
  for (const key of [
    "input_tokens",
    "output_tokens",
    "cache_read_input_tokens",
    "cache_creation_input_tokens",
    "credits",
  ]) {
    if (typeof usage[key] === "number") {
      prev[key] = (Number(prev[key]) || 0) + usage[key];
    }
  }
  if (typeof usage.context_usage_ratio === "number") {
    prev.contextRatio = usage.context_usage_ratio;
  }
  turn.usage = prev;
}

export function parseClaudeLines(lines: Iterable<string>): ClaudeTrajectory {
  const rows: Json[] = [];
  const blobs = new Map<string, Json>();
  const requests = new Map<string, Json>();
  const toolResults = new Map<string, { text: string; isError: boolean; timestamp: number }>();

  for (const line of lines) {
    const row = parseLine(line);
    if (!row) continue;
    rows.push(row);
    if (row.type === "api-request-blob" && row.hash && row.message) {
      blobs.set(String(row.hash), row.message);
    } else if (row.type === "api-request" && row.id) {
      requests.set(String(row.id), row);
    } else if (row.type === "user" && Array.isArray(row.message?.content)) {
      for (const block of row.message.content) {
        if (block?.type === "tool_result" && block.tool_use_id) {
          toolResults.set(String(block.tool_use_id), {
            text: textOf(block.content),
            isError: Boolean(block.is_error),
            timestamp: toMs(row.timestamp),
          });
        }
      }
    }
  }

  const tr: ClaudeTrajectory = {
    turns: [],
    records: {},
    order: [],
    version: 1,
    meta: {},
  };
  const toolByCallId = new Map<string, TrajectoryRecord>();
  const pendingContext: { startedAt: number; text: string; kind: "context" | "system" }[] = [];
  const seenContext = new Set<string>();
  let fallbackTime = Date.now();

  for (const row of rows) {
    const t = toMs(row.timestamp) || fallbackTime;
    fallbackTime = t;
    if (row.sessionId && !tr.meta.sessionId) tr.meta.sessionId = String(row.sessionId);
    if (row.cwd && !tr.meta.cwd) tr.meta.cwd = String(row.cwd);

    switch (row.type) {
      case "api-request": {
        const params = row.params ?? {};
        if (typeof params.model === "string") tr.meta.model = params.model;
        const tail = Array.isArray(row.tail) ? row.tail : [];
        const lastTurn = tr.turns[tr.turns.length - 1];
        const openTurn = lastTurn && lastTurn.endedAt === undefined ? lastTurn : null;
        for (const hash of tail) {
          const key = String(hash);
          if (seenContext.has(key)) continue;
          const blob = blobs.get(key);
          if (!blob) continue;
          const body = textOf(blob.content ?? blob);
          if (!body) continue;
          const kind = contextKind(blob, body);
          if (!kind) continue;
          seenContext.add(key);
          if (openTurn) {
            const step = currentStep(openTurn, t);
            addRecord(tr, openTurn, step, {
              kind,
              startedAt: t,
              endedAt: t,
              text: body,
              source: kind,
            });
          } else {
            pendingContext.push({ startedAt: t, text: body, kind });
          }
        }
        break;
      }
      case "user": {
        const blocks = Array.isArray(row.message?.content)
          ? row.message.content
          : typeof row.message?.content === "string"
            ? [{ type: "text", text: row.message.content }]
            : [];
        const toolResultsHere = blocks.filter((b: Json) => b?.type === "tool_result");
        for (const result of toolResultsHere) {
          const rec = toolByCallId.get(String(result.tool_use_id));
          if (!rec) continue;
          const output = textOf(result.content) || toolResults.get(String(result.tool_use_id))?.text || "";
          rec.status = result.is_error ? "failed" : "completed";
          rec.endedAt = t;
          rec.durationMs = Math.max(0, t - rec.startedAt);
          if (rec.toolCall) {
            rec.toolCall.rawOutput = output;
            rec.toolCall.status = rec.status;
            rec.toolCall.endedAt = t;
            rec.toolCall.durationMs = rec.durationMs;
          }
        }
        const prompt = blocks
          .filter((b: Json) => b?.type === "text" && typeof b.text === "string")
          .map((b: Json) => b.text as string)
          .join("");
        if (!prompt || row.isMeta) break;
        const prev = tr.turns[tr.turns.length - 1];
        if (prev && prev.endedAt === undefined) {
          prev.endedAt = t;
          prev.durationMs = Math.max(0, t - prev.startedAt);
        }
        const turn = currentTurn(tr, t);
        const step = nextStep(turn, t);
        for (const ctx of pendingContext) {
          addRecord(tr, turn, step, {
            kind: ctx.kind,
            startedAt: ctx.startedAt,
            endedAt: ctx.startedAt,
            text: ctx.text,
            source: ctx.kind,
          });
        }
        pendingContext.length = 0;
        addRecord(tr, turn, step, {
          kind: "user",
          startedAt: t,
          text: prompt,
          source: "user",
        });
        break;
      }
      case "assistant": {
        const blocks = Array.isArray(row.message?.content) ? row.message.content : [];
        if (typeof row.message?.model === "string" && row.message.model) {
          tr.meta.model = row.message.model;
        }
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        mergeUsage(turn, row.message?.usage);
        const thinkingDuration =
          typeof row.thinkingDurationMs === "number" ? row.thinkingDurationMs : undefined;
        let hasTool = false;
        for (const block of blocks) {
          if (!block || typeof block !== "object") continue;
          if (block.type === "thinking" && typeof block.thinking === "string") {
            addRecord(tr, turn, step, {
              kind: "thought",
              startedAt: t,
              endedAt: thinkingDuration !== undefined ? t + thinkingDuration : undefined,
              durationMs: thinkingDuration,
              text: block.thinking,
              source: "assistant",
            });
          } else if (block.type === "text" && typeof block.text === "string") {
            addRecord(tr, turn, step, {
              kind: "assistant",
              startedAt: t,
              text: block.text,
              source: "assistant",
            });
          } else if (block.type === "tool_use") {
            hasTool = true;
            const callId = String(block.id ?? rid());
            const name = String(block.name ?? "tool");
            const result = toolResults.get(callId);
            const status = result ? (result.isError ? "failed" : "completed") : "in_progress";
            const endedAt = result?.timestamp;
            const rec = addRecord(tr, turn, step, {
              kind: "tool",
              startedAt: t,
              endedAt,
              durationMs: endedAt !== undefined ? Math.max(0, endedAt - t) : undefined,
              toolCall: {
                toolCallId: callId,
                title: name,
                kind: toolKind(name),
                status,
                rawInput: block.input,
                rawOutput: result?.text,
                startedAt: t,
                endedAt,
                durationMs: endedAt !== undefined ? Math.max(0, endedAt - t) : undefined,
              },
              source: `tool:${name}`,
              status,
            });
            toolByCallId.set(callId, rec);
          }
        }
        if (hasTool) {
          // Tools start a new step in the next assistant/text block.
          step.endedAt = t;
          turn.steps.push({
            id: rid(),
            index: turn.steps.length + 1,
            turnIndex: turn.index,
            startedAt: t,
            recordIds: [],
          });
        }
        break;
      }
      case "system": {
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        addRecord(tr, turn, step, {
          kind: "notice",
          startedAt: t,
          endedAt: t,
          text:
            typeof row.content === "string" && row.content.trim()
              ? row.content
              : String(row.subtype ?? "system"),
          level: "info",
          source: "notice",
        });
        break;
      }
      case "cost-state": {
        if (typeof row.totalCostUSD === "number") tr.meta.totalCostUSD = row.totalCostUSD;
        if (typeof row.totalDuration === "number") tr.meta.totalDuration = row.totalDuration;
        if (typeof row.totalToolDuration === "number") tr.meta.totalToolDuration = row.totalToolDuration;
        if (row.modelUsage) tr.meta.modelUsage = row.modelUsage;
        const turn = tr.turns[tr.turns.length - 1];
        if (turn) {
          turn.usage = {
            ...(turn.usage ?? {}),
            totalCostUSD: row.totalCostUSD,
            totalDuration: row.totalDuration,
            totalToolDuration: row.totalToolDuration,
          };
        }
        break;
      }
      default:
        break;
    }
  }

  for (const turn of tr.turns) {
    const stepIndexMap = new Map<number, number>();
    const steps: TrajectoryStep[] = [];
    for (const step of turn.steps) {
      if (!step.recordIds.length) continue;
      stepIndexMap.set(step.index, steps.length + 1);
      step.index = steps.length + 1;
      steps.push(step);
    }
    turn.steps = steps;
    for (const id of turn.recordIds) {
      const rec = tr.records[id];
      if (rec) rec.stepIndex = stepIndexMap.get(rec.stepIndex) ?? rec.stepIndex;
    }
    const end = Math.max(
      turn.startedAt,
      ...turn.recordIds.map((id) => tr.records[id]?.endedAt ?? tr.records[id]?.startedAt ?? 0),
    );
    turn.endedAt = end;
    turn.durationMs = Math.max(0, end - turn.startedAt);
    const lastStep = turn.steps[turn.steps.length - 1];
    if (lastStep) lastStep.endedAt = end;
  }
  return tr;
}

export function parseClaudeJsonl(text: string): ClaudeTrajectory {
  return parseClaudeLines(text.split(/\r?\n/));
}
