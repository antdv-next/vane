import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRenderer, nextTick, ssrContextKey } from "vue";
import { api } from "../api";
import type { WorkspaceSearchResult } from "../types";
import WorkspaceSearchPane from "./WorkspaceSearchPane.vue";

vi.mock("../api", () => ({ api: { workspaceSearch: vi.fn() } }));
vi.mock("../store", () => ({ store: { workspaceSearchFocusSeq: 0 } }));
vi.mock("../fileIcons", () => ({ renderFileIcon: vi.fn() }));
vi.mock("../workspaceEditor", () => ({ openEditorFile: vi.fn() }));
vi.mock("antdv-next", () => ({ Spin: {}, Tooltip: {} }));
vi.mock("@antdv-next/icons", () => ({}));

const search = vi.mocked(api.workspaceSearch);
const empty = { files: [], totalMatches: 0, totalFiles: 0 };
const renderer = createRenderer<object, object>({
  patchProp() {}, insert() {}, remove() {}, createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  setText() {}, setElementText() {}, parentNode: () => null, nextSibling: () => null,
});

type Pane = {
  query: string;
  caseSensitive: boolean;
  result: WorkspaceSearchResult | null;
  searching: boolean;
  searchError: string;
  clearQuery(): void;
};

let pane: Pane;
let props: { cwd: string; active: boolean };
let unmount: () => void;

beforeEach(() => {
  vi.useFakeTimers();
  search.mockReset().mockResolvedValue(empty);
  const app = renderer.createApp({ ...WorkspaceSearchPane, render: () => null }, { cwd: "/one", active: true });
  app.provide(ssrContextKey, {});
  const vm = app.mount({});
  const instance = vm.$ as unknown as { setupState: Pane; props: typeof props };
  pane = instance.setupState;
  props = instance.props;
  unmount = () => app.unmount();
});

afterEach(() => {
  unmount();
  vi.useRealTimers();
});

describe("workspace search scheduling", () => {
  it("uses the latest options immediately without repeating the pending search", async () => {
    pane.query = "Alpha";
    await nextTick();
    pane.caseSensitive = true;
    await nextTick();
    expect(search).toHaveBeenCalledWith("/one", "Alpha", expect.objectContaining({ caseSensitive: true }), expect.any(AbortSignal));
    await vi.advanceTimersByTimeAsync(220);
    expect(search).toHaveBeenCalledOnce();
  });

  it.each(["result", "error"])("ignores a late %s during the next debounce", async (kind) => {
    let finish!: () => void;
    search.mockReturnValueOnce(new Promise((resolve, reject) => {
      finish = () => kind === "result" ? resolve(empty) : reject(new Error("stale"));
    }));
    pane.query = "old";
    await vi.advanceTimersByTimeAsync(220);
    pane.query = "new";
    await nextTick();
    finish();
    await vi.advanceTimersByTimeAsync(0);
    expect(search.mock.calls[0][3]?.aborted).toBe(true);
    expect(pane.result).toBeNull();
    expect(pane.searchError).toBe("");
    await vi.advanceTimersByTimeAsync(220);
    expect(search.mock.calls.map(([, query]) => query)).toEqual(["old", "new"]);
    expect(pane.result).toEqual(empty);
    expect(pane.searching).toBe(false);
  });

  it("refreshes a retained query when a hidden tab reopens in a new directory", async () => {
    pane.query = "Alpha";
    await vi.advanceTimersByTimeAsync(220);
    props.active = false;
    props.cwd = "/two";
    await vi.advanceTimersByTimeAsync(220);
    expect(search).toHaveBeenCalledOnce();
    expect(pane.result).toBeNull();
    props.active = true;
    await vi.advanceTimersByTimeAsync(220);
    expect(search.mock.calls.map(([cwd]) => cwd)).toEqual(["/one", "/two"]);
  });

  it("keeps previous results while editing query or toggling options, but clears on cwd change or clear", async () => {
    const first: WorkspaceSearchResult = {
      files: [{ path: "a.ts", matches: [{ line: 1, column: 1, length: 4, start: 0, end: 4, text: "Alph" }] }],
      totalMatches: 1,
      totalFiles: 1,
    };
    const second: WorkspaceSearchResult = {
      files: [{ path: "a.ts", matches: [{ line: 1, column: 1, length: 5, start: 0, end: 5, text: "Alpha" }] }],
      totalMatches: 1,
      totalFiles: 1,
    };
    let finishSecond!: (res: WorkspaceSearchResult) => void;
    search
      .mockResolvedValueOnce(first)
      .mockReturnValueOnce(new Promise((resolve) => { finishSecond = resolve; }))
      .mockReturnValueOnce(new Promise(() => {}));

    pane.query = "Alph";
    await vi.advanceTimersByTimeAsync(220);
    expect(pane.result).toEqual(first);

    pane.query = "Alpha";
    await nextTick();
    expect(pane.result).toEqual(first);

    await vi.advanceTimersByTimeAsync(220);
    expect(pane.searching).toBe(true);
    expect(pane.result).toEqual(first);

    finishSecond(second);
    await vi.advanceTimersByTimeAsync(0);
    expect(pane.result).toEqual(second);

    pane.caseSensitive = true;
    await nextTick();
    expect(pane.searching).toBe(true);
    expect(pane.result).toEqual(second);

    props.cwd = "/two";
    await nextTick();
    expect(pane.result).toBeNull();
  });

  it("cancels pending work on clear and only searches the latest directory", async () => {
    pane.query = "first";
    await nextTick();
    pane.clearQuery();
    await vi.advanceTimersByTimeAsync(220);
    expect(search).not.toHaveBeenCalled();
    pane.query = "second";
    await nextTick();
    props.cwd = "/two";
    await vi.advanceTimersByTimeAsync(220);
    expect(search).toHaveBeenCalledOnce();
    expect(search.mock.calls[0].slice(0, 2)).toEqual(["/two", "second"]);
  });
});
