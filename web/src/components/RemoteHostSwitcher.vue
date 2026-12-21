<script setup lang="ts">
import {
  CheckOutlined,
  DeleteOutlined,
  DesktopOutlined,
  EditOutlined,
  LaptopOutlined,
  PlusOutlined,
  ReloadOutlined,
  SettingOutlined,
} from "@antdv-next/icons";
import { Popover, Tooltip, message } from "antdv-next";
import { computed, ref, watch } from "vue";
import { inApp } from "../api";
import {
  activeRemoteHost,
  openEditRemoteHost,
  probeAllRemoteHosts,
  remoteState,
  removeSavedRemoteHost,
} from "../remote/hosts";
import { store, switchToRemoteHost } from "../store";
import type { SavedRemoteHost } from "../types";

const open = ref(false);
const probing = ref(false);

const currentHost = computed(() => activeRemoteHost());
const showLocalHost = computed(() => inApp || remoteState.hasLocalHost);

const originMachineName = ref("");
watch(
  () => [
    currentHost.value,
    remoteState.localDeviceName,
    store.settings?.remote?.deviceName,
    store.remoteStatus?.deviceName,
    store.boot?.hostname,
  ] as const,
  ([remote, cachedName, customName, statusName, bootHost]) => {
    if (cachedName?.trim()) {
      originMachineName.value = cachedName.trim();
      return;
    }
    if (remote) return;
    const name = customName?.trim() || statusName?.trim() || bootHost?.trim() || "";
    if (name) originMachineName.value = name;
  },
  { immediate: true },
);

const localMachineName = computed(() => originMachineName.value || "本机");
const activeMachineName = computed(() => currentHost.value?.deviceName || localMachineName.value);

const statusDotClass = computed(() => {
  if (!currentHost.value) return "bg-ok";
  switch (remoteState.connStatus) {
    case "connected":
      return "bg-ok";
    case "connecting":
    case "reconnecting":
    case "waiting_approval":
      return "bg-warn animate-pulse";
    case "error":
      return "bg-err";
    default:
      return "bg-ink-3 opacity-50";
  }
});

const triggerClass = computed(() => {
  if (currentHost.value) {
    if (remoteState.connStatus === "error") {
      return "bg-err-soft border-[color-mix(in_srgb,var(--err)_28%,transparent)] text-ink";
    }
    if (remoteState.connStatus === "connected") {
      return "bg-ok-soft border-[color-mix(in_srgb,var(--ok)_24%,transparent)] text-ink";
    }
    return "bg-warn-soft border-[color-mix(in_srgb,var(--warn)_28%,transparent)] text-ink";
  }
  return open.value
    ? "bg-hover border-line text-ink"
    : "bg-transparent border-transparent text-ink-3 hover:bg-hover hover:border-line hover:text-ink";
});

const tooltipTitle = computed(() => {
  if (!currentHost.value) {
    const count = remoteState.hosts.length;
    return count > 0
      ? `当前运行：${localMachineName.value}（已配对 ${count} 台远程机器）`
      : `当前运行：${localMachineName.value} · 点击连接其他机器`;
  }
  const stateLabel =
    remoteState.connStatus === "connected"
      ? remoteState.connRoute || "E2EE 已加密"
      : remoteState.connStatus === "reconnecting"
        ? "重连中…"
        : remoteState.connStatus === "connecting"
          ? "加密握手中…"
          : remoteState.connStatus === "error"
            ? "连接失败"
            : "未连接";
  return `远程运行：${currentHost.value.deviceName} · ${stateLabel}`;
});

watch(open, (isOpen) => {
  if (isOpen && remoteState.hosts.length > 0) {
    void refreshProbes();
  }
});

async function refreshProbes() {
  if (probing.value || remoteState.hosts.length === 0) return;
  probing.value = true;
  try {
    await probeAllRemoteHosts();
  } finally {
    probing.value = false;
  }
}

function shortEndpoint(url: string): string {
  try {
    const u = new URL(url);
    if (u.pathname.includes("/relay/client/")) return `Relay · ${u.host}`;
    return u.host;
  } catch {
    return url;
  }
}

function hostDotClass(h: SavedRemoteHost): string {
  if (currentHost.value?.deviceId === h.deviceId) {
    return statusDotClass.value;
  }
  const probe = remoteState.hostProbes[h.deviceId];
  if (!probe) return "bg-ink-3 opacity-35";
  switch (probe.state) {
    case "online":
    case "relay":
      return "bg-ok";
    case "checking":
      return "bg-warn animate-pulse";
    case "offline":
      return "bg-ink-3 opacity-30";
    default:
      return "bg-ink-3 opacity-35";
  }
}

