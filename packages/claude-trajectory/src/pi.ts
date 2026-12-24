// Parses Pi and Oh My Pi session JSONL files.
import {
  TrajectoryBuilder,
  blockText,
  parseJsonArg,
  parseJsonLine,
  toMs,
  type Json,
} from "./builder";
import type { ClaudeTrajectory, TrajectoryRecord } from "./types";

function durationMs(...values: unknown[]): number | undefined {
  for (const value of values) {
    if (typeof value === "number" && Number.isFinite(value) && value >= 0) {
      return Math.round(value);
    }
  }
  return undefined;
}

function toolOutputText(content: unknown): string {
  const text = blockText(content);
  if (text) return text;
  if (Array.isArray(content) && content.some((b) => b?.type === "image")) return "[image]";
  return "";
}

function addAssistantUsage(b: TrajectoryBuilder, turn: ReturnType<TrajectoryBuilder["currentTurn"]>, usage: Json | undefined): number {
  if (!usage || typeof usage !== "object") return 0;
  b.addUsage(turn, "inputTokens", usage.input);
  b.addUsage(turn, "outputTokens", usage.output);
  b.addUsage(turn, "cacheReadTokens", usage.cacheRead);
  b.addUsage(turn, "cacheWriteTokens", usage.cacheWrite);
  b.addUsage(turn, "reasoningTokens", usage.reasoning ?? usage.reasoningTokens);
  if (typeof usage.totalTokens === "number" && usage.totalTokens > 0) {
    b.addUsage(turn, "totalTokens", usage.totalTokens);
  } else {
    const parts = ["input", "output", "cacheRead", "cacheWrite"].map((k) => usage[k]);
    if (parts.some((v) => typeof v === "number")) {
      const sum = parts.reduce((n: number, v) => n + (typeof v === "number" ? v : 0), 0);
      b.addUsage(turn, "totalTokens", sum);
    }
  }
  const cost = usage.cost;
  const total = typeof cost === "number" ? cost : typeof cost?.total === "number" ? cost.total : 0;
  return total;
}

