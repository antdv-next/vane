import { describe, expect, it } from "vitest";
import {
  extractTurnActivities,
  formatElapsedSec,
  formatMemoryKB,
  isSubagentToolCall,
  matchSharedAdapterProcessSession,
  parseSpaceSessionKey,
} from "./overview";
import type { Transcript } from "./transcript";
import type { ToolCall } from "./types";

describe("overview helpers", () => {
  it("parses space, btw, and chat session keys", () => {
    expect(parseSpaceSessionKey("space:sp1:sess2:botA~2")).toEqual({
      kind: "space",
      spaceId: "sp1",
      sessionId: "sess2",
      actorId: "botA~2",
    });
    expect(parseSpaceSessionKey("btw:abc")).toEqual({
      kind: "btw",
      btwId: "abc",
    });
    expect(parseSpaceSessionKey("conv-123")).toEqual({
      kind: "chat",
      conversationId: "conv-123",
    });
  });

  it("identifies subagent tool calls and extracts nested child counts and execute commands", () => {
    const parent: ToolCall = {
      toolCallId: "tc-agent",
      status: "in_progress",
      kind: "think",
      title: "Agent",
      rawInput: { description: "Investigate test flake" },
      startedAt: 1000,
    };
    const child1: ToolCall = {
      toolCallId: "tc-sub-1",
      parentToolCallId: "tc-agent",
      status: "completed",
      kind: "read",
      title: "Read file",
    };
    const child2: ToolCall = {
      toolCallId: "tc-sub-2",
      parentToolCallId: "tc-agent",
      status: "in_progress",
      kind: "search",
      title: "Grep logs",
    };
    const execCall: ToolCall = {
      toolCallId: "tc-exec",
      status: "in_progress",
      kind: "execute",
      title: "Run dev server",
      rawInput: { command: "pnpm dev" },
      startedAt: 2000,
    };

    expect(isSubagentToolCall(parent)).toBe(true);
    expect(isSubagentToolCall(execCall)).toBe(false);

    const tr: Transcript = {
      version: 1,
      turns: [
        {
          id: "t1",
          user: null,
          startedAt: 1000,
          end: null,
          segments: [{ kind: "tools", id: "s1", calls: [parent, child1, child2, execCall] }],
        },
      ],
    };

    const acts = extractTurnActivities(tr);
    expect(acts.subagents).toHaveLength(1);
    expect(acts.subagents[0]).toMatchObject({
      toolCallId: "tc-agent",
      title: "Agent",
      summary: "Investigate test flake",
      status: "in_progress",
      childCount: 2,
      activeChildTitle: "Grep logs",
    });
    expect(acts.subagents[0].children).toHaveLength(2);
    expect(acts.subagents[0].children[1]).toMatchObject({
      toolCallId: "tc-sub-2",
      title: "Grep logs",
      status: "in_progress",
    });
    expect(acts.activeCommands).toHaveLength(1);
    expect(acts.activeCommands[0].command).toBe("pnpm dev");
    expect(acts.activeToolTitle).toBe("Run dev server");
  });

  it("reports streaming text status during an active turn so overview cards keep stable height", () => {
    const tr: Transcript = {
      version: 1,
      turns: [
        {
          id: "t1",
          user: null,
          startedAt: 1000,
          end: null,
          segments: [{ kind: "text", id: "s1", text: "Streaming answer..." }],
        },
      ],
    };
    expect(extractTurnActivities(tr).activeToolTitle).toBe("输出回复中…");
  });

  it("formats memory and elapsed seconds", () => {
    expect(formatMemoryKB(512)).toBe("512 KB");
    expect(formatMemoryKB(25600)).toBe("25.0 MB");
    expect(formatMemoryKB(153600)).toBe("150 MB");
    expect(formatMemoryKB(2 * 1024 * 1024)).toBe("2.00 GB");

    expect(formatElapsedSec(45)).toBe("45s");
    expect(formatElapsedSec(125)).toBe("2m 5s");
    expect(formatElapsedSec(3660)).toBe("1h 1m");
  });

  it("heuristically matches shared adapter child processes to active session commands", () => {
    const activeCmds = new Map<string, string[]>([
      ["conv-a", ["pnpm test:web"]],
      ["conv-b", ["go test ./internal/host/..."]],
    ]);
    expect(
      matchSharedAdapterProcessSession(
        "node ./node_modules/.bin/vitest run --environment node",
        ["conv-a", "conv-b"],
        activeCmds,
      ),
    ).toBeNull();
    expect(
      matchSharedAdapterProcessSession(
        "/usr/local/go/bin/go test ./internal/host/...",
        ["conv-a", "conv-b"],
        activeCmds,
      ),
    ).toBe("conv-b");
    expect(
      matchSharedAdapterProcessSession("pnpm test:web", ["conv-a", "conv-b"], activeCmds),
    ).toBe("conv-a");

    // Tied top scores must return null instead of guessing the first session.
    const tiedCmds = new Map<string, string[]>([
      ["conv-a", ["vitest --watch"]],
      ["conv-b", ["vitest --watch"]],
    ]);
    expect(
      matchSharedAdapterProcessSession("vitest --watch", ["conv-a", "conv-b"], tiedCmds),
    ).toBeNull();
  });
});
