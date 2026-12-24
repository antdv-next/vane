<script setup lang="ts">
import {
  CloseOutlined,
  FolderOpenOutlined,
  ReloadOutlined,
  SmileOutlined,
  SyncOutlined,
} from "@antdv-next/icons";
import { Icon } from "@iconify/vue";
import { Button, Input, InputNumber, Modal, Popover, Select, Switch, Tooltip, message } from "antdv-next";
import { computed, h, ref, watch, type VNode } from "vue";
import { api, inApp } from "../api";
import { randomBotAvatar, resolveBotAvatar } from "../botAvatar";
import {
  creditOf,
  effortTierOf,
  flattenModels,
  flattenThoughtOptions,
  isFreeCredit,
  resolveMemberInheritedModelLabel,
  resolveMemberInheritedThoughtLabel,
  resolveModelLabel,
  resolveThoughtLabel,
} from "../modelOptions";
import {
  createSpace,
  openBotPanel,
  probeModels,
  refreshAgents,
  refreshModels,
  store,
  updateSpace,
} from "../store";
import type { Bot, Space, SpaceFiles, SpaceInput, SpaceMemberOverride } from "../types";
import BotAvatar from "./BotAvatar.vue";
import BotAvatarPicker from "./BotAvatarPicker.vue";
import ProjectDialog from "./ProjectDialog.vue";
import SpaceAvatarStack, { type SpaceStackAvatar } from "./SpaceAvatarStack.vue";
import ProviderIcon from "./ProviderIcon.vue";

const props = defineProps<{
  open: boolean;
}>();

const emit = defineEmits<{
  "update:open": [boolean];
}>();

type PermPolicy = "inherit" | "allow" | "ask";
type DialogTab = "basic" | "leader" | "soul" | "memory" | "roster" | "bot";
type LeaderMode = "agent" | "bot";

const editId = computed(() => store.spaceDialogEditId);
const isEdit = computed(() => Boolean(editId.value && store.spaces[editId.value]));
const activeTab = ref<DialogTab>("basic");

const name = ref("");
const description = ref("");
const cwd = ref("");
const originalCwd = ref("");
const folderOpen = ref(false);
const leaderMode = ref<LeaderMode>("agent");
const leaderName = ref("超管");
const leaderAvatar = ref("");
const leaderAgentId = ref("");
const leaderModelConfigId = ref("");
const leaderModelValue = ref("");
const leaderThoughtConfigId = ref("");
const leaderThoughtValue = ref("");
const memberBotIds = ref<string[]>([]);
const memberOverrides = ref<Record<string, SpaceMemberOverride>>({});
const leadBotId = ref("");
const permPolicy = ref<PermPolicy>("inherit");
const approveDispatch = ref(false);
const DEFAULT_ROLE_WORKERS = 3;
const DEFAULT_SESSION_WORKERS = 8;
const maxRoleWorkers = ref<number | null>(DEFAULT_ROLE_WORKERS);
const maxSessionWorkers = ref<number | null>(DEFAULT_SESSION_WORKERS);
const worktreeMode = ref<Space["worktreeMode"]>();

const avatarPickerOpen = ref(false);
const previewAvatarRef = ref<InstanceType<typeof BotAvatar> | null>(null);
const files = ref<SpaceFiles | null>(null);
const draftSoul = ref("");
const draftMemory = ref("");
const draftLeader = ref("");
const defaultLeaderPrompt = ref("");
const loadingDefaultLeader = ref(false);
const leaderPromptTouched = ref(false);
const loadingFiles = ref(false);
const saving = ref(false);

const allBots = computed<Bot[]>(() => store.settings?.bots ?? []);
const selectedBots = computed<Bot[]>(() =>
  memberBotIds.value
    .map((id) => allBots.value.find((b) => b.id === id))
    .filter((b): b is Bot => Boolean(b)),
);

const memberDetailId = ref("");

const railBots = computed<Bot[]>(() =>
  allBots.value.filter((b) => memberBotIds.value.includes(b.id)),
);
const railAvatars = computed<SpaceStackAvatar[]>(() => {
  const out: SpaceStackAvatar[] = [];
  if (leaderMode.value === "agent") out.push({ avatar: leaderAvatar.value, name: leaderName.value || "超管" });
  for (const b of railBots.value) out.push({ avatar: b.avatar, name: b.name });
  return out;
});
const addableBots = computed<Bot[]>(() => allBots.value.filter((b) => !memberBotIds.value.includes(b.id)));

function cloneMemberOverrides(src?: Record<string, SpaceMemberOverride>): Record<string, SpaceMemberOverride> {
  const out: Record<string, SpaceMemberOverride> = {};
  if (!src) return out;
  for (const [id, ov] of Object.entries(src)) {
    if (ov && (ov.agentId || ov.modelValue || ov.thoughtValue)) {
      out[id] = {
        agentId: ov.agentId || "",
        modelConfigId: ov.modelValue ? ov.modelConfigId || "" : "",
        modelValue: ov.modelValue || "",
        thoughtConfigId: ov.thoughtValue ? ov.thoughtConfigId || "" : "",
        thoughtValue: ov.thoughtValue || "",
      };
    }
  }
  return out;
}

function hasMemberOverride(botId: string): boolean {
  const ov = memberOverrides.value[botId];
  return Boolean(ov?.agentId || ov?.modelValue || ov?.thoughtValue);
}

const detailBot = computed<Bot | null>(
  () => railBots.value.find((b) => b.id === memberDetailId.value) ?? null,
);
const detailOverride = computed<SpaceMemberOverride>(() =>
  detailBot.value ? memberOverrides.value[detailBot.value.id] ?? {} : {},
);
const detailEffectiveAgentId = computed(
  () => detailOverride.value.agentId || detailBot.value?.agentId || "",
);
const detailAgent = computed(() =>
  detailEffectiveAgentId.value ? store.agents.find((a) => a.id === detailEffectiveAgentId.value) ?? null : null,
);
const detailAgentOverridden = computed(() => {
  const b = detailBot.value;
  return Boolean(b && detailEffectiveAgentId.value && detailEffectiveAgentId.value !== b.agentId);
});
const detailBotDefaultAgentLabel = computed(() => {
  const b = detailBot.value;
  if (!b) return "Agent 默认";
  return botAgentName(b.agentId);
});
const memberAgentOptions = computed(() => {
  const opts = [
    { value: "", label: `跟随 Bot 设置（${detailBotDefaultAgentLabel.value}）` },
    ...enabledAgents.value.map((a) => ({ value: a.id, label: a.name })),
  ];
  const cur = detailOverride.value.agentId || "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({ value: cur, label: botAgentName(cur) });
  }
  return opts;
});
const memberModelMeta = computed(() =>
  detailEffectiveAgentId.value ? flattenModelOptions(detailEffectiveAgentId.value) : { configId: "", options: [] },
);
const detailBotDefaultModelLabel = computed(() => {
  const b = detailBot.value;
  if (!b) return "Agent 默认";
  return resolveMemberInheritedModelLabel(
    b.agentId,
    b.modelValue,
    detailEffectiveAgentId.value,
    store.cachedModels[detailEffectiveAgentId.value],
  );
});
const detailModelInheritedLabel = computed(() =>
  detailAgentOverridden.value ? "跟随 Agent 默认" : `跟随 Bot 设置（${detailBotDefaultModelLabel.value}）`,
);
const memberModelOptions = computed(() => {
  const opts = [
    { value: "", label: detailModelInheritedLabel.value, credit: null as string | null },
    ...memberModelMeta.value.options,
  ];
  const cur = detailOverride.value.modelValue ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({
      value: cur,
      label: detailEffectiveAgentId.value ? resolveModelLabel(store.cachedModels[detailEffectiveAgentId.value], cur) : cur,
      credit: null,
    });
  }
  return opts;
});
const memberThoughtOpt = computed(() =>
  detailEffectiveAgentId.value ? store.cachedThoughts[detailEffectiveAgentId.value] ?? null : null,
);
const detailBotDefaultThoughtLabel = computed(() => {
  const b = detailBot.value;
  if (!b) return "Agent 默认";
  return resolveMemberInheritedThoughtLabel(
    b.agentId,
    b.thoughtValue,
    detailEffectiveAgentId.value,
    memberThoughtOpt.value,
  );
});
const detailThoughtInheritedLabel = computed(() =>
  detailAgentOverridden.value ? "跟随 Agent 默认" : `跟随 Bot 设置（${detailBotDefaultThoughtLabel.value}）`,
);
const memberThoughtOptions = computed(() => {
  const opts = [
    { value: "", label: detailThoughtInheritedLabel.value },
    ...flattenThoughtOptions(memberThoughtOpt.value),
  ];
  const cur = detailOverride.value.thoughtValue ?? "";
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({ value: cur, label: resolveThoughtLabel(memberThoughtOpt.value, cur) });
  }
  return opts;
});
const probingMemberModel = computed(() =>
  Boolean(detailEffectiveAgentId.value && store.probingModels[detailEffectiveAgentId.value]),
);

