// Folds a conversation's event stream into turns for display. The same
// reducer runs over the stored transcript and over live pushes, so a
// conversation looks the same while streaming and after a reload.
import type {
  Block,
  HostEvent,
  PermissionOption,
  PlanEntry,
  SpaceDispatchEntry,
  SpaceEvent,
  SpaceMention,
  ToolCall,
} from "./types";

export type Segment =
  | { kind: "thought"; id: string; text: string; startedAt: number; endedAt?: number }
  | { kind: "text"; id: string; text: string }
  | { kind: "tools"; id: string; calls: ToolCall[] }
  | { kind: "plan"; id: string; entries: PlanEntry[] }
  | { kind: "dispatch"; id: string; batchId?: string; dispatches: SpaceDispatchEntry[] }
  | {
      kind: "permission";
      id: string;
      requestId: string;
      toolCall?: ToolCall;
      options: PermissionOption[];
      resolved?: { optionId: string | null; auto?: boolean };
    }
  | { kind: "notice"; id: string; level: "info" | "warn" | "error"; text: string; agentId?: string; agentName?: string };

export interface Turn {
  id: string;
  user: { blocks: Block[]; t: number } | null;
  agentId?: string;
  agentName?: string;
  segments: Segment[];
  startedAt: number;
  end: { stopReason: string; error?: string; durationMs?: number; t: number } | null;
}

export interface Transcript {
  turns: Turn[];
  /** Bumped on every change, for cheap watchers (auto-scroll). */
  version: number;
}

type SegmentContainer = { segments: Segment[] };
type ToolsSegment = Extract<Segment, { kind: "tools" }>;
type CallLoc = { seg: ToolsSegment; index: number };

let seq = 0;
const sid = () => `s${++seq}`;

// O(1) lookup caches keyed by container/transcript (WeakMap keeps exported
// shapes unchanged and avoids memory leaks when transcripts are discarded).
const callIndexCache = new WeakMap<SegmentContainer, Map<string, CallLoc>>();
const planIndexCache = new WeakMap<SegmentContainer, Extract<Segment, { kind: "plan" }>>();
const userTurnIdCache = new WeakMap<Transcript, Set<string>>();

export function emptyTranscript(): Transcript {
  return { turns: [], version: 0 };
}

function getCallIndex(container: SegmentContainer): Map<string, CallLoc> {
  let map = callIndexCache.get(container);
  if (!map) {
    map = new Map();
    callIndexCache.set(container, map);
  }
  return map;
}

function closeThought(container: SegmentContainer, t: number): void {
  const last = container.segments[container.segments.length - 1];
  if (last?.kind === "thought" && !last.endedAt) last.endedAt = t;
}

function findCall(container: SegmentContainer, id: string): CallLoc | null {
  if (id) {
    const cached = callIndexCache.get(container)?.get(id);
    if (cached && cached.seg.calls[cached.index]?.toolCallId === id) {
      return cached;
    }
  }
  for (let i = container.segments.length - 1; i >= 0; i--) {
    const seg = container.segments[i];
    if (seg.kind !== "tools") continue;
    const index = seg.calls.findIndex((c) => c.toolCallId === id);
    if (index >= 0) {
      const loc = { seg, index };
      if (id) getCallIndex(container).set(id, loc);
      return loc;
    }
  }
  return null;
}

// Shared segment reducers used by both single-chat Turns and Space BotRuns so
// live pushes and compacted archive replays always produce identical segments.
function appendThought(container: SegmentContainer, text: string, t: number): void {
  const last = container.segments[container.segments.length - 1];
  if (last?.kind === "thought" && !last.endedAt) last.text += text;
  else container.segments.push({ kind: "thought", id: sid(), text, startedAt: t });
}

function appendText(container: SegmentContainer, text: string, t: number): void {
  closeThought(container, t);
  const last = container.segments[container.segments.length - 1];
  if (last?.kind === "text") last.text += text;
  else container.segments.push({ kind: "text", id: sid(), text });
}

