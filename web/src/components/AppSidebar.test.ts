import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRenderer, nextTick, ssrContextKey } from "vue";
import type { ConversationItemType } from "@antdv-next/x";
import type { Bot, Meta, Space, SpaceMemberLive, SpaceSession } from "../types";

vi.mock("../store", async () => {
  const { computed, reactive } = await import("vue");
  const store = reactive({
    ready: true,
    activeId: null as string | null,
    navMode: "chat" as "chat" | "bot" | "space",
    commandMenuOpen: false,
    settingsOpen: false,
    userAvatar: "",
    settings: { bots: [] as Bot[] },
    metas: {} as Record<string, Meta>,
    lives: {}, transcripts: {}, turnOutcome: {},
    activeSpaceId: null as string | null,
    activeSpaceSessionId: null as string | null,
    spaces: {} as Record<string, Space>,
    spaceTranscripts: {},
    spaceMembers: {} as Record<string, SpaceMemberLive[]>,
    spacePendingDispatches: {} as Record<string, unknown[]>,
    spaceOutcome: {} as Record<string, "done" | "unseen" | "error">,
  });
  return {
    store,
    sortedMetas: computed(() => Object.values(store.metas).sort((a, b) => b.updatedAt - a.updatedAt)),
    sortedSpaces: computed(() => Object.values(store.spaces)),
    isArchived: (id: string) => Boolean(store.metas[id]?.archived),
    botById: (id: string) => store.settings.bots.find((b) => b.id === id),
    select: vi.fn(async (id: string | null) => { store.activeId = id; }),
    setNavMode: vi.fn((mode: "chat" | "bot" | "space") => { store.navMode = mode; }),
    hasTrafficLights: computed(() => false), isDark: computed(() => false), isMac: computed(() => false),
    globalNotifCount: computed(() => 0), globalPendingCount: computed(() => 0),
    notificationsOpen: computed(() => false), toggleNotifPanel: vi.fn(),
    archiveSpace: vi.fn(), archiveSpaceSession: vi.fn(), deleteSpace: vi.fn(), deleteSpaceSession: vi.fn(),
    renameSpaceSession: vi.fn(async () => {}),
    newConversation: vi.fn(), newConversationInDir: vi.fn(), newSpaceSession: vi.fn(), openBotChat: vi.fn(),
    openBots: vi.fn(), openBotPanel: vi.fn(), openSpaceDialog: vi.fn(), pin: vi.fn(), pinSpace: vi.fn(), remove: vi.fn(),
    pinProjectDir: vi.fn(), hideProjectDir: vi.fn(), setProjectSort: vi.fn(), reorderProjectDirs: vi.fn(),
    refreshHost: vi.fn(), removeWorktree: vi.fn(), rename: vi.fn(), selectSpace: vi.fn(), selectSpaceSession: vi.fn(),
    setArchived: vi.fn(), setTheme: vi.fn(async () => {}), setUserAvatar: vi.fn(), spaceOutcomeOf: vi.fn(), switchToRemoteHost: vi.fn(),
  };
});
vi.mock("../api", () => ({ inApp: true }));
vi.mock("../remote/hosts", () => ({ activeRemoteHost: () => null, remoteState: { hasLocalHost: true } }));
vi.mock("../botAvatar", () => ({ stateForLiveStatus: () => "idle" }));
vi.mock("@antdv-next/x", () => ({ Conversations: {} }));
vi.mock("@antdv-next/icons", () => ({
  ArrowLeftOutlined: {}, CopyOutlined: {}, DeleteOutlined: {}, EditOutlined: {}, InboxOutlined: {},
  InfoCircleOutlined: {}, MessageOutlined: {}, PushpinFilled: {}, PushpinOutlined: {}, SettingOutlined: {},
}));
vi.mock("antdv-next", () => ({
  Button: {}, Checkbox: {}, Dropdown: {}, Empty: {}, Input: {}, Modal: {}, Popover: {}, Tooltip: {},
  message: { error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));
vi.mock("@iconify/vue", () => ({ Icon: {}, addCollection: vi.fn() }));
vi.mock("virtual:iconify-lucide", () => ({ default: {} }));
vi.mock("./BotAvatar.vue", () => ({ default: {} }));
vi.mock("./CommandMenu.vue", () => ({ default: {} }));
vi.mock("./ProjectDialog.vue", () => ({ default: {} }));
vi.mock("./ProviderIcon.vue", () => ({ default: {} }));
vi.mock("./RemoteHostSwitcher.vue", () => ({ default: {} }));
vi.mock("./SpaceAvatarStack.vue", () => ({ default: {} }));

import {
  archiveSpaceSession, hideProjectDir, newConversation, openBotChat, openBots, openSpaceDialog, pinProjectDir, remove,
  renameSpaceSession, reorderProjectDirs, select, selectSpaceSession, setArchived, setNavMode, setProjectSort, store,
} from "../store";
import AppSidebar from "./AppSidebar.vue";

type Panel = "project" | "bot";
type ArchivedBotGroup = { botId: string; name: string; deleted: boolean; metas: Meta[] };
type CommandItem = {
  value: string;
  label: string;
  description?: string;
  icon?: string;
  shortcut?: string | string[];
  trailing?: string;
  keywords?: string[];
  group?: string;
  disabled?: boolean;
  onSelect?: () => void;
};
type Sidebar = {
  items: ConversationItemType[];
  visibleMetas: Meta[];
  visibleSelectedIds: string[];
  selectedIds: Set<string>;
  selectedCount: number;
  showArchived: boolean;
  showArchivedBots: boolean;
  showArchivedSpaces: boolean;
  expandedAllProjects: Set<string>;
  expandedAllBotIds: Set<string>;
  expandedProjectKeys: string[];
  projectGroupKeys: string[];
  projectSectionItems: ConversationItemType[];
  projectFolderItemsMap: Map<string, ConversationItemType[]>;
  projectSort: "recent" | "manual";
  moveProjectFolder: (from: number, to: number) => void;
  toggleSection: (key: string) => void;
  onProjectFolderClick: (key: string) => void;
  isProjectFolderExpanded: (key: string) => boolean;
  chatScrollHeight: number;
  folderStickyTop: (idx: number) => number;
  recentStickyTop: number;
  projectViewMenu: {
    items: { key?: string; children?: { key?: string }[] }[];
    onClick: (info: { key: string }) => void;
  };
  expandedBotKeys: string[];
  botGroupKeys: string[];
  botItems: ConversationItemType[];
  archivedBotCount: number;
  archivedBotGroups: ArchivedBotGroup[];
  archivedBotItems: ConversationItemType[];
  isRowDisabled: (m?: Meta | null) => boolean;
  menuFor: (item: ConversationItemType) => { items: { key?: string }[]; onClick: (info: { key: string }) => void };
  onBotActiveChange: (key: string) => void;
  toggleArchive: (m: Meta) => Promise<void>;
  onConvActiveChange: (key: string) => void;
  onProjectExpand: (keys: string[]) => void;
  collapseAllProjects: () => void;
  onBotExpand: (keys: string[]) => void;
  toggleBotShowAll: (id: string) => void;
  enterSelectMode: () => void;
  toggleSelectAll: () => void;
  toggleItemSelected: (id: string, range?: boolean) => void;
  confirmBatchDelete: () => Promise<void>;
  activeSpaceSessions: (sp: Space) => SpaceSession[];
  visibleActiveSpaceSessions: (sp: Space) => SpaceSession[];
  archivedViewSessions: (sp: Space) => SpaceSession[];
  visibleArchivedViewSessions: (sp: Space) => SpaceSession[];
  visibleSpaces: Space[];
  spaceSessionStatusKind: (s: SpaceSession) => string;
  spaceSessionActiveAvatars: (sp: Space, s: SpaceSession) => { botId: string; name: string; avatar?: unknown }[];
  renderSpaceSessionRow: (sp: Space, s: SpaceSession) => any;
  onSpaceSessionContextMenu: (sp: Space, s: SpaceSession, e: MouseEvent) => void;
  onSpaceSessionMenuAction: (action: "rename" | "archive" | "delete") => void;
  ssMenu: { open: boolean; spaceId: string | null; sessionId: string | null };
  spaceSessionToDelete: { spaceId: string; sessionId: string; name: string } | null;
  spaceSessionToArchive: { spaceId: string; sessionId: string; name: string } | null;
  spaceSessionToRename: { spaceId: string; sessionId: string; name: string } | null;
  sessionRenameDraft: string;
  confirmRenameSpaceSession: () => Promise<void>;
  archivedSpaceBadgeCount: number;
  onRestoreSpaceSession: (spaceId: string, sessionId: string) => void;
  toggleSpaceShowAll: (id: string) => void;
  renderConvRow: (item: ConversationItemType) => any;
  renderProjectGroupLabel: (group: string, info?: { groupInfo: { data: unknown[] } }) => any;
  projectCompletedCount: (group: string) => number;
  projectMenuFor: (group: string, displayName: string) => { items: { key?: string }[]; onClick: (info: { key: string }) => void };
  toggleProjectPin: (group: string, displayName: string) => Promise<void>;
  removeProjectFolder: (group: string, displayName: string) => Promise<void>;
  commandMenuOpen: boolean;
  commandTab: string;
  commandItems: CommandItem[];
  commandSessions: CommandItem[];
  commandActions: CommandItem[];
  commandSuggestions: string[];
  panelNotifs: { id: string; spaceId?: string; kind: string; title: string; status: string; agentId?: string; avatar?: string }[];
  openNotif: (n: { id: string; spaceId?: string }) => void;
  markAllNotifsRead: () => void;
};
const renderer = createRenderer<object, object>({
  patchProp() {}, insert() {}, remove() {}, createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  setText() {}, setElementText() {}, parentNode: () => null, nextSibling: () => null,
});
const unmounts: (() => void)[] = [];
const storage = new Map<string, string>();
function mountSidebar(): Sidebar {
  const app = renderer.createApp({ ...AppSidebar, render: () => null });
  app.provide(ssrContextKey, {});
  const vm = app.mount({});
  unmounts.push(() => app.unmount());
  return (vm.$ as unknown as { setupState: Sidebar }).setupState;
}
const bot = (id = "bot"): Bot => ({ id, name: id, agentId: "agent", enabled: true });
const meta = (id: string, extra: Partial<Meta> = {}): Meta => ({
  id, title: id, agentId: "agent", agentName: "Agent", cwd: "/project",
  createdAt: 0, updatedAt: 100, status: "idle", ...extra,
});
function seed(panel: Panel, count = 8): Meta[] {
  store.navMode = panel === "project" ? "chat" : "bot";
  const list = Array.from({ length: count }, (_, i) => meta(`${panel}-${i + 1}`, {
    title: `Chat ${i + 1}`, updatedAt: 100 - i, ...(panel === "bot" ? { botId: "bot" } : {}),
  }));
  store.metas = Object.fromEntries(list.map((m) => [m.id, m]));
  return list;
}
function toggleShowAll(vm: Sidebar, panel: Panel) {
  if (panel === "project") vm.onConvActiveChange("__proj_more__:/project");
  else vm.onBotActiveChange("__bot_more__:bot");
}
function showingAll(vm: Sidebar, panel: Panel): boolean {
  return panel === "project" ? vm.expandedAllProjects.has("/project") : vm.expandedAllBotIds.has("bot");
}
function collapseRow(vm: Sidebar, panel: Panel) {
  if (panel === "project") vm.onProjectExpand([]);
  else vm.onBotExpand([]);
}
function expandRow(vm: Sidebar, panel: Panel) {
  if (panel === "project") vm.onProjectExpand(["/project"]);
  else vm.onBotExpand(["bot"]);
}
const ids = (list: Meta[]) => list.map((m) => m.id);

beforeEach(() => {
  vi.clearAllMocks();
  storage.clear();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
  });
  vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {} });
  store.ready = true;
  store.activeId = null;
  store.navMode = "chat";
  store.commandMenuOpen = false;
  store.settingsOpen = false;
  store.settings = {
    theme: "system", sendKey: "enter", autoAllow: false, notifyNeedYou: true,
    notifyTurnDone: true, notifySound: false, notifyInApp: true, defaultAgent: "agent", recentDirs: [], agents: {}, customAgents: [],
    bots: [bot()],
  };
  store.metas = {};
  store.lives = {};
  store.transcripts = {};
  store.turnOutcome = {};
  store.activeSpaceId = null;
  store.activeSpaceSessionId = null;
  store.spaces = {};
  store.spaceTranscripts = {};
  store.spaceMembers = {};
  store.spacePendingDispatches = {};
  store.spaceOutcome = {};
});
afterEach(() => {
  for (const unmount of unmounts.splice(0)) unmount();
  vi.unstubAllGlobals();
});

