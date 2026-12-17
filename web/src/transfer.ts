// Pure selection/grouping/virtualization helpers for the settings transfer
// picker. Keeping these independent of Vue makes the large-list invariants
// easy to test and keeps the component focused on rendering and API calls.

export interface TransferPickItem {
  id: string;
  title: string;
  agentId: string;
  agentName: string;
  cwd?: string;
  preview?: string;
  createdAt: number;
  updatedAt: number;
  bytes: number;
  archived?: boolean;
  botName?: string;
  agentAvailable?: boolean;
  cwdAvailable?: boolean;
  exportable?: boolean;
  reason?: string;
}

export interface TransferGroup<T extends TransferPickItem = TransferPickItem> {
  key: string;
  label: string;
  items: T[];
}

export const TRANSFER_GROUP_HEIGHT = 38;
export const TRANSFER_ITEM_HEIGHT = 76;

export type TransferRow<T extends TransferPickItem = TransferPickItem> =
  | { kind: "group"; key: string; label: string; agentId: string; items: T[]; height: number }
  | { kind: "item"; key: string; item: T; height: number; groupKey: string };

export interface PositionedTransferRow<T extends TransferPickItem = TransferPickItem> {
  row: TransferRow<T>;
  top: number;
}

export function transferAgentKey(item: Pick<TransferPickItem, "agentId" | "agentName">): string {
  return item.agentId?.trim() || `name:${item.agentName?.trim() || "unknown"}`;
}

export function transferAgentLabel(item: Pick<TransferPickItem, "agentName" | "agentId">): string {
  return item.agentName?.trim() || item.agentId?.trim() || "未知 Agent";
}

/** Group once by current Agent and keep every conversation in exactly one group. */
export function groupTransferItems<T extends TransferPickItem>(items: T[]): TransferGroup<T>[] {
  const groups = new Map<string, TransferGroup<T>>();
  for (const item of items) {
    const key = transferAgentKey(item);
    let group = groups.get(key);
    if (!group) {
      group = { key, label: transferAgentLabel(item), items: [] };
      groups.set(key, group);
    }
    group.items.push(item);
  }
  const out = [...groups.values()];
  for (const group of out) {
    group.items.sort((a, b) => b.updatedAt - a.updatedAt || a.title.localeCompare(b.title, "zh-CN"));
  }
  out.sort(
    (a, b) =>
      b.items.length - a.items.length ||
      a.label.localeCompare(b.label, "zh-CN") ||
      a.key.localeCompare(b.key),
  );
  return out;
}

export function transferMatchesQuery(item: TransferPickItem, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return [item.title, item.preview, item.cwd, item.agentId, item.agentName, item.botName]
    .filter(Boolean)
    .join("\n")
    .toLowerCase()
    .includes(q);
}

/** Filter while preserving the original relative order and selection-safe IDs. */
export function filterTransferItems<T extends TransferPickItem>(
  items: T[],
  query: string,
  agentKey: string,
): T[] {
  return items.filter(
    (item) => (agentKey === "all" || transferAgentKey(item) === agentKey) && transferMatchesQuery(item, query),
  );
}

/**
 * Flatten groups into fixed-height rows for the windowed list. When the Agent
 * filter is active, group headers are omitted. groupSelected counts selected
 * entries in the same group; it is passed separately so this function never
 * retains mutable selection state.
 */
export function buildTransferRows<T extends TransferPickItem>(
  items: T[],
  showGroups: boolean,
): TransferRow<T>[] {
  const rows: TransferRow<T>[] = [];
  if (!showGroups) {
    for (const item of items) {
      rows.push({ kind: "item", key: `item:${item.id}`, item, height: TRANSFER_ITEM_HEIGHT, groupKey: transferAgentKey(item) });
    }
    return rows;
  }
  for (const group of groupTransferItems(items)) {
    rows.push({
      kind: "group",
      key: `group:${group.key}`,
      label: group.label,
      agentId: group.key,
      items: group.items,
      height: TRANSFER_GROUP_HEIGHT,
    });
    for (const item of group.items) {
      rows.push({ kind: "item", key: `item:${item.id}`, item, height: TRANSFER_ITEM_HEIGHT, groupKey: group.key });
    }
  }
  return rows;
}

export function selectedCountForGroup<T extends TransferPickItem>(
  groupItems: T[],
  selected: Record<string, true | undefined>,
): number {
  let n = 0;
  for (const item of groupItems) if (selected[item.id]) n++;
  return n;
}

/**
 * Select/clear each id independently. IDs can repeat when a search changes, so
 * callers pass a deduplicated list; the map guarantees each conversation still
 * counts once globally.
 */
export function setTransferSelection(
  selected: Record<string, true>,
  ids: Iterable<string>,
  checked: boolean,
): Record<string, true> {
  for (const id of ids) {
    if (checked) selected[id] = true;
    else delete selected[id];
  }
  return selected;
}

export function selectedTransferIDs(selected: Record<string, true | undefined>): string[] {
  return Object.keys(selected).filter((id) => Boolean(selected[id]));
}

/**
 * Return only rows intersecting [scrollTop, scrollTop + viewportHeight], with
 * overscan rows around them. This is what keeps thousands of conversations out
 * of the DOM; only metadata rows are ever passed here.
 */
export function visibleTransferRows<T extends TransferPickItem>(
  rows: TransferRow<T>[],
  scrollTop: number,
  viewportHeight: number,
  overscan = 4,
): { rows: PositionedTransferRow<T>[]; totalHeight: number } {
  let totalHeight = 0;
  let first = -1;
  let last = -1;
  const tops: number[] = [];
  for (let i = 0; i < rows.length; i++) {
    tops.push(totalHeight);
    const height = rows[i].height;
    const bottom = totalHeight + height;
    if (first < 0 && bottom > scrollTop) first = i;
    if (bottom > scrollTop && totalHeight < scrollTop + viewportHeight) last = i;
    totalHeight += height;
  }
  if (first < 0) first = rows.length;
  if (last < first) last = first - 1;
  const start = Math.max(0, first - overscan);
  const end = Math.min(rows.length - 1, last + overscan);
  if (first >= rows.length || end < start) return { rows: [], totalHeight };
  const visible: PositionedTransferRow<T>[] = [];
  for (let i = start; i <= end; i++) {
    visible.push({ row: rows[i], top: tops[i] });
  }
  return { rows: visible, totalHeight };
}

export function formatTransferBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "—";
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = -1;
  do {
    value /= 1024;
    unit++;
  } while (value >= 1024 && unit < units.length - 1);
  return `${value >= 100 ? value.toFixed(0) : value >= 10 ? value.toFixed(1) : value.toFixed(2)} ${units[unit]}`;
}

export function formatTransferDate(ms: number): string {
  if (!ms || !Number.isFinite(ms)) return "—";
  const date = new Date(ms);
  if (Number.isNaN(date.getTime())) return "—";
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const day = String(date.getDate()).padStart(2, "0");
  return sameYear ? `${month}-${day}` : `${date.getFullYear()}-${month}-${day}`;
}

export function formatTransferDateTime(ms: number): string {
  if (!ms || !Number.isFinite(ms)) return "—";
  const date = new Date(ms);
  if (Number.isNaN(date.getTime())) return "—";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}