function upsertToolCall(container: SegmentContainer, toolCall: ToolCall, t: number): void {
  const id = toolCall.toolCallId;
  const found = id ? findCall(container, id) : null;
  if (found) {
    // Updating an existing tool call must NOT close an active trailing thought:
    // host compaction folds tool_call_update into the original tool_call entry,
    // so closing thought here would diverge between live stream and reload.
    found.seg.calls[found.index] = { ...found.seg.calls[found.index], ...toolCall };
    return;
  }
  closeThought(container, t);
  const last = container.segments[container.segments.length - 1];
  if (last?.kind === "tools") {
    const index = last.calls.length;
    last.calls.push({ ...toolCall });
    if (id) getCallIndex(container).set(id, { seg: last, index });
  } else {
    const seg: ToolsSegment = { kind: "tools", id: sid(), calls: [{ ...toolCall }] };
    container.segments.push(seg);
    if (id) getCallIndex(container).set(id, { seg, index: 0 });
  }
}

function upsertPlan(container: SegmentContainer, entries: PlanEntry[], t: number): void {
  const cached = planIndexCache.get(container);
  if (cached) {
    cached.entries = entries;
    return;
  }
  const existing = container.segments.find((s): s is Extract<Segment, { kind: "plan" }> => s.kind === "plan");
  if (existing) {
    planIndexCache.set(container, existing);
    existing.entries = entries;
    return;
  }
  closeThought(container, t);
  const seg: Extract<Segment, { kind: "plan" }> = { kind: "plan", id: sid(), entries };
  container.segments.push(seg);
  planIndexCache.set(container, seg);
}

function appendPermission(
  container: SegmentContainer,
  e: {
    requestId: string;
    toolCall?: ToolCall;
    options: PermissionOption[];
    resolved?: { optionId: string | null; auto?: boolean };
  },
  t: number,
): void {
  closeThought(container, t);
  container.segments.push({
    kind: "permission",
    id: sid(),
    requestId: e.requestId,
    toolCall: e.toolCall,
    options: e.options,
    resolved: e.resolved,
  });
}

function finalizeSegments(container: SegmentContainer, stopReason: string, t: number): void {
  closeThought(container, t);
  for (const seg of container.segments) {
    if (seg.kind === "permission" && !seg.resolved) seg.resolved = { optionId: null };
    if (seg.kind === "tools") {
      for (const c of seg.calls) {
        if (c.status === "pending" || c.status === "in_progress") {
          c.status = stopReason === "end_turn" ? "completed" : "failed";
        }
      }
    }
  }
}

// A late/duplicate frame can land on a turn that already ended (see currentTurn),
// so a permission request appended there can never be answered — close it the
// same way turn_end does instead of leaving it unresolved but invisible.
function closeUnansweredPermission(container: SegmentContainer): void {
  const last = container.segments[container.segments.length - 1];
  if (last?.kind === "permission" && !last.resolved) last.resolved = { optionId: null };
}

function currentTurn(tr: Transcript, t: number): Turn {
  let turn = tr.turns[tr.turns.length - 1];
  if (!turn) {
    turn = { id: sid(), user: null, segments: [], startedAt: t, end: null };
    tr.turns.push(turn);
    return turn;
  }
  if (turn.end) {
    // Output that arrives just after its turn ended (a late frame, or a
    // duplicate push) belongs to that turn, not to a new empty one.
    if (t - turn.end.t < 2000) return turn;
    turn = { id: sid(), user: null, segments: [], startedAt: t, end: null };
    tr.turns.push(turn);
  }
  return turn;
}

export function apply(tr: Transcript, events: HostEvent[]): void {
  for (const e of events) applyOne(tr, e);
  tr.version++;
}

