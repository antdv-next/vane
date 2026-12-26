<script setup lang="ts">
import { Icon } from "@iconify/vue";
import { computed, nextTick, ref, watch } from "vue";
import { renderFileIcon } from "../fileIcons";
import { btwAvailable, globalNotifCount, globalRunningCount, isMac, store } from "../store";
import type { WorkspaceNode } from "../types";
import { folderLabelFor, workspaceTabs, type SingletonPanelTabKind } from "../workspaceTabs";

const props = defineProps<{
  cwd: string;
  filesCwd: string;
  active: boolean;
  tree: WorkspaceNode[];
  loadingTree: boolean;
}>();

const emit = defineEmits<{
  openTool: [kind: SingletonPanelTabKind];
  openTerminal: [];
  openFile: [relPath: string];
  ensureTree: [];
}>();

const inputRef = ref<HTMLInputElement | null>(null);
const query = ref("");
const focused = ref(false);
const highlightIdx = ref(0);

interface FlatFile {
  relPath: string;
  name: string;
  dir: string;
}

function flattenFiles(nodes: WorkspaceNode[], parent = "", out: FlatFile[] = []): FlatFile[] {
  for (const n of nodes) {
    if (n.notice) continue;
    const rel = parent ? `${parent}/${n.path}` : n.path;
    if (n.isDir === true || Array.isArray(n.children)) {
      if (Array.isArray(n.children)) flattenFiles(n.children, rel, out);
    } else {
      out.push({
        relPath: rel,
        name: n.title,
        dir: parent,
      });
    }
  }
  return out;
}

const allFiles = computed(() => flattenFiles(props.tree));

const searchResults = computed<FlatFile[]>(() => {
  const q = query.value.trim().toLowerCase();
  if (!q) return [];
  const tokens = q.split(/\s+/).filter(Boolean);
  const scored: Array<{ file: FlatFile; score: number }> = [];
  for (const f of allFiles.value) {
    const nameLower = f.name.toLowerCase();
    const pathLower = f.relPath.toLowerCase();
    if (!tokens.every((t) => pathLower.includes(t))) continue;
    let score = 0;
    if (nameLower === q) score = 100;
    else if (nameLower.startsWith(q)) score = 80;
    else if (nameLower.includes(q)) score = 60;
    else if (tokens.every((t) => nameLower.includes(t))) score = 40;
    else score = 20;
    // Prefer shallower paths when tied
    score -= Math.min(15, f.relPath.split("/").length);
    scored.push({ file: f, score });
  }
  scored.sort((a, b) => b.score - a.score || a.file.relPath.localeCompare(b.file.relPath));
  return scored.slice(0, 12).map((s) => s.file);
});

const showDropdown = computed(() => focused.value && Boolean(query.value.trim()) && Boolean(props.filesCwd));

watch(searchResults, () => {
  highlightIdx.value = 0;
});

watch(
  () => [props.active, workspaceTabs.newTabFocusSeq] as const,
  ([isActive]) => {
    if (!isActive) return;
    if (props.filesCwd && props.tree.length === 0 && !props.loadingTree) {
      emit("ensureTree");
    }
    void nextTick(() => {
      inputRef.value?.focus();
    });
  },
  { immediate: true },
);

watch(
  () => props.filesCwd,
  (dir) => {
    query.value = "";
    if (props.active && dir && props.tree.length === 0 && !props.loadingTree) {
      emit("ensureTree");
    }
  },
);

function onSearchFocus() {
  focused.value = true;
  if (props.filesCwd && props.tree.length === 0 && !props.loadingTree) {
    emit("ensureTree");
  }
}

function onSearchBlur() {
  window.setTimeout(() => {
    focused.value = false;
  }, 140);
}

function selectResult(relPath: string) {
  query.value = "";
  focused.value = false;
  emit("openFile", relPath);
}