describe("fork marker", () => {
  const item = (m: Meta): ConversationItemType =>
    ({ key: m.id, label: m.title, "data-meta": m }) as unknown as ConversationItemType;
  const titleNode = (vnode: any) => vnode.children.find((c: any) => c?.props?.class === "conv-title");
  const forkMark = (vnode: any) => vnode.children.find((c: any) => c?.props?.class === "conv-fork-mark");

  it("marks forked chats with an icon without rewriting the stored title", () => {
    const child = meta("child", { title: "Chat 1", forkedFrom: "parent", forkedFromTurnId: "u1" });
    store.metas[child.id] = child;
    const vm = mountSidebar();
    const vnode = vm.renderConvRow(item(child));
    expect(forkMark(vnode)?.children?.[0]?.props?.size).toBe(11);
    expect(titleNode(vnode).children).toContain("Chat 1");
    expect(store.metas[child.id].title).toBe("Chat 1");
  });

  it("leaves ordinary chats unmarked", () => {
    const plain = meta("plain", { title: "Chat 2" });
    store.metas[plain.id] = plain;
    const vm = mountSidebar();
    expect(forkMark(vm.renderConvRow(item(plain)))).toBeUndefined();
  });
});

describe("project folder actions", () => {
  const seedProjects = () => {
    store.navMode = "chat";
    store.metas = {
      a: meta("a", { cwd: "/a", updatedAt: 10 }),
      b: meta("b", { cwd: "/b", updatedAt: 20 }),
    };
  };

  it("sorts a pinned folder above recently updated ones", async () => {
    seedProjects();
    const vm = mountSidebar();
    expect(vm.projectGroupKeys).toEqual(["/b", "/a"]);
    store.settings!.pinnedProjects = ["/a"];
    await nextTick();
    expect(vm.projectGroupKeys).toEqual(["/a", "/b"]);
  });

  it("keeps an added project listed before it has any chats", () => {
    seedProjects();
    store.settings!.recentDirs = ["/fresh"];
    const vm = mountSidebar();
    expect(vm.projectGroupKeys).toContain("/fresh");
    const empty = vm.projectSectionItems.find((i) => i.key === "__proj_empty__:/fresh");
    expect(empty?.class).toBe("xc-conv-empty-item");
    expect(vm.expandedProjectKeys).not.toContain("/fresh");
    vm.onConvActiveChange("__proj_empty__:/fresh");
    expect(select).not.toHaveBeenCalled();
  });

  it("does not remember an empty project as collapsed when other folders toggle", async () => {
    seedProjects();
    store.settings!.recentDirs = ["/fresh"];
    const vm = mountSidebar();
    vm.onProjectExpand(["/b"]);
    store.metas.fresh = meta("fresh", { cwd: "/fresh", updatedAt: 30 });
    await nextTick();
    expect(vm.expandedProjectKeys).toContain("/fresh");
  });

  it("does not remember an empty project as collapsed on collapse-all", async () => {
    seedProjects();
    store.settings!.recentDirs = ["/fresh"];
    const vm = mountSidebar();
    vm.collapseAllProjects();
    expect(vm.expandedProjectKeys).toEqual([]);
    store.metas.fresh = meta("fresh", { cwd: "/fresh", updatedAt: 30 });
    await nextTick();
    expect(vm.expandedProjectKeys).toEqual(["/fresh"]);
  });

  it("moves a removed folder's chats into 最近 and hides the folder", async () => {
    seedProjects();
    const vm = mountSidebar();
    store.settings!.hiddenProjects = ["/a"];
    await nextTick();
    expect(vm.projectGroupKeys).toEqual(["/b"]);
    expect(ids(vm.visibleMetas)).toContain("a");
  });

  it("offers pin and remove in the folder menu", () => {
    seedProjects();
    const vm = mountSidebar();
    const menu = vm.projectMenuFor("/a", "a");
    expect(menu.items.map((i) => i.key)).toEqual(["pin", undefined, "remove"]);
    menu.onClick({ key: "pin" });
    expect(pinProjectDir).toHaveBeenCalledWith("/a", true);
    menu.onClick({ key: "remove" });
    expect(hideProjectDir).toHaveBeenCalledWith("/a");
  });

  it("follows the stored order in manual mode instead of activity", async () => {
    seedProjects();
    const vm = mountSidebar();
    expect(vm.projectGroupKeys).toEqual(["/b", "/a"]);
    Object.assign(store.settings!, { projectSort: "manual", projectOrder: ["/a", "/b"] });
    await nextTick();
    expect(vm.projectSort).toBe("manual");
    expect(vm.projectGroupKeys).toEqual(["/a", "/b"]);
    store.metas.a.updatedAt = 999;
    await nextTick();
    expect(vm.projectGroupKeys).toEqual(["/a", "/b"]);
  });

  it("queues folders missing from the manual order at the end", async () => {
    seedProjects();
    const vm = mountSidebar();
    Object.assign(store.settings!, { projectSort: "manual", projectOrder: ["/b"] });
    await nextTick();
    expect(vm.projectGroupKeys).toEqual(["/b", "/a"]);
  });

  it("seeds manual order with the current order when the filter picks it", async () => {
    seedProjects();
    const vm = mountSidebar();
    expect(vm.projectViewMenu.items.map((i) => i.key)).toEqual(["sort"]);
    expect(vm.projectViewMenu.items[0]?.children?.map((i) => i.key)).toEqual(["sort-recent", "sort-manual"]);
    vm.projectViewMenu.onClick({ key: "sort-manual" });
    expect(setProjectSort).toHaveBeenCalledWith("manual", ["/b", "/a"]);
    Object.assign(store.settings!, { projectSort: "manual" });
    await nextTick();
    vm.projectViewMenu.onClick({ key: "sort-recent" });
    expect(setProjectSort).toHaveBeenCalledWith("recent", undefined);
  });

  it("moves a dropped folder to the requested index", async () => {
    seedProjects();
    const vm = mountSidebar();
    Object.assign(store.settings!, { projectSort: "manual", projectOrder: ["/a", "/b"] });
    await nextTick();
    vm.moveProjectFolder(1, 0);
    expect(reorderProjectDirs).toHaveBeenCalledWith(["/b", "/a"]);
    vm.moveProjectFolder(0, 1);
    expect(reorderProjectDirs).toHaveBeenLastCalledWith(["/b", "/a"]);
  });
});

