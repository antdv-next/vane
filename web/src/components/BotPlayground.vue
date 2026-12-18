<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { CharacterState, CharacterVariant, ColorId, CoreCastId, FaceStyle } from "@aora-bot/engine";
import {
  AORA_CAST,
  AORA_COLORS,
  AORA_FACES,
  AORA_VARIANTS,
  formatAoraAvatar,
  parseAoraAvatar,
  renderAoraAvatarDataUri,
  resolveBotAvatar,
} from "../botAvatar";
import { isDark } from "../store";
import type { Bot } from "../types";

const props = defineProps<{ bots: Bot[] }>();
const emit = defineEmits<{ select: [botId: string] }>();

type SpriteKind = "aora" | "image" | "text";

type ParsedAoraSpec = NonNullable<ReturnType<typeof parseAoraAvatar>>;

interface Body {
  x: number;
  y: number;
  vx: number;
  vy: number;
  r: number;
  size: number;
  mass: number;
  invMass: number;
  angle: number;
  spin: number;
  kind: SpriteKind;
  src: string;
  text: string;
  img: HTMLImageElement | null;
  pendingImg: HTMLImageElement | null;
  ready: boolean;
  label: string;
  botId?: string;
  aoraSpec?: ParsedAoraSpec;
  aoraState?: CharacterState;
  aoraSizePx?: number;
  dragged: boolean;
}

interface PointerSample {
  x: number;
  y: number;
  t: number;
}

interface DragState {
  body: Body;
  pointerId: number;
  grabX: number;
  grabY: number;
  targetX: number;
  targetY: number;
  startX: number;
  startY: number;
  moved: boolean;
  samples: PointerSample[];
}

const rootRef = ref<HTMLDivElement | null>(null);
const canvasRef = ref<HTMLCanvasElement | null>(null);

const FIXED_DT = 1 / 120;
const GRAVITY = 1900;
const FLOOR_GAP = 2;
const FLOOR_RESTITUTION = 0.32;
const BODY_RESTITUTION = 0.24;
const WALL_RESTITUTION = 0.45;
const MAX_THROW = 1800;
const SLEEP_FRAMES = 45;
const SLEEP_SPEED = 60;

let ctx: CanvasRenderingContext2D | null = null;
let width = 0;
let height = 0;
let dpr = 1;
let bodies: Body[] = [];
let drag: DragState | null = null;
let raf = 0;
let lastFrame = 0;
let accumulator = 0;
let restFrames = 0;
let destroyed = false;
let resizeObserver: ResizeObserver | null = null;
let paletteText = "";

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

