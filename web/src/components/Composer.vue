<script setup lang="ts">
import { Sender } from "@antdv-next/x";
import type { SenderPasteInfo, SenderProps, SenderRef } from "@antdv-next/x";
type SlotConfigType = NonNullable<SenderProps["slotConfig"]>[number];
import { CopyOutlined, DeleteOutlined } from "@antdv-next/icons";
import { Checkbox, Dropdown, Input, Modal, Popover, Select, Tooltip, message } from "antdv-next";
import { computed, h, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch, type VNode } from "vue";
import { api } from "../api";
import { bindAttachmentFile } from "../attachmentPreview";
import { effortTierOf, findThoughtOption, flattenThoughtOptions, resolveThoughtOption, type EffortKey } from "../modelOptions";
import { createImeGuard, handleImeKeydownForSender } from "../imeGuard";
import { scheduleScrollSenderCaretIntoView } from "../senderScroll";
import { sendKeyShortcutLabel, senderSubmitTypeFor, shouldSubmitOnKeydown } from "../sendKey";
import {
  getChatPreferredEffort,
  isMac,
  isPiAgent,
  isStarting,
  resolvePermissionTarget,
  saveSettings,
  setChatPreferredEffort,
  store,
  type PermissionMode,
  type QueuedMessage,
} from "../store";
import { userText } from "../transcript";
import type { Block, ConfigOption, GitInfo, LiveState, PermissionOption, SkillInfo } from "../types";
import AttachmentDeck from "./AttachmentDeck.vue";
import ProviderPicker from "./ProviderPicker.vue";
type DeckKind = "permission" | "queue" | "files";

export interface PendingPermission {
  turnId: string;
  requestId: string;
  title: string;
  detail?: string;
  options: PermissionOption[];
}

interface SkillEntry {
  name: string;
  description?: string;
  kind: "skill" | "command";
  source?: "project" | "user";
}

const gitCache = new Map<string, { info: GitInfo | null; fallback: boolean }>();
const skillsCache = new Map<string, SkillInfo[]>();

const props = defineProps<{
  value: string;
  conversationId?: string;
  live: LiveState;
  agentId: string;
  agentName: string;
  cwd: string;
  sending: boolean;
  disabled?: boolean;
  /** Disallow changing the working directory once a conversation has turns. */
  cwdLocked?: boolean;
  placeholder?: string;
  /** Optional pre-selected model value before a conversation starts. */
  selectedModelValue?: string;
  /** Optional pre-selected thinking/reasoning effort value before live options arrive. */
  selectedThoughtValue?: string;
  /** Persist thinking effort changes as Chat's default preference (false for Bot chats). */
  persistChatEffort?: boolean;
  /** Lock provider switching inside an active conversation (e.g. Bot chats). */
  lockProvider?: boolean;
  /** Commit provider switch only when clicking a model/agent row (used in active chats). */
  commitProviderOnPick?: boolean;
  /** Recent directories shown as quiet quick-switch chips under the composer. */
  recentDirs?: string[];
  /** Pending permission requests for the active conversation. */
  pendingPerms?: PendingPermission[];
  /** Queued follow-up messages waiting to be sent. */
  queuedMessages?: QueuedMessage[];
  /** Highlight the git branch selector as the base branch for a new Worktree. */
  worktreeMode?: boolean;
  /** Hide the working-directory and git-branch chips (used by Bot conversations). */
  hideCwd?: boolean;
}>();

const emit = defineEmits<{
  "update:value": [value: string];
  "update:agentId": [id: string];
  "update:cwd": [path: string];
  "git-branch": [branch: string];
  "git-branches": [branches: string[]];
  "is-git-repo": [isRepo: boolean];
  send: [blocks: Block[]];
  enqueue: [blocks: Block[]];
  stop: [];
  "pick-model": [configId: string, value: string];
  "pick-thought": [configId: string, value: string];
  "switch-agent": [agentId: string, configId: string, value: string];
  "pick-mode": [modeId: string];
  "respond-permission": [requestId: string, optionId: string];
  "steer-queued": [queueId: string];
  "interrupt-queued": [queueId: string];
  "interrupt-pending-steer": [];
  "edit-queued": [queueId: string];
  "remove-queued": [queueId: string];
  "jump-turn": [turnId: string];
  cwd: [];
  manage: [];
}>();

const localAttached = ref<Block[]>([]);
const attached = computed<Block[]>({
  get: () => (props.conversationId ? (store.draftAttachments[props.conversationId] ?? []) : localAttached.value),
  set: (next: Block[]) => {
    if (props.conversationId) {
      store.draftAttachments[props.conversationId] = next;
    } else {
      localAttached.value = next;
    }
  },
});
const inputFiles = ref<HTMLInputElement | null>(null);
const dragging = ref(false);
const gitInfo = ref<GitInfo | null>(null);
const gitFallbackRepo = ref(false);
const switchingBranch = ref(false);
const branchPopoverOpen = ref(false);
const creatingBranch = ref(false);
const newBranchName = ref("");
const newBranchBusy = ref(false);
const newBranchInputRef = ref<{ focus?: () => void; input?: HTMLInputElement } | null>(null);
const composing = ref(false);
const imeGuard = createImeGuard();
let dragDepth = 0;

function onCompositionStart() {
  composing.value = true;
  imeGuard.onCompositionStart();
}

function onCompositionEnd() {
  composing.value = false;
  imeGuard.onCompositionEnd();
  updateSlashTrigger(props.value);
  scheduleScrollSenderCaretIntoView(senderRef.value?.nativeElement);
}

const running = computed(() => props.live.status === "running");
const senderSubmitType = computed(() => senderSubmitTypeFor(store.settings?.sendKey));
const sendKeyHint = computed(() => sendKeyShortcutLabel(store.settings?.sendKey, isMac.value));

// Pi / Oh My Pi only supports full access mode. Match on the agent id only,
// exactly like the host: a display name is user-editable and must not be able
// to grant full access.
const isPi = computed(() => isPiAgent(props.agentId ?? ""));

const storedPerm = ref<PermissionMode>(
  (localStorage.getItem("x-chat.permMode") as PermissionMode | null) ??
    (store.settings?.autoAllow ? "auto" : "supervised"),
);

watch(
  () => store.settings?.autoAllow,
  (autoAllow) => {
    if (autoAllow === undefined) return;
    if (!autoAllow) {
      storedPerm.value = "supervised";
    } else if (storedPerm.value === "supervised") {
      storedPerm.value = "auto";
    }
  },
);

const effectivePerm = computed<PermissionMode>(() => (isPi.value ? "full" : storedPerm.value));

const PERM_OPTIONS: { key: PermissionMode; label: string; desc: string }[] = [
  { key: "supervised", label: "每次确认", desc: "改文件或执行命令前先询问" },
  { key: "auto", label: "自动批准", desc: "常规工具调用自动放行" },
  { key: "full", label: "完全访问", desc: "无需确认，直接读写与执行" },
];

const availablePermOptions = computed(() =>
  isPi.value ? PERM_OPTIONS.filter((o) => o.key === "full") : PERM_OPTIONS,
);

const currentPermLabel = computed(
  () => PERM_OPTIONS.find((o) => o.key === effectivePerm.value)?.label ?? "每次确认",
);

function selectPermissionMode(mode: PermissionMode) {
  if (isPi.value && mode !== "full") return;
  storedPerm.value = mode;
  localStorage.setItem("x-chat.permMode", mode);
  void saveSettings({ autoAllow: mode !== "supervised" });
  syncPermissionModeToAgent(mode);
}

function syncPermissionModeToAgent(mode: PermissionMode) {
  if (isPi.value || !props.conversationId) return;
  if (props.live.status !== "ready" && props.live.status !== "running") return;
  const target = resolvePermissionTarget(mode, props.live);
  if (!target) return;
  if (target.kind === "mode") {
    emit("pick-mode", target.modeId);
  } else {
    emit("pick-model", target.configId, target.value);
  }
}

watch(
  () => [
    props.conversationId,
    props.live.status,
    props.live.modes?.availableModes?.length ?? 0,
    props.live.configOptions?.length ?? 0,
  ],
  ([convId, status]) => {
    if (convId && status === "ready" && !isStarting(String(convId))) {
      syncPermissionModeToAgent(effectivePerm.value);
    }
  },
  { immediate: true },
);

const checkSvg = () =>
  h(
    "svg",
    {
      viewBox: "0 0 24 24",
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "2",
      "stroke-linecap": "round",
      "stroke-linejoin": "round",
      class: "perm-opt-check",
    },
    [h("polyline", { points: "20 6 9 17 4 12" })],
  );

const permissionMenu = computed(() => ({
  items: availablePermOptions.value.map((opt) => ({
    key: opt.key,
    label: h("div", { class: "perm-opt" }, [
      h("div", { class: "perm-opt-main" }, [
        h("span", { class: "perm-opt-label" }, opt.label),
        h("span", { class: "perm-opt-desc" }, opt.desc),
      ]),
      opt.key === effectivePerm.value ? checkSvg() : null,
    ]),
  })),
  onClick: ({ key }: { key: string }) => {
    selectPermissionMode(key as PermissionMode);
  },
}));

// Standalone Reasoning / Thinking Effort selector (Codex-style Brain icon outside picker)
const localEffort = ref<string>(getChatPreferredEffort(props.agentId) || "medium");

watch(
  () => props.agentId,
  (agentId) => {
    if (!props.conversationId) localEffort.value = getChatPreferredEffort(agentId) || "medium";
  },
);

const liveEffortOption = computed<ConfigOption | null>(() => findThoughtOption(props.live.configOptions));

