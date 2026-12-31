import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { computed, createRenderer, nextTick, ssrContextKey, type Component } from "vue";
import { answerText, emptyTranscript } from "./transcript";
import type { AgentInfo, Bootstrap, ChatModelPref, ConfigOption, Conversation, HostEvent, LiveState, Meta, Push, Settings, SpaceDetail, SpaceResumeResult } from "./types";

const mocks = vi.hoisted(() => ({
  listener: null as unknown as (p: Push) => void,
  reconnect: null as unknown as () => void,
  unsubscribe: vi.fn(),
  api: {
    bootstrap: vi.fn(), agents: vi.fn(), open: vi.fn(), openSpace: vi.fn(), resumeSpaceStream: vi.fn(), sendSpace: vi.fn(),
    remoteStatus: vi.fn(), create: vi.fn(), createWorktree: vi.fn(), attachWorktree: vi.fn(), connect: vi.fn(), send: vi.fn(),
    setConfig: vi.fn(), setMode: vi.fn(), saveSettings: vi.fn(), probeModels: vi.fn(), refreshModels: vi.fn(),
    deleteSpaceSession: vi.fn(), archiveSpaceSession: vi.fn(),
    btwOpen: vi.fn(), btwClose: vi.fn(),
    steer: vi.fn(), interrupt: vi.fn(), cancel: vi.fn(),
  },
}));
vi.mock("./api", () => ({
  api: mocks.api, inApp: true,
  subscribe: (listener: (p: Push) => void, reconnect: () => void) => {
    mocks.listener = listener; mocks.reconnect = reconnect; return mocks.unsubscribe;
  },
}));
vi.mock("./remote/hosts", () => ({
  connectSavedHost: vi.fn(), disconnectRemote: vi.fn(), isRemoteActive: () => false,
  remoteState: { deepLinkHostId: "", deepLinkConvId: "", hosts: [] }, setLocalHostContext: vi.fn(),
}));
vi.mock("./workspaceEditor", () => ({
  editorDisplayMode: { value: "docked" }, workspaceEditor: {}, isDetachedEditorWindow: false,
  emitEditorFileSaved: vi.fn(), handleIncomingEditorOpen: vi.fn(), openEditorFile: vi.fn(),
  reloadActiveCleanTabLocal: vi.fn(), setEditorDisplayModeLocal: vi.fn(), syncEditorCwdLocal: vi.fn(),
  syncEditorDeleteLocal: vi.fn(), syncEditorRenameLocal: vi.fn(),
}));
vi.mock("./notify", () => ({
  initNotifications: vi.fn(), notifyNeedYou: vi.fn(), notifySpaceNeedYou: vi.fn(),
  notifySpaceRunDone: vi.fn(), notifyTurnDone: vi.fn(), sendTestNotification: vi.fn(),
}));
vi.mock("antdv-next", () => ({
  Button: {}, Dropdown: {}, Input: {}, Modal: {}, Switch: {}, Tag: {}, Tooltip: {}, Checkbox: {}, Popover: {}, Select: {},
  message: { error: vi.fn(), success: vi.fn(), warning: vi.fn(), info: vi.fn() },
}));
vi.mock("./components/Composer.vue", () => ({ default: {} }));
vi.mock("./components/FolderPicker.vue", () => ({ default: {} }));
vi.mock("./components/WindowControls.vue", () => ({ default: {} }));
vi.mock("./components/RemoteSettingsPane.vue", () => ({ default: {} }));
vi.mock("./components/ProviderIcon.vue", () => ({ default: {} }));
import { notifyNeedYou, notifyTurnDone } from "./notify";
import { message } from "antdv-next";
import { openSingletonTab, resetWorkspaceTabsForTest, workspaceTabs } from "./workspaceTabs";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}
const agent: AgentInfo = { id: "agent", name: "Agent", command: "agent", args: [], description: "", probe: "agent", available: true };
const settings = (): Settings => ({ theme: "system", sendKey: "enter", autoAllow: false, notifyNeedYou: true, notifyTurnDone: true, notifySound: false, notifyInApp: true, defaultAgent: "agent", recentDirs: [], agents: {}, customAgents: [] });
const meta = (id = "chat"): Meta => ({ id, agentId: "agent", agentName: "Agent", cwd: "/project", title: "Chat", createdAt: 0, updatedAt: 0, status: "idle" });
const live = (status: LiveState["status"] = "running"): LiveState => ({ status, configOptions: [], agentInfo: null, capabilities: { loadSession: false, image: false, audio: false, embeddedContext: false, fork: false }, modes: null, commands: [], resumed: false });
const user: HostEvent = { type: "user_message", id: "u1", blocks: [{ type: "text", text: "hi" }] };
const delta = (text: string): HostEvent => ({ type: "message_delta", text });
const end: HostEvent = { type: "turn_end", stopReason: "end_turn" };
const snapshot = (revision = 1, events: HostEvent[] = [user, delta("first")], epoch = "host"): Conversation => ({ meta: meta(), live: live(), events, epoch, revision });
function push(revision: number, events: HostEvent[], epoch = "host", conversationId = "chat") {
  mocks.listener({ kind: "events", conversationId, epoch, revision, events });
}
const resumeResult = (): SpaceResumeResult => ({ latestSeq: 0, items: [], shards: [], complete: true, nextAfterSeq: 0 });
function detail(id: string, sid = `${id}-session`): SpaceDetail {
  const session = { id: sid, name: sid, createdAt: 0, updatedAt: 0 };
  return { space: { id, name: id, memberBotIds: [], sessions: [session], activeSessionId: sid, createdAt: 0, updatedAt: 0, status: "idle" }, session, sessions: [session], members: [], storageState: "v2", latestSeq: 0, hasMore: false, nextBeforeSeq: 0 };
}
const option = (): ConfigOption => ({ id: "model", name: "Model", category: "model", type: "select", currentValue: "default", options: ["default", "local", "fixed", "explicit", "updated"].map((value) => ({ value, name: value })) });
const thoughtOption = (): ConfigOption => ({ id: "thought_level", name: "Thought", category: "thought_level", type: "select", currentValue: "low", options: ["low", "medium", "high"].map((value) => ({ value, name: value })) });
const pref = (value: string): ChatModelPref => ({ configId: "model", value });
const storage = new Map<string, string>();
let mod: typeof import("./store");
const unmounts: (() => void)[] = [];
// A headless Vue renderer runs real SFC setup/watchers without a browser or DOM dependency.
const renderer = createRenderer<object, object>({
  patchProp() {}, insert() {}, remove() {}, createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  setText() {}, setElementText() {}, parentNode: () => null, nextSibling: () => null,
});
function mountSetup<T>(component: Component, props: Record<string, unknown> = {}): T {
  const app = renderer.createApp({ ...component, render: () => null }, props);
  app.provide(ssrContextKey, {});
  const vm = app.mount({});
  unmounts.push(() => app.unmount());
  return (vm.$ as unknown as { setupState: T }).setupState;
}

beforeAll(async () => {
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  vi.stubGlobal("window", { innerWidth: 1200, matchMedia: () => ({ matches: false, addEventListener() {} }) });
  vi.stubGlobal("document", { documentElement: { dataset: {}, style: { setProperty() {} } } });
  mod = await import("./store");
});
beforeEach(async () => {
  vi.useFakeTimers();
  vi.resetAllMocks();
  storage.clear();
  mocks.api.bootstrap.mockResolvedValue({ settings: settings(), agents: [agent], conversations: [], spaces: [] } as unknown as Bootstrap);
  mocks.api.agents.mockResolvedValue([agent]);
  mocks.api.remoteStatus.mockResolvedValue({});
  mocks.api.open.mockResolvedValue(snapshot());
  mocks.api.openSpace.mockImplementation(async (id: string, sid?: string) => detail(id, sid || undefined));
  mocks.api.resumeSpaceStream.mockImplementation(async () => resumeResult());
  mocks.api.create.mockResolvedValue(meta());
  mocks.api.createWorktree.mockResolvedValue(meta());
  mocks.api.attachWorktree.mockResolvedValue(meta());
  mocks.api.connect.mockResolvedValue({ ...live("ready"), configOptions: [option()] });
  mocks.api.saveSettings.mockImplementation(async (s: Settings) => JSON.parse(JSON.stringify(s)));
  mocks.api.probeModels.mockResolvedValue([option()]);
  mocks.api.refreshModels.mockResolvedValue([option()]);
  mod.store.cachedModels = {};
  mod.store.cachedThoughts = {};
  mod.store.probeErrors = {};
  mod.store.probingModels = {};
  await mod.switchToRemoteHost(null);
  await Promise.resolve();
  mod.store.cachedModels = {};
  mod.store.cachedThoughts = {};
  mod.store.probeErrors = {};
  mod.store.probingModels = {};
  mod.store.metas.chat = meta();
  mocks.api.probeModels.mockClear();
});
afterEach(() => {
  for (const unmount of unmounts.splice(0)) unmount();
  mod.dispose();
  vi.useRealTimers();
});