function savedSpaceEffectiveAgent(botId: string, bot: Bot): string {
  const sp = savedSpace.value;
  const savedOv = sp?.memberOverrides?.[botId];
  return savedOv?.agentId || bot.agentId;
}

const savedSpace = computed(() => {
  if (!isEdit.value || !editId.value) return null;
  return store.spaces[editId.value] ?? null;
});

/** Members whose effective Agent differs from the saved space (sessions cannot resume). */
const pendingAgentSwitchMembers = computed(() => {
  const sp = savedSpace.value;
  if (!sp) return [] as { botId: string; botName: string; from: string; to: string }[];
  const out: { botId: string; botName: string; from: string; to: string }[] = [];
  for (const id of memberBotIds.value) {
    const b = allBots.value.find((x) => x.id === id);
    if (!b) continue;
    const prev = savedSpaceEffectiveAgent(id, b);
    const next = memberOverrides.value[id]?.agentId || b.agentId;
    if (prev !== next) {
      out.push({ botId: id, botName: b.name, from: botAgentName(prev), to: botAgentName(next) });
    }
  }
  return out;
});

const detailAgentChanged = computed(() => {
  const b = detailBot.value;
  const sp = savedSpace.value;
  if (!b || !sp) return false;
  return savedSpaceEffectiveAgent(b.id, b) !== detailEffectiveAgentId.value;
});

async function onRefreshAgentModels(agentId: string) {
  if (!agentId) return;
  try {
    await refreshModels(agentId, cwd.value || "");
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

function updateMemberOverride(botId: string, patch: Partial<SpaceMemberOverride>) {
  const prev = memberOverrides.value[botId] ?? {};
  const merged: SpaceMemberOverride = { ...prev, ...patch };
  const next = { ...memberOverrides.value };
  if (merged.agentId || merged.modelValue || merged.thoughtValue) {
    next[botId] = {
      agentId: merged.agentId || "",
      modelConfigId: merged.modelValue ? merged.modelConfigId || "" : "",
      modelValue: merged.modelValue || "",
      thoughtConfigId: merged.thoughtValue ? merged.thoughtConfigId || "" : "",
      thoughtValue: merged.thoughtValue || "",
    };
  } else {
    delete next[botId];
  }
  memberOverrides.value = next;
}

function onPickMemberAgent(value: string) {
  const b = detailBot.value;
  if (!b) return;
  const agentId = value || "";
  updateMemberOverride(b.id, {
    agentId,
    // Model / thought overrides belong to the previous Agent; reset them so
    // the new provider starts from its own defaults.
    modelConfigId: "",
    modelValue: "",
    thoughtConfigId: "",
    thoughtValue: "",
  });
  if (agentId) void probeModels(agentId, cwd.value || "");
}

function onPickMemberModel(value: string) {
  const b = detailBot.value;
  if (!b) return;
  const modelValue = value || "";
  updateMemberOverride(b.id, {
    modelConfigId: modelValue ? memberModelMeta.value.configId || "model" : "",
    modelValue,
  });
}

function onPickMemberThought(value: string) {
  const b = detailBot.value;
  if (!b) return;
  const thoughtValue = value || "";
  updateMemberOverride(b.id, {
    thoughtConfigId: thoughtValue ? memberThoughtOpt.value?.id || "thought_level" : "",
    thoughtValue,
  });
}

function resetDetailMemberOverride() {
  const b = detailBot.value;
  if (!b) return;
  updateMemberOverride(b.id, {
    agentId: "",
    modelConfigId: "",
    modelValue: "",
    thoughtConfigId: "",
    thoughtValue: "",
  });
}

function selectMemberDetail(b: Bot) {
  memberDetailId.value = b.id;
  activeTab.value = "bot";
  const agentId = memberOverrides.value[b.id]?.agentId || b.agentId;
  void probeModels(agentId, cwd.value || "");
}

const railNav = computed<{ key: DialogTab; label: string; icon: string }[]>(() => {
  const items: { key: DialogTab; label: string; icon: string }[] = [
    { key: "basic", label: "空间基础", icon: "lucide:hash" },
    { key: "leader", label: "空间超管", icon: "lucide:crown" },
  ];
  if (isEdit.value) {
    items.push(
      { key: "soul", label: "SOUL.md", icon: "lucide:file-text" },
      { key: "memory", label: "MEMORY.md", icon: "lucide:brain" },
      { key: "roster", label: "ROSTER.md", icon: "lucide:users-round" },
    );
  }
  return items;
});

const activePaneTitle = computed(() => {
  if (activeTab.value === "bot") return detailBot.value?.name || "成员详情";
  return railNav.value.find((x) => x.key === activeTab.value)?.label ?? "空间设置";
});

function editDetailBot() {
  if (!detailBot.value) return;
  emit("update:open", false);
  openBotPanel({ botId: detailBot.value.id });
}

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

const leaderModelMeta = computed(() =>
  leaderAgentId.value ? flattenModelOptions(leaderAgentId.value) : { configId: "", options: [] },
);
const leaderModelOptions = computed(() => {
  const opts = [
    { value: "", label: "跟随 Agent 默认模型", credit: null as string | null },
    ...leaderModelMeta.value.options,
  ];
  const cur = leaderModelValue.value;
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({
      value: cur,
      label: leaderAgentId.value ? resolveModelLabel(store.cachedModels[leaderAgentId.value], cur) : cur,
      credit: null,
    });
  }
  return opts;
});
const leaderThoughtOpt = computed(() =>
  leaderAgentId.value ? store.cachedThoughts[leaderAgentId.value] ?? null : null,
);
const leaderThoughtOptions = computed(() => {
  const opts = [
    { value: "", label: "跟随 Agent 默认" },
    ...flattenThoughtOptions(leaderThoughtOpt.value),
  ];
  const cur = leaderThoughtValue.value;
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.push({ value: cur, label: resolveThoughtLabel(leaderThoughtOpt.value, cur) });
  }
  return opts;
});
const probingLeaderModel = computed(() => Boolean(leaderAgentId.value && store.probingModels[leaderAgentId.value]));

function botAgentName(agentId: string): string {
  return store.agents.find((a) => a.id === agentId)?.name || agentId;
}

function rollLeaderAvatar() {
  const resolved = resolveBotAvatar(leaderAvatar.value, leaderName.value || "超管");
  const currentChar = resolved.kind === "aora" ? resolved.spec.character : undefined;
  leaderAvatar.value = randomBotAvatar(currentChar);
  previewAvatarRef.value?.bounce(0.85);
}

function onSelectLeaderAvatar(nextAvatar: string) {
  leaderAvatar.value = nextAvatar;
  previewAvatarRef.value?.bounce(0.75);
}

watch(leaderAgentId, (agentId) => {
  if (!props.open || !agentId) return;
  void probeModels(agentId, cwd.value || "");
});

function onSelectLeaderAgent(agentId: string) {
  if (leaderAgentId.value === agentId) return;
  leaderAgentId.value = agentId;
  leaderModelConfigId.value = "";
  leaderModelValue.value = "";
  leaderThoughtConfigId.value = "";
  leaderThoughtValue.value = "";
  void probeModels(agentId, cwd.value || "");
}

