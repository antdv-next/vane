import type { Terminal } from "@xterm/xterm";

/** The private xterm.js 6.0.0 core members this workaround touches. */
export interface XtermTypingCore {
  _keyDown?: (ev: KeyboardEvent) => boolean | undefined;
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
  cancel?: (ev: Event, force?: boolean) => boolean | undefined;
}

const MODIFIER_KEYS = new Set(["Shift", "Control", "Alt", "Meta", "CapsLock"]);

/**
 * Works around xterm.js 6.0.0's `_keyDownSeen` gate bug on macOS WKWebView/Safari
 * (xtermjs/xterm.js#5887 & #5374): during rapid overlapping keystrokes or with
 * IMEs that report keyCode=229 even in English mode (e.g. Doubao / Baidu / macOS IME),
 * `input` (insertText) fires while `_keyDownSeen` is still true from the previous
 * key or a held modifier, causing xterm's `_inputEvent` to drop the character and
 * `CompositionHelper._handleAnyTextareaChanges` to see an empty diff.
 *
 * `_keyPressHandled` must stay set until the `input` event of the same keystroke:
 * xterm deliberately leaves A–Z to `keypress` (macOS caps-lock hack), and the
 * browser then fires `input` for that same character, so clearing the flag any
 * earlier (e.g. in a microtask, which runs between the two events) sends every
 * upper-case letter twice. Clear it when the next key goes down instead, so a
 * stale flag never swallows the next keystroke's `input`.
 */
export function patchXtermFastTyping(term: Terminal) {
  const core = (term as unknown as { _core?: XtermTypingCore })._core;
  if (!core || typeof core._inputEvent !== "function") return;

  if (typeof core._keyDown === "function") {
    const origKeyDown = core._keyDown.bind(core);
    core._keyDown = (ev: KeyboardEvent) => {
      core._keyPressHandled = false;
      const res = origKeyDown(ev);
      if (MODIFIER_KEYS.has(ev.key)) {
        core._keyDownSeen = false;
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