function applyOne(tr: Transcript, e: HostEvent): void {
  const t = e.t ?? Date.now();
  switch (e.type) {
    case "user_message": {
      if (e.id) {
        let ids = userTurnIdCache.get(tr);
        if (!ids) {
          ids = new Set(tr.turns.map((turn) => turn.id));
          userTurnIdCache.set(tr, ids);
        }
        if (ids.has(e.id)) return;
        ids.add(e.id);
      }
      const prev = tr.turns[tr.turns.length - 1];
      if (prev && !prev.end) {
        closeThought(prev, t);
        prev.end = { stopReason: "end_turn", t };
      }
      tr.turns.push({
        id: e.id || sid(),
        user: { blocks: e.blocks, t },
        agentId: e.agentId,
        agentName: e.agentName,
        segments: [],
        startedAt: t,
        end: null,
      });
      return;
    }
    case "thought_delta":
      appendThought(currentTurn(tr, t), e.text, t);
      return;
    case "message_delta":
      appendText(currentTurn(tr, t), e.text, t);
      return;
    case "tool_call":
    case "tool_call_update":
      upsertToolCall(currentTurn(tr, t), e.toolCall, t);
      return;
    case "plan":
      upsertPlan(currentTurn(tr, t), e.entries, t);
      return;
    case "permission_request": {
      const turn = currentTurn(tr, t);
      appendPermission(turn, e, t);
      if (turn.end) closeUnansweredPermission(turn);
      return;
    }
    case "permission_resolved": {
      for (let i = tr.turns.length - 1; i >= 0; i--) {
        const segs = tr.turns[i].segments;
        for (let j = segs.length - 1; j >= 0; j--) {
          const seg = segs[j];
          if (seg.kind === "permission" && seg.requestId === e.requestId) {
            seg.resolved = { optionId: e.optionId, auto: e.auto };
            return;
          }
        }
      }
      return;
    }
    case "agent_error": {
      const turn = currentTurn(tr, t);
      turn.segments.push({ kind: "notice", id: sid(), level: "error", text: e.message });
      return;
    }
    case "notice": {
      const turn = tr.turns[tr.turns.length - 1];
      const seg: Extract<Segment, { kind: "notice" }> = {
        kind: "notice",
        id: sid(),
        level: e.level,
        text: e.text,
        agentId: e.agentId,
        agentName: e.agentName,
      };
      const lastSeg = turn?.segments[turn.segments.length - 1];
      if (lastSeg?.kind === "notice" && lastSeg.text === e.text) return;
      if (turn && !turn.end) {
        turn.segments.push(seg);
      } else {
        tr.turns.push({
          id: sid(),
          user: null,
          agentId: e.agentId,
          agentName: e.agentName,
          segments: [seg],
          startedAt: t,
          end: { stopReason: "notice", t },
        });
      }
      return;
    }
    case "turn_end": {
      const last = tr.turns[tr.turns.length - 1];
      if (last?.end) return; // a repeated end for a turn already closed
      const turn = currentTurn(tr, t);
      finalizeSegments(turn, e.stopReason, t);
      turn.end = { stopReason: e.stopReason, error: e.error, durationMs: e.durationMs, t };
      return;
    }
    default:
      return;
  }
}

/** The plain text of a turn's answer, for copying. */
export function answerText(turn: Turn): string {
  return turn.segments
    .filter((s): s is Extract<Segment, { kind: "text" }> => s.kind === "text")
    .map((s) => s.text)
    .join("\n\n")
    .trim();
}

export function userText(blocks: Block[]): string {
  return blocks
    .filter((b): b is Extract<Block, { type: "text" }> => b.type === "text")
    .map((b) => b.text)
    .join("");
}

/** The composer prepends `/skill` to the prompt it sends; bubbles show the skill as a chip instead. */
export function splitSkillPrefix(text: string): { skill: string; rest: string } {
  const lead = text.length - text.trimStart().length;
  const match = /^\/([\w.-]+)(?=\s|$)/.exec(text.slice(lead));
  if (!match) return { skill: "", rest: text };
  return { skill: match[1], rest: text.slice(lead + match[0].length).replace(/^\s+/, "") };
}

// ------------------------------------------------------ Space (Group Chat) reducer

// A member Bot may run several instances in one space session. `botId` always
// names the member; `workerId` ("<botId>~<slot>") and `instanceName` ("前端 #2")
// are only set for parallel instances, so older records keep working unchanged.

