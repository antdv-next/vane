<script setup lang="ts">
import { Sender } from "@antdv-next/x";
import type { SenderRef } from "@antdv-next/x";
import { Icon } from "@iconify/vue";
import { Tooltip } from "antdv-next";
import { computed, nextTick, ref, watch } from "vue";
import { api } from "../api";
import {
  sendKeyNewlineLabel,
  sendKeyShortcutLabel,
  senderSubmitTypeFor,
  shouldCustomSubmitOnKeydown,
} from "../sendKey";
import { btwAvailable, closeBtwThread, isMac, sendBtw, store } from "../store";
import type { Block } from "../types";
import TurnView from "./TurnView.vue";

/** In-memory-only side chat (btw / 旁聊) attached to the active chat. */
const parentId = computed(() => (store.navMode === "chat" ? store.activeId : null));
const threadId = computed(() => (parentId.value ? store.btwThreads[parentId.value] ?? null : null));
const meta = computed(() => (threadId.value ? store.metas[threadId.value] ?? null : null));
const transcript = computed(() => (threadId.value ? store.transcripts[threadId.value] ?? null : null));
const turns = computed(() => transcript.value?.turns ?? []);
const live = computed(() => (threadId.value ? store.lives[threadId.value] : undefined));
const running = computed(() => live.value?.status === "running");
const submitting = ref(false);
const busy = computed(() => running.value || live.value?.status === "connecting" || submitting.value);
const error = ref("");
const scrollEl = ref<HTMLElement | null>(null);
const senderRef = ref<SenderRef | null>(null);
const senderAutoSize = { minRows: 2, maxRows: 6 };
const composing = ref(false);
let lastCompositionEndAt = 0;
const senderSubmitType = computed(() => senderSubmitTypeFor(store.settings?.sendKey));
const sendKeyHint = computed(() => sendKeyShortcutLabel(store.settings?.sendKey, isMac.value));
const newlineKeyHint = computed(() => sendKeyNewlineLabel(store.settings?.sendKey));

function onCompositionStart() {
  composing.value = true;
}

function onCompositionEnd() {
  composing.value = false;
  lastCompositionEndAt = performance.now();
}

function isImeComposing(e: KeyboardEvent) {
  return (
    composing.value ||
    e.isComposing ||
    e.keyCode === 229 ||
    performance.now() - lastCompositionEndAt < 100
  );
}
const activeLive = computed(() => (parentId.value ? store.lives[parentId.value] : undefined));
const parentMeta = computed(() => (parentId.value ? store.metas[parentId.value] ?? null : null));
/** Btw requires the active agent to advertise ACP session/fork and the parent conversation to have a persisted session. */
const supported = computed(() => btwAvailable.value);
const needsFirstMessage = computed(() =>
  Boolean(parentId.value && activeLive.value?.capabilities?.fork === true && !parentMeta.value?.acpSessionId),
);
const checking = computed(() => {
  if (!parentId.value || supported.value || needsFirstMessage.value) return false;
  const status = activeLive.value?.status;
  return !status || status === "idle" || status === "connecting";
});

const draft = computed({
  get: () => (parentId.value ? store.btwDrafts[parentId.value] ?? "" : ""),
  set: (value: string) => {
    if (parentId.value) store.btwDrafts[parentId.value] = value;
  },
});

const canSend = computed(() => supported.value && Boolean(parentId.value) && draft.value.trim().length > 0 && !busy.value);

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function onSenderChange(val: string) {
  draft.value = val;
}

async function onSend(msgFromSender?: string) {
  const pid = parentId.value;
  if (!pid || !supported.value || busy.value) return;
  const rawText =
    typeof msgFromSender === "string"
      ? msgFromSender
      : (senderRef.value?.getValue?.().value ?? draft.value);
  const text = rawText.trim();
  if (!text) return;
  const blocks: Block[] = [{ type: "text", text }];
  error.value = "";
  submitting.value = true;
  draft.value = "";
  senderRef.value?.clear?.();
  try {
    await sendBtw(pid, blocks);
  } catch (e) {
    error.value = errorText(e);
    if (!draft.value) draft.value = text;
  } finally {
    submitting.value = false;
    void nextTick(() => senderRef.value?.focus({ cursor: "end" }));
  }
}

function onKeydown(e: KeyboardEvent): void | false {
  if (isImeComposing(e)) {
    if (e.key === "Enter") return false;
    return;
  }
  if (shouldCustomSubmitOnKeydown(store.settings?.sendKey, e, isMac.value)) {
    e.preventDefault();
    if (!e.repeat) void onSend();
    return false;
  }
  return;
}