describe("sidebar polish", () => {
  it("renders expand-all and collapse labels as centered text without leading icons", () => {
    const vm = mountSidebar();
    const moreItem = {
      key: "__proj_more__:/project",
      "data-more-group": "/project",
      "data-more-expanded": false,
      "data-more-remaining": 2,
    } as unknown as ConversationItemType;
    const expanded = vm.renderConvRow(moreItem);
    expect(expanded.props.class).toBe("xc-conv-more-label");
    expect(expanded.children).toHaveLength(1);
    expect(expanded.children[0].type).toBe("span");
    expect(expanded.children[0].children).toBe("展开全部 (还有 2 条)");

    const collapseItem = { ...moreItem, "data-more-expanded": true } as unknown as ConversationItemType;
    const collapsed = vm.renderConvRow(collapseItem);
    expect(collapsed.props.class).toBe("xc-conv-more-label");
    expect(collapsed.children).toHaveLength(1);
    expect(collapsed.children[0].type).toBe("span");
    expect(collapsed.children[0].children).toBe("收起");
  });

  it("renders project folders without a chevron, open only once they hold chats", () => {
    const vm = mountSidebar();
    const empty = vm.renderProjectGroupLabel("/project", { groupInfo: { data: [] } });
    expect(empty.children[0].children[0].props.icon).toBe("lucide:folder");
    store.metas["chat"] = meta("chat", { cwd: "/project" });
    const filled = vm.renderProjectGroupLabel("/project", { groupInfo: { data: [] } });
    expect(filled.children[0].children[0].props.icon).toBe("lucide:folder-open");
  });

  it("assigns distinct keys to status badge variants and maps running tools to icons", () => {
    const vm = mountSidebar();
    const rowChildren = (m: Meta) => {
      const vnode = vm.renderConvRow({ key: m.id, label: m.title, "data-meta": m } as unknown as ConversationItemType);
      return vnode.children as any[];
    };
    const statusOf = (m: Meta) => {
      const wrap = rowChildren(m).find((c: any) => c?.props?.class === "conv-badge-wrap");
      return wrap?.children?.[0];
    };
    const iconOf = (badge: any) => badge?.children?.[0]?.props?.icon;
    const ringIconOf = (badge: any) => badge?.children?.[1]?.children?.[0]?.props?.icon;

    const m = meta("s1", { title: "Chat", preview: "Reply" });
    store.metas[m.id] = m;

    const need = statusOf({ ...m, pending: 1 });
    expect(iconOf(need)).toBe("lucide:shield-alert");

    store.lives[m.id] = { status: "connecting" } as any;
    const connecting = statusOf(m);
    expect(connecting?.key).toBe("live");
    expect(connecting?.props?.class).toBe("st-badge is-ring");
    expect(connecting?.children?.[0]?.props?.class).toBe("st-ring");
    expect(connecting?.children?.[1]).toBeNull();

    store.lives[m.id] = { status: "running" } as any;
    const runIdle = statusOf(m);
    expect(runIdle?.key).toBe("live");
    expect(runIdle?.props?.class).toBe("st-badge is-ring");
    expect(runIdle?.children?.[1]).toBeNull();
    expect(runIdle?.props?.title).toBe("正在生成回复");

    store.transcripts[m.id] = {
      version: 1,
      turns: [{
        id: "t1", user: null, startedAt: 1, end: null,
        segments: [{
          kind: "tools", id: "seg1",
          calls: [{ toolCallId: "c1", status: "in_progress", kind: "execute", title: "ls" }],
        }],
      }],
    } as any;
    const run = statusOf(m);
    expect(run?.key).toBe("live");
    expect(ringIconOf(run)).toBe("lucide:terminal");
    expect(run?.children?.[1]?.key).toBe("lucide:terminal");

    store.transcripts[m.id].turns[0].segments[0] = {
      kind: "tools", id: "seg2",
      calls: [{ toolCallId: "c2", status: "in_progress", kind: "execute", title: "pytest", rawInput: { command: "python3 -m pytest -q" } }],
    } as any;
    const pyRun = statusOf(m);
    expect(pyRun?.key).toBe("live");
    expect(ringIconOf(pyRun)).toBe("lucide:terminal");
    expect(pyRun?.children?.[1]?.key).toBe("lucide:terminal");
    expect(pyRun?.props?.title).toBe("正在执行命令");

    store.transcripts[m.id].turns[0].segments[0] = {
      kind: "tools", id: "seg3",
      calls: [{ toolCallId: "c3", status: "in_progress", kind: "edit", title: "App.vue" }],
    } as any;
    expect(ringIconOf(statusOf(m))).toBe("lucide:file-pen-line");

    store.transcripts[m.id].turns[0].segments[0] = {
      kind: "tools", id: "seg4",
      calls: [{ toolCallId: "c4", status: "in_progress", kind: "think", title: "思考" }],
    } as any;
    expect(statusOf(m)?.children?.[1]).toBeNull();

    store.transcripts[m.id].turns[0].segments[0] = {
      kind: "tools", id: "seg5",
      calls: [{ toolCallId: "c5", status: "in_progress", kind: "other", title: "mcp tool" }],
    } as any;
    expect(statusOf(m)?.children?.[1]).toBeNull();

    store.lives[m.id] = { status: "error" } as any;
    const err = statusOf(m);
    expect(iconOf(err)).toBe("lucide:circle-alert");

    store.lives[m.id] = { status: "ready" } as any;
    store.turnOutcome[m.id] = "unseen";
    const unseen = statusOf(m);
    expect(iconOf(unseen)).toBe("lucide:check");

    store.turnOutcome[m.id] = "done";
    const done = statusOf(m);
    expect(done).toBeUndefined();
    expect(rowChildren(m).some((c: any) => typeof c?.props?.class === "string" && c.props.class.includes("conv-time"))).toBe(true);

    delete store.lives[m.id];
    expect(statusOf({ ...m, status: "connecting" })).toBeUndefined();

    expect(connecting?.key).toBe(run?.key);
    const keys = [need, err, unseen].map((n) => n?.key);
    expect(keys).toEqual(["need", "err", "unseen"]);
    expect(new Set(keys).size).toBe(3);
  });
});

