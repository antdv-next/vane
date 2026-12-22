/**
 * Property-based tests for TypeScript frontend & sidecar bugfixes + formal invariants.
 * Run with: XCHAT_SIDECAR_TEST_IMPORT=1 node --experimental-strip-types scripts/property-tests.mjs
 */
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, win32 } from "node:path";
import {
  apply,
  applySpace,
  emptySpaceTranscript,
  emptyTranscript,
  splitSkillPrefix,
  stripSpaceDispatchBlocks,
  stripStreamingSpaceDispatch,
} from "../web/src/transcript.ts";
import { creditOf, disambiguateLabels, flattenModels, isFreeCredit } from "../web/src/modelOptions.ts";
import { parseInjectedPrompt, stripInjectedContext } from "../web/src/promptContext.ts";
import { FORK_DIVIDER_TOP, forkDividerAnchor } from "../web/src/forkDivider.ts";

process.env.XCHAT_SIDECAR_TEST_IMPORT = "1";
const sidecar = await import("../sidecar/src/main.ts");

// Deterministic PRNG (Mulberry32)
function makeRng(seed) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
const pick = (rng, arr) => arr[Math.floor(rng() * arr.length)];

let passedProperties = 0;
async function property(name, fn) {
  await fn();
  passedProperties++;
  console.log(`PASS  ${name}`);
}

await property("Cwd normalization preserves drive-relative semantics", () => {
  for (const input of ["", "   ", ".", "my-project", "missing/../my-project", "  my-project  ", process.cwd()]) {
    assert.equal(sidecar.normalizeCwd(input), resolve(input.trim()));
  }
  const base = String.raw`D:\work`;
  const resolveWindows = (...parts) => win32.resolve(base, ...parts);
  for (const [input, expected] of [
    ["", base],
    ["   ", base],
    ["D:", base],
    ["D:.", base],
    ["D:my-project", String.raw`D:\work\my-project`],
    [String.raw`D:..\my-project`, String.raw`D:\my-project`],
    ["my-project", String.raw`D:\work\my-project`],
    [String.raw`\my-project`, String.raw`D:\my-project`],
    ["/my-project", String.raw`D:\my-project`],
    ["D:/my-project", String.raw`D:\my-project`],
    ["D:/", "D:\\"],
    ["  D:my-project  ", String.raw`D:\work\my-project`],
    [String.raw`\\server\share\my-project`, String.raw`\\server\share\my-project`],
    [String.raw`\\?\D:\my-project`, String.raw`\\?\D:\my-project`],
  ]) {
    assert.equal(sidecar.normalizeCwd(input, resolveWindows), expected, JSON.stringify(input));
  }
});

// ---------------------------------------------------------------------------
// 1. Bugfix 507447e & de4915b: splitSkillPrefix
// ---------------------------------------------------------------------------
await property("Bugfix 507447e/de4915b: splitSkillPrefix properties (500 cases)", () => {
  const rng = makeRng(507447);
  const ws = ["", " ", "  ", "\t", "\n  "];
  const skills = ["plan", "review-code", "v2.0", "my_skill_1", "a.b-c"];
  const bodies = ["", "fix the bug", "hello world\nline2", "/nested/path stay", "中文提示词"];

  for (let i = 0; i < 500; i++) {
    const lead = pick(rng, ws);
    const skill = pick(rng, skills);
    const body = pick(rng, bodies);
    const sep = body ? pick(rng, [" ", "  ", "\t", "\n"]) : "";
    const prompt = `${lead}/${skill}${sep}${body}`;
    const res = splitSkillPrefix(prompt);
    assert.equal(res.skill, skill, `failed to extract skill from ${JSON.stringify(prompt)}`);
    assert.equal(res.rest, body.replace(/^\s+/, ""), `unexpected rest for ${JSON.stringify(prompt)}`);

    // Non-skill paths with embedded slash immediately after name MUST NOT split!
    const pathPrompt = `${lead}/${skill}/subpath ${body}`;
    const pathRes = splitSkillPrefix(pathPrompt);
    assert.equal(pathRes.skill, "", `path ${JSON.stringify(pathPrompt)} falsely split as skill`);
    assert.equal(pathRes.rest, pathPrompt);

    // Plain text without leading '/' MUST NOT split!
    const plain = `${lead}hello /${skill} ${body}`;
    const plainRes = splitSkillPrefix(plain);
    assert.equal(plainRes.skill, "");
    assert.equal(plainRes.rest, plain);
  }
});

