<script setup lang="ts">
import { BloubBot, type ActionId, type AvatarHandle, type RenderStatus } from "@meowsora/bloub-vue";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import {
  avatarFeedbackForState,
  colorHex,
  nextPokeGesture,
  playbackForActivity,
  resolveBotAvatar,
  type AvatarActivity,
  type BotAvatarSpec,
} from "../botAvatar";
import { isDark } from "../store";

const props = withDefaults(
  defineProps<{
    avatar?: string;
    name?: string;
    size?: number;
    state?: AvatarActivity;
    animated?: boolean;
    emphasis?: boolean;
    antics?: boolean;
    interactive?: boolean;
    halo?: boolean;
  }>(),
  {
    avatar: "",
    name: "Bot",
    size: 20,
    state: "idle",
    animated: false,
    emphasis: false,
    antics: true,
    interactive: true,
    halo: true,
  },
);

const resolved = computed(() => resolveBotAvatar(props.avatar, props.name || "Bot"));
const spec = computed<BotAvatarSpec | null>(() => (resolved.value.kind === "bloub" ? resolved.value.spec : null));
const botRef = ref<AvatarHandle | null>(null);
const hoverLive = ref(false);
const reducedMotion = ref(false);
const renderFailed = ref(false);
const theme = computed(() => (isDark.value ? "dark" : "light"));
const playback = computed(() => playbackForActivity(props.state));
const live = computed(
  () => !reducedMotion.value && Boolean(spec.value) && (props.animated || props.emphasis || hoverLive.value),
);
const materialValue = computed(() => {
  const current = spec.value;
  if (!current) return "flat" as const;
  if (current.material === "plush" && props.interactive && props.size >= 48 && !reducedMotion.value) {
    return { type: "plush" as const, brush: true };
  }
  return current.material;
});

let pointerInside = false;
let leaveTimer: ReturnType<typeof setTimeout> | null = null;
let tempTimer: ReturnType<typeof setTimeout> | null = null;
let motionQuery: MediaQueryList | null = null;
let pendingGesture: ActionId | null = null;
let gestureSerial = 0;
let lastPoke: ActionId | null = null;

const containerStyle = computed<Record<string, string>>(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
}));

const haloStyle = computed<Record<string, string> | undefined>(() => {
  if (!spec.value || !props.halo) return undefined;
  const hex = colorHex(spec.value.color, theme.value);
  return { background: `radial-gradient(circle, ${hex}66 0%, ${hex}00 72%)` };
});

const fallbackStyle = computed(() => ({
  background: spec.value ? colorHex(spec.value.color, theme.value) : "transparent",
}));

const emojiFontSize = computed(() => `${Math.max(11, Math.round(props.size * 0.78))}px`);

function onMotionChange() {
  reducedMotion.value = Boolean(motionQuery?.matches);
}

function clearLeaveTimer() {
  if (leaveTimer !== null) {
    clearTimeout(leaveTimer);
    leaveTimer = null;
  }
}

function clearTempTimer() {
  if (tempTimer !== null) {
    clearTimeout(tempTimer);
    tempTimer = null;
  }
}

function armTempLive() {
  if (props.animated || pointerInside) return;
  clearTempTimer();
  tempTimer = setTimeout(() => {
    tempTimer = null;
    if (!props.animated && !pointerInside) hoverLive.value = false;
  }, 1200);
}

function scheduleGesture() {
  const token = ++gestureSerial;
  requestAnimationFrame(() => {
    requestAnimationFrame(() => {
      if (token !== gestureSerial) return;
      const action = pendingGesture;
      if (!action || !live.value) return;
      pendingGesture = null;
      botRef.value?.play(action);
    });
  });
}

function requestGesture(action: ActionId) {
  if (!spec.value || reducedMotion.value || !props.antics) return;
  pendingGesture = action;
  const staying = props.animated || pointerInside;
  if (!live.value) hoverLive.value = true;
  if (!staying) armTempLive();
  scheduleGesture();
}

function onRenderStatus(status: RenderStatus) {
  renderFailed.value = status === "unavailable" || status === "error";
}

watch(
  () => props.state,
  (next, prev) => {
    if (!prev || prev === next) return;
    const gesture = avatarFeedbackForState(next);
    if (gesture) requestGesture(gesture);
  },
);

watch(spec, () => {
  renderFailed.value = false;
});

onMounted(() => {
  motionQuery = window.matchMedia("(prefers-reduced-motion: reduce)");
  onMotionChange();
  motionQuery.addEventListener("change", onMotionChange);
});

onBeforeUnmount(() => {
  clearLeaveTimer();
  clearTempTimer();
  motionQuery?.removeEventListener("change", onMotionChange);
});

function onMouseEnter() {
  if (!props.interactive || !spec.value || reducedMotion.value) return;
  pointerInside = true;
  clearLeaveTimer();
  clearTempTimer();
  const wasLive = live.value;
  hoverLive.value = true;
  if (!wasLive && props.antics) requestGesture("wink");
}

function onMouseLeave() {
  if (!props.interactive) return;
  pointerInside = false;
  if (!props.animated && hoverLive.value) {
    clearLeaveTimer();
    leaveTimer = setTimeout(() => {
      hoverLive.value = false;
      leaveTimer = null;
    }, 650);
  }
}

function onClick() {
  if (!props.interactive || !spec.value) return;
  clearLeaveTimer();
  const gesture = nextPokeGesture(lastPoke);
  lastPoke = gesture;
  requestGesture(gesture);
}

defineExpose({
  bounce(_strength?: number) {
    requestGesture("hop");
  },
  spin(_turns?: number) {
    requestGesture("peek");
  },
  burst(_count?: number) {
    requestGesture("laugh");
  },
});
</script>

<template>
  <span
    class="xc-bloub relative inline-flex items-center justify-center flex-none select-none leading-none"
    :class="[
      resolved.kind === 'image' ? 'rounded-full overflow-hidden' : 'overflow-visible',
      interactive && spec ? 'cursor-pointer' : '',
    ]"
    :style="containerStyle"
    :title="name"
    @mouseenter="onMouseEnter"
    @mouseleave="onMouseLeave"
    @click="onClick"
  >
    <span
      v-if="haloStyle"
      class="absolute inset-0 rounded-full pointer-events-none"
      :style="haloStyle"
      aria-hidden="true"
    />
    <BloubBot
      v-if="spec && !renderFailed"
      ref="botRef"
      class="relative z-[1] block"
      :shape="spec.shape"
      :color="spec.color"
      :material="materialValue"
      :expression="spec.expression"
      :state="playback.state"
      :level="playback.level"
      :theme="theme"
      :size="size"
      :paused="!live"
      :follow="live && interactive"
      :on-render-status="onRenderStatus"
      aria-hidden="true"
    />
    <span
      v-else-if="spec"
      class="relative z-[1] block w-full h-full rounded-full"
      :style="fallbackStyle"
      aria-hidden="true"
    />
    <img
      v-else-if="resolved.kind === 'image'"
      :src="resolved.src"
      :alt="name"
      draggable="false"
      class="relative z-[1] w-full h-full block object-cover rounded-full"
    />
    <span v-else :style="{ fontSize: emojiFontSize }" class="relative z-[1] leading-none">{{
      resolved.kind === "text" ? resolved.text : ""
    }}</span>
  </span>
</template>

<style scoped>
.xc-bloub :deep(canvas) {
  display: block;
  width: 100% !important;
  height: 100% !important;
}
</style>
