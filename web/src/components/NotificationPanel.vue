<script setup lang="ts">
import { CloseOutlined } from "@antdv-next/icons";
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import rawLucide from "virtual:iconify-lucide";
import { Button, Tooltip, message } from "antdv-next";
import { computed, ref } from "vue";
import {
  globalNotifCount,
  globalPendingCount,
  markAllGlobalNotifsRead,
  respond,
  respondSpace,
  select,
  selectSpaceSession,
  store,
} from "../store";
import type { Bot, PendingPermission, PermissionOption, Space, SpacePendingDispatch, ToolCall } from "../types";
import BotAvatar from "./BotAvatar.vue";
import ProviderIcon from "./ProviderIcon.vue";

addCollection(rawLucide as unknown as IconifyJSON);

const props = defineProps<{
  open: boolean;
}>();

const emit = defineEmits<{ close: [] }>();

type FilterTab = "all" | "pending" | "chat" | "bot" | "space";

const activeTab = ref<FilterTab>("all");
const submittingKey = ref<string | null>(null);

function botById(id?: string): Bot | undefined {
  if (!id) return undefined;
  return (store.settings?.bots ?? []).find((b) => b.id === id);
}

function spaceLeaderAvatar(sp: Space): { avatar: string; avatarName: string } {
  const dedicated = sp.leaderMode === "agent" || (!sp.leaderMode && Boolean(sp.leaderAgentId));
  if (dedicated) return { avatar: sp.leaderAvatar || "", avatarName: sp.leaderName || "超管" };
  const lead = botById(sp.leadBotId);
  return { avatar: lead?.avatar || "", avatarName: lead?.name || "超管" };
}

