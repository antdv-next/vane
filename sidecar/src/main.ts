/**
 * x-chat sidecar: the only place that speaks ACP.
 *
 * The Go host spawns `node sidecar.mjs` and talks NDJSON over stdio:
 *
 *   → {"id":1,"method":"open","params":{...}}
 *   ← {"id":1,"result":{...}}            or {"id":1,"error":{"message":"…","code":"…"}}
 *   ← {"method":"events","params":{"key":"…","events":[…]}}   (notifications)
 *
 * Every agent is driven through @cc-heart/acp-hub: the adapter packages give
 * the launch presets, core gives the typed session and event stream. One
 * agent process is shared by every conversation opened with the same launch
 * spec; a conversation maps to one ACP session, keyed by the host's id.
 *
 * stdout carries protocol frames only — logs go to stderr.
 */
import { randomBytes } from "node:crypto";
import { closeSync, existsSync, fstatSync, openSync, readdirSync, readSync, realpathSync, statSync } from "node:fs";
import { createServer } from "node:http";
import { homedir } from "node:os";
import { basename, delimiter, dirname, isAbsolute, join, resolve } from "node:path";
import { createInterface } from "node:readline";
import pkg from "../../package.json" with { type: "json" };
const { version } = pkg;
import {
  AcpAgentAdapter,
  AcpSession,
  AdapterError,
  type AgentCapabilities,
  type ContentBlock,
  type McpServer,
  type SessionEvent,
} from "@cc-heart/acp-hub-core";
import { CLAUDE_CODE_ACP_DEFAULT } from "@cc-heart/acp-hub-adapter-claude";
import { CODEX_ACP_DEFAULT } from "@cc-heart/acp-hub-adapter-codex";
import { OH_MY_PI_ACP_DEFAULT } from "@cc-heart/acp-hub-adapter-pi";

// ---------------------------------------------------------------- protocol

interface Request {
  id: number;
  method: string;
  params?: Record<string, unknown>;
}

export interface AgentLaunch {
  id: string;
  command: string;
  args?: string[];
  env?: Record<string, string>;
}

/** What the host needs to know about an agent before launching it. */
export interface AgentPreset {
  id: string;
  name: string;
  description: string;
  command: string;
  args: string[];
  /** Executable whose presence on PATH means the agent can run. */
  probe: string;
  loginCommand?: string;
  homepage: string;
}

function send(frame: unknown): void {
  process.stdout.write(`${JSON.stringify(frame)}\n`);
}

function notify(method: string, params: unknown): void {
  send({ method, params });
}

function log(level: string, message: string): void {
  process.stderr.write(`[sidecar] ${level} ${message}\n`);
}

// --------------------------------------------------- host calls (space tools)

interface HostCall {
  resolve: (value: unknown) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout;
}

const hostCalls = new Map<number, HostCall>();
let hostCallSeq = 0;

/**
 * Call the Go host and wait for its answer. Used by the MCP bridge because a
 * tool call needs a synchronous result (member exists? budget left?).
 */
function callHost(method: string, params: unknown, timeoutMs = 15000): Promise<unknown> {
  if (!process.stdout.writable) return Promise.reject(new Error("host channel closed"));
  const id = ++hostCallSeq;
  const { promise, resolve, reject } = Promise.withResolvers<unknown>();
  const timer = setTimeout(() => {
    hostCalls.delete(id);
    reject(new Error(`host timeout: ${method}`));
  }, timeoutMs);
  hostCalls.set(id, { resolve, reject, timer });
  send({ id, method, params });
  return promise;
}

function settleHostCall(frame: { id?: unknown; result?: unknown; error?: unknown }): void {
  if (typeof frame.id !== "number") return;
  const pending = hostCalls.get(frame.id);
  if (!pending) return;
  hostCalls.delete(frame.id);
  clearTimeout(pending.timer);
  if (frame.error) {
    let message = "host error";
    if (typeof frame.error === "object" && frame.error !== null && "message" in frame.error) {
      const raw = frame.error.message;
      message = typeof raw === "string" && raw ? raw : message;
    }
    pending.reject(new Error(message));
  } else {
    pending.resolve(frame.result);
  }
}

function rejectHostCalls(reason: string): void {
  for (const pending of hostCalls.values()) {
    clearTimeout(pending.timer);
    pending.reject(new Error(reason));
  }
  hostCalls.clear();
}

interface SpaceMcpBridge {
  url: string;
}

let spaceMcpBridge: SpaceMcpBridge | null = null;

// Each space session gets its own bearer token bound to its session key, so a
// compromised agent cannot post another member's key and spoof a handoff.
const spaceBridgeTokens = new Map<string, string>(); // token -> key
const spaceBridgeKeyTokens = new Map<string, string>(); // key -> token

function spaceBridgeToken(key: string): string {
  let token = spaceBridgeKeyTokens.get(key);
  if (!token) {
    token = randomBytes(24).toString("hex");
    spaceBridgeKeyTokens.set(key, token);
    spaceBridgeTokens.set(token, key);
  }
  return token;
}

function releaseSpaceBridgeToken(key: string): void {
  const token = spaceBridgeKeyTokens.get(key);
  if (token) {
    spaceBridgeKeyTokens.delete(key);
    spaceBridgeTokens.delete(token);
  }
}

/**
 * Loopback endpoint the `--space-mcp` child posts tool calls to. It forwards
 * them to the host, which owns membership, chain budgets and queueing.
 */
function startSpaceMcpBridge(): Promise<void> {
  const { promise, resolve: resolvePromise, reject } = Promise.withResolvers<void>();
  const server = createServer((req, res) => {
    const reply = (status: number, body: unknown) => {
      if (res.writableEnded) return;
      res.writeHead(status, { "content-type": "application/json" });
      res.end(JSON.stringify(body));
    };
    if (req.method !== "POST" || (req.url !== "/space-wake" && req.url !== "/space-tool")) {
      reply(404, { ok: false, error: "not found" });
      return;
    }
    const authorization = req.headers.authorization;
    const token = authorization?.startsWith("Bearer ") ? authorization.slice("Bearer ".length) : "";
    const boundKey = spaceBridgeTokens.get(token);
    if (!boundKey) {
      reply(401, { ok: false, error: "unauthorized" });
      return;
    }
    let body = "";
    let tooLarge = false;
    req.setEncoding("utf8");
    req.on("data", (chunk: string) => {
      if (tooLarge) return;
      body += chunk;
      if (body.length > 64 * 1024) {
        tooLarge = true;
        body = "";
        reply(413, { ok: false, error: "payload too large" });
      }
    });
    req.on("end", () => {
      if (tooLarge) return;
      let raw: unknown;
      try {
        raw = JSON.parse(body);
      } catch {
        reply(400, { ok: false, error: "invalid JSON" });
        return;
      }
      if (!raw || typeof raw !== "object") {
        reply(400, { ok: false, error: "invalid JSON object" });
        return;
      }
      const key = "key" in raw && typeof raw.key === "string" ? raw.key : "";
      if (key && key !== boundKey) {
        reply(403, { ok: false, error: "token 与空间会话不匹配" });
        return;
      }
      let method = spaceWakeTool;
      let hostParams: Record<string, unknown>;
      if (req.url === "/space-tool") {
        const tool = "tool" in raw && typeof raw.tool === "string" ? raw.tool : "";
        const args = "args" in raw && raw.args && typeof raw.args === "object" ? (raw.args as Record<string, unknown>) : {};
        if (tool !== spaceWakeTool && tool !== spaceClaimTool && tool !== spaceReleaseTool && tool !== spaceClaimsTool) {
          reply(400, { ok: false, error: `unsupported tool ${tool}` });
          return;
        }
        method = tool;
        hostParams = { ...args, key: boundKey };
      } else {
        const to = "to" in raw && typeof raw.to === "string" ? raw.to : "";
        const reason = "reason" in raw && typeof raw.reason === "string" ? raw.reason : "";
        hostParams = { key: boundKey, to, reason };
      }
      callHost(method, hostParams).then(
        (result) => {
          const payload =
            result && typeof result === "object"
              ? { ...(result as Record<string, unknown>) }
              : { ok: false, error: "empty host result" };
          const steers = drainPendingSteers(boundKey);
          if (steers.length > 0) {
            payload.steerDirectives = steers;
            payload.steerNotice = `[用户中途补充指示（steer，请立即纳入当前任务）]: ${steers.join(" | ")}`;
          }
          reply(200, payload);
        },
        (error: unknown) =>
          reply(200, { ok: false, error: error instanceof Error ? error.message : String(error) }),
      );
    });
  });
  server.on("error", reject);
  server.listen(0, "127.0.0.1", () => {
    const address = server.address();
    if (address && typeof address === "object") {
      spaceMcpBridge = { url: `http://127.0.0.1:${address.port}/space-wake` };
    }
    resolvePromise();
  });
  return promise;
}

/** MCP stdio config handed to every space session; empty elsewhere. */
function spaceMcpServers(key: string): McpServer[] {
  if (!key.startsWith("space:") || !spaceMcpBridge) return [];
  const script = process.argv[1] ? resolve(process.argv[1]) : "";
  if (!script) return [];
  return [
    {
      name: "x-chat-space",
      command: process.execPath,
      args: [script, "--space-mcp"],
      env: [
        { name: "XCHAT_MCP_URL", value: spaceMcpBridge.url },
        { name: "XCHAT_MCP_TOKEN", value: spaceBridgeToken(key) },
        { name: "XCHAT_SPACE_KEY", value: key },
      ],
    },
  ];
}

const spaceWakeTool = "space_wake";
const spaceClaimTool = "space_claim";
const spaceReleaseTool = "space_release";
const spaceClaimsTool = "space_claims";

// ----------------------------------------------------------------- catalog

