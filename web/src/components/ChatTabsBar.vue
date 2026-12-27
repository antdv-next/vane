<script setup lang="ts">
import { MoreOutlined } from "@antdv-next/icons";
import { Icon } from "@iconify/vue";
import { Dropdown, Tooltip } from "antdv-next";
import { computed, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import {
  activateChatTab,
  activeChatMenu,
  cancelTabRename,
  chatTabs,
  closeChatTab,
  closeChatTabsToRight,
  closeOtherChatTabs,
  commitTabRename,
  moveChatTab,
  startTabRename,
  tabRename,
  type ChatHeaderMenu,
} from "../chatTabs";
import {
  globalPendingCount,
  globalRunningCount,
  hasTrafficLights,
  isMac,
  newConversation,
  store,
  toggleOverviewPanel,
} from "../store";
import type { Meta } from "../types";
import WindowControls from "./WindowControls.vue";

const stripEl = ref<HTMLElement | null>(null);
const draggingId = ref<string | null>(null);
const dragOverId = ref<string | null>(null);

interface OpenTabView {
  id: string;
  title: string;
  active: boolean;
  running: boolean;
  pending: number;
  botId?: string;
  status: string;
}

const tabs = computed<OpenTabView[]>(() => {
  const views: OpenTabView[] = [];
  for (const id of chatTabs.ids) {
    const m: Meta | undefined = store.metas[id];
    if (!m || m.ephemeral) continue;
    views.push({
      id,
      title: m.title || "新对话",
      active: store.activeId === id,
      running: store.lives[id]?.status === "running",
      pending: m.pending ?? 0,
      botId: m.botId,
      status: store.lives[id]?.status || m.status || "idle",
    });
  }
  return views;
});

function tooltipFor(tab: OpenTabView): string {
  const dir = store.metas[tab.id]?.cwd || "";
  const state = tab.running ? " · 运行中" : tab.pending > 0 ? " · 有待确认请求" : "";
  return `${tab.title}${state}${dir ? `\n${dir}` : ""}\n中键关闭 · 右键更多操作`;
}

const tabCtx = ref<{ open: boolean; x: number; y: number; tabId: string }>({
  open: false,
  x: 0,
  y: 0,
  tabId: "",
});

const ctxTabIndex = computed(() => chatTabs.ids.indexOf(tabCtx.value.tabId));

function onTabContextMenu(id: string, e: MouseEvent) {
  if (e.shiftKey) return;
  e.preventDefault();
  e.stopPropagation();
  const menuW = 184;
  const menuH = 224;
  tabCtx.value = {
    open: true,
    x: Math.max(8, Math.min(e.clientX, window.innerWidth - menuW - 8)),
    y: Math.max(8, Math.min(e.clientY, window.innerHeight - menuH - 8)),
    tabId: id,
  };
}

function closeTabCtx() {
  tabCtx.value.open = false;
}

function runTabCtxAction(action: "rename" | "close" | "others" | "right" | "new") {
  const id = tabCtx.value.tabId;
  closeTabCtx();
  if (action === "rename") startTabRename(id, store.metas[id]?.title || "新对话");
  else if (action === "close") closeChatTab(id);
  else if (action === "others") closeOtherChatTabs(id);
  else if (action === "right") closeChatTabsToRight(id);
  else if (action === "new") newConversation();
}

function onRenameKeydown(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return;
  if (e.key === "Enter") {
    e.preventDefault();
    void commitTabRename();
  } else if (e.key === "Escape") {
    e.preventDefault();
    cancelTabRename();
  }
}

function onWindowPointerDown(e: PointerEvent) {
  if (!(e.target as HTMLElement | null)?.closest(".xc-tab-ctx-menu")) closeTabCtx();
}

function onWindowKeyDown(e: KeyboardEvent) {
  if (e.key === "Escape") closeTabCtx();
}

onMounted(() => {
  window.addEventListener("pointerdown", onWindowPointerDown);
  window.addEventListener("blur", closeTabCtx);
  window.addEventListener("keydown", onWindowKeyDown);
});

onBeforeUnmount(() => {
  window.removeEventListener("pointerdown", onWindowPointerDown);
  window.removeEventListener("blur", closeTabCtx);
  window.removeEventListener("keydown", onWindowKeyDown);
});

const OVERVIEW_MENU_KEY = "__overview";

const moreMenu = computed(() => {
  const base = activeChatMenu.value;
  if (!base) return null;
  const running = globalRunningCount.value;
  const pending = globalPendingCount.value;
  const badge = running > 0 || pending > 0
    ? h("span", { class: "inline-flex items-center gap-2 text-[11px] font-mono text-ink-2" }, [
        running > 0
          ? h("span", { class: "inline-flex items-center gap-1" }, [
              h("span", { class: "w-1.5 h-1.5 rounded-full bg-ok" }),
              h("span", String(running)),
            ])
          : null,
        pending > 0
          ? h("span", { class: "inline-flex items-center gap-1 text-warn" }, [
              h("span", { class: "w-1.5 h-1.5 rounded-full bg-warn" }),
              h("span", String(pending)),
            ])
          : null,
      ])
    : h("span", { class: "text-[11px]", style: { color: "var(--text-3)" } }, "无运行任务");
  const overviewLabel = h("div", { class: "flex items-center justify-between gap-6" }, [
    h("span", "运行总览"),
    badge,
  ]);
  return {
    ...base,
    items: [
      { key: OVERVIEW_MENU_KEY, label: overviewLabel },
      { type: "divider" as const },
      ...(base.items ?? []),
    ],
    onClick: (info: Parameters<NonNullable<ChatHeaderMenu["onClick"]>>[0]) => {
      if (String(info.key) === OVERVIEW_MENU_KEY) toggleOverviewPanel();
      else base.onClick?.(info);
    },
  };
});

function onWheel(e: WheelEvent) {
  const strip = stripEl.value;
  if (!strip || strip.scrollWidth <= strip.clientWidth) return;
  if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
    e.preventDefault();
    strip.scrollLeft += e.deltaY;
  }
}

