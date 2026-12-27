import { apply, emptyTranscript } from "./transcript";
import { setChatTabs } from "./chatTabs";
import { store } from "./store";
import type {
  Block,
  HostEvent,
  LiveState,
  Meta,
  RuntimeAdapter,
  RuntimeOverview,
  RuntimeProcess,
  Settings,
  Status,
} from "./types";

const initialParams = new URLSearchParams(window.location.search);
export const chatTabsDemoMode =
  initialParams.get("chatTabsDemo") === "1" || initialParams.get("relationDemo") === "1";

const historyEvents: Record<string, HostEvent[]> = {};
const ROOT_CWD = "/Users/carl/projects/vane";

const MODEL_OPTIONS = {
  id: "model",
  name: "模型",
  category: "model",
  type: "select" as const,
  currentValue: "claude-sonnet-4-6",
  options: [
    { value: "claude-sonnet-4-6", name: "Sonnet 4.6" },
    { value: "claude-opus-4-6", name: "Opus 4.6" },
  ],
};

function makeLive(status: Status, used: number): LiveState {
  return {
    status,
    agentInfo: { name: "Claude Code", version: "2.1.0" },
    capabilities: { loadSession: true, image: true, audio: false, embeddedContext: true, fork: true },
    modes: null,
    configOptions: [MODEL_OPTIONS],
    commands: null,
    usage: { costUsd: 0.38, contextWindow: { used, total: 200000 } },
    resumed: true,
  };
}

function makeMeta(id: string, title: string, createdAt: number, extra: Partial<Meta> = {}): Meta {
  return {
    id,
    title,
    agentId: "claude-code",
    agentName: "Claude Code",
    cwd: ROOT_CWD,
    createdAt,
    updatedAt: createdAt,
    status: "ready",
    acpSessionId: `sess-${id}`,
    ...extra,
  };
}

function turnEvents(turnId: string, userText: string, reply: string, t0: number): HostEvent[] {
  return [
    {
      type: "user_message",
      id: turnId,
      t: t0,
      blocks: [{ type: "text", text: userText }],
      agentId: "claude-code",
      agentName: "Claude Code",
    } as HostEvent,
    { type: "message_delta", t: t0 + 600, text: reply } as HostEvent,
    { type: "turn_end", t: t0 + 3200, stopReason: "end_turn", durationMs: 2600 } as HostEvent,
  ];
}

function seedConversation(meta: Meta, turns: HostEvent[][], liveStatus: Status = "ready") {
  store.metas[meta.id] = meta;
  historyEvents[meta.id] = turns.flat();
  const tr = emptyTranscript();
  apply(tr, historyEvents[meta.id]);
  store.transcripts[meta.id] = tr;
  store.lives[meta.id] = makeLive(liveStatus, 28000 + turns.length * 14000);
}

function mockReply(text: string): string {
  if (/退避|jitter|间隔/i.test(text)) {
    return "建议用 **full jitter**：`sleep = random(0, min(cap, base * 2^attempt))`，`base = 500ms`、`cap = 30s`，最多重试 8 次。Stripe 的 `Stripe-Signature` 时间戳容差保持在 5 分钟以内即可。";
  }
  return `（演示回复）已收到「${text.slice(0, 40)}」。这是本地模拟的流式回答，用来验证多会话标签切换、新开与关闭时界面状态是否连贯。`;
}

const mockAdapters: RuntimeAdapter[] = [
  {
    key: "adapter-claude-vane",
    agentId: "claude-code",
    agentName: "Claude Code",
    cwd: ROOT_CWD,
    command: "claude --acp",
    pid: 48301,
    startedAt: Date.now() - 3_600_000,
    users: 2,
    idle: false,
    sessionKeys: ["c-stripe", "c-queue"],
    cpuPercent: 4.8,
    memoryKb: 312_400,
  },
  {
    key: "adapter-claude-landing",
    agentId: "claude-code",
    agentName: "Claude Code",
    cwd: "/Users/carl/projects/landing",
    command: "claude --acp",
    pid: 48102,
    startedAt: Date.now() - 7_200_000,
    users: 0,
    idle: true,
    sessionKeys: ["c-landing"],
    cpuPercent: 0,
    memoryKb: 186_800,
  },
];

