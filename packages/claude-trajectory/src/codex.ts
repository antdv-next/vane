// Parses Codex CLI rollout JSONL (plain or zstd-decompressed by the host).
import {
  TrajectoryBuilder,
  blockText,
  parseJsonArg,
  parseJsonLine,
  toMs,
  type Json,
} from "./builder";
import type { ClaudeTrajectory, TrajectoryTurn } from "./types";

const CONTEXT_PREFIXES = [
  "<environment_context>",
  "<skills_instructions>",
  "<user_instructions>",
  "<INSTRUCTIONS>",
  "<collaboration_mode>",
  "<permissions instructions>",
  "<system-reminder>",
  "# AGENTS.md instructions",
];

function isContextText(text: string): boolean {
  const trimmed = text.trimStart();
  return CONTEXT_PREFIXES.some((prefix) => trimmed.startsWith(prefix));
}

function outputFailed(output: unknown): boolean {
  if (typeof output !== "string") return false;
  for (const match of output.matchAll(/(?:Process exited with code|Exit code:)\s*(-?\d+)/g)) {
    if (Number(match[1]) !== 0) return true;
  }
  return false;
}

function outputText(output: unknown): string {
  if (typeof output === "string") return output;
  if (output === undefined || output === null) return "";
  try {
    return JSON.stringify(output);
  } catch {
    return String(output);
  }
}

function addTokenUsage(b: TrajectoryBuilder, turn: TrajectoryTurn, usage: Json | undefined) {
  if (!usage || typeof usage !== "object") return;
  b.addUsage(turn, "inputTokens", usage.input_tokens);
  b.addUsage(turn, "outputTokens", usage.output_tokens);
  b.addUsage(turn, "totalTokens", usage.total_tokens);
  b.addUsage(turn, "cacheReadTokens", usage.cached_input_tokens);
  b.addUsage(turn, "cacheWriteTokens", usage.cache_write_input_tokens);
  b.addUsage(turn, "reasoningTokens", usage.reasoning_output_tokens);
}

function setContextWindow(
  b: TrajectoryBuilder,
  turn: TrajectoryTurn,
  used: unknown,
  total: unknown,
) {
  const window: Record<string, number> = {};
  if (typeof used === "number" && Number.isFinite(used)) window.used = used;
  if (typeof total === "number" && Number.isFinite(total) && total > 0) window.total = total;
  if (!window.used && !window.total) return;
  if (!window.total) {
    const prev = turn.usage?.contextWindow as Record<string, number> | undefined;
    if (prev?.total) window.total = prev.total;
  }
  if (!window.used) {
    const prev = turn.usage?.contextWindow as Record<string, number> | undefined;
    if (prev?.used !== undefined) window.used = prev.used;
  }
  if (window.used !== undefined || window.total !== undefined) {
    b.setUsage(turn, "contextWindow", window);
  }
}

function turnHasUser(b: TrajectoryBuilder, turn: TrajectoryTurn): boolean {
  return turn.recordIds.some((id) => b.tr.records[id]?.kind === "user");
}

