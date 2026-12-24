// Parses Grok CLI session updates (`updates.jsonl`), optionally preceded by
// synthetic `grok-summary` / `grok-system` header lines from the host.
import {
  TrajectoryBuilder,
  blockText,
  parseJsonLine,
  toMs,
  toolKind,
  type Json,
} from "./builder";
import type { ClaudeTrajectory, TrajectoryRecord, TrajectoryTurn } from "./types";

function chunkText(content: unknown): string {
  if (typeof content === "string") return content;
  if (Array.isArray(content)) return blockText(content);
  if (content && typeof content === "object") {
    const c = content as Json;
    if (typeof c.text === "string") return c.text;
    if (c.content !== undefined) return chunkText(c.content);
  }
  return "";
}

function toolContentText(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return chunkText(content);
  const parts: string[] = [];
  for (const item of content) {
    if (typeof item === "string") {
      parts.push(item);
      continue;
    }
    if (!item || typeof item !== "object") continue;
    if (item.type === "content" && item.content !== undefined) {
      const text = chunkText(item.content);
      if (text) parts.push(text);
    } else if (typeof item.text === "string") {
      parts.push(item.text);
    } else if (item.content !== undefined) {
      const text = chunkText(item.content);
      if (text) parts.push(text);
    } else if (item.type === "diff") {
      parts.push(`--- ${item.path ?? ""}\n+++ ${item.path ?? ""}\n${item.newText ?? ""}`);
    }
  }
  return parts.join("\n");
}

function updateTime(row: Json): number {
  for (const meta of [row._meta, row.params?._meta, row.update?._meta]) {
    if (meta && typeof meta === "object") {
      const ms = (meta as Json).agentTimestampMs;
      if (typeof ms === "number" && Number.isFinite(ms)) return ms;
    }
  }
  if (typeof row.timestamp_us === "number" && Number.isFinite(row.timestamp_us)) {
    return row.timestamp_us / 1000;
  }
  if (typeof row.timestamp === "number" && Number.isFinite(row.timestamp)) {
    return row.timestamp < 1e12 ? row.timestamp * 1000 : row.timestamp;
  }
  if (typeof row.timestamp === "string") return toMs(row.timestamp);
  return 0;
}

function isToolStatus(value: unknown): value is "pending" | "in_progress" | "completed" | "failed" {
  return value === "pending" || value === "in_progress" || value === "completed" || value === "failed";
}

interface PendingText {
  kind: "assistant" | "thought";
  text: string;
  startedAt: number;
  endedAt: number;
  turn: TrajectoryTurn;
}