function makeRandom(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function refreshPalette(): void {
  const root = rootRef.value;
  if (!root) return;
  const style = getComputedStyle(root);
  paletteText = style.getPropertyValue("--text").trim() || style.color;
}

function sampleAvatarValue(index: number): string {
  const character = AORA_CAST[(index * 17 + 3) % AORA_CAST.length];
  const color = AORA_COLORS[(index * 7 + 3) % AORA_COLORS.length];
  const face = AORA_FACES[(index * 5 + 1) % AORA_FACES.length];
  const variant = AORA_VARIANTS[(index * 3 + 1) % AORA_VARIANTS.length];
  return formatAoraAvatar({
    character: character?.id as CoreCastId | undefined,
    color: index % 2 === 0 ? (color?.id as ColorId | undefined) : undefined,
    face: index % 3 === 1 ? (face?.id as FaceStyle | undefined) : undefined,
    variant: index % 4 === 2 ? (variant?.id as CharacterVariant | undefined) : undefined,
  });
}

function attachImage(body: Body): void {
  body.pendingImg = null;
  if (!body.src || body.kind === "text") {
    body.img = null;
    body.ready = true;
    return;
  }
  const img = new Image();
  img.decoding = "async";
  img.onload = () => {
    if (destroyed || body.img !== img || !bodies.includes(body)) return;
    body.ready = true;
    if (raf || restFrames < SLEEP_FRAMES || drag) wake();
    else draw();
  };
  img.onerror = () => {
    if (destroyed || body.img !== img || !bodies.includes(body)) return;
    body.kind = "text";
    body.text = (body.label || "?").trim().slice(0, 1) || "?";
    body.img = null;
    body.ready = true;
    draw();
  };
  body.img = img;
  body.ready = false;
  img.src = body.src;
}

/** Preload a replacement sprite while keeping the current frame visible to avoid flicker or physics resets. */
function swapBodyImage(body: Body, nextSrc: string): void {
  body.src = nextSrc;
  if (!nextSrc || body.kind === "text") {
    body.pendingImg = null;
    body.img = null;
    body.ready = true;
    draw();
    return;
  }
  const img = new Image();
  img.decoding = "async";
  body.pendingImg = img;
  img.onload = () => {
    if (destroyed || body.pendingImg !== img || !bodies.includes(body)) return;
    body.pendingImg = null;
    body.img = img;
    body.ready = true;
    draw();
  };
  img.onerror = () => {
    if (destroyed || body.pendingImg !== img || !bodies.includes(body)) return;
    body.pendingImg = null;
    body.kind = "text";
    body.text = (body.label || "?").trim().slice(0, 1) || "?";
    body.img = null;
    body.ready = true;
    draw();
  };
  img.src = nextSrc;
}

function makeBody(
  init: Omit<Body, "x" | "y" | "vx" | "vy" | "mass" | "invMass" | "angle" | "spin" | "img" | "pendingImg" | "ready" | "dragged">,
): Body {
  return {
    ...init,
    x: 0,
    y: 0,
    vx: 0,
    vy: 0,
    mass: init.size * init.size,
    invMass: 1 / (init.size * init.size),
    angle: 0,
    spin: 0,
    img: null,
    pendingImg: null,
    ready: false,
    dragged: false,
  };
}

function buildBodies(): Body[] {
  const count = width < 360 ? 14 : width < 460 ? 20 : 27;
  const actual = props.bots.slice(0, count);
  const sampleCount = Math.max(0, count - actual.length);
  const out: Body[] = [];
  const sizes = [40, 33, 46, 36, 30, 43, 38, 32, 48, 35, 29, 41];
  const textStates: CharacterState[] = ["happy", "idle"];

  for (let i = 0; i < sampleCount; i++) {
    const spec = parseAoraAvatar(sampleAvatarValue(i));
    if (!spec) continue;
    const state = textStates[i % 5 === 0 ? 1 : 0]!;
    const scale = width < 360 ? 0.88 : 1;
    const size = Math.round(sizes[i % sizes.length]! * scale);
    const kind: SpriteKind = "aora";
    out.push(
      makeBody({
        r: size * 0.43,
        size,
        kind,
        src: renderAoraAvatarDataUri(spec, { state, dark: isDark.value, sizePx: 128 }),
        text: "",
        label: "Bot",
        aoraSpec: spec,
        aoraState: state,
        aoraSizePx: 128,
      }),
    );
  }

  for (let i = 0; i < actual.length; i++) {
    const bot = actual[i]!;
    const resolved = resolveBotAvatar(bot.avatar, bot.name || "Bot");
    const size = 45 - (i % 3) * 3;
    const kind: SpriteKind = resolved.kind;
    const src =
      resolved.kind === "aora"
        ? renderAoraAvatarDataUri(resolved.spec, { state: "happy", dark: isDark.value, sizePx: 160 })
        : resolved.kind === "image"
          ? resolved.src
          : "";
    out.push(
      makeBody({
        r: size * (kind === "image" ? 0.45 : 0.43),
        size,
        kind,
        src,
        text: resolved.kind === "text" ? resolved.text : "",
        label: bot.name || "Bot",
        botId: bot.id,
        aoraSpec: resolved.kind === "aora" ? resolved.spec : undefined,
        aoraState: resolved.kind === "aora" ? "happy" : undefined,
        aoraSizePx: resolved.kind === "aora" ? 160 : undefined,
      }),
    );
  }

  return out;
}

function fieldFloor(): number {
  return height - FLOOR_GAP;
}

function resetField(): void {
  drag = null;
  bodies = buildBodies();
  const rng = makeRandom(0x51ed + bodies.length);
  // Shuffle so already-configured bots don't all cluster in one corner.
  for (let i = bodies.length - 1; i > 0; i--) {
    const j = Math.floor(rng() * (i + 1));
    const a = bodies[i]!;
    bodies[i] = bodies[j]!;
    bodies[j] = a;
  }
  bodies.forEach((body) => {
    const minX = body.r + 2;
    const maxX = Math.max(minX, width - body.r - 2);
    body.x = minX + rng() * (maxX - minX);
    body.y = -body.r - rng() * height * 2.4;
    body.vx = (rng() - 0.5) * 70;
    body.vy = 0;
    body.angle = (rng() - 0.5) * 0.5;
    body.spin = (rng() - 0.5) * 1.2;
    attachImage(body);
  });
  restFrames = 0;
  accumulator = 0;
  if (prefersReducedMotion()) {
    for (let i = 0; i < 600; i++) simulate(FIXED_DT);
    for (const body of bodies) {
      body.vx = 0;
      body.vy = 0;
      body.spin = 0;
    }
    draw();
  } else if (bodies.length) {
    wake();
  } else {
    draw();
  }
}

function prefersReducedMotion(): boolean {
  return typeof window !== "undefined" && window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
}

function resolvePair(a: Body, b: Body): void {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const minDist = a.r + b.r;
  const distSq = dx * dx + dy * dy;
  if (distSq >= minDist * minDist) return;

  let dist = Math.sqrt(distSq);
  let nx = 0;
  let ny = -1;
  if (dist > 0.0001) {
    nx = dx / dist;
    ny = dy / dist;
  } else {
    dist = 0.0001;
  }

  const invA = a.dragged ? 0 : a.invMass;
  const invB = b.dragged ? 0 : b.invMass;
  const invSum = invA + invB;
  if (invSum === 0) return;

  const overlap = minDist - dist;
  a.x -= nx * overlap * (invA / invSum) * 0.9;
  a.y -= ny * overlap * (invA / invSum) * 0.9;
  b.x += nx * overlap * (invB / invSum) * 0.9;
  b.y += ny * overlap * (invB / invSum) * 0.9;

  const rvx = b.vx - a.vx;
  const rvy = b.vy - a.vy;
  const vn = rvx * nx + rvy * ny;
  if (vn < 0) {
    const restitution = -vn > 55 ? BODY_RESTITUTION : 0;
    const impulse = (-(1 + restitution) * vn) / invSum;
    a.vx -= impulse * nx * invA;
    a.vy -= impulse * ny * invA;
    b.vx += impulse * nx * invB;
    b.vy += impulse * ny * invB;

    // A little tangential friction keeps pyramids from sliding apart forever.
    const tx = -ny;
    const ty = nx;
    const vt = rvx * tx + rvy * ty;
    const friction = clamp((-vt / invSum) * 0.16, -impulse * 0.22, impulse * 0.22);
    a.vx -= friction * tx * invA;
    a.vy -= friction * ty * invA;
    b.vx += friction * tx * invB;
    b.vy += friction * ty * invB;
    // Only a real impact imparts spin; resting-contact micro-jitter must not
    // keep winding mascots up forever.
    if (-vn > 40) {
      const kick = clamp(vt * 0.0008, -0.7, 0.7);
      if (invA > 0) a.spin = clamp(a.spin - kick, -5, 5);
      if (invB > 0) b.spin = clamp(b.spin + kick, -5, 5);
    }
  }
}

function settleBounds(dt: number): void {
  const floor = fieldFloor();
  for (const body of bodies) {
    if (body.dragged) continue;
    if (body.x - body.r < 0) {
      body.x = body.r;
      if (body.vx < 0) body.vx = Math.abs(body.vx) > 55 ? -body.vx * WALL_RESTITUTION : 0;
    } else if (body.x + body.r > width) {
      body.x = width - body.r;
      if (body.vx > 0) body.vx = Math.abs(body.vx) > 55 ? -body.vx * WALL_RESTITUTION : 0;
    }
    if (body.y + body.r > floor) {
      body.y = floor - body.r;
      if (body.vy > 0) body.vy = body.vy > 55 ? -body.vy * FLOOR_RESTITUTION : 0;
      body.vx *= Math.exp(-3.2 * dt);
      body.spin *= Math.exp(-8 * dt);
      if (Math.abs(body.vx) < 1.5) body.vx = 0;
      if (Math.abs(body.spin) < 0.02) body.spin = 0;
    }
    // Piled mascots that have stopped moving also stop spinning, preserving
    // whatever tilt they landed at instead of rotating in place.
    const speed = Math.hypot(body.vx, body.vy);
    if (speed < 90) {
      body.spin *= Math.exp(-7 * dt);
      if (Math.abs(body.spin) < 0.02) body.spin = 0;
    } else if (speed < 240) {
      body.spin *= Math.exp(-2.5 * dt);
    }
  }
}

function simulate(dt: number): void {
  const floor = fieldFloor();
  for (const body of bodies) {
    if (body.dragged && drag && drag.body === body) {
      const tx = clamp(drag.targetX - drag.grabX, body.r, width - body.r);
      const ty = clamp(drag.targetY - drag.grabY, body.r, floor - body.r);
      const prevX = body.x;
      const prevY = body.y;
      body.x = tx;
      body.y = ty;
      body.vx = clamp((tx - prevX) / dt, -MAX_THROW * 1.35, MAX_THROW * 1.35);
      body.vy = clamp((ty - prevY) / dt, -MAX_THROW * 1.35, MAX_THROW * 1.35);
      body.angle += body.spin * dt;
      body.spin *= Math.exp(-6 * dt);
      continue;
    }
    body.vy += GRAVITY * dt;
    body.vx *= Math.exp(-0.12 * dt);
    body.x += body.vx * dt;
    body.y += body.vy * dt;
    body.angle += body.spin * dt;
    body.spin *= Math.exp(-0.9 * dt);
  }
  settleBounds(dt);
  for (let iteration = 0; iteration < 2; iteration++) {
    for (let i = 0; i < bodies.length; i++) {
      const a = bodies[i]!;
      for (let j = i + 1; j < bodies.length; j++) resolvePair(a, bodies[j]!);
    }
  }
  settleBounds(dt);
}

function drawBody(body: Body): void {
  if (!ctx) return;
  ctx.save();
  ctx.translate(body.x, body.y);
  ctx.rotate(body.angle);

  if (body.kind === "text") {
    ctx.fillStyle = paletteText || "CanvasText";
    const fontSize = Math.round(body.size * (body.text.length > 1 ? 0.58 : 0.84));
    ctx.font = `${fontSize}px "Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji", sans-serif`;
    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    ctx.fillText(body.text, 0, 0);
  } else if (body.img && body.ready) {
    if (body.kind === "image") {
      ctx.beginPath();
      ctx.arc(0, 0, body.size / 2, 0, Math.PI * 2);
      ctx.closePath();
      ctx.clip();
    }
    ctx.drawImage(body.img, -body.size / 2, -body.size / 2, body.size, body.size);
  } else if (body.img && !body.ready) {
    // A quiet neutral disc while an uploaded HTTP avatar is still downloading.
    ctx.beginPath();
    ctx.arc(0, 0, body.r, 0, Math.PI * 2);
    ctx.globalAlpha = 0.12;
    ctx.fillStyle = paletteText || "CanvasText";
    ctx.fill();
    ctx.globalAlpha = 1;
  }
  ctx.restore();
}

function draw(): void {
  if (!ctx) return;
  ctx.clearRect(0, 0, width, height);
  ctx.imageSmoothingEnabled = true;
  ctx.imageSmoothingQuality = "high";
  for (const body of bodies) {
    if (!drag || drag.body !== body) drawBody(body);
  }
  if (drag) drawBody(drag.body);
}

function wake(): void {
  if (destroyed || raf) return;
  restFrames = 0;
  lastFrame = performance.now();
  raf = requestAnimationFrame(frame);
}

function frame(now: number): void {
  raf = 0;
  if (destroyed) return;
  let dt = (now - lastFrame) / 1000;
  lastFrame = now;
  if (!Number.isFinite(dt) || dt <= 0) dt = 1 / 60;
  if (dt > 0.05) dt = 0.05;
  accumulator += dt;
  let steps = 0;
  while (accumulator >= FIXED_DT && steps < 10) {
    simulate(FIXED_DT);
    accumulator -= FIXED_DT;
    steps++;
  }
  if (steps === 10) accumulator = 0;
  draw();

  let moving = drag !== null;
  if (!moving) {
    let fastest = 0;
    for (const body of bodies) {
      fastest = Math.max(fastest, Math.hypot(body.vx, body.vy), Math.abs(body.spin) * body.r);
    }
    if (fastest > SLEEP_SPEED) restFrames = 0;
    else restFrames++;
    moving = restFrames < SLEEP_FRAMES;
  }
  if (moving) {
    raf = requestAnimationFrame(frame);
  } else {
    for (const body of bodies) {
      body.vx = 0;
      body.vy = 0;
      body.spin = 0;
    }
  }
}

function pointerPosition(e: PointerEvent): { x: number; y: number } {
  const canvas = canvasRef.value;
  if (!canvas) return { x: 0, y: 0 };
  const rect = canvas.getBoundingClientRect();
  return { x: e.clientX - rect.left, y: e.clientY - rect.top };
}

function hitTest(x: number, y: number): Body | null {
  for (let i = bodies.length - 1; i >= 0; i--) {
    const body = bodies[i]!;
    const dx = x - body.x;
    const dy = y - body.y;
    const reach = Math.max(body.r * 1.2, body.size * 0.46);
    if (dx * dx + dy * dy <= reach * reach) return body;
  }
  return null;
}

function refreshCursor(x: number, y: number): void {
  const canvas = canvasRef.value;
  if (!canvas) return;
  canvas.style.cursor = hitTest(x, y) ? "grab" : "";
}

function onPointerDown(e: PointerEvent): void {
  if (e.button !== 0 || drag) return;
  const p = pointerPosition(e);
  const body = hitTest(p.x, p.y);
  if (!body) return;
  e.preventDefault();
  const canvas = canvasRef.value;
  if (!canvas) return;
  try {
    canvas.setPointerCapture(e.pointerId);
  } catch {
    // Pointer capture is an enhancement; window-level release still ends the drag.
  }
  body.dragged = true;
  drag = {
    body,
    pointerId: e.pointerId,
    grabX: p.x - body.x,
    grabY: p.y - body.y,
    targetX: p.x,
    targetY: p.y,
    startX: p.x,
    startY: p.y,
    moved: false,
    samples: [{ x: p.x, y: p.y, t: performance.now() }],
  };
  canvas.style.cursor = "grabbing";
  wake();
}

function onPointerMove(e: PointerEvent): void {
  const p = pointerPosition(e);
  if (!drag || drag.pointerId !== e.pointerId) {
    refreshCursor(p.x, p.y);
    return;
  }
  e.preventDefault();
  drag.targetX = p.x;
  drag.targetY = p.y;
  if (Math.hypot(p.x - drag.startX, p.y - drag.startY) > 5) drag.moved = true;
  const now = performance.now();
  drag.samples.push({ x: p.x, y: p.y, t: now });
  while (drag.samples.length > 2 && now - drag.samples[0]!.t > 110) drag.samples.shift();
}

function finishDrag(pointerId: number, allowThrow: boolean): void {
  if (!drag || drag.pointerId !== pointerId) return;
  const state = drag;
  drag = null;
  const body = state.body;
  body.dragged = false;
  const canvas = canvasRef.value;
  if (canvas) {
    try {
      if (canvas.hasPointerCapture(pointerId)) canvas.releasePointerCapture(pointerId);
    } catch {
      // The pointer may already be gone (cancel / lost capture).
    }
  }

  if (allowThrow && state.moved) {
    const now = performance.now();
    const recent = state.samples.filter((sample) => now - sample.t <= 110);
    let vx = 0;
    let vy = 0;
    if (recent.length >= 2) {
      const first = recent[0]!;
      const last = recent[recent.length - 1]!;
      const span = Math.max((last.t - first.t) / 1000, 0.012);
      const speed = Math.hypot(last.x - first.x, last.y - first.y) / span;
      const scale = speed > MAX_THROW ? MAX_THROW / speed : 0.92;
      vx = ((last.x - first.x) / span) * scale;
      vy = ((last.y - first.y) / span) * scale;
    }
    body.vx = vx;
    body.vy = vy;
    body.spin = clamp(vx * 0.0035, -4.5, 4.5);
  } else {
    body.vx = 0;
    body.vy = 0;
  }

  if (!state.moved && allowThrow) {
    if (body.botId) {
      emit("select", body.botId);
    } else {
      // Sample mascots hop when tapped so the field feels alive.
      body.vy = -300;
      body.spin = state.startX < body.x ? 1.6 : -1.6;
    }
  }

  if (canvas) {
    canvas.style.cursor = "";
  }
  wake();
}

function onPointerUp(e: PointerEvent): void {
  finishDrag(e.pointerId, true);
}

function onPointerCancel(e: PointerEvent): void {
  finishDrag(e.pointerId, false);
}

function onLostPointerCapture(e: PointerEvent): void {
  finishDrag(e.pointerId, false);
}

function onPointerLeave(): void {
  const canvas = canvasRef.value;
  if (!canvas || drag) return;
  canvas.style.cursor = "";
}

function dropDrag(pointerId?: number): void {
  if (!drag || (pointerId !== undefined && drag.pointerId !== pointerId)) return;
  const state = drag;
  drag = null;
  state.body.dragged = false;
  state.body.vx = 0;
  state.body.vy = 0;
  wake();
}

function onWindowBlur(): void {
  dropDrag();
}

function resize(): void {
  const host = rootRef.value;
  const canvas = canvasRef.value;
  if (!host || !canvas || !ctx) return;
  const rect = host.getBoundingClientRect();
  const nextWidth = Math.max(1, Math.round(rect.width));
  const nextHeight = Math.max(1, Math.round(rect.height));
  const nextDpr = Math.min(2, Math.max(1, window.devicePixelRatio || 1));
  if (nextWidth === width && nextHeight === height && nextDpr === dpr) return;
  const oldWidth = width;
  width = nextWidth;
  height = nextHeight;
  dpr = nextDpr;
  canvas.width = Math.max(1, Math.round(width * dpr));
  canvas.height = Math.max(1, Math.round(height * dpr));
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  refreshPalette();
  if (!bodies.length) {
    resetField();
    return;
  }
  if (oldWidth > 0) {
    const ratio = width / oldWidth;
    for (const body of bodies) {
      body.x = clamp(body.x * ratio, body.r, Math.max(body.r, width - body.r));
      body.y = Math.min(body.y, fieldFloor() - body.r);
    }
  }
  wake();
}

function refreshThemeSprites(): void {
  if (!ctx || width <= 0 || !bodies.length) return;
  refreshPalette();
  const dark = isDark.value;
  for (const body of bodies) {
    if (body.kind === "aora" && body.aoraSpec) {
      const nextSrc = renderAoraAvatarDataUri(body.aoraSpec, {
        state: body.aoraState ?? "happy",
        dark,
        sizePx: body.aoraSizePx ?? 128,
      });
      if (nextSrc !== body.src) {
        swapBodyImage(body, nextSrc);
      }
    }
  }
  draw();
}

function onBotsChanged(): void {
  if (!ctx || width <= 0) return;
  refreshPalette();
  const count = width < 360 ? 14 : width < 460 ? 20 : 27;
  const actual = props.bots.slice(0, count);
  const existingBotBodies = new Map<string, Body>();
  for (const body of bodies) {
    if (body.botId) existingBotBodies.set(body.botId, body);
  }
  const sameBotSet =
    bodies.length > 0 &&
    existingBotBodies.size === actual.length &&
    actual.every((b) => existingBotBodies.has(b.id));

  if (!sameBotSet) {
    resetField();
    return;
  }

  // Only metadata (name/avatar) changed — update sprites in place without re-dropping the pile.
  const dark = isDark.value;
  for (const bot of actual) {
    const body = existingBotBodies.get(bot.id)!;
    const resolved = resolveBotAvatar(bot.avatar, bot.name || "Bot");
    const nextKind: SpriteKind = resolved.kind;
    const nextSrc =
      resolved.kind === "aora"
        ? renderAoraAvatarDataUri(resolved.spec, { state: "happy", dark, sizePx: 160 })
        : resolved.kind === "image"
          ? resolved.src
          : "";
    const nextText = resolved.kind === "text" ? resolved.text : "";
    body.label = bot.name || "Bot";
    body.r = body.size * (nextKind === "image" ? 0.45 : 0.43);
    body.kind = nextKind;
    body.text = nextText;
    body.aoraSpec = resolved.kind === "aora" ? resolved.spec : undefined;
    body.aoraState = resolved.kind === "aora" ? "happy" : undefined;
    body.aoraSizePx = resolved.kind === "aora" ? 160 : undefined;
    if (nextKind === "text") {
      swapBodyImage(body, "");
    } else if (nextSrc !== body.src) {
      swapBodyImage(body, nextSrc);
    }
  }
  draw();
}

onMounted(() => {
  const canvas = canvasRef.value;
  ctx = canvas?.getContext("2d") ?? null;
  if (!canvas || !ctx) return;
  refreshPalette();
  if (typeof ResizeObserver !== "undefined") {
    resizeObserver = new ResizeObserver(() => resize());
    resizeObserver.observe(rootRef.value!);
  }
  window.addEventListener("blur", onWindowBlur);
  resize();
  if (!bodies.length) resetField();
});

// Watch scalar signatures separately so unrelated settings changes (sending key,
// notifications, etc.) never reset the playground, and theme switches swap sprites in place.
watch(isDark, refreshThemeSprites, { flush: "post" });

watch(
  () => props.bots.map((b) => `${b.id}\u0000${b.name}\u0000${b.avatar ?? ""}`).join("\u0001"),
  onBotsChanged,
  { flush: "post" },
);

onBeforeUnmount(() => {
  destroyed = true;
  if (raf) cancelAnimationFrame(raf);
  raf = 0;
  resizeObserver?.disconnect();
  resizeObserver = null;
  window.removeEventListener("blur", onWindowBlur);
  drag = null;
  bodies = [];
  ctx = null;
});
</script>

<template>
  <div ref="rootRef" class="xc-bot-playground" aria-hidden="true">
    <canvas
      ref="canvasRef"
      class="xc-bot-canvas"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="onPointerUp"
      @pointercancel="onPointerCancel"
      @lostpointercapture="onLostPointerCapture"
      @pointerleave="onPointerLeave"
    />
  </div>
</template>

<style scoped>
.xc-bot-playground {
  position: relative;
  width: 100%;
  height: clamp(176px, 30vh, 252px);
}

.xc-bot-canvas {
  display: block;
  width: 100%;
  height: 100%;
  touch-action: none;
  user-select: none;
  -webkit-user-select: none;
  -webkit-user-drag: none;
}
</style>
