import { compareSpaceItems } from "./spaceTranscript";
import type { SpaceIndexItem } from "./types";

export interface VirtualRow<T> {
  index: number;
  item: T;
  top: number;
  height: number;
}

/** Clamps a virtual scroller offset to the valid scroll range for the current total height. */
export function clampVirtualScrollTop(total: number, viewportHeight: number, scrollTop: number): number {
  const maxTop = Math.max(0, total - Math.max(1, viewportHeight));
  if (!Number.isFinite(scrollTop) || scrollTop <= 0) return 0;
  return Math.min(scrollTop, maxTop);
}

/** Prefix-sum window over measured/estimated variable heights. */
export function virtualRows<T>(
  items: T[],
  heights: number[],
  scrollTop: number,
  viewportHeight: number,
  overscan = 700,
): { rows: VirtualRow<T>[]; top: number; bottom: number; total: number } {
  const offsets: number[] = [];
  let total = 0;
  for (let i = 0; i < items.length; i++) {
    offsets.push(total);
    total += Math.max(1, heights[i] || 1);
  }
  const low = scrollTop - overscan;
  const high = scrollTop + Math.max(1, viewportHeight) + overscan;
  let first = 0;
  while (first < items.length && offsets[first] + (heights[first] || 1) < low) first++;
  let end = first;
  while (end < items.length && offsets[end] <= high) end++;
  const rows: VirtualRow<T>[] = [];
  for (let i = first; i < end; i++) rows.push({ index: i, item: items[i], top: offsets[i], height: heights[i] || 1 });
  return { rows, top: offsets[first] ?? 0, bottom: total - (offsets[end] ?? total), total };
}

/** Computes the clamped virtual scrollTop for placing item `index` near the top of the viewport. */
export function virtualItemScrollTop(
  heights: number[],
  index: number,
  viewportHeight: number,
  topPadding = 16,
): number {
  if (index <= 0 || heights.length === 0) return 0;
  let top = 0;
  let total = 0;
  const clampedIndex = Math.min(index, heights.length - 1);
  for (let i = 0; i < heights.length; i++) {
    const h = Math.max(1, heights[i] || 1);
    if (i < clampedIndex) top += h;
    total += h;
  }
  return clampVirtualScrollTop(total, viewportHeight, Math.max(0, top - topPadding));
}

export function spaceIndexForItems(items: SpaceIndexItem[]): string[] {
  return [...items].sort(compareSpaceItems).map((item) => item.itemId);
}
