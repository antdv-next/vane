import { describe, expect, it, vi } from "vitest";
import type { Terminal } from "@xterm/xterm";
import { patchXtermFastTyping, type XtermCoreLike } from "./terminalInput";

/**
 * Builds a minimal mock of xterm.js 6.0.0's CoreBrowserTerminal input pipeline
 * so we can reproduce the exact keydown -> keypress -> microtask -> input -> keyup
 * sequence observed on Windows WebView2 (Chromium) and macOS WKWebView.
 */
function createMockTerminal(opts?: { screenReaderMode?: boolean }) {
  const emitted: string[] = [];
  const textarea = { value: "" } as HTMLTextAreaElement;

  const core: XtermCoreLike & { _keyUp: (ev: KeyboardEvent) => void } = {
    _keyDownSeen: false,
    _keyDownHandled: false,
    _keyPressHandled: false,
    _unprocessedDeadKey: false,
    _compositionHelper: { _isComposing: false, _isSendingComposition: false },
    optionsService: { rawOptions: { screenReaderMode: opts?.screenReaderMode ?? false } },
    coreService: {
      triggerDataEvent(data: string) {
        emitted.push(data);
      },
    },
    textarea,
    cancel: vi.fn((ev: Event, force?: boolean) => {
      if (force) {
        ev.preventDefault?.();
        ev.stopPropagation?.();
        return false;
      }
      return true;
    }),
    _keyDown(ev: KeyboardEvent) {
      this._keyDownHandled = false;
      this._keyDownSeen = true;
      // IME Process key (keyCode=229): CompositionHelper returns false.
      if (ev.keyCode === 229 || ev.key === "Process") {
        return false;
      }
      // Mirror xterm.js 6.0.0: uppercase A-Z (65..90) and space (keyCode < 48)
      // are skipped in _keyDown so _keyPress handles them.
      if (
        ev.key &&
        !ev.ctrlKey &&
        !ev.altKey &&
        !ev.metaKey &&
        ev.key.length === 1 &&
        ev.key.charCodeAt(0) >= 65 &&
        ev.key.charCodeAt(0) <= 90
      ) {
        return true;
      }
      if (ev.key && !ev.ctrlKey && !ev.altKey && !ev.metaKey && ev.keyCode >= 48 && ev.key.length === 1) {
        this.coreService?.triggerDataEvent(ev.key, true);
        if (!this.optionsService?.rawOptions?.screenReaderMode) {
          this.cancel?.(ev, true);
        } else {
          this._keyDownHandled = true;
        }
        return false;
      }
      return true;
    },
    _keyPress(ev: KeyboardEvent) {
      this._keyPressHandled = false;
      if (this._keyDownHandled) return false;
      // Mirror xterm.js: cancel(ev) without force does NOT preventDefault when cancelEvents is false.
      this.cancel?.(ev);
      const code = ev.charCode || ev.which || ev.keyCode;
      if (!code) return false;
      this.coreService?.triggerDataEvent(String.fromCharCode(code), true);
      this._keyPressHandled = true;
      this._unprocessedDeadKey = false;
      return false;
    },
    _inputEvent(ev: InputEvent) {
      if (
        ev.data &&
        ev.inputType === "insertText" &&
        (!ev.composed || !this._keyDownSeen) &&
        !this.optionsService?.rawOptions?.screenReaderMode
      ) {
        if (this._keyPressHandled) return false;
        this._unprocessedDeadKey = false;
        this.coreService?.triggerDataEvent(ev.data, true);
        this.cancel?.(ev);
        return true;
      }
      return false;
    },
    _keyUp() {
      this._keyDownSeen = false;
      this._keyPressHandled = false;
    },
  };

  const term = { _core: core } as unknown as Terminal;
  patchXtermFastTyping(term);
  return { core, emitted, textarea };
}

function keyEv(init: Partial<KeyboardEvent>): KeyboardEvent & { defaultPrevented: boolean } {
  const ev = {
    key: "",
    keyCode: 0,
    charCode: 0,
    which: 0,
    shiftKey: false,
    ctrlKey: false,
    altKey: false,
    metaKey: false,
    defaultPrevented: false,
    preventDefault() {
      this.defaultPrevented = true;
    },
    stopPropagation() {},
    ...init,
  };
  return ev as unknown as KeyboardEvent & { defaultPrevented: boolean };
}

function inputEv(data: string, init?: Partial<InputEvent>): InputEvent {
  return {
    data,
    inputType: "insertText",
    isComposing: false,
    composed: true,
    preventDefault() {},
    stopPropagation() {},
    ...init,
  } as unknown as InputEvent;
}

const flushMicrotasks = () => Promise.resolve().then(() => Promise.resolve());