watch(
  () => props.open,
  async (open) => {
    if (!open) return;
    void refreshAgents();
    activeTab.value = "basic";
    avatarPickerOpen.value = false;
    files.value = null;
    draftSoul.value = "";
    draftMemory.value = "";
    draftLeader.value = "";
    leaderPromptTouched.value = false;
    void ensureDefaultLeaderPrompt();
    if (isEdit.value && editId.value) {
      const sp = store.spaces[editId.value];
      name.value = sp.name;
      description.value = sp.description ?? "";
      cwd.value = sp.cwd ?? "";
      originalCwd.value = sp.cwd ?? "";
      const mode: LeaderMode =
        sp.leaderMode === "agent" || (!sp.leaderMode && Boolean(sp.leaderAgentId)) ? "agent" : "bot";
      leaderMode.value = mode;
      leaderName.value = sp.leaderName || "超管";
      leaderAvatar.value = sp.leaderAvatar || randomBotAvatar();
      leaderAgentId.value = sp.leaderAgentId || pickDefaultAgentId();
      leaderModelConfigId.value = sp.leaderModelConfigId || "";
      leaderModelValue.value = sp.leaderModelValue || "";
      leaderThoughtConfigId.value = sp.leaderThoughtConfigId || "";
      leaderThoughtValue.value = sp.leaderThoughtValue || "";
      memberBotIds.value = [...(sp.memberBotIds ?? [])];
      memberOverrides.value = cloneMemberOverrides(sp.memberOverrides);
      leadBotId.value = sp.leadBotId || memberBotIds.value[0] || "";
      permPolicy.value = sp.autoAllow == null ? "inherit" : sp.autoAllow ? "allow" : "ask";
      approveDispatch.value = Boolean(sp.approveDispatch);
      maxRoleWorkers.value = sp.maxRoleWorkers || DEFAULT_ROLE_WORKERS;
      maxSessionWorkers.value = sp.maxSessionWorkers || DEFAULT_SESSION_WORKERS;
      worktreeMode.value = sp.worktreeMode;
      if (leaderMode.value === "agent" && leaderAgentId.value) {
        void probeModels(leaderAgentId.value, sp.cwd || "");
      }
      await reloadFiles(sp.id);
    } else {
      name.value = "";
      description.value = "";
      cwd.value = "";
      originalCwd.value = "";
      leaderMode.value = "agent";
      leaderName.value = "超管";
      leaderAvatar.value = randomBotAvatar();
      leaderAgentId.value = pickDefaultAgentId();
      leaderModelConfigId.value = "";
      leaderModelValue.value = "";
      leaderThoughtConfigId.value = "";
      leaderThoughtValue.value = "";
      memberBotIds.value = [];
      memberOverrides.value = {};
      leadBotId.value = "";
      permPolicy.value = "inherit";
      approveDispatch.value = false;
      maxRoleWorkers.value = DEFAULT_ROLE_WORKERS;
      maxSessionWorkers.value = DEFAULT_SESSION_WORKERS;
      worktreeMode.value = undefined;
      if (leaderAgentId.value) {
        void probeModels(leaderAgentId.value, "");
      }
      const defPrompt = await ensureDefaultLeaderPrompt();
      if (props.open && !isEdit.value && !leaderPromptTouched.value) {
        draftLeader.value = defPrompt;
      }
    }
    memberDetailId.value = allBots.value.find((b) => memberBotIds.value.includes(b.id))?.id ?? "";
  },
  { immediate: true },
);

async function ensureDefaultLeaderPrompt(): Promise<string> {
  if (defaultLeaderPrompt.value) return defaultLeaderPrompt.value;
  loadingDefaultLeader.value = true;
  try {
    const text = await api.defaultSpaceLeaderPrompt();
    defaultLeaderPrompt.value = text;
    return text;
  } catch {
    return defaultLeaderPrompt.value;
  } finally {
    loadingDefaultLeader.value = false;
  }
}

async function resetLeaderPromptToDefault() {
  const text = await ensureDefaultLeaderPrompt();
  if (!text) return;
  draftLeader.value = text;
  leaderPromptTouched.value = true;
}

async function reloadFiles(spaceId: string) {
  loadingFiles.value = true;
  try {
    const f = await api.getSpaceFiles(spaceId);
    if (editId.value !== spaceId) return;
    files.value = f;
    draftSoul.value = f.soul;
    draftMemory.value = f.memory;
    draftLeader.value = f.leader;
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    loadingFiles.value = false;
  }
}

function toggleMember(botId: string) {
  const exists = memberBotIds.value.includes(botId);
  if (exists) {
    memberBotIds.value = memberBotIds.value.filter((id) => id !== botId);
    if (botId in memberOverrides.value) {
      const next = { ...memberOverrides.value };
      delete next[botId];
      memberOverrides.value = next;
    }
    if (leadBotId.value === botId) {
      leadBotId.value = memberBotIds.value[0] ?? "";
    }
    if (memberDetailId.value === botId) {
      const nextBot = railBots.value[0];
      if (nextBot) {
        memberDetailId.value = nextBot.id;
      } else {
        memberDetailId.value = "";
        if (activeTab.value === "bot") activeTab.value = "basic";
      }
    }
  } else {
    memberBotIds.value = [...memberBotIds.value, botId];
    if (!leadBotId.value) {
      leadBotId.value = botId;
    }
  }
}

function setLeadBot(botId: string) {
  if (!memberBotIds.value.includes(botId)) {
    memberBotIds.value = [...memberBotIds.value, botId];
  }
  leadBotId.value = botId;
}

function onPickLeaderModel(value: string) {
  leaderModelValue.value = value || "";
  leaderModelConfigId.value = value ? leaderModelMeta.value.configId || "model" : "";
}

function onPickLeaderThought(value: string) {
  leaderThoughtValue.value = value || "";
  leaderThoughtConfigId.value = value ? leaderThoughtOpt.value?.id || "thought_level" : "";
}

const cwdSelectOpen = ref(false);

function normalizeDirPath(p: string): string {
  const trimmed = p.trim().replace(/\\/g, "/");
  if (!trimmed) return "";
  if (trimmed === "/" || /^[a-zA-Z]:\/?$/.test(trimmed)) return trimmed.replace(/\/?$/, "/");
  return trimmed.replace(/\/+$/, "");
}

function shortDirName(p: string): string {
  const norm = normalizeDirPath(p);
  return norm.split("/").filter(Boolean).pop() || norm || p;
}

function displayDirPath(p: string): string {
  const norm = normalizeDirPath(p);
  const home = normalizeDirPath(store.boot?.home ?? "");
  if (home && norm === home) return "~";
  if (home && norm.startsWith(`${home}/`)) return `~${norm.slice(home.length)}`;
  return norm;
}

const projectOptions = computed(() => {
  const seen = new Set<string>();
  const list: { value: string; label: string; path: string; displayPath: string }[] = [];
  for (const raw of [...(store.settings?.recentDirs ?? []), cwd.value]) {
    const dir = normalizeDirPath(raw ?? "");
    if (!dir || seen.has(dir)) continue;
    seen.add(dir);
    list.push({ value: dir, label: shortDirName(dir), path: dir, displayPath: displayDirPath(dir) });
  }
  return list;
});

function filterProject(input: string, option: { label?: string; path?: string; displayPath?: string }) {
  const q = input.trim().toLowerCase();
  if (!q) return true;
  return Boolean(
    option.label?.toLowerCase().includes(q) ||
      option.path?.toLowerCase().includes(q) ||
      option.displayPath?.toLowerCase().includes(q),
  );
}

function onPickCwd(picked: string) {
  const next = normalizeDirPath(picked);
  cwd.value = next;
  if (!isEdit.value && !name.value.trim() && next) {
    name.value = shortDirName(next);
  }
  if (leaderMode.value === "agent" && leaderAgentId.value) {
    void probeModels(leaderAgentId.value, next);
  }
}

function clearCwd() {
  cwd.value = "";
  if (leaderMode.value === "agent" && leaderAgentId.value) {
    void probeModels(leaderAgentId.value, "");
  }
}

function onProjectSelectChange(value: unknown) {
  const next = typeof value === "string" ? value : "";
  if (!next) {
    clearCwd();
    return;
  }
  onPickCwd(next);
}

