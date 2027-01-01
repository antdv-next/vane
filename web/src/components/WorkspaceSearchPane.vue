<script setup lang="ts">
import {
  CloseOutlined,
  DownOutlined,
  EllipsisOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  ReloadOutlined,
  RightOutlined,
  SearchOutlined,
} from "@antdv-next/icons";
import { Spin, Tooltip } from "antdv-next";
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from "vue";
import { api } from "../api";
import { renderFileIcon } from "../fileIcons";
import { store } from "../store";
import type { WorkspaceSearchMatch, WorkspaceSearchResult } from "../types";
import { openEditorFile } from "../workspaceEditor";

const props = defineProps<{
  cwd: string;
  active: boolean;
}>();

const query = ref("");
const includePattern = ref("");
const excludePattern = ref("");
const showFilters = ref(false);
const caseSensitive = ref(false);
const wholeWord = ref(false);
const useRegex = ref(false);

const searching = ref(false);
const searchError = ref("");
const result = ref<WorkspaceSearchResult | null>(null);
const collapsedFiles = reactive<Record<string, boolean>>({});
const activeMatchKey = ref("");

const inputRef = ref<HTMLInputElement | null>(null);
let searchSeq = 0;
let abortController: AbortController | null = null;
let debounceTimer: ReturnType<typeof setTimeout> | null = null;

function cancelSearch() {
  searchSeq++;
  if (debounceTimer) clearTimeout(debounceTimer);
  debounceTimer = null;
  abortController?.abort();
  abortController = null;
  searching.value = false;
}

function focusInput() {
  void nextTick(() => {
    inputRef.value?.focus();
    inputRef.value?.select();
  });
}

defineExpose({ focusInput });

watch(
  () => props.active,
  (isActive) => {
    if (!isActive) return;
    focusInput();
    if (query.value && !result.value && !searchError.value && !searching.value && !debounceTimer) {
      scheduleSearch(120);
    }
  },
  { immediate: true },
);

watch(
  () => store.workspaceSearchFocusSeq,
  () => {
    if (props.active) focusInput();
  },
);

watch(() => props.cwd, () => scheduleSearch(120, true));

async function runSearch() {
  const q = query.value;
  const cwd = props.cwd;
  const seq = searchSeq;
  const controller = new AbortController();
  abortController = controller;
  searching.value = true;
  searchError.value = "";
  try {
    const res = await api.workspaceSearch(
      cwd,
      q,
      {
        caseSensitive: caseSensitive.value,
        wholeWord: wholeWord.value,
        regex: useRegex.value,
        include: includePattern.value.trim() || undefined,
        exclude: excludePattern.value.trim() || undefined,
      },
      controller.signal,
    );
    if (seq !== searchSeq || props.cwd !== cwd) return;
    result.value = res;
    for (const k of Object.keys(collapsedFiles)) delete collapsedFiles[k];
  } catch (e) {
    if (controller.signal.aborted || seq !== searchSeq) return;
    searchError.value = e instanceof Error ? e.message : String(e);
    result.value = null;
  } finally {
    if (abortController === controller) abortController = null;
    if (seq === searchSeq) {
      searching.value = false;
    }
  }
}

function scheduleSearch(delay: number, reset = false) {
  cancelSearch();
  searchError.value = "";
  if (reset || !query.value) {
    result.value = null;
    activeMatchKey.value = "";
    for (const k of Object.keys(collapsedFiles)) delete collapsedFiles[k];
  }
  if (!props.active || !props.cwd || !query.value) return;
  if (!delay) {
    void runSearch();
    return;
  }
  debounceTimer = setTimeout(() => {
    debounceTimer = null;
    void runSearch();
  }, delay);
}

watch([query, includePattern, excludePattern], () => scheduleSearch(220));
watch([caseSensitive, wholeWord, useRegex], () => scheduleSearch(0));

function triggerImmediateSearch() {
  cancelSearch();
  if (props.cwd && query.value) void runSearch();
}

