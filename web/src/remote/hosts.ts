// Multi-host registry and active E2EE remote connection coordinator.

import { isMyGo } from "mygo-runtime";
import { reactive } from "vue";
import type { Push, RemoteEndpoint, RemotePairPayload, SavedRemoteHost } from "../types";
import { RemoteConnection, type RemoteConnState } from "./client";
import {
  b64uDecode,
  classifyEndpointKind,
  endpointProbeInfoURL,
  hasWebCrypto,
  loadOrCreateClientIdentity,
  normalizeEndpointWSURL,
  parsePairInput,
  remoteFingerprint,
} from "./crypto";

export interface RemoteHostProbe {
  state: "unknown" | "checking" | "online" | "offline" | "relay";
  latencyMs?: number;
  routeLabel?: string;
  checkedAt?: number;
}

const HOSTS_STORAGE_KEY = "x-chat.remoteHosts.v1";
const ACTIVE_HOST_KEY = "x-chat.activeRemoteHost.v1";
const ORIGIN_LOCAL_KEY = "x-chat.originHasLocal.v1";

function safeStorageGet(key: string): string | null {
  try {
    return typeof localStorage !== "undefined" ? localStorage.getItem(key) : null;
  } catch {
    return null;
  }
}

function safeStorageSet(key: string, val: string) {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(key, val);
  } catch {
    /* ignore storage quota errors */
  }
}

function safeStorageRemove(key: string) {
  try {
    if (typeof localStorage !== "undefined") localStorage.removeItem(key);
  } catch {
    /* ignore */
  }
}