function onSearchKeydown(e: KeyboardEvent) {
  if (e.key === "Escape") {
    query.value = "";
    return;
  }
  if (!searchResults.value.length) return;
  if (e.key === "ArrowDown") {
    e.preventDefault();
    highlightIdx.value = (highlightIdx.value + 1) % searchResults.value.length;
  } else if (e.key === "ArrowUp") {
    e.preventDefault();
    highlightIdx.value = (highlightIdx.value - 1 + searchResults.value.length) % searchResults.value.length;
  } else if (e.key === "Enter") {
    e.preventDefault();
    const hit = searchResults.value[highlightIdx.value];
    if (hit) selectResult(hit.relPath);
  }
}

const dirBadge = computed(() => (props.cwd ? folderLabelFor(props.cwd, "") : ""));

interface LauncherCard {
  key: string;
  label: string;
  icon: string;
  hint?: string;
  onClick: () => void;
}

const cards = computed<LauncherCard[]>(() => {
  const list: LauncherCard[] = [
    {
      key: "overview",
      label: "运行总览",
      icon: "lucide:activity",
      hint: globalRunningCount.value > 0 ? `${globalRunningCount.value} 个运行中` : "Agent / 进程 / 端口",
      onClick: () => emit("openTool", "overview"),
    },
    {
      key: "files",
      label: "文件",
      icon: "lucide:folder",
      onClick: () => emit("openTool", "files"),
    },
    ...(store.navMode !== "space"
      ? [
          {
            key: "changes",
            label: "变更",
            icon: "lucide:file-diff",
            onClick: () => emit("openTool", "changes"),
          },
        ]
      : []),
    {
      key: "notifications",
      label: "通知",
      icon: "lucide:bell",
      hint: globalNotifCount.value > 0 ? `${globalNotifCount.value} 条待处理` : undefined,
      onClick: () => emit("openTool", "notifications"),
    },
    {
      key: "terminal",
      label: "终端",
      icon: "lucide:square-terminal",
      hint: dirBadge.value || undefined,
      onClick: () => emit("openTerminal"),
    },
    {
      key: "search",
      label: "搜索",
      icon: "lucide:search",
      hint: isMac.value ? "⇧⌘F" : "Ctrl+⇧F",
      onClick: () => emit("openTool", "search"),
    },
  ];
  if (store.navMode !== "space") {
    list.push({
      key: "trajectory",
      label: "调用轨迹",
      icon: "lucide:route",
      hint: "Turn / Tool / Timing",
      onClick: () => emit("openTool", "trajectory"),
    });
  }
  if (store.navMode === "space") {
    list.push({
      key: "bots",
      label: "成员 Bot",
      icon: "lucide:bot",
      onClick: () => emit("openTool", "bots"),
    });
  }
  if (store.navMode === "bot") {
    list.push({
      key: "botPanel",
      label: "Bot 面板",
      icon: "lucide:calendar-clock",
      onClick: () => emit("openTool", "botPanel"),
    });
  }
  // Btw (旁聊) is offered only for agents that advertise ACP session/fork.
  if (store.navMode === "chat" && btwAvailable.value) {
    list.push({
      key: "btw",
      label: "旁聊",
      icon: "lucide:message-circle-more",
      hint: "完整上下文 · 不落会话",
      onClick: () => emit("openTool", "btw"),
    });
  }
  return list;
});
</script>

