// Parses CodeBuddy Code's session JSONL into x-chat's trajectory model.
// Same output shape as parseClaudeJsonl so TrajectoryPanel can render both.
import type {
  ClaudeTrajectory,
  TrajectoryRecord,
  TrajectoryStep,
  TrajectoryTurn,
} from "./types";

type Json = Record<string, any>;

let seq = 0;
const rid = () => `cb${++seq}`;

/** CodeBuddy stores trace payloads as an outer JSON string that may be
 * truncated mid-message; unescape it without requiring valid trailing JSON. */
function unescapeLoose(s: string): string {
  let out = "";
  let i = 0;
  while (i < s.length) {
    const ch = s[i];
    if (ch !== "\\") {
      out += ch;
      i++;
      continue;
    }
    const n = s[i + 1];
    if (n === undefined) break;
    if (n === "n") { out += "\n"; i += 2; continue; }
    if (n === "r") { out += "\r"; i += 2; continue; }
    if (n === "t") { out += "\t"; i += 2; continue; }
    if (n === "b") { out += "\b"; i += 2; continue; }
    if (n === "f") { out += "\f"; i += 2; continue; }
    if (n === '"') { out += '"'; i += 2; continue; }
    if (n === "\\") { out += "\\"; i += 2; continue; }
    if (n === "u") {
      const hex = s.slice(i + 2, i + 6);
      if (/^[0-9a-fA-F]{4}$/.test(hex)) {
        out += String.fromCharCode(parseInt(hex, 16));
        i += 6;
        continue;
      }
    }
    out += n;
    i += 2;
  }
  return out;
}

/** Extract complete `role: "system"` message contents from a CodeBuddy trace
 * payload (`__WBTPREF` referenced file or full request JSON). */
export function extractCodebuddySystemPrompts(payload: string): string[] {
  let text = payload.trim();
  if (text.startsWith('"')) {
    text = unescapeLoose(text.slice(1, text.endsWith('"') ? text.length - 1 : text.length));
  }
  const msgs: string[] = [];
  let cursor = 0;
  while (true) {
    const roleIdx = text.indexOf('"role":"system"', cursor);
    if (roleIdx < 0) break;
    // Content may sit before role (real trace payloads) or after it (test / future shape).
    let start = -1;
    const before = text.lastIndexOf('"content":"', roleIdx);
    if (before >= 0 && !text.slice(before, roleIdx).includes("},")) {
      start = before + '"content":"'.length;
    } else {
      const after = text.indexOf('"content":"', roleIdx);
      if (after >= 0 && !text.slice(roleIdx, after).includes("},")) {
        start = after + '"content":"'.length;
      }
    }
    if (start < 0) {
      cursor = roleIdx + 1;
      continue;
    }
    let j = start;
    let esc = false;
    for (; j < text.length; j++) {
      const c = text[j];
      if (esc) { esc = false; continue; }
      if (c === "\\") { esc = true; continue; }
      if (c === '"') break;
    }
    if (j < text.length) {
      try {
        msgs.push(JSON.parse('"' + text.slice(start, j) + '"'));
      } catch {
        // skip malformed message
      }
    }
    cursor = roleIdx + 1;
  }
  return msgs;
}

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

function textBlocks(blocks: unknown): string {
  if (typeof blocks === "string") return blocks;
  if (!Array.isArray(blocks)) return "";
  return blocks
    .map((b) => (b && typeof b === "object" ? (b.text ?? "") : ""))
    .filter((v): v is string => typeof v === "string")
    .join("");
}

function parseJsonArg(raw: unknown): unknown {
  if (typeof raw !== "string") return raw;
  try {
    return JSON.parse(raw);
  } catch {
    return raw;
  }
}

