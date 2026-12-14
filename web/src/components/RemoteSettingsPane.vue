<script setup lang="ts">
import {
  CheckOutlined,
  CloseOutlined,
  CopyOutlined,
  DeleteOutlined,
  DesktopOutlined,
  DownOutlined,
  EditOutlined,
  LaptopOutlined,
  LinkOutlined,
  PlusOutlined,
  QrcodeOutlined,
  ReloadOutlined,
  RightOutlined,
  SafetyCertificateOutlined,
  SendOutlined,
} from "@antdv-next/icons";
import { Button, Input, Segmented, Select, Switch, Tag, message } from "antdv-next";
import QRCode from "qrcode";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { api, inApp } from "../api";
import {
  activeRemoteHost,
  isRemoteActive,
  openEditRemoteHost,
  probeAllRemoteHosts,
  remoteState,
  removeSavedRemoteHost,
} from "../remote/hosts";
import { formatPairRemaining, formatPairSource, pairRemainingRatio } from "../remote/pairFormat";
import { refreshRemoteStatus, saveSettings, store, switchToRemoteHost } from "../store";
import type {
  RemoteAccessMode,
  RemoteSettings,
  RemoteWebhook,
  RemoteWebhookPreset,
  SavedRemoteHost,
  Settings,
} from "../types";

const props = defineProps<{ local: Settings }>();
const InputPassword = Input.Password;

const busyPair = ref(false);
const busyPairActionId = ref<string | null>(null);
const busyPairAction = ref<"approve" | "reject" | null>(null);
const pendingSectionEl = ref<HTMLElement | null>(null);
const busyTunnel = ref(false);
const busyToggle = ref(false);
const probingHosts = ref(false);
const switchingHostId = ref<string | null>(null);
const testingWebhookId = ref("");
const qrDataUrl = ref("");
const advancedOpen = ref(false);
const nowMs = ref(Date.now());
let tick: number | null = null;

const isViewingRemote = computed(() => isRemoteActive());
const currentRemoteHost = computed(() => activeRemoteHost());
const canSwitchLocal = computed(() => inApp || remoteState.hasLocalHost);
const status = computed(() => store.remoteStatus);

function ensureRemote(): RemoteSettings {
  if (!props.local.remote) {
    props.local.remote = {
      enabled: false,
      mode: "lan",
      lanHost: "",
      deviceName: "",
      listenAddr: "0.0.0.0:4319",
      customUrl: "",
      relayUrl: "",
      relayToken: "",
      cloudflaredEnabled: false,
      webAppUrl: "",
      webhooks: [],
    };
  }
  if (!props.local.remote.mode) {
    props.local.remote.mode = "lan";
  }
  if (!props.local.remote.webhooks) {
    props.local.remote.webhooks = [];
  }
  return props.local.remote;
}

const remote = computed(() => ensureRemote());

const modeOptions = [
  { label: "局域网", value: "lan" },
  { label: "临时公网", value: "cloudflared" },
  { label: "自定义 / Tailscale", value: "custom" },
  { label: "自建 Relay", value: "relay" },
];

const lanEndpoints = computed(() =>
  (status.value?.endpoints ?? []).filter((e) => e.kind === "lan"),
);

