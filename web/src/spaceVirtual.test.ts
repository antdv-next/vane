import { describe, expect, it } from "vitest";
import { clampVirtualScrollTop, spaceIndexForItems, virtualItemScrollTop, virtualRows } from "./spaceVirtual";
import type { SpaceIndexItem } from "./types";

const item = (id: string, seqStart: number): SpaceIndexItem => ({
  itemId: id, kind: "notice", seqStart, seqEnd: seqStart, t: seqStart, updatedAt: seqStart,
  shard: { path: "", size: 0, encoding: "", schemaVersion: 2, sealed: true },
});

describe("measured space virtualization", () => {
  it("uses measured heights and keeps only the viewport plus overscan mounted", () => {
    const ids = ["a", "b", "c", "d", "e"];
    const heights = [100, 400, 80, 250, 90];
    const result = virtualRows(ids, heights, 420, 300, 50);
    expect(result.total).toBe(920);
    expect(result.rows.map((row) => row.item)).toEqual(["b", "c", "d"]);
    expect(result.rows.map((row) => row.top)).toEqual([100, 500, 580]);
    expect(result.top).toBe(100);
    expect(result.bottom).toBe(90);
  });

  it("handles empty transcripts and a viewport past the final row", () => {
    expect(virtualRows([], [], 0, 500)).toEqual({ rows: [], top: 0, bottom: 0, total: 0 });
    const result = virtualRows(["a", "b"], [50, 80], 1000, 300);
    expect(result.rows).toEqual([]);
    expect(result.total).toBe(130);
  });

  it("sorts index entries by authoritative sequence before assigning windows", () => {
    expect(spaceIndexForItems([item("new", 30), item("old", 10), item("live", 20)])).toEqual(["old", "live", "new"]);
  });

  it("clamps stale scrollTop after heights shrink so switching sessions never blanks out", () => {
    const ids = Array.from({ length: 12 }, (_, i) => `m-${i}`);
    const shrunkHeights = ids.map(() => 80); // total = 960
    const staleScrollTop = 2400; // from previous 220px estimates before DOM patch
    const clamped = clampVirtualScrollTop(960, 600, staleScrollTop);
    expect(clamped).toBe(360);
    const result = virtualRows(ids, shrunkHeights, clamped, 600, 300);
    expect(result.rows.length).toBeGreaterThan(0);
    expect(result.rows[result.rows.length - 1].item).toBe("m-11");
  });

  it("computes clamped virtualItemScrollTop for first, middle, and last items", () => {
    expect(virtualItemScrollTop([], 0, 600)).toBe(0);
    const heights = [100, 300, 200, 80, 120];
    // total = 800, maxTop for viewport 500 = 300
    expect(virtualItemScrollTop(heights, 0, 500)).toBe(0);
    expect(virtualItemScrollTop(heights, 1, 500)).toBe(84); // 100 - 16
    expect(virtualItemScrollTop(heights, 4, 500)).toBe(300); // clamped from 680 - 16 = 664
  });

  it("keeps the last item visible after jumping to it even when estimates grow or collapse", () => {
    const ids = Array.from({ length: 20 }, (_, i) => `m-${i}`);
    const viewportHeight = 600;
    const overscan = 480;

    // Last item is short while preceding items are estimated at 220px
    const estimated = ids.map((_, i) => (i === 19 ? 80 : 220));
    const targetEst = virtualItemScrollTop(estimated, 19, viewportHeight);
    expect(virtualRows(ids, estimated, targetEst, viewportHeight, overscan).rows.map((r) => r.item)).toContain("m-19");

    // Heights grow dramatically to 900px after measurement
    const grown = ids.map((_, i) => (i === 19 ? 80 : 900));
    const targetGrown = virtualItemScrollTop(grown, 19, viewportHeight);
    expect(virtualRows(ids, grown, targetGrown, viewportHeight, overscan).rows.map((r) => r.item)).toContain("m-19");

    // Heights collapse sharply from 2000px to 320px
    const collapsed = ids.map((_, i) => (i === 19 ? 80 : 320));
    const targetCollapsed = virtualItemScrollTop(collapsed, 19, viewportHeight);
    const rowsCollapsed = virtualRows(ids, collapsed, targetCollapsed, viewportHeight, overscan).rows;
    expect(rowsCollapsed.length).toBeGreaterThan(0);
    expect(rowsCollapsed.map((r) => r.item)).toContain("m-19");
  });
});
