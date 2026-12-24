import { describe, expect, it, vi } from "vitest";
import type { SpaceDetail, SpaceEvent, SpaceIndexItem, SpaceIndexPage, SpaceIndexPageResult, SpaceResumeResult, SpaceShard } from "./types";
import {
  LRUCache,
  SpaceTranscriptSession,
  putCanonicalEvent,
  reduceSpaceItem,
  type SpaceTranscriptHost,
} from "./spaceTranscript";
import {
  applySpace,
  emptySpaceTranscript,
  spaceActorId,
  spaceActorName,
  spaceBotAnswerText,
  type SpaceTranscript,
} from "./transcript";

vi.mock("./api", () => ({ api: {} }));

const ref = { path: "shard", size: 1, encoding: "json", schemaVersion: 2, sealed: false };
function item(id: string, seq: number, botId = "worker"): SpaceIndexItem {
  return { itemId: id, kind: id.startsWith("run") ? "bot_run" : "user", seqStart: seq, seqEnd: seq, t: seq * 1000, updatedAt: seq, botId, shard: ref };
}
function page(id: string, items: SpaceIndexItem[], seqStart: number, seqEnd: number, prevPage?: string): SpaceIndexPage {
  return { pageId: id, spaceId: "space", sessionId: "session", seqStart, seqEnd, items, sealed: true, ref, prevPage };
}
function start(seq: number, runId = "run-1"): SpaceEvent {
  return { type: "bot_run_start", eventId: `start-${runId}`, seq, runId, botId: "worker", botName: "Worker", t: seq * 1000 };
}
function delta(seq: number, text: string, runId = "run-1"): SpaceEvent {
  return { type: "message_delta", eventId: `text-${runId}`, seq, runId, botId: "worker", text, t: seq * 1000 };
}
function detail(summary: SpaceIndexItem, events: SpaceEvent[], latestSeq: number): SpaceDetail {
  return {
    space: { id: "space", name: "Space", memberBotIds: [], createdAt: 0, updatedAt: 0, status: "idle" },
    session: { id: "session", name: "Session", createdAt: 0, updatedAt: 0 },
    sessions: [], members: [], storageState: "v2", latestSeq, indexHead: "head", hasMore: false, nextBeforeSeq: 0,
    indexPage: page("head", [summary], summary.seqStart, summary.seqEnd),
  };
}
function harness(initial: SpaceDetail, shards: Record<string, SpaceShard> = {}) {
  const host = {
    openSpace: vi.fn(async () => initial),
    getSpaceIndexPage: vi.fn(async (_s: string, _ss: string, id: string): Promise<SpaceIndexPageResult> => ({ page: page(id, [], 0, 0), items: [], latestSeq: initial.latestSeq, hasMore: false, nextBeforeSeq: 0 })),
    getSpaceIndexPageBySeq: vi.fn(async (): Promise<SpaceIndexPageResult> => ({ items: [] as SpaceIndexItem[], latestSeq: initial.latestSeq, hasMore: false, nextBeforeSeq: 0 })),
    getSpaceShard: vi.fn(async (_s: string, _ss: string, id: string) => shards[id]),
    resumeSpaceStream: vi.fn(async (_s: string, _ss: string, afterSeq: number): Promise<SpaceResumeResult> => ({ latestSeq: Math.max(initial.latestSeq, afterSeq), items: [], shards: [], nextAfterSeq: 0, complete: true })),
  } satisfies SpaceTranscriptHost;
  return { host, session: new SpaceTranscriptSession("space", "session", host) };
}

