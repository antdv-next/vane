import { mountAvatar, type MountedAvatar } from "@meowsora/bloub-core/player";
import type { Theme } from "@meowsora/bloub-vue";
import { playbackForActivity, type AvatarActivity, type BotAvatarSpec } from "./botAvatar";

const cache = new Map<string, Promise<string>>();
const MAX_CONCURRENT_POSTERS = 6;
let activePosters = 0;
const pendingJobs: Array<() => Promise<void>> = [];

function pump(): void {
  while (activePosters < MAX_CONCURRENT_POSTERS && pendingJobs.length) {
    const job = pendingJobs.shift()!;
    activePosters++;
    job().finally(() => {
      activePosters--;
      pump();
    });
  }
}

function enqueue<T>(job: () => Promise<T>): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    pendingJobs.push(() => Promise.resolve().then(job).then((value) => resolve(value), (error: unknown) => reject(error)));
    pump();
  });
}

/**
 * Rasterize one paused Bloub frame through the shared WebGL device.
 * The physics playground composites many avatars onto a single canvas, which cannot host a player each.
 */
export function captureBloubPoster(
  spec: BotAvatarSpec,
  options: { theme: Theme; state?: AvatarActivity; size?: number },
): Promise<string> {
  const size = options.size ?? 128;
  const theme = options.theme;
  const playback = playbackForActivity(options.state ?? "idle");
  const key = `${spec.shape}|${spec.color}|${spec.material}|${spec.expression}|${playback.state}|${playback.level ?? ""}|${theme}|${size}`;
  const hit = cache.get(key);
  if (hit) return hit;
  const task = enqueue(() => renderPoster(spec, playback.state, playback.level, theme, size));
  cache.set(key, task);
  task.catch(() => {
    cache.delete(key);
  });
  return task;
}

function renderPoster(
  spec: BotAvatarSpec,
  state: ReturnType<typeof playbackForActivity>["state"],
  level: number | undefined,
  theme: Theme,
  size: number,
): Promise<string> {
  return new Promise((resolve, reject) => {
    if (typeof document === "undefined") {
      reject(new Error("bloub poster requires a document"));
      return;
    }
    const canvas = document.createElement("canvas");
    canvas.setAttribute("aria-hidden", "true");
    canvas.style.cssText = `position:fixed;left:0;top:0;width:${size}px;height:${size}px;opacity:0;pointer-events:none;z-index:-1`;
    document.body.appendChild(canvas);

    let avatar: MountedAvatar | null = null;
    let settled = false;
    const finish = (fn: () => void) => {
      if (settled) return;
      settled = true;
      window.clearTimeout(timer);
      avatar?.destroy();
      canvas.remove();
      fn();
    };
    const timer = window.setTimeout(() => finish(() => reject(new Error("bloub poster timeout"))), 8000);

    try {
      avatar = mountAvatar(canvas, {
        shape: spec.shape,
        color: spec.color,
        material: spec.material,
        expression: spec.expression,
        state,
        level,
        theme,
        size,
        paused: true,
        follow: false,
        onRenderStatus(status) {
          if (status === "ready") {
            requestAnimationFrame(() => {
              try {
                const rect = canvas.getBoundingClientRect();
                const scale = Math.min(window.devicePixelRatio || 1, 2);
                const out = document.createElement("canvas");
                out.width = Math.max(1, Math.round((rect.width || size) * scale));
                out.height = Math.max(1, Math.round((rect.height || size) * scale));
                const ctx = out.getContext("2d");
                if (!ctx) throw new Error("2d context unavailable");
                ctx.drawImage(canvas, 0, 0, out.width, out.height);
                const url = out.toDataURL("image/png");
                finish(() => resolve(url));
              } catch (error) {
                finish(() => reject(error));
              }
            });
          } else if (status === "error" || status === "unavailable" || status === "lost") {
            finish(() => reject(new Error(status)));
          }
        },
      });
    } catch (error) {
      finish(() => reject(error));
    }
  });
}
