// Cross-language Go <-> TypeScript WebCrypto E2EE interoperability test.
// Starts a real `x-chat serve` Go host, pairs using web/src/remote/client.ts
// (WebCrypto Ed25519 + X25519 + HKDF-SHA256 + AES-256-GCM), approves on host,
// and verifies encrypted RPC, desktop-only guard, and encrypted workspace blob fetch.

import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";

const root = resolve(import.meta.dirname, "..");
const tmp = mkdtempSync(join(tmpdir(), "x-chat-e2ee-test-"));

async function httpRPC(baseURL, method, args = []) {
  const res = await fetch(`${baseURL}/api/call/${method}`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(args),
  });
  const body = await res.json();
  if (!res.ok || body.error) throw new Error(body.error || `HTTP ${res.status}`);
  return body.result;
}

async function run() {
  // 1. Bundle TypeScript remote client + crypto with esbuild so Node runs the exact frontend code.
  const bundlePath = join(tmp, "remote-bundle.mjs");
  await build({
    stdin: {
      contents: `
        export * from "./web/src/remote/crypto.ts";
        export * from "./web/src/remote/client.ts";
      `,
      resolveDir: root,
      loader: "ts",
    },
    bundle: true,
    format: "esm",
    platform: "node",
    outfile: bundlePath,
  });
  const { RemoteConnection, generateClientIdentity, parsePairInput } = await import(pathToFileURL(bundlePath).href);

  // 2. Build and start a real Go x-chat binary in `serve` mode on an ephemeral port.
  const binPath = join(tmp, "x-chat-bin");
  await new Promise((resolveBuild, rejectBuild) => {
    const p = spawn("go", ["build", "-o", binPath, "."], { cwd: root, stdio: "inherit" });
    p.on("exit", (code) => (code === 0 ? resolveBuild() : rejectBuild(new Error(`go build failed: ${code}`))));
  });

  const dataDir = join(tmp, "data");
  const workDir = join(tmp, "workspace");
  const sampleText = "E2EE cross-language Go <-> WebCrypto blob verified!\n" + "x".repeat(4096);
  const srv = spawn(binPath, ["serve", "-addr", "127.0.0.1:0", "-no-auth"], {
    cwd: root,
    env: { ...process.env, X_CHAT_DATA: dataDir },
    stdio: ["ignore", "pipe", "pipe"],
  });

  let baseURL = "";
  try {
    baseURL = await new Promise((resolveURL, rejectURL) => {
      const timer = setTimeout(() => rejectURL(new Error("timed out waiting for x-chat serve")), 10_000);
      let buf = "";
      srv.stdout.on("data", (chunk) => {
        buf += chunk.toString();
        const m = buf.match(/Local:\s+(http:\/\/127\.0\.0\.1:\d+)/);
        if (m) {
          clearTimeout(timer);
          resolveURL(m[1]);
        }
      });
      srv.on("exit", (code) => {
        clearTimeout(timer);
        rejectURL(new Error(`x-chat serve exited early: ${code}`));
      });
    });

    // 3. Remote control is disabled by default: /api/remote/info must not expose host identity.
    const disabledRes = await fetch(`${baseURL}/api/remote/info`);
    assert.notEqual(disabledRes.status, 200, "remote info must not return 200 while disabled");

    // Enable remote control on the host via local SaveSettings.
    const localBoot = await httpRPC(baseURL, "Bootstrap");
    await httpRPC(baseURL, "SaveSettings", [
      {
        ...localBoot.settings,
        remote: {
          ...(localBoot.settings.remote || {}),
          enabled: true,
          listenAddr: "127.0.0.1:0",
          deviceName: "Interop-Host",
        },
      },
    ]);

    const infoRes = await fetch(`${baseURL}/api/remote/info`);
    assert.equal(infoRes.status, 200);
    const info = await infoRes.json();
    assert.equal(info.protocol, "x-chat-remote/v1");
    assert.ok(info.hostPubKey && info.fingerprint);

    // 4. Generate pairing session on Go host & verify TS payload parser.
    //
    // 4a. First the domain the link opens: a self-hosted custom endpoint, then an
    // explicitly configured page domain (bare host gains https://, subpath kept).
    const customRemote = {
      enabled: true,
      listenAddr: "127.0.0.1:0",
      deviceName: "Interop-Host",
      mode: "custom",
      customUrl: "https://mac.example.com",
    };
    await httpRPC(baseURL, "SaveSettings", [{ ...localBoot.settings, remote: customRemote }]);
    const customPair = await httpRPC(baseURL, "RemoteStartPair");
    assert.ok(
      customPair.shareUrl.startsWith("https://mac.example.com/?pair="),
      `pairing link should follow the custom domain, got ${customPair.shareUrl}`,
    );
    await httpRPC(baseURL, "SaveSettings", [
      { ...localBoot.settings, remote: { ...customRemote, webAppUrl: "chat.example.com/x-chat" } },
    ]);
    const overridden = await httpRPC(baseURL, "RemoteStatus");
    assert.ok(
      overridden.activePair?.shareUrl.startsWith("https://chat.example.com/x-chat/?pair="),
      `an explicit webAppUrl should win, got ${overridden.activePair?.shareUrl}`,
    );
    await httpRPC(baseURL, "SaveSettings", [
      { ...localBoot.settings, remote: { enabled: true, listenAddr: "127.0.0.1:0", deviceName: "Interop-Host" } },
    ]);

    const pair = await httpRPC(baseURL, "RemoteStartPair");
    const parsed = parsePairInput(pair.shareUrl || pair.payload);
    assert.ok(parsed, "TS parsePairInput should decode Go ActivePairSession payload");
    assert.equal(parsed.pairCode, pair.code);
    assert.equal(parsed.hostPubKey, info.hostPubKey);

    // 5. Connect TypeScript WebCrypto client to Go WebSocket endpoint & approve pairing.
    const identity = await generateClientIdentity(true);
    const wsURL = baseURL.replace(/^http:/, "ws:") + "/api/remote/ws";
    let sawPending = false;

    const conn = new RemoteConnection({
      endpoints: [{ kind: "lan", label: "loopback", url: wsURL, priority: 1 }],
      expectedHostPubKey: info.hostPubKey,
      pairCode: pair.code,
      clientName: "Node24 WebCrypto E2EE Test",
      identity,
      autoReconnect: false,
      onStateChange: (state) => {
        if (state === "waiting_approval") {
          sawPending = true;
          void (async () => {
            for (let i = 0; i < 40; i++) {
              const st = await httpRPC(baseURL, "RemoteStatus");
              if (st.pendingPairs?.length > 0) {
                assert.equal(st.pendingPairs[0].fingerprint, identity.fingerprint);
                await httpRPC(baseURL, "RemoteApprovePair", [st.pendingPairs[0].id]);
                return;
              }
              await new Promise((r) => setTimeout(r, 25));
            }
          })();
        }
      },
    });

    const connected = await conn.connect();
    assert.equal(sawPending, true, "expected desktop approval step");
    assert.equal(connected.deviceId, info.deviceId);
    assert.equal(connected.hostPubKey, info.hostPubKey);

    // 6. Execute encrypted RPC calls over Go <-> WebCrypto AES-256-GCM session.
    const boot = await conn.call("Bootstrap", []);
    assert.ok(boot.version, "Bootstrap over E2EE WS returned version");

    // 7. Verify desktop-only and all Remote* management methods are blocked remotely.
    for (const blocked of [
      "PickFolder",
      "RemoteStatus",
      "RemoteStartPair",
      "RemoteApprovePair",
      "RemoteStartTunnel",
      "RemoteStopTunnel",
      "RemoteTestWebhook",
    ]) {
      await assert.rejects(() => conn.call(blocked, []), /远程模式|仅本地|仅允许在本地/);
    }

    // 8. Verify encrypted workspace blob transfer.
    const fsMod = await import("node:fs");
    fsMod.mkdirSync(workDir, { recursive: true });
    writeFileSync(join(workDir, "interop.txt"), sampleText);
    const blobRes = await conn.fetchBlob(workDir, "interop.txt");
    const gotText = await blobRes.blob.text();
    assert.equal(gotText, sampleText);

    conn.close();
    console.log("PASS: Go <-> TypeScript WebCrypto E2EE interop test succeeded!");
  } finally {
    srv.kill("SIGTERM");
    rmSync(tmp, { recursive: true, force: true });
  }
}

run().catch((err) => {
  console.error(err);
  process.exit(1);
});