describe("space transcript sharding", () => {
  it("orders an older index page before live items without reordering live runs", async () => {
    const older = item("user-old", 10);
    const live = item("run-1", 20);
    const { session, host } = harness(detail(live, [], 20), {
      "run-1": { item: live, events: [start(20), delta(21, "live")] },
      "user-old": { item: older, events: [{ type: "user_message", id: older.itemId, eventId: older.itemId, seq: 10, blocks: [{ type: "text", text: "old" }], t: 10_000 }] },
    });
    await session.open(detail(live, [], 20));
    await session.ensureItem("run-1");
    host.getSpaceIndexPageBySeq.mockResolvedValueOnce({ page: page("older", [older], 10, 10), items: [older], latestSeq: 20, hasMore: false, nextBeforeSeq: 0 });
    await session.loadOlder();
    await session.ensureItem("user-old");
    session.push([delta(22, "!")]);
    session.flush();
    expect(session.state.index.map((i) => i.itemId)).toEqual(["user-old", "run-1"]);
    expect(session.state.items.map((i) => i.id)).toEqual(["user-old", "run-1"]);
    const run = session.state.items[1];
    expect(run.kind === "bot_run" && run.segments[0].kind === "text" && run.segments[0].text).toBe("live!");
  });

  it("replaces canonical updates idempotently and folds only advancing deltas", async () => {
    const summary = item("run-1", 20);
    const tool = (seq: number, status: "in_progress" | "completed"): SpaceEvent => ({
      type: "tool_call_update", eventId: "tool-event", seq, runId: "run-1", toolCall: { toolCallId: "call-1", status, title: `title-${status}` },
    });
    const { session } = harness(detail(summary, [], 20), { "run-1": { item: summary, events: [start(20), tool(21, "in_progress")] } });
    await session.open(detail(summary, [], 20));
    await session.ensureItem("run-1");
    session.push([tool(22, "completed")]);
    session.flush();
    session.push([tool(22, "completed")]);
    session.flush();
    session.push([delta(23, "a"), delta(24, "b"), delta(24, "b")]);
    session.flush();
    const run = session.state.items[0];
    expect(run.kind).toBe("bot_run");
    if (run.kind !== "bot_run") return;
    const tools = run.segments.flatMap((s) => s.kind === "tools" ? s.calls : []);
    expect(tools).toHaveLength(1);
    expect(tools[0]).toMatchObject({ status: "completed", title: "title-completed" });
    const texts = run.segments.flatMap((s) => s.kind === "text" ? [s.text] : []);
    expect(texts).toEqual(["ab"]);

    const canonical = new Map<string, SpaceEvent>();
    putCanonicalEvent(canonical, delta(1, "hello"));
    // Same seq means the frame is already part of the folded delta; replacing
    // it would drop the earlier text.
    putCanonicalEvent(canonical, delta(1, "hello world"));
    expect((canonical.get("text-run-1") as Extract<SpaceEvent, { type: "message_delta" }>)?.text).toBe("hello");
  });

  it("resumes from the persisted cursor and treats resetRequired as a fresh open", async () => {
    const summary = item("run-1", 20);
    const { session, host } = harness(detail(summary, [], 20));
    await session.open(detail(summary, [], 20));
    expect(host.resumeSpaceStream).toHaveBeenLastCalledWith("space", "session", 20);
    host.resumeSpaceStream.mockResolvedValueOnce({
      latestSeq: 25, items: [], shards: [{ item: summary, events: [start(20), delta(21, "caught up")] }], nextAfterSeq: 25, complete: true,
    });
    await session.resume();
    expect(host.resumeSpaceStream).toHaveBeenLastCalledWith("space", "session", 20);
    expect(session.state.latestSeq).toBe(25);
    await session.resume();
    expect(host.resumeSpaceStream).toHaveBeenLastCalledWith("space", "session", 25);

    host.resumeSpaceStream.mockResolvedValueOnce({ latestSeq: 0, items: [], shards: [], nextAfterSeq: 0, complete: false, resetRequired: true });
    const replacement = detail(summary, [], 25);
    host.openSpace.mockResolvedValueOnce(replacement);
    await session.resume();
    expect(host.openSpace).toHaveBeenCalledTimes(1);
    expect(session.state.latestSeq).toBe(25);
  });

  it("evicts index pages and shards with bounded per-session LRUs", async () => {
    const cache = new LRUCache<string, number>(2);
    cache.set("a", 1); cache.set("b", 2); cache.get("a"); cache.set("c", 3);
    expect([...cache.values.keys()]).toEqual(["a", "c"]);

    const summary = item("run-1", 1);
    const shards: Record<string, SpaceShard> = {};
    for (let i = 0; i < 260; i++) {
      const current = { ...summary, itemId: `run-${i}` };
      shards[current.itemId] = { item: current, events: [start(1, current.itemId)] };
    }
    const initial = detail(summary, [], 1);
    initial.hasMore = true;
    const { session, host } = harness(initial, shards);
    await session.open(initial);
    for (let i = 0; i < 260; i++) await session.ensureItem(`run-${i}`);
    expect(session.shards.values.size).toBe(256);
    expect(session.shards.has("run-0")).toBe(false);
    expect(session.shards.has("run-259")).toBe(true);

    for (let i = 0; i < 10; i++) {
      const older = { ...summary, itemId: `old-${i}`, seqStart: i + 2, seqEnd: i + 2 };
      host.getSpaceIndexPageBySeq.mockResolvedValueOnce({ page: page(`old-${i}`, [older], older.seqStart, older.seqEnd), items: [older], latestSeq: 1, hasMore: i < 9, nextBeforeSeq: older.seqStart });
      await session.loadOlder();
    }
    expect(session.pages.values.size).toBe(8);
    expect(session.pages.has("head")).toBe(false);
  });

  it("discards shard and older-page responses from an older session generation", async () => {
    const old = item("run-old", 1);
    const fresh = item("run-fresh", 2);
    let resolveOld!: (shard: SpaceShard) => void;
    const initial = detail(old, [], 1);
    initial.hasMore = true;
    const { session, host } = harness(initial, { "run-fresh": { item: fresh, events: [start(2, "run-fresh")] } });
    await session.open(initial);
    host.getSpaceShard.mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }));
    const staleShard = session.ensureItem("run-old");
    const replacement = detail(fresh, [], 2);
    replacement.hasMore = true;
    await session.open(replacement);
    await session.ensureItem("run-fresh");
    resolveOld({ item: old, events: [start(1, "run-old")] });
    await staleShard;
    expect(session.state.items.map((i) => i.id)).toEqual(["run-fresh"]);

    let resolvePage!: (value: Awaited<ReturnType<SpaceTranscriptHost["getSpaceIndexPageBySeq"]>>) => void;
    host.getSpaceIndexPageBySeq.mockImplementationOnce(() => new Promise((resolve) => { resolvePage = resolve; }));
    host.resumeSpaceStream.mockResolvedValueOnce({ latestSeq: 3, items: [], shards: [], nextAfterSeq: 3, complete: true });
    const olderRequest = session.loadOlder();
    await session.open(detail(fresh, [], 3));
    resolvePage({ page: page("stale", [old], 1, 1), items: [old], latestSeq: 1, hasMore: false, nextBeforeSeq: 0 });
    await olderRequest;
    expect(session.state.index.map((i) => i.itemId)).toEqual(["run-fresh"]);
    session.dispose();
    session.push([delta(4, "ignored")]);
    expect(session.state.items.map((i) => i.id)).toEqual([]);
  });

  it("resumes a newly pushed item that arrives before its index summary", async () => {
    const initial = detail(item("run-1", 1), [], 1);
    const { session, host } = harness(initial);
    await session.open(initial);
    const user = item("user-new", 2);
    const userEvent: SpaceEvent = { type: "user_message", id: user.itemId, eventId: user.itemId, seq: 2, t: 2000, blocks: [{ type: "text", text: "new" }] };
    host.resumeSpaceStream.mockResolvedValueOnce({
      latestSeq: 2, items: [user], shards: [{ item: user, events: [userEvent] }], nextAfterSeq: 2, complete: true,
    });
    session.push([userEvent]);
    session.flush();
    await vi.waitFor(() => expect(session.state.items.map((i) => i.id)).toContain("user-new"));
    expect(session.state.latestSeq).toBe(2);
  });

  it("does not let a loaded shard cursor jump over a pushed new item", async () => {
    const runSummary: SpaceIndexItem = { ...item("run-1", 10), seqStart: 10, seqEnd: 19, status: "running" };
    const initial = detail(runSummary, [], 19);
    const { session, host } = harness(initial, {
      "run-1": { item: runSummary, events: [start(10), delta(11, "working")] },
    });
    await session.open(initial);
    await session.ensureItem("run-1");

    const userSummary = item("user-new", 20);
    const userEvent: SpaceEvent = {
      type: "user_message", id: userSummary.itemId, eventId: userSummary.itemId, seq: 20, t: 20_000,
      blocks: [{ type: "text", text: "new" }],
    };
    const runShard: SpaceShard = {
      item: { ...runSummary, seqEnd: 21 },
      events: [start(10), delta(11, "working"), delta(21, " more")],
    };
    const userShard: SpaceShard = { item: userSummary, events: [userEvent] };
    host.resumeSpaceStream.mockClear();
    host.resumeSpaceStream.mockImplementation(async (_s, _ss, afterSeq): Promise<SpaceResumeResult> => {
      const shards = [runShard, userShard].filter((shard) => shard.item.seqEnd > afterSeq);
      return {
        latestSeq: 21,
        items: shards.map((shard) => shard.item),
        shards,
        nextAfterSeq: 21,
        complete: true,
      };
    });

    session.push([userEvent, delta(21, " more")]);
    session.flush();
    await vi.waitFor(() => expect(session.state.items.map((i) => i.id)).toContain("user-new"));
    expect(host.resumeSpaceStream).toHaveBeenCalledWith("space", "session", 19);
    expect(session.state.latestSeq).toBe(21);
  });

  it("does not let an older resume snapshot erase newer pushed deltas", async () => {
    const summary = item("run-1", 1);
    const initial = detail(summary, [], 2);
    const { session, host } = harness(initial, {
      "run-1": { item: { ...summary, seqEnd: 2 }, events: [start(1), delta(2, "old")] },
    });
    await session.open(initial);
    await session.ensureItem("run-1");
    let resolveSnapshot!: (result: SpaceResumeResult) => void;
    host.resumeSpaceStream.mockImplementationOnce(() => new Promise((resolve) => { resolveSnapshot = resolve; }));
    host.resumeSpaceStream.mockResolvedValue({ latestSeq: 3, items: [], shards: [], nextAfterSeq: 3, complete: true });
    const pending = session.resume();
    await vi.waitFor(() => expect(resolveSnapshot).toBeTypeOf("function"));
    session.push([delta(3, "new")]);
    session.flush();
    resolveSnapshot({ latestSeq: 2, items: [], shards: [{ item: { ...summary, seqEnd: 2 }, events: [start(1), delta(2, "old")] }], nextAfterSeq: 2, complete: true });
    await pending;
    const run = session.state.items[0];
    expect(run.kind === "bot_run" && run.segments[0].kind === "text" && run.segments[0].text).toBe("oldnew");
    expect(session.state.latestSeq).toBe(3);
  });

  it("ignores an older shard snapshot after a newer same-session snapshot", async () => {
    const summary = item("run-1", 1);
    const initial = detail(summary, [], 1);
    const { session, host } = harness(initial);
    await session.open(initial);
    let resolveOld!: (shard: SpaceShard) => void;
    host.getSpaceShard.mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }));
    const pending = session.ensureItem("run-1");
    const oldTool: SpaceEvent = {
      type: "tool_call_update", eventId: "tool-event", seq: 2, runId: "run-1", botId: "worker",
      toolCall: { toolCallId: "call-1", status: "in_progress" },
    };
    const newTool: SpaceEvent = {
      type: "tool_call_update", eventId: "tool-event", seq: 2, runId: "run-1", botId: "worker",
      toolCall: { toolCallId: "call-1", status: "completed" },
    };
    const permission: SpaceEvent = {
      type: "permission_request", eventId: "permission-event", seq: 3, runId: "run-1", botId: "worker",
      requestId: "perm-1", toolCall: { toolCallId: "call-1", title: "write", status: "pending" }, options: [],
    };
    host.resumeSpaceStream.mockResolvedValueOnce({
      latestSeq: 3, items: [], shards: [{ item: { ...summary, seqEnd: 3 }, events: [start(1), newTool, permission] }],
      nextAfterSeq: 3, complete: true,
    });
    await session.resume();
    resolveOld({ item: { ...summary, seqEnd: 2 }, events: [start(1), oldTool] });
    await pending;
    const run = session.state.items[0];
    expect(run.kind).toBe("bot_run");
    if (run.kind !== "bot_run") return;
    const tools = run.segments.flatMap((s) => s.kind === "tools" ? s.calls : []);
    expect(tools[0]).toMatchObject({ status: "completed" });
    expect(session.state.pendingPermissions.map((p) => p.requestId)).toEqual(["perm-1"]);
  });

  it("keeps manifest permissions and open runs available before their shards render", async () => {
    const initial = detail(item("run-1", 1), [], 1);
    initial.manifest = {
      schemaVersion: 2, spaceId: "space", sessionId: "session", name: "Session", createdAt: 0, updatedAt: 0,
      latestSeq: 1, storageState: "v2",
      pendingPermissions: [{ requestId: "perm-1", runId: "run-1", botId: "worker", title: "Allow command", updatedAt: 1 }],
      openRuns: [{ runId: "run-1", itemId: "run-1", botId: "worker", seqStart: 1, updatedAt: 1 }],
    };
    const { session } = harness(initial);
    await session.open(initial);
    expect(session.state.items).toEqual([]);
    expect(session.state.pendingPermissions.map((p) => p.requestId)).toEqual(["perm-1"]);
    expect(session.state.openRuns.map((r) => r.itemId)).toEqual(["run-1"]);
  });

  it("keeps legacy Events fallback independent from v2 pages", async () => {
    const legacy = detail(item("run-1", 1), [], 0);
    legacy.storageState = "legacy";
    legacy.events = [start(1), delta(2, "legacy")];
    const { session } = harness(legacy);
    await session.open(legacy);
    session.push([delta(3, " live")]);
    session.flush();
    expect(session.state.mode).toBe("legacy");
    expect(session.state.items).toHaveLength(1);
    const run = session.state.items[0];
    expect(run.kind === "bot_run" && run.segments[0].kind === "text" && run.segments[0].text).toBe("legacy live");
    expect(reduceSpaceItem([start(1), delta(2, "one")])).toHaveLength(1);
  });

  it("updates stale summaries with newer status/seqEnd/preview and unwraps SpaceIndexPageResult in ensurePage", async () => {
    const runningSummary: SpaceIndexItem = { ...item("run-1", 10), status: "running", preview: "" };
    const initial = detail(runningSummary, [], 10);
    const { session, host } = harness(initial, {
      "run-1": {
        item: { ...runningSummary, seqEnd: 15, status: "end_turn", preview: "Finished summary", shard: { ...ref, sealed: true } },
        events: [start(10), delta(15, "Finished summary")],
      },
    });
    await session.open(initial);
    await session.ensureItem("run-1");
    expect(session.state.index[0]).toMatchObject({ itemId: "run-1", seqStart: 10, seqEnd: 15, status: "end_turn", preview: "Finished summary" });
    expect(session.state.index[0].shard.sealed).toBe(true);

    const older = item("user-old", 2);
    host.getSpaceIndexPage.mockResolvedValueOnce({
      page: page("page-1", [older], 2, 2),
      items: [older],
      latestSeq: 15,
      hasMore: false,
      nextBeforeSeq: 0,
    });
    await session.ensurePage("page-1");
    expect(session.state.index.map((i) => i.itemId)).toEqual(["user-old", "run-1"]);
  });

  it("keeps segment IDs stable across streaming rebuilds and caches unchanged items", async () => {
    const userSummary = item("user-old", 1);
    const runSummary = item("run-1", 10);
    const initial = detail(runSummary, [], 10);
    initial.indexPage = page("head", [userSummary, runSummary], 1, 10);
    const { session } = harness(initial, {
      "user-old": {
        item: userSummary,
        events: [{ type: "user_message", id: "user-old", itemId: "user-old", eventId: "u1", seq: 1, blocks: [{ type: "text", text: "hi" }] }],
      },
      "run-1": {
        item: runSummary,
        events: [
          start(10),
          { type: "thought_delta", runId: "run-1", itemId: "run-1", botId: "worker", eventId: "th-1", seq: 11, text: "thinking " },
        ],
      },
    });
    await session.open(initial);
    await session.ensureItem("user-old");
    await session.ensureItem("run-1");

    const userBefore = session.state.items[0];
    const runBefore = session.state.items[1];
    expect(runBefore.kind).toBe("bot_run");
    const thoughtSegIdBefore = runBefore.kind === "bot_run" ? runBefore.segments[0].id : "";

    session.push([
      { type: "thought_delta", runId: "run-1", itemId: "run-1", botId: "worker", eventId: "th-1", seq: 12, text: "more..." },
      {
        type: "tool_call",
        runId: "run-1",
        itemId: "run-1",
        botId: "worker",
        eventId: "tc-1",
        seq: 13,
        toolCall: { toolCallId: "call-1", title: "read", status: "in_progress" },
      },
    ]);
    session.flush();

    const userAfter = session.state.items[0];
    const runAfter = session.state.items[1];
    expect(userAfter).toBe(userBefore);
    expect(runAfter.kind).toBe("bot_run");
    if (runAfter.kind === "bot_run") {
      expect(runAfter.segments[0].id).toBe(thoughtSegIdBefore);
      expect(runAfter.segments[1].kind).toBe("tools");
      const toolsSegIdBefore = runAfter.segments[1].id;

      session.push([
        {
          type: "tool_call_update",
          runId: "run-1",
          itemId: "run-1",
          botId: "worker",
          eventId: "tc-1",
          seq: 14,
          toolCall: { toolCallId: "call-1", status: "completed" },
        },
      ]);
      session.flush();

      const runFinal = session.state.items[1];
      expect(runFinal.kind === "bot_run" && runFinal.segments[0].id).toBe(thoughtSegIdBefore);
      expect(runFinal.kind === "bot_run" && runFinal.segments[1].id).toBe(toolsSegIdBefore);
    }
  });
});

