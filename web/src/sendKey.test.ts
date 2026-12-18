import { describe, expect, it } from "vitest";
import {
  isCmdEnterEvent,
  normalizeSendKey,
  sendKeyNewlineLabel,
  sendKeyOptionLabel,
  sendKeyShortcutLabel,
  senderSubmitTypeFor,
  shouldCustomSubmitOnKeydown,
  shouldSubmitOnKeydown,
  type SendKeyEventLike,
} from "./sendKey";

function keyEvent(overrides: Partial<SendKeyEventLike> = {}): SendKeyEventLike {
  return {
    key: "Enter",
    metaKey: false,
    ctrlKey: false,
    shiftKey: false,
    altKey: false,
    ...overrides,
  };
}

describe("sendKey", () => {
  it("normalizes known modes and falls back to modEnter", () => {
    expect(normalizeSendKey("enter")).toBe("enter");
    expect(normalizeSendKey("modEnter")).toBe("modEnter");
    expect(normalizeSendKey("cmdEnter")).toBe("cmdEnter");
    expect(normalizeSendKey("")).toBe("modEnter");
    expect(normalizeSendKey(undefined)).toBe("modEnter");
    expect(normalizeSendKey("unknown")).toBe("modEnter");
  });

  it("maps modes to Sender submitType", () => {
    expect(senderSubmitTypeFor("enter")).toBe("enter");
    expect(senderSubmitTypeFor("modEnter")).toBe("shiftEnter");
    expect(senderSubmitTypeFor(undefined)).toBe("shiftEnter");
    expect(senderSubmitTypeFor("cmdEnter")).toBe("cmdEnter");
  });

  it("matches Cmd+Enter on macOS and Ctrl+Enter on non-macOS", () => {
    expect(isCmdEnterEvent(keyEvent({ metaKey: true }), true)).toBe(true);
    expect(isCmdEnterEvent(keyEvent({ ctrlKey: true }), true)).toBe(false);
    expect(isCmdEnterEvent(keyEvent({ metaKey: true, ctrlKey: true }), true)).toBe(false);
    expect(isCmdEnterEvent(keyEvent({ metaKey: true, shiftKey: true }), true)).toBe(false);
    expect(isCmdEnterEvent(keyEvent({ metaKey: true, altKey: true }), true)).toBe(false);
    expect(isCmdEnterEvent(keyEvent({ key: "a", metaKey: true }), true)).toBe(false);

    expect(isCmdEnterEvent(keyEvent({ ctrlKey: true }), false)).toBe(true);
    expect(isCmdEnterEvent(keyEvent({ metaKey: true }), false)).toBe(false);
    expect(isCmdEnterEvent(keyEvent({ ctrlKey: true, metaKey: true }), false)).toBe(false);
    expect(isCmdEnterEvent(keyEvent({ ctrlKey: true, shiftKey: true }), false)).toBe(false);
  });

  it("only custom-submits on keydown when cmdEnter mode is selected", () => {
    const macCmdEnter = keyEvent({ metaKey: true });
    const winCtrlEnter = keyEvent({ ctrlKey: true });

    expect(shouldCustomSubmitOnKeydown("cmdEnter", macCmdEnter, true)).toBe(true);
    expect(shouldCustomSubmitOnKeydown("cmdEnter", winCtrlEnter, false)).toBe(true);
    expect(shouldCustomSubmitOnKeydown("enter", macCmdEnter, true)).toBe(false);
    expect(shouldCustomSubmitOnKeydown("modEnter", macCmdEnter, true)).toBe(false);
    expect(shouldCustomSubmitOnKeydown("modEnter", winCtrlEnter, false)).toBe(false);
  });

  it("matches textarea submit keydown across all sendKey modes", () => {
    const enter = keyEvent();
    const shiftEnter = keyEvent({ shiftKey: true });
    const macCmdEnter = keyEvent({ metaKey: true });
    const winCtrlEnter = keyEvent({ ctrlKey: true });

    expect(shouldSubmitOnKeydown("enter", enter, true)).toBe(true);
    expect(shouldSubmitOnKeydown("enter", shiftEnter, true)).toBe(false);
    expect(shouldSubmitOnKeydown("enter", macCmdEnter, true)).toBe(false);

    expect(shouldSubmitOnKeydown("modEnter", shiftEnter, true)).toBe(true);
    expect(shouldSubmitOnKeydown("modEnter", enter, true)).toBe(false);
    expect(shouldSubmitOnKeydown("modEnter", macCmdEnter, true)).toBe(false);
    expect(shouldSubmitOnKeydown(undefined, shiftEnter, true)).toBe(true);
    expect(shouldSubmitOnKeydown(undefined, enter, true)).toBe(false);

    expect(shouldSubmitOnKeydown("cmdEnter", macCmdEnter, true)).toBe(true);
    expect(shouldSubmitOnKeydown("cmdEnter", enter, true)).toBe(false);
    expect(shouldSubmitOnKeydown("cmdEnter", shiftEnter, true)).toBe(false);
    expect(shouldSubmitOnKeydown("cmdEnter", winCtrlEnter, false)).toBe(true);
    expect(shouldSubmitOnKeydown("cmdEnter", macCmdEnter, false)).toBe(false);
  });

  it("formats shortcut hints and settings labels per platform", () => {
    expect(sendKeyShortcutLabel("enter", true)).toBe("Enter");
    expect(sendKeyShortcutLabel("modEnter", true)).toBe("Shift+Enter");
    expect(sendKeyShortcutLabel("cmdEnter", true)).toBe("⌘+Enter");
    expect(sendKeyShortcutLabel("cmdEnter", false)).toBe("Ctrl+Enter");

    expect(sendKeyNewlineLabel("enter")).toBe("Shift+Enter");
    expect(sendKeyNewlineLabel("modEnter")).toBe("Enter");
    expect(sendKeyNewlineLabel("cmdEnter")).toBe("Enter");

    expect(sendKeyOptionLabel("enter", true)).toBe("Enter");
    expect(sendKeyOptionLabel("modEnter", true)).toBe("⇧ Shift + Enter");
    expect(sendKeyOptionLabel("cmdEnter", true)).toBe("⌘ + Enter");
    expect(sendKeyOptionLabel("cmdEnter", false)).toBe("Ctrl + Enter");
  });
});