const effortOption = computed<ConfigOption | null>(() =>
  resolveThoughtOption(
    props.live.configOptions,
    props.agentId ? (store.cachedThoughts[props.agentId] ?? null) : null,
    Boolean(props.conversationId),
  ),
);

const effortSupported = computed(() => Boolean(effortOption.value));

const effortChoices = computed<{ value: string; label: string }[]>(() => flattenThoughtOptions(effortOption.value));

const currentEffortValue = computed(() => {
  if (liveEffortOption.value) return String(liveEffortOption.value.currentValue ?? "");
  if (props.conversationId) {
    if (props.selectedThoughtValue) return props.selectedThoughtValue;
    if (effortOption.value?.currentValue != null) return String(effortOption.value.currentValue);
    return "medium";
  }
  if (props.selectedThoughtValue) return props.selectedThoughtValue;
  const choices = effortChoices.value;
  if (choices.some((c) => c.value === localEffort.value)) return localEffort.value;
  if (effortOption.value?.currentValue != null) return String(effortOption.value.currentValue);
  return localEffort.value;
});

const currentEffortLabel = computed(
  () => effortChoices.value.find((e) => e.value === currentEffortValue.value)?.label ?? currentEffortValue.value,
);

const currentEffortTier = computed<EffortKey>(() => effortTierOf(currentEffortValue.value));

const effortTitle = computed(() =>
  effortSupported.value ? `思考强度：${currentEffortLabel.value}` : "当前模型不支持思考强度",
);

const THINK_TIER_CLASSES: Record<EffortKey, string> = {
  low: "text-[#38bdf8] bg-[rgba(56,189,248,0.14)] border-[rgba(56,189,248,0.26)]",
  medium: "text-[#10b981] bg-[rgba(16,185,129,0.14)] border-[rgba(16,185,129,0.26)]",
  high: "text-[#a78bfa] bg-[rgba(167,139,250,0.16)] border-[rgba(167,139,250,0.28)]",
  xhigh: "text-[#f59e0b] bg-[rgba(245,158,11,0.16)] border-[rgba(245,158,11,0.28)]",
  max: "text-[#f43f5e] bg-[rgba(244,63,94,0.17)] border-[rgba(244,63,94,0.3)]",
};

function pickEffort(val: string) {
  if (props.persistChatEffort !== false) {
    localEffort.value = val;
    setChatPreferredEffort(props.agentId, val);
  }
  emit("pick-thought", liveEffortOption.value?.id || effortOption.value?.id || "thought_level", val);
}

const effortMenu = computed(() => ({
  items: effortChoices.value.map((opt) => ({
    key: opt.value,
    label: h("div", { class: "effort-opt" }, [
      h("span", { class: ["effort-dot", `tier-${effortTierOf(opt.value)}`] }),
      h("span", { class: "effort-opt-label" }, opt.label),
      opt.value === currentEffortValue.value ? checkSvg() : null,
    ]),
  })),
  onClick: ({ key }: { key: string }) => {
    pickEffort(key);
  },
}));

const isGitRepo = computed(() => Boolean(gitInfo.value?.isRepo || gitFallbackRepo.value));
const currentBranch = computed(() => gitInfo.value?.branch || "git");
const branches = computed(() => gitInfo.value?.branches ?? []);
const isDetachedHead = computed(() => Boolean(gitInfo.value?.isRepo && gitInfo.value.branch && !branches.value.includes(gitInfo.value.branch)));

const deletingBranch = ref<string | null>(null);
const deleteBranchForce = ref(false);
const deleteBranchBusy = ref(false);

async function copyBranchName(name: string) {
  if (!name) return;
  try {
    await navigator.clipboard.writeText(name);
    message.success(`已复制分支名：${name}`);
  } catch {
    message.error("复制失败");
  }
}

function confirmDeleteBranch(branch: string) {
  branchPopoverOpen.value = false;
  deletingBranch.value = branch;
  deleteBranchForce.value = false;
}

async function doDeleteBranch() {
  const branch = deletingBranch.value;
  if (!props.cwd || !branch || deleteBranchBusy.value) return;
  deleteBranchBusy.value = true;
  try {
    const res = await api.gitDeleteBranch(props.cwd, branch, deleteBranchForce.value);
    gitInfo.value = res;
    gitCache.set(props.cwd, { info: res, fallback: false });
    deletingBranch.value = null;
    deleteBranchForce.value = false;
    message.success(`已删除分支 ${branch}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : "删除分支失败");
  } finally {
    deleteBranchBusy.value = false;
  }
}

async function refreshGit(dir: string) {
  if (!dir) {
    gitInfo.value = null;
    gitFallbackRepo.value = false;
    return;
  }
  const cached = gitCache.get(dir);
  gitInfo.value = cached?.info ?? null;
  gitFallbackRepo.value = cached?.fallback ?? false;
  try {
    const info = await api.gitInfo(dir);
    if (props.cwd !== dir) return;
    gitInfo.value = info;
    gitFallbackRepo.value = false;
    gitCache.set(dir, { info, fallback: false });
  } catch {
    if (props.cwd !== dir) return;
    gitInfo.value = null;
    try {
      const listing = await api.listDir(dir);
      if (props.cwd !== dir) return;
      const fallback = Boolean(listing?.isRepo);
      gitFallbackRepo.value = fallback;
      gitCache.set(dir, { info: null, fallback });
    } catch {
      if (props.cwd === dir) gitFallbackRepo.value = false;
    }
  }
}

watch(
  () => [isGitRepo.value, gitInfo.value?.branch ?? "", branches.value] as const,
  ([repo, branch, list]) => {
    emit("is-git-repo", repo);
    emit("git-branch", repo ? branch : "");
    emit("git-branches", repo ? [...list] : []);
  },
  { immediate: true },
);

function onBranchPopoverOpenChange(open: boolean) {
  branchPopoverOpen.value = open;
  if (open) {
    if (props.cwd) void refreshGit(props.cwd);
  } else {
    creatingBranch.value = false;
    newBranchName.value = "";
  }
}

function startCreateBranch() {
  creatingBranch.value = true;
  newBranchName.value = "";
  void nextTick(() => {
    const el = newBranchInputRef.value?.input;
    if (el) {
      el.focus();
    } else {
      newBranchInputRef.value?.focus?.();
    }
  });
}

async function submitCreateBranch() {
  const name = newBranchName.value.trim();
  if (!props.cwd || !name || newBranchBusy.value) return;
  newBranchBusy.value = true;
  try {
    const res = await api.gitCreateBranch(props.cwd, name);
    gitInfo.value = res;
    gitCache.set(props.cwd, { info: res, fallback: false });
    creatingBranch.value = false;
    newBranchName.value = "";
    branchPopoverOpen.value = false;
    message.success(`已新建并切换到分支 ${res.branch || name}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : "新建分支失败");
  } finally {
    newBranchBusy.value = false;
  }
}

async function switchBranch(branch: string) {
  if (!props.cwd || !branch || branch === currentBranch.value || switchingBranch.value) return;
  switchingBranch.value = true;
  try {
    const res = await api.gitCheckout(props.cwd, branch);
    gitInfo.value = res;
    gitCache.set(props.cwd, { info: res, fallback: false });
    branchPopoverOpen.value = false;
    message.success(`已切换到分支 ${res.branch || branch}`);
  } catch (e) {
    message.error(e instanceof Error ? e.message : "切换分支失败");
  } finally {
    switchingBranch.value = false;
  }
}

const senderRef = ref<SenderRef | null>(null);
const localSkills = ref<SkillInfo[]>([]);
const refreshingSkills = ref(false);
const skillFilter = ref<"all" | "project" | "user" | "command">("all");
let skillsRefreshSeq = 0;

async function refreshSkills(dir: string, opts?: { force?: boolean }) {
  const key = dir || "__global__";
  const seq = ++skillsRefreshSeq;
  if (opts?.force) {
    skillsCache.delete(key);
    refreshingSkills.value = true;
  } else {
    const cached = skillsCache.get(key);
    if (cached) localSkills.value = cached;
  }
  const startedAt = performance.now();
  try {
    const list = (await api.listSkills(dir)) ?? [];
    if (seq !== skillsRefreshSeq) return;
    localSkills.value = list;
    skillsCache.set(key, list);
  } catch {
    if (seq !== skillsRefreshSeq) return;
    if (!opts?.force && !skillsCache.has(key)) localSkills.value = [];
  } finally {
    if (opts?.force && seq === skillsRefreshSeq) {
      const wait = Math.max(0, 220 - (performance.now() - startedAt));
      window.setTimeout(() => {
        if (seq === skillsRefreshSeq) refreshingSkills.value = false;
      }, wait);
    }
  }
}

function onManualRefreshSkills() {
  void refreshSkills(props.cwd, { force: true });
}

function onWindowFocus() {
  if (slashOpen.value) {
    void refreshSkills(props.cwd);
  }
}

onMounted(() => {
  window.addEventListener("focus", onWindowFocus);
});

onBeforeUnmount(() => {
  window.removeEventListener("focus", onWindowFocus);
});

watch(
  () => props.conversationId,
  () => {
    slashDismissed.value = false;
    slashQuery.value = null;
    skillFilter.value = "all";
    dragging.value = false;
    dragDepth = 0;
    lastEditorValue = null;
    const next = tokenizeSkills(props.value);
    draftSlots.value = next;
    liveSlots.value = next;
  },
);

watch(
  () => props.cwd,
  (dir) => {
    void refreshGit(dir);
    void refreshSkills(dir);
  },
  { immediate: true },
);

