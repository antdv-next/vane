import type { TerminalCursorStyle, TerminalSettings } from "./types";

export const DEFAULT_TERMINAL_FONT_FALLBACKS = [
  "SF Mono",
  "JetBrains Mono",
  "Cascadia Code",
  "Menlo",
  "Consolas",
  "monospace",
] as const;

export const DEFAULT_TERMINAL_FONT_FAMILY =
  '"SF Mono", "JetBrains Mono", "Cascadia Code", Menlo, Consolas, monospace';

export const DEFAULT_TERMINAL_FONT_SIZE = 12.5;
export const TERMINAL_FONT_SIZE_MIN = 10;
export const TERMINAL_FONT_SIZE_MAX = 28;

export const DEFAULT_TERMINAL_LINE_HEIGHT = 1.42;
export const TERMINAL_LINE_HEIGHT_MIN = 1.0;
export const TERMINAL_LINE_HEIGHT_MAX = 2.0;

export const DEFAULT_TERMINAL_CURSOR_STYLE: TerminalCursorStyle = "bar";
export const DEFAULT_TERMINAL_CURSOR_BLINK = true;

export const DEFAULT_TERMINAL_SCROLLBACK = 5000;
export const TERMINAL_SCROLLBACK_MIN = 100;
export const TERMINAL_SCROLLBACK_MAX = 100000;

export const TERMINAL_SCROLLBACK_PRESETS = [1000, 5000, 10000, 20000, 50000] as const;

export interface TerminalFontPreset {
  name: string;
  nerd?: boolean;
}

/** Curated monospace and Nerd Font families commonly used with Starship / Oh My Posh / Powerlevel10k. */
export const TERMINAL_FONT_PRESETS: readonly TerminalFontPreset[] = [
  { name: "Cascadia Mono" },
  { name: "Cascadia Code" },
  { name: "CaskaydiaMono Nerd Font", nerd: true },
  { name: "CaskaydiaCove Nerd Font", nerd: true },
  { name: "CaskaydiaCove NF", nerd: true },
  { name: "MesloLGS NF", nerd: true },
  { name: "MesloLGS Nerd Font", nerd: true },
  { name: "MesloLGM Nerd Font", nerd: true },
  { name: "JetBrains Mono" },
  { name: "JetBrainsMono Nerd Font", nerd: true },
  { name: "JetBrainsMono NF", nerd: true },
  { name: "Fira Code" },
  { name: "FiraCode Nerd Font", nerd: true },
  { name: "FiraCode NF", nerd: true },
  { name: "Hack" },
  { name: "Hack Nerd Font", nerd: true },
  { name: "Maple Mono" },
  { name: "Maple Mono NF", nerd: true },
  { name: "Maple Mono NF CN", nerd: true },
  { name: "Sarasa Mono SC" },
  { name: "LXGW WenKai Mono" },
  { name: "SF Mono" },
  { name: "Menlo" },
  { name: "Monaco" },
  { name: "Consolas" },
  { name: "DejaVu Sans Mono" },
  { name: "Ubuntu Mono" },
  { name: "Source Code Pro" },
  { name: "IBM Plex Mono" },
  { name: "Iosevka" },
  { name: "Iosevka Nerd Font", nerd: true },
  { name: "Geist Mono" },
  { name: "CommitMono" },
  { name: "Victor Mono" },
];

export interface ResolvedTerminalConfig {
  /** Raw user-entered font family string (empty when using defaults). */
  rawFontFamily: string;
  /** Effective CSS font-family stack passed to xterm.js and preview. */
  fontFamily: string;
  fontSize: number;
  lineHeight: number;
  cursorStyle: TerminalCursorStyle;
  cursorBlink: boolean;
  scrollback: number;
  shell: string;
}

const GENERIC_FAMILIES = new Set([
  "serif",
  "sans-serif",
  "monospace",
  "cursive",
  "fantasy",
  "system-ui",
  "ui-monospace",
  "ui-sans-serif",
  "ui-serif",
  "ui-rounded",
  "emoji",
  "math",
  "fangsong",
]);

function stripWrappingQuotes(name: string): string {
  const s = name.trim();
  if ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
    return s.slice(1, -1).trim();
  }
  return s;
}

