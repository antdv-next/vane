<script setup lang="ts">
import { CopyOutlined, DeleteOutlined, KeyOutlined, PlusOutlined, RobotOutlined } from "@antdv-next/icons";
import { App, Button, Checkbox, Input, InputNumber, Modal, Select, Switch, Tag, message } from "antdv-next";
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import {
  agentAdmin,
  type AgentAccessPolicy,
  type AgentAccessStatus,
  type AgentCredentialInfo,
  type CreatedAgentCredential,
} from "../agentAdmin";
import { api } from "../api";
import { refreshRemoteStatus, store } from "../store";
import type { Settings } from "../types";

const props = defineProps<{ local: Settings }>();
const { modal } = App.useApp();

const status = ref<AgentAccessStatus | null>(null);
const loadError = ref("");
const busy = ref(false);
const created = ref<CreatedAgentCredential | null>(null);
const newName = ref("");
const newLifeDays = ref(90);
let timer: ReturnType<typeof setInterval> | null = null;

const policy = computed(() => status.value?.policy);
// Typed values are saved on blur, not on every keystroke.
const limits = reactive({ maxConcurrentTasks: 0 as number | null, maxSubmitsPerMinute: 0 as number | null });
watch(
  () => [policy.value?.maxConcurrentTasks, policy.value?.maxSubmitsPerMinute],
  () => resetLimits(),
);

function resetLimits() {
  limits.maxConcurrentTasks = policy.value?.maxConcurrentTasks ?? null;
  limits.maxSubmitsPerMinute = policy.value?.maxSubmitsPerMinute ?? null;
}

const agents = computed(() => {
  const list = store.agents.filter((a) => !a.disabled).map((a) => ({ id: a.id, name: a.name }));
  // Keep an allowed agent visible after it was removed, so it can be unchecked.
  for (const id of policy.value?.allowedAgentIds ?? []) {
    if (!list.some((a) => a.id === id)) list.push({ id, name: id });
  }
  return list;
});
const activeCount = computed(() => (status.value?.credentials ?? []).filter((c) => credentialState(c).active).length);

const modeOptions = [
  { value: "passthrough", label: "交给凭证持有方审批（默认）" },
  { value: "auto", label: "本机自动批准" },
];
const lifeOptions = [
  { value: 30, label: "30 天" },
  { value: 90, label: "90 天" },
  { value: 365, label: "1 年" },
  { value: 0, label: "永不过期" },
];

function errorText(e: unknown) {
  return e instanceof Error ? e.message : String(e);
}

async function load() {
  try {
    status.value = await agentAdmin.status();
    loadError.value = "";
  } catch (e) {
    loadError.value = errorText(e);
  }
}

/** Runs one change at a time and shows what the host actually stored. */
async function run(action: () => Promise<AgentAccessStatus>, done = ""): Promise<boolean> {
  if (busy.value) return false;
  busy.value = true;
  try {
    status.value = await action();
    if (done) message.success(done);
    return true;
  } catch (e) {
    message.error(errorText(e));
    await load();
    return false;
  } finally {
    busy.value = false;
  }
}

function save(patch: Partial<AgentAccessPolicy>, done = "") {
  const current = policy.value;
  if (!current) return Promise.resolve(false);
  return run(() => agentAdmin.savePolicy({ ...current, ...patch }), done);
}

async function enableRemote() {
  if (await run(() => agentAdmin.enableRemote(), "已开启远程控制")) {
    // The dialog edits a copy; without this its Save button would switch it off again.
    if (props.local.remote) props.local.remote.enabled = true;
    void refreshRemoteStatus();
  }
}

function toggleEnabled(on: boolean) {
  if (!on || status.value?.remoteEnabled) {
    void save({ enabled: on }, on ? "已开启 Agent 接入" : "已关闭 Agent 接入，所有连接已断开");
    return;
  }
  modal.confirm({
    title: "同时开启远程控制？",
    content: "Agent 接入使用远程控制的监听端口和中继，需要先开启远程控制。",
    okText: "一起开启",
    cancelText: "取消",
    onOk: async () => {
      await enableRemote();
      if (status.value?.remoteEnabled) await save({ enabled: true }, "已开启 Agent 接入");
    },
  });
}

