<script lang="ts">
export interface SpaceStackAvatar {
  avatar?: string;
  name: string;
}
</script>

<script setup lang="ts">
import type { CharacterState } from "@aora-bot/engine";
import { Icon } from "@iconify/vue";
import { computed } from "vue";
import BotAvatar from "./BotAvatar.vue";

const props = withDefaults(
  defineProps<{
    avatars: SpaceStackAvatar[];
    /** Kept for backwards compatibility; 2x2 mosaic displays up to 4 avatars. */
    max?: number;
    /** Outer square mosaic tile size in px. */
    size?: number;
    /** Optional BotAvatar state (e.g. 'happy' on hero / single-member tiles). */
    state?: CharacterState;
    /** Enable ambient animation on avatars (recommended for large hero tiles). */
    animated?: boolean;
    /** Enable pointer interaction on avatars (recommended for large hero tiles). */
    interactive?: boolean;
  }>(),
  {
    max: 4,
    size: 30,
    animated: false,
    interactive: false,
  },
);

const shown = computed(() => props.avatars.slice(0, Math.min(4, Math.max(1, props.max))));
const count = computed(() => shown.value.length);

const radiusPx = computed(() => Math.max(6, Math.round(props.size * 0.28)));
const padPx = computed(() => (props.size >= 56 ? 5 : props.size >= 34 ? 3 : 2));
const gapPx = computed(() => (props.size >= 56 ? 3 : 1));

const emptyIconSize = computed(() => Math.max(12, Math.round(props.size * 0.45)));
const singleAvatarSize = computed(() => Math.max(18, Math.round(props.size * 0.78)));
const pairAvatarSize = computed(() => Math.max(12, Math.round(props.size * 0.48)));
const pairOverlapPx = computed(() => Math.max(2, Math.round(props.size * 0.1)));
const gridAvatarSize = computed(() =>
  Math.max(10, Math.floor((props.size - 2 - padPx.value * 2 - gapPx.value) / 2)),
);

const tileStyle = computed(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
  borderRadius: `${radiusPx.value}px`,
}));

const gridStyle = computed(() => ({
  padding: `${padPx.value}px`,
  gap: `${gapPx.value}px`,
}));
</script>

<template>
  <div class="xc-space-mosaic" :style="tileStyle">
    <Icon
      v-if="count === 0"
      icon="lucide:orbit"
      :width="emptyIconSize"
      :height="emptyIconSize"
      class="text-ink-2"
    />

    <BotAvatar
      v-else-if="count === 1"
      :avatar="shown[0].avatar"
      :name="shown[0].name"
      :size="singleAvatarSize"
      :state="state ?? 'happy'"
      :animated="animated"
      :interactive="interactive"
      :halo="false"
    />

    <div v-else-if="count === 2" class="xc-space-mosaic-pair">
      <BotAvatar
        v-for="(a, i) in shown"
        :key="`${a.name}:${i}`"
        :avatar="a.avatar"
        :name="a.name"
        :size="pairAvatarSize"
        :state="state"
        :animated="animated"
        :interactive="interactive"
        :halo="false"
        :style="i > 0 ? { marginLeft: `-${pairOverlapPx}px` } : undefined"
      />
    </div>

    <div v-else class="xc-space-mosaic-grid" :style="gridStyle">
      <div
        v-for="(a, i) in shown"
        :key="`${a.name}:${i}`"
        class="xc-space-mosaic-cell"
        :class="{ 'is-span': count === 3 && i === 0 }"
      >
        <BotAvatar
          :avatar="a.avatar"
          :name="a.name"
          :size="gridAvatarSize"
          :state="state"
          :animated="animated"
          :interactive="interactive"
          :halo="false"
        />
      </div>
    </div>
  </div>
</template>

<style scoped>
.xc-space-mosaic {
  flex: none;
  display: grid;
  place-items: center;
  overflow: hidden;
  box-sizing: border-box;
  background: var(--modal-bg);
  border: 1px solid var(--border);
  user-select: none;
}

.xc-space-mosaic-pair {
  display: flex;
  align-items: center;
  justify-content: center;
}

.xc-space-mosaic-grid {
  width: 100%;
  height: 100%;
  box-sizing: border-box;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  grid-template-rows: repeat(2, minmax(0, 1fr));
  place-items: center;
}

.xc-space-mosaic-cell {
  width: 100%;
  height: 100%;
  display: grid;
  place-items: center;
  min-width: 0;
  min-height: 0;
}

.xc-space-mosaic-cell.is-span {
  grid-column: span 2 / span 2;
}
</style>
