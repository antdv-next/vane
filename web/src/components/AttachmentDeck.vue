<script setup lang="ts">
import { Tooltip } from "antdv-next";
import { ref } from "vue";
import { attachmentName } from "../attachmentPreview";
import type { Block } from "../types";
import AttachmentPreview from "./AttachmentPreview.vue";

withDefaults(defineProps<{ blocks: Block[]; addTooltip?: string }>(), {
  addTooltip: "继续添加图片或文件",
});

const emit = defineEmits<{
  remove: [index: number];
  add: [];
}>();

const previewBlock = ref<Block | null>(null);
</script>

<template>
  <div class="flex items-center gap-[14px] px-4 py-3 bg-transparent">
    <div
      class="xc-mini-cards-group flex items-center gap-[10px]"
      :class="{ 'is-stacked': blocks.length > 1 }"
      :style="blocks.length > 1 ? { '--fan-count': Math.min(blocks.length, 4) } : undefined"
    >
      <div
        v-for="(a, i) in blocks.slice(0, 4)"
        :key="i"
        role="button"
        tabindex="0"
        class="xc-mini-card group/card w-[68px] h-[68px] p-0 rounded-[12px] border border-solid border-line-strong bg-surface-strong shadow-card flex flex-col items-center justify-center gap-1 relative cursor-pointer select-none flex-none"
        :title="`点击预览 ${attachmentName(a)}`"
        :aria-label="`预览 ${attachmentName(a)}`"
        @click="previewBlock = a"
        @keydown.enter.self.prevent="previewBlock = a"
        @keydown.space.self.prevent="previewBlock = a"
      >
        <button
          type="button"
          class="absolute -top-[6px] -right-[6px] z-6 w-[18px] h-[18px] rounded-full bg-ink-solid text-ink-inv text-[12px] leading-none flex items-center justify-center border-0 cursor-pointer opacity-0 scale-85 transition-all duration-140 group-hover/card:opacity-100 group-hover/card:scale-100"
          aria-label="移除"
          @click.stop="emit('remove', i)"
        >
          ×
        </button>
        <img
          v-if="a.type === 'image' && a.data"
          :src="`data:${a.mimeType};base64,${a.data}`"
          alt="附件图片"
          class="w-full h-full object-cover rounded-[11px] block"
        />
        <template v-else>
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" class="w-[18px] h-[18px] text-ink-2 flex-none">
            <path d="M14.5 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7.5L14.5 2z" />
            <polyline points="14 2 14 8 20 8" />
          </svg>
          <span class="text-[10px] text-ink-2 max-w-[56px] truncate">{{ attachmentName(a) }}</span>
        </template>
        <span
          v-if="i === 0 && blocks.length > 4"
          class="absolute bottom-1 right-1 text-[10px] leading-[15px] px-[5px] rounded-full bg-ink-solid text-ink-inv font-semibold font-mono"
        >
          +{{ blocks.length - 4 }}
        </span>
      </div>
    </div>

    <Tooltip :title="addTooltip" :mouse-enter-delay="0.3">
      <button
        type="button"
        class="w-[68px] h-[68px] rounded-[12px] border-[1.5px] border-dashed border-line-strong bg-transparent flex items-center justify-center text-ink-3 cursor-pointer flex-none transition-all duration-160 ease-xc hover:border-ink-solid hover:bg-surface hover:text-ink active:scale-[0.96]"
        aria-label="添加图片或文件"
        @click="emit('add')"
      >
        <!-- Lucide image-plus -->
        <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
          <path d="M16 5h6" />
          <path d="M19 2v6" />
          <path d="M21 11.5V19a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h7.5" />
          <path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21" />
          <circle cx="9" cy="9" r="2" />
        </svg>
      </button>
    </Tooltip>

    <AttachmentPreview :block="previewBlock" @close="previewBlock = null" />
  </div>
</template>