describe.each<Panel>(["project", "bot"])("%s preview visibility", (panel) => {
  it.each([7, 8])("reveals a row selected at rank %i after mount", async (rank) => {
    const list = seed(panel);
    store.activeId = list[0].id;
    const vm = mountSidebar();
    expect(vm.visibleMetas).toHaveLength(6);
    if (panel === "project") vm.onConvActiveChange(list[rank - 1].id);
    else await select(list[rank - 1].id);
    await nextTick();
    expect(showingAll(vm, panel)).toBe(true);
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
  });

  it("reveals a current id restored before mount, including a closed group", () => {
    const list = seed(panel);
    const group = panel === "project" ? "/project" : "bot";
    storage.set(panel === "project" ? "x-chat.collapsedProjects" : "x-chat.collapsedBots", JSON.stringify([group]));
    store.settings!.bots = [bot("first"), bot("second"), bot("third"), bot()];
    store.activeId = list[6].id;
    const vm = mountSidebar();
    expect(showingAll(vm, panel)).toBe(true);
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
    if (panel === "project") expect(vm.expandedProjectKeys).toContain(group);
    else expect(vm.expandedBotKeys).toContain(group);
  });

  it("reveals the current id when its metadata arrives after mount", async () => {
    const list = seed(panel);
    delete store.metas[list[6].id];
    store.activeId = list[6].id;
    const vm = mountSidebar();
    expect(showingAll(vm, panel)).toBe(false);
    store.metas[list[6].id] = list[6];
    await nextTick();
    expect(showingAll(vm, panel)).toBe(true);
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
  });

  it("waits for content eligibility and then reveals the current id", async () => {
    const list = seed(panel);
    store.metas[list[6].id].title = "新对话";
    store.activeId = list[6].id;
    const vm = mountSidebar();
    expect(showingAll(vm, panel)).toBe(false);
    store.metas[list[6].id].preview = "Ready";
    await nextTick();
    expect(showingAll(vm, panel)).toBe(true);
    expect(ids(vm.visibleMetas)).toContain(list[6].id);
  });

  it("uses the completed list when initial data becomes ready", async () => {
    const list = seed(panel);
    store.ready = false;
    store.activeId = list[6].id;
    store.metas = { [list[6].id]: list[6] };
    const vm = mountSidebar();
    store.metas = Object.fromEntries(list.map((m) => [m.id, m]));
    await nextTick();
    expect(showingAll(vm, panel)).toBe(false);
    store.ready = true;
    await nextTick();
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
  });

  it("reveals an existing selection on entry to the relevant navigation mode", async () => {
    const list = seed(panel);
    store.activeId = list[6].id;
    store.navMode = "space";
    const vm = mountSidebar();
    expect(showingAll(vm, panel)).toBe(false);
    store.navMode = panel === "project" ? "chat" : "bot";
    await nextTick();
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
    toggleShowAll(vm, panel);
    store.navMode = "space";
    await nextTick();
    store.navMode = panel === "project" ? "chat" : "bot";
    await nextTick();
    expect(showingAll(vm, panel)).toBe(true);
  });

  it("keeps six-item previews and repeated expand/collapse", async () => {
    const list = seed(panel);
    const vm = mountSidebar();
    for (let i = 0; i < 3; i++) {
      expect(ids(vm.visibleMetas)).toEqual(ids(list.slice(0, 6)));
      toggleShowAll(vm, panel);
      await nextTick();
      expect(ids(vm.visibleMetas)).toEqual(ids(list));
      toggleShowAll(vm, panel);
      await nextTick();
    }
    expect(showingAll(vm, panel)).toBe(false);
    expect(vm.visibleMetas).toHaveLength(6);
    if (panel === "project") expect(vm.items).toHaveLength(7);
    else expect(vm.botItems).toHaveLength(7);
  });

  it("preserves manual collapse across metadata/rank changes and same-id selection", async () => {
    const list = seed(panel);
    store.activeId = list[6].id;
    const vm = mountSidebar();
    toggleShowAll(vm, panel);
    await nextTick();
    store.metas[list[6].id] = { ...store.metas[list[6].id], title: "Renamed", preview: "Updated", updatedAt: 1 };
    store.metas.extra = meta("extra", { updatedAt: 200, ...(panel === "bot" ? { botId: "bot" } : {}) });
    store.settings!.bots = store.settings!.bots!.map((b) => ({ ...b, description: "Updated" }));
    await nextTick();
    expect(showingAll(vm, panel)).toBe(false);
    await select(list[6].id);
    await nextTick();
    expect(showingAll(vm, panel)).toBe(false);
    expect(vm.visibleMetas).toHaveLength(6);
    await select(list[0].id);
    await nextTick();
    await select(list[6].id);
    await nextTick();
    expect(showingAll(vm, panel)).toBe(true);
  });

  it("preserves a closed group on unrelated metadata updates and resets its preview", async () => {
    const list = seed(panel);
    store.activeId = list[6].id;
    const vm = mountSidebar();
    for (let i = 0; i < 2; i++) {
      collapseRow(vm, panel);
      store.metas[list[0].id] = { ...store.metas[list[0].id], preview: `Update ${i}` };
      await nextTick();
      expect(vm.visibleMetas).toHaveLength(0);
      expect(showingAll(vm, panel)).toBe(false);
      expandRow(vm, panel);
      await nextTick();
      expect(vm.visibleMetas).toHaveLength(6);
      toggleShowAll(vm, panel);
      await nextTick();
      expect(vm.visibleMetas).toHaveLength(8);
    }
  });

  it("limits bulk and range selection to visible items, including pinned items", async () => {
    const list = seed(panel);
    store.metas[list[7].id].pinned = true;
    const vm = mountSidebar();
    const previewIds = ids(vm.visibleMetas);
    expect(previewIds).toEqual([list[7].id, ...ids(list.slice(0, 5))]);
    vm.enterSelectMode();
    vm.toggleItemSelected(previewIds[0]);
    vm.toggleItemSelected(previewIds[previewIds.length - 1], true);
    expect(vm.visibleSelectedIds).toEqual(previewIds);
    toggleShowAll(vm, panel);
    vm.toggleSelectAll();
    expect(vm.selectedCount).toBe(8);
    toggleShowAll(vm, panel);
    await nextTick();
    expect(vm.visibleSelectedIds).toEqual(previewIds);
    vm.toggleSelectAll();
    expect(vm.selectedCount).toBe(0);
    expect(vm.selectedIds.size).toBe(8 - previewIds.length);
    toggleShowAll(vm, panel);
    vm.toggleSelectAll();
    toggleShowAll(vm, panel);
    await vm.confirmBatchDelete();
    expect(vi.mocked(remove).mock.calls.map(([id]) => id)).toEqual(previewIds);
  });
});

