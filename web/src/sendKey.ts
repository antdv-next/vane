import type { SenderProps } from "@antdv-next/x";
import type { SendKeyMode } from "./types";

export const SEND_KEY_MODES: readonly SendKeyMode[] = ["enter", "modEnter", "cmdEnter"] as const;

export type SendKeyEventLike = Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey">;

export function normalizeSendKey(raw?: string | null): SendKeyMode {
  if (raw === "enter" || raw === "cmdEnter" || raw === "modEnter") return raw;
  return "modEnter";
}

/**
 * Maps x-chat's sendKey setting to `@antdv-next/x` Sender's `submitType`.
 *
 * Sender natively handles `"enter"` and `"shiftEnter"` only. For `"cmdEnter"`
 * we pass `"cmdEnter"` (a valid runtime string prop that matches neither
 * built-in branch) so Sender treats both Enter and Shift+Enter as newlines in
 * both plain TextArea and ProseMirror slot mode, while our keydown handler
 * triggers submit on ⌘+Enter (macOS) or Ctrl+Enter (Windows/Linux).
 */
export function senderSubmitTypeFor(raw?: string | null): SenderProps["submitType"] {
  const mode = normalizeSendKey(raw);
  if (mode === "enter") return "enter";
  if (mode === "cmdEnter") return "cmdEnter" as SenderProps["submitType"];
  return "shiftEnter";
}

export function isCmdEnterEvent(e: SendKeyEventLike, isMac: boolean): boolean {
  if (e.key !== "Enter" || e.shiftKey || e.altKey) return false;
  return isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
}

export function shouldCustomSubmitOnKeydown(
  raw: string | null | undefined,
  e: SendKeyEventLike,
  isMac: boolean,
): boolean {
  return normalizeSendKey(raw) === "cmdEnter" && isCmdEnterEvent(e, isMac);
}

/**
 * Matches the configured sendKey mode for plain `<textarea>` inputs (e.g. BtwPanel)
 * that do not delegate Enter/Shift+Enter handling to `@antdv-next/x` Sender.
 */
export function shouldSubmitOnKeydown(
  raw: string | null | undefined,
  e: SendKeyEventLike,
  isMac: boolean,
): boolean {
  if (e.key !== "Enter" || e.altKey) return false;
  const mode = normalizeSendKey(raw);
  if (mode === "enter") return !e.shiftKey && !e.metaKey && !e.ctrlKey;
  if (mode === "cmdEnter") return isCmdEnterEvent(e, isMac);
  return e.shiftKey && !e.metaKey && !e.ctrlKey;
}

export function sendKeyShortcutLabel(raw: string | null | undefined, isMac: boolean): string {
  const mode = normalizeSendKey(raw);
  if (mode === "enter") return "Enter";
  if (mode === "cmdEnter") return isMac ? "⌘+Enter" : "Ctrl+Enter";
  return "Shift+Enter";
}

export function sendKeyNewlineLabel(raw: string | null | undefined): string {
  return normalizeSendKey(raw) === "enter" ? "Shift+Enter" : "Enter";
}

export function sendKeyOptionLabel(mode: SendKeyMode, isMac: boolean): string {
  if (mode === "enter") return "Enter";
  if (mode === "cmdEnter") return isMac ? "⌘ + Enter" : "Ctrl + Enter";
  return "⇧ Shift + Enter";
}