function hostSubtitle(h: SavedRemoteHost): string {
  if (currentHost.value?.deviceId === h.deviceId) {
    if (remoteState.connStatus === "connected") {
      return remoteState.connRoute || "E2EE 已连接";
    }
    if (remoteState.connStatus === "reconnecting") return "重连中…";
    if (remoteState.connStatus === "connecting") return "连接中…";
    if (remoteState.connStatus === "error") return "连接断开";
  }
  const probe = remoteState.hostProbes[h.deviceId];
  if (probe?.state === "checking") return "检测在线状态…";
  if (probe?.state === "online") {
    return probe.latencyMs ? `在线 · ${probe.latencyMs}ms` : "在线";
  }
  if (probe?.state === "relay") {
    return probe.latencyMs ? `Relay 可达 · ${probe.latencyMs}ms` : "Relay 可达";
  }
  if (probe?.state === "offline") return "离线或不可达";
  const first = h.endpoints[0];
  return first ? shortEndpoint(first.url) : h.fingerprint;
}

async function pickHost(deviceId: string | null) {
  open.value = false;
  if ((deviceId ?? null) === (currentHost.value?.deviceId ?? null)) return;
  try {
    await switchToRemoteHost(deviceId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function openPairModal() {
  open.value = false;
  remoteState.pairModalOpen = true;
}

function openRemoteSettings() {
  open.value = false;
  store.settingsTab = "remote";
  store.settingsOpen = true;
}

function editHost(deviceId: string) {
  open.value = false;
  openEditRemoteHost(deviceId);
}

function removeHost(deviceId: string, name: string) {
  const wasActive = remoteState.activeHostId === deviceId;
  removeSavedRemoteHost(deviceId);
  message.info(`已移除远程机器 ${name}`);
  if (wasActive && showLocalHost.value) {
    void switchToRemoteHost(null);
  }
}
</script>

<template>
  <Popover v-model:open="open" trigger="click" placement="topLeft" :arrow="false">
    <Tooltip :title="open ? '' : tooltipTitle" :mouse-enter-delay="0.35">
      <button
        type="button"
        class="relative inline-grid place-items-center w-7 h-7 p-0 rounded-[8px] border border-solid cursor-pointer transition-all duration-140 ease-xc active:scale-[0.94]"
        :class="triggerClass"
        :aria-label="`切换运行机器（当前：${activeMachineName}）`"
        :aria-expanded="open"
      >
        <DesktopOutlined v-if="currentHost" class="text-[14px]" aria-hidden="true" />
        <LaptopOutlined v-else class="text-[14px]" aria-hidden="true" />
        <span
          v-if="currentHost"
          class="absolute right-[3px] bottom-[3px] w-[6px] h-[6px] rounded-full ring-1 ring-[var(--modal-bg)]"
          :class="statusDotClass"
          aria-hidden="true"
        />
      </button>
    </Tooltip>

    <template #content>
      <div class="w-[258px] flex flex-col gap-1">
        <div class="px-1.5 pt-0.5 pb-1 flex items-center justify-between gap-2">
          <span class="text-[11px] font-semibold text-ink-3 tracking-[0.02em]">
            运行机器
          </span>
          <div class="flex items-center gap-0.5">
            <Tooltip v-if="remoteState.hosts.length > 0" title="刷新在线状态">
              <button
                type="button"
                class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 hover:bg-hover hover:text-ink cursor-pointer p-0 transition-colors"
                aria-label="刷新远程机器在线状态"
                @click="refreshProbes"
              >
                <ReloadOutlined class="text-[11px]" :spin="probing" />
              </button>
            </Tooltip>
            <Tooltip title="添加远程机器">
              <button
                type="button"
                class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 hover:bg-hover hover:text-ink cursor-pointer p-0 transition-colors"
                aria-label="添加远程机器"
                @click="openPairModal"
              >
                <PlusOutlined class="text-[11.5px]" />
              </button>
            </Tooltip>
          </div>
        </div>

        <button
          v-if="showLocalHost"
          type="button"
          class="w-full px-2 py-1.5 rounded-[9px] border-0 flex items-center gap-2.5 text-left cursor-pointer transition-colors"
          :class="!currentHost ? 'bg-active text-ink' : 'bg-transparent text-ink-2 hover:bg-hover'"
          @click="pickHost(null)"
        >
          <span class="relative w-7 h-7 rounded-[8px] bg-surface border border-solid border-line grid place-items-center flex-none text-ink">
            <LaptopOutlined class="text-[13px]" />
            <span class="absolute -right-[2px] -bottom-[2px] w-[7px] h-[7px] rounded-full bg-ok ring-[1.5px] ring-[var(--modal-bg)]" />
          </span>
          <div class="min-w-0 flex-1 leading-tight">
            <div class="text-[12.5px] font-medium text-ink truncate">{{ localMachineName }}</div>
            <div class="text-[10.5px] text-ink-3 mt-0.5">本机工作台</div>
          </div>
          <CheckOutlined v-if="!currentHost" class="text-[11.5px] text-ok flex-none mr-0.5" />
        </button>

        <div class="px-1.5 pt-2 pb-0.5 text-[10.5px] text-ink-3 flex items-center justify-between gap-1">
          <span>远程机器 ({{ remoteState.hosts.length }})</span>
          <span v-if="remoteState.hosts.length > 0" class="text-[10px] font-mono opacity-75">E2EE</span>
        </div>

        <div
          v-if="remoteState.hosts.length === 0"
          class="mx-0.5 rounded-[9px] border border-dashed border-line px-2.5 py-2.5 text-[11.5px] text-ink-3 leading-relaxed"
        >
          暂无已配对机器。可添加其他电脑或 Linux 服务器（<code class="font-mono text-ink-2">vane serve -pair</code>）随时切换运行。
        </div>

        <div v-else class="flex flex-col gap-0.5 max-h-[236px] overflow-y-auto">
          <div
            v-for="h in remoteState.hosts"
            :key="h.deviceId"
            class="group/host rounded-[9px] flex items-center gap-0.5 pr-1 transition-colors"
            :class="
              currentHost?.deviceId === h.deviceId
                ? 'bg-active text-ink'
                : 'text-ink-2 hover:bg-hover'
            "
          >
            <button
              type="button"
              class="flex-1 min-w-0 px-2 py-1.5 border-0 bg-transparent flex items-center gap-2.5 text-left cursor-pointer text-inherit"
              @click="pickHost(h.deviceId)"
            >
              <span class="relative w-7 h-7 rounded-[8px] bg-surface border border-solid border-line grid place-items-center flex-none text-ink-2">
                <DesktopOutlined class="text-[13px]" />
                <span
                  class="absolute -right-[2px] -bottom-[2px] w-[7px] h-[7px] rounded-full ring-[1.5px] ring-[var(--modal-bg)]"
                  :class="hostDotClass(h)"
                />
              </span>
              <div class="min-w-0 flex-1 leading-tight">
                <div class="text-[12.5px] truncate" :class="currentHost?.deviceId === h.deviceId ? 'font-medium text-ink' : 'text-ink'">
                  {{ h.deviceName }}
                </div>
                <div class="text-[10.5px] text-ink-3 truncate mt-0.5">{{ hostSubtitle(h) }}</div>
              </div>
              <CheckOutlined v-if="currentHost?.deviceId === h.deviceId" class="text-[11.5px] text-ok flex-none" />
            </button>

            <div class="flex items-center gap-0.5 flex-none opacity-0 group-hover/host:opacity-100 group-focus-within/host:opacity-100 transition-opacity duration-120">
              <Tooltip title="编辑名称与地址">
                <button
                  type="button"
                  class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 hover:bg-active hover:text-ink cursor-pointer p-0"
                  :aria-label="`编辑 ${h.deviceName}`"
                  @click="editHost(h.deviceId)"
                >
                  <EditOutlined class="text-[11px]" />
                </button>
              </Tooltip>
              <Tooltip title="移除此机器">
                <button
                  type="button"
                  class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 bg-transparent text-ink-3 hover:bg-err-soft hover:text-err cursor-pointer p-0"
                  :aria-label="`移除 ${h.deviceName}`"
                  @click="removeHost(h.deviceId, h.deviceName)"
                >
                  <DeleteOutlined class="text-[11px]" />
                </button>
              </Tooltip>
            </div>
          </div>
        </div>

        <div class="border-0 border-t border-solid border-line mt-1 pt-1 flex items-center gap-1">
          <button
            type="button"
            class="flex-1 px-2 py-1.5 rounded-[7px] border-0 bg-transparent hover:bg-hover text-ink text-[12px] flex items-center gap-1.5 cursor-pointer transition-colors"
            @click="openPairModal"
          >
            <PlusOutlined class="text-[11.5px] text-ink-2" />
            <span>添加远程机器…</span>
          </button>
          <Tooltip title="远程控制设置">
            <button
              type="button"
              class="inline-grid place-items-center w-7 h-7 rounded-[7px] border-0 bg-transparent hover:bg-hover text-ink-3 hover:text-ink cursor-pointer p-0 flex-none transition-colors"
              aria-label="打开远程控制设置"
              @click="openRemoteSettings"
            >
              <SettingOutlined class="text-[12.5px]" />
            </button>
          </Tooltip>
        </div>
      </div>
    </template>
  </Popover>
</template>
