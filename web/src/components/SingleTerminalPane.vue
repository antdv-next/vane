<script setup lang="ts">
import { ClearOutlined, ReloadOutlined, SettingOutlined } from "@antdv-next/icons";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { Tooltip, message } from "antdv-next";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { ILink, ILinkProvider } from "@xterm/xterm";
import { api, inApp } from "../api";
import { isDark, onTermExit, onTermOut, openWorkspaceFile, store, terminalConfig, themeBackground } from "../store";
import { folderLabelFor } from "../workspaceTabs";

const props = defineProps<{
  cwd: string;
  visible: boolean;
}>();

const emit = defineEmits<{
  ready: [info: { title: string; cwd: string; shell?: string }];
  exit: [exitCode: number];
}>();

const termId = ref("");
const activeCwd = ref(props.cwd);
const shellName = ref("");
const exited = ref(false);
const exitCode = ref<number | null>(null);
const creating = ref(false);
const createError = ref("");

const stageRef = ref<HTMLElement | null>(null);
const mountRef = ref<HTMLElement | null>(null);

let term: Terminal | null = null;
let fit: FitAddon | null = null;
let pendingChunks: Uint8Array[] = [];
let writeQueue: Uint8Array[] = [];
let writeScheduled = false;
let lastWriteAt = 0;
let inputQueue = "";
let inputBusy = false;
let inputScheduled = false;
let ro: ResizeObserver | null = null;
let fitTimer: number | null = null;
let lastStageW = 0;
let lastStageH = 0;
let offOut: (() => void) | null = null;
let offExit: (() => void) | null = null;
let disposed = false;

const displayCwd = computed(() => activeCwd.value || props.cwd || "~");

function termTheme(dark: boolean, solid: boolean) {
  if (dark) {
    const bg = solid ? "#111215" : "#0d1017";
    return {
      background: bg,
      foreground: "#e6edf3",
      cursor: "#f4f6fb",
      cursorAccent: bg,
      selectionBackground: "rgba(148, 163, 184, 0.28)",
      black: "#161b22",
      red: "#f87171",
      green: "#34d399",
      yellow: "#fbbf24",
      blue: "#60a5fa",
      magenta: "#c084fc",
      cyan: "#22d3ee",
      white: "#e2e8f0",
      brightBlack: "#64748b",
      brightRed: "#fca5a5",
      brightGreen: "#6ee7b7",
      brightYellow: "#fde68a",
      brightBlue: "#93c5fd",
      brightMagenta: "#d8b4fe",
      brightCyan: "#67e8f9",
      brightWhite: "#f8fafc",
    };
  }
  const bg = solid ? "#ffffff" : "#f8fafc";
  return {
    background: bg,
    foreground: "#111318",
    cursor: "#14161c",
    cursorAccent: bg,
    selectionBackground: "rgba(15, 23, 42, 0.16)",
    black: "#1e293b",
    red: "#dc2626",
    green: "#16a34a",
    yellow: "#d97706",
    blue: "#2563eb",
    magenta: "#9333ea",
    cyan: "#0891b2",
    white: "#f1f5f9",
    brightBlack: "#64748b",
    brightRed: "#ef4444",
    brightGreen: "#22c55e",
    brightYellow: "#f59e0b",
    brightBlue: "#3b82f6",
    brightMagenta: "#a855f7",
    brightCyan: "#06b6d4",
    brightWhite: "#ffffff",
  };
}

function decodeBase64(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function flushWrites() {
  writeScheduled = false;
  const chunks = writeQueue;
  writeQueue = [];
  if (!chunks.length) return;
  if (!term) {
    for (const chunk of chunks) pendingChunks.push(chunk);
    return;
  }
  if (chunks.length === 1) {
    term.write(chunks[0]);
    return;
  }
  let total = 0;
  for (const chunk of chunks) total += chunk.length;
  const all = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    all.set(chunk, offset);
    offset += chunk.length;
  }
  term.write(all);
}

function queueWrite(bytes: Uint8Array) {
  writeQueue.push(bytes);
  if (writeScheduled) return;
  writeScheduled = true;
  const now = performance.now();
  const prev = lastWriteAt;
  lastWriteAt = now;
  if (now - prev > 16) {
    queueMicrotask(flushWrites);
  } else {
    requestAnimationFrame(flushWrites);
  }
}

function queueInput(data: string) {
  if (!data || !termId.value) return;
  inputQueue += data;
  if (inputBusy || inputScheduled) return;
  inputScheduled = true;
  queueMicrotask(() => {
    inputScheduled = false;
    if (!inputBusy && inputQueue) {
      void pumpInput();
    }
  });
}

