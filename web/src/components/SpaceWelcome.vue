<script setup lang="ts">
import { MenuUnfoldOutlined } from "@antdv-next/icons";
import { Icon } from "@iconify/vue";
import { Tooltip, message } from "antdv-next";
import { computed } from "vue";
import { formatBloubAvatar, signatureColor } from "../botAvatar";
import { botById, hasTrafficLights, isMac, openBots, openSpaceDialog, selectSpace, sortedSpaces, store } from "../store";
import type { Space } from "../types";
import SpaceAvatarStack, { type SpaceStackAvatar } from "./SpaceAvatarStack.vue";
import WindowControls from "./WindowControls.vue";

const spaces = computed(() => sortedSpaces.value.filter((s) => !s.archived));
const hasBots = computed(() => (store.settings?.bots?.length ?? 0) > 0);

function hasDedicatedLeader(sp: Space): boolean {
  return sp.leaderMode === "agent" || (!sp.leaderMode && Boolean(sp.leaderAgentId));
}

function spaceMembersOf(sp: Space): SpaceStackAvatar[] {
  const list: SpaceStackAvatar[] = [];
  if (hasDedicatedLeader(sp)) {
    list.push({
      avatar: sp.leaderAvatar,
      name: sp.leaderName || "超管",
    });
  }
  for (const bid of sp.memberBotIds ?? []) {
    const b = botById(bid);
    list.push({
      avatar: b?.avatar,
      name: b?.name || bid,
    });
  }
  return list;
}

const DEFAULT_HERO_MASCOTS: SpaceStackAvatar[] = (
  [
    { shape: "cloud", material: "plush", expression: "smile" },
    { shape: "octopus", material: "plush", expression: "curious" },
    { shape: "ghost", material: "sticker", expression: "natural" },
    { shape: "flower", material: "flat", expression: "smile" },
  ] as const
).map((item) => ({
  avatar: formatBloubAvatar({ ...item, color: signatureColor(item.shape) }),
  name: item.shape,
}));

const heroAvatars = computed<SpaceStackAvatar[]>(() => {
  const out: SpaceStackAvatar[] = [];
  const seenAvatars = new Set<string>();
  for (const b of store.settings?.bots ?? []) {
    const key = b.avatar || b.name;
    if (seenAvatars.has(key)) continue;
    seenAvatars.add(key);
    out.push({ avatar: b.avatar, name: b.name });
    if (out.length >= 4) return out;
  }
  for (const fallback of DEFAULT_HERO_MASCOTS) {
    if (out.length >= 4) break;
    if (fallback.avatar && seenAvatars.has(fallback.avatar)) continue;
    out.push(fallback);
  }
  return out;
});

const DEFAULT_SPACE_SESSION_NAME_RE = /^会话 \d+$/;

function activeSessionCountOf(sp: Space): number {
  return (sp.sessions ?? []).filter(
    (s) => !s.archived && (Boolean(s.preview) || !DEFAULT_SPACE_SESSION_NAME_RE.test(s.name)),
  ).length;
}

