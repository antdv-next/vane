// Parses OpenCode session data assembled by the host/sidecar:
// `{ session, messages: [{ message, parts }] }`, covering both the legacy
// JSON storage layout and the SQLite session_v2/session_message/session_part rows.
import {
  TrajectoryBuilder,
  blockText,
  parseJsonLine,
  toolKind,
  type Json,
} from "./builder";
import type { ClaudeTrajectory, TrajectoryTurn } from "./types";

function jsonObject(value: unknown): Json | undefined {
  if (typeof value === "string") {
    const trimmed = value.trim();
    if (!trimmed) return undefined;
    try {
      const parsed = JSON.parse(trimmed);
      return parsed && typeof parsed === "object" && !Array.isArray(parsed)
        ? (parsed as Json)
        : undefined;
    } catch {
      return undefined;
    }
  }
  if (value && typeof value === "object" && !Array.isArray(value)) return value as Json;
  return undefined;
}

function numberValue(...values: unknown[]): number | undefined {
  for (const value of values) {
    if (typeof value === "number" && Number.isFinite(value)) return value;
  }
  return undefined;
}

function parseDocument(text: string): Json | null {
  const trimmed = text.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("{")) {
    try {
      const doc = JSON.parse(trimmed);
      if (doc && typeof doc === "object") return doc as Json;
    } catch {
      // fall through to line-by-line JSON
    }
  }
  const rows = text
    .split(/\r?\n/)
    .map(parseJsonLine)
    .filter((row): row is Json => Boolean(row));
  if (rows.length === 1 && (rows[0].session || rows[0].messages)) return rows[0];
  return null;
}

function mapToolStatus(rawStatus: string, state: Json, data: Json): "pending" | "in_progress" | "completed" | "failed" {
  switch (rawStatus.toLowerCase()) {
    case "pending":
      return "pending";
    case "running":
    case "in_progress":
    case "started":
      return "in_progress";
    case "completed":
    case "done":
    case "success":
      return "completed";
    case "failed":
    case "error":
    case "cancelled":
      return "failed";
    default:
      if (state.error !== undefined || data.error !== undefined) return "failed";
      return "completed";
  }
}