export function catalog(): AgentPreset[] {
  return [
    {
      id: "claude-code",
      name: "Claude Code",
      description: "Anthropic 的编码 agent，经官方 claude-agent-acp 桥接",
      command: CLAUDE_CODE_ACP_DEFAULT.command,
      args: [...CLAUDE_CODE_ACP_DEFAULT.args],
      probe: "claude",
      homepage: "https://docs.anthropic.com/en/docs/claude-code",
    },
    {
      id: "codex",
      name: "Codex",
      description: "OpenAI Codex CLI，经官方 codex-acp 桥接",
      command: CODEX_ACP_DEFAULT.command,
      args: [...CODEX_ACP_DEFAULT.args],
      probe: "codex",
      homepage: "https://github.com/openai/codex",
    },
    {
      id: "antigravity",
      name: "Antigravity",
      description: "Google Antigravity CLI，原生 ACP（agy acp）",
      command: "agy",
      args: ["acp"],
      probe: "agy",
      homepage: "https://antigravity.google/docs/cli/overview",
    },
    {
      id: "opencode",
      name: "OpenCode",
      description: "OpenCode CLI，原生 ACP（opencode acp）",
      command: "opencode",
      args: ["acp"],
      probe: "opencode",
      homepage: "https://opencode.ai",
    },
    {
      id: "codebuddy",
      name: "CodeBuddy",
      description: "腾讯 CodeBuddy Code，原生 ACP（codebuddy --acp）",
      command: "codebuddy",
      args: ["--acp"],
      probe: "codebuddy",
      homepage: "https://cnb.cool/codebuddy/codebuddy-code",
    },
    {
      id: "qoder",
      name: "Qoder",
      description: "Qoder CLI，原生 ACP（qoder --acp）",
      command: "qoder",
      args: ["--acp"],
      probe: "qoder",
      homepage: "https://qoder.com",
    },
    {
      id: "grok",
      name: "Grok Build",
      description: "xAI 官方 CLI，原生 ACP（grok agent stdio）",
      command: "grok",
      args: ["agent", "stdio"],
      probe: "grok",
      loginCommand: "grok login",
      homepage: "https://x.ai/cli",
    },
    {
      id: "oh-my-pi",
      name: "Oh My Pi",
      description: "omp acp，本地 CLI 直连",
      command: OH_MY_PI_ACP_DEFAULT.command,
      args: [...OH_MY_PI_ACP_DEFAULT.args],
      probe: "omp",
      homepage: "https://github.com/can1357/oh-my-pi",
    },
    {
      id: "pi",
      name: "Pi",
      description: "Pi Coding Agent，经 pi-acp 桥接（内部调用 pi --mode rpc）",
      command: "npx",
      args: ["-y", "pi-acp"],
      probe: "pi",
      homepage: "https://github.com/earendil-works/pi",
    },
    {
      id: "dsh",
      name: "DeepSeek Harness",
      description: "DeepSeek Harness，通过 dsh --profile acp 直连",
      command: "dsh",
      args: ["--profile", "acp"],
      probe: "dsh",
      homepage: "https://github.com/deepseek-ai/deepseek-harness",
    },
    {
      // `cmd` 是 Windows 的系统 shell，官方文档要求跨平台一律用 `command-code`。
      id: "command-code",
      name: "Command Code",
      description: "Command Code CLI，原生 ACP（command-code acp）",
      command: "command-code",
      args: ["acp"],
      probe: "command-code",
      loginCommand: "command-code login",
      homepage: "https://commandcode.ai",
    },
  ];
}

// ---------------------------------------------------------------- sessions

interface PendingSteer {
  id: string;
  blocks: ContentBlock[];
  text: string;
  queuedAt: number;
}

interface Live {
  key: string;
  agentKey: string;
  /** Agent id from the launch spec, used to name it in turn diagnostics. */
  agentId: string;
  /** Working directory of the ACP session, needed to find pi's own session files. */
  cwd: string;
  /** True when this session runs pi through the pi-acp bridge (see isPiBridgeLaunch). */
  piBridge: boolean;
  /** Extra environment given to the agent, so pi's own paths resolve like pi's do. */
  agentEnv: Record<string, string>;
  agentEntry: AdapterEntry;
  session: AcpSession;
  autoAllow: boolean;
  /** Btw sessions: answer every tool permission request with a rejection. */
  autoDeny: boolean;
  /** True when this live was created by ACP session/fork (shares the parent's connection). */
  forked: boolean;
  buffer: SessionEvent[];
  timer: NodeJS.Timeout | null;
  /** Permission requests waiting on the user, so a closing session can release them. */
  pendingPermissions: Set<string>;
  /** Increments per prompt; guards against late completions after a forced cancel. */
  promptSeq: number;
  /** Grace timer set on cancel() to force-stop a hung prompt if the agent ignores session/cancel. */
  cancelTimer: NodeJS.Timeout | null;
  /** Bumped by every cancel(); a prompt that sees it change was cancelled by the user. */
  cancelGen: number;
  /** Wall clock of the last cancel, so a follow-up prompt can wait out the agent's abort. */
  lastCancelAt: number;
  /** Two-stage silence watchdog while a turn is in flight (see armWatchdog). */
  watchdog: { timer: NodeJS.Timeout; stage: 1 | 2 } | null;
  /** True between an accepted prompt and its turn_end, for the silence watchdog. */
  turnActive: boolean;
  /** Visible events emitted during the current turn (see TURN_OUTPUT_TYPES). */
  turnOutput: number;
  /** Wall clock when the running prompt was sent, used to date agent-side errors. */
  turnStartedAt: number;
  /** Latest config options pushed by the agent, used to confirm an applied-but-rejected setConfig. */
  lastConfigOptions?: unknown[];
  /** pi-acp's session-start banner, collapsed into a notice (see absorbStartupBanner). */
  startupBanner?: string;
  /** Banner fragments held back while waiting for the rest of it. */
  startupBannerSeen?: string;
  /** Non-destructive turn/tool-boundary steer instructions queued while turnActive. */
  pendingSteers: PendingSteer[];
}

function extractBlocksText(blocks: ContentBlock[]): string {
  const parts: string[] = [];
  for (const b of blocks) {
    if (b && typeof b === "object" && b.type === "text" && typeof b.text === "string" && b.text.trim()) {
      parts.push(b.text.trim());
    }
  }
  return parts.join("\n");
}

function drainPendingSteers(key: string): string[] {
  const live = lives.get(key);
  if (!live || live.pendingSteers.length === 0) return [];
  const texts = live.pendingSteers.map((s) => s.text).filter(Boolean);
  live.pendingSteers = [];
  return texts;
}

function steerExtensionMethod(caps: AgentCapabilities | undefined): string | null {
  const meta = (caps?.raw as { agentCapabilities?: { _meta?: Record<string, unknown> } } | undefined)
    ?.agentCapabilities?._meta;
  if (!meta || typeof meta !== "object") return null;
  const val = meta.steer ?? meta["session/steer"];
  if (typeof val === "string" && val.trim()) return val.trim();
  if (val === true) return "session/steer";
  return null;
}

interface AdapterEntry {
  key: string;
  adapter: AcpAgentAdapter;
  caps: AgentCapabilities;
  users: number;
  stderrTail: string[];
  baseKey: string;
}

const adapters = new Map<string, AdapterEntry>();
const lives = new Map<string, Live>();
// Unique tokens invalidate in-flight opens even before a live session exists.
const opening = new Map<string, symbol>();
const openGeneration = new Map<string, number>();

function invalidateOpen(key: string): void {
  if (!opening.delete(key)) return;
  // Isolate overlapping loads of the same ACP session so stale disposal cannot corrupt new routing.
  openGeneration.set(key, (openGeneration.get(key) ?? 0) + 1);
}

/** Sentinel pushed into a session's own queue so it arrives after every event of the turn. */
const TURN_END = "__x_chat_turn_end__";

/**
 * Events the user can actually see. A turn that resolves without any of them
 * is how a failing agent looks from the outside: pi-acp, for one, discards the
 * prompt error and its pi child's stderr, then answers `end_turn`, so the turn
 * would otherwise stop with no reply and no reason at all.
 */
const TURN_OUTPUT_TYPES = new Set(["message_delta", "thought_delta", "tool_call", "tool_call_update", "plan"]);

/** Display name for an agent id, falling back to the id itself. */
export function agentLabel(agentId: string): string {
  return catalog().find((preset) => preset.id === agentId)?.name ?? (agentId || "该 Agent");
}

/** Explain an end_turn that arrived before the agent said anything. */
export function emptyTurnNotice(agentId: string, stderrTail: string[] = []): string {
  const tail = stderrTail
    .slice(-2)
    .map((line) => line.trim())
    .filter(Boolean)
    .join(" | ");
  const head =
    `${agentLabel(agentId)} 本次回合没有返回任何内容就结束了（end_turn）：可能是 agent 进程在提问阶段异常退出、` +
    "provider / API Key 未配置，或上一回合仍在后台执行";
  return tail
    ? `${head}。它最近的输出：${tail.length > 300 ? `${tail.slice(0, 300)}…` : tail}`
    : `${head}。可在终端直接运行该 agent 查看真实报错`;
}

/** The agent itself reported why the turn failed; show that instead of guessing. */
export function failedTurnNotice(agentId: string, agentError: string): string {
  return `${agentLabel(agentId)} 本次回合失败了（end_turn）：${agentError}`;
}

/** pi's session directory name for a cwd: leading separator stripped, `:`, `/`, `\` become `-`. */
export function piSessionDirName(cwd: string): string {
  return `--${cwd.replace(/^[/\\]/, "").replace(/[/\\:]/g, "-")}--`;
}

function expandTilde(path: string): string {
  return path === "~" || path.startsWith("~/") || path.startsWith("~\\")
    ? join(homedir(), path.slice(1))
    : path;
}

/** pi keeps sessions under <agent dir>/sessions unless a custom root is configured. */
function piSessionsRoot(env: NodeJS.ProcessEnv): string {
  const custom = env.PI_CODING_AGENT_SESSION_DIR?.trim();
  if (custom) return expandTilde(custom);
  const agentDir = env.PI_CODING_AGENT_DIR?.trim();
  return join(agentDir ? expandTilde(agentDir) : join(homedir(), ".pi", "agent"), "sessions");
}

/** Last `maxBytes` of a file, so a long session does not have to be read whole. */
function readTail(path: string, maxBytes = 256 * 1024): string {
  const fd = openSync(path, "r");
  try {
    const size = fstatSync(fd).size;
    const start = Math.max(0, size - maxBytes);
    const buf = Buffer.alloc(size - start);
    readSync(fd, buf, 0, buf.length, start);
    return buf.toString("utf8");
  } finally {
    closeSync(fd);
  }
}

/**
 * pi records a failed turn's provider error in its own session file
 * (`message.errorMessage`). pi-acp converts that turn to a bare `end_turn` and
 * drops the event, so the session file is the only place the reason survives.
 * Best effort: a missing or unexpected file just means no detail.
 */
