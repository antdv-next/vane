<script setup lang="ts">
import {
  CopyOutlined,
  DeleteOutlined,
  FolderOpenOutlined,
  KeyOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  WarningOutlined,
} from "@antdv-next/icons";
import { Alert, Button, Checkbox, Input, InputNumber, Modal, Radio, RadioGroup, Select, Switch, Tag, message } from "antdv-next";
import { computed, onMounted, ref } from "vue";
import { agentAdmin, api, isLocalDesktopAgentAdminAvailable } from "../api";
import { refreshRemoteStatus, store } from "../store";
import type { AgentAccessPolicy, AgentAccessStatus, AgentCredentialCreateResult } from "../types";

const loading = ref(false);
const saving = ref(false);
const creating = ref(false);
const confirmingId = ref("");
const revokingId = ref("");
const revokingAll = ref(false);
const status = ref<AgentAccessStatus | null>(null);

const draft = ref<AgentAccessPolicy>({
  enabled: false,
  allowRoots: [],
  allowedAgentIds: [],
  permissionMode: "passthrough",
  maxConcurrentTasks: 10,
  maxSubmitsPerMinute: 30,
});

const manualRoot = ref("");
const newCredName = ref("");
const newCredTtlHours = ref<number>(0);
const createdResult = ref<AgentCredentialCreateResult | null>(null);

const canManage = computed(() => isLocalDesktopAgentAdminAvailable());

const isPiAgent = (id: string) => id === "pi" || id === "oh-my-pi";

const availableAgents = computed(() =>
  store.agents.filter((a) => !a.disabled),
);

const activeCredentialsCount = computed(() =>
  (status.value?.credentials ?? []).filter((c) => c.status === "active" || c.status === "unverified").length,
);

const ttlOptions = [
  { label: "永不过期", value: 0 },
  { label: "24 小时", value: 24 },
  { label: "7 天", value: 24 * 7 },
  { label: "30 天", value: 24 * 30 },
  { label: "90 天", value: 24 * 90 },
];

const primaryEndpoint = computed(() => {
  const eps = createdResult.value?.endpoints ?? status.value?.endpoints ?? [];
  return eps.find((e) => e.url.startsWith("wss://"))?.url ?? eps[0]?.url ?? "";
});

const mcpConfigSnippet = computed(() => {
  const res = createdResult.value;
  if (!res) return "";
  const url = primaryEndpoint.value || "ws://<host-ip>:4319/api/remote/ws";
  return JSON.stringify(
    {
      mcpServers: {
        vane: {
          command: "vane",
          args: ["mcp", "--url", url, "--host-pub-key", res.hostPubKey],
          env: {
            VANE_TOKEN: res.token,
          },
        },
      },
    },
    null,
    2,
  );
});

function syncDraftFromStatus(st: AgentAccessStatus) {
  status.value = st;
  draft.value = {
    enabled: st.policy.enabled,
    allowRoots: [...(st.policy.allowRoots ?? [])],
    allowedAgentIds: [...(st.policy.allowedAgentIds ?? [])],
    permissionMode: st.policy.permissionMode === "auto" ? "auto" : "passthrough",
    maxConcurrentTasks: st.policy.maxConcurrentTasks || 10,
    maxSubmitsPerMinute: st.policy.maxSubmitsPerMinute || 30,
  };
}

async function load() {
  if (!canManage.value) return;
  loading.value = true;
  try {
    const st = await agentAdmin.status();
    syncDraftFromStatus(st);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    loading.value = false;
  }
}

async function savePolicy(enableRemote = false) {
  if (!canManage.value) return;
  saving.value = true;
  try {
    const st = await agentAdmin.savePolicy(
      {
        enabled: draft.value.enabled,
        allowRoots: [...draft.value.allowRoots],
        allowedAgentIds: [...draft.value.allowedAgentIds],
        permissionMode: draft.value.permissionMode,
        maxConcurrentTasks: Number(draft.value.maxConcurrentTasks) || 10,
        maxSubmitsPerMinute: Number(draft.value.maxSubmitsPerMinute) || 30,
      },
      enableRemote,
    );
    syncDraftFromStatus(st);
    if (enableRemote) {
      await refreshRemoteStatus();
    }
    message.success(enableRemote ? "已保存策略并同步开启远程控制" : "已保存 Agent 接入策略");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
    await refreshStatusOnly();
  } finally {
    saving.value = false;
  }
}

