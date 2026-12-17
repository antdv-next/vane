<script setup lang="ts">
import { FolderOutlined } from "@antdv-next/icons";
import { Button, Modal, message } from "antdv-next";
import { computed, ref, watch } from "vue";
import { addProjectDir, store } from "../store";
import FolderBrowser from "./FolderBrowser.vue";

const props = defineProps<{ open: boolean; value?: string }>();
const emit = defineEmits<{ "update:open": [boolean]; pick: [path: string] }>();

const browser = ref<InstanceType<typeof FolderBrowser> | null>(null);
const start = ref("");
const busy = ref(false);

function normalize(p: string): string {
  const trimmed = p.trim().replace(/\\/g, "/");
  if (!trimmed) return "";
  if (trimmed === "/" || /^[a-zA-Z]:\/?$/.test(trimmed)) return trimmed.replace(/\/?$/, "/");
  return trimmed.replace(/\/+$/, "");
}

const projects = computed(() => {
  const seen = new Set<string>();
  const list: string[] = [];
  for (const raw of store.settings?.recentDirs ?? []) {
    const dir = normalize(raw);
    if (!dir || seen.has(dir)) continue;
    seen.add(dir);
    list.push(dir);
  }
  return list;
});

const browsing = computed(() => browser.value?.current?.path ?? "");
const browsingKey = computed(() => normalize(browsing.value));
const isAdded = computed(() => projects.value.includes(browsingKey.value));

function projectName(p: string): string {
  const parts = p.split("/").filter(Boolean);
  return parts[parts.length - 1] || p;
}

function displayPath(p: string): string {
  const home = normalize(store.boot?.home ?? "");
  if (home && p === home) return "~";
  if (home && p.startsWith(`${home}/`)) return `~${p.slice(home.length)}`;
  return p;
}

const conversationCount = computed(() => {
  const dir = browsingKey.value;
  if (!dir) return 0;
  let n = 0;
  for (const m of Object.values(store.metas)) {
    if (m.botId || m.ephemeral) continue;
    if (normalize(m.worktreeRepo || m.cwd || "") === dir) n += 1;
  }
  return n;
});

watch(
  () => props.open,
  (open) => {
    if (!open) return;
    start.value = normalize(props.value ?? "") || (projects.value[0] ?? "");
  },
  { immediate: true },
);

function close() {
  emit("update:open", false);
}

function select(path: string) {
  if (normalize(path) === browsingKey.value) return;
  void browser.value?.go(path);
}

async function use(path: string) {
  const dir = normalize(path);
  if (!dir || busy.value) return;
  busy.value = true;
  try {
    if (!projects.value.includes(dir)) await addProjectDir(dir);
    emit("pick", dir);
    close();
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  } finally {
    busy.value = false;
  }
}

</script>

<template>
  <Modal :open="props.open" :width="760" centered title="工作目录" :footer="null" @cancel="close">
    <div class="flex gap-3 min-h-0 max-h-[min(560px,78vh)]">
      <!-- Left: added projects -->
      <div class="w-[260px] flex-none flex flex-col min-h-0 border border-solid border-line rounded-[12px] bg-surface-2 overflow-hidden">
        <div class="flex items-center gap-2 px-3 h-9 flex-none border-0 border-b border-solid border-line">
          <span class="text-[12px] fw-560 text-ink-2">已添加的工作目录</span>
          <span class="text-[11px] text-ink-3">{{ projects.length }}</span>
        </div>

        <div class="flex-1 min-h-0 overflow-y-auto p-[6px] flex flex-col gap-[6px]">
          <button
            v-for="p in projects"
            :key="p"
            type="button"
            class="w-full min-w-0 flex flex-col gap-[1px] px-2 py-[6px] border-0 bg-transparent rounded-[8px] text-left cursor-pointer transition-colors duration-120"
            :class="p === browsingKey ? 'bg-active' : 'hover:bg-hover'"
            :title="`${p}\n单击在右侧查看，双击直接使用`"
            @click="select(p)"
            @dblclick="use(p)"
          >
            <span class="flex items-center gap-[6px] min-w-0">
              <FolderOutlined class="text-ink-3 text-[12.5px] flex-none" />
              <span class="truncate text-[12.5px] text-ink">{{ projectName(p) }}</span>
            </span>
            <span class="truncate text-[11px] font-mono text-ink-3">{{ displayPath(p) }}</span>
          </button>

          <div v-if="!projects.length" class="px-3 py-6 text-center text-[12px] text-ink-3 leading-[1.6]">
            还没有添加工作目录。<br />在右侧选择目录，使用后即会出现在这里。
          </div>
        </div>
      </div>

      <!-- Right: browse any directory; using it is the only confirmation -->
      <div class="flex-1 min-w-0 flex flex-col min-h-0 overflow-y-auto">
        <FolderBrowser
          ref="browser"
          :path="start || undefined"
          :active="props.open"
          list-height="h-[320px]"
          @pick="use"
        />

        <div class="flex items-center gap-2 mt-3 flex-none">
          <span v-if="isAdded" class="text-[11px] text-ink-3">{{ conversationCount }} 个对话</span>
          <span v-else-if="browsing" class="text-[11px] text-ink-3">使用后会加入左侧工作目录列表，Agent 会在这个目录里读写文件与执行命令</span>
          <span class="flex-1" />
          <Button @click="close">取消</Button>
          <Button type="primary" :loading="busy" :disabled="!browsing || busy" @click="use(browsing)">
            {{ isAdded ? "使用这个工作目录" : "使用这个目录" }}
          </Button>
        </div>
      </div>
    </div>
  </Modal>
</template>