const mockProcesses: RuntimeProcess[] = [
  {
    pid: 48377,
    ppid: 48301,
    ownerKind: "adapter",
    ownerId: "adapter-claude-vane",
    sessionKey: "c-queue",
    name: "node",
    command: "node ./node_modules/.bin/vitest run --watch",
    cpuPercent: 11.6,
    memoryKb: 428_900,
    elapsedSec: 145,
  },
  {
    pid: 48214,
    ppid: 48210,
    ownerKind: "sidecar",
    ownerId: "sidecar",
    name: "mcp-bridge",
    command: "node sidecar/mcp-bridge.mjs",
    memoryKb: 26_400,
    internal: true,
  },
];

function buildMockRuntimeOverview(): RuntimeOverview {
  return {
    capturedAt: Date.now(),
    sidecarPid: 48210,
    sidecarAlive: true,
    sidecarMemoryKb: 96_400,
    sidecarCpuPercent: 1.2,
    adapters: mockAdapters.map((a) => ({ ...a, sessionKeys: [...a.sessionKeys] })),
    terminals: [],
    processes: mockProcesses.map((p) => ({ ...p })),
    btwThreads: [],
    activeInstalls: [],
    activeJobs: [],
  };
}

async function handleMockCall(method: string, args: unknown[]): Promise<unknown> {
  if (method === "Bootstrap") return store.boot;
  if (method === "RuntimeOverview") return buildMockRuntimeOverview();
  if (method === "ReclaimIdleAdapter") {
    const key = String(args[0]);
    const idx = mockAdapters.findIndex((a) => a.key === key);
    if (idx >= 0) mockAdapters.splice(idx, 1);
    return null;
  }
  if (method === "KillRuntimeProcess") {
    const pid = Number(args[0]);
    const idx = mockProcesses.findIndex((p) => p.pid === pid);
    if (idx >= 0) mockProcesses.splice(idx, 1);
    return null;
  }
  if (method === "Open") {
    const id = String(args[0]);
    return {
      meta: store.metas[id],
      events: historyEvents[id] ?? [],
      live: store.lives[id] ?? makeLive("ready", 32000),
      epoch: "relation-demo",
      revision: 1,
    };
  }
  if (method === "Connect") {
    const id = String(args[0]);
    return store.lives[id] ?? makeLive("ready", 32000);
  }
  if (method === "BtwOpen") {
    const parentId = String(args[0]);
    const parent = store.metas[parentId];
    const id = `btw-${Date.now().toString(36)}`;
    const meta = makeMeta(id, "旁聊", Date.now(), {
      ephemeral: true,
      btwParentId: parentId,
      cwd: parent?.cwd || ROOT_CWD,
      acpSessionId: `sess-${id}`,
    });
    store.metas[id] = meta;
    historyEvents[id] = [];
    return meta;
  }
  if (method === "ForkConversation") {
    const [sourceId, turnId] = [String(args[0]), String(args[1])];
    const source = store.metas[sourceId];
    const id = `fork-${Date.now().toString(36)}`;
    const meta = makeMeta(id, `${source?.title || "对话"}（分叉）`, Date.now(), {
      forkedFrom: sourceId,
      forkedFromTurnId: turnId,
      cwd: source?.cwd || ROOT_CWD,
    });
    const events = historyEvents[sourceId] ?? [];
    let cut = 0;
    let seenTarget = false;
    for (let i = 0; i < events.length; i++) {
      const ev = events[i];
      if (ev.type === "user_message") {
        if (seenTarget) break;
        if (ev.id === turnId) seenTarget = true;
      }
      cut = i + 1;
      if (ev.type === "turn_end" && seenTarget) break;
    }
    historyEvents[id] = [...events.slice(0, cut)];
    const tr = emptyTranscript();
    apply(tr, historyEvents[id]);
    store.transcripts[id] = tr;
    store.lives[id] = makeLive("ready", 36000);
    return meta;
  }
  if (method === "Send") {
    const [id, blocks] = [String(args[0]), (args[1] ?? []) as Block[]];
    const text = blocks
      .filter((b): b is Block & { type: "text"; text: string } => b.type === "text")
      .map((b) => b.text)
      .join(" ")
      .trim() || "继续";
    const t0 = Date.now();
    const turnId = `u-${t0.toString(36)}`;
    const userEv = {
      type: "user_message",
      id: turnId,
      t: t0,
      blocks: [{ type: "text", text }],
      agentId: "claude-code",
      agentName: "Claude Code",
    } as HostEvent;
    historyEvents[id] = [...(historyEvents[id] ?? []), userEv];
    if (!store.transcripts[id]) store.transcripts[id] = emptyTranscript();
    apply(store.transcripts[id], [userEv]);
    if (store.lives[id]) store.lives[id].status = "running";
    window.setTimeout(() => {
      const endEvents = [
        { type: "message_delta", t: Date.now(), text: mockReply(text) } as HostEvent,
        { type: "turn_end", t: Date.now(), stopReason: "end_turn", durationMs: 1400 } as HostEvent,
      ];
      historyEvents[id] = [...(historyEvents[id] ?? []), ...endEvents];
      if (store.transcripts[id]) apply(store.transcripts[id], endEvents);
      if (store.lives[id]) store.lives[id].status = "ready";
    }, 900);
    return null;
  }
  if (method === "Cancel") {
    const id = String(args[0]);
    if (store.lives[id]) store.lives[id].status = "ready";
    return null;
  }
  if (method === "Archive" || method === "SetArchived") {
    const [id, archived] = [String(args[0]), Boolean(args[1])];
    if (store.metas[id]) store.metas[id].archived = archived;
    return store.metas[id] ?? null;
  }
  if (method === "Pin") {
    const [id, pinned] = [String(args[0]), Boolean(args[1])];
    if (store.metas[id]) store.metas[id].pinned = pinned;
    return store.metas[id] ?? null;
  }
  if (method === "Rename") {
    const [id, title] = [String(args[0]), String(args[1])];
    if (store.metas[id]) store.metas[id].title = title;
    return store.metas[id] ?? null;
  }
  if (method === "GetSettings") return store.settings;
  if (method === "Agents") return store.agents;
  if (method.startsWith("List") || method.startsWith("Search")) return [];
  return {};
}

