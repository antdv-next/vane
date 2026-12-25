export interface CaretVerticalBounds {
  top: number;
  bottom: number;
}

const CARET_SCROLL_PAD = 6;
const pendingFrames = new WeakMap<HTMLElement, number>();

/**
 * Computes the minimal new `scrollTop` that brings `[caretTop, caretBottom]`
 * inside `[boxTop + pad, boxBottom - pad]`, clamped to `[0, maxScrollTop]`.
 * Returns `scrollTop` unchanged when the caret is already visible.
 */
export function computeCaretScrollTop(
  scrollTop: number,
  clientHeight: number,
  scrollHeight: number,
  boxTop: number,
  boxBottom: number,
  caretTop: number,
  caretBottom: number,
  pad = CARET_SCROLL_PAD,
): number {
  const maxScroll = Math.max(0, scrollHeight - clientHeight);
  if (maxScroll <= 0) return 0;

  const effectivePad = Math.min(pad, Math.max(0, (boxBottom - boxTop) / 4));
  let next = scrollTop;
  if (caretBottom > boxBottom - effectivePad) {
    next = scrollTop + (caretBottom - (boxBottom - effectivePad));
  } else if (caretTop < boxTop + effectivePad) {
    next = scrollTop - (boxTop + effectivePad - caretTop);
  }
  return Math.max(0, Math.min(maxScroll, next));
}

function rectIfVisible(r: DOMRect | undefined): CaretVerticalBounds | null {
  if (!r) return null;
  if (r.height > 0 || r.top !== 0 || r.bottom !== 0) {
    return { top: r.top, bottom: r.bottom };
  }
  return null;
}

function measureTextCharBounds(node: Node, start: number, end: number): CaretVerticalBounds | null {
  const r = document.createRange();
  r.setStart(node, start);
  r.setEnd(node, end);
  return rectIfVisible(r.getClientRects()[0]) ?? rectIfVisible(r.getBoundingClientRect());
}

/**
 * Measures the viewport vertical bounds of the collapsed caret inside a
 * ProseMirror / contenteditable host. Handles WebKit & Chromium returning an
 * empty 0x0 rect for collapsed ranges placed right after a `<br>` hard break.
 */
function measureCaretVerticalBounds(
  focusNode: Node,
  focusOffset: number,
): CaretVerticalBounds | "end" | null {
  try {
    const r = document.createRange();
    r.setStart(focusNode, focusOffset);
    r.collapse(true);
    const direct = rectIfVisible(r.getClientRects()[0]) ?? rectIfVisible(r.getBoundingClientRect());
    if (direct) return direct;
  } catch {
    return null;
  }

  if (focusNode.nodeType === Node.TEXT_NODE) {
    const len = focusNode.textContent?.length ?? 0;
    if (focusOffset > 0 && focusOffset <= len) {
      return measureTextCharBounds(focusNode, focusOffset - 1, focusOffset);
    }
    if (len > 0) {
      return measureTextCharBounds(focusNode, 0, 1);
    }
    return null;
  }

  if (focusNode.nodeType === Node.ELEMENT_NODE) {
    const el = focusNode as Element;
    const count = el.childNodes.length;
    if (focusOffset < count) {
      const next = el.childNodes[focusOffset];
      if (next instanceof Element) {
        const rect = rectIfVisible(next.getBoundingClientRect());
        if (rect) return rect;
      } else if (next.nodeType === Node.TEXT_NODE && (next.textContent?.length ?? 0) > 0) {
        const rect = measureTextCharBounds(next, 0, 1);
        if (rect) return rect;
      }
    }
    if (focusOffset > 0 && focusOffset - 1 < count) {
      const prev = el.childNodes[focusOffset - 1];
      if (prev instanceof Element) {
        const rect = rectIfVisible(prev.getBoundingClientRect());
        if (rect) {
          if (prev.tagName === "BR" && rect.bottom > rect.top) {
            const lineH = rect.bottom - rect.top;
            return { top: rect.bottom, bottom: rect.bottom + lineH };
          }
          return rect;
        }
      } else if (prev.nodeType === Node.TEXT_NODE) {
        const len = prev.textContent?.length ?? 0;
        if (len > 0) {
          const rect = measureTextCharBounds(prev, len - 1, len);
          if (rect) return rect;
        }
      }
    }
    if (focusOffset >= count) {
      return "end";
    }
  }

  return null;
}

/**
 * Ensures the active caret inside an `@antdv-next/x` Sender slot-mode editor
 * (`.antd-sender-input-slot`) stays scrolled into view after programmatic
 * ProseMirror transactions (Enter hard-break, paste, slot insert, deletion).
 */
export function scrollSenderCaretIntoView(rootEl: HTMLElement | null | undefined) {
  if (!rootEl) return;
  const scroller = rootEl.matches(".antd-sender-input-slot")
    ? rootEl
    : rootEl.querySelector<HTMLElement>(".antd-sender-input-slot");
  if (!scroller || scroller.scrollHeight <= scroller.clientHeight + 1) return;

  const active = document.activeElement;
  if (!active || !scroller.contains(active)) return;

  const sel = window.getSelection();
  if (!sel || sel.rangeCount === 0 || !sel.focusNode || !scroller.contains(sel.focusNode)) return;

  const bounds = measureCaretVerticalBounds(sel.focusNode, sel.focusOffset);
  if (!bounds) return;

  if (bounds === "end") {
    scroller.scrollTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
    return;
  }

  const box = scroller.getBoundingClientRect();
  const next = computeCaretScrollTop(
    scroller.scrollTop,
    scroller.clientHeight,
    scroller.scrollHeight,
    box.top,
    box.bottom,
    bounds.top,
    bounds.bottom,
  );
  if (next !== scroller.scrollTop) {
    scroller.scrollTop = next;
  }
}

export function scheduleScrollSenderCaretIntoView(rootEl: HTMLElement | null | undefined) {
  if (!rootEl || typeof requestAnimationFrame !== "function") return;
  const prev = pendingFrames.get(rootEl);
  if (prev !== undefined) cancelAnimationFrame(prev);
  pendingFrames.set(
    rootEl,
    requestAnimationFrame(() => {
      pendingFrames.delete(rootEl);
      scrollSenderCaretIntoView(rootEl);
    }),
  );
}
