<script setup lang="ts">
import { FolderOutlined, RightOutlined, SearchOutlined, UpOutlined } from "@antdv-next/icons";
import { Button, Input, Spin } from "antdv-next";
import { computed, ref, watch } from "vue";
import { api, inApp } from "../api";
import { store } from "../store";
import type { DirListing } from "../types";

const props = defineProps<{ path?: string; active?: boolean; listHeight?: string }>();
const emit = defineEmits<{ pick: [path: string] }>();

const current = ref<DirListing | null>(null);
const typed = ref("");
const filter = ref("");
const loading = ref(false);
const error = ref("");

async function go(path: string) {
  loading.value = true;
  error.value = "";
  filter.value = "";
  try {
    current.value = await api.listDir(path);
    typed.value = current.value.path;
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    loading.value = false;
  }
}

watch(
  () => props.active,
  (active) => {
    if (active) void go(props.path || store.settings?.recentDirs?.[0] || "~");
  },
  { immediate: true },
);

const breadcrumbs = computed<{ label: string; path: string }[]>(() => {
  const p = current.value?.path;
  if (!p) return [];
  const home = store.boot?.home;
  if (home && (p === home || p.startsWith(home + "/"))) {
    const rel = p.slice(home.length).split("/").filter(Boolean);
    const items = [{ label: "~", path: home }];
    let acc = home;
    for (const seg of rel) {
      acc = `${acc}/${seg}`;
      items.push({ label: seg, path: acc });
    }
    return items;
  }
  const segs = p.split("/").filter(Boolean);
  const items = [{ label: "/", path: "/" }];
  let acc = "";
  for (const seg of segs) {
    acc = `${acc}/${seg}`;
    items.push({ label: seg, path: acc });
  }
  return items;
});

const visibleDirs = computed(() => {
  const dirs = current.value?.dirs ?? [];
  const q = filter.value.trim().toLowerCase();
  return q ? dirs.filter((d) => d.toLowerCase().includes(q)) : dirs;
});

async function pickNative() {
  const path = await api.pickFolder();
  if (path) emit("pick", path);
}

const parent = computed(() => current.value?.parent ?? "");

defineExpose({ current, go });
</script>

<template>
  <div class="xc-folder-path-row flex gap-[6px]">
    <Input
      v-model:value="typed"
      class="font-mono"
      size="middle"
      placeholder="/path/to/project"
      @press-enter="go(typed)"
    >
      <template #prefix><FolderOutlined class="text-ink-3" /></template>
    </Input>
    <Button @click="go(typed)">前往</Button>
    <Button v-if="inApp" @click="pickNative">浏览…</Button>
  </div>

  <div v-if="breadcrumbs.length" class="flex items-center flex-wrap gap-[2px] mt-2 px-[6px] py-1 rounded-[8px] bg-hover min-h-7">
    <template v-for="(c, i) in breadcrumbs" :key="c.path">
      <span v-if="i > 0" class="text-ink-3 opacity-50 text-[11px]">/</span>
      <button
        class="border-0 bg-transparent text-[11.5px] px-[5px] py-[1px] rounded-[5px] cursor-pointer font-mono transition-colors duration-120 hover:bg-active hover:text-ink"
        :class="i === breadcrumbs.length - 1 ? 'text-ink fw-560' : 'text-ink-3'"
        @click="go(c.path)"
      >
        {{ c.label }}
      </button>
    </template>
    <span
      v-if="current?.isRepo"
      class="ml-1 text-[10.5px] text-ink-3 bg-surface-strong border border-solid border-line rounded-[5px] px-[6px] leading-[18px] font-mono flex-none"
    >
      git
    </span>
    <Input
      v-if="(current?.dirs ?? []).length > 8"
      v-model:value="filter"
      size="small"
      variant="borderless"
      allow-clear
      placeholder="筛选子目录…"
      class="ml-auto w-[136px]"
    >
      <template #prefix><SearchOutlined class="text-ink-3" /></template>
    </Input>
  </div>

  <div
    class="mt-2 overflow-y-auto border border-solid border-line rounded-[10px] p-1 relative"
    :class="props.listHeight ?? 'h-[248px]'"
  >
    <button
      v-if="parent"
      class="flex items-center gap-2 w-full border-0 bg-transparent rounded-[7px] px-2 py-[6px] text-left text-[13px] text-ink-3 cursor-pointer transition-colors duration-120 hover:bg-hover"
      @click="go(parent)"
    >
      <UpOutlined />
      <span class="font-mono">..</span>
    </button>
    <Spin v-if="loading" size="small" class="absolute inset-0 grid place-items-center" />
    <template v-else>
      <button
        v-for="d in visibleDirs"
        :key="d"
        class="group flex items-center gap-2 w-full border-0 bg-transparent rounded-[7px] px-2 py-[6px] text-left text-[13px] text-ink cursor-pointer transition-colors duration-120 hover:bg-hover"
        @click="go(`${current?.path}/${d}`)"
      >
        <FolderOutlined class="text-ink-3 text-[13px]" />
        <span class="flex-1 truncate">{{ d }}</span>
        <RightOutlined class="text-[9px] text-ink-3 opacity-0 transition-opacity duration-120 group-hover:opacity-100" />
      </button>
      <div v-if="!visibleDirs.length" class="p-5 text-center text-[12.5px] text-ink-3">
        {{ filter ? "没有匹配的子目录" : "这个目录里没有子目录" }}
      </div>
    </template>
  </div>

  <div v-if="error" class="mt-2 text-[12px] text-err">{{ error }}</div>
</template>