function formatCssFontFamily(name: string): string {
  const clean = stripWrappingQuotes(name).replace(/["\\\r\n;]/g, "");
  if (!clean) return "";
  if (GENERIC_FAMILIES.has(clean.toLowerCase())) {
    return clean.toLowerCase();
  }
  if (/^[a-zA-Z0-9_-]+$/.test(clean)) {
    return clean;
  }
  return `"${clean}"`;
}

/**
 * Builds a safe CSS font-family stack from a user-provided font name or comma-separated list,
 * quoting names containing spaces and appending the default monospace fallback stack so CJK
 * and uncovered glyphs still render cleanly.
 */
export function buildTerminalFontFamily(custom?: string): string {
  const raw = (custom ?? "").trim();
  if (!raw) return DEFAULT_TERMINAL_FONT_FAMILY;

  const parts = raw
    .split(",")
    .map((p) => formatCssFontFamily(p))
    .filter(Boolean);
  if (parts.length === 0) return DEFAULT_TERMINAL_FONT_FAMILY;

  const seen = new Set(parts.map((p) => stripWrappingQuotes(p).toLowerCase()));
  for (const fb of DEFAULT_TERMINAL_FONT_FALLBACKS) {
    if (!seen.has(fb.toLowerCase())) {
      parts.push(formatCssFontFamily(fb));
      seen.add(fb.toLowerCase());
    }
  }
  return parts.join(", ");
}

export function clampTerminalFontSize(v?: number): number {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) {
    return DEFAULT_TERMINAL_FONT_SIZE;
  }
  const clamped = Math.min(TERMINAL_FONT_SIZE_MAX, Math.max(TERMINAL_FONT_SIZE_MIN, v));
  return Math.round(clamped * 10) / 10;
}

export function clampTerminalLineHeight(v?: number): number {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) {
    return DEFAULT_TERMINAL_LINE_HEIGHT;
  }
  const clamped = Math.min(TERMINAL_LINE_HEIGHT_MAX, Math.max(TERMINAL_LINE_HEIGHT_MIN, v));
  return Math.round(clamped * 100) / 100;
}

export function clampTerminalScrollback(v?: number): number {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) {
    return DEFAULT_TERMINAL_SCROLLBACK;
  }
  return Math.round(Math.min(TERMINAL_SCROLLBACK_MAX, Math.max(TERMINAL_SCROLLBACK_MIN, v)));
}

export function resolveTerminalConfig(raw?: TerminalSettings | null): ResolvedTerminalConfig {
  const rawFontFamily = (raw?.fontFamily ?? "").trim();
  const cursorStyle: TerminalCursorStyle =
    raw?.cursorStyle === "block" || raw?.cursorStyle === "underline" || raw?.cursorStyle === "bar"
      ? raw.cursorStyle
      : DEFAULT_TERMINAL_CURSOR_STYLE;
  return {
    rawFontFamily,
    fontFamily: buildTerminalFontFamily(rawFontFamily),
    fontSize: clampTerminalFontSize(raw?.fontSize),
    lineHeight: clampTerminalLineHeight(raw?.lineHeight),
    cursorStyle,
    cursorBlink: raw?.cursorBlink ?? DEFAULT_TERMINAL_CURSOR_BLINK,
    scrollback: clampTerminalScrollback(raw?.scrollback),
    shell: (raw?.shell ?? "").trim(),
  };
}

/**
 * Best-effort local font probe using an offscreen canvas width comparison against
 * three generic fallback families. Requires no permissions and safely returns an
 * empty set in non-browser environments.
 */
export function detectInstalledFonts(candidates: readonly string[]): Set<string> {
  const installed = new Set<string>();
  if (typeof document === "undefined") return installed;
  try {
    const canvas = document.createElement("canvas");
    const ctx = canvas.getContext("2d");
    if (!ctx) return installed;
    const sample = "mmmmmmmmmmlli10OQ|->==!=~";
    const bases = ["monospace", "sans-serif", "serif"] as const;
    const baseWidths = bases.map((base) => {
      ctx.font = `72px ${base}`;
      return ctx.measureText(sample).width;
    });
    for (const name of candidates) {
      const quoted = formatCssFontFamily(name);
      if (!quoted) continue;
      for (let i = 0; i < bases.length; i++) {
        ctx.font = `72px ${quoted}, ${bases[i]}`;
        if (ctx.measureText(sample).width !== baseWidths[i]) {
          installed.add(name);
          break;
        }
      }
    }
  } catch {
    /* ignore in headless/restricted contexts */
  }
  return installed;
}
