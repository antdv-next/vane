<script setup lang="ts">
import { FolderOutlined, HddOutlined, RightOutlined, SearchOutlined, UpOutlined } from "@antdv-next/icons";
import { Button, Input, Spin } from "antdv-next";
import { computed, ref, watch } from "vue";
import { api, inApp } from "../api";
import { breadcrumbs, COMPUTER_LABEL, hasSwitchableRoots, joinPath, rootLabel } from "../dirPaths";
import { defaultRecentDir, store } from "../store";
import type { DirCrumb } from "../dirPaths";
import type { DirListing } from "../types";

const props = defineProps<{ path?: string; active?: boolean; listHeight?: string }>();
const emit = defineEmits<{ pick: [path: string] }>();

const current = ref<DirListing | null>(null);
const typed = ref("");
const filter = ref("");
const loading = ref(false);
const error = ref("");
const atVolumes = ref(false);

async function go(path: string) {
  loading.value = true;
  error.value = "";
  filter.value = "";
  atVolumes.value = false;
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
    if (active) void go(props.path || defaultRecentDir() || "~");
  },
  { immediate: true },
);

const parent = computed(() => current.value?.parent ?? "");
const roots = computed(() => current.value?.roots ?? []);
const volumes = computed<{ label: string; path: string }[]>(() =>
  roots.value.map((r) => ({ label: rootLabel(r), path: r })),
);
// POSIX has the single "/" root that ".." already reaches, so the volume list
// only earns its place on Windows when another volume (or a local drive from a
// UNC share) is reachable.
const switchable = computed(() => hasSwitchableRoots(current.value?.path ?? "", roots.value));

const crumbs = computed<DirCrumb[]>(() =>
  atVolumes.value
    ? [{ label: COMPUTER_LABEL, path: "", roots: true }]
    : breadcrumbs(current.value?.path ?? "", { home: store.boot?.home, roots: roots.value }),
);

const visibleDirs = computed(() => {
  const dirs = current.value?.dirs ?? [];
  const q = filter.value.trim().toLowerCase();
  return q ? dirs.filter((d) => d.toLowerCase().includes(q)) : dirs;
});

async function pickNative() {
  const path = await api.pickFolder();
  if (path) emit("pick", path);
}

function open(crumb: DirCrumb) {
  if (crumb.roots) {
    atVolumes.value = !atVolumes.value;
    return;
  }
  void go(crumb.path);
}

// The volume list is not a directory, so there is nothing to pick while it shows.
const selected = computed(() => (atVolumes.value ? null : current.value));

defineExpose({ current: selected, go });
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

  <div v-if="crumbs.length" class="flex items-center flex-wrap gap-[2px] mt-2 px-[6px] py-1 rounded-[8px] bg-hover min-h-7">
    <template v-for="(c, i) in crumbs" :key="c.path">
      <span v-if="i > 0" class="text-ink-3 opacity-50 text-[11px]">/</span>
      <button
        class="border-0 bg-transparent text-[11.5px] px-[5px] py-[1px] rounded-[5px] cursor-pointer font-mono transition-colors duration-120 hover:bg-active hover:text-ink"
        :class="i === crumbs.length - 1 ? 'text-ink fw-560' : 'text-ink-3'"
        @click="open(c)"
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
      v-if="!atVolumes && (current?.dirs ?? []).length > 8"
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
      v-if="parent && !atVolumes"
      class="flex items-center gap-2 w-full border-0 bg-transparent rounded-[7px] px-2 py-[6px] text-left text-[13px] text-ink-3 cursor-pointer transition-colors duration-120 hover:bg-hover"
      @click="go(parent)"
    >
      <UpOutlined />
      <span class="font-mono">..</span>
    </button>
    <button
      v-else-if="switchable && !atVolumes"
      class="flex items-center gap-2 w-full border-0 bg-transparent rounded-[7px] px-2 py-[6px] text-left text-[13px] text-ink-3 cursor-pointer transition-colors duration-120 hover:bg-hover"
      @click="atVolumes = true"
    >
      <HddOutlined />
      <span>{{ COMPUTER_LABEL }}</span>
    </button>
    <Spin v-if="loading" size="small" class="absolute inset-0 grid place-items-center" />
    <template v-else-if="atVolumes">
      <button
        v-for="v in volumes"
        :key="v.path"
        class="group flex items-center gap-2 w-full border-0 bg-transparent rounded-[7px] px-2 py-[6px] text-left text-[13px] text-ink cursor-pointer transition-colors duration-120 hover:bg-hover"
        @click="go(v.path)"
      >
        <HddOutlined class="text-ink-3 text-[13px]" />
        <span class="flex-1 truncate font-mono">{{ v.label }}</span>
        <RightOutlined class="text-[9px] text-ink-3 opacity-0 transition-opacity duration-120 group-hover:opacity-100" />
      </button>
    </template>
    <template v-else>
      <button
        v-for="d in visibleDirs"
        :key="d"
        class="group flex items-center gap-2 w-full border-0 bg-transparent rounded-[7px] px-2 py-[6px] text-left text-[13px] text-ink cursor-pointer transition-colors duration-120 hover:bg-hover"
        @click="go(joinPath(current?.path ?? '', d))"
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