function clearProjectFromPopup() {
  cwdSelectOpen.value = false;
  clearCwd();
}

function openProjectDialog() {
  cwdSelectOpen.value = false;
  folderOpen.value = true;
}

function renderProjectPopup(menu: VNode) {
  const item = (label: string, onClick: () => void) =>
    h(
      "button",
      {
        type: "button",
        class: "xc-cwd-popup-item",
        onMousedown: (e: MouseEvent) => e.preventDefault(),
        onClick,
      },
      label,
    );
  return h("div", { class: "xc-cwd-popup" }, [
    menu,
    h("div", { class: "xc-cwd-popup-divider" }),
    item("不使用工作目录", clearProjectFromPopup),
    item("添加工作目录", openProjectDialog),
  ]);
}

async function revealSpaceDir() {
  if (!files.value?.dir) return;
  try {
    await api.reveal(files.value.dir);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

async function persistSpaceSave(cleanedOverrides: Record<string, SpaceMemberOverride>) {
  const trimmedName = name.value.trim();
  const input: SpaceInput = {
    name: trimmedName,
    description: description.value.trim(),
    cwd: cwd.value.trim(),
    leaderMode: leaderMode.value,
    leaderName: leaderMode.value === "agent" ? leaderName.value.trim() || "超管" : "",
    leaderAvatar: leaderMode.value === "agent" ? leaderAvatar.value : "",
    leaderAgentId: leaderMode.value === "agent" ? leaderAgentId.value : "",
    leaderModelConfigId: leaderMode.value === "agent" && leaderModelValue.value ? leaderModelConfigId.value : "",
    leaderModelValue: leaderMode.value === "agent" ? leaderModelValue.value : "",
    leaderThoughtConfigId: leaderMode.value === "agent" && leaderThoughtValue.value ? leaderThoughtConfigId.value : "",
    leaderThoughtValue: leaderMode.value === "agent" ? leaderThoughtValue.value : "",
    leadBotId: leaderMode.value === "bot" ? leadBotId.value || memberBotIds.value[0] || "" : "",
    memberBotIds: [...memberBotIds.value],
    memberOverrides: Object.keys(cleanedOverrides).length ? cleanedOverrides : undefined,
    autoAllow: permPolicy.value === "inherit" ? null : permPolicy.value === "allow",
    approveDispatch: approveDispatch.value,
    // No UI yet, but leaving it out would reset what the space already uses.
    worktreeMode: worktreeMode.value,
    maxRoleWorkers: maxRoleWorkers.value || DEFAULT_ROLE_WORKERS,
    maxSessionWorkers: maxSessionWorkers.value || DEFAULT_SESSION_WORKERS,
    leaderPrompt: !isEdit.value && (leaderPromptTouched.value || Boolean(draftLeader.value)) ? draftLeader.value : undefined,
  };
  saving.value = true;
  try {
    if (isEdit.value && editId.value) {
      await updateSpace(editId.value, input);
      if (files.value) {
        const savedFiles = await api.saveSpaceFiles(
          editId.value,
          draftSoul.value,
          draftMemory.value,
          draftLeader.value,
        );
        files.value = savedFiles;
      }
      message.success("协作空间已更新");
    } else {
      await createSpace(input);
      message.success("协作空间已创建");
    }
    emit("update:open", false);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    saving.value = false;
  }
}

function submit() {
  if (saving.value) return;
  const trimmedName = name.value.trim();
  if (!trimmedName) {
    message.warning("请填写协作空间名称");
    activeTab.value = "basic";
    return;
  }
  if (leaderMode.value === "agent" && !leaderAgentId.value) {
    message.warning("请为空间超管 Bot 选择底层 Agent");
    activeTab.value = "leader";
    return;
  }
  if (leaderMode.value === "bot" && memberBotIds.value.length === 0) {
    message.warning("请至少选择 1 个成员 Bot 担任超管，或切回空间专属超管 Bot");
    activeTab.value = "leader";
    return;
  }

  const cleanedOverrides: Record<string, SpaceMemberOverride> = {};
  for (const id of memberBotIds.value) {
    const ov = memberOverrides.value[id];
    if (ov && (ov.agentId || ov.modelValue || ov.thoughtValue)) {
      cleanedOverrides[id] = {
        agentId: ov.agentId || "",
        modelConfigId: ov.modelValue ? ov.modelConfigId || "" : "",
        modelValue: ov.modelValue || "",
        thoughtConfigId: ov.thoughtValue ? ov.thoughtConfigId || "" : "",
        thoughtValue: ov.thoughtValue || "",
      };
    }
  }

  if (pendingAgentSwitchMembers.value.length > 0) {
    const names = pendingAgentSwitchMembers.value
      .map((m) => `${m.botName}（${m.from} → ${m.to}）`)
      .join("、");
    Modal.confirm({
      title: "切换成员供应商",
      content: `${names}：该成员在当前空间的旧会话无法续接，下一条消息将新建会话。`,
      okText: "继续保存",
      cancelText: "取消",
      onOk: () => persistSpaceSave(cleanedOverrides),
    });
    return;
  }
  void persistSpaceSave(cleanedOverrides);
}
</script>

<template>
  <Modal
    :open="props.open"
    :width="isEdit ? 760 : 680"
    :footer="null"
    :closable="false"
    wrap-class-name="xc-settings-modal"
    centered
    @cancel="emit('update:open', false)"
  >
    <div class="flex flex-col md:flex-row h-[min(88dvh,660px)] md:h-[min(82dvh,640px)] min-h-0 md:min-h-[460px] bg-modal overflow-hidden">
      <!-- Full-Height Left Rail (compact top bar on mobile) -->
      <aside class="w-full md:w-[204px] flex-none min-h-0 border-0 border-b md:border-b-0 md:border-r border-solid border-line bg-hover/35 flex flex-col select-none">
        <!-- Compact Space Identity -->
        <div class="flex-none h-[44px] md:h-[48px] px-3.5 flex items-center gap-2 border-0 border-b border-solid border-line/70">
          <SpaceAvatarStack :avatars="railAvatars" :size="28" />
          <span class="text-[13px] fw-600 text-ink truncate min-w-0 flex-1">
            {{ isEdit ? (name || "协作空间") : "新建协作空间" }}
          </span>
          <button
            type="button"
            class="md:hidden inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors hover:bg-active hover:text-ink"
            aria-label="关闭空间设置"
            @click="emit('update:open', false)"
          >
            <CloseOutlined class="text-[13px]" />
          </button>
        </div>

        <nav class="flex-none px-2.5 pt-2 md:pt-2.5 pb-2 flex flex-row md:flex-col overflow-x-auto md:overflow-x-visible gap-1 md:gap-[2px]">
            <button
              v-for="item in railNav"
              :key="item.key"
              type="button"
              class="h-[31px] px-2.5 rounded-[8px] border-0 flex items-center gap-1.5 md:gap-2 text-[12.5px] whitespace-nowrap text-left cursor-pointer transition-colors duration-120 flex-none"
              :class="activeTab === item.key ? 'bg-modal text-ink fw-580 shadow-card' : 'bg-transparent text-ink-2 hover:bg-hover hover:text-ink'"
              @click="activeTab = item.key"
            >
              <Icon
                :icon="item.icon"
                :width="13.5"
                :height="13.5"
                class="flex-none"
                :class="item.key === 'leader' ? 'text-warn' : 'opacity-75'"
              />
              <span class="truncate">{{ item.label }}</span>
            </button>
          </nav>

          <div class="hidden md:block flex-none mx-3 my-1 h-[1px] bg-line" />

          <div class="hidden md:flex flex-none px-3.5 py-1.5 text-[10.5px] fw-600 uppercase tracking-[0.04em] text-ink-3 items-center justify-between">
            <span>协作成员 · {{ railBots.length }}</span>
            <Popover trigger="click" placement="bottomRight" :arrow="false">
              <template #content>
                <div class="w-[220px] max-h-[240px] overflow-y-auto flex flex-col gap-[2px] -mx-2 -my-1 py-1">
                  <button
                    v-for="b in addableBots"
                    :key="b.id"
                    type="button"
                    class="mx-2 min-w-0 px-2 py-1.5 rounded-[8px] border-0 flex items-center gap-2 text-left cursor-pointer transition-colors duration-120 bg-transparent hover:bg-hover"
                    @click="toggleMember(b.id)"
                  >
                    <span class="w-[22px] h-[22px] grid place-items-center flex-none">
                      <BotAvatar :avatar="b.avatar" :name="b.name" :size="18" :halo="false" />
                    </span>
                    <span class="min-w-0 flex-1 flex flex-col">
                      <span class="text-[12px] fw-540 text-ink truncate">{{ b.name }}</span>
                      <span class="text-[10.5px] text-ink-3 truncate">{{ botAgentName(b.agentId) }}</span>
                    </span>
                    <Icon icon="lucide:plus" :width="12" :height="12" class="text-ink-3 flex-none" />
                  </button>
                  <div v-if="addableBots.length === 0" class="px-3 py-3 text-[11.5px] text-ink-3 text-center">
                    全部 Bot 都已加入频道
                  </div>
                </div>
              </template>
              <Tooltip title="邀请 Bot 加入空间">
                <button
                  type="button"
                  class="w-[20px] h-[20px] rounded-[5px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors hover:bg-active hover:text-ink"
                  aria-label="添加 Bot 到空间"
                >
                  <Icon icon="lucide:plus" :width="13" :height="13" />
                </button>
              </Tooltip>
            </Popover>
          </div>

          <div class="hidden md:flex flex-1 min-h-0 overflow-y-auto px-2.5 pb-2.5 flex-col gap-[2px]">
            <template v-if="railBots.length > 0">
              <button
                v-for="b in railBots"
                :key="b.id"
                type="button"
                class="group/row w-full min-w-0 px-2 py-1.5 rounded-[8px] border-0 flex items-center gap-2 text-left cursor-pointer transition-colors duration-120"
                :class="activeTab === 'bot' && memberDetailId === b.id ? 'bg-modal text-ink shadow-card' : 'bg-transparent hover:bg-hover'"
                @click="selectMemberDetail(b)"
              >
                <span class="w-[24px] h-[24px] grid place-items-center flex-none">
                  <BotAvatar :avatar="b.avatar" :name="b.name" :size="20" :halo="false" />
                </span>
                <span class="min-w-0 flex-1 flex flex-col">
                  <span class="flex items-center gap-1 min-w-0">
                    <span
                      class="text-[12px] truncate"
                      :class="activeTab === 'bot' && memberDetailId === b.id ? 'fw-580 text-ink' : 'fw-520 text-ink-2'"
                    >
                      {{ b.name }}
                    </span>
                    <Icon
                      v-if="leaderMode === 'bot' && leadBotId === b.id"
                      icon="lucide:crown"
                      :width="10"
                      :height="10"
                      class="text-warn flex-none"
                    />
                  </span>
                  <span class="text-[10.5px] text-ink-3 truncate">
                    {{ botAgentName(memberOverrides[b.id]?.agentId || b.agentId) }}<template v-if="hasMemberOverride(b.id)"> · 自定义</template>
                  </span>
                </span>
                <span
                  title="移出空间"
                  class="w-[18px] h-[18px] rounded-[5px] border-0 bg-transparent text-ink-3 inline-grid place-items-center flex-none opacity-0 group-hover/row:opacity-100 hover:bg-err-soft hover:text-err transition-opacity duration-120"
                  @click.stop="toggleMember(b.id)"
                >
                  <Icon icon="lucide:x" :width="10" :height="10" />
                </span>
              </button>
            </template>
            <div v-else class="px-2 py-3 text-[11px] text-ink-3 leading-[1.55] text-center">
              暂无协作成员<br />点击右上角 + 添加 Bot
            </div>
          </div>
        </aside>

      <!-- Right Content Pane -->
      <div class="flex-1 min-w-0 min-h-0 flex flex-col bg-modal">
        <!-- Slim Contextual Pane Header -->
        <header class="hidden md:flex flex-none h-[48px] px-5 border-0 border-b border-solid border-line/70 items-center justify-between gap-2">
          <span class="text-[13.5px] fw-600 text-ink truncate">{{ activePaneTitle }}</span>
          <div class="flex items-center gap-1 flex-none">
            <template v-if="isEdit && (activeTab === 'leader' || activeTab === 'soul' || activeTab === 'memory' || activeTab === 'roster')">
              <Tooltip v-if="files?.dir && inApp" :title="`在访达中打开空间资料目录：${files.dir}`">
                <button
                  type="button"
                  class="inline-flex items-center gap-1 h-6 px-2 rounded-[6px] border-0 bg-transparent text-[11px] text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
                  @click="revealSpaceDir"
                >
                  <FolderOpenOutlined />
                  <span>资料目录</span>
                </button>
              </Tooltip>
              <Tooltip v-if="editId" title="重新加载文件">
                <button
                  type="button"
                  class="inline-grid place-items-center w-6 h-6 rounded-[6px] border-0 p-0 bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
                  :disabled="loadingFiles"
                  @click="reloadFiles(editId)"
                >
                  <ReloadOutlined :spin="loadingFiles" class="text-[11px]" />
                </button>
              </Tooltip>
            </template>
            <button
              type="button"
              class="inline-grid place-items-center w-7 h-7 border-0 p-0 rounded-[7px] bg-transparent text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              aria-label="关闭"
              @click="emit('update:open', false)"
            >
              <CloseOutlined class="text-[12.5px]" />
            </button>
          </div>
        </header>

        <div class="flex-1 min-h-0 overflow-y-auto px-5 py-4 flex flex-col gap-4">
            <!-- TAB 1: Basic Space Settings (flat, no nested cards) -->
            <template v-if="activeTab === 'basic'">
              <div class="flex flex-col gap-3.5">
                <div class="flex flex-col gap-1.5">
                  <label class="text-[12px] fw-580 text-ink">
                    空间名称 <span class="text-err">*</span>
                  </label>
                  <Input
                    v-model:value="name"
                    :maxlength="48"
                    placeholder="例如：核心研发群、架构评审组、产品需求协作…"
                  />
                </div>

                <div class="flex flex-col gap-1.5">
                  <label class="text-[12px] fw-580 text-ink">空间简介</label>
                  <Input
                    v-model:value="description"
                    :maxlength="120"
                    placeholder="可选：说明这个空间的目标与协作范围，会展示在顶栏"
                  />
                </div>

                <!-- Optional Bound Working Directory (Project Folder — unified with Chat selector) -->
                <div class="flex flex-col gap-1.5">
                  <label class="text-[12px] fw-580 text-ink">
                    工作目录
                    <span class="ml-1 text-[11px] fw-400 text-ink-3">可选 · 绑定后作为工作目录使用</span>
                  </label>
                  <div class="flex items-center gap-1.5 min-w-0" :title="cwd || undefined">
                    <Select
                      :value="cwd || undefined"
                      :open="cwdSelectOpen"
                      :options="projectOptions"
                      :filter-option="filterProject"
                      :list-height="220"
                      :virtual="false"
                      :popup-render="renderProjectPopup"
                      :classes="{ popup: { root: 'xc-cwd-select-popup' } }"
                      show-search
                      allow-clear
                      class="flex-1 min-w-0"
                      placeholder="默认使用空间独立工作区（与章程、记忆隔离）"
                      @open-change="(v: boolean) => (cwdSelectOpen = v)"
                      @change="onProjectSelectChange"
                    >
                      <template #prefix>
                        <FolderOpenOutlined
                          class="text-[13px] mr-0.5"
                          :class="cwd ? 'text-ink-2' : 'text-ink-3'"
                        />
                      </template>
                      <template #labelRender="{ value }">
                        <span class="inline-flex items-center gap-1.5 min-w-0 max-w-full">
                          <span class="text-[12.5px] fw-520 text-ink flex-none">{{ shortDirName(String(value ?? '')) }}</span>
                          <span class="text-[11px] font-mono text-ink-3 truncate">{{ displayDirPath(String(value ?? '')) }}</span>
                        </span>
                      </template>
                      <template #optionRender="{ option }">
                        <div class="flex flex-col min-w-0 leading-[1.35]">
                          <span class="truncate text-[12px]">{{ option.data.label }}</span>
                          <span class="truncate text-[10.5px] font-mono text-ink-3">{{ option.data.path }}</span>
                        </div>
                      </template>
                    </Select>
                    <Tooltip title="浏览并添加本地目录" :mouse-enter-delay="0.35">
                      <Button class="flex-none" @click="openProjectDialog">
                        <template #icon><FolderOpenOutlined /></template>
                        浏览
                      </Button>
                    </Tooltip>
                  </div>
                  <div class="text-[11px] text-ink-3 leading-[1.5]">
                    空间章程、共享记忆与聊天记录始终由 Vane 独立托管，不会写入绑定的工作目录。
                    <span v-if="isEdit && cwd.trim() !== originalCwd" class="text-warn">
                      保存后，空间成员将在下次发言时切换到新工作目录。
                    </span>
                  </div>
                </div>
              </div>

              <div class="h-[1px] bg-line/70 flex-none" />

              <!-- Member Bot Selector -->
              <div class="flex flex-col gap-2.5">
                <div class="flex items-center justify-between gap-2">
                  <div>
                    <div class="text-[12.5px] fw-580 text-ink">选择协作成员（已选 {{ memberBotIds.length }} / {{ allBots.length }}）</div>
                    <div class="text-[11px] text-ink-3 mt-0.5">按需勾选要加入空间的 Bot，不选也可以先只用空间超管</div>
                  </div>
                  <div v-if="allBots.length > 0" class="flex items-center gap-1 flex-none">
                    <button
                      v-if="memberBotIds.length < allBots.length"
                      type="button"
                      class="h-6 px-2 rounded-[6px] border border-solid border-line bg-transparent text-[11px] text-ink-2 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
                      @click="memberBotIds = allBots.map((b) => b.id); if (!leadBotId && memberBotIds[0]) leadBotId = memberBotIds[0];"
                    >
                      全选
                    </button>
                    <button
                      v-if="memberBotIds.length > 0"
                      type="button"
                      class="h-6 px-2 rounded-[6px] border border-solid border-line bg-transparent text-[11px] text-ink-3 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
                      @click="memberBotIds = []; leadBotId = ''; memberDetailId = '';"
                    >
                      清空
                    </button>
                  </div>
                </div>
                <div v-if="allBots.length > 0" class="grid grid-cols-1 sm:grid-cols-2 gap-1.5 max-h-[176px] overflow-y-auto">
                  <button
                    v-for="b in allBots"
                    :key="b.id"
                    type="button"
                    class="px-2.5 py-2 rounded-[9px] border border-solid flex items-center gap-2 text-left cursor-pointer transition-all duration-120"
                    :class="
                      memberBotIds.includes(b.id)
                        ? 'border-line-strong bg-hover/85 text-ink'
                        : 'border-transparent bg-hover/30 text-ink-2 hover:bg-hover/60 hover:text-ink'
                    "
                    @click="toggleMember(b.id)"
                  >
                    <span class="w-[26px] h-[26px] grid place-items-center flex-none">
                      <BotAvatar :avatar="b.avatar" :name="b.name" :size="22" :halo="false" />
                    </span>
                    <span class="min-w-0 flex-1 flex flex-col">
                      <span class="text-[12px] fw-560 truncate">{{ b.name }}</span>
                      <span class="text-[10.5px] text-ink-3 truncate">{{ b.description || botAgentName(b.agentId) }}</span>
                    </span>
                    <span
                      class="w-[16px] h-[16px] rounded-[5px] border border-solid inline-grid place-items-center flex-none transition-colors"
                      :class="memberBotIds.includes(b.id) ? 'bg-ink-solid border-ink-solid text-ink-inv' : 'border-line-strong bg-transparent'"
                    >
                      <Icon v-if="memberBotIds.includes(b.id)" icon="lucide:check" :width="10.5" :height="10.5" />
                    </span>
                  </button>
                </div>
                <div v-else class="text-[11.5px] text-ink-3 py-1">
                  还没有创建任何 Bot，可随时先创建空间，后续再邀请 Bot 加入。
                </div>
              </div>

              <div class="h-[1px] bg-line/70 flex-none" />

              <!-- Permission Policy -->
              <div class="flex items-center justify-between gap-3">
                <div>
                  <div class="text-[12.5px] fw-580 text-ink">空间权限策略</div>
                  <div class="text-[11px] text-ink-3 mt-0.5">控制成员执行文件写入、命令等工具调用时的审批行为</div>
                </div>
                <div class="inline-flex items-center p-[2px] rounded-[8px] bg-hover border border-solid border-line flex-none">
                  <button
                    v-for="opt in ([
                      { key: 'inherit', label: '跟随各自' },
                      { key: 'allow', label: '自动放行' },
                      { key: 'ask', label: '人工确认' },
                    ] as const)"
                    :key="opt.key"
                    type="button"
                    class="h-[25px] px-2.5 rounded-[6px] border-0 text-[11.5px] cursor-pointer transition-all"
                    :class="
                      permPolicy === opt.key
                        ? 'bg-modal text-ink fw-580 shadow-card'
                        : 'bg-transparent text-ink-3 hover:text-ink'
                    "
                    @click="permPolicy = opt.key"
                  >
                    {{ opt.label }}
                  </button>
                </div>
              </div>

              <div class="h-[1px] bg-line/70 flex-none" />

              <div class="flex items-center justify-between gap-3">
                <div class="flex flex-col gap-0.5 min-w-0">
                  <span class="text-[12px] fw-560 text-ink-2">派发前需我确认</span>
                  <span class="text-[11px] text-ink-3">超管制定任务派发方案后先暂停，等你勾选批准或驳回再唤醒成员</span>
                </div>
                <Switch
                  size="small"
                  :checked="approveDispatch"
                  @change="(checked) => (approveDispatch = Boolean(checked))"
                />
              </div>

              <div class="h-[1px] bg-line/70 flex-none" />

              <!-- Parallel instance limits -->
              <div class="flex items-center justify-between gap-3">
                <div class="flex flex-col gap-0.5 min-w-0">
                  <span class="text-[12px] fw-560 text-ink-2">并行实例上限</span>
                  <span class="text-[11px] text-ink-3">同时执行任务的实例数，达到上限后不能再新开并行；单会话上限不含超管</span>
                </div>
                <div class="flex items-center gap-3 flex-none text-[11.5px] text-ink-2">
                  <label class="inline-flex items-center gap-1.5">
                    <span>单角色</span>
                    <InputNumber
                      v-model:value="maxRoleWorkers"
                      size="small"
                      class="w-[60px]"
                      :min="1"
                      :max="10"
                      :precision="0"
                      @blur="() => { if (!maxRoleWorkers) maxRoleWorkers = DEFAULT_ROLE_WORKERS; }"
                    />
                  </label>
                  <label class="inline-flex items-center gap-1.5">
                    <span>单会话</span>
                    <InputNumber
                      v-model:value="maxSessionWorkers"
                      size="small"
                      class="w-[60px]"
                      :min="1"
                      :max="20"
                      :precision="0"
                      @blur="() => { if (!maxSessionWorkers) maxSessionWorkers = DEFAULT_SESSION_WORKERS; }"
                    />
                  </label>
                </div>
              </div>
            </template>

            <!-- TAB 2: Super-Admin (flat, no nested cards) -->
            <template v-else-if="activeTab === 'leader'">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[12px] text-ink-3">选择超管的运行方式</span>
                <div class="inline-flex items-center p-[2px] rounded-[8px] bg-hover border border-solid border-line">
                  <button
                    type="button"
                    class="h-[24px] px-2.5 rounded-[6px] border-0 text-[11.5px] cursor-pointer transition-all"
                    :class="leaderMode === 'agent' ? 'bg-modal text-ink fw-580 shadow-card' : 'bg-transparent text-ink-3 hover:text-ink'"
                    @click="leaderMode = 'agent'"
                  >
                    空间专属超管
                  </button>
                  <button
                    type="button"
                    class="h-[24px] px-2.5 rounded-[6px] border-0 text-[11.5px] cursor-pointer transition-all"
                    :class="leaderMode === 'bot' ? 'bg-modal text-ink fw-580 shadow-card' : 'bg-transparent text-ink-3 hover:text-ink'"
                    @click="leaderMode = 'bot'"
                  >
                    指定已有成员
                  </button>
                </div>
              </div>

              <div class="h-[1px] bg-line/70 flex-none" />

              <!-- Mode A: Dedicated Space Super-Admin -->
              <div v-if="leaderMode === 'agent'" class="flex flex-col gap-4">
                <div class="flex items-center gap-3.5">
                  <Popover v-model:open="avatarPickerOpen" trigger="click" placement="bottomLeft" :arrow="false">
                    <template #content>
                      <BotAvatarPicker :avatar="leaderAvatar" :name="leaderName || '超管'" @select="onSelectLeaderAvatar" />
                    </template>
                    <Tooltip title="点击定制超管形象" :mouse-enter-delay="0.35">
                      <button
                        type="button"
                        class="relative w-[56px] h-[56px] border-0 bg-transparent inline-flex items-center justify-center cursor-pointer overflow-visible p-0 transition-transform duration-150 hover:scale-[1.03]"
                        aria-label="定制超管头像"
                      >
                        <BotAvatar
                          ref="previewAvatarRef"
                          :avatar="leaderAvatar"
                          :name="leaderName || '超管'"
                          :size="48"
                          state="happy"
                          animated
                          interactive
                          :halo="false"
                        />
                        <span class="absolute -top-1.5 -left-1.5 w-[18px] h-[18px] rounded-full bg-modal border border-solid border-line-strong grid place-items-center text-warn shadow-card">
                          <Icon icon="lucide:crown" :width="10" :height="10" />
                        </span>
                      </button>
                    </Tooltip>
                  </Popover>

                  <div class="flex-1 min-w-0 flex flex-col gap-1.5">
                    <div class="flex items-center gap-1.5">
                      <Input v-model:value="leaderName" :maxlength="24" placeholder="超管" class="flex-1 !text-[13px] fw-560" />
                      <button
                        type="button"
                        class="inline-flex items-center gap-1 h-7 px-2 rounded-[7px] border border-solid border-line bg-transparent text-[11px] text-ink-2 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
                        @click="rollLeaderAvatar"
                      >
                        <SyncOutlined class="text-[11px]" />
                        <span>随机</span>
                      </button>
                      <button
                        type="button"
                        class="inline-flex items-center gap-1 h-7 px-2 rounded-[7px] border border-solid border-line bg-transparent text-[11px] text-ink-2 cursor-pointer flex-none transition-colors hover:bg-hover hover:text-ink"
                        @click="avatarPickerOpen = !avatarPickerOpen"
                      >
                        <SmileOutlined class="text-[11px]" />
                        <span>定制</span>
                      </button>
                    </div>
                    <div class="text-[11px] text-ink-3">
                      未 @ 成员时默认由超管响应、拆解派发给协作成员，并统一维护空间 MEMORY.md
                    </div>
                  </div>
                </div>

                <div class="h-[1px] bg-line/70 flex-none" />

                <div class="flex flex-col gap-2">
                  <label class="text-[12px] fw-580 text-ink">底层 Agent</label>
                  <div class="flex flex-wrap gap-1.5">
                    <button
                      v-for="a in enabledAgents"
                      :key="a.id"
                      type="button"
                      class="inline-flex items-center gap-1.5 h-[29px] px-2.5 rounded-[8px] border border-solid text-[12px] cursor-pointer transition-all duration-130"
                      :class="
                        leaderAgentId === a.id
                          ? 'border-line-strong bg-hover text-ink fw-580'
                          : a.available
                            ? 'border-line bg-transparent text-ink-2 hover:bg-hover/60 hover:text-ink'
                            : 'border-dashed border-line bg-transparent text-ink-3 opacity-55 hover:opacity-100'
                      "
                      @click="onSelectLeaderAgent(a.id)"
                    >
                      <ProviderIcon :id="a.id" :name="a.name" :size="13.5" />
                      <span>{{ a.name }}</span>
                    </button>
                  </div>
                </div>

                <div class="flex items-center justify-between gap-3 pt-1">
                  <div class="flex items-center gap-1.5 flex-none">
                    <span class="text-[12px] fw-560 text-ink-2">默认模型</span>
                    <Tooltip title="刷新模型与思考选项">
                      <button
                        v-if="leaderAgentId"
                        type="button"
                        class="inline-flex items-center border-0 bg-transparent text-ink-3 text-[11px] cursor-pointer px-1 rounded hover:text-ink"
                        :disabled="probingLeaderModel"
                        @click="onRefreshAgentModels(leaderAgentId)"
                      >
                        <ReloadOutlined :spin="probingLeaderModel" />
                      </button>
                    </Tooltip>
                  </div>
                  <Select
                    size="small"
                    :value="leaderModelValue"
                    :options="leaderModelOptions"
                    :loading="probingLeaderModel"
                    class="w-[240px]"
                    @change="(v) => onPickLeaderModel(String(v ?? ''))"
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
                  <span class="text-[12px] fw-560 text-ink-2 flex-none">思考强度</span>
                  <Select
                    size="small"
                    :value="leaderThoughtValue"
                    :options="leaderThoughtOptions"
                    placeholder="跟随 Agent 默认"
                    class="w-[240px]"
                    @change="(v) => onPickLeaderThought(String(v ?? ''))"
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
              </div>

              <!-- Mode B: Appoint Existing Member Bot -->
              <div v-else class="flex flex-col gap-3">
                <div class="text-[12px] text-ink-2">
                  从当前空间的协作成员中指定 1 位担任超管：
                </div>
                <div v-if="selectedBots.length > 0" class="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
                  <button
                    v-for="b in selectedBots"
                    :key="b.id"
                    type="button"
                    class="px-3 py-2 rounded-[9px] border border-solid flex items-center gap-2.5 text-left cursor-pointer transition-all duration-130"
                    :class="
                      leadBotId === b.id
                        ? 'border-line-strong bg-hover/85 text-ink'
                        : 'border-transparent bg-hover/30 text-ink-2 hover:bg-hover/60 hover:text-ink'
                    "
                    @click="setLeadBot(b.id)"
                  >
                    <span class="w-[26px] h-[26px] grid place-items-center flex-none">
                      <BotAvatar :avatar="b.avatar" :name="b.name" :size="22" :halo="false" />
                    </span>
                    <div class="min-w-0 flex-1">
                      <div class="text-[12.5px] fw-560 truncate">{{ b.name }}</div>
                      <div class="text-[10.5px] text-ink-3 truncate">{{ botAgentName(b.agentId) }}</div>
                    </div>
                    <Icon v-if="leadBotId === b.id" icon="lucide:crown" :width="13" :height="13" class="text-warn flex-none" />
                  </button>
                </div>
                <div v-else class="text-[12px] text-ink-3 py-6 text-center">
                  还没有协作成员，请先在「空间基础」勾选成员，或切回「空间专属超管」。
                </div>
              </div>

              <div class="h-[1px] bg-line/70 flex-none" />

              <!-- Editable Super-Admin Prompt (LEADER.md) -->
              <div class="flex flex-col gap-1.5">
                <div class="flex items-center justify-between gap-2">
                  <label class="text-[12px] fw-580 text-ink">
                    超管 Prompt
                    <span class="ml-1 text-[11px] fw-400 font-mono text-ink-3">LEADER.md</span>
                  </label>
                  <Tooltip title="恢复系统默认超管设定">
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 h-6 px-2 rounded-[6px] border border-solid border-line bg-transparent text-[11px] text-ink-2 cursor-pointer transition-colors hover:bg-hover hover:text-ink disabled:opacity-45 disabled:cursor-not-allowed"
                      :disabled="loadingDefaultLeader || (Boolean(defaultLeaderPrompt) && draftLeader === defaultLeaderPrompt)"
                      @click="resetLeaderPromptToDefault"
                    >
                      <ReloadOutlined class="text-[10.5px]" />
                      <span>恢复默认</span>
                    </button>
                  </Tooltip>
                </div>
                <div class="text-[11px] text-ink-3 leading-[1.5]">
                  自定义超管的角色风格、决策自治度与汇报方式（仅注入超管，修改后自动增量同步）；派发协议（<code class="font-mono text-[10.5px]">&lt;dispatch&gt;</code> / <code class="font-mono text-[10.5px]">space_wake</code>）与目录边界仍由系统兜底。
                </div>
                <Input.TextArea
                  v-model:value="draftLeader"
                  :rows="8"
                  :disabled="isEdit && loadingFiles && !files"
                  class="font-mono !text-[12px]"
                  placeholder="# 空间超管设定（留空则仅遵循系统协作协议与空间章程）"
                  @input="leaderPromptTouched = true"
                />
              </div>
            </template>

            <!-- TAB 3: SOUL.md Editor -->
            <template v-else-if="activeTab === 'soul'">
              <div class="flex flex-col gap-2 flex-1">
                <div class="text-[11.5px] text-ink-3">
                  定义全员共享的空间目标与协作规范。成员更新不会覆盖此文件；内容变动时会自动增量同步。
                </div>
                <Input.TextArea
                  v-model:value="draftSoul"
                  :rows="14"
                  class="font-mono !text-[12px]"
                  placeholder="# 协作空间章程"
                />
              </div>
            </template>

            <!-- TAB 4: MEMORY.md Editor -->
            <template v-else-if="activeTab === 'memory'">
              <div class="flex flex-col gap-2 flex-1">
                <div class="text-[11.5px] text-ink-3">
                  空间总记忆（跨会话大体总结与长期共识）：由空间超管统一维护，你也可以直接在这里编辑。单个会话的具体进展与产物记录在各自会话的 MEMORY.md 中。
                </div>
                <Input.TextArea
                  v-model:value="draftMemory"
                  :rows="14"
                  class="font-mono !text-[12px]"
                  placeholder="# 空间总记忆"
                />
              </div>
            </template>

            <!-- TAB 5: ROSTER.md Read-only Preview -->
            <template v-else-if="activeTab === 'roster'">
              <div class="flex flex-col gap-2 flex-1">
                <div class="text-[11.5px] text-ink-3">
                  系统自动维护的成员花名册：记录空间超管与全部协作成员，变更时自动落盘并懒同步。
                </div>
                <pre
                  class="m-0 p-3.5 rounded-[10px] border border-solid border-line bg-hover text-[12px] font-mono text-ink-2 whitespace-pre-wrap break-words leading-[1.6] max-h-[340px] overflow-y-auto selectable"
                >{{ files?.roster || "（加载中…）" }}</pre>
              </div>
            </template>

            <!-- TAB 6: Member Bot Detail -->
            <template v-else-if="activeTab === 'bot'">
              <div v-if="detailBot" class="flex flex-col gap-3.5">
                <div class="flex items-center gap-3 min-w-0">
                  <span class="w-[46px] h-[46px] grid place-items-center flex-none">
                    <BotAvatar :avatar="detailBot.avatar" :name="detailBot.name" :size="38" :halo="false" />
                  </span>
                  <div class="min-w-0 flex-1">
                    <div class="flex items-center gap-1.5">
                      <span class="text-[14.5px] fw-600 text-ink truncate">{{ detailBot.name }}</span>
                      <span
                        v-if="leaderMode === 'bot' && leadBotId === detailBot.id"
                        class="inline-flex items-center gap-0.5 px-1.5 h-[17px] rounded-[4px] bg-warn-soft text-warn text-[10px] fw-600 flex-none"
                      >
                        <Icon icon="lucide:crown" :width="10" :height="10" />
                        超管
                      </span>
                      <span
                        v-if="detailAgent && !detailAgent.available"
                        class="text-[10px] text-ink-3 px-1.5 h-[16px] rounded-[4px] bg-hover border border-solid border-line inline-flex items-center flex-none"
                      >
                        未安装
                      </span>
                    </div>
                    <div v-if="detailBot.description" class="text-[12px] text-ink-3 truncate mt-0.5">
                      {{ detailBot.description }}
                    </div>
                  </div>
                </div>

                <div class="h-[1px] bg-line/70 flex-none" />

                <div class="flex flex-col gap-3">
                  <div class="flex items-center gap-2.5">
                    <span class="text-[12px] text-ink-3 w-[56px] flex-none">供应商</span>
                    <Select
                      size="small"
                      class="flex-1 min-w-0"
                      :value="detailOverride.agentId || ''"
                      :options="memberAgentOptions"
                      :placeholder="`跟随 Bot 设置（${detailBotDefaultAgentLabel}）`"
                      @change="(v) => onPickMemberAgent(String(v ?? ''))"
                    >
                      <template #optionRender="{ option }">
                        <div class="flex items-center gap-2 min-w-0">
                          <ProviderIcon
                            v-if="option.value"
                            :id="String(option.value)"
                            :name="String(option.label)"
                            :size="13.5"
                          />
                          <span class="truncate">{{ option.label }}</span>
                        </div>
                      </template>
                    </Select>
                  </div>
                  <div class="flex items-center gap-2.5">
                    <div class="flex items-center gap-1 w-[56px] flex-none">
                      <span class="text-[12px] text-ink-3">模型</span>
                      <Tooltip title="刷新模型与思考选项">
                        <button
                          type="button"
                          class="inline-flex items-center border-0 bg-transparent text-ink-3 text-[11px] cursor-pointer p-0.5 rounded hover:text-ink"
                          :disabled="probingMemberModel"
                          @click="onRefreshAgentModels(detailEffectiveAgentId)"
                        >
                          <ReloadOutlined :spin="probingMemberModel" />
                        </button>
                      </Tooltip>
                    </div>
                    <Select
                      size="small"
                      class="flex-1 min-w-0"
                      :value="detailOverride.modelValue || ''"
                      :options="memberModelOptions"
                      :loading="probingMemberModel"
                      :placeholder="detailModelInheritedLabel"
                      @change="(v) => onPickMemberModel(String(v ?? ''))"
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
                  <div class="flex items-center gap-2.5">
                    <span class="text-[12px] text-ink-3 w-[56px] flex-none">思考强度</span>
                    <Select
                      size="small"
                      class="flex-1 min-w-0"
                      :value="detailOverride.thoughtValue || ''"
                      :options="memberThoughtOptions"
                      :placeholder="detailThoughtInheritedLabel"
                      @change="(v) => onPickMemberThought(String(v ?? ''))"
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
                  <div v-if="detailAgentChanged" class="text-[11px] text-warn leading-[1.5]">
                    该成员在当前空间的旧会话无法续接，下一条消息将新建会话。
                  </div>
                  <div class="text-[11px] text-ink-3 leading-[1.5]">
                    仅作用于本协作空间，不会修改 Bot 本体配置；之后修改 Bot 设置也不会覆盖此处自定义。
                  </div>
                </div>

                <div class="h-[1px] bg-line/70 flex-none" />

                <div class="flex items-center gap-2 flex-wrap">
                  <Button size="small" @click="editDetailBot">前往编辑 Bot</Button>
                  <Button
                    v-if="detailOverride.agentId || detailOverride.modelValue || detailOverride.thoughtValue"
                    size="small"
                    @click="resetDetailMemberOverride"
                  >
                    恢复跟随 Bot
                  </Button>
                  <Button
                    v-if="leaderMode === 'bot' && leadBotId !== detailBot.id"
                    size="small"
                    @click="setLeadBot(detailBot.id)"
                  >
                    设为空间超管
                  </Button>
                  <Button size="small" danger @click="toggleMember(detailBot.id)">移出空间</Button>
                </div>
              </div>
              <div v-else class="flex-1 grid place-items-center text-[12px] text-ink-3 py-10">
                在左侧选择一个成员 Bot，查看或调整它的配置
              </div>
            </template>
        </div>

        <!-- Footer -->
        <footer class="flex-none px-5 py-3 border-0 border-t border-solid border-line flex items-center justify-end gap-2">
          <Button @click="emit('update:open', false)">取消</Button>
          <Button type="primary" :loading="saving" @click="submit">
            {{ isEdit ? "保存修改" : "创建协作空间" }}
          </Button>
        </footer>
      </div>
    </div>
  </Modal>

  <ProjectDialog v-model:open="folderOpen" :value="cwd" @pick="onPickCwd" />
</template>
