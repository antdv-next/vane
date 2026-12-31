<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import { captureBloubPoster } from "../bloubPoster";
import {
  BLOUB_COLORS,
  BLOUB_EXPRESSIONS,
  BLOUB_MATERIALS,
  BLOUB_SHAPES,
  bloubFallbackDataUri,
  formatBloubAvatar,
  parseBloubAvatar,
  resolveBotAvatar,
  signatureColor,
  type AvatarActivity,
  type BotAvatarSpec,
} from "../botAvatar";
import { isDark } from "../store";
import type { Bot } from "../types";

const props = withDefaults(defineProps<{ bots: Bot[]; active?: boolean }>(), { active: true });
const emit = defineEmits<{ select: [botId: string] }>();

type SpriteKind = "bloub" | "image" | "text";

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
  ready: boolean;
  label: string;
  botId?: string;
  bloubSpec?: BotAvatarSpec;
  posterState?: AvatarActivity;
  posterSize?: number;
  spriteToken: number;
  dragged: boolean;
  waiting: boolean;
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
const INITIAL_POSTER_BUDGET_MS = 2500;
const IMAGE_CACHE_LIMIT = 256;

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
let dropStarted = false;
let dropGeneration = 0;
let budgetTimer = 0;
let themeDirty = false;
const imageCache = new Map<string, Promise<HTMLImageElement | null>>();

function clearBudgetTimer(): void {
  if (budgetTimer) {
    clearTimeout(budgetTimer);
    budgetTimer = 0;
  }
}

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
  const shape = BLOUB_SHAPES[(index * 3 + 1) % BLOUB_SHAPES.length]!;
  const color = BLOUB_COLORS[(index * 5 + 2) % BLOUB_COLORS.length]!;
  const material = BLOUB_MATERIALS[index % BLOUB_MATERIALS.length]!;
  const expression = BLOUB_EXPRESSIONS[(index * 2) % BLOUB_EXPRESSIONS.length]!;
  return formatBloubAvatar({
    shape: shape.id,
    color: index % 2 === 0 ? color.id : signatureColor(shape.id),
    material: material.id,
    expression: expression.id,
  });
}

function loadImage(src: string): Promise<HTMLImageElement | null> {
  const hit = imageCache.get(src);
  if (hit) return hit;
  const task = new Promise<HTMLImageElement | null>((resolve) => {
    const img = new Image();
    img.decoding = "async";
    img.onload = () => {
      if (typeof img.decode === "function") img.decode().then(() => resolve(img), () => resolve(img));
      else resolve(img);
    };
    img.onerror = () => {
      if (imageCache.get(src) === task) imageCache.delete(src);
      resolve(null);
    };
    img.src = src;
  });
  if (imageCache.size >= IMAGE_CACHE_LIMIT) {
    const oldest = imageCache.keys().next().value;
    if (oldest !== undefined) imageCache.delete(oldest);
  }
  imageCache.set(src, task);
  return task;
}

function redraw(): void {
  if (raf || restFrames < SLEEP_FRAMES || drag) wake();
  else draw();
}

function markBodyTextFallback(body: Body): void {
  body.kind = "text";
  body.text = (body.label || "?").trim().slice(0, 1) || "?";
  body.img = null;
  body.ready = true;
}

function upgradeBloubSprite(body: Body): Promise<void> {
  const spec = body.bloubSpec;
  if (!spec || body.kind !== "bloub") return Promise.resolve();
  const token = ++spriteSerial;
  body.spriteToken = token;
  const theme = isDark.value ? "dark" : "light";
  const applyFallback = async () => {
    const fallbackSrc = bloubFallbackDataUri(spec, theme);
    if (body.img && body.src === fallbackSrc) return;
    const img = await loadImage(fallbackSrc);
    if (destroyed || body.spriteToken !== token || !bodies.includes(body)) return;
    if (img) {
      body.src = fallbackSrc;
      body.img = img;
      body.ready = true;
    } else {
      markBodyTextFallback(body);
    }
    if (dropStarted) redraw();
  };
  return captureBloubPoster(spec, {
    theme,
    state: body.posterState ?? "idle",
    size: body.posterSize ?? 128,
  })
    .then(async (url) => {
      if (destroyed || body.spriteToken !== token || !bodies.includes(body)) return;
      const img = await loadImage(url);
      if (destroyed || body.spriteToken !== token || !bodies.includes(body)) return;
      if (!img) {
        await applyFallback();
        return;
      }
      body.src = url;
      body.img = img;
      body.ready = true;
      if (dropStarted) redraw();
    })
    .catch(async () => {
      if (destroyed || body.spriteToken !== token || !bodies.includes(body)) return;
      await applyFallback();
    });
}

