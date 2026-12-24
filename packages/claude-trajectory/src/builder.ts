// Shared trajectory construction helpers for the native agent log parsers.
import type {
  ClaudeSessionMeta,
  ClaudeTrajectory,
  TrajectoryRecord,
  TrajectoryStep,
  TrajectoryTurn,
} from "./types";

export type Json = Record<string, any>;

export function parseJsonLine(line: string): Json | null {
  if (!line.trim()) return null;
  try {
    const obj = JSON.parse(line);
    return obj && typeof obj === "object" && !Array.isArray(obj) ? (obj as Json) : null;
  } catch {
    return null;
  }
}

export function parseJsonLines(text: string): Json[] {
  const rows: Json[] = [];
  for (const line of text.split(/\r?\n/)) {
    const row = parseJsonLine(line);
    if (row) rows.push(row);
  }
  return rows;
}

export function toMs(ts: unknown): number {
  if (typeof ts === "number" && Number.isFinite(ts)) return ts;
  if (typeof ts === "string") {
    const trimmed = ts.trim();
    if (/^\d+$/.test(trimmed)) {
      const numeric = Number(trimmed);
      if (Number.isFinite(numeric)) return numeric;
    }
    const n = Date.parse(trimmed);
    if (Number.isFinite(n)) return n;
  }
  return 0;
}

export function parseJsonArg(raw: unknown): unknown {
  if (typeof raw !== "string") return raw;
  try {
    return JSON.parse(raw);
  } catch {
    return raw;
  }
}

export function blockText(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content
    .map((block) => {
      if (typeof block === "string") return block;
      if (!block || typeof block !== "object") return "";
      const b = block as Json;
      if (typeof b.text === "string") return b.text;
      if (typeof b.thinking === "string") return b.thinking;
      if (typeof b.content === "string") return b.content;
      if (Array.isArray(b.content)) return blockText(b.content);
      return "";
    })
    .join("");
}

export function toolKind(name: string): string {
  const lower = name.toLowerCase();
  if (/^(read|notebookread|read_file|view_file|view|get_file_contents)$/.test(lower)) return "read";
  if (/^(edit|write|multiedit|notebookedit|replace|createfile|write_file|edit_file|apply_patch|str_replace_editor)$/.test(lower)) return "edit";
  if (/^(bash|powershell|shell|shell_command|execute|runcommand|exec_command|write_stdin|terminal)$/.test(lower)) return "execute";
  if (/^(grep|glob|search|websearch|web_search|webfetch|web_fetch|toolsearch|find|read_search)$/.test(lower)) return "search";
  if (/^(task|agent|subagent|todo_write|todo)$/.test(lower)) return "think";
  return "tool";
}

export interface ToolInput {
  id: string;
  name: string;
  kind?: string;
  status?: "pending" | "in_progress" | "completed" | "failed";
  rawInput?: unknown;
  rawOutput?: unknown;
  startedAt?: number;
  endedAt?: number;
  durationMs?: number;
  parentToolCallId?: string;
}

export interface ToolResultInput {
  status: "completed" | "failed";
  output?: unknown;
  endedAt?: number;
  durationMs?: number;
}

interface PendingContext {
  startedAt: number;
  text: string;
  kind: "context" | "system";
  source?: string;
}

export class TrajectoryBuilder {
  readonly tr: ClaudeTrajectory;
  private seq = 0;
  private toolByCallId = new Map<string, TrajectoryRecord>();
  private pendingToolResults = new Map<string, ToolResultInput>();
  private pendingContext: PendingContext[] = [];

  constructor(
    private readonly prefix: string,
    meta?: Partial<ClaudeSessionMeta>,
  ) {
    this.tr = {
      turns: [],
      records: {},
      order: [],
      version: 1,
      meta: { ...(meta ?? {}) },
    };
  }

  rid(): string {
    return `${this.prefix}${++this.seq}`;
  }

  get lastTurn(): TrajectoryTurn | undefined {
    return this.tr.turns[this.tr.turns.length - 1];
  }

  get openTurn(): TrajectoryTurn | undefined {
    const last = this.lastTurn;
    return last && last.endedAt === undefined ? last : undefined;
  }

  setMeta(meta: Partial<ClaudeSessionMeta>) {
    this.tr.meta = { ...this.tr.meta, ...meta };
  }