export interface SpaceActorRef {
  botId?: string;
  botName?: string;
  workerId?: string;
  instanceName?: string;
}

/** Id of the running instance: what queue, stop and permission calls expect. */
export function spaceActorId(ref: SpaceActorRef): string {
  return ref.workerId || ref.botId || "";
}

/** Display name of the instance; main instances are never numbered. */
export function spaceActorName(ref: SpaceActorRef): string {
  return ref.instanceName || ref.botName || "";
}

export type SpaceItem =
  | {
      kind: "user";
      id: string;
      blocks: Block[];
      mentions?: SpaceMention[];
      t: number;
      seq?: number;
    }
  | {
      kind: "bot_run";
      id: string; // runId
      botId: string;
      botName: string;
      workerId?: string;
      instanceName?: string;
      agentId?: string;
      agentName?: string;
      isLead?: boolean;
      source?: string;
      task?: string;
      dispatchedBy?: string;
      triggerMessageId?: string;
      segments: Segment[];
      startedAt: number;
      end: { stopReason: string; error?: string; durationMs?: number; t: number } | null;
    }
  | {
      kind: "notice";
      id: string;
      level: "info" | "warn" | "error";
      text: string;
      t: number;
      cancelledMessageIds?: string[];
      cancelledMessageSeqs?: number[];
    };

type SpaceBotRun = Extract<SpaceItem, { kind: "bot_run" }>;

export interface SpaceTranscript {
  items: SpaceItem[];
  version: number;
}

interface SpaceIndex {
  userIds: Set<string>;
  byRunId: Map<string, SpaceBotRun>;
  /** Latest run per instance (spaceActorId), so parallel ones never mix. */
  lastByActor: Map<string, SpaceBotRun>;
}

const spaceIndexCache = new WeakMap<SpaceTranscript, SpaceIndex>();

function getSpaceIndex(tr: SpaceTranscript): SpaceIndex {
  let idx = spaceIndexCache.get(tr);
  if (!idx) {
    idx = { userIds: new Set(), byRunId: new Map(), lastByActor: new Map() };
    for (const it of tr.items) {
      if (it.kind === "user") idx.userIds.add(it.id);
      else if (it.kind === "bot_run") {
        idx.byRunId.set(it.id, it);
        idx.lastByActor.set(spaceActorId(it), it);
      }
    }
    spaceIndexCache.set(tr, idx);
  }
  return idx;
}

export function emptySpaceTranscript(): SpaceTranscript {
  return { items: [], version: 0 };
}

function findBotRun(tr: SpaceTranscript, runId?: string, actorId?: string): SpaceBotRun | null {
  const idx = getSpaceIndex(tr);
  if (runId) {
    const hit = idx.byRunId.get(runId);
    if (hit) return hit;
  }
  if (actorId) {
    const last = idx.lastByActor.get(actorId);
    if (last && !last.end) return last;
    for (let i = tr.items.length - 1; i >= 0; i--) {
      const it = tr.items[i];
      if (it.kind === "bot_run" && spaceActorId(it) === actorId && !it.end) return it;
    }
  }
  return null;
}

// Stream events can outlive their run: agents like CodeBuddy keep producing
// after the host already closed the run, and those late deltas arrive without
// a runId (or with none matching an open run). Attach them to the bot's most
// recent run — live push and archive replay share this path, so late output
// stays visible in both instead of silently disappearing.
function findBotRunForStream(tr: SpaceTranscript, runId?: string, actorId?: string): SpaceBotRun | null {
  const run = findBotRun(tr, runId, actorId);
  if (run) return run;
  if (actorId) {
    const last = getSpaceIndex(tr).lastByActor.get(actorId);
    if (last) return last;
  }
  return null;
}

export function applySpace(tr: SpaceTranscript, events: SpaceEvent[]): void {
  for (const e of events) applySpaceOne(tr, e);
  tr.version++;
}