export function initChatTabsDemo(): void {
  const params = new URLSearchParams(window.location.search);
  const initialTheme = params.get("theme") === "dark" ? "dark" : "light";

  const settings: Settings = {
    theme: initialTheme,
    themeBackground: "solid",
    sendKey: "enter",
    autoAllow: false,
    notifyNeedYou: true,
    notifyTurnDone: true,
    notifySound: false,
    notifyInApp: true,
    defaultAgent: "claude-code",
    recentDirs: [ROOT_CWD, "/Users/carl/projects/landing"],
    pinnedProjects: [ROOT_CWD],
    agents: {},
    customAgents: null,
  };

  const base = 1767200000000;

  const rootTurns = [
    turnEvents(
      "t-pay-1",
      "梳理一下现在支付回调和重试的整体链路，列出风险点",
      "我把入口、验签、业务处理和重试队列串了一遍，主要有三个风险点：\n\n1. **重试风暴**：上游 500 后直接固定 1s 重试，大促时容易把回调通道打满。\n2. **幂等粒度**：目前按 `payment_intent.id` 去重，同一笔支付的多次 `charge.updated` 会互相覆盖。\n3. **优雅停机**：滚动发布时正在处理的回调会被直接断开，缺少 drain 逻辑。\n\n建议先把验签和重试策略独立成模块，再逐个方案对比。",
      base + 3600_000,
    ),
    turnEvents(
      "t-pay-2",
      "先把 Stripe webhook 重试验证和签名校验拆出来看看",
      "拆出来的结构如下，`verifyAndParse` 只负责签名与时间戳容差，重试策略交给独立的 `RetryPolicy`：\n\n```ts\nexport function verifyAndParse(rawBody: string, signature: string, secret: string) {\n  const event = stripe.webhooks.constructEvent(rawBody, signature, secret, 300);\n  return event;\n}\n```\n\n可以从这里分叉，分别验证 **指数退避** 和 **队列幂等消费** 两条路线，主会话保持不变。",
      base + 7200_000,
    ),
    turnEvents(
      "t-pay-3",
      "优雅停机时正在处理的回调怎么收尾？",
      "建议在收到 `SIGTERM` 后先关闭 HTTP listener 停止接收新回调，再等待 `inflight` 计数归零（上限 25s），超时未完成的记录到补偿表由后台任务接管。",
      base + 10800_000,
    ),
  ];

  const root = makeMeta("c-pay", "支付链路重构（主会话）", base + 3600_000, { pinned: true });
  seedConversation(root, rootTurns);

  const stripeChild = makeMeta("c-stripe", "修复 Stripe 回调重试", base + 9000_000, {
    forkedFrom: "c-pay",
    forkedFromTurnId: "t-pay-2",
  });
  seedConversation(stripeChild, [
    rootTurns[0],
    rootTurns[1],
    turnEvents(
      "t-stripe-1",
      "基于第 2 轮拆出来的 RetryPolicy，改成指数退避 + full jitter",
      "已在新分支改好 `RetryPolicy`：默认 `base=500ms`、`cap=30s`，每次取 `random(0, min(cap, base * 2^attempt))`，并把重试次数和最终失败原因打到结构化日志里。\n\n```ts\nexport function backoffDelay(attempt: number, base = 500, cap = 30_000) {\n  const ceiling = Math.min(cap, base * 2 ** Math.min(attempt, 12));\n  return Math.floor(Math.random() * ceiling);\n}\n```\n\n你可以直接从左侧再点几个会话，顶部会同时保留多个打开的标签，随时一键切回来。",
      base + 9600_000,
    ),
  ]);

  const queueChild = makeMeta("c-queue", "替换为队列幂等消费", base + 10000_000, {
    forkedFrom: "c-pay",
    forkedFromTurnId: "t-pay-2",
  });
  seedConversation(queueChild, [
    rootTurns[0],
    rootTurns[1],
    turnEvents(
      "t-queue-1",
      "另一条路：回调只落库入队，消费端按 event.id + type 做幂等",
      "这个方案把接收耗时压到 5ms 以内。消费端用 `(event_id, event_type)` 唯一索引去重，正在压测 2000 QPS 下的堆积恢复情况…",
      base + 10400_000,
    ),
  ], "running");

  const logChild = makeMeta("c-raw-log", "回调原始报文落盘排查", base + 10600_000, {
    forkedFrom: "c-pay",
    forkedFromTurnId: "t-pay-1",
  });
  seedConversation(logChild, [
    rootTurns[0],
    turnEvents(
      "t-log-1",
      "单独验证一下回调原始 body 落盘后重放验签能不能过",
      "原始字节不变时重放验签通过；只要中间件提前做过 JSON 序列化，`constructEvent` 就会报签名不匹配。落盘务必保留 raw buffer。",
      base + 10800_000,
    ),
  ]);

  const testsGrand = makeMeta("c-tests", "补充并发重试测试", base + 11500_000, {
    forkedFrom: "c-stripe",
    forkedFromTurnId: "t-stripe-1",
  });
  seedConversation(testsGrand, [
    turnEvents(
      "t-tests-1",
      "从「修复 Stripe 回调重试」再分一层，专门补并发重试测试",
      "已补三组用例：并发 50 个相同 `event.id` 只触发一次业务写入、退避上限不超过 30s、进程重启后重试计数可恢复。",
      base + 11600_000,
    ),
  ]);

  const archivedFork = makeMeta("c-old-idea", "旧方案：定时器轮询", base + 5000_000, {
    forkedFrom: "c-pay",
    forkedFromTurnId: "t-pay-1",
    archived: true,
  });
  seedConversation(archivedFork, [
    turnEvents("t-old-1", "试试定时器轮询？", "轮询延迟较高，先归档保留参考。", base + 5200_000),
  ]);

  // Orphan forks: their common parent was deleted.
  const orphanA = makeMeta("c-orphan-a", "历史数据迁移：双写校验方案", base + 12000_000, {
    forkedFrom: "c-deleted-root",
    forkedFromTurnId: "t-del-2",
  });
  seedConversation(orphanA, [
    turnEvents(
      "t-orphan-a1",
      "父会话删掉之后，这个分叉还能继续推进吗？",
      "可以。父会话删除不会影响已打开的子会话标签，关闭标签本身也不会删除会话，左侧列表里仍然保留。",
      base + 12100_000,
    ),
  ]);
  const orphanB = makeMeta("c-orphan-b", "历史数据迁移：灰度回滚方案", base + 12200_000, {
    forkedFrom: "c-deleted-root",
    forkedFromTurnId: "t-del-2",
  });
  seedConversation(orphanB, [
    turnEvents("t-orphan-b1", "回滚方案补充按租户灰度开关", "按 `tenant_id` 一致性哈希切 5% 灰度，异常率超过阈值自动切回旧表。", base + 12300_000),
  ]);

  const landing = makeMeta("c-landing", "官网落地页视觉优化", base + 12500_000, {
    cwd: "/Users/carl/projects/landing",
  });
  seedConversation(landing, [
    turnEvents(
      "t-landing-1",
      "调整首屏标题层级和按钮对比度",
      "首屏主标题已加大到 56px，主按钮使用品牌色实心样式。试试右键顶部任意标签，可以关闭其他标签或关闭右侧标签。",
      base + 12600_000,
    ),
  ]);

  // Pre-seeded ephemeral btw threads (in memory only, never in sidebar).
  const btwStripe = makeMeta("btw-stripe", "旁聊：退避参数怎么定", base + 9700_000, {
    ephemeral: true,
    btwParentId: "c-stripe",
    acpSessionId: "sess-btw-stripe",
  });
  seedConversation(btwStripe, [
    turnEvents(
      "t-btw-1",
      "side 问一下：Stripe 官方建议的重试间隔是多少？别把这段写进主会话",
      "Stripe 官方 webhook 重试最长持续约 3 天，但我们业务内建议 **8 次以内、full jitter、上限 30s**，之后转人工补偿队列即可。这段结论只留在旁聊里。",
      base + 9750_000,
    ),
  ]);
  store.btwThreads["c-stripe"] = btwStripe.id;

  const btwPay = makeMeta("btw-pay", "旁聊：术语确认", base + 10900_000, {
    ephemeral: true,
    btwParentId: "c-pay",
    acpSessionId: "sess-btw-pay",
  });
  seedConversation(btwPay, [
    turnEvents("t-btw-pay-1", "btw，inflight 计数是指什么？", "就是当前已进入 handler、还没返回响应的回调请求数。", base + 10950_000),
  ]);
  store.btwThreads["c-pay"] = btwPay.id;

  store.agents = [
    {
      id: "claude-code",
      name: "Claude Code",
      description: "Claude Code via ACP",
      command: "claude",
      args: [],
      probe: "",
      available: true,
    },
  ];

  store.boot = {
    version: "relation-demo",
    platform: "darwin",
    mode: "web",
    home: "/Users/carl",
    settings,
    agents: store.agents,
    conversations: Object.values(store.metas).filter((m) => !m.ephemeral),
    nodeVersion: "v22.14.0",
  };
  store.settings = settings;
  store.navMode = "chat";
  store.currentCwd = ROOT_CWD;
  store.sidebarCollapsed = false;
  store.workspaceOpen = false;
  store.ready = true;

  const originalFetch = window.fetch.bind(window);
  window.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const match = url.match(/(?:^|\/)api\/call\/([^?]+)$/);
    if (!match) return originalFetch(input, init);
    let args: unknown[] = [];
    try {
      if (typeof init?.body === "string") args = JSON.parse(init.body);
    } catch {
      args = [];
    }
    try {
      const result = await handleMockCall(decodeURIComponent(match[1]), args);
      return new Response(JSON.stringify({ result }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    } catch (e) {
      return new Response(JSON.stringify({ error: e instanceof Error ? e.message : String(e) }), {
        status: 500,
        headers: { "content-type": "application/json" },
      });
    }
  }) as typeof window.fetch;

  const paramsTheme = params.get("theme");
  if (paramsTheme === "dark" || paramsTheme === "light") {
    localStorage.setItem("x-chat.theme", paramsTheme);
  }

  if (!localStorage.getItem("x-chat.openChatTabs.v1")) {
    setChatTabs([
      "c-pay",
    "c-stripe",
    "c-queue",
    "c-tests",
    "c-raw-log",
    "c-orphan-a",
      "c-landing",
    ]);
  }
  store.activeId = "c-stripe";
}