function loadSavedHosts(): SavedRemoteHost[] {
  try {
    const raw = safeStorageGet(HOSTS_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? (parsed as SavedRemoteHost[]) : [];
  } catch {
    return [];
  }
}

function persistSavedHosts(hosts: SavedRemoteHost[]) {
  safeStorageSet(HOSTS_STORAGE_KEY, JSON.stringify(hosts));
}

function captureInitialURLParams(): {
  pairPayload: RemotePairPayload | null;
  targetHostId: string;
  targetConvId: string;
} {
  if (typeof window === "undefined") {
    return { pairPayload: null, targetHostId: "", targetConvId: "" };
  }
  const u = new URL(window.location.href);
  const pairParam = u.searchParams.get("pair") || u.searchParams.get("data") || "";
  const pairPayload = pairParam ? parsePairInput(pairParam) : null;
  const targetHostId = (u.searchParams.get("host") || "").trim();
  const targetConvId = (u.searchParams.get("conv") || "").trim();
  if (pairParam) {
    u.searchParams.delete("pair");
    u.searchParams.delete("data");
    window.history.replaceState(null, "", u.pathname + u.search + u.hash);
  }
  return { pairPayload, targetHostId, targetConvId };
}

const initialParams = captureInitialURLParams();

export const remoteState = reactive({
  hosts: loadSavedHosts() as SavedRemoteHost[],
  activeHostId: (safeStorageGet(ACTIVE_HOST_KEY) || null) as string | null,
  connStatus: "idle" as RemoteConnState,
  connRoute: "",
  connError: "",
  pairingStatus: "idle" as RemoteConnState,
  clientFingerprint: "",
  hasLocalHost: isMyGo() || safeStorageGet(ORIGIN_LOCAL_KEY) !== "0",
  localDeviceName: "",
  pendingURLPair: initialParams.pairPayload as RemotePairPayload | null,
  deepLinkHostId: initialParams.targetHostId,
  deepLinkConvId: initialParams.targetConvId,
  pairModalOpen: Boolean(initialParams.pairPayload),
  editingHostId: null as string | null,
  hostProbes: {} as Record<string, RemoteHostProbe>,
});

let activeConn: RemoteConnection | null = null;
let reconnectCallback: (() => void) | null = null;
const pushSubscribers = new Set<(p: Push) => void>();
const blobUrlCache: { key: string; url: string }[] = [];
const inflightProbes = new Map<string, Promise<RemoteHostProbe>>();

export function setLocalHostContext(opts: { hasLocalHost?: boolean; deviceName?: string }) {
  if (typeof opts.hasLocalHost === "boolean") {
    remoteState.hasLocalHost = isMyGo() ? true : opts.hasLocalHost;
    if (!isMyGo()) {
      safeStorageSet(ORIGIN_LOCAL_KEY, opts.hasLocalHost ? "1" : "0");
    }
  }
  if (opts.deviceName && opts.deviceName.trim()) {
    remoteState.localDeviceName = opts.deviceName.trim();
  }
}

function resolveClientName(): string | undefined {
  const local = remoteState.localDeviceName.trim();
  if (isMyGo()) {
    if (local) return `${local} (Vane 桌面端)`;
    const ua = typeof navigator !== "undefined" ? navigator.userAgent || "" : "";
    if (/Mac/.test(ua)) return "macOS 桌面端";
    if (/Windows/.test(ua)) return "Windows 桌面端";
    if (/Linux/.test(ua)) return "Linux 桌面端";
    return "Vane 桌面端";
  }
  if (local) return `${local} (Web)`;
  return undefined;
}

export function getActiveRemoteConnection(): RemoteConnection | null {
  return activeConn;
}

export function isRemoteActive(): boolean {
  return Boolean(remoteState.activeHostId && activeConn);
}

export function activeRemoteHost(): SavedRemoteHost | null {
  if (!remoteState.activeHostId) return null;
  return remoteState.hosts.find((h) => h.deviceId === remoteState.activeHostId) ?? null;
}

export function openEditRemoteHost(deviceId: string) {
  remoteState.editingHostId = deviceId;
}

export async function ensureClientFingerprint(): Promise<string> {
  if (remoteState.clientFingerprint) return remoteState.clientFingerprint;
  if (!hasWebCrypto()) return "";
  try {
    const id = await loadOrCreateClientIdentity();
    remoteState.clientFingerprint = id.fingerprint;
    return id.fingerprint;
  } catch {
    return "";
  }
}

export function subscribeRemotePush(listener: (p: Push) => void, onReconnect: () => void): () => void {
  pushSubscribers.add(listener);
  reconnectCallback = onReconnect;
  return () => {
    pushSubscribers.delete(listener);
    if (reconnectCallback === onReconnect) reconnectCallback = null;
  };
}

export async function fetchEncryptedWorkspaceBlobURL(cwd: string, relPath: string, modTime: number): Promise<string> {
  if (!activeConn) throw new Error("远程桌面未连接");
  const cacheKey = `${remoteState.activeHostId}:${cwd}:${relPath}:${modTime}`;
  const hit = blobUrlCache.find((e) => e.key === cacheKey);
  if (hit) return hit.url;
  const { blob } = await activeConn.fetchBlob(cwd, relPath);
  const url = URL.createObjectURL(blob);
  blobUrlCache.push({ key: cacheKey, url });
  if (blobUrlCache.length > 24) {
    const old = blobUrlCache.shift();
    if (old) URL.revokeObjectURL(old.url);
  }
  return url;
}

function revokeAllBlobURLs() {
  while (blobUrlCache.length > 0) {
    const old = blobUrlCache.shift();
    if (old) URL.revokeObjectURL(old.url);
  }
}

function upsertHost(host: SavedRemoteHost) {
  const idx = remoteState.hosts.findIndex((h) => h.deviceId === host.deviceId);
  if (idx >= 0) {
    remoteState.hosts[idx] = { ...remoteState.hosts[idx], ...host };
  } else {
    remoteState.hosts.unshift(host);
  }
  persistSavedHosts(remoteState.hosts);
}

export function updateSavedRemoteHost(
  deviceId: string,
  patch: { deviceName?: string; endpoints?: RemoteEndpoint[] },
): SavedRemoteHost {
  const idx = remoteState.hosts.findIndex((h) => h.deviceId === deviceId);
  if (idx < 0) throw new Error("未找到该远程机器配置");
  const prev = remoteState.hosts[idx];
  const nextName = patch.deviceName !== undefined ? patch.deviceName.trim() || prev.deviceName : prev.deviceName;
  const nextEndpoints = patch.endpoints !== undefined ? patch.endpoints : prev.endpoints;
  if (nextEndpoints.length === 0) {
    throw new Error("至少保留一个有效的远程连接地址");
  }
  const updated: SavedRemoteHost = {
    ...prev,
    deviceName: nextName,
    endpoints: nextEndpoints,
  };
  remoteState.hosts[idx] = updated;
  persistSavedHosts(remoteState.hosts);
  return updated;
}

export function removeSavedRemoteHost(deviceId: string) {
  remoteState.hosts = remoteState.hosts.filter((h) => h.deviceId !== deviceId);
  delete remoteState.hostProbes[deviceId];
  if (remoteState.editingHostId === deviceId) {
    remoteState.editingHostId = null;
  }
  persistSavedHosts(remoteState.hosts);
  if (remoteState.activeHostId === deviceId) {
    disconnectRemote();
  }
}

function isMixedContentHTTP(urlStr: string): boolean {
  if (typeof window === "undefined" || !window.location) return false;
  if (window.location.protocol !== "https:") return false;
  try {
    const u = new URL(urlStr);
    if (u.protocol !== "http:") return false;
    return u.hostname !== "127.0.0.1" && u.hostname !== "localhost" && u.hostname !== "::1";
  } catch {
    return false;
  }
}

export function probeRemoteHost(deviceId: string): Promise<RemoteHostProbe> {
  const existing = inflightProbes.get(deviceId);
  if (existing) return existing;

  const task = (async (): Promise<RemoteHostProbe> => {
    const host = remoteState.hosts.find((h) => h.deviceId === deviceId);
    if (!host) return { state: "unknown" };
    remoteState.hostProbes[deviceId] = {
      ...(remoteState.hostProbes[deviceId] ?? { state: "unknown" }),
      state: "checking",
    };

    const sorted = [...host.endpoints].sort((a, b) => a.priority - b.priority);
    let relayReachable: RemoteHostProbe | null = null;
    for (const ep of sorted) {
      const target = endpointProbeInfoURL(ep.url);
      if (!target || isMixedContentHTTP(target.url)) continue;
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), 2500);
      const started = performance.now();
      try {
        const res = await fetch(target.url, { method: "GET", mode: "cors", cache: "no-store", signal: ctrl.signal });
        const latencyMs = Math.max(1, Math.round(performance.now() - started));
        if (res.ok) {
          if (target.kind === "direct") {
            const info = (await res.json().catch(() => null)) as { deviceId?: string } | null;
            if (!info?.deviceId || info.deviceId === host.deviceId) {
              const result: RemoteHostProbe = {
                state: "online",
                latencyMs,
                routeLabel: ep.label || ep.kind,
                checkedAt: Date.now(),
              };
              remoteState.hostProbes[deviceId] = result;
              return result;
            }
          } else if (!relayReachable) {
            relayReachable = {
              state: "relay",
              latencyMs,
              routeLabel: ep.label || "Relay",
              checkedAt: Date.now(),
            };
          }
        }
      } catch {
        /* try next endpoint */
      } finally {
        clearTimeout(timer);
      }
    }

    const finalProbe: RemoteHostProbe = relayReachable ?? {
      state: "offline",
      checkedAt: Date.now(),
    };
    remoteState.hostProbes[deviceId] = finalProbe;
    return finalProbe;
  })();

  inflightProbes.set(deviceId, task);
  void task.finally(() => {
    if (inflightProbes.get(deviceId) === task) {
      inflightProbes.delete(deviceId);
    }
  });
  return task;
}

