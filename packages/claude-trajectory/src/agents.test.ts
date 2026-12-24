import { describe, expect, it } from "vitest";
import { parseQoderJsonl } from "./qoder";
import { parseCodexJsonl } from "./codex";
import { parsePiJsonl } from "./pi";
import { parseCommandCodeJsonl } from "./command-code";
import { parseDshJsonl } from "./dsh";
import { parseGrokJsonl } from "./grok";
import { parseOpenCodeJson, parseOpenCodeJsonl } from "./opencode";
import type { ClaudeTrajectory } from "./types";

function jsonl(rows: unknown[]): string {
  return rows.map((row) => JSON.stringify(row)).join("\n");
}

function records(tr: ClaudeTrajectory) {
  return tr.order.map((id) => tr.records[id]);
}

function findRecord(
  tr: ClaudeTrajectory,
  match: (rec: NonNullable<ClaudeTrajectory["records"][string]>) => boolean,
) {
  return records(tr).find(match);
}

const iso = (ms: number) => new Date(ms).toISOString();

describe("qoder-trajectory parser", () => {
  it("parses Claude-compatible rows, runtime config and context ratio", () => {
    const tr = parseQoderJsonl(
      jsonl([
        { type: "runtime-config", model: "qoder-model", contextWindow: 200000 },
        {
          type: "user",
          sessionId: "qoder-sid",
          cwd: "/repo",
          timestamp: "2026-12-24T01:00:00.000Z",
          message: { role: "user", content: [{ type: "text", text: "fix it" }] },
        },
        {
          type: "assistant",
          timestamp: "2026-12-24T01:00:02.000Z",
          message: {
            role: "assistant",
            model: "qoder-model",
            content: [
              { type: "thinking", thinking: "plan" },
              { type: "text", text: "working" },
              { type: "tool_use", id: "tu1", name: "Bash", input: { command: "ls" } },
            ],
            usage: {
              input_tokens: 0,
              output_tokens: 0,
              credits: 0.5,
              context_usage_ratio: 0.25,
            },
          },
        },
        {
          type: "user",
          timestamp: "2026-12-24T01:00:03.000Z",
          message: {
            role: "user",
            content: [
              {
                type: "tool_result",
                tool_use_id: "tu1",
                content: [{ type: "text", text: "a\nb" }],
                is_error: false,
              },
            ],
          },
        },
        {
          type: "assistant",
          timestamp: "2026-12-24T01:00:04.000Z",
          message: {
            role: "assistant",
            model: "qoder-model",
            content: [{ type: "text", text: "done" }],
            usage: {
              input_tokens: 0,
              output_tokens: 0,
              credits: 0.25,
              context_usage_ratio: 0.5,
            },
          },
        },
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "qoder-sid",
      cwd: "/repo",
      model: "qoder-model",
    });
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].usage).toMatchObject({
      credits: 0.75,
      contextWindow: { used: 100000, total: 200000 },
    });
    expect(tr.turns[0].usage).not.toHaveProperty("contextRatio");

    const recs = records(tr);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("fix it");
    expect(recs.find((r) => r.kind === "thought")?.text).toBe("plan");
    expect(recs.find((r) => r.kind === "assistant")?.text).toBe("working");
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      durationMs: 1000,
      toolCall: {
        toolCallId: "tu1",
        title: "Bash",
        kind: "execute",
        rawInput: { command: "ls" },
        rawOutput: "a\nb",
      },
    });
    expect(findRecord(tr, (r) => r.kind === "assistant" && r.text === "done")).toBeTruthy();
  });
});

