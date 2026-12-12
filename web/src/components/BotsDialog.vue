<script setup lang="ts">
import {
  ArrowLeftOutlined,
  ClockCircleOutlined,
  CloseOutlined,
  DeleteOutlined,
  DownOutlined,
  FolderOpenOutlined,
  MessageOutlined,
  PlusOutlined,
  ReloadOutlined,
  SmileOutlined,
  SyncOutlined,
  UploadOutlined,
} from "@antdv-next/icons";
import { App, Button, Input, Modal, Popover, Select, Tooltip, message } from "antdv-next";
import { computed, ref, watch } from "vue";
import { api, inApp } from "../api";
import { getBotPreset, makeBotAvatar, randomBotAvatar, resolveBotAvatar } from "../botAvatar";
import {
  creditOf,
  effortTierOf,
  flattenModels,
  flattenThoughtOptions,
  isFreeCredit,
  resolveModelLabel,
  resolveThoughtLabel,
} from "../modelOptions";
import { isPiAgent, openBotChat, probeModels, refreshAgents, refreshModels, saveSettings, select, store } from "../store";
import type { Bot, BotFiles, Meta } from "../types";
import BotAvatar from "./BotAvatar.vue";
import BotAvatarPicker from "./BotAvatarPicker.vue";
import BotSchedulesPane from "./BotSchedulesPane.vue";
import ProviderIcon from "./ProviderIcon.vue";

const props = defineProps<{
  open: boolean;
}>();

const emit = defineEmits<{
  "update:open": [boolean];
}>();

const { modal } = App.useApp();

const DEFAULT_MEMORY = `# 长期记忆

<!-- 在对话中持续沉淀：关注的项目目录、工作约定、已排查结论与待跟进事项 -->
`;

type PermissionPolicy = "allow" | "ask" | "inherit";
type EditDocTab = "soul" | "memory";
type BotPaneTab = "profile" | "schedules";

const creating = ref(false);
const botPaneTab = ref<BotPaneTab>("profile");
const openedAsCreate = ref(false);
const prevSelectedId = ref<string | null>(null);
const selectedId = ref<string | null>(null);
const draft = ref<Bot | null>(null);
const draftSoul = ref("");
const draftMemory = ref("");
const origDraftJson = ref("");
const origSoul = ref("");
const origMemory = ref("");
const avatarPickerOpen = ref(false);
const previewAvatarRef = ref<InstanceType<typeof BotAvatar> | null>(null);
const botFiles = ref<BotFiles | null>(null);
const editDocTab = ref<EditDocTab>("soul");
const loadingFiles = ref(false);
const savingBot = ref(false);
const openingChat = ref(false);
const deleteTarget = ref<Bot | null>(null);
const avatarInputRef = ref<HTMLInputElement | null>(null);
const railFilter = ref("");

const bots = computed<Bot[]>(() => store.settings?.bots ?? []);
const filteredBots = computed<Bot[]>(() => {
  const q = railFilter.value.trim().toLowerCase();
  if (!q) return bots.value;
  return bots.value.filter(
    (b) =>
      b.name.toLowerCase().includes(q) ||
      (b.description ?? "").toLowerCase().includes(q) ||
      botAgentName(b.agentId).toLowerCase().includes(q),
  );
});

const enabledAgents = computed(() =>
  [...store.agents]
    .filter((a) => !a.disabled)
    .sort((a, b) => Number(b.available) - Number(a.available)),
);

function pickDefaultAgentId(): string {
  const pref = store.settings?.defaultAgent;
  if (pref && enabledAgents.value.some((a) => a.id === pref && a.available)) {
    return pref;
  }
  return (
    enabledAgents.value.find((a) => a.available)?.id ||
    (pref && enabledAgents.value.some((a) => a.id === pref) ? pref : "") ||
    enabledAgents.value[0]?.id ||
    ""
  );
}

const isDirty = computed(() => {
  if (creating.value || !draft.value) return false;
  return (
    JSON.stringify(draft.value) !== origDraftJson.value ||
    draftSoul.value !== origSoul.value ||
    draftMemory.value !== origMemory.value
  );
});

function guardUnsaved(onProceed: () => void) {
  if (!isDirty.value) {
    onProceed();
    return;
  }
  modal.confirm({
    centered: true,
    title: "放弃未保存的更改？",
    content: `Bot「${draft.value?.name || "当前配置"}」有尚未保存的修改，切换将丢失这些更改。`,
    okText: "放弃更改",
    cancelText: "继续编辑",
    okButtonProps: { danger: true },
    onOk: () => onProceed(),
  });
}

watch(
  () => props.open,
  (open) => {
    if (!open) return;
    void refreshAgents();
    railFilter.value = "";
    const initial = store.botsInitialMode;
    const targetBotId = store.botsInitialBotId;
    store.botsInitialMode = "list";
    store.botsInitialBotId = null;
    if (initial === "create" || bots.value.length === 0) {
      openedAsCreate.value = true;
      startCreate();
    } else {
      openedAsCreate.value = false;
      const target =
        (targetBotId ? bots.value.find((b) => b.id === targetBotId) : undefined) ??
        bots.value.find((b) => b.id === selectedId.value) ??
        bots.value[0];
      if (target) void selectBot(target);
    }
  },
  { immediate: true },
);

watch(enabledAgents, () => {
  if (draft.value && !draft.value.agentId) {
    draft.value.agentId = pickDefaultAgentId();
  }
});

