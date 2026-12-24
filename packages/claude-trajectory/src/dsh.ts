// Parses DSH session logs (`session.v*.jsonl[.zstd]`).
import {
  TrajectoryBuilder,
  blockText,
  parseJsonArg,
  parseJsonLine,
  toMs,
  type Json,
} from "./builder";
import type { ClaudeTrajectory, TrajectoryTurn } from "./types";

function isErrorResult(data: Json): boolean {
  const msg = data.message as Json | undefined;
  if (msg?.isError || data.error) return true;
  const error = data.error;
  return Boolean(error && typeof error === "object");
}

export function parseDshLines(lines: Iterable<string>): ClaudeTrajectory {
  const rows: Json[] = [];
  for (const line of lines) {
    const row = parseJsonLine(line);
    if (row) rows.push(row);
  }

  const jobTimes = new Map<string, { startedAt?: number; finishedAt?: number }>();
  for (const row of rows) {
    if (row.type !== "job/registered" && row.type !== "job/settled") continue;
    const data = (row.data ?? {}) as Json;
    const callId = String(data.toolCall?.callId ?? "");
    if (!callId) continue;
    const entry = jobTimes.get(callId) ?? {};
    if (row.type === "job/registered" && typeof data.startedAt === "number") {
      entry.startedAt = data.startedAt;
    }
    if (row.type === "job/settled" && typeof data.finishedAt === "number") {
      entry.finishedAt = data.finishedAt;
    }
    jobTimes.set(callId, entry);
  }

  const b = new TrajectoryBuilder("dsh");
  const turnByNum = new Map<number, TrajectoryTurn>();
  let fallbackTime = Date.now();
  let contextWindow: number | undefined;

  for (const row of rows) {
    const t = toMs(row.time) || toMs(row.timestamp) || fallbackTime;
    if (t) fallbackTime = t;
    const data = (row.data ?? {}) as Json;

    switch (row.type) {
      case "session": {
        if (typeof data.id === "string") b.setMeta({ sessionId: data.id });
        if (typeof data.cwd === "string") b.setMeta({ cwd: data.cwd });
        break;
      }
      case "request/context": {
        if (typeof data.provider === "string" && typeof data.model === "string" && data.model) {
          b.setMeta({ model: data.model });
        } else if (typeof data.model === "string" && data.model) {
          b.setMeta({ model: data.model });
        }
        if (typeof data.contextWindow === "number" && data.contextWindow > 0) {
          contextWindow = data.contextWindow;
        }
        break;
      }
      case "request/header": {
        const config = data.header?.config as Json | undefined;
        if (typeof config?.model === "string" && config.model) b.setMeta({ model: config.model });
        break;
      }
      case "turn/start": {
        const num = typeof data.turn === "number" ? data.turn : undefined;
        if (num !== undefined && turnByNum.has(num)) break;
        const turn = b.beginTurn(t);
        if (num !== undefined) turnByNum.set(num, turn);
        break;
      }
      case "turn/end": {
        const num = typeof data.turn === "number" ? data.turn : undefined;
        const turn = num !== undefined ? turnByNum.get(num) : b.openTurn;
        if (!turn) break;
        const reason = typeof data.reason?.kind === "string" ? data.reason.kind : undefined;
        b.closeTurn(turn, t, reason);
        break;
      }
      case "step/start": {
        const num = typeof data.turn === "number" ? data.turn : undefined;
        const turn = (num !== undefined ? turnByNum.get(num) : undefined) ?? b.openTurn;
        if (!turn) break;
        const last = turn.steps[turn.steps.length - 1];
        if (!last) b.currentStep(turn, t);
        else if (last.recordIds.length) b.nextStep(turn, t);
        break;
      }
      case "system/message": {
        const num = typeof data.turn === "number" ? data.turn : undefined;
        const turn = (num !== undefined ? turnByNum.get(num) : undefined) ?? b.openTurn;
        const text = blockText(data.message?.content);
        if (text) b.addSystem(t, text, turn);
        break;
      }
      case "user/message": {
        const text = blockText(data.content);
        if (!text) break;
        const kind = typeof data.source?.kind === "string" ? data.source.kind : "user";
        if (kind === "user") {
          const turn = b.openTurn ?? b.beginTurn(t);
          const step = b.currentStep(turn, t);
          b.addRecord(turn, step, {
            kind: "user",
            startedAt: t,
            text,
            source: "user",
          });
        } else {
          b.addContext(t, text, "context");
        }
        break;
      }
      case "assistant/message": {
        const num = typeof data.turn === "number" ? data.turn : undefined;
        const turn = (num !== undefined ? turnByNum.get(num) : undefined) ?? b.currentTurn(t);
        const msg = (data.message ?? {}) as Json;
        const source = (msg.source ?? {}) as Json;
        if (typeof source.model === "string" && source.model) b.setMeta({ model: source.model });
        const usage = data.usage as Json | undefined;
        if (usage && typeof usage === "object") {
          b.addUsage(turn, "inputTokens", usage.inputTokens);
          b.addUsage(turn, "outputTokens", usage.outputTokens);
          b.addUsage(turn, "cacheReadTokens", usage.cacheReadTokens);
          if (typeof usage.totalTokens === "number" && usage.totalTokens > 0) {
            b.addUsage(turn, "totalTokens", usage.totalTokens);
          } else if (
            typeof usage.inputTokens === "number" ||
            typeof usage.outputTokens === "number" ||
            typeof usage.cacheReadTokens === "number"
          ) {
            const sum =
              (Number(usage.inputTokens) || 0) +
              (Number(usage.outputTokens) || 0) +
              (Number(usage.cacheReadTokens) || 0);
            b.addUsage(turn, "totalTokens", sum);
          }
          const used =
            typeof usage.totalTokens === "number"
              ? usage.totalTokens
              : (Number(usage.inputTokens) || 0) +
                (Number(usage.outputTokens) || 0) +
                (Number(usage.cacheReadTokens) || 0);
          if (used > 0) {
            const cw: Record<string, number> = { used };
            if (contextWindow !== undefined) cw.total = contextWindow;
            b.setUsage(turn, "contextWindow", cw);
          }
        }
        const blocks = Array.isArray(msg.content) ? msg.content : [];
        for (const block of blocks) {
          if (!block || typeof block !== "object") continue;
          if (block.type === "reasoning" && typeof block.text === "string") {
            b.addThought(t, block.text, undefined, turn);
          } else if (block.type === "text" && typeof block.text === "string") {
            if (block.text) b.addAssistant(t, block.text, turn);
          } else if (block.type === "tool-call" || block.type === "tool_call") {
            const id = String(block.id ?? block.callId ?? b.rid());
            const name = String(block.name ?? "tool");
            b.addTool(
              t,
              {
                id,
                name,
                rawInput: parseJsonArg(block.arguments ?? block.input),
                startedAt: t,
              },
              turn,
            );
          }
        }
        break;
      }
      case "tool/result": {
        const msg = (data.message ?? {}) as Json;
        const callId = String(msg.toolCallId ?? msg.source?.callId ?? data.callId ?? "");
        if (!callId) break;
        const timing = jobTimes.get(callId);
        const durationMs =
          timing?.startedAt !== undefined && timing?.finishedAt !== undefined
            ? Math.max(0, timing.finishedAt - timing.startedAt)
            : undefined;
        b.resolveTool(callId, {
          status: isErrorResult(data) ? "failed" : "completed",
          output: blockText(msg.content),
          endedAt: timing?.finishedAt ?? t,
          durationMs,
        });
        break;
      }
      default:
        break;
    }
  }

  for (const turn of b.tr.turns) {
    const cw = turn.usage?.contextWindow as Record<string, number> | undefined;
    if (cw && contextWindow !== undefined && cw.total === undefined) {
      cw.total = contextWindow;
    }
  }
  // tool/call rows duplicate the tool-call blocks in assistant/message.
  return b.finalize();
}

export function parseDshJsonl(text: string): ClaudeTrajectory {
  return parseDshLines(text.split(/\r?\n/));
}
