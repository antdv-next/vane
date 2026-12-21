/**
 * Zero-knowledge stateless blind WebSocket relay for x-chat remote control.
 *
 * Protocol:
 * - Desktop host opens control WS:  GET /relay/host?deviceId=<id>
 *   - Relay sends `{ type: "challenge", nonce }`
 *   - Host signs `relay-host:<deviceId>:<nonce>` with Ed25519 and replies `{ type: "register", hostPubKey, signature }`
 *   - Relay verifies Ed25519 signature AND checks `deviceId === hex(SHA-256(hostPubKey)[:16])`
 *     (stateless cryptographic binding — prevents both pre-registration DoS and post-registration hijacking)
 *   - Relay sends `{ type: "registered" }`
 * - Remote client opens data WS:    GET /relay/client/<deviceId>
 * - Relay tells host `{ type: "accept", sessionId }` on control WS
 * - Desktop host opens data WS:     GET /relay/accept/<sessionId>
 * - Relay pipes raw text/binary frames blindly between client and host.
 *   All RPC/Push/File payloads remain E2EE (X25519 + AES-256-GCM) between endpoints.
 */

export interface Env {
  RELAY_HUB: DurableObjectNamespace;
  RELAY_TOKEN?: string;
}

const te = new TextEncoder();

function b64uEncode(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function b64uDecode(str: string): Uint8Array {
  const s = str.trim().replace(/-/g, "+").replace(/_/g, "/");
  const pad = s.length % 4 === 0 ? "" : "=".repeat(4 - (s.length % 4));
  const bin = atob(s + pad);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

async function deriveDeviceId(pubRaw: Uint8Array): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", pubRaw));
  let hex = "";
  for (let i = 0; i < 16; i++) hex += digest[i].toString(16).padStart(2, "0");
  return hex;
}

function checkToken(req: Request, env: Env): boolean {
  const want = (env.RELAY_TOKEN ?? "").trim();
  if (!want) return true;
  const url = new URL(req.url);
  let got = (url.searchParams.get("token") ?? "").trim();
  const auth = req.headers.get("authorization") ?? "";
  if (auth.startsWith("Bearer ")) got = auth.slice(7).trim();
  if (got.length !== want.length) return false;
  let diff = 0;
  for (let i = 0; i < want.length; i++) diff |= got.charCodeAt(i) ^ want.charCodeAt(i);
  return diff === 0;
}

export default {
  async fetch(req: Request, env: Env): Promise<Response> {
    const url = new URL(req.url);
    if (url.pathname === "/health") {
      return new Response(JSON.stringify({ ok: true }), {
        headers: { "content-type": "application/json", "access-control-allow-origin": "*" },
      });
    }
    if (!checkToken(req, env)) {
      return new Response(JSON.stringify({ error: "unauthorized" }), {
        status: 401,
        headers: { "content-type": "application/json" },
      });
    }
    // Single Durable Object hub coordinates active sockets per relay deployment.
    const id = env.RELAY_HUB.idFromName("global");
    return env.RELAY_HUB.get(id).fetch(req);
  },
};

interface PendingClient {
  ws: WebSocket;
  timer: ReturnType<typeof setTimeout>;
}

export class RelayHub implements DurableObject {
  private hosts = new Map<string, WebSocket>();
  private pending = new Map<string, PendingClient>();

  async fetch(req: Request): Promise<Response> {
    if (req.headers.get("upgrade")?.toLowerCase() !== "websocket") {
      return new Response("expected websocket", { status: 426 });
    }
    const url = new URL(req.url);
    const pair = new WebSocketPair();
    const [client, server] = [pair[0], pair[1]];
    server.accept();

    if (url.pathname === "/relay/host") {
      const deviceId = (url.searchParams.get("deviceId") ?? "").trim();
      if (!deviceId) {
        server.close(1008, "missing deviceId");
        return new Response(null, { status: 101, webSocket: client });
      }
      this.handleHostAuth(deviceId, server);
      return new Response(null, { status: 101, webSocket: client });
    }

    if (url.pathname.startsWith("/relay/client/")) {
      const deviceId = decodeURIComponent(url.pathname.slice("/relay/client/".length));
      const hostWS = this.hosts.get(deviceId);
      if (!hostWS) {
        server.send(JSON.stringify({ type: "error", code: "host_offline", message: "目标桌面端当前未连接到中继服务器" }));
        server.close(1000, "host_offline");
        return new Response(null, { status: 101, webSocket: client });
      }
      const sessionId = crypto.randomUUID().replace(/-/g, "");
      const timer = setTimeout(() => {
        const p = this.pending.get(sessionId);
        if (p) {
          this.pending.delete(sessionId);
          try {
            p.ws.send(JSON.stringify({ type: "error", code: "relay_timeout", message: "等待桌面端响应中继连接超时" }));
            p.ws.close(1000, "timeout");
          } catch {}
        }
      }, 15_000);
      this.pending.set(sessionId, { ws: server, timer });
      server.addEventListener("close", () => {
        const p = this.pending.get(sessionId);
        if (p) {
          clearTimeout(p.timer);
          this.pending.delete(sessionId);
        }
      });
      try {
        hostWS.send(JSON.stringify({ type: "accept", sessionId }));
      } catch {
        clearTimeout(timer);
        this.pending.delete(sessionId);
        server.send(JSON.stringify({ type: "error", code: "host_offline", message: "通知桌面端建立中继会话失败" }));
        server.close(1000, "host_offline");
      }
      return new Response(null, { status: 101, webSocket: client });
    }

    if (url.pathname.startsWith("/relay/accept/")) {
      const sessionId = decodeURIComponent(url.pathname.slice("/relay/accept/".length));
      const p = this.pending.get(sessionId);
      if (!p) {
        server.close(1008, "unknown session");
        return new Response(null, { status: 101, webSocket: client });
      }
      clearTimeout(p.timer);
      this.pending.delete(sessionId);
      this.pipe(p.ws, server);
      return new Response(null, { status: 101, webSocket: client });
    }

    server.close(1008, "not found");
    return new Response(null, { status: 101, webSocket: client });
  }

  private handleHostAuth(deviceId: string, server: WebSocket) {
    const nonceBytes = new Uint8Array(16);
    crypto.getRandomValues(nonceBytes);
    const nonce = b64uEncode(nonceBytes);
    let authed = false;

    const authTimer = setTimeout(() => {
      if (!authed) {
        try {
          server.send(JSON.stringify({ type: "error", code: "auth_timeout", message: "challenge timeout" }));
          server.close(1008, "auth_timeout");
        } catch {}
      }
    }, 10_000);

    server.send(JSON.stringify({ type: "challenge", nonce }));

    const onMessage = async (ev: MessageEvent) => {
      if (authed) {
        try {
          const msg = JSON.parse(typeof ev.data === "string" ? ev.data : "") as { type?: string };
          if (msg.type === "ping") {
            server.send(JSON.stringify({ type: "pong" }));
          }
        } catch {}
        return;
      }
      clearTimeout(authTimer);
      try {
        const msg = JSON.parse(typeof ev.data === "string" ? ev.data : "") as {
          type?: string;
          hostPubKey?: string;
          signature?: string;
        };
        if (msg.type !== "register" || !msg.hostPubKey || !msg.signature) {
          server.send(JSON.stringify({ type: "error", code: "bad_register", message: "missing register response" }));
          server.close(1008, "bad_register");
          return;
        }
        const pubRaw = b64uDecode(msg.hostPubKey);
        const sigRaw = b64uDecode(msg.signature);
        if (pubRaw.byteLength !== 32 || sigRaw.byteLength !== 64) {
          server.send(JSON.stringify({ type: "error", code: "bad_signature", message: "invalid host key or signature" }));
          server.close(1008, "bad_signature");
          return;
        }
        const key = await crypto.subtle.importKey("raw", pubRaw, "Ed25519", false, ["verify"]);
        const ok = await crypto.subtle.verify("Ed25519", key, sigRaw, te.encode(`relay-host:${deviceId}:${nonce}`));
        if (!ok) {
          server.send(JSON.stringify({ type: "error", code: "bad_signature", message: "invalid host challenge signature" }));
          server.close(1008, "bad_signature");
          return;
        }
        const expectedId = await deriveDeviceId(pubRaw);
        if (expectedId !== deviceId) {
          server.send(JSON.stringify({ type: "error", code: "device_id_mismatch", message: "deviceId does not match host public key" }));
          server.close(1008, "device_id_mismatch");
          return;
        }

        authed = true;
        const prev = this.hosts.get(deviceId);
        if (prev && prev !== server) {
          try {
            prev.send(JSON.stringify({ type: "error", code: "replaced", message: "同一设备指纹已在其他位置连接 Relay" }));
            prev.close(1000, "replaced");
          } catch {}
        }
        this.hosts.set(deviceId, server);
        server.send(JSON.stringify({ type: "registered" }));
      } catch {
        try {
          server.send(JSON.stringify({ type: "error", code: "bad_register", message: "register failed" }));
          server.close(1008, "bad_register");
        } catch {}
      }
    };

    server.addEventListener("message", (ev) => {
      void onMessage(ev);
    });
    const cleanup = () => {
      clearTimeout(authTimer);
      if (this.hosts.get(deviceId) === server) this.hosts.delete(deviceId);
    };
    server.addEventListener("close", cleanup);
    server.addEventListener("error", cleanup);
  }

  private pipe(a: WebSocket, b: WebSocket) {
    const closeBoth = () => {
      try { a.close(); } catch {}
      try { b.close(); } catch {}
    };
    a.addEventListener("message", (ev) => {
      try { b.send(ev.data); } catch { closeBoth(); }
    });
    b.addEventListener("message", (ev) => {
      try { a.send(ev.data); } catch { closeBoth(); }
    });
    a.addEventListener("close", closeBoth);
    b.addEventListener("close", closeBoth);
    a.addEventListener("error", closeBoth);
    b.addEventListener("error", closeBoth);
  }
}
