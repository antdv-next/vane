import { describe, expect, it } from "vitest";
import { computeCaretScrollTop } from "./senderScroll";

describe("computeCaretScrollTop", () => {
  it("scrolls down when the caret moves below the visible viewport", () => {
    // Viewport box: top=100, bottom=320 (clientHeight=220), scrollHeight=400, scrollTop=0
    // Caret sits at top=324, bottom=348 (below bottom - 6 = 314)
    expect(computeCaretScrollTop(0, 220, 400, 100, 320, 324, 348)).toBe(34);
  });

  it("scrolls up when the caret moves above the visible viewport", () => {
    // Caret sits at top=80, bottom=104 (above top + 6 = 106)
    expect(computeCaretScrollTop(120, 220, 400, 100, 320, 80, 104)).toBe(94);
  });

  it("keeps scrollTop unchanged when the caret is already within the visible bounds", () => {
    expect(computeCaretScrollTop(50, 220, 400, 100, 320, 140, 164)).toBe(50);
  });

  it("clamps scrollTop to [0, scrollHeight - clientHeight]", () => {
    expect(computeCaretScrollTop(150, 220, 400, 100, 320, 450, 474)).toBe(180);
    expect(computeCaretScrollTop(10, 220, 400, 100, 320, 20, 44)).toBe(0);
    expect(computeCaretScrollTop(0, 220, 180, 100, 320, 330, 354)).toBe(0);
  });
});
