import { describe, expect, it, vi } from "vitest";
import { applyViewportScroll, isWebKitEngine, resolveJumpBehavior } from "./scrollJump";

const SAFARI_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15";
const WKW_UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)";
const CHROME_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
const EDGE_UA =
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0";
const FIREFOX_UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:132.0) Gecko/20100101 Firefox/132.0";

describe("scrollJump", () => {
  it("detects Safari and macOS WKWebView without matching Chromium or Firefox", () => {
    expect(isWebKitEngine(SAFARI_UA)).toBe(true);
    expect(isWebKitEngine(WKW_UA)).toBe(true);
    expect(isWebKitEngine(CHROME_UA)).toBe(false);
    expect(isWebKitEngine(EDGE_UA)).toBe(false);
    expect(isWebKitEngine(FIREFOX_UA)).toBe(false);
  });

  it("forces auto scroll behavior on WebKit and preserves smooth on Chromium", () => {
    expect(resolveJumpBehavior(true, WKW_UA)).toBe("auto");
    expect(resolveJumpBehavior(true, SAFARI_UA)).toBe("auto");
    expect(resolveJumpBehavior(true, CHROME_UA)).toBe("smooth");
    expect(resolveJumpBehavior(false, CHROME_UA)).toBe("auto");
  });

  it("clamps targetTop to integer bounds and nudges/restores content transform on WebKit", () => {
    const content = {
      isConnected: true,
      style: { transform: "scale(1)" },
    } as unknown as HTMLElement;
    const scrollTo = vi.fn();
    const vp = {
      scrollHeight: 1000,
      clientHeight: 400,
      scrollTop: 50,
      offsetHeight: 400,
      firstElementChild: content,
      scrollTo,
    } as unknown as HTMLElement;

    let rafCb: FrameRequestCallback | null = null;
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
      rafCb = cb;
      return 1;
    });
    try {
      expect(applyViewportScroll(vp, 9999.7, { smooth: true, content, ua: WKW_UA })).toBe("auto");
      expect(vp.scrollTop).toBe(600);
      expect(scrollTo).not.toHaveBeenCalled();
      expect(content.style.transform).toBe("translateZ(0)");
      expect(rafCb).not.toBeNull();
      rafCb!(16);
      expect(content.style.transform).toBe("scale(1)");

      expect(applyViewportScroll(vp, -42.3, { smooth: true, content, ua: WKW_UA })).toBe("auto");
      expect(vp.scrollTop).toBe(0);

      expect(applyViewportScroll(vp, 123.6, { smooth: true, content, ua: CHROME_UA })).toBe("smooth");
      expect(scrollTo).toHaveBeenCalledWith({ top: 124, behavior: "smooth" });
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