// ---------------------------------------------------------------------------
// 2. Bugfix 9df9e28 + Invariant I10: creditOf & globally injective disambiguateLabels
// ---------------------------------------------------------------------------
await property("Bugfix 9df9e28 + Invariant I10: creditOf & disambiguateLabels injectivity (500 cases)", () => {
  // Explicit counterexample regression for Invariant I10:
  const ce = disambiguateLabels([
    { value: "m", label: "M" },
    { value: "m-pro", label: "M" },
    { value: "other", label: "M-pro" },
  ]);
  assert.equal(new Set(ce.map((x) => x.label)).size, 3, `Invariant I10 collision: ${JSON.stringify(ce)}`);

  const rng = makeRng(9928);
  const nums = ["0", "0.29", "1", "1.5", "2.75", "10"];
  const xChars = ["x", "X", "×"];
  for (let i = 0; i < 500; i++) {
    const n = pick(rng, nums);
    const x = pick(rng, xChars);
    // Bare prefixed, prefixed+credits, suffixed all normalize to `x<num>`.
    assert.equal(creditOf(`${x}${n}`), `x${n}`);
    assert.equal(creditOf(`Gateway ${x}${n} credits`), `x${n}`);
    assert.equal(creditOf(`Fast ${n}${x} tier`), `x${n}`);
    assert.equal(isFreeCredit(`x${n}`), Number(n) === 0);

    // Build random model list with distinct `value`s and overlapping/adversarial labels.
    const count = 2 + Math.floor(rng() * 10);
    const baseLabels = ["DeepSeek", "DeepSeek-sg", "DeepSeek (sg)", "Claude", "GPT"];
    const prefixes = ["ds", "ds-sg", "ds-us", "cl", "gpt"];
    const models = [];
    for (let k = 0; k < count; k++) {
      models.push({
        value: `${pick(rng, prefixes)}-${k}`,
        label: pick(rng, baseLabels),
      });
    }
    const out = disambiguateLabels(models);
    assert.equal(out.length, models.length);
    // Invariant I10: distinct input values ALWAYS yield 100% distinct output labels!
    const labelSet = new Set(out.map((m) => m.label));
    assert.equal(labelSet.size, models.length, `duplicate labels in ${JSON.stringify(out)}`);
    // Values are preserved in exact order.
    assert.deepEqual(
      out.map((m) => m.value),
      models.map((m) => m.value),
    );
  }

  // Grouped flattenModels sanity check
  const grouped = flattenModels({
    id: "model",
    name: "Model",
    options: [
      {
        group: "g1",
        name: "CN",
        options: [
          { value: "m-cn", name: "Flash", description: "x0.29 credits" },
          { value: "m-sg", name: "Flash", description: "x0.29" },
        ],
      },
    ],
  });
  assert.equal(new Set(grouped.map((g) => g.label)).size, 2);
});