async function enterSpace(spaceId: string) {
  try {
    await selectSpace(spaceId);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}
</script>

<template>
  <div class="flex-1 min-w-0 flex flex-col h-full min-h-0">
    <header class="flex-none h-titlebar flex items-center justify-between px-3 bg-transparent drag">
      <div class="flex items-center gap-2 no-drag" :class="{ 'pl-[66px]': hasTrafficLights && store.sidebarCollapsed }">
        <Tooltip v-if="store.sidebarCollapsed" :title="`展开侧栏 (${isMac ? '⌘' : 'Ctrl'} B)`" :mouse-enter-delay="0.4">
          <button class="icon-btn text-[14px]" @click="store.sidebarCollapsed = false">
            <MenuUnfoldOutlined />
          </button>
        </Tooltip>
      </div>
      <div class="flex items-center gap-[2px] no-drag">
        <Tooltip :title="`工作区面板 (${isMac ? '⌘' : 'Ctrl'} J)`" :mouse-enter-delay="0.4">
          <button
            class="icon-btn text-[14px]"
            :class="{ 'text-ink': store.workspaceOpen }"
            aria-label="切换工作区面板"
            @click="store.workspaceOpen = !store.workspaceOpen"
          >
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" class="w-[15px] h-[15px] block">
              <rect width="18" height="18" x="3" y="3" rx="2" />
              <path d="M15 3v18" />
            </svg>
          </button>
        </Tooltip>
        <WindowControls />
      </div>
    </header>

    <div class="flex-1 min-h-0 flex px-4 sm:px-6 pb-12">
      <div class="m-auto max-h-full min-h-0 max-w-[520px] w-full flex flex-col items-center gap-7 animate-xc-bubble-in">
        <!-- Centered Hero with 2x2 Mosaic Tile -->
        <div class="flex-none flex flex-col items-center text-center gap-3">
          <SpaceAvatarStack
            :avatars="heroAvatars"
            :size="68"
            state="happy"
            animated
            interactive
            class="cursor-pointer shadow-card transition-all duration-160 ease-xc hover:scale-[1.04] hover:border-line-strong"
            @click="openSpaceDialog(null)"
          />

          <div class="flex flex-col items-center gap-1">
            <h1 class="m-0 text-[18px] font-semibold tracking-[-0.02em] text-ink">协作空间</h1>
            <p class="m-0 text-[12.5px] text-ink-3">
              多 Bot 协同编排，由超管统筹拆解或 @ 成员定向执行
            </p>
          </div>

          <div class="flex items-center gap-2 mt-1">
            <button
              type="button"
              class="inline-flex items-center gap-1.5 h-[30px] px-3.5 rounded-full border-0 bg-ink-solid text-ink-inv text-[12px] fw-560 cursor-pointer transition-opacity hover:opacity-90"
              @click="openSpaceDialog(null)"
            >
              <Icon icon="lucide:plus" :width="13" :height="13" />
              <span>新建空间</span>
            </button>
            <button
              v-if="!hasBots"
              type="button"
              class="inline-flex items-center gap-1.5 h-[30px] px-3 rounded-full border border-solid border-line-strong bg-transparent text-ink-2 text-[12px] fw-520 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              @click="openBots()"
            >
              <Icon icon="lucide:bot" :width="12.5" :height="12.5" />
              <span>先建 Bot</span>
            </button>
          </div>
        </div>

        <!-- Clean Flat Space Directory -->
        <div v-if="spaces.length > 0" class="w-full flex flex-col min-h-0">
          <div class="flex-none flex items-center justify-between px-2.5 pb-2 text-[11px] fw-560 text-ink-3">
            <span>全部空间</span>
            <span class="font-mono opacity-75">{{ spaces.length }}</span>
          </div>

          <div class="border-0 border-t border-solid border-line/70 flex flex-col py-1 flex-auto min-h-0 overflow-y-auto">
            <div
              v-for="sp in spaces"
              :key="sp.id"
              role="button"
              tabindex="0"
              class="group flex items-center gap-3 px-2.5 py-2.5 rounded-[10px] cursor-pointer transition-colors duration-130 hover:bg-hover/70"
              @click="enterSpace(sp.id)"
              @keydown.enter.prevent="enterSpace(sp.id)"
            >
              <SpaceAvatarStack :avatars="spaceMembersOf(sp)" :size="38" />

              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2 min-w-0">
                  <span class="text-[13.5px] fw-600 text-ink truncate">{{ sp.name }}</span>
                  <span
                    v-if="(sp.pending ?? 0) > 0"
                    class="w-[6px] h-[6px] rounded-full bg-warn animate-xc-pulse flex-none"
                    title="有成员等待确认"
                  />
                  <span
                    v-else-if="sp.status === 'running'"
                    class="w-[6px] h-[6px] rounded-full bg-ok animate-xc-pulse flex-none"
                    title="协作进行中"
                  />
                </div>

                <div class="flex items-center gap-1.5 mt-0.5 text-[11.5px] text-ink-3 min-w-0">
                  <span class="text-ink-2 flex-none">{{ spaceMembersOf(sp).length }} 位成员</span>
                  <template v-if="activeSessionCountOf(sp) > 0">
                    <span class="opacity-45 flex-none">·</span>
                    <span class="flex-none">{{ activeSessionCountOf(sp) }} 个话题</span>
                  </template>
                  <template v-if="sp.description || sp.preview">
                    <span class="opacity-45 flex-none">·</span>
                    <span class="truncate">{{ sp.description || sp.preview }}</span>
                  </template>
                </div>
              </div>

              <div class="flex items-center gap-1 flex-none">
                <Tooltip title="空间设置" :mouse-enter-delay="0.3">
                  <button
                    type="button"
                    class="w-7 h-7 rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer opacity-0 group-hover:opacity-100 transition-opacity hover:bg-active hover:text-ink"
                    @click.stop="openSpaceDialog(sp.id)"
                  >
                    <Icon icon="lucide:sliders-horizontal" :width="13" :height="13" />
                  </button>
                </Tooltip>
                <Icon
                  icon="lucide:chevron-right"
                  :width="14"
                  :height="14"
                  class="text-ink-3/50 transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-ink-2"
                />
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