export function parsePiLines(lines: Iterable<string>): ClaudeTrajectory {
  const b = new TrajectoryBuilder("pi");
  let fallbackTime = Date.now();
  let runningCost = 0;
  let lastCommittedHead = "";
  const permissions = new Map<string, TrajectoryRecord>();

  for (const line of lines) {
    const row = parseJsonLine(line);
    if (!row) continue;
    const rowTime = toMs(row.timestamp);
    const msgTime = toMs(row.message?.timestamp);
    const t = rowTime || msgTime || fallbackTime;
    if (t) fallbackTime = t;

    switch (row.type) {
      case "session": {
        if (typeof row.id === "string") b.setMeta({ sessionId: row.id });
        if (typeof row.cwd === "string") b.setMeta({ cwd: row.cwd });
        break;
      }
      case "model_change": {
        const model = typeof row.modelId === "string" ? row.modelId : typeof row.model === "string" ? row.model : "";
        if (model) b.setMeta({ model });
        break;
      }
      case "message": {
        const msg = row.message as Json | undefined;
        if (!msg || typeof msg !== "object") break;
        if (typeof msg.model === "string" && msg.model) b.setMeta({ model: msg.model });
        const role = String(msg.role ?? "");
        if (role === "user") {
          const content = msg.content;
          const text =
            typeof content === "string"
              ? content
              : Array.isArray(content)
                ? content
                    .filter((block: Json) => block?.type === "text" && typeof block.text === "string")
                    .map((block: Json) => block.text as string)
                    .join("")
                : "";
          if (text) b.addUser(t, text);
          break;
        }
        if (role === "assistant") {
          const messageDuration = durationMs(msg.durationMs, msg.duration);
          const startedAt =
            msgTime ||
            (messageDuration !== undefined && rowTime ? Math.max(0, rowTime - messageDuration) : t);
          const completedAt =
            toMs(msg.completedAt) ||
            (messageDuration !== undefined ? startedAt + messageDuration : rowTime) ||
            t;
          const endedAt = Math.max(startedAt, completedAt);
          const turn = b.currentTurn(t);
          const step = b.currentStep(turn, startedAt);
          const blocks = Array.isArray(msg.content) ? msg.content : [];
          let hasTool = false;
          for (const block of blocks) {
            if (!block || typeof block !== "object") continue;
            if (block.type === "thinking" && typeof block.thinking === "string") {
              const thinkingDuration = durationMs(block.duration, msg.thinkingDurationMs);
              const thoughtEnd =
                thinkingDuration !== undefined
                  ? Math.min(endedAt, startedAt + thinkingDuration)
                  : endedAt;
              b.addRecord(turn, step, {
                kind: "thought",
                startedAt,
                endedAt: thoughtEnd,
                durationMs: thinkingDuration ?? Math.max(0, thoughtEnd - startedAt),
                text: block.thinking,
                source: "assistant",
              });
            } else if (block.type === "text" && typeof block.text === "string") {
              if (block.text) {
                b.addRecord(turn, step, {
                  kind: "assistant",
                  startedAt,
                  endedAt,
                  durationMs: messageDuration ?? Math.max(0, endedAt - startedAt),
                  text: block.text,
                  source: "assistant",
                });
              }
            } else if (block.type === "toolCall" || block.type === "tool_call") {
              hasTool = true;
              const id = String(block.id ?? block.toolCallId ?? b.rid());
              const name = String(block.name ?? "tool");
              b.addTool(
                endedAt,
                {
                  id,
                  name,
                  rawInput: parseJsonArg(block.arguments ?? block.partialArgs ?? block.input),
                  startedAt: endedAt,
                },
                turn,
              );
            }
          }
          const cost = addAssistantUsage(b, turn, msg.usage as Json | undefined);
          if (cost > 0) {
            runningCost += cost;
            b.setUsage(turn, "costUsd", runningCost);
            b.setMeta({ totalCostUSD: runningCost });
          }
          if (msg.stopReason === "error" || (typeof msg.errorMessage === "string" && msg.errorMessage)) {
            b.addRecord(turn, step, {
              kind: "notice",
              startedAt: endedAt,
              endedAt,
              text: String(msg.errorMessage ?? "模型调用失败"),
              level: "error",
              source: "notice",
            });
          }
          if (hasTool) b.breakStep(turn, endedAt);
          break;
        }
        if (role === "toolResult" || role === "tool") {
          const callId = String(msg.toolCallId ?? msg.tool_call_id ?? msg.callId ?? "");
          if (!callId) break;
          const endedAt = rowTime || toMs(msg.timestamp) || t;
          const toolDuration = durationMs(msg.durationMs, msg.details?.wallTimeMs);
          b.resolveTool(callId, {
            status: msg.isError ? "failed" : "completed",
            output: toolOutputText(msg.content),
            endedAt,
            durationMs: toolDuration,
          });
          break;
        }
        break;
      }
      case "custom": {
        const customType = String(row.customType ?? "");
        const data = (row.data ?? {}) as Json;
        if (customType === "date-cwd-reminder") {
          const reminder =
            typeof data.reminder === "string" ? data.reminder : blockText(data.reminder);
          if (reminder) b.queueContext(t, reminder, "context");
          break;
        }
        if (customType === "committed-head") {
          const prompt = Array.isArray(data.systemPrompt)
            ? data.systemPrompt.filter((part: unknown) => typeof part === "string").join("\n\n")
            : typeof data.systemPrompt === "string"
              ? data.systemPrompt
              : "";
          if (prompt && prompt !== lastCommittedHead) {
            lastCommittedHead = prompt;
            b.queueContext(t, prompt, "system", "system");
          }
          break;
        }
        if (customType === "tool_approval_requested") {
          const callId = String(data.toolCallId ?? "");
          if (!callId) break;
          const requestedAt = toMs(data.requestedAt) || t;
          const turn = b.currentTurn(requestedAt);
          const step = b.currentStep(turn, requestedAt);
          const rec = b.addRecord(turn, step, {
            kind: "permission",
            startedAt: requestedAt,
            permission: { requestId: callId, options: [] },
            source: "permission",
            status: "pending",
          });
          permissions.set(callId, rec);
          break;
        }
        if (customType === "tool_approval_resolved") {
          const callId = String(data.toolCallId ?? "");
          if (!callId) break;
          const resolvedAt = toMs(data.resolvedAt) || t;
          const approved = data.approved === true;
          let rec = permissions.get(callId);
          if (!rec) {
            const turn = b.currentTurn(resolvedAt);
            const step = b.currentStep(turn, resolvedAt);
            rec = b.addRecord(turn, step, {
              kind: "permission",
              startedAt: resolvedAt,
              permission: { requestId: callId, options: [] },
              source: "permission",
              status: "pending",
            });
            permissions.set(callId, rec);
          }
          rec.status = approved ? "resolved" : "rejected";
          rec.endedAt = resolvedAt;
          rec.durationMs = Math.max(0, resolvedAt - rec.startedAt);
          if (rec.permission) {
            rec.permission.resolved = { optionId: approved ? "approved" : null };
          }
          break;
        }
        if (customType === "tool_execution_start") {
          const callId = String(data.toolCallId ?? "");
          if (!callId) break;
          const startedAt = toMs(data.startedAt) || t;
          b.updateTool(startedAt, callId, {
            startedAt,
            rawInput: data.args !== undefined ? data.args : undefined,
            name: typeof data.toolName === "string" && data.toolName ? data.toolName : undefined,
          });
          break;
        }
        break;
      }
      case "custom_message": {
        const text = blockText(row.content ?? row.message?.content ?? row.text);
        const source = typeof row.customType === "string" && row.customType ? row.customType : "context";
        if (text) b.addContext(t, text, source);
        break;
      }
      case "ttsr_injection": {
        const text = blockText(row.content ?? row.message?.content ?? row.text);
        const rules = Array.isArray(row.injectedRules)
          ? row.injectedRules.map((rule: unknown) => String(rule)).filter(Boolean)
          : [];
        const body = text || (rules.length ? `Injected rules: ${rules.join(", ")}` : "");
        if (body) b.addContext(t, body, "ttsr");
        break;
      }
      case "compaction": {
        const text = blockText(row.summary ?? row.content ?? row.text);
        if (text) {
          b.addNotice(t, text.length > 400 ? `${text.slice(0, 400)}…` : text);
        }
        break;
      }
      default:
        break;
    }
  }
  if (runningCost > 0) b.setMeta({ totalCostUSD: runningCost });
  return b.finalize();
}

export function parsePiJsonl(text: string): ClaudeTrajectory {
  return parsePiLines(text.split(/\r?\n/));
}