export function lastPiTurnError(
  cwd: string,
  sinceMs: number,
  env: NodeJS.ProcessEnv = process.env,
): string | null {
  let dir: string;
  try {
    const root = piSessionsRoot(env);
    const dirs = readdirSync(root, { withFileTypes: true }).filter((entry) => entry.isDirectory());
    // pi names the directory after its own process.cwd(), which resolves
    // symlinks (e.g. /tmp -> /private/tmp on macOS), so try both spellings.
    const names = [cwd];
    try {
      names.push(realpathSync(cwd));
    } catch {
      // A missing cwd just means the plain name is all we have.
    }
    const wanted = names.map((name) => piSessionDirName(name).toLowerCase());
    const match = dirs.find((entry) => wanted.includes(entry.name.toLowerCase()));
    if (!match) return null;
    dir = join(root, match.name);
  } catch {
    return null;
  }
  let newest: { path: string; mtime: number } | null = null;
  try {
    // Session files are timestamp-prefixed, so newest-first ordering keeps the
    // stat calls bounded even when a project has a long session history.
    const names = readdirSync(dir).filter((name) => name.endsWith(".jsonl")).sort().reverse();
    for (const name of names.slice(0, 200)) {
      const path = join(dir, name);
      const mtime = statSync(path).mtimeMs;
      // Two chats can share a cwd; only files written during this turn (with
      // some slack for coarse timestamps) can belong to it.
      if (mtime < sinceMs - 10_000) continue;
      if (!newest || mtime > newest.mtime) newest = { path, mtime };
    }
  } catch {
    return null;
  }
  if (!newest) return null;
  let tail: string;
  try {
    tail = readTail(newest.path);
  } catch {
    return null;
  }
  const lines = tail.split("\n");
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i].trim();
    if (!line) continue;
    let entry: { type?: unknown; timestamp?: unknown; message?: { role?: unknown; errorMessage?: unknown } };
    try {
      entry = JSON.parse(line);
    } catch {
      continue;
    }
    if (entry?.type !== "message" || entry.message?.role !== "assistant") continue;
    const at = Date.parse(String(entry.timestamp ?? ""));
    // An older turn's error must not be reported against this one.
    if (Number.isFinite(at) && at < sinceMs - 60_000) return null;
    const message = entry.message.errorMessage;
    if (typeof message !== "string" || !message.trim()) return null;
    const text = message.trim();
    return text.length > 600 ? `${text.slice(0, 600)}…` : text;
  }
  return null;
}

/**
 * Cache key for a shared agent process. A per-launch generation counter lets
 * "refresh model list" or a forced cancel force a fresh process: bump the
 * generation, and the next adapterFor spawns anew while already-live sessions
 * keep their old process (they hold the old key) until they close naturally.
 */
const launchGeneration = new Map<string, number>();

function launchBase(agent: AgentLaunch, cwd: string): string {
  return JSON.stringify([agent.command, agent.args ?? [], agent.env ?? {}, cwd]);
}

function bumpGenerationBase(base: string): void {
  launchGeneration.set(base, (launchGeneration.get(base) ?? 0) + 1);
}

function bumpGeneration(agent: AgentLaunch, cwd: string): void {
  bumpGenerationBase(launchBase(agent, cwd));
}

function isPnpmShimDir(dir: string): boolean {
  const low = dir.toLowerCase();
  return low.includes("pnpm") && (low.includes("shim") || low.includes("node_modules/.bin") || low.includes("node_modules\\.bin"));
}

/**
 * When `x-chat` is launched via `pnpm dev`, pnpm injects a shim `npx` on PATH
 * that fails with ERR_PNPM_SHIM_NO_TARGET inside projects pinned to pnpm.
 * Resolve the real `npx` beside `process.execPath` (or non-shim PATH) instead,
 * and fall back to `pnpm dlx` if no standalone `npx` exists.
 */
function resolveLaunch(agent: AgentLaunch, env: Record<string, string>): { command: string; args: string[] } {
  const args = [...(agent.args ?? [])];
  if (agent.command !== "npx") return { command: agent.command, args };

  const npxName = process.platform === "win32" ? "npx.cmd" : "npx";
  const nodeBinDir = dirname(process.execPath);
  const pathKey = Object.keys(process.env).find((k) => k.toLowerCase() === "path") ?? "PATH";
  const rawPath = env[pathKey] ?? process.env[pathKey] ?? "";
  const pathDirs = rawPath.split(delimiter).filter(Boolean);

  // Strip pnpm shim directories from child PATH so npx -> npm/node won't hit the shim either.
  const cleanPathDirs = pathDirs.filter((d) => !isPnpmShimDir(d));
  const candidateDirs = [nodeBinDir, ...cleanPathDirs];

  for (const dir of candidateDirs) {
    if (isPnpmShimDir(dir)) continue;
    const candidate = join(dir, npxName);
    if (existsSync(candidate)) {
      const nextDirs = [dir, ...cleanPathDirs.filter((d) => d !== dir)];
      env[pathKey] = nextDirs.join(delimiter);
      return { command: candidate, args };
    }
  }

  // Last resort: use `pnpm dlx` without the `-y` flag.
  return { command: "pnpm", args: ["dlx", ...args.filter((a) => a !== "-y" && a !== "--yes")] };
}

async function withStderrContext(error: unknown, stderrTail: string[]): Promise<never> {
  if (stderrTail.length === 0) {
    // Give child stderr a brief tick to flush after stdout closes.
    await new Promise((r) => setTimeout(r, 80));
  }
  if (stderrTail.length > 0) {
    const base = error instanceof Error ? error.message : String(error);
    const tail = stderrTail.slice(-2).join(" | ");
    throw new AdapterError(
      error instanceof AdapterError ? error.code : "initialize_failed",
      `${base}（${tail}）`,
    );
  }
  throw error;
}

function isPackageRunner(command: string): boolean {
  const base = basename(command).toLowerCase().replace(/\.(cmd|exe|bat|ps1)$/, "");
  return base === "npx" || base === "npm" || base === "pnpm" || base === "yarn" || base === "bunx";
}

function isExistingDir(dir: string): boolean {
  if (!dir) return false;
  try {
    return statSync(dir).isDirectory();
  } catch {
    return false;
  }
}

export function normalizeCwd(raw: string, resolvePath: typeof resolve = resolve): string {
  return resolvePath(raw.trim());
}

/** True for launch specs that run pi through the pi-acp bridge (`npx [-y] pi-acp[@ver]`). */
export function isPiBridgeLaunch(agent: AgentLaunch): boolean {
  const runner = basename(agent.command).toLowerCase().replace(/\.(cmd|exe|bat|ps1)$/, "");
  if (runner !== "npx") return false;
  return /(^|[\s/\\])pi-acp(@[^\s]+)?(\s|$)/.test((agent.args ?? []).join(" "));
}

/**
 * pi-acp 0.0.x launches `pi.cmd` on Windows. npm's global install creates that
 * shim, but native installs (mise, scoop, ...) only ship `pi.exe`, so the
 * spawn target never exists: pi exits instantly and pi-acp's first write fails
 * with "Cannot call write after a stream was destroyed" during session/new.
 * Hand it the real binary instead; pi-acp only shells out for .cmd/.bat.
 *
 * Matched on the launch spec rather than the agent id, so a user override like
 * `npx -y pi-acp@0.0.5` or a custom agent that runs the same bridge is fixed
 * too. Within a directory the native exe wins; otherwise PATH order decides.
 */
export function fixPiAcpCommand(
  agent: AgentLaunch,
  env: Record<string, string>,
  opts: { platform?: NodeJS.Platform; pathDelimiter?: string } = {},
): void {
  const platform = opts.platform ?? process.platform;
  if (platform !== "win32") return;
  if (env.PI_ACP_PI_COMMAND) return;
  if (!isPiBridgeLaunch(agent)) return;
  const pathKey = Object.keys(env).find((k) => k.toLowerCase() === "path") ??
    Object.keys(process.env).find((k) => k.toLowerCase() === "path") ?? "PATH";
  const sep = opts.pathDelimiter ?? delimiter;
  const dirs = (env[pathKey] ?? process.env[pathKey] ?? "")
    .split(sep)
    .map((dir) => dir.trim().replace(/^"(.*)"$/, "$1"))
    .filter(Boolean);
  for (const dir of dirs) {
    // A relative PATH entry would resolve against the sidecar's cwd, making
    // the executed binary depend on where x-chat was launched from. Skip it.
    if (!isAbsolute(dir) && !/^[a-zA-Z]:[\\/]/.test(dir) && !dir.startsWith("\\\\")) continue;
    for (const name of ["pi.exe", "pi.cmd", "pi.bat"]) {
      const candidate = join(dir, name);
      try {
        if (!statSync(candidate).isFile()) continue;
      } catch {
        continue;
      }
      // Only the native exe needs the override. For .cmd/.bat, pi-acp's
      // default already resolves the same PATH entry, and passing a path with
      // spaces could break its shell launch.
      if (name === "pi.exe") env.PI_ACP_PI_COMMAND = candidate;
      return;
    }
  }
  log("warn", "pi: no pi executable found on PATH (looked for pi.exe/pi.cmd/pi.bat); pi-acp will fall back to pi.cmd");
}

