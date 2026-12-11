<script setup lang="ts">
import { MenuUnfoldOutlined } from "@antdv-next/icons";
import { Icon } from "@iconify/vue";
import { Tooltip, message } from "antdv-next";
import { computed, watch } from "vue";
import { effortTierOf, resolveModelLabel, resolveThoughtLabel } from "../modelOptions";
import { hasTrafficLights, isMac, openBotChat, openBots, probeModels, store } from "../store";
import type { Bot } from "../types";
import BotAvatar from "./BotAvatar.vue";
import ProviderIcon from "./ProviderIcon.vue";
import WindowControls from "./WindowControls.vue";

const bots = computed(() => store.settings?.bots ?? []);

const HERO_MASCOTS = [
  { key: "capsule", avatar: "aora:c=dot&f=capsule", name: "胶囊眼" },
  { key: "cute", avatar: "aora:c=dot&f=cute", name: "可爱豆眼" },
  { key: "bigmouth", avatar: "aora:c=dot&f=bigmouth", name: "大嘴" },
] as const;

watch(
  () => bots.value.map((b) => b.agentId).join(","),
  () => {
    const seen = new Set<string>();
    for (const b of bots.value) {
      if (!b.agentId || seen.has(b.agentId)) continue;
      seen.add(b.agentId);
      if (!store.cachedModels[b.agentId] && !store.probingModels[b.agentId]) {
        void probeModels(b.agentId, "");
      }
    }
  },
  { immediate: true },
);

function agentNameOf(agentId: string): string {
  return store.agents.find((a) => a.id === agentId)?.name || agentId;
}

function modelLabelOf(b: Bot): string {
  const raw = b.modelValue || "";
  if (!raw) return "";
  return resolveModelLabel(store.cachedModels[b.agentId], raw);
}

function thoughtInfoOf(b: Bot): { label: string; tier: string } | null {
  const raw = b.thoughtValue || "";
  if (!raw) return null;
  return {
    label: resolveThoughtLabel(store.cachedThoughts[b.agentId], raw),
    tier: effortTierOf(raw),
  };
}

async function chatWith(botId: string) {
  try {
    await openBotChat(botId);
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
      <div class="no-drag">
        <WindowControls />
      </div>
    </header>

    <div class="flex-1 min-h-0 flex px-4 sm:px-6 pb-12">
      <div class="m-auto max-h-full min-h-0 max-w-[520px] w-full flex flex-col items-center gap-7 animate-xc-bubble-in">
        <!-- Centered Hero with Fixed Dot Mascot Deck -->
        <div class="flex-none flex flex-col items-center text-center gap-3">
          <div
            class="xc-space-avatar-deck is-stacked cursor-pointer"
            :style="{ '--fan-count': HERO_MASCOTS.length }"
            @click="openBots(bots.length > 0 ? 'list' : 'create')"
          >
            <div
              v-for="(m, mi) in HERO_MASCOTS"
              :key="m.key"
              class="xc-space-avatar-card w-[60px] h-[60px] rounded-[16px] border border-solid border-line-strong bg-modal grid place-items-center shadow-card select-none"
              :style="{ '--fan-index': mi }"
            >
              <BotAvatar
                :avatar="m.avatar"
                :name="m.name"
                :size="48"
                state="idle"
                animated
                interactive
                :halo="false"
              />
            </div>
          </div>

          <div class="flex flex-col items-center gap-1">
            <h1 class="m-0 text-[18px] font-semibold tracking-[-0.02em] text-ink">AI Bots</h1>
            <p class="m-0 text-[12.5px] text-ink-3">
              独立人设与长期记忆，点击即可发起一对一对话
            </p>
          </div>

          <div class="flex items-center gap-2 mt-1">
            <button
              type="button"
              class="inline-flex items-center gap-1.5 h-[30px] px-3.5 rounded-full border-0 bg-ink-solid text-ink-inv text-[12px] fw-560 cursor-pointer transition-opacity hover:opacity-90"
              @click="openBots('create')"
            >
              <Icon icon="lucide:plus" :width="13" :height="13" />
              <span>新建 Bot</span>
            </button>
            <button
              v-if="bots.length > 0"
              type="button"
              class="inline-flex items-center gap-1.5 h-[30px] px-3 rounded-full border border-solid border-line-strong bg-transparent text-ink-2 text-[12px] fw-520 cursor-pointer transition-colors hover:bg-hover hover:text-ink"
              @click="openBots('list')"
            >
              <Icon icon="lucide:sliders-horizontal" :width="12" :height="12" />
              <span>管理</span>
            </button>
          </div>
        </div>

        <!-- Clean Flat Bot Directory -->
        <div v-if="bots.length > 0" class="w-full flex flex-col min-h-0">
          <div class="flex-none flex items-center justify-between px-2.5 pb-2 text-[11px] fw-560 text-ink-3">
            <span>全部 Bots</span>
            <span class="font-mono opacity-75">{{ bots.length }}</span>
          </div>

          <div class="border-0 border-t border-solid border-line/70 flex flex-col py-1 flex-auto min-h-0 overflow-y-auto">
            <div
              v-for="b in bots"
              :key="b.id"
              role="button"
              tabindex="0"
              class="group flex items-center gap-3 px-2.5 py-2.5 rounded-[10px] cursor-pointer transition-colors duration-130 hover:bg-hover/70"
              @click="chatWith(b.id)"
              @keydown.enter.prevent="chatWith(b.id)"
            >
              <div class="w-[38px] h-[38px] rounded-[11px] bg-modal border border-solid border-line grid place-items-center flex-none">
                <BotAvatar :avatar="b.avatar" :name="b.name" :size="32" state="happy" interactive :halo="false" />
              </div>

              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2 min-w-0">
                  <span class="text-[13.5px] fw-600 text-ink truncate">{{ b.name }}</span>
                </div>

                <div class="flex items-center gap-1.5 mt-0.5 text-[11.5px] text-ink-3 min-w-0">
                  <ProviderIcon :id="b.agentId" :name="agentNameOf(b.agentId)" :size="12" class="flex-none opacity-85" />
                  <span class="text-ink-2 flex-none">{{ agentNameOf(b.agentId) }}</span>
                  <template v-if="modelLabelOf(b)">
                    <span class="opacity-45 flex-none">·</span>
                    <span class="font-mono text-[11px] text-ink-3 flex-none">{{ modelLabelOf(b) }}</span>
                  </template>
                  <template v-if="thoughtInfoOf(b)">
                    <span class="opacity-45 flex-none">·</span>
                    <span class="inline-flex items-center gap-1 flex-none text-[11px] text-ink-3">
                      <span class="effort-dot !w-[5.5px] !h-[5.5px]" :class="`tier-${thoughtInfoOf(b)!.tier}`" />
                      <span>{{ thoughtInfoOf(b)!.label }}</span>
                    </span>
                  </template>
                  <template v-if="b.description">
                    <span class="opacity-45 flex-none">·</span>
                    <span class="truncate">{{ b.description }}</span>
                  </template>
                </div>
              </div>

              <div class="flex items-center gap-1 flex-none">
                <Tooltip title="编辑配置" :mouse-enter-delay="0.3">
                  <button
                    type="button"
                    class="w-7 h-7 rounded-[7px] border-0 p-0 bg-transparent text-ink-3 inline-grid place-items-center cursor-pointer opacity-0 group-hover:opacity-100 transition-opacity hover:bg-active hover:text-ink"
                    @click.stop="openBots('list', b.id)"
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