describe("codex-trajectory parser", () => {
  it("queues instructions/context before the prompt and parses tools, usage and compaction", () => {
    const base = Date.parse("2026-12-24T02:00:00.000Z");
    const tr = parseCodexJsonl(
      jsonl([
        {
          timestamp: iso(base),
          type: "session_meta",
          payload: {
            session_id: "codex-sid",
            cwd: "/repo",
            base_instructions: { text: "BASE", provenance: {} },
          },
        },
        {
          timestamp: iso(base + 100),
          type: "event_msg",
          payload: {
            type: "task_started",
            turn_id: "t1",
            model_context_window: 1000,
          },
        },
        {
          timestamp: iso(base + 200),
          type: "response_item",
          payload: {
            type: "message",
            role: "developer",
            content: [{ type: "input_text", text: "<skills_instructions>SKILLS" }],
          },
        },
        {
          timestamp: iso(base + 300),
          type: "response_item",
          payload: {
            type: "message",
            role: "user",
            content: [{ type: "input_text", text: "<environment_context>ENV" }],
          },
        },
        {
          timestamp: iso(base + 400),
          type: "turn_context",
          payload: { model: "codex-model", cwd: "/repo2" },
        },
        {
          timestamp: iso(base + 500),
          type: "response_item",
          payload: {
            type: "message",
            role: "user",
            content: [{ type: "input_text", text: "hello" }],
          },
        },
        {
          timestamp: iso(base + 600),
          type: "response_item",
          payload: {
            type: "reasoning",
            summary: [{ type: "summary_text", text: "think" }],
          },
        },
        {
          timestamp: iso(base + 700),
          type: "response_item",
          payload: {
            type: "function_call",
            call_id: "c1",
            name: "shell",
            arguments: '{"command":"echo hi"}',
          },
        },
        {
          timestamp: iso(base + 800),
          type: "response_item",
          payload: {
            type: "function_call_output",
            call_id: "c1",
            output: "Process exited with code 1\nboom",
          },
        },
        {
          timestamp: iso(base + 900),
          type: "response_item",
          payload: {
            type: "custom_tool_call",
            call_id: "c2",
            name: "apply_patch",
            input: "*** Begin Patch",
          },
        },
        {
          timestamp: iso(base + 1000),
          type: "response_item",
          payload: {
            type: "custom_tool_call_output",
            call_id: "c2",
            output: "Exit code: 0",
          },
        },
        {
          timestamp: iso(base + 1100),
          type: "compacted",
          payload: { message: "X".repeat(500) },
        },
        {
          timestamp: iso(base + 1200),
          type: "response_item",
          payload: {
            type: "message",
            role: "assistant",
            content: [{ type: "output_text", text: "done" }],
          },
        },
        {
          timestamp: iso(base + 1300),
          type: "token_usage_record",
          payload: {
            turn_id: "t1",
            usage: {
              input_tokens: 100,
              cached_input_tokens: 20,
              output_tokens: 10,
              reasoning_output_tokens: 5,
              total_tokens: 115,
            },
          },
        },
        {
          timestamp: iso(base + 1400),
          type: "event_msg",
          payload: {
            type: "token_count",
            turn_id: "t1",
            info: {
              model_context_window: 1000,
              last_token_usage: {
                input_tokens: 100,
                cached_input_tokens: 20,
                output_tokens: 10,
                reasoning_output_tokens: 5,
                total_tokens: 115,
              },
            },
          },
        },
        {
          timestamp: iso(base + 1500),
          type: "event_msg",
          payload: { type: "task_complete", turn_id: "t1", duration_ms: 500 },
        },
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "codex-sid",
      cwd: "/repo2",
      model: "codex-model",
    });
    expect(tr.turns).toHaveLength(1);
    const turn = tr.turns[0];
    expect(turn).toMatchObject({ stopReason: "completed", durationMs: 500 });
    expect(turn.usage).toMatchObject({
      inputTokens: 100,
      outputTokens: 10,
      totalTokens: 115,
      cacheReadTokens: 20,
      reasoningTokens: 5,
      contextWindow: { used: 100, total: 1000 },
    });
    const firstStep = turn.steps[0].recordIds.map((id) => tr.records[id]);
    expect(firstStep.slice(0, 4).map((r) => r.kind)).toEqual([
      "system",
      "system",
      "context",
      "user",
    ]);
    expect(firstStep.slice(0, 4).map((r) => r.text)).toEqual([
      "BASE",
      "<skills_instructions>SKILLS",
      "<environment_context>ENV",
      "hello",
    ]);
    expect(firstStep.some((r) => r.kind === "thought")).toBe(true);

    expect(findRecord(tr, (r) => r.kind === "thought")?.text).toBe("think");
    const shell = findRecord(
      tr,
      (r) => r.kind === "tool" && r.toolCall?.toolCallId === "c1",
    );
    expect(shell).toMatchObject({
      status: "failed",
      toolCall: {
        title: "shell",
        kind: "execute",
        rawInput: { command: "echo hi" },
        rawOutput: "Process exited with code 1\nboom",
      },
    });
    const patch = findRecord(
      tr,
      (r) => r.kind === "tool" && r.toolCall?.toolCallId === "c2",
    );
    expect(patch).toMatchObject({
      status: "completed",
      toolCall: { title: "apply_patch", rawInput: "*** Begin Patch" },
    });
    expect(records(tr).filter((r) => r.kind === "tool")).toHaveLength(2);
    const notice = findRecord(tr, (r) => r.kind === "notice");
    expect(notice?.text).toBe(`${"X".repeat(400)}…`);
    expect(findRecord(tr, (r) => r.kind === "assistant")?.text).toBe("done");
  });
});

describe("pi-trajectory parser", () => {
  it("parses Pi timing, tool results and cost", () => {
    const start = Date.parse("2026-12-08T15:47:47.447Z");
    const toolEnd = Date.parse("2026-12-08T15:47:51.260Z");
    const finalStart = toolEnd;
    const messageEnd = start + 3776;
    const tr = parsePiJsonl(
      jsonl([
        { type: "session", id: "pi-sid", cwd: "/repo", timestamp: iso(start - 1000) },
        {
          type: "model_change",
          modelId: "pi-model",
          timestamp: iso(start - 900),
        },
        {
          type: "message",
          timestamp: iso(start - 100),
          message: { role: "user", content: [{ type: "text", text: "hi" }] },
        },
        {
          type: "message",
          timestamp: iso(messageEnd),
          message: {
            role: "assistant",
            timestamp: start,
            durationMs: 3776,
            stopReason: "toolUse",
            content: [
              { type: "thinking", thinking: "why" },
              { type: "text", text: "answer" },
              {
                type: "toolCall",
                id: "c1",
                name: "bash",
                arguments: { command: "ls" },
              },
            ],
            usage: {
              input: 10,
              output: 5,
              cacheRead: 2,
              cacheWrite: 1,
              reasoning: 3,
              totalTokens: 20,
              cost: { total: 0.1 },
            },
          },
        },
        {
          type: "message",
          timestamp: iso(toolEnd),
          message: {
            role: "toolResult",
            toolCallId: "c1",
            timestamp: toolEnd,
            durationMs: 29,
            isError: false,
            content: [{ type: "text", text: "ok" }],
          },
        },
        {
          type: "message",
          timestamp: iso(finalStart + 500),
          message: {
            role: "assistant",
            timestamp: finalStart,
            durationMs: 500,
            content: [{ type: "text", text: "final" }],
            usage: { cost: { total: 0.2 } },
          },
        },
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "pi-sid",
      cwd: "/repo",
      model: "pi-model",
    });
    expect(tr.meta.totalCostUSD).toBeCloseTo(0.3);
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].usage).toMatchObject({
      inputTokens: 10,
      outputTokens: 5,
      cacheReadTokens: 2,
      cacheWriteTokens: 1,
      reasoningTokens: 3,
      totalTokens: 20,
    });
    expect(tr.turns[0]?.usage?.costUsd).toBeCloseTo(0.3);
    const recs = records(tr);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("hi");
    const thought = recs.find((r) => r.kind === "thought");
    expect(thought).toMatchObject({ text: "why", startedAt: start });
    const answer = recs.find((r) => r.kind === "assistant" && r.text === "answer");
    expect(answer).toMatchObject({
      startedAt: start,
      endedAt: messageEnd,
      durationMs: 3776,
    });
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      startedAt: messageEnd,
      endedAt: toolEnd,
      durationMs: 29,
      toolCall: {
        title: "bash",
        kind: "execute",
        rawInput: { command: "ls" },
        rawOutput: "ok",
      },
    });
    expect(recs.find((r) => r.kind === "assistant" && r.text === "final")).toMatchObject({
      startedAt: finalStart,
      endedAt: finalStart + 500,
      durationMs: 500,
    });
  });

  it("parses Oh My Pi custom context, approvals and execution timings", () => {
    const msgStart = 1798079659497;
    const rowEnd = Date.parse("2026-12-24T02:34:23.194Z");
    const requested = Date.parse("2026-12-24T02:34:23.198Z");
    const executed = Date.parse("2026-12-24T02:34:23.199Z");
    const resolved = Date.parse("2026-12-24T02:34:23.209Z");
    const toolEnd = Date.parse("2026-12-24T02:34:23.346Z");
    const finalStart = toolEnd;
    const tr = parsePiJsonl(
      jsonl([
        {
          type: "session",
          id: "omp-sid",
          cwd: "/repo",
          timestamp: "2026-12-24T02:34:17.852Z",
        },
        {
          type: "model_change",
          modelId: "omp-model",
          timestamp: "2026-12-24T02:34:17.915Z",
        },
        {
          type: "custom",
          customType: "date-cwd-reminder",
          timestamp: "2026-12-24T02:34:19.490Z",
          data: { reminder: "<system-reminder>today</system-reminder>" },
        },
        {
          type: "custom",
          customType: "committed-head",
          timestamp: "2026-12-24T02:34:19.491Z",
          data: { systemPrompt: ["SYS A", "SYS B"] },
        },
        {
          type: "custom",
          customType: "committed-head",
          timestamp: "2026-12-24T02:34:19.492Z",
          data: { systemPrompt: ["SYS A", "SYS B"] },
        },
        {
          type: "message",
          timestamp: "2026-12-24T02:34:19.496Z",
          message: {
            role: "user",
            content: [{ type: "text", text: "do it" }],
          },
        },
        {
          type: "message",
          timestamp: iso(rowEnd),
          message: {
            role: "assistant",
            timestamp: msgStart,
            completedAt: rowEnd,
            duration: 3694.63,
            stopReason: "toolUse",
            content: [
              { type: "thinking", thinking: "plan", duration: 1022 },
              {
                type: "toolCall",
                id: "call1",
                name: "bash",
                partialArgs: '{"command":"stale"}',
              },
            ],
            usage: {
              input: 13702,
              output: 283,
              cacheRead: 768,
              cacheWrite: 0,
              totalTokens: 14753,
              reasoningTokens: 167,
              cost: { total: 0.5 },
            },
          },
        },
        {
          type: "custom",
          customType: "tool_approval_requested",
          timestamp: iso(requested),
          data: {
            toolCallId: "call1",
            toolName: "bash",
            approvalMode: "always-ask",
            requestedAt: iso(requested),
          },
        },
        {
          type: "custom",
          customType: "tool_execution_start",
          timestamp: iso(executed),
          data: {
            toolCallId: "call1",
            toolName: "bash",
            startedAt: iso(executed),
            args: { command: "echo hi" },
          },
        },
        {
          type: "custom",
          customType: "tool_approval_resolved",
          timestamp: iso(resolved),
          data: {
            toolCallId: "call1",
            toolName: "bash",
            approved: true,
            by: "local",
            resolvedAt: iso(resolved),
          },
        },
        {
          type: "message",
          timestamp: iso(toolEnd),
          message: {
            role: "toolResult",
            toolCallId: "call1",
            timestamp: String(toolEnd),
            isError: false,
            content: [{ type: "text", text: "ran" }],
            details: { wallTimeMs: 132.57 },
          },
        },
        {
          type: "ttsr_injection",
          timestamp: iso(toolEnd + 1),
          injectedRules: ["ts-promise-with-resolvers"],
        },
        {
          type: "custom_message",
          customType: "eval-state-context",
          timestamp: iso(toolEnd + 2),
          content: "state",
        },
        {
          type: "message",
          timestamp: iso(finalStart + 1000),
          message: {
            role: "assistant",
            timestamp: finalStart,
            completedAt: finalStart + 1000,
            duration: 1000,
            content: [{ type: "text", text: "done" }],
          },
        },
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "omp-sid",
      cwd: "/repo",
      model: "omp-model",
      totalCostUSD: 0.5,
    });
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].usage).toMatchObject({
      inputTokens: 13702,
      outputTokens: 283,
      cacheReadTokens: 768,
      reasoningTokens: 167,
      totalTokens: 14753,
      costUsd: 0.5,
    });
    const recs = records(tr);
    expect(recs.filter((r) => r.kind === "system")).toHaveLength(1);
    expect(recs.find((r) => r.kind === "system")?.text).toBe("SYS A\n\nSYS B");
    expect(recs.find((r) => r.kind === "context")?.text).toBe(
      "<system-reminder>today</system-reminder>",
    );
    const firstStep = tr.turns[0].steps[0].recordIds.map((id) => tr.records[id]);
    expect(firstStep.slice(0, 3).map((r) => r.kind)).toEqual([
      "context",
      "system",
      "user",
    ]);
    expect(firstStep.some((r) => r.kind === "tool")).toBe(true);
    expect(recs.find((r) => r.kind === "thought")).toMatchObject({
      text: "plan",
      startedAt: msgStart,
      endedAt: msgStart + 1022,
      durationMs: 1022,
    });
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      startedAt: executed,
      endedAt: toolEnd,
      durationMs: 133,
      toolCall: {
        rawInput: { command: "echo hi" },
        rawOutput: "ran",
        kind: "execute",
      },
    });
    expect(recs.find((r) => r.kind === "permission")).toMatchObject({
      status: "resolved",
      startedAt: requested,
      endedAt: resolved,
      durationMs: 11,
      permission: {
        requestId: "call1",
        options: [],
        resolved: { optionId: "approved" },
      },
    });
    expect(recs.find((r) => r.source === "ttsr")?.text).toBe(
      "Injected rules: ts-promise-with-resolvers",
    );
    expect(recs.find((r) => r.source === "eval-state-context")?.text).toBe("state");
    expect(recs.find((r) => r.kind === "assistant")?.text).toBe("done");
  });
});