const allSkills = computed<SkillEntry[]>(() => {
  const out: SkillEntry[] = [];
  const byName = new Map<string, SkillEntry>();
  for (const s of localSkills.value) {
    const entry: SkillEntry = {
      name: s.name,
      description: s.description,
      kind: "skill",
      source: s.source,
    };
    byName.set(s.name.toLowerCase(), entry);
    out.push(entry);
  }
  for (const c of props.live.commands ?? []) {
    const k = c.name.toLowerCase();
    const existing = byName.get(k);
    if (existing) {
      if (!existing.description && c.description) existing.description = c.description;
      continue;
    }
    const entry: SkillEntry = {
      name: c.name,
      description: c.description,
      kind: "command",
    };
    byName.set(k, entry);
    out.push(entry);
  }
  return out;
});

const skillFilterTabs = computed(() => {
  const projectCount = allSkills.value.filter((s) => s.kind === "skill" && s.source === "project").length;
  const userCount = allSkills.value.filter((s) => s.kind === "skill" && s.source === "user").length;
  const cmdCount = allSkills.value.filter((s) => s.kind === "command").length;
  const tabs: { key: "all" | "project" | "user" | "command"; label: string; count: number }[] = [
    { key: "all", label: "全部", count: allSkills.value.length },
  ];
  if (projectCount) tabs.push({ key: "project", label: "工作目录", count: projectCount });
  if (userCount) tabs.push({ key: "user", label: "全局", count: userCount });
  if (cmdCount) tabs.push({ key: "command", label: "命令", count: cmdCount });
  return tabs;
});

const slashQuery = ref<string | null>(null);
const slashDismissed = ref(false);
const slashOpen = computed(() => slashQuery.value != null && !slashDismissed.value);

const slashItems = computed<SkillEntry[]>(() => {
  if (slashQuery.value == null) return [];
  const q = slashQuery.value.trim().toLowerCase();
  return allSkills.value.filter((s) => {
    if (skillFilter.value === "project" && (s.kind !== "skill" || s.source !== "project")) return false;
    if (skillFilter.value === "user" && (s.kind !== "skill" || s.source !== "user")) return false;
    if (skillFilter.value === "command" && s.kind !== "command") return false;
    if (!q) return true;
    return s.name.toLowerCase().includes(q) || (s.description?.toLowerCase().includes(q) ?? false);
  });
});
const slashIndex = ref(0);
const slashListRef = ref<HTMLElement | null>(null);
watch(slashItems, () => (slashIndex.value = 0));
watch(slashIndex, (idx) => {
  void nextTick(() => {
    const el = slashListRef.value?.children[idx] as HTMLElement | undefined;
    el?.scrollIntoView({ block: "nearest" });
  });
});
watch(slashOpen, (open) => {
  if (open) {
    skillFilter.value = "all";
    void refreshSkills(props.cwd);
  }
});

// Inline skill chips in Sender via ProseMirror slot mode so /skill renders consistently at any position.
// Keep controlled input (`draftSlots`) separate from live editor snapshots (`liveSlots`) so normal typing
// never feeds new array identities back into Sender and triggers redundant NodeView refreshes/jitter.
const draftSlots = shallowRef<SlotConfigType[]>([]);
const liveSlots = shallowRef<SlotConfigType[]>([]);
let lastEditorValue: string | null = null;
let skillSlotSeq = 0;

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function skillCloseIconVNode() {
  return h(
    "svg",
    {
      viewBox: "0 0 12 12",
      width: 10,
      height: 10,
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "1.85",
      "stroke-linecap": "round",
      "aria-hidden": "true",
    },
    [h("path", { d: "M3 3l6 6M9 3L3 9" })],
  );
}

function skillNameOfSlot(slot: SlotConfigType): string | null {
  if (slot.type !== "custom") return null;
  const raw = slot.props?.skillName ?? slot.props?.defaultValue;
  return typeof raw === "string" && raw ? raw : null;
}

function serializeDraftSlots(slots: SlotConfigType[]): string {
  let out = "";
  for (const s of slots) {
    if (s.type === "text") {
      out += s.value ?? "";
    } else if (s.type === "custom") {
      const name = skillNameOfSlot(s);
      out += s.formatResult ? s.formatResult(name) : name ? `/${name} ` : "";
    }
  }
  return out;
}

function removeSkillSlot(key: string) {
  const current = senderRef.value?.getValue?.().slotConfig ?? liveSlots.value;
  const idx = current.findIndex((s) => s.type === "custom" && s.key === key);
  if (idx === -1) return;
  const next = current.filter((_, i) => i !== idx);
  const nextVal = serializeDraftSlots(next);
  lastEditorValue = nextVal;
  liveSlots.value = next;
  draftSlots.value = next;
  emit("update:value", nextVal);
  void nextTick(() => {
    senderRef.value?.focus({ cursor: "end", preventScroll: true });
    updateSlashTrigger(nextVal);
  });
}

function makeSkillSlot(entry: SkillEntry, key?: string): SlotConfigType {
  const slotKey = key ?? `skill-${++skillSlotSeq}-${entry.name}`;
  const tooltipText = entry.description || `${skillBadgeText(entry)} · /${entry.name}`;
  return {
    type: "custom",
    key: slotKey,
    props: { defaultValue: entry.name, skillName: entry.name },
    formatResult: () => `/${entry.name} `,
    customRender: () =>
      h(
        Tooltip,
        { title: tooltipText, mouseEnterDelay: 0.35 },
        {
          default: () =>
            h(
              "span",
              { class: "xc-inline-skill-tag", contenteditable: "false" },
              [
                h("span", { class: "xc-skill-label" }, [
                  h("span", { class: "xc-skill-slash-badge", "aria-hidden": "true" }, "/"),
                  h("span", { class: "xc-skill-name" }, entry.name),
                ]),
                h(
                  "button",
                  {
                    type: "button",
                    class: "xc-inline-skill-close",
                    "aria-label": `移除 /${entry.name}`,
                    onMousedown: (e: MouseEvent) => e.preventDefault(),
                    onClick: (e: MouseEvent) => {
                      e.stopPropagation();
                      removeSkillSlot(slotKey);
                    },
                  },
                  [skillCloseIconVNode()],
                ),
              ],
            ),
        },
      ),
  };
}

function tokenizeSkills(val: string): SlotConfigType[] {
  if (!val) return [];
  const byName = new Map<string, SkillEntry>();
  for (const s of allSkills.value) byName.set(s.name.toLowerCase(), s);
  const names = [...byName.values()].map((s) => s.name).sort((a, b) => b.length - a.length);
  if (!names.length) return [{ type: "text", value: val }];
  const re = new RegExp(`(^|[\\s\\u3000])\\/(${names.map(escapeRegExp).join("|")})(?=$|[\\s\\u3000])`, "g");
  const segs: SlotConfigType[] = [];
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(val))) {
    const pre = val.slice(last, m.index) + (m[1] ?? "");
    const prevIsSkill = segs.length > 0 && segs[segs.length - 1].type === "custom";
    if (pre && !(prevIsSkill && /^[\s\u3000]+$/.test(pre))) {
      segs.push({ type: "text", value: prevIsSkill ? pre.replace(/^[ \u3000]/, "") : pre });
    }
    const entry = byName.get(m[2].toLowerCase());
    if (entry) {
      segs.push(makeSkillSlot(entry));
    } else {
      segs.push({ type: "text", value: `/${m[2]}` });
    }
    last = m.index + m[0].length;
  }
  const rest = val.slice(last);
  const lastIsSkill = segs.length > 0 && segs[segs.length - 1].type === "custom";
  const cleanRest = lastIsSkill ? rest.replace(/^[ \u3000]/, "") : rest;
  if (cleanRest) segs.push({ type: "text", value: cleanRest });
  return segs;
}

watch(
  () => props.value,
  (val) => {
    if (val === lastEditorValue) {
      lastEditorValue = null;
      return;
    }
    const next = tokenizeSkills(val);
    draftSlots.value = next;
    liveSlots.value = next;
    slashDismissed.value = false;
    updateSlashTrigger(val);
  },
  { immediate: true },
);

const selectedSkillNames = computed(() =>
  liveSlots.value.map(skillNameOfSlot).filter((name): name is string => Boolean(name)),
);

function getTextBeforeCaretInSender(): string | null {
  const root = senderRef.value?.nativeElement;
  if (!root) return null;
  const editable = root.querySelector<HTMLElement>(".ProseMirror") ?? root;
  const sel = window.getSelection();
  if (!sel || sel.rangeCount === 0) return null;
  const range = sel.getRangeAt(0);
  if (!range.collapsed || !editable.contains(range.startContainer)) return null;

  const startEl =
    range.startContainer.nodeType === Node.ELEMENT_NODE
      ? (range.startContainer as HTMLElement)
      : range.startContainer.parentElement;
  if (startEl?.closest("[data-slot-key]")) return "";

  if (range.startContainer.nodeType === Node.TEXT_NODE) {
    return (range.startContainer.textContent ?? "").slice(0, range.startOffset);
  }
  let acc = "";
  const children = range.startContainer.childNodes;
  for (let i = Math.min(range.startOffset, children.length) - 1; i >= 0; i--) {
    const node = children[i];
    if (node.nodeType === Node.TEXT_NODE) {
      acc = (node.textContent ?? "") + acc;
    } else if (node.nodeType === Node.ELEMENT_NODE) {
      const el = node as HTMLElement;
      if (el.tagName === "BR" || el.hasAttribute("data-slot-key") || el.querySelector("[data-slot-key]")) {
        break;
      }
      acc = (el.textContent ?? "") + acc;
    } else {
      break;
    }
  }
  return acc;
}

