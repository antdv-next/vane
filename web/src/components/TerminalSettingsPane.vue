<script setup lang="ts">
import { MinusOutlined, PlusOutlined, UndoOutlined } from "@antdv-next/icons";
import { AutoComplete, Input, Select, Switch } from "antdv-next";
import { computed, onMounted, ref } from "vue";
import { store } from "../store";
import {
  DEFAULT_TERMINAL_CURSOR_BLINK,
  DEFAULT_TERMINAL_CURSOR_STYLE,
  DEFAULT_TERMINAL_FONT_SIZE,
  DEFAULT_TERMINAL_LINE_HEIGHT,
  DEFAULT_TERMINAL_SCROLLBACK,
  TERMINAL_FONT_PRESETS,
  TERMINAL_FONT_SIZE_MAX,
  TERMINAL_FONT_SIZE_MIN,
  TERMINAL_LINE_HEIGHT_MAX,
  TERMINAL_LINE_HEIGHT_MIN,
  TERMINAL_SCROLLBACK_PRESETS,
  clampTerminalFontSize,
  clampTerminalLineHeight,
  detectInstalledFonts,
  resolveTerminalConfig,
} from "../terminalConfig";
import type { Settings, TerminalCursorStyle, TerminalSettings } from "../types";

const props = defineProps<{ local: Settings }>();

const installedFonts = ref<Set<string>>(new Set());

onMounted(() => {
  installedFonts.value = detectInstalledFonts(TERMINAL_FONT_PRESETS.map((f) => f.name));
});

function ensureTerminal(): TerminalSettings {
  if (!props.local.terminal) {
    props.local.terminal = {};
  }
  return props.local.terminal;
}

function syncPreview() {
  store.terminalPreview = { ...(props.local.terminal ?? {}) };
}

const resolved = computed(() => resolveTerminalConfig(props.local.terminal));

const isModified = computed(() => {
  const t = props.local.terminal;
  if (!t) return false;
  return Boolean(
    (t.fontFamily ?? "").trim() ||
      (t.fontSize && t.fontSize !== DEFAULT_TERMINAL_FONT_SIZE) ||
      (t.lineHeight && t.lineHeight !== DEFAULT_TERMINAL_LINE_HEIGHT) ||
      (t.cursorStyle && t.cursorStyle !== DEFAULT_TERMINAL_CURSOR_STYLE) ||
      t.cursorBlink === false ||
      (t.scrollback && t.scrollback !== DEFAULT_TERMINAL_SCROLLBACK) ||
      (t.shell ?? "").trim(),
  );
});

const fontSearch = computed({
  get: () => props.local.terminal?.fontFamily ?? "",
  set: (v: string) => {
    const t = ensureTerminal();
    t.fontFamily = v ?? "";
    syncPreview();
  },
});

const fontOptions = computed(() => {
  const query = fontSearch.value.trim().toLowerCase();
  const isExactPreset = TERMINAL_FONT_PRESETS.some((f) => f.name.toLowerCase() === query);
  const effectiveQuery = isExactPreset ? "" : query;
  const list = [...TERMINAL_FONT_PRESETS].sort((a, b) => {
    const ai = installedFonts.value.has(a.name) ? 0 : 1;
    const bi = installedFonts.value.has(b.name) ? 0 : 1;
    return ai - bi;
  });
  return list
    .filter((f) => !effectiveQuery || f.name.toLowerCase().includes(effectiveQuery))
    .map((f) => ({
      value: f.name,
      label: f.name,
      installed: installedFonts.value.has(f.name),
      nerd: Boolean(f.nerd),
    }));
});

function setFontSize(next: number) {
  const t = ensureTerminal();
  t.fontSize = clampTerminalFontSize(next);
  syncPreview();
}

function stepFontSize(delta: number) {
  setFontSize(resolved.value.fontSize + delta);
}

function onFontSizeInput(e: Event) {
  if (e instanceof KeyboardEvent && e.isComposing) return;
  const el = e.target as HTMLInputElement;
  const raw = Number(el.value);
  if (Number.isFinite(raw) && raw > 0) {
    setFontSize(raw);
  }
  el.value = String(resolved.value.fontSize);
}

function setLineHeight(next: number) {
  const t = ensureTerminal();
  t.lineHeight = clampTerminalLineHeight(next);
  syncPreview();
}

function stepLineHeight(delta: number) {
  setLineHeight(resolved.value.lineHeight + delta);
}

