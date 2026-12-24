// Qoder's session logs are Claude-compatible JSONL with a few extra rows
// (`runtime-config`, `attachment`, `active-leaf`, ...).
import { parseClaudeLines } from "./parse";
import type { ClaudeTrajectory } from "./types";

type Json = Record<string, any>;

function applyRuntimeConfig(tr: ClaudeTrajectory, rows: Json[]) {
  let model = "";
  let contextWindow: number | undefined;
  for (const row of rows) {
    if (row.type !== "runtime-config") continue;
    if (typeof row.model === "string" && row.model.trim()) model = row.model;
    if (typeof row.contextWindow === "number" && row.contextWindow > 0) {
      contextWindow = row.contextWindow;
    }
  }
  if (!tr.meta.model && model) tr.meta.model = model;
  if (contextWindow === undefined) return;
  for (const turn of tr.turns) {
    const usage = turn.usage;
    if (!usage) continue;
    const ratio = usage.contextRatio;
    if (typeof ratio !== "number" || !Number.isFinite(ratio)) continue;
    delete usage.contextRatio;
    usage.contextWindow = {
      used: Math.round(ratio * contextWindow),
      total: contextWindow,
    };
  }
}

export function parseQoderLines(lines: Iterable<string>): ClaudeTrajectory {
  const list = Array.from(lines);
  const rows: Json[] = [];
  for (const line of list) {
    if (!line.trim()) continue;
    try {
      const obj = JSON.parse(line);
      if (obj && typeof obj === "object" && !Array.isArray(obj)) rows.push(obj as Json);
    } catch {
      // ignore malformed lines
    }
  }
  const tr = parseClaudeLines(list);
  applyRuntimeConfig(tr, rows);
  return tr;
}

export function parseQoderJsonl(text: string): ClaudeTrajectory {
  return parseQoderLines(text.split(/\r?\n/));
}