async function onRetryTurn(blocks: Block[]) {
  const pid = parentId.value;
  if (!pid || !supported.value || busy.value) return;
  error.value = "";
  try {
    await sendBtw(pid, blocks);
  } catch (e) {
    error.value = errorText(e);
  }
}

async function onStop() {
  if (!threadId.value) return;
  try {
    await api.cancel(threadId.value);
  } catch (e) {
    error.value = errorText(e);
  }
}

async function onReset() {
  const pid = parentId.value;
  if (!pid) return;
  error.value = "";
  try {
    await closeBtwThread(pid);
  } catch (e) {
    error.value = errorText(e);
  }
}

async function onRetryConnect() {
  if (!threadId.value) return;
  error.value = "";
  try {
    await api.connect(threadId.value);
  } catch (e) {
    error.value = errorText(e);
  }
}

watch(
  () => transcript.value?.version ?? 0,
  async () => {
    await nextTick();
    const el = scrollEl.value;
    if (el) el.scrollTop = el.scrollHeight;
  },
);

watch(parentId, async () => {
  error.value = "";
  await nextTick();
  senderRef.value?.focus({ cursor: "end" });
});
</script>

<template>
  <div class="flex flex-1 min-h-0 min-w-0 flex-col">
    <div class="flex-none flex items-center gap-2 px-3 py-2 border-0 border-b border-solid border-line">
      <span class="inline-grid place-items-center w-6 h-6 rounded-[7px] bg-accent-soft text-accent-text flex-none">
        <Icon icon="lucide:message-circle-more" :width="14" :height="14" />
      </span>
      <div class="min-w-0 flex-1">
        <div class="flex items-center gap-1.5 text-[12.5px] fw-560 text-ink leading-4">
          <span>旁聊</span>
          <span class="inline-flex items-center h-[16px] px-1.5 rounded-full bg-hover text-[10px] fw-500 text-ink-3">
            临时
          </span>
        </div>
        <div class="text-[10.5px] text-ink-3 leading-[15px] truncate">不写入对话 · 只读问答 · 不改代码</div>
      </div>
      <Tooltip v-if="threadId" title="清空旁聊，按最新上下文重新 fork" :mouse-enter-delay="0.35">
        <button
          type="button"
          class="icon-btn text-[13px] flex-none"
          :disabled="busy"
          aria-label="清空旁聊"
          @click="onReset"
        >
          <Icon icon="lucide:rotate-ccw" :width="13.5" :height="13.5" />
        </button>
      </Tooltip>
    </div>

    <div
      v-if="!parentId"
      class="flex-1 min-h-0 flex flex-col items-center justify-center gap-2 px-6 text-center text-ink-3"
    >
      <Icon icon="lucide:message-circle-more" :width="22" :height="22" class="opacity-50" />
      <div class="text-[12.5px] text-ink-2">先选择一个对话，再开始旁聊</div>
      <div class="text-[11.5px] leading-[1.6]">旁聊只存在于内存中，关闭标签即清除</div>
    </div>

    <div
      v-else-if="needsFirstMessage"
      class="flex-1 min-h-0 flex flex-col items-center justify-center gap-2 px-6 text-center text-ink-3"
    >
      <Icon icon="lucide:message-circle-more" :width="22" :height="22" class="opacity-50" />
      <div class="text-[12.5px] text-ink-2">先在主对话发一条消息，再开始旁聊</div>
      <div class="text-[11.5px] leading-[1.6] max-w-[280px]">
        旁聊会 fork 主对话的完整上下文，主对话建立会话后即可在这里自由提问。
      </div>
    </div>

    <div
      v-else-if="!supported"
      class="flex-1 min-h-0 flex flex-col items-center justify-center gap-2 px-6 text-center text-ink-3"
    >
      <Icon icon="lucide:message-circle-more" :width="22" :height="22" class="opacity-50" />
      <div class="text-[12.5px] text-ink-2">
        {{ checking ? "正在确认当前 Agent 是否支持旁聊…" : "当前 Agent 不支持旁聊" }}
      </div>
      <div v-if="!checking" class="text-[11.5px] leading-[1.6] max-w-[280px]">
        旁聊只对支持 ACP session/fork 的 Agent 开放，以便复用完整对话上下文。
      </div>
    </div>

    <template v-else>
      <div ref="scrollEl" class="flex-1 min-h-0 overflow-y-auto px-3 pt-2 pb-1">
        <div
          v-if="!turns.length"
          class="h-full min-h-[160px] flex flex-col items-center justify-center gap-2 px-4 text-center"
        >
          <Icon icon="lucide:message-circle-more" :width="22" :height="22" class="text-ink-3 opacity-50" />
          <div class="text-[12.5px] text-ink-2">就当前对话，问点什么</div>
          <div class="text-[11.5px] text-ink-3 leading-[1.65] max-w-[290px]">
            旁聊会 fork 开始旁聊时的完整上下文，主对话之后的新内容不会自动同步；右上角清空后重新提问即可刷新上下文。回答只留在这里，不写入主对话。
          </div>
        </div>
        <template v-else>
          <div
            v-if="live?.status === 'error' && live.error"
            class="flex items-start gap-2 mb-2 px-2.5 py-2 rounded-[9px] bg-err-soft text-err text-[11.5px] leading-[1.5]"
          >
            <span class="flex-1 min-w-0 break-words">{{ live.error }}</span>
            <button
              type="button"
              class="flex-none border-0 bg-transparent p-0 text-inherit text-[11.5px] cursor-pointer underline underline-offset-2"
              @click="onRetryConnect"
            >
              重试
            </button>
          </div>
          <TurnView
            v-for="(turn, i) in turns"
            :key="turn.id"
            :turn="turn"
            :conversation-id="threadId || ''"
            :agent-id="turn.agentId || meta?.agentId"
            :agent-name="turn.agentName || meta?.agentName"
            :live="i === turns.length - 1 && (running || live?.status === 'connecting')"
            :is-last="i === turns.length - 1"
            :pending-perm="false"
            :can-retry="!running"
            :can-fork="false"
            @retry="onRetryTurn"
          />
        </template>
      </div>

      <div class="flex-none px-3 pt-2 pb-[max(12px,env(safe-area-inset-bottom))]">
        <div
          v-if="error"
          class="mb-1.5 px-1 text-[11.5px] text-err leading-[1.5] break-words"
        >
          {{ error }}
        </div>
        <div
          class="rounded-[14px] border border-solid border-line-strong bg-surface shadow-card transition-all duration-160 ease-xc overflow-hidden focus-within:bg-surface-strong focus-within:border-[color-mix(in_srgb,var(--ink)_28%,var(--border-strong))] focus-within:shadow-[var(--shadow-card),0_0_0_2.5px_var(--accent-soft)]"
          @compositionstart.capture="onCompositionStart"
          @compositionend.capture="onCompositionEnd"
        >
          <Sender
            ref="senderRef"
            :value="draft"
            :loading="false"
            :disabled="submitting"
            :submit-type="senderSubmitType"
            :auto-size="senderAutoSize"
            placeholder="问一个关于当前对话的问题…"
            :on-change="onSenderChange"
            :on-key-down="onKeydown"
            :on-submit="onSend"
            :on-cancel="onStop"
            class="xc-sender xc-btw-sender"
          >
            <template #suffix><span class="hidden" /></template>
            <template #footer>
              <div class="flex items-center justify-between gap-2 min-w-0">
                <span class="min-w-0 truncate text-[10.5px] text-ink-3">{{ sendKeyHint }} 发送 · {{ newlineKeyHint }} 换行</span>
                <div class="flex items-center gap-1 flex-none">
                  <button
                    v-if="running"
                    type="button"
                    class="inline-flex items-center gap-1 h-[26px] px-2 rounded-[8px] border border-solid border-line-strong bg-transparent text-[11.5px] text-ink-2 cursor-pointer transition-colors duration-130 hover:bg-hover hover:text-ink"
                    @click="onStop"
                  >
                    <Icon icon="lucide:square" :width="10" :height="10" />
                    停止
                  </button>
                  <Tooltip v-else :title="`发送 (${sendKeyHint})`" :mouse-enter-delay="0.3">
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 h-[26px] px-2 rounded-[8px] border-0 bg-ink text-ink-inv text-[11.5px] fw-520 cursor-pointer transition-opacity duration-130 hover:opacity-88 disabled:opacity-35 disabled:cursor-not-allowed"
                      :disabled="!canSend"
                      @click="onSend()"
                    >
                      <Icon icon="lucide:arrow-up" :width="12" :height="12" />
                      发送
                    </button>
                  </Tooltip>
                </div>
              </div>
            </template>
          </Sender>
        </div>
        <div class="flex items-center gap-1 mt-1.5 px-0.5 text-[10.5px] text-ink-3">
          <Icon icon="lucide:flame" :width="11" :height="11" />
          <span>临时旁聊，关闭标签或退出应用后即被清除</span>
        </div>
      </div>
    </template>
  </div>
</template>
