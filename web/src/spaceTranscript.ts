import { reactive } from "vue";
import { api } from "./api";
import { applySpace, emptySpaceTranscript, type SpaceItem, type SpaceTranscript } from "./transcript";
import type {
  SpaceDetail,
  SpaceEvent,
  SpaceIndexItem,
  SpaceIndexPage,
  SpaceOpenRun,
  SpacePendingPermission,
  SpaceResumeResult,
  SpaceSessionManifest,
  SpaceShard,
} from "./types";

export interface SpaceTranscriptHost {
  openSpace(spaceId: string, sessionId: string): Promise<SpaceDetail>;
  getSpaceIndexPage(spaceId: string, sessionId: string, pageId: string): Promise<import("./types").SpaceIndexPageResult>;
  getSpaceIndexPageBySeq(spaceId: string, sessionId: string, beforeSeq: number): Promise<import("./types").SpaceIndexPageResult>;
  getSpaceShard(spaceId: string, sessionId: string, itemId: string): Promise<SpaceShard>;
  resumeSpaceStream(spaceId: string, sessionId: string, afterSeq: number): Promise<SpaceResumeResult>;
}

export interface SpaceTranscriptState extends SpaceTranscript {
  mode: "legacy" | "v2";
  index: SpaceIndexItem[];
  pendingPermissions: SpacePendingPermission[];
  openRuns: SpaceOpenRun[];
  latestSeq: number;
  liveStartedMessageIds: string[];
  liveCancelledMessageIds: string[];
  liveCancelledMessageSeqs: number[];
  hasMore: boolean;
  nextBeforeSeq: number;
  loadingOlder: boolean;
  loadingItems: number;
  error: string;
  storageState?: string;
  persistenceError?: string;
  indexHead?: string;
}

export function emptySpaceTranscriptState(): SpaceTranscriptState {
  return {
    ...emptySpaceTranscript(),
    mode: "legacy",
    index: [],
    pendingPermissions: [],
    openRuns: [],
    latestSeq: 0,
    liveStartedMessageIds: [],
    liveCancelledMessageIds: [],
    liveCancelledMessageSeqs: [],
    hasMore: false,
    nextBeforeSeq: 0,
    loadingOlder: false,
    loadingItems: 0,
    error: "",
  };
}

/** Bounded LRU. Reads refresh recency; mutation never grows beyond the cap. */
export class LRUCache<K, V> {
  readonly values = new Map<K, V>();
  constructor(readonly capacity: number, private readonly onEvict?: (key: K, value: V) => void) {
    if (capacity < 1) throw new Error("LRU capacity must be positive");
  }

  get(key: K): V | undefined {
    const value = this.values.get(key);
    if (value === undefined) return undefined;
    this.values.delete(key);
    this.values.set(key, value);
    return value;
  }

  has(key: K): boolean {
    if (!this.values.has(key)) return false;
    this.get(key);
    return true;
  }

  peek(key: K): V | undefined {
    return this.values.get(key);
  }

  set(key: K, value: V): void {
    this.values.delete(key);
    this.values.set(key, value);
    while (this.values.size > this.capacity) {
      const oldest = this.values.keys().next().value!;
      const value = this.values.get(oldest)!;
      this.values.delete(oldest);
      this.onEvict?.(oldest, value);
    }
  }

  delete(key: K): void {
    this.values.delete(key);
  }

  clear(): void {
    this.values.clear();
  }
}

export function compareSpaceItems(a: SpaceIndexItem, b: SpaceIndexItem): number {
  return a.seqStart - b.seqStart || a.seqEnd - b.seqEnd || a.itemId.localeCompare(b.itemId);
}