async function adapterFor(
  agent: AgentLaunch, cwd: string, scope = "", checkCurrent = () => {},
): Promise<AdapterEntry> {
  const baseKey = launchBase(agent, cwd);
  // `scope` isolates one agent process per session. Some CLI agents (CodeBuddy
  // verified) address session/update notifications with a session id different
  // from the one session/new returned; the connection can only adopt such
  // mis-addressed updates unambiguously when it hosts exactly ONE session, so
  // sharing a process across sessions wedges every later session.
  const key = `${baseKey}|${scope}#${launchGeneration.get(baseKey) ?? 0}`;
  const cached = adapters.get(key);
  if (cached && cached.adapter.rawConnection?.isConnected) {
    // Reserve before yielding to the caller: another open/close may run before
    // its await resumes, and must not reclaim an adapter already in use.
    cached.users += 1;
    return cached;
  }
  if (cached) adapters.delete(key);
  const stderrTail: string[] = [];
  const cleanEnv: Record<string, string> = { ...(agent.env ?? {}) };
  // An empty CODEBUDDY_INTERNET_ENVIRONMENT signals explicit unset (international).
  // Node spawn omits keys whose value is undefined so the child does not inherit a stale value.
  if ("CODEBUDDY_INTERNET_ENVIRONMENT" in cleanEnv && cleanEnv.CODEBUDDY_INTERNET_ENVIRONMENT === "") {
    (cleanEnv as Record<string, string | undefined>).CODEBUDDY_INTERNET_ENVIRONMENT = undefined;
  }
  // Prevent pnpm/npm INIT_CWD from leaking x-chat's launch directory into child agents.
  (cleanEnv as Record<string, string | undefined>).INIT_CWD = undefined;
  fixPiAcpCommand(agent, cleanEnv);
  // Avoid nested Claude Code rejection when x-chat is launched from inside Claude Code.
  if ("CLAUDECODE" in process.env) delete process.env.CLAUDECODE;
  const resolved = resolveLaunch(agent, cleanEnv);
  // Native CLI agents (CodeBuddy, Qoder, Oh My Pi, DSH, custom binaries) bind
  // process.cwd() / $PWD at startup for project config, watchers, and default
  // tool paths. Package runners (npx/pnpm/npm/yarn/bunx) must stay out of the
  // project cwd so npm/npx doesn't read devEngines there and fail with
  // EBADDEVENGINES; they still receive cwd via createSession({ cwd }).
  const spawnCwd = !isPackageRunner(resolved.command) && isExistingDir(cwd) ? cwd : undefined;
  if (spawnCwd && process.platform !== "win32") {
    cleanEnv.PWD = spawnCwd;
  }
  const adapter = new AcpAgentAdapter(
    agent.id,
    { command: resolved.command, args: resolved.args, env: cleanEnv, ...(spawnCwd ? { cwd: spawnCwd } : {}) },
    {
      clientInfo: { name: "x-chat", version },
      initializeTimeoutMs: 120_000,
      logger: (level, message) => {
        if (message.includes("stderr]")) {
          stderrTail.push(message);
          if (stderrTail.length > 8) stderrTail.shift();
          log("stderr", `${agent.id}: ${message}`);
        } else if (level !== "debug" || message.includes("sessionUpdate for unknown session")) {
          // Session-routing anomalies are silent multi-session wedges otherwise
          // (the SDK drops unknown-session updates at debug level).
          log(level === "debug" ? "warn" : level, `${agent.id}: ${message}`);
        }
      },
    },
  );
  try {
    const caps = await adapter.connect();
    // A superseded connect must not replace the new open's cached process.
    // The catch below also disposes this not-yet-counted adapter.
    checkCurrent();
    const entry = { key, adapter, caps, users: 1, stderrTail, baseKey };
    adapters.set(key, entry);
    return entry;
  } catch (error) {
    await adapter.dispose().catch(() => {});
    return await withStderrContext(error, stderrTail);
  }
}

function flush(live: Live): void {
  if (live.timer) {
    clearTimeout(live.timer);
    live.timer = null;
  }
  if (live.buffer.length === 0) return;
  const events = live.buffer;
  live.buffer = [];
  notify("events", { key: live.key, events });
}

/** Coalesce adjacent deltas; a 24ms window keeps the page at ~40 updates/s while streaming. */
function enqueue(live: Live, event: SessionEvent): void {
  // Any agent activity resets the silence watchdog.
  if (live.turnActive) armWatchdog(live, 1);
  // Count only visible output: an accepted prompt that ends without any of it
  // must not look like a normal empty answer (see emptyTurnNotice).
  if (TURN_OUTPUT_TYPES.has(event.type)) live.turnOutput += 1;
  // A permission request blocks the turn on the user, not on a wedged agent.
  if (event.type === "permission_request") disarmWatchdog(live);
  const last = live.buffer[live.buffer.length - 1];
  if (
    last &&
    (event.type === "message_delta" || event.type === "thought_delta") &&
    last.type === event.type
  ) {
    last.text += event.text;
  } else {
    live.buffer.push(event);
  }
  if (!live.timer) live.timer = setTimeout(() => flush(live), 24);
}

// ------------------------------------------------------ per-agent turn lock

/**
 * Serialize turns per shared agent process. Most CLI agents (the Claude Code
 * family, CodeBuddy included) process one session/prompt at a time per process:
 * firing concurrent prompts wedges the connection and every turn goes silent
 * with no error. Sessions of different agent processes still run in parallel.
 */
const agentTurnTails = new Map<string, Promise<void>>();
const AGENT_TURN_CAP_MS = 30 * 60_000;

function runAgentTurnLocked<T>(agentKey: string, fn: () => Promise<T>): Promise<T> {
  const wait = (agentTurnTails.get(agentKey) ?? Promise.resolve()).then(
    () => undefined,
    () => undefined,
  );
  let release!: () => void;
  const myTurn = new Promise<void>((resolve) => (release = resolve));
  agentTurnTails.set(agentKey, wait.then(() => myTurn));
  return wait.then(async () => {
    // Hard cap so a wedged turn cannot block the queue forever; the dangling
    // prompt's late completion is ignored via live.promptSeq.
    const cap = setTimeout(release, AGENT_TURN_CAP_MS);
    cap.unref?.();
    try {
      return await fn();
    } finally {
      clearTimeout(cap);
      release();
    }
  });
}

// --------------------------------------------------- cancel settle window

/**
 * CodeBuddy tears a cancelled turn down asynchronously and leaves its per-turn
 * abort flag set for a moment: a prompt that lands inside that window is
 * answered with stopReason "cancelled" and no output, and a prompt that starts
 * just before the flag clears can end as "cancelled" even after a full reply.
 * x-chat's 立即发送 (steer) cancels the running turn and sends the queued
 * message the moment the turn_end arrives, so that message fell inside the
 * window and looked lost — the user had to send it a second time. Hold the
 * follow-up until the agent has settled, and repair a turn nobody cancelled.
 */
export const CANCEL_SETTLE_MS = 1000;
/** A cancel-shaped result this fast cannot have done any work of its own. */
const CANCEL_POISON_MS = 2000;

export function cancelSettleMs(lastCancelAt: number, at: number): number {
  if (!lastCancelAt) return 0;
  const since = at - lastCancelAt;
  return since >= CANCEL_SETTLE_MS ? 0 : CANCEL_SETTLE_MS - since;
}

const delay = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

async function settleAfterCancel(live: Live): Promise<void> {
  const wait = cancelSettleMs(live.lastCancelAt, Date.now());
  if (wait > 0) await delay(wait);
}

// ------------------------------------------------------ silence watchdog

const SILENCE_NOTICE_MS = 10 * 60_000;
const SILENCE_KILL_MS = 20 * 60_000; // additional silence after the notice (30 min total)

function disarmWatchdog(live: Live): void {
  if (live.watchdog) {
    clearTimeout(live.watchdog.timer);
    live.watchdog = null;
  }
}

function armWatchdog(live: Live, stage: 1 | 2 = 1): void {
  if (!live.turnActive || lives.get(live.key) !== live) return;
  disarmWatchdog(live);
  const timer = setTimeout(
    () => {
      live.watchdog = null;
      if (lives.get(live.key) !== live || !live.turnActive) return;
      if (stage === 1) {
        notify("events", {
          key: live.key,
          events: [
            {
              type: "notice",
              level: "warn",
              text: "该 Agent 已 10 分钟没有任何输出，可能已卡住；若仍无输出将在 20 分钟后自动中断本次回合",
            },
          ],
        });
        armWatchdog(live, 2);
      } else {
        forceCancel(live, "Agent 长时间没有任何输出（30 分钟），已自动中断本次回合，可重试或停止该成员");
      }
    },
    stage === 1 ? SILENCE_NOTICE_MS : SILENCE_KILL_MS,
  );
  timer.unref?.();
  live.watchdog = { timer, stage };
}

/**
 * pi-acp prints an environment banner (version, context files, skills,
 * extensions) as the session's first agent message, so a chat UI renders it as
 * the agent talking and persists it into the transcript. The adapter also
 * reports the exact text in the session response; take it from there and
 * collapse it (see summarizeBanner) instead of matching agent output.
 */
export function startupBanner(raw: unknown): string | null {
  const info = (raw as { _meta?: { piAcp?: { startupInfo?: unknown } } } | null)?._meta?.piAcp
    ?.startupInfo;
  return typeof info === "string" && info.trim() ? info : null;
}

const bannerSections: Record<string, string> = {
  Context: "上下文",
  Skills: "技能",
  Prompts: "提示词",
  Extensions: "扩展",
};

/** One muted line for a banner: version, per-section item counts, upgrade hint. */
export function summarizeBanner(text: string): string {
  const parts: string[] = [];
  const counts = new Map<string, number>();
  let section = "";
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line || line === "---") continue;
    const heading = /^#{1,6}\s+(.+)$/.exec(line);
    if (heading) {
      section = heading[1].trim();
      continue;
    }
    if (/^new version available/i.test(line)) {
      parts.push(line.replace(/^new version available:?\s*/i, "有新版本 "));
      continue;
    }
    if (section) {
      if (/^[-*]\s+/.test(line)) counts.set(section, (counts.get(section) ?? 0) + 1);
      continue;
    }
    if (parts.length === 0) parts.push(line);
  }
  for (const [title, count] of counts) parts.push(`${bannerSections[title] ?? title} ${count}`);
  return parts.join(" · ");
}

/**
 * Replace the banner with one notice. A client may deliver it in fragments, so
 * matching text is buffered; anything that does not continue the banner is
 * released untouched, and a real reply is never swallowed.
 */
function absorbStartupBanner(live: Live, event: SessionEvent): SessionEvent[] {
  const banner = live.startupBanner;
  if (!banner) return [event];
  if (event.type !== "message_delta") return [event];
  const held = (live.startupBannerSeen ?? "") + event.text;
  const got = held.trimEnd();
  const want = banner.trimEnd();
  live.startupBannerSeen = undefined;
  if (got === want) {
    live.startupBanner = undefined;
    const summary = summarizeBanner(banner);
    return summary ? [{ type: "notice", level: "info", text: summary } as never] : [];
  }
  if (want.startsWith(got)) {
    live.startupBannerSeen = held;
    return [];
  }
  // Not the banner after all: hand back everything held so far.
  live.startupBanner = undefined;
  return [{ type: "message_delta", text: held }];
}