function applySpaceOne(tr: SpaceTranscript, e: SpaceEvent): void {
  const t = e.t ?? Date.now();
  const idx = getSpaceIndex(tr);
  switch (e.type) {
    case "user_message": {
      if (e.id && idx.userIds.has(e.id)) return;
      const id = e.id || sid();
      idx.userIds.add(id);
      tr.items.push({
        kind: "user",
        id,
        blocks: e.blocks,
        mentions: e.mentions,
        t,
        ...(e.seq !== undefined ? { seq: e.seq } : {}),
      });
      return;
    }
    case "bot_run_start": {
      if (e.runId && idx.byRunId.has(e.runId)) return;
      const run: SpaceBotRun = {
        kind: "bot_run",
        id: e.runId || sid(),
        botId: e.botId,
        botName: e.botName || e.botId,
        ...(e.workerId ? { workerId: e.workerId, instanceName: e.instanceName } : {}),
        agentId: e.agentId,
        agentName: e.agentName,
        isLead: e.isLead,
        source: e.source,
        task: e.task,
        dispatchedBy: e.dispatchedBy,
        ...(e.triggerMessageId ? { triggerMessageId: e.triggerMessageId } : {}),
        segments: [],
        startedAt: t,
        end: null,
      };
      tr.items.push(run);
      // Re-read the pushed item so reactive Vue Proxies are indexed consistently.
      const stored = tr.items[tr.items.length - 1] as SpaceBotRun;
      idx.byRunId.set(stored.id, stored);
      idx.lastByActor.set(spaceActorId(stored), stored);
      return;
    }
    case "thought_delta": {
      const run = findBotRunForStream(tr, e.runId, spaceActorId(e));
      if (run) appendThought(run, e.text, t);
      return;
    }
    case "message_delta": {
      const run = findBotRunForStream(tr, e.runId, spaceActorId(e));
      if (run) appendText(run, e.text, t);
      return;
    }
    case "tool_call":
    case "tool_call_update": {
      const run = findBotRunForStream(tr, e.runId, spaceActorId(e));
      if (run) upsertToolCall(run, e.toolCall, t);
      return;
    }
    case "plan": {
      const run = findBotRunForStream(tr, e.runId, spaceActorId(e));
      if (run) upsertPlan(run, e.entries, t);
      return;
    }
    case "space_dispatch": {
      const run = findBotRunForStream(tr, e.runId, spaceActorId(e));
      if (!run) return;
      closeThought(run, t);
      if (e.batchId) {
        const existing = run.segments.find(
          (s): s is Extract<Segment, { kind: "dispatch" }> => s.kind === "dispatch" && s.batchId === e.batchId,
        );
        if (existing) {
          existing.dispatches = e.dispatches ?? [];
          return;
        }
      }
      run.segments.push({
        kind: "dispatch",
        id: sid(),
        batchId: e.batchId,
        dispatches: e.dispatches ?? [],
      });
      return;
    }
    case "permission_request": {
      const run = findBotRunForStream(tr, e.runId, spaceActorId(e));
      if (!run) return;
      appendPermission(run, e, t);
      if (run.end) closeUnansweredPermission(run);
      return;
    }
    case "permission_resolved": {
      for (let i = tr.items.length - 1; i >= 0; i--) {
        const it = tr.items[i];
        if (it.kind !== "bot_run") continue;
        const segs = it.segments;
        for (let j = segs.length - 1; j >= 0; j--) {
          const seg = segs[j];
          if (seg.kind === "permission" && seg.requestId === e.requestId) {
            seg.resolved = { optionId: e.optionId, auto: e.auto };
            return;
          }
        }
      }
      return;
    }
    case "agent_error": {
      const run = findBotRun(tr, e.runId, spaceActorId(e));
      if (run) run.segments.push({ kind: "notice", id: sid(), level: "error", text: e.message });
      else tr.items.push({ kind: "notice", id: sid(), level: "error", text: e.message, t });
      return;
    }
    case "notice": {
      const cancelledMessageIds = e.cancelledMessageIds?.length ? [...e.cancelledMessageIds] : undefined;
      const cancelledMessageSeqs = e.cancelledMessageSeqs?.length ? [...e.cancelledMessageSeqs] : undefined;
      const last = tr.items[tr.items.length - 1];
      if (last?.kind === "notice" && last.text === e.text) {
        if (!cancelledMessageIds && !cancelledMessageSeqs) return;
        if (cancelledMessageIds) {
          last.cancelledMessageIds = [...new Set([...(last.cancelledMessageIds ?? []), ...cancelledMessageIds])];
        }
        if (cancelledMessageSeqs) {
          last.cancelledMessageSeqs = [...new Set([...(last.cancelledMessageSeqs ?? []), ...cancelledMessageSeqs])];
        }
        return;
      }
      tr.items.push({
        kind: "notice",
        id: sid(),
        level: e.level,
        text: e.text,
        t,
        ...(cancelledMessageIds ? { cancelledMessageIds } : {}),
        ...(cancelledMessageSeqs ? { cancelledMessageSeqs } : {}),
      });
      return;
    }
    case "bot_run_end": {
      const run = findBotRun(tr, e.runId, spaceActorId(e));
      if (!run || run.end) return;
      finalizeSegments(run, e.stopReason, t);
      run.end = { stopReason: e.stopReason, error: e.error, durationMs: e.durationMs, t };
      return;
    }
  }
}