watch(
  () => draft.value?.agentId,
  (agentId) => {
    if (!props.open || !agentId) return;
    void probeModels(agentId, "");
  },
);

function onSelectAgent(agentId: string) {
  if (!draft.value || draft.value.agentId === agentId) return;
  draft.value.agentId = agentId;
  draft.value.modelConfigId = "";
  draft.value.modelValue = "";
  draft.value.thoughtConfigId = "";
  draft.value.thoughtValue = "";
  void probeModels(agentId, "");
}

const draftAvatarSummary = computed(() => {
  if (!draft.value) return "";
  const resolved = resolveBotAvatar(draft.value.avatar, draft.value.name || "Bot");
  if (resolved.kind === "image") return "自定义图片";
  if (resolved.kind === "text") return `表情 ${resolved.text}`;
  const preset = getBotPreset(resolved.spec);
  return preset ? `${preset.name.zh} · ${preset.desc.zh}` : "Aora Bot 角色";
});


function rollAvatar() {
  if (!draft.value) return;
  const resolved = resolveBotAvatar(draft.value.avatar, draft.value.name || "Bot");
  const currentChar = resolved.kind === "aora" ? resolved.spec.character : undefined;
  draft.value.avatar = randomBotAvatar(currentChar);
  previewAvatarRef.value?.bounce(0.85);
}

function onSelectAoraAvatar(nextAvatar: string) {
  if (!draft.value) return;
  draft.value.avatar = nextAvatar;
  previewAvatarRef.value?.bounce(0.75);
}

async function onBotAvatarPick(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file || !draft.value) return;
  if (!file.type.startsWith("image/")) {
    message.error("请选择图片文件");
    return;
  }
  try {
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        const img = new window.Image();
        img.onload = () => {
          const size = 160;
          const canvas = document.createElement("canvas");
          canvas.width = size;
          canvas.height = size;
          const ctx = canvas.getContext("2d");
          if (!ctx) {
            resolve(String(reader.result));
            return;
          }
          const side = Math.min(img.width, img.height);
          const sx = (img.width - side) / 2;
          const sy = (img.height - side) / 2;
          ctx.drawImage(img, sx, sy, side, side, 0, 0, size, size);
          resolve(canvas.toDataURL("image/webp", 0.9));
        };
        img.onerror = reject;
        img.src = String(reader.result);
      };
      reader.onerror = reject;
      reader.readAsDataURL(file);
    });
    draft.value.avatar = dataUrl;
  } catch {
    message.error("读取头像失败");
  }
}

function flattenModelOptions(agentId: string): {
  configId: string;
  options: { value: string; label: string; credit: string | null }[];
} {
  const cfg = store.cachedModels[agentId];
  const models = flattenModels(cfg);
  return {
    configId: cfg?.id ?? "",
    options: models.map((m) => ({
      value: m.value,
      label: m.label,
      credit: creditOf(m.description),
    })),
  };
}

const modelMeta = computed(() => (draft.value?.agentId ? flattenModelOptions(draft.value.agentId) : { configId: "", options: [] }));
const modelSelectOptions = computed(() => {
  const opts = [
    { value: "", label: "跟随 Agent 默认模型", credit: null as string | null },
    ...modelMeta.value.options,
  ];
  const cur = draft.value?.modelValue ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({
      value: cur,
      label: draft.value?.agentId ? resolveModelLabel(store.cachedModels[draft.value.agentId], cur) : cur,
      credit: null,
    });
  }
  return opts;
});
const thoughtConfigOpt = computed(() => (draft.value?.agentId ? store.cachedThoughts[draft.value.agentId] ?? null : null));
const thoughtSelectOptions = computed(() => {
  const opts = [
    { value: "", label: "跟随 Agent 默认" },
    ...flattenThoughtOptions(thoughtConfigOpt.value),
  ];
  const cur = draft.value?.thoughtValue ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({ value: cur, label: resolveThoughtLabel(thoughtConfigOpt.value, cur) });
  }
  return opts;
});
const probingCurrentModel = computed(() => Boolean(draft.value?.agentId && store.probingModels[draft.value.agentId]));

