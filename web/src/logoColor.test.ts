import { describe, expect, it } from "vitest";
import {
  LOGO_COLOR_PRESETS,
  buildFaviconDataUrl,
  logoColorPresetOf,
  logoMarkColorOf,
  normalizeLogoColor,
} from "./logoColor";

describe("logoColor", () => {
  it("normalizes allowed site tints and maps default/white/invalid to empty string", () => {
    expect(normalizeLogoColor("")).toBe("");
    expect(normalizeLogoColor(undefined)).toBe("");
    expect(normalizeLogoColor("#ffffff")).toBe("");
    expect(normalizeLogoColor("#FFFFFF")).toBe("");
    expect(normalizeLogoColor(" #60A5FA ")).toBe("#60a5fa");
    expect(normalizeLogoColor("#34d399")).toBe("#34d399");
    expect(normalizeLogoColor("#fb7185")).toBe("#fb7185");
    expect(normalizeLogoColor("#000000")).toBe("");
    expect(normalizeLogoColor("not-a-color")).toBe("");
  });

  it("matches the 4 site presets and resolves mark fill + favicon SVG", () => {
    expect(LOGO_COLOR_PRESETS.map((p) => p.swatch)).toEqual(["#ffffff", "#60a5fa", "#34d399", "#fb7185"]);
    expect(logoColorPresetOf("").id).toBe("default");
    expect(logoColorPresetOf("#60a5fa").id).toBe("cobalt");
    expect(logoMarkColorOf("")).toBe("#ffffff");
    expect(logoMarkColorOf("#34d399")).toBe("#34d399");

    const url = buildFaviconDataUrl("#fb7185");
    expect(url.startsWith("data:image/svg+xml,")).toBe(true);
    expect(decodeURIComponent(url)).toContain('fill="#fb7185"');
    expect(decodeURIComponent(url)).toContain('fill="#111215"');
  });
});
