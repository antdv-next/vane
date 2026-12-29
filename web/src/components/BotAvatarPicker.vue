<script setup lang="ts">
import { SyncOutlined, UploadOutlined } from "@antdv-next/icons";
import { Tooltip } from "antdv-next";
import type { ColorId, ExpressionId, MaterialId, ShapeId } from "@meowsora/bloub-vue";
import { computed, ref } from "vue";
import {
  BLOUB_COLORS,
  BLOUB_EXPRESSIONS,
  BLOUB_MATERIALS,
  BLOUB_SHAPES,
  describeBotAvatar,
  formatBloubAvatar,
  randomBotAvatar,
  resolveBotAvatar,
  signatureColor,
  type BotAvatarSpec,
} from "../botAvatar";
import { isDark } from "../store";
import BotAvatar from "./BotAvatar.vue";

const props = defineProps<{
  avatar?: string;
  name?: string;
}>();

const emit = defineEmits<{
  select: [avatar: string];
  upload: [];
}>();

type PickerTab = "shape" | "color" | "expression" | "material";

const activeTab = ref<PickerTab>("shape");

const resolved = computed(() => resolveBotAvatar(props.avatar, props.name || "Bot"));
const currentSpec = computed<BotAvatarSpec | null>(() => {
  if (resolved.value.kind === "bloub") return resolved.value.spec;
  const fallback = resolveBotAvatar("", props.name || "Bot");
  return fallback.kind === "bloub" ? fallback.spec : null;
});
const isCustomImage = computed(() => resolved.value.kind === "image");
const summary = computed(() => (currentSpec.value ? describeBotAvatar(currentSpec.value) : ""));

function emitSpec(next: BotAvatarSpec) {
  emit("select", formatBloubAvatar(next));
}

function pickShape(shape: ShapeId) {
  const cur = currentSpec.value;
  emitSpec({
    shape,
    color: signatureColor(shape),
    material: cur?.material ?? "plush",
    expression: cur?.expression ?? "natural",
  });
}

function pickColor(color: ColorId) {
  const cur = currentSpec.value;
  if (!cur) return;
  emitSpec({ ...cur, color });
}

function resetColor() {
  const cur = currentSpec.value;
  if (!cur) return;
  pickColor(signatureColor(cur.shape));
}

function pickExpression(expression: ExpressionId) {
  const cur = currentSpec.value;
  if (!cur) return;
  emitSpec({ ...cur, expression });
}

function pickMaterial(material: MaterialId) {
  const cur = currentSpec.value;
  if (!cur) return;
  emitSpec({ ...cur, material });
}

function pickRandom() {
  emit("select", randomBotAvatar(currentSpec.value?.shape));
}

function previewForShape(shape: ShapeId): string {
  const cur = currentSpec.value;
  return formatBloubAvatar({
    shape,
    color: signatureColor(shape),
    material: cur?.material ?? "plush",
    expression: cur?.expression ?? "natural",
  });
}

function previewForExpression(expression: ExpressionId): string {
  const cur = currentSpec.value;
  if (!cur) return formatBloubAvatar({ shape: "cloud", color: "blue", material: "plush", expression });
  return formatBloubAvatar({ ...cur, expression });
}

function previewForMaterial(material: MaterialId): string {
  const cur = currentSpec.value;
  if (!cur) return formatBloubAvatar({ shape: "cloud", color: "blue", material, expression: "natural" });
  return formatBloubAvatar({ ...cur, material });
}
</script>

