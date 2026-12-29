import { describe, expect, it } from "vitest";
import type { Transcript, Turn } from "./transcript";
import type { ToolCall } from "./types";
import { activeToolCall, toolKindMeta } from "./toolKinds";

const call = (id: string, status: ToolCall["status"], kind = "execute"): ToolCall =>
  ({ toolCallId: id, status, kind, title: `cmd ${id}` }) as unknown as ToolCall;

const turn = (segments: Turn["segments"], ended = false): Turn => ({
  id: "t1",
  user: null,
  startedAt: 1,
  end: ended ? { stopReason: "end_turn", t: 2 } : null,
  segments,
});

describe("activeToolCall", () => {
  it("returns the last in-progress tool of the latest unfinished turn", () => {
    const tr: Transcript = {
      version: 1,
      turns: [
        turn([{ kind: "tools", id: "s0", calls: [call("old", "in_progress", "read")] }], true),
        turn([
          { kind: "tools", id: "s1", calls: [call("a", "in_progress", "read"), call("b", "in_progress", "execute")] },
          { kind: "tools", id: "s2", calls: [call("c", "completed", "edit")] },
        ]),
      ],
    };
    expect(activeToolCall(tr)?.toolCallId).toBe("b");
  });

  it("returns null when the latest turn ended or has no running tool", () => {
    const ended: Transcript = {
      version: 1,
      turns: [turn([{ kind: "tools", id: "s1", calls: [call("a", "in_progress")] }], true)],
    };
    expect(activeToolCall(ended)).toBeNull();
    expect(activeToolCall(undefined)).toBeNull();
    expect(activeToolCall({ version: 1, turns: [] })).toBeNull();
  });

  it("returns null when an unresolved permission request interrupts tool execution", () => {
    const tr: Transcript = {
      version: 1,
      turns: [
        turn([
          { kind: "tools", id: "s1", calls: [call("a", "in_progress", "read")] },
          { kind: "permission", id: "p1", requestId: "r1", options: [] },
        ]),
      ],
    };
    expect(activeToolCall(tr)).toBeNull();
  });
});

describe("toolKindMeta", () => {
  it("maps known tool kinds and falls back to wrench for unknown kinds", () => {
    expect(toolKindMeta("execute").icon).toBe("lucide:terminal");
    expect(toolKindMeta("read").icon).toBe("lucide:file-text");
    expect(toolKindMeta("mystery").icon).toBe("lucide:wrench");
    expect(toolKindMeta().icon).toBe("lucide:wrench");
  });
});