export function parseOpenCodeJsonl(text: string): ClaudeTrajectory {
  const doc = parseDocument(text);
  const b = new TrajectoryBuilder("oc");
  if (!doc) return b.finalize();

  const session = (doc.session ?? {}) as Json;
  if (typeof session.id === "string" && session.id) b.setMeta({ sessionId: session.id });
  const cwd = session.directory ?? session.cwd;
  if (typeof cwd === "string" && cwd) b.setMeta({ cwd });

  const messages = Array.isArray(doc.messages) ? doc.messages : [];
  let fallbackTime = 0;
  let runningCost = 0;

  for (const entry of messages) {
    if (!entry || typeof entry !== "object") continue;
    const rawMessage = (entry.message ?? entry) as Json;
    const data = jsonObject(rawMessage.data) ?? rawMessage;
    const role = String(rawMessage.role ?? rawMessage.type ?? data.role ?? "");
    const created =
      numberValue(
        rawMessage.time?.created,
        rawMessage.time_created,
        data.time?.created,
        rawMessage.timestamp,
      ) ?? fallbackTime;
    const completed = numberValue(
      data.time?.completed,
      data.time?.streamed,
      rawMessage.time?.completed,
      rawMessage.time_updated,
    );
    if (created) fallbackTime = created;

    const rawParts: Json[] = Array.isArray(entry.parts) ? (entry.parts as Json[]) : [];
    const partViews = rawParts.map((rawPart: Json) => {
      const partData = jsonObject(rawPart?.data) ?? rawPart ?? {};
      const wrapperType = typeof rawPart?.type === "string" ? rawPart.type : "";
      const type = String(partData.type ?? wrapperType ?? "");
      const callId = String(
        partData.callID ??
          partData.callId ??
          partData.call_id ??
          partData.id ??
          rawPart?.call_id ??
          rawPart?.id ??
          "",
      );
      const partCreated =
        numberValue(
          rawPart?.time_created,
          rawPart?.time?.created,
          rawPart?.time?.start,
          partData.time?.start,
          partData.time?.created,
          data.time?.created,
        ) ?? created;
      const partUpdated =
        numberValue(
          rawPart?.time_updated,
          rawPart?.time?.end,
          rawPart?.time?.updated,
          partData.time?.end,
          partData.time?.completed,
          partData.time?.updated,
        ) ?? completed ?? partCreated;
      return { raw: rawPart, data: partData, type, callId, created: partCreated, updated: partUpdated };
    });

    if (role === "user") {
      let prompt = typeof data.text === "string" ? data.text : "";
      if (!prompt) {
        const fragments = partViews
          .filter((part) => part.type === "text")
          .map((part) => String(part.data.text ?? part.raw?.text ?? ""))
          .filter(Boolean);
        prompt = fragments.join("");
      }
      if (prompt) {
        b.addUser(created, prompt);
        fallbackTime = created;
      }
      continue;
    }

    if (role === "idle") {
      const turn = b.openTurn;
      if (turn) {
        const outcome = typeof data.outcome === "string" ? data.outcome : "end_turn";
        b.closeTurn(turn, created || fallbackTime, outcome === "succeeded" ? "end_turn" : outcome);
      }
      continue;
    }

    if (role !== "assistant") continue;

    const turn: TrajectoryTurn = b.currentTurn(created);
    const model = data.model ?? rawMessage.model;
    if (model && typeof model === "object") {
      const id = typeof model.id === "string" ? model.id : typeof model.modelID === "string" ? model.modelID : "";
      const provider =
        typeof model.providerID === "string"
          ? model.providerID
          : typeof model.provider === "string"
            ? model.provider
            : "";
      if (id) b.setMeta({ model: provider ? `${provider}/${id}` : id });
    } else if (typeof model === "string" && model) {
      b.setMeta({ model });
    } else if (typeof rawMessage.providerID === "string" && typeof rawMessage.modelID === "string") {
      b.setMeta({ model: `${rawMessage.providerID}/${rawMessage.modelID}` });
    }

    const tokens = data.tokens ?? rawMessage.tokens;
    if (tokens && typeof tokens === "object") {
      const input = numberValue(tokens.input) ?? 0;
      const output = numberValue(tokens.output) ?? 0;
      const reasoning = numberValue(tokens.reasoning) ?? 0;
      const cacheRead = numberValue(tokens.cache?.read) ?? 0;
      const cacheWrite = numberValue(tokens.cache?.write) ?? 0;
      b.addUsage(turn, "inputTokens", input);
      b.addUsage(turn, "outputTokens", output);
      b.addUsage(turn, "reasoningTokens", reasoning);
      b.addUsage(turn, "cacheReadTokens", cacheRead);
      b.addUsage(turn, "cacheWriteTokens", cacheWrite);
      b.addUsage(turn, "totalTokens", input + output + reasoning + cacheRead + cacheWrite);
      const used = input + cacheRead + cacheWrite;
      if (used > 0) {
        const prev = turn.usage?.contextWindow as Record<string, number> | undefined;
        const cw: Record<string, number> = { used };
        if (prev?.total !== undefined) cw.total = prev.total;
        b.setUsage(turn, "contextWindow", cw);
      }
    }
    const cost = numberValue(data.cost, rawMessage.cost);
    if (cost !== undefined && cost > 0) {
      runningCost += cost;
      b.setUsage(turn, "costUsd", runningCost);
      b.setMeta({ totalCostUSD: runningCost });
    }

    for (const part of partViews) {
      const { data: pd, type, callId } = part;
      if (type === "text") {
        const text = String(pd.text ?? part.raw?.text ?? "");
        if (!text) continue;
        const step = b.contentStep(turn, part.created);
        b.addRecord(turn, step, {
          kind: "assistant",
          startedAt: part.created,
          endedAt: part.updated >= part.created ? part.updated : undefined,
          durationMs: part.updated > part.created ? part.updated - part.created : undefined,
          text,
          source: "assistant",
        });
      } else if (type === "reasoning") {
        const text = String(pd.text ?? part.raw?.text ?? "");
        if (!text) continue;
        const step = b.contentStep(turn, part.created);
        b.addRecord(turn, step, {
          kind: "thought",
          startedAt: part.created,
          endedAt: part.updated >= part.created ? part.updated : undefined,
          durationMs: part.updated > part.created ? part.updated - part.created : undefined,
          text,
          source: "assistant",
        });
      } else if (type === "tool") {
        const state = (pd.state ?? part.raw?.state ?? {}) as Json;
        const name = String(
          pd.tool ?? part.raw?.tool ?? state.tool ?? state.title ?? "tool",
        );
        const id = callId || b.rid();
        const status = mapToolStatus(
          String(state.status ?? pd.status ?? part.raw?.status ?? ""),
          state,
          pd,
        );
        const startedAt = numberValue(state.time?.start, part.created) ?? part.created;
        const endedAt =
          status === "completed" || status === "failed"
            ? numberValue(state.time?.end, part.updated, fallbackTime) ?? part.updated
            : numberValue(state.time?.end, pd.time?.end);
        const rawInput = state.input ?? pd.input ?? part.raw?.input;
        const rawOutput =
          state.output !== undefined
            ? state.output
            : state.error !== undefined
              ? state.error
              : pd.output !== undefined
                ? pd.output
                : pd.error;
        b.toolStep(turn, startedAt);
        b.addTool(
          startedAt,
          {
            id,
            name,
            kind: toolKind(name),
            status,
            rawInput,
            rawOutput,
            startedAt,
            endedAt,
            durationMs:
              endedAt !== undefined ? Math.max(0, endedAt - startedAt) : undefined,
          },
          turn,
        );
      } else if (type === "plan") {
        const entries = Array.isArray(pd.entries) ? pd.entries : Array.isArray(pd.plan) ? pd.plan : [];
        const step = b.currentStep(turn, part.created);
        b.addRecord(turn, step, {
          kind: "plan",
          startedAt: part.created,
          endedAt: part.updated,
          plan: entries,
          source: "plan",
        });
      }
    }

    // Legacy assistant messages may carry their text inline instead of in parts.
    if (!rawParts.length) {
      const inline = blockText(data.content ?? data.text);
      if (inline) {
        const step = b.contentStep(turn, created);
        b.addRecord(turn, step, {
          kind: "assistant",
          startedAt: created,
          endedAt: completed,
          durationMs: completed !== undefined ? Math.max(0, completed - created) : undefined,
          text: inline,
          source: "assistant",
        });
      }
    }
  }

  return b.finalize();
}

export function parseOpenCodeJson(text: string): ClaudeTrajectory {
  return parseOpenCodeJsonl(text);
}
