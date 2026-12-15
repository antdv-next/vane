import { describe, expect, it } from "vitest";
import {
  avatarFeedbackForState,
  fittedAvatarViewBox,
  renderAoraAvatarDataUri,
  stateForLiveStatus,
  stateForTurn,
  type BotAvatarSpec,
} from "./botAvatar";
import type { Turn } from "./transcript";

function makeTurn(segments: Turn["segments"], end: Turn["end"] = null): Turn {
  return {
    id: "t1",
    user: null,
    segments,
    startedAt: 0,
    end,
  };
}

function toolTurn(kind: string, title = "", status: "in_progress" | "completed" = "in_progress"): Turn {
  return makeTurn([
    {
      kind: "tools",
      id: "seg-tools",
      calls: [{ toolCallId: "call-1", kind, title, status }],
    },
  ]);
}

describe("bot avatar state mapping", () => {
  it("maps live statuses deterministically", () => {
    expect(stateForLiveStatus("idle")).toBe("idle");
    expect(stateForLiveStatus("ready")).toBe("idle");
    expect(stateForLiveStatus("connecting")).toBe("loading");
    expect(stateForLiveStatus("running")).toBe("working");
    expect(stateForLiveStatus("error")).toBe("sad");
    expect(stateForLiveStatus("searching")).toBe("searching");
    expect(stateForLiveStatus("running", true)).toBe("notifying");
    expect(stateForLiveStatus("error", true)).toBe("notifying");
    expect(stateForLiveStatus(undefined)).toBe("idle");
    expect(stateForLiveStatus("unknown-status")).toBe("idle");
  });

  it("maps streaming segments to richer work states", () => {
    const base = { streaming: true, failed: false, isLast: true };
    expect(stateForTurn({ ...base, turn: makeTurn([]) })).toBe("thinking");
    expect(stateForTurn({ ...base, turn: makeTurn([{ kind: "thought", id: "t", text: "", startedAt: 0 }]) })).toBe(
      "thinking",
    );
    expect(stateForTurn({ ...base, turn: makeTurn([{ kind: "plan", id: "p", entries: [] }]) })).toBe("thinking");
    expect(stateForTurn({ ...base, turn: makeTurn([{ kind: "text", id: "x", text: "hi" }]) })).toBe("composing");
    expect(
      stateForTurn({
        ...base,
        turn: makeTurn([{ kind: "permission", id: "perm", requestId: "r1", options: [] }]),
      }),
    ).toBe("notifying");
    expect(stateForTurn({ ...base, turn: toolTurn("search", "Grep files"), pendingPerm: true })).toBe(
      "notifying",
    );
  });

  it("maps tool hints to specific engine states", () => {
    const base = { streaming: true, failed: false, isLast: true };
    expect(stateForTurn({ ...base, turn: toolTurn("web_search", "Find docs") })).toBe("searching");
    expect(stateForTurn({ ...base, turn: toolTurn("read_file", "Open config") })).toBe("reading");
    expect(stateForTurn({ ...base, turn: toolTurn("edit", "Patch file") })).toBe("writing");
    expect(stateForTurn({ ...base, turn: toolTurn("delete", "Remove temp file") })).toBe("writing");
    expect(stateForTurn({ ...base, turn: toolTurn("think", "Plan work") })).toBe("thinking");
    expect(stateForTurn({ ...base, turn: toolTurn("upload", "Attach image") })).toBe("uploading");
    expect(stateForTurn({ ...base, turn: toolTurn("send", "Message user") })).toBe("sending");
    expect(stateForTurn({ ...base, turn: toolTurn("ask", "Confirm choice") })).toBe("listening");
    expect(stateForTurn({ ...base, turn: toolTurn("wait", "Wait for job") })).toBe("waiting");
    expect(stateForTurn({ ...base, turn: toolTurn("shell", "Run tests") })).toBe("working");
  });

  it("maps completed turns for archive replay as well as live", () => {
    const base = { streaming: false, isLast: true };
    expect(
      stateForTurn({
        ...base,
        failed: false,
        turn: makeTurn([{ kind: "text", id: "x", text: "done" }], { stopReason: "end_turn", t: 1 }),
      }),
    ).toBe("happy");
    expect(
      stateForTurn({
        ...base,
        isLast: false,
        failed: false,
        turn: makeTurn([], { stopReason: "end_turn", t: 1 }),
      }),
    ).toBe("idle");
    expect(
      stateForTurn({
        ...base,
        failed: true,
        turn: makeTurn([], { stopReason: "error", t: 1 }),
      }),
    ).toBe("sad");
    expect(
      stateForTurn({
        ...base,
        failed: false,
        turn: makeTurn([], { stopReason: "cancelled", t: 1 }),
      }),
    ).toBe("bored");
  });

  it("provides restrained one-shot feedback only for noticeable states", () => {
    const happy = avatarFeedbackForState("happy");
    expect(happy?.bounce).toBeGreaterThan(0);
    expect(happy?.burst).toBeGreaterThan(0);
    expect(avatarFeedbackForState("notifying")?.bounce).toBeGreaterThan(0);
    expect(avatarFeedbackForState("celebrate")?.spin).toBe(1);
    expect(avatarFeedbackForState("idle")).toBeNull();
    expect(avatarFeedbackForState("working")).toBeNull();
    expect(avatarFeedbackForState("thinking")).toBeNull();
    expect(avatarFeedbackForState(undefined)).toBeNull();
  });

  it("fits shape viewBox to its real ink bounds with an even margin", () => {
    const parse = (shape: "mochi" | "pear" | "drop" | "cat") => {
      const [x, y, w, h] = fittedAvatarViewBox(shape).split(" ").map(Number);
      return { x, y, w, h, cx: x + w / 2, cy: y + h / 2 };
    };
    for (const shape of ["mochi", "pear", "drop", "cat"] as const) {
      const box = parse(shape);
      // Ink bounds are centred on (120, 120), so the fitted square is too.
      expect(box.cx).toBeCloseTo(120, 1);
      expect(box.cy).toBeCloseTo(120, 1);
      expect(box.w).toBeCloseTo(box.h, 3);
      // The largest ink side fills ~86% of the fitted viewBox.
      const shapeWidths = { mochi: 239.4, pear: 169.2, drop: 196.4, cat: 239.4 } as const;
      expect(shapeWidths[shape] / box.w).toBeGreaterThan(0.6);
      expect(box.w).toBeLessThan(288);
      expect(box.w).toBeGreaterThan(240);
    }
    const spec: BotAvatarSpec = {
      shape: "mochi",
      color: "blue",
      face: "cute",
      variant: "solid",
      seed: "mochi",
    };
    const uri = decodeURIComponent(renderAoraAvatarDataUri(spec, { sizePx: 160 }));
    expect(uri).toContain(`viewBox="${fittedAvatarViewBox("mochi")}"`);
    expect(uri).not.toContain('viewBox="-24 -24 288 288"');
  });
});
