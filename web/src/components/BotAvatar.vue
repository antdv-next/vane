<script setup lang="ts">
import { BloubBot, type ActionId, type AvatarHandle, type RenderStatus, type Theme } from "@meowsora/bloub-vue";
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue";
import { captureBloubPoster, peekBloubPoster, posterBucketSize } from "../bloubPoster";
import {
  avatarFeedbackForState,
  bloubFallbackDataUri,
  colorHex,
  nextPokeGesture,
  playbackForActivity,
  resolveBotAvatar,
  type AvatarActivity,
  type BotAvatarSpec,
} from "../botAvatar";
import { isDark } from "../store";

const visibilityListeners = new WeakMap<Element, (visible: boolean) => void>();
let avatarVisibilityObserver: IntersectionObserver | null = null;

function getAvatarVisibilityObserver(): IntersectionObserver | null {
  if (typeof IntersectionObserver === "undefined") return null;
  if (!avatarVisibilityObserver) {
    avatarVisibilityObserver = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          visibilityListeners.get(entry.target)?.(entry.isIntersecting);
        }
      },
      { rootMargin: "120px 0px" },
    );
  }
  return avatarVisibilityObserver;
}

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
const rootRef = ref<HTMLElement | null>(null);
const botRef = ref<AvatarHandle | null>(null);
const hoverLive = ref(false);
const reducedMotion = ref(false);
const renderFailed = ref(false);
const liveReady = ref(false);
const posterSrc = shallowRef("");
let inViewport = typeof IntersectionObserver === "undefined";
let posterReqId = 0;
const theme = computed<Theme>(() => (isDark.value ? "dark" : "light"));
const playback = computed(() => playbackForActivity(props.state));
const live = computed(
  () => !reducedMotion.value && Boolean(spec.value) && (props.animated || props.emphasis || hoverLive.value),
);
const posterSize = computed(() => posterBucketSize(props.size));
const fallbackDataUri = computed(() => (spec.value ? bloubFallbackDataUri(spec.value, theme.value) : ""));

function syncPoster() {
  const req = ++posterReqId;
  const currentSpec = spec.value;
  if (!currentSpec) {
    posterSrc.value = "";
    return;
  }
  const opts = { theme: theme.value, state: props.state, size: posterSize.value };
  const hit = peekBloubPoster(currentSpec, opts);
  if (hit) {
    posterSrc.value = hit;
    return;
  }
  if (live.value) return;
  posterSrc.value = "";
  // Skip offscreen / hidden-pane WebGL poster capture until this avatar is actually visible.
  if (!inViewport) return;
  void captureBloubPoster(currentSpec, opts)
    .then((url) => {
      if (req === posterReqId) posterSrc.value = url;
    })
    .catch(() => {
      // Fallback SVG/color stays visible when WebGL poster capture is unavailable.
    });
}

watch([spec, theme, () => props.state, posterSize, live], syncPoster, { immediate: true });

watch(live, (isLive) => {
  if (!isLive) liveReady.value = false;
});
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
  liveReady.value = status === "ready";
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
  const el = rootRef.value;
  const obs = getAvatarVisibilityObserver();
  if (el && obs) {
    visibilityListeners.set(el, (visible) => {
      const wasVisible = inViewport;
      inViewport = visible;
      if (visible && !wasVisible && !posterSrc.value && spec.value && !live.value) {
        syncPoster();
      }
    });
    obs.observe(el);
  } else {
    inViewport = true;
    if (!posterSrc.value && spec.value && !live.value) syncPoster();
  }
});

onBeforeUnmount(() => {
  clearLeaveTimer();
  clearTempTimer();
  motionQuery?.removeEventListener("change", onMotionChange);
  if (rootRef.value && avatarVisibilityObserver) {
    avatarVisibilityObserver.unobserve(rootRef.value);
    visibilityListeners.delete(rootRef.value);
  }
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
    ref="rootRef"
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
    <img
      v-if="spec && (!live || !liveReady || renderFailed) && (posterSrc || fallbackDataUri)"
      :src="posterSrc || fallbackDataUri"
      alt=""
      draggable="false"
      class="relative z-[1] block w-full h-full object-contain pointer-events-none"
      aria-hidden="true"
    />
    <BloubBot
      v-if="spec && live && !renderFailed"
      ref="botRef"
      class="z-[2] block"
      :class="!liveReady && (posterSrc || fallbackDataUri) ? 'absolute inset-0 opacity-0' : 'relative'"
      :shape="spec.shape"
      :color="spec.color"
      :material="materialValue"
      :expression="spec.expression"
      :state="playback.state"
      :level="playback.level"
      :theme="theme"
      :size="size"
      :paused="false"
      :follow="interactive"
      :on-render-status="onRenderStatus"
      aria-hidden="true"
    />
    <span
      v-else-if="spec && !posterSrc && !fallbackDataUri"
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