describe("space transcript permission folding", () => {
  it("merges a live resolution into its request instead of replacing it", () => {
    const canonical = new Map<string, SpaceEvent>();
    const request: SpaceEvent = {
      type: "permission_request", eventId: "permission-event", seq: 3, runId: "run-1", botId: "worker",
      requestId: "perm-1", toolCall: { toolCallId: "call-1", title: "write", status: "pending" }, options: [],
    };
    putCanonicalEvent(canonical, request);
    putCanonicalEvent(canonical, {
      type: "permission_resolved", eventId: "permission-event", seq: 4, runId: "run-1", botId: "worker",
      requestId: "perm-1", optionId: "allow", auto: false,
    });
    expect(canonical.size).toBe(1);
    const merged = canonical.get("permission-event");
    expect(merged).toMatchObject({
      type: "permission_request",
      requestId: "perm-1",
      toolCall: { toolCallId: "call-1", title: "write" },
      resolved: { optionId: "allow", auto: false },
    });
  });
});

describe("space transcript permission resolution", () => {
  it("keeps the permission card and clears the pending request on live resolution", async () => {
    const summary = item("run-1", 1);
    const request: SpaceEvent = {
      type: "permission_request", eventId: "permission-event", seq: 2, runId: "run-1", botId: "worker",
      requestId: "perm-1", toolCall: { toolCallId: "call-1", title: "write", status: "pending" }, options: [],
    };
    const initial = detail(summary, [], 2);
    const { session } = harness(initial, { "run-1": { item: summary, events: [start(1), request] } });
    await session.open(initial);
    await session.ensureItem("run-1");
    expect(session.state.pendingPermissions.map((p) => p.requestId)).toEqual(["perm-1"]);

    session.push([{
      type: "permission_resolved", eventId: "permission-event", seq: 3, runId: "run-1", botId: "worker",
      requestId: "perm-1", optionId: "allow", auto: false,
    }]);
    session.flush();

    expect(session.state.pendingPermissions).toEqual([]);
    const run = session.state.items[0];
    expect(run.kind).toBe("bot_run");
    if (run.kind !== "bot_run") return;
    const permission = run.segments.find((segment) => segment.kind === "permission");
    expect(permission).toMatchObject({
      requestId: "perm-1",
      toolCall: { toolCallId: "call-1", title: "write" },
      resolved: { optionId: "allow", auto: false },
    });
  });
});