describe("Open/push reconciliation", () => {
  it("buffers the first load and preserves independently pushed live and meta", async () => {
    const open = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(open.promise);
    const pending = mod.select("chat");
    await nextTick();
    push(2, [delta("second"), end]);
    mocks.listener({ kind: "live", conversationId: "chat", live: live("ready") });
    mocks.listener({ kind: "meta", conversationId: "chat", meta: { ...meta(), title: "New title" } });
    open.resolve(snapshot());
    await pending;
    const turn = mod.store.transcripts.chat.turns[0];
    expect(answerText(turn)).toBe("firstsecond");
    expect(turn.end?.stopReason).toBe("end_turn");
    expect(mod.store.lives.chat.status).toBe("ready");
    expect(mod.store.metas.chat.title).toBe("New title");
    expect(notifyTurnDone).toHaveBeenCalledTimes(1);
  });

  it("discards buffered batches already covered by the snapshot watermark", async () => {
    const open = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(open.promise);
    const pending = mod.select("chat");
    push(2, [delta("same"), delta("same")]);
    push(3, [end]);
    push(3, [end]);
    // Snapshot compaction changes event count but not the append watermark.
    open.resolve(snapshot(3, [user, delta("samesame"), end]));
    await pending;
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("samesame");
    push(2, [delta("same"), delta("same")]);
    push(3, [end]);
    expect(notifyTurnDone).toHaveBeenCalledTimes(1);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("samesame");
  });

  it("orders and deduplicates batches during load and in steady state without text dedup", async () => {
    const open = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(open.promise);
    const pending = mod.select("chat");
    push(3, [delta("third")]);
    push(2, [delta("second")]);
    push(2, [delta("second")]);
    open.resolve(snapshot());
    await pending;
    push(5, [delta("repeat")]);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("firstsecondthird");
    push(4, [delta("repeat")]);
    push(5, [delta("repeat")]);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("firstsecondthirdrepeatrepeat");
    await vi.advanceTimersByTimeAsync(500);
    expect(mocks.api.open).toHaveBeenCalledTimes(1);
  });

  it("never skips a persistent gap; retries Open until an authoritative snapshot fills it", async () => {
    await mod.select("chat");
    push(3, [delta("third"), end]);
    mocks.api.open.mockResolvedValueOnce(snapshot());
    await vi.advanceTimersByTimeAsync(500);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("first");
    mocks.api.open.mockResolvedValueOnce(snapshot(2, [user, delta("firstsecond")]));
    await vi.advanceTimersByTimeAsync(500);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("firstsecondthird");
    expect(notifyTurnDone).toHaveBeenCalledTimes(1);
    expect(mocks.api.open).toHaveBeenCalledTimes(3);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("keeps recent live/meta during resync as well as initial Open", async () => {
    await mod.select("chat");
    push(3, [delta("third")]);
    const open = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(open.promise);
    await vi.advanceTimersByTimeAsync(500);
    mocks.listener({ kind: "live", conversationId: "chat", live: live("ready") });
    open.resolve({ ...snapshot(2, [user, delta("firstsecond")]), meta: { ...meta(), title: "Snapshot title" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(mod.store.lives.chat.status).toBe("ready");
    expect(mod.store.metas.chat.title).toBe("Snapshot title");
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("firstsecondthird");
  });

  it("resets revision on epoch changes and rejects delayed old-epoch frames", async () => {
    mocks.api.open.mockResolvedValueOnce(snapshot(100));
    await mod.select("chat");
    push(1, [user, delta("restart")], "restarted");
    mocks.api.open.mockResolvedValueOnce(snapshot(1, [user, delta("restart")], "restarted"));
    await vi.advanceTimersByTimeAsync(500);
    push(101, [delta("old")], "host");
    push(2, [delta("new")], "restarted");
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("restartnew");
  });

  it("does not let an old snapshot revert an epoch observed while Open was pending", async () => {
    const open = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(open.promise);
    const pending = mod.select("chat");
    await nextTick();
    push(1, [user, delta("restart")], "new");
    open.resolve(snapshot(99));
    await pending;
    mocks.api.open.mockResolvedValueOnce(snapshot(1, [user, delta("restart")], "new"));
    await vi.advanceTimersByTimeAsync(500);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("restart");
  });

  it("recovers via Open when a previously unseen old epoch arrives after a new snapshot", async () => {
    mocks.api.open.mockResolvedValueOnce(snapshot(1, [user, delta("new")], "new"));
    await mod.select("chat");
    push(100, [delta("old")], "previous");
    mocks.api.open.mockResolvedValueOnce(snapshot(1, [user, delta("new")], "new"));
    await vi.advanceTimersByTimeAsync(500);
    push(2, [delta(" accepted")], "new");
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("new accepted");
  });

  it("recovers from a failed gap resync without replaying notification effects", async () => {
    await mod.select("chat");
    push(3, [delta("third"), end]);
    mocks.api.open.mockRejectedValueOnce(new Error("offline"));
    await vi.advanceTimersByTimeAsync(500);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("first");
    mocks.api.open.mockResolvedValueOnce(snapshot(3, [user, delta("firstsecondthird"), end]));
    await vi.advanceTimersByTimeAsync(500);
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("firstsecondthird");
    expect(notifyTurnDone).toHaveBeenCalledTimes(1);
  });

  it("invalidates old Bootstrap responses and keeps newer settings pushes during reconnect", async () => {
    const old = deferred<Bootstrap>();
    mocks.api.bootstrap.mockReturnValueOnce(old.promise);
    const switching = mod.switchToRemoteHost(null);
    await nextTick();
    await mod.switchToRemoteHost(null);
    old.resolve({ settings: { ...settings(), chatModels: { agent: pref("fixed") } }, agents: [], conversations: [meta("old")] } as unknown as Bootstrap);
    await switching;
    expect(mod.store.metas.old).toBeUndefined();
    expect(mod.store.settings?.chatModels).toBeUndefined();
    const fresh = deferred<Bootstrap>();
    mocks.api.bootstrap.mockReturnValueOnce(fresh.promise);
    mocks.reconnect();
    mocks.listener({ kind: "settings", settings: { ...settings(), chatModels: { agent: pref("updated") } } });
    fresh.resolve({ settings: settings(), agents: [agent], conversations: [] } as unknown as Bootstrap);
    await vi.advanceTimersByTimeAsync(0);
    expect(mod.store.settings?.chatModels?.agent.value).toBe("updated");
  });

  it("isolates old loads, subscriptions and finally blocks across hosts with the same IDs", async () => {
    const old = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(old.promise);
    const first = mod.select("chat");
    await nextTick();
    const oldListener = mocks.listener;
    const oldReconnect = mocks.reconnect;
    await mod.switchToRemoteHost(null);
    const fresh = deferred<Conversation>();
    mocks.api.open.mockReturnValueOnce(fresh.promise);
    mod.store.metas.chat = meta();
    const second = mod.select("chat");
    await nextTick();
    oldListener({ kind: "meta", conversationId: "chat", meta: { ...meta(), title: "Old host" } });
    oldReconnect();
    old.resolve(snapshot());
    await first;
    expect(mod.store.loading.chat).toBe(true);
    expect(mod.store.transcripts.chat).toBeUndefined();
    expect(mod.store.metas.chat.title).toBe("Chat");
    fresh.resolve(snapshot(1, [user, delta("new host")], "new"));
    await second;
    expect(answerText(mod.store.transcripts.chat.turns[0])).toBe("new host");
    expect(mod.store.loading.chat).toBe(false);
  });
});

describe("Space load selection and lifetime", () => {
  it("does not commit the cached selection after an old resume completes", async () => {
    const resume = deferred<SpaceResumeResult>();
    const entered = deferred<void>();
    mocks.api.resumeSpaceStream.mockImplementation(async (id: string) => {
      if (id === "A") { entered.resolve(); return resume.promise; }
      return resumeResult();
    });
    const pending = mod.selectSpaceSession("A", "A-session");
    await entered.promise;
    await mod.selectSpaceSession("B", "B-session");
    resume.resolve(resumeResult());
    await pending;
    expect(mod.store.activeSpaceId).toBe("B");
    expect(mod.store.activeSpaceSessionId).toBe("B-session");
    expect(mod.activeSpaceSession.value?.id).toBe("B-session");
    await mod.sendSpace("B", mod.store.activeSpaceSessionId!, [{ type: "text", text: "test" }]);
    expect(mocks.api.sendSpace).toHaveBeenLastCalledWith("B", "B-session", [{ type: "text", text: "test" }], expect.any(String));
  });

  it("switches activeWorkspaceCwd and activeSpaceSessionDir per session when unbound, and prefers sp.cwd when bound", async () => {
    mod.store.navMode = "space";
    mod.store.spaces.A = {
      ...mod.store.spaces.A,
      dir: "/spaces/A",
      cwd: "",
      workspaceDir: "/spaces/A/sessions/s1/workspace",
      activeSessionId: "s1",
      sessions: [
        { id: "s1", name: "会话 1", createdAt: 1, updatedAt: 1, dir: "/spaces/A/sessions/s1", workspaceDir: "/spaces/A/sessions/s1/workspace" },
        { id: "s2", name: "会话 2", createdAt: 2, updatedAt: 2, dir: "/spaces/A/sessions/s2", workspaceDir: "/spaces/A/sessions/s2/workspace" },
      ],
    };
    mod.store.activeSpaceId = "A";
    mod.store.activeSpaceSessionId = "s1";
    expect(mod.activeWorkspaceCwd.value).toBe("/spaces/A/sessions/s1/workspace");
    expect(mod.activeSpaceSessionDir.value).toBe("/spaces/A/sessions/s1");

    mod.store.activeSpaceSessionId = "s2";
    expect(mod.activeWorkspaceCwd.value).toBe("/spaces/A/sessions/s2/workspace");
    expect(mod.activeSpaceSessionDir.value).toBe("/spaces/A/sessions/s2");

    mod.store.spaces.A = { ...mod.store.spaces.A, cwd: "/projects/repo" };
    expect(mod.activeWorkspaceCwd.value).toBe("/projects/repo");
    expect(mod.activeSpaceSessionDir.value).toBe("/spaces/A/sessions/s2");
  });

  it("resolves space link candidates for legacy space workspace and bound-space session workspace while keeping scope roots aligned", () => {
    // 1. Unbound upgraded space: relative link checks session workspace, session dir, meta dir, then legacy <spaceDir>/workspace under meta root.
    const unbound = mod.resolveSpaceLinkCandidates("outputs/plan-v1.md#L12", {
      cwd: "/spaces/A/sessions/s1/workspace",
      sessionDir: "/spaces/A/sessions/s1",
      spaceDir: "/spaces/A",
    });
    expect(unbound).toEqual([
      { scope: "workspace", root: "/spaces/A/sessions/s1/workspace", rel: "outputs/plan-v1.md", target: "outputs/plan-v1.md#L12" },
      { scope: "session", root: "/spaces/A/sessions/s1", rel: "outputs/plan-v1.md", target: "outputs/plan-v1.md#L12" },
      { scope: "meta", root: "/spaces/A", rel: "outputs/plan-v1.md", target: "outputs/plan-v1.md#L12" },
      { scope: "meta", root: "/spaces/A", rel: "workspace/outputs/plan-v1.md", target: "workspace/outputs/plan-v1.md#L12" },
    ]);

    // 2. Bound external project space: relative link checks bound cwd, then <sessionDir>/workspace under session root before session dir & meta.
    const bound = mod.resolveSpaceLinkCandidates("draft.md", {
      cwd: "/projects/repo",
      sessionDir: "/spaces/A/sessions/s1",
      spaceDir: "/spaces/A",
    });
    expect(bound).toEqual([
      { scope: "workspace", root: "/projects/repo", rel: "draft.md", target: "draft.md" },
      { scope: "session", root: "/spaces/A/sessions/s1", rel: "workspace/draft.md", target: "workspace/draft.md" },
      { scope: "session", root: "/spaces/A/sessions/s1", rel: "draft.md", target: "draft.md" },
      { scope: "meta", root: "/spaces/A", rel: "draft.md", target: "draft.md" },
      { scope: "meta", root: "/spaces/A", rel: "workspace/draft.md", target: "workspace/draft.md" },
    ]);

    // 3. Absolute path inside legacy <spaceDir>/workspace resolves directly under meta root without double-prefixing.
    const absLegacy = mod.resolveSpaceLinkCandidates("/spaces/A/workspace/outputs/plan-v1.md", {
      cwd: "/spaces/A/sessions/s1/workspace",
      sessionDir: "/spaces/A/sessions/s1",
      spaceDir: "/spaces/A",
    });
    expect(absLegacy).toEqual([
      { scope: "meta", root: "/spaces/A", rel: "workspace/outputs/plan-v1.md", target: "/spaces/A/workspace/outputs/plan-v1.md" },
    ]);

    // 4. Absolute path inside <sessionDir>/workspace for a bound space matches session root before meta root.
    const absSessionWs = mod.resolveSpaceLinkCandidates("/spaces/A/sessions/s1/workspace/draft.md", {
      cwd: "/projects/repo",
      sessionDir: "/spaces/A/sessions/s1",
      spaceDir: "/spaces/A",
    });
    expect(absSessionWs[0]).toEqual({
      scope: "session",
      root: "/spaces/A/sessions/s1",
      rel: "workspace/draft.md",
      target: "/spaces/A/sessions/s1/workspace/draft.md",
    });

    // 5. External URLs and parent traversal return no candidates.
    expect(
      mod.resolveSpaceLinkCandidates("https://example.com/plan.md", {
        cwd: "/spaces/A/sessions/s1/workspace",
        sessionDir: "/spaces/A/sessions/s1",
        spaceDir: "/spaces/A",
      }),
    ).toEqual([]);
    expect(
      mod.resolveSpaceLinkCandidates("../secret.md", {
        cwd: "/spaces/A/sessions/s1/workspace",
        sessionDir: "/spaces/A/sessions/s1",
        spaceDir: "/spaces/A",
      }),
    ).toEqual([]);
  });

  it("rechecks selection after a warm resume, including switches within the same space", async () => {
    await mod.selectSpaceSession("A", "old");
    mod.store.spaceTranscriptSessions.old.state.latestSeq = 1;
    const resume = deferred<void>();
    const entered = deferred<void>();
    vi.spyOn(mod.store.spaceTranscriptSessions.old, "resume").mockImplementationOnce(() => { entered.resolve(); return resume.promise; });
    const first = mod.selectSpaceSession("A", "old");
    await entered.promise;
    const open = deferred<SpaceDetail>();
    const newRequest = deferred<void>();
    mocks.api.openSpace.mockImplementationOnce(() => { newRequest.resolve(); return open.promise; });
    const second = mod.selectSpaceSession("A", "new");
    resume.resolve();
    await first;
    await newRequest.promise;
    expect(mod.store.activeSpaceSessionId).toBe("new");
    expect(mod.store.spaceLoading.A).toBe(true);
    open.resolve(detail("A", "new"));
    await second;
    expect(mod.store.activeSpaceSessionId).toBe("new");
  });

  it("captures selection for implicit loads triggered by session removal", async () => {
    await mod.selectSpaceSession("A", "old");
    mod.store.spaces.A.activeSessionId = "replacement";
    mod.store.spaces.A.sessions?.push(detail("A", "replacement").session);
    const open = deferred<SpaceDetail>();
    const entered = deferred<void>();
    mocks.api.openSpace.mockImplementation(async (id: string, sid: string) => {
      if (sid === "replacement") { entered.resolve(); return open.promise; }
      return detail(id, sid);
    });
    mocks.listener({ kind: "space_session_removed", spaceId: "A", sessionId: "old" });
    await entered.promise;
    await mod.selectSpaceSession("B", "B-session");
    open.resolve(detail("A", "replacement"));
    await vi.advanceTimersByTimeAsync(0);
    expect(mod.store.activeSpaceId).toBe("B");
    expect(mod.store.activeSpaceSessionId).toBe("B-session");
  });

  it("disposes old sessions and separates same-space load chains on host switch", async () => {
    const resume = deferred<SpaceResumeResult>();
    const entered = deferred<void>();
    mocks.api.resumeSpaceStream.mockImplementationOnce(() => { entered.resolve(); return resume.promise; });
    const old = mod.selectSpaceSession("A", "A-session");
    await entered.promise;
    const session = mod.store.spaceTranscriptSessions["A-session"];
    const dispose = vi.spyOn(session, "dispose");
    await mod.switchToRemoteHost(null);
    expect(dispose).toHaveBeenCalledOnce();
    const open = deferred<SpaceDetail>();
    mocks.api.openSpace.mockReturnValueOnce(open.promise);
    const fresh = mod.selectSpaceSession("A", "new-session");
    await nextTick();
    resume.resolve(resumeResult());
    await old;
    expect(mod.store.spaceLoading.A).toBe(true);
    expect(mod.store.spaceTranscripts["A-session"]).toBeUndefined();
    open.resolve(detail("A", "new-session"));
    await fresh;
    expect(mod.store.activeSpaceSessionId).toBe("new-session");
    expect(mod.store.spaceLoading.A).toBe(false);
  });

  it("invalidates delayed Open and push callbacks on dispose", async () => {
    const open = deferred<SpaceDetail>();
    mocks.api.openSpace.mockReturnValueOnce(open.promise);
    const pending = mod.selectSpaceSession("A", "A-session");
    await nextTick();
    const oldListener = mocks.listener;
    mod.dispose();
    oldListener({ kind: "space_meta", spaceId: "A", space: detail("A").space });
    open.resolve(detail("A"));
    await pending;
    expect(mod.store.spaceTranscriptSessions).toEqual({});
    expect(mod.store.spaceTranscripts).toEqual({});
    expect(mod.store.spaces.A).toBeUndefined();
  });
});

describe("Space session replacement", () => {
  async function openCurrent() {
    const current = detail("A", "current");
    const history = { ...detail("A", "history").session, archived: true };
    current.space.sessions = current.sessions = [current.session, history];
    mocks.api.openSpace.mockResolvedValueOnce(current);
    await mod.selectSpaceSession("A", "current");
    mocks.api.openSpace.mockClear();
    return history;
  }

  const operations = ["delete", "archive"] as const;
  function mutate(operation: typeof operations[number]) {
    return operation === "delete"
      ? mod.deleteSpaceSession("A", "current")
      : mod.archiveSpaceSession("A", "current", true);
  }

  it.each(operations.flatMap((operation) => [
    { operation, pushFirst: false }, { operation, pushFirst: true },
  ]))("selects the fresh session after $operation, pushFirst=$pushFirst", async ({ operation, pushFirst }) => {
    const history = await openCurrent();
    const replacement = detail("A", "fresh");
    replacement.space.sessions = replacement.sessions = [history, replacement.session];
    if (operation === "archive") replacement.sessions.push({ ...detail("A", "current").session, archived: true });
    mocks.api.openSpace.mockResolvedValue(replacement);
    const response = deferred<void>();
    const api = operation === "delete" ? mocks.api.deleteSpaceSession : mocks.api.archiveSpaceSession;
    api.mockReturnValueOnce(response.promise);
    const pending = mutate(operation);
    const pushReplacement = () => {
      mocks.listener({ kind: "space_meta", spaceId: "A", space: replacement.space });
      if (operation === "delete") mocks.listener({ kind: "space_session_removed", spaceId: "A", sessionId: "current" });
    };
    if (pushFirst) {
      pushReplacement();
      await vi.advanceTimersByTimeAsync(0);
    }
    response.resolve();
    await pending;
    if (!pushFirst) {
      pushReplacement();
      await vi.advanceTimersByTimeAsync(0);
    }
    expect(mocks.api.openSpace).toHaveBeenCalledWith("A", pushFirst ? "fresh" : "");
    expect(mocks.api.openSpace.mock.calls.every(([, sid]) => sid !== "history" && sid !== "current")).toBe(true);
    expect(mod.store.activeSpaceSessionId).toBe("fresh");
    expect(mod.store.spaces.A.sessions?.find((s) => s.id === "history")?.archived).toBe(true);
    if (operation === "delete") expect(mod.store.spaceTranscriptSessions.current).toBeUndefined();
  });

  it("resolves a removal push without replacement metadata through the backend", async () => {
    const history = await openCurrent();
    const replacement = detail("A", "fresh");
    replacement.space.sessions = replacement.sessions = [history, replacement.session];
    mocks.api.openSpace.mockResolvedValue(replacement);
    mocks.listener({ kind: "space_session_removed", spaceId: "A", sessionId: "current" });
    await vi.advanceTimersByTimeAsync(0);
    expect(mocks.api.openSpace).toHaveBeenCalledWith("A", "");
    expect(mod.store.activeSpaceSessionId).toBe("fresh");
  });

  it.each(operations)("does not steal a newer selection while %s replacement loads", async (operation) => {
    await openCurrent();
    const open = deferred<SpaceDetail>();
    const entered = deferred<void>();
    mocks.api.openSpace.mockImplementation(async (id: string, sid: string) => {
      if (id === "A") { entered.resolve(); return open.promise; }
      return detail(id, sid);
    });
    const pending = mutate(operation);
    await entered.promise;
    await mod.selectSpaceSession("B", "B-session");
    open.resolve(detail("A", "fresh"));
    await pending;
    expect(mod.store.activeSpaceId).toBe("B");
    expect(mod.store.activeSpaceSessionId).toBe("B-session");
  });

  it.each(operations)("ignores a delayed %s response after switching hosts", async (operation) => {
    await openCurrent();
    const response = deferred<void>();
    const api = operation === "delete" ? mocks.api.deleteSpaceSession : mocks.api.archiveSpaceSession;
    api.mockReturnValueOnce(response.promise);
    const pending = mutate(operation);
    await mod.switchToRemoteHost(null);
    await openCurrent();
    const current = mod.store.spaceTranscriptSessions.current;
    response.resolve();
    await pending;
    expect(mocks.api.openSpace).not.toHaveBeenCalled();
    expect(mod.store.spaceTranscriptSessions.current).toBe(current);
    expect(mod.store.spaces.A.sessions?.find((s) => s.id === "current")?.archived).toBeFalsy();
    expect(mod.store.activeSpaceSessionId).toBe("current");
  });

  it.each(operations)("does not navigate after %s if another session was selected", async (operation) => {
    await openCurrent();
    const response = deferred<void>();
    const api = operation === "delete" ? mocks.api.deleteSpaceSession : mocks.api.archiveSpaceSession;
    api.mockReturnValueOnce(response.promise);
    const pending = mutate(operation);
    await mod.selectSpaceSession("B", "B-session");
    mocks.api.openSpace.mockClear();
    response.resolve();
    await pending;
    expect(mocks.api.openSpace).not.toHaveBeenCalled();
    expect(mod.store.activeSpaceId).toBe("B");
    expect(mod.store.activeSpaceSessionId).toBe("B-session");
  });
});

describe("new Chat model defaults", () => {
  it("saves fixed defaults, prioritizes explicit > fixed > local > agent, and clears to local", async () => {
    mod.store.cachedModels.agent = option();
    expect(mod.resolveChatModel("agent")).toEqual(pref("default"));
    mod.setChatPreferredModel("agent", "model", "local");
    expect(mod.resolveChatModel("agent")).toEqual(pref("local"));
    await mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    expect(mocks.api.saveSettings).toHaveBeenCalledWith(expect.objectContaining({ chatModels: { agent: pref("fixed") } }));
    expect(mod.resolveChatModel("agent")).toEqual(pref("fixed"));
    expect(mod.resolveChatModel("agent", pref("explicit"))).toEqual(pref("explicit"));
    mod.setChatPreferredModel("agent", "model", "explicit");
    expect(mod.store.settings?.chatModels?.agent).toEqual(pref("fixed"));
    await mod.saveSettings({ chatModels: {} });
    expect(mod.resolveChatModel("agent")).toEqual(pref("explicit"));
  });

  it("reacts to settings pushes without overriding an explicit selection", () => {
    mod.store.cachedModels.agent = option();
    const untouched = computed(() => mod.resolveChatModel("agent"));
    const explicit = computed(() => mod.resolveChatModel("agent", pref("explicit")));
    mocks.listener({ kind: "settings", settings: { ...settings(), chatModels: { agent: pref("updated") } } });
    expect(untouched.value).toEqual(pref("updated"));
    expect(explicit.value).toEqual(pref("explicit"));
  });

  it("runs NewChat watchers so settings updates apply until an explicit pick", async () => {
    mod.store.cachedModels.agent = option();
    const { default: NewChat } = await import("./components/NewChat.vue");
    const vm = mountSetup<{ selected: string; chosenModel: ChatModelPref; onPickModel: (id: string, value: string) => void }>(NewChat);
    await nextTick();
    expect(vm.chosenModel.value).toBe("default");
    await mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    expect(vm.chosenModel.value).toBe("fixed");
    vm.onPickModel("model", "explicit");
    await mod.saveSettings({ chatModels: { agent: pref("updated") } });
    expect(vm.chosenModel.value).toBe("explicit");
    expect(mod.store.settings?.chatModels?.agent.value).toBe("updated");
    vm.selected = "other";
    vm.selected = "agent";
    vm.onPickModel("model", "local");
    await nextTick();
    expect(vm.chosenModel.value).toBe("local");
  });

  it("keeps thinking effort preferences and NewChat picks isolated per agent", async () => {
    mod.setChatPreferredEffort("agent", "high");
    mod.setChatPreferredEffort("other", "low");
    expect(mod.getChatPreferredEffort("agent")).toBe("high");
    expect(mod.getChatPreferredEffort("other")).toBe("low");
    expect(mod.getChatPreferredEffort("missing")).toBe("");

    const { default: NewChat } = await import("./components/NewChat.vue");
    const vm = mountSetup<{
      selected: string;
      chosenThought: { configId: string; value: string } | null;
      onPickThought: (id: string, value: string) => void;
    }>(NewChat);
    await nextTick();
    vm.onPickThought("thought_level", "high");
    expect(vm.chosenThought?.value).toBe("high");
    vm.selected = "other";
    expect(vm.chosenThought).toBeNull();
  });

  it("applies NewChat effort defaults only from the selected agent", async () => {
    mocks.api.connect.mockResolvedValueOnce({ ...live("ready"), configOptions: [option(), thoughtOption()] });
    mod.setChatPreferredEffort("other", "low");
    await mod.start("agent", "/project", [{ type: "text", text: "hello" }]);
    expect(mocks.api.setConfig).not.toHaveBeenCalledWith("chat", "thought_level", expect.anything());

    mocks.api.connect.mockResolvedValueOnce({ ...live("ready"), configOptions: [option(), thoughtOption()] });
    mocks.api.create.mockResolvedValueOnce(meta("chat2"));
    mod.setChatPreferredEffort("agent", "high");
    await mod.start("agent", "/project", [{ type: "text", text: "hello" }]);
    expect(mocks.api.setConfig).toHaveBeenCalledWith("chat2", "thought_level", "high");
  });

  it("reports missing or unavailable models and refresh failures", async () => {
    mod.store.cachedModels.agent = option();
    expect(mod.chatModelWarning("agent", pref("missing"))).toContain("已不在");
    expect(mod.chatModelWarning("agent", { configId: "removed", value: "fixed" })).toContain("已不在");
    mocks.api.refreshModels.mockResolvedValueOnce([]);
    await expect(mod.refreshModels("agent")).rejects.toThrow("未返回");
    expect(mod.store.cachedModels.agent).toBeUndefined();
    expect(mod.store.probeErrors.agent).toContain("未返回");
  });

  it("prewarms the default agent on boot only when its models are not cached", async () => {
    mod.store.cachedModels = {};
    mocks.api.probeModels.mockClear();
    await mod.switchToRemoteHost(null);
    expect(mocks.api.probeModels).toHaveBeenCalledWith("agent", expect.any(String));
    await Promise.resolve();
    expect(mod.store.cachedModels.agent).toBeDefined();

    mod.store.cachedModels.agent = option();
    mocks.api.probeModels.mockClear();
    await mod.switchToRemoteHost(null);
    expect(mocks.api.probeModels).not.toHaveBeenCalled();
  });

  it("prefetches other provider models with bounded background work after opening the picker", async () => {
    const other: AgentInfo = { ...agent, id: "other", name: "Other", command: "other", probe: "other" };
    mod.store.agents = [agent, other];
    mod.store.cachedModels = {};
    const { default: ProviderPicker } = await import("./components/ProviderPicker.vue");
    const vm = mountSetup<{ onOpenChange: (open: boolean) => void }>(ProviderPicker, {
      modelValue: "agent",
      modelOption: option(),
    });
    vm.onOpenChange(true);
    expect(mocks.api.probeModels).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(160);
    expect(mocks.api.probeModels).toHaveBeenCalledWith("other", "");
  });

  it("keeps locked picker probing opt-in and reports unavailable selected models and refresh failures", async () => {
    const { default: ProviderPicker } = await import("./components/ProviderPicker.vue");
    const vm = mountSetup<{ currentModelLabel: string; emptyText: string; onOpenChange: (open: boolean) => void; refreshCurrent: () => Promise<void> }>(ProviderPicker, {
      modelValue: "agent", selectedModelValue: "missing", locked: true,
    });
    vm.onOpenChange(true);
    expect(mocks.api.probeModels).not.toHaveBeenCalled();
    expect(vm.currentModelLabel).toBe("missing（待验证）");
    mod.store.cachedModels.agent = option();
    expect(vm.currentModelLabel).toBe("missing（不可用）");
    mocks.api.refreshModels.mockResolvedValueOnce([]);
    await vm.refreshCurrent();
    expect(message.success).not.toHaveBeenCalled();
    expect(message.error).toHaveBeenCalledWith(expect.stringContaining("未返回"));
    expect(vm.emptyText).toContain("模型列表不可用");
  });

  it.each(["create", "createWorktree", "attachWorktree"] as const)("applies fixed defaults on %s without changing host defaults for a temporary override", async (method) => {
    await mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    const worktree = method === "create" ? null : { enabled: true, existingPath: method === "attachWorktree" ? "/worktree" : undefined };
    await mod.start("agent", "/project", [{ type: "text", text: "hello" }], pref("explicit"), worktree);
    expect(mocks.api[method]).toHaveBeenCalled();
    expect(mocks.api.setConfig).toHaveBeenCalledWith("chat", "model", "explicit");
    expect(mocks.api.send).toHaveBeenCalledTimes(1);
    expect(mod.store.settings?.chatModels?.agent).toEqual(pref("fixed"));
  });

  it.each(["create", "createWorktree", "attachWorktree"] as const)("uses the saved fixed model without an explicit pick on %s", async (method) => {
    await mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    mod.setChatPreferredModel("agent", "model", "local");
    const worktree = method === "create" ? null : { enabled: true, existingPath: method === "attachWorktree" ? "/worktree" : undefined };
    await mod.start("agent", "/project", [{ type: "text", text: "hello" }], null, worktree);
    expect(mocks.api[method]).toHaveBeenCalled();
    expect(mocks.api.setConfig).toHaveBeenCalledWith("chat", "model", "fixed");
    expect(mocks.api.send).toHaveBeenCalledOnce();
  });

  it("does not retrofit settings defaults onto existing conversations", async () => {
    await mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    mocks.api.open.mockResolvedValueOnce({ ...snapshot(), meta: { ...meta(), modelConfigId: "model", modelValue: "local" } });
    await mod.select("chat");
    expect(mod.store.metas.chat.modelValue).toBe("local");
    expect(mocks.api.setConfig).not.toHaveBeenCalled();
    expect(mocks.api.connect).not.toHaveBeenCalled();
  });

  it.each(["explicit", "fixed"])("never sends after a %s model apply error", async (source) => {
    if (source === "fixed") await mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    mocks.api.setConfig.mockRejectedValueOnce(new Error("model rejected"));
    await expect(mod.start("agent", "/project", [{ type: "text", text: "hello" }], source === "explicit" ? pref("explicit") : null)).rejects.toThrow("消息未发送");
    expect(mocks.api.send).not.toHaveBeenCalled();
    expect(mod.store.lives.chat.error).toContain("model rejected");
    expect(mod.store.drafts.chat).toBe("hello");
    expect(mod.isStarting("chat")).toBe(false);
  });

  it("blocks missing configured models and pre-connect failure rather than falling through to Send", async () => {
    await mod.saveSettings({ chatModels: { agent: pref("missing") } });
    await expect(mod.start("agent", "/project", [{ type: "text", text: "hello" }])).rejects.toThrow("不在 Agent");
    expect(mocks.api.setConfig).not.toHaveBeenCalled();
    expect(mocks.api.send).not.toHaveBeenCalled();
    mocks.api.connect.mockRejectedValueOnce(new Error("connection failed"));
    await expect(mod.start("agent", "/project", [{ type: "text", text: "hello" }])).rejects.toThrow("connection failed");
    expect(mocks.api.send).not.toHaveBeenCalled();
  });

  it("keeps the chosen model visible during connect and setConfig and resolves category model id fallback", async () => {
    const connect = deferred<LiveState>();
    const setCfg = deferred<void>();
    mocks.api.connect.mockReturnValueOnce(connect.promise);
    mocks.api.setConfig.mockReturnValueOnce(setCfg.promise);

    const starting = mod.start("agent", "/project", [{ type: "text", text: "hello" }], pref("explicit"));
    await vi.waitFor(() => expect(mod.store.activeId).toBe("chat"));

    // While connecting, ChatView must still see the chosen model instead of snapping back to agent default.
    expect(mod.store.startingModels.chat).toBe("explicit");
    expect(mod.store.lives.chat.status).toBe("connecting");

    // Agent returns a model option with a concrete id different from "model" and default currentValue.
    connect.resolve({
      ...live("ready"),
      configOptions: [{ ...option(), id: "session_model", category: "model", currentValue: "default" }],
    });
    await vi.waitFor(() => expect(mocks.api.setConfig).toHaveBeenCalledWith("chat", "session_model", "explicit"));

    // While setConfig is still in flight, startingModels keeps the chosen model pinned.
    expect(mod.store.startingModels.chat).toBe("explicit");

    setCfg.resolve();
    await starting;

    expect(mod.store.startingModels.chat).toBeUndefined();
    expect(mod.store.lives.chat.configOptions?.[0]?.currentValue).toBe("explicit");
    expect(mod.store.metas.chat.modelValue).toBe("explicit");
    expect(mod.store.metas.chat.modelConfigId).toBe("session_model");
  });

  it.each(["success", "rejection"])("keeps the current draft on resend %s", async (outcome) => {
    const attachment = { type: "resource_link", uri: "file:///draft.txt", name: "draft.txt" } as const;
    mod.store.drafts.chat = "unfinished";
    mod.store.draftAttachments.chat = [attachment];
    if (outcome === "rejection") mocks.api.send.mockRejectedValueOnce(new Error("busy"));

    const resend = mod.send("chat", [{ type: "text", text: "previous" }]);
    if (outcome === "rejection") await expect(resend).rejects.toThrow("busy");
    else await resend;

    expect(mocks.api.send).toHaveBeenCalledExactlyOnceWith("chat", [{ type: "text", text: "previous" }], expect.any(String));
    expect(mod.store.drafts.chat).toBe("unfinished");
    expect(mod.store.draftAttachments.chat).toEqual([attachment]);
  });

  it("waits for an in-flight setConfig before sending in an existing conversation", async () => {
    const order: string[] = [];
    const setCfg = deferred<void>();
    mocks.api.setConfig.mockImplementationOnce(async () => {
      order.push("setConfig:start");
      await setCfg.promise;
      order.push("setConfig:end");
    });
    mocks.api.send.mockImplementationOnce(async () => {
      order.push("send");
    });

    mod.store.metas.chat = meta();
    mod.store.lives.chat = { ...live("ready"), configOptions: [option()] };

    const switching = mod.setConfig("chat", "model", "explicit");
    const sending = mod.send("chat", [{ type: "text", text: "hi" }]);

    await vi.waitFor(() => expect(order).toEqual(["setConfig:start"]));
    expect(mocks.api.send).not.toHaveBeenCalled();

    setCfg.resolve();
    await Promise.all([switching, sending]);
    expect(order).toEqual(["setConfig:start", "setConfig:end", "send"]);
    expect(mod.store.lives.chat.configOptions?.[0]?.currentValue).toBe("explicit");
  });

  it("does not accept old probe results or let their finally clear a new probe", async () => {
    const old = deferred<ConfigOption[]>();
    mocks.api.probeModels.mockReturnValueOnce(old.promise);
    const first = mod.probeModels("agent");
    await mod.switchToRemoteHost(null);
    mod.store.cachedModels = {};
    const fresh = deferred<ConfigOption[]>();
    mocks.api.probeModels.mockReturnValueOnce(fresh.promise);
    const second = mod.probeModels("agent");
    old.resolve([option()]);
    await first;
    expect(mod.store.probingModels.agent).toBe(true);
    expect(mod.store.cachedModels.agent).toBeUndefined();
    fresh.resolve([{ ...option(), currentValue: "updated" }]);
    await second;
    expect(mod.store.probingModels.agent).toBe(false);
    expect(mod.store.cachedModels.agent.currentValue).toBe("updated");
  });

  it("does not send or save old host responses into a new host", async () => {
    const connect = deferred<LiveState>();
    const entered = deferred<void>();
    mocks.api.connect.mockImplementationOnce(() => { entered.resolve(); return connect.promise; });
    const starting = mod.start("agent", "/project", [{ type: "text", text: "hello" }], pref("fixed"));
    const rejection = expect(starting).rejects.toThrow("主机已切换");
    await entered.promise;
    const save = deferred<Settings>();
    mocks.api.saveSettings.mockReturnValueOnce(save.promise);
    const saving = mod.saveSettings({ chatModels: { agent: pref("fixed") } });
    const saveRejection = expect(saving).rejects.toThrow("主机已切换");
    await mod.switchToRemoteHost(null);
    connect.resolve({ ...live("ready"), configOptions: [option()] });
    save.resolve({ ...settings(), chatModels: { agent: pref("fixed") } });
    await rejection;
    await saveRejection;
    expect(mocks.api.setConfig).not.toHaveBeenCalled();
    expect(mocks.api.send).not.toHaveBeenCalled();
    expect(mod.store.settings?.chatModels).toBeUndefined();
  });

  it("renders the first pushed user_message immediately for a newly started chat without waiting 500ms", async () => {
    mocks.api.send.mockImplementationOnce(async () => {
      mocks.listener({
        kind: "events",
        conversationId: "chat",
        epoch: "host",
        revision: 1,
        events: [user],
      });
    });
    await mod.start("agent", "/project", [{ type: "text", text: "hello" }]);
    expect(mod.store.transcripts.chat?.turns).toHaveLength(1);
    expect(mocks.api.open).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("project directories", () => {
  it("adds a project once and keeps the newest first", async () => {
    await mod.addProjectDir("/repo/one/");
    expect(mod.store.settings?.recentDirs).toEqual(["/repo/one"]);

    await mod.addProjectDir("/repo/two");
    await mod.addProjectDir("/repo/one");
    expect(mod.store.settings?.recentDirs).toEqual(["/repo/one", "/repo/two"]);
  });

  it("ignores empty directories", async () => {
    await mod.addProjectDir("   ");
    expect(mocks.api.saveSettings).not.toHaveBeenCalled();
  });

  it("filters out internal scratch directory from defaults, selection, and project additions", async () => {
    const scratch = "/Users/carl/Library/Application Support/Vane/scratch";
    mod.store.boot = {
      version: "0.1.5",
      platform: "darwin",
      mode: "desktop",
      home: "/Users/carl",
      scratchDir: scratch,
      settings: settings(),
      agents: [],
      conversations: [],
      nodeVersion: "22.0.0",
    };
    mod.store.settings = { ...settings(), recentDirs: [scratch, "/repo/real"] };
    mod.store.activeId = null;
    mod.store.currentCwd = "";
    mod.store.cwdInitialized = false;

    expect(mod.isInternalScratchDir(scratch)).toBe(true);
    expect(mod.isInternalScratchDir(`${scratch}/`)).toBe(true);
    expect(mod.isInternalScratchDir("/repo/real")).toBe(false);
    expect(mod.defaultRecentDir()).toBe("/repo/real");
    expect(mod.activeWorkspaceCwd.value).toBe("/repo/real");

    await mod.addProjectDir(scratch);
    expect(mocks.api.saveSettings).not.toHaveBeenCalled();

    // Selecting a conversation that somehow still carries scratch resets currentCwd to "".
    mod.store.metas.c1 = { ...meta("c1"), cwd: scratch };
    mod.store.transcripts.c1 = emptyTranscript();
    await mod.select("c1");
    expect(mod.store.currentCwd).toBe("");

    // Reloading bootstrap clears a stale scratch currentCwd (e.g. from pre-fix localStorage).
    mod.store.currentCwd = scratch;
    mocks.api.bootstrap.mockResolvedValueOnce({
      version: "0.1.5",
      platform: "darwin",
      mode: "desktop",
      home: "/Users/carl",
      scratchDir: scratch,
      settings: { ...settings(), recentDirs: ["/repo/real"] },
      agents: [],
      conversations: [],
      nodeVersion: "22.0.0",
    });
    await mod.init();
    expect(mod.store.currentCwd).toBe("");
  });
});

describe("global notifications and pending permissions", () => {
  it("opens notifications beside a blank new tab and tracks pending permissions and read state", async () => {
    resetWorkspaceTabsForTest();
    const blankId = workspaceTabs.tabs[0].id;
    mod.store.workspaceOpen = false;
    mod.toggleNotifPanel(true);
    expect(mod.store.workspaceOpen).toBe(true);
    expect(mod.notificationsOpen.value).toBe(true);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["new", "notifications"]);
    expect(workspaceTabs.tabs.some((t) => t.id === blankId)).toBe(true);

    // Re-opening reuses the notifications tab instead of stacking duplicates.
    mod.toggleNotifPanel(false);
    mod.toggleNotifPanel(true);
    expect(workspaceTabs.tabs.filter((t) => t.kind === "notifications")).toHaveLength(1);

    // Notifications share the tab strip: switching modules keeps all tabs in the list.
    openSingletonTab("files");
    expect(mod.notificationsOpen.value).toBe(false);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["new", "notifications", "files"]);
    mod.toggleNotifPanel(true);
    expect(mod.notificationsOpen.value).toBe(true);
    expect(workspaceTabs.tabs.filter((t) => t.kind === "notifications")).toHaveLength(1);

    // The bell toggles the module off without dropping it from the tab strip.
    mod.toggleNotifPanel();
    expect(mod.notificationsOpen.value).toBe(false);
    expect(mod.store.workspaceOpen).toBe(false);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["new", "notifications", "files"]);

    mod.store.metas = {
      c1: { id: "c1", title: "Bot Run", agentId: "a", agentName: "A", botId: "b1", cwd: "", status: "running", createdAt: 1, updatedAt: 2 },
    };
    mod.store.pendingPermissions = [
      {
        scope: "bot",
        conversationId: "c1",
        botId: "b1",
        botName: "Bot",
        title: "Bot Run",
        requestId: "req-1",
        event: { type: "permission_request", requestId: "req-1", options: [] },
      },
    ];
    mod.store.turnOutcome = { c1: "unseen" };
    expect(mod.globalPendingCount.value).toBe(1);
    expect(mod.globalNotifCount.value).toBe(2);

    mod.markAllGlobalNotifsRead();
    expect(mod.store.turnOutcome.c1).toBe("done");
    expect(mod.globalPendingCount.value).toBe(1);
    expect(mod.globalNotifCount.value).toBe(1);
  });

  it("dismisses failed conversation and space notifications individually or via markAllGlobalNotifsRead, and re-surfaces on new errors", () => {
    mod.store.metas = {
      cErr: { id: "cErr", title: "Failed Chat", agentId: "a", agentName: "A", cwd: "", status: "error", createdAt: 1, updatedAt: 2 },
    };
    mod.store.turnOutcome = { cErr: "error" };
    mod.store.spaces = {
      sp1: {
        id: "sp1",
        name: "Space",
        leadBotId: "b1",
        memberBotIds: ["b1", "b2"],
        status: "idle",
        activeSessionId: "s1",
        sessions: [{ id: "s1", name: "S1", createdAt: 1, updatedAt: 2 }],
        createdAt: 1,
        updatedAt: 2,
      },
    };
    mod.store.spaceOutcome = { s1: "error" };
    mod.store.spaceMembers = {
      s1: [
        { botId: "b1", botName: "Lead", agentId: "a", agentName: "A", isLead: true, status: "ready", pending: 0 },
        { botId: "b2", botName: "Worker", agentId: "a", agentName: "A", isLead: false, status: "error", pending: 0 },
      ],
    };
    expect(mod.globalNotifCount.value).toBe(2);

    // Dismissing a single space error clears it even while member.status stays "error".
    mod.dismissGlobalActivityNotif("space", "s1");
    expect(mod.isSpaceErrorNotifActive("s1")).toBe(false);
    expect(mod.globalNotifCount.value).toBe(1);

    // markAllGlobalNotifsRead clears remaining failed chat notifications too.
    mod.markAllGlobalNotifsRead();
    expect(mod.isConvErrorNotifActive(mod.store.metas.cErr)).toBe(false);
    expect(mod.globalNotifCount.value).toBe(0);

    // A brand-new error on that space session re-surfaces the notification.
    mocks.listener({
      kind: "space_done",
      spaceId: "sp1",
      sessionId: "s1",
      spaceDone: { outcome: "error", botName: "Worker", error: "boom" },
    });
    expect(mod.isSpaceErrorNotifActive("s1")).toBe(true);
    expect(mod.globalNotifCount.value).toBe(1);
  });
});


describe("btw ephemeral side chats", () => {
  it("creates, streams and closes in-memory threads without notifications or sidebar entries", async () => {
    await mod.select("chat");
    const btwMeta: Meta = { ...meta("btw-1"), title: "旁聊", ephemeral: true, btwParentId: "chat", titleLocked: true };
    mocks.api.btwOpen.mockResolvedValueOnce(btwMeta);
    mocks.api.open.mockResolvedValueOnce({
      meta: btwMeta,
      live: live("ready"),
      events: [user, delta("answer"), end],
      epoch: "host",
      revision: 1,
    });
    await expect(mod.ensureBtwThread("chat")).resolves.toBe("btw-1");
    expect(mocks.api.btwOpen).toHaveBeenCalledWith("chat");
    expect(mod.store.btwThreads.chat).toBe("btw-1");
    expect(mod.sortedMetas.value.map((m) => m.id)).not.toContain("btw-1");
    expect(answerText(mod.store.transcripts["btw-1"].turns[0])).toBe("answer");

    // Re-opening the same conversation reuses its thread.
    await expect(mod.ensureBtwThread("chat")).resolves.toBe("btw-1");
    expect(mocks.api.btwOpen).toHaveBeenCalledTimes(1);

    // A subsequent btw turn streams into the transcript but never notifies,
    // marks unseen or inflates the global badge.
    vi.mocked(notifyTurnDone).mockClear();
    vi.mocked(notifyNeedYou).mockClear();
    mocks.listener({
      kind: "events",
      conversationId: "btw-1",
      epoch: "host",
      revision: 2,
      events: [
        { ...user, id: "u2", blocks: [{ type: "text", text: "again" }] },
        { type: "permission_request", requestId: "r1", options: [{ optionId: "reject", name: "拒绝", kind: "reject_once" }] },
        { type: "permission_resolved", requestId: "r1", optionId: "reject", auto: true },
        delta(" more"),
        end,
      ],
    });
    expect(answerText(mod.store.transcripts["btw-1"].turns[1])).toBe("more");
    expect(notifyTurnDone).not.toHaveBeenCalled();
    expect(notifyNeedYou).not.toHaveBeenCalled();
    expect(mod.store.turnOutcome["btw-1"]).toBeUndefined();
    expect(mod.globalNotifCount.value).toBe(0);

    // Closing deletes the thread state and its ephemeral meta.
    mocks.api.btwClose.mockResolvedValueOnce(undefined);
    await mod.closeBtwThread("chat");
    expect(mocks.api.btwClose).toHaveBeenCalledWith("btw-1");
    expect(mod.store.btwThreads.chat).toBeUndefined();
    expect(mod.store.metas["btw-1"]).toBeUndefined();
    expect(mod.store.transcripts["btw-1"]).toBeUndefined();
    expect(mod.store.trajectories["btw-1"]).toBeUndefined();

    // The next send opens a fresh ephemeral thread.
    const nextMeta: Meta = { ...btwMeta, id: "btw-2" };
    mocks.api.btwOpen.mockResolvedValueOnce(nextMeta);
    mocks.api.open.mockResolvedValueOnce({ meta: nextMeta, live: live("ready"), events: [], epoch: "host", revision: 0 });
    mocks.api.send.mockResolvedValueOnce(undefined);
    await mod.sendBtw("chat", [{ type: "text", text: "hi" }]);
    expect(mocks.api.btwOpen).toHaveBeenCalledTimes(2);
    expect(mocks.api.send).toHaveBeenCalledWith("btw-2", [{ type: "text", text: "hi" }], expect.any(String));
    expect(mod.store.btwThreads.chat).toBe("btw-2");
  });

  it("offers btw only when the active chat has a persisted session and fork capability", async () => {
    await mod.select("chat");
    expect(mod.btwAvailable.value).toBe(false);
    mocks.listener({
      kind: "live",
      conversationId: "chat",
      live: { ...live("ready"), capabilities: { ...live("ready").capabilities, fork: true } },
    });
    // Forking runs in a fresh agent process and reads the persisted session:
    // capability alone is not enough until the parent has an AcpSessionID.
    expect(mod.btwAvailable.value).toBe(false);
    mod.store.metas.chat = { ...mod.store.metas.chat, acpSessionId: "main-session" };
    expect(mod.btwAvailable.value).toBe(true);
    // A fork-less agent gets no btw.
    mocks.listener({ kind: "live", conversationId: "chat", live: live("ready") });
    expect(mod.btwAvailable.value).toBe(false);
    // Switching away from a chat never offers btw.
    mocks.listener({
      kind: "live",
      conversationId: "chat",
      live: { ...live("ready"), capabilities: { ...live("ready").capabilities, fork: true } },
    });
    mod.store.activeId = null;
    expect(mod.btwAvailable.value).toBe(false);
  });

  it("drops stale ephemeral threads on reconnect after a host restart", async () => {
    await mod.select("chat");
    const btwMeta: Meta = { ...meta("btw-1"), title: "旁聊", ephemeral: true, btwParentId: "chat", acpSessionId: "fork-sid" };
    mocks.api.btwOpen.mockResolvedValueOnce(btwMeta);
    mocks.api.open.mockResolvedValueOnce({ meta: btwMeta, live: live("ready"), events: [], epoch: "host", revision: 0 });
    await mod.ensureBtwThread("chat");
    expect(mod.store.btwThreads.chat).toBe("btw-1");
    expect(mod.store.metas["btw-1"]).toBeTruthy();

    // Transport reconnect to a restarted host: ephemeral threads aren't in
    // Bootstrap and Open(btw) now answers "对话不存在".
    mocks.api.open.mockImplementation(async (id: string) => {
      if (id === "btw-1") throw new Error("对话不存在");
      return snapshot();
    });
    mocks.reconnect();
    await vi.advanceTimersByTimeAsync(10);
    await Promise.resolve();
    expect(mod.store.btwThreads.chat).toBeUndefined();
    expect(mod.store.metas["btw-1"]).toBeUndefined();
    expect(mod.store.transcripts["btw-1"]).toBeUndefined();
  });

  it("exposes pendingSteer on turn_boundary and avoids draining frontend queue over host-scheduled steer", async () => {
    mod.store.metas.chat = meta("chat");
    mod.store.lives.chat = live("running");
    mod.enqueueMessage("chat", [{ type: "text", text: "steer guidance" }]);
    mod.enqueueMessage("chat", [{ type: "text", text: "queued second" }]);
    const [first, second] = mod.store.queues.chat;

    mocks.api.steer.mockResolvedValueOnce({ mode: "turn_boundary", injected: false, pendingCount: 1 });
    await mod.steerQueued("chat", first.id);

    expect(mocks.api.steer).toHaveBeenCalledWith("chat", first.blocks, first.id);
    expect(mod.store.queues.chat.map((q) => q.id)).toEqual([second.id]);
    expect(mod.store.lives.chat.pendingSteer).toEqual(first.blocks);

    // Host finishTurn transitions running -> ready while dispatching pendingSteer:
    // frontend must NOT race by draining `second` yet.
    mocks.listener({ kind: "live", conversationId: "chat", live: live("ready") });
    await Promise.resolve();
    expect(mocks.api.send).not.toHaveBeenCalled();
    expect(mod.store.queues.chat.map((q) => q.id)).toEqual([second.id]);

    // Once the steered turn runs and settles without pendingSteer, `second` drains normally.
    mocks.listener({ kind: "live", conversationId: "chat", live: live("running") });
    mocks.listener({ kind: "live", conversationId: "chat", live: live("ready") });
    await Promise.resolve();
    expect(mocks.api.send).toHaveBeenCalledWith("chat", second.blocks, second.id);
  });

  it("distinguishes interruptQueued and interruptPendingSteer via api.interrupt", async () => {
    mod.store.metas.chat = meta("chat");
    mod.store.lives.chat = live("running");
    mod.enqueueMessage("chat", [{ type: "text", text: "urgent fix" }]);
    const [item] = mod.store.queues.chat;

    // Failed interrupt restores the item to the front of the queue.
    mocks.api.interrupt.mockRejectedValueOnce(new Error("busy"));
    await expect(mod.interruptQueued("chat", item.id)).rejects.toThrow("busy");
    expect(mod.store.queues.chat.map((q) => q.id)).toEqual([item.id]);

    // Successful interrupt dispatches via api.interrupt and removes from queue.
    mocks.api.interrupt.mockResolvedValueOnce(undefined);
    await mod.interruptQueued("chat", item.id);
    expect(mocks.api.interrupt).toHaveBeenLastCalledWith("chat", item.blocks, item.id);
    expect(mod.store.queues.chat).toEqual([]);

    // Promoting an active turn-boundary pendingSteer also calls api.interrupt.
    const steerBlocks = [{ type: "text" as const, text: "promote guidance" }];
    mod.store.lives.chat = { ...live("running"), pendingSteer: steerBlocks };
    mocks.api.interrupt.mockResolvedValueOnce(undefined);
    await mod.interruptPendingSteer("chat");
    expect(mocks.api.interrupt).toHaveBeenLastCalledWith("chat", steerBlocks, "");
  });

  it("updates navMode and currentCwd synchronously on select before Open resolves", async () => {
    const projectChat: Meta = { ...meta("proj-chat"), cwd: "/work/alpha" };
    mod.store.metas["proj-chat"] = projectChat;
    mod.store.navMode = "space";
    mod.store.currentCwd = "/work/other";

    let resolveOpen!: (v: ReturnType<typeof snapshot>) => void;
    mocks.api.open.mockImplementationOnce(
      () => new Promise((resolve) => { resolveOpen = resolve; }),
    );

    const pending = mod.select("proj-chat");
    // Immediately switched before api.open settles.
    expect(mod.store.activeId).toBe("proj-chat");
    expect(mod.store.navMode).toBe("chat");
    expect(mod.store.currentCwd).toBe("/work/alpha");

    await Promise.resolve();
    resolveOpen({ ...snapshot(1, [user, delta("hi"), end], "host"), meta: projectChat });
    await pending;
    expect(mod.store.transcripts["proj-chat"].turns).toHaveLength(1);
  });

  it("defers trajectory projection until ensureTrajectory is called and stays synced with live pushes", async () => {
    mocks.api.open.mockResolvedValueOnce({ ...snapshot(1, [user, delta("hello"), end], "host"), meta: meta("lazy-trj") });
    await mod.select("lazy-trj");
    // Not computed eagerly while TrajectoryPanel is closed.
    expect(mod.store.trajectories["lazy-trj"]).toBeUndefined();

    // Live push before TrajectoryPanel opens still buffers into raw events.
    mocks.listener({
      kind: "events",
      conversationId: "lazy-trj",
      epoch: "host",
      revision: 2,
      events: [{ ...user, id: "u2", blocks: [{ type: "text", text: "second" }] }, delta("world"), end],
    });
    expect(mod.store.trajectories["lazy-trj"]).toBeUndefined();

    // Opening TrajectoryPanel materializes the full trajectory on demand.
    const trj = mod.ensureTrajectory("lazy-trj");
    expect(trj).toBeTruthy();
    expect(trj!.turns).toHaveLength(2);
    expect(mod.store.trajectories["lazy-trj"]).toBe(trj);

    // Subsequent live pushes update the materialized trajectory incrementally.
    mocks.listener({
      kind: "events",
      conversationId: "lazy-trj",
      epoch: "host",
      revision: 3,
      events: [{ ...user, id: "u3", blocks: [{ type: "text", text: "third" }] }, delta("live"), end],
    });
    expect(mod.store.trajectories["lazy-trj"].turns).toHaveLength(3);
  });

  it("optimistically switches theme, ignores stale responses, and skips refreshAgents for appearance-only saves", async () => {
    mocks.api.agents.mockClear();
    const first = deferred<Settings>();
    const second = deferred<Settings>();
    mocks.api.saveSettings.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);

    const p1 = mod.setTheme("dark");
    // Immediately reflected before IPC resolves.
    expect(mod.store.settings?.theme).toBe("dark");
    expect(mod.isDark.value).toBe(true);
    expect(storage.get("x-chat.theme")).toBe('"dark"');

    // Rapid toggle back to light while first save is still in flight.
    const p2 = mod.setTheme("light");
    expect(mod.store.settings?.theme).toBe("light");
    expect(mod.isDark.value).toBe(false);

    // Stale first response settles after second toggle and must not revert theme.
    first.resolve({ ...settings(), theme: "dark" });
    await p1;
    expect(mod.store.settings?.theme).toBe("light");
    expect(mod.isDark.value).toBe(false);

    second.resolve({ ...settings(), theme: "light" });
    await p2;
    expect(mod.store.settings?.theme).toBe("light");
    expect(mocks.api.agents).not.toHaveBeenCalled();

    // Changing agent overrides still refreshes agents as before.
    await mod.saveSettings({ agents: { agent: { disabled: true } } });
    expect(mocks.api.agents).toHaveBeenCalledTimes(1);
  });
});