export async function probeAllRemoteHosts(): Promise<void> {
  await Promise.allSettled(remoteState.hosts.map((h) => probeRemoteHost(h.deviceId)));
}

export function disconnectRemote() {
  if (activeConn) {
    activeConn.close();
    activeConn = null;
  }
  revokeAllBlobURLs();
  remoteState.activeHostId = null;
  remoteState.connStatus = "idle";
  remoteState.connRoute = "";
  remoteState.connError = "";
  safeStorageRemove(ACTIVE_HOST_KEY);
}

function promoteActiveConnection(conn: RemoteConnection, deviceId: string) {
  if (activeConn && activeConn !== conn) {
    activeConn.close();
  }
  revokeAllBlobURLs();
  activeConn = conn;
  remoteState.activeHostId = deviceId;
  remoteState.connStatus = "connected";
  remoteState.connRoute = conn.routeLabel;
  remoteState.connError = "";
  safeStorageSet(ACTIVE_HOST_KEY, deviceId);
  conn.onPush((p) => {
    if (activeConn !== conn) return;
    for (const fn of pushSubscribers) fn(p);
  });
}

export async function connectSavedHost(deviceId: string): Promise<SavedRemoteHost> {
  const host = remoteState.hosts.find((h) => h.deviceId === deviceId);
  if (!host) throw new Error("未找到该远程桌面配置");
  await ensureClientFingerprint();

  if (activeConn) {
    activeConn.close();
    activeConn = null;
  }
  revokeAllBlobURLs();

  remoteState.activeHostId = host.deviceId;
  remoteState.connError = "";
  safeStorageSet(ACTIVE_HOST_KEY, host.deviceId);

  const conn = new RemoteConnection({
    endpoints: host.endpoints,
    expectedHostPubKey: host.hostPubKey,
    clientName: resolveClientName(),
    autoReconnect: true,
    onStateChange: (state, route, err) => {
      if (activeConn !== conn) return;
      remoteState.connStatus = state;
      remoteState.connRoute = route;
      remoteState.connError = err ?? "";
    },
    onReconnect: () => {
      if (activeConn !== conn) return;
      reconnectCallback?.();
    },
  });
  conn.onPush((p) => {
    if (activeConn !== conn) return;
    for (const fn of pushSubscribers) fn(p);
  });
  activeConn = conn;

  try {
    const info = await conn.connect();
    const updated: SavedRemoteHost = {
      ...host,
      deviceName: host.deviceName || info.deviceName,
      lastConnectedAt: Date.now(),
    };
    upsertHost(updated);
    remoteState.hostProbes[updated.deviceId] = {
      state: "online",
      routeLabel: conn.routeLabel,
      checkedAt: Date.now(),
    };
    return updated;
  } catch (e) {
    if (activeConn === conn) {
      remoteState.connStatus = "error";
      remoteState.connError = e instanceof Error ? e.message : String(e);
    }
    throw e;
  }
}