async function pickRootFolder() {
  try {
    const dir = await api.pickFolder();
    if (!dir) return;
    if (!draft.value.allowRoots.includes(dir)) {
      draft.value.allowRoots = [...draft.value.allowRoots, dir];
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function addManualRoot() {
  const dir = manualRoot.value.trim();
  if (!dir) return;
  if (!draft.value.allowRoots.includes(dir)) {
    draft.value.allowRoots = [...draft.value.allowRoots, dir];
  }
  manualRoot.value = "";
}

function removeRoot(dir: string) {
  draft.value.allowRoots = draft.value.allowRoots.filter((r) => r !== dir);
}

function toggleAllowedAgent(agentId: string, checked: boolean) {
  if (checked) {
    if (!draft.value.allowedAgentIds.includes(agentId)) {
      draft.value.allowedAgentIds = [...draft.value.allowedAgentIds, agentId];
    }
  } else {
    draft.value.allowedAgentIds = draft.value.allowedAgentIds.filter((id) => id !== agentId);
  }
}

async function refreshStatusOnly() {
  if (!canManage.value) return;
  try {
    status.value = await agentAdmin.status();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function createCredential() {
  const name = newCredName.value.trim();
  if (!name) {
    message.warning("请先填写凭证名称");
    return;
  }
  creating.value = true;
  try {
    const res = await agentAdmin.createCredential(name, Number(newCredTtlHours.value) || 0);
    createdResult.value = res;
    newCredName.value = "";
    // Only refresh status (credentials list), never clobber unsaved policy draft.
    await refreshStatusOnly();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    creating.value = false;
  }
}

function confirmCredential(credentialId: string, name: string) {
  Modal.confirm({
    centered: true,
    title: `确认保留凭证「${name}」？`,
    content: "无法判断这条凭证的哈希是否已被外部替换；若不确定来源，强烈建议直接吊销并重新生成新凭证。",
    okText: "确认保留",
    okButtonProps: { danger: true },
    cancelText: "取消",
    onOk: async () => {
      confirmingId.value = credentialId;
      try {
        status.value = await agentAdmin.confirmCredential(credentialId);
        message.success("已确认保留该凭证");
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
        await refreshStatusOnly();
      } finally {
        confirmingId.value = "";
      }
    },
  });
}

function confirmRevoke(credentialId: string, name: string) {
  Modal.confirm({
    centered: true,
    title: `吊销凭证「${name}」？`,
    content: "吊销后将立即断开该凭证的所有连接，并取消其名下全部运行中的外部任务。",
    okText: "确认吊销",
    okButtonProps: { danger: true },
    cancelText: "取消",
    onOk: async () => {
      revokingId.value = credentialId;
      try {
        // Only update status (credentials list), preserving any unsaved policy draft.
        status.value = await agentAdmin.revokeCredential(credentialId);
        message.success("已吊销凭证");
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
        await refreshStatusOnly();
      } finally {
        revokingId.value = "";
      }
    },
  });
}

function confirmRevokeAll() {
  Modal.confirm({
    centered: true,
    title: "一键吊销全部 Agent 凭证？",
    content: "将吊销所有活跃与未确认凭证（并重置损坏的凭证文件），立即断开全部外部 Agent 连接并取消所有运行中的外部任务。",
    okText: "全部吊销",
    okButtonProps: { danger: true },
    cancelText: "取消",
    onOk: async () => {
      revokingAll.value = true;
      try {
        status.value = await agentAdmin.revokeAllCredentials();
        message.success("已吊销全部凭证");
      } catch (e) {
        message.error(e instanceof Error ? e.message : String(e));
        await refreshStatusOnly();
      } finally {
        revokingAll.value = false;
      }
    },
  });
}

async function copyText(text: string, label: string) {
  try {
    await navigator.clipboard.writeText(text);
    message.success(`已复制${label}`);
  } catch {
    message.error(`复制${label}失败`);
  }
}

function formatTime(ms?: number): string {
  if (!ms) return "—";
  return new Date(ms).toLocaleString();
}

onMounted(() => {
  void load();
});
</script>

<template>
  <div class="flex flex-col gap-4 pb-3">
    <Alert
      v-if="!canManage"
      type="info"
      show-icon
      message="仅支持本地桌面端管理"
      description="出于安全隔离，Agent 接入策略与凭证只能在目标机器的本地桌面端创建和修改；远程控制与无桌面 serve 模式均不可访问。"
    />

    <template v-else>
      <Alert
        v-if="status?.tamperWarning"
        type="warning"
        show-icon
        message="检测到配置文件异常变更"
        :description="status.tamperWarning"
      />

      <!-- Master Switch & Remote Bridge Status -->
      <section class="rounded-[10px] border border-solid border-line bg-hover/50 p-3.5 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-3">
          <div class="min-w-0">
            <div class="text-[13px] font-semibold text-ink flex items-center gap-2">
              <SafetyCertificateOutlined class="text-ink-2" />
              <span>启用外部 Agent 接入</span>
              <Tag v-if="status?.activeConnections" color="processing" class="m-0">
                {{ status.activeConnections }} 个连接
              </Tag>
            </div>
            <div class="text-[11.5px] text-ink-3 mt-0.5">
              允许外部 MCP / CLI 客户端凭本机桌面签发的凭证提交受限任务单。关闭后立即断开全部连接并取消运行中外部任务。
            </div>
          </div>
          <Switch v-model:checked="draft.enabled" />
        </div>

        <Alert
          v-if="draft.enabled && status && !status.remoteEnabled"
          type="warning"
          show-icon
          message="远程控制总开关尚未开启"
          description="Agent 接入复用 RFC 0001 的端到端加密监听与中继通道，需要开启远程控制才能接受外部连接。"
        >
          <template #action>
            <Button size="small" type="primary" :loading="saving" @click="savePolicy(true)">
              保存并开启远程控制
            </Button>
          </template>
        </Alert>
      </section>

      <!-- Permission Mode -->
      <section class="rounded-[10px] border border-solid border-line bg-modal p-3.5 flex flex-col gap-2.5">
        <div class="text-[13px] font-semibold text-ink">权限审批策略</div>
        <RadioGroup v-model:value="draft.permissionMode" class="flex flex-col gap-2">
          <Radio value="passthrough">
            <span class="font-medium text-ink">透传审批（passthrough，默认）</span>
            <div class="text-[11.5px] text-ink-3 ml-0.5 mt-0.5">
              ACP 权限请求透传给持有该 token 的调用方审批（仅允许单次批准/拒绝，机主也可在本机先到先得审批）。
              <span class="text-warn">持有该 token 的一方可以批准外部任务执行命令/操作。</span>
            </div>
          </Radio>
          <Radio value="auto">
            <span class="font-medium text-ink">本机自动批准（auto）</span>
            <div class="text-[11.5px] text-ink-3 ml-0.5 mt-0.5">
              外部任务发出的工具权限请求由本机自动放行（Pi / Oh My Pi 仅此模式可用）。
            </div>
          </Radio>
        </RadioGroup>
        <div class="text-[11px] text-ink-3 flex items-start gap-1.5 pt-1 border-0 border-t border-solid border-line">
          <WarningOutlined class="text-warn mt-0.5 flex-none" />
          <span>
            策略与凭证保存在独立文件中（启动时加载、运行期不重读磁盘，且不提供 CLI / HTTP 签发接口）。但同系统用户下运行的代码仍受 OS 用户权限边界约束，目录白名单并非 OS 沙箱。
          </span>
        </div>
      </section>

      <!-- AllowRoots -->
      <section class="rounded-[10px] border border-solid border-line bg-modal p-3.5 flex flex-col gap-2.5">
        <div class="flex items-center justify-between gap-2">
          <div>
            <div class="text-[13px] font-semibold text-ink">允许的工作目录白名单（AllowRoots）</div>
            <div class="text-[11.5px] text-ink-3 mt-0.5">
              外部任务仅允许在以下目录及其子目录内执行（自动拦截 Vane 自身配置目录；注意这不是 OS 级沙箱）。
            </div>
          </div>
          <Button size="small" @click="pickRootFolder">
            <template #icon><FolderOpenOutlined /></template>
            选择目录
          </Button>
        </div>

        <div class="flex items-center gap-2">
          <Input
            v-model:value="manualRoot"
            size="small"
            placeholder="输入绝对路径后回车或点击添加，例如 /Users/you/projects"
            @pressEnter="addManualRoot"
          />
          <Button size="small" @click="addManualRoot">
            <template #icon><PlusOutlined /></template>
            添加
          </Button>
        </div>

        <div v-if="draft.allowRoots.length === 0" class="text-[12px] text-ink-3 py-1">
          暂未配置允许目录（空列表将拒绝所有外部任务提交）。
        </div>
        <div v-else class="flex flex-col gap-1.5">
          <div
            v-for="dir in draft.allowRoots"
            :key="dir"
            class="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[7px] bg-hover text-[12px] font-mono text-ink"
          >
            <span class="truncate">{{ dir }}</span>
            <Button size="small" type="text" danger @click="removeRoot(dir)">
              <template #icon><DeleteOutlined /></template>
            </Button>
          </div>
        </div>
      </section>

      <!-- Allowed Agents & Quotas -->
      <section class="rounded-[10px] border border-solid border-line bg-modal p-3.5 flex flex-col gap-3">
        <div>
          <div class="text-[13px] font-semibold text-ink">允许的本地 Agent</div>
          <div class="text-[11.5px] text-ink-3 mt-0.5">
            勾选允许外部任务调用的本地 ACP Agent（不勾选则拒绝提交）。
          </div>
        </div>
        <div class="grid grid-cols-2 gap-2">
          <label
            v-for="a in availableAgents"
            :key="a.id"
            class="flex items-center gap-2 px-2.5 py-1.5 rounded-[7px] bg-hover cursor-pointer text-[12.5px] text-ink"
          >
            <Checkbox
              :checked="draft.allowedAgentIds.includes(a.id)"
              @change="(e: any) => toggleAllowedAgent(a.id, Boolean(e?.target?.checked))"
            />
            <span class="truncate flex-1">{{ a.name }}</span>
            <Tag v-if="isPiAgent(a.id)" color="warning" class="m-0 text-[10.5px]">仅 auto</Tag>
            <Tag v-else-if="!a.available" class="m-0 text-[10.5px]">未安装</Tag>
          </label>
        </div>

        <div class="grid grid-cols-2 gap-3 pt-2 border-0 border-t border-solid border-line">
          <div class="flex flex-col gap-1">
            <span class="text-[12px] text-ink-2">单凭证最大并发任务数</span>
            <InputNumber v-model:value="draft.maxConcurrentTasks" :min="1" :max="100" size="small" class="w-full" />
          </div>
          <div class="flex flex-col gap-1">
            <span class="text-[12px] text-ink-2">每分钟最大提交次数</span>
            <InputNumber v-model:value="draft.maxSubmitsPerMinute" :min="1" :max="600" size="small" class="w-full" />
          </div>
        </div>

        <div class="flex items-center justify-end gap-2 pt-1">
          <Button size="small" :loading="loading" @click="load">
            <template #icon><ReloadOutlined /></template>
            刷新
          </Button>
          <Button size="small" type="primary" :loading="saving" @click="savePolicy(false)">
            保存策略
          </Button>
        </div>
      </section>

      <!-- Credentials Management -->
      <section class="rounded-[10px] border border-solid border-line bg-modal p-3.5 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-2">
          <div>
            <div class="text-[13px] font-semibold text-ink flex items-center gap-1.5">
              <KeyOutlined class="text-ink-2" />
              <span>访问凭证（仅桌面端签发）</span>
            </div>
            <div class="text-[11.5px] text-ink-3 mt-0.5">
              凭证仅在生成瞬间展示一次明文，本机只保存 SHA-256 哈希。
            </div>
          </div>
          <Button
            v-if="activeCredentialsCount > 0 || status?.credentialsTamperWarning"
            size="small"
            danger
            :loading="revokingAll"
            @click="confirmRevokeAll"
          >
            一键全部吊销
          </Button>
        </div>

        <div class="flex items-center gap-2">
          <Input
            v-model:value="newCredName"
            size="small"
            placeholder="凭证名称，例如 Claude Desktop / CI Runner"
            class="flex-1"
            @pressEnter="createCredential"
          />
          <Select v-model:value="newCredTtlHours" size="small" :options="ttlOptions" class="w-[116px]" />
          <Button size="small" type="primary" :loading="creating" @click="createCredential">
            <template #icon><PlusOutlined /></template>
            生成凭证
          </Button>
        </div>

        <div v-if="(status?.credentials?.length ?? 0) === 0" class="text-[12px] text-ink-3 py-1">
          还没有签发过任何 Agent 凭证。
        </div>
        <div v-else class="flex flex-col gap-1.5">
          <div
            v-for="cred in status?.credentials"
            :key="cred.credentialId"
            class="flex items-center justify-between gap-3 px-3 py-2 rounded-[8px] bg-hover"
          >
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="text-[12.5px] font-medium text-ink truncate">{{ cred.name }}</span>
                <Tag
                  :color="
                    cred.status === 'active'
                      ? 'success'
                      : cred.status === 'unverified'
                        ? 'error'
                        : cred.status === 'expired'
                          ? 'warning'
                          : 'default'
                  "
                  class="m-0 text-[10.5px]"
                >
                  {{
                    cred.status === "active"
                      ? "有效"
                      : cred.status === "unverified"
                        ? "待确认（已隔离）"
                        : cred.status === "expired"
                          ? "已过期"
                          : "已吊销"
                  }}
                </Tag>
              </div>
              <div class="text-[11px] text-ink-3 mt-0.5 font-mono truncate">
                ID: {{ cred.credentialId }} · 创建于 {{ formatTime(cred.createdAt) }}
                <template v-if="cred.expiresAt"> · 过期于 {{ formatTime(cred.expiresAt) }}</template>
              </div>
            </div>
            <div class="flex items-center gap-1.5 flex-none">
              <Button
                v-if="cred.status === 'unverified'"
                size="small"
                :loading="confirmingId === cred.credentialId"
                @click="confirmCredential(cred.credentialId, cred.name)"
              >
                确认保留
              </Button>
              <Button
                v-if="cred.status === 'active' || cred.status === 'unverified'"
                size="small"
                danger
                :loading="revokingId === cred.credentialId"
                @click="confirmRevoke(cred.credentialId, cred.name)"
              >
                吊销
              </Button>
            </div>
          </div>
        </div>
      </section>
    </template>

    <!-- One-time Credential Modal -->
    <Modal
      :open="Boolean(createdResult)"
      title="新凭证已生成（仅展示这一次）"
      :width="560"
      centered
      :footer="null"
      :mask-closable="false"
      :keyboard="false"
      @cancel="createdResult = null"
    >
      <div v-if="createdResult" class="flex flex-col gap-3">
        <Alert
          type="warning"
          show-icon
          message="请立即妥善保存 Token"
          description="关闭此弹窗后无法再次查看明文 Token。请通过环境变量 VANE_TOKEN 或 0600 权限文件传入，切勿写在命令行明文参数中。"
        />

        <div class="flex flex-col gap-1">
          <div class="flex items-center justify-between">
            <span class="text-[12px] font-medium text-ink-2">Token（VANE_TOKEN）</span>
            <Button size="small" type="link" @click="copyText(createdResult.token, ' Token')">
              <template #icon><CopyOutlined /></template>
              复制
            </Button>
          </div>
          <div class="p-2 rounded-[7px] bg-hover font-mono text-[11.5px] text-ink break-all select-all">
            {{ createdResult.token }}
          </div>
        </div>

        <div class="flex flex-col gap-1">
          <div class="flex items-center justify-between">
            <span class="text-[12px] font-medium text-ink-2">主机公钥（hostPubKey）</span>
            <Button size="small" type="link" @click="copyText(createdResult.hostPubKey, '主机公钥')">
              <template #icon><CopyOutlined /></template>
              复制
            </Button>
          </div>
          <div class="p-2 rounded-[7px] bg-hover font-mono text-[11.5px] text-ink break-all select-all">
            {{ createdResult.hostPubKey }}
          </div>
        </div>

        <div class="flex flex-col gap-1">
          <div class="flex items-center justify-between">
            <span class="text-[12px] font-medium text-ink-2">MCP 客户端配置示例</span>
            <Button size="small" type="link" @click="copyText(mcpConfigSnippet, ' MCP 配置')">
              <template #icon><CopyOutlined /></template>
              复制 JSON
            </Button>
          </div>
          <pre class="m-0 p-2.5 rounded-[7px] bg-hover font-mono text-[11px] text-ink overflow-x-auto select-all">{{ mcpConfigSnippet }}</pre>
        </div>

        <div class="flex justify-end pt-1">
          <Button type="primary" size="small" @click="createdResult = null">我已保存</Button>
        </div>
      </div>
    </Modal>
  </div>
</template>