function toolKind(name: string): string {
  const lower = name.toLowerCase();
  if (/^(read|view|readfile)$/.test(lower)) return "read";
  if (/^(edit|write|multiedit|replace|createfile)$/.test(lower)) return "edit";
  if (/^(bash|shell|execute|runcommand)$/.test(lower)) return "execute";
  if (/^(grep|glob|search|websearch|webfetch)$/.test(lower)) return "search";
  if (/^(task|agent|subagent)$/.test(lower)) return "think";
  return "tool";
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

function pickTokens(...values: unknown[]): number | undefined {
  let zero: number | undefined;
  for (const v of values) {
    if (typeof v !== "number" || !Number.isFinite(v)) continue;
    if (v > 0) return v;
    if (zero === undefined) zero = v;
  }
  return zero;
}

function mergeRawUsage(turn: TrajectoryTurn, raw: Json | undefined) {
  if (!raw || typeof raw !== "object") return;
  const u = (turn.usage ?? {}) as Record<string, unknown>;
  const add = (key: string, value: unknown) => {
    if (typeof value === "number" && Number.isFinite(value)) {
      u[key] = (Number(u[key]) || 0) + value;
    }
  };
  add("input_tokens", raw.prompt_tokens);
  add("output_tokens", raw.completion_tokens);
  add("total_tokens", raw.total_tokens);
  add(
    "cache_read_input_tokens",
    pickTokens(
      raw.cache_read_input_tokens,
      raw.cached_tokens,
      raw.prompt_tokens_details?.cached_tokens,
      raw.prompt_cache_hit_tokens,
    ),
  );
  add(
    "reasoning_tokens",
    pickTokens(raw.completion_thinking_tokens, raw.completion_tokens_details?.reasoning_tokens),
  );
  if (typeof raw.credit === "number") add("credits", raw.credit);
  const calls = Array.isArray(raw.model_calls) ? raw.model_calls : [];
  for (const call of calls) {
    if (typeof call?.time_to_first_token_ms === "number") {
      u.ttftMs = call.time_to_first_token_ms;
    }
    if (typeof call?.duration_ms === "number") {
      u.modelDurationMs = (Number(u.modelDurationMs) || 0) + call.duration_ms;
    }
  }
  turn.usage = u;
}

export function parseCodebuddyLines(lines: Iterable<string>): ClaudeTrajectory {
  const rows: Json[] = [];
  const results = new Map<string, { status: string; text: string; timestamp: number }>();

  for (const line of lines) {
    const row = parseLine(line);
    if (!row) continue;
    rows.push(row);
    if (row.type === "function_call_result" && row.callId) {
      results.set(String(row.callId), {
        status: String(row.status ?? "completed"),
        text: textBlocks(row.output?.text ?? row.output ?? row.content),
        timestamp: toMs(row.timestamp),
      });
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
  let fallbackTime = Date.now();

  for (const row of rows) {
    const t = toMs(row.timestamp) || fallbackTime;
    fallbackTime = t;
    if (row.sessionId && !tr.meta.sessionId) tr.meta.sessionId = String(row.sessionId);
    if (row.cwd && !tr.meta.cwd) tr.meta.cwd = String(row.cwd);

    switch (row.type) {
      case "message": {
        const role = String(row.role ?? "");
        const text = textBlocks(row.content);
        if (role === "user") {
          if (!text) break;
          const prev = tr.turns[tr.turns.length - 1];
          const startsNew = row.providerData?.startsNewUserRequest !== false;
          if (startsNew && prev && prev.endedAt === undefined) {
            prev.endedAt = t;
            prev.durationMs = Math.max(0, t - prev.startedAt);
          }
          const turn = currentTurn(tr, t);
          const step = nextStep(turn, t);
          addRecord(tr, turn, step, {
            kind: "user",
            startedAt: t,
            text,
            source: "user",
          });
        } else if (role === "assistant") {
          const turn = currentTurn(tr, t);
          const step = currentStep(turn, t);
          mergeRawUsage(turn, row.providerData?.rawUsage);
          const error = row.providerData?.error;
          if (text && !row.providerData?.skipRun) {
            addRecord(tr, turn, step, {
              kind: "assistant",
              startedAt: t,
              text,
              source: "assistant",
            });
          }
          if (error?.message) {
            addRecord(tr, turn, step, {
              kind: "notice",
              startedAt: t,
              endedAt: t,
              text: String(error.message),
              level: "error",
              source: "notice",
            });
          }
        }
        break;
      }
      case "reasoning": {
        const text = textBlocks(row.rawContent) || textBlocks(row.content);
        if (!text) break;
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        const raw = row.providerData?.rawUsage;
        if (raw) mergeRawUsage(turn, raw);
        addRecord(tr, turn, step, {
          kind: "thought",
          startedAt: t,
          text,
          source: "assistant",
        });
        break;
      }
      case "function_call": {
        const turn = currentTurn(tr, t);
        const step = currentStep(turn, t);
        mergeRawUsage(turn, row.providerData?.rawUsage);
        const callId = String(row.callId ?? rid());
        const name = String(row.name ?? "tool");
        const result = results.get(callId);
        const status = result
          ? result.status === "failed" || result.status === "error"
            ? "failed"
            : "completed"
          : "in_progress";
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
            rawInput: parseJsonArg(row.arguments),
            rawOutput: result?.text,
            startedAt: t,
            endedAt,
            durationMs: endedAt !== undefined ? Math.max(0, endedAt - t) : undefined,
          },
          source: `tool:${name}`,
          status,
        });
        toolByCallId.set(callId, rec);
        break;
      }
      case "function_call_result": {
        // Already folded into the matching function_call via `results`.
        break;
      }
      case "context-usage": {
        const turn = currentTurn(tr, t);
        const used = typeof row.contextTokens === "number" ? row.contextTokens : undefined;
        if (used !== undefined) {
          turn.usage = { ...(turn.usage ?? {}), contextWindow: { used } };
        }
        const step = currentStep(turn, t);
        const cat = row.usageByCategory ?? {};
        const parts = Object.entries(cat)
          .filter(([, v]) => typeof v === "number" && v > 0)
          .map(([k, v]) => `${k} ${v}`);
        addRecord(tr, turn, step, {
          kind: "context",
          startedAt: t,
          endedAt: t,
          text: `上下文占用 ${used ?? "?"} tokens${parts.length ? `（${parts.join(" · ")}）` : ""}`,
          source: "context",
        });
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

function prependSystemPrompt(tr: ClaudeTrajectory, systemPrompt: string) {
  const turn = tr.turns[0];
  const step = turn?.steps[0];
  if (!turn || !step) return;
  const rec: TrajectoryRecord = {
    id: rid(),
    kind: "system",
    turnIndex: turn.index,
    stepIndex: step.index,
    startedAt: turn.startedAt,
    endedAt: turn.startedAt,
    text: systemPrompt,
    source: "system",
  };
  tr.records[rec.id] = rec;
  tr.order.unshift(rec.id);
  turn.recordIds.unshift(rec.id);
  step.recordIds.unshift(rec.id);
}

export function parseCodebuddyJsonl(
  text: string,
  opts?: { systemPrompt?: string },
): ClaudeTrajectory {
  const tr = parseCodebuddyLines(text.split(/\r?\n/));
  if (opts?.systemPrompt) prependSystemPrompt(tr, opts.systemPrompt);
  return tr;
}