describe("group eligibility", () => {
  it("reveals an existing seventh selection when the sidebar mounts", async () => {
    const list = seed("project");
    store.activeId = list[6].id;
    const vm = mountSidebar();
    expect(vm.expandedAllProjects.size).toBe(1);
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
    toggleShowAll(vm, "project");
    vm.showArchived = true;
    await nextTick();
    vm.showArchived = false;
    await nextTick();
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
  });

  it("reveals a Bot selection when its Bot definition arrives late", async () => {
    const list = seed("bot");
    store.settings!.bots = [];
    store.activeId = list[6].id;
    const vm = mountSidebar();
    expect(vm.expandedAllBotIds.size).toBe(0);
    store.settings!.bots = [bot()];
    await nextTick();
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
  });

  it("keeps pins first inside their project folder and excludes archived, empty, Bot, and other-project items from rank", async () => {
    const list = seed("project");
    for (const m of [
      meta("pinned", { pinned: true }), meta("archived", { archived: true }),
      meta("empty", { title: "新对话" }), meta("bot-chat", { botId: "bot" }),
      meta("other", { cwd: "/other" }),
    ]) store.metas[m.id] = m;
    store.activeId = list[4].id;
    const vm = mountSidebar();
    expect(vm.expandedAllProjects.size).toBe(0);
    expect(ids(vm.visibleMetas)).toEqual(["other", "pinned", ...ids(list.slice(0, 5))]);
    await select("pinned");
    await nextTick();
    expect(vm.expandedAllProjects.size).toBe(0);
    await select(list[6].id);
    await nextTick();
    expect(vm.expandedAllProjects.has("/project")).toBe(true);
  });

  it("counts Bot pins first but excludes archived, empty, and other-Bot items", async () => {
    const list = seed("bot", 6);
    store.metas.pinned = meta("pinned", { botId: "bot", pinned: true, updatedAt: 1 });
    store.metas.archived = meta("archived", { botId: "bot", archived: true });
    store.metas.empty = meta("empty", { botId: "bot", title: "新对话" });
    store.metas.other = meta("other", { botId: "other" });
    store.activeId = list[4].id;
    const vm = mountSidebar();
    expect(vm.expandedAllBotIds.size).toBe(0);
    expect(ids(vm.visibleMetas)).toEqual(["pinned", ...ids(list.slice(0, 5))]);
    await select(list[5].id);
    await nextTick();
    expect(vm.expandedAllBotIds.has("bot")).toBe(true);
    expect(ids(vm.visibleMetas)).toEqual(["pinned", ...ids(list)]);
  });

  it.each<Panel>(["project", "bot"])("does not reveal an archived active item in %s", (panel) => {
    const list = seed(panel);
    store.activeId = list[6].id;
    store.metas[list[6].id].archived = true;
    const vm = mountSidebar();
    expect(showingAll(vm, panel)).toBe(false);
    expect(ids(vm.visibleMetas)).not.toContain(list[6].id);
  });

  it("preserves Space session eligibility, newest-first order, and preview toggles", () => {
    const sessions = Array.from({ length: 8 }, (_, i) => ({ id: `session-${i}`, name: `Topic ${i}`, createdAt: 0, updatedAt: i }));
    const sp: Space = {
      id: "space", name: "Space", memberBotIds: [], createdAt: 0, updatedAt: 0, status: "idle",
      sessions: [...sessions, { id: "empty", name: "会话 9", createdAt: 0, updatedAt: 99 },
        { id: "archived", name: "Archived", archived: true, createdAt: 0, updatedAt: 100 }],
    };
    const vm = mountSidebar();
    const ordered = [...sessions].reverse();
    expect(vm.activeSpaceSessions(sp)).toEqual(ordered);
    for (let i = 0; i < 2; i++) {
      expect(vm.visibleActiveSpaceSessions(sp)).toEqual(ordered.slice(0, 6));
      vm.toggleSpaceShowAll(sp.id);
      expect(vm.visibleActiveSpaceSessions(sp)).toEqual(ordered);
      vm.toggleSpaceShowAll(sp.id);
    }
  });
});

describe("Bot groups and archive view", () => {
  it("drops every row of a collapsed Bot group", async () => {
    const list = seed("bot", 3);
    const vm = mountSidebar();
    expect(ids(vm.visibleMetas)).toEqual(ids(list));
    vm.onBotExpand([]);
    await nextTick();
    expect(vm.visibleMetas).toEqual([]);
  });

  it("keeps archived Bot sessions out of the lists and groups them in the archive view", async () => {
    store.navMode = "bot";
    store.metas = {
      live: meta("live", { botId: "bot", updatedAt: 30 }),
      archived: meta("archived", { botId: "bot", archived: true, updatedAt: 20 }),
      orphan: meta("orphan", { botId: "gone", botName: "Gone", archived: true, updatedAt: 10 }),
    };
    const vm = mountSidebar();
    expect(vm.archivedBotCount).toBe(2);
    expect(vm.botItems.map((i) => i.key)).toEqual(["live"]);
    expect(ids(vm.visibleMetas)).toEqual(["live"]);

    vm.showArchivedBots = true;
    await nextTick();
    expect(vm.archivedBotGroups.map((g) => g.botId)).toEqual(["bot", "gone"]);
    expect(vm.archivedBotGroups.map((g) => g.deleted)).toEqual([false, true]);
    expect(vm.archivedBotItems.map((i) => [i.key, (i as unknown as { group?: string }).group])).toEqual([
      ["archived", "已归档"],
      ["orphan", "已归档"],
    ]);
    // Rows of a deleted Bot stay visible in the archive view but stay out of the selection scope.
    expect(ids(vm.visibleMetas)).toEqual(["archived"]);
  });

  it("previews six rows per Bot and keeps the rest behind a more item", async () => {
    const list = seed("bot", 8);
    const vm = mountSidebar();
    const more = vm.botItems[vm.botItems.length - 1] as unknown as {
      key: string; class: string; group?: string;
      "data-more-group": string; "data-more-expanded": boolean; "data-more-remaining": number;
    };
    expect(vm.botItems.map((i) => i.key)).toEqual([...ids(list.slice(0, 6)), "__bot_more__:bot"]);
    expect(more.class).toBe("xc-conv-more-item");
    expect(more.group).toBe("bot");
    expect(more["data-more-group"]).toBe("bot");
    expect(more["data-more-expanded"]).toBe(false);
    expect(more["data-more-remaining"]).toBe(2);
    expect(vm.renderConvRow(more as unknown as ConversationItemType).children[0].children).toBe("展开全部 (还有 2 条)");

    vm.onBotActiveChange("__bot_more__:bot");
    await nextTick();
    expect(vm.botItems.map((i) => i.key)).toEqual([...ids(list), "__bot_more__:bot"]);
    expect(vm.renderConvRow(vm.botItems[vm.botItems.length - 1] as unknown as ConversationItemType).children[0].children).toBe("收起");
  });

  it("keeps an empty Bot group header behind a hidden row", async () => {
    store.navMode = "bot";
    store.settings!.bots = [bot()];
    const vm = mountSidebar();
    expect(vm.botGroupKeys).toEqual(["bot"]);
    expect(vm.botItems.map((i) => i.key)).toEqual(["__bot_empty__:bot"]);
    expect(vm.botItems[0].class).toBe("xc-conv-empty-item");
    expect(vm.renderConvRow(vm.botItems[0]).type).toBe("span");

    vm.onBotActiveChange("__bot_empty__:bot");
    await nextTick();
    expect(openBotChat).not.toHaveBeenCalled();
    expect(select).not.toHaveBeenCalled();
  });

  it("persists collapsed Bot groups across mounts", async () => {
    seed("bot", 2);
    const vm = mountSidebar();
    expect(vm.expandedBotKeys).toEqual(["bot"]);
    vm.onBotExpand([]);
    await nextTick();
    expect(vm.expandedBotKeys).toEqual([]);
    expect(JSON.parse(storage.get("x-chat.collapsedBots") ?? "[]")).toEqual(["bot"]);

    const reopened = mountSidebar();
    expect(reopened.expandedBotKeys).toEqual([]);
    reopened.onBotExpand(["bot"]);
    await nextTick();
    expect(reopened.expandedBotKeys).toEqual(["bot"]);
    expect(JSON.parse(storage.get("x-chat.collapsedBots") ?? "[]")).toEqual([]);
  });
});

