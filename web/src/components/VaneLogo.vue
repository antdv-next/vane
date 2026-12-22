<script setup lang="ts">
import { computed } from "vue";
import { VANE_MARK_PATH, VANE_TILE_PATH } from "../logoColor";

const props = withDefaults(
  defineProps<{
    size?: number;
    color?: string;
    decorative?: boolean;
  }>(),
  {
    size: 24,
    decorative: true,
  },
);

const markFill = computed(() => props.color || "var(--vane-logo-mark, #FFFFFF)");
const radius = computed(() => `${Math.round(props.size * 0.25 * 10) / 10}px`);
</script>

<template>
  <span
    class="xc-vane-logo inline-block flex-none overflow-hidden select-none"
    :style="{ width: `${props.size}px`, height: `${props.size}px`, borderRadius: radius }"
    :aria-hidden="props.decorative ? 'true' : undefined"
    :role="props.decorative ? undefined : 'img'"
    :aria-label="props.decorative ? undefined : 'Vane'"
  >
    <svg viewBox="100 100 824 824" class="block w-full h-full">
      <path :d="VANE_TILE_PATH" fill="#111215" />
      <path :d="VANE_TILE_PATH" fill="none" stroke="#FFFFFF" stroke-opacity="0.12" stroke-width="14" />
      <path class="xc-vane-logo-mark" :d="VANE_MARK_PATH" :fill="markFill" fill-rule="evenodd" />
    </svg>
  </span>
</template>

<style scoped>
.xc-vane-logo-mark {
  transition: fill 0.28s var(--ease);
}
</style>