export function parseGrokLines(lines: Iterable<string>): ClaudeTrajectory {
  const b = new TrajectoryBuilder("gx");
  const updateRows: Json[] = [];
  let systemPrompt = "";
  let summary: Json | undefined;

  for (const line of lines) {
    const row = parseJsonLine(line);
    if (!row) continue;
    if (row.type === "grok-summary") {
      summary = (row.summary ?? row) as Json;
      continue;
    }
    if (row.type === "grok-system") {
      if (typeof row.text === "string" && row.text.trim()) systemPrompt = row.text;
      continue;
    }
    updateRows.push(row);
  }

  if (summary) {
    const info = (summary.info ?? {}) as Json;
    const sessionId = info.id ?? summary.sessionId;
    if (typeof sessionId === "string" && sessionId) b.setMeta({ sessionId });
    const cwd = info.cwd ?? summary.cwd;
    if (typeof cwd === "string" && cwd) b.setMeta({ cwd });
    const model = summary.current_model_id ?? summary.model ?? info.model;
    if (typeof model === "string" && model) b.setMeta({ model });
  }

  let firstTime = 0;
  for (const row of updateRows) {
    const t = updateTime(row);
    if (t) {
      firstTime = t;
      break;
    }
  }
  if (!firstTime) firstTime = Date.now();
  if (systemPrompt) b.addSystem(firstTime, systemPrompt);

  let pendingUser: { text: string; startedAt: number } | null = null;
  let pendingText: PendingText | null = null;
  let fallbackTime = firstTime;

  const flushText = () => {
    if (!pendingText) return;
    const { kind, text, startedAt, endedAt, turn } = pendingText;
    pendingText = null;
    if (!text) return;
    const step = b.contentStep(turn, endedAt);
    b.addRecord(turn, step, {
      kind,
      startedAt,
      endedAt,
      durationMs: Math.max(0, endedAt - startedAt),
      text,
      source: "assistant",
    });
  };

  const flushUser = () => {
    if (!pendingUser) return;
    const { text, startedAt } = pendingUser;
    pendingUser = null;
    if (text) b.addUser(startedAt, text);
  };

  const flushAll = () => {
    flushUser();
    flushText();
  };

  for (const row of updateRows) {
    const method = typeof row.method === "string" ? row.method : "";
    if (method && !method.endsWith("session/update")) continue;
    const t = updateTime(row) || fallbackTime;
    if (t) fallbackTime = t;
    const params = (row.params ?? {}) as Json;
    const update = (params.update ?? row.update ?? params) as Json;
    if (!update || typeof update !== "object") continue;
    const kind = String(update.sessionUpdate ?? update.type ?? update.kind ?? "");
    if (!kind) continue;

    if (kind === "user_message_chunk") {
      const text = chunkText(update.content ?? update.text);
      if (!text) continue;
      if (pendingText) flushText();
      if (!pendingUser) pendingUser = { text: "", startedAt: t };
      pendingUser.text += text;
      continue;
    }

    if (kind === "agent_message_chunk" || kind === "thought_chunk" || kind === "agent_thought_chunk") {
      const text = chunkText(update.content ?? update.text);
      if (!text) continue;
      const textKind = kind === "agent_message_chunk" ? "assistant" : "thought";
      flushUser();
      if (pendingText && pendingText.kind !== textKind) flushText();
      if (!pendingText) {
        const turn = b.openTurn ?? b.currentTurn(t);
        pendingText = { kind: textKind, text: "", startedAt: t, endedAt: t, turn };
      }
      pendingText.text += text;
      pendingText.endedAt = t;
      continue;
    }

    if (kind === "usage_update") {
      const turn = pendingText?.turn ?? b.openTurn ?? b.lastTurn;
      if (!turn) continue;
      const used = typeof update.used === "number" ? update.used : undefined;
      const size = typeof update.size === "number" ? update.size : undefined;
      if (used !== undefined || size !== undefined) {
        const cw: Record<string, number> = {};
        if (used !== undefined) cw.used = used;
        if (size !== undefined) cw.total = size;
        b.setUsage(turn, "contextWindow", cw);
      }
      const cost =
        typeof update.cost === "number"
          ? update.cost
          : typeof update.cost?.amount === "number"
            ? update.cost.amount
            : undefined;
      if (cost !== undefined) {
        b.setUsage(turn, "costUsd", cost);
        b.setMeta({ totalCostUSD: cost });
      }
      continue;
    }

    if (
      kind === "available_commands_update" ||
      kind === "current_mode_update" ||
      kind === "session_info_update" ||
      kind === "config_option_update"
    ) {
      continue;
    }

    flushAll();

    if (kind === "tool_call" || kind === "tool_call_update") {
      const callId = String(update.toolCallId ?? update.tool_call_id ?? update.callId ?? "");
      if (!callId) continue;
      const turn = b.openTurn ?? b.currentTurn(t);
      const title = String(update.title ?? update.name ?? update.tool ?? "tool");
      const status = isToolStatus(update.status) ? update.status : undefined;
      const rawInput = update.rawInput ?? update.input;
      const rawOutput =
        update.rawOutput !== undefined
          ? update.rawOutput
          : update.content !== undefined
            ? toolContentText(update.content)
            : undefined;
      const existing = b.getTool(callId);
      if (existing) {
        b.updateTool(t, callId, {
          ...(update.title || update.name || update.tool ? { name: title } : {}),
          ...(kind === "tool_call" && typeof update.kind === "string" && update.kind
            ? { kind: update.kind }
            : {}),
          ...(rawInput !== undefined ? { rawInput } : {}),
          ...(rawOutput !== undefined && rawOutput !== "" ? { rawOutput } : {}),
          ...(status ? { status } : {}),
          endedAt: status === "completed" || status === "failed" ? t : undefined,
        });
      } else {
        b.toolStep(turn, t);
        b.addTool(
          t,
          {
            id: callId,
            name: title,
            kind: typeof update.kind === "string" && update.kind ? update.kind : toolKind(title),
            status: status ?? "in_progress",
            rawInput,
            rawOutput: rawOutput || undefined,
            startedAt: t,
          },
          turn,
        );
      }
      continue;
    }

    if (kind === "plan") {
      const entries = Array.isArray(update.entries)
        ? update.entries
        : Array.isArray(update.plan)
          ? update.plan
          : [];
      const turn = b.openTurn ?? b.currentTurn(t);
      const step = b.currentStep(turn, t);
      const lastId = turn.recordIds[turn.recordIds.length - 1];
      const last: TrajectoryRecord | undefined = lastId ? b.tr.records[lastId] : undefined;
      if (last?.kind === "plan") {
        last.plan = entries;
        last.endedAt = t;
        last.durationMs = Math.max(0, t - last.startedAt);
      } else {
        b.addRecord(turn, step, {
          kind: "plan",
          startedAt: t,
          endedAt: t,
          plan: entries,
          source: "plan",
        });
      }
      continue;
    }
  }

  flushUser();
  flushText();
  return b.finalize();
}

export function parseGrokJsonl(text: string): ClaudeTrajectory {
  return parseGrokLines(text.split(/\r?\n/));
}