function onLineHeightInput(e: Event) {
  if (e instanceof KeyboardEvent && e.isComposing) return;
  const el = e.target as HTMLInputElement;
  const raw = Number(el.value);
  if (Number.isFinite(raw) && raw > 0) {
    setLineHeight(raw);
  }
  el.value = String(resolved.value.lineHeight);
}

function setCursorStyle(style: TerminalCursorStyle) {
  const t = ensureTerminal();
  t.cursorStyle = style;
  syncPreview();
}

function setCursorBlink(checked: unknown) {
  const t = ensureTerminal();
  t.cursorBlink = Boolean(checked);
  syncPreview();
}

const scrollbackOptions = computed(() => {
  const cur = resolved.value.scrollback;
  const values = new Set<number>(TERMINAL_SCROLLBACK_PRESETS);
  values.add(cur);
  return [...values]
    .sort((a, b) => a - b)
    .map((v) => ({
      value: v,
      label: `${v.toLocaleString()} 行`,
    }));
});

function setScrollback(value: unknown) {
  const n = Number(value);
  if (!Number.isFinite(n) || n <= 0) return;
  const t = ensureTerminal();
  t.scrollback = n;
  syncPreview();
}

const shellValue = computed({
  get: () => props.local.terminal?.shell ?? "",
  set: (v: string) => {
    const t = ensureTerminal();
    t.shell = v ?? "";
    syncPreview();
  },
});

function resetDefaults() {
  props.local.terminal = {
    fontFamily: "",
    fontSize: DEFAULT_TERMINAL_FONT_SIZE,
    lineHeight: DEFAULT_TERMINAL_LINE_HEIGHT,
    cursorStyle: DEFAULT_TERMINAL_CURSOR_STYLE,
    cursorBlink: DEFAULT_TERMINAL_CURSOR_BLINK,
    scrollback: DEFAULT_TERMINAL_SCROLLBACK,
    shell: "",
  };
  syncPreview();
}

const shellPlaceholder = computed(() =>
  store.boot?.platform === "windows" ? "自动检测（如 pwsh.exe）" : "自动检测（如 /bin/zsh）",
);

const cursorStyleOptions: { value: TerminalCursorStyle; label: string }[] = [
  { value: "bar", label: "竖线" },
  { value: "block", label: "方块" },
  { value: "underline", label: "下划线" },
];

// Powerline / Nerd Font sample glyphs so users can immediately verify font rendering.
const glyphBranch = "\uE0A0";
const glyphArrow = "\uE0B0";
const glyphClock = "\uF017";
</script>

