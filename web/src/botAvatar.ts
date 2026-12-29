import {
  COLORS,
  DEFAULT_EXPRESSION,
  EXPRESSIONS,
  MATERIALS,
  SHAPES,
  type ActionId,
  type ColorId,
  type ExpressionId,
  type MaterialId,
  type ShapeId,
  type StateId,
  type Theme,
} from "@meowsora/bloub-vue";
import type { Turn } from "./transcript";

const BLOUB_PREFIX = "bloub:";
const AORA_PREFIX = "aora:";
const DICEBEAR_PREFIX = "dicebear:";

/** App-level activity. Bloub only has six looping states, so the richer set stays here and is mapped at render time. */
export type AvatarActivity =
  | "idle"
  | "loading"
  | "working"
  | "thinking"
  | "searching"
  | "reading"
  | "writing"
  | "composing"
  | "notifying"
  | "waiting"
  | "listening"
  | "uploading"
  | "sending"
  | "messaging"
  | "happy"
  | "sad"
  | "bored"
  | "celebrate"
  | "excited"
  | "proud"
  | "playful"
  | "laughing"
  | "bouncing"
  | "shy"
  | "surprised";

export interface BotAvatarSpec {
  shape: ShapeId;
  color: ColorId;
  material: MaterialId;
  expression: ExpressionId;
}

export interface BloubPlayback {
  state: StateId;
  level?: number;
  gesture?: ActionId;
}

export type ResolvedBotAvatar =
  | { kind: "image"; src: string }
  | { kind: "bloub"; spec: BotAvatarSpec }
  | { kind: "text"; text: string };

const SHAPE_LABEL: Record<ShapeId, string> = {
  circle: "圆形",
  triangle: "三角",
  diamond: "菱形",
  squircle: "方圆",
  capsule: "胶囊",
  hexagon: "六边形",
  pebble: "卵石",
  cloud: "云朵",
  droplet: "水滴",
  ghost: "幽灵",
  spark: "星芒",
  pentagon: "五边形",
  octopus: "章鱼",
  flower: "花朵",
};

const COLOR_LABEL: Record<ColorId, string> = {
  ink: "墨色",
  brown: "棕色",
  red: "红色",
  orange: "橙色",
  amber: "琥珀",
  green: "绿色",
  turquoise: "青绿",
  blue: "蓝色",
  purple: "紫色",
  pink: "粉色",
  gray: "灰色",
};

const EXPRESSION_LABEL: Record<ExpressionId, string> = {
  natural: "自然",
  focus: "专注",
  curious: "好奇",
  unsure: "犹豫",
  smile: "微笑",
  surprise: "惊讶",
  concern: "担心",
  firm: "坚定",
  drowsy: "困倦",
};

const MATERIAL_LABEL: Record<MaterialId, string> = {
  flat: "扁平",
  plush: "毛绒",
  sticker: "贴纸",
  matrix: "矩阵",
};

const SHAPE_IDS = new Set<string>(SHAPES.map((shape) => shape.id));
const COLOR_IDS = new Set<string>(COLORS.map((color) => color.id));
const EXPRESSION_IDS = new Set<string>(EXPRESSIONS.map((expression) => expression.id));
const MATERIAL_IDS = new Set<string>(MATERIALS);

function isShapeId(value: string): value is ShapeId {
  return SHAPE_IDS.has(value);
}

function isColorId(value: string): value is ColorId {
  return COLOR_IDS.has(value);
}

function isExpressionId(value: string): value is ExpressionId {
  return EXPRESSION_IDS.has(value);
}

function isMaterialId(value: string): value is MaterialId {
  return MATERIAL_IDS.has(value);
}

export const BLOUB_SHAPES: readonly { id: ShapeId; label: string; color: ColorId }[] = SHAPES.map((shape) => ({
  id: shape.id,
  label: SHAPE_LABEL[shape.id],
  color: shape.color,
}));

export const BLOUB_COLORS: readonly { id: ColorId; label: string; light: string; dark: string }[] = COLORS.map(
  (color) => ({
    id: color.id,
    label: COLOR_LABEL[color.id],
    light: color.light,
    dark: color.dark,
  }),
);

export const BLOUB_EXPRESSIONS: readonly { id: ExpressionId; label: string }[] = EXPRESSIONS.map((expression) => ({
  id: expression.id,
  label: EXPRESSION_LABEL[expression.id],
}));

export const BLOUB_MATERIALS: readonly { id: MaterialId; label: string }[] = MATERIALS.map((id) => ({
  id,
  label: MATERIAL_LABEL[id],
}));

/** Expressions used when rolling a new avatar. The sharper faces stay available in the picker. */
const ROLL_EXPRESSIONS: readonly ExpressionId[] = ["natural", "smile", "curious", "focus"];

export function signatureColor(shape: ShapeId): ColorId {
  return SHAPES.find((item) => item.id === shape)?.color ?? "blue";
}

export function colorHex(id: ColorId, theme: Theme): string {
  const swatch = COLORS.find((color) => color.id === id);
  return swatch ? swatch[theme] : "#1e86fc";
}

