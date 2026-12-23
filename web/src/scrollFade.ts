import type { Directive } from "vue";

const cleanups = new WeakMap<HTMLElement, () => void>();

function supportsScrollTimeline(): boolean {
  return typeof CSS !== "undefined" && typeof CSS.supports === "function" && CSS.supports("animation-timeline", "scroll(self block)");
}

/**
 * Fallback for engines without CSS scroll-driven animations (`animation-timeline: scroll()`).
 * Uses zero-layout-impact edge sentinels with an `IntersectionObserver` rooted on the scroller
 * to toggle `.xc-scroll-more-start` / `.xc-scroll-more-end`.
 */
export function attachScrollFadeFallback(el: HTMLElement): () => void {
  if (supportsScrollTimeline() || typeof IntersectionObserver === "undefined" || typeof document === "undefined") {
    return () => {};
  }

  const start = document.createElement("span");
  start.className = "xc-scroll-fade-sentinel xc-scroll-fade-sentinel-start";
  start.setAttribute("aria-hidden", "true");

  const end = document.createElement("span");
  end.className = "xc-scroll-fade-sentinel xc-scroll-fade-sentinel-end";
  end.setAttribute("aria-hidden", "true");

  el.prepend(start);
  el.append(end);

  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (entry.target === start) {
          el.classList.toggle("xc-scroll-more-start", !entry.isIntersecting);
        } else if (entry.target === end) {
          el.classList.toggle("xc-scroll-more-end", !entry.isIntersecting);
        }
      }
    },
    { root: el, rootMargin: "1px" },
  );

  observer.observe(start);
  observer.observe(end);

  return () => {
    observer.disconnect();
    start.remove();
    end.remove();
    el.classList.remove("xc-scroll-more-start", "xc-scroll-more-end");
  };
}

export const vScrollFade: Directive<HTMLElement> = {
  mounted(el) {
    cleanups.set(el, attachScrollFadeFallback(el));
  },
  unmounted(el) {
    cleanups.get(el)?.();
    cleanups.delete(el);
  },
};