function changeMode(mode: string) {
  if (mode !== "auto") {
    void save({ permissionMode: mode });
    return;
  }
  modal.confirm({
    title: "改为本机自动批准？",
    content: "外部任务中的命令和文件修改将不再经过任何人确认。",
    okText: "确认",
    okType: "danger",
    cancelText: "取消",
    onOk: () => save({ permissionMode: mode }),
  });
}

async function addRoot() {
  try {
    const dir = await api.pickFolder();
    if (dir) await save({ allowRoots: [...(policy.value?.allowRoots ?? []), dir] });
  } catch (e) {
    message.error(errorText(e));
  }
}

function removeRoot(dir: string) {
  void save({ allowRoots: (policy.value?.allowRoots ?? []).filter((d) => d !== dir) });
}

function toggleAgent(id: string, on: boolean) {
  const rest = (policy.value?.allowedAgentIds ?? []).filter((a) => a !== id);
  void save({ allowedAgentIds: on ? [...rest, id] : rest });
}

async function saveLimit(key: "maxConcurrentTasks" | "maxSubmitsPerMinute") {
  const value = limits[key];
  if (value !== policy.value?.[key] && typeof value === "number") await save({ [key]: value });
  resetLimits();
}

async function createCredential() {
  if (busy.value) return;
  busy.value = true;
  try {
    const expiresAt = newLifeDays.value > 0 ? Date.now() + newLifeDays.value * 86_400_000 : 0;
    created.value = await agentAdmin.createCredential(newName.value, expiresAt);
    newName.value = "";
    await load();
  } catch (e) {
    message.error(errorText(e));
  } finally {
    busy.value = false;
  }
}

function revoke(c: AgentCredentialInfo) {
  modal.confirm({
    title: `吊销「${c.name}」？`,
    content: "使用这个凭证的连接会立即断开，且无法恢复。",
    okText: "吊销",
    okType: "danger",
    cancelText: "取消",
    onOk: () => run(() => agentAdmin.revokeCredential(c.credentialId), "凭证已吊销"),
  });
}

function revokeAll() {
  modal.confirm({
    title: "吊销全部凭证？",
    content: "所有外部 Agent 会立即断开，需要重新生成凭证才能接入。",
    okText: "全部吊销",
    okType: "danger",
    cancelText: "取消",
    onOk: () => run(() => agentAdmin.revokeAll(), "已吊销全部凭证"),
  });
}

function resetAccess() {
  modal.confirm({
    title: "清空 Agent 接入配置？",
    content: "允许的目录、Agent 和全部凭证都会被清除。",
    okText: "清空",
    okType: "danger",
    cancelText: "取消",
    onOk: () => run(() => agentAdmin.resetAccess(), "已清空"),
  });
}

function formatDate(ms: number) {
  return new Date(ms).toLocaleString("zh-CN", { dateStyle: "medium", timeStyle: "short" });
}

function credentialState(c: AgentCredentialInfo): { active: boolean; text: string } {
  if (c.revokedAt) return { active: false, text: "已吊销" };
  if (c.expiresAt && c.expiresAt <= Date.now()) return { active: false, text: "已过期" };
  return { active: true, text: c.connections > 0 ? `${c.connections} 个连接` : "可用" };
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    message.success("已复制");
  } catch {
    message.error("复制失败");
  }
}

onMounted(() => {
  void load();
  // Connection counts and expiry change without any push.
  timer = setInterval(() => {
    if (!busy.value) void load();
  }, 5000);
});
onBeforeUnmount(() => {
  if (timer) clearInterval(timer);
});
</script>