function onTabKeydown(e: KeyboardEvent, index: number) {
  const strip = stripEl.value;
  if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
    e.preventDefault();
    const next = e.key === "ArrowRight"
      ? Math.min(tabs.value.length - 1, index + 1)
      : Math.max(0, index - 1);
    const id = tabs.value[next]?.id;
    if (!id || !strip) return;
    activateChatTab(id);
    void nextTick(() => strip.querySelector<HTMLElement>(`[data-tab-id="${CSS.escape(id)}"]`)?.focus());
  } else if (e.key === "Delete") {
    e.preventDefault();
    closeChatTab(tabs.value[index].id);
  } else if (e.key === "Enter" || e.key === " ") {
    e.preventDefault();
    activateChatTab(tabs.value[index].id);
  }
}

function onDrop(targetId: string) {
  if (draggingId.value) moveChatTab(draggingId.value, targetId);
  draggingId.value = null;
  dragOverId.value = null;
}

watch(
  () => tabRename.id,
  async (id) => {
    if (!id) return;
    await nextTick();
    stripEl.value?.querySelector<HTMLInputElement>(".xc-tab-rename-input")?.select();
  },
);

watch(
  () => store.activeId,
  async (id) => {
    await nextTick();
    const strip = stripEl.value;
    if (!id || !strip) return;
    const el = strip.querySelector<HTMLElement>(`[data-tab-id="${CSS.escape(id)}"]`);
    if (!el) return;
    const left = el.offsetLeft;
    const right = left + el.offsetWidth;
    if (left < strip.scrollLeft) strip.scrollTo({ left: Math.max(0, left - 12), behavior: "smooth" });
    else if (right > strip.scrollLeft + strip.clientWidth) {
      strip.scrollTo({ left: right - strip.clientWidth + 12, behavior: "smooth" });
    }
  },
  { immediate: true },
);
</script>