<template>
  <div class="flex flex-col gap-4">
    <!-- Typography -->
    <section class="flex flex-col">
      <div class="flex items-center justify-between gap-2 pb-2 border-0 border-b border-solid border-line">
        <div>
          <div class="text-[13px] fw-550 text-ink">终端排版</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">修改后实时预览，并同步应用到已打开的终端</div>
        </div>
        <button
          type="button"
          class="inline-flex items-center gap-1 border-0 bg-transparent text-ink-2 cursor-pointer text-[11.5px] px-2 py-1 rounded-[6px] transition-colors duration-120 hover:not-disabled:bg-hover hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
          :disabled="!isModified"
          @click="resetDefaults"
        >
          <UndoOutlined class="text-[11px]" /> 恢复默认
        </button>
      </div>

      <div class="flex items-center gap-[14px] py-[11px] border-0 border-b border-solid border-line">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">字体大小</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">终端文字字号（{{ TERMINAL_FONT_SIZE_MIN }} – {{ TERMINAL_FONT_SIZE_MAX }} px）</div>
        </div>
        <div class="inline-flex items-center gap-1.5 flex-none">
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-line-strong bg-hover text-ink-2 cursor-pointer text-[11px] transition-colors duration-120 hover:not-disabled:bg-active hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
            aria-label="减小字体大小"
            :disabled="resolved.fontSize <= TERMINAL_FONT_SIZE_MIN"
            @click="stepFontSize(-0.5)"
          >
            <MinusOutlined />
          </button>
          <input
            type="text"
            inputmode="decimal"
            role="spinbutton"
            :value="resolved.fontSize"
            :aria-valuenow="resolved.fontSize"
            :aria-valuemin="TERMINAL_FONT_SIZE_MIN"
            :aria-valuemax="TERMINAL_FONT_SIZE_MAX"
            aria-label="字体大小"
            autocomplete="off"
            autocorrect="off"
            autocapitalize="none"
            spellcheck="false"
            class="w-[58px] h-7 px-2 rounded-[7px] border border-solid border-line-strong bg-modal text-ink text-center font-mono text-[12px] outline-none focus:border-ink-solid"
            @change="onFontSizeInput"
            @keydown.enter="onFontSizeInput"
            @keydown.up.prevent="stepFontSize(0.5)"
            @keydown.down.prevent="stepFontSize(-0.5)"
          />
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-line-strong bg-hover text-ink-2 cursor-pointer text-[11px] transition-colors duration-120 hover:not-disabled:bg-active hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
            aria-label="增大字体大小"
            :disabled="resolved.fontSize >= TERMINAL_FONT_SIZE_MAX"
            @click="stepFontSize(0.5)"
          >
            <PlusOutlined />
          </button>
          <span class="text-[11.5px] text-ink-3 w-5">px</span>
        </div>
      </div>

      <div class="flex items-center gap-[14px] py-[11px] border-0 border-b border-solid border-line">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">字体家族</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">支持 Nerd Font / Powerline 字体，可直接输入任意系统字体名或逗号分隔列表</div>
        </div>
        <div class="w-[240px] flex-none">
          <AutoComplete
            v-model:value="fontSearch"
            size="small"
            class="w-full font-mono"
            :options="fontOptions"
            allow-clear
            placeholder="默认等宽字体栈"
          >
            <template #optionRender="{ option }">
              <div class="flex items-center justify-between gap-2 min-w-0">
                <span class="truncate text-[12px]" :style="{ fontFamily: `&quot;${option.value}&quot;, monospace` }">{{ option.label }}</span>
                <span class="inline-flex items-center gap-1 flex-none">
                  <span
                    v-if="option.data?.nerd"
                    class="px-1 rounded text-[10px] leading-[16px] bg-hover text-ink-3 font-mono"
                  >
                    NF
                  </span>
                  <span
                    v-if="option.data?.installed"
                    class="px-1 rounded text-[10px] leading-[16px] bg-ok-soft text-ok"
                  >
                    已安装
                  </span>
                </span>
              </div>
            </template>
          </AutoComplete>
        </div>
      </div>

      <div class="flex items-center gap-[14px] py-[11px] border-0 border-b border-solid border-line">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">行高</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">行间距倍率（{{ TERMINAL_LINE_HEIGHT_MIN.toFixed(1) }} – {{ TERMINAL_LINE_HEIGHT_MAX.toFixed(1) }}）</div>
        </div>
        <div class="inline-flex items-center gap-1.5 flex-none">
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-line-strong bg-hover text-ink-2 cursor-pointer text-[11px] transition-colors duration-120 hover:not-disabled:bg-active hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
            aria-label="减小行高"
            :disabled="resolved.lineHeight <= TERMINAL_LINE_HEIGHT_MIN"
            @click="stepLineHeight(-0.05)"
          >
            <MinusOutlined />
          </button>
          <input
            type="text"
            inputmode="decimal"
            role="spinbutton"
            :value="resolved.lineHeight"
            :aria-valuenow="resolved.lineHeight"
            :aria-valuemin="TERMINAL_LINE_HEIGHT_MIN"
            :aria-valuemax="TERMINAL_LINE_HEIGHT_MAX"
            aria-label="行高"
            autocomplete="off"
            autocorrect="off"
            autocapitalize="none"
            spellcheck="false"
            class="w-[58px] h-7 px-2 rounded-[7px] border border-solid border-line-strong bg-modal text-ink text-center font-mono text-[12px] outline-none focus:border-ink-solid"
            @change="onLineHeightInput"
            @keydown.enter="onLineHeightInput"
            @keydown.up.prevent="stepLineHeight(0.05)"
            @keydown.down.prevent="stepLineHeight(-0.05)"
          />
          <button
            type="button"
            class="inline-grid place-items-center w-7 h-7 rounded-[7px] border border-solid border-line-strong bg-hover text-ink-2 cursor-pointer text-[11px] transition-colors duration-120 hover:not-disabled:bg-active hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
            aria-label="增大行高"
            :disabled="resolved.lineHeight >= TERMINAL_LINE_HEIGHT_MAX"
            @click="stepLineHeight(0.05)"
          >
            <PlusOutlined />
          </button>
          <span class="text-[11.5px] text-ink-3 w-5">倍</span>
        </div>
      </div>
    </section>

    <!-- Cursor & Shell -->
    <section class="flex flex-col">
      <div class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">光标样式</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">选择终端输入光标的外观形态</div>
        </div>
        <div
          class="inline-flex items-center gap-[2px] p-[3px] rounded-[9px] bg-hover border border-solid border-line-strong flex-none"
          role="radiogroup"
          aria-label="光标样式"
        >
          <button
            v-for="opt in cursorStyleOptions"
            :key="opt.value"
            type="button"
            role="radio"
            :aria-checked="resolved.cursorStyle === opt.value"
            class="h-[26px] px-[11px] border-0 rounded-[6px] text-[12px] cursor-pointer whitespace-nowrap transition-all duration-160 ease-xc"
            :class="
              resolved.cursorStyle === opt.value
                ? 'bg-ink-solid text-ink-inv fw-580 shadow-[0_1px_4px_rgba(0,0,0,0.24)]'
                : 'bg-transparent text-ink-2 font-medium hover:text-ink hover:bg-surface-2'
            "
            @click="setCursorStyle(opt.value)"
          >
            {{ opt.label }}
          </button>
        </div>
      </div>

      <div class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">光标闪烁</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">开启后终端输入光标会周期性闪烁</div>
        </div>
        <Switch :checked="resolved.cursorBlink" size="small" @change="setCursorBlink" />
      </div>

      <div class="flex items-center gap-[14px] py-[10px] border-0 border-b border-solid border-line">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">滚动缓冲区</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">单个终端保留的最大历史输出行数</div>
        </div>
        <Select
          :value="resolved.scrollback"
          size="small"
          class="w-[140px]"
          :options="scrollbackOptions"
          @change="setScrollback"
        />
      </div>

      <div class="flex items-center gap-[14px] py-[10px]">
        <div class="flex-1 min-w-0">
          <div class="text-[13px] fw-530 text-ink">默认 Shell</div>
          <div class="text-[11.5px] text-ink-3 mt-[1px]">留空自动检测系统默认 Shell，修改后对新建终端生效</div>
        </div>
        <Input
          v-model:value="shellValue"
          size="small"
          allow-clear
          class="font-mono w-[240px]"
          :placeholder="shellPlaceholder"
        />
      </div>
    </section>

    <!-- Live Preview -->
    <section class="rounded-[10px] border border-solid border-line overflow-hidden bg-term">
      <div class="px-3 py-2 border-0 border-b border-solid border-line bg-hover flex items-center justify-between gap-2">
        <span class="text-[11.5px] fw-550 text-ink-2">终端外观预览</span>
        <span class="text-[11px] font-mono text-ink-3 truncate max-w-[320px]" :title="resolved.fontFamily">
          {{ resolved.rawFontFamily || "默认字体栈" }} · {{ resolved.fontSize }}px / {{ resolved.lineHeight }}
        </span>
      </div>
      <div
        class="px-3.5 py-3 text-ink select-none overflow-x-auto whitespace-pre"
        :style="{
          fontFamily: resolved.fontFamily,
          fontSize: `${resolved.fontSize}px`,
          lineHeight: String(resolved.lineHeight),
        }"
      >
        <div>
          <span class="text-mention">~/x-chat</span>
          <span class="text-warn"> {{ glyphBranch }} main</span>
          <span class="text-ink-3"> {{ glyphArrow }} {{ glyphClock }} 17:18</span>
          <span class="text-ink-2"> $ pnpm test</span>
        </div>
        <div>
          <span class="px-1 rounded-[3px] bg-ok-soft text-ok fw-600">PASS</span>
          <span class="text-ink"> src/terminalConfig.test.ts</span>
          <span class="text-ink-3"> (4ms)</span>
        </div>
        <div class="text-ink-2">
          <span class="text-ok">✓</span> ligatures: =&gt; != &gt;= &lt;= === -&gt;
        </div>
        <div class="flex items-center">
          <span class="text-mention">~/x-chat</span>
          <span class="text-warn"> {{ glyphBranch }} main</span>
          <span class="text-ink-2"> $ </span>
          <span
            class="inline-block align-middle"
            :class="[
              resolved.cursorBlink ? 'animate-[xc-pulse_1.1s_steps(2,start)_infinite]' : '',
              resolved.cursorStyle === 'bar'
                ? 'w-[2px] h-[1.15em] bg-ink'
                : resolved.cursorStyle === 'block'
                  ? 'w-[0.6em] h-[1.15em] bg-ink opacity-85'
                  : 'w-[0.65em] h-[2px] self-end mb-[2px] bg-ink',
            ]"
            aria-hidden="true"
          />
        </div>
      </div>
    </section>
  </div>
</template>