function updateSlashTrigger(val: string) {
  const textBefore = getTextBeforeCaretInSender() ?? val;
  const m = /(?:^|[\s\u3000])\/([^\s/]*)$/.exec(textBefore);
  if (!m) {
    slashQuery.value = null;
    return;
  }
  slashQuery.value = m[1] ?? "";
}

function onComposerSelectionChange(e?: KeyboardEvent) {
  if (e) {
    imeGuard.onKeyup();
    scheduleScrollSenderCaretIntoView(senderRef.value?.nativeElement);
  }
  if (composing.value) return;
  if (e && (e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === "Enter" || e.key === "Tab" || e.key === "Escape")) {
    return;
  }
  updateSlashTrigger(props.value);
}

function pickSkill(entry: SkillEntry) {
  const replaceText = slashQuery.value != null ? `/${slashQuery.value}` : undefined;
  slashDismissed.value = true;
  slashQuery.value = null;
  const slot = makeSkillSlot(entry);
  if (senderRef.value?.insert) {
    // Pass preventScroll=true (supported at runtime by SlotTextAreaProseMirror but omitted from its .d.ts)
    // so inserting a chip never jolts the page scroll position.
    const insertSlot = senderRef.value.insert as (
      configs: SlotConfigType[],
      position?: "cursor" | "start" | "end",
      replaceCharacters?: string,
      preventScroll?: boolean,
    ) => void;
    insertSlot([slot], "cursor", replaceText, true);
    return;
  }
  const cur = props.value;
  const nextSlots = [...liveSlots.value, slot];
  const nextVal = cur ? `${cur}${/\s$/.test(cur) ? "" : " "}/${entry.name} ` : `/${entry.name} `;
  lastEditorValue = nextVal;
  liveSlots.value = nextSlots;
  draftSlots.value = nextSlots;
  emit("update:value", nextVal);
  void nextTick(() => {
    senderRef.value?.focus({ cursor: "end", preventScroll: true });
  });
}

const senderAutoSize = computed(() => ({ minRows: props.conversationId || props.lockProvider ? 1 : 2, maxRows: 10 }));

function onSenderCancel() {
  emit("stop");
}

function onSenderChange(val: string, _event?: Event, slotConfig?: SlotConfigType[]) {
  lastEditorValue = val;
  liveSlots.value = slotConfig ?? [];
  slashDismissed.value = false;
  emit("update:value", val);
  if (!composing.value) {
    updateSlashTrigger(val);
  }
  scheduleScrollSenderCaretIntoView(senderRef.value?.nativeElement);
}

function skillBadgeText(item: SkillEntry): string {
  if (item.kind === "command") return "命令";
  return item.source === "project" ? "工作目录" : "全局";
}

const modelOption = computed<ConfigOption | null>(() => {
  const opts = props.live.configOptions ?? [];
  return opts.find((o) => o.category === "model") ?? opts.find((o) => o.type === "select" && o.id.includes("model")) ?? null;
});
const modeConfig = computed<ConfigOption | null>(() => {
  if (props.live.modes) return null;
  return (props.live.configOptions ?? []).find((o) => o.category === "mode") ?? null;
});

function selectOptions(o: ConfigOption) {
  const list = o.options ?? [];
  return Array.isArray(list) && list.length && "group" in (list[0] as object)
    ? (list as { group: string; name: string; options: { value: string; name: string }[] }[]).flatMap((g) =>
        g.options.map((x) => ({ label: `${g.name} · ${x.name}`, value: x.value })),
      )
    : (list as { value: string; name: string }[]).map((x) => ({ label: x.name, value: x.value }));
}

const modes = computed(() => props.live.modes?.availableModes ?? []);
const canSend = computed(
  () => !props.disabled && (selectedSkillNames.value.length > 0 || props.value.trim().length > 0 || attached.value.length > 0),
);

function nicePath(p: string) {
  const home = store.boot?.home;
  if (home && p === home) return "~";
  if (home && p.startsWith(home + "/")) return "~" + p.slice(home.length);
  return p;
}

function projectName(p: string): string {
  const parts = p.split("/").filter(Boolean);
  return parts[parts.length - 1] || p;
}

const cwdSelectOpen = ref(false);

const projectOptions = computed(() => {
  const seen = new Set<string>();
  const list: { value: string; label: string; path: string }[] = [];
  for (const raw of [...(props.recentDirs ?? []), props.cwd]) {
    const dir = raw.trim().replace(/\/+$/, "") || raw.trim();
    if (!dir || seen.has(dir)) continue;
    seen.add(dir);
    list.push({ value: dir, label: projectName(dir), path: dir });
  }
  return list;
});

function filterProject(input: string, option: { label?: string; path?: string }) {
  const q = input.trim().toLowerCase();
  if (!q) return true;
  return Boolean(option.label?.toLowerCase().includes(q) || option.path?.toLowerCase().includes(q));
}

function onProjectChange(value: string) {
  emit("update:cwd", value);
}

function clearProject() {
  cwdSelectOpen.value = false;
  emit("update:cwd", "");
}

function openProjectDialog() {
  cwdSelectOpen.value = false;
  emit("cwd");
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
    item("不使用工作目录", clearProject),
    item("添加工作目录", openProjectDialog),
  ]);
}

function submit(msgFromSender?: string) {
  if (props.disabled) return;
  // Call getValue() first so SlotTextAreaProseMirror flushes its DOMObserver
  // synchronously — avoids dropping Enter right after an IME commit or fast typing.
  const editorVal = senderRef.value?.getValue?.();
  const rawText =
    typeof msgFromSender === "string"
      ? msgFromSender
      : (editorVal?.value ?? props.value);
  const text = rawText.trim();
  const hasSkills =
    selectedSkillNames.value.length > 0 ||
    (editorVal?.slotConfig?.some((s) => s.type === "custom") ?? false);
  if (!text && !hasSkills && attached.value.length === 0) return;
  const blocks: Block[] = [];
  if (text) blocks.push({ type: "text", text });
  for (const a of attached.value) blocks.push(a);
  if (running.value) {
    emit("enqueue", blocks);
  } else {
    emit("send", blocks);
  }
  attached.value = [];
  slashQuery.value = null;
  slashDismissed.value = false;
  lastEditorValue = "";
  liveSlots.value = [];
  draftSlots.value = [];
  emit("update:value", "");
  senderRef.value?.clear?.();
}

function onKeydown(e: KeyboardEvent): void | false {
  const ime = imeGuard.consumeKeydown(e);
  if (ime.active) {
    return handleImeKeydownForSender(e, ime);
  }
  if (slashOpen.value) {
    const count = slashItems.value.length;
    if (e.key === "Escape") {
      e.preventDefault();
      slashDismissed.value = true;
      return false;
    }
    if (count > 0) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        slashIndex.value = (slashIndex.value + 1) % count;
        return false;
      }
      if (e.key === "ArrowUp") {
        e.preventDefault();
        slashIndex.value = (slashIndex.value - 1 + count) % count;
        return false;
      }
      if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !e.metaKey && !e.ctrlKey)) {
        e.preventDefault();
        const item = slashItems.value[slashIndex.value];
        if (item) pickSkill(item);
        return false;
      }
    }
  }
  if (shouldSubmitOnKeydown(store.settings?.sendKey, e, isMac.value)) {
    e.preventDefault();
    if (!e.repeat) submit();
    return false;
  }
  return;
}

// Unified interactive deck above Composer: permission / skills / queue / files
const permList = computed(() => props.pendingPerms ?? []);
const queueList = computed(() => props.queuedMessages ?? []);
const pendingSteerBlocks = computed(() => props.live.pendingSteer ?? []);
const hasQueueCard = computed(() => pendingSteerBlocks.value.length > 0 || queueList.value.length > 0);
const submittingPermId = ref<string | null>(null);

const availableDeckCards = computed<DeckKind[]>(() => {
  const list: DeckKind[] = [];
  if (permList.value.length > 0) list.push("permission");
  if (hasQueueCard.value) list.push("queue");
  if (attached.value.length > 0) list.push("files");
  return list;
});

const activeDeck = ref<DeckKind | null>(null);

const effectiveDeck = computed<DeckKind | null>(() => {
  const avail = availableDeckCards.value;
  if (!avail.length) return null;
  if (activeDeck.value && avail.includes(activeDeck.value)) return activeDeck.value;
  return avail[0];
});

const backDeckCards = computed<DeckKind[]>(() =>
  availableDeckCards.value.filter((k) => k !== effectiveDeck.value),
);

watch(
  () => permList.value.length,
  (len, prev) => {
    if (len > (prev ?? 0)) activeDeck.value = "permission";
    if (len === 0) submittingPermId.value = null;
  },
);

watch(
  () => queueList.value.length,
  (len, prev) => {
    if (len > (prev ?? 0) && activeDeck.value !== "permission") activeDeck.value = "queue";
  },
);

watch(
  () => pendingSteerBlocks.value.length,
  (len, prev) => {
    if (len > (prev ?? 0) && activeDeck.value !== "permission") activeDeck.value = "queue";
  },
);

watch(
  () => attached.value.length,
  (len, prev) => {
    if (len > (prev ?? 0)) activeDeck.value = "files";
  },
);

watch(
  () => props.conversationId,
  () => {
    activeDeck.value = null;
    submittingPermId.value = null;
  },
);

function selectDeck(kind: DeckKind) {
  activeDeck.value = kind;
}