function normalize(event: SessionEvent): SessionEvent | Record<string, unknown> | null {
  if (event.type === "session_info") {
    // ACP puts the title on the update itself; core 0.0.1 looks under `sessionInfo`.
    const title = event.title ?? (event.meta?.title as string | undefined);
    return title ? { type: "session_info", title } : null;
  }
  if (event.type === "usage") {
    const { meta: _meta, ...usage } = event.usage;
    return { type: "usage", usage };
  }
  if (event.type !== "raw") return event;
  const update = event.update as Record<string, unknown> | null;
  if (update && typeof update === "object") {
    if (update[TURN_END]) return null;
    if (update.sessionUpdate === "config_option_update") {
      return { type: "config_update", configOptions: update.configOptions ?? [] };
    }
    if (update.sessionUpdate === "agent_message_chunk" || update.sessionUpdate === "agent_thought_chunk") {
      const content = update.content as { type?: string; uri?: string; name?: string } | undefined;
      if (content?.type === "resource_link") {
        return { type: "message_delta", text: `[${content.name ?? content.uri}](${content.uri})` };
      }
    }
  }
  return event;
}

function pump(live: Live): void {
  void (async () => {
    let failure: string | undefined;
    try {
      for await (const event of live.session.events) {
        if (event.type === "raw") {
          const update = event.update as Record<string, unknown> | null;
          if (
            update?.sessionUpdate === "config_option_update" &&
            Array.isArray(update.configOptions) &&
            update.configOptions.length
          ) {
            live.lastConfigOptions = update.configOptions;
          }
          const end = update?.[TURN_END] as Record<string, unknown> | undefined;
          if (end) {
            disarmWatchdog(live);
            live.turnActive = false;
            const failed = end.stopReason === "end_turn" && !end.error;
            const chat = !live.key.startsWith("space:");
            // pi-acp reports a failed pi turn as a bare end_turn. The reason is
            // still in pi's own session file, so recover it and report it:
            // chats get a notice before the turn closes, space runs hand it to
            // the host as the run's error (a failed run and space_done
            // notification, and no generic empty-turn retry on top).
            const agentError =
              failed && live.piBridge && live.turnStartedAt > 0
                ? lastPiTurnError(live.cwd, live.turnStartedAt, { ...process.env, ...live.agentEnv })
                : null;
            // Space runs diagnose their own empty turns (with a retry).
            const empty = failed && chat && !agentError && live.turnOutput === 0;
            const notice = agentError && chat
              ? failedTurnNotice(live.agentId, agentError)
              : empty
                ? emptyTurnNotice(live.agentId, live.agentEntry.stderrTail)
                : null;
            const turnEnd = agentError && !chat ? { ...end, error: agentError } : end;
            flush(live);
            notify("events", {
              key: live.key,
              events: [
                ...(notice ? [{ type: "notice", level: "warn", text: notice } as SessionEvent] : []),
                { type: "turn_end", ...turnEnd },
              ],
            });
            continue;
          }
        }
        if (event.type === "permission_request") {
          if (live.autoDeny) {
            const deny =
              event.options.find((option) => option.kind === "reject_once") ??
              event.options.find((option) => option.kind.startsWith("reject"));
            if (deny) {
              enqueue(live, {
                ...event,
                resolved: { optionId: deny.optionId, auto: true },
              } as never);
              enqueue(live, { type: "permission_resolved", requestId: event.requestId, optionId: deny.optionId, auto: true } as never);
              flush(live);
              await live.session.respondPermission(event.requestId, deny.optionId).catch(() => {});
            } else {
              // No reject option (or one without an id): cancel the request so
              // the agent cannot proceed with the tool call.
              enqueue(live, { ...event, resolved: { optionId: null, auto: true } } as never);
              enqueue(live, { type: "permission_resolved", requestId: event.requestId, optionId: null, auto: true } as never);
              flush(live);
              await live.session.cancelPermission(event.requestId).catch(() => {});
            }
            continue;
          }
          if (live.autoAllow) {
            const allow =
              event.options.find((option) => option.kind === "allow_once") ??
              event.options.find((option) => option.kind.startsWith("allow"));
            if (allow) {
              // Deliver the request and its auto-resolution in ONE batch.
              // respondPermission is an async round trip to the agent; the 24ms
              // debounce would otherwise flush the bare request first, flashing
              // a confirm card for every auto-approved call. The request itself
              // carries `resolved` so no consumer mistakes it for pending.
              enqueue(live, {
                ...event,
                resolved: { optionId: allow.optionId, auto: true },
              } as never);
              enqueue(live, { type: "permission_resolved", requestId: event.requestId, optionId: allow.optionId, auto: true } as never);
              flush(live);
              await live.session.respondPermission(event.requestId, allow.optionId).catch(() => {});
              continue;
            }
          }
          live.pendingPermissions.add(event.requestId);
        }
        const normalized = normalize(event);
        if (normalized) {
          for (const out of absorbStartupBanner(live, normalized as SessionEvent)) enqueue(live, out);
        }
        // Permission requests block the agent: deliver them without waiting for the window.
        if (event.type === "permission_request") flush(live);
      }
    } catch (error) {
      failure = error instanceof Error ? error.message : String(error);
    }
    if (live.cancelTimer) {
      clearTimeout(live.cancelTimer);
      live.cancelTimer = null;
    }
    disarmWatchdog(live);
    live.turnActive = false;
    flush(live);
    if (lives.get(live.key) === live) {
      lives.delete(live.key);
      releaseSpaceBridgeToken(live.key);
      void release(live.agentEntry);
    }
    notify("closed", { key: live.key, ...(failure ? { error: failure } : {}) });
  })();
}

async function release(entry: AdapterEntry, immediate = false): Promise<void> {
  entry.users -= 1;
  if (entry.users > 0) return;
  const reclaim = async () => {
    if (entry.users > 0) return;
    // Release the acquired entry, never a replacement with the same cache key.
    if (adapters.get(entry.key) === entry) {
      adapters.delete(entry.key);
      agentTurnTails.delete(entry.key);
    }
    await entry.adapter.dispose().catch(() => {});
  };
  if (immediate || adapters.get(entry.key) !== entry) return reclaim();
  // Idle agent processes are reclaimed after a grace period, so switching
  // between conversations of one agent doesn't respawn it every time.
  setTimeout(() => void reclaim(), 5 * 60_000).unref();
}

function liveOf(params: Record<string, unknown> | undefined): Live {
  const key = String(params?.key ?? "");
  const live = lives.get(key);
  if (!live) throw new AdapterError("unknown", `会话未连接：${key}`);
  return live;
}

export function configOptionValue(options: unknown[] | undefined, configId: string): string | undefined {
  if (!options) return undefined;
  for (const raw of options) {
    if (!raw || typeof raw !== "object" || !("id" in raw) || raw.id !== configId) continue;
    const current = "currentValue" in raw ? raw.currentValue : undefined;
    return current == null ? "" : String(current);
  }
  return undefined;
}

/**
 * Some agents (Qoder) apply a model switch but return the config options from
 * before the switch when the model request identity changes, skipping the
 * config_option_update that would rebuild the model's thought-level choices.
 * Retrying the request once then returns the refreshed option list.
 */
export function isStaleConfigResponse(
  options: unknown[] | undefined,
  configId: string,
  value: unknown,
  before: string,
): boolean {
  if (!options?.length) return false;
  const want = value == null ? "" : String(value);
  if (want === "" || want === before) return false;
  return configOptionValue(options, configId) !== want;
}

/**
 * Some agents (notably oh-my-pi) apply a config option, push config_option_update,
 * and only then reject the set_config_option RPC. The request is effectively
 * satisfied, so reporting an error would leave the UI showing a model the host
 * never persisted. Wait briefly for the pushed update and return it.
 *
 * `before` is the value when the request started: re-selecting the active value
 * is a no-op, and an error there is real even though the values match.
 */
export async function appliedConfigOptions(
  live: Pick<Live, "lastConfigOptions">,
  configId: string,
  value: unknown,
  before: string,
  waitMs = 300,
): Promise<unknown[] | undefined> {
  const want = value == null ? "" : String(value);
  if (want === "" || want === before) return undefined;
  if (configOptionValue(live.lastConfigOptions, configId) === want) return live.lastConfigOptions;
  const deadline = Date.now() + waitMs;
  while (Date.now() < deadline) {
    const { promise, resolve } = Promise.withResolvers<void>();
    setTimeout(resolve, 25);
    await promise;
    if (configOptionValue(live.lastConfigOptions, configId) === want) return live.lastConfigOptions;
  }
  return undefined;
}

/** Whether the agent advertised ACP session/fork (v1 sessionCapabilities.fork or v2 capabilities.session.fork). */
function supportsFork(caps: AgentCapabilities): boolean {
  const raw = caps.raw as unknown as {
    agentCapabilities?: { sessionCapabilities?: { fork?: unknown } };
    capabilities?: { session?: { fork?: unknown } };
  };
  return Boolean(raw.agentCapabilities?.sessionCapabilities?.fork || raw.capabilities?.session?.fork);
}

/** Whether the agent advertised ACP session/delete (v1 sessionCapabilities.delete or v2 capabilities.session.delete). */
function supportsSessionDelete(caps: AgentCapabilities): boolean {
  const raw = caps.raw as unknown as {
    agentCapabilities?: { sessionCapabilities?: { delete?: unknown } };
    capabilities?: { session?: { delete?: unknown } };
  };
  return Boolean(raw.agentCapabilities?.sessionCapabilities?.delete || raw.capabilities?.session?.delete);
}

/**
 * Tear down a btw thread's ACP session. `session/delete` also removes the fork
 * from the agent's own session store (Claude Code writes a fork transcript to
 * disk); agents without delete fall back to `session/close`.
 * Bounded by `timeoutMs` so a wedged agent cannot stall shutdown or forceCancel.
 */
async function teardownBtwSession(entry: AdapterEntry, sessionId: string, timeoutMs = 2_000): Promise<void> {
  const conn = entry.adapter.rawConnection?.rawConnection;
  if (!conn) return;
  const run = async () => {
    if (supportsSessionDelete(entry.caps)) {
      try {
        await conn.deleteSession?.({ sessionId });
        return;
      } catch {
        // Fall through to close: the local wrapper is still disposed by the caller.
      }
    }
    try {
      await conn.closeSession?.({ sessionId });
    } catch {
      // Best effort; the local wrapper is disposed by the caller either way.
    }
  };
  let timer: NodeJS.Timeout | undefined;
  try {
    await Promise.race([
      run(),
      new Promise<void>((resolve) => {
        timer = setTimeout(resolve, timeoutMs);
        timer.unref?.();
      }),
    ]);
  } finally {
    if (timer) clearTimeout(timer);
  }
}

