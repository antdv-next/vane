<script setup lang="ts">
import { computed } from "vue";

/**
 * The one stop control used across a collaboration space. Neutral by default
 * (warning red on hover or while a stop is already pending); the inline tag is
 * solid red with a darker hover.
 */
const props = withDefaults(
  defineProps<{
    /** Accessible name; also the visible text unless `variant` is "icon" or "round". */
    label: string;
    /** round: composer · icon: member card · pill: panel headers · inline: message header */
    variant?: "round" | "icon" | "pill" | "inline";
    /** Something is executing: draws the breathing ring on the round variant. */
    running?: boolean;
    /** A stop was already requested. */
    cancelling?: boolean;
  }>(),
  { variant: "icon", running: false, cancelling: false },
);

const emit = defineEmits<{ stop: [] }>();

const iconOnly = computed(() => props.variant === "round" || props.variant === "icon");

const shapeClass = computed(() => {
  switch (props.variant) {
    case "round":
      return "w-[30px] h-[30px] rounded-full border-solid p-0";
    case "pill":
      return "h-[25px] px-2.5 gap-1.5 rounded-[7px] border-solid text-[11px] fw-560";
    case "inline":
      return "h-[21px] px-2 gap-1 rounded-full border-solid text-[11px] fw-530";
    default:
      return "w-[24px] h-[24px] rounded-[7px] border-solid p-0";
  }
});

const toneClass = computed(() => {
  if (props.variant === "inline") {
    return props.cancelling
      ? "border-err-hover bg-err-hover text-ink-inv"
      : "border-err bg-err text-ink-inv hover:border-err-hover hover:bg-err-hover";
  }
  if (props.cancelling) return "border-err/45 bg-err-soft text-err";
  const rest = props.variant === "icon" ? "border-transparent bg-transparent" : "border-line-strong bg-surface";
  return `${rest} text-ink-2 hover:border-err/35 hover:bg-err-soft hover:text-err`;
});

const glyphClass = computed(() => (props.variant === "round" ? "w-[9px] h-[9px] rounded-[2.5px]" : "w-[7.5px] h-[7.5px] rounded-[2px]"));
</script>

<template>
  <button
    type="button"
    class="relative inline-flex items-center justify-center flex-none border cursor-pointer transition-colors duration-140 ease-xc"
    :class="[shapeClass, toneClass]"
    :aria-label="label"
    @click.stop="emit('stop')"
  >
    <span
      v-if="variant === 'round' && running"
      class="absolute inset-[-3px] rounded-full border border-solid border-current opacity-35 pointer-events-none animate-xc-pulse"
      aria-hidden="true"
    />
    <span class="flex-none bg-current" :class="glyphClass" aria-hidden="true" />
    <span v-if="!iconOnly">{{ label }}</span>
  </button>
</template>