/** Reduce exactly one canonical item. No event can leak into a neighbouring run. */
export function reduceSpaceItem(events: SpaceEvent[], itemId?: string): SpaceItem[] {
  const tr = emptySpaceTranscript();
  applySpace(tr, events);
  if (itemId && tr.items.length === 1) tr.items[0].id = itemId;
  for (let i = 0; i < tr.items.length; i++) {
    const it = tr.items[i];
    if (it.kind !== "bot_run") continue;
    const prefix = it.id || itemId || `item-${i}`;
    for (let j = 0; j < it.segments.length; j++) {
      const seg = it.segments[j];
      seg.id = `${prefix}:${seg.kind}:${j}`;
    }
  }
  return tr.items;
}

/** Stable fallback identity for older hosts; v2 hosts always supply eventId. */
export function spaceEventKey(e: SpaceEvent): string {
  if (e.eventId) return e.eventId;
  if (e.type === "user_message") return `user:${e.id}`;
  if (e.type === "bot_run_start") return `start:${e.runId}`;
  if (e.type === "permission_request" || e.type === "permission_resolved") return `${e.type}:${e.requestId}`;
  if (e.type === "tool_call" || e.type === "tool_call_update") return `tool:${e.runId ?? ""}:${e.toolCall.toolCallId}`;
  if (e.type === "plan") return `plan:${e.runId ?? ""}`;
  if (e.type === "space_dispatch" && e.batchId) return `dispatch:${e.batchId}`;
  return `${e.type}:${e.seq ?? ""}:${e.t ?? ""}:${JSON.stringify(e)}`;
}

const rawEventFingerprints = new WeakMap<Map<string, SpaceEvent>, Map<string, string>>();

export function putCanonicalEvent(target: Map<string, SpaceEvent>, event: SpaceEvent): boolean {
  const key = spaceEventKey(event);
  const previous = target.get(key);
  if (previous && event.seq !== undefined && previous.seq !== undefined) {
    if (event.seq < previous.seq) return false;
    // A raw frame that arrives with the seq of an already folded delta is the
    // last frame of that fold; replacing the folded text would lose the rest.
    if (event.seq === previous.seq && isStreamingDelta(event) && isStreamingDelta(previous)) return false;
  }
  let fingerprints = rawEventFingerprints.get(target);
  if (!fingerprints) rawEventFingerprints.set(target, (fingerprints = new Map()));
  const fingerprint = JSON.stringify(event);
  // A repeated raw frame is a no-op even though the folded delta now contains
  // more text than that individual frame.
  if (fingerprints.get(key) === fingerprint) return false;
  fingerprints.set(key, fingerprint);
  // The host folds permission_resolved into the request under the same
  // eventId. Live pushes arrive as separate frames, so merge them the same way
  // instead of letting the resolution replace the request (and its options).
  if (previous && previous.type === "permission_request" && event.type === "permission_resolved") {
    target.set(key, { ...previous, resolved: { optionId: event.optionId, auto: event.auto } });
    return true;
  }
  if (previous && previous.type === "permission_resolved" && event.type === "permission_request") {
    target.set(key, { ...event, resolved: { optionId: previous.optionId, auto: previous.auto } });
    return true;
  }
  if (previous && (event.type === "message_delta" || event.type === "thought_delta")) {
    const advances = event.seq === undefined || previous.seq === undefined || event.seq > previous.seq;
    if (advances) {
      const previousText = (previous as Extract<SpaceEvent, { type: "message_delta" | "thought_delta" }>).text;
      const nextText = (event as Extract<SpaceEvent, { type: "message_delta" | "thought_delta" }>).text;
      target.set(key, { ...event, text: previousText + nextText });
      return true;
    }
  }
  if (previous && (event.type === "tool_call" || event.type === "tool_call_update")) {
    const previousCall = (previous as Extract<SpaceEvent, { type: "tool_call" | "tool_call_update" }>).toolCall;
    const nextCall = (event as Extract<SpaceEvent, { type: "tool_call" | "tool_call_update" }>).toolCall;
    target.set(key, { ...event, toolCall: { ...previousCall, ...nextCall } });
    return true;
  }
  // Canonical shard snapshots and cursor replacements supersede the old event;
  // they are never appended as another transcript entry.
  target.set(key, event);
  return true;
}