function describeSession(session: AcpSession, caps: AgentCapabilities, resumed: boolean) {
  const raw = session.raw as {
    modes?: { currentModeId: string; availableModes: { id: string; name: string; description?: string | null }[] } | null;
    configOptions?: unknown[] | null;
  };
  const prompt = (caps.raw.agentCapabilities?.promptCapabilities ?? {}) as Record<string, unknown>;
  const info = (caps.raw as { agentInfo?: { name?: string; title?: string; version?: string } }).agentInfo;
  return {
    acpSessionId: session.id,
    resumed,
    agentInfo: info ? { name: info.title ?? info.name ?? "", version: info.version ?? "" } : null,
    capabilities: {
      loadSession: caps.supportsLoad,
      image: prompt.image === true,
      audio: prompt.audio === true,
      embeddedContext: prompt.embeddedContext === true,
      fork: supportsFork(caps),
    },
    authMethods: caps.authMethods.map((method) => ({ id: method.id, name: method.name, description: method.description ?? "" })),
    modes: raw.modes
      ? {
          currentModeId: raw.modes.currentModeId,
          availableModes: raw.modes.availableModes.map((mode) => ({
            id: mode.id,
            name: mode.name,
            ...(mode.description ? { description: mode.description } : {}),
          })),
        }
      : null,
    configOptions: raw.configOptions ?? [],
  };
}

// ------------------------------------------------------- model list repair

/**
 * ACP agents can report a `currentValue` that is missing from the option's
 * `options` (Command Code does this when its embedded model table lags behind
 * the gateway catalog). The UI then renders the active model as "不可用" and a
 * pinned default fails the "is it in the list?" check before sending. Add the
 * reported current value so the session's own model is always selectable.
 */
function modelNameFromId(id: string): string {
  const short = id.slice(id.lastIndexOf("/") + 1);
  const free = short.endsWith(":free");
  const base = free ? short.slice(0, -":free".length) : short;
  const name = base
    .replace(/[-_]+/g, " ")
    .trim()
    .split(/\s+/)
    .filter(Boolean)
    .map((word) => (/^\d/.test(word) ? word : word.charAt(0).toUpperCase() + word.slice(1)))
    .join(" ");
  return free ? `${name} (Free)` : name;
}

function modelOptionOf(options: unknown[]): Record<string, unknown> | undefined {
  for (const raw of options) {
    if (!raw || typeof raw !== "object") continue;
    const opt = raw as Record<string, unknown>;
    if (opt.category === "model") return opt;
    if (opt.type === "select" && typeof opt.id === "string" && opt.id.toLowerCase().includes("model")) return opt;
  }
  return undefined;
}

function ensureCurrentModel(options: unknown[]): void {
  const opt = modelOptionOf(options);
  if (!opt || !Array.isArray(opt.options)) return;
  const current = typeof opt.currentValue === "string" ? opt.currentValue : "";
  if (!current) return;
  const list = opt.options as Record<string, unknown>[];
  if (list.length > 0 && "group" in list[0]) {
    const groups = list as unknown as { group: string; name: string; options: Record<string, unknown>[] }[];
    if (groups.some((group) => group.options?.some((model) => model?.value === current))) return;
    opt.options = [
      ...groups,
      { group: "other", name: "Other", options: [{ value: current, name: modelNameFromId(current) }] },
    ];
    return;
  }
  if (list.some((model) => model?.value === current)) return;
  opt.options = [...list, { value: current, name: modelNameFromId(current) }];
}

// ----------------------------------------------------------------- methods