describe("command-code-trajectory parser", () => {
  it("parses Pi-shaped messages, tools, usage and errors", () => {
    const base = Date.parse("2026-12-24T03:00:00.000Z");
    const tr = parseCommandCodeJsonl(
      jsonl([
        {
          type: "session",
          id: "cc-sid",
          cwd: "/repo",
          timestamp: iso(base),
        },
        {
          type: "message",
          timestamp: iso(base + 1000),
          message: {
            role: "user",
            meta: { source: "user" },
            content: [{ type: "text", text: "check" }],
          },
        },
        {
          type: "message",
          timestamp: iso(base + 2000),
          model: "meta/muse-ember-1.1:free",
          usage: {
            inputTokens: 100,
            outputTokens: 20,
            cacheReadTokens: 5,
            cacheWriteTokens: 1,
            totalTokens: 126,
            costUsd: 0.01,
          },
          message: {
            role: "assistant",
            meta: { source: "model" },
            content: [
              { type: "thinking", thinking: "think" },
              { type: "text", text: "running" },
              {
                type: "tool_use",
                id: "cc1",
                name: "shell_command",
                input: { command: "ls" },
              },
            ],
          },
        },
        {
          type: "message",
          timestamp: iso(base + 3000),
          message: {
            role: "user",
            meta: { source: "tool" },
            content: [
              {
                type: "tool_result",
                tool_use_id: "cc1",
                isError: true,
                content: [{ type: "text", text: "failed" }],
              },
            ],
          },
        },
        {
          type: "message",
          timestamp: iso(base + 4000),
          error: { message: "rate limited" },
          message: {
            role: "assistant",
            meta: { source: "model" },
            content: [{ type: "text", text: "done" }],
          },
        },
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "cc-sid",
      cwd: "/repo",
      model: "meta/muse-ember-1.1:free",
      totalCostUSD: 0.01,
    });
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].usage).toMatchObject({
      inputTokens: 100,
      outputTokens: 20,
      cacheReadTokens: 5,
      cacheWriteTokens: 1,
      totalTokens: 126,
      costUsd: 0.01,
    });
    const recs = records(tr);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("check");
    expect(recs.find((r) => r.kind === "thought")?.text).toBe("think");
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "failed",
      toolCall: {
        toolCallId: "cc1",
        title: "shell_command",
        kind: "execute",
        rawInput: { command: "ls" },
        rawOutput: "failed",
      },
    });
    expect(findRecord(tr, (r) => r.kind === "assistant" && r.text === "done")).toBeTruthy();
    expect(findRecord(tr, (r) => r.kind === "notice")).toMatchObject({
      level: "error",
      text: "rate limited",
    });
  });
});