async function pumpInput() {
  const id = termId.value;
  if (!id) return;
  inputBusy = true;
  let retries = 0;
  try {
    for (;;) {
      const data = inputQueue;
      if (!data) break;
      inputQueue = "";
      try {
        await api.termWrite(id, data);
        retries = 0;
      } catch {
        if (exited.value || !term || termId.value !== id || retries >= 2) {
          inputQueue = "";
          break;
        }
        retries += 1;
        inputQueue = data + inputQueue;
        await new Promise((resolve) => window.setTimeout(resolve, 16));
      }
    }
  } finally {
    inputBusy = false;
    if (inputQueue && term && termId.value === id) {
      void pumpInput();
    }
  }
}

async function openLink(target: string, cwd: string) {
  try {
    if (openWorkspaceFile(target, cwd)) return;
    if (!inApp && /^https?:\/\//i.test(target)) {
      window.open(target, "_blank", "noopener");
      return;
    }
    await api.openLink(target, cwd);
  } catch (e) {
    message.error(e instanceof Error ? e.message : String(e));
  }
}

const linkPattern = /(?:https?:\/\/|file:\/\/)[^\s"'<>]+|(?:~|\.{1,2})?\/[^\s"'<>]+(?::\d+(?::\d+)?)?/g;

function terminalLinks(instance: Terminal, cwd: string): ILinkProvider {
  return {
    provideLinks(y, callback) {
      const line = instance.buffer.active.getLine(y - 1);
      if (!line) {
        callback(undefined);
        return;
      }
      const text = line.translateToString(true);
      const links: ILink[] = [];
      linkPattern.lastIndex = 0;
      let match: RegExpExecArray | null;
      while ((match = linkPattern.exec(text))) {
        const value = match[0].replace(/[),.;:!?]+$/, "");
        if (!value) continue;
        const start = match.index;
        links.push({
          range: { start: { x: start + 1, y }, end: { x: start + value.length, y } },
          text: value,
          activate: (event, target) => {
            if (event.button !== 0) return;
            event.preventDefault();
            void openLink(target, cwd);
          },
        });
      }
      callback(links.length ? links : undefined);
    },
  };
}

function patchXtermFastTyping(instance: Terminal) {
  const core = (instance as unknown as {
    _core?: {
      _keyDown?: (ev: KeyboardEvent) => boolean;
      _keyPress?: (ev: KeyboardEvent) => boolean;
      _inputEvent?: (ev: InputEvent) => boolean;
      _keyDownSeen?: boolean;
      _keyDownHandled?: boolean;
      _keyPressHandled?: boolean;
      _unprocessedDeadKey?: boolean;
      _compositionHelper?: { _isComposing?: boolean; _isSendingComposition?: boolean };
      optionsService?: { rawOptions?: { screenReaderMode?: boolean } };
      coreService?: { triggerDataEvent: (data: string, wasFromUserInput?: boolean) => void };
      textarea?: HTMLTextAreaElement;
      cancel?: (ev: Event, force?: boolean) => boolean;
    };
  })._core;
  if (!core || typeof core._inputEvent !== "function") return;

  const MODIFIER_KEYS = new Set(["Shift", "Control", "Alt", "Meta", "CapsLock"]);

  if (typeof core._keyDown === "function") {
    const origKeyDown = core._keyDown.bind(core);
    core._keyDown = (ev: KeyboardEvent) => {
      const res = origKeyDown(ev);
      if (MODIFIER_KEYS.has(ev.key)) {
        core._keyDownSeen = false;
      }
      return res;
    };
  }

  if (typeof core._keyPress === "function") {
    const origKeyPress = core._keyPress.bind(core);
    core._keyPress = (ev: KeyboardEvent) => {
      const res = origKeyPress(ev);
      if (core._keyPressHandled) {
        queueMicrotask(() => {
          core._keyPressHandled = false;
        });
      }
      return res;
    };
  }

  const origInputEvent = core._inputEvent.bind(core);
  core._inputEvent = (ev: InputEvent) => {
    const comp = core._compositionHelper;
    const isComposing = Boolean(ev.isComposing || comp?._isComposing || comp?._isSendingComposition);
    const screenReader = Boolean(core.optionsService?.rawOptions?.screenReaderMode);
    if (ev.data && ev.inputType === "insertText" && !isComposing && !screenReader) {
      if (core._keyPressHandled || core._keyDownHandled) {
        return false;
      }
      core._unprocessedDeadKey = false;
      core.coreService?.triggerDataEvent(ev.data, true);
      if (core.textarea) {
        core.textarea.value = "";
      }
      core.cancel?.(ev);
      return true;
    }
    return origInputEvent(ev);
  };
}

