import { onWindowActive, windowActive } from "mygo-runtime";
import { api, inApp } from "./api";
import type { Meta, Settings } from "./types";

const WIN_ACTIVE_UNSUB_KEY = Symbol.for("x-chat.winActiveUnsub");

let winFocused = typeof document !== "undefined" ? !document.hidden && document.hasFocus() : true;
let initialized = false;

function clearWindowActiveSubscription() {
  const g = globalThis as Record<PropertyKey, unknown>;
  const prev = g[WIN_ACTIVE_UNSUB_KEY];
  if (typeof prev === "function") {
    try {
      (prev as () => void)();
    } catch {
      /* ignore teardown errors */
    }
    delete g[WIN_ACTIVE_UNSUB_KEY];
  }
}

export function initNotifications() {
  if (initialized || !inApp) return;
  initialized = true;
  clearWindowActiveSubscription();
  try {
    winFocused = windowActive();
    const unsub = onWindowActive((active) => {
      winFocused = active;
    });
    (globalThis as Record<PropertyKey, unknown>)[WIN_ACTIVE_UNSUB_KEY] = unsub;
  } catch {
    /* ignore if runtime bridge is unavailable */
  }
}

if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    initialized = false;
    clearWindowActiveSubscription();
  });
}

export function isWindowFocused(): boolean {
  if (!inApp) return true;
  try {
    return windowActive();
  } catch {
    return winFocused;
  }
}

export interface NotifyContext {
  conversationId: string;
  activeId: string | null;
  meta: Meta | undefined;
  settings: Settings | null;
  onSelect: (conversationId: string) => void;
}

export function notifyNeedYou(ctx: NotifyContext, detail?: string) {
  if (!inApp) return;
  if (ctx.settings && ctx.settings.notifyNeedYou === false) return;
  if (isWindowFocused() && ctx.activeId === ctx.conversationId) return;

  const convTitle = ctx.meta?.title || "新对话";
  const agentName = ctx.meta?.agentName || "Agent";
  const subtitle = `${convTitle} (${agentName})`;
  const body = detail?.trim() || "Agent 正在等待你的确认";
  const sound = ctx.settings?.notifySound !== false;

  void api.notify(ctx.conversationId, "需要你的确认", subtitle, body, sound).catch(() => {});
}

export function notifyTurnDone(ctx: NotifyContext, outcome: "done" | "error", errorMsg?: string) {
  if (!inApp) return;
  if (ctx.settings && ctx.settings.notifyTurnDone === false) return;
  if (isWindowFocused() && ctx.activeId === ctx.conversationId) return;

  const convTitle = ctx.meta?.title || "新对话";
  const agentName = ctx.meta?.agentName || "Agent";
  const isError = outcome === "error";
  const title = isError ? "执行出错" : "会话已完成";
  const subtitle = `${convTitle} (${agentName})`;
  const body = isError
    ? (errorMsg?.trim() || `${agentName} 在「${convTitle}」中执行出错`)
    : `${agentName} 已完成「${convTitle}」的回复`;
  const sound = ctx.settings?.notifySound !== false;

  void api.notify(ctx.conversationId, title, subtitle, body, sound).catch(() => {});
}

export interface SpaceNotifyContext {
  spaceId: string;
  sessionId: string;
  spaceName: string;
  botName?: string;
  viewing: boolean;
  settings: Settings | null;
}

export function notifySpaceNeedYou(ctx: SpaceNotifyContext, detail?: string) {
  if (!inApp) return;
  if (ctx.settings && ctx.settings.notifyNeedYou === false) return;
  if (isWindowFocused() && ctx.viewing) return;

  const targetId = `space:${ctx.spaceId}/${ctx.sessionId}`;
  const subtitle = ctx.botName ? `#${ctx.spaceName} (${ctx.botName})` : `#${ctx.spaceName}`;
  const body = detail?.trim() || "协作空间成员正在等待你的确认";
  const sound = ctx.settings?.notifySound !== false;

  void api.notify(targetId, "需要你的确认", subtitle, body, sound).catch(() => {});
}

export function notifySpaceRunDone(ctx: SpaceNotifyContext, outcome: "done" | "error", errorMsg?: string) {
  if (!inApp) return;
  if (ctx.settings && ctx.settings.notifyTurnDone === false) return;
  if (isWindowFocused() && ctx.viewing) return;

  const targetId = `space:${ctx.spaceId}/${ctx.sessionId}`;
  const actor = ctx.botName || "成员";
  const isError = outcome === "error";
  const title = isError ? "协作任务出错" : "协作回复已完成";
  const subtitle = `#${ctx.spaceName} (${actor})`;
  const body = isError
    ? (errorMsg?.trim() || `${actor} 在「${ctx.spaceName}」中执行出错`)
    : `${actor} 在「${ctx.spaceName}」中完成了回复`;
  const sound = ctx.settings?.notifySound !== false;

  void api.notify(targetId, title, subtitle, body, sound).catch(() => {});
}

export async function sendTestNotification(sound: boolean) {
  if (!inApp) return;
  await api.notify("", "测试通知", "Vane", "待确认（Need You）与会话完成提醒已就绪", sound);
}
