import { describe, expect, it } from "vitest";
import {
  avatarFeedbackForState,
  formatBloubAvatar,
  makeBotAvatar,
  parseBloubAvatar,
  playbackForActivity,
  randomBotAvatar,
  resolveBotAvatar,
  stateForLiveStatus,
  stateForTurn,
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

  it("plays a gesture only for noticeable states", () => {
    expect(avatarFeedbackForState("happy")).toBe("laugh");
    expect(avatarFeedbackForState("celebrate")).toBe("hop");
    expect(avatarFeedbackForState("notifying")).toBe("startle");
    expect(avatarFeedbackForState("idle")).toBeNull();
    expect(avatarFeedbackForState("working")).toBeNull();
    expect(avatarFeedbackForState("thinking")).toBeNull();
    expect(avatarFeedbackForState(undefined)).toBeNull();
  });

  it("maps activity onto bloub playback", () => {
    expect(playbackForActivity("thinking").state).toBe("think");
    expect(playbackForActivity("composing")).toMatchObject({ state: "speak", level: expect.any(Number) });
    expect(playbackForActivity("writing").state).toBe("work");
    expect(playbackForActivity("sad").state).toBe("sleep");
    expect(playbackForActivity(undefined).state).toBe("idle");
  });
});

describe("bloub avatar strings", () => {
  const spec = {
    shape: "cloud" as const,
    color: "blue" as const,
    material: "plush" as const,
    expression: "smile" as const,
  };

  it("round-trips a bloub avatar", () => {
    expect(parseBloubAvatar(formatBloubAvatar(spec))).toEqual(spec);
  });

  it("fills omitted fields from the shape", () => {
    expect(parseBloubAvatar("bloub:shape=octopus")).toEqual({
      shape: "octopus",
      color: "orange",
      material: "plush",
      expression: "natural",
    });
  });

  it("keeps images and emoji, and maps legacy avatar libraries", () => {
    expect(resolveBotAvatar("https://example.com/a.png")).toEqual({
      kind: "image",
      src: "https://example.com/a.png",
    });
    expect(resolveBotAvatar("🐱")).toEqual({ kind: "text", text: "🐱" });
    const legacy = resolveBotAvatar("aora:c=mochi&k=pink&f=cute&v=soft");
    const again = resolveBotAvatar("aora:c=mochi&k=pink&f=cute&v=soft");
    expect(legacy).toEqual(again);
    expect(legacy.kind).toBe("bloub");
    expect(resolveBotAvatar("dicebear:bottts:seed-1").kind).toBe("bloub");
    expect(resolveBotAvatar("aora:mochi")).not.toEqual(resolveBotAvatar("aora:pear"));
    expect(resolveBotAvatar("", "Nova")).toEqual(resolveBotAvatar("", "Nova"));
  });

  it("rolls a different shape and writes a bloub string", () => {
    const made = makeBotAvatar("nova");
    expect(made.startsWith("bloub:")).toBe(true);
    expect(parseBloubAvatar(made)?.shape).toBeTruthy();
    for (let i = 0; i < 12; i++) {
      expect(parseBloubAvatar(randomBotAvatar("cloud"))?.shape).not.toBe("cloud");
    }
  });
});
