// Structurally compatible with web/src/trajectory.ts, with richer sources
// (system prompt, context injections) recovered from Claude Code's session log.

export type TrajectoryRecordKind =
  | "user"
  | "assistant"
  | "thought"
  | "tool"
  | "subtool"
  | "permission"
  | "plan"
  | "notice"
  | "usage"
  | "system"
  | "context";

export interface ToolCall {
  toolCallId: string;
  status: "pending" | "in_progress" | "completed" | "failed";
  kind?: string;
  title?: string;
  rawInput?: unknown;
  rawOutput?: unknown;
  startedAt?: number;
  endedAt?: number;
  durationMs?: number;
  parentToolCallId?: string;
}

export interface PlanEntry {
  content: string;
  priority: "high" | "medium" | "low";
  status: "pending" | "in_progress" | "completed";
}

export interface PermissionOption {
  optionId: string;
  name: string;
  kind: string;
}

export interface TrajectoryRecord {
  id: string;
  kind: TrajectoryRecordKind;
  turnIndex: number;
  stepIndex: number;
  startedAt: number;
  endedAt?: number;
  durationMs?: number;
  text?: string;
  toolCall?: ToolCall;
  parentToolCallId?: string;
  permission?: {
    requestId: string;
    options: PermissionOption[];
    resolved?: { optionId: string | null; auto?: boolean };
  };
  plan?: PlanEntry[];
  usage?: Record<string, unknown>;
  level?: "info" | "warn" | "error";
  source: string;
  status?: "pending" | "in_progress" | "completed" | "failed" | "resolved" | "rejected";
}

export interface TrajectoryStep {
  id: string;
  index: number;
  turnIndex: number;
  startedAt: number;
  endedAt?: number;
  recordIds: string[];
}

export interface TrajectoryTurn {
  id: string;
  index: number;
  startedAt: number;
  endedAt?: number;
  durationMs?: number;
  stopReason?: string;
  error?: string;
  usage?: Record<string, unknown>;
  steps: TrajectoryStep[];
  recordIds: string[];
}

export interface ClaudeSessionMeta {
  sessionId?: string;
  cwd?: string;
  model?: string;
  totalCostUSD?: number;
  totalDuration?: number;
  totalToolDuration?: number;
  modelUsage?: Record<string, unknown>;
}

export interface ClaudeTrajectory {
  turns: TrajectoryTurn[];
  records: Record<string, TrajectoryRecord>;
  order: string[];
  version: number;
  meta: ClaudeSessionMeta;
}
