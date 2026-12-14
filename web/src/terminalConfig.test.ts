import { describe, expect, it } from "vitest";
import {
  buildTerminalFontFamily,
  DEFAULT_TERMINAL_CURSOR_BLINK,
  DEFAULT_TERMINAL_CURSOR_STYLE,
  DEFAULT_TERMINAL_FONT_FAMILY,
  DEFAULT_TERMINAL_FONT_SIZE,
  DEFAULT_TERMINAL_LINE_HEIGHT,
  DEFAULT_TERMINAL_SCROLLBACK,
  detectInstalledFonts,
  resolveTerminalConfig,
} from "./terminalConfig";

describe("terminalConfig", () => {
  it("returns defaults when settings are omitted or empty", () => {
    expect(resolveTerminalConfig(undefined)).toEqual({
      rawFontFamily: "",
      fontFamily: DEFAULT_TERMINAL_FONT_FAMILY,
      fontSize: DEFAULT_TERMINAL_FONT_SIZE,
      lineHeight: DEFAULT_TERMINAL_LINE_HEIGHT,
      cursorStyle: DEFAULT_TERMINAL_CURSOR_STYLE,
      cursorBlink: DEFAULT_TERMINAL_CURSOR_BLINK,
      scrollback: DEFAULT_TERMINAL_SCROLLBACK,
      shell: "",
    });
    expect(resolveTerminalConfig({})).toEqual(resolveTerminalConfig(null));
  });

  it("quotes font names containing spaces and appends deduplicated default fallbacks", () => {
    expect(buildTerminalFontFamily("Cascadia Mono")).toBe(
      '"Cascadia Mono", "SF Mono", "JetBrains Mono", "Cascadia Code", Menlo, Consolas, monospace',
    );
    expect(buildTerminalFontFamily("CaskaydiaCove Nerd Font, Menlo")).toBe(
      '"CaskaydiaCove Nerd Font", Menlo, "SF Mono", "JetBrains Mono", "Cascadia Code", Consolas, monospace',
    );
    expect(buildTerminalFontFamily('"MesloLGS NF"')).toBe(
      '"MesloLGS NF", "SF Mono", "JetBrains Mono", "Cascadia Code", Menlo, Consolas, monospace',
    );
    expect(buildTerminalFontFamily("   ")).toBe(DEFAULT_TERMINAL_FONT_FAMILY);
  });

  it("respects explicit cursorBlink=false and clamps numeric ranges", () => {
    const resolved = resolveTerminalConfig({
      fontFamily: "  MesloLGS NF  ",
      fontSize: 40,
      lineHeight: 0.5,
      cursorStyle: "underline",
      cursorBlink: false,
      scrollback: 20,
      shell: "  pwsh.exe  ",
    });

    expect(resolved.rawFontFamily).toBe("MesloLGS NF");
    expect(resolved.fontFamily.startsWith('"MesloLGS NF",')).toBe(true);
    expect(resolved.fontSize).toBe(28);
    expect(resolved.lineHeight).toBe(1.0);
    expect(resolved.cursorStyle).toBe("underline");
    expect(resolved.cursorBlink).toBe(false);
    expect(resolved.scrollback).toBe(100);
    expect(resolved.shell).toBe("pwsh.exe");
  });

  it("handles detectInstalledFonts safely in node environment", () => {
    expect(detectInstalledFonts(["Cascadia Mono"]).size).toBe(0);
  });
});
