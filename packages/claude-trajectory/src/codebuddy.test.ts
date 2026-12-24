import { describe, expect, it } from "vitest";
import { extractCodebuddySystemPrompts, parseCodebuddyJsonl } from "./codebuddy";

const sample = [
  JSON.stringify({
    type: "session-meta",
    sessionId: "01a2a4cd-567d-7577-8805-69cd31271942",
    timestamp: 1798061250214,
  }),
  JSON.stringify({
    type: "message",
    role: "user",
    timestamp: 1798061250414,
    content: [{ type: "input_text", text: "这个分支是干嘛的" }],
    providerData: { startsNewUserRequest: true },
  }),
  JSON.stringify({
    type: "reasoning",
    timestamp: 1798061257345,
    content: [],
    rawContent: [{ type: "reasoning_text", text: "先检查 git 分支" }],
    providerData: { model: "hy4-flash-free" },
  }),
  JSON.stringify({
    type: "function_call",
    timestamp: 1798061257361,
    callId: "call-1",
    name: "Bash",
    arguments: '{"command":"git status -sb"}',
    providerData: {
      rawUsage: {
        prompt_tokens: 27090,
        completion_tokens: 110,
        total_tokens: 27200,
        completion_thinking_tokens: 45,
        credit: 0.5,
        model_calls: [{ duration_ms: 3624, time_to_first_token_ms: 3172, output_tokens: 110 }],
      },
    },
  }),
  JSON.stringify({
    type: "function_call_result",
    timestamp: 1798061258251,
    callId: "call-1",
    name: "Bash",
    status: "completed",
    output: { type: "text", text: "## main\n?? file.txt" },
  }),
  JSON.stringify({
    type: "context-usage",
    timestamp: 1798061265200,
    contextTokens: 29451,
    usageByCategory: { systemPrompt: 1648, conversation: 2390, tools: 25338 },
  }),
  JSON.stringify({
    type: "message",
    role: "assistant",
    timestamp: 1798061266000,
    content: [{ type: "output_text", text: "当前在 main 分支。" }],
  }),
].join("\n");

describe("codebuddy-trajectory parser", () => {
  it("recovers turns, reasoning, tools, usage, ttft and context-usage", () => {
    const tr = parseCodebuddyJsonl(sample);
    expect(tr.meta.sessionId).toBe("01a2a4cd-567d-7577-8805-69cd31271942");
    expect(tr.turns).toHaveLength(1);

    const recs = tr.order.map((id) => tr.records[id]);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("这个分支是干嘛的");
    expect(recs.find((r) => r.kind === "thought")?.text).toBe("先检查 git 分支");
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      durationMs: 890,
      toolCall: {
        toolCallId: "call-1",
        title: "Bash",
        kind: "execute",
        rawInput: { command: "git status -sb" },
        rawOutput: "## main\n?? file.txt",
      },
    });
    expect(recs.find((r) => r.kind === "assistant")?.text).toBe("当前在 main 分支。");
    expect(recs.find((r) => r.kind === "context")?.text).toContain("上下文占用 29451 tokens");

    expect(tr.turns[0].usage).toMatchObject({
      input_tokens: 27090,
      output_tokens: 110,
      total_tokens: 27200,
      credits: 0.5,
      ttftMs: 3172,
      contextWindow: { used: 29451 },
    });
  });

  it("extracts the system prompt from a truncated double-encoded trace payload and prepends it", () => {
    const inner = JSON.stringify([
      { role: "system", content: "You are CodeBuddy Code.\n\nBe concise." },
      { role: "user", content: [{ type: "text", text: "truncated later" }] },
    ]);
    const payload = JSON.stringify(inner).slice(0, 110);
    const prompts = extractCodebuddySystemPrompts(payload);
    expect(prompts).toEqual(["You are CodeBuddy Code.\n\nBe concise."]);

    const tr = parseCodebuddyJsonl(sample, { systemPrompt: prompts[0] });
    const first = tr.records[tr.order[0]];
    expect(first).toMatchObject({ kind: "system", source: "system", text: prompts[0] });
    expect(tr.turns[0].steps[0].recordIds[0]).toBe(first.id);
  });

  it("merges assistant message rawUsage including nested token details", () => {
    const tr = parseCodebuddyJsonl(
      [
        {
          type: "message",
          role: "user",
          timestamp: 1000,
          content: [{ type: "input_text", text: "hi" }],
        },
        {
          type: "message",
          role: "assistant",
          timestamp: 2000,
          content: [{ type: "output_text", text: "hello" }],
          providerData: {
            rawUsage: {
              prompt_tokens: 1000,
              completion_tokens: 80,
              total_tokens: 1080,
              cache_read_input_tokens: 0,
              cached_tokens: 0,
              prompt_cache_hit_tokens: 640,
              prompt_tokens_details: { cached_tokens: 640 },
              completion_thinking_tokens: 0,
              completion_tokens_details: { reasoning_tokens: 25 },
              credit: 0.25,
            },
          },
        },
      ]
        .map((row) => JSON.stringify(row))
        .join("\n"),
    );
    expect(tr.turns[0].usage).toMatchObject({
      input_tokens: 1000,
      output_tokens: 80,
      total_tokens: 1080,
      cache_read_input_tokens: 640,
      reasoning_tokens: 25,
      credits: 0.25,
    });
  });

  it("ignores malformed lines and records assistant errors as notices", () => {
    const tr = parseCodebuddyJsonl(
      "not json\n" +
        JSON.stringify({
          type: "message",
          role: "assistant",
          timestamp: 1000,
          content: [{ type: "output_text", text: "" }],
          providerData: { skipRun: true, error: { message: "429 rate limited" } },
        }),
    );
    const rec = tr.order.map((id) => tr.records[id]).find((r) => r.kind === "notice");
    expect(rec).toMatchObject({ text: "429 rate limited", level: "error" });
  });
});