export async function pairWithRemotePayload(payload: RemotePairPayload): Promise<SavedRemoteHost> {
  await ensureClientFingerprint();
  const fp = await remoteFingerprint(b64uDecode(payload.hostPubKey));
  remoteState.pairingStatus = "connecting";

  let promoted = false;
  const conn = new RemoteConnection({
    endpoints: payload.endpoints,
    expectedHostPubKey: payload.hostPubKey,
    pairCode: payload.pairCode,
    clientName: resolveClientName(),
    autoReconnect: true,
    onStateChange: (state, route, err) => {
      if (!promoted) {
        remoteState.pairingStatus = state;
        return;
      }
      if (activeConn !== conn) return;
      remoteState.connStatus = state;
      remoteState.connRoute = route;
      remoteState.connError = err ?? "";
    },
    onReconnect: () => {
      if (activeConn !== conn) return;
      reconnectCallback?.();
    },
  });

  try {
    const info = await conn.connect();
    const existing = remoteState.hosts.find((h) => h.deviceId === (info.deviceId || payload.deviceId));
    const mergedEndpoints = mergeEndpoints(payload.endpoints, existing?.endpoints ?? []);
    const saved: SavedRemoteHost = {
      deviceId: info.deviceId || payload.deviceId,
      deviceName: existing?.deviceName || info.deviceName || payload.deviceName,
      hostPubKey: info.hostPubKey || payload.hostPubKey,
      fingerprint: fp,
      endpoints: mergedEndpoints,
      addedAt: existing?.addedAt ?? Date.now(),
      lastConnectedAt: Date.now(),
    };
    upsertHost(saved);
    promoted = true;
    promoteActiveConnection(conn, saved.deviceId);
    remoteState.pairingStatus = "idle";
    remoteState.pendingURLPair = null;
    remoteState.hostProbes[saved.deviceId] = {
      state: "online",
      routeLabel: conn.routeLabel,
      checkedAt: Date.now(),
    };
    return saved;
  } catch (e) {
    conn.close();
    remoteState.pairingStatus = "error";
    throw e;
  }
}