function isStreamingDelta(event: SpaceEvent): boolean {
  return event.type === "message_delta" || event.type === "thought_delta";
}

function asV2(detail: SpaceDetail): boolean {
  if (detail.storageState === "legacy" || detail.storageState === "failed") return false;
  if (detail.manifest || detail.indexPage || detail.items?.length || detail.storageState === "v2" || detail.storageState === "migrating") return true;
  return !detail.events?.length && detail.latestSeq > 0;
}

/**
 * One session's transcript. All async work captures a generation: switching away
 * invalidates responses even when the user returns before an old request finishes.
 */
export class SpaceTranscriptSession {
  readonly state = reactive<SpaceTranscriptState>(emptySpaceTranscriptState());
  readonly pages = new LRUCache<string, SpaceIndexPage>(8, (_id, page) => this.evictPage(page));
  readonly shards = new LRUCache<string, SpaceShard>(256, (id) => {
    const events = this.canonical.get(id);
    if (events) rawEventFingerprints.delete(events);
    this.canonical.delete(id);
    this.pushedEvents.delete(id);
    this.shardSnapshotSeq.delete(id);
    this.reducedCache.delete(id);
  });
  private readonly summaries = new Map<string, SpaceIndexItem>();
  private readonly canonical = new Map<string, Map<string, SpaceEvent>>();
  private readonly pushedEvents = new Map<string, Map<string, SpaceEvent>>();
  private readonly shardSnapshotSeq = new Map<string, number>();
  private readonly reducedCache = new Map<string, SpaceItem[]>();
  private readonly pendingLoads = new Map<string, Promise<void>>();
  private readonly pendingPermissions = new Map<string, SpacePendingPermission>();
  // Seqs of pushed events that could not be applied locally. Resume must not
  // start past them, because the host skips items with SeqEnd <= afterSeq.
  private readonly pendingSeqs = new Set<number>();
  private readonly openRuns = new Map<string, SpaceOpenRun>();
  private buffered: SpaceEvent[] = [];
  private flushTimer: ReturnType<typeof setTimeout> | null = null;
  private resumeScheduled = false;
  private rebuildDirty = false;
  private resumeChain: Promise<void> = Promise.resolve();
  private generation = 0;
  private disposed = false;

  constructor(
    readonly spaceId: string,
    readonly sessionId: string,
    private readonly host: SpaceTranscriptHost = api,
  ) {}

  private current(gen: number): boolean {
    return !this.disposed && gen === this.generation;
  }

  private rebuild(): void {
    this.rebuildDirty = false;
    if (this.state.mode === "legacy") return;
    const items: SpaceItem[] = [];
    for (const summary of [...this.summaries.values()].sort(compareSpaceItems)) {
      const shard = this.shards.peek(summary.itemId);
      if (!shard) continue;
      let reduced = this.reducedCache.get(summary.itemId);
      if (!reduced) {
        reduced = reduceSpaceItem(
          [...(this.canonical.get(summary.itemId)?.values() ?? [])].sort(
            (a, b) => (a.seq ?? 0) - (b.seq ?? 0) || (a.t ?? 0) - (b.t ?? 0),
          ),
          summary.itemId,
        );
        this.reducedCache.set(summary.itemId, reduced);
      }
      items.push(...reduced);
    }
    this.state.items = items;
    this.state.index = [...this.summaries.values()].sort(compareSpaceItems);
    this.syncLiveState();
    this.state.version++;
  }