describe("dsh-trajectory parser", () => {
  it("parses session turns, jobs, usage and context window", () => {
    const base = Date.parse("2026-12-11T01:00:00.000Z");
    const tr = parseDshJsonl(
      jsonl([
        {
          type: "session",
          time: iso(base),
          data: { id: "dsh-sid", cwd: "/repo" },
        },
        {
          type: "request/context",
          time: iso(base + 10),
          data: { provider: "p", model: "dsh-model", contextWindow: 1048576 },
        },
        { type: "turn/start", time: iso(base + 20), data: { turn: 1 } },
        { type: "step/start", time: iso(base + 30), data: { turn: 1 } },
        {
          type: "system/message",
          time: iso(base + 40),
          data: { turn: 1, message: { content: [{ type: "text", text: "sys prompt" }] } },
        },
        {
          type: "user/message",
          time: iso(base + 50),
          data: {
            turn: 1,
            content: [{ type: "text", text: "hello" }],
            source: { kind: "user" },
          },
        },
        {
          type: "user/message",
          time: iso(base + 60),
          data: {
            turn: 1,
            content: [{ type: "text", text: "ctx note" }],
            source: { kind: "context" },
          },
        },
        {
          type: "assistant/message",
          time: iso(base + 100),
          data: {
            turn: 1,
            usage: {
              inputTokens: 100,
              outputTokens: 20,
              cacheReadTokens: 5,
              totalTokens: 125,
            },
            message: {
              source: { model: "dsh-model" },
              content: [
                { type: "reasoning", text: "think" },
                { type: "text", text: "doing" },
                {
                  type: "tool-call",
                  id: "dsh-call",
                  name: "todo",
                  arguments: '{"x":1}',
                },
              ],
            },
          },
        },
        {
          type: "job/registered",
          time: iso(base + 105),
          data: { toolCall: { callId: "dsh-call" }, startedAt: base + 1000 },
        },
        {
          type: "job/settled",
          time: iso(base + 110),
          data: { toolCall: { callId: "dsh-call" }, finishedAt: base + 1400 },
        },
        {
          type: "tool/result",
          time: iso(base + 120),
          data: {
            message: {
              toolCallId: "dsh-call",
              isError: false,
              content: [{ type: "text", text: "ok" }],
            },
          },
        },
        {
          type: "turn/end",
          time: iso(base + 200),
          data: { turn: 1, reason: { kind: "end_turn" } },
        },
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "dsh-sid",
      cwd: "/repo",
      model: "dsh-model",
    });
    expect(tr.turns).toHaveLength(1);
    const turn = tr.turns[0];
    expect(turn.stopReason).toBe("end_turn");
    expect(turn.usage).toMatchObject({
      inputTokens: 100,
      outputTokens: 20,
      cacheReadTokens: 5,
      totalTokens: 125,
      contextWindow: { used: 125, total: 1048576 },
    });
    const recs = records(tr);
    expect(recs.find((r) => r.kind === "system")?.text).toBe("sys prompt");
    expect(recs.find((r) => r.kind === "user")?.text).toBe("hello");
    expect(recs.find((r) => r.kind === "context")?.text).toBe("ctx note");
    expect(recs.find((r) => r.kind === "thought")?.text).toBe("think");
    expect(recs.find((r) => r.kind === "assistant")?.text).toBe("doing");
    expect(recs.filter((r) => r.kind === "tool")).toHaveLength(1);
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      endedAt: base + 1400,
      durationMs: 400,
      toolCall: {
        title: "todo",
        kind: "think",
        rawInput: { x: 1 },
        rawOutput: "ok",
      },
    });
  });
});

