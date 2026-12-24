export const IMAGE_MIN_SCALE = 0.05;
export const IMAGE_MAX_SCALE = 12;

export interface ImageViewportSize {
  w: number;
  h: number;
}

export interface ImagePan {
  x: number;
  y: number;
}

export function clampImageScale(scale: number): number {
  if (!Number.isFinite(scale) || scale <= 0) return 1;
  return Math.min(IMAGE_MAX_SCALE, Math.max(IMAGE_MIN_SCALE, scale));
}

/**
 * Computes the scale that fits an image inside the viewport with padding,
 * never upscaling small images above 100% in fit mode.
 */
export function computeImageFitScale(
  viewport: ImageViewportSize,
  natural: ImageViewportSize,
  padding = 40,
): number {
  if (viewport.w <= 0 || viewport.h <= 0 || natural.w <= 0 || natural.h <= 0) {
    return 1;
  }
  const availW = Math.max(32, viewport.w - padding);
  const availH = Math.max(32, viewport.h - padding);
  const ratio = Math.min(availW / natural.w, availH / natural.h, 1);
  return clampImageScale(ratio);
}

/**
 * Converts a wheel event delta into a bounded multiplicative zoom factor.
 */
export function wheelDeltaToZoomFactor(deltaY: number, deltaMode: number, ctrlKey: boolean): number {
  if (!Number.isFinite(deltaY) || deltaY === 0) return 1;
  let deltaPx = deltaY;
  if (deltaMode === 1) deltaPx *= 32; // DOM_DELTA_LINE
  else if (deltaMode === 2) deltaPx *= 320; // DOM_DELTA_PAGE
  const sensitivity = ctrlKey ? 0.01 : 0.0022;
  const raw = Math.exp(-deltaPx * sensitivity);
  return Math.min(1.35, Math.max(0.74, raw));
}

/**
 * Adjusts pan so the image point underneath (cursorX, cursorY) — measured from
 * the viewport center — stays stationary while scaling from oldScale to newScale.
 */
export function zoomAroundPoint(
  pan: ImagePan,
  oldScale: number,
  newScale: number,
  cursorX: number,
  cursorY: number,
): ImagePan {
  if (!Number.isFinite(oldScale) || oldScale <= 0 || !Number.isFinite(newScale) || newScale <= 0) {
    return { x: pan.x, y: pan.y };
  }
  const ratio = newScale / oldScale;
  return {
    x: cursorX - (cursorX - pan.x) * ratio,
    y: cursorY - (cursorY - pan.y) * ratio,
  };
}

/**
 * Keeps at least a small visible margin of the image inside the viewport so
 * aggressive panning never loses the image off-screen.
 */
export function clampImagePan(
  pan: ImagePan,
  viewport: ImageViewportSize,
  natural: ImageViewportSize | null,
  scale: number,
  minVisible = 48,
): ImagePan {
  if (viewport.w <= 0 || viewport.h <= 0 || !natural || natural.w <= 0 || natural.h <= 0) {
    return pan;
  }
  const scaledW = natural.w * scale;
  const scaledH = natural.h * scale;
  const keepX = Math.min(minVisible, scaledW * 0.5);
  const keepY = Math.min(minVisible, scaledH * 0.5);
  const maxX = Math.max(0, (viewport.w + scaledW) / 2 - keepX);
  const maxY = Math.max(0, (viewport.h + scaledH) / 2 - keepY);
  return {
    x: Math.min(maxX, Math.max(-maxX, pan.x)),
    y: Math.min(maxY, Math.max(-maxY, pan.y)),
  };
}