// ---------------------------------------------------------------------------
// 3. Bugfix 784002b: Windows pi-acp native pi.exe resolution
// ---------------------------------------------------------------------------
await property("Bugfix 784002b: fixPiAcpCommand PATH resolution & safety properties", () => {
  const root = mkdtempSync(join(tmpdir(), "xchat-pi-prop-"));
  try {
    const dirBoth = join(root, "both");
    const dirCmdOnly = join(root, "cmdonly");
    const dirExeOnly = join(root, "exeonly");
    mkdirSync(dirBoth);
    mkdirSync(dirCmdOnly);
    mkdirSync(dirExeOnly);
    writeFileSync(join(dirBoth, "pi.exe"), "exe");
    writeFileSync(join(dirBoth, "pi.cmd"), "cmd");
    writeFileSync(join(dirCmdOnly, "pi.cmd"), "cmd");
    writeFileSync(join(dirExeOnly, "pi.exe"), "exe");

    const launchVariants = [
      { id: "pi", command: "npx", args: ["-y", "pi-acp"] },
      { id: "custom", command: "npx.cmd", args: ["-y", "pi-acp@0.0.5"] },
      { id: "custom2", command: "NPX.EXE", args: ["pi-acp@latest"] },
    ];

    for (const agent of launchVariants) {
      // 1. Non-win32 never modifies env.
      const envMac = { PATH: dirExeOnly };
      sidecar.fixPiAcpCommand(agent, envMac, { platform: "darwin", pathDelimiter: ":" });
      assert.equal(envMac.PI_ACP_PI_COMMAND, undefined);

      // 2. Existing PI_ACP_PI_COMMAND is never overwritten.
      const envPreset = { PATH: dirExeOnly, PI_ACP_PI_COMMAND: "/custom/pi" };
      sidecar.fixPiAcpCommand(agent, envPreset, { platform: "win32", pathDelimiter: ";" });
      assert.equal(envPreset.PI_ACP_PI_COMMAND, "/custom/pi");

      // 3. Relative PATH entries are skipped even if they look like dirs; absolute exe wins.
      const envRel = { PATH: `relative\\dir;.;"${dirBoth}"` };
      sidecar.fixPiAcpCommand(agent, envRel, { platform: "win32", pathDelimiter: ";" });
      assert.equal(envRel.PI_ACP_PI_COMMAND, join(dirBoth, "pi.exe"));

      // 4. When earlier PATH dir has pi.cmd only, do NOT override with later pi.exe (PATH order decides!).
      const envCmdFirst = { PATH: `${dirCmdOnly};${dirExeOnly}` };
      sidecar.fixPiAcpCommand(agent, envCmdFirst, { platform: "win32", pathDelimiter: ";" });
      assert.equal(envCmdFirst.PI_ACP_PI_COMMAND, undefined);
    }

    // 5. Non-pi-acp launch specs are never modified.
    const envOther = { PATH: dirExeOnly };
    sidecar.fixPiAcpCommand(
      { id: "claude-code", command: "npx", args: ["-y", "claude-agent-acp"] },
      envOther,
      { platform: "win32", pathDelimiter: ";" },
    );
    assert.equal(envOther.PI_ACP_PI_COMMAND, undefined);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

// ---------------------------------------------------------------------------
// 3b. Empty turn diagnostics: a silent end_turn must say why it looks empty
// ---------------------------------------------------------------------------
await property("Empty turn notice names the agent, keeps the stderr tail bounded", () => {
  const named = sidecar.emptyTurnNotice("pi");
  assert.ok(named.startsWith("Pi 本次回合没有返回任何内容"), named);
  assert.ok(named.includes("end_turn"), named);
  assert.ok(named.includes("上一回合仍在后台执行"), named);
  assert.ok(!named.includes("undefined"), named);

  // Unknown / custom agents fall back to their id and never print "undefined".
  assert.ok(sidecar.emptyTurnNotice("my-agent").startsWith("my-agent "), sidecar.emptyTurnNotice("my-agent"));
  assert.ok(!sidecar.emptyTurnNotice("").includes("undefined"));

  // Only the last two stderr lines are kept, and the tail stays bounded.
  const tailed = sidecar.emptyTurnNotice("codebuddy", ["one", "two", "three"]);
  assert.ok(tailed.includes("two | three"), tailed);
  assert.equal(tailed.includes("one |"), false, tailed);
  const huge = sidecar.emptyTurnNotice("codebuddy", ["x".repeat(2000)]);
  assert.ok(huge.length < 2000 + 300, `unbounded notice: ${huge.length}`);
  assert.ok(huge.includes("…"), huge.slice(-20));

  // Without a tail it points at the real repro instead of inventing details.
  assert.ok(sidecar.emptyTurnNotice("codebuddy", []).includes("可在终端直接运行"));

  // An error the agent itself reported is shown verbatim instead of guessed.
  assert.equal(
    sidecar.failedTurnNotice("pi", "Connection error.: bad port"),
    "Pi 本次回合失败了（end_turn）：Connection error.: bad port",
  );
});

// ---------------------------------------------------------------------------
await property("Follow-up prompts wait out the agent's post-cancel teardown", () => {
  const settle = sidecar.CANCEL_SETTLE_MS;
  assert.ok(settle >= 500, `settle window too short: ${settle}`);
  // No cancel yet, or an old one: the prompt goes out immediately.
  assert.equal(sidecar.cancelSettleMs(0, 1_000_000), 0);
  assert.equal(sidecar.cancelSettleMs(1000, 1000 + settle), 0);
  assert.equal(sidecar.cancelSettleMs(1000, 1000 + settle + 50_000), 0);
  // Inside the window the remainder is waited, and the wait shrinks over time.
  assert.equal(sidecar.cancelSettleMs(1000, 1000), settle);
  assert.equal(sidecar.cancelSettleMs(1000, 1000 + settle / 2), settle / 2);
  for (let elapsed = 0; elapsed < settle; elapsed += 37) {
    const wait = sidecar.cancelSettleMs(1000, 1000 + elapsed);
    assert.equal(wait, settle - elapsed);
    assert.ok(wait > 0 && wait <= settle, `wait out of range: ${wait}`);
  }
});

// ---------------------------------------------------------------------------
// 3c. pi swallows post-preflight failures: recover them from pi's session file
// ---------------------------------------------------------------------------
await property("pi turn errors are recovered from pi's own session file", () => {
  assert.equal(sidecar.piSessionDirName("/Users/carl/proj"), "--Users-carl-proj--");
  // Mirrors pi: the drive colon and the following separator each become a dash.
  assert.equal(sidecar.piSessionDirName(String.raw`C:\Users\carl\proj`), "--C--Users-carl-proj--");

  const root = mkdtempSync(join(tmpdir(), "xchat-pi-err-"));
  try {
    const agentDir = join(root, "agent");
    const cwd = join(root, "proj");
    const sessionDir = join(agentDir, "sessions", sidecar.piSessionDirName(cwd));
    mkdirSync(sessionDir, { recursive: true });
    const env = { PI_CODING_AGENT_DIR: agentDir };
    const file = join(sessionDir, "s1.jsonl");
    const now = Date.now();
    const entry = (at, message) => JSON.stringify({ type: "message", timestamp: new Date(at).toISOString(), message });
    const header = JSON.stringify({ type: "session", id: "s1", cwd });

    writeFileSync(file, [
      header,
      entry(now - 600_000, { role: "assistant", stopReason: "error", errorMessage: "old failure" }),
      entry(now - 1_000, { role: "assistant", stopReason: "error", errorMessage: "Connection error.: bad port" }),
    ].join("\n") + "\n");
    assert.equal(sidecar.lastPiTurnError(cwd, now - 60_000, env), "Connection error.: bad port");

    // A turn whose newest assistant message carries no error reports nothing.
    writeFileSync(file, [
      header,
      entry(now - 1_000, { role: "assistant", stopReason: "error", errorMessage: "old failure" }),
      entry(now - 200, { role: "assistant", stopReason: "end_turn" }),
    ].join("\n") + "\n");
    assert.equal(sidecar.lastPiTurnError(cwd, now - 60_000, env), null);

    // An old error must not be reported against a newer turn.
    writeFileSync(file, [
      header,
      entry(now - 600_000, { role: "assistant", stopReason: "error", errorMessage: "old failure" }),
    ].join("\n") + "\n");
    assert.equal(sidecar.lastPiTurnError(cwd, now, env), null);

    // Missing directory / unknown cwd stay silent instead of throwing.
    assert.equal(sidecar.lastPiTurnError(join(root, "elsewhere"), now, env), null);
    assert.equal(sidecar.lastPiTurnError(cwd, now, { PI_CODING_AGENT_DIR: join(root, "missing") }), null);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

// ---------------------------------------------------------------------------
// 3d. Injected prompt wrappers: every layer must be peeled off for display
// ---------------------------------------------------------------------------
await property("Injected prompt context unwraps every nested layer", () => {
  const prompt = "帮我继续改这个页面";
  const wrap = (tag, body) => `<${tag}-context>\n${body}\n</${tag}-context>`;
  const botBody = "Bot: 助手 (bot-1)\n## 身份与守则 (SOUL.md)\n…";
  const forkBody = "以下是分叉前的历史…";
  const handoffBody = "以下是与其他 Agent 的历史记录…";

  // Plain text is never touched.
  assert.deepEqual(parseInjectedPrompt(prompt), { kind: null, context: "", task: prompt });

  for (const [tag, body] of [["bot", botBody], ["handoff", handoffBody], ["fork", forkBody]]) {
    const parsed = parseInjectedPrompt(`${wrap(tag, body)}\n\n${prompt}`);
    assert.equal(parsed.kind, tag);
    assert.equal(parsed.task, prompt);
    assert.ok(parsed.context.includes(body.trim()), parsed.context);
  }

  // Regression: a forked Bot chat nests <bot-context> inside <fork-context>.
  // The bubble must show only the user's text, never the SOUL/MEMORY block.
  const forkedBot = parseInjectedPrompt(`${wrap("fork", forkBody)}\n\n${wrap("bot", botBody)}\n\n${prompt}`);
  assert.equal(forkedBot.kind, "fork");
  assert.equal(forkedBot.task, prompt);
  assert.ok(!forkedBot.task.includes("SOUL.md"), forkedBot.task);
  assert.ok(forkedBot.context.includes(forkBody) && forkedBot.context.includes("SOUL.md"), forkedBot.context);

  // Deepest reachable stack: fork > handoff > bot.
  const deep = parseInjectedPrompt(`${wrap("fork", forkBody)}\n\n${wrap("handoff", handoffBody)}\n\n${wrap("bot", botBody)}\n\n${prompt}`);
  assert.equal(deep.kind, "fork");
  assert.equal(deep.task, prompt);
  assert.ok(!deep.task.includes("-context>"), deep.task);

  // Unterminated wrapper is left alone instead of eating the user's message.
  const broken = `<fork-context>\n没写完\n\n${prompt}`;
  assert.deepEqual(parseInjectedPrompt(broken), { kind: null, context: "", task: broken });

  // Every label site (diff card headers, the message rail) goes through
  // stripInjectedContext, so a forked first turn must never leak its context.
  assert.equal(stripInjectedContext(`${wrap("fork", forkBody)}\n\n${wrap("bot", botBody)}\n\n${prompt}`), prompt);
  assert.equal(stripInjectedContext(prompt), prompt);
  assert.equal(stripInjectedContext(wrap("fork", forkBody)), "");

  // Property: for every nesting order, the task is exactly the user's prompt
  // and no wrapper markup survives into it.
  const tags = ["fork", "handoff", "bot"];
  const rng = makeRng(0x1a3c7);
  for (let i = 0; i < 200; i++) {
    const depth = 1 + Math.floor(rng() * 3);
    let text = prompt;
    for (let d = 0; d < depth; d++) text = `${wrap(tags[Math.floor(rng() * tags.length)], "ctx")}\n\n${text}`;
    const parsed = parseInjectedPrompt(text);
    assert.equal(parsed.task, prompt, JSON.stringify(text));
    assert.equal(parsed.context.split("---").length, depth, JSON.stringify(text));
  }
});

// ---------------------------------------------------------------------------
// 3e. Fork divider must survive the render window paging its turn out of view
// ---------------------------------------------------------------------------
await property("Fork divider stays visible when its turn is paged out", () => {
  const ids = ["u1", "u2", "u3", "u4"];
  assert.equal(forkDividerAnchor([], 0, ""), null);
  assert.equal(forkDividerAnchor([], 0, "u1"), null);
  assert.equal(forkDividerAnchor(ids, 0, "missing"), null);
  assert.equal(forkDividerAnchor(ids, 0, "u2"), "u2");
  // Boundary paged out -> pinned to the top of the visible window.
  assert.equal(forkDividerAnchor(ids, 2, "u2"), FORK_DIVIDER_TOP);
  // Boundary still visible -> stays after that turn.
  assert.equal(forkDividerAnchor(ids, 2, "u3"), "u3");
  assert.equal(forkDividerAnchor(ids, 4, "u4"), FORK_DIVIDER_TOP);

  const rng = makeRng(0xd1b1d3);
  for (let i = 0; i < 200; i++) {
    const count = 1 + Math.floor(rng() * 8);
    const list = Array.from({ length: count }, (_, k) => `t${k}`);
    const hidden = Math.floor(rng() * (count + 1));
    const boundary = list[Math.floor(rng() * count)];
    const anchor = forkDividerAnchor(list, hidden, boundary);
    assert.ok(anchor === boundary || anchor === FORK_DIVIDER_TOP, `anchor=${anchor}`);
    if (hidden === 0) assert.equal(anchor, boundary);
  }
});

// ---------------------------------------------------------------------------
// 4. Bugfix d2baef0 & 20f80b0: Sidecar config confirmation, errorFrame bounds & catalog
// ---------------------------------------------------------------------------
await property("Bugfix d2baef0/20f80b0: sidecar config confirmation, error bounds & catalog (200 cases)", async () => {
  const rng = makeRng(0xd2baef0);

  // Catalog never contains removed demo agent.
  const presets = sidecar.catalog();
  assert.ok(presets.length >= 8);
  assert.equal(
    presets.some((p) => p.id === "demo" || p.name.toLowerCase().includes("demo")),
    false,
    "demo agent reappeared in catalog",
  );

  // Error code mapping & MAX_ERROR_TEXT bound.
  assert.equal(sidecar.errorCode({ code: -32603 }), "internal_error");
  assert.equal(sidecar.errorCode({ code: -32602 }), "-32602");
  assert.equal(sidecar.errorCode({ code: "auth_required" }), "auth_required");
  assert.equal(sidecar.errorCode(new Error("boom")), "unknown");

  for (let i = 0; i < 200; i++) {
    const msg = "E".repeat(1 + Math.floor(rng() * 1500));
    const details = "D".repeat(Math.floor(rng() * 1500));
    const err = Object.assign(new Error(msg), { code: -32603, data: { details } });
    const frame = sidecar.errorFrame(i, err);
    assert.equal(frame.id, i);
    assert.equal(frame.error.code, "internal_error");
    assert.ok(
      frame.error.message.length <= sidecar.MAX_ERROR_TEXT + 1,
      `error message exceeded bound: ${frame.error.message.length}`,
    );
  }

  // appliedConfigOptions: no-op (value === before) MUST return undefined even if lastConfigOptions matches!
  const noOp = await sidecar.appliedConfigOptions(
    { lastConfigOptions: [{ id: "model", currentValue: "gpt-5" }] },
    "model",
    "gpt-5",
    "gpt-5",
    10,
  );
  assert.equal(noOp, undefined, "no-op config switch must not be credited as applied");

  // Real change already pushed to lastConfigOptions MUST be credited immediately.
  const applied = await sidecar.appliedConfigOptions(
    { lastConfigOptions: [{ id: "model", currentValue: "gpt-5" }] },
    "model",
    "gpt-5",
    "gpt-4",
    10,
  );
  assert.ok(Array.isArray(applied), "applied config switch was not credited");

  // Qoder-style stale setConfig response: old model value must trigger a retry,
  // while a response that reflects the request (or an omitted list) must not.
  const staleOptions = [
    { id: "model", category: "model", currentValue: "old-model" },
    { id: "mode", category: "mode", currentValue: "default" },
  ];
  assert.equal(sidecar.isStaleConfigResponse(staleOptions, "model", "new-model", "old-model"), true);
  assert.equal(
    sidecar.isStaleConfigResponse([{ id: "model", currentValue: "new-model" }], "model", "new-model", "old-model"),
    false,
  );
  assert.equal(sidecar.isStaleConfigResponse([], "model", "new-model", "old-model"), false);
  assert.equal(sidecar.isStaleConfigResponse(staleOptions, "model", "old-model", "old-model"), false);
});

// ---------------------------------------------------------------------------
// 5. Invariant I1: Live-vs-Reload Transcript Parity (Chat & Space, 500 streams)
// ---------------------------------------------------------------------------
// Mirror Go store.go compact() in JS to verify reduce(E) === reduce(compact*(E)).
function compactChatEvents(events) {
  const ev = [];
  for (const raw of events) {
    const e = structuredClone(raw);
    const t = e.type;
    if (["mode_update", "commands_update", "config_update", "raw", "usage"].includes(t)) continue;
    if (t === "message_delta" || t === "thought_delta") {
      const last = ev[ev.length - 1];
      if (last && last.type === t) {
        last.text += e.text;
        continue;
      }
    }
    if (t === "tool_call" || t === "tool_call_update") {
      const id = e.toolCall?.toolCallId ?? "";
      let merged = false;
      if (id) {
        for (let i = ev.length - 1; i >= 0; i--) {
          if (ev[i].type === "user_message" || ev[i].type === "turn_end") break;
          if (ev[i].type === "tool_call" && ev[i].toolCall?.toolCallId === id) {
            ev[i].toolCall = { ...ev[i].toolCall, ...e.toolCall };
            merged = true;
            break;
          }
        }
      }
      if (merged) continue;
      if (t === "tool_call_update") e.type = "tool_call";
    }
    if (t === "plan") {
      let replaced = false;
      for (let i = ev.length - 1; i >= 0; i--) {
        if (ev[i].type === "user_message" || ev[i].type === "turn_end") break;
        if (ev[i].type === "plan") {
          ev[i] = e;
          replaced = true;
          break;
        }
      }
      if (replaced) continue;
    }
    if (t === "permission_resolved") {
      for (let i = ev.length - 1; i >= 0; i--) {
        if (ev[i].type === "permission_request" && ev[i].requestId === e.requestId) {
          ev[i].resolved = { optionId: e.optionId, auto: e.auto };
          break;
        }
      }
      continue;
    }
    ev.push(e);
  }
  return ev;
}

function normalizeSegments(segs) {
  return segs.map((s) => {
    const cp = { ...s };
    delete cp.id;
    delete cp.startedAt;
    delete cp.endedAt;
    return cp;
  });
}

function normalizeTranscript(tr) {
  return tr.turns.map((turn) => ({
    user: turn.user ? turn.user.blocks : null,
    segments: normalizeSegments(turn.segments),
    end: turn.end ? { stopReason: turn.end.stopReason, error: turn.end.error } : null,
  }));
}

await property("Invariant I1: Live-vs-Reload transcript parity (chat counterexample + 300 random streams)", () => {
  // Explicit counterexample that previously diverged between live and reload:
  const counterexample = [
    { type: "user_message", id: "u1", blocks: [{ type: "text", text: "hi" }], t: 1 },
    { type: "thought_delta", text: "a", t: 2 },
    { type: "tool_call", toolCall: { toolCallId: "1", title: "ls", status: "pending" }, t: 3 },
    { type: "thought_delta", text: "b", t: 4 },
    { type: "tool_call_update", toolCall: { toolCallId: "1", status: "completed" }, t: 5 },
    { type: "thought_delta", text: "c", t: 6 },
    { type: "turn_end", stopReason: "end_turn", t: 7 },
  ];
  const liveCE = emptyTranscript();
  apply(liveCE, counterexample);
  const reloadCE = emptyTranscript();
  apply(reloadCE, compactChatEvents(counterexample));
  assert.deepEqual(
    normalizeTranscript(liveCE),
    normalizeTranscript(reloadCE),
    "Invariant I1 counterexample diverged between live and reload!",
  );

  // 300 randomized multi-turn streams
  const rng = makeRng(10101);
  for (let iter = 0; iter < 300; iter++) {
    const events = [{ type: "user_message", id: `u-${iter}-0`, blocks: [{ type: "text", text: "start" }], t: 100 }];
    let ts = 101;
    const len = 10 + Math.floor(rng() * 40);
    for (let k = 0; k < len; k++) {
      ts += 10;
      const r = Math.floor(rng() * 9);
      switch (r) {
        case 0:
          events.push({ type: "thought_delta", text: `th${k}`, t: ts });
          break;
        case 1:
          events.push({ type: "message_delta", text: `msg${k}`, t: ts });
          break;
        case 2:
          events.push({
            type: "tool_call",
            toolCall: { toolCallId: `tc-${Math.floor(rng() * 3)}`, title: "op", status: "pending" },
            t: ts,
          });
          break;
        case 3:
          events.push({
            type: "tool_call_update",
            toolCall: { toolCallId: `tc-${Math.floor(rng() * 3)}`, status: "completed" },
            t: ts,
          });
          break;
        case 4:
          events.push({ type: "plan", entries: [{ content: `p${k}`, status: "pending" }], t: ts });
          break;
        case 5:
          events.push({ type: "permission_request", requestId: `pr-${Math.floor(rng() * 2)}`, options: [], t: ts });
          break;
        case 6:
          events.push({ type: "permission_resolved", requestId: `pr-${Math.floor(rng() * 2)}`, optionId: "allow", auto: true, t: ts });
          break;
        case 7:
          events.push({ type: "usage", usage: { used: k }, t: ts });
          break;
        case 8:
          events.push({ type: "turn_end", stopReason: "end_turn", t: ts });
          events.push({ type: "user_message", id: `u-${iter}-${k}`, blocks: [{ type: "text", text: `next ${k}` }], t: ts + 5 });
          ts += 5;
          break;
      }
    }
    const live = emptyTranscript();
    apply(live, events);
    const reload = emptyTranscript();
    apply(reload, compactChatEvents(events));
    assert.deepEqual(
      normalizeTranscript(live),
      normalizeTranscript(reload),
      `Invariant I1 diverged on iter ${iter}`,
    );
  }
});

// ---------------------------------------------------------------------------
// 6. Streaming space dispatch idempotency & nested-tag counterexample check
// ---------------------------------------------------------------------------
await property("Space dispatch: nested-tag idempotency counterexample & non-nested idempotency (200 cases)", () => {
  // Formal counterexample to unconditional idempotency of stripSpaceDispatchBlocks:
  // Single-pass intentionally preserves outer prose when an unmatched <dispatch>
  // and </dispatch> happen to bracket a real inner block.
  const nestedCE = '<dispatch>```json\n<dispatch>{"to":"a","task":"t"}</dispatch>\n  普通回复</dispatch>';
  const once = stripSpaceDispatchBlocks(nestedCE);
  assert.ok(once.includes("普通回复"), "single-pass must preserve outer prose");
  assert.equal(stripSpaceDispatchBlocks(once), "", "second pass strips newly paired outer tags (counterexample confirmed)");

  // Repeated trailing streaming opens ARE idempotent after our fixed-point fix:
  const trailingOpens = "hello\n\n  <dispatch>\n```json\n  <dispatch>\n```json";
  assert.equal(stripStreamingSpaceDispatch(trailingOpens), "hello");
  assert.equal(stripStreamingSpaceDispatch(stripStreamingSpaceDispatch(trailingOpens)), "hello");

  // Non-nested dispatch inputs ARE strictly idempotent:
  const rng = makeRng(8888);
  const parts = [
    "hello\n",
    "普通回复\n",
    '<dispatch>{"to":"a","task":"t"}</dispatch>\n',
    '<dispatch>\n```json\n[{"to":"b","task":"ok"}]\n```\n</dispatch>\n',
  ];
  for (let i = 0; i < 200; i++) {
    let s = "";
    for (let k = 0; k < 1 + Math.floor(rng() * 5); k++) s += pick(rng, parts);
    if (rng() > 0.5) s += "\n  <dispatch>\n```json\n";
    const a = stripSpaceDispatchBlocks(s);
    assert.equal(stripSpaceDispatchBlocks(a), a);
    const b = stripStreamingSpaceDispatch(s);
    assert.equal(stripStreamingSpaceDispatch(b), b);
  }
});

// Space transcript counterexample check as well:
await property("Invariant I1 (Space): Live-vs-Reload parity on tool_call_update during thought", () => {
  const evs = [
    { type: "bot_run_start", runId: "r1", botId: "b1", botName: "Bot1", t: 1 },
    { type: "thought_delta", runId: "r1", botId: "b1", text: "t1", t: 2 },
    { type: "tool_call", runId: "r1", botId: "b1", toolCall: { toolCallId: "1", status: "pending" }, t: 3 },
    { type: "thought_delta", runId: "r1", botId: "b1", text: "t2", t: 4 },
    { type: "tool_call_update", runId: "r1", botId: "b1", toolCall: { toolCallId: "1", status: "completed" }, t: 5 },
    { type: "thought_delta", runId: "r1", botId: "b1", text: "t3", t: 6 },
    { type: "bot_run_end", runId: "r1", botId: "b1", stopReason: "end_turn", t: 7 },
  ];
  const compacted = [
    { type: "bot_run_start", runId: "r1", botId: "b1", botName: "Bot1", t: 1 },
    { type: "thought_delta", runId: "r1", botId: "b1", text: "t1", t: 2 },
    { type: "tool_call", runId: "r1", botId: "b1", toolCall: { toolCallId: "1", status: "completed" }, t: 3 },
    { type: "thought_delta", runId: "r1", botId: "b1", text: "t2t3", t: 4 },
    { type: "bot_run_end", runId: "r1", botId: "b1", stopReason: "end_turn", t: 7 },
  ];
  const trLive = emptySpaceTranscript();
  applySpace(trLive, evs);
  const trReload = emptySpaceTranscript();
  applySpace(trReload, compacted);
  assert.deepEqual(
    normalizeSegments(trLive.items[0].segments),
    normalizeSegments(trReload.items[0].segments),
  );
});

// ---------------------------------------------------------------------------
// 7. Windows npx ACP bridge isolation, native binary health, & error details
// ---------------------------------------------------------------------------
await property("Sidecar preserves JSON-RPC error.data.details through withStderrContext", async () => {
  // Plain JSON-RPC error object (as thrown by ACP SDK on -32603)
  const rpcErr = {
    code: -32603,
    message: "Internal error",
    data: { details: "Error: Claude native binary not found for win32-x64." },
  };
  await assert.rejects(
    () => sidecar.withStderrContext(rpcErr, ["[npx stderr] npm warn deprecated"]),
    (err) => {
      assert.equal(err.code, "internal_error");
      assert.ok(err.message.includes("Claude native binary not found for win32-x64"), err.message);
      assert.ok(err.message.includes("npm warn deprecated"), err.message);
      return true;
    },
  );
  // Error instance without stderr still preserves details and stays bounded
  const errObj = Object.assign(new Error("Internal error"), {
    code: -32603,
    data: { details: "D".repeat(2000) },
  });
  await assert.rejects(
    () => sidecar.withStderrContext(errObj, []),
    (err) => {
      assert.equal(err.code, "internal_error");
      assert.ok(err.message.includes("DDDD"), err.message);
      assert.ok(err.message.length <= sidecar.MAX_ERROR_TEXT + 1, `length=${err.message.length}`);
      return true;
    },
  );
});

await property("Managed npx ACP bridge parsing, native binary health, direct launch & Claude fallback", async () => {
  const { mkdtempSync, mkdirSync, writeFileSync, rmSync } = await import("node:fs");
  const { tmpdir } = await import("node:os");
  const { join } = await import("node:path");

  // 1. parseNpxPackageLaunch
  const claude = sidecar.parseNpxPackageLaunch({
    id: "claude-code",
    command: "npx",
    args: ["-y", "@agentclientprotocol/claude-agent-acp"],
  });
  assert.ok(claude);
  assert.equal(claude.pkgSpec, "@agentclientprotocol/claude-agent-acp");
  assert.equal(claude.pkgName, "@agentclientprotocol/claude-agent-acp");
  assert.equal(claude.pinned, false);
  assert.deepEqual(claude.extraArgs, []);

  const pinned = sidecar.parseNpxPackageLaunch({
    id: "pi",
    command: "npx.cmd",
    args: ["-y", "pi-acp@0.0.5", "--debug"],
  });
  assert.ok(pinned);
  assert.equal(pinned.pkgName, "pi-acp");
  assert.equal(pinned.pinned, true);
  assert.deepEqual(pinned.extraArgs, ["--debug"]);

  // Complex npx flags fall back to raw npx (return null).
  assert.equal(
    sidecar.parseNpxPackageLaunch({ id: "x", command: "npx", args: ["-p", "foo", "bar"] }),
    null,
  );
  assert.equal(
    sidecar.parseNpxPackageLaunch({ id: "x", command: "claude", args: ["acp"] }),
    null,
  );

  // 2. Native binary health detection & direct node launch from managed cache
  const root = mkdtempSync(join(tmpdir(), "xchat-managed-bridge-"));
  try {
    const pkgRoot = join(root, claude.slug);
    const verDir = join(pkgRoot, "v-1000-test");
    const binRel = join("node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js");
    mkdirSync(join(verDir, "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist"), { recursive: true });
    writeFileSync(join(verDir, binRel), "#!/usr/bin/env node\nconsole.log('ok');\n");
    mkdirSync(join(verDir, "node_modules", "@anthropic-ai", "claude-agent-sdk"), { recursive: true });
    writeFileSync(
      join(verDir, "node_modules", "@anthropic-ai", "claude-agent-sdk", "package.json"),
      JSON.stringify({
        name: "@anthropic-ai/claude-agent-sdk",
        version: "0.3.353",
        optionalDependencies: {
          "@anthropic-ai/claude-agent-sdk-win32-x64": "0.3.353",
          "@anthropic-ai/claude-agent-sdk-darwin-arm64": "0.3.353",
        },
      }),
    );

    // Missing win32-x64 native binary must be detected as unhealthy!
    const brokenWin = sidecar.checkManagedBridgeHealth(verDir, claude.pkgName, binRel, {
      platform: "win32",
      arch: "x64",
    });
    assert.equal(brokenWin.ok, false);
    assert.ok(brokenWin.reason?.includes("claude.exe"), brokenWin.reason);

    // Restoring claude.exe makes it healthy.
    mkdirSync(join(verDir, "node_modules", "@anthropic-ai", "claude-agent-sdk-win32-x64"), { recursive: true });
    writeFileSync(join(verDir, "node_modules", "@anthropic-ai", "claude-agent-sdk-win32-x64", "claude.exe"), "MZ");
    const okWin = sidecar.checkManagedBridgeHealth(verDir, claude.pkgName, binRel, {
      platform: "win32",
      arch: "x64",
    });
    assert.equal(okWin.ok, true);

    // On the current host platform, seed the host binary if declared and verify direct node launch!
    const hostDep = `@anthropic-ai/claude-agent-sdk-${process.platform}-${process.arch}`;
    const hostBinName = process.platform === "win32" ? "claude.exe" : "claude";
    mkdirSync(join(verDir, "node_modules", ...hostDep.split("/")), { recursive: true });
    writeFileSync(join(verDir, "node_modules", ...hostDep.split("/"), hostBinName), "bin");
    writeFileSync(
      join(pkgRoot, "current.json"),
      JSON.stringify({
        pkgSpec: claude.pkgSpec,
        pkgName: claude.pkgName,
        version: "0.119.0",
        dir: "v-1000-test",
        bin: binRel,
        installedAt: Date.now(),
        checkedAt: Date.now(),
      }),
    );

    const launched = await sidecar.resolveManagedBridgeLaunch(
      { id: "claude-code", command: "npx", args: ["-y", "@agentclientprotocol/claude-agent-acp", "--flag"] },
      {},
      { rootDir: root },
    );
    assert.ok(launched, "expected cached managed bridge to resolve directly");
    assert.equal(launched.command, process.execPath, "JS bin must launch directly via node, not npx.cmd");
    assert.deepEqual(launched.args, [join(verDir, binRel), "--flag"]);
    assert.equal(launched.healthy, true);

    // 3. fixClaudeAcpExecutable fallback on Windows PATH
    const fakeBinDir = join(root, "bin");
    mkdirSync(fakeBinDir, { recursive: true });
    const fakeClaudeExe = join(fakeBinDir, "claude.exe");
    writeFileSync(fakeClaudeExe, "MZ");
    const env = { PATH: fakeBinDir };
    sidecar.fixClaudeAcpExecutable(
      { id: "claude-code", command: "npx", args: ["-y", "@agentclientprotocol/claude-agent-acp"] },
      env,
      { platform: "win32", pathDelimiter: ";" },
    );
    assert.equal(env.CLAUDE_CODE_EXECUTABLE, fakeClaudeExe);

    // Respects explicit user CLAUDE_CODE_EXECUTABLE
    const envPinned = { PATH: fakeBinDir, CLAUDE_CODE_EXECUTABLE: "C:\\custom\\claude.exe" };
    sidecar.fixClaudeAcpExecutable(
      { id: "claude-code", command: "npx", args: ["-y", "@agentclientprotocol/claude-agent-acp"] },
      envPinned,
      { platform: "win32", pathDelimiter: ";" },
    );
    assert.equal(envPinned.CLAUDE_CODE_EXECUTABLE, "C:\\custom\\claude.exe");
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

console.log(`\nALL ${passedProperties} PROPERTY SUITES PASSED!`);