  private syncLiveState(): void {
    const permissions = new Map<string, SpacePendingPermission>();
    for (const p of this.pendingPermissions.values()) permissions.set(p.requestId, p);
    const runs = new Map<string, SpaceOpenRun>();
    for (const r of this.openRuns.values()) runs.set(r.itemId, r);
    for (const item of this.state.items) {
      if (item.kind !== "bot_run") continue;
      if (item.end) runs.delete(item.id);
      else runs.set(item.id, { runId: item.id, botId: item.botId, botName: item.botName, workerId: item.workerId, instanceName: item.instanceName, itemId: item.id, seqStart: item.startedAt, updatedAt: Date.now() });
      for (const seg of item.segments) {
        if (seg.kind !== "permission") continue;
        if (seg.resolved) permissions.delete(seg.requestId);
        else permissions.set(seg.requestId, {
          requestId: seg.requestId,
          runId: item.id,
          botId: item.botId,
          workerId: item.workerId,
          toolCallId: seg.toolCall?.toolCallId,
          title: seg.toolCall?.title || seg.toolCall?.kind,
          updatedAt: Date.now(),
        });
      }
    }
    for (const [itemId, events] of this.canonical) {
      const list = [...events.values()];
      const runStart = list.find((e) => e.type === "bot_run_start") as Extract<SpaceEvent, { type: "bot_run_start" }> | undefined;
      const runEnd = list.find((e) => e.type === "bot_run_end") as Extract<SpaceEvent, { type: "bot_run_end" }> | undefined;
      if (runStart && !runEnd) {
        const summary = this.summaries.get(itemId);
        runs.set(itemId, { runId: runStart.runId, botId: runStart.botId ?? summary?.botId, botName: runStart.botName ?? summary?.botName, workerId: runStart.workerId ?? summary?.workerId, instanceName: runStart.instanceName ?? summary?.instanceName, itemId, seqStart: runStart.seq ?? summary?.seqStart ?? 0, updatedAt: runStart.t ?? Date.now() });
      }
      const resolved = new Set(list.filter((e) => e.type === "permission_resolved").map((e) => (e as Extract<SpaceEvent, { type: "permission_resolved" }>).requestId));
      for (const event of events.values()) {
        if (event.type !== "permission_request") continue;
        const request = event as Extract<SpaceEvent, { type: "permission_request" }>;
        if (request.resolved || resolved.has(request.requestId)) continue;
        const summary = this.summaries.get(itemId);
        permissions.set(request.requestId, {
          requestId: request.requestId, runId: request.runId, botId: request.botId ?? summary?.botId, workerId: request.workerId ?? summary?.workerId,
          toolCallId: request.toolCall?.toolCallId, title: request.toolCall?.title || request.toolCall?.kind, updatedAt: request.t ?? Date.now(),
        });
      }
    }
    this.state.pendingPermissions = [...permissions.values()].sort((a, b) => a.requestId.localeCompare(b.requestId));
    this.state.openRuns = [...runs.values()].sort((a, b) => a.seqStart - b.seqStart);
  }

  private mergeSummary(item: SpaceIndexItem): void {
    const previous = this.summaries.get(item.itemId);
    const merged: SpaceIndexItem = previous
      ? {
          ...previous,
          ...item,
          seqStart: Math.min(previous.seqStart, item.seqStart),
          seqEnd: Math.max(previous.seqEnd, item.seqEnd),
          botId: item.botId || previous.botId,
          botName: item.botName || previous.botName,
          workerId: item.workerId || previous.workerId,
          instanceName: item.instanceName || previous.instanceName,
          preview: item.preview || previous.preview,
          hasArtifacts: Boolean(previous.hasArtifacts || item.hasArtifacts),
          triggerMessageId: item.triggerMessageId || previous.triggerMessageId,
          cancelledMessageIds: item.cancelledMessageIds?.length
            ? [...new Set([...(previous.cancelledMessageIds ?? []), ...item.cancelledMessageIds])]
            : previous.cancelledMessageIds,
          cancelledMessageSeqs: item.cancelledMessageSeqs?.length
            ? [...new Set([...(previous.cancelledMessageSeqs ?? []), ...item.cancelledMessageSeqs])]
            : previous.cancelledMessageSeqs,
        }
      : item;
    this.summaries.set(item.itemId, merged);
    this.state.latestSeq = Math.max(this.state.latestSeq, merged.seqEnd);
    this.state.nextBeforeSeq = Math.min(this.state.nextBeforeSeq || Number.MAX_SAFE_INTEGER, merged.seqStart);
  }

