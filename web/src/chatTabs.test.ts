import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { nextTick, reactive } from "vue";
import type { Meta } from "./types";

const mocks = vi.hoisted(() => ({
  rename: vi.fn<(id: string, title: string) => Promise<void>>(),
  select: vi.fn<(id: string | null) => Promise<void>>(),
  remoteActive: false,
}));

const mockStore = reactive({
  ready: false,
  activeId: null as string | null,
  metas: {} as Record<string, Meta>,
});

const mockRemoteState = reactive({
  activeHostId: null as string | null,
  connStatus: "idle" as string,
});

vi.mock("./store", () => ({
  store: mockStore,
  rename: mocks.rename,
  select: mocks.select,
}));

vi.mock("./remote/hosts", () => ({
  remoteState: mockRemoteState,
  isRemoteActive: () => mocks.remoteActive,
}));

function makeMeta(id: string, overrides: Partial<Meta> = {}): Meta {
  return {
    id,
    agentId: "agent",
    agentName: "Agent",
    cwd: "/workspace",
    title: `Chat ${id}`,
    createdAt: 0,
    updatedAt: 0,
    status: "idle",
    ...overrides,
  };
}

const storage = new Map<string, string>();
let mod: typeof import("./chatTabs");

beforeAll(async () => {
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => storage.get(k) ?? null,
    setItem: (k: string, v: string) => storage.set(k, v),
    removeItem: (k: string) => storage.delete(k),
  });
  mod = await import("./chatTabs");
  mod.initChatTabsSync();
});

beforeEach(() => {
  vi.clearAllMocks();
  storage.clear();
  mocks.remoteActive = false;
  mockRemoteState.activeHostId = null;
  mockRemoteState.connStatus = "idle";
  mockStore.ready = false;
  mockStore.activeId = null;
  mockStore.metas = {
    a: makeMeta("a"),
    b: makeMeta("b"),
    c: makeMeta("c"),
    d: makeMeta("d"),
  };
  mocks.select.mockImplementation(async (id) => {
    mockStore.activeId = id;
  });
  mocks.rename.mockResolvedValue(undefined);
  mod.resetChatTabsForTest();
});