describe("grok-trajectory parser", () => {
  it("assembles chunks, tools, plan and usage from update envelopes", () => {
    const t0 = Date.parse("2026-12-24T03:00:00.000Z");
    const update = (offset: number, body: Record<string, unknown>, rowMeta = false) => ({
      method: "session/update",
      timestamp: Math.floor((t0 + offset) / 1000),
      ...(rowMeta ? { _meta: { agentTimestampMs: t0 + offset } } : {}),
      params: {
        ...(rowMeta ? {} : { _meta: { agentTimestampMs: t0 + offset } }),
        update: body,
      },
    });
    const tr = parseGrokJsonl(
      jsonl([
        {
          type: "grok-summary",
          summary: {
            info: { id: "grok-sid", cwd: "/repo" },
            current_model_id: "grok-4.6",
          },
        },
        { type: "grok-system", text: "grok sys" },
        update(
          0,
          {
            sessionUpdate: "user_message_chunk",
            content: { type: "text", text: "hi" },
          },
          true,
        ),
        update(100, {
          sessionUpdate: "user_message_chunk",
          content: { type: "text", text: " there" },
        }),
        update(200, {
          sessionUpdate: "thought_chunk",
          content: { type: "text", text: "why" },
        }),
        update(300, {
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: "hello" },
        }),
        update(400, {
          sessionUpdate: "tool_call",
          toolCallId: "g1",
          title: "read file",
          kind: "read",
          status: "in_progress",
          rawInput: { path: "a" },
        }),
        update(500, {
          sessionUpdate: "usage_update",
          used: 50,
          size: 200,
          cost: 0.02,
        }),
        update(600, {
          sessionUpdate: "tool_call_update",
          toolCallId: "g1",
          status: "completed",
          content: [{ type: "content", content: { type: "text", text: "out" } }],
        }),
        update(700, {
          sessionUpdate: "plan",
          entries: [{ content: "one", priority: "high", status: "pending" }],
        }),
        update(710, { sessionUpdate: "current_mode_update", currentModeId: "code" }),
      ]),
    );

    expect(tr.meta).toMatchObject({
      sessionId: "grok-sid",
      cwd: "/repo",
      model: "grok-4.6",
      totalCostUSD: 0.02,
    });
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].usage).toMatchObject({
      contextWindow: { used: 50, total: 200 },
      costUsd: 0.02,
    });
    const recs = records(tr);
    expect(recs.find((r) => r.kind === "system")?.text).toBe("grok sys");
    expect(recs.find((r) => r.kind === "user")).toMatchObject({
      text: "hi there",
      startedAt: t0,
    });
    expect(recs.find((r) => r.kind === "thought")?.text).toBe("why");
    expect(recs.find((r) => r.kind === "assistant")?.text).toBe("hello");
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      startedAt: t0 + 400,
      endedAt: t0 + 600,
      durationMs: 200,
      toolCall: {
        title: "read file",
        kind: "read",
        rawInput: { path: "a" },
        rawOutput: "out",
      },
    });
    expect(recs.find((r) => r.kind === "plan")?.plan).toEqual([
      { content: "one", priority: "high", status: "pending" },
    ]);
  });
});

