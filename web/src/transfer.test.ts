import { describe, expect, it } from "vitest";
import {
  buildTransferRows,
  filterTransferItems,
  formatTransferBytes,
  groupTransferItems,
  selectedCountForGroup,
  selectedTransferIDs,
  setTransferSelection,
  transferAgentKey,
  transferMatchesQuery,
  visibleTransferRows,
  type TransferPickItem,
} from "./transfer";

function item(patch: Partial<TransferPickItem> & Pick<TransferPickItem, "id">): TransferPickItem {
  return {
    title: `会话 ${patch.id}`,
    agentId: "codex",
    agentName: "Codex",
    createdAt: 1,
    updatedAt: 2,
    bytes: 1024,
    ...patch,
  };
}

describe("transfer picker helpers", () => {
  it("groups every conversation once under its current agent and sorts groups by count", () => {
    const items = [
      item({ id: "codex-1", title: "排查构建", updatedAt: 10 }),
      item({ id: "claude-1", agentId: "claude-code", agentName: "Claude Code" }),
      item({ id: "codex-2", title: "另一条", updatedAt: 30 }),
      item({ id: "claude-2", agentId: "claude-code", agentName: "Claude Code" }),
      item({ id: "claude-3", agentId: "claude-code", agentName: "Claude Code" }),
    ];
    const groups = groupTransferItems(items);
    expect(groups.map((g) => g.key)).toEqual(["claude-code", "codex"]);
    expect(groups.map((g) => g.items.length)).toEqual([3, 2]);
    expect(groups.flatMap((g) => g.items.map((i) => i.id)).sort()).toEqual(items.map((i) => i.id).sort());
    expect(groups[1].items.map((i) => i.id)).toEqual(["codex-2", "codex-1"]);
  });

  it("keeps missing agent ids separate from known agents", () => {
    expect(transferAgentKey({ agentId: "", agentName: "Custom" })).toBe("name:Custom");
    expect(transferAgentKey({ agentId: "codex", agentName: "Codex" })).toBe("codex");
    expect(transferAgentKey({ agentId: "", agentName: "" })).toBe("name:unknown");
  });

  it("filters by title, preview, cwd, agent and bot without dropping original IDs", () => {
    const a = item({ id: "a", title: "修复登录", preview: "Go 后端", cwd: "/repo/app", botName: "运维" });
    const b = item({ id: "b", title: "UI 调整", agentId: "claude-code", agentName: "Claude Code" });
    expect(transferMatchesQuery(a, "登录")).toBe(true);
    expect(transferMatchesQuery(a, "go 后端")).toBe(true);
    expect(transferMatchesQuery(a, "repo/app")).toBe(true);
    expect(transferMatchesQuery(a, "运维")).toBe(true);
    expect(transferMatchesQuery(a, "不存在")).toBe(false);
    expect(filterTransferItems([a, b], "", "all").map((i) => i.id)).toEqual(["a", "b"]);
    expect(filterTransferItems([a, b], "", "claude-code").map((i) => i.id)).toEqual(["b"]);
    // Filtering with a query still applies the selected agent.
    expect(filterTransferItems([a, b], "UI", "all").map((i) => i.id)).toEqual(["b"]);
    expect(filterTransferItems([a, b], "UI", "codex")).toEqual([]);
  });

  it("preserves selection across filters and counts a repeated id once", () => {
    const selected: Record<string, true> = {};
    setTransferSelection(selected, ["a", "b", "a"], true);
    expect(selectedTransferIDs(selected)).toEqual(["a", "b"]);
    const group = [item({ id: "a" }), item({ id: "b" }), item({ id: "c" })];
    const filteredGroup = group.filter((i) => i.id !== "a");
    expect(selectedCountForGroup(filteredGroup, selected)).toBe(1);
    setTransferSelection(selected, ["b"], false);
    expect(selectedCountForGroup(group, selected)).toBe(1);
    setTransferSelection(selected, ["a", "c"], false);
    expect(selectedTransferIDs(selected)).toEqual([]);
  });

  it("flattens groups with headers, but omits headers for an Agent filter", () => {
    const items = [
      item({ id: "c1", agentId: "claude-code", agentName: "Claude Code" }),
      item({ id: "c2", agentId: "claude-code", agentName: "Claude Code" }),
      item({ id: "x1" }),
    ];
    const grouped = buildTransferRows(items, true);
    expect(grouped.map((r) => r.kind)).toEqual(["group", "item", "item", "group", "item"]);
    expect(grouped[0].kind === "group" ? grouped[0].items.map((i) => i.id) : []).toEqual(["c1", "c2"]);
    expect(grouped[0].height).toBeGreaterThan(0);

    const flat = buildTransferRows(items, false);
    expect(flat.every((r) => r.kind === "item")).toBe(true);
    expect(flat).toHaveLength(3);
    expect(flat.every((r) => r.kind === "item" && r.groupKey === transferAgentKey(r.item))).toBe(true);
  });

  it("virtualizes 5000 conversations to a bounded number of positioned rows", () => {
    const items = Array.from({ length: 5000 }, (_, i) => item({ id: `conv-${i}`, title: `会话 ${i}` }));
    const rows = buildTransferRows(items, false);
    const all = visibleTransferRows(rows, 0, 400, 4);
    expect(all.rows.length).toBeLessThanOrEqual(12);
    expect(all.rows[0].top).toBe(0);
    expect(all.rows[0].row.kind === "item" ? all.rows[0].row.item.id : "").toBe("conv-0");
    expect(all.totalHeight).toBe(5000 * rows[0].height);

    const middle = visibleTransferRows(rows, 50_000, 400, 0);
    expect(middle.rows.length).toBeGreaterThan(0);
    expect(middle.rows.length).toBeLessThanOrEqual(7);
    expect(middle.rows[0].top).toBeGreaterThan(40_000);
    expect(middle.rows[0].top).toBeLessThanOrEqual(50_000);

    const end = visibleTransferRows(rows, all.totalHeight + 10_000, 400);
    expect(end.rows).toEqual([]);
    expect(end.totalHeight).toBe(all.totalHeight);
  });

  it("formats sizes and dates without throwing on missing values", () => {
    expect(formatTransferBytes(0)).toBe("—");
    expect(formatTransferBytes(512)).toBe("512 B");
    expect(formatTransferBytes(1536)).toBe("1.50 KB");
    expect(formatTransferBytes(5 * 1024 * 1024)).toBe("5.00 MB");
    expect(formatTransferBytes(Number.NaN)).toBe("—");
  });
});
