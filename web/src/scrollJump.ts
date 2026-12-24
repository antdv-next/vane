/** Detects Safari / macOS WKWebView (WebKit engine, excluding Chromium/Firefox). */
export function isWebKitEngine(ua?: string): boolean {
  const agent = ua ?? (typeof navigator !== "undefined" ? navigator.userAgent || "" : "");
  return /AppleWebKit/i.test(agent) && !/Chrome|Chromium|Edg|OPR|Firefox/i.test(agent);
}

/** Resolves programmatic scroll behavior: disables native smooth scroll on WebKit to avoid blank-tile compositor bugs. */
export function resolveJumpBehavior(smooth = true, ua?: string): ScrollBehavior {
  if (!smooth || isWebKitEngine(ua)) return "auto";
  const reduced =
    typeof window !== "undefined" && (window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false);
  return reduced ? "auto" : "smooth";
}

/**
 * Forces WebKit's compositing layer tree to commit tiles at the current scroll offset
 * without mutating `overflowY` or firing extra `scroll` events.
 */
export function nudgeWebKitPaint(vp: HTMLElement, content?: HTMLElement | null, ua?: string): void {
  if (!isWebKitEngine(ua)) return;
  void vp.offsetHeight;
  const target = content ?? (vp.firstElementChild as HTMLElement | null);
  if (!target) return;
  const prev = target.style.transform;
  target.style.transform = "translateZ(0)";
  void target.offsetHeight;
  if (typeof requestAnimationFrame === "function") {
    requestAnimationFrame(() => {
      if (target.isConnected && target.style.transform === "translateZ(0)") {
        target.style.transform = prev;
      }
    });
  } else {
    target.style.transform = prev;
  }
}

/** Clamps and applies a programmatic vertical scroll to `vp`, with WebKit paint recovery. */
export function applyViewportScroll(
  vp: HTMLElement,
  targetTop: number,
  options: { smooth?: boolean; content?: HTMLElement | null; ua?: string } = {},
): ScrollBehavior {
  const maxTop = Math.max(0, vp.scrollHeight - vp.clientHeight);
  const clamped = Math.round(Math.min(maxTop, Math.max(0, targetTop)));
  const behavior = resolveJumpBehavior(options.smooth ?? true, options.ua);
  if (behavior === "auto") {
    vp.scrollTop = clamped;
    nudgeWebKitPaint(vp, options.content, options.ua);
  } else {
    vp.scrollTo({ top: clamped, behavior: "smooth" });
  }
  return behavior;
}
