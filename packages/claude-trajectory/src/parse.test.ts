import { describe, expect, it } from "vitest";
import { parseClaudeJsonl } from "./parse";

const sample = [
  JSON.stringify({
    type: "user",
    uuid: "u1",
    timestamp: "2026-11-26T16:18:04.915Z",
    message: { role: "user", content: [{ type: "text", text: "你怎么开启 worktree？" }] },
  }),
  JSON.stringify({
    type: "api-request-blob",
    hash: "blob1",
    message: { role: "user", content: [{ type: "text", text: "<system-reminder>CLAUDE.md instructions</system-reminder>" }] },
  }),
  JSON.stringify({
    type: "api-request-blob",
    hash: "blob2",
    message: { role: "system", content: "# Environment\nPrimary working directory: /repo" },
  }),
  JSON.stringify({
    type: "api-request-blob",
    hash: "blob3",
    message: { role: "assistant", content: "上一轮的回复，不应被当作上下文" },
  }),
  JSON.stringify({
    type: "api-request-blob",
    hash: "blob4",
    message: { role: "user", content: "与用户记录重复的普通提问" },
  }),
  JSON.stringify({
    type: "api-request",
    id: "req1",
    timestamp: "2026-11-26T16:18:05.001Z",
    params: { model: "claude-sonnet-4-6" },
    tail: ["blob1", "blob2", "blob3", "blob4"],
  }),
  JSON.stringify({
    type: "assistant",
    timestamp: "2026-11-26T16:18:11.390Z",
    thinkingDurationMs: 1584,
    message: {
      role: "assistant",
      content: [
        { type: "thinking", thinking: "先查一下文档" },
        { type: "text", text: "我先看看工具定义。" },
        { type: "tool_use", id: "tu1", name: "ToolSearch", input: { query: "EnterWorktree" } },
      ],
      usage: { input_tokens: 23835, output_tokens: 207, cache_read_input_tokens: 768 },
    },
  }),
  JSON.stringify({
    type: "user",
    timestamp: "2026-11-26T16:18:12.000Z",
    message: {
      role: "user",
      content: [{ type: "tool_result", tool_use_id: "tu1", content: "EnterWorktree found" }],
    },
  }),
  JSON.stringify({
    type: "cost-state",
    totalCostUSD: 1.899767,
    totalDuration: 649413,
    totalToolDuration: 251843,
    modelUsage: { "claude-sonnet-4-6": { inputTokens: 89788, outputTokens: 16835 } },
  }),
].join("\n");

describe("claude-trajectory parser", () => {
  it("recovers turns, context injection, thinking, tool input/output and usage", () => {
    const tr = parseClaudeJsonl(sample);
    expect(tr.meta).toMatchObject({ model: "claude-sonnet-4-6", totalCostUSD: 1.899767 });
    expect(tr.turns).toHaveLength(1);

    const recs = tr.order.map((id) => tr.records[id]);
    expect(recs.find((r) => r.kind === "context")?.text).toContain("CLAUDE.md");
    expect(recs.find((r) => r.kind === "system")?.text).toContain("# Environment");
    expect(recs.filter((r) => r.kind === "context" || r.kind === "system")).toHaveLength(2);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("你怎么开启 worktree？");
    expect(recs.find((r) => r.kind === "thought")).toMatchObject({
      text: "先查一下文档",
      durationMs: 1584,
    });
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      durationMs: 610,
      toolCall: {
        toolCallId: "tu1",
        title: "ToolSearch",
        rawInput: { query: "EnterWorktree" },
        rawOutput: "EnterWorktree found",
      },
    });
    expect(tr.turns[0].usage).toMatchObject({
      input_tokens: 23835,
      output_tokens: 207,
      cache_read_input_tokens: 768,
      totalCostUSD: 1.899767,
    });
  });

  it("attaches context to the current turn and dedupes repeated tail blobs across turns", () => {
    const rows = [
      {
        type: "user",
        timestamp: "2026-11-26T16:00:00.000Z",
        message: { role: "user", content: "第一轮" },
      },
      {
        type: "api-request-blob",
        hash: "env",
        message: { role: "system", content: "# Environment" },
      },
      {
        type: "api-request-blob",
        hash: "rules",
        message: { role: "user", content: "<system-reminder>rules v1</system-reminder>" },
      },
      {
        type: "api-request",
        timestamp: "2026-11-26T16:00:00.100Z",
        params: { model: "claude-sonnet-4-6" },
        tail: ["env", "rules"],
      },
      {
        type: "assistant",
        timestamp: "2026-11-26T16:00:05.000Z",
        message: { role: "assistant", content: [{ type: "text", text: "回答一" }] },
      },
      {
        type: "user",
        timestamp: "2026-11-26T16:00:10.000Z",
        message: { role: "user", content: "第二轮" },
      },
      {
        type: "api-request-blob",
        hash: "rules2",
        message: { role: "user", content: "<system-reminder>rules v2</system-reminder>" },
      },
      {
        type: "api-request",
        timestamp: "2026-11-26T16:00:10.100Z",
        params: { model: "claude-sonnet-4-6" },
        tail: ["env", "rules", "rules2"],
      },
      {
        type: "assistant",
        timestamp: "2026-11-26T16:00:12.000Z",
        message: { role: "assistant", content: [{ type: "text", text: "回答二" }] },
      },
    ]
      .map((row) => JSON.stringify(row))
      .join("\n");

    const tr = parseClaudeJsonl(rows);
    expect(tr.turns).toHaveLength(2);

    const kindOf = (turnIndex: number) =>
      tr.turns[turnIndex].recordIds.map((id) => tr.records[id]).map((r) => r.kind);
    expect(kindOf(0)).toEqual(["user", "system", "context", "assistant"]);
    expect(kindOf(1)).toEqual(["user", "context", "assistant"]);

    const turn1 = tr.turns[0];
    const turn2 = tr.turns[1];
    expect(turn1.startedAt).toBe(Date.parse("2026-11-26T16:00:00.000Z"));
    expect(turn1.durationMs).toBe(5000);
    for (const id of turn1.recordIds.slice(1, 3)) {
      expect(tr.records[id].startedAt).toBe(Date.parse("2026-11-26T16:00:00.100Z"));
    }
    expect(turn2.startedAt).toBe(Date.parse("2026-11-26T16:00:10.000Z"));
    expect(turn2.durationMs).toBe(2000);
    expect(tr.records[turn2.recordIds[1]].text).toBe(
      "<system-reminder>rules v2</system-reminder>",
    );
    for (const id of turn2.recordIds) {
      expect(tr.records[id].startedAt).toBeGreaterThanOrEqual(turn2.startedAt);
    }

    const contextRecs = tr.order
      .map((id) => tr.records[id])
      .filter((r) => r.kind === "context" || r.kind === "system");
    expect(contextRecs).toHaveLength(3);
  });

  it("ignores malformed lines and missing tool results", () => {
    const tr = parseClaudeJsonl("not json\n" + sample.split("\n").slice(0, 4).join("\n"));
    expect(tr.turns).toHaveLength(1);
    expect(tr.order.length).toBeGreaterThan(0);
  });
});