const DISPATCH_OPEN_TAG = "<dispatch>";
const DISPATCH_CLOSE_TAG = "</dispatch>";
const DISPATCH_OPEN_TAG_RE = /<dispatch>/gi;
const DISPATCH_CLOSE_TAG_RE = /<\/dispatch>/i;
const DISPATCH_FENCE = "```";

// Mirrors internal/host/space.go dispatchDriftedCloseTags: model-emitted XML
// tool-call closing tags hallucinated instead of </dispatch>.
const DISPATCH_DRIFTED_CLOSE_TAGS = [
  "</parameter>",
  "</function>",
  "</tool_call>",
  "</tool_calls>",
  "</invoke>",
  "</function_calls>",
  "</antml:parameter>",
  "</antml:function>",
  "</antml:invoke>",
  "</antml:function_calls>",
];

// Explicit set to mirror Go's isDispatchSpace: full-width and no-break spaces
// are common in Chinese agent output.
const DISPATCH_SPACE_RE = /[ \t\r\n\u00a0\u3000]/;
const DISPATCH_TRIM_RE = /^[ \t\r\n\u00a0\u3000]+|[ \t\r\n\u00a0\u3000]+$/g;

function trimDispatchSpace(s: string): string {
  return s.replace(DISPATCH_TRIM_RE, "");
}

function dispatchAtLineStart(text: string, i: number): boolean {
  for (; i > 0; i--) {
    const c = text[i - 1];
    if (c === "\n" || c === "\r") return true;
    if (!DISPATCH_SPACE_RE.test(c)) return false;
  }
  return true;
}

function skipDispatchSpace(text: string, i: number): number {
  while (i < text.length && DISPATCH_SPACE_RE.test(text[i])) i++;
  return i;
}

// Mirrors internal/host/space.go: locate a leading JSON object/array (optionally
// inside a ```json fence) and return the end of the JSON value, or 0.
function dispatchPayloadEnd(text: string, from: number): number {
  let i = skipDispatchSpace(text, from);
  if (text.startsWith(DISPATCH_FENCE, i)) {
    i = skipDispatchSpace(text, i + DISPATCH_FENCE.length);
    if (text.slice(i, i + 4).toLowerCase() === "json") i = skipDispatchSpace(text, i + 4);
  }
  if (i >= text.length || (text[i] !== "[" && text[i] !== "{")) return 0;
  const end = jsonValueEnd(text, i);
  return end < 0 ? 0 : end;
}

// Mirrors internal/host/space.go jsonValueEnd: tracks matching bracket types so
// mismatched delimiters such as "{]" are rejected.
function jsonValueEnd(text: string, from: number): number {
  const stack: string[] = [];
  let inString = false;
  let escaped = false;
  for (let i = from; i < text.length; i++) {
    const c = text[i];
    if (inString) {
      if (escaped) escaped = false;
      else if (c === "\\") escaped = true;
      else if (c === '"') inString = false;
      continue;
    }
    if (c === '"') inString = true;
    else if (c === "{") stack.push("}");
    else if (c === "[") stack.push("]");
    else if (c === "}" || c === "]") {
      if (stack.length === 0 || stack[stack.length - 1] !== c) return -1;
      stack.pop();
      if (stack.length === 0) return i + 1;
    }
  }
  return -1;
}