export function parseCodexLines(lines: Iterable<string>): ClaudeTrajectory {
  const rows: Json[] = [];
  for (const line of lines) {
    const row = parseJsonLine(line);
    if (row) rows.push(row);
  }
  const usageRecordTurns = new Set<string>();
  for (const row of rows) {
    if (row.type !== "token_usage_record") continue;
    const id = String(row.payload?.turn_id ?? "");
    if (id) usageRecordTurns.add(id);
  }

  const b = new TrajectoryBuilder("cx");
  const turnById = new Map<string, TrajectoryTurn>();
  let fallbackTime = Date.now();
  let activeTurnId = "";

  for (const row of rows) {
    const t = toMs(row.timestamp) || fallbackTime;
    if (t) fallbackTime = t;
    const payload = (row.payload ?? {}) as Json;

    switch (row.type) {
      case "session_meta": {
        const id = payload.session_id ?? payload.id;
        if (typeof id === "string" && id) b.setMeta({ sessionId: id });
        if (typeof payload.cwd === "string" && payload.cwd) b.setMeta({ cwd: payload.cwd });
        const instructions =
          typeof payload.base_instructions === "string"
            ? payload.base_instructions
            : typeof payload.base_instructions?.text === "string"
              ? payload.base_instructions.text
              : "";
        if (instructions) b.queueContext(t, instructions, "system", "system");
        break;
      }
      case "turn_context": {
        if (typeof payload.model === "string" && payload.model) b.setMeta({ model: payload.model });
        if (typeof payload.cwd === "string" && payload.cwd) b.setMeta({ cwd: payload.cwd });
        break;
      }
      case "token_usage_record": {
        const turnId = String(payload.turn_id ?? activeTurnId);
        let turn = turnById.get(turnId);
        if (!turn) {
          turn = b.currentTurn(t);
          if (turnId) turnById.set(turnId, turn);
        }
        addTokenUsage(b, turn, payload.usage);
        if (typeof payload.model === "string" && payload.model) b.setMeta({ model: payload.model });
        const usage = payload.usage as Json | undefined;
        if (usage) {
          const prev = turn.usage?.contextWindow as Record<string, number> | undefined;
          setContextWindow(b, turn, usage.input_tokens, prev?.total);
        }
        break;
      }
      case "event_msg": {
        const kind = String(payload.type ?? "");
        if (kind === "task_started") {
          const turnId = String(payload.turn_id ?? "");
          activeTurnId = turnId;
          let turn = turnId ? turnById.get(turnId) : undefined;
          if (!turn) {
            turn = b.beginTurn(t);
            if (turnId) turnById.set(turnId, turn);
          }
          if (typeof payload.model_context_window === "number") {
            setContextWindow(b, turn, undefined, payload.model_context_window);
          }
          break;
        }
        if (kind === "turn_aborted") {
          const turn = (payload.turn_id && turnById.get(String(payload.turn_id))) || b.openTurn;
          if (turn) {
            b.closeTurn(turn, t, "cancelled");
            const reason = typeof payload.reason === "string" ? payload.reason : "";
            b.addNotice(t, reason ? `turn aborted: ${reason}` : "turn aborted", "warn", turn);
          }
          break;
        }
        if (kind === "task_complete") {
          const turn = (payload.turn_id && turnById.get(String(payload.turn_id))) || b.openTurn;
          if (turn) {
            b.closeTurn(turn, t, "completed");
            if (typeof payload.duration_ms === "number") {
              turn.durationMs = Math.max(0, payload.duration_ms);
            }
          }
          break;
        }
        if (kind === "token_count") {
          const info = payload.info as Json | undefined;
          const turnId = String(payload.turn_id ?? activeTurnId);
          const turn = turnById.get(turnId) ?? b.openTurn;
          if (turn && info) {
            const totalWindow = info.model_context_window;
            const last = info.last_token_usage as Json | undefined;
            if (!usageRecordTurns.has(turnId) && last) {
              addTokenUsage(b, turn, last);
            }
            setContextWindow(b, turn, last?.input_tokens, totalWindow);
          }
          break;
        }
        break;
      }
      case "compacted": {
        const text =
          typeof payload.message === "string" ? payload.message : blockText(payload.message);
        if (text) {
          const trimmed = text.length > 400 ? `${text.slice(0, 400)}…` : text;
          if (b.openTurn) b.addNotice(t, trimmed, "info");
          else b.queueContext(t, trimmed, "context");
        }
        break;
      }
      case "response_item": {
        const kind = String(payload.type ?? "");
        if (kind === "message") {
          const role = String(payload.role ?? "");
          const content = payload.content;
          if (role === "user") {
            const blocks = Array.isArray(content) ? content : [{ type: "text", text: String(content ?? "") }];
            const prompts: string[] = [];
            const contexts: string[] = [];
            for (const block of blocks) {
              if (!block || typeof block !== "object") continue;
              const text = typeof block.text === "string" ? block.text : "";
              if (!text) continue;
              if (isContextText(text)) contexts.push(text);
              else prompts.push(text);
            }
            for (const ctx of contexts) b.queueContext(t, ctx, "context");
            const prompt = prompts.join("");
            if (prompt) {
              const turnId = String(
                payload.internal_chat_message_metadata_passthrough?.turn_id ?? activeTurnId,
              );
              let turn = turnId ? turnById.get(turnId) : undefined;
              if (turn && !turnHasUser(b, turn) && turn.endedAt === undefined) {
                b.addUserRecord(turn, t, prompt);
              } else if (!turn && b.openTurn && !turnHasUser(b, b.openTurn)) {
                turn = b.openTurn;
                b.addUserRecord(turn, t, prompt);
              } else {
                turn = b.addUser(t, prompt);
                if (turnId) turnById.set(turnId, turn);
              }
            }
          } else if (role === "developer" || role === "system") {
            const text = blockText(content);
            if (text) b.queueContext(t, text, "system", "system");
          } else if (role === "assistant") {
            const text = blockText(content);
            if (text) b.addAssistant(t, text);
          }
          break;
        }
        if (kind === "reasoning") {
          const text =
            blockText(payload.summary) ||
            blockText(payload.content) ||
            (typeof payload.raw_content === "string" ? payload.raw_content : "");
          if (text) b.addThought(t, text);
          break;
        }
        if (kind === "function_call" || kind === "custom_tool_call") {
          const turn = b.currentTurn(t);
          const callId = String(payload.call_id ?? payload.id ?? b.rid());
          const name = String(payload.name ?? "tool");
          const rawInput =
            kind === "custom_tool_call" ? payload.input : parseJsonArg(payload.arguments);
          b.addTool(
            t,
            {
              id: callId,
              name,
              rawInput,
              status: payload.status === "failed" ? "failed" : "in_progress",
              startedAt: t,
            },
            turn,
          );
          b.breakStep(turn, t);
          break;
        }
        if (kind === "function_call_output" || kind === "custom_tool_call_output") {
          const callId = String(payload.call_id ?? "");
          if (!callId) break;
          const output = payload.output;
          b.resolveTool(callId, {
            status: outputFailed(output) ? "failed" : "completed",
            output: outputText(output),
            endedAt: t,
          });
          break;
        }
        break;
      }
      default:
        break;
    }
  }
  return b.finalize();
}

export function parseCodexJsonl(text: string): ClaudeTrajectory {
  return parseCodexLines(text.split(/\r?\n/));
}