function attachImage(body: Body): Promise<void> {
  const src = body.src;
  if (!src || body.kind === "text") {
    body.img = null;
    body.ready = true;
    return Promise.resolve();
  }
  return loadImage(src).then((img) => {
    if (destroyed || body.src !== src || !bodies.includes(body)) return;
    if (img) {
      body.img = img;
      body.ready = true;
    } else {
      markBodyTextFallback(body);
    }
    if (dropStarted) redraw();
  });
}

/** Preload a replacement sprite while keeping the current frame visible to avoid flicker or physics resets. */
function swapBodyImage(body: Body, nextSrc: string): Promise<void> {
  body.src = nextSrc;
  body.spriteToken++;
  if (!nextSrc || body.kind === "text") {
    body.img = null;
    body.ready = true;
    redraw();
    return Promise.resolve();
  }
  return loadImage(nextSrc).then((img) => {
    if (destroyed || body.src !== nextSrc || !bodies.includes(body)) return;
    if (img) {
      body.img = img;
      body.ready = true;
    } else {
      markBodyTextFallback(body);
    }
    redraw();
  });
}

let spriteSerial = 0;

function makeBody(
  init: Omit<Body, "x" | "y" | "vx" | "vy" | "mass" | "invMass" | "angle" | "spin" | "img" | "ready" | "dragged" | "spriteToken" | "waiting">,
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
    ready: false,
    spriteToken: 0,
    dragged: false,
    waiting: false,
  };
}

function buildBodies(): Body[] {
  const count = width < 360 ? 14 : width < 460 ? 20 : 27;
  const actual = props.bots.slice(0, count);
  const sampleCount = Math.max(0, count - actual.length);
  const out: Body[] = [];
  const sizes = [40, 33, 46, 36, 30, 43, 38, 32, 48, 35, 29, 41];
  const theme = isDark.value ? "dark" : "light";

  for (let i = 0; i < sampleCount; i++) {
    const spec = parseBloubAvatar(sampleAvatarValue(i));
    if (!spec) continue;
    const scale = width < 360 ? 0.88 : 1;
    const size = Math.round(sizes[i % sizes.length]! * scale);
    out.push(
      makeBody({
        r: size * 0.43,
        size,
        kind: "bloub",
        src: bloubFallbackDataUri(spec, theme),
        text: "",
        label: "Bot",
        bloubSpec: spec,
        posterState: "idle",
        posterSize: 128,
      }),
    );
  }

  for (let i = 0; i < actual.length; i++) {
    const bot = actual[i]!;
    const resolved = resolveBotAvatar(bot.avatar, bot.name || "Bot");
    const size = 45 - (i % 3) * 3;
    const kind: SpriteKind = resolved.kind;
    const spec = resolved.kind === "bloub" ? resolved.spec : undefined;
    out.push(
      makeBody({
        r: size * (kind === "image" ? 0.45 : 0.43),
        size,
        kind,
        src: spec ? bloubFallbackDataUri(spec, theme) : resolved.kind === "image" ? resolved.src : "",
        text: resolved.kind === "text" ? resolved.text : "",
        label: bot.name || "Bot",
        botId: bot.id,
        bloubSpec: spec,
        posterState: spec ? "happy" : undefined,
        posterSize: spec ? 160 : undefined,
      }),
    );
  }

  return out;
}

function fieldFloor(): number {
  return height - FLOOR_GAP;
}