describe("chatTabs", () => {
  it("opens tabbable conversations and skips unknown or ephemeral ones", () => {
    mockStore.metas.ephem = makeMeta("ephem", { ephemeral: true });

    mod.openChatTab("a");
    mod.openChatTab("a");
    mod.openChatTab("missing");
    mod.openChatTab("ephem");
    mod.openChatTab("b");

    expect(mod.chatTabs.ids).toEqual(["a", "b"]);
    expect(JSON.parse(storage.get(mod.chatTabsStorageKey(null)) || "[]")).toEqual(["a", "b"]);
  });

  it("selects the adjacent tab when closing the active tab and null when closing the last tab", () => {
    mod.setChatTabs(["a", "b", "c"]);
    mockStore.activeId = "b";

    // Closing middle active tab selects the next tab to the right ("c").
    mod.closeChatTab("b");
    expect(mod.chatTabs.ids).toEqual(["a", "c"]);
    expect(mocks.select).toHaveBeenLastCalledWith("c");

    // Closing rightmost active tab falls back to the previous tab ("a").
    mockStore.activeId = "c";
    mod.closeChatTab("c");
    expect(mod.chatTabs.ids).toEqual(["a"]);
    expect(mocks.select).toHaveBeenLastCalledWith("a");

    // Closing the final active tab clears selection.
    mockStore.activeId = "a";
    mod.closeChatTab("a");
    expect(mod.chatTabs.ids).toEqual([]);
    expect(mocks.select).toHaveBeenLastCalledWith(null);
  });

  it("keeps current selection when closing an inactive tab and cancels rename on closed tab", () => {
    mod.setChatTabs(["a", "b", "c"]);
    mockStore.activeId = "a";
    mod.startTabRename("b", "Chat b");

    mod.closeChatTab("b");
    expect(mod.chatTabs.ids).toEqual(["a", "c"]);
    expect(mocks.select).not.toHaveBeenCalled();
    expect(mod.tabRename.id).toBeNull();
  });

  it("supports closeOtherChatTabs and closeChatTabsToRight", () => {
    mod.setChatTabs(["a", "b", "c", "d"]);
    mockStore.activeId = "d";
    mod.startTabRename("c", "Chat c");

    mod.closeChatTabsToRight("b");
    expect(mod.chatTabs.ids).toEqual(["a", "b"]);
    expect(mod.tabRename.id).toBeNull();
    expect(mocks.select).toHaveBeenLastCalledWith("b");

    mocks.select.mockClear();
    mockStore.activeId = "a";
    mod.startTabRename("a", "Chat a");
    mod.closeOtherChatTabs("b");
    expect(mod.chatTabs.ids).toEqual(["b"]);
    expect(mod.tabRename.id).toBeNull();
    expect(mocks.select).toHaveBeenLastCalledWith("b");
  });

  it("reorders tabs with moveChatTab", () => {
    mod.setChatTabs(["a", "b", "c", "d"]);

    mod.moveChatTab("a", "c");
    expect(mod.chatTabs.ids).toEqual(["b", "c", "a", "d"]);

    mod.moveChatTab("d", "b");
    expect(mod.chatTabs.ids).toEqual(["d", "b", "c", "a"]);

    // No-op for identical or missing ids.
    mod.moveChatTab("b", "b");
    mod.moveChatTab("missing", "a");
    expect(mod.chatTabs.ids).toEqual(["d", "b", "c", "a"]);
  });

  it("prunes stale and ephemeral tabs", () => {
    storage.set(mod.chatTabsStorageKey(null), JSON.stringify(["a", "deleted", "ephem", "b"]));
    mockStore.metas.ephem = makeMeta("ephem", { ephemeral: true });
    mod.resetChatTabsForTest();

    mod.pruneChatTabs();
    expect(mod.chatTabs.ids).toEqual(["a", "b"]);
    expect(JSON.parse(storage.get(mod.chatTabsStorageKey(null)) || "[]")).toEqual(["a", "b"]);
  });

  it("commits trimmed non-empty renames and skips unchanged or blank drafts", async () => {
    mod.startTabRename("a", "   ");
    await mod.commitTabRename();
    expect(mocks.rename).not.toHaveBeenCalled();

    mod.startTabRename("a", "Chat a");
    await mod.commitTabRename();
    expect(mocks.rename).not.toHaveBeenCalled();

    mod.startTabRename("a", "  Renamed Tab  ");
    await mod.commitTabRename();
    expect(mocks.rename).toHaveBeenCalledWith("a", "Renamed Tab");
    expect(mod.tabRename.id).toBeNull();
  });

  it("isolates persisted tabs per host across remote host switches", async () => {
    // 1. Open local tabs and mark local ready.
    mod.setChatTabs(["a", "b"]);
    mockStore.ready = true;
    await nextTick();
    expect(JSON.parse(storage.get(mod.chatTabsStorageKey(null)) || "[]")).toEqual(["a", "b"]);

    // Pre-seed remote host tabs in storage (including one stale id).
    storage.set(mod.chatTabsStorageKey("host-1"), JSON.stringify(["r1", "r-stale"]));

    // 2. Begin switching to remote host-1 (store resets before connect).
    mockStore.ready = false;
    mockStore.metas = {};
    mockStore.activeId = null;
    await nextTick();

    // Connect remote host-1.
    mocks.remoteActive = true;
    mockRemoteState.activeHostId = "host-1";
    mockRemoteState.connStatus = "connected";
    expect(mod.chatTabs.ids).toEqual(["r1", "r-stale"]);

    // Remote metas load and become ready -> prunes only host-1's stale tab.
    mockStore.metas = { r1: makeMeta("r1"), r2: makeMeta("r2") };
    mockStore.activeId = "r2";
    mockStore.ready = true;
    await nextTick();

    expect(mod.chatTabs.ids).toEqual(["r1", "r2"]);
    expect(JSON.parse(storage.get(mod.chatTabsStorageKey("host-1")) || "[]")).toEqual(["r1", "r2"]);
    // Local host's saved tabs remain intact!
    expect(JSON.parse(storage.get(mod.chatTabsStorageKey(null)) || "[]")).toEqual(["a", "b"]);

    // 3. Switch back to local host -> local tabs are restored.
    mockStore.ready = false;
    mockStore.metas = {};
    mockStore.activeId = null;
    await nextTick();

    mocks.remoteActive = false;
    mockRemoteState.activeHostId = null;
    mockRemoteState.connStatus = "idle";
    expect(mod.chatTabs.ids).toEqual(["a", "b"]);

    mockStore.metas = { a: makeMeta("a"), b: makeMeta("b") };
    mockStore.ready = true;
    await nextTick();
    expect(mod.chatTabs.ids).toEqual(["a", "b"]);
  });
});