  private acceptShard(shard: SpaceShard, deferRebuild = false): boolean {
    const snapshotSeq = shard.events.reduce((latest, event) => Math.max(latest, event.seq ?? 0), 0);
    if (snapshotSeq < (this.shardSnapshotSeq.get(shard.item.itemId) ?? -1)) return false;
    this.mergeSummary(shard.item);
    let events = this.canonical.get(shard.item.itemId);
    if (!events) this.canonical.set(shard.item.itemId, (events = new Map()));
    const pushed = this.pushedEvents.get(shard.item.itemId);
    const newer = pushed ? [...pushed.values()].filter((event) => (event.seq ?? 0) > snapshotSeq) : [];
    events.clear();
    rawEventFingerprints.delete(events);
    for (const event of shard.events) putCanonicalEvent(events, event);
    for (const event of newer) putCanonicalEvent(events, event);
    if (pushed) {
      for (const [key, event] of pushed) {
        if ((event.seq ?? 0) <= snapshotSeq) pushed.delete(key);
      }
      if (pushed.size === 0) this.pushedEvents.delete(shard.item.itemId);
    }
    this.shardSnapshotSeq.set(shard.item.itemId, snapshotSeq);
    this.reducedCache.delete(shard.item.itemId);
    this.shards.set(shard.item.itemId, shard);
    if (deferRebuild) this.rebuildDirty = true;
    else this.rebuild();
    return true;
  }

  private evictPage(page: SpaceIndexPage): void {
    const retained = new Set<string>([...this.openRuns.keys(), ...[...this.pendingPermissions.values()].map((p) => p.runId ?? "")]);
    for (const item of [...this.summaries.values()].sort((a, b) => b.seqEnd - a.seqEnd).slice(0, 256)) retained.add(item.itemId);
    for (const loaded of this.pages.values.values()) for (const item of loaded.items) retained.add(item.itemId);
    for (const item of page.items) {
      if (retained.has(item.itemId)) continue;
      this.summaries.delete(item.itemId);
      this.shards.delete(item.itemId);
      const events = this.canonical.get(item.itemId);
      if (events) rawEventFingerprints.delete(events);
      this.canonical.delete(item.itemId);
      this.pushedEvents.delete(item.itemId);
      this.shardSnapshotSeq.delete(item.itemId);
      this.reducedCache.delete(item.itemId);
    }
  }

  private acceptPage(page: SpaceIndexPage): void {
    if (page.sessionId !== this.sessionId || this.pages.has(page.pageId)) return;
    this.pages.set(page.pageId, page);
    for (const item of page.items) this.mergeSummary(item);
  }

  async open(detail: SpaceDetail, catchUp = true): Promise<void> {
    const gen = ++this.generation;
    this.clear();
    this.state.error = "";
    this.state.storageState = detail.storageState ?? detail.manifest?.storageState;
    this.state.persistenceError = detail.manifest?.persistenceError;
    if (!asV2(detail)) {
      this.state.mode = "legacy";
      this.state.latestSeq = detail.latestSeq || 0;
      applySpace(this.state, detail.events ?? []);
      this.syncLiveState();
      return;
    }
    this.state.mode = "v2";
    this.state.latestSeq = detail.latestSeq || detail.manifest?.latestSeq || 0;
    this.state.hasMore = detail.hasMore;
    this.state.nextBeforeSeq = detail.nextBeforeSeq;
    this.state.indexHead = detail.indexHead || detail.manifest?.indexHead;
    for (const p of detail.manifest?.pendingPermissions ?? []) this.pendingPermissions.set(p.requestId, p);
    for (const r of detail.manifest?.openRuns ?? []) this.openRuns.set(r.itemId, r);
    if (detail.indexPage) this.acceptPage(detail.indexPage);
    else for (const item of detail.items ?? []) this.mergeSummary(item);
    this.rebuild();
    const queued = this.buffered;
    this.buffered = [];
    this.applyCanonicalBatch(queued);
    // Push frames are not a cursor: ask the authoritative log for anything missed
    // while OpenSpace was in flight.
    if (catchUp) await this.resume();
    void this.flush();
  }

