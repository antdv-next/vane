import { describe, expect, it } from "vitest";
import { parseClaudeJsonl } from "./parse";

const sample = [
  JSON.stringify({
    type: "api-request",
    id: "req1",
    timestamp: "2026-11-26T16:18:05.001Z",
    params: { model: "claude-sonnet-4-6" },
    tail: ["blob1"],
  }),
  JSON.stringify({
    type: "api-request-blob",
    hash: "blob1",
    message: { role: "user", content: [{ type: "text", text: "<system-reminder>CLAUDE.md instructions</system-reminder>" }] },
  }),
  JSON.stringify({
    type: "user",
    uuid: "u1",
    timestamp: "2026-11-26T16:18:04.915Z",
    message: { role: "user", content: [{ type: "text", text: "你怎么开启 worktree？" }] },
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
    expect(recs.map((r) => r.kind)).toContain("context");
    expect(recs.find((r) => r.kind === "context")?.text).toContain("CLAUDE.md");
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

  it("ignores malformed lines and missing tool results", () => {
    const tr = parseClaudeJsonl("not json\n" + sample.split("\n").slice(0, 4).join("\n"));
    expect(tr.turns).toHaveLength(1);
    expect(tr.order.length).toBeGreaterThan(0);
  });
});
