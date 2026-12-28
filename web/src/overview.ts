// Pure helpers for the Runtime Overview panel: extracting in-flight subagents
// and commands from transcripts, parsing sidecar session keys, and formatting
// OS process telemetry.
import type { Transcript } from "./transcript";
import type { ToolCall } from "./types";

export interface SubagentChildTool {
  toolCallId: string;
  title: string;
  kind?: string;
  status: ToolCall["status"];
  command?: string;
  startedAt?: number;
  endedAt?: number;
}

export interface SubagentActivity {
  toolCallId: string;
  title: string;
  summary: string;
  status: ToolCall["status"];
  startedAt?: number;
  endedAt?: number;
  childCount: number;
  activeChildTitle?: string;
  children: SubagentChildTool[];
}

export interface CommandActivity {
  toolCallId: string;
  title: string;
  command: string;
  status: ToolCall["status"];
  startedAt?: number;
}

export type ParsedSessionKey =
  | { kind: "space"; spaceId: string; sessionId: string; actorId: string }
  | { kind: "btw"; btwId: string }
  | { kind: "chat"; conversationId: string };

const SUBAGENT_NAME_RE =
  /^(?:agent|subagent|task|invoke_subagent|spawn_agent|dispatch_agent|delegate)(?:$|[\s:(\-_/])/i;

export function parseSpaceSessionKey(sessionKey: string): ParsedSessionKey {
  const key = (sessionKey || "").trim();
  if (key.startsWith("space:")) {
    // Format: space:<spaceId>:<sessionId>:<actorId> (actorId may contain ~)
    const parts = key.split(":");
    if (parts.length >= 4) {
      return {
        kind: "space",
        spaceId: parts[1] ?? "",
        sessionId: parts[2] ?? "",
        actorId: parts.slice(3).join(":"),
      };
    }
  }
  if (key.startsWith("btw:")) {
    return { kind: "btw", btwId: key.slice(4) };
  }
  return { kind: "chat", conversationId: key };
}

export function extractToolCommand(call: ToolCall): string {
  const raw = call.rawInput;
  if (typeof raw === "string") return raw.trim();
  if (raw && typeof raw === "object") {
    const obj = raw as Record<string, unknown>;
    for (const k of ["command", "cmd", "CommandLine", "script"]) {
      if (typeof obj[k] === "string" && obj[k].trim()) {
        return obj[k].trim();
      }
    }
  }
  return "";
}

export function extractSubagentSummary(call: ToolCall): string {
  const raw = call.rawInput;
  if (raw && typeof raw === "object") {
    const obj = raw as Record<string, unknown>;
    for (const k of ["description", "role", "Role", "subagent_type", "prompt", "Prompt", "task", "name"]) {
      const v = obj[k];
      if (typeof v === "string" && v.trim()) {
        const line = v.trim().split(/\r?\n/)[0] ?? "";
        return line.length > 96 ? `${line.slice(0, 95)}…` : line;
      }
    }
  }
  return "";
}

export function isSubagentToolCall(call: ToolCall, childIds?: Set<string>): boolean {
  if (childIds && childIds.has(call.toolCallId)) return true;
  const title = (call.title ?? "").trim();
  if (title && SUBAGENT_NAME_RE.test(title)) return true;
  const raw = call.rawInput;
  if (raw && typeof raw === "object") {
    const obj = raw as Record<string, unknown>;
    if (
      typeof obj.subagent_type === "string" ||
      typeof obj.SubagentType === "string" ||
      (typeof obj.TypeName === "string" && typeof obj.Prompt === "string")
    ) {
      return true;
    }
  }
  return false;
}

/**
 * Inspects the latest (or currently active) turn of a conversation transcript
 * and returns any subagent calls (with nested child tool counts) plus active
 * shell/execute commands.
 */
export function extractTurnActivities(transcript: Transcript | undefined): {
  subagents: SubagentActivity[];
  activeCommands: CommandActivity[];
  activeToolTitle: string;
} {
  if (!transcript || transcript.turns.length === 0) {
    return { subagents: [], activeCommands: [], activeToolTitle: "" };
  }
  const turn = transcript.turns[transcript.turns.length - 1];
  const calls: ToolCall[] = [];
  for (const seg of turn.segments) {
    if (seg.kind === "tools") {
      for (const c of seg.calls) calls.push(c);
    }
  }
  if (calls.length === 0) {
    const lastSeg = turn.segments[turn.segments.length - 1];
    const activeToolTitle = !turn.end
      ? lastSeg?.kind === "thought"
        ? "思考中…"
        : lastSeg?.kind === "text"
          ? "输出回复中…"
          : ""
      : "";
    return { subagents: [], activeCommands: [], activeToolTitle };
  }

  const childrenByParent = new Map<string, ToolCall[]>();
  for (const c of calls) {
    if (c.parentToolCallId) {
      const list = childrenByParent.get(c.parentToolCallId);
      if (list) list.push(c);
      else childrenByParent.set(c.parentToolCallId, [c]);
    }
  }
  const parentIds = new Set(childrenByParent.keys());

  const subagents: SubagentActivity[] = [];
  const activeCommands: CommandActivity[] = [];
  let activeToolTitle = "";

  for (const c of calls) {
    const isActive = c.status === "in_progress" || c.status === "pending";
    if (isActive && !c.parentToolCallId) {
      activeToolTitle = (c.title || extractToolCommand(c) || c.kind || "执行中").trim();
    }
    if (!c.parentToolCallId && isSubagentToolCall(c, parentIds)) {
      const nested = childrenByParent.get(c.toolCallId) ?? [];
      const activeChild = [...nested]
        .reverse()
        .find((ch) => ch.status === "in_progress" || ch.status === "pending");
      subagents.push({
        toolCallId: c.toolCallId,
        title: (c.title || "子 Agent").trim(),
        summary: extractSubagentSummary(c),
        status: c.status,
        startedAt: c.startedAt,
        endedAt: c.endedAt,
        childCount: nested.length,
        activeChildTitle: activeChild ? (activeChild.title || activeChild.kind || "").trim() : undefined,
        children: nested.map((ch) => ({
          toolCallId: ch.toolCallId,
          title: (ch.title || ch.kind || "工具调用").trim(),
          kind: ch.kind,
          status: ch.status,
          command: ch.kind === "execute" ? extractToolCommand(ch) || undefined : undefined,
          startedAt: ch.startedAt,
          endedAt: ch.endedAt,
        })),
      });
    }
    if (isActive && c.kind === "execute") {
      const cmd = extractToolCommand(c);
      activeCommands.push({
        toolCallId: c.toolCallId,
        title: (c.title || cmd || "执行命令").trim(),
        command: cmd,
        status: c.status,
        startedAt: c.startedAt,
      });
    }
  }

  // Keep in-flight subagents first, then most recent completed ones from the latest turn.
  subagents.sort((a, b) => {
    const aLive = a.status === "in_progress" || a.status === "pending" ? 0 : 1;
    const bLive = b.status === "in_progress" || b.status === "pending" ? 0 : 1;
    if (aLive !== bLive) return aLive - bLive;
    return (b.startedAt ?? 0) - (a.startedAt ?? 0);
  });

  if (!activeToolTitle && !turn.end) {
    const lastSeg = turn.segments[turn.segments.length - 1];
    if (lastSeg?.kind === "thought") activeToolTitle = "思考中…";
    else if (lastSeg?.kind === "text") activeToolTitle = "输出回复中…";
  }

  return { subagents, activeCommands, activeToolTitle };
}

export function formatMemoryKB(kb?: number): string {
  if (!kb || kb <= 0) return "";
  if (kb < 1024) return `${Math.round(kb)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${mb >= 100 ? Math.round(mb) : mb.toFixed(1)} MB`;
  return `${(mb / 1024).toFixed(2)} GB`;
}

export function formatElapsedSec(sec?: number): string {
  if (sec === undefined || sec < 0) return "";
  if (sec < 60) return `${Math.floor(sec)}s`;
  const mins = Math.floor(sec / 60);
  const remS = Math.floor(sec % 60);
  if (mins < 60) return remS > 0 ? `${mins}m ${remS}s` : `${mins}m`;
  const hrs = Math.floor(mins / 60);
  const remM = mins % 60;
  if (hrs < 24) return remM > 0 ? `${hrs}h ${remM}m` : `${hrs}h`;
  const days = Math.floor(hrs / 24);
  return `${days}d ${hrs % 24}h`;
}

export function formatDurationMs(ms?: number): string {
  if (!ms || ms < 0) return "";
  return formatElapsedSec(Math.floor(ms / 1000));
}

const GENERIC_CMD_TOKENS = new Set([
  "run",
  "dev",
  "test",
  "start",
  "build",
  "exec",
  "node",
  "pnpm",
  "npm",
  "npx",
  "yarn",
  "bun",
  "bash",
  "zsh",
  "env",
  "cmd",
  "bin",
]);

function tokenizeCommand(raw: string): string[] {
  return raw
    .toLowerCase()
    .split(/[\s;&|'"]+/)
    .flatMap((part) => {
      const cleaned = part.replace(/^[-./\\]+|[-./\\]+$/g, "");
      if (!cleaned) return [];
      const segs = cleaned.split(/[\\/]/).filter(Boolean);
      const out = [cleaned];
      const last = segs[segs.length - 1];
      if (last && last !== cleaned) out.push(last);
      return out;
    })
    .filter((t) => t.length >= 3 && !GENERIC_CMD_TOKENS.has(t));
}

/**
 * Heuristically attributes a child process under a shared multi-session ACP
 * adapter back to the most likely active session by matching tokens from the
 * process command line against each session's in-flight `execute` commands.
 */
export function matchSharedAdapterProcessSession(
  procCommand: string,
  sessionKeys: string[],
  activeCommandsBySession: Map<string, string[]>,
): string | null {
  if (sessionKeys.length <= 1) return sessionKeys[0] ?? null;
  const cmdLower = (procCommand || "").trim().toLowerCase();
  if (!cmdLower) return null;
  const procTokens = new Set(tokenizeCommand(cmdLower));

  let bestKey: string | null = null;
  let bestScore = 0;
  let tied = false;

  for (const key of sessionKeys) {
    const cmds = activeCommandsBySession.get(key);
    if (!cmds || cmds.length === 0) continue;
    let sessionBest = 0;
    for (const raw of cmds) {
      const target = raw.trim().toLowerCase();
      if (!target) continue;
      if (cmdLower.includes(target) || target.includes(cmdLower)) {
        const score = 100 + Math.min(target.length, 80);
        if (score > sessionBest) sessionBest = score;
        continue;
      }
      const tokens = tokenizeCommand(target);
      let hits = 0;
      for (const tok of tokens) {
        if (procTokens.has(tok)) hits += 1;
      }
      if (hits > 0) {
        const score = hits * 10;
        if (score > sessionBest) sessionBest = score;
      }
    }
    if (sessionBest > 0) {
      if (sessionBest > bestScore) {
        bestScore = sessionBest;
        bestKey = key;
        tied = false;
      } else if (sessionBest === bestScore) {
        tied = true;
      }
    }
  }
  return tied ? null : bestKey;
}
