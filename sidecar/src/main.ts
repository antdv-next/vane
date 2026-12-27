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
import { spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import {
  closeSync,
  existsSync,
  fstatSync,
  mkdirSync,
  openSync,
  readdirSync,
  readFileSync,
  readSync,
  realpathSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:http";
import { homedir } from "node:os";
import { basename, delimiter, dirname, isAbsolute, join, relative, resolve } from "node:path";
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
        if (
          tool !== spaceWakeTool &&
          tool !== spaceClaimTool &&
          tool !== spaceReleaseTool &&
          tool !== spaceClaimsTool &&
          tool !== spaceBoardGetTool &&
          tool !== spaceBoardUpdateTool
        ) {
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
const spaceBoardGetTool = "space_board_get";
const spaceBoardUpdateTool = "space_board_update";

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
  /** True when this live belongs to an external Agent gateway task (RFC 0003). */
  externalTask: boolean;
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
  agentId: string;
  cwd: string;
  command: string;
  startedAt: number;
  adapter: AcpAgentAdapter;
  caps: AgentCapabilities;
  users: number;
  stderrTail: string[];
  baseKey: string;
}

const sidecarStartedAt = Date.now();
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

export async function withStderrContext(error: unknown, stderrTail: string[]): Promise<never> {
  if (stderrTail.length === 0) {
    // Give child stderr a brief tick to flush after stdout closes.
    await new Promise((r) => setTimeout(r, 80));
  }
  // Always extract error.data.details before wrapping in AdapterError — ACP
  // servers report thrown handler errors as JSON-RPC -32603 "Internal error"
  // with the real diagnostic inside data.details.
  const base = errorMessageWithDetails(error);
  const code = error instanceof AdapterError ? error.code : errorCode(error);
  if (stderrTail.length > 0) {
    const tail = stderrTail.slice(-2).join(" | ");
    const combined = `${base}（${tail}）`;
    const bounded = combined.length > MAX_ERROR_TEXT ? `${combined.slice(0, MAX_ERROR_TEXT)}…` : combined;
    throw new AdapterError(code === "unknown" ? "initialize_failed" : code, bounded);
  }
  if (error instanceof AdapterError) throw error;
  throw new AdapterError(code, base);
}

// ------------------------------------------------ managed npx ACP bridge cache

export interface ParsedNpxLaunch {
  pkgSpec: string;
  pkgName: string;
  /** True when the spec pins a concrete version (e.g. `foo@1.2.3`) rather than floating (`foo` / `foo@latest`). */
  pinned: boolean;
  extraArgs: string[];
  slug: string;
}

const NPX_PASSTHROUGH_FLAGS = new Set(["-y", "--yes", "--prefer-offline", "-q", "--quiet"]);
const SAFE_NPM_SPEC_RE = /^[a-zA-Z0-9@._/+:-]+$/;

/**
 * Parses a standard `npx [-y] <pkgSpec> [...extraArgs]` launch spec into its
 * package identity and trailing arguments. Returns null for non-npx commands or
 * complex npx flags (such as `-p`/`--package`/`-c`/`--call`) so those fall back
 * to the raw `npx` runner untouched.
 */
export function parseNpxPackageLaunch(agent: AgentLaunch): ParsedNpxLaunch | null {
  const runner = basename(agent.command).toLowerCase().replace(/\.(cmd|exe|bat|ps1)$/, "");
  if (runner !== "npx") return null;
  const args = agent.args ?? [];
  let idx = 0;
  while (idx < args.length && args[idx].startsWith("-")) {
    if (!NPX_PASSTHROUGH_FLAGS.has(args[idx])) return null;
    idx += 1;
  }
  if (idx >= args.length) return null;
  const pkgSpec = args[idx].trim();
  if (!pkgSpec || pkgSpec.startsWith(".") || pkgSpec.startsWith("/") || pkgSpec.startsWith("\\") || !SAFE_NPM_SPEC_RE.test(pkgSpec)) {
    return null;
  }
  let pkgName = pkgSpec;
  let versionPart = "";
  if (pkgSpec.startsWith("@")) {
    const slash = pkgSpec.indexOf("/");
    if (slash <= 1 || slash === pkgSpec.length - 1) return null;
    const at = pkgSpec.indexOf("@", slash + 1);
    if (at > 0) {
      pkgName = pkgSpec.slice(0, at);
      versionPart = pkgSpec.slice(at + 1);
    }
  } else {
    const at = pkgSpec.indexOf("@");
    if (at > 0) {
      pkgName = pkgSpec.slice(0, at);
      versionPart = pkgSpec.slice(at + 1);
    }
  }
  if (!pkgName) return null;
  const pinned = Boolean(versionPart) && versionPart !== "latest" && versionPart !== "next";
  const hash = createHash("sha256").update(pkgSpec).digest("hex").slice(0, 12);
  const label = pkgName.replace(/^@/, "").replace(/[^a-zA-Z0-9._-]+/g, "-");
  return {
    pkgSpec,
    pkgName,
    pinned,
    extraArgs: args.slice(idx + 1),
    slug: `${label}-${hash}`,
  };
}

interface ManagedBridgePointer {
  pkgSpec: string;
  pkgName: string;
  version: string;
  dir: string;
  bin: string;
  installedAt: number;
  checkedAt: number;
}

const MANAGED_BRIDGE_UPDATE_INTERVAL_MS = 24 * 60 * 60 * 1000;
const managedBridgeLocks = new Map<string, Promise<void>>();
const managedBridgeBgChecks = new Set<string>();

function withManagedBridgeLock<T>(key: string, fn: () => Promise<T>): Promise<T> {
  const prev = (managedBridgeLocks.get(key) ?? Promise.resolve()).then(() => {}, () => {});
  let release!: () => void;
  const gate = new Promise<void>((r) => {
    release = r;
  });
  managedBridgeLocks.set(key, prev.then(() => gate));
  return prev.then(async () => {
    try {
      return await fn();
    } finally {
      release();
    }
  });
}

function managedBridgeRoot(): string {
  const fromEnv = process.env.XCHAT_ACP_CACHE_DIR?.trim();
  if (fromEnv) return fromEnv;
  return join(homedir(), ".config", "Vane", "acp-bridges");
}

function resolveNpmRunner(
  env: Record<string, string>,
  opts: { platform?: NodeJS.Platform; execPath?: string; pathDelimiter?: string } = {},
): { command: string; prefixArgs: string[]; shell: boolean } | null {
  const platform = opts.platform ?? process.platform;
  const execPath = opts.execPath ?? process.execPath;
  const sep = opts.pathDelimiter ?? delimiter;
  const npmName = platform === "win32" ? "npm.cmd" : "npm";
  const nodeBinDir = dirname(execPath);
  const pathKey = Object.keys(env).find((k) => k.toLowerCase() === "path") ??
    Object.keys(process.env).find((k) => k.toLowerCase() === "path") ?? "PATH";
  const rawPath = env[pathKey] ?? process.env[pathKey] ?? "";
  const cleanPathDirs = rawPath.split(sep).filter(Boolean).filter((d) => !isPnpmShimDir(d));
  const candidateDirs = [nodeBinDir, ...cleanPathDirs];

  for (const dir of candidateDirs) {
    if (isPnpmShimDir(dir)) continue;
    const candidate = join(dir, npmName);
    if (!existsSync(candidate)) continue;
    env[pathKey] = [dir, ...cleanPathDirs.filter((d) => d !== dir)].join(sep);
    // On Windows, running npm-cli.js directly via node avoids cmd.exe wrapping
    // and handles spaces in install paths cleanly.
    if (platform === "win32") {
      const npmCliJs = join(dir, "node_modules", "npm", "bin", "npm-cli.js");
      if (existsSync(npmCliJs)) {
        return { command: execPath, prefixArgs: [npmCliJs], shell: false };
      }
      return { command: candidate, prefixArgs: [], shell: true };
    }
    return { command: candidate, prefixArgs: [], shell: false };
  }
  return null;
}

function runSubprocess(
  command: string,
  args: string[],
  opts: { cwd?: string; env: Record<string, string>; shell?: boolean; timeoutMs: number },
): Promise<{ code: number; stdout: string; stderr: string }> {
  return new Promise((resolvePromise, rejectPromise) => {
    const child = spawn(command, args, {
      cwd: opts.cwd,
      env: { ...process.env, ...opts.env },
      shell: opts.shell ?? false,
      windowsHide: true,
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    let timedOut = false;
    child.stdout?.on("data", (chunk) => {
      if (stdout.length < 32_768) stdout += chunk.toString();
    });
    child.stderr?.on("data", (chunk) => {
      if (stderr.length < 32_768) stderr += chunk.toString();
    });
    const timer = setTimeout(() => {
      timedOut = true;
      try {
        child.kill("SIGKILL");
      } catch {
        /* ignore */
      }
    }, opts.timeoutMs);
    timer.unref?.();
    child.on("error", (err) => {
      clearTimeout(timer);
      rejectPromise(err);
    });
    child.on("close", (code) => {
      clearTimeout(timer);
      if (timedOut) {
        rejectPromise(new Error(`command timed out after ${opts.timeoutMs}ms: ${command} ${args.join(" ")}`));
        return;
      }
      resolvePromise({ code: code ?? -1, stdout, stderr });
    });
  });
}

function writeJsonAtomic(filePath: string, data: unknown): void {
  const tmp = `${filePath}.${process.pid}.${randomBytes(4).toString("hex")}.tmp`;
  writeFileSync(tmp, JSON.stringify(data, null, 2), "utf8");
  renameSync(tmp, filePath);
}

function resolvePackageBinRelPath(installDir: string, pkgName: string): { version: string; binRel: string } | null {
  const pkgJsonPath = join(installDir, "node_modules", ...pkgName.split("/"), "package.json");
  if (!existsSync(pkgJsonPath)) return null;
  let pkg: { version?: unknown; bin?: unknown };
  try {
    pkg = JSON.parse(readFileSync(pkgJsonPath, "utf8"));
  } catch {
    return null;
  }
  const version = typeof pkg.version === "string" ? pkg.version : "";
  const shortName = pkgName.split("/").pop() ?? pkgName;
  let binEntry = "";
  if (typeof pkg.bin === "string") {
    binEntry = pkg.bin;
  } else if (pkg.bin && typeof pkg.bin === "object") {
    const map = pkg.bin as Record<string, unknown>;
    if (typeof map[shortName] === "string") {
      binEntry = map[shortName];
    } else {
      for (const v of Object.values(map)) {
        if (typeof v === "string" && v.trim()) {
          binEntry = v;
          break;
        }
      }
    }
  }
  if (!binEntry) return null;
  const pkgDir = dirname(pkgJsonPath);
  const absBin = resolve(pkgDir, binEntry);
  if (!existsSync(absBin)) return null;
  // Store relative path from installDir so pointer remains portable.
  const rel = relative(installDir, absBin);
  if (!rel || rel.startsWith("..") || isAbsolute(rel)) return null;
  return { version, binRel: rel };
}

/**
 * Checks whether `@anthropic-ai/claude-agent-sdk` inside an installed bridge
 * has its platform native binary (e.g. `claude-agent-sdk-win32-x64/claude.exe`)
 * when that SDK version declares a platform optional dependency.
 */
export function checkClaudeSdkNativeBinary(
  installDir: string,
  opts: { platform?: NodeJS.Platform; arch?: string } = {},
): { ok: boolean; reason?: string } {
  const platform = opts.platform ?? process.platform;
  const arch = opts.arch ?? process.arch;
  const sdkPkgPath = join(installDir, "node_modules", "@anthropic-ai", "claude-agent-sdk", "package.json");
  if (!existsSync(sdkPkgPath)) return { ok: true };
  let sdkPkg: { optionalDependencies?: Record<string, string> };
  try {
    sdkPkg = JSON.parse(readFileSync(sdkPkgPath, "utf8"));
  } catch {
    return { ok: false, reason: "invalid @anthropic-ai/claude-agent-sdk/package.json" };
  }
  const optDeps = sdkPkg.optionalDependencies;
  if (!optDeps || typeof optDeps !== "object") return { ok: true };
  const targetPkg = `@anthropic-ai/claude-agent-sdk-${platform}-${arch}`;
  if (!(targetPkg in optDeps)) return { ok: true };
  const binName = platform === "win32" ? "claude.exe" : "claude";
  const hoisted = join(installDir, "node_modules", "@anthropic-ai", `claude-agent-sdk-${platform}-${arch}`, binName);
  if (existsSync(hoisted)) return { ok: true };
  const nested = join(
    installDir,
    "node_modules",
    "@anthropic-ai",
    "claude-agent-sdk",
    "node_modules",
    "@anthropic-ai",
    `claude-agent-sdk-${platform}-${arch}`,
    binName,
  );
  if (existsSync(nested)) return { ok: true };
  return { ok: false, reason: `missing native binary ${targetPkg}/${binName}` };
}

/**
 * Verifies a managed bridge installation still has its entry bin and any
 * platform-specific optional native binary packages (such as Claude Agent SDK
 * or Codex ACP native binaries) intact.
 */
export function checkManagedBridgeHealth(
  installDir: string,
  pkgName: string,
  binRel: string,
  opts: { platform?: NodeJS.Platform; arch?: string } = {},
): { ok: boolean; reason?: string } {
  const platform = opts.platform ?? process.platform;
  const arch = opts.arch ?? process.arch;
  const binPath = join(installDir, binRel);
  if (!existsSync(binPath)) return { ok: false, reason: `missing bin ${binRel}` };

  // Check top-level package optionalDependencies for platform-specific binaries
  // (e.g. `@agentclientprotocol/codex-acp-win32-x64`).
  const pkgJsonPath = join(installDir, "node_modules", ...pkgName.split("/"), "package.json");
  if (existsSync(pkgJsonPath)) {
    try {
      const pkg = JSON.parse(readFileSync(pkgJsonPath, "utf8")) as { optionalDependencies?: Record<string, string> };
      const optDeps = pkg.optionalDependencies;
      if (optDeps && typeof optDeps === "object") {
        const suffix = `-${platform}-${arch}`;
        const matching = Object.keys(optDeps).filter(
          (name) => name.endsWith(suffix) || name.includes(`${suffix}-`),
        );
        if (matching.length > 0) {
          const pkgNodeModules = join(dirname(pkgJsonPath), "node_modules");
          const hasAny = matching.some(
            (dep) =>
              existsSync(join(installDir, "node_modules", ...dep.split("/"))) ||
              existsSync(join(pkgNodeModules, ...dep.split("/"))),
          );
          if (!hasAny) {
            return { ok: false, reason: `missing optional platform package (${matching.join(" | ")})` };
          }
        }
      }
    } catch {
      return { ok: false, reason: `invalid ${pkgName}/package.json` };
    }
  }

  // Claude ACP delegates native binary loading to `@anthropic-ai/claude-agent-sdk`.
  if (pkgName.includes("claude-") && pkgName.endsWith("-acp")) {
    return checkClaudeSdkNativeBinary(installDir, opts);
  }
  return { ok: true };
}

function launchCommandForBin(binPath: string, extraArgs: string[]): { command: string; args: string[] } {
  const lower = binPath.toLowerCase();
  if (lower.endsWith(".js") || lower.endsWith(".mjs") || lower.endsWith(".cjs")) {
    return { command: process.execPath, args: [binPath, ...extraArgs] };
  }
  try {
    const fd = openSync(binPath, "r");
    try {
      const buf = Buffer.alloc(128);
      const n = readSync(fd, buf, 0, buf.length, 0);
      const firstLine = buf.subarray(0, n).toString("utf8").split(/\r?\n/, 1)[0] ?? "";
      if (firstLine.startsWith("#!") && /\bnode\b/.test(firstLine)) {
        return { command: process.execPath, args: [binPath, ...extraArgs] };
      }
    } finally {
      closeSync(fd);
    }
  } catch {
    /* ignore and execute directly */
  }
  return { command: binPath, args: [...extraArgs] };
}

function pruneOldBridgeDirs(pkgRoot: string, keepDir: string): void {
  try {
    for (const ent of readdirSync(pkgRoot, { withFileTypes: true })) {
      if (!ent.isDirectory() || ent.name === keepDir || !ent.name.startsWith("v-")) continue;
      try {
        rmSync(join(pkgRoot, ent.name), { recursive: true, force: true });
      } catch {
        // On Windows, an older session may still hold a lock on its claude.exe /
        // codex.exe; leave it untouched and retry on the next install.
      }
    }
  } catch {
    /* best effort */
  }
}

async function installManagedBridgeVersion(
  pkgRoot: string,
  parsed: ParsedNpxLaunch,
  env: Record<string, string>,
): Promise<ManagedBridgePointer | null> {
  const npm = resolveNpmRunner(env);
  if (!npm) return null;
  mkdirSync(pkgRoot, { recursive: true });
  const dirName = `v-${Date.now()}-${randomBytes(4).toString("hex")}`;
  const installDir = join(pkgRoot, dirName);
  mkdirSync(installDir, { recursive: true });
  try {
    // Minimal package.json prevents npm from walking up into an ancestor project.
    writeFileSync(join(installDir, "package.json"), '{"private":true}\n', "utf8");
    const installArgs = [
      ...npm.prefixArgs,
      "install",
      "--prefix",
      ".",
      "--no-audit",
      "--no-fund",
      "--no-save",
      "--omit=dev",
      "--include=optional",
      parsed.pkgSpec,
    ];
    const cmd = npm.shell && npm.command.includes(" ") ? `"${npm.command}"` : npm.command;
    const res = await runSubprocess(cmd, installArgs, {
      cwd: installDir,
      env,
      shell: npm.shell,
      timeoutMs: 120_000,
    });
    if (res.code !== 0) {
      log("warn", `managed-bridge: npm install ${parsed.pkgSpec} exited ${res.code}: ${res.stderr.trim().slice(-400)}`);
      try {
        rmSync(installDir, { recursive: true, force: true });
      } catch {
        /* ignore */
      }
      return null;
    }
    const resolvedBin = resolvePackageBinRelPath(installDir, parsed.pkgName);
    if (!resolvedBin) {
      log("warn", `managed-bridge: could not resolve bin entry for ${parsed.pkgSpec}`);
      try {
        rmSync(installDir, { recursive: true, force: true });
      } catch {
        /* ignore */
      }
      return null;
    }
    const nowMs = Date.now();
    const pointer: ManagedBridgePointer = {
      pkgSpec: parsed.pkgSpec,
      pkgName: parsed.pkgName,
      version: resolvedBin.version,
      dir: dirName,
      bin: resolvedBin.binRel,
      installedAt: nowMs,
      checkedAt: nowMs,
    };
    writeJsonAtomic(join(pkgRoot, "current.json"), pointer);
    pruneOldBridgeDirs(pkgRoot, dirName);
    return pointer;
  } catch (err) {
    log("warn", `managed-bridge: install ${parsed.pkgSpec} failed: ${err instanceof Error ? err.message : String(err)}`);
    try {
      rmSync(installDir, { recursive: true, force: true });
    } catch {
      /* ignore */
    }
    return null;
  }
}

function readManagedBridgePointer(pkgRoot: string): ManagedBridgePointer | null {
  const pointerPath = join(pkgRoot, "current.json");
  if (!existsSync(pointerPath)) return null;
  try {
    const raw = JSON.parse(readFileSync(pointerPath, "utf8")) as Partial<ManagedBridgePointer>;
    if (!raw || typeof raw.dir !== "string" || typeof raw.bin !== "string" || !raw.dir || !raw.bin) return null;
    return {
      pkgSpec: typeof raw.pkgSpec === "string" ? raw.pkgSpec : "",
      pkgName: typeof raw.pkgName === "string" ? raw.pkgName : "",
      version: typeof raw.version === "string" ? raw.version : "",
      dir: raw.dir,
      bin: raw.bin,
      installedAt: typeof raw.installedAt === "number" ? raw.installedAt : 0,
      checkedAt: typeof raw.checkedAt === "number" ? raw.checkedAt : 0,
    };
  } catch {
    return null;
  }
}

function scheduleManagedBridgeUpdate(pkgRoot: string, parsed: ParsedNpxLaunch, current: ManagedBridgePointer, env: Record<string, string>): void {
  if (parsed.pinned || managedBridgeBgChecks.has(parsed.slug)) return;
  managedBridgeBgChecks.add(parsed.slug);
  const envCopy = { ...env };
  void withManagedBridgeLock(parsed.slug, async () => {
    const latestPointer = readManagedBridgePointer(pkgRoot);
    if (!latestPointer) return;
    const npm = resolveNpmRunner(envCopy);
    if (!npm) return;
    const updatedCheck: ManagedBridgePointer = { ...latestPointer, checkedAt: Date.now() };
    try {
      writeJsonAtomic(join(pkgRoot, "current.json"), updatedCheck);
    } catch {
      /* ignore */
    }
    const viewRes = await runSubprocess(npm.command, [...npm.prefixArgs, "view", parsed.pkgSpec, "version"], {
      env: envCopy,
      shell: npm.shell,
      timeoutMs: 15_000,
    }).catch(() => null);
    if (!viewRes || viewRes.code !== 0) return;
    const remoteVersion = viewRes.stdout.trim().split(/\r?\n/).pop()?.trim() ?? "";
    if (!remoteVersion || remoteVersion === latestPointer.version) return;
    log("info", `managed-bridge: updating ${parsed.pkgSpec} ${latestPointer.version || "?"} -> ${remoteVersion} in fresh directory`);
    // Installs into a brand-new v-* directory and atomically flips current.json,
    // so currently running sessions keep their own binaries untouched on Windows.
    await installManagedBridgeVersion(pkgRoot, parsed, envCopy);
  }).finally(() => {
    managedBridgeBgChecks.delete(parsed.slug);
  });
}

/**
 * Resolves an `npx -y <pkg>` ACP bridge through x-chat's version-isolated cache
 * instead of global `_npx`. Existing healthy installs launch directly via `node`
 * without spawning `npx.cmd` or mutating live binaries in place (preventing the
 * Windows EPERM cache corruption when an older `claude.exe` is still running).
 */
export async function resolveManagedBridgeLaunch(
  agent: AgentLaunch,
  env: Record<string, string>,
  opts: { forceUpdateCheck?: boolean; rootDir?: string } = {},
): Promise<{ command: string; args: string[]; installDir?: string; healthy?: boolean } | null> {
  const parsed = parseNpxPackageLaunch(agent);
  if (!parsed) return null;
  const rootDir = opts.rootDir ?? managedBridgeRoot();
  const pkgRoot = join(rootDir, parsed.slug);

  const tryReadHealthy = (): { pointer: ManagedBridgePointer; installDir: string; health: { ok: boolean; reason?: string } } | null => {
    const pointer = readManagedBridgePointer(pkgRoot);
    if (!pointer) return null;
    const installDir = join(pkgRoot, pointer.dir);
    const health = checkManagedBridgeHealth(installDir, parsed.pkgName, pointer.bin);
    return { pointer, installDir, health };
  };

  // Fast path: healthy cached version already exists -> launch immediately with
  // zero lock wait and zero network calls.
  const existing = tryReadHealthy();
  if (existing && existing.health.ok) {
    const stale = Date.now() - (existing.pointer.checkedAt || existing.pointer.installedAt) >= MANAGED_BRIDGE_UPDATE_INTERVAL_MS;
    if (opts.forceUpdateCheck || stale) {
      scheduleManagedBridgeUpdate(pkgRoot, parsed, existing.pointer, env);
    }
    const launch = launchCommandForBin(join(existing.installDir, existing.pointer.bin), parsed.extraArgs);
    return { ...launch, installDir: existing.installDir, healthy: true };
  }

  // Slow path: serialize concurrent installs for the same package (e.g. a Space
  // dispatching multiple Claude workers simultaneously on a cold cache).
  return await withManagedBridgeLock(parsed.slug, async () => {
    const recheck = tryReadHealthy();
    if (recheck && recheck.health.ok) {
      const launch = launchCommandForBin(join(recheck.installDir, recheck.pointer.bin), parsed.extraArgs);
      return { ...launch, installDir: recheck.installDir, healthy: true };
    }
    if (recheck && !recheck.health.ok) {
      log("warn", `managed-bridge: cached ${parsed.pkgSpec} unhealthy (${recheck.health.reason}); reinstalling into fresh directory`);
    }
    const installed = await installManagedBridgeVersion(pkgRoot, parsed, env);
    if (!installed) return null;
    const installDir = join(pkgRoot, installed.dir);
    const health = checkManagedBridgeHealth(installDir, parsed.pkgName, installed.bin);
    if (!health.ok) {
      log("warn", `managed-bridge: installed ${parsed.pkgSpec} still missing native binary (${health.reason})`);
    }
    const launch = launchCommandForBin(join(installDir, installed.bin), parsed.extraArgs);
    return { ...launch, installDir, healthy: health.ok };
  });
}

/** True for launch specs that run Claude Code through claude-agent-acp / claude-code-acp. */
export function isClaudeBridgeLaunch(agent: AgentLaunch): boolean {
  const runner = basename(agent.command).toLowerCase().replace(/\.(cmd|exe|bat|ps1)$/, "");
  if (runner !== "npx") return false;
  return /(^|[\s/\\])(@agentclientprotocol\/|@zed-industries\/)?claude-(agent|code)-acp(@[^\s]+)?(\s|$)/.test(
    (agent.args ?? []).join(" "),
  );
}

/**
 * Fallback for Claude ACP when the bundled `@anthropic-ai/claude-agent-sdk`
 * native binary is unavailable (e.g. global `.npmrc` has `omit=optional` or
 * npx fallback was used): point `CLAUDE_CODE_EXECUTABLE` at a `claude` binary
 * already installed on PATH so the session can still start.
 */
export function fixClaudeAcpExecutable(
  agent: AgentLaunch,
  env: Record<string, string>,
  opts: { platform?: NodeJS.Platform; pathDelimiter?: string } = {},
): void {
  if (env.CLAUDE_CODE_EXECUTABLE || process.env.CLAUDE_CODE_EXECUTABLE) return;
  if (!isClaudeBridgeLaunch(agent)) return;
  const platform = opts.platform ?? process.platform;
  const pathKey = Object.keys(env).find((k) => k.toLowerCase() === "path") ??
    Object.keys(process.env).find((k) => k.toLowerCase() === "path") ?? "PATH";
  const sep = opts.pathDelimiter ?? delimiter;
  const dirs = (env[pathKey] ?? process.env[pathKey] ?? "")
    .split(sep)
    .map((dir) => dir.trim().replace(/^"(.*)"$/, "$1"))
    .filter(Boolean);
  const candidates = platform === "win32" ? ["claude.exe", "claude.cmd", "claude.bat"] : ["claude"];
  for (const dir of dirs) {
    if (!isAbsolute(dir) && !/^[a-zA-Z]:[\\/]/.test(dir) && !dir.startsWith("\\\\")) continue;
    for (const name of candidates) {
      const candidate = join(dir, name);
      try {
        if (!statSync(candidate).isFile()) continue;
      } catch {
        continue;
      }
      env.CLAUDE_CODE_EXECUTABLE = candidate;
      log("info", `claude-code: falling back to CLAUDE_CODE_EXECUTABLE=${candidate}`);
      return;
    }
  }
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
  agent: AgentLaunch, cwd: string, scope = "", checkCurrent = () => {}, opts: { forceUpdateCheck?: boolean } = {},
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
  const managed = await resolveManagedBridgeLaunch(agent, cleanEnv, { forceUpdateCheck: opts.forceUpdateCheck });
  checkCurrent();
  const resolved = managed ?? resolveLaunch(agent, cleanEnv);
  if (!managed || !managed.healthy) {
    fixClaudeAcpExecutable(agent, cleanEnv);
  }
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
    const entry: AdapterEntry = {
      key,
      agentId: agent.id,
      cwd,
      command: resolved.command,
      startedAt: Date.now(),
      adapter,
      caps,
      users: 1,
      stderrTail,
      baseKey,
    };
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

function runAgentTurnLocked<T>(agentKey: string, fn: () => Promise<T>, noCap = false): Promise<T> {
  const wait = (agentTurnTails.get(agentKey) ?? Promise.resolve()).then(
    () => undefined,
    () => undefined,
  );
  let release!: () => void;
  const myTurn = new Promise<void>((resolve) => (release = resolve));
  agentTurnTails.set(agentKey, wait.then(() => myTurn));
  return wait.then(async () => {
    // Hard cap so a wedged human turn cannot block the queue forever; the dangling
    // prompt's late completion is ignored via live.promptSeq. External Agent tasks
    // have no task-level timeout (RFC 0003) and bypass the 30-minute lock cap.
    const cap = noCap ? null : setTimeout(release, AGENT_TURN_CAP_MS);
    cap?.unref?.();
    try {
      return await fn();
    } finally {
      if (cap) clearTimeout(cap);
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
              text: live.externalTask
                ? "该外部任务 Agent 已 10 分钟没有任何输出，可能已卡住；外部任务不会自动超时中断，可在需要时手动取消"
                : "该 Agent 已 10 分钟没有任何输出，可能已卡住；若仍无输出将在 20 分钟后自动中断本次回合",
            },
          ],
        });
        // External Agent tasks keep the 10-minute silence notice for visibility,
        // but disable the 30-minute automatic force-cancel watchdog (RFC 0003).
        if (!live.externalTask) {
          armWatchdog(live, 2);
        }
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
      notify("closed", { key: live.key, ...(failure ? { error: failure } : {}) });
    }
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
    const entry = await adapterFor(agent, cwd, "", () => {}, { forceUpdateCheck: refresh });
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
        if (existing.cancelTimer) {
          clearTimeout(existing.cancelTimer);
          existing.cancelTimer = null;
        }
        existing.turnActive = false;
        existing.promptSeq += 1;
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
        externalTask: params?.externalTask === true,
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
    }, live.externalTask)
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

  async sessionTrajectory(params) {
    const sessionId = typeof params?.sessionId === "string" ? params.sessionId : "";
    if (!sessionId || sessionId.length > 128) return "";
    const explicitDb =
      typeof params?.dbPath === "string" && params.dbPath.trim() ? expandTilde(params.dbPath.trim()) : "";
    const dataHome = process.env.XDG_DATA_HOME?.trim();
    const base = dataHome ? expandTilde(dataHome) : join(homedir(), ".local", "share");
    const dbPath = explicitDb || join(base, "opencode", "opencode.db");
    if (!existsSync(dbPath)) return "";
    try {
      const { DatabaseSync } = await import("node:sqlite");
      const db = new DatabaseSync(dbPath);
      try {
        const session = db.prepare("SELECT * FROM session_v2 WHERE id = ?").get(sessionId) as
          | Record<string, unknown>
          | undefined;
        if (!session) return "";
        const messageRows = db
          .prepare(
            "SELECT * FROM session_message WHERE session_id = ? ORDER BY seq ASC, time_created ASC, id ASC",
          )
          .all(sessionId) as Record<string, unknown>[];
        const partRows = db
          .prepare(
            "SELECT * FROM session_part WHERE session_id = ? ORDER BY message_id ASC, ordinal ASC, time_created ASC",
          )
          .all(sessionId) as Record<string, unknown>[];
        const partsByMessage = new Map<string, Record<string, unknown>[]>();
        for (const row of partRows) {
          const messageId = String(row.message_id ?? "");
          if (!messageId) continue;
          const list = partsByMessage.get(messageId);
          if (list) list.push(row);
          else partsByMessage.set(messageId, [row]);
        }
        const maxBytes = 8 * 1024 * 1024;
        let budget = maxBytes;
        const selected: { message: Record<string, unknown>; parts: Record<string, unknown>[] }[] = [];
        for (let i = messageRows.length - 1; i >= 0; i--) {
          const message = messageRows[i]!;
          const messageId = String(message.id ?? "");
          const allParts = partsByMessage.get(messageId) ?? [];
          let size = JSON.stringify(message).length + 128;
          const parts: Record<string, unknown>[] = [];
          for (const part of allParts) {
            const partSize = JSON.stringify(part).length + 16;
            if (size + partSize > budget && selected.length > 0) continue;
            parts.push(part);
            size += partSize;
          }
          if (size > budget && selected.length > 0) break;
          selected.push({ message, parts });
          budget -= size;
          if (budget <= 0) break;
        }
        selected.reverse();
        return JSON.stringify({ session, messages: selected });
      } finally {
        db.close();
      }
    } catch {
      return "";
    }
  },

  async close(params) {
    const key = String(params?.key ?? "");
    invalidateOpen(key);
    const live = lives.get(key);
    if (!live) {
      releaseSpaceBridgeToken(key);
      return { ok: true };
    }
    const forced = Boolean(live.cancelTimer || live.turnActive);
    if (live.cancelTimer) {
      clearTimeout(live.cancelTimer);
      live.cancelTimer = null;
    }
    live.turnActive = false;
    live.promptSeq += 1;
    lives.delete(key);
    releaseSpaceBridgeToken(key);
    disarmWatchdog(live);
    if (forced) {
      bumpGenerationBase(live.agentEntry.baseKey);
    }
    if (live.forked) {
      await teardownBtwSession(live.agentEntry, live.session.id, forced ? 1_000 : undefined);
    }
    await live.session.dispose().catch(() => {});
    await release(live.agentEntry, forced);
    return { ok: true };
  },

  async runtime_status() {
    const sessionsByAdapter = new Map<string, string[]>();
    for (const [sessionKey, live] of lives) {
      const list = sessionsByAdapter.get(live.agentKey);
      if (list) list.push(sessionKey);
      else sessionsByAdapter.set(live.agentKey, [sessionKey]);
    }
    const adapterList = [...adapters.values()].map((entry) => {
      const pid = entry.adapter.pid ?? entry.adapter.rawConnection?.pid ?? 0;
      const sessionKeys = sessionsByAdapter.get(entry.key) ?? [];
      sessionKeys.sort();
      return {
        key: entry.key,
        agentId: entry.agentId,
        cwd: entry.cwd,
        command: entry.command,
        pid,
        startedAt: entry.startedAt,
        users: entry.users,
        idle: entry.users <= 0 && sessionKeys.length === 0,
        sessionKeys,
      };
    });
    adapterList.sort((a, b) => a.startedAt - b.startedAt);
    return {
      pid: process.pid,
      startedAt: sidecarStartedAt,
      adapters: adapterList,
    };
  },

  async reclaim_adapter(params) {
    const key = String(params?.key ?? "");
    if (!key) throw new AdapterError("unknown", "reclaim_adapter 需要 key");
    const entry = adapters.get(key);
    if (!entry) return { ok: true, reclaimed: false };
    if (entry.users > 0) {
      throw new AdapterError("busy", "该 Agent 进程仍有活跃会话，无法回收");
    }
    adapters.delete(key);
    agentTurnTails.delete(key);
    await entry.adapter.dispose().catch(() => {});
    return { ok: true, reclaimed: true };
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
  if (lives.get(live.key) !== live) return;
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

export function errorMessageWithDetails(error: unknown): string {
  let message = "";
  if (error instanceof Error) {
    message = error.message;
  } else if (
    error &&
    typeof error === "object" &&
    "message" in error &&
    typeof (error as { message?: unknown }).message === "string"
  ) {
    message = (error as { message: string }).message;
  } else {
    message = String(error);
  }
  // ACP agents answer thrown handlers with a generic JSON-RPC "Internal error";
  // the useful text is in error.data.details. Surface it instead of losing it.
  let detail = "";
  if (error && typeof error === "object" && "data" in error) {
    const data = (error as { data?: unknown }).data;
    if (data && typeof data === "object" && "details" in data && typeof (data as { details?: unknown }).details === "string") {
      detail = (data as { details: string }).details.trim();
    } else if (typeof data === "string" && data.trim()) {
      detail = data.trim();
    }
  }
  const text = detail && detail !== message ? `${message}: ${detail}` : message;
  return text.length > MAX_ERROR_TEXT ? `${text.slice(0, MAX_ERROR_TEXT)}…` : text;
}

export function errorFrame(id: number, error: unknown) {
  if (error instanceof AdapterError) {
    const bounded = error.message.length > MAX_ERROR_TEXT ? `${error.message.slice(0, MAX_ERROR_TEXT)}…` : error.message;
    return { id, error: { message: bounded, code: error.code } };
  }
  return { id, error: { message: errorMessageWithDetails(error), code: errorCode(error) } };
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

const spaceBoardGetToolDef = {
  name: spaceBoardGetTool,
  description:
    "读取当前协作会话的一等统筹文档 BOARD.md（目标、任务分工与进度、待审批事项、问题与待复核、验收收尾清单）及统计摘要。",
  inputSchema: {
    type: "object",
    properties: {},
    additionalProperties: false,
  },
};

const spaceBoardUpdateToolDef = {
  name: spaceBoardUpdateTool,
  description:
    "原子更新当前协作会话的一等统筹文档 BOARD.md。用于维护目标与范围、增改任务状态（todo/in_progress/blocked/review/done）、挂出或更新待人类审批事项（仅允许 pending；批准/驳回由人类在任务板操作）、登记执行问题与待复核项（open/needs_verify/verified）、新增或补充验收清单与验证证据（最终勾选验收由人类操作）。传入已有 id 即局部更新该项，省略 id 自动递增编号（T1/D1/V1/A1），remove=true 删除该项。",
  inputSchema: {
    type: "object",
    properties: {
      goal: { type: "string", description: "更新本会话的目标与范围说明（Markdown）" },
      tasks: {
        type: "array",
        description: "新增、更新或删除任务项（T1…）",
        items: {
          type: "object",
          properties: {
            id: { type: "string", description: "已有任务编号（如 T1）；新建时可省略自动编号" },
            title: { type: "string", description: "任务标题" },
            owner: { type: "string", description: "负责人（成员名称；省略时默认为当前调用者）" },
            status: { type: "string", enum: ["todo", "in_progress", "blocked", "review", "done"] },
            note: { type: "string", description: "简短进展摘要或交付物链接" },
            detail: { type: "string", description: "补充详情（支持多行 Markdown）" },
            remove: { type: "boolean" },
          },
          additionalProperties: false,
        },
      },
      decisions: {
        type: "array",
        description: "新增或更新待人类审批/拍板事项（D1…）；Bot 仅可提交或更新 pending 项，禁止代人类批准/驳回",
        items: {
          type: "object",
          properties: {
            id: { type: "string", description: "已有决策编号（如 D1）；新建时可省略自动编号" },
            title: { type: "string", description: "待审批/拍板事项标题" },
            status: { type: "string", enum: ["pending"] },
            summary: { type: "string", description: "一句话推荐方案或核心选项摘要" },
            detail: { type: "string", description: "背景、各选项做法与利弊对比、推荐理由（多行 Markdown）" },
            remove: { type: "boolean" },
          },
          additionalProperties: false,
        },
      },
      issues: {
        type: "array",
        description: "新增、更新或删除执行中遇到的问题/风险/待复核点（V1…）",
        items: {
          type: "object",
          properties: {
            id: { type: "string", description: "已有问题编号（如 V1）；新建时可省略自动编号" },
            title: { type: "string", description: "问题或待复核点标题" },
            owner: { type: "string", description: "提出者或处理人" },
            status: { type: "string", enum: ["open", "needs_verify", "verified"] },
            detail: { type: "string", description: "复现路径、风险影响或待核验依据" },
            verification: { type: "string", description: "复核结果或解决说明" },
            remove: { type: "boolean" },
          },
          additionalProperties: false,
        },
      },
      acceptance: {
        type: "array",
        description: "新增或补充验收与收尾清单项（A1…）；最终勾选签收（checked=true）仅限人类操作",
        items: {
          type: "object",
          properties: {
            id: { type: "string", description: "已有验收项编号（如 A1）；新建时可省略自动编号" },
            title: { type: "string", description: "验收项描述" },
            checked: { type: "boolean", description: "必须为 false（勾选签收由人类完成）" },
            note: { type: "string", description: "交付物路径、测试命令或验收证据" },
            detail: { type: "string", description: "补充验收细节" },
            remove: { type: "boolean" },
          },
          additionalProperties: false,
        },
      },
    },
    additionalProperties: false,
  },
};

const spaceToolDefs = [
  spaceWakeToolDef,
  spaceClaimToolDef,
  spaceReleaseToolDef,
  spaceClaimsToolDef,
  spaceBoardGetToolDef,
  spaceBoardUpdateToolDef,
];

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
    } else if (
      toolName === spaceClaimTool ||
      toolName === spaceReleaseTool ||
      toolName === spaceClaimsTool ||
      toolName === spaceBoardGetTool ||
      toolName === spaceBoardUpdateTool
    ) {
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