describe("rows whose Bot was deleted", () => {
  const orphan = () => meta("orphan", { botId: "gone", botName: "Gone", archived: true });
  const item = (m: Meta) => ({ key: m.id, label: m.title, "data-meta": m }) as unknown as ConversationItemType;

  it("renders the row as disabled", () => {
    const m = orphan();
    store.metas = { [m.id]: m };
    const vm = mountSidebar();
    expect(vm.isRowDisabled(m)).toBe(true);
    const vnode = vm.renderConvRow(item(m));
    expect(vnode.props["data-disabled"]).toBe("true");
    expect(vnode.props["aria-disabled"]).toBe("true");
  });

  it("offers only delete and blocks opening, restoring, and selecting", async () => {
    const m = orphan();
    store.navMode = "bot";
    store.metas = { [m.id]: m };
    const vm = mountSidebar();
    const menu = vm.menuFor(item(m));
    expect(menu.items.map((i) => i.key)).toEqual(["delete"]);

    menu.onClick({ key: "archive" });
    await vm.toggleArchive(m);
    expect(setArchived).not.toHaveBeenCalled();

    vm.onBotActiveChange(m.id);
    await nextTick();
    expect(select).not.toHaveBeenCalled();

    vm.enterSelectMode();
    vm.toggleItemSelected(m.id);
    expect(vm.selectedCount).toBe(0);
  });
});

describe("Space archive view", () => {
  const session = (id: string, extra: Partial<SpaceSession> = {}): SpaceSession =>
    ({ id, name: id, createdAt: 0, updatedAt: 1, ...extra });
  const space = (id: string, extra: Partial<Space> = {}): Space => ({
    id, name: id, memberBotIds: [], createdAt: 0, updatedAt: 0, status: "idle", sessions: [], ...extra,
  });

  it("lists only live sessions in a space and moves archived ones into the archive view", async () => {
    store.navMode = "space";
    const live = space("live", {
      sessions: [session("s1", { name: "Live", updatedAt: 5 }), session("s2", { name: "Old", archived: true, updatedAt: 9 })],
    });
    const old = space("old", { archived: true, sessions: [session("s3", { name: "Kept", updatedAt: 3 })] });
    store.spaces = { live, old };
    const vm = mountSidebar();

    expect(vm.visibleSpaces.map((sp) => sp.id)).toEqual(["live"]);
    expect(vm.activeSpaceSessions(live).map((s) => s.id)).toEqual(["s1"]);
    expect(vm.archivedSpaceBadgeCount).toBe(2);

    vm.showArchivedSpaces = true;
    await nextTick();
    expect(vm.visibleSpaces.map((sp) => sp.id)).toEqual(["live", "old"]);
    expect(vm.visibleArchivedViewSessions(live).map((s) => s.id)).toEqual(["s2"]);
    expect(vm.visibleArchivedViewSessions(old).map((s) => s.id)).toEqual(["s3"]);
  });

  it("ignores restore requests for a space that no longer exists", () => {
    const vm = mountSidebar();
    vm.onRestoreSpaceSession("gone", "s1");
    expect(archiveSpaceSession).not.toHaveBeenCalled();
  });
});

