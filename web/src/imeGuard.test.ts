import { describe, expect, it, vi } from "vitest";
import { createImeGuard, handleImeKeydownForSender } from "./imeGuard";

describe("createImeGuard & handleImeKeydownForSender", () => {
  it("blocks macOS WebKit trailing Backspace after deleting the last composing character, then allows the next Backspace", () => {
    let t = 1000;
    const guard = createImeGuard(() => t);

    guard.onCompositionStart();
    // Mid-composition Backspace: bypass Sender synthetic deletion, but do NOT preventDefault so IME deletes pinyin.
    const midPrevent = vi.fn();
    const midEv = { key: "Backspace", isComposing: true, keyCode: 229, preventDefault: midPrevent };
    expect(handleImeKeydownForSender(midEv, guard.consumeKeydown(midEv))).toBe(false);
    expect(midPrevent).not.toHaveBeenCalled();

    // Deleting the last pinyin letter on macOS WKWebView: compositionend fires BEFORE keydown(Backspace, isComposing=false).
    guard.onCompositionEnd();
    t += 3;
    const trailingPrevent = vi.fn();
    const trailingEv = { key: "Backspace", isComposing: false, keyCode: 229, preventDefault: trailingPrevent };
    const trailingState = guard.consumeKeydown(trailingEv);
    expect(trailingState).toEqual({ active: true, postComposition: true });
    expect(handleImeKeydownForSender(trailingEv, trailingState)).toBe(false);
    expect(trailingPrevent).toHaveBeenCalledTimes(1);

    // Subsequent real Backspace right away deletes the committed character normally.
    t += 20;
    const realPrevent = vi.fn();
    const realEv = { key: "Backspace", isComposing: false, keyCode: 8, preventDefault: realPrevent };
    const realState = guard.consumeKeydown(realEv);
    expect(realState).toEqual({ active: false, postComposition: false });
    expect(handleImeKeydownForSender(realEv, realState)).toBeUndefined();
    expect(realPrevent).not.toHaveBeenCalled();
  });

  it("blocks macOS WebKit trailing Enter on IME confirm, then allows immediate follow-up Enter to send", () => {
    let t = 2000;
    const guard = createImeGuard(() => t);

    guard.onCompositionStart();
    guard.onCompositionEnd();
    t += 4;
    const confirmPrevent = vi.fn();
    const confirmEv = { key: "Enter", isComposing: false, keyCode: 13, preventDefault: confirmPrevent };
    const confirmState = guard.consumeKeydown(confirmEv);
    expect(confirmState).toEqual({ active: true, postComposition: true });
    expect(handleImeKeydownForSender(confirmEv, confirmState)).toBe(false);
    expect(confirmPrevent).toHaveBeenCalledTimes(1);

    // Second Enter right after confirming IME should send immediately without waiting 100ms.
    t += 25;
    const sendState = guard.consumeKeydown({ key: "Enter", isComposing: false, keyCode: 13 });
    expect(sendState).toEqual({ active: false, postComposition: false });
  });

  it("does not swallow fast Space-commit -> Enter-send after keyup or past 35ms", () => {
    let t = 3000;
    const guard = createImeGuard(() => t);

    // Space commits Chinese candidate, then Space keyup fires before Enter.
    guard.onCompositionStart();
    guard.onCompositionEnd();
    t += 15;
    guard.onKeyup();
    t += 10;
    expect(guard.consumeKeydown({ key: "Enter", isComposing: false, keyCode: 13 })).toEqual({
      active: false,
      postComposition: false,
    });

    // Even if Space keyup hasn't fired yet, 40ms later Enter is treated as a real send.
    guard.onCompositionStart();
    guard.onCompositionEnd();
    t += 40;
    expect(guard.consumeKeydown({ key: "Enter", isComposing: false, keyCode: 13 })).toEqual({
      active: false,
      postComposition: false,
    });
  });
});