export async function pairWithManualEndpoint(
  address: string,
  pairCode: string,
  expectedPubKey = "",
): Promise<SavedRemoteHost> {
  const wsUrl = normalizeEndpointWSURL(address, "/api/remote/ws");
  if (!wsUrl) throw new Error("请输入有效的远程地址（如 192.168.1.50:4319、https://xxx.trycloudflare.com 或 Tailscale 地址）");
  await ensureClientFingerprint();
  remoteState.pairingStatus = "connecting";

  const endpoints: RemoteEndpoint[] = [
    {
      kind: classifyEndpointKind(wsUrl),
      label: address.trim(),
      url: wsUrl,
      priority: 10,
    },
  ];

  let promoted = false;
  const conn = new RemoteConnection({
    endpoints,
    expectedHostPubKey: expectedPubKey.trim() || undefined,
    pairCode: pairCode.trim(),
    clientName: resolveClientName(),
    autoReconnect: true,
    onStateChange: (state, route, err) => {
      if (!promoted) {
        remoteState.pairingStatus = state;
        return;
      }
      if (activeConn !== conn) return;
      remoteState.connStatus = state;
      remoteState.connRoute = route;
      remoteState.connError = err ?? "";
    },
    onReconnect: () => {
      if (activeConn !== conn) return;
      reconnectCallback?.();
    },
  });

  try {
    const info = await conn.connect();
    const fp = await remoteFingerprint(b64uDecode(info.hostPubKey));
    const existing = remoteState.hosts.find((h) => h.deviceId === info.deviceId);
    const mergedEndpoints = mergeEndpoints(endpoints, existing?.endpoints ?? []);
    const saved: SavedRemoteHost = {
      deviceId: info.deviceId,
      deviceName: existing?.deviceName || info.deviceName || info.deviceId.slice(0, 8),
      hostPubKey: info.hostPubKey,
      fingerprint: fp,
      endpoints: mergedEndpoints,
      addedAt: existing?.addedAt ?? Date.now(),
      lastConnectedAt: Date.now(),
    };
    upsertHost(saved);
    promoted = true;
    promoteActiveConnection(conn, saved.deviceId);
    remoteState.pairingStatus = "idle";
    remoteState.hostProbes[saved.deviceId] = {
      state: "online",
      routeLabel: conn.routeLabel,
      checkedAt: Date.now(),
    };
    return saved;
  } catch (e) {
    conn.close();
    remoteState.pairingStatus = "error";
    throw e;
  }
}

function mergeEndpoints(primary: RemoteEndpoint[], existing: RemoteEndpoint[]): RemoteEndpoint[] {
  const seen = new Set<string>();
  const out: RemoteEndpoint[] = [];
  for (const ep of [...primary, ...existing]) {
    if (!ep.url || seen.has(ep.url)) continue;
    seen.add(ep.url);
    out.push({ ...ep, priority: (out.length + 1) * 10 });
  }
  return out;
}