describe("patchXtermFastTyping", () => {
  it("does not duplicate uppercase letters with CapsLock even when input fires after a microtask checkpoint", async () => {
    const { core, emitted, textarea } = createMockTerminal();

    const kd = keyEv({ key: "D", keyCode: 68 });
    core._keyDown!(kd);
    expect(kd.defaultPrevented).toBe(false);

    const kp = keyEv({ key: "D", charCode: 68, keyCode: 68, which: 68 });
    core._keyPress!(kp);
    expect(kp.defaultPrevented).toBe(true);

    // Simulate Chromium/WebView2 microtask checkpoint between keypress and input.
    await flushMicrotasks();

    // Even if a WebView still dispatches a follow-up insertText input event,
    // it must be ignored rather than emitting a second "D".
    textarea.value = "D";
    core._inputEvent!(inputEv("D"));

    core._keyUp(keyEv({ key: "D", keyCode: 68 }));

    expect(emitted).toEqual(["D"]);
    expect(textarea.value).toBe("");
  });

  it("does not duplicate Shift+letter uppercase input across rapid consecutive keys", async () => {
    const { core, emitted } = createMockTerminal();

    core._keyDown!(keyEv({ key: "Shift", keyCode: 16, shiftKey: true }));

    for (const ch of ["A", "B", "C"]) {
      const code = ch.charCodeAt(0);
      core._keyDown!(keyEv({ key: ch, keyCode: code, shiftKey: true }));
      const kp = keyEv({ key: ch, charCode: code, keyCode: code, which: code, shiftKey: true });
      core._keyPress!(kp);
      expect(kp.defaultPrevented).toBe(true);
      await flushMicrotasks();
      core._inputEvent!(inputEv(ch));
    }

    core._keyUp(keyEv({ key: "Shift", keyCode: 16 }));
    expect(emitted).toEqual(["A", "B", "C"]);
  });

  it("does not duplicate Space key handled via keypress", async () => {
    const { core, emitted } = createMockTerminal();

    core._keyDown!(keyEv({ key: " ", keyCode: 32 }));
    const kp = keyEv({ key: " ", charCode: 32, keyCode: 32, which: 32 });
    core._keyPress!(kp);
    expect(kp.defaultPrevented).toBe(true);
    await flushMicrotasks();
    core._inputEvent!(inputEv(" "));
    core._keyUp(keyEv({ key: " ", keyCode: 32 }));

    expect(emitted).toEqual([" "]);
  });

  it("preserves fast overlapping IME keyCode=229 English typing right after an uppercase key without keyup", async () => {
    const { core, emitted } = createMockTerminal();

    // Uppercase "D" via keypress, user hasn't released the key yet (no keyup).
    core._keyDown!(keyEv({ key: "D", keyCode: 68 }));
    core._keyPress!(keyEv({ key: "D", charCode: 68, keyCode: 68, which: 68 }));

    // Overlapping next key arrives via IME (keyCode=229) + insertText.
    core._keyDown!(keyEv({ key: "Process", keyCode: 229 }));
    core._inputEvent!(inputEv("a"));

    expect(emitted).toEqual(["D", "a"]);
  });

  it("keeps lowercase direct keydown typing working", () => {
    const { core, emitted } = createMockTerminal();

    const kd = keyEv({ key: "d", keyCode: 68 });
    core._keyDown!(kd);
    expect(kd.defaultPrevented).toBe(true);
    expect(emitted).toEqual(["d"]);
  });

  it("does not intercept active IME composition input events", () => {
    const { core, emitted } = createMockTerminal();
    core._keyDown!(keyEv({ key: "Process", keyCode: 229 }));
    core._compositionHelper!._isComposing = true;

    core._inputEvent!(inputEv("你", { inputType: "insertCompositionText", isComposing: true }));
    expect(emitted).toEqual([]);
  });

  it("does not preventDefault in screenReaderMode", () => {
    const { core, emitted } = createMockTerminal({ screenReaderMode: true });

    core._keyDown!(keyEv({ key: "D", keyCode: 68 }));
    const kp = keyEv({ key: "D", charCode: 68, keyCode: 68, which: 68 });
    core._keyPress!(kp);
    expect(kp.defaultPrevented).toBe(false);
    expect(emitted).toEqual(["D"]);
  });

  it("does not swallow later non-keyboard insertText input if keyup was missed after focus loss", () => {
    vi.useFakeTimers();
    try {
      const { core, emitted } = createMockTerminal();

      // Press "D", preventDefault suppressed follow-up input, and focus was lost before keyup.
      core._keyDown!(keyEv({ key: "D", keyCode: 68 }));
      core._keyPress!(keyEv({ key: "D", charCode: 68, keyCode: 68, which: 68 }));

      // Later, dictation or an emoji picker emits insertText directly without keydown.
      vi.advanceTimersByTime(100);
      core._inputEvent!(inputEv("🚀"));

      expect(emitted).toEqual(["D", "🚀"]);
    } finally {
      vi.useRealTimers();
    }
  });
});