const currentPerm = computed(() => permList.value[0] ?? null);
const isAllowOption = (o: PermissionOption) => o.kind.startsWith("allow");
const permRejects = computed(() => (currentPerm.value?.options ?? []).filter((o) => !isAllowOption(o)));
const permAllows = computed(() => (currentPerm.value?.options ?? []).filter(isAllowOption));

function permOptionLabel(o: PermissionOption): string {
  if (o.kind === "allow_once") return "允许一次";
  if (o.kind === "allow_always") return "本会话允许";
  if (o.kind === "reject_once") return "拒绝";
  if (o.kind === "reject_always") return "始终拒绝";
  return o.name;
}

function answerPerm(requestId: string, optionId: string) {
  if (submittingPermId.value === requestId) return;
  submittingPermId.value = requestId;
  emit("respond-permission", requestId, optionId);
  window.setTimeout(() => {
    if (submittingPermId.value === requestId) submittingPermId.value = null;
  }, 3000);
}

function queuePreview(blocks: Block[]): string {
  const text = userText(blocks).replace(/\s+/g, " ").trim();
  const imgs = blocks.filter((b) => b.type === "image").length;
  const files = blocks.filter((b) => b.type === "resource_link").length;
  const attach: string[] = [];
  if (imgs) attach.push(`${imgs} 张图片`);
  if (files) attach.push(`${files} 个文件`);
  if (text && attach.length) return `${text} · ${attach.join("、")}`;
  return text || attach.join("、") || "待发送消息";
}

const filesSummary = computed(() => {
  const first = attached.value[0];
  if (!first) return "";
  const firstName = first.type === "image" ? "图片" : (first as { name?: string }).name || "文件";
  return attached.value.length > 1 ? `${firstName} 等 ${attached.value.length} 项` : firstName;
});

async function addFiles(files: FileList | File[]) {
  const list = Array.from(files);
  const added: Block[] = [];
  for (const file of list) {
    if (file.type.startsWith("image/") && file.size < 8 * 1024 * 1024) {
      const data = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result).split(",")[1] ?? "");
        reader.onerror = reject;
        reader.readAsDataURL(file);
      });
      const block: Block = { type: "image", data, mimeType: file.type, uri: `file://${file.name}` };
      bindAttachmentFile(block, file);
      added.push(block);
    } else {
      const block: Block = { type: "resource_link", uri: `file://${file.name}`, name: file.name, mimeType: file.type, size: file.size };
      bindAttachmentFile(block, file);
      added.push(block);
    }
  }
  if (added.length > 0) {
    attached.value = [...attached.value, ...added];
    activeDeck.value = "files";
  }
}

function onPasteFile(files: FileList) {
  void addFiles(files);
}

function onPaste(_e: ClipboardEvent, info: SenderPasteInfo) {
  void info;
}

function onDragEnter(e: DragEvent) {
  if (!e.dataTransfer?.types?.includes("Files")) return;
  dragDepth++;
  dragging.value = true;
}

function onDragLeave() {
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) dragging.value = false;
}

function onDrop(e: DragEvent) {
  dragDepth = 0;
  dragging.value = false;
  if (e.dataTransfer?.files?.length) {
    void addFiles(e.dataTransfer.files);
  }
}

function removeAt(i: number) {
  attached.value = attached.value.filter((_, idx) => idx !== i);
}

defineExpose({ addFiles });
</script>

