export interface ImeKeyEventLike {
  key: string;
  isComposing?: boolean;
  keyCode?: number;
  preventDefault?: () => void;
}

export interface ImeKeydownState {
  /** True when the keydown belongs to an active or just-finished IME composition. */
  active: boolean;
  /**
   * True when composition has already ended (`compositionend` fired) and this
   * event is the trailing WebKit/macOS keydown for that same IME-ending key.
   */
  postComposition: boolean;
}

/**
 * macOS WKWebView / Safari dispatches `compositionend` synchronously inside
 * Cocoa `interpretKeyEvents:` right before the trailing `keydown` for Enter /
 * Backspace / Escape (typically 0–5ms apart). A tight 35ms single-use window
 * catches that trailing event without swallowing a fast Space -> Enter send.
 */
const POST_COMPOSITION_WINDOW_MS = 35;

export interface ImeGuard {
  onCompositionStart: () => void;
  onCompositionEnd: () => void;
  onKeyup: () => void;
  isComposing: (e: ImeKeyEventLike) => boolean;
  consumeKeydown: (e: ImeKeyEventLike) => ImeKeydownState;
  reset: () => void;
}

export function createImeGuard(now: () => number = () => performance.now()): ImeGuard {
  let composing = false;
  let postCompositionPending = false;
  let lastCompositionEndAt = 0;

  function withinPostWindow(): boolean {
    return postCompositionPending && now() - lastCompositionEndAt < POST_COMPOSITION_WINDOW_MS;
  }

  return {
    onCompositionStart() {
      composing = true;
      postCompositionPending = false;
    },
    onCompositionEnd() {
      composing = false;
      postCompositionPending = true;
      lastCompositionEndAt = now();
    },
    onKeyup() {
      // Any key release after compositionend confirms the IME-ending keystroke is over.
      if (!composing) {
        postCompositionPending = false;
      }
    },
    isComposing(e: ImeKeyEventLike): boolean {
      return composing || Boolean(e.isComposing) || e.keyCode === 229 || withinPostWindow();
    },
    consumeKeydown(e: ImeKeyEventLike): ImeKeydownState {
      if (composing || e.isComposing) {
        return { active: true, postComposition: false };
      }
      if (e.keyCode === 229) {
        postCompositionPending = false;
        return { active: true, postComposition: true };
      }
      if (withinPostWindow()) {
        postCompositionPending = false;
        return { active: true, postComposition: true };
      }
      postCompositionPending = false;
      return { active: false, postComposition: false };
    },
    reset() {
      composing = false;
      postCompositionPending = false;
      lastCompositionEndAt = 0;
    },
  };
}

/**
 * Handles a keydown event that belongs to an IME composition inside
 * `@antdv-next/x` Sender's ProseMirror slot editor.
 *
 * Returns `false` when Sender's internal keydown handler (including
 * `handleSyntheticDeletion` and `shouldSubmit`) must be bypassed.
 */
export function handleImeKeydownForSender(e: ImeKeyEventLike, state: ImeKeydownState): false | undefined {
  if (!state.active) return undefined;
  if (e.key === "Enter" || e.key === "Backspace" || e.key === "Delete") {
    // Only preventDefault on the trailing post-composition keydown: while
    // actively composing, the native IME itself needs the keystroke.
    if (state.postComposition) {
      e.preventDefault?.();
    }
    return false;
  }
  return undefined;
}