describe("space transcript equal-seq frames", () => {
  it("still accepts a folded permission snapshot with an equal seq", () => {
    const canonical = new Map<string, SpaceEvent>();
    const request: SpaceEvent = {
      type: "permission_request", eventId: "permission-event", seq: 3, runId: "run-1", botId: "worker",
      requestId: "perm-1", options: [],
    };
    putCanonicalEvent(canonical, request);
    putCanonicalEvent(canonical, { ...request, resolved: { optionId: "allow", auto: false } });
    expect(canonical.get("permission-event")).toMatchObject({ resolved: { optionId: "allow", auto: false } });
  });

  it("does not duplicate space_dispatch when resume snapshot and buffered live push race", async () => {
    const summary = item("run-1", 1);
    const initial = detail(summary, [], 2);
    const dispatchEntry = { runId: "worker-1", botId: "worker", botName: "前端专家", task: "落地设计稿" };
    const persistedDispatch: SpaceEvent = {
      type: "space_dispatch",
      eventId: "event-4",
      seq: 4,
      runId: "run-1",
      botId: "lead",
      botName: "超管",
      batchId: "batch-1",
      dispatches: [dispatchEntry],
      t: 4000,
    };
    const liveDispatchWithoutEventId: SpaceEvent = {
      type: "space_dispatch",
      seq: 4,
      runId: "run-1",
      botId: "lead",
      botName: "超管",
      batchId: "batch-1",
      dispatches: [dispatchEntry],
      t: 4000,
    };
    const { session, host } = harness(initial, {
      "run-1": { item: { ...summary, seqEnd: 2 }, events: [start(1), delta(2, "done")] },
    });
    await session.open(initial);
    await session.ensureItem("run-1");

    host.resumeSpaceStream.mockResolvedValueOnce({
      latestSeq: 4,
      items: [{ ...summary, seqEnd: 4 }],
      shards: [{ item: { ...summary, seqEnd: 4 }, events: [start(1), delta(2, "done"), persistedDispatch] }],
      nextAfterSeq: 4,
      complete: true,
    });
    await session.resume();
    session.push([liveDispatchWithoutEventId]);
    session.flush();

    const run = session.state.items[0];
    expect(run.kind).toBe("bot_run");
    if (run.kind !== "bot_run") return;
    const dispatches = run.segments.filter((s) => s.kind === "dispatch");
    expect(dispatches).toHaveLength(1);
    expect(dispatches[0].kind === "dispatch" && dispatches[0].dispatches).toHaveLength(1);
  });
});