function resetField(): void {
  const generation = ++dropGeneration;
  clearBudgetTimer();
  dropStarted = false;
  drag = null;
  if (raf) cancelAnimationFrame(raf);
  raf = 0;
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
  });
  draw();

  // Decode every sprite and render posters before gravity starts, so mascots never
  // drop as placeholder discs and morph into real avatars mid-air. Posters still
  // pending past the budget wait offscreen and drop in on their own once ready.
  const pending = new Set<Body>();
  const spriteJobs = bodies.map((body) => {
    pending.add(body);
    return Promise.all([attachImage(body), upgradeBloubSprite(body)]).then(() => {
      pending.delete(body);
      if (destroyed || generation !== dropGeneration) return;
      if (body.waiting) {
        body.waiting = false;
        if (prefersReducedMotion()) {
          settleReducedMotion();
        } else {
          draw();
          wake();
        }
      }
    });
  });
  const budget = new Promise<void>((resolve) => {
    budgetTimer = window.setTimeout(() => {
      budgetTimer = 0;
      resolve();
    }, INITIAL_POSTER_BUDGET_MS);
  });
  void Promise.race([Promise.all(spriteJobs), budget]).then(() => {
    clearBudgetTimer();
    if (destroyed || generation !== dropGeneration) return;
    for (const body of bodies) {
      body.ready = true;
      if (pending.has(body)) body.waiting = true;
    }
    startDrop();
  });
}

function settleReducedMotion(): void {
  for (let i = 0; i < 600; i++) simulate(FIXED_DT);
  for (const body of bodies) {
    if (body.waiting) continue;
    body.vx = 0;
    body.vy = 0;
    body.spin = 0;
  }
  draw();
}

function startDrop(): void {
  dropStarted = true;
  restFrames = 0;
  accumulator = 0;
  if (prefersReducedMotion()) {
    settleReducedMotion();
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
  if (a.waiting || b.waiting) return;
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
    if (body.waiting || body.dragged) continue;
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
    if (body.waiting) continue;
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
  if (!ctx || body.waiting) return;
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
  if (destroyed || raf || !dropStarted) return;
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
    if (body.waiting) continue;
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
  for (const body of bodies) void upgradeBloubSprite(body);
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
  const theme = isDark.value ? "dark" : "light";
  for (const bot of actual) {
    const body = existingBotBodies.get(bot.id)!;
    const resolved = resolveBotAvatar(bot.avatar, bot.name || "Bot");
    const nextKind: SpriteKind = resolved.kind;
    const spec = resolved.kind === "bloub" ? resolved.spec : undefined;
    const nextSrc = spec ? bloubFallbackDataUri(spec, theme) : resolved.kind === "image" ? resolved.src : "";
    const nextText = resolved.kind === "text" ? resolved.text : "";
    body.label = bot.name || "Bot";
    body.r = body.size * (nextKind === "image" ? 0.45 : 0.43);
    body.kind = nextKind;
    body.text = nextText;
    body.bloubSpec = spec;
    body.posterState = spec ? "happy" : undefined;
    body.posterSize = spec ? 160 : undefined;
    if (nextKind === "text") {
      void swapBodyImage(body, "");
    } else if (spec) {
      if (!body.img) {
        body.src = nextSrc;
        void attachImage(body);
      }
      void upgradeBloubSprite(body);
    } else if (nextSrc !== body.src) {
      void swapBodyImage(body, nextSrc);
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
// notifications, etc.) never reset the playground, and defer theme sprite upgrades
// while BotWelcome is hidden in a cached background pane.
watch(
  isDark,
  () => {
    if (!props.active) {
      themeDirty = true;
      return;
    }
    themeDirty = false;
    refreshThemeSprites();
  },
  { flush: "post" },
);

watch(
  () => props.active,
  (active) => {
    if (active && themeDirty) {
      themeDirty = false;
      refreshThemeSprites();
    }
  },
  { flush: "post" },
);

watch(
  () => props.bots.map((b) => `${b.id}\u0000${b.name}\u0000${b.avatar ?? ""}`).join("\u0001"),
  onBotsChanged,
  { flush: "post" },
);

onBeforeUnmount(() => {
  destroyed = true;
  clearBudgetTimer();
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
