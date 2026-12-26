import { beforeAll, describe, expect, it, vi } from "vitest";
import type { Push, SpaceSessionBoard } from "./types";

const mocks = vi.hoisted(() => {
  const mem = new Map<string, string>();
  const storage = {
    getItem: (k: string) => mem.get(k) ?? null,
    setItem: (k: string, v: string) => {
      mem.set(k, v);
    },
    removeItem: (k: string) => {
      mem.delete(k);
    },
    clear: () => mem.clear(),
  };
  Object.defineProperty(globalThis, "localStorage", { value: storage, configurable: true });
  if (typeof globalThis.window === "undefined") {
    Object.defineProperty(globalThis, "window", {
      value: {
        location: { search: "", href: "http://localhost/" },
        addEventListener: () => {},
        removeEventListener: () => {},
        matchMedia: () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }),
      },
      configurable: true,
    });
  }
  if (typeof globalThis.document === "undefined") {
    Object.defineProperty(globalThis, "document", {
      value: {
        createElement: () => ({ style: {}, setAttribute: () => {} }),
        documentElement: {
          style: { setProperty: () => {}, removeProperty: () => {} },
          dataset: {},
          setAttribute: () => {},
          removeAttribute: () => {},
          classList: { add: () => {}, remove: () => {}, toggle: () => {} },
        },
        addEventListener: () => {},
        removeEventListener: () => {},
      },
      configurable: true,
    });
  }
  return {
    listener: null as unknown as (p: Push) => void,
    api: {
      sendSpace: vi.fn(),
      getSpaceSessionBoard: vi.fn(),
      saveSpaceSessionBoard: vi.fn(),
      patchSpaceSessionBoard: vi.fn(),
    },
  };
});

vi.mock("./api", () => ({
  api: mocks.api,
  inApp: true,
  subscribe: (listener: (p: Push) => void) => {
    mocks.listener = listener;
    return () => {};
  },
}));
vi.mock("./remote/hosts", () => ({
  connectSavedHost: vi.fn(),
  disconnectRemote: vi.fn(),
  isRemoteActive: () => false,
  remoteState: { deepLinkHostId: "", deepLinkConvId: "", hosts: [] },
  setLocalHostContext: vi.fn(),
}));
vi.mock("./workspaceEditor", () => ({
  editorDisplayMode: { value: "docked" },
  workspaceEditor: {},
  isDetachedEditorWindow: false,
  emitEditorFileSaved: vi.fn(),
  handleIncomingEditorOpen: vi.fn(),
  openEditorFile: vi.fn(),
  reloadActiveCleanTabLocal: vi.fn(),
  setEditorDisplayModeLocal: vi.fn(),
  syncEditorCwdLocal: vi.fn(),
  syncEditorDeleteLocal: vi.fn(),
  syncEditorRenameLocal: vi.fn(),
}));
vi.mock("./notify", () => ({
  initNotifications: vi.fn(),
  notifyNeedYou: vi.fn(),
  notifySpaceNeedYou: vi.fn(),
  notifySpaceRunDone: vi.fn(),
  notifyTurnDone: vi.fn(),
  sendTestNotification: vi.fn(),
}));
vi.mock("antdv-next", () => ({
  message: { error: vi.fn(), success: vi.fn(), warning: vi.fn(), info: vi.fn() },
}));

function makeBoard(overrides: Partial<SpaceSessionBoard> = {}): SpaceSessionBoard {
  return {
    spaceId: "sp-1",
    sessionId: "ss-1",
    path: "/tmp/spaces/sp-1/sessions/ss-1/BOARD.md",
    markdown: "# 会话任务板",
    hash: "h1",
    revision: 1,
    updatedAt: 1000,
    data: { tasks: [], decisions: [], issues: [], acceptance: [] },
    summary: {
      totalTasks: 0,
      doneTasks: 0,
      inProgressTasks: 0,
      blockedTasks: 0,
      pendingDecisions: 0,
      openIssues: 0,
      totalAcceptance: 0,
      doneAcceptance: 0,
      needsHuman: 0,
    },
    ...overrides,
  };
}

let storeMod: typeof import("./store");

beforeAll(async () => {
  storeMod = await import("./store");
});

describe("space board store behaviors", () => {
  it("preserves unsent chat draft when sendSpace is called with preserveDraft=true", async () => {
    mocks.api.sendSpace.mockResolvedValue(undefined);
    storeMod.store.spaceDrafts["ss-draft"] = "my unsent draft";

    await storeMod.sendSpace("sp-1", "ss-draft", [{ type: "text", text: "board sync" }], "k-1", {
      preserveDraft: true,
    });
    expect(storeMod.store.spaceDrafts["ss-draft"]).toBe("my unsent draft");

    await storeMod.sendSpace("sp-1", "ss-draft", [{ type: "text", text: "normal chat" }], "k-2");
    expect(storeMod.store.spaceDrafts["ss-draft"]).toBe("");
    delete storeMod.store.spaceDrafts["ss-draft"];
  });

  it("ignores stale board revisions on refreshSpaceBoard", async () => {
    const newer = makeBoard({ hash: "h2", revision: 5, updatedAt: 2000, markdown: "# newer" });
    const older = makeBoard({ hash: "h1", revision: 3, updatedAt: 1500, markdown: "# older" });
    storeMod.store.spaceBoards["ss-1"] = newer;
    mocks.api.getSpaceSessionBoard.mockResolvedValueOnce(older);

    await storeMod.refreshSpaceBoard("sp-1", "ss-1");
    expect(storeMod.store.spaceBoards["ss-1"].hash).toBe("h2");
    expect(storeMod.store.spaceBoards["ss-1"].revision).toBe(5);
  });

  it("forwards baseHash in saveSpaceBoard and ignores stale save/patch responses", async () => {
    const saved = makeBoard({ hash: "h3", revision: 6, updatedAt: 3000, markdown: "# saved" });
    mocks.api.saveSpaceSessionBoard.mockResolvedValueOnce(saved);

    const out = await storeMod.saveSpaceBoard("sp-1", "ss-1", "# saved", "h2");
    expect(mocks.api.saveSpaceSessionBoard).toHaveBeenCalledWith("sp-1", "ss-1", "# saved", "h2");
    expect(out.hash).toBe("h3");
    expect(storeMod.store.spaceBoards["ss-1"].hash).toBe("h3");

    // A stale save or patch response must not overwrite a newer board revision.
    const stale = makeBoard({ hash: "h2", revision: 4, updatedAt: 2500, markdown: "# stale" });
    mocks.api.saveSpaceSessionBoard.mockResolvedValueOnce(stale);
    await storeMod.saveSpaceBoard("sp-1", "ss-1", "# stale", "h1");
    expect(storeMod.store.spaceBoards["ss-1"].hash).toBe("h3");

    mocks.api.patchSpaceSessionBoard.mockResolvedValueOnce(stale);
    await storeMod.patchSpaceBoard("sp-1", "ss-1", { goal: "stale" });
    expect(storeMod.store.spaceBoards["ss-1"].hash).toBe("h3");
  });
});