describe("space transcript permissions", () => {
  it("closes a permission request that arrives after its run ended", () => {
    const items = reduceSpaceItem([
      { type: "bot_run_start", eventId: "s", seq: 1, runId: "r1", botId: "worker", botName: "Worker", t: 1000 },
      {
        type: "bot_run_end",
        eventId: "e",
        seq: 2,
        runId: "r1",
        botId: "worker",
        botName: "Worker",
        stopReason: "end_turn",
        t: 1100,
      },
      {
        type: "permission_request",
        eventId: "p",
        seq: 3,
        runId: "r1",
        botId: "worker",
        requestId: "late",
        options: [{ optionId: "allow", name: "Allow", kind: "allow_once" }],
        t: 1200,
      },
    ]);
    const run = items.find((i) => i.kind === "bot_run");
    expect(run?.kind).toBe("bot_run");
    if (!run || run.kind !== "bot_run") return;
    expect(run.segments.some((s) => s.kind === "permission" && s.resolved?.optionId === null)).toBe(true);
  });
});

describe("parallel instances of one member", () => {
  const main = { botId: "worker", botName: "Worker" };
  const second = { ...main, workerId: "worker~2", instanceName: "Worker #2" };
  const events: SpaceEvent[] = [
    { type: "bot_run_start", runId: "run-1", ...main, t: 1 },
    { type: "bot_run_start", runId: "run-2", ...second, t: 2 },
    // Late output may arrive without a run id and is matched by its author.
    { type: "message_delta", ...main, text: "a1", t: 3 },
    { type: "message_delta", ...second, text: "b1", t: 4 },
    { type: "bot_run_end", runId: "run-2", ...second, stopReason: "end_turn", t: 5 },
    { type: "message_delta", ...main, text: "a2", t: 6 },
    { type: "message_delta", ...second, text: "b2", t: 7 },
  ];
  const texts = (tr: SpaceTranscript) =>
    tr.items.map((it) => it.kind === "bot_run" ? [it.id, spaceActorName(it), spaceBotAnswerText(it)] : []);
  const expected = [["run-1", "Worker", "a1a2"], ["run-2", "Worker #2", "b1b2"]];

  it("keeps their streams apart, live and on replay", () => {
    const replayed = emptySpaceTranscript();
    applySpace(replayed, structuredClone(events));
    expect(texts(replayed)).toEqual(expected);

    const live = emptySpaceTranscript();
    for (const event of structuredClone(events)) applySpace(live, [event]);
    expect(texts(live)).toEqual(expected);

    // The index is rebuilt from stored items after a reload.
    const reloaded: SpaceTranscript = { items: structuredClone(replayed.items), version: 0 };
    applySpace(reloaded, [{ type: "message_delta", ...second, text: "!", t: 8 }]);
    expect(texts(reloaded)[1][2]).toBe("b1b2!");
    expect(texts(reloaded)[0][2]).toBe("a1a2");
  });

  it("never attaches an instance's output to the main one", () => {
    const tr = emptySpaceTranscript();
    applySpace(tr, [{ type: "bot_run_start", runId: "run-1", ...main, t: 1 }, { type: "message_delta", ...second, text: "x", t: 2 }]);
    expect(texts(tr)).toEqual([["run-1", "Worker", ""]]);
  });

  it("addresses permission requests to the instance that asked", () => {
    const [run] = reduceSpaceItem(
      [
        { type: "bot_run_start", runId: "run-2", ...second, t: 1 },
        { type: "permission_request", runId: "run-2", ...second, requestId: "p-1", options: [], t: 2 },
      ],
      "run-2",
    );
    expect(run.kind === "bot_run" && spaceActorId(run)).toBe("worker~2");
    expect(spaceActorId(main)).toBe("worker");
  });
});

