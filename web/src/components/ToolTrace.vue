<script lang="ts">
export type TraceStatus = "running" | "error" | "pending";

/** One step: icon + a past-tense sentence + at most one number on the right. */
export interface TraceStep {
  id: string;
  /** Iconify name, e.g. `lucide:terminal`. */
  icon?: string;
  verb: string;
  code?: string;
  text?: string;
  /** Short trailing note, e.g. `失败`; kept on the same baseline and size as the sentence. */
  note?: string;
  desc?: string;
  status?: TraceStatus;
  detail?: boolean;
  /** Visually indent nested subagent tool steps beneath their parent. */
  indent?: boolean;
}
</script>

<script setup lang="ts">
import { Icon, addCollection, type IconifyJSON } from "@iconify/vue";
import { computed, nextTick, ref, watch } from "vue";
import rawLucide from "virtual:iconify-lucide";
import { vScrollFade } from "../scrollFade";

addCollection(rawLucide as unknown as IconifyJSON);

/**
 * The operation chain: a summary row, then one row per step in the order the
 * agent ran them. Rows carry no decoration — state lives in tense, colour and
 * shimmer; everything else goes into the indented panel below the row.
 */
const props = defineProps<{
  summary: string;
  /** Trailing note in the summary row, e.g. `1 步失败`; rendered in the error colour. */
  summaryAlert?: string;
  summaryStatus?: TraceStatus;
  steps: TraceStep[];
  /** `open`: the summary row only emits `open` (feed rows that open a detail dialog). */
  mode?: "expand" | "open";
}>();

const emit = defineEmits<{
  open: [];
  expand: [id: string, open: boolean];
}>();

defineSlots<{
  icon(props: { status?: TraceStatus }): unknown;
  default(props: Record<string, never>): unknown;
  detail(props: { step: TraceStep & { item?: any } }): unknown;
}>();

const summaryOverride = ref<boolean>();
const summaryOpen = computed(() => summaryOverride.value ?? false);
const traceBodyRef = ref<HTMLElement | null>(null);

watch(
  () => props.steps.length,
  (nextLen, prevLen) => {
    if (!summaryOpen.value || nextLen <= prevLen) return;
    const el = traceBodyRef.value;
    if (!el) return;
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 24;
    if (!atBottom) return;
    void nextTick(() => {
      const body = traceBodyRef.value;
      if (body) body.scrollTop = body.scrollHeight;
    });
  },
);

const openSteps = ref<Set<string>>(new Set());
const mountedSteps = ref<Set<string>>(new Set());
const pendingOpen = new Set<string>();

function isStepOpen(id: string) {
  return openSteps.value.has(id);
}

function setStepOpen(id: string, open: boolean) {
  const next = new Set(openSteps.value);
  if (open) next.add(id);
  else next.delete(id);
  openSteps.value = next;
  emit("expand", id, open);
}

function toggleStep(id: string) {
  if (openSteps.value.has(id) || pendingOpen.has(id)) {
    pendingOpen.delete(id);
    if (openSteps.value.has(id)) setStepOpen(id, false);
    return;
  }
  if (mountedSteps.value.has(id)) {
    setStepOpen(id, true);
    return;
  }
  // Mount first, then open on the next frames so the grid transition has a start state.
  mountedSteps.value = new Set(mountedSteps.value).add(id);
  pendingOpen.add(id);
  void nextTick(() => {
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        if (!pendingOpen.delete(id)) return;
        setStepOpen(id, true);
      });
    });
  });
}

/** Live rows sweep; failed rows sweep in the error hue but still read red. */
function shimmerClass(status?: TraceStatus) {
  if (status === "running") return "shimmer-text";
  if (status === "error") return "shimmer-text is-error";
  return undefined;
}

function onSummaryClick() {
  if (props.mode === "open") {
    emit("open");
    return;
  }
  summaryOverride.value = !summaryOpen.value;
}
</script>