function ago(t?: number): string {
  if (!t) return "";
  const s = Math.max(1, Math.round((Date.now() - t) / 1000));
  if (s < 60) return "刚刚";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d`;
  return new Date(t).toLocaleDateString("zh-CN", { month: "numeric", day: "numeric" });
}

function permOptionLabel(o: PermissionOption): string {
  if (o.kind === "allow_once") return "允许一次";
  if (o.kind === "allow_always") return "本会话允许";
  if (o.kind === "reject_once") return "拒绝";
  if (o.kind === "reject_always") return "始终拒绝";
  return o.name;
}

function isAllowOption(o: PermissionOption): boolean {
  return o.kind.startsWith("allow");
}

function permKey(p: PendingPermission): string {
  return `${p.scope}:${p.conversationId ?? ""}:${p.spaceId ?? ""}:${p.sessionId ?? ""}:${p.botId ?? ""}:${p.requestId}`;
}

function permToolCall(p: PendingPermission): ToolCall | undefined {
  if (p.event.type !== "permission_request") return undefined;
  return p.event.toolCall;
}

function permOptions(p: PendingPermission): PermissionOption[] {
  if (p.event.type !== "permission_request") return [];
  return p.event.options ?? [];
}

function permPreview(p: PendingPermission): string {
  const tc = permToolCall(p);
  if (!tc) return "";
  if (tc.locations?.length) {
    const loc = tc.locations[0];
    if (loc?.path) return loc.line ? `${loc.path}:${loc.line}` : loc.path;
  }
  const raw = tc.rawInput;
  if (typeof raw === "string") return raw.slice(0, 140);
  if (raw && typeof raw === "object") {
    const obj = raw as Record<string, unknown>;
    for (const key of ["command", "cmd", "path", "file_path", "filePath", "pattern", "query", "url"]) {
      if (typeof obj[key] === "string" && obj[key]) {
        return String(obj[key]).slice(0, 140);
      }
    }
  }
  return "";
}

function scopeLabel(scope: "chat" | "bot" | "space"): string {
  if (scope === "bot") return "Bot";
  if (scope === "space") return "空间";
  return "对话";
}

interface PendingDispatchCard {
  spaceId: string;
  sessionId: string;
  spaceName: string;
  sessionName: string;
  dispatch: SpacePendingDispatch;
  avatar: string;
  avatarName: string;
}

const pendingDispatches = computed<PendingDispatchCard[]>(() => {
  const out: PendingDispatchCard[] = [];
  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    const leader = spaceLeaderAvatar(sp);
    for (const sess of sp.sessions ?? []) {
      if (sess.archived) continue;
      for (const dispatch of store.spacePendingDispatches[sess.id] ?? []) {
        out.push({
          spaceId: sp.id,
          sessionId: sess.id,
          spaceName: sp.name,
          sessionName: sess.name || "默认会话",
          dispatch,
          avatar: leader.avatar,
          avatarName: leader.avatarName,
        });
      }
    }
  }
  return out.sort((a, b) => (b.dispatch.createdAt ?? 0) - (a.dispatch.createdAt ?? 0));
});

const filteredPendingPerms = computed(() =>
  store.pendingPermissions.filter((p) => {
    if (activeTab.value === "all" || activeTab.value === "pending") return true;
    return p.scope === activeTab.value;
  }),
);

const filteredPendingDispatches = computed(() => {
  if (activeTab.value === "all" || activeTab.value === "pending" || activeTab.value === "space") {
    return pendingDispatches.value;
  }
  return [];
});

interface ActivityNotif {
  key: string;
  scope: "chat" | "bot" | "space";
  id: string;
  spaceId?: string;
  kind: "err" | "ok";
  title: string;
  subtitle?: string;
  status: string;
  at: number;
  agentId?: string;
  agentName?: string;
  avatar?: string;
  avatarName?: string;
}

const activityNotifs = computed<ActivityNotif[]>(() => {
  const out: ActivityNotif[] = [];

  for (const m of Object.values(store.metas)) {
    if (m.archived) continue;
    const outcome = store.turnOutcome[m.id];
    const status = store.lives[m.id]?.status ?? m.status;
    const kind: "err" | "ok" | null =
      status === "error" || outcome === "error" ? "err" : outcome === "unseen" ? "ok" : null;
    if (!kind) continue;
    const scope: "chat" | "bot" = m.botId ? "bot" : "chat";
    const bot = m.botId ? botById(m.botId) : undefined;
    out.push({
      key: `${scope}:${m.id}`,
      scope,
      id: m.id,
      kind,
      title: m.title || "新对话",
      subtitle: m.botId ? bot?.name || m.botName : m.agentName,
      status: kind === "err" ? "失败" : "已完成",
      at: m.updatedAt,
      ...(m.botId
        ? { avatar: bot?.avatar || "", avatarName: bot?.name || m.botName || "Bot" }
        : { agentId: m.agentId, agentName: m.agentName }),
    });
  }

  for (const sp of Object.values(store.spaces)) {
    if (sp.archived) continue;
    const leader = spaceLeaderAvatar(sp);
    for (const s of sp.sessions ?? []) {
      if (s.archived) continue;
      const outcome = store.spaceOutcome[s.id];
      const members = store.spaceMembers[s.id] ?? [];
      const hasErr = outcome === "error" || members.some((m) => m.status === "error");
      const kind: "err" | "ok" | null = hasErr ? "err" : outcome === "unseen" ? "ok" : null;
      if (!kind) continue;
      out.push({
        key: `space:${sp.id}:${s.id}`,
        scope: "space",
        id: s.id,
        spaceId: sp.id,
        kind,
        title: s.name ? `${sp.name} · ${s.name}` : sp.name,
        subtitle: "协作空间",
        status: kind === "err" ? "失败" : "已完成",
        at: s.updatedAt,
        avatar: leader.avatar,
        avatarName: leader.avatarName,
      });
    }
  }

  return out.sort((a, b) => b.at - a.at).slice(0, 40);
});

const filteredActivities = computed(() => {
  if (activeTab.value === "pending") return [];
  if (activeTab.value === "all") return activityNotifs.value;
  return activityNotifs.value.filter((item) => item.scope === activeTab.value);
});

const hasUnreadOk = computed(() => activityNotifs.value.some((n) => n.kind === "ok"));

const isEmpty = computed(
  () =>
    filteredPendingPerms.value.length === 0 &&
    filteredPendingDispatches.value.length === 0 &&
    filteredActivities.value.length === 0,
);

async function answerPermission(p: PendingPermission, optionId: string) {
  const key = permKey(p);
  if (submittingKey.value === key) return;
  submittingKey.value = key;
  try {
    if (p.scope === "space") {
      if (!p.spaceId || !p.sessionId || !p.botId) return;
      await respondSpace(p.spaceId, p.sessionId, p.botId, p.requestId, optionId);
    } else if (p.conversationId) {
      await respond(p.conversationId, p.requestId, optionId);
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    if (submittingKey.value === key) submittingKey.value = null;
  }
}

async function jumpToPermission(p: PendingPermission) {
  if (p.scope === "space" && p.spaceId) {
    await selectSpaceSession(p.spaceId, p.sessionId || "");
  } else if (p.conversationId) {
    await select(p.conversationId);
  }
}

async function jumpToDispatch(d: PendingDispatchCard) {
  await selectSpaceSession(d.spaceId, d.sessionId);
}

async function openActivity(n: ActivityNotif) {
  if (n.scope === "space" && n.spaceId) {
    await selectSpaceSession(n.spaceId, n.id);
  } else {
    await select(n.id);
  }
}

const tabs = computed<{ key: FilterTab; label: string; count?: number }[]>(() => [
  { key: "all", label: "全部" },
  { key: "pending", label: "待审批", count: globalPendingCount.value },
  { key: "chat", label: "对话" },
  { key: "bot", label: "Bot" },
  { key: "space", label: "空间" },
]);
</script>

<template>
  <aside
    class="xc-notif-slot flex-none h-full min-h-0 relative overflow-hidden glass border-0 border-l border-solid z-8 transition-[width,background-color,border-color,opacity] ease-xc"
    :class="
      props.open
        ? 'w-[360px] max-md:fixed max-md:inset-y-0 max-md:right-0 max-md:w-[min(360px,92vw)] max-md:z-40 bg-sidebar border-l-line opacity-100 duration-240'
        : 'w-0 bg-transparent border-l-transparent opacity-0 pointer-events-none duration-220'
    "
    aria-label="全局通知与审批中心"
  >
    <div class="w-[360px] max-md:w-[min(360px,92vw)] h-full min-h-0 flex flex-col">
      <!-- Header -->
      <header class="flex-none h-titlebar flex items-center gap-2 px-3 border-0 border-b border-solid border-line select-none">
        <Icon icon="lucide:bell" :width="14.5" :height="14.5" class="text-ink-2 flex-none" />
        <span class="text-[13px] fw-600 text-ink">通知中心</span>
        <span
          v-if="globalNotifCount > 0"
          class="text-[10.5px] font-mono px-1.5 py-[1px] rounded-full"
          :class="globalPendingCount > 0 ? 'bg-warn-soft text-warn' : 'bg-hover text-ink-3'"
        >
          {{ globalNotifCount }}
        </span>
        <span class="flex-1" />
        <button
          v-if="hasUnreadOk"
          type="button"
          class="border-0 bg-transparent text-[11.5px] text-ink-3 cursor-pointer px-1.5 py-[2px] rounded-[6px] transition-colors hover:bg-hover hover:text-ink"
          @click="markAllGlobalNotifsRead"
        >
          全部已读
        </button>
        <Tooltip title="关闭" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="inline-grid place-items-center w-6 h-6 border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
            aria-label="关闭通知中心"
            @click="emit('close')"
          >
            <CloseOutlined class="text-[11.5px]" />
          </button>
        </Tooltip>
      </header>

      <!-- Filter Tabs -->
      <div class="flex-none flex items-center gap-1 px-2.5 py-2 border-0 border-b border-solid border-line overflow-x-auto">
        <button
          v-for="t in tabs"
          :key="t.key"
          type="button"
          class="inline-flex items-center gap-1 h-[25px] px-2.5 rounded-[7px] border border-solid text-[11.5px] cursor-pointer whitespace-nowrap transition-colors"
          :class="
            activeTab === t.key
              ? 'bg-surface border-line-strong text-ink fw-560 shadow-card'
              : 'bg-transparent border-transparent text-ink-3 hover:bg-hover hover:text-ink-2'
          "
          @click="activeTab = t.key"
        >
          <span>{{ t.label }}</span>
          <span
            v-if="t.count && t.count > 0"
            class="px-1 rounded-full text-[10px] font-mono bg-warn-soft text-warn"
          >
            {{ t.count }}
          </span>
        </button>
      </div>

      <!-- Content -->
      <div class="flex-1 min-h-0 overflow-y-auto px-2.5 py-2.5 flex flex-col gap-2.5">
        <!-- Pending Approvals Section -->
        <template v-if="filteredPendingPerms.length > 0 || filteredPendingDispatches.length > 0">
          <div class="flex items-center justify-between px-1 text-[11px] fw-560 text-warn">
            <span>待审批权限</span>
            <span class="font-mono">{{ filteredPendingPerms.length + filteredPendingDispatches.length }}</span>
          </div>

          <div
            v-for="p in filteredPendingPerms"
            :key="permKey(p)"
            class="rounded-[12px] border border-solid border-line-strong bg-surface p-3 flex flex-col gap-2 shadow-card"
          >
            <div class="flex items-start gap-2 min-w-0">
              <div class="w-6 h-6 rounded-[7px] bg-modal border border-solid border-line grid place-items-center flex-none overflow-hidden mt-[1px]">
                <BotAvatar
                  v-if="p.scope === 'bot' || p.scope === 'space'"
                  :avatar="botById(p.botId)?.avatar || ''"
                  :name="p.botName || 'Bot'"
                  :size="20"
                  state="idle"
                  :halo="false"
                />
                <ProviderIcon v-else :id="p.agentId || ''" :name="p.agentName || ''" :size="14" />
              </div>

              <button
                type="button"
                class="flex-1 min-w-0 border-0 p-0 bg-transparent text-left cursor-pointer group"
                @click="jumpToPermission(p)"
              >
                <div class="flex items-center gap-1.5 min-w-0">
                  <span class="text-[10px] px-1.5 py-[0.5px] rounded-[5px] bg-warn-soft text-warn fw-560 flex-none">
                    {{ scopeLabel(p.scope) }}
                  </span>
                  <span class="text-[12.5px] fw-600 text-ink truncate group-hover:underline">
                    {{ p.title || p.botName || "待确认会话" }}
                  </span>
                </div>
                <div class="text-[11px] text-ink-3 mt-0.5 flex items-center gap-1.5 min-w-0">
                  <span v-if="p.botName" class="truncate">{{ p.botName }}</span>
                  <span v-else-if="p.agentName" class="truncate">{{ p.agentName }}</span>
                  <span v-if="p.event.t" class="font-mono flex-none">· {{ ago(p.event.t) }}</span>
                </div>
              </button>
            </div>

            <div class="rounded-[8px] bg-hover/70 border border-solid border-line px-2.5 py-2 flex flex-col gap-1">
              <div class="flex items-center gap-1.5 min-w-0">
                <Icon icon="lucide:shield-alert" :width="13" :height="13" class="text-warn flex-none" />
                <span class="text-[12px] fw-560 text-ink truncate">
                  {{ permToolCall(p)?.title || permToolCall(p)?.kind || "工具权限请求" }}
                </span>
              </div>
              <div
                v-if="permPreview(p)"
                class="text-[11px] font-mono text-ink-2 break-all line-clamp-2"
              >
                {{ permPreview(p) }}
              </div>
            </div>

            <div class="flex flex-wrap items-center justify-end gap-1.5 pt-0.5">
              <template v-if="permOptions(p).length > 0">
                <Button
                  v-for="opt in permOptions(p)"
                  :key="opt.optionId"
                  size="small"
                  :type="opt.kind === 'allow_once' ? 'primary' : 'default'"
                  :danger="!isAllowOption(opt)"
                  :loading="submittingKey === permKey(p)"
                  :disabled="submittingKey === permKey(p)"
                  @click="answerPermission(p, opt.optionId)"
                >
                  {{ permOptionLabel(opt) }}
                </Button>
              </template>
              <Button
                v-else
                size="small"
                danger
                :loading="submittingKey === permKey(p)"
                @click="answerPermission(p, '')"
              >
                拒绝
              </Button>
            </div>
          </div>

          <div
            v-for="d in filteredPendingDispatches"
            :key="`${d.spaceId}:${d.sessionId}:${d.dispatch.id}`"
            class="rounded-[12px] border border-solid border-line-strong bg-surface p-3 flex flex-col gap-2 shadow-card"
          >
            <div class="flex items-center gap-2 min-w-0">
              <div class="w-6 h-6 rounded-[7px] bg-modal border border-solid border-line grid place-items-center flex-none overflow-hidden">
                <BotAvatar :avatar="d.avatar" :name="d.avatarName" :size="20" state="idle" :halo="false" />
              </div>
              <div class="flex-1 min-w-0">
                <div class="flex items-center gap-1.5 min-w-0">
                  <span class="text-[10px] px-1.5 py-[0.5px] rounded-[5px] bg-warn-soft text-warn fw-560 flex-none">空间派发</span>
                  <span class="text-[12.5px] fw-600 text-ink truncate">{{ d.spaceName }} · {{ d.sessionName }}</span>
                </div>
                <div class="text-[11px] text-ink-3 mt-0.5 truncate">
                  {{ d.dispatch.leaderName }} 请求派发 {{ d.dispatch.entries.length }} 项任务
                </div>
              </div>
            </div>
            <div class="flex justify-end">
              <Button size="small" type="primary" @click="jumpToDispatch(d)">前往空间确认</Button>
            </div>
          </div>
        </template>

        <!-- Activity Notifications Section -->
        <template v-if="filteredActivities.length > 0">
          <div class="flex items-center justify-between px-1 text-[11px] fw-560 text-ink-3 mt-0.5">
            <span>动态提醒</span>
            <span class="font-mono">{{ filteredActivities.length }}</span>
          </div>

          <button
            v-for="n in filteredActivities"
            :key="n.key"
            type="button"
            class="w-full border border-solid border-line bg-surface rounded-[10px] px-2.5 py-2 flex items-center gap-2 text-left cursor-pointer transition-colors hover:bg-hover"
            @click="openActivity(n)"
          >
            <div class="w-6 h-6 rounded-[7px] bg-modal border border-solid border-line grid place-items-center flex-none overflow-hidden">
              <BotAvatar
                v-if="n.scope === 'bot' || n.scope === 'space'"
                :avatar="n.avatar || ''"
                :name="n.avatarName || ''"
                :size="20"
                state="idle"
                :halo="false"
              />
              <ProviderIcon v-else :id="n.agentId || ''" :name="n.agentName || ''" :size="14" />
            </div>

            <div class="flex-1 min-w-0">
              <div class="flex items-center gap-1.5 min-w-0">
                <span class="text-[10px] px-1 py-[0.5px] rounded-[4px] bg-hover text-ink-3 flex-none">
                  {{ scopeLabel(n.scope) }}
                </span>
                <span class="text-[12.5px] text-ink truncate">{{ n.title }}</span>
              </div>
              <div class="text-[11px] text-ink-3 mt-0.5 flex items-center gap-1.5 min-w-0">
                <span v-if="n.subtitle" class="truncate">{{ n.subtitle }}</span>
                <span class="font-mono flex-none">· {{ ago(n.at) }}</span>
              </div>
            </div>

            <span
              class="text-[10.5px] px-1.5 py-[1px] rounded-full flex-none"
              :class="n.kind === 'err' ? 'bg-err-soft text-err' : 'bg-ok-soft text-ok'"
            >
              {{ n.status }}
            </span>
          </button>
        </template>

        <!-- Empty State -->
        <div v-if="isEmpty" class="flex-1 grid place-content-center justify-items-center gap-2 py-12 text-center">
          <div class="w-10 h-10 rounded-[12px] bg-hover border border-solid border-line grid place-items-center text-ink-3">
            <Icon icon="lucide:bell-off" :width="18" :height="18" />
          </div>
          <div class="text-[12.5px] text-ink-2 fw-550">
            {{ activeTab === "pending" ? "暂无待审批请求" : "暂无新通知" }}
          </div>
          <div class="text-[11.5px] text-ink-3 max-w-[220px]">
            对话、Bot（含定时任务）和协作空间的待审批与完成提醒会汇总在这里
          </div>
        </div>
      </div>
    </div>
  </aside>
</template>