describe("space transcript queued message metadata", () => {
  it("keeps triggerMessageId on bot runs and merges cancellation metadata on duplicate notices", () => {
    const tr = emptySpaceTranscript();
    applySpace(tr, [
      {
        type: "bot_run_start", eventId: "start-1", seq: 1, runId: "run-1", botId: "worker", botName: "Worker",
        triggerMessageId: "msg-1", t: 1000,
      },
      {
        type: "notice", eventId: "notice-1", seq: 2, level: "info", text: "已取消排队任务",
        cancelledMessageIds: ["msg-2"], cancelledMessageSeqs: [12], t: 2000,
      },
      {
        type: "notice", eventId: "notice-2", seq: 3, level: "info", text: "已取消排队任务",
        cancelledMessageIds: ["msg-3"], cancelledMessageSeqs: [13], t: 3000,
      },
    ]);
    const run = tr.items.find((it) => it.kind === "bot_run");
    expect(run?.kind === "bot_run" && run.triggerMessageId).toBe("msg-1");
    const notices = tr.items.filter((it) => it.kind === "notice");
    expect(notices).toHaveLength(1);
    expect(notices[0]).toMatchObject({
      text: "已取消排队任务",
      cancelledMessageIds: ["msg-2", "msg-3"],
      cancelledMessageSeqs: [12, 13],
    });
  });

  it("remembers live start and cancellation metadata before summaries arrive", async () => {
    const summary = item("run-1", 1);
    const initial = detail(summary, [], 1);
    const { session } = harness(initial);
    await session.open(initial);
    const user = item("user-new", 2);
    const userEvent: SpaceEvent = {
      type: "user_message", id: user.itemId, eventId: user.itemId, seq: 2, t: 2000,
      blocks: [{ type: "text", text: "queued" }],
    };
    const notice: SpaceEvent = {
      type: "notice", eventId: "notice-2", seq: 3, level: "info", text: "已取消",
      cancelledMessageIds: ["user-cancelled"], cancelledMessageSeqs: [4], t: 3000,
    };
    const runStart: SpaceEvent = {
      type: "bot_run_start", eventId: "start-2", seq: 4, runId: "run-2", botId: "worker", botName: "Worker",
      triggerMessageId: "user-new", t: 4000,
    };
    session.push([userEvent, notice, runStart]);
    session.flush();
    expect(session.state.liveStartedMessageIds).toEqual(["user-new"]);
    expect(session.state.liveCancelledMessageIds).toEqual(["user-cancelled"]);
    expect(session.state.liveCancelledMessageSeqs).toEqual([4]);

    await session.open(initial, false);
    expect(session.state.liveStartedMessageIds).toEqual([]);
    expect(session.state.liveCancelledMessageIds).toEqual([]);
    expect(session.state.liveCancelledMessageSeqs).toEqual([]);
  });

  it("preserves and merges queued message metadata across partial summary updates", async () => {
    const rich: SpaceIndexItem = {
      ...item("notice-1", 1),
      kind: "notice",
      triggerMessageId: "msg-1",
      cancelledMessageIds: ["msg-2"],
      cancelledMessageSeqs: [10],
    };
    const initial = detail(rich, [], 1);
    const { session, host } = harness(initial);
    await session.open(initial, false);

    const partial: SpaceIndexItem = {
      ...item("notice-1", 1),
      kind: "notice",
      cancelledMessageIds: ["msg-3"],
      cancelledMessageSeqs: [11],
    };
    host.resumeSpaceStream.mockResolvedValueOnce({
      latestSeq: 2,
      items: [partial],
      shards: [],
      nextAfterSeq: 2,
      complete: true,
    });
    await session.resume();

    expect(session.state.index[0]).toMatchObject({
      triggerMessageId: "msg-1",
      cancelledMessageIds: ["msg-2", "msg-3"],
      cancelledMessageSeqs: [10, 11],
    });
  });
});