<template>
  <div class="xc-trace">
    <button
      type="button"
      class="xc-trace-line xc-trace-summary"
      :data-status="props.summaryStatus"
      :aria-expanded="props.mode === 'open' ? undefined : summaryOpen"
      @click="onSummaryClick"
    >
      <span class="xc-trace-ico">
        <slot name="icon" :status="props.summaryStatus">
          <Icon
            v-if="props.summaryStatus === 'error'"
            icon="lucide:circle-alert"
            :width="15"
            :height="15"
            aria-hidden="true"
          />
          <span v-else-if="props.summaryStatus === 'running'" class="xc-trace-spinner" aria-hidden="true" />
          <Icon v-else icon="lucide:circle-check" :width="15" :height="15" aria-hidden="true" />
        </slot>
      </span>
      <span class="xc-trace-title" :class="shimmerClass(props.summaryStatus)">
        {{ props.summary }}<template v-if="props.summaryAlert"
          >{{ " · " }}<span class="xc-trace-alert">{{ props.summaryAlert }}</span></template
        >
      </span>
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        stroke-linecap="round"
        stroke-linejoin="round"
        class="xc-trace-chev"
        :class="{ 'is-open': props.mode !== 'open' && summaryOpen }"
        aria-hidden="true"
      >
        <path d="m9 18 6-6-6-6" />
      </svg>
    </button>

    <div
      v-if="props.mode !== 'open'"
      class="collapse-grid"
      :class="{ 'collapse-grid-open': summaryOpen }"
    >
      <div class="overflow-hidden min-h-0">
        <div ref="traceBodyRef" v-scroll-fade class="xc-trace-body xc-scroll-fade">
          <slot />
          <div
            v-for="step in props.steps"
            :key="step.id"
            :class="step.indent ? 'pl-4 ml-2 border-0 border-l border-solid border-line' : ''"
          >
            <button
              v-if="step.detail"
              type="button"
              class="xc-trace-line"
              :data-status="step.status"
              :aria-expanded="isStepOpen(step.id)"
              :title="step.code"
              @click="toggleStep(step.id)"
            >
              <span class="xc-trace-ico">
                <span v-if="step.status === 'running'" class="xc-trace-spinner" aria-hidden="true" />
                <Icon v-else-if="step.icon" :icon="step.icon" :width="15" :height="15" aria-hidden="true" />
              </span>
              <span class="xc-trace-title" :class="shimmerClass(step.status)">
                {{ step.verb }}<template v-if="step.code">{{ " " }}<code>{{ step.code }}</code></template
                ><template v-if="step.text">{{ " " }}{{ step.text }}</template
                ><template v-if="step.note">{{ " " }}<span class="xc-trace-note">{{ step.note }}</span></template>
              </span>
              <span v-if="step.desc" class="xc-trace-desc">{{ step.desc }}</span>
              <svg
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
                stroke-linecap="round"
                stroke-linejoin="round"
                class="xc-trace-chev"
                :class="{ 'is-open': isStepOpen(step.id) }"
                aria-hidden="true"
              >
                <path d="m9 18 6-6-6-6" />
              </svg>
            </button>
            <div v-else class="xc-trace-line" :data-status="step.status" :title="step.code">
              <span class="xc-trace-ico">
                <span v-if="step.status === 'running'" class="xc-trace-spinner" aria-hidden="true" />
                <Icon v-else-if="step.icon" :icon="step.icon" :width="15" :height="15" aria-hidden="true" />
              </span>
              <span class="xc-trace-title" :class="shimmerClass(step.status)">
                {{ step.verb }}<template v-if="step.code">{{ " " }}<code>{{ step.code }}</code></template
                ><template v-if="step.text">{{ " " }}{{ step.text }}</template
                ><template v-if="step.note">{{ " " }}<span class="xc-trace-note">{{ step.note }}</span></template>
              </span>
              <span v-if="step.desc" class="xc-trace-desc">{{ step.desc }}</span>
            </div>

            <div
              v-if="mountedSteps.has(step.id)"
              class="collapse-grid"
              :class="{ 'collapse-grid-open': isStepOpen(step.id) }"
            >
              <div class="overflow-hidden min-h-0">
                <div class="xc-trace-panel">
                  <slot name="detail" :step="step" />
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