describe("Space session status and actions", () => {
  const session: SpaceSession = { id: "s1", name: "Topic", createdAt: 0, updatedAt: 1 };
  const space = (extra: Partial<Space> = {}): Space => ({
    id: "sp1", name: "Space", memberBotIds: [], createdAt: 0, updatedAt: 0, status: "idle", sessions: [session], ...extra,
  });
  const member = (extra: Partial<SpaceMemberLive> = {}): SpaceMemberLive => ({
    botId: "bot", botName: "Bot", agentId: "agent", agentName: "Agent", isLead: true, status: "idle", ...extra,
  });
  const findAll = (node: any, cls: string): any[] => {
    if (!node || typeof node !== "object") return [];
    const own = node.props?.class;
    const classes = Array.isArray(own) ? own.join(" ") : String(own ?? "");
    const here = classes.split(/\s+/).includes(cls) ? [node] : [];
    const kids = Array.isArray(node.children) ? node.children : [];
    return [...here, ...kids.flatMap((k: any) => findAll(k, cls))];
  };

  it("classifies need, run, err, unseen, and done for space sessions", () => {
    const vm = mountSidebar();
    expect(vm.spaceSessionStatusKind(session)).toBe("done");

    store.spaceMembers.s1 = [member({ status: "running" })];
    expect(vm.spaceSessionStatusKind(session)).toBe("run");

    store.spaceMembers.s1 = [member({ status: "running", pending: 1 })];
    expect(vm.spaceSessionStatusKind(session)).toBe("need");

    store.spaceMembers.s1 = [member({ status: "error" })];
    expect(vm.spaceSessionStatusKind(session)).toBe("err");

    store.spaceMembers.s1 = [];
    store.spaceOutcome.s1 = "unseen";
    expect(vm.spaceSessionStatusKind(session)).toBe("unseen");

    store.spaceOutcome.s1 = "done";
    expect(vm.spaceSessionStatusKind(session)).toBe("done");
  });

  it("stacks running and connecting bots by botId and falls back to time when idle", () => {
    store.settings!.bots = [
      { id: "lead", avatar: "lead-bot-avatar" },
      { id: "b2", avatar: "b2-avatar" },
    ] as unknown as Bot[];
    store.spaceMembers.s1 = [
      member({ botId: "lead", botName: "Lead", isLead: true, status: "running" }),
      member({ botId: "b2", botName: "Worker", isLead: false, status: "connecting" }),
      member({ botId: "b2", botName: "Worker", isLead: false, status: "running" }),
      member({ botId: "idle-bot", botName: "Idle", isLead: false, status: "idle" }),
    ];
    const sp = space({ leaderAvatar: "leader-custom-avatar" });
    const vm = mountSidebar();

    const avatars = vm.spaceSessionActiveAvatars(sp, session);
    expect(avatars.map((a) => a.botId)).toEqual(["lead", "b2"]);
    expect(avatars[0].avatar).toBe("leader-custom-avatar");
    expect(avatars[1].avatar).toBe("b2-avatar");

    const row = vm.renderSpaceSessionRow(sp, session);
    expect(findAll(row, "ss-avatars")).toHaveLength(1);
    expect(findAll(row, "ss-avatar-item")).toHaveLength(2);
    expect(findAll(row, "ss-time")).toHaveLength(0);
    expect(findAll(row, "ss-preview")).toHaveLength(0);
    expect(findAll(row, "ss-more-slot")).toHaveLength(1);

    store.spaceMembers.s1 = [member({ status: "idle" })];
    const idleRow = vm.renderSpaceSessionRow(sp, session);
    expect(findAll(idleRow, "ss-avatars")).toHaveLength(0);
    expect(findAll(idleRow, "ss-time")).toHaveLength(1);

    store.spaceMembers.s1 = [member({ status: "error" })];
    const errRow = vm.renderSpaceSessionRow(sp, session);
    expect(findAll(errRow, "is-err")).toHaveLength(1);
    expect(findAll(errRow, "ss-time")).toHaveLength(0);

    store.spaceMembers.s1 = [];
    store.spaceOutcome.s1 = "unseen";
    const unseenRow = vm.renderSpaceSessionRow(sp, session);
    expect(findAll(unseenRow, "is-unseen")).toHaveLength(1);
    expect(findAll(unseenRow, "ss-time")).toHaveLength(0);
    delete store.spaceOutcome.s1;
  });

  it("handles keyboard Enter only on the row itself and toggles the ellipsis menu cleanly", () => {
    const sp = space();
    store.spaces.sp1 = sp;
    vi.mocked(selectSpaceSession).mockClear();
    const vm = mountSidebar();
    const row = vm.renderSpaceSessionRow(sp, session);
    const moreBtn = findAll(row, "ss-more-btn")[0];
    expect(moreBtn).toBeTruthy();

    // Enter originating from the nested ellipsis button must not hijack focus or select the session.
    const nestedEnter = { key: "Enter", target: moreBtn, currentTarget: row, preventDefault: vi.fn() } as unknown as KeyboardEvent;
    row.props.onKeydown(nestedEnter);
    expect(nestedEnter.preventDefault).not.toHaveBeenCalled();
    expect(selectSpaceSession).not.toHaveBeenCalled();

    // Enter on the row itself selects the session.
    const selfEnter = { key: "Enter", target: row, currentTarget: row, preventDefault: vi.fn() } as unknown as KeyboardEvent;
    row.props.onKeydown(selfEnter);
    expect(selfEnter.preventDefault).toHaveBeenCalled();
    expect(selectSpaceSession).toHaveBeenCalledWith("sp1", "s1");

    // Ellipsis button stops pointerdown so clicking it while open closes instead of reopening.
    const pdEvt = { stopPropagation: vi.fn() } as unknown as PointerEvent;
    moreBtn.props.onPointerdown(pdEvt);
    expect(pdEvt.stopPropagation).toHaveBeenCalled();

    const btnClick = {
      stopPropagation: vi.fn(),
      currentTarget: { getBoundingClientRect: () => ({ right: 200, bottom: 100 }) },
    } as unknown as MouseEvent;
    moreBtn.props.onClick(btnClick);
    expect(vm.ssMenu.open).toBe(true);
    moreBtn.props.onClick(btnClick);
    expect(vm.ssMenu.open).toBe(false);
  });

  it("opens the context menu and routes rename, archive, and delete actions", () => {
    const sp = space();
    store.spaces.sp1 = sp;
    const vm = mountSidebar();
    const evt = { preventDefault: vi.fn(), stopPropagation: vi.fn(), clientX: 120, clientY: 80 } as unknown as MouseEvent;

    vm.onSpaceSessionContextMenu(sp, session, evt);
    expect(evt.preventDefault).toHaveBeenCalled();
    expect(vm.ssMenu.open).toBe(true);
    expect(vm.ssMenu.sessionId).toBe("s1");
    expect(String(vm.renderSpaceSessionRow(sp, session).props.class)).toContain("is-menu-open");

    vm.onSpaceSessionMenuAction("delete");
    expect(vm.ssMenu.open).toBe(false);
    expect(vm.spaceSessionToDelete).toEqual({ spaceId: "sp1", sessionId: "s1", name: "Topic" });

    vm.ssMenu.open = true;
    vm.onSpaceSessionMenuAction("archive");
    expect(vm.spaceSessionToArchive).toEqual({ spaceId: "sp1", sessionId: "s1", name: "Topic" });

    vm.ssMenu.open = true;
    vm.onSpaceSessionMenuAction("rename");
    expect(vm.ssMenu.open).toBe(false);
    expect(vm.spaceSessionToRename).toEqual({ spaceId: "sp1", sessionId: "s1", name: "Topic" });
    expect(vm.sessionRenameDraft).toBe("Topic");
  });

  it("renames the space session with a trimmed draft and skips blank names", async () => {
    const sp = space();
    store.spaces.sp1 = sp;
    const vm = mountSidebar();
    vm.onSpaceSessionContextMenu(sp, session, { preventDefault() {}, stopPropagation() {}, clientX: 0, clientY: 0 } as unknown as MouseEvent);
    vm.onSpaceSessionMenuAction("rename");

    vm.sessionRenameDraft = "   新会话名   ";
    await vm.confirmRenameSpaceSession();
    expect(renameSpaceSession).toHaveBeenCalledWith("sp1", "s1", "新会话名");
    expect(vm.spaceSessionToRename).toBeNull();

    vi.mocked(renameSpaceSession).mockClear();
    vm.spaceSessionToRename = { spaceId: "sp1", sessionId: "s1", name: "Topic" };
    vm.sessionRenameDraft = "   ";
    await vm.confirmRenameSpaceSession();
    expect(renameSpaceSession).not.toHaveBeenCalled();
  });

  it("hides status pills and badges on hover while keeping the 26px slot geometry", async () => {
    const { readFileSync } = await import("node:fs");
    const { resolve } = await import("node:path");
    const sidebarSource = readFileSync(resolve(import.meta.dirname, "AppSidebar.vue"), "utf8");
    const overridesCss = readFileSync(resolve(import.meta.dirname, "../styles/overrides.css"), "utf8");
    expect(sidebarSource).not.toContain("top-[50%_-_3px]");
    expect(sidebarSource).not.toContain("st-pill");
    expect(overridesCss).toContain(".conv-badge-wrap");
    expect(overridesCss).toMatch(/\.ss-row:hover \.ss-rest/);
    expect(overridesCss).toContain(".ss-row:has(.ss-more-btn:focus-visible)");
  });
});

