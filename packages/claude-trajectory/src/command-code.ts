// Parses Command Code session JSONL logs (Pi-shaped session/message rows with
// Anthropic-style content blocks and `message.meta.source`).
import {
  TrajectoryBuilder,
  blockText,
  parseJsonLine,
  toMs,
  type Json,
} from "./builder";
import type { ClaudeTrajectory } from "./types";

function toolResultText(content: unknown): string {
  return blockText(content);
}

function addUsage(b: TrajectoryBuilder, turn: ReturnType<TrajectoryBuilder["currentTurn"]>, usage: Json | undefined): number {
  if (!usage || typeof usage !== "object") return 0;
  const input = typeof usage.inputTokens === "number" ? usage.inputTokens : 0;
  const output = typeof usage.outputTokens === "number" ? usage.outputTokens : 0;
  const cacheRead = typeof usage.cacheReadTokens === "number" ? usage.cacheReadTokens : 0;
  const cacheWrite = typeof usage.cacheWriteTokens === "number" ? usage.cacheWriteTokens : 0;
  b.addUsage(turn, "inputTokens", usage.inputTokens);
  b.addUsage(turn, "outputTokens", usage.outputTokens);
  b.addUsage(turn, "cacheReadTokens", usage.cacheReadTokens);
  b.addUsage(turn, "cacheWriteTokens", usage.cacheWriteTokens);
  if (typeof usage.totalTokens === "number" && usage.totalTokens > 0) {
    b.addUsage(turn, "totalTokens", usage.totalTokens);
  } else if (input || output || cacheRead || cacheWrite) {
    b.addUsage(turn, "totalTokens", input + output + cacheRead + cacheWrite);
  }
  const cost =
    typeof usage.costUsd === "number"
      ? usage.costUsd
      : typeof usage.cost === "number"
        ? usage.cost
        : typeof usage.cost?.total === "number"
          ? usage.cost.total
          : 0;
  return cost;
}

export function parseCommandCodeLines(lines: Iterable<string>): ClaudeTrajectory {
  const b = new TrajectoryBuilder("cc");
  let fallbackTime = Date.now();
  let runningCost = 0;

  for (const line of lines) {
    const row = parseJsonLine(line);
    if (!row) continue;
    const t = toMs(row.timestamp) || toMs(row.message?.timestamp) || toMs(row.message?.meta?.createdAt) || fallbackTime;
    if (t) fallbackTime = t;

    if (row.type === "session") {
      if (typeof row.id === "string") b.setMeta({ sessionId: row.id });
      if (typeof row.cwd === "string") b.setMeta({ cwd: row.cwd });
      continue;
    }
    if (row.type !== "message") continue;
    const msg = row.message as Json | undefined;
    if (!msg || typeof msg !== "object") continue;
    const role = String(msg.role ?? "");
    const source = typeof msg.meta?.source === "string" ? msg.meta.source : "";
    const blocks = Array.isArray(msg.content)
      ? msg.content
      : typeof msg.content === "string"
        ? [{ type: "text", text: msg.content }]
        : [];

    if (role === "user") {
      for (const block of blocks) {
        if (block?.type !== "tool_result") continue;
        const callId = String(block.tool_use_id ?? "");
        if (!callId) continue;
        b.resolveTool(callId, {
          status: block.is_error || block.isError ? "failed" : "completed",
          output: toolResultText(block.content),
          endedAt: t,
        });
      }
      const text = blocks
        .filter((block: Json) => block?.type === "text" && typeof block.text === "string")
        .map((block: Json) => block.text as string)
        .join("");
      if (!text) continue;
      if (source && source !== "user") {
        if (source !== "tool") b.addContext(t, text, source);
        continue;
      }
      b.addUser(t, text);
      continue;
    }

    if (role === "assistant") {
      if (typeof row.model === "string" && row.model) b.setMeta({ model: row.model });
      const turn = b.currentTurn(t);
      const step = b.currentStep(turn, t);
      let hasTool = false;
      for (const block of blocks) {
        if (!block || typeof block !== "object") continue;
        if (block.type === "thinking" && typeof block.thinking === "string") {
          b.addRecord(turn, step, {
            kind: "thought",
            startedAt: t,
            text: block.thinking,
            source: "assistant",
          });
        } else if (block.type === "text" && typeof block.text === "string") {
          if (block.text) {
            b.addRecord(turn, step, {
              kind: "assistant",
              startedAt: t,
              text: block.text,
              source: "assistant",
            });
          }
        } else if (block.type === "tool_use" || block.type === "tool_call") {
          hasTool = true;
          const id = String(block.id ?? block.toolCallId ?? b.rid());
          const name = String(block.name ?? "tool");
          b.addTool(
            t,
            {
              id,
              name,
              rawInput: block.input ?? block.arguments,
              startedAt: t,
            },
            turn,
          );
        }
      }
      const cost = addUsage(b, turn, row.usage as Json | undefined);
      if (cost > 0) {
        runningCost += cost;
        b.setUsage(turn, "costUsd", runningCost);
        b.setMeta({ totalCostUSD: runningCost });
      }
      const error = row.error ?? msg.meta?.error;
      if (error && typeof error === "object" && typeof error.message === "string") {
        b.addRecord(turn, step, {
          kind: "notice",
          startedAt: t,
          endedAt: t,
          text: error.message,
          level: "error",
          source: "notice",
        });
      }
      if (hasTool) b.breakStep(turn, t);
    }
  }
  if (runningCost > 0) b.setMeta({ totalCostUSD: runningCost });
  return b.finalize();
}

export function parseCommandCodeJsonl(text: string): ClaudeTrajectory {
  return parseCommandCodeLines(text.split(/\r?\n/));
}