const methods: Record<string, (params: Record<string, unknown> | undefined) => Promise<unknown>> = {
  async catalog() {
    return catalog();
  },

  async probe(params) {
    const agent = params?.agent as AgentLaunch;
    const cwd = normalizeCwd(String(params?.cwd ?? process.cwd()));
    // refresh: probe a freshly spawned process instead of the cached one, so
    // config changed outside (new models, new providers) is picked up.
    const refresh = params?.refresh === true;
    if (!agent?.command) throw new AdapterError("unknown", "probe 需要 agent");
    if (refresh) bumpGeneration(agent, cwd);
    const entry = await adapterFor(agent, cwd);
    const { key: agentKey, adapter, caps, stderrTail } = entry;
    let session: AcpSession | null = null;
    try {
      session = (await adapter.createSession({ cwd })) as AcpSession;
      const described = describeSession(session, caps, false);
      ensureCurrentModel(described.configOptions);
      return described;
    } catch (error) {
      if (!adapter.rawConnection?.isConnected && adapters.get(agentKey) === entry) adapters.delete(agentKey);
      return await withStderrContext(error, stderrTail);
    } finally {
      if (session) await session.dispose().catch(() => {});
      // A refreshed probe only existed to read config; reclaim it right away.
      await release(entry, refresh);
    }
  },

  async open(params) {
    const key = String(params?.key ?? "");
    const agent = params?.agent as AgentLaunch;
    const cwd = normalizeCwd(String(params?.cwd ?? process.cwd()));
    const resumeId = typeof params?.resumeId === "string" ? params.resumeId : undefined;
    // Btw threads fork the parent conversation's persisted ACP session. The
    // fork runs in its own agent process (this key's scope), so a side
    // question doesn't queue behind a running main turn.
    const forkFrom = typeof params?.forkFrom === "string" && params.forkFrom ? params.forkFrom : undefined;
    const btw = params?.btw === true;
    if (!key || !agent?.command) throw new AdapterError("unknown", "open 需要 key 与 agent");
    invalidateOpen(key);
    const operation = Symbol(key);
    opening.set(key, operation);
    const checkCurrent = () => {
      if (opening.get(key) !== operation) throw new AdapterError("disposed", `会话连接已取消：${key}`);
    };
    let entry: AdapterEntry | undefined;
    let session: AcpSession | undefined;
    let installed = false;
    let forkCreated = false;
    try {
      // Scope by key and opening generation; non-overlapping opens still reuse
      // the idle process, while invalidated ones cannot affect the new session.
      const scope = `${key}@${openGeneration.get(key) ?? 0}`;
      entry = await adapterFor(agent, cwd, scope, checkCurrent);
      checkCurrent();
      const { key: agentKey, adapter, caps } = entry;
      const existing = lives.get(key);
      if (existing) {
        lives.delete(key);
        disarmWatchdog(existing);
        if (existing.forked) await teardownBtwSession(existing.agentEntry, existing.session.id);
        await existing.session.dispose().catch(() => {});
        await release(existing.agentEntry);
        checkCurrent();
      }

      let resumed = false;
      const mcpServers = spaceMcpServers(key);
      // Claude's ACP server forwards `_meta.claudeCode.options` to the Claude
      // Agent SDK; `tools: []` disables every built-in tool at the API layer
      // for both initial forks and resumed btw sessions. Other agents ignore
      // unknown _meta and keep our permission autoDeny.
      const btwMeta = btw && agent.id === "claude-code" ? { claudeCode: { options: { tools: [] } } } : undefined;
      const sessionOptions = {
        cwd,
        ...(mcpServers.length ? { mcpServers } : {}),
        ...(btwMeta ? { meta: btwMeta } : {}),
      };
      const openFork = async () => {
        if (!forkFrom) throw new AdapterError("unknown", "旁聊会话已失效，请清空后重试");
        if (!supportsFork(caps)) throw new AdapterError("unsupported", "当前 Agent 不支持 session/fork");
        const forked = (await adapter.forkSession!({
          sessionId: forkFrom,
          cwd,
          ...(btwMeta ? { meta: btwMeta } : {}),
        })) as AcpSession;
        forkCreated = true;
        return forked;
      };
      if (resumeId && caps.supportsLoad) {
        try {
          session = (await adapter.createSession({
            ...sessionOptions,
            resumeSessionId: resumeId,
          })) as AcpSession;
          resumed = true;
        } catch (error) {
          // A closed/superseded resume must not start a fresh session either.
          checkCurrent();
          const detail =
            error && typeof error === "object"
              ? JSON.stringify({
                  message: (error as { message?: unknown }).message,
                  code: (error as { code?: unknown }).code,
                  data: (error as { data?: unknown }).data,
                })
              : String(error);
          if (btw) {
            log("warn", `${agent.id}: btw session/load ${resumeId} failed, re-forking: ${detail}`);
            session = await openFork();
          } else {
            log("warn", `${agent.id}: session/load ${resumeId} failed, starting fresh: ${detail}`);
            session = (await adapter.createSession(sessionOptions)) as AcpSession;
          }
        }
      } else if (forkFrom) {
        session = await openFork();
      } else if (btw) {
        throw new AdapterError("unknown", "旁聊会话已失效，请清空后重试");
      } else {
        session = (await adapter.createSession(sessionOptions)) as AcpSession;
      }
      checkCurrent();
      const live: Live = {
        key,
        agentKey,
        agentId: agent.id,
        cwd,
        piBridge: isPiBridgeLaunch(agent),
        agentEnv: { ...(agent.env ?? {}) },
        agentEntry: entry,
        session,
        autoAllow: params?.autoAllow === true,
        autoDeny: params?.autoDeny === true,
        forked: Boolean(forkFrom) || btw,
        buffer: [],
        timer: null,
        pendingPermissions: new Set(),
        promptSeq: 0,
        cancelTimer: null,
        cancelGen: 0,
        lastCancelAt: 0,
        watchdog: null,
        turnActive: false,
        turnOutput: 0,
        turnStartedAt: 0,
        pendingSteers: [],
      };
      // Seed from the session's own options so the "applied before the error"
      // check compares against what the agent really reports, not an empty set.
      const described = describeSession(session, caps, resumed);
      ensureCurrentModel(described.configOptions);
      live.lastConfigOptions = described.configOptions;
      live.startupBanner = startupBanner(session.raw) ?? undefined;
      lives.set(key, live);
      installed = true; // the live now owns this adapter reservation
      pump(live);
      return described;
    } catch (error) {
      checkCurrent();
      if (entry) {
        if (!entry.adapter.rawConnection?.isConnected && adapters.get(entry.key) === entry) adapters.delete(entry.key);
        return await withStderrContext(error, entry.stderrTail);
      }
      throw error;
    } finally {
      if (!installed) {
        if (session) {
          if (forkCreated && entry) await teardownBtwSession(entry, session.id);
          await session.dispose().catch(() => {});
        }
        if (entry) await release(entry, true);
      }
      if (opening.get(key) === operation) {
        opening.delete(key);
        // Never revoke the token belonging to a newer open of this key.
        if (!installed && !lives.has(key)) releaseSpaceBridgeToken(key);
      }
    }
  },

  async prompt(params) {
    const live = liveOf(params);
    const blocks = (params?.blocks ?? []) as ContentBlock[];
    if (blocks.length === 0) throw new AdapterError("unknown", "消息不能为空");
    if (live.cancelTimer) {
      clearTimeout(live.cancelTimer);
      live.cancelTimer = null;
    }
    const seq = ++live.promptSeq;
    const cancelGen = live.cancelGen;
    const rawConn = live.agentEntry.adapter.rawConnection;
    // The request itself is only SENT once this turn's slot on the shared agent
    // process is acquired — creating the promise inside the lock is the point.
    // The silence watchdog starts on send too, not while queued on the lock.
    void runAgentTurnLocked(live.agentKey, async () => {
      const send = () => (rawConn ? rawConn.prompt(live.session.id, blocks) : live.session.prompt(blocks));
      const begin = () => {
        live.turnActive = true;
        live.turnOutput = 0;
        live.turnStartedAt = Date.now();
        live.pendingSteers = [];
        armWatchdog(live, 1);
      };
      await settleAfterCancel(live);
      // Stop pressed while we were waiting: honour it instead of sending.
      if (live.cancelGen !== cancelGen) return { stopReason: "cancelled" };
      // CodeBuddy keeps the per-turn abort flag set after session/cancel, so the
      // next prompt can come back "cancelled" with nobody cancelling it — either
      // at once with no output, or after a reply that finished normally. Wait out
      // the teardown and retry an empty turn once; a turn that did produce output
      // counts as finished instead of surfacing a bogus cancel.
      for (let attempt = 0; attempt < 2; attempt++) {
        begin();
        const started = Date.now();
        const result = await send();
        if (result?.stopReason !== "cancelled" || live.cancelGen !== cancelGen) return result;
        if (live.turnOutput > 0) return { ...result, stopReason: "end_turn" };
        if (attempt > 0 || Date.now() - started >= CANCEL_POISON_MS) return result;
        await delay(CANCEL_SETTLE_MS);
        if (live.cancelGen !== cancelGen) return { stopReason: "cancelled" };
      }
      return { stopReason: "cancelled" };
    })
      .then((result) => {
        if (live.promptSeq !== seq) return;
        if (live.cancelTimer) {
          clearTimeout(live.cancelTimer);
          live.cancelTimer = null;
        }
        const error = promptErrorOf(result);
        live.session.emit({
          type: "raw",
          update: {
            [TURN_END]: {
              stopReason: result.stopReason,
              ...(error ? { error } : {}),
            },
          },
        });
      })
      .catch((error: unknown) => {
        if (live.promptSeq !== seq) return;
        if (live.cancelTimer) {
          clearTimeout(live.cancelTimer);
          live.cancelTimer = null;
        }
        live.session.emit({
          type: "raw",
          update: {
            [TURN_END]: {
              stopReason: "error",
              error: error instanceof Error ? error.message : String(error),
            },
          },
        });
      });
    return { accepted: true };
  },

  async steer(params) {
    const key = String(params?.key ?? "");
    const live = lives.get(key);
    const blocks = (params?.blocks ?? []) as ContentBlock[];
    if (blocks.length === 0) throw new AdapterError("unknown", "消息不能为空");
    if (!live || !live.turnActive) {
      return { accepted: true, mode: "immediate", injected: false, pendingCount: 0 };
    }
    const extMethod = steerExtensionMethod(live.agentEntry.caps);
    const rawConn = live.agentEntry.adapter.rawConnection;
    if (extMethod && rawConn && typeof rawConn.request === "function") {
      try {
        await rawConn.request(extMethod, { sessionId: live.session.id, prompt: blocks });
        return { accepted: true, mode: "in_turn", injected: true, pendingCount: 0 };
      } catch {
        // Fall back to non-destructive turn/tool-boundary delivery when the agent rejects native steer.
      }
    }
    const id = typeof params?.id === "string" && params.id ? params.id : `steer-${Date.now()}`;
    live.pendingSteers.push({
      id,
      blocks,
      text: extractBlocksText(blocks),
      queuedAt: Date.now(),
    });
    return {
      accepted: true,
      mode: "turn_boundary",
      injected: false,
      pendingCount: live.pendingSteers.length,
    };
  },

  async cancel(params) {
    const key = String(params?.key ?? "");
    const live = lives.get(key);
    if (!live) {
      // Reconcile host state if the Go side still thinks the turn is running.
      if (key) {
        notify("events", { key, events: [{ type: "turn_end", stopReason: "cancelled" }] });
      }
      return { ok: true };
    }
    for (const requestId of live.pendingPermissions) {
      await live.session.cancelPermission(requestId).catch(() => {});
      enqueue(live, { type: "permission_resolved", requestId, optionId: null } as never);
    }
    live.pendingPermissions.clear();
    live.pendingSteers = [];
    live.cancelGen += 1;
    live.lastCancelAt = Date.now();
    // Second click while already cancelling immediately force-stops the hung session.
    if (live.cancelTimer) {
      forceCancel(live);
      return { ok: true };
    }
    // Arm the grace timer before interrupt() so a blocked RPC pipe cannot prevent forceCancel.
    live.cancelTimer = setTimeout(() => forceCancel(live), 3_000);
    await live.session.interrupt().catch(() => {});
    return { ok: true };
  },

  async permission(params) {
    const live = liveOf(params);
    const requestId = String(params?.requestId ?? "");
    const optionId = typeof params?.optionId === "string" ? params.optionId : null;
    if (optionId) await live.session.respondPermission(requestId, optionId);
    else await live.session.cancelPermission(requestId);
    live.pendingPermissions.delete(requestId);
    enqueue(live, { type: "permission_resolved", requestId, optionId } as never);
    flush(live);
    return { ok: true };
  },

  async setMode(params) {
    const live = liveOf(params);
    const modeId = String(params?.modeId ?? "");
    if (!live.session.setMode) throw new AdapterError("unsupported", "该 agent 不支持切换模式");
    await live.session.setMode(modeId);
    enqueue(live, { type: "mode_update", currentModeId: modeId });
    flush(live);
    return { ok: true };
  },

  async setConfig(params) {
    const live = liveOf(params);
    const configId = String(params?.configId ?? "");
    const value = params?.value;
    const request =
      typeof value === "boolean"
        ? { sessionId: live.session.id, configId, type: "boolean" as const, value }
        : { sessionId: live.session.id, configId, value: String(value) };
    const before = configOptionValue(live.lastConfigOptions, configId) ?? "";
    const want = value == null ? "" : String(value);
    let configOptions: unknown[] = [];
    try {
      const response = await live.session.setConfigOption(request);
      if (Array.isArray(response.configOptions)) configOptions = response.configOptions;
    } catch (error) {
      const applied = await appliedConfigOptions(live, configId, value, before);
      if (!applied) throw error;
      configOptions = applied;
    }
    if (isStaleConfigResponse(configOptions, configId, value, before)) {
      const latest = live.lastConfigOptions;
      if (latest && configOptionValue(latest, configId) === want) {
        configOptions = latest;
      } else {
        // The first request succeeded but returned pre-switch options. Send it
        // once more so the agent rebuilds its config option list; keep the
        // original success if the retry is rejected (e.g. already-applied).
        try {
          const retry = await live.session.setConfigOption(request);
          if (Array.isArray(retry.configOptions) && retry.configOptions.length) configOptions = retry.configOptions;
        } catch {
          /* first call already succeeded */
        }
        if (isStaleConfigResponse(configOptions, configId, value, before)) {
          const settled = await appliedConfigOptions(live, configId, value, before, 120);
          if (settled) configOptions = settled;
        }
      }
    }
    // An empty list means the agent omitted configOptions from its response;
    // pushing it would clear every option in the host's live state.
    if (configOptions.length) {
      live.lastConfigOptions = configOptions;
      enqueue(live, { type: "config_update", configOptions } as never);
      flush(live);
    }
    return { configOptions };
  },

  async setAutoAllow(params) {
    const val = params?.autoAllow === true;
    const key = typeof params?.key === "string" ? params.key : "";
    if (key) {
      const live = lives.get(key);
      if (live && !live.autoDeny) live.autoAllow = val;
    } else {
      for (const live of lives.values()) {
        if (!live.autoDeny) live.autoAllow = val;
      }
    }
    return { ok: true };
  },

  async close(params) {
    const key = String(params?.key ?? "");
    invalidateOpen(key);
    const live = lives.get(key);
    if (!live) {
      releaseSpaceBridgeToken(key);
      return { ok: true };
    }
    lives.delete(key);
    releaseSpaceBridgeToken(key);
    disarmWatchdog(live);
    if (live.forked) {
      await teardownBtwSession(live.agentEntry, live.session.id);
    }
    await live.session.dispose().catch(() => {});
    await release(live.agentEntry);
    return { ok: true };
  },

  async shutdown() {
    await disposeAll();
    setTimeout(() => process.exit(0), 10);
    return { ok: true };
  },
};

function forceCancel(live: Live, reason?: string): void {
  if (live.cancelTimer) {
    clearTimeout(live.cancelTimer);
    live.cancelTimer = null;
  }
  disarmWatchdog(live);
  live.turnActive = false;
  live.promptSeq += 1;
  flush(live);
  notify("events", {
    key: live.key,
    events: [
      {
        type: "turn_end",
        // Tells the host the session was disposed hard, so it drops the
        // persisted resume id instead of resuming a likely-wedged session.
        forced: true,
        ...(reason ? { stopReason: "error", error: reason } : { stopReason: "cancelled" }),
      },
    ],
  });
  if (lives.get(live.key) === live) {
    lives.delete(live.key);
    releaseSpaceBridgeToken(live.key);
    // A forced cancel means the agent ignored session/cancel and is likely wedged.
    // Bump the launch generation and dispose immediately if no other session shares it,
    // so the next turn spawns a fresh process instead of reusing the hung one.
    const entry = live.agentEntry;
    bumpGenerationBase(entry.baseKey);
    void (async () => {
      if (live.forked) {
        await teardownBtwSession(entry, live.session.id, 1_000);
      }
      await live.session.dispose().catch(() => {});
      await release(entry, true);
    })();
  }
}