async function onRefreshModels() {
  if (!draft.value?.agentId) return;
  try {
    await refreshModels(draft.value.agentId, "");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

const piAgent = computed(() => isPiAgent(draft.value?.agentId ?? ""));

const permissionPolicy = computed<PermissionPolicy>({
  get() {
    if (piAgent.value) return "allow";
    if (!draft.value || draft.value.autoAllow == null) return "inherit";
    return draft.value.autoAllow ? "allow" : "ask";
  },
  set(v: PermissionPolicy) {
    if (!draft.value) return;
    draft.value.autoAllow = v === "inherit" ? null : v === "allow";
  },
});

const advancedSummary = computed(() => {
  if (!draft.value) return "";
  const val = draft.value.modelValue;
  const modelLabel = val
    ? resolveModelLabel(store.cachedModels[draft.value.agentId], val)
    : "跟随 Agent 模型";
  const thoughtVal = draft.value.thoughtValue;
  const thoughtLabel = thoughtVal ? resolveThoughtLabel(thoughtConfigOpt.value, thoughtVal) : "";
  const permLabel =
    piAgent.value || draft.value.autoAllow === true
      ? "完全权限"
      : draft.value.autoAllow === false
        ? "人工确认"
        : "跟随全局权限";
  return thoughtLabel ? `${modelLabel} · 思考 ${thoughtLabel} · ${permLabel}` : `${modelLabel} · ${permLabel}`;
});

function botAgentName(agentId: string): string {
  return store.agents.find((a) => a.id === agentId)?.name || agentId;
}

function botRunsOf(botId: string): Meta[] {
  return Object.values(store.metas)
    .filter((m) => m.botId === botId)
    .sort((a, b) => b.updatedAt - a.updatedAt);
}

function activeRunOf(botId: string): Meta | null {
  for (const m of botRunsOf(botId)) {
    const st = store.lives[m.id]?.status ?? m.status;
    if (st === "running" || st === "connecting") return m;
  }
  return null;
}

function latestRunOf(botId: string): Meta | null {
  return botRunsOf(botId)[0] ?? null;
}

async function openRun(m: Meta) {
  emit("update:open", false);
  await select(m.id);
}

function enabledScheduleCount(botId?: string | null): number {
  if (!botId) return 0;
  let n = 0;
  for (const j of store.schedules) {
    if (j.botId === botId && j.enabled) n++;
  }
  return n;
}

async function openScheduleConversation(convId: string) {
  if (!store.metas[convId]) {
    message.warning("该会话已被删除");
    return;
  }
  emit("update:open", false);
  try {
    await select(convId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function startCreate(fromList = false) {
  const agentId = pickDefaultAgentId();
  if (fromList) {
    openedAsCreate.value = false;
    prevSelectedId.value = selectedId.value;
  }
  creating.value = true;
  botPaneTab.value = "profile";
  selectedId.value = null;
  avatarPickerOpen.value = false;
  draft.value = {
    id: "",
    name: "",
    description: "",
    avatar: randomBotAvatar(),
    agentId,
    modelConfigId: "",
    modelValue: "",
    thoughtConfigId: "",
    thoughtValue: "",
    schedule: "",
    prompt: "",
    enabled: true,
    autoAllow: true,
  };
  draftSoul.value = "";
  draftMemory.value = DEFAULT_MEMORY;
  botFiles.value = null;
  origDraftJson.value = "";
  origSoul.value = "";
  origMemory.value = "";
  if (agentId) void probeModels(agentId, "");
}

function onClickCreateFromList() {
  guardUnsaved(() => startCreate(true));
}

function onClickSelectBot(bot: Bot) {
  if (!creating.value && selectedId.value === bot.id) return;
  guardUnsaved(() => void selectBot(bot));
}

async function selectBot(bot: Bot, initialTab: EditDocTab = "soul") {
  creating.value = false;
  botPaneTab.value = "profile";
  selectedId.value = bot.id;
  avatarPickerOpen.value = false;
  draft.value = JSON.parse(JSON.stringify(bot)) as Bot;
  botFiles.value = null;
  draftSoul.value = "";
  draftMemory.value = "";
  editDocTab.value = initialTab;
  origDraftJson.value = JSON.stringify(draft.value);
  origSoul.value = "";
  origMemory.value = "";
  if (bot.agentId) void probeModels(bot.agentId, "");
  await reloadBotFiles(bot.id);
}

async function reloadBotFiles(botId: string) {
  if (!botId) return;
  loadingFiles.value = true;
  try {
    const f = await api.getBotFiles(botId);
    if (selectedId.value !== botId || creating.value) return;
    const soulClean = draftSoul.value === origSoul.value;
    const memClean = draftMemory.value === origMemory.value;
    botFiles.value = f;
    origSoul.value = f.soul;
    origMemory.value = f.memory;
    if (soulClean) draftSoul.value = f.soul;
    if (memClean) draftMemory.value = f.memory;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    loadingFiles.value = false;
  }
}

function resetEdits() {
  if (!selectedId.value) return;
  const current = bots.value.find((b) => b.id === selectedId.value);
  if (current) void selectBot(current, editDocTab.value);
}

function cancelCreate() {
  if (!openedAsCreate.value && bots.value.length > 0) {
    const back = bots.value.find((b) => b.id === prevSelectedId.value) ?? bots.value[0];
    void selectBot(back);
  } else {
    emit("update:open", false);
  }
}

function onPickModel(value: string) {
  if (!draft.value) return;
  if (!value) {
    draft.value.modelConfigId = "";
    draft.value.modelValue = "";
  } else {
    draft.value.modelConfigId = modelMeta.value.configId || "model";
    draft.value.modelValue = value;
  }
}

function onPickThought(value: string) {
  if (!draft.value) return;
  if (!value) {
    draft.value.thoughtConfigId = "";
    draft.value.thoughtValue = "";
  } else {
    draft.value.thoughtConfigId = thoughtConfigOpt.value?.id || "thought_level";
    draft.value.thoughtValue = value;
  }
}

async function saveDraft(openAfterCreate = false): Promise<boolean> {
  if (!draft.value || savingBot.value) return false;
  const name = draft.value.name.trim();
  if (!name) {
    message.warning("请先给 Bot 起个名字");
    return false;
  }
  if (!draft.value.agentId) {
    message.warning("请选择默认 Agent");
    return false;
  }

  savingBot.value = true;
  const isNew = creating.value;
  try {
    const entry: Bot = {
      ...draft.value,
      name,
      avatar: (draft.value.avatar ?? "").trim() || makeBotAvatar(name),
    };
    const prevIds = new Set(bots.value.map((b) => b.id));
    const nextBots = isNew
      ? [...bots.value, entry]
      : bots.value.map((b) => (b.id === entry.id ? entry : b));
    await saveSettings({ bots: nextBots });
    const savedList = store.settings?.bots ?? [];
    const savedBot = isNew
      ? savedList.find((b) => !prevIds.has(b.id)) ?? savedList[savedList.length - 1]
      : savedList.find((b) => b.id === entry.id);

    if (savedBot) {
      const soulText =
        draftSoul.value.trim() ||
        `# ${name}\n\n你是拥有独立长期记忆（MEMORY.md）的常驻 Bot。用户在对话中交代的项目、偏好与结论请及时沉淀到 MEMORY.md，高风险操作前先确认。\n`;
      const memText = isNew ? DEFAULT_MEMORY : draftMemory.value;
      const savedFiles = await api.saveBotFiles(savedBot.id, soulText, memText);

      if (isNew && openAfterCreate) {
        selectedId.value = savedBot.id;
        creating.value = false;
        emit("update:open", false);
        await openBotChat(savedBot.id);
        message.success(`已创建并打开「${name}」`);
        return true;
      }

      creating.value = false;
      selectedId.value = savedBot.id;
      draft.value = JSON.parse(JSON.stringify(savedBot)) as Bot;
      botFiles.value = savedFiles;
      draftSoul.value = savedFiles.soul;
      draftMemory.value = savedFiles.memory;
      origDraftJson.value = JSON.stringify(draft.value);
      origSoul.value = savedFiles.soul;
      origMemory.value = savedFiles.memory;
    }

    message.success(isNew ? `Bot「${name}」已创建` : "已保存");
    return true;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
    return false;
  } finally {
    savingBot.value = false;
  }
}

async function confirmDelete() {
  const target = deleteTarget.value;
  deleteTarget.value = null;
  if (!target) return;
  try {
    const next = bots.value.filter((b) => b.id !== target.id);
    await saveSettings({ bots: next });
    message.success(`已移除「${target.name}」（记忆文件已保留在本地）`);
    if (next.length > 0) {
      void selectBot(next[0]);
    } else {
      openedAsCreate.value = true;
      startCreate();
    }
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function chatWithSelected() {
  if (!selectedId.value || openingChat.value) return;
  openingChat.value = true;
  try {
    if (isDirty.value) {
      const ok = await saveDraft(false);
      if (!ok) return;
    }
    emit("update:open", false);
    await openBotChat(selectedId.value);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    openingChat.value = false;
  }
}

async function revealBotDir() {
  if (!botFiles.value?.dir) return;
  try {
    await api.reveal(botFiles.value.dir);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}
</script>

<template>
  <Modal
    :open="props.open"
    :width="creating ? 560 : 800"
    :footer="null"
    :closable="false"
    wrap-class-name="xc-settings-modal"
    centered
    @cancel="emit('update:open', false)"
  >
    <div
      class="flex flex-col md:flex-row w-full overflow-hidden"
      :class="creating ? 'max-h-[min(88dvh,660px)]' : 'h-[min(88dvh,660px)] md:h-[min(80dvh,640px)] min-h-0 md:min-h-[480px]'"
    >
      <!-- Left Bots Rail (horizontal scrollable strip on mobile) -->
      <aside
        v-if="!creating"
        class="w-full md:w-[216px] flex-none bg-hover/35 border-0 border-b md:border-b-0 md:border-r border-solid border-line flex flex-col select-none"
      >
        <div class="flex-none px-3.5 pt-2.5 md:pt-3.5 pb-2 flex items-center justify-between gap-2">
          <div class="flex items-center gap-1.5">
            <span class="text-[12.5px] fw-600 text-ink">AI Bots</span>
            <span class="text-[10.5px] font-mono text-ink-3 px-1.5 rounded-full bg-hover">{{ bots.length }}</span>
          </div>
          <Tooltip title="新建 Bot">
            <button
              type="button"
              class="w-6 h-6 rounded-[7px] border border-solid border-line bg-modal text-ink-2 inline-grid place-items-center cursor-pointer transition-colors hover:border-line-strong hover:text-ink"
              aria-label="新建 Bot"
              @click="onClickCreateFromList"
            >
              <PlusOutlined class="text-[11px]" />
            </button>
          </Tooltip>
        </div>

        <div v-if="bots.length > 5" class="hidden md:block flex-none px-2.5 pb-2">
          <Input
            v-model:value="railFilter"
            size="small"
            allow-clear
            placeholder="筛选 Bot…"
          />
        </div>

        <nav class="flex-1 min-h-0 overflow-x-auto md:overflow-x-visible md:overflow-y-auto px-2.5 pb-2.5 flex flex-row md:flex-col gap-1.5 md:gap-1" aria-label="Bot 列表">
          <button
            v-for="b in filteredBots"
            :key="b.id"
            type="button"
            class="w-auto md:w-full flex-none px-2.5 md:px-2 py-1.5 md:py-2 border-0 rounded-[9px] flex items-center gap-2 md:gap-2.5 text-left cursor-pointer transition-all duration-130"
            :class="
              selectedId === b.id
                ? 'bg-modal text-ink shadow-card'
                : 'bg-transparent text-ink-2 hover:bg-hover hover:text-ink'
            "
            :aria-current="selectedId === b.id ? 'page' : undefined"
            @click="onClickSelectBot(b)"
          >
            <div class="relative flex-none">
              <span class="w-[26px] h-[26px] md:w-[30px] md:h-[30px] rounded-[8px] bg-surface border border-solid border-line grid place-items-center">
                <BotAvatar
                  :avatar="b.avatar"
                  :name="b.name"
                  :size="22"
                  :state="activeRunOf(b.id) ? 'working' : 'idle'"
                  :halo="false"
                />
              </span>
              <span
                v-if="activeRunOf(b.id)"
                class="absolute -right-[2px] -bottom-[2px] w-2.5 h-2.5 rounded-full bg-ok border-2 border-solid border-modal"
                title="运行中"
              />
            </div>
            <div class="min-w-0 md:flex-1">
              <div class="flex items-center gap-1 min-w-0">
                <span class="text-[12.5px] truncate max-w-[110px] md:max-w-none" :class="selectedId === b.id ? 'fw-600 text-ink' : 'fw-530'">
                  {{ b.name }}
                </span>
              </div>
              <div class="hidden md:block text-[10.5px] text-ink-3 truncate mt-[1px]">{{ b.description || botAgentName(b.agentId) }}</div>
            </div>
          </button>
        </nav>

        <div class="hidden md:block flex-none p-2.5 border-0 border-t border-solid border-line">
          <button
            type="button"
            class="w-full h-[30px] px-2.5 rounded-[8px] border border-solid border-line bg-modal/80 text-ink-2 text-[12px] fw-540 flex items-center justify-center gap-1.5 cursor-pointer transition-colors hover:bg-modal hover:border-line-strong hover:text-ink"
            @click="onClickCreateFromList"
          >
            <PlusOutlined class="text-[11px]" />
            <span>新建 Bot</span>
          </button>
        </div>
      </aside>

      <!-- Right Detail / Standalone Create Pane -->
      <div class="flex-1 min-w-0 min-h-0 flex flex-col bg-modal">
        <!-- Pane Header -->
        <header class="flex-none h-[50px] md:h-[54px] px-3.5 md:px-5 border-0 border-b border-solid border-line flex items-center justify-between gap-2 md:gap-3">
          <div class="min-w-0 flex items-center gap-2.5">
            <template v-if="creating">
              <button
                v-if="!openedAsCreate && bots.length > 0"
                type="button"
                class="inline-grid place-items-center w-7 h-7 -ml-1 border-0 p-0 rounded-[7px] bg-transparent text-ink-2 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
                aria-label="返回 Bot 列表"
                @click="cancelCreate"
              >
                <ArrowLeftOutlined class="text-[12.5px]" />
              </button>
              <div class="min-w-0">
                <div class="text-[14px] font-semibold text-ink leading-tight">新建 Bot</div>
                <div class="text-[11px] text-ink-3 mt-[1px]">定制专属角色、默认 Agent 与人设</div>
              </div>
            </template>
            <template v-else-if="draft">
              <span class="w-[30px] h-[30px] rounded-[8px] bg-hover border border-solid border-line grid place-items-center flex-none">
                <BotAvatar :avatar="draft.avatar" :name="draft.name" :size="24" :halo="false" />
              </span>
              <div class="min-w-0">
                <div class="flex items-center gap-2">
                  <span class="text-[14px] font-semibold text-ink truncate">{{ draft.name || "Bot" }}</span>
                  <span
                    v-if="isDirty"
                    class="inline-flex items-center gap-1 px-1.5 py-[1px] rounded-full bg-warn-soft text-[10.5px] fw-560 text-warn flex-none"
                  >
                    <i class="w-1.5 h-1.5 rounded-full bg-warn" /> 未保存
                  </span>
                </div>
                <div class="flex items-center gap-1.5 text-[11px] text-ink-3 mt-[1px]">
                  <span>{{ botAgentName(draft.agentId) }}</span>
                  <template v-if="selectedId && latestRunOf(selectedId)">
                    <span>·</span>
                    <button
                      type="button"
                      class="border-0 bg-transparent p-0 text-ink-2 text-[11px] cursor-pointer hover:text-ink hover:underline underline-offset-2"
                      @click="openRun(latestRunOf(selectedId!)!)"
                    >
                      最近会话 ({{ botRunsOf(selectedId).length }})
                    </button>
                  </template>
                </div>
              </div>
            </template>
          </div>

          <div class="flex items-center gap-1.5 flex-none">
            <template v-if="!creating && draft">
              <Button size="small" type="primary" :loading="openingChat" @click="chatWithSelected">
                <template #icon><MessageOutlined /></template>
                对话
              </Button>
              <Tooltip title="删除 Bot">
                <button
                  type="button"
                  class="inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-err-soft hover:text-err"
                  aria-label="删除 Bot"
                  @click="deleteTarget = draft"
                >
                  <DeleteOutlined class="text-[13px]" />
                </button>
              </Tooltip>
            </template>
            <button
              type="button"
              class="inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
              aria-label="关闭"
              @click="emit('update:open', false)"
            >
              <CloseOutlined class="text-[12.5px]" />
            </button>
          </div>
        </header>

        <!-- Sub-tabs for existing Bot (Profile vs Schedules) -->
        <div
          v-if="!creating && draft"
          class="flex-none px-5 py-2 border-0 border-b border-solid border-line bg-hover/20 flex items-center gap-1.5"
        >
          <button
            type="button"
            class="h-[26px] px-3 border-0 rounded-[7px] text-[12px] cursor-pointer transition-colors"
            :class="botPaneTab === 'profile' ? 'bg-ink-solid text-ink-inv fw-560' : 'bg-transparent text-ink-2 hover:bg-hover hover:text-ink'"
            @click="botPaneTab = 'profile'"
          >
            基础配置
          </button>
          <button
            type="button"
            class="h-[26px] px-3 border-0 rounded-[7px] text-[12px] inline-flex items-center gap-1.5 cursor-pointer transition-colors"
            :class="botPaneTab === 'schedules' ? 'bg-ink-solid text-ink-inv fw-560' : 'bg-transparent text-ink-2 hover:bg-hover hover:text-ink'"
            @click="botPaneTab = 'schedules'"
          >
            <ClockCircleOutlined class="text-[11.5px]" />
            <span>定时任务</span>
            <span
              v-if="enabledScheduleCount(draft.id) > 0"
              class="text-[10px] font-mono px-1.5 rounded-full"
              :class="botPaneTab === 'schedules' ? 'bg-modal/20 text-ink-inv' : 'bg-ok-soft text-ok'"
            >
              {{ enabledScheduleCount(draft.id) }}
            </span>
          </button>
        </div>

        <!-- Scheduled Tasks Pane -->
        <BotSchedulesPane
          v-if="!creating && draft && botPaneTab === 'schedules'"
          :bot-id="draft.id"
          :bot-name="draft.name || 'Bot'"
          @open-conversation="openScheduleConversation"
        />

        <!-- Scrollable Form Body -->
        <div v-else-if="draft" class="flex-1 min-h-0 overflow-y-auto px-5 py-4 flex flex-col gap-3.5">
          <!-- Card 1: Identity (Avatar + Name + Specialty) -->
          <div class="rounded-[12px] border border-solid border-line bg-hover/30 p-4 flex flex-col gap-3.5">
            <div class="flex items-center gap-4">
              <div class="relative flex-none">
                <Popover
                  v-model:open="avatarPickerOpen"
                  trigger="click"
                  placement="bottomLeft"
                  :arrow="false"
                >
                  <template #content>
                    <BotAvatarPicker
                      :avatar="draft.avatar"
                      :name="draft.name || 'Bot'"
                      @select="onSelectAoraAvatar"
                      @upload="
                        avatarPickerOpen = false;
                        avatarInputRef?.click();
                      "
                    />
                  </template>
                  <Tooltip title="点击定制角色外观（71 角色 / 配色 / 脸型 / 画风）" :mouse-enter-delay="0.35">
                    <button
                      type="button"
                      class="relative w-[64px] h-[64px] rounded-[16px] border border-solid border-line bg-modal inline-flex items-center justify-center cursor-pointer overflow-visible transition-transform duration-150 p-0 hover:scale-[1.03] shadow-card"
                      aria-label="定制 Bot 头像"
                    >
                      <BotAvatar
                        ref="previewAvatarRef"
                        :avatar="draft.avatar"
                        :name="draft.name || 'Bot'"
                        :size="56"
                        :state="creating ? 'happy' : 'idle'"
                        animated
                        interactive
                        :halo="false"
                      />
                    </button>
                  </Tooltip>
                </Popover>
              </div>

              <div class="flex-1 min-w-0 flex flex-col gap-1.5">
                <label class="text-[12px] fw-580 text-ink">
                  名称 <span class="text-err">*</span>
                </label>
                <Input
                  v-model:value="draft.name"
                  placeholder="给 Bot 起个名字，如：代码审查、前端专家、排障助手…"
                  class="!text-[13.5px] fw-560"
                />
                <div class="flex items-center gap-1.5 text-[11px] text-ink-3 min-w-0">
                  <span class="truncate flex-1 min-w-0">{{ draftAvatarSummary }}</span>
                  <button
                    type="button"
                    class="inline-flex items-center gap-1 h-[22px] px-1.5 rounded-[6px] border border-solid border-line bg-modal text-[11px] text-ink-2 cursor-pointer flex-none transition-colors hover:border-line-strong hover:text-ink active:scale-95"
                    aria-label="随机换一个角色"
                    @click="rollAvatar"
                  >
                    <SyncOutlined class="text-[10.5px]" />
                    <span>随机</span>
                  </button>
                  <button
                    type="button"
                    class="inline-flex items-center gap-1 h-[22px] px-1.5 rounded-[6px] border border-solid border-line bg-modal text-[11px] text-ink-2 cursor-pointer flex-none transition-colors hover:border-line-strong hover:text-ink"
                    @click="avatarPickerOpen = !avatarPickerOpen"
                  >
                    <SmileOutlined class="text-[10.5px]" />
                    <span>定制</span>
                  </button>
                  <button
                    type="button"
                    class="inline-flex items-center gap-1 h-[22px] px-1.5 rounded-[6px] border border-solid border-line bg-modal text-[11px] text-ink-2 cursor-pointer flex-none transition-colors hover:border-line-strong hover:text-ink"
                    @click="avatarInputRef?.click()"
                  >
                    <UploadOutlined class="text-[10.5px]" />
                    <span>上传</span>
                  </button>
                </div>
              </div>
            </div>

            <div class="flex flex-col gap-1.5">
              <label class="text-[12px] fw-580 text-ink flex items-center justify-between gap-2">
                <span>专长简介</span>
                <span class="text-[10.5px] fw-400 text-ink-3">用于协作空间花名册，帮助超管精准派发任务</span>
              </label>
              <Input
                v-model:value="draft.description"
                :maxlength="80"
                placeholder="一句话说明擅长什么，如：专注 Vue 前端交互与样式优化"
              />
            </div>
          </div>

          <!-- Card 2: Agent Engine -->
          <div class="rounded-[12px] border border-solid border-line bg-hover/30 p-4 flex flex-col gap-2.5">
            <label class="text-[12px] fw-580 text-ink">
              默认 Agent <span class="text-err">*</span>
            </label>
            <div class="flex flex-wrap gap-1.5">
              <button
                v-for="a in enabledAgents"
                :key="a.id"
                type="button"
                class="inline-flex items-center gap-1.5 h-[30px] px-2.5 rounded-[8px] border border-solid text-[12px] cursor-pointer transition-all duration-130"
                :class="
                  draft.agentId === a.id
                    ? 'border-ink-solid bg-modal text-ink fw-580 shadow-card'
                    : a.available
                      ? 'border-line bg-modal/60 text-ink-2 hover:border-line-strong hover:text-ink'
                      : 'border-dashed border-line bg-transparent text-ink-3 opacity-60 hover:opacity-100'
                "
                @click="onSelectAgent(a.id)"
              >
                <ProviderIcon :id="a.id" :name="a.name" :size="14" />
                <span>{{ a.name }}</span>
                <span v-if="!a.available" class="text-[10.5px] text-ink-3">未安装</span>
              </button>
            </div>
          </div>

          <!-- Card 3: SOUL.md & MEMORY.md -->
          <div class="rounded-[12px] border border-solid border-line bg-hover/30 p-4 flex flex-col gap-2">
            <template v-if="creating">
              <label class="text-[12px] fw-580 text-ink">角色与职责 (SOUL.md)</label>
              <Input.TextArea
                v-model:value="draftSoul"
                :auto-size="{ minRows: 4, maxRows: 7 }"
                placeholder="描述这个 Bot 的角色、擅长什么、以及边界要求（可留空，后续随时调整）"
              />
            </template>

            <template v-else>
              <div class="flex items-center justify-between gap-2">
                <div class="inline-flex items-center gap-[2px] p-[2px] rounded-[8px] bg-modal border border-solid border-line">
                  <button
                    type="button"
                    class="h-[24px] px-2.5 border-0 rounded-[6px] text-[11.5px] cursor-pointer transition-colors"
                    :class="editDocTab === 'soul' ? 'bg-ink-solid text-ink-inv fw-560' : 'bg-transparent text-ink-2 hover:text-ink'"
                    @click="editDocTab = 'soul'"
                  >
                    角色与职责 (SOUL.md)
                  </button>
                  <button
                    type="button"
                    class="h-[24px] px-2.5 border-0 rounded-[6px] text-[11.5px] cursor-pointer transition-colors"
                    :class="editDocTab === 'memory' ? 'bg-ink-solid text-ink-inv fw-560' : 'bg-transparent text-ink-2 hover:text-ink'"
                    @click="editDocTab = 'memory'"
                  >
                    长期记忆 (MEMORY.md)
                  </button>
                </div>

                <div v-if="botFiles" class="flex items-center gap-1 flex-none">
                  <Tooltip title="从磁盘重新读取">
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-3 text-[11px] cursor-pointer px-1.5 py-0.5 rounded hover:bg-hover hover:text-ink"
                      :disabled="loadingFiles"
                      @click="reloadBotFiles(botFiles.botId)"
                    >
                      <ReloadOutlined :spin="loadingFiles" /> 刷新
                    </button>
                  </Tooltip>
                  <Tooltip v-if="inApp" :title="botFiles.dir">
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-3 text-[11px] cursor-pointer px-1.5 py-0.5 rounded hover:bg-hover hover:text-ink"
                      @click="revealBotDir"
                    >
                      <FolderOpenOutlined /> 打开目录
                    </button>
                  </Tooltip>
                </div>
              </div>

              <Input.TextArea
                v-if="editDocTab === 'soul'"
                v-model:value="draftSoul"
                class="font-mono text-[12px]"
                :disabled="loadingFiles"
                :auto-size="{ minRows: 5, maxRows: 9 }"
                placeholder="角色职责、边界与审批原则…"
              />
              <Input.TextArea
                v-else
                v-model:value="draftMemory"
                class="font-mono text-[12px]"
                :disabled="loadingFiles"
                :auto-size="{ minRows: 5, maxRows: 9 }"
                placeholder="跨会话保留的项目路径、偏好与结论…"
              />
            </template>
          </div>


          <!-- Disclosure 2: Advanced Settings (Model + Permission) -->
          <details class="xc-disclosure rounded-[12px] border border-solid border-line bg-hover/30 px-4 py-3">
            <summary class="text-[12px] text-ink-2">
              <DownOutlined class="xc-disclosure-chevron text-[10px] text-ink-3 flex-none" />
              <span class="fw-580 text-ink">模型与权限</span>
              <span class="text-[11px] text-ink-3 ml-1.5 truncate">{{ advancedSummary }}</span>
            </summary>

            <div class="pt-3 mt-2.5 border-0 border-t border-solid border-line flex flex-col gap-3">
              <div class="flex items-center justify-between gap-3">
                <div class="flex items-center gap-1.5 flex-none">
                  <span class="text-[12px] text-ink-2">默认模型</span>
                  <Tooltip title="刷新模型与思考选项">
                    <button
                      v-if="draft.agentId"
                      type="button"
                      class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-3 text-[11px] cursor-pointer px-1 rounded hover:text-ink"
                      :disabled="probingCurrentModel"
                      @click="onRefreshModels"
                    >
                      <ReloadOutlined :spin="probingCurrentModel" />
                    </button>
                  </Tooltip>
                </div>
                <Select
                  :value="draft.modelValue || ''"
                  size="small"
                  class="w-[240px]"
                  :options="modelSelectOptions"
                  placeholder="跟随 Agent 默认模型"
                  @change="(v: unknown) => onPickModel(String(v ?? ''))"
                >
                  <template #optionRender="{ option }">
                    <div class="flex items-center justify-between gap-2 min-w-0">
                      <span class="truncate">{{ option.label }}</span>
                      <span
                        v-if="option.data?.credit"
                        class="text-[10.5px] font-mono px-1 rounded flex-none"
                        :class="isFreeCredit(option.data.credit) ? 'bg-ok-soft text-ok' : 'bg-hover text-ink-3'"
                      >
                        {{ isFreeCredit(option.data.credit) ? "免费" : option.data.credit }}
                      </span>
                    </div>
                  </template>
                </Select>
              </div>

              <div class="flex items-center justify-between gap-3">
                <span class="text-[12px] text-ink-2 flex-none">思考强度</span>
                <Select
                  :value="draft.thoughtValue || ''"
                  size="small"
                  class="w-[240px]"
                  :options="thoughtSelectOptions"
                  placeholder="跟随 Agent 默认"
                  @change="(v: unknown) => onPickThought(String(v ?? ''))"
                >
                  <template #optionRender="{ option }">
                    <div class="flex items-center gap-2 min-w-0">
                      <span
                        v-if="option.value"
                        class="effort-dot flex-none"
                        :class="`tier-${effortTierOf(String(option.value))}`"
                      />
                      <span class="truncate">{{ option.label }}</span>
                    </div>
                  </template>
                </Select>
              </div>

              <div class="flex items-center justify-between gap-2">
                <span class="text-[12px] text-ink-2">权限模式</span>
                <div class="flex items-center gap-2">
                  <span v-if="piAgent" class="text-[11px] text-ink-3">仅支持完全访问</span>
                  <div class="inline-flex items-center gap-[2px] p-[2px] rounded-[7px] bg-modal border border-solid border-line-strong">
                    <button
                      v-for="opt in [
                        { value: 'allow', label: '完全权限' },
                        { value: 'ask', label: '人工确认' },
                        { value: 'inherit', label: '跟随全局' },
                      ]"
                      :key="opt.value"
                      type="button"
                      :disabled="piAgent"
                      class="h-[23px] px-2.5 border-0 rounded-[5px] text-[11.5px] cursor-pointer whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-60"
                      :class="
                        permissionPolicy === opt.value
                          ? 'bg-ink-solid text-ink-inv fw-560'
                          : 'bg-transparent text-ink-2 hover:text-ink'
                      "
                      @click="permissionPolicy = opt.value as PermissionPolicy"
                    >
                      {{ opt.label }}
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </details>
        </div>

        <!-- Single Footer -->
        <footer
          v-if="creating"
          class="flex-none px-5 py-3 border-0 border-t border-solid border-line flex items-center justify-between gap-2 bg-modal"
        >
          <Button size="small" @click="cancelCreate">{{ !openedAsCreate && bots.length > 0 ? "返回" : "取消" }}</Button>
          <div class="flex items-center gap-2 flex-none">
            <Button size="small" :loading="savingBot" @click="saveDraft(false)">仅创建</Button>
            <Button size="small" type="primary" :loading="savingBot" @click="saveDraft(true)">
              <template #icon><MessageOutlined /></template>
              创建并对话
            </Button>
          </div>
        </footer>

        <footer
          v-else-if="draft && botPaneTab === 'profile'"
          class="flex-none px-5 py-3 border-0 border-t border-solid border-line flex items-center justify-between gap-2 bg-modal"
        >
          <span class="text-[11px] text-ink-3 truncate">SOUL.md 与 MEMORY.md 保存在本地 Bot 目录</span>
          <div class="flex items-center gap-2 flex-none">
            <Button v-if="isDirty" size="small" @click="resetEdits">重置</Button>
            <Button size="small" type="primary" :loading="savingBot" :disabled="!isDirty" @click="saveDraft(false)">
              保存更改
            </Button>
          </div>
        </footer>
      </div>
    </div>
  </Modal>

  <input
    ref="avatarInputRef"
    type="file"
    accept="image/*"
    class="hidden"
    @change="onBotAvatarPick"
  />

  <!-- Delete Confirm Modal -->
  <Modal
    :open="Boolean(deleteTarget)"
    :title="`删除 Bot「${deleteTarget?.name ?? ''}」？`"
    :width="380"
    centered
    ok-text="确认删除"
    ok-type="danger"
    cancel-text="取消"
    @ok="confirmDelete"
    @cancel="deleteTarget = null"
  >
    <p class="text-ink-2 m-0 text-[13px]">
      将移除此 Bot 配置。历史对话与磁盘上的 SOUL.md / MEMORY.md 不会被删除。
    </p>
  </Modal>
</template>