<template>
  <div class="xc-ws-newtab flex-1 min-h-0 overflow-y-auto px-6 pt-[clamp(44px,16vh,140px)] pb-10">
    <div class="w-full max-w-[540px] mx-auto flex flex-col gap-8">
      <!-- Pill File Quick-Open Search -->
      <div class="relative">
        <label
          class="group/qsearch h-[44px] flex items-center gap-2.5 px-4 rounded-full border border-solid border-line bg-surface shadow-card transition-all duration-160 ease-xc"
          :class="
            props.filesCwd
              ? 'cursor-text hover:border-line-strong focus-within:bg-modal focus-within:border-line-strong focus-within:shadow-pop'
              : 'opacity-60 cursor-not-allowed'
          "
        >
          <Icon
            icon="lucide:search"
            :width="15.5"
            :height="15.5"
            class="text-ink-3 flex-none transition-colors duration-140 group-focus-within/qsearch:text-ink-2"
          />
          <input
            ref="inputRef"
            v-model="query"
            type="text"
            :disabled="!props.filesCwd"
            class="flex-1 min-w-0 border-0 outline-none bg-transparent text-ink text-[13.5px] leading-[20px] p-0 placeholder:text-ink-3 focus-visible:shadow-none disabled:cursor-not-allowed"
            :placeholder="props.filesCwd ? '搜索工作区文件…' : '当前对话未关联工作目录'"
            @focus="onSearchFocus"
            @blur="onSearchBlur"
            @keydown="onSearchKeydown"
          />
          <button
            v-if="query"
            type="button"
            class="inline-grid place-items-center w-5 h-5 border-0 p-0 rounded-full bg-hover text-ink-3 cursor-pointer flex-none transition-colors hover:bg-active hover:text-ink"
            aria-label="清空搜索"
            @mousedown.prevent
            @click="query = ''"
          >
            <Icon icon="lucide:x" :width="11" :height="11" />
          </button>
        </label>

        <!-- Quick-open Results Dropdown -->
        <div
          v-if="showDropdown"
          class="absolute left-0 right-0 top-[calc(100%+8px)] z-30 rounded-[14px] border border-solid border-line-strong bg-modal shadow-pop p-1.5 max-h-[300px] overflow-y-auto"
          role="listbox"
          aria-label="匹配文件"
        >
          <div
            v-if="props.loadingTree && allFiles.length === 0"
            class="px-3 py-5 text-center text-[12px] text-ink-3"
          >
            正在索引工作区文件…
          </div>
          <div
            v-else-if="searchResults.length === 0"
            class="px-3 py-5 text-center text-[12px] text-ink-3"
          >
            没有找到匹配「{{ query.trim() }}」的文件
          </div>
          <button
            v-for="(item, idx) in searchResults"
            v-else
            :key="item.relPath"
            type="button"
            role="option"
            :aria-selected="idx === highlightIdx"
            class="w-full border-0 rounded-[9px] px-2.5 py-[7px] flex items-center gap-2 text-left cursor-pointer transition-colors duration-100"
            :class="idx === highlightIdx ? 'bg-active text-ink' : 'bg-transparent text-ink-2 hover:bg-hover'"
            @mousedown.prevent="selectResult(item.relPath)"
            @mouseenter="highlightIdx = idx"
          >
            <component :is="renderFileIcon(item.relPath, false, false, 15)" class="flex-none" />
            <span class="text-[12.5px] font-medium text-ink truncate flex-none max-w-[52%]">{{ item.name }}</span>
            <span v-if="item.dir" class="text-[11px] font-mono text-ink-3 truncate ml-auto">{{ item.dir }}</span>
          </button>
        </div>
      </div>

      <!-- "打开" Launcher Grid -->
      <div class="flex flex-col gap-3">
        <div class="flex items-center justify-between gap-2 px-0.5">
          <span class="text-[12.5px] font-medium text-ink-2">打开</span>
          <span
            v-if="dirBadge"
            class="text-[11px] font-mono text-ink-3 truncate max-w-[65%]"
            :title="props.cwd"
          >
            {{ dirBadge }}
          </span>
        </div>

        <div class="xc-ws-launcher-grid">
          <button
            v-for="card in cards"
            :key="card.key"
            type="button"
            class="group/card flex flex-col items-start justify-between gap-3.5 min-h-[84px] px-3.5 py-3 rounded-[14px] border border-solid border-line bg-surface-2 text-left cursor-pointer transition-all duration-150 ease-xc hover:bg-surface hover:border-line-strong hover:shadow-card active:scale-[0.98]"
            @click="card.onClick()"
          >
            <Icon
              :icon="card.icon"
              :width="17"
              :height="17"
              class="text-ink-2 transition-colors duration-140 group-hover/card:text-ink [&_*]:[stroke-width:1.8]"
            />
            <div class="w-full min-w-0 flex items-baseline justify-between gap-1.5">
              <span class="text-[13px] fw-530 text-ink leading-tight truncate">{{ card.label }}</span>
              <span
                v-if="card.hint"
                class="text-[10px] font-mono text-ink-3 opacity-80 truncate max-w-[56%]"
                :title="card.hint"
              >
                {{ card.hint }}
              </span>
            </div>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