<template>
  <header
    class="h-titlebar flex-none flex items-center gap-1.5 pl-2 pr-2 border-0 border-b border-solid border-line bg-sidebar glass select-none relative z-11 drag"
    :class="{ 'pl-[74px]': hasTrafficLights && store.sidebarCollapsed }"
    aria-label="已打开的会话"
  >
    <Tooltip
      :title="`${store.sidebarCollapsed ? '展开侧栏' : '收起侧栏'} (${isMac ? '⌘' : 'Ctrl'} B)`"
      :mouse-enter-delay="0.4"
    >
      <button
        type="button"
        class="icon-btn text-[14px] w-7 h-7 flex-none no-drag"
        :aria-label="store.sidebarCollapsed ? '展开侧栏' : '收起侧栏'"
        @click="store.sidebarCollapsed = !store.sidebarCollapsed"
      >
        <Icon
          :icon="store.sidebarCollapsed ? 'lucide:panel-left-open' : 'lucide:panel-left-close'"
          :width="15"
          :height="15"
        />
      </button>
    </Tooltip>

    <div
      ref="stripEl"
      class="xc-chat-tabstrip flex-1 min-w-0 h-full flex items-center gap-1 overflow-x-auto overflow-y-hidden relative"
      role="tablist"
      aria-label="会话标签页"
      @wheel="onWheel"
    >
      <div v-for="(tab, idx) in tabs" :key="tab.id" class="contents">
        <div
          role="tab"
          :data-tab-id="tab.id"
          :tabindex="tab.active ? 0 : -1"
          :aria-selected="tab.active"
          draggable="true"
          class="xc-chat-tab group/ctab no-drag flex-none w-[184px] h-[32px] pl-2.5 pr-1.5 rounded-[9px] border border-solid inline-flex items-center gap-1.5 text-[12px] cursor-pointer transition-colors duration-130 outline-none"
          :class="[
            tab.active
              ? 'is-active bg-surface border-line text-ink font-medium shadow-card'
              : 'bg-transparent border-transparent text-ink-3 hover:bg-hover hover:text-ink-2',
            draggingId === tab.id ? 'opacity-45' : '',
            dragOverId === tab.id && draggingId && draggingId !== tab.id ? 'border-l-2 border-l-[var(--ink)]' : '',
          ]"
          :title="tooltipFor(tab)"
          @click="activateChatTab(tab.id)"
          @keydown="onTabKeydown($event, idx)"
          @auxclick.middle.prevent.stop="closeChatTab(tab.id)"
          @contextmenu="onTabContextMenu(tab.id, $event)"
          @dragstart="draggingId = tab.id"
          @dragend="draggingId = null; dragOverId = null"
          @dragover.prevent="dragOverId = tab.id"
          @dragleave="dragOverId === tab.id && (dragOverId = null)"
          @drop.prevent="onDrop(tab.id)"
        >
          <span
            v-if="tab.pending > 0"
            class="w-[6px] h-[6px] rounded-full bg-warn flex-none"
            title="有待确认的权限请求"
          />
          <span
            v-else-if="tab.running"
            class="w-[6px] h-[6px] rounded-full bg-ok animate-pulse flex-none"
            title="运行中"
          />
          <Icon
            v-else
            :icon="tab.botId ? 'lucide:bot' : 'lucide:message-square'"
            :width="13"
            :height="13"
            class="flex-none opacity-75"
          />

          <input
            v-if="tabRename.id === tab.id"
            :value="tabRename.draft"
            type="text"
            maxlength="120"
            class="xc-tab-rename-input min-w-0 flex-1 h-[22px] px-1 rounded-[4px] border border-solid border-line-strong bg-surface text-[12px] text-ink leading-4 outline-none"
            :aria-label="`重命名标签 ${tab.title}`"
            @input="tabRename.draft = ($event.target as HTMLInputElement).value"
            @click.stop
            @mousedown.stop
            @dblclick.stop
            @blur="commitTabRename"
            @keydown="onRenameKeydown"
          />
          <span
            v-else
            class="min-w-0 flex-1 truncate leading-[18px]"
            title="双击重命名"
            @dblclick.stop="startTabRename(tab.id, tab.title)"
          >{{ tab.title }}</span>

          <button
            type="button"
            tabindex="-1"
            class="ml-0.5 flex-none w-[18px] h-[18px] inline-grid place-items-center border-0 p-0 rounded-[5px] bg-transparent text-current cursor-pointer transition-opacity duration-120 hover:bg-active"
            :class="tab.active ? 'opacity-100' : 'opacity-0 group-hover/ctab:opacity-100 focus-visible:opacity-100'"
            :aria-label="`关闭标签 ${tab.title}`"
            title="关闭标签（不会删除会话）"
            @click.stop="closeChatTab(tab.id)"
          >
            <Icon icon="lucide:x" :width="12" :height="12" />
          </button>
        </div>
      </div>

      <span v-if="!tabs.length" class="px-2 text-[12px] text-ink-3">从左侧选择会话，或点击左上角「新对话」开始</span>
    </div>

    <div class="flex-none flex items-center gap-0.5 pl-1.5 border-0 border-l border-solid border-line no-drag">
      <Dropdown :menu="moreMenu" :trigger="['click']" placement="bottomRight" v-if="moreMenu">
        <button
          type="button"
          class="icon-btn text-[14px] w-7 h-7"
          aria-label="更多会话操作"
          title="更多会话操作"
        >
          <MoreOutlined />
        </button>
      </Dropdown>
      <Tooltip :title="`工作区面板 (${isMac ? '⌘' : 'Ctrl'} J)`" :mouse-enter-delay="0.4">
        <button
          type="button"
          class="icon-btn text-[14px] w-7 h-7"
          :class="{ 'text-ink': store.workspaceOpen }"
          aria-label="切换工作区面板"
          @click="store.workspaceOpen = !store.workspaceOpen"
        >
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.85"
            stroke-linecap="round"
            stroke-linejoin="round"
            class="w-[15px] h-[15px] block"
          >
            <rect width="18" height="18" x="3" y="3" rx="2" />
            <path d="M15 3v18" />
          </svg>
        </button>
      </Tooltip>
      <WindowControls />
    </div>
    <Teleport to="body">
      <div
        v-if="tabCtx.open"
        class="xc-tab-ctx-menu fixed z-[2000] min-w-[176px] p-[5px] rounded-[11px] bg-surface-strong glass border border-solid border-line-strong shadow-pop flex flex-col gap-[2px]"
        :style="{ left: `${tabCtx.x}px`, top: `${tabCtx.y}px` }"
        @pointerdown.stop
      >
        <button type="button" class="xc-tab-ctx-item" @click="runTabCtxAction('rename')">重命名</button>
        <div class="my-1 border-0 border-t border-solid border-line" />
        <button type="button" class="xc-tab-ctx-item" @click="runTabCtxAction('close')">关闭标签</button>
        <button
          type="button"
          class="xc-tab-ctx-item"
          :class="{ 'opacity-45 pointer-events-none': chatTabs.ids.length <= 1 }"
          :disabled="chatTabs.ids.length <= 1"
          @click="runTabCtxAction('others')"
        >关闭其他标签</button>
        <button
          type="button"
          class="xc-tab-ctx-item"
          :class="{ 'opacity-45 pointer-events-none': ctxTabIndex < 0 || ctxTabIndex >= chatTabs.ids.length - 1 }"
          :disabled="ctxTabIndex < 0 || ctxTabIndex >= chatTabs.ids.length - 1"
          @click="runTabCtxAction('right')"
        >关闭右侧标签</button>
        <div class="my-1 border-0 border-t border-solid border-line" />
        <button type="button" class="xc-tab-ctx-item" @click="runTabCtxAction('new')">新建对话</button>
      </div>
    </Teleport>
  </header>
</template>

<style>
.xc-chat-tabstrip {
  scrollbar-width: none;
}
.xc-chat-tabstrip::-webkit-scrollbar {
  display: none;
}
.xc-tab-ctx-item {
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--text);
  font-size: 12.5px;
  text-align: left;
  padding: 6px 10px;
  border-radius: 7px;
  cursor: pointer;
  transition: background-color 120ms ease;
}
.xc-tab-ctx-item:hover:not(:disabled) {
  background: var(--hover);
}
</style>
