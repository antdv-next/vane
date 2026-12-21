<script setup lang="ts">
import { LinkOutlined, SafetyCertificateOutlined } from "@antdv-next/icons";
import { Button, Input, Modal, Segmented, Tag, message } from "antdv-next";
import { computed, onMounted, ref, watch } from "vue";
import { b64uDecode, parsePairInput, remoteFingerprint } from "../remote/crypto";
import {
  ensureClientFingerprint,
  pairWithManualEndpoint,
  pairWithRemotePayload,
  remoteState,
} from "../remote/hosts";
import { completeRemotePairing } from "../store";
import type { RemotePairPayload } from "../types";

const props = defineProps<{ open: boolean }>();
const emit = defineEmits<{ "update:open": [boolean] }>();
const InputTextArea = Input.TextArea;
const waitingApproval = computed(() => remoteState.pairingStatus === "waiting_approval");
const clientFP = computed(() => remoteState.clientFingerprint);

const mode = ref<"payload" | "manual">("payload");
const rawInput = ref("");
const manualAddr = ref("");
const manualCode = ref("");
const manualPubKey = ref("");
const busy = ref(false);
const errorMsg = ref("");
const parsedFP = ref("");

const parsedPayload = computed<RemotePairPayload | null>(() => {
  if (remoteState.pendingURLPair && !rawInput.value.trim()) {
    return remoteState.pendingURLPair;
  }
  return parsePairInput(rawInput.value);
});

watch(
  parsedPayload,
  async (pp) => {
    if (!pp?.hostPubKey) {
      parsedFP.value = "";
      return;
    }
    try {
      parsedFP.value = await remoteFingerprint(b64uDecode(pp.hostPubKey));
    } catch {
      parsedFP.value = "";
    }
  },
  { immediate: true },
);

watch(
  () => props.open,
  (open) => {
    if (open) {
      errorMsg.value = "";
      void ensureClientFingerprint();
      if (remoteState.pendingURLPair) {
        mode.value = "payload";
      }
    }
  },
  { immediate: true },
);

onMounted(() => {
  void ensureClientFingerprint();
});