describe("opencode-trajectory parser", () => {
  it("parses SQLite-assembled session rows with parts", () => {
    const base = Date.parse("2026-12-24T04:00:00.000Z");
    const doc = JSON.stringify({
      session: { id: "ses_abc", directory: "/repo" },
      messages: [
        {
          message: {
            id: "m1",
            type: "user",
            seq: 1,
            time_created: base,
            data: JSON.stringify({ time: { created: base }, text: "hello" }),
          },
          parts: [],
        },
        {
          message: {
            id: "m2",
            type: "assistant",
            seq: 2,
            time_created: base + 100,
            data: JSON.stringify({
              time: { created: base + 100, completed: base + 200 },
              agent: "build",
              model: { id: "big-pickle", providerID: "opencode" },
              content: [],
              finish: "stop",
              cost: 0.02,
              tokens: {
                input: 100,
                output: 20,
                reasoning: 5,
                cache: { read: 10, write: 2 },
              },
            }),
          },
          parts: [
            {
              message_id: "m2",
              type: "reasoning",
              call_id: null,
              time_created: base + 100,
              time_updated: base + 150,
              data: JSON.stringify({ type: "reasoning", text: "think" }),
            },
            {
              message_id: "m2",
              type: "text",
              time_created: base + 150,
              time_updated: base + 200,
              data: JSON.stringify({ type: "text", text: "hi" }),
            },
            {
              message_id: "m2",
              type: "tool",
              call_id: "call1",
              time_created: base + 210,
              time_updated: base + 300,
              data: JSON.stringify({
                type: "tool",
                tool: "bash",
                state: {
                  status: "completed",
                  input: { command: "ls" },
                  output: "file",
                  time: { start: base + 210, end: base + 300 },
                },
              }),
            },
          ],
        },
        {
          message: {
            id: "m3",
            type: "idle",
            seq: 3,
            time_created: base + 400,
            data: JSON.stringify({ time: { created: base + 400 }, outcome: "succeeded" }),
          },
          parts: [],
        },
      ],
    });

    const tr = parseOpenCodeJsonl(doc);
    expect(tr.meta).toMatchObject({
      sessionId: "ses_abc",
      cwd: "/repo",
      model: "opencode/big-pickle",
      totalCostUSD: 0.02,
    });
    expect(tr.turns).toHaveLength(1);
    const turn = tr.turns[0];
    expect(turn).toMatchObject({ endedAt: base + 400, stopReason: "end_turn" });
    expect(turn.usage).toMatchObject({
      inputTokens: 100,
      outputTokens: 20,
      reasoningTokens: 5,
      cacheReadTokens: 10,
      cacheWriteTokens: 2,
      totalTokens: 137,
      contextWindow: { used: 112 },
      costUsd: 0.02,
    });
    const recs = records(tr);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("hello");
    expect(recs.find((r) => r.kind === "thought")).toMatchObject({
      text: "think",
      startedAt: base + 100,
      endedAt: base + 150,
      durationMs: 50,
    });
    expect(recs.find((r) => r.kind === "assistant")).toMatchObject({
      text: "hi",
      startedAt: base + 150,
      endedAt: base + 200,
      durationMs: 50,
    });
    expect(recs.find((r) => r.kind === "tool")).toMatchObject({
      status: "completed",
      startedAt: base + 210,
      endedAt: base + 300,
      durationMs: 90,
      toolCall: {
        toolCallId: "call1",
        title: "bash",
        kind: "execute",
        rawInput: { command: "ls" },
        rawOutput: "file",
      },
    });
  });

  it("parses legacy JSON storage documents", () => {
    const base = Date.parse("2026-12-24T05:00:00.000Z");
    const tr = parseOpenCodeJson(
      JSON.stringify({
        session: { id: "ses_legacy" },
        messages: [
          {
            message: { id: "u1", role: "user", time: { created: base } },
            parts: [{ type: "text", text: "hey", time: { start: base, end: base } }],
          },
          {
            message: {
              id: "a1",
              role: "assistant",
              model: "openai/gpt",
              time: { created: base + 10, completed: base + 20 },
              tokens: { input: 5, output: 3, total: 8 },
            },
            parts: [
              {
                type: "text",
                text: "yo",
                time: { start: base + 10, end: base + 20 },
              },
            ],
          },
        ],
      }),
    );
    expect(tr.meta).toMatchObject({ sessionId: "ses_legacy", model: "openai/gpt" });
    expect(tr.turns).toHaveLength(1);
    expect(tr.turns[0].usage).toMatchObject({
      inputTokens: 5,
      outputTokens: 3,
      totalTokens: 8,
    });
    const recs = records(tr);
    expect(recs.find((r) => r.kind === "user")?.text).toBe("hey");
    expect(recs.find((r) => r.kind === "assistant")).toMatchObject({
      text: "yo",
      durationMs: 10,
    });
  });
});