  addRecord(
    turn: TrajectoryTurn,
    step: TrajectoryStep,
    rec: Omit<TrajectoryRecord, "id" | "turnIndex" | "stepIndex">,
  ): TrajectoryRecord {
    const full: TrajectoryRecord = {
      ...rec,
      id: this.rid(),
      turnIndex: turn.index,
      stepIndex: step.index,
    };
    this.tr.records[full.id] = full;
    this.tr.order.push(full.id);
    turn.recordIds.push(full.id);
    step.recordIds.push(full.id);
    return full;
  }

  /** Start a new turn, closing any still-open previous turn at `t`. */
  beginTurn(t: number): TrajectoryTurn {
    const prev = this.openTurn;
    if (prev) this.closeTurn(prev, t);
    const turn: TrajectoryTurn = {
      id: this.rid(),
      index: this.tr.turns.length + 1,
      startedAt: t,
      steps: [],
      recordIds: [],
    };
    this.tr.turns.push(turn);
    return turn;
  }

  /** Return the current open turn, creating one if needed. */
  currentTurn(t: number): TrajectoryTurn {
    return this.openTurn ?? this.beginTurn(t);
  }

  closeTurn(turn: TrajectoryTurn, t: number, stopReason?: string) {
    if (turn.endedAt !== undefined) return;
    turn.endedAt = t;
    turn.durationMs = Math.max(0, t - turn.startedAt);
    if (stopReason) turn.stopReason = stopReason;
    const lastStep = turn.steps[turn.steps.length - 1];
    if (lastStep && lastStep.endedAt === undefined) lastStep.endedAt = t;
  }

  currentStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
    const last = turn.steps[turn.steps.length - 1];
    if (last) return last;
    return this.pushStep(turn, t);
  }

  nextStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
    const prev = turn.steps[turn.steps.length - 1];
    if (prev) prev.endedAt = t;
    return this.pushStep(turn, t);
  }

  private pushStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
    const step: TrajectoryStep = {
      id: this.rid(),
      index: turn.steps.length + 1,
      turnIndex: turn.index,
      startedAt: t,
      recordIds: [],
    };
    turn.steps.push(step);
    return step;
  }

  /** Close the current step and start an empty follower so subsequent output gets its own step. */
  breakStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
    const step = this.currentStep(turn, t);
    if (step.recordIds.length) {
      step.endedAt = t;
      return this.pushStep(turn, t);
    }
    return step;
  }

  private stepHasTools(turn: TrajectoryTurn, step: TrajectoryStep): boolean {
    return step.recordIds.some((id) => {
      const kind = this.tr.records[id]?.kind;
      return kind === "tool" || kind === "subtool";
    });
  }

  /** Step for text/thought output: tools already in the current step start a new step. */
  contentStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
    const step = this.currentStep(turn, t);
    return this.stepHasTools(turn, step) ? this.nextStep(turn, t) : step;
  }

  /** Step for a tool call: multiple tools in one step advance to a fresh step. */
  toolStep(turn: TrajectoryTurn, t: number): TrajectoryStep {
    const step = this.currentStep(turn, t);
    return this.stepHasTools(turn, step) ? this.nextStep(turn, t) : step;
  }

  /** Add a user prompt and start a fresh turn. */
  addUser(t: number, text: string): TrajectoryTurn {
    const turn = this.beginTurn(t);
    const step = this.nextStep(turn, t);
    this.flushPendingContext(turn, step);
    this.addRecord(turn, step, {
      kind: "user",
      startedAt: t,
      text,
      source: "user",
    });
    return turn;
  }

  addUserRecord(turn: TrajectoryTurn, t: number, text: string) {
    const step = this.nextStep(turn, t);
    this.flushPendingContext(turn, step);
    this.addRecord(turn, step, {
      kind: "user",
      startedAt: t,
      text,
      source: "user",
    });
  }

  addThought(t: number, text: string, durationMs?: number, turn?: TrajectoryTurn) {
    if (!text) return;
    const tTurn = turn ?? this.currentTurn(t);
    const step = this.currentStep(tTurn, t);
    this.addRecord(tTurn, step, {
      kind: "thought",
      startedAt: t,
      endedAt: durationMs !== undefined ? t + durationMs : undefined,
      durationMs,
      text,
      source: "assistant",
    });
  }

  addAssistant(t: number, text: string, turn?: TrajectoryTurn) {
    if (!text) return;
    const tTurn = turn ?? this.currentTurn(t);
    const step = this.currentStep(tTurn, t);
    this.addRecord(tTurn, step, {
      kind: "assistant",
      startedAt: t,
      text,
      source: "assistant",
    });
  }

  addSystem(t: number, text: string, turn?: TrajectoryTurn) {
    if (!text) return;
    if (!turn && !this.openTurn) {
      this.pendingContext.push({ startedAt: t, text, kind: "system" });
      return;
    }
    const tTurn = turn ?? this.currentTurn(t);
    const step = this.currentStep(tTurn, t);
    this.addRecord(tTurn, step, {
      kind: "system",
      startedAt: t,
      endedAt: t,
      text,
      source: "system",
    });
  }

  addContext(t: number, text: string, source = "context", turn?: TrajectoryTurn) {
    if (!text) return;
    if (!turn && !this.openTurn) {
      this.pendingContext.push({ startedAt: t, text, kind: "context", source });
      return;
    }
    const tTurn = turn ?? this.currentTurn(t);
    const step = this.currentStep(tTurn, t);
    this.addRecord(tTurn, step, {
      kind: "context",
      startedAt: t,
      endedAt: t,
      text,
      source,
    });
  }

  /** Buffer a context/system record to be emitted before the next user prompt. */
  queueContext(
    t: number,
    text: string,
    source = "context",
    kind: "context" | "system" = "context",
  ) {
    if (!text) return;
    this.pendingContext.push({ startedAt: t, text, kind, source });
  }

  private flushPendingContext(turn: TrajectoryTurn, step: TrajectoryStep) {
    for (const ctx of this.pendingContext) {
      this.addRecord(turn, step, {
        kind: ctx.kind,
        startedAt: ctx.startedAt,
        endedAt: ctx.startedAt,
        text: ctx.text,
        source: ctx.source ?? ctx.kind,
      });
    }
    this.pendingContext = [];
  }

  addNotice(t: number, text: string, level: "info" | "warn" | "error" = "info", turn?: TrajectoryTurn) {
    if (!text) return;
    const tTurn = turn ?? this.currentTurn(t);
    const step = this.currentStep(tTurn, t);
    this.addRecord(tTurn, step, {
      kind: "notice",
      startedAt: t,
      endedAt: t,
      text,
      level,
      source: "notice",
    });
  }

  addTool(t: number, tool: ToolInput, turn?: TrajectoryTurn): TrajectoryRecord {
    const tTurn = turn ?? this.currentTurn(t);
    const step = this.currentStep(tTurn, t);
    const startedAt = tool.startedAt ?? t;
    let status = tool.status ?? "in_progress";
    let endedAt = tool.endedAt;
    let rawOutput = tool.rawOutput;
    let durationMs = tool.durationMs;
    const pending = this.pendingToolResults.get(tool.id);
    if (pending) {
      this.pendingToolResults.delete(tool.id);
      status = pending.status;
      if (pending.output !== undefined) rawOutput = pending.output;
      if (pending.endedAt !== undefined) endedAt = pending.endedAt;
      if (pending.durationMs !== undefined) durationMs = pending.durationMs;
    }
    if (endedAt === undefined && (status === "completed" || status === "failed")) {
      endedAt = t;
    }
    if (durationMs === undefined && endedAt !== undefined) {
      durationMs = Math.max(0, endedAt - startedAt);
    }
    const rec = this.addRecord(tTurn, step, {
      kind: tool.parentToolCallId ? "subtool" : "tool",
      startedAt,
      endedAt,
      durationMs,
      parentToolCallId: tool.parentToolCallId,
      toolCall: {
        toolCallId: tool.id,
        title: tool.name,
        kind: tool.kind ?? toolKind(tool.name),
        status,
        rawInput: tool.rawInput,
        rawOutput,
        startedAt,
        endedAt,
        durationMs,
        parentToolCallId: tool.parentToolCallId,
      },
      source: `tool:${tool.name}`,
      status,
    });
    this.toolByCallId.set(tool.id, rec);
    return rec;
  }

  getTool(callId: string): TrajectoryRecord | undefined {
    return this.toolByCallId.get(callId);
  }

  updateTool(
    t: number,
    callId: string,
    patch: Partial<ToolInput> & { status?: "pending" | "in_progress" | "completed" | "failed" },
  ): TrajectoryRecord | undefined {
    const rec = this.toolByCallId.get(callId);
    if (!rec) return undefined;
    const call = rec.toolCall;
    if (!call) return undefined;
    if (patch.name) call.title = patch.name;
    if (patch.kind) call.kind = patch.kind;
    if (patch.rawInput !== undefined) call.rawInput = patch.rawInput;
    if (patch.rawOutput !== undefined) call.rawOutput = patch.rawOutput;
    if (patch.startedAt !== undefined) {
      call.startedAt = patch.startedAt;
      rec.startedAt = patch.startedAt;
    }
    if (patch.parentToolCallId) {
      call.parentToolCallId = patch.parentToolCallId;
      rec.parentToolCallId = patch.parentToolCallId;
      rec.kind = "subtool";
    }
    if (patch.status) {
      rec.status = patch.status;
      call.status = patch.status;
    }
    let endedAt = patch.endedAt ?? call.endedAt;
    if (endedAt === undefined && (rec.status === "completed" || rec.status === "failed")) {
      endedAt = t;
    }
    if (endedAt !== undefined) {
      const startedAt = call.startedAt ?? rec.startedAt;
      const durationMs = patch.durationMs ?? Math.max(0, endedAt - startedAt);
      rec.endedAt = endedAt;
      rec.durationMs = durationMs;
      call.endedAt = endedAt;
      call.durationMs = durationMs;
    } else if (patch.durationMs !== undefined) {
      rec.durationMs = patch.durationMs;
      call.durationMs = patch.durationMs;
    }
    rec.source = `tool:${call.title ?? "tool"}`;
    return rec;
  }

  resolveTool(callId: string, result: ToolResultInput): TrajectoryRecord | undefined {
    const rec = this.toolByCallId.get(callId);
    if (!rec) {
      this.pendingToolResults.set(callId, result);
      return undefined;
    }
    const endedAt = result.endedAt ?? rec.startedAt;
    rec.status = result.status;
    rec.endedAt = endedAt;
    rec.durationMs = result.durationMs ?? Math.max(0, endedAt - rec.startedAt);
    if (rec.toolCall) {
      if (result.output !== undefined) rec.toolCall.rawOutput = result.output;
      rec.toolCall.status = result.status;
      rec.toolCall.endedAt = endedAt;
      rec.toolCall.durationMs = rec.durationMs;
    }
    return rec;
  }

  /** Sum a numeric value into the turn's usage map. */
  addUsage(turn: TrajectoryTurn, key: string, value: unknown) {
    if (typeof value !== "number" || !Number.isFinite(value)) return;
    const usage = (turn.usage ?? {}) as Record<string, unknown>;
    usage[key] = (Number(usage[key]) || 0) + value;
    turn.usage = usage;
  }

  /** Set a (non-cumulative) value on the turn's usage map. */
  setUsage(turn: TrajectoryTurn, key: string, value: unknown) {
    if (value === undefined) return;
    const usage = (turn.usage ?? {}) as Record<string, unknown>;
    usage[key] = value;
    turn.usage = usage;
  }

  finalize(): ClaudeTrajectory {
    const tr = this.tr;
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
      let end = turn.startedAt;
      for (const id of turn.recordIds) {
        const rec = tr.records[id];
        if (!rec) continue;
        end = Math.max(end, rec.endedAt ?? rec.startedAt ?? 0);
      }
      if (turn.endedAt !== undefined && turn.endedAt > end) end = turn.endedAt;
      turn.endedAt = end;
      const explicitDuration = turn.durationMs;
      turn.durationMs =
        explicitDuration !== undefined ? Math.max(0, explicitDuration) : Math.max(0, end - turn.startedAt);
      const lastStep = turn.steps[turn.steps.length - 1];
      if (lastStep) lastStep.endedAt = end;
    }
    return tr;
  }
}

/** Insert a system-prompt record at the start of the first turn. */
export function prependSystemPrompt(builder: TrajectoryBuilder, systemPrompt: string) {
  const tr = builder.tr;
  const turn = tr.turns[0];
  const step = turn?.steps[0];
  if (!turn || !step) return;
  const rec: TrajectoryRecord = {
    id: builder.rid(),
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