<template>
  <div class="w-[344px] flex flex-col gap-2.5 select-none">
    <div class="flex items-center justify-between gap-2">
      <div class="inline-flex items-center gap-[2px] p-[2px] rounded-[8px] bg-hover border border-solid border-line">
        <button
          v-for="tab in ([
            { id: 'shape', label: '形状' },
            { id: 'color', label: '配色' },
            { id: 'expression', label: '表情' },
            { id: 'material', label: '材质' },
          ] as const)"
          :key="tab.id"
          type="button"
          class="px-2.5 h-[24px] rounded-[6px] border-0 text-[11.5px] fw-530 cursor-pointer transition-colors"
          :class="activeTab === tab.id ? 'bg-modal text-ink shadow-card' : 'bg-transparent text-ink-3 hover:text-ink-2'"
          @click="activeTab = tab.id"
        >
          {{ tab.label }}
        </button>
      </div>
      <span class="text-[11px] text-ink-3 truncate">
        <template v-if="isCustomImage">自定义图片</template>
        <template v-else>{{ summary }}</template>
      </span>
    </div>

    <template v-if="activeTab === 'shape'">
      <div class="grid grid-cols-4 gap-1.5 max-h-[280px] overflow-y-auto pr-0.5">
        <Tooltip v-for="shape in BLOUB_SHAPES" :key="shape.id" :title="shape.label" :mouse-enter-delay="0.25">
          <button
            type="button"
            class="flex flex-col items-center gap-1 p-1.5 rounded-[10px] border border-solid cursor-pointer transition-all"
            :class="
              !isCustomImage && currentSpec?.shape === shape.id
                ? 'border-ink-solid bg-active shadow-card'
                : 'border-transparent bg-hover/60 hover:bg-hover hover:border-line'
            "
            @click="pickShape(shape.id)"
          >
            <BotAvatar :avatar="previewForShape(shape.id)" :name="shape.label" :size="36" :halo="false" :interactive="false" />
            <span class="text-[10px] text-ink-2 truncate w-full text-center leading-tight">{{ shape.label }}</span>
          </button>
        </Tooltip>
      </div>
    </template>

    <template v-else-if="activeTab === 'color'">
      <div class="flex flex-col gap-2">
        <div class="flex items-center justify-between text-[11px] text-ink-3">
          <span>选择身体颜色</span>
          <button
            v-if="currentSpec && currentSpec.color !== signatureColor(currentSpec.shape)"
            type="button"
            class="border-0 bg-transparent p-0 text-[11px] text-ink-2 cursor-pointer hover:text-ink"
            @click="resetColor"
          >
            恢复{{ BLOUB_SHAPES.find((shape) => shape.id === currentSpec?.shape)?.label }}默认色
          </button>
        </div>
        <div class="grid grid-cols-6 gap-2 py-1">
          <Tooltip v-for="color in BLOUB_COLORS" :key="color.id" :title="color.label" :mouse-enter-delay="0.2">
            <button
              type="button"
              class="w-8 h-8 rounded-full border-2 border-solid cursor-pointer transition-transform hover:scale-110 active:scale-95 grid place-items-center mx-auto"
              :class="
                !isCustomImage && currentSpec?.color === color.id
                  ? 'border-ink-solid scale-110 shadow-card'
                  : 'border-line'
              "
              :style="{ backgroundColor: isDark ? color.dark : color.light }"
              :aria-label="color.label"
              @click="pickColor(color.id)"
            />
          </Tooltip>
        </div>
      </div>
    </template>

    <template v-else-if="activeTab === 'expression'">
      <div class="grid grid-cols-3 gap-1.5 max-h-[280px] overflow-y-auto pr-0.5">
        <button
          v-for="expression in BLOUB_EXPRESSIONS"
          :key="expression.id"
          type="button"
          class="flex flex-col items-center gap-1 p-2 rounded-[10px] border border-solid cursor-pointer transition-all"
          :class="
            !isCustomImage && currentSpec?.expression === expression.id
              ? 'border-ink-solid bg-active shadow-card'
              : 'border-transparent bg-hover/60 hover:bg-hover hover:border-line'
          "
          @click="pickExpression(expression.id)"
        >
          <BotAvatar
            :avatar="previewForExpression(expression.id)"
            :name="expression.label"
            :size="36"
            :halo="false"
            :interactive="false"
          />
          <span class="text-[10.5px] text-ink-2 truncate w-full text-center">{{ expression.label }}</span>
        </button>
      </div>
    </template>

    <template v-else>
      <div class="grid grid-cols-4 gap-1.5">
        <button
          v-for="material in BLOUB_MATERIALS"
          :key="material.id"
          type="button"
          class="flex flex-col items-center gap-1 p-2 rounded-[10px] border border-solid cursor-pointer transition-all"
          :class="
            !isCustomImage && currentSpec?.material === material.id
              ? 'border-ink-solid bg-active shadow-card'
              : 'border-transparent bg-hover/60 hover:bg-hover hover:border-line'
          "
          @click="pickMaterial(material.id)"
        >
          <BotAvatar
            :avatar="previewForMaterial(material.id)"
            :name="material.label"
            :size="36"
            :halo="false"
            :interactive="false"
          />
          <span class="text-[10.5px] text-ink-2 truncate w-full text-center">{{ material.label }}</span>
        </button>
      </div>
    </template>

    <div class="pt-2 border-0 border-t border-solid border-line flex items-center justify-between gap-2">
      <span class="text-[11px] text-ink-3 truncate min-w-0 flex-1">
        {{ isCustomImage ? "可点击上方形状切回动态形象" : summary || "Bloub 动态头像" }}
      </span>
      <div class="flex items-center gap-1.5 flex-none">
        <button
          type="button"
          class="inline-flex items-center gap-1 h-[24px] px-2 rounded-[6px] border border-solid border-line bg-hover text-ink-2 text-[11px] cursor-pointer transition-colors hover:bg-active hover:text-ink"
          @click="pickRandom"
        >
          <SyncOutlined class="text-[11px]" />
          <span>随机</span>
        </button>
        <button
          type="button"
          class="inline-flex items-center gap-1 h-[24px] px-2 rounded-[6px] border border-solid border-line bg-hover text-ink-2 text-[11px] cursor-pointer transition-colors hover:bg-active hover:text-ink"
          @click="emit('upload')"
        >
          <UploadOutlined class="text-[11px]" />
          <span>上传图片</span>
        </button>
      </div>
    </div>
  </div>
</template>
