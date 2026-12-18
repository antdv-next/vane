<script setup lang="ts">
import { createCharacter, type CharacterController, type CharacterState } from "@aora-bot/engine";
import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import {
  avatarFeedbackForState,
  fittedAvatarViewBox,
  getAvatarHalo,
  getAvatarInkStyle,
  nextPokeReaction,
  renderAoraAvatarDataUri,
  resolveBotAvatar,
  subscribePointerPosition,
  type AvatarFeedback,
  type BotAvatarSpec,
} from "../botAvatar";
import { isDark } from "../store";

const props = withDefaults(
  defineProps<{
    avatar?: string;
    name?: string;
    size?: number;
    state?: CharacterState;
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

const POKE_REACTION_MS = 1000;

const resolved = computed(() => resolveBotAvatar(props.avatar, props.name || "Bot"));
const aoraSpec = computed<BotAvatarSpec | null>(() =>
  resolved.value.kind === "aora" ? resolved.value.spec : null,
);
const reactionState = ref<CharacterState | null>(null);
const effectiveState = computed<CharacterState>(() => reactionState.value ?? props.state);

const liveHostRef = ref<HTMLElement | null>(null);
const hoverLive = ref(false);
const hoverEmphasis = ref(false);
const followTarget = ref<{ x: number; y: number } | null>(null);
const feedbackClass = ref<"celebrate" | "notify" | null>(null);
let controller: CharacterController | null = null;
let leaveTimer: ReturnType<typeof setTimeout> | null = null;
let tempLiveTimer: ReturnType<typeof setTimeout> | null = null;
let feedbackTimer: ReturnType<typeof setTimeout> | null = null;
let reactionTimer: ReturnType<typeof setTimeout> | null = null;
let unsubscribePointer: (() => void) | null = null;
let feedbackSeq = 0;
let pointerInside = false;
let pendingEffect: AvatarFeedback | null = null;

const useLive = computed(() => Boolean((props.animated || hoverLive.value) && aoraSpec.value));

const staticSrc = computed(() => {
  if (resolved.value.kind === "image") return resolved.value.src;
  if (resolved.value.kind === "aora" && !useLive.value) {
    return renderAoraAvatarDataUri(resolved.value.spec, {
      state: props.state,
      dark: isDark.value,
      sizePx: props.size <= 32 ? 96 : 160,
    });
  }
  return "";
});

const containerStyle = computed<Record<string, string>>(() => {
  const base: Record<string, string> = {
    width: `${props.size}px`,
    height: `${props.size}px`,
  };
  if (aoraSpec.value && useLive.value) {
    Object.assign(base, getAvatarInkStyle(aoraSpec.value.color));
  }
  return base;
});

const haloStyle = computed<Record<string, string> | undefined>(() => {
  if (!aoraSpec.value || !props.halo) return undefined;
  return { background: getAvatarHalo(aoraSpec.value.color) };
});

const emojiFontSize = computed(() => `${Math.max(11, Math.round(props.size * 0.78))}px`);
const isCompact = computed(() => props.size <= 22);

function clearLeaveTimer() {
  if (leaveTimer !== null) {
    clearTimeout(leaveTimer);
    leaveTimer = null;
  }
}

function clearTempLiveTimer() {
  if (tempLiveTimer !== null) {
    clearTimeout(tempLiveTimer);
    tempLiveTimer = null;
  }
}

function clearFeedbackTimer() {
  if (feedbackTimer !== null) {
    clearTimeout(feedbackTimer);
    feedbackTimer = null;
  }
}

function clearReaction() {
  if (reactionTimer !== null) {
    clearTimeout(reactionTimer);
    reactionTimer = null;
  }
  reactionState.value = null;
}

function destroyController() {
  if (controller) {
    controller.destroy();
    controller = null;
  }
  if (liveHostRef.value) {
    liveHostRef.value.innerHTML = "";
  }
}

function applyEffect(effect: AvatarFeedback) {
  if (!controller) return;
  if (typeof effect.bounce === "number") controller.bounce(effect.bounce);
  if (typeof effect.spin === "number") controller.spin(effect.spin);
  if (typeof effect.burst === "number") controller.burst(effect.burst);
}

function queueEffect(effect: AvatarFeedback) {
  pendingEffect = { ...pendingEffect, ...effect };
}

function triggerTempLiveEffect(effect: AvatarFeedback) {
  if (controller) {
    applyEffect(effect);
    return;
  }
  if (!aoraSpec.value) return;
  queueEffect(effect);
  clearTempLiveTimer();
  hoverLive.value = true;
  if (!props.animated) {
    tempLiveTimer = setTimeout(() => {
      tempLiveTimer = null;
      if (!props.animated && !pointerInside) hoverLive.value = false;
    }, 900);
  }
}

function staticFeedbackKind(state: CharacterState): "celebrate" | "notify" | null {
  if (state === "notifying") return "notify";
  if (state === "happy" || state === "celebrate" || state === "excited" || state === "proud") return "celebrate";
  return null;
}

function triggerStaticFeedback(kind: "celebrate" | "notify") {
  const seq = ++feedbackSeq;
  clearFeedbackTimer();
  feedbackClass.value = null;
  void nextTick(() => {
    if (seq !== feedbackSeq) return;
    feedbackClass.value = kind;
    feedbackTimer = setTimeout(() => {
      if (seq !== feedbackSeq) return;
      feedbackClass.value = null;
      feedbackTimer = null;
    }, 720);
  });
}

function buildCharacterOptions(spec: BotAvatarSpec) {
  return {
    shape: spec.shape,
    face: spec.face,
    nose: spec.face === "line" ? (spec.nose ?? undefined) : undefined,
    variant: spec.variant,
    state: effectiveState.value,
    seed: spec.seed,
    emphasis: props.emphasis || hoverEmphasis.value,
    antics: props.antics,
    followTarget: props.interactive ? followTarget.value : null,
    entryEffects: true,
    autoPause: true,
  };
}

function mountController() {
  destroyController();
  const host = liveHostRef.value;
  const spec = aoraSpec.value;
  if (!host || !spec || !useLive.value) return;
  controller = createCharacter(host, buildCharacterOptions(spec));
  controller.element.setAttribute("viewBox", fittedAvatarViewBox(spec.shape));
  if (pendingEffect) {
    const effect = pendingEffect;
    pendingEffect = null;
    applyEffect(effect);
  }
}

watch(
  [useLive, liveHostRef],
  async ([live]) => {
    if (!live) {
      pendingEffect = null;
      destroyController();
      return;
    }
    await nextTick();
    if (useLive.value && liveHostRef.value && !controller) {
      mountController();
    }
  },
  { immediate: true },
);

watch(
  [useLive, () => props.interactive],
  ([live, interactive]) => {
    if (live && interactive) {
      if (!unsubscribePointer) {
        unsubscribePointer = subscribePointerPosition((position) => {
          followTarget.value = { x: position.x, y: position.y };
        });
      }
      return;
    }
    if (unsubscribePointer) {
      unsubscribePointer();
      unsubscribePointer = null;
    }
    if (!live) followTarget.value = null;
  },
  { immediate: true },
);

watch(
  () => [
    aoraSpec.value?.shape,
    aoraSpec.value?.face,
    aoraSpec.value?.nose,
    aoraSpec.value?.variant,
    effectiveState.value,
    props.emphasis,
    props.antics,
    hoverEmphasis.value,
    followTarget.value,
  ],
  () => {
    const spec = aoraSpec.value;
    if (!controller || !spec) return;
    controller.update(buildCharacterOptions(spec));
    controller.element.setAttribute("viewBox", fittedAvatarViewBox(spec.shape));
  },
);

watch(
  () => props.state,
  (next, prev) => {
    if (!prev || prev === next) return;
    clearReaction();
    const effect = avatarFeedbackForState(next);
    if (!effect) return;
    if (controller) {
      applyEffect(effect);
      return;
    }
    if (useLive.value) {
      queueEffect(effect);
      return;
    }
    if (!aoraSpec.value) return;
    const kind = staticFeedbackKind(next);
    if (kind) triggerStaticFeedback(kind);
  },
);

onBeforeUnmount(() => {
  clearLeaveTimer();
  clearTempLiveTimer();
  clearFeedbackTimer();
  clearReaction();
  if (unsubscribePointer) {
    unsubscribePointer();
    unsubscribePointer = null;
  }
  destroyController();
});

function onMouseEnter(e: MouseEvent) {
  if (!props.interactive || !aoraSpec.value) return;
  pointerInside = true;
  clearLeaveTimer();
  clearTempLiveTimer();
  hoverEmphasis.value = true;
  followTarget.value = { x: e.clientX, y: e.clientY };
  if (controller) {
    controller.bounce(0.45);
  } else {
    queueEffect({ bounce: 0.45 });
    hoverLive.value = true;
  }
}

function onMouseLeave() {
  if (!props.interactive) return;
  pointerInside = false;
  hoverEmphasis.value = false;
  clearTempLiveTimer();
  if (!props.animated && hoverLive.value) {
    clearLeaveTimer();
    leaveTimer = setTimeout(() => {
      hoverLive.value = false;
      leaveTimer = null;
    }, 650);
  }
}

function onClick() {
  if (!props.interactive || !aoraSpec.value) return;
  clearLeaveTimer();
  reactionState.value = nextPokeReaction(reactionState.value);
  if (reactionTimer !== null) clearTimeout(reactionTimer);
  reactionTimer = setTimeout(() => {
    reactionTimer = null;
    reactionState.value = null;
  }, POKE_REACTION_MS);
  triggerTempLiveEffect({ bounce: 0.85, burst: 6 });
}

defineExpose({
  bounce(strength = 0.8) {
    triggerTempLiveEffect({ bounce: strength });
  },
  spin(turns = 1) {
    triggerTempLiveEffect({ spin: turns });
  },
  burst(count?: number) {
    triggerTempLiveEffect({ burst: count ?? 10 });
  },
});
</script>

<template>
  <span
    class="relative inline-flex items-center justify-center flex-none select-none leading-none"
    :class="[
      resolved.kind === 'image' ? 'rounded-full overflow-hidden' : 'overflow-visible',
      interactive && aoraSpec ? 'cursor-pointer' : '',
      feedbackClass ? `xc-avatar-feedback-${feedbackClass}` : '',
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
    <span
      v-if="useLive"
      ref="liveHostRef"
      class="xc-aora-host relative z-[1] w-full h-full flex items-center justify-center"
      :class="isCompact ? 'scale-[1.08]' : ''"
      aria-hidden="true"
    />
    <img
      v-else-if="staticSrc"
      :src="staticSrc"
      :alt="name"
      class="relative z-[1] w-full h-full block"
      :class="[
        resolved.kind === 'image' ? 'object-cover rounded-full' : 'object-contain',
        resolved.kind === 'aora' && isCompact ? 'scale-[1.08]' : '',
      ]"
    />
    <span v-else :style="{ fontSize: emojiFontSize }" class="relative z-[1] leading-none">{{
      resolved.kind === "text" ? resolved.text : ""
    }}</span>
  </span>
</template>

<style scoped>
.xc-aora-host :deep(svg) {
  display: block;
  width: 100%;
  height: 100%;
  overflow: visible;
  pointer-events: none;
  user-select: none;
  -webkit-user-select: none;
}

.xc-avatar-feedback-celebrate {
  animation: xc-avatar-celebrate 560ms cubic-bezier(0.22, 1, 0.36, 1);
}

.xc-avatar-feedback-notify {
  animation: xc-avatar-notify 620ms cubic-bezier(0.36, 0.07, 0.19, 0.97);
}

@keyframes xc-avatar-celebrate {
  0% {
    transform: translateY(0) scale(1);
  }
  28% {
    transform: translateY(-5px) scale(1.06);
  }
  52% {
    transform: translateY(0) scale(0.98);
  }
  72% {
    transform: translateY(-2px) scale(1.02);
  }
  100% {
    transform: translateY(0) scale(1);
  }
}

@keyframes xc-avatar-notify {
  0%,
  100% {
    transform: rotate(0deg) scale(1);
  }
  20% {
    transform: rotate(-6deg) scale(1.05);
  }
  45% {
    transform: rotate(6deg) scale(1.05);
  }
  70% {
    transform: rotate(-3deg) scale(1.02);
  }
}

@media (prefers-reduced-motion: reduce) {
  .xc-avatar-feedback-celebrate,
  .xc-avatar-feedback-notify {
    animation: none;
  }
}
</style>