function clearQuery() {
  query.value = "";
  inputRef.value?.focus();
}

const allCollapsed = computed(() => {
  const files = result.value?.files ?? [];
  if (!files.length) return false;
  return files.every((f) => collapsedFiles[f.path]);
});

function toggleAllGroups() {
  const files = result.value?.files ?? [];
  const next = !allCollapsed.value;
  for (const f of files) {
    collapsedFiles[f.path] = next;
  }
}

function toggleFileGroup(path: string) {
  collapsedFiles[path] = !collapsedFiles[path];
}

function fileBasename(p: string): string {
  return p.split("/").pop() || p;
}

function fileParentDir(p: string): string {
  const idx = p.lastIndexOf("/");
  return idx >= 0 ? p.slice(0, idx) : "";
}

function splitSnippet(m: WorkspaceSearchMatch): [string, string, string] {
  const s = Math.max(0, Math.min(m.start, m.text.length));
  const e = Math.max(s, Math.min(m.end, m.text.length));
  return [m.text.slice(0, s), m.text.slice(s, e), m.text.slice(e)];
}

function onSelectMatch(filePath: string, match: WorkspaceSearchMatch, pin: boolean) {
  if (!props.cwd) return;
  activeMatchKey.value = `${filePath}:${match.line}:${match.column}`;
  openEditorFile(props.cwd, filePath, {
    pin,
    line: match.line,
    column: match.column,
    length: match.length,
  });
}

onBeforeUnmount(cancelSearch);
</script>