function fitTerminal(force = false) {
  if (!props.visible || !term || !fit) return;
  const stage = stageRef.value;
  let w = 0;
  let h = 0;
  if (stage) {
    w = stage.clientWidth;
    h = stage.clientHeight;
    if (w <= 0 || h <= 0) return;
    if (!force && w === lastStageW && h === lastStageH) return;
  }
  try {
    const dims = fit.proposeDimensions();
    if (!dims || !Number.isFinite(dims.cols) || !Number.isFinite(dims.rows)) return;
    fit.fit();
    if (stage) {
      lastStageW = w;
      lastStageH = h;
    }
  } catch {
    /* ignore while hidden or zero-sized */
  }
}

function scheduleFit() {
  if (fitTimer !== null) window.clearTimeout(fitTimer);
  fitTimer = window.setTimeout(() => {
    fitTimer = null;
    fitTerminal(false);
  }, 60);
}

function teardownInstance() {
  const prevId = termId.value;
  termId.value = "";
  if (term) {
    term.dispose();
    term = null;
  }
  fit = null;
  pendingChunks = [];
  writeQueue = [];
  writeScheduled = false;
  inputQueue = "";
  inputScheduled = false;
  if (prevId) {
    void api.termClose(prevId).catch(() => {});
  }
}

function mountXterm() {
  if (term || !mountRef.value) return;
  const cfg = terminalConfig.value;
  const instance = new Terminal({
    fontFamily: cfg.fontFamily,
    fontSize: cfg.fontSize,
    lineHeight: cfg.lineHeight,
    cursorBlink: cfg.cursorBlink,
    cursorStyle: cfg.cursorStyle,
    scrollback: cfg.scrollback,
    allowProposedApi: false,
    theme: termTheme(isDark.value, themeBackground.value === "solid"),
  });
  const fitAddon = new FitAddon();
  instance.loadAddon(fitAddon);
  instance.open(mountRef.value);
  if (instance.textarea) {
    instance.textarea.setAttribute("autocorrect", "off");
    instance.textarea.setAttribute("autocapitalize", "off");
    instance.textarea.setAttribute("autocomplete", "off");
    instance.textarea.setAttribute("spellcheck", "false");
    instance.textarea.spellcheck = false;
  }

  instance.onData((data) => queueInput(data));
  instance.onBinary((data) => queueInput(data));
  instance.onResize(({ cols, rows }) => {
    if (termId.value) {
      void api.termResize(termId.value, cols, rows).catch(() => {});
    }
  });
  instance.registerLinkProvider(terminalLinks(instance, activeCwd.value || props.cwd));

  patchXtermFastTyping(instance);

  term = instance;
  fit = fitAddon;

  if (pendingChunks.length) {
    for (const chunk of pendingChunks) instance.write(chunk);
    pendingChunks = [];
  }

  requestAnimationFrame(() => fitTerminal(true));
  void document.fonts?.ready?.then(() => fitTerminal(true));
}

async function startTerminal() {
  if (creating.value || disposed) return;
  creating.value = true;
  createError.value = "";
  exited.value = false;
  exitCode.value = null;
  try {
    const targetCwd = props.cwd;
    const info = await api.termCreate(targetCwd, 80, 24);
    if (disposed) {
      void api.termClose(info.id).catch(() => {});
      return;
    }
    const dir = info.cwd || targetCwd;
    termId.value = info.id;
    activeCwd.value = dir;
    shellName.value = info.shell || "";
    const title = folderLabelFor(dir, info.shell || "终端");
    emit("ready", { title, cwd: dir, shell: info.shell });
    await nextTick();
    mountXterm();
    requestAnimationFrame(() => {
      fitTerminal(true);
      if (props.visible) term?.focus();
    });
  } catch (e) {
    createError.value = e instanceof Error ? e.message : String(e);
    message.error(createError.value);
  } finally {
    creating.value = false;
  }
}

async function restartTerminal() {
  teardownInstance();
  await startTerminal();
}

function clearTerminal() {
  term?.clear();
  term?.focus();
}

function openTerminalSettings() {
  store.settingsTab = "terminal";
  store.settingsOpen = true;
}

watch(
  () => props.visible,
  async (vis) => {
    if (!vis) return;
    if (!termId.value && !creating.value && !createError.value) {
      await startTerminal();
      return;
    }
    await nextTick();
    requestAnimationFrame(() => {
      fitTerminal(true);
      term?.focus();
    });
    window.setTimeout(() => fitTerminal(true), 260);
  },
);