<template>
  <div class="flex flex-col gap-3.5">
    <div v-if="loadError" class="text-[12px] text-err bg-err-soft rounded-[8px] px-2.5 py-1.5">{{ loadError }}</div>

    <template v-if="status && policy">
      <section
        v-if="status.needsReview"
        class="rounded-[12px] bg-warn-soft px-3.5 py-3 flex flex-col gap-2 text-[12.5px] text-ink"
      >
        <div class="font-semibold text-warn">配置文件在 Vane 之外被修改过，Agent 接入已停用</div>
        <div class="text-ink-2 leading-relaxed">
          请核对下面的目录、Agent 和凭证。如果有不认识的内容，请吊销对应凭证或直接清空。确认后仍需手动开启。
        </div>
        <div class="flex gap-2">
          <Button size="small" :loading="busy" @click="run(() => agentAdmin.confirmReview(), '已确认')">内容无误</Button>
          <Button size="small" danger :disabled="busy" @click="resetAccess">清空配置</Button>
        </div>
      </section>

      <section class="rounded-[12px] border border-solid border-line bg-hover px-3.5 py-3 flex flex-col gap-2">
        <div class="flex items-center justify-between gap-3">
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <RobotOutlined class="text-[14px] text-ink" />
              <span class="text-[13px] font-semibold text-ink">允许外部 Agent 接入</span>
            </div>
            <div class="text-[11.5px] text-ink-3 mt-0.5 leading-relaxed">
              外部 Agent 凭凭证连接本机。当前版本只支持连接和凭证校验，任务执行会在后续版本开放。
            </div>
          </div>
          <Switch
            :checked="policy.enabled && !status.needsReview"
            :loading="busy"
            :disabled="status.needsReview"
            aria-label="允许外部 Agent 接入"
            @change="(v) => toggleEnabled(Boolean(v))"
          />
        </div>
        <div
          v-if="policy.enabled && !status.remoteEnabled"
          class="flex items-center justify-between gap-2 text-[12px] text-warn bg-warn-soft rounded-[8px] px-2.5 py-1.5"
        >
          <span>远程控制未开启，外部 Agent 暂时无法连接。</span>
          <Button size="small" :loading="busy" @click="enableRemote">开启远程控制</Button>
        </div>
      </section>

      <section class="rounded-[12px] border border-solid border-line bg-hover px-3.5 py-3 flex flex-col gap-3">
        <div class="flex flex-col gap-1.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[13px] font-semibold text-ink">允许的工作目录</span>
            <Button size="small" :disabled="busy || status.needsReview" @click="addRoot">
              <template #icon><PlusOutlined /></template>
              添加目录
            </Button>
          </div>
          <div class="text-[11.5px] text-ink-3 leading-relaxed">
            只限制任务从哪里启动，不是系统沙箱：任务中的命令仍以你的用户权限运行，可以访问其他目录。
          </div>
          <div v-if="policy.allowRoots.length === 0" class="text-[12px] text-ink-3">尚未添加，所有任务都会被拒绝。</div>
          <div
            v-for="dir in policy.allowRoots"
            :key="dir"
            class="flex items-center gap-2 rounded-[8px] bg-modal border border-solid border-line px-2.5 py-1"
          >
            <code class="flex-1 min-w-0 truncate font-mono text-[12px] text-ink" :title="dir">{{ dir }}</code>
            <Button
              size="small"
              type="text"
              danger
              :disabled="busy || status.needsReview"
              :aria-label="`移除 ${dir}`"
              @click="removeRoot(dir)"
            >
              <template #icon><DeleteOutlined /></template>
            </Button>
          </div>
        </div>

        <div class="flex flex-col gap-1.5">
          <span class="text-[13px] font-semibold text-ink">允许使用的 Agent</span>
          <div class="flex flex-wrap gap-x-4 gap-y-1.5">
            <Checkbox
              v-for="a in agents"
              :key="a.id"
              :checked="policy.allowedAgentIds.includes(a.id)"
              :disabled="busy || status.needsReview"
              @change="(e) => toggleAgent(a.id, Boolean(e.target.checked))"
            >
              {{ a.name }}
              <span v-if="status.fullAccessAgentIds.includes(a.id)" class="text-[11px] text-ink-3">（仅自动批准）</span>
            </Checkbox>
          </div>
        </div>

        <div class="flex flex-col gap-1.5">
          <span class="text-[13px] font-semibold text-ink">权限审批</span>
          <Select
            :value="policy.permissionMode"
            :options="modeOptions"
            :disabled="busy || status.needsReview"
            size="small"
            class="w-[260px]"
            @change="(v) => changeMode(String(v))"
          />
          <div class="text-[11.5px] leading-relaxed" :class="policy.permissionMode === 'auto' ? 'text-err' : 'text-warn'">
            <template v-if="policy.permissionMode === 'auto'">外部任务的所有操作都会自动批准，没有人确认。</template>
            <template v-else>持有凭证的一方可以批准外部任务执行命令和操作，请只把凭证交给信任的对象。</template>
          </div>
        </div>

        <div class="flex flex-wrap gap-4 text-[12px] text-ink-2">
          <label class="flex items-center gap-2">
            最大并发任务
            <InputNumber
              v-model:value="limits.maxConcurrentTasks"
              :min="1"
              :max="100"
              :precision="0"
              :disabled="busy || status.needsReview"
              size="small"
              class="w-[72px]"
              @blur="saveLimit('maxConcurrentTasks')"
            />
          </label>
          <label class="flex items-center gap-2">
            每分钟最多提交
            <InputNumber
              v-model:value="limits.maxSubmitsPerMinute"
              :min="1"
              :max="600"
              :precision="0"
              :disabled="busy || status.needsReview"
              size="small"
              class="w-[72px]"
              @blur="saveLimit('maxSubmitsPerMinute')"
            />
          </label>
        </div>
      </section>

      <section class="rounded-[12px] border border-solid border-line bg-hover px-3.5 py-3 flex flex-col gap-2.5">
        <div class="flex items-center justify-between gap-2">
          <span class="text-[13px] font-semibold text-ink">凭证</span>
          <Button size="small" danger :disabled="busy || activeCount === 0" @click="revokeAll">全部吊销</Button>
        </div>
        <div class="text-[11.5px] text-ink-3 leading-relaxed">
          凭证只能在这里生成。本机上的程序与 Vane 使用同一个系统用户，理论上仍能改写配置文件；Vane
          会在下次启动时检查并停用接入，但无法完全防止。
        </div>
        <div class="flex gap-2">
          <Input
            v-model:value="newName"
            size="small"
            :maxlength="60"
            placeholder="名称，例如：CI 服务器"
            aria-label="凭证名称"
            class="flex-1"
          />
          <Select v-model:value="newLifeDays" :options="lifeOptions" size="small" class="w-[110px]" aria-label="有效期" />
          <Button
            size="small"
            type="primary"
            :loading="busy"
            :disabled="!newName.trim() || status.needsReview"
            @click="createCredential"
          >
            <template #icon><KeyOutlined /></template>
            生成凭证
          </Button>
        </div>
        <div v-if="status.credentials.length === 0" class="text-[12px] text-ink-3">还没有凭证。</div>
        <div
          v-for="c in status.credentials"
          :key="c.credentialId"
          class="flex items-center gap-2.5 rounded-[8px] bg-modal border border-solid border-line px-2.5 py-1.5"
        >
          <div class="flex-1 min-w-0">
            <div class="text-[12.5px] text-ink truncate">{{ c.name }}</div>
            <div class="text-[11px] text-ink-3 truncate">
              {{ formatDate(c.createdAt) }} 生成 · {{ c.expiresAt ? `${formatDate(c.expiresAt)} 过期` : "永不过期" }}
            </div>
          </div>
          <Tag :color="credentialState(c).active ? 'green' : undefined" class="!m-0">{{ credentialState(c).text }}</Tag>
          <Button v-if="credentialState(c).active" size="small" type="text" danger :disabled="busy" @click="revoke(c)">
            吊销
          </Button>
        </div>
      </section>
    </template>

    <Modal
      :open="Boolean(created)"
      :title="`凭证「${created?.credential.name ?? ''}」已生成`"
      :width="520"
      :mask-closable="false"
      :footer="null"
      centered
      @cancel="created = null"
    >
      <div v-if="created" class="flex flex-col gap-3 text-[12.5px]">
        <div class="text-warn">凭证只显示这一次，关闭后无法再查看，请立即保存。</div>
        <div
          v-for="row in [
            { label: '凭证（VANE_TOKEN）', values: [created.token] },
            { label: '主机公钥（hostPubKey）', values: [created.hostPubKey] },
            { label: '连接地址', values: created.endpoints.map((e) => e.url) },
          ]"
          :key="row.label"
          class="flex flex-col gap-1"
        >
          <span class="text-ink-3">{{ row.label }}</span>
          <span v-if="row.values.length === 0" class="text-ink-3">暂无，请先开启远程控制。</span>
          <div v-for="v in row.values" :key="v" class="flex items-center gap-2">
            <code class="flex-1 min-w-0 break-all font-mono text-ink bg-hover rounded-[6px] px-2 py-1">{{ v }}</code>
            <Button size="small" type="text" :aria-label="`复制${row.label}`" @click="copyText(v)">
              <template #icon><CopyOutlined /></template>
            </Button>
          </div>
        </div>
        <Button type="primary" class="self-end" @click="created = null">已保存</Button>
      </div>
    </Modal>
  </div>
</template>