describe("command menu and notifications", () => {
  const session = (id: string, extra: Partial<SpaceSession> = {}): SpaceSession =>
    ({ id, name: id, createdAt: 0, updatedAt: 1, ...extra });
  const space = (id: string, extra: Partial<Space> = {}): Space => ({
    id, name: id, memberBotIds: [], createdAt: 0, updatedAt: 0, status: "idle", sessions: [], ...extra,
  });
  const pick = (list: CommandItem[], value: string) => {
    const item = list.find((it) => it.value === value);
    if (!item) throw new Error(`missing command ${value}`);
    return item;
  };

  it("lists chat sessions with actions, tabs, suggestions and shortcuts", async () => {
    const list = seed("project", 3);
    store.metas[list[0].id].archived = true;
    const vm = mountSidebar();
    expect(vm.commandSessions.map((it) => [it.value, it.group])).toEqual([
      ["conv:project-1", "project"],
      ["conv:project-2", "project"],
      ["conv:project-3", "project"],
    ]);
    expect(vm.commandSessions[0].description).toBe("已归档 · project · Agent");
    expect(vm.commandSuggestions).toEqual(vm.commandSessions.map((it) => it.value));
    expect(vm.commandItems.map((it) => it.value)).toEqual([
      ...vm.commandSessions.map((it) => it.value),
      ...vm.commandActions.map((it) => it.value),
    ]);

    vm.commandTab = "session";
    await nextTick();
    expect(vm.commandItems).toEqual(vm.commandSessions);
    vm.commandTab = "action";
    await nextTick();
    expect(vm.commandItems).toEqual(vm.commandActions);

    pick(vm.commandActions, "act:new-chat").onSelect?.();
    expect(newConversation).toHaveBeenCalled();
    pick(vm.commandActions, "act:settings").onSelect?.();
    expect(store.settingsOpen).toBe(true);
    pick(vm.commandActions, "act:archive-view").onSelect?.();
    await nextTick();
    expect(vm.showArchived).toBe(true);
    expect(pick(vm.commandActions, "act:archive-view").label).toBe("返回列表");
    pick(vm.commandActions, "act:mode-bot").onSelect?.();
    expect(setNavMode).toHaveBeenCalledWith("bot");
  });

  it("groups Bot sessions by Bot and disables rows whose Bot was deleted", () => {
    store.navMode = "bot";
    store.metas = {
      live: meta("live", { botId: "bot", updatedAt: 30 }),
      orphan: meta("orphan", { botId: "gone", botName: "Gone", updatedAt: 20 }),
    };
    const vm = mountSidebar();
    expect(vm.commandSessions.map((it) => [it.value, it.group, it.disabled])).toEqual([
      ["conv:live", "bot", false],
      ["conv:orphan", "Gone", true],
    ]);
    expect(vm.commandActions.map((it) => it.value)).toEqual([
      "act:new-bot", "act:archive-view", "act:settings", "act:theme",
      "act:mode-chat", "act:mode-space",
    ]);
    pick(vm.commandActions, "act:new-bot").onSelect?.();
    expect(openBots).toHaveBeenCalledWith();
  });

  it("lists space sessions grouped by space and opens the picked one", () => {
    store.navMode = "space";
    store.spaces = {
      sp: space("sp", {
        name: "Space",
        sessions: [session("s1", { name: "Topic", updatedAt: 2 }), session("s2", { name: "Old", archived: true, updatedAt: 1 })],
      }),
    };
    const vm = mountSidebar();
    expect(vm.commandSessions.map((it) => [it.value, it.group, it.icon])).toEqual([
      ["space:sp:s1", "Space", "lucide:hash"],
      ["space:sp:s2", "Space", "lucide:archive"],
    ]);
    vm.commandSessions[0].onSelect?.();
    expect(selectSpaceSession).toHaveBeenCalledWith("sp", "s1");
    pick(vm.commandActions, "act:new-space").onSelect?.();
    expect(openSpaceDialog).toHaveBeenCalledWith(null);
  });
});

describe("stacked sticky project folders and sections", () => {
  it("stacks every folder directly below 工作目录 and docks 最近 beneath all folders", async () => {
    store.navMode = "chat";
    store.metas = {
      a: meta("a", { cwd: "/a", updatedAt: 30 }),
      b: meta("b", { cwd: "/b", updatedAt: 20 }),
      c: meta("c", { cwd: "/c", updatedAt: 10 }),
      r: meta("r", { cwd: "", updatedAt: 5 }),
    };
    const vm = mountSidebar();
    vm.chatScrollHeight = 700;
    await nextTick();

    expect(vm.projectGroupKeys).toEqual(["/a", "/b", "/c"]);
    expect(vm.folderStickyTop(0)).toBe(26);
    expect(vm.folderStickyTop(1)).toBe(56);
    expect(vm.folderStickyTop(2)).toBe(86);
    expect(vm.recentStickyTop).toBe(116);

    // Collapsing 工作目录 brings 最近 right beneath the 工作目录 header.
    vm.toggleSection("projects");
    await nextTick();
    expect(vm.recentStickyTop).toBe(26);
  });

  it("clamps overflowing folder tops on exact 30px steps when viewport is too short", async () => {
    store.navMode = "chat";
    for (let i = 0; i < 12; i++) {
      store.metas[`p${i}`] = meta(`p${i}`, { cwd: `/proj-${i}`, updatedAt: 100 - i });
    }
    const vm = mountSidebar();
    vm.chatScrollHeight = 400;
    await nextTick();

    // maxRecentTop = 400 - 26 - 112 = 262 -> 7 full folders fit (26 + 7*30 = 236).
    expect(vm.recentStickyTop).toBe(236);
    expect(vm.folderStickyTop(0)).toBe(26);
    expect(vm.folderStickyTop(6)).toBe(206);
    expect(vm.folderStickyTop(7)).toBe(206);
    expect(vm.folderStickyTop(11)).toBe(206);
  });

  it("toggles folder expansion on header click and builds per-folder flat item lists", async () => {
    const list = seed("project", 8);
    store.settings!.recentDirs = ["/empty"];
    const vm = mountSidebar();

    expect(vm.isProjectFolderExpanded("/project")).toBe(true);
    expect(vm.isProjectFolderExpanded("/empty")).toBe(false);
    expect(vm.projectFolderItemsMap.get("/project")?.map((it) => it.key)).toEqual([
      ...ids(list.slice(0, 6)),
      "__proj_more__:/project",
    ]);
    expect(vm.projectFolderItemsMap.get("/empty")).toEqual([]);

    // Clicking an empty project leaves it closed; clicking a populated one toggles it.
    vm.onProjectFolderClick("/empty");
    await nextTick();
    expect(vm.isProjectFolderExpanded("/empty")).toBe(false);

    vm.onProjectFolderClick("/project");
    await nextTick();
    expect(vm.isProjectFolderExpanded("/project")).toBe(false);
    vm.onProjectFolderClick("/project");
    await nextTick();
    expect(vm.isProjectFolderExpanded("/project")).toBe(true);
  });

  it("renders a green completion dot on the folder icon when the folder has unseen completed chats", async () => {
    store.navMode = "chat";
    store.metas = {
      done1: meta("done1", { cwd: "/alpha", updatedAt: 30 }),
      running1: meta("running1", { cwd: "/alpha", updatedAt: 20, status: "running" }),
      idle1: meta("idle1", { cwd: "/beta", updatedAt: 10 }),
    };
    store.turnOutcome = { done1: "unseen", running1: "unseen" };
    const vm = mountSidebar();

    expect(vm.projectCompletedCount("/alpha")).toBe(1);
    expect(vm.projectCompletedCount("/beta")).toBe(0);

    const alphaVnode = vm.renderProjectGroupLabel("/alpha");
    const alphaWrap = alphaVnode.children[0];
    expect(alphaWrap.props.class).toBe("xc-folder-ic-wrap");
    expect(alphaWrap.children[1]?.props?.class).toBe("xc-folder-done-dot");

    const betaVnode = vm.renderProjectGroupLabel("/beta");
    expect(betaVnode.children[0].children[1]).toBeNull();

    delete store.turnOutcome.done1;
    await nextTick();
    expect(vm.projectCompletedCount("/alpha")).toBe(0);
    expect(vm.renderProjectGroupLabel("/alpha").children[0].children[1]).toBeNull();
  });
});
