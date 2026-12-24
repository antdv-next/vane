import { describe, expect, it } from "vitest";
import {
  clampImagePan,
  clampImageScale,
  computeImageFitScale,
  wheelDeltaToZoomFactor,
  zoomAroundPoint,
} from "./imageViewport";

describe("imageViewport", () => {
  it("fits large images with padding without upscaling small ones", () => {
    expect(computeImageFitScale({ w: 440, h: 340 }, { w: 1600, h: 1200 }, 40)).toBeCloseTo(0.25, 4);
    expect(computeImageFitScale({ w: 800, h: 600 }, { w: 200, h: 100 }, 40)).toBe(1);
  });

  it("keeps the pixel under the cursor anchored when zooming", () => {
    const pan = { x: 20, y: -15 };
    const cursorX = 80;
    const cursorY = -40;
    const oldScale = 1;
    const newScale = 2;
    const next = zoomAroundPoint(pan, oldScale, newScale, cursorX, cursorY);

    // Image coordinate under cursor before and after must match.
    const beforeImgX = (cursorX - pan.x) / oldScale;
    const afterImgX = (cursorX - next.x) / newScale;
    const beforeImgY = (cursorY - pan.y) / oldScale;
    const afterImgY = (cursorY - next.y) / newScale;
    expect(afterImgX).toBeCloseTo(beforeImgX, 6);
    expect(afterImgY).toBeCloseTo(beforeImgY, 6);
  });

  it("clamps pan so the image stays partially visible in the viewport", () => {
    const clamped = clampImagePan({ x: 9999, y: -9999 }, { w: 400, h: 300 }, { w: 200, h: 200 }, 1, 48);
    expect(clamped.x).toBe(252); // (400 + 200)/2 - 48
    expect(clamped.y).toBe(-202); // -((300 + 200)/2 - 48)
  });

  it("maps wheel deltas to bounded zoom factors", () => {
    expect(wheelDeltaToZoomFactor(-100, 0, false)).toBeGreaterThan(1);
    expect(wheelDeltaToZoomFactor(100, 0, false)).toBeLessThan(1);
    expect(wheelDeltaToZoomFactor(-10000, 0, false)).toBe(1.35);
    expect(wheelDeltaToZoomFactor(10000, 0, false)).toBe(0.74);
    expect(clampImageScale(0.001)).toBe(0.05);
    expect(clampImageScale(99)).toBe(12);
  });
});