const lanHostOptions = computed(() =>
  lanEndpoints.value.map((ep) => {
    const host = ep.url.replace(/^ws:\/\//, "").split(":")[0] || ep.url;
    return { value: host, label: `${host} (${ep.url.replace(/^ws:\/\//, "").replace(/\/api\/remote\/ws$/, "")})` };
  }),
);

const detectedTailscaleHTTPS = computed(() =>
  (status.value?.endpoints ?? []).find((e) => e.kind === "tailscale" && e.url.startsWith("wss://"))?.url ?? "",
);

const currentModeReady = computed<{ ok: boolean; hint: string; target?: string }>(() => {
  const m = remote.value.mode ?? "lan";
  if (m === "lan") {
    const picked =
      (remote.value.lanHost && lanEndpoints.value.find((e) => e.url.includes(`://${remote.value.lanHost}:`))) ||
      lanEndpoints.value[0];
    if (!picked) return { ok: false, hint: "未检测到本机局域网 IP，请检查 Wi-Fi / 网络连接" };
    return {
      ok: true,
      hint: "同 Wi-Fi 下手机扫码直连本机，无需公网与证书",
      target: picked.url.replace(/^ws:\/\//, "http://").replace(/\/api\/remote\/ws$/, ""),
    };
  }
  if (m === "cloudflared") {
    if (status.value?.tunnelStatus === "running" && status.value.tunnelUrl) {
      return { ok: true, hint: "通过免费 Cloudflare 临时公网加密隧道连接（手机 5G 可用）", target: status.value.tunnelUrl };
    }
    return { ok: false, hint: "请先点击上方「启动临时隧道」，等待地址就绪后再生成二维码" };
  }
  if (m === "custom") {
    const raw = (remote.value.customUrl || "").trim();
    if (raw) return { ok: true, hint: "使用你配置的固定 HTTPS / Tailscale 地址连接", target: raw };
    if (detectedTailscaleHTTPS.value) {
      return { ok: true, hint: "已检测到本机 Tailscale HTTPS 地址", target: detectedTailscaleHTTPS.value };
    }
    return { ok: false, hint: "请填写你的 HTTPS / Tailscale Serve 域名并点击「应用」" };
  }
  // relay
  const relay = (remote.value.relayUrl || "").trim();
  if (!relay) return { ok: false, hint: "请填写你的自部署 Relay 地址并点击「应用」" };
  if (status.value?.relayStatus !== "connected") {
    return { ok: false, hint: `Relay 尚未就绪（当前状态：${status.value?.relayStatus || "未连接"}）` };
  }
  return { ok: true, hint: "通过你的自部署零知识盲转 Relay 连接（手机 5G 可用）", target: relay };
});

const activePair = computed(() => status.value?.activePair ?? null);
const pairRemainSec = computed(() => {
  if (!activePair.value) return 0;
  return Math.max(0, Math.ceil((activePair.value.expiresAt - nowMs.value) / 1000));
});

// The host owns the pairing link, so read the domain back off it instead of
// recomputing the rule here; an empty result means no code is active yet.
function hostOf(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  try {
    return new URL(trimmed.includes("://") ? trimmed : `https://${trimmed}`).host;
  } catch {
    return "";
  }
}

const pairLinkOrigin = computed(() => {
  const raw = activePair.value?.shareUrl || "";
  if (!raw) return "";
  try {
    const u = new URL(raw);
    return u.origin + (u.pathname === "/" ? "" : u.pathname.replace(/\/$/, ""));
  } catch {
    return "";
  }
});

// Compared by host: a bare domain, a pasted wss:// endpoint, or the same domain
// under a subpath all name one machine, and only a genuinely different origin
// means the host fell back to the LAN address.
const pairBaseIgnored = computed(() => {
  const wanted = hostOf(remote.value.webAppUrl || "");
  return !!activePair.value && !!wanted && hostOf(pairLinkOrigin.value) !== wanted;
});

// When a new pairing request arrives while the user is scrolled down in this pane
// (e.g. near Step 2 QR code), scroll the inline approval card smoothly into view.
watch(
  () => (status.value?.pendingPairs ?? []).map((p) => p.id).join(","),
  (nextIds, prevIds) => {
    if (!nextIds || nextIds === prevIds) return;
    void nextTick(() => {
      const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
      pendingSectionEl.value?.scrollIntoView({
        behavior: reduced ? "auto" : "smooth",
        block: "nearest",
      });
    });
  },
);

watch(
  () => activePair.value?.shareUrl || activePair.value?.payload || "",
  async (val) => {
    if (!val) {
      qrDataUrl.value = "";
      return;
    }
    try {
      qrDataUrl.value = await QRCode.toDataURL(val, {
        width: 280,
        margin: 3,
        errorCorrectionLevel: "L",
        color: { dark: "#000000", light: "#ffffff" },
      });
    } catch {
      qrDataUrl.value = "";
    }
  },
  { immediate: true },
);

onMounted(() => {
  void refreshRemoteStatus();
  if (remoteState.hosts.length > 0) {
    void refreshSavedHostsProbe();
  }
  tick = window.setInterval(() => {
    nowMs.value = Date.now();
  }, 1000);
});

async function refreshSavedHostsProbe() {
  if (probingHosts.value || remoteState.hosts.length === 0) return;
  probingHosts.value = true;
  try {
    await probeAllRemoteHosts();
  } finally {
    probingHosts.value = false;
  }
}

function savedHostDot(h: SavedRemoteHost): string {
  if (currentRemoteHost.value?.deviceId === h.deviceId) {
    if (remoteState.connStatus === "connected") return "bg-ok";
    if (remoteState.connStatus === "error") return "bg-err";
    return "bg-warn animate-pulse";
  }
  const p = remoteState.hostProbes[h.deviceId];
  if (p?.state === "online" || p?.state === "relay") return "bg-ok";
  if (p?.state === "checking") return "bg-warn animate-pulse";
  return "bg-ink-3 opacity-40";
}

function savedHostStatusText(h: SavedRemoteHost): string {
  if (currentRemoteHost.value?.deviceId === h.deviceId) {
    if (remoteState.connStatus === "connected") return remoteState.connRoute || "E2EE 已连接";
    if (remoteState.connStatus === "error") return remoteState.connError || "连接失败";
    return "连接中…";
  }
  const p = remoteState.hostProbes[h.deviceId];
  if (p?.state === "checking") return "检测中…";
  if (p?.state === "online") return p.latencyMs ? `在线 · ${p.latencyMs}ms` : "在线";
  if (p?.state === "relay") return p.latencyMs ? `Relay 可达 · ${p.latencyMs}ms` : "Relay 可达";
  if (p?.state === "offline") return "离线";
  return "未检测";
}

function formatShortRoute(url: string): string {
  try {
    const u = new URL(url);
    if (u.pathname.includes("/relay/client/")) return `Relay (${u.host})`;
    return u.host;
  } catch {
    return url;
  }
}

async function onSwitchMachine(deviceId: string | null) {
  switchingHostId.value = deviceId ?? "__local__";
  try {
    store.settingsOpen = false;
    await switchToRemoteHost(deviceId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    switchingHostId.value = null;
  }
}

function onAddMachine() {
  remoteState.pairModalOpen = true;
}

function onEditMachine(deviceId: string) {
  openEditRemoteHost(deviceId);
}

function onRemoveMachine(h: SavedRemoteHost) {
  const wasActive = remoteState.activeHostId === h.deviceId;
  removeSavedRemoteHost(h.deviceId);
  message.info(`已移除远程机器 ${h.deviceName}`);
  if (wasActive && canSwitchLocal.value) {
    store.settingsOpen = false;
    void switchToRemoteHost(null);
  }
}

onBeforeUnmount(() => {
  if (tick !== null) clearInterval(tick);
});

async function applyRemoteNow(patch?: Partial<RemoteSettings>, silent = false) {
  if (patch) Object.assign(remote.value, patch);
  busyToggle.value = true;
  try {
    await saveSettings({ ...props.local, bots: store.settings?.bots ?? [] });
    await refreshRemoteStatus();
    if (!silent) message.success("远程配置已生效");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busyToggle.value = false;
  }
}

async function onToggleEnabled(v: boolean) {
  await applyRemoteNow({ enabled: v }, true);
  message.success(v ? "已开启远程控制" : "已关闭远程控制");
}

async function onModeChange(val: string | number) {
  const next = val as RemoteAccessMode;
  remote.value.mode = next;
  if (next === "lan" && !remote.value.lanHost && lanHostOptions.value.length > 0) {
    remote.value.lanHost = lanHostOptions.value[0].value;
  }
  await applyRemoteNow({ mode: next }, true);
}

async function startPair() {
  if (!currentModeReady.value.ok) {
    message.warning(currentModeReady.value.hint);
    return;
  }
  busyPair.value = true;
  try {
    await applyRemoteNow(undefined, true);
    await api.remoteStartPair();
    await refreshRemoteStatus();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busyPair.value = false;
  }
}

async function cancelPair() {
  try {
    await api.remoteCancelPair();
    await refreshRemoteStatus();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function approvePair(id: string) {
  if (busyPairActionId.value) return;
  busyPairActionId.value = id;
  busyPairAction.value = "approve";
  try {
    await api.remoteApprovePair(id);
    message.success("已批准该设备远程访问");
    await refreshRemoteStatus();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busyPairActionId.value = null;
    busyPairAction.value = null;
  }
}

async function rejectPair(id: string) {
  if (busyPairActionId.value) return;
  busyPairActionId.value = id;
  busyPairAction.value = "reject";
  try {
    await api.remoteRejectPair(id);
    message.info("已拒绝配对请求");
    await refreshRemoteStatus();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busyPairActionId.value = null;
    busyPairAction.value = null;
  }
}

async function revokeClient(pubKey: string, name: string) {
  try {
    await api.remoteRevokeClient(pubKey);
    message.success(`已吊销 ${name} 的访问权限`);
    await refreshRemoteStatus();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function toggleTunnel() {
  busyTunnel.value = true;
  try {
    if (status.value?.tunnelStatus === "running" || status.value?.tunnelStatus === "starting") {
      await api.remoteStopTunnel();
      message.info("已停止临时隧道");
    } else {
      if (!status.value?.running) {
        await applyRemoteNow({ enabled: true }, true);
      }
      await api.remoteStartTunnel();
      message.success("正在启动 Cloudflare 临时公网隧道…");
    }
    await refreshRemoteStatus();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busyTunnel.value = false;
  }
}

async function copyText(text: string, label = "已复制") {
  try {
    await navigator.clipboard.writeText(text);
    message.success(label);
  } catch {
    message.error("复制失败");
  }
}

const WEBHOOK_PRESETS: { value: RemoteWebhookPreset; label: string; placeholder: string; secretHint?: string }[] = [
  { value: "bark", label: "Bark (iOS)", placeholder: "https://api.day.app/<your-key>/" },
  { value: "ntfy", label: "ntfy", placeholder: "https://ntfy.sh/<your-topic>", secretHint: "可选 Bearer Token" },
  { value: "feishu", label: "飞书机器人", placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/..." },
  { value: "dingtalk", label: "钉钉机器人", placeholder: "https://oapi.dingtalk.com/robot/send?access_token=..." },
  { value: "wecom", label: "企业微信", placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..." },
  {
    value: "telegram",
    label: "Telegram Bot",
    placeholder: "https://api.telegram.org/bot<TOKEN>/sendMessage",
    secretHint: "填写 chat_id",
  },
  { value: "custom", label: "自定义 JSON", placeholder: "https://example.com/webhook", secretHint: "可选 Bearer Token" },
];
const webhookPresetOptions = WEBHOOK_PRESETS.map((p) => ({ value: p.value, label: p.label }));

function presetMeta(preset: RemoteWebhookPreset) {
  return WEBHOOK_PRESETS.find((p) => p.value === preset) ?? WEBHOOK_PRESETS[0];
}

function addWebhook() {
  const list = remote.value.webhooks ?? [];
  list.push({
    id: `wh-${Date.now().toString(36)}`,
    name: "手机通知",
    preset: "bark",
    url: "",
    secret: "",
    enabled: true,
    onNeedYou: true,
    onTurnDone: true,
    includeDetails: false,
  });
  remote.value.webhooks = list;
}

function removeWebhook(idx: number) {
  remote.value.webhooks?.splice(idx, 1);
}

async function testWebhook(wh: RemoteWebhook) {
  testingWebhookId.value = wh.id;
  try {
    await api.remoteTestWebhook(wh);
    message.success("测试通知已发送");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    testingWebhookId.value = "";
  }
}

function formatTime(ms?: number): string {
  if (!ms) return "";
  return new Date(ms).toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
}
</script>

<template>
  <div class="flex flex-col gap-3.5">
    <!-- Client side: Connected Remote Machines (works in both Desktop App and Web, even when viewing a remote host) -->
    <section class="rounded-[12px] border border-solid border-line bg-hover px-3.5 py-3 flex flex-col gap-2.5">
      <div class="flex flex-col gap-1">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-2 min-w-0">
            <DesktopOutlined class="text-[14px] text-ink flex-none" />
            <span class="text-[13px] font-semibold text-ink truncate">
              已连接的远程机器 ({{ remoteState.hosts.length }})
            </span>
          </div>
          <div class="flex items-center gap-1.5 flex-none">
            <Button
              v-if="isViewingRemote && canSwitchLocal"
              size="small"
              :loading="switchingHostId === '__local__'"
              @click="onSwitchMachine(null)"
            >
              <template #icon><LaptopOutlined /></template>
              返回本机
            </Button>
            <Button
              v-if="remoteState.hosts.length > 0"
              size="small"
              :loading="probingHosts"
              @click="refreshSavedHostsProbe"
            >
              <template #icon><ReloadOutlined /></template>
              检测在线
            </Button>
            <Button size="small" type="primary" @click="onAddMachine">
              <template #icon><PlusOutlined /></template>
              添加机器
            </Button>
          </div>
        </div>
        <div class="text-[11.5px] text-ink-3">
          配对其他电脑或 Linux 服务器后，可在侧栏左下角随时切换运行。
        </div>
      </div>

      <div
        v-if="remoteState.hosts.length === 0"
        class="rounded-[9px] border border-dashed border-line bg-modal px-3 py-2.5 text-[12px] text-ink-3 leading-relaxed"
      >
        暂无已配对机器。点击右上角「添加机器」粘贴目标电脑的配对链接，或在无桌面 Linux 服务器运行
        <code class="font-mono text-ink-2">x-chat serve -pair</code>
        获取配对链接与一次性配对码。
      </div>

      <div v-else class="flex flex-col gap-1.5">
        <div
          v-for="h in remoteState.hosts"
          :key="h.deviceId"
          class="rounded-[10px] bg-modal border border-solid px-3 py-2.5 flex items-center gap-2.5 transition-colors"
          :class="currentRemoteHost?.deviceId === h.deviceId ? 'border-line-strong' : 'border-line'"
        >
          <span class="relative w-8 h-8 rounded-[8px] bg-hover border border-solid border-line grid place-items-center flex-none text-ink-2">
            <DesktopOutlined class="text-[14px]" />
            <span
              class="absolute -right-[2px] -bottom-[2px] w-[7px] h-[7px] rounded-full ring-[1.5px] ring-[var(--modal-bg)]"
              :class="savedHostDot(h)"
            />
          </span>
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2 min-w-0">
              <span class="text-[12.5px] font-medium text-ink truncate">{{ h.deviceName }}</span>
              <Tag v-if="currentRemoteHost?.deviceId === h.deviceId" color="green" class="!m-0 flex-none">当前运行</Tag>
              <code class="text-[10.5px] font-mono text-ink-3 flex-none hidden sm:inline">{{ h.fingerprint }}</code>
            </div>
            <div class="text-[11px] text-ink-3 mt-0.5 flex items-center gap-1.5 min-w-0">
              <span class="flex-none">{{ savedHostStatusText(h) }}</span>
              <span v-if="h.endpoints[0]?.url" class="opacity-40 flex-none">·</span>
              <code v-if="h.endpoints[0]?.url" class="font-mono truncate">{{ formatShortRoute(h.endpoints[0].url) }}</code>
              <span v-if="h.endpoints.length > 1" class="text-[10.5px] opacity-75 flex-none">
                +{{ h.endpoints.length - 1 }} 备用
              </span>
            </div>
          </div>
          <div class="flex items-center gap-1 flex-none">
            <Button
              v-if="currentRemoteHost?.deviceId !== h.deviceId"
              size="small"
              :loading="switchingHostId === h.deviceId"
              @click="onSwitchMachine(h.deviceId)"
            >
              切换
            </Button>
            <button
              type="button"
              class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-transparent bg-transparent text-ink-3 hover:bg-hover hover:border-line hover:text-ink cursor-pointer p-0 transition-colors"
              :aria-label="`编辑 ${h.deviceName}`"
              title="编辑名称与地址"
              @click="onEditMachine(h.deviceId)"
            >
              <EditOutlined class="text-[12.5px]" />
            </button>
            <button
              type="button"
              class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-transparent bg-transparent text-ink-3 hover:bg-err-soft hover:text-err cursor-pointer p-0 transition-colors"
              :aria-label="`移除 ${h.deviceName}`"
              title="移除此机器"
              @click="onRemoveMachine(h)"
            >
              <DeleteOutlined class="text-[12.5px]" />
            </button>
          </div>
        </div>
      </div>
    </section>

    <div
      v-if="isViewingRemote"
      class="rounded-[10px] border border-solid border-line bg-hover px-3.5 py-3 text-[12.5px] text-ink-2"
    >
      当前正在远程控制「{{ currentRemoteHost?.deviceName }}」。被控端的远程开关、配对审批、连接方式与设备吊销仅允许在该机器本地管理。
    </div>

    <!-- Master Switch -->
    <section class="rounded-[12px] border border-solid border-line bg-hover px-3.5 py-3 flex flex-col gap-2.5">
      <div class="flex items-center justify-between gap-3">
        <div class="min-w-0">
          <div class="flex items-center gap-2">
            <SafetyCertificateOutlined class="text-[14px] text-ink" />
            <span class="text-[13px] font-semibold text-ink">允许远程控制（E2EE）</span>
            <Tag v-if="status?.running" color="green" class="!m-0">运行中</Tag>
            <Tag v-else-if="remote.enabled && status?.error" color="red" class="!m-0">异常</Tag>
            <Tag v-else class="!m-0">已关闭</Tag>
          </div>
          <div class="text-[11.5px] text-ink-3 mt-0.5">
            零服务器端到端加密。已批准的设备等价于完全控制本机，请仅配对本人信任的设备。
          </div>
        </div>
        <Switch
          :checked="remote.enabled"
          :loading="busyToggle"
          :disabled="isViewingRemote"
          @change="(v) => onToggleEnabled(Boolean(v))"
        />
      </div>

      <div v-if="status?.error" class="text-[12px] text-err bg-err-soft rounded-[8px] px-2.5 py-1.5">
        {{ status.error }}
      </div>

      <div
        v-if="remote.enabled && status"
        class="flex items-center justify-between gap-2 text-[11.5px] pt-2 border-0 border-t border-solid border-line"
      >
        <div class="flex items-center gap-1.5 min-w-0">
          <span class="text-ink-3">本机指纹</span>
          <code class="font-mono text-ink font-medium">{{ status.fingerprint }}</code>
          <button
            type="button"
            class="border-0 bg-transparent text-ink-3 hover:text-ink cursor-pointer p-0.5"
            title="复制本机指纹"
            @click="copyText(status.fingerprint, '已复制本机指纹')"
          >
            <CopyOutlined />
          </button>
        </div>
        <div class="flex items-center gap-2 text-ink-3">
          <span>在线 <strong class="text-ink">{{ status.connectedClients }}</strong> 台</span>
          <button
            type="button"
            class="border-0 bg-transparent text-ink-3 hover:text-ink cursor-pointer p-0.5"
            title="刷新状态"
            @click="refreshRemoteStatus()"
          >
            <ReloadOutlined />
          </button>
        </div>
      </div>
    </section>

    <template v-if="remote.enabled && !isViewingRemote">
      <!-- Pending pairing approvals -->
      <section
        v-if="status?.pendingPairs?.length"
        ref="pendingSectionEl"
        class="rounded-[12px] border border-solid border-[color-mix(in_srgb,var(--warn)_28%,transparent)] bg-warn-soft p-3.5 flex flex-col gap-2.5"
      >
        <div class="flex items-center justify-between gap-2 flex-wrap">
          <div class="flex items-center gap-1.5 text-[12.5px] font-semibold text-ink">
            <SafetyCertificateOutlined class="text-warn text-[14px]" />
            <span>待确认的配对请求 ({{ status.pendingPairs.length }})</span>
          </div>
          <span class="text-[11px] text-ink-3">请与对方设备显示的指纹核对一致后再批准</span>
        </div>
        <div
          v-for="p in status.pendingPairs"
          :key="p.id"
          class="relative overflow-hidden rounded-[10px] bg-modal border border-solid border-line-strong flex flex-col"
        >
          <div class="px-3 py-2.5 flex items-center justify-between gap-3 flex-wrap">
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-1.5 min-w-0">
                <DesktopOutlined class="text-[12.5px] text-ink-3 flex-none" />
                <span class="text-[12.5px] font-medium text-ink truncate" :title="p.name">{{ p.name }}</span>
              </div>
              <div class="mt-1.5 flex items-center gap-2 flex-wrap">
                <span class="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-[7px] bg-warn-soft border border-solid border-[color-mix(in_srgb,var(--warn)_24%,transparent)] font-mono text-[12.5px] font-semibold tracking-[0.08em] text-ink selectable">
                  {{ p.fingerprint }}
                </span>
                <span class="text-[11px] text-ink-3 flex items-center gap-1.5">
                  <span class="font-mono tabular-nums text-warn">{{ formatPairRemaining(p.createdAt, nowMs) }}</span>
                  <span>后超时</span>
                  <template v-if="formatPairSource(p.remoteAddr)">
                    <span class="opacity-40" aria-hidden="true">·</span>
                    <span>{{ formatPairSource(p.remoteAddr) }}</span>
                  </template>
                </span>
              </div>
            </div>
            <div class="flex items-center gap-1.5 flex-none">
              <Button
                size="small"
                danger
                :loading="busyPairActionId === p.id && busyPairAction === 'reject'"
                :disabled="busyPairActionId === p.id"
                @click="rejectPair(p.id)"
              >
                <template #icon><CloseOutlined /></template>
                拒绝
              </Button>
              <Button
                size="small"
                type="primary"
                :loading="busyPairActionId === p.id && busyPairAction === 'approve'"
                :disabled="busyPairActionId === p.id"
                @click="approvePair(p.id)"
              >
                <template #icon><CheckOutlined /></template>
                批准接入
              </Button>
            </div>
          </div>
          <div class="h-[2px] w-full bg-line overflow-hidden" aria-hidden="true">
            <div
              class="h-full bg-warn transition-[width] duration-1000 linear"
              :style="{ width: `${Math.round(pairRemainingRatio(p.createdAt, nowMs) * 100)}%` }"
            />
          </div>
        </div>
      </section>

      <!-- Step 1: Choose Connection Mode -->
      <section class="rounded-[12px] border border-solid border-line bg-hover p-3.5 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-2 flex-wrap">
          <div class="text-[13px] font-semibold text-ink">1. 选择连接方式</div>
          <div class="overflow-x-auto max-w-full">
            <Segmented
              :value="remote.mode || 'lan'"
              size="small"
              :options="modeOptions"
              @change="onModeChange"
            />
          </div>
        </div>

        <!-- Mode: LAN -->
        <div v-if="(remote.mode || 'lan') === 'lan'" class="flex flex-col gap-2">
          <div class="flex items-center gap-2">
            <span class="text-[12px] text-ink-3 flex-none">局域网网卡</span>
            <Select
              v-if="lanHostOptions.length > 0"
              :value="remote.lanHost || lanHostOptions[0]?.value"
              size="small"
              class="flex-1"
              placeholder="选择局域网 IP"
              :options="lanHostOptions"
              @change="(v) => applyRemoteNow({ lanHost: String(v ?? '') }, true)"
            />
            <span v-else class="text-[12px] text-err">未检测到局域网 IP</span>
          </div>
          <div class="text-[11.5px] text-ink-3">
            手机连同一 Wi-Fi 即可扫码直连本机，零公网依赖、零证书警告，数据同样端到端加密。
          </div>
        </div>

        <!-- Mode: Cloudflare Quick Tunnel -->
        <div v-else-if="remote.mode === 'cloudflared'" class="flex flex-col gap-2">
          <div class="flex items-center justify-between gap-2 flex-wrap">
            <div class="flex items-center gap-2 min-w-0">
              <Tag
                :color="
                  status?.tunnelStatus === 'running'
                    ? 'green'
                    : status?.tunnelStatus === 'error'
                      ? 'red'
                      : status?.tunnelStatus === 'starting'
                        ? 'blue'
                        : 'default'
                "
                class="!m-0"
              >
                {{
                  status?.tunnelStatus === "running"
                    ? "隧道已就绪"
                    : status?.tunnelStatus === "starting"
                      ? "正在启动…"
                      : status?.tunnelStatus === "error"
                        ? "启动失败"
                        : "未启动"
                }}
              </Tag>
              <code v-if="status?.tunnelUrl" class="font-mono text-[11.5px] text-ink truncate">
                {{ status.tunnelUrl }}
              </code>
            </div>
            <Button
              size="small"
              :type="status?.tunnelStatus === 'running' ? 'default' : 'primary'"
              :loading="busyTunnel"
              @click="toggleTunnel"
            >
              {{ status?.tunnelStatus === "running" || status?.tunnelStatus === "starting" ? "停止隧道" : "启动临时隧道" }}
            </Button>
          </div>
          <div v-if="status?.tunnelError" class="text-[11.5px] text-err">{{ status.tunnelError }}</div>
          <div v-else class="text-[11.5px] text-ink-3">
            无需注册账号，生成免费临时公网 HTTPS 地址（需本机安装 <code class="font-mono">cloudflared</code>）。
          </div>
        </div>

        <!-- Mode: Custom HTTPS / Tailscale -->
        <div v-else-if="remote.mode === 'custom'" class="flex flex-col gap-2">
          <div class="flex items-center gap-2">
            <Input
              v-model:value="remote.customUrl"
              size="small"
              class="flex-1"
              placeholder="例如 https://my-mac.tail1234.ts.net 或 https://mac.example.com"
            />
            <Button size="small" type="primary" :loading="busyToggle" @click="applyRemoteNow()">应用</Button>
          </div>
          <div v-if="detectedTailscaleHTTPS" class="flex items-center gap-2 text-[11.5px] text-ink-2">
            <span>检测到本机 Tailscale HTTPS：</span>
            <button
              type="button"
              class="border-0 bg-transparent p-0 text-ink underline cursor-pointer font-mono text-[11.5px]"
              @click="applyRemoteNow({ customUrl: detectedTailscaleHTTPS.replace(/^wss:\/\//, 'https://').replace(/\/api\/remote\/ws$/, '') })"
            >
              一键填入
            </button>
          </div>
          <div v-else class="text-[11.5px] text-ink-3">
            填入你自己的固定公网 HTTPS 地址（Tailscale Serve、Cloudflare Named Tunnel、frp 或 Caddy 反代）。
            配对链接与审批直达链接默认跟着这个域名走（反代需同时转发本机内置的 Web 页面）；若要指向别的域名，在「2.
            扫码配对设备」里单独填写。
          </div>
        </div>

        <!-- Mode: Self-hosted Relay -->
        <div v-else class="flex flex-col gap-2">
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <Input
              v-model:value="remote.relayUrl"
              size="small"
              placeholder="wss://x-chat-relay.xxx.workers.dev"
            />
            <InputPassword v-model:value="remote.relayToken" size="small" placeholder="访问令牌（可选）" />
          </div>
          <div class="flex items-center justify-between gap-2">
            <div class="flex items-center gap-2 text-[11.5px]">
              <Tag
                :color="
                  status?.relayStatus === 'connected'
                    ? 'green'
                    : status?.relayStatus === 'error'
                      ? 'red'
                      : 'default'
                "
                class="!m-0"
              >
                {{ status?.relayStatus === "connected" ? "Relay 已连接" : status?.relayStatus || "未连接" }}
              </Tag>
              <span v-if="status?.relayError" class="text-err truncate">{{ status.relayError }}</span>
            </div>
            <Button size="small" type="primary" :loading="busyToggle" @click="applyRemoteNow()">连接 Relay</Button>
          </div>
        </div>
      </section>

      <!-- Step 2: Pair New Device -->
      <section class="rounded-[12px] border border-solid border-line bg-hover p-3.5 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-2">
          <div class="min-w-0">
            <div class="text-[13px] font-semibold text-ink">2. 扫码配对设备</div>
            <div class="text-[11.5px] text-ink-3 truncate mt-0.5">
              <span v-if="currentModeReady.ok && currentModeReady.target">
                当前入口：<code class="font-mono text-ink-2">{{ currentModeReady.target }}</code>
              </span>
              <span v-else class="text-warn">{{ currentModeReady.hint }}</span>
            </div>
          </div>
          <div class="flex items-center gap-1.5 flex-none">
            <Button v-if="activePair" size="small" @click="cancelPair">关闭</Button>
            <Button
              size="small"
              type="primary"
              :loading="busyPair"
              :disabled="!currentModeReady.ok"
              @click="startPair"
            >
              <template #icon><QrcodeOutlined /></template>
              {{ activePair ? "刷新二维码" : "生成配对二维码" }}
            </Button>
          </div>
        </div>

        <div class="flex flex-col gap-1 pt-2.5 border-0 border-t border-solid border-line">
          <div class="flex items-center gap-2">
            <span class="text-[11.5px] text-ink-3 flex-none">配对链接域名</span>
            <Input
              v-model:value="remote.webAppUrl"
              size="small"
              class="flex-1 min-w-0"
              placeholder="留空优先跟随「自定义 / Tailscale」地址，否则默认 https://antdv-next.github.io/x-chat/app"
            />
            <Button size="small" :loading="busyToggle" @click="applyRemoteNow()">应用</Button>
          </div>
          <div class="text-[11px] text-ink-3">
            填你自己的域名（缺协议按 https:// 处理），手机扫码打开与审批通知直达的都是它。
            <template v-if="pairLinkOrigin">
              当前链接：<code class="font-mono text-ink-2">{{ pairLinkOrigin }}</code>
            </template>
            <template v-else-if="!remote.webAppUrl?.trim()">
              默认官方地址：<code class="font-mono text-ink-2">https://antdv-next.github.io/x-chat/app</code>
            </template>
          </div>
        </div>

        <div v-if="activePair && pairRemainSec > 0" class="flex flex-wrap items-center gap-4 pt-1">
          <div
            v-if="qrDataUrl"
            class="p-2 rounded-[10px] border border-solid border-line flex-none"
            style="background: #ffffff"
          >
            <img :src="qrDataUrl" alt="配对二维码" class="block w-[196px] h-[196px]" />
          </div>
          <div class="flex-1 min-w-[190px] flex flex-col gap-2">
            <div class="flex items-center gap-2">
              <span class="text-[11.5px] text-ink-3">一次性配对码</span>
              <code class="text-[18px] font-mono font-bold tracking-[0.08em] text-ink">{{ activePair.code }}</code>
              <Tag class="!m-0">{{ Math.floor(pairRemainSec / 60) }}:{{ String(pairRemainSec % 60).padStart(2, "0") }}</Tag>
            </div>
            <div class="text-[11.5px] text-ink-3">
              手机扫码打开页面点击「配对并连接」，再回到本机点击「批准」即可。
            </div>
            <div v-if="pairBaseIgnored" class="text-[11px] text-warn">
              这条链接只有明文 ws:// 通道，浏览器不允许 https 页面连接它，所以域名仍落在 {{ pairLinkOrigin }}。切换到「自定义
              / Tailscale」并填好 HTTPS 地址后重新生成即可。
            </div>
            <div class="flex flex-wrap gap-2">
              <Button size="small" @click="copyText(activePair.shareUrl || activePair.payload, '已复制配对链接')">
                <template #icon><LinkOutlined /></template>
                复制配对链接
              </Button>
              <Button size="small" @click="copyText(activePair.code, '已复制配对码')">
                <template #icon><CopyOutlined /></template>
                复制配对码
              </Button>
            </div>
          </div>
        </div>
      </section>

      <!-- Step 3: Authorized Devices -->
      <section class="rounded-[12px] border border-solid border-line bg-hover p-3.5 flex flex-col gap-2">
        <div class="text-[13px] font-semibold text-ink">已授权设备 ({{ status?.authorizedClients?.length ?? 0 }})</div>
        <div v-if="!status?.authorizedClients?.length" class="text-[12px] text-ink-3">
          暂无已配对设备。
        </div>
        <div
          v-for="c in status?.authorizedClients ?? []"
          :key="c.pubKey"
          class="rounded-[9px] bg-modal border border-solid border-line px-3 py-2 flex items-center justify-between gap-2"
        >
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <span class="w-2 h-2 rounded-full flex-none" :class="c.online ? 'bg-ok' : 'bg-ink-3 opacity-40'" />
              <span class="text-[12.5px] font-medium text-ink truncate">{{ c.name }}</span>
              <code class="text-[11px] font-mono text-ink-3">{{ c.fingerprint }}</code>
            </div>
            <div class="text-[11px] text-ink-3 mt-0.5">
              配对于 {{ formatTime(c.pairedAt) }}
              <span v-if="c.lastSeenAt"> · 最近活跃 {{ formatTime(c.lastSeenAt) }}</span>
            </div>
          </div>
          <Button size="small" danger @click="revokeClient(c.pubKey, c.name)">吊销</Button>
        </div>
      </section>

      <!-- Collapsible Advanced & Notifications -->
      <section class="rounded-[12px] border border-solid border-line bg-hover overflow-hidden">
        <button
          type="button"
          class="w-full px-3.5 py-2.5 border-0 bg-transparent flex items-center justify-between text-left cursor-pointer text-[12.5px] font-medium text-ink-2 hover:text-ink"
          @click="advancedOpen = !advancedOpen"
        >
          <span class="flex items-center gap-1.5">
            <DownOutlined v-if="advancedOpen" class="text-[10px]" />
            <RightOutlined v-else class="text-[10px]" />
            高级设置与审批通知（设备名、端口、Webhook）
          </span>
          <Tag v-if="(remote.webhooks?.length ?? 0) > 0" class="!m-0">{{ remote.webhooks?.length }} 个通知</Tag>
        </button>

        <div v-if="advancedOpen" class="px-3.5 pb-3.5 pt-2 border-0 border-t border-solid border-line flex flex-col gap-3">
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <label class="flex flex-col gap-1">
              <span class="text-[11.5px] text-ink-3">设备显示名称</span>
              <Input v-model:value="remote.deviceName" size="small" :placeholder="status?.deviceName || '我的电脑'" />
            </label>
            <label class="flex flex-col gap-1">
              <span class="text-[11.5px] text-ink-3">本地监听地址</span>
              <Input v-model:value="remote.listenAddr" size="small" placeholder="0.0.0.0:4319" />
            </label>
          </div>

          <div class="flex flex-col gap-2 pt-1 border-0 border-t border-solid border-line">
            <div class="flex items-center justify-between gap-2">
              <div class="text-[12px] font-semibold text-ink">手机审批通知 Webhook（Bark / 飞书 / Telegram / ntfy）</div>
              <Button size="small" @click="addWebhook">
                <template #icon><PlusOutlined /></template>
                添加
              </Button>
            </div>

            <div
              v-for="(wh, idx) in remote.webhooks ?? []"
              :key="wh.id"
              class="rounded-[9px] bg-modal border border-solid border-line p-2.5 flex flex-col gap-2"
            >
              <div class="flex items-center gap-2">
                <Select
                  v-model:value="wh.preset"
                  size="small"
                  class="w-[130px] flex-none"
                  :options="webhookPresetOptions"
                />
                <Input v-model:value="wh.name" size="small" class="flex-1" placeholder="备注名称" />
                <Switch v-model:checked="wh.enabled" size="small" />
                <Button size="small" :loading="testingWebhookId === wh.id" :disabled="!wh.url" @click="testWebhook(wh)">
                  <template #icon><SendOutlined /></template>
                  测试
                </Button>
                <Button size="small" danger type="text" @click="removeWebhook(idx)">
                  <template #icon><DeleteOutlined /></template>
                </Button>
              </div>
              <Input v-model:value="wh.url" size="small" :placeholder="presetMeta(wh.preset).placeholder" />
              <Input
                v-if="presetMeta(wh.preset).secretHint"
                v-model:value="wh.secret"
                size="small"
                :placeholder="presetMeta(wh.preset).secretHint"
              />
              <div class="flex flex-wrap items-center gap-4 text-[11.5px] text-ink-2">
                <label class="flex items-center gap-1.5 cursor-pointer">
                  <Switch v-model:checked="wh.onNeedYou" size="small" />
                  <span>等待权限审批</span>
                </label>
                <label class="flex items-center gap-1.5 cursor-pointer">
                  <Switch v-model:checked="wh.onTurnDone" size="small" />
                  <span>任务完成</span>
                </label>
                <label class="flex items-center gap-1.5 cursor-pointer">
                  <Switch v-model:checked="wh.includeDetails" size="small" />
                  <span>包含详情（默认脱敏）</span>
                </label>
              </div>
            </div>
          </div>
        </div>
      </section>
    </template>
  </div>
</template>