  push(events: SpaceEvent[]): void {
    if (this.disposed || !events.length) return;
    this.buffered.push(...events);
    if (this.flushTimer === null) this.flushTimer = setTimeout(() => this.flush(), 16);
  }

  flush(): void {
    if (this.flushTimer !== null) clearTimeout(this.flushTimer);
    this.flushTimer = null;
    if (this.disposed || !this.buffered.length) return;
    const batch = this.buffered;
    this.buffered = [];
    this.applyCanonicalBatch(batch);
  }

  private applyCanonicalBatch(events: SpaceEvent[]): void {
    if (!events.length) return;
    this.rememberLiveMessageMetadata(events);
    if (this.state.mode === "legacy") {
      applySpace(this.state, events);
      this.syncLiveState();
      return;
    }
    const ordered = [...events].sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0));
    const changed = new Set<string>();
    let needsResume = false;
    for (const event of ordered) {
      const itemId = event.itemId || this.findItemForEvent(event);
      if (!itemId) { this.markPendingSeq(event); needsResume = true; continue; }
      const summary = this.summaries.get(itemId);
      if (!summary) {
        // The host may push before its index update. Resume from the last
        // authoritative cursor to obtain the summary and complete shard.
        this.markPendingSeq(event);
        needsResume = true;
        continue;
      }
      let target = this.canonical.get(itemId);
      if (!target) this.canonical.set(itemId, (target = new Map()));
      if (!this.shards.has(itemId)) { this.markPendingSeq(event); needsResume = true; }
      if (putCanonicalEvent(target, event)) {
        changed.add(itemId);
        let pushed = this.pushedEvents.get(itemId);
        if (!pushed) this.pushedEvents.set(itemId, (pushed = new Map()));
        pushed.set(spaceEventKey(event), event);
      }
      if (this.shards.has(itemId)) this.state.latestSeq = Math.max(this.state.latestSeq, event.seq ?? 0);
    }
    if (changed.size) {
      for (const itemId of changed) this.reducedCache.delete(itemId);
      this.rebuild();
    } else this.syncLiveState();
    if (needsResume && !this.resumeScheduled) {
      this.resumeScheduled = true;
      const gen = this.generation;
      setTimeout(() => {
        if (!this.current(gen)) return;
        this.resumeScheduled = false;
        void this.resume(gen);
      }, 0);
    }
  }

  private rememberLiveMessageMetadata(events: SpaceEvent[]): void {
    const started = new Set(this.state.liveStartedMessageIds);
    const cancelledIds = new Set(this.state.liveCancelledMessageIds);
    const cancelledSeqs = new Set(this.state.liveCancelledMessageSeqs);
    let changed = false;
    for (const event of events) {
      if (event.type === "bot_run_start" && event.triggerMessageId && !started.has(event.triggerMessageId)) {
        started.add(event.triggerMessageId);
        changed = true;
      } else if (event.type === "notice") {
        for (const id of event.cancelledMessageIds ?? []) {
          if (id && !cancelledIds.has(id)) {
            cancelledIds.add(id);
            changed = true;
          }
        }
        for (const seq of event.cancelledMessageSeqs ?? []) {
          if (seq > 0 && !cancelledSeqs.has(seq)) {
            cancelledSeqs.add(seq);
            changed = true;
          }
        }
      }
    }
    if (!changed) return;
    this.state.liveStartedMessageIds = [...started].slice(-512);
    this.state.liveCancelledMessageIds = [...cancelledIds].slice(-512);
    this.state.liveCancelledMessageSeqs = [...cancelledSeqs].slice(-512);
  }

  private markPendingSeq(event: SpaceEvent): void {
    if (event.seq !== undefined) this.pendingSeqs.add(event.seq);
  }

  private resumeCursor(): number {
    if (this.pendingSeqs.size === 0) return this.state.latestSeq;
    let floor = Infinity;
    for (const seq of this.pendingSeqs) floor = Math.min(floor, seq);
    return Math.max(0, Math.min(this.state.latestSeq, floor - 1));
  }

  private clearCoveredPending(from: number, through: number): void {
    for (const seq of [...this.pendingSeqs]) {
      if (seq > from && seq <= through) this.pendingSeqs.delete(seq);
    }
  }

  private findItemForEvent(event: SpaceEvent): string | undefined {
    if (event.runId) {
      for (const [id, summary] of this.summaries) {
        if (id === event.runId || summary.itemId === event.runId) return id;
      }
    }
    if (event.type === "user_message") return this.summaries.get(event.id)?.itemId ?? event.id;
    if (event.type === "notice" || event.type === "agent_error") {
      const id = (event as Extract<SpaceEvent, { type: "notice" | "agent_error" }> & { id?: string }).id;
      if (id) return this.summaries.get(id)?.itemId ?? id;
      return undefined;
    }
    return undefined;
  }

  private async resumeLoop(gen: number, afterSeq: number, coverFrom = afterSeq): Promise<void> {
    let cursor = afterSeq;
    // Bound catch-up work so a busy host cannot monopolise the UI thread.
    for (let page = 0; page < 32; page++) {
      const result = await this.host.resumeSpaceStream(this.spaceId, this.sessionId, cursor);
      if (!this.current(gen)) return;
      for (const item of result.items) this.mergeSummary(item);
      let acceptedShard = false;
      for (const shard of result.shards) {
        if (this.acceptShard(shard, true)) acceptedShard = true;
      }
      if (acceptedShard || result.items.length > 0) this.rebuild();
      const latestSeen = this.state.latestSeq;
      this.state.latestSeq = Math.max(this.state.latestSeq, result.latestSeq, cursor);
      if (result.resetRequired) {
        // Caller performs a fresh open; no partial cursor state is trusted.
        throw new ResumeResetError();
      }
      const next = result.nextAfterSeq || result.latestSeq;
      if (!result.complete && next <= cursor) break;
      cursor = next;
      if (result.complete) {
        this.clearCoveredPending(coverFrom, result.latestSeq);
        this.state.latestSeq = Math.max(this.state.latestSeq, cursor);
        if (result.latestSeq < latestSeen) continue;
        return;
      }
    }
    // More catch-up pages remain; continue without blocking the current frame.
    if (this.current(gen)) setTimeout(() => void this.resume(gen, cursor, coverFrom), 0);
  }

  async resume(gen = this.generation, afterSeq?: number, coverFrom?: number): Promise<void> {
    if (this.disposed || this.state.mode !== "v2") return;
    const task = this.resumeChain.then(() => {
      if (!this.current(gen)) return;
      const cursor = afterSeq ?? this.resumeCursor();
      return this.resumeLoop(gen, cursor, coverFrom ?? cursor);
    });
    this.resumeChain = task.then(() => undefined, () => undefined);
    try {
      await task;
    } catch (error) {
      if (!this.current(gen)) return;
      if (error instanceof ResumeResetError) {
        const detail = await this.host.openSpace(this.spaceId, this.sessionId);
        if (!this.current(gen)) return;
        await this.open(detail, false);
        const resetGen = this.generation;
        if (this.current(resetGen)) await this.resumeLoop(resetGen, this.resumeCursor());
        return;
      }
      this.state.error = error instanceof Error ? error.message : String(error);
    }
  }

  async loadOlder(): Promise<void> {
    const gen = this.generation;
    if (this.disposed || this.state.mode !== "v2" || !this.state.hasMore || this.state.loadingOlder) return;
    this.state.loadingOlder = true;
    this.state.error = "";
    try {
      const result = await this.host.getSpaceIndexPageBySeq(this.spaceId, this.sessionId, this.state.nextBeforeSeq);
      if (!this.current(gen)) return;
      if (result.page) this.acceptPage(result.page);
      else for (const item of result.items) this.mergeSummary(item);
      this.state.hasMore = result.hasMore;
      this.state.nextBeforeSeq = result.nextBeforeSeq;
      this.state.latestSeq = Math.max(this.state.latestSeq, result.latestSeq);
      this.rebuild();
    } catch (error) {
      if (this.current(gen)) this.state.error = error instanceof Error ? error.message : String(error);
    } finally {
      if (this.current(gen)) this.state.loadingOlder = false;
    }
  }

  async ensureItem(itemId: string): Promise<void> {
    if (this.disposed || this.state.mode !== "v2") return;
    if (this.shards.has(itemId)) { this.shards.get(itemId); return; }
    const pending = this.pendingLoads.get(itemId);
    if (pending) return pending;
    const gen = this.generation;
    const task = (async () => {
      this.state.loadingItems++;
      try {
        const shard = await this.host.getSpaceShard(this.spaceId, this.sessionId, itemId);
        if (this.current(gen)) this.acceptShard(shard, true);
      } catch (error) {
        if (this.current(gen)) this.state.error = error instanceof Error ? error.message : String(error);
      } finally {
        this.pendingLoads.delete(itemId);
        if (this.current(gen)) {
          this.state.loadingItems--;
          if (this.state.loadingItems === 0 && this.rebuildDirty) this.rebuild();
        }
      }
    })();
    this.pendingLoads.set(itemId, task);
    return task;
  }

  async ensurePage(pageId: string): Promise<void> {
    if (this.disposed || this.state.mode !== "v2" || this.pages.has(pageId)) return;
    const gen = this.generation;
    const result = await this.host.getSpaceIndexPage(this.spaceId, this.sessionId, pageId);
    if (!this.current(gen)) return;
    if (result.page) {
      this.acceptPage(result.page);
      this.rebuild();
    } else if (result.items?.length) {
      for (const item of result.items) this.mergeSummary(item);
      this.rebuild();
    }
  }

  private clear(): void {
    if (this.flushTimer !== null) clearTimeout(this.flushTimer);
    this.flushTimer = null;
    this.buffered = [];
    this.resumeScheduled = false;
    this.rebuildDirty = false;
    this.pages.clear();
    this.shards.clear();
    this.summaries.clear();
    this.canonical.clear();
    this.pushedEvents.clear();
    this.shardSnapshotSeq.clear();
    this.reducedCache.clear();
    this.pendingLoads.clear();
    this.pendingPermissions.clear();
    this.openRuns.clear();
    this.pendingSeqs.clear();
    this.state.items = [];
    this.state.index = [];
    this.state.pendingPermissions = [];
    this.state.openRuns = [];
    this.state.latestSeq = 0;
    this.state.liveStartedMessageIds = [];
    this.state.liveCancelledMessageIds = [];
    this.state.liveCancelledMessageSeqs = [];
    this.state.hasMore = false;
    this.state.nextBeforeSeq = 0;
    this.state.loadingOlder = false;
    this.state.loadingItems = 0;
    this.state.error = "";
    // A disposed session is never reused; open() starts a fresh generation.
  }

  dispose(): void {
    this.generation++;
    this.disposed = true;
    this.clear();
  }
}

export class ResumeResetError extends Error {}
