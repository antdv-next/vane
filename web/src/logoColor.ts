// Vane emblem color presets shared across Settings -> Appearance, VaneLogo,
// SplashLogo (via --vane-logo-mark), and the dynamic browser favicon.
// Palette matches the landing page (site/index.html).

export const VANE_TILE_PATH =
  "M 300 100 H 724 C 852 100 924 172 924 300 V 724 C 924 852 852 924 724 924 H 300 C 172 924 100 852 100 724 V 300 C 100 172 172 100 300 100 Z";

export const VANE_MARK_PATH =
  "M 209.7 307.5 C 230.8 319.7 249.3 342.9 259.8 364.7 C 269.4 385.5 278.5 406.5 289.6 426.7 C 296.1 443.4 304.5 459.3 314.6 474.4 C 326.3 489.4 341.2 500.2 356.4 509.0 C 492.7 569.6 568.1 379.4 699.8 393.3 C 692.0 396.6 682.4 395.6 674.8 399.3 C 574.6 419.6 520.0 549.9 411.2 549.6 C 400.3 550.5 386.5 548.5 375.5 546.0 C 361.7 541.7 348.9 534.8 336.1 528.1 C 377.5 610.4 411.8 748.3 535.3 733.2 C 547.4 729.7 560.0 727.5 571.0 721.3 C 588.9 713.7 604.2 699.8 618.7 684.3 C 631.9 667.0 641.7 648.4 650.9 629.5 C 662.4 607.8 672.9 585.6 684.3 563.9 C 653.4 605.7 623.2 676.5 560.3 674.8 C 551.4 671.7 542.4 668.9 535.3 661.7 C 527.6 657.4 523.0 648.9 517.4 642.6 C 510.8 633.6 506.3 623.8 501.9 614.0 C 495.2 601.9 490.1 589.2 484.0 577.0 C 484.1 573.2 489.5 575.1 491.1 572.2 C 557.3 551.7 603.7 483.6 681.9 492.3 C 692.8 495.6 704.3 497.2 714.1 503.1 C 715.9 503.8 716.4 501.3 717.7 500.7 C 749.2 435.8 784.9 372.7 815.5 307.5 C 733.5 307.4 647.9 299.0 587.7 351.6 C 577.6 358.1 568.3 366.6 559.1 375.5 C 545.7 386.1 533.8 400.4 520.9 412.4 C 508.9 424.7 496.2 435.3 484.0 447.0 C 469.2 458.2 454.2 468.9 437.5 475.6 C 415.5 436.0 401.8 393.0 375.5 355.2 C 349.8 324.1 315.0 308.8 275.3 308.7 C 267.5 306.0 257.7 308.2 249.1 307.5 C 235.9 307.5 222.8 307.5 209.7 307.5 Z";

export type LogoColorValue = "" | "#60a5fa" | "#34d399" | "#fb7185";

export interface LogoColorPreset {
  id: "default" | "cobalt" | "emerald" | "coral";
  value: LogoColorValue;
  swatch: string;
  label: string;
  enLabel: string;
}

export const LOGO_COLOR_PRESETS: readonly LogoColorPreset[] = [
  { id: "default", value: "", swatch: "#ffffff", label: "经典白", enLabel: "Chalk White" },
  { id: "cobalt", value: "#60a5fa", swatch: "#60a5fa", label: "钴蓝", enLabel: "Cobalt Ice" },
  { id: "emerald", value: "#34d399", swatch: "#34d399", label: "翡翠", enLabel: "Emerald" },
  { id: "coral", value: "#fb7185", swatch: "#fb7185", label: "珊瑚", enLabel: "Coral" },
] as const;

export const ALLOWED_LOGO_COLORS: readonly LogoColorValue[] = ["", "#60a5fa", "#34d399", "#fb7185"] as const;

export const LOGO_COLOR_STORAGE_KEY = "x-chat.logoColor";

export function normalizeLogoColor(raw?: string | null): LogoColorValue {
  const v = (raw ?? "").trim().toLowerCase();
  if (v === "#60a5fa" || v === "#34d399" || v === "#fb7185") return v;
  return "";
}

export function logoColorPresetOf(raw?: string | null): LogoColorPreset {
  const norm = normalizeLogoColor(raw);
  return LOGO_COLOR_PRESETS.find((p) => p.value === norm) ?? LOGO_COLOR_PRESETS[0];
}

export function logoMarkColorOf(raw?: string | null): string {
  return normalizeLogoColor(raw) || "#ffffff";
}

export function buildFaviconDataUrl(raw?: string | null): string {
  const mark = logoMarkColorOf(raw);
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024" width="1024" height="1024">` +
    `<path d="${VANE_TILE_PATH}" fill="#111215"/>` +
    `<path d="${VANE_TILE_PATH}" fill="none" stroke="#FFFFFF" stroke-opacity="0.1" stroke-width="10"/>` +
    `<path d="${VANE_MARK_PATH}" fill="${mark}" fill-rule="evenodd"/>` +
    `</svg>`;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

export function applyLogoColorToDocument(raw?: string | null): void {
  if (typeof document === "undefined") return;
  const norm = normalizeLogoColor(raw);
  const style = document.documentElement?.style;
  if (norm) {
    style?.setProperty?.("--vane-logo-mark", norm);
  } else if (typeof style?.removeProperty === "function") {
    style.removeProperty("--vane-logo-mark");
  } else {
    style?.setProperty?.("--vane-logo-mark", "");
  }
  const link = typeof document.querySelector === "function"
    ? document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    : null;
  if (link) {
    link.href = norm ? buildFaviconDataUrl(norm) : "./favicon.svg";
  }
}