<template>
  <div
    class="relative w-full"
    @dragenter.prevent="onDragEnter"
    @dragover.prevent
    @dragleave="onDragLeave"
    @drop.prevent="onDrop"
  >
    <!-- Floating Skills & Commands Popover triggered by typing / (zero layout shift) -->
    <div
      v-if="slashOpen"
      class="absolute left-0 right-0 bottom-full mb-2 z-30 rounded-[14px] border border-solid border-line-strong bg-surface-strong glass shadow-pop px-3 pt-[10px] pb-2.5 flex flex-col gap-[9px]"
    >
      <div class="flex items-center gap-2 px-[2px]">
        <span class="inline-flex items-center gap-[3px] text-[12px] fw-560 text-ink flex-none">
          <span class="xc-skill-slash font-bold font-mono">/</span>
          <span>{{ slashQuery ? slashQuery : 'Skills 与命令' }}</span>
        </span>
        <span class="text-[10.5px] text-ink-3 truncate">↑↓ 选择 · Enter 唤起 · Esc 收起</span>
        <span class="flex-1" />
        <div v-if="skillFilterTabs.length > 2" class="inline-flex items-center gap-[2px] p-[2px] rounded-[7px] bg-hover flex-none">
          <button
            v-for="tab in skillFilterTabs"
            :key="tab.key"
            type="button"
            class="border-0 text-[11px] leading-[18px] px-[7px] rounded-[5px] cursor-pointer transition-colors duration-120"
            :class="skillFilter === tab.key ? 'bg-surface-strong text-ink fw-540 shadow-[0_1px_2px_rgba(0,0,0,0.06)]' : 'bg-transparent text-ink-3 hover:text-ink-2'"
            @mousedown.prevent="skillFilter = tab.key"
          >
            {{ tab.label }}
          </button>
        </div>
        <Tooltip title="刷新 Skills" :mouse-enter-delay="0.3">
          <button
            type="button"
            class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer flex-none transition-colors duration-120 hover:bg-hover hover:text-ink"
            aria-label="刷新 Skills"
            @mousedown.prevent="onManualRefreshSkills"
          >
            <svg
              viewBox="0 0 24 24"
              class="w-[12.5px] h-[12.5px]"
              :class="{ 'animate-xc-spin': refreshingSkills }"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M21 12a9 9 0 1 1-2.64-6.36" />
              <path d="M21 3v6h-6" />
            </svg>
          </button>
        </Tooltip>
        <button type="button" class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer flex-none transition-colors duration-120 hover:bg-hover hover:text-ink" aria-label="收起" @mousedown.prevent="slashDismissed = true">
          <svg viewBox="0 0 24 24" class="w-[13px] h-[13px]" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <path d="M18 6 6 18" />
            <path d="m6 6 12 12" />
          </svg>
        </button>
      </div>

      <div ref="slashListRef" v-if="slashItems.length" class="flex flex-col gap-[2px] max-h-[220px] overflow-y-auto pr-[2px]">
        <button
          v-for="(c, i) in slashItems"
          :key="c.name"
          type="button"
          class="flex items-center gap-2.5 w-full px-2.5 py-[6px] rounded-[8px] border border-solid text-left cursor-pointer min-w-0 transition-colors duration-120"
          :class="
            i === slashIndex
              ? 'border-[var(--skill-row-active-border)] bg-[var(--skill-row-active-bg)]'
              : 'border-transparent bg-transparent hover:bg-hover'
          "
          :title="c.description || c.name"
          @mouseenter="slashIndex = i"
          @mousedown.prevent="pickSkill(c)"
        >
          <span
            class="w-[5px] h-[5px] rounded-full flex-none"
            :class="c.kind === 'command' ? 'bg-ink-3' : c.source === 'project' ? 'bg-[var(--skill-accent)]' : 'bg-[var(--ok)]'"
          />
          <span class="flex-none max-w-[200px] text-[12.5px] fw-560 text-ink truncate font-mono">/{{ c.name }}</span>
          <span class="flex-1 min-w-0 text-[11.5px] text-ink-3 truncate">{{ c.description || '点击或按 Enter 唤起' }}</span>
          <span
            class="flex-none text-[10px] leading-[16px] px-[6px] rounded-[4px]"
            :class="
              c.kind === 'skill' && c.source === 'project'
                ? 'xc-skill-tag-project'
                : 'bg-hover text-ink-3'
            "
          >
            {{ skillBadgeText(c) }}
          </span>
        </button>
      </div>
      <div v-else class="py-3 px-2 text-center text-[12px] text-ink-3">
        {{ allSkills.length ? '未找到匹配的 Skill 或命令' : '暂无可用 Skills（可在工作目录 .claude/skills 或 ~/.claude/skills 添加）' }}
      </div>
    </div>

    <!-- Peeking back cards (click any card to bring it to the front) -->
    <div v-if="backDeckCards.length" class="flex flex-col items-center relative z-1 -mb-[10px]">
      <button
        v-for="(kind, idx) in backDeckCards"
        :key="kind"
        type="button"
        class="group/peek flex items-center gap-2 h-[38px] px-[14px] pb-2 border border-solid border-b-0 rounded-t-[14px] glass text-ink-2 text-[12px] cursor-pointer transition-all duration-200 ease-xc hover:-translate-y-[2px] hover:text-ink"
        :class="[
          backDeckCards.length >= 2 && idx === 0 ? 'w-[90%] -mb-[10px] z-1 opacity-88' : 'w-[95%] z-2',
          kind === 'permission'
            ? 'border-[color-mix(in_srgb,var(--warn)_36%,var(--border-strong))] bg-[color-mix(in_srgb,var(--warn-soft)_45%,var(--surface-2))] hover:bg-[color-mix(in_srgb,var(--warn-soft)_65%,var(--surface))]'
            : 'border-line-strong bg-surface-2 hover:bg-surface',
        ]"
        @click="selectDeck(kind)"
      >
        <template v-if="kind === 'permission' && currentPerm">
          <span class="w-[6px] h-[6px] rounded-full flex-none bg-warn animate-xc-pulse-fast" />
          <span class="fw-560 text-ink flex-none">待确认{{ permList.length > 1 ? ` (${permList.length})` : '' }}</span>
          <span class="flex-1 min-w-0 text-left text-ink-2 truncate">{{ currentPerm.title }}</span>
          <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
        </template>
        <template v-else-if="kind === 'queue' && hasQueueCard">
          <span
            class="w-[6px] h-[6px] rounded-full flex-none"
            :class="pendingSteerBlocks.length ? 'bg-ok animate-pulse' : 'bg-ink-solid opacity-70'"
          />
          <span class="fw-560 text-ink flex-none">
            {{
              pendingSteerBlocks.length && queueList.length
                ? `引导中 · 待发 (${queueList.length})`
                : pendingSteerBlocks.length
                  ? "中途引导中"
                  : `待发消息 (${queueList.length})`
            }}
          </span>
          <span class="flex-1 min-w-0 text-left text-ink-2 truncate">
            {{ pendingSteerBlocks.length ? queuePreview(pendingSteerBlocks) : queuePreview(queueList[0].blocks) }}
          </span>
          <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
        </template>
        <template v-else-if="kind === 'files'">
          <span class="w-[6px] h-[6px] rounded-full flex-none bg-ok" />
          <span class="fw-560 text-ink flex-none">已选附件 ({{ attached.length }})</span>
          <span class="flex-1 min-w-0 text-left text-ink-2 truncate">{{ filesSummary }}</span>
          <span class="text-[11px] text-ink-3 flex-none px-[6px] py-[1px] rounded-[5px] bg-hover transition-colors duration-140 group-hover/peek:text-ink group-hover/peek:bg-active">切换</span>
        </template>
      </button>
    </div>

    <div
      class="relative z-2 rounded-[20px]"
      :class="[
        effectiveDeck !== null ? 'border border-solid glass shadow-composer' : '',
        effectiveDeck === 'permission'
          ? 'border-[color-mix(in_srgb,var(--warn)_38%,var(--border-strong))] bg-[color-mix(in_srgb,var(--warn-soft)_32%,var(--surface-2))]'
          : effectiveDeck !== null
            ? 'border-line-strong bg-surface-2'
            : '',
      ]"
    >
      <!-- Active Front Card: Permission Confirmation -->
      <div v-if="effectiveDeck === 'permission' && currentPerm" class="px-[14px] py-[11px]">
        <div class="flex items-center gap-[10px] min-w-0">
          <span class="w-7 h-7 rounded-[8px] inline-grid place-items-center flex-none bg-[color-mix(in_srgb,var(--warn)_15%,transparent)] text-warn" aria-hidden="true">
            <svg viewBox="0 0 24 24" class="w-[15px] h-[15px]" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10" />
              <path d="M12 8v4" />
              <path d="M12 16h.01" />
            </svg>
          </span>
          <div class="flex-1 min-w-0 cursor-pointer" @click="emit('jump-turn', currentPerm.turnId)">
            <div class="flex items-center gap-[6px] min-w-0">
              <span class="text-[13px] fw-580 text-ink truncate">{{ currentPerm.title }}</span>
              <span v-if="permList.length > 1" class="text-[10.5px] leading-4 px-[5px] rounded-[5px] bg-[color-mix(in_srgb,var(--warn)_18%,transparent)] text-warn flex-none font-mono">1 / {{ permList.length }}</span>
            </div>
            <div v-if="currentPerm.detail" class="text-[11px] text-ink-3 mt-[1px] truncate font-mono" :title="currentPerm.detail">
              {{ nicePath(currentPerm.detail) }}
            </div>
          </div>
          <div class="inline-flex items-center gap-[6px] flex-none">
            <button
              v-for="o in permRejects"
              :key="o.optionId"
              type="button"
              class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid border-line-strong bg-surface-strong text-ink-2 whitespace-nowrap transition-all duration-140 hover:not-disabled:text-err hover:not-disabled:border-[color-mix(in_srgb,var(--err)_35%,var(--border-strong))] hover:not-disabled:bg-err-soft disabled:opacity-55 disabled:cursor-wait"
              :disabled="submittingPermId === currentPerm.requestId"
              @click="answerPerm(currentPerm.requestId, o.optionId)"
            >
              {{ permOptionLabel(o) }}
            </button>
            <button
              v-for="o in permAllows"
              :key="o.optionId"
              type="button"
              class="h-[27px] px-[11px] rounded-[8px] text-[12px] fw-540 cursor-pointer border border-solid whitespace-nowrap transition-all duration-140 disabled:opacity-55 disabled:cursor-wait"
              :class="
                o.kind === 'allow_always'
                  ? 'border-line-strong bg-surface-strong text-ink hover:not-disabled:bg-hover hover:not-disabled:border-[color-mix(in_srgb,var(--ink)_28%,var(--border-strong))]'
                  : 'bg-ink-solid border-ink-solid text-ink-inv hover:not-disabled:opacity-88'
              "
              :disabled="submittingPermId === currentPerm.requestId"
              @click="answerPerm(currentPerm.requestId, o.optionId)"
            >
              {{ permOptionLabel(o) }}
            </button>
          </div>
        </div>
      </div>

      <!-- Active Front Card: Queued Messages & Pending Mid-turn Steer -->
      <div v-else-if="effectiveDeck === 'queue' && hasQueueCard" class="px-3 py-2">
        <div class="w-full flex flex-col gap-1 max-h-[132px] overflow-y-auto">
          <div
            v-if="pendingSteerBlocks.length"
            class="flex items-center gap-2 min-h-[26px] py-[2px] pl-[6px] pr-1 rounded-[7px] bg-[color-mix(in_srgb,var(--ok)_9%,transparent)] border border-solid border-[color-mix(in_srgb,var(--ok)_24%,transparent)]"
          >
            <span class="inline-flex items-center gap-1 h-[17px] px-1.5 rounded-[5px] bg-[color-mix(in_srgb,var(--ok)_16%,transparent)] text-ok text-[10px] fw-560 flex-none">
              <span class="w-[5px] h-[5px] rounded-full bg-ok animate-pulse" />
              <span>引导中</span>
            </span>
            <span class="flex-1 min-w-0 text-[12px] text-ink truncate" :title="queuePreview(pendingSteerBlocks)">
              {{ queuePreview(pendingSteerBlocks) }}
            </span>
            <div class="inline-flex items-center gap-[2px] flex-none">
              <Tooltip title="不等待回合结束，立即打断当前输出并发送" :mouse-enter-delay="0.25">
                <button
                  type="button"
                  class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-warn-soft hover:text-warn [&>svg]:w-[12.5px] [&>svg]:h-[12.5px]"
                  aria-label="立即打断并发送"
                  @click.stop="emit('interrupt-pending-steer')"
                >
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z" />
                  </svg>
                </button>
              </Tooltip>
            </div>
          </div>
          <div v-for="(item, qi) in queueList" :key="item.id" class="flex items-center gap-2 min-h-[26px] py-[2px] pl-[6px] pr-1 rounded-[7px] transition-colors duration-140 ease-xc hover:bg-hover">
            <span class="w-[17px] h-[17px] rounded-[5px] bg-hover border border-solid border-line text-ink-3 text-[10.5px] inline-grid place-items-center flex-none font-mono">{{ qi + 1 }}</span>
            <span class="flex-1 min-w-0 text-[12px] text-ink truncate" :title="queuePreview(item.blocks)">{{ queuePreview(item.blocks) }}</span>
            <div class="inline-flex items-center gap-[2px] flex-none">
              <Tooltip title="中途引导：不打断当前输出，在回合边界自动注入" :mouse-enter-delay="0.25">
                <button type="button" class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-ink-solid hover:text-ink-inv [&>svg]:w-[12.5px] [&>svg]:h-[12.5px]" aria-label="中途引导" @click.stop="emit('steer-queued', item.id)">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M5 3h14" />
                    <path d="m18 13-6-6-6 6" />
                    <path d="M12 7v14" />
                  </svg>
                </button>
              </Tooltip>
              <Tooltip title="立即打断当前输出并发送" :mouse-enter-delay="0.25">
                <button type="button" class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-2 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-warn-soft hover:text-warn [&>svg]:w-[12.5px] [&>svg]:h-[12.5px]" aria-label="立即打断并发送" @click.stop="emit('interrupt-queued', item.id)">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z" />
                  </svg>
                </button>
              </Tooltip>
              <Tooltip title="放回输入框编辑" :mouse-enter-delay="0.25">
                <button type="button" class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-active hover:text-ink [&>svg]:w-[12.5px] [&>svg]:h-[12.5px]" aria-label="编辑" @click.stop="emit('edit-queued', item.id)">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z" />
                  </svg>
                </button>
              </Tooltip>
              <Tooltip title="移出队列" :mouse-enter-delay="0.25">
                <button type="button" class="w-[22px] h-[22px] border-0 p-0 rounded-[6px] bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer transition-colors duration-140 hover:bg-err-soft hover:text-err [&>svg]:w-[12.5px] [&>svg]:h-[12.5px]" aria-label="删除" @click.stop="emit('remove-queued', item.id)">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M18 6 6 18" />
                    <path d="m6 6 12 12" />
                  </svg>
                </button>
              </Tooltip>
            </div>
          </div>
        </div>
      </div>

      <!-- Active Front Card: Uploaded Files / Images -->
      <AttachmentDeck
        v-else-if="effectiveDeck === 'files' && attached.length"
        :blocks="attached"
        @remove="removeAt"
        @add="inputFiles?.click()"
      />

      <!-- Layer 2: Main Sender card keeps its full 4-corner 18px rounded border intact -->
      <div
        class="relative z-2 border border-solid glass rounded-[18px] transition-all duration-180 ease-xc overflow-hidden focus-within:bg-surface-strong focus-within:border-[color-mix(in_srgb,var(--ink)_28%,var(--border-strong))] focus-within:shadow-[var(--shadow-composer),0_0_0_3px_var(--accent-soft)]"
        :class="[
          effectiveDeck !== null ? 'mx-[-1px] mb-[-1px] bg-surface-strong shadow-[0_-2px_12px_rgba(0,0,0,0.1),var(--glass-rim)]' : 'bg-surface shadow-composer',
          dragging ? 'border-ink-solid shadow-[0_0_0_3px_var(--accent-soft)]' : 'border-line-strong',
        ]"
        @keyup="onComposerSelectionChange"
        @mouseup="onComposerSelectionChange()"
        @compositionstart.capture="onCompositionStart"
        @compositionend.capture="onCompositionEnd"
      >
        <div v-if="dragging" class="absolute inset-0 z-20 flex items-center justify-center gap-2 bg-surface-strong glass text-ink text-[13px] fw-550 pointer-events-none">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" class="w-[15px] h-[15px] flex-none">
            <path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48" />
          </svg>
          <span>松手即可附加图片或文件</span>
        </div>

        <Sender
          ref="senderRef"
          :slot-config="draftSlots"
          :loading="false"
          :disabled="disabled"
          :submit-type="senderSubmitType"
          :auto-size="senderAutoSize"
          :placeholder="placeholder ?? '描述你想完成的任务…'"
          :on-change="onSenderChange"
          :on-key-down="onKeydown"
          :on-paste-file="onPasteFile"
          :on-paste="onPaste"
          :on-submit="submit"
          :on-cancel="onSenderCancel"
          class="xc-sender"
        >
          <template #suffix><span class="hidden" /></template>
          <template #footer>
            <div class="flex items-center gap-[6px] min-h-8 min-w-0">
              <!-- Leftmost: File / Image attachment -->
              <Tooltip title="添加图片或文件（支持拖拽 / 粘贴）" :mouse-enter-delay="0.3">
                <button
                  type="button"
                  class="inline-grid place-items-center w-7 h-7 border border-solid border-transparent rounded-[8px] bg-transparent text-ink-2 cursor-pointer transition-colors duration-140 hover:bg-hover hover:border-line hover:text-ink p-0"
                  @click="inputFiles?.click()"
                  aria-label="添加附件"
                >
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" class="w-[15px] h-[15px] flex-none">
                    <path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48" />
                  </svg>
                </button>
              </Tooltip>

              <span class="flex-1" />

              <!-- Rightmost: Standalone Thinking/Reasoning icon (Codex-style) + Agent/Model Picker + Send -->
              <div class="inline-flex items-center gap-[5px] min-w-0 flex-[0_1_auto]">
                <Dropdown :menu="effortMenu" :trigger="['click']" placement="topRight" :disabled="!effortSupported">
                  <Tooltip :title="effortTitle" :mouse-enter-delay="0.3">
                    <button
                      class="inline-grid place-items-center w-7 h-7 border border-solid rounded-[8px] cursor-pointer transition-colors duration-140 p-0 disabled:cursor-not-allowed"
                      :class="effortSupported ? THINK_TIER_CLASSES[currentEffortTier] : 'text-ink-3 bg-transparent border-line opacity-55'"
                      :disabled="!effortSupported"
                      aria-label="思考强度"
                    >
                      <!-- Lucide Brain -->
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" class="w-[15px] h-[15px] flex-none">
                        <path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z" />
                        <path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z" />
                        <path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4" />
                        <path d="M17.599 6.5a3 3 0 0 0 .399-1.375" />
                        <path d="M6.003 5.125A3 3 0 0 0 6.401 6.5" />
                        <path d="M3.477 10.896a4 4 0 0 1 .585-.396" />
                        <path d="M19.938 10.5a4 4 0 0 1 .585.396" />
                        <path d="M6 18a4 4 0 0 1-1.967-.516" />
                        <path d="M19.967 17.484A4 4 0 0 1 18 18" />
                      </svg>
                    </button>
                  </Tooltip>
                </Dropdown>

                <ProviderPicker
                  class="min-w-0"
                  :model-value="agentId"
                  :model-option="modelOption"
                  :selected-model-value="selectedModelValue"
                  :live-status="live.status"
                  :locked="lockProvider"
                  :commit-on-pick="commitProviderOnPick"
                  :switch-disabled="running"
                  :cwd="cwd"
                  @update:model-value="(id) => emit('update:agentId', id)"
                  @pick-model="(cid, val) => emit('pick-model', cid, val)"
                  @switch-agent="(aid, cid, val) => emit('switch-agent', aid, cid, val)"
                  @manage="emit('manage')"
                />

                <template v-if="running">
                  <Tooltip
                    v-if="canSend"
                    :title="`加入待发队列 (${sendKeyHint})`"
                    :mouse-enter-delay="0.3"
                  >
                    <button
                      class="w-[30px] h-[30px] rounded-full border border-solid border-line-strong bg-surface-2 text-ink inline-grid place-items-center cursor-pointer flex-none transition-all duration-140 ease-xc hover:bg-ink-solid hover:border-ink-solid hover:text-ink-inv hover:scale-[1.04] active:scale-[0.96] p-0"
                      @click="() => submit()"
                      aria-label="加入队列"
                    >
                      <!-- Lucide ArrowUp -->
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" class="w-[14px] h-[14px]">
                        <line x1="12" y1="19" x2="12" y2="5" />
                        <polyline points="5 12 12 5 19 12" />
                      </svg>
                    </button>
                  </Tooltip>
                  <Tooltip title="停止生成" :mouse-enter-delay="0.3">
                    <button
                      class="w-[30px] h-[30px] rounded-full border-0 p-0 bg-ink-solid text-ink-inv inline-grid place-items-center cursor-pointer flex-none transition-all duration-140 ease-xc hover:scale-[1.04] active:scale-[0.96]"
                      @click="emit('stop')"
                      aria-label="停止"
                    >
                      <span class="w-[9px] h-[9px] rounded-[2px] bg-ink-inv" />
                    </button>
                  </Tooltip>
                </template>
                <Tooltip v-else :title="`发送 (${sendKeyHint})`" :mouse-enter-delay="0.3">
                  <button
                    class="w-[30px] h-[30px] rounded-full border-0 p-0 bg-ink-solid text-ink-inv inline-grid place-items-center cursor-pointer flex-none transition-all duration-140 ease-xc hover:not-disabled:scale-[1.04] active:not-disabled:scale-[0.96] disabled:bg-hover disabled:text-ink-3 disabled:cursor-not-allowed disabled:opacity-65"
                    :disabled="!canSend"
                    @click="() => submit()"
                    aria-label="发送"
                  >
                    <!-- Lucide ArrowUp -->
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" class="w-[14px] h-[14px]">
                      <line x1="12" y1="19" x2="12" y2="5" />
                      <polyline points="5 12 12 5 19 12" />
                    </svg>
                  </button>
                </Tooltip>
              </div>
            </div>
          </template>
        </Sender>
      </div>
    </div>

    <!-- Below Sender: Permission Select (downward), Directory, and Git Branch -->
    <div class="flex items-center gap-1 px-[6px] pt-2 min-h-8 flex-nowrap overflow-x-auto sm:overflow-hidden">
      <Dropdown :menu="permissionMenu" :trigger="['click']" placement="bottomLeft" :disabled="isPi">
        <Tooltip :title="isPi ? 'Pi 仅支持完全访问模式' : '选择权限模式'" :mouse-enter-delay="0.35">
          <button
            class="inline-flex items-center gap-[5px] h-6 px-2 border border-solid border-transparent rounded-[7px] bg-transparent text-[11.5px] flex-none transition-colors duration-140"
            :class="[
              isPi ? 'cursor-default' : 'cursor-pointer hover:bg-surface-2 hover:border-line hover:text-ink',
              effectivePerm === 'full' ? 'text-warn' : effectivePerm === 'auto' ? 'text-ink' : 'text-ink-2',
            ]"
          >
            <!-- Lucide LockOpen / Zap / Shield -->
            <svg v-if="effectivePerm === 'full'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[12.5px] h-[12.5px] flex-none">
              <rect width="18" height="11" x="3" y="11" rx="2" ry="2" />
              <path d="M7 11V7a5 5 0 0 1 9.9-1" />
            </svg>
            <svg v-else-if="effectivePerm === 'auto'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[12.5px] h-[12.5px] flex-none">
              <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
            </svg>
            <svg v-else viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[12.5px] h-[12.5px] flex-none">
              <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10" />
            </svg>
            <span>{{ currentPermLabel }}</span>
            <svg v-if="!isPi" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="w-[11px] h-[11px] opacity-65 flex-none">
              <polyline points="6 9 12 15 18 9" />
            </svg>
          </button>
        </Tooltip>
      </Dropdown>

      <template v-if="!hideCwd">
        <span class="w-[1px] h-3 bg-line-strong mx-[2px]" />

        <span
          class="inline-flex items-center flex-[0_1_auto] min-w-0 max-w-[230px]"
          :title="cwdLocked ? (cwd ? '对话开始后不能改工作目录' : '当前对话未指定工作目录') : cwd || '选择工作目录（可选）'"
        >
          <Select
            :value="cwd || undefined"
            :open="cwdSelectOpen"
            :options="projectOptions"
            :disabled="cwdLocked"
            :filter-option="filterProject"
            :list-height="200"
            :virtual="false"
            :popup-render="renderProjectPopup"
            :classes="{ popup: { root: 'xc-cwd-select-popup' } }"
            show-search
            placement="bottomLeft"
            variant="borderless"
            size="small"
            :suffix="null"
            class="xc-cwd-select"
            placeholder="无工作目录"
            @open-change="(v: boolean) => (cwdSelectOpen = v)"
            @change="onProjectChange"
          >
            <template #prefix>
              <!-- Lucide Folder -->
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[12.5px] h-[12.5px] flex-none">
                <path d="M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.93a2 2 0 0 1-1.66-.9l-.82-1.2A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13c0 1.1.9 2 2 2Z" />
              </svg>
            </template>
            <template #optionRender="{ option }">
              <div class="flex flex-col min-w-0 leading-[1.35]">
                <span class="truncate text-[12px]">{{ option.data.label }}</span>
                <span class="truncate text-[10.5px] font-mono text-ink-3">{{ option.data.path }}</span>
              </div>
            </template>
          </Select>
        </span>
      </template>

      <template v-if="!hideCwd && isGitRepo">
        <span class="w-[1px] h-3 bg-line-strong mx-[2px]" />
        <Popover
          :open="branchPopoverOpen"
          trigger="click"
          placement="bottomLeft"
          :arrow="false"
          @open-change="onBranchPopoverOpenChange"
        >
          <template #content>
            <div class="w-[248px] flex flex-col gap-2">
              <div
                v-if="isDetachedHead"
                class="flex items-center justify-between gap-2 px-2 py-1.5 rounded-[7px] bg-surface-2 border border-solid border-line text-[11px] text-ink-3"
                @contextmenu.prevent="copyBranchName(currentBranch)"
              >
                <span class="truncate">
                  游离 HEAD · <code class="font-mono text-ink-2">{{ currentBranch }}</code>
                </span>
                <Tooltip title="复制当前提交哈希" :mouse-enter-delay="0.3">
                  <button
                    type="button"
                    class="inline-grid place-items-center w-5 h-5 border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors duration-120 hover:bg-hover hover:text-ink"
                    aria-label="复制当前提交哈希"
                    @click="copyBranchName(currentBranch)"
                  >
                    <CopyOutlined class="text-[11px]" />
                  </button>
                </Tooltip>
              </div>
              <div v-if="branches.length" class="flex flex-col gap-0.5 max-h-[200px] overflow-y-auto">
                <div
                  v-for="b in branches"
                  :key="b"
                  class="group/br flex items-center gap-0.5 rounded-[7px] transition-colors duration-120"
                  :class="b === currentBranch ? 'bg-active' : 'hover:bg-hover'"
                  @contextmenu.prevent="copyBranchName(b)"
                >
                  <button
                    type="button"
                    class="flex-1 min-w-0 flex items-center justify-between gap-2 px-2 py-[5px] rounded-[7px] border-0 bg-transparent text-left text-[12px] cursor-pointer transition-colors duration-120"
                    :class="b === currentBranch ? 'text-ink fw-540' : 'text-ink-2 group-hover/br:text-ink'"
                    :title="`${b}（右键复制分支名）`"
                    :disabled="switchingBranch"
                    @click="switchBranch(b)"
                  >
                    <span class="font-mono truncate min-w-0">{{ b }}</span>
                    <svg
                      v-if="b === currentBranch"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      stroke-width="2"
                      stroke-linecap="round"
                      stroke-linejoin="round"
                      class="w-[13px] h-[13px] text-ok flex-none"
                    >
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  </button>
                  <Tooltip v-if="b !== currentBranch" title="删除分支" :mouse-enter-delay="0.35">
                    <button
                      type="button"
                      class="inline-grid place-items-center w-6 h-6 mr-0.5 border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer flex-none opacity-0 transition-all duration-120 group-hover/br:opacity-75 hover:!opacity-100 hover:bg-err-soft hover:text-err focus-visible:opacity-100"
                      aria-label="删除分支"
                      @click.stop="confirmDeleteBranch(b)"
                    >
                      <DeleteOutlined class="text-[11px]" />
                    </button>
                  </Tooltip>
                </div>
              </div>
              <div v-else class="px-2 py-1.5 text-[11.5px] text-ink-3">
                {{ gitFallbackRepo ? '重启服务后可切换分支' : '暂无本地分支' }}
              </div>

              <div class="h-[1px] bg-line -mx-1" />

              <div v-if="creatingBranch" class="flex flex-col gap-1.5">
                <div class="text-[11px] text-ink-3 px-0.5 truncate">
                  基于 <code class="font-mono text-ink-2">{{ currentBranch }}</code> 新建分支
                </div>
                <div class="flex items-center gap-1.5">
                  <Input
                    ref="newBranchInputRef"
                    v-model:value="newBranchName"
                    size="small"
                    class="font-mono text-[11.5px] flex-1"
                    placeholder="例如 feat/auth"
                    :disabled="newBranchBusy"
                    @press-enter="submitCreateBranch"
                    @keydown.esc.stop="creatingBranch = false"
                  />
                  <button
                    type="button"
                    class="h-6 px-2.5 rounded-[6px] border-0 bg-ink-solid text-ink-inv text-[11.5px] fw-520 cursor-pointer flex-none transition-opacity duration-120 hover:not-disabled:opacity-88 disabled:opacity-45 disabled:cursor-not-allowed"
                    :disabled="newBranchBusy || !newBranchName.trim()"
                    @click="submitCreateBranch"
                  >
                    {{ newBranchBusy ? '创建中' : '创建' }}
                  </button>
                </div>
              </div>
              <button
                v-else
                type="button"
                class="w-full flex items-center gap-1.5 px-2 py-[5px] rounded-[7px] border-0 bg-transparent text-ink-2 text-[12px] cursor-pointer transition-colors duration-120 hover:bg-hover hover:text-ink"
                @click="startCreateBranch"
              >
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="w-[13px] h-[13px] flex-none">
                  <line x1="12" y1="5" x2="12" y2="19" />
                  <line x1="5" y1="12" x2="19" y2="12" />
                </svg>
                <span>新建分支</span>
              </button>
            </div>
          </template>

          <Tooltip
            :open="branchPopoverOpen ? false : undefined"
            :title="isDetachedHead ? `游离 HEAD（${currentBranch}），点击切换或新建分支，右键复制` : `切换或新建 Git 分支（当前：${currentBranch}，右键复制）`"
            :mouse-enter-delay="0.35"
          >
            <button
              type="button"
              class="inline-flex items-center gap-[5px] h-6 px-2 border border-solid border-transparent rounded-[7px] bg-transparent text-ink-2 text-[11.5px] cursor-pointer flex-[0_1_auto] min-w-0 max-w-[140px] transition-colors duration-140 hover:bg-surface-2 hover:border-line hover:text-ink disabled:opacity-60 disabled:cursor-wait"
              :disabled="switchingBranch || newBranchBusy"
              @contextmenu.prevent="copyBranchName(currentBranch)"
            >
              <!-- Lucide GitBranch -->
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[12.5px] h-[12.5px] flex-none">
                <line x1="6" x2="6" y1="3" y2="15" />
                <circle cx="18" cy="6" r="3" />
                <circle cx="6" cy="18" r="3" />
                <path d="M18 9a9 9 0 0 1-9 9" />
              </svg>
              <span class="truncate font-mono">{{ switchingBranch ? '切换中…' : currentBranch }}</span>
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="w-[11px] h-[11px] opacity-65 flex-none">
                <polyline points="6 9 12 15 18 9" />
              </svg>
            </button>
          </Tooltip>
        </Popover>
      </template>

      <slot name="bar-extra" :is-git-repo="isGitRepo" :current-branch="currentBranch" :branches="branches" />
    </div>

    <Modal
      :open="Boolean(deletingBranch)"
      title="删除本地分支"
      :width="400"
      centered
      ok-text="删除"
      ok-type="primary"
      :ok-button-props="{ danger: true }"
      cancel-text="取消"
      :confirm-loading="deleteBranchBusy"
      @ok="doDeleteBranch"
      @cancel="deletingBranch = null"
    >
      <div v-if="deletingBranch" class="flex flex-col gap-3 pt-1">
        <p class="m-0 text-[12.5px] text-ink-2 leading-[1.55]">
          确定要删除该本地分支吗？该操作不会影响远程仓库中的分支。
        </p>
        <div class="rounded-[10px] bg-surface-2 border border-solid border-line overflow-hidden">
          <div class="px-3 py-2.5 flex items-center justify-between gap-2">
            <div class="flex flex-col gap-0.5 min-w-0">
              <span class="text-[11px] text-ink-3">分支名</span>
              <span class="font-mono text-[12px] text-ink break-all">{{ deletingBranch }}</span>
            </div>
            <Tooltip title="复制分支名" :mouse-enter-delay="0.3">
              <button
                type="button"
                class="inline-grid place-items-center w-6 h-6 border-0 p-0 rounded-[6px] bg-transparent text-ink-3 cursor-pointer flex-none transition-colors duration-120 hover:bg-hover hover:text-ink"
                aria-label="复制分支名"
                @click="copyBranchName(deletingBranch)"
              >
                <CopyOutlined class="text-[12px]" />
              </button>
            </Tooltip>
          </div>
          <div class="px-3 py-2.5 border-0 border-t border-solid border-line">
            <Checkbox v-model:checked="deleteBranchForce">
              <span class="text-[12px] text-ink-2">强制删除（即使包含未合并提交）</span>
            </Checkbox>
          </div>
        </div>
      </div>
    </Modal>

    <input ref="inputFiles" type="file" multiple hidden @change="(e) => addFiles((e.target as HTMLInputElement).files!)" />
  </div>
</template>