<template>
  <div class="flex-1 min-h-0 flex flex-col overflow-hidden">
    <!-- VS Code-style Search Inputs & Toggles -->
    <div class="flex-none flex flex-col gap-[6px] p-2 border-0 border-b border-solid border-line bg-surface-2">
      <div class="flex items-center gap-1">
        <div
          class="flex-1 min-w-0 flex items-center gap-[4px] h-[28px] pl-[8px] pr-[4px] rounded-[7px] border border-solid border-line bg-surface focus-within:border-line-strong transition-colors duration-120"
        >
          <SearchOutlined class="text-[11.5px] text-ink-3 flex-none" />
          <input
            ref="inputRef"
            v-model="query"
            type="text"
            class="flex-1 min-w-0 border-0 outline-none bg-transparent text-ink text-[12px] leading-[18px] placeholder:text-ink-3"
            placeholder="搜索文件内容…"
            @keydown.enter.prevent="triggerImmediateSearch"
            @keydown.esc="clearQuery"
          />
          <button
            v-if="query"
            type="button"
            class="inline-grid place-items-center w-[16px] h-[16px] border-0 p-0 rounded-full bg-transparent text-ink-3 text-[9px] cursor-pointer hover:bg-hover hover:text-ink flex-none"
            title="清空"
            @click="clearQuery"
          >
            <CloseOutlined />
          </button>

          <div class="inline-flex items-center gap-[2px] flex-none pl-[2px]">
            <Tooltip title="区分大小写" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="ws-search-opt"
                :class="{ active: caseSensitive }"
                :aria-pressed="caseSensitive"
                @click="caseSensitive = !caseSensitive"
              >
                Aa
              </button>
            </Tooltip>
            <Tooltip title="全词匹配" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="ws-search-opt"
                :class="{ active: wholeWord }"
                :aria-pressed="wholeWord"
                @click="wholeWord = !wholeWord"
              >
                <span class="underline decoration-current underline-offset-[2px]">ab</span>
              </button>
            </Tooltip>
            <Tooltip title="使用正则表达式" :mouse-enter-delay="0.35">
              <button
                type="button"
                class="ws-search-opt"
                :class="{ active: useRegex }"
                :aria-pressed="useRegex"
                @click="useRegex = !useRegex"
              >
                .*
              </button>
            </Tooltip>
          </div>
        </div>

        <Tooltip :title="showFilters ? '收起文件筛选' : '包含 / 排除文件筛选'" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="inline-grid place-items-center w-[26px] h-[28px] border border-solid rounded-[7px] cursor-pointer text-[13px] flex-none transition-colors duration-120"
            :class="
              showFilters || includePattern.trim() || excludePattern.trim()
                ? 'border-line-strong bg-active text-ink'
                : 'border-transparent bg-transparent text-ink-3 hover:bg-hover hover:text-ink'
            "
            @click="showFilters = !showFilters"
          >
            <EllipsisOutlined />
          </button>
        </Tooltip>
      </div>

      <!-- Optional Include / Exclude glob filters -->
      <div v-if="showFilters" class="flex flex-col gap-[5px]">
        <div
          class="flex items-center gap-[6px] h-[25px] px-[8px] rounded-[6px] border border-solid border-line bg-surface focus-within:border-line-strong"
        >
          <span class="text-[10.5px] text-ink-3 flex-none select-none">包含</span>
          <input
            v-model="includePattern"
            type="text"
            class="flex-1 min-w-0 border-0 outline-none bg-transparent text-ink text-[11.5px] font-mono placeholder:text-ink-3 placeholder:font-sans"
            placeholder="例如 *.ts, web/**"
            @keydown.enter.prevent="triggerImmediateSearch"
          />
          <button
            v-if="includePattern"
            type="button"
            class="inline-grid place-items-center w-4 h-4 border-0 p-0 rounded-full bg-transparent text-ink-3 text-[9px] cursor-pointer hover:text-ink"
            @click="includePattern = ''"
          >
            <CloseOutlined />
          </button>
        </div>
        <div
          class="flex items-center gap-[6px] h-[25px] px-[8px] rounded-[6px] border border-solid border-line bg-surface focus-within:border-line-strong"
        >
          <span class="text-[10.5px] text-ink-3 flex-none select-none">排除</span>
          <input
            v-model="excludePattern"
            type="text"
            class="flex-1 min-w-0 border-0 outline-none bg-transparent text-ink text-[11.5px] font-mono placeholder:text-ink-3 placeholder:font-sans"
            placeholder="例如 *.test.ts, docs/**"
            @keydown.enter.prevent="triggerImmediateSearch"
          />
          <button
            v-if="excludePattern"
            type="button"
            class="inline-grid place-items-center w-4 h-4 border-0 p-0 rounded-full bg-transparent text-ink-3 text-[9px] cursor-pointer hover:text-ink"
            @click="excludePattern = ''"
          >
            <CloseOutlined />
          </button>
        </div>
      </div>

      <!-- Summary Row -->
      <div v-if="query && (result || searching)" class="flex items-center justify-between gap-2 px-[2px] text-[11px] text-ink-3">
        <div class="inline-flex items-center gap-[6px] min-w-0 truncate">
          <Spin v-if="searching" size="small" />
          <template v-else-if="result">
            <span class="truncate">
              {{ result.totalMatches }} 处匹配 · {{ result.totalFiles }} 个文件
            </span>
            <span
              v-if="result.truncated"
              class="flex-none px-[4px] py-[0px] rounded-[4px] bg-warn-soft text-warn text-[10px]"
              title="结果过多已截断，请细化关键词或文件筛选"
            >
              已截断
            </span>
          </template>
        </div>
        <div v-if="result && result.files.length > 0" class="inline-flex items-center gap-[2px] flex-none">
          <Tooltip :title="allCollapsed ? '全部展开' : '全部折叠'" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="inline-grid place-items-center w-[20px] h-[20px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer text-[11px] hover:bg-hover hover:text-ink"
              @click="toggleAllGroups"
            >
              <MenuUnfoldOutlined v-if="allCollapsed" />
              <MenuFoldOutlined v-else />
            </button>
          </Tooltip>
          <Tooltip title="重新搜索" :mouse-enter-delay="0.35">
            <button
              type="button"
              class="inline-grid place-items-center w-[20px] h-[20px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer text-[11px] hover:bg-hover hover:text-ink"
              @click="triggerImmediateSearch"
            >
              <ReloadOutlined :spin="searching" />
            </button>
          </Tooltip>
        </div>
      </div>
    </div>

    <!-- Results List -->
    <div class="flex-1 min-h-0 overflow-y-auto px-[6px] py-[6px]">
      <div v-if="searchError" class="p-4 text-[12px] text-err text-center break-words">
        {{ searchError }}
      </div>
      <div
        v-else-if="!query"
        class="h-full flex flex-col items-center justify-center gap-2 p-6 text-center text-[12px] text-ink-3"
      >
        <SearchOutlined class="text-[18px] opacity-40" />
        <span>输入关键词在当前工作区全文搜索</span>
        <span class="text-[11px] opacity-75">点击匹配行将在悬浮窗中打开并定位</span>
      </div>
      <div
        v-else-if="!searching && result && result.files.length === 0"
        class="p-6 text-center text-[12px] text-ink-3"
      >
        未找到与「{{ query }}」匹配的内容
      </div>
      <div v-else-if="result" class="flex flex-col gap-[3px]">
        <div v-for="file in result.files" :key="file.path" class="flex flex-col">
          <!-- File group header -->
          <button
            type="button"
            class="w-full flex items-center gap-[5px] h-[25px] px-[5px] border-0 rounded-[5px] bg-transparent text-left cursor-pointer transition-colors duration-120 hover:bg-hover"
            :title="file.path"
            @click="toggleFileGroup(file.path)"
          >
            <RightOutlined v-if="collapsedFiles[file.path]" class="text-[9px] text-ink-3 flex-none" />
            <DownOutlined v-else class="text-[9px] text-ink-3 flex-none" />
            <component :is="renderFileIcon(file.path, false, false, 14)" class="flex-none" />
            <span class="text-[12px] font-medium text-ink truncate">{{ fileBasename(file.path) }}</span>
            <span
              v-if="fileParentDir(file.path)"
              class="text-[11px] text-ink-3 truncate flex-1 min-w-0 opacity-80 font-mono"
            >
              {{ fileParentDir(file.path) }}
            </span>
            <span
              class="ml-auto flex-none px-[5px] py-[0px] rounded-full bg-hover text-[10px] text-ink-2 font-mono leading-[16px]"
            >
              {{ file.matches.length }}
            </span>
          </button>

          <!-- Match rows under file -->
          <div v-if="!collapsedFiles[file.path]" class="flex flex-col pl-[14px] mt-[1px] mb-[3px]">
            <button
              v-for="(m, idx) in file.matches"
              :key="`${file.path}:${m.line}:${m.column}:${idx}`"
              type="button"
              class="ws-search-row w-full flex items-baseline gap-[8px] py-[3px] px-[6px] border-0 rounded-[5px] bg-transparent text-left cursor-pointer transition-colors duration-100 hover:bg-hover"
              :class="{ 'is-active': activeMatchKey === `${file.path}:${m.line}:${m.column}` }"
              :title="`${file.path}:${m.line} — 单击预览，双击固定标签`"
              @click="onSelectMatch(file.path, m, false)"
              @dblclick.stop="onSelectMatch(file.path, m, true)"
            >
              <span class="flex-none w-[28px] text-right font-mono text-[10.5px] text-ink-3 opacity-75 select-none">
                {{ m.line }}
              </span>
              <span class="flex-1 min-w-0 font-mono text-[11.5px] leading-[17px] text-ink-2 truncate">
                <template v-for="(seg, sIdx) in splitSnippet(m)" :key="sIdx">
                  <mark v-if="sIdx === 1 && seg" class="ws-search-hit">{{ seg }}</mark>
                  <template v-else>{{ seg }}</template>
                </template>
              </span>
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