async function disposeAll(): Promise<void> {
  opening.clear();
  for (const live of lives.values()) {
    if (live.cancelTimer) clearTimeout(live.cancelTimer);
    disarmWatchdog(live);
    if (live.forked) {
      await teardownBtwSession(live.agentEntry, live.session.id, 1_500);
    }
    await live.session.dispose().catch(() => {});
  }
  lives.clear();
  spaceBridgeTokens.clear();
  spaceBridgeKeyTokens.clear();
  agentTurnTails.clear();
  for (const { adapter } of adapters.values()) await adapter.dispose().catch(() => {});
  adapters.clear();
}

// Agents like CodeBuddy resolve session/prompt with stopReason "refusal"
// instead of rejecting JSON-RPC, attaching the readable reason in _meta.
export function promptErrorOf(result: unknown): string | undefined {
  if (!result || typeof result !== "object") return undefined;
  const meta = (result as { _meta?: Record<string, unknown> })._meta;
  if (!meta || typeof meta !== "object") return undefined;
  for (const key of ["codebuddy.ai/errorMessage", "errorMessage", "error"]) {
    const v = meta[key];
    if (typeof v === "string" && v.trim()) return v.trim();
  }
  return undefined;
}

/** Keep error frames bounded: some agents put a whole HTTP body or stack in `details`. */
export const MAX_ERROR_TEXT = 1200;

/**
 * Preserve the JSON-RPC error code. Callers need it to tell "the agent applied
 * the change but answered -32603" apart from a genuine failure; matching on the
 * message text breaks as soon as an agent localizes or wraps it.
 */
export function errorCode(error: unknown): string {
  if (error && typeof error === "object" && "code" in error) {
    const code = (error as { code?: unknown }).code;
    if (typeof code === "number") return code === -32603 ? "internal_error" : String(code);
    if (typeof code === "string" && code) return code;
  }
  return "unknown";
}

export function errorFrame(id: number, error: unknown) {
  if (error instanceof AdapterError) return { id, error: { message: error.message, code: error.code } };
  const message = error instanceof Error ? error.message : String(error);
  // ACP agents answer thrown handlers with a generic JSON-RPC "Internal error";
  // the useful text is in error.data.details. Surface it instead of losing it.
  let detail = "";
  if (error && typeof error === "object" && "data" in error) {
    const data = error.data;
    if (data && typeof data === "object" && "details" in data && typeof data.details === "string") {
      detail = data.details.trim();
    }
  }
  const text = detail && detail !== message ? `${message}: ${detail}` : message;
  const bounded = text.length > MAX_ERROR_TEXT ? `${text.slice(0, MAX_ERROR_TEXT)}…` : text;
  return { id, error: { message: bounded, code: errorCode(error) } };
}

const spaceWakeToolDef = {
  name: spaceWakeTool,
  description:
    "把当前任务移交给协作空间里的另一个成员或超管，并唤醒它继续处理。只在确实需要对方接手/确认时调用；目标用花名册里的 botId。正文里的 @名字只用于展示，不会唤醒任何人。",
  inputSchema: {
    type: "object",
    properties: {
      to: { type: "string", description: "目标成员的 botId（见花名册 ROSTER.md），或唯一的成员名称" },
      reason: { type: "string", description: "为什么移交，以及对方需要做什么" },
    },
    required: ["to", "reason"],
    additionalProperties: false,
  },
};

const spaceClaimToolDef = {
  name: spaceClaimTool,
  description:
    "在协作空间中声明对某个文件/目录（kind='file'）或任务（kind='task'）的独占租约，防止多个并发 Worker 修改同一文件或重复处理同一任务。",
  inputSchema: {
    type: "object",
    properties: {
      kind: { type: "string", enum: ["file", "task"], description: "资源类型：file 或 task" },
      resource: { type: "string", description: "相对仓库路径（如 src/app.ts）或任务标识" },
      ttlSeconds: { type: "number", description: "租约有效秒数（可选，默认 600 秒）" },
    },
    required: ["kind", "resource"],
    additionalProperties: false,
  },
};

const spaceReleaseToolDef = {
  name: spaceReleaseTool,
  description: "释放自己持有的文件或任务 claim；设置 all=true 可释放当前成员的全部 claim。",
  inputSchema: {
    type: "object",
    properties: {
      kind: { type: "string", enum: ["file", "task"] },
      resource: { type: "string" },
      all: { type: "boolean" },
    },
    additionalProperties: false,
  },
};

const spaceClaimsToolDef = {
  name: spaceClaimsTool,
  description: "查看当前协作会话中所有活跃的文件/任务 claim，避免与其他成员冲突。",
  inputSchema: {
    type: "object",
    properties: {},
    additionalProperties: false,
  },
};

const spaceToolDefs = [spaceWakeToolDef, spaceClaimToolDef, spaceReleaseToolDef, spaceClaimsToolDef];

/**
 * Minimal MCP stdio server (`sidecar.mjs --space-mcp`). It is spawned by the
 * agent via ACP `mcpServers`; every tool call is forwarded to the loopback
 * bridge, which asks the Go host to validate and route it.
 */
function runSpaceMcp(): void {
  const url = process.env.XCHAT_MCP_URL ?? "";
  const token = process.env.XCHAT_MCP_TOKEN ?? "";
  const key = process.env.XCHAT_SPACE_KEY ?? "";
  const write = (frame: unknown) => process.stdout.write(`${JSON.stringify(frame)}\n`);
  const respond = (id: unknown, result: unknown) => write({ jsonrpc: "2.0", id, result });
  const fail = (id: unknown, code: number, message: string) =>
    write({ jsonrpc: "2.0", id, error: { code, message } });

  const toolError = (id: unknown, message: string) =>
    respond(id, { content: [{ type: "text", text: message }], isError: true });

  const callTool = async (id: unknown, params: Record<string, unknown> | undefined) => {
    const toolName = typeof params?.name === "string" ? params.name : "";
    const rawArgs = params?.arguments;
    const args = rawArgs && typeof rawArgs === "object" ? (rawArgs as Record<string, unknown>) : {};
    if (!url || !token || !key) {
      toolError(id, `${toolName || "space_tool"} 未配置：这份会话没有接上宿主`);
      return;
    }
    let endpoint = url;
    let payload: Record<string, unknown>;
    if (toolName === spaceWakeTool) {
      const to = typeof args.to === "string" ? args.to.trim() : "";
      const reason = typeof args.reason === "string" ? args.reason.trim() : "";
      if (!to || !reason) {
        toolError(id, "space_wake 需要 to 和 reason");
        return;
      }
      payload = { key, to, reason };
    } else if (toolName === spaceClaimTool || toolName === spaceReleaseTool || toolName === spaceClaimsTool) {
      endpoint = url.replace(/\/space-wake$/, "/space-tool");
      payload = { key, tool: toolName, args };
    } else {
      fail(id, -32602, `unknown tool ${toolName}`);
      return;
    }
    try {
      const res = await fetch(endpoint, {
        method: "POST",
        headers: { "content-type": "application/json", authorization: `Bearer ${token}` },
        body: JSON.stringify(payload),
        signal: AbortSignal.timeout(15000),
      });
      const data: unknown = await res.json();
      let ok = false;
      if (typeof data === "object" && data !== null && "ok" in data) {
        ok = data.ok === true;
      }
      respond(id, { content: [{ type: "text", text: JSON.stringify(data) }], isError: !ok });
    } catch (error) {
      toolError(id, error instanceof Error ? error.message : String(error));
    }
  };

  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
  lines.on("line", (line) => {
    if (!line.trim()) return;
    let raw: unknown;
    try {
      raw = JSON.parse(line);
    } catch {
      return;
    }
    if (!raw || typeof raw !== "object") return;
    if (!("method" in raw) || typeof raw.method !== "string") return;
    if (!("id" in raw) || (typeof raw.id !== "number" && typeof raw.id !== "string")) return; // notifications need no answer
    const id = raw.id;
    const params =
      "params" in raw && raw.params && typeof raw.params === "object"
        ? (raw.params as Record<string, unknown>)
        : undefined;
    switch (raw.method) {
      case "initialize": {
        const requested = typeof params?.protocolVersion === "string" ? params.protocolVersion : "2024-11-05";
        respond(id, {
          protocolVersion: requested,
          capabilities: { tools: {} },
          serverInfo: { name: "x-chat-space", version },
        });
        return;
      }
      case "tools/list":
        respond(id, { tools: spaceToolDefs });
        return;
      case "tools/call":
        void callTool(id, params);
        return;
      case "ping":
        respond(id, {});
        return;
      default:
        fail(id, -32601, `unknown method ${raw.method}`);
    }
  });
  lines.on("close", () => process.exit(0));
}

async function serve(): Promise<void> {
  await startSpaceMcpBridge();
  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
  lines.on("line", (line) => {
    if (!line.trim()) return;
    let frame: { id?: unknown; method?: unknown; params?: unknown; result?: unknown; error?: unknown };
    try {
      frame = JSON.parse(line) as typeof frame;
    } catch {
      log("error", `bad frame: ${line.slice(0, 200)}`);
      return;
    }
    if (typeof frame.method !== "string") {
      settleHostCall(frame);
      return;
    }
    const request = frame as Request;
    const handler = methods[request.method];
    if (!handler) {
      send({ id: request.id, error: { message: `unknown method ${request.method}`, code: "unknown" } });
      return;
    }
    handler(request.params).then(
      (result) => send({ id: request.id, result: result ?? null }),
      (error: unknown) => send(errorFrame(request.id, error)),
    );
  });
  // The host going away (stdin closed) takes every agent process with it.
  lines.on("close", () => {
    rejectHostCalls("host closed");
    void disposeAll().finally(() => process.exit(0));
  });
  for (const signal of ["SIGTERM", "SIGINT"] as const) {
    process.on(signal, () => {
      rejectHostCalls("sidecar stopped");
      void disposeAll().finally(() => process.exit(0));
    });
  }
  notify("ready", { version, node: process.version });
}

if (!process.env.XCHAT_SIDECAR_TEST_IMPORT) {
  if (process.argv.includes("--space-mcp")) runSpaceMcp();
  else void serve();
}