watch([isDark, themeBackground], ([dark, bg]) => {
  if (term) {
    term.options.theme = termTheme(dark, bg === "solid");
  }
});

watch(terminalConfig, (cfg) => {
  if (!term) return;
  const metricsChanged =
    term.options.fontFamily !== cfg.fontFamily ||
    term.options.fontSize !== cfg.fontSize ||
    term.options.lineHeight !== cfg.lineHeight;
  term.options.fontFamily = cfg.fontFamily;
  term.options.fontSize = cfg.fontSize;
  term.options.lineHeight = cfg.lineHeight;
  term.options.cursorStyle = cfg.cursorStyle;
  term.options.cursorBlink = cfg.cursorBlink;
  term.options.scrollback = cfg.scrollback;
  if (metricsChanged) {
    term.clearTextureAtlas?.();
    requestAnimationFrame(() => fitTerminal(true));
    void document.fonts?.ready?.then(() => fitTerminal(true));
  }
});

onMounted(() => {
  offOut = onTermOut((id, b64) => {
    if (id === termId.value) queueWrite(decodeBase64(b64));
  });
  offExit = onTermExit((id, code) => {
    if (id !== termId.value) return;
    exited.value = true;
    exitCode.value = code;
    flushWrites();
    term?.writeln(`\r\n\x1b[90m[进程已退出，状态码 ${code}]\x1b[0m`);
    emit("exit", code);
  });
  if (stageRef.value && typeof ResizeObserver !== "undefined") {
    ro = new ResizeObserver(() => scheduleFit());
    ro.observe(stageRef.value);
  }
  void startTerminal();
});

onBeforeUnmount(() => {
  disposed = true;
  offOut?.();
  offExit?.();
  ro?.disconnect();
  if (fitTimer !== null) window.clearTimeout(fitTimer);
  teardownInstance();
});

defineExpose({ clearTerminal, restartTerminal });
</script>

<template>
  <div class="flex flex-col h-full min-h-0">
    <!-- Subtle single-line cwd & actions bar -->
    <div class="flex-none h-[30px] flex items-center justify-between gap-2 px-2.5 border-0 border-b border-solid border-line bg-surface-2 text-[11px] text-ink-3 select-none">
      <div class="flex items-center gap-1.5 min-w-0">
        <span
          class="w-[6px] h-[6px] rounded-full flex-none"
          :class="exited ? 'bg-ink-3 opacity-60' : 'bg-ok'"
          :title="exited ? `已退出 (${exitCode ?? 0})` : '运行中'"
        />
        <span class="font-mono truncate" :title="displayCwd">{{ displayCwd }}</span>
        <span v-if="shellName" class="text-[10px] opacity-65 flex-none font-mono">{{ shellName }}</span>
      </div>
      <div class="inline-flex items-center gap-[2px] flex-none">
        <Tooltip v-if="exited" title="重启终端" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="inline-grid place-items-center w-[22px] h-[22px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
            @click="restartTerminal"
          >
            <ReloadOutlined />
          </button>
        </Tooltip>
        <Tooltip title="清屏" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="inline-grid place-items-center w-[22px] h-[22px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:not-disabled:bg-hover hover:not-disabled:text-ink disabled:opacity-40 disabled:cursor-not-allowed"
            :disabled="!termId"
            @click="clearTerminal"
          >
            <ClearOutlined />
          </button>
        </Tooltip>
        <Tooltip title="终端设置" :mouse-enter-delay="0.35">
          <button
            type="button"
            class="inline-grid place-items-center w-[22px] h-[22px] border-0 p-0 rounded-[5px] bg-transparent text-ink-3 cursor-pointer text-[11.5px] transition-colors duration-120 hover:bg-hover hover:text-ink"
            @click="openTerminalSettings"
          >
            <SettingOutlined />
          </button>
        </Tooltip>
      </div>
    </div>

    <div ref="stageRef" class="flex-1 min-h-0 relative bg-term overflow-hidden">
      <div ref="mountRef" class="xc-term-mount absolute inset-x-2 inset-y-[6px]" />
      <div
        v-if="createError && !creating"
        class="absolute inset-0 flex flex-col items-center justify-center gap-2.5 text-[12px] text-err p-6 text-center bg-term"
      >
        <span>{{ createError }}</span>
        <button
          type="button"
          class="inline-flex items-center gap-1.5 h-7 px-3 rounded-[8px] border border-solid border-line-strong bg-surface text-ink text-[12px] cursor-pointer transition-colors duration-120 hover:bg-surface-strong"
          @click="restartTerminal"
        >
          <ReloadOutlined /> 重试
        </button>
      </div>
    </div>
  </div>
</template>