export function describeBotAvatar(spec: BotAvatarSpec): string {
  return `${SHAPE_LABEL[spec.shape]} · ${MATERIAL_LABEL[spec.material]}`;
}

function fnv1a32(text: string): number {
  let hash = 0x811c9dc5;
  for (let i = 0; i < text.length; i++) {
    hash ^= text.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return hash >>> 0;
}

/** Stable look for a name, or for an avatar string written by the previous library. */
export function specFromSeed(seed: string): BotAvatarSpec {
  const hash = fnv1a32(seed.trim() || "bot");
  const shape = SHAPES[hash % SHAPES.length]?.id ?? "cloud";
  const color = COLORS[(hash >>> 8) % COLORS.length]?.id ?? signatureColor(shape);
  const material = MATERIALS[(hash >>> 16) % MATERIALS.length] ?? "plush";
  const expression = EXPRESSIONS[(hash >>> 24) % EXPRESSIONS.length]?.id ?? DEFAULT_EXPRESSION;
  return { shape, color, material, expression };
}

export function parseBloubAvatar(value?: string): BotAvatarSpec | null {
  if (!value || !value.startsWith(BLOUB_PREFIX)) return null;
  const params = new URLSearchParams(value.slice(BLOUB_PREFIX.length));
  const shape = params.get("shape");
  if (!shape || !isShapeId(shape)) return null;
  const color = params.get("color");
  const material = params.get("material");
  const expression = params.get("expression");
  return {
    shape,
    color: color && isColorId(color) ? color : signatureColor(shape),
    material: material && isMaterialId(material) ? material : "plush",
    expression: expression && isExpressionId(expression) ? expression : DEFAULT_EXPRESSION,
  };
}

export function formatBloubAvatar(spec: BotAvatarSpec): string {
  const params = new URLSearchParams();
  params.set("shape", spec.shape);
  params.set("color", spec.color);
  params.set("material", spec.material);
  params.set("expression", spec.expression);
  return `${BLOUB_PREFIX}${params.toString()}`;
}

function legacyIdentity(value: string): string | null {
  if (value.startsWith(AORA_PREFIX)) {
    const raw = value.slice(AORA_PREFIX.length).trim();
    return raw ? `aora:${raw}` : null;
  }
  if (value.startsWith(DICEBEAR_PREFIX)) {
    const rest = value.slice(DICEBEAR_PREFIX.length);
    const split = rest.indexOf(":");
    const seed = (split >= 0 ? rest.slice(split + 1) : rest).trim();
    return seed ? `dicebear:${seed}` : null;
  }
  return null;
}

export function resolveBotAvatar(value?: string, fallbackSeed = "Bot"): ResolvedBotAvatar {
  const v = (value ?? "").trim();
  if (/^data:image\/|^https?:\/\//i.test(v)) return { kind: "image", src: v };
  const parsed = parseBloubAvatar(v);
  if (parsed) return { kind: "bloub", spec: parsed };
  const legacy = legacyIdentity(v);
  if (legacy) return { kind: "bloub", spec: specFromSeed(legacy) };
  if (v.startsWith(BLOUB_PREFIX)) return { kind: "bloub", spec: specFromSeed(v) };
  if (!v) return { kind: "bloub", spec: specFromSeed(fallbackSeed.trim() || "Bot") };
  return { kind: "text", text: v };
}

export function makeBotAvatar(seed?: string): string {
  return formatBloubAvatar(specFromSeed(seed && seed.trim() ? seed : randomAvatarSeed()));
}

export function randomBotAvatar(excludeShape?: ShapeId): string {
  const pool = excludeShape ? SHAPES.filter((shape) => shape.id !== excludeShape) : SHAPES;
  const list = pool.length > 0 ? pool : SHAPES;
  const shape = list[Math.floor(Math.random() * list.length)] ?? SHAPES[0]!;
  const material = MATERIALS[Math.floor(Math.random() * MATERIALS.length)] ?? "plush";
  const expression = ROLL_EXPRESSIONS[Math.floor(Math.random() * ROLL_EXPRESSIONS.length)] ?? "natural";
  return formatBloubAvatar({
    shape: shape.id,
    color: shape.color,
    material,
    expression,
  });
}

export function randomAvatarSeed(): string {
  const bytes = new Uint8Array(4);
  if (typeof crypto !== "undefined" && crypto.getRandomValues) {
    crypto.getRandomValues(bytes);
    return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  }
  return Math.random().toString(36).slice(2, 10);
}

/** Flat stand-in used before a WebGL poster is ready, and when WebGL is missing. */
export function bloubFallbackDataUri(spec: BotAvatarSpec, theme: Theme): string {
  const hex = colorHex(spec.color, theme);
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle cx="32" cy="32" r="28" fill="${hex}"/></svg>`;
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`;
}

const ACTIVITY_PLAYBACK = {
  idle: { state: "idle" },
  loading: { state: "think" },
  working: { state: "work" },
  thinking: { state: "think" },
  searching: { state: "listen" },
  reading: { state: "listen" },
  writing: { state: "work" },
  composing: { state: "speak", level: 0.42 },
  notifying: { state: "listen", gesture: "startle" },
  waiting: { state: "listen" },
  listening: { state: "listen" },
  uploading: { state: "work" },
  sending: { state: "speak", level: 0.35 },
  messaging: { state: "speak", level: 0.35 },
  happy: { state: "idle", gesture: "laugh" },
  sad: { state: "sleep" },
  bored: { state: "sleep" },
  celebrate: { state: "idle", gesture: "hop" },
  excited: { state: "idle", gesture: "laugh" },
  proud: { state: "idle", gesture: "nod" },
  playful: { state: "idle", gesture: "wink" },
  laughing: { state: "idle", gesture: "laugh" },
  bouncing: { state: "idle", gesture: "hop" },
  shy: { state: "idle", gesture: "peek" },
  surprised: { state: "idle", gesture: "startle" },
} satisfies Record<AvatarActivity, BloubPlayback>;

export function playbackForActivity(activity?: AvatarActivity | null): BloubPlayback {
  if (!activity) return { state: "idle" };
  return ACTIVITY_PLAYBACK[activity] ?? { state: "idle" };
}

export function avatarFeedbackForState(state?: AvatarActivity | null): ActionId | null {
  if (!state) return null;
  const playback = ACTIVITY_PLAYBACK[state];
  return playback && "gesture" in playback ? playback.gesture : null;
}

const POKE_GESTURES: readonly ActionId[] = ["wink", "hop", "laugh", "peek", "nod", "stretch"];

export function nextPokeGesture(previous?: ActionId | null): ActionId {
  const pool = previous ? POKE_GESTURES.filter((gesture) => gesture !== previous) : POKE_GESTURES;
  return pool[Math.floor(Math.random() * pool.length)] ?? "wink";
}

const LIVE_STATUS_STATES: Record<string, AvatarActivity> = {
  idle: "idle",
  ready: "idle",
  connecting: "loading",
  running: "working",
  error: "sad",
  thinking: "thinking",
  searching: "searching",
  reading: "reading",
  writing: "writing",
  composing: "composing",
  notifying: "notifying",
  waiting: "waiting",
  listening: "listening",
  uploading: "uploading",
  sending: "sending",
  messaging: "messaging",
  working: "working",
  loading: "loading",
  happy: "happy",
  sad: "sad",
  bored: "bored",
  celebrate: "celebrate",
  excited: "excited",
};

export function stateForLiveStatus(status?: string, hasPendingPerm = false): AvatarActivity {
  if (hasPendingPerm) return "notifying";
  if (!status) return "idle";
  return LIVE_STATUS_STATES[status.trim().toLowerCase()] ?? "idle";
}

function stateForToolHint(kind?: string, title?: string): AvatarActivity {
  const hint = `${kind ?? ""} ${title ?? ""}`
    .toLowerCase()
    .replace(/[_\-./:]+/g, " ")
    .trim();
  if (!hint) return "working";
  if (/\b(think|thinking|plan|reason|analyze|analyse|reflect)\b/.test(hint)) return "thinking";
  if (/\b(search|grep|glob|find|fetch|web|browse|explore|lookup)\b/.test(hint)) return "searching";
  if (/\b(read|view|list|cat|open|inspect|ls|show)\b/.test(hint)) return "reading";
  if (/\b(edit|write|create|patch|save|apply|modify|replace|insert|update|delete|remove|rename|move)\b/.test(hint)) {
    return "writing";
  }
  if (/\b(upload|attach)\b/.test(hint)) return "uploading";
  if (/\b(send|email|mail|message|notify)\b/.test(hint)) return "sending";
  if (/\b(ask|question|prompt|confirm|clarify|listen)\b/.test(hint)) return "listening";
  if (/\b(wait|sleep|pause)\b/.test(hint)) return "waiting";
  return "working";
}

export function stateForTurn(options: {
  turn: Turn;
  streaming: boolean;
  failed: boolean;
  isLast: boolean;
  pendingPerm?: boolean;
}): AvatarActivity {
  const { turn, streaming, failed, isLast, pendingPerm } = options;
  if (streaming) {
    if (pendingPerm) return "notifying";
    const lastSeg = turn.segments[turn.segments.length - 1];
    if (!lastSeg) return "thinking";
    if (lastSeg.kind === "permission" && !lastSeg.resolved) return "notifying";
    if (lastSeg.kind === "thought" || lastSeg.kind === "plan") return "thinking";
    if (lastSeg.kind === "tools") {
      const active = [...lastSeg.calls].reverse().find((c) => c.status === "in_progress" || c.status === "pending");
      const target = active ?? lastSeg.calls[lastSeg.calls.length - 1];
      if (target) return stateForToolHint(target.kind, target.title);
      return "working";
    }
    if (lastSeg.kind === "dispatch") return "working";
    if (lastSeg.kind === "text") return "composing";
    return "working";
  }
  if (failed) return "sad";
  if (turn.end?.stopReason === "cancelled") return "bored";
  if (isLast && turn.end?.stopReason === "end_turn") return "happy";
  return "idle";
}