async function submit() {
  busy.value = true;
  errorMsg.value = "";
  try {
    if (mode.value === "payload") {
      const pp = parsedPayload.value;
      if (!pp) {
        throw new Error("请粘贴桌面端生成的配对链接或配对载荷");
      }
      await pairWithRemotePayload(pp);
    } else {
      if (!manualAddr.value.trim() || !manualCode.value.trim()) {
        throw new Error("请填写远程桌面地址和 8 位配对码");
      }
      await pairWithManualEndpoint(manualAddr.value, manualCode.value, manualPubKey.value);
    }
    await completeRemotePairing();
    message.success("配对成功，已建立端到端加密连接");
    rawInput.value = "";
    manualCode.value = "";
    emit("update:open", false);
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}

function close() {
  if (busy.value) return;
  remoteState.pendingURLPair = null;
  remoteState.pairingStatus = "idle";
  emit("update:open", false);
}
</script>

<template>
  <Modal
    :open="props.open"
    :width="500"
    :footer="null"
    title="连接远程机器（E2EE）"
    centered
    @cancel="close"
  >
    <div class="flex flex-col gap-3.5 pt-1">
      <div class="flex items-center justify-between gap-2">
        <Segmented
          v-model:value="mode"
          size="small"
          :options="[
            { label: '配对链接 / 载荷', value: 'payload' },
            { label: '手动地址 + 配对码', value: 'manual' },
          ]"
        />
        <span v-if="remoteState.clientFingerprint" class="text-[11px] text-ink-3 font-mono">
          本端指纹 {{ remoteState.clientFingerprint }}
        </span>
      </div>

      <template v-if="mode === 'payload'">
        <div v-if="!remoteState.pendingURLPair" class="flex flex-col gap-2">
          <label for="pair-payload-input" class="text-[12px] font-medium text-ink-2">
            粘贴配对链接或载荷
          </label>
          <InputTextArea
            id="pair-payload-input"
            v-model:value="rawInput"
            :rows="3"
            class="font-mono text-[12px]"
            placeholder="https://.../?pair=eyJ2Ijox... 或 http://192.168.x.x:4319/?pair=..."
          />
          <div class="rounded-[9px] border border-solid border-line bg-hover px-3 py-2 text-[11.5px] text-ink-3 flex flex-col gap-1">
            <div>
              <span class="text-ink-2 font-medium">桌面端：</span>
              目标电脑打开「设置 → 远程控制」生成二维码后点击「复制配对链接」
            </div>
            <div>
              <span class="text-ink-2 font-medium">Linux 服务器：</span>
              运行 <code class="font-mono text-ink-2">vane serve -pair</code> 复制终端输出的配对链接
            </div>
          </div>
        </div>

        <div
          v-if="parsedPayload"
          class="rounded-[10px] border border-solid border-line bg-hover p-3 flex flex-col gap-2"
        >
          <div class="flex items-center justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0">
              <SafetyCertificateOutlined class="text-ok text-[15px] flex-none" />
              <span class="text-[13px] font-semibold text-ink truncate">{{ parsedPayload.deviceName }}</span>
            </div>
            <Tag color="green" class="!m-0">配对码 {{ parsedPayload.pairCode }}</Tag>
          </div>
          <div class="text-[11.5px] text-ink-3 font-mono">主机指纹: {{ parsedFP || parsedPayload.hostPubKey.slice(0, 16) }}</div>
          <div class="flex flex-wrap gap-1.5">
            <Tag v-for="ep in parsedPayload.endpoints" :key="ep.url" class="!m-0">
              {{ ep.label || ep.kind }}
            </Tag>
          </div>
        </div>
      </template>

      <template v-else>
        <div class="flex flex-col gap-1">
          <label for="pair-manual-addr" class="text-[12px] text-ink-2">
            远程地址（局域网 IP / Tailscale / Cloudflare 隧道 / Relay）
          </label>
          <Input
            id="pair-manual-addr"
            v-model:value="manualAddr"
            placeholder="例如 192.168.1.50:4319、100.64.x.x:4319 或 https://xxx.trycloudflare.com"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label for="pair-manual-code" class="text-[12px] text-ink-2">8 位配对码</label>
          <Input id="pair-manual-code" v-model:value="manualCode" placeholder="例如 ABCD-EFGH" />
        </div>
        <div class="flex flex-col gap-1">
          <label for="pair-manual-pubkey" class="text-[11.5px] text-ink-3">
            主机公钥（可选，用于严格锁定防中间人）
          </label>
          <Input id="pair-manual-pubkey" v-model:value="manualPubKey" placeholder="留空则首次信任并锁定" />
        </div>
      </template>

      <div
        v-if="waitingApproval"
        role="status"
        aria-live="polite"
        class="rounded-[10px] border border-solid border-line bg-warn-soft px-3.5 py-2.5 text-[12.5px] text-ink flex flex-col gap-1"
      >
        <div class="font-semibold">等待目标机器批准授权…</div>
        <div class="text-[11.5px] text-ink-2">
          请在目标机器的桌面端或终端核对本端指纹
          <code class="font-mono font-semibold">{{ clientFP }}</code>
          后点击批准（或终端输入 <code class="font-mono font-semibold">y</code>）。
        </div>
      </div>

      <div v-if="errorMsg" role="alert" class="rounded-[8px] bg-err-soft text-err px-3 py-2 text-[12px]">
        {{ errorMsg }}
      </div>

      <div class="flex items-center justify-end gap-2 pt-1">
        <Button :disabled="busy" @click="close">取消</Button>
        <Button type="primary" :loading="busy" @click="submit">
          <template #icon><LinkOutlined /></template>
          {{ waitingApproval ? "等待目标机器确认…" : "配对并连接" }}
        </Button>
      </div>
    </div>
  </Modal>
</template>