function skipDispatchSuffix(text: string, i: number): number {
  i = skipDispatchSpace(text, i);
  if (text.startsWith(DISPATCH_FENCE, i)) i = skipDispatchSpace(text, i + DISPATCH_FENCE.length);
  return i;
}

function hasPrefixFoldASCII(text: string, pos: number, lowerTag: string): boolean {
  if (pos + lowerTag.length > text.length) return false;
  for (let i = 0; i < lowerTag.length; i++) {
    let c = text.charCodeAt(pos + i);
    if (c >= 65 && c <= 90) c += 32;
    if (c !== lowerTag.charCodeAt(i)) return false;
  }
  return true;
}

// Mirrors internal/host/space.go skipDispatchDriftedCloseTags.
function skipDispatchDriftedCloseTags(text: string, i: number, limit: number): number {
  let pos = i;
  for (;;) {
    const cur = skipDispatchSpace(text, pos);
    if (cur >= limit || text[cur] !== "<") return pos;
    let matched = 0;
    for (const tag of DISPATCH_DRIFTED_CLOSE_TAGS) {
      if (cur + tag.length <= limit && hasPrefixFoldASCII(text, cur, tag)) {
        matched = tag.length;
        break;
      }
    }
    if (matched === 0) return pos;
    pos = skipDispatchSpace(text, cur + matched);
    if (pos > limit) pos = limit;
  }
}

function nextDispatchOpen(
  opens: number[],
  from: number,
  at: number,
  end: number,
): { limit: number; trailingOpen: boolean } {
  for (let i = from; i < opens.length; i++) {
    if (opens[i] >= at) return { limit: opens[i], trailingOpen: true };
  }
  return { limit: end, trailingOpen: false };
}

interface SpaceDispatchBlock {
  start: number;
  end: number;
}

// Mirrors internal/host/space.go spaceDispatchBlocks. A block needs a leading
// JSON payload; literal "<dispatch>" text inside that payload cannot split it.
function spaceDispatchBlocks(text: string): SpaceDispatchBlock[] {
  if (text.indexOf("<") === -1) return [];
  const opens = Array.from(text.matchAll(DISPATCH_OPEN_TAG_RE), (m) => m.index ?? 0);
  if (opens.length === 0) return [];
  const blocks: SpaceDispatchBlock[] = [];
  let consumed = 0;
  for (let i = 0; i < opens.length; i++) {
    const start = opens[i];
    if (start < consumed) continue;
    const tagEnd = start + DISPATCH_OPEN_TAG.length;
    const payloadEnd = dispatchPayloadEnd(text, tagEnd);
    if (payloadEnd > 0) {
      const after = skipDispatchSuffix(text, payloadEnd);
      const { limit, trailingOpen } = nextDispatchOpen(opens, i + 1, after, text.length);
      const close = text.slice(after, limit).search(DISPATCH_CLOSE_TAG_RE);
      if (close !== -1) {
        const end = after + close + DISPATCH_CLOSE_TAG.length;
        blocks.push({ start, end });
        consumed = end;
        continue;
      }
      const end = skipDispatchDriftedCloseTags(text, after, limit);
      const rest = skipDispatchSpace(text, end);
      if (trailingOpen) {
        if (rest !== limit) continue;
      } else if (rest !== text.length && !dispatchAtLineStart(text, start)) {
        continue;
      }
      blocks.push({ start, end });
      consumed = end;
      continue;
    }
    // Not balanced JSON: legacy closed-block detection, plus a malformed
    // trailing block so the UI strips it and the host can warn.
    const { limit } = nextDispatchOpen(opens, i + 1, tagEnd, text.length);
    const close = text.slice(tagEnd, limit).search(DISPATCH_CLOSE_TAG_RE);
    if (close !== -1) {
      const end = tagEnd + close + DISPATCH_CLOSE_TAG.length;
      blocks.push({ start, end });
      consumed = end;
      continue;
    }
    if (i === opens.length - 1 && dispatchAtLineStart(text, start) && looksLikeDispatchPayload(text.slice(tagEnd))) {
      blocks.push({ start, end: text.length });
      consumed = text.length;
    }
  }
  return blocks;
}

