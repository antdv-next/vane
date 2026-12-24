import { describe, expect, it } from "vitest";
import { applyTrajectory, buildTrajectory, emptyTrajectory, trajectoryStats } from "./trajectory";
import type { HostEvent } from "./types";

function shape(tr: ReturnType<typeof buildTrajectory>) {
  return tr.order.map((id) => {
    const { id: _id, ...rest } = tr.records[id];
    return rest;
  });
}

const liveEvents: HostEvent[] = [
  { type: "user_message", id: "u1", blocks: [{ type: "text", text: "fix bug" }], t: 1000 },
  { type: "thought_delta", text: "先看", t: 1010 },
  { type: "thought_delta", text: "代码", t: 1020 },
  {
    type: "tool_call",
    toolCall: { toolCallId: "tc1", title: "read_file", kind: "read", status: "in_progress" },
    t: 1030,
  },
  {
    type: "tool_call_update",
    toolCall: { toolCallId: "tc1", status: "completed", rawOutput: "ok" },
    t: 1080,
  },
  { type: "message_delta", text: "修好了", t: 1090 },
  { type: "usage", usage: { inputTokens: 12, outputTokens: 5, totalTokens: 17 }, t: 1095 },
  {
    type: "turn_end",
    stopReason: "end_turn",
    durationMs: 100,
    usage: { inputTokens: 12, outputTokens: 5, totalTokens: 17 },
    t: 1100,
  },
];

// Mirrors internal/host/store.go compact(): tool_call_update folds into the
// original tool_call with startedAt/endedAt/durationMs, and usage is attached
// to turn_end instead of kept as a standalone event.
const compactedEvents: HostEvent[] = [
  { type: "user_message", id: "u1", blocks: [{ type: "text", text: "fix bug" }], t: 1000 },
  { type: "thought_delta", text: "先看代码", t: 1010 },
  {
    type: "tool_call",
    toolCall: {
      toolCallId: "tc1",
      title: "read_file",
      kind: "read",
      status: "completed",
      rawOutput: "ok",
      startedAt: 1030,
      endedAt: 1080,
      durationMs: 50,
    },
    t: 1030,
  },
  { type: "message_delta", text: "修好了", t: 1090 },
  {
    type: "turn_end",
    stopReason: "end_turn",
    durationMs: 100,
    usage: { inputTokens: 12, outputTokens: 5, totalTokens: 17 },
    t: 1100,
  },
];

describe("trajectory projection", () => {
  it("produces identical records from live events and compacted archive events", () => {
    const live = buildTrajectory(liveEvents);
    const archive = buildTrajectory(compactedEvents);
    expect(shape(live)).toEqual(shape(archive));
    expect(trajectoryStats(live)).toEqual(trajectoryStats(archive));
  });

  it("tracks tool timing, usage and step boundaries", () => {
    const tr = emptyTrajectory();
    applyTrajectory(tr, liveEvents);
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].durationMs).toBe(100);
    expect(tr.turns[0].steps.length).toBeGreaterThanOrEqual(2);

    const tool = tr.order.map((id) => tr.records[id]).find((r) => r.kind === "tool");
    expect(tool?.startedAt).toBe(1030);
    expect(tool?.endedAt).toBe(1080);
    expect(tool?.durationMs).toBe(50);
    expect(tool?.status).toBe("completed");

    const stats = trajectoryStats(tr);
    expect(stats).toMatchObject({ turns: 1, calls: 1, durationMs: 100, totalTokens: 17 });
  });

  it("reads ACP usage_update contextWindow and cost snapshots", () => {
    const tr = buildTrajectory([
      { type: "usage", usage: { contextWindow: { used: 12000, total: 128000 }, costUsd: 0.012 }, t: 1000 },
      { type: "usage", usage: { contextWindow: { used: 18400, total: 128000 }, costUsd: 0.031 }, t: 2000 },
      {
        type: "turn_end",
        stopReason: "end_turn",
        usage: { contextWindow: { used: 18400, total: 128000 }, costUsd: 0.031 },
        t: 2100,
      },
    ]);
    expect(trajectoryStats(tr)).toMatchObject({
      contextUsed: 18400,
      contextSize: 128000,
      costUsd: 0.031,
    });
  });

  it("applies late usage updates to the last turn without creating a phantom turn", () => {
    const tr = buildTrajectory([
      { type: "user_message", id: "u1", blocks: [{ type: "text", text: "hi" }], t: 1000 },
      { type: "turn_end", stopReason: "end_turn", t: 1500 },
      {
        type: "usage",
        usage: { contextWindow: { used: 5000, total: 128000 }, costUsd: 0.02 },
        t: 1600,
      },
    ]);
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].endedAt).toBe(1500);
    expect(tr.turns[0].usage).toMatchObject({ costUsd: 0.02 });
    expect(trajectoryStats(tr)).toMatchObject({
      turns: 1,
      contextUsed: 5000,
      contextSize: 128000,
      costUsd: 0.02,
    });
  });

  it("resolves permissions and steps across multiple turns", () => {
    const tr = buildTrajectory([
      { type: "user_message", id: "u1", blocks: [{ type: "text", text: "one" }], t: 2000 },
      {
        type: "permission_request",
        requestId: "p1",
        options: [{ optionId: "allow", name: "Allow", kind: "allow_once" }],
        t: 2010,
      },
      { type: "permission_resolved", requestId: "p1", optionId: "allow", t: 2020 },
      { type: "turn_end", stopReason: "end_turn", t: 2030 },
      { type: "user_message", id: "u2", blocks: [{ type: "text", text: "two" }], t: 3000 },
      { type: "turn_end", stopReason: "end_turn", t: 3100 },
    ]);
    expect(tr.turns).toHaveLength(2);
    const perm = tr.order.map((id) => tr.records[id]).find((r) => r.kind === "permission");
    expect(perm?.status).toBe("resolved");
    expect(perm?.permission?.resolved).toEqual({ optionId: "allow", auto: undefined });
  });
});
