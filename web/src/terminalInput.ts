import type { Terminal } from "@xterm/xterm";

export interface XtermCoreLike {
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
}

const MODIFIER_KEYS = new Set(["Shift", "Control", "Alt", "Meta", "CapsLock"]);
/**
 * Maximum window (ms) in which a follow-up `input` (insertText) event can belong
 * to the preceding `keypress` of the same keystroke. Beyond this window, a lingering
 * `_keyPressHandled` (for example after losing focus before `keyup`) is stale and
 * must not swallow non-keyboard input such as dictation or emoji pickers.
 */
const KEYPRESS_INPUT_WINDOW_MS = 50;

/**
 * Works around xterm.js 6.0.0's `_keyDownSeen` gate bug on macOS WKWebView/Safari
 * (xtermjs/xterm.js#5887 & #5374): during rapid overlapping keystrokes or with
 * IMEs that report keyCode=229 even in English mode (e.g. Doubao / Baidu / macOS IME),
 * `input` (insertText) fires while `_keyDownSeen` is still true from the previous
 * key or a held modifier, causing xterm's `_inputEvent` to drop the character and
 * `CompositionHelper._handleAnyTextareaChanges` to see an empty diff.
 *
 * Meanwhile, xterm.js intentionally skips uppercase ASCII letters (`A`-`Z`, via
 * CapsLock or Shift) and space in `_keyDown` and lets `_keyPress` emit them
 * without calling `preventDefault()` (when `cancelEvents` is false). On
 * Chromium/WebView2 (Windows), a microtask checkpoint runs between `keypress`
 * and the follow-up `input` (insertText) event, so clearing `_keyPressHandled`
 * in a microtask caused uppercase letters to be emitted twice. Instead, we:
 * 1. Clear stale `_keyPressHandled` at the start of the next non-modifier `_keyDown`.
 * 2. Call `ev.preventDefault()` when `_keyPress` handled the key (outside screenReaderMode)
 *    so the browser does not also insert the character into the hidden textarea.
 * 3. Consume `_keyPressHandled` inside `_inputEvent` if a fallback `input` still fires
 *    within the same keystroke window.
 */
export function patchXtermFastTyping(term: Terminal) {
  const core = (term as unknown as { _core?: XtermCoreLike })._core;
  if (!core || typeof core._inputEvent !== "function") return;

  let lastKeyPressAt = 0;

  if (typeof core._keyDown === "function") {
    const origKeyDown = core._keyDown.bind(core);
    core._keyDown = (ev: KeyboardEvent) => {
      if (!MODIFIER_KEYS.has(ev.key)) {
        core._keyPressHandled = false;
        lastKeyPressAt = 0;
      }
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
      const comp = core._compositionHelper;
      const isComposing = Boolean(comp?._isComposing || comp?._isSendingComposition);
      const screenReader = Boolean(core.optionsService?.rawOptions?.screenReaderMode);
      if (core._keyPressHandled) {
        lastKeyPressAt = Date.now();
        if (!isComposing && !screenReader) {
          ev.preventDefault?.();
          if (core.textarea) {
            core.textarea.value = "";
          }
        }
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
      const recentKeyPress =
        Boolean(core._keyPressHandled) &&
        (lastKeyPressAt === 0 || Date.now() - lastKeyPressAt < KEYPRESS_INPUT_WINDOW_MS);
      if (recentKeyPress || core._keyDownHandled) {
        core._keyPressHandled = false;
        lastKeyPressAt = 0;
        if (core.textarea) {
          core.textarea.value = "";
        }
        return false;
      }
      core._keyPressHandled = false;
      lastKeyPressAt = 0;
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