function looksLikeDispatchPayload(raw: string): boolean {
  let s = trimDispatchSpace(raw);
  if (s.startsWith(DISPATCH_FENCE)) {
    s = trimDispatchSpace(s.slice(DISPATCH_FENCE.length));
    if (s.slice(0, 4).toLowerCase() === "json") s = trimDispatchSpace(s.slice(4));
  }
  if (s.endsWith(DISPATCH_FENCE)) s = trimDispatchSpace(s.slice(0, -DISPATCH_FENCE.length));
  return s.startsWith("[") || s.startsWith("{");
}

export function stripSpaceDispatchBlocks(text: string): string {
  const blocks = spaceDispatchBlocks(text);
  if (blocks.length === 0) return text.trim();

  let out = "";
  let last = 0;
  for (const block of blocks) {
    if (block.start < last) continue;
    out += text.slice(last, block.start);
    last = block.end;
  }
  return (out + text.slice(last)).trim();
}

const STREAMING_TRAILING_OPEN_RE = /(?:^|\r?\n)[ \t\u00a0\u3000]*<dispatch>(?:[ \t\r\n\u00a0\u3000]*(?:```(?:json)?)?[ \t\r\n\u00a0\u3000]*)?$/i;
const DISPATCH_TO_VALUE_RE = /"to"\s*:\s*"((?:[^"\\]|\\.)+)"/g;

/**
 * Strips `<dispatch>` blocks during live streaming, including an opening
 * `<dispatch>` tag at the tail whose JSON payload has not started arriving yet.
 */
export function stripStreamingSpaceDispatch(text: string): string {
  if (text.indexOf("<") === -1) return text.trim();
  let cur = stripSpaceDispatchBlocks(text);
  for (;;) {
    const next = cur.replace(STREAMING_TRAILING_OPEN_RE, "").trim();
    if (next === cur) return cur;
    cur = next;
  }
}

/**
 * While a Lead run is still streaming (before `space_dispatch` is emitted),
 * detects whether a `<dispatch>` block is being generated and extracts any
 * `"to"` targets already streamed so the UI can show a subtle notification cue.
 */
export function extractPendingSpaceDispatch(text: string): string[] | null {
  if (text.indexOf("<") === -1) return null;
  const blocks = spaceDispatchBlocks(text);
  let slice = "";
  if (blocks.length > 0) {
    const last = blocks[blocks.length - 1];
    slice = text.slice(last.start, last.end);
  } else {
    const trailing = STREAMING_TRAILING_OPEN_RE.exec(text);
    if (!trailing) return null;
    slice = trailing[0];
  }

  const targets: string[] = [];
  const seen = new Set<string>();
  DISPATCH_TO_VALUE_RE.lastIndex = 0;
  for (let m = DISPATCH_TO_VALUE_RE.exec(slice); m; m = DISPATCH_TO_VALUE_RE.exec(slice)) {
    let val = m[1];
    try {
      val = JSON.parse(`"${val}"`) as string;
    } catch {
      // Keep raw capture if escape sequence is still incomplete.
    }
    val = val.trim();
    if (val && !seen.has(val)) {
      seen.add(val);
      targets.push(val);
    }
  }
  return targets;
}

export function spaceBotAnswerText(run: Extract<SpaceItem, { kind: "bot_run" }>): string {
  const raw = run.segments
    .filter((s): s is Extract<Segment, { kind: "text" }> => s.kind === "text")
    .map((s) => s.text)
    .join("\n\n");
  return stripSpaceDispatchBlocks(raw);
}
