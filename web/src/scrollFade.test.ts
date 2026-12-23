import { afterEach, describe, expect, it } from "vitest";
import { attachScrollFadeFallback } from "./scrollFade";

class FakeClassList {
  private set = new Set<string>();
  toggle(token: string, force?: boolean) {
    if (force === undefined) {
      if (this.set.has(token)) this.set.delete(token);
      else this.set.add(token);
      return this.set.has(token);
    }
    if (force) this.set.add(token);
    else this.set.delete(token);
    return force;
  }
  remove(...tokens: string[]) {
    for (const t of tokens) this.set.delete(t);
  }
  has(token: string) {
    return this.set.has(token);
  }
}

class FakeElement {
  className = "";
  attrs: Record<string, string> = {};
  children: FakeElement[] = [];
  parent: FakeElement | null = null;
  classList = new FakeClassList();
  setAttribute(k: string, v: string) {
    this.attrs[k] = v;
  }
  prepend(node: FakeElement) {
    node.parent = this;
    this.children.unshift(node);
  }
  append(node: FakeElement) {
    node.parent = this;
    this.children.push(node);
  }
  remove() {
    if (!this.parent) return;
    this.parent.children = this.parent.children.filter((c) => c !== this);
    this.parent = null;
  }
}

const origCSS = globalThis.CSS;
const origDocument = globalThis.document;
const origIO = globalThis.IntersectionObserver;

afterEach(() => {
  globalThis.CSS = origCSS;
  globalThis.document = origDocument;
  globalThis.IntersectionObserver = origIO;
});

describe("attachScrollFadeFallback", () => {
  it("does nothing when CSS scroll-driven animations are supported", () => {
    globalThis.CSS = { supports: () => true } as unknown as typeof CSS;
    let observed = 0;
    globalThis.IntersectionObserver = class {
      observe() {
        observed++;
      }
      disconnect() {}
    } as unknown as typeof IntersectionObserver;
    globalThis.document = { createElement: () => new FakeElement() } as unknown as Document;

    const host = new FakeElement();
    const cleanup = attachScrollFadeFallback(host as unknown as HTMLElement);
    expect(host.children.length).toBe(0);
    expect(observed).toBe(0);
    cleanup();
  });

  it("inserts edge sentinels, toggles fade classes, and cleans up when scroll-driven animations are unsupported", () => {
    globalThis.CSS = { supports: () => false } as unknown as typeof CSS;
    let callback: ((entries: Array<{ target: unknown; isIntersecting: boolean }>) => void) | null = null;
    let disconnected = false;
    const observed: unknown[] = [];

    globalThis.IntersectionObserver = class {
      constructor(cb: (entries: Array<{ target: unknown; isIntersecting: boolean }>) => void) {
        callback = cb;
      }
      observe(target: unknown) {
        observed.push(target);
      }
      disconnect() {
        disconnected = true;
      }
    } as unknown as typeof IntersectionObserver;
    globalThis.document = { createElement: () => new FakeElement() } as unknown as Document;

    const host = new FakeElement();
    const content = new FakeElement();
    host.append(content);

    const cleanup = attachScrollFadeFallback(host as unknown as HTMLElement);
    expect(host.children.length).toBe(3);
    const start = host.children[0];
    const end = host.children[2];
    expect(start.attrs["aria-hidden"]).toBe("true");
    expect(end.attrs["aria-hidden"]).toBe("true");
    expect(observed).toEqual([start, end]);

    // At top with overflow below: only bottom fade shows
    callback!([
      { target: start, isIntersecting: true },
      { target: end, isIntersecting: false },
    ]);
    expect(host.classList.has("xc-scroll-more-start")).toBe(false);
    expect(host.classList.has("xc-scroll-more-end")).toBe(true);

    // Scrolled to middle: both fades show
    callback!([
      { target: start, isIntersecting: false },
      { target: end, isIntersecting: false },
    ]);
    expect(host.classList.has("xc-scroll-more-start")).toBe(true);
    expect(host.classList.has("xc-scroll-more-end")).toBe(true);

    // Scrolled to bottom: only top fade shows
    callback!([
      { target: start, isIntersecting: false },
      { target: end, isIntersecting: true },
    ]);
    expect(host.classList.has("xc-scroll-more-start")).toBe(true);
    expect(host.classList.has("xc-scroll-more-end")).toBe(false);

    cleanup();
    expect(disconnected).toBe(true);
    expect(host.children).toEqual([content]);
    expect(host.classList.has("xc-scroll-more-start")).toBe(false);
    expect(host.classList.has("xc-scroll-more-end")).toBe(false);
  });
});
