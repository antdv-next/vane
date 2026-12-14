import type { Terminal } from "@xterm/xterm";
import { describe, expect, it } from "vitest";
import { patchXtermFastTyping, type XtermTypingCore } from "./xtermTyping";

/**
 * A minimal stand-in for xterm.js 6.0.0's CoreBrowserTerminal key handling
 * (`_keyDown` / `_keyPress` / `_keyUp` / `_inputEvent`), keeping only the
 * branches that decide which event sends a printable character.
 */
function fakeTerminal() {
  const sent: string[] = [];
  const core: XtermTypingCore & { _keyUp: (ev: KeyboardEvent) => void } = {
    _keyDownSeen: false,
    _keyDownHandled: false,
    _keyPressHandled: false,
    optionsService: { rawOptions: { screenReaderMode: false } },
    coreService: { triggerDataEvent: (data) => sent.push(data) },
    cancel: (ev, force) => {
      if (!force) return undefined;
      ev.preventDefault();
      return false;
    },
    _keyDown(ev) {
      core._keyDownHandled = false;
      core._keyDownSeen = true;
      if (ev.key.length !== 1) return true;
      // xterm leaves A–Z to keypress (macOS caps-lock hack).
      if (ev.key >= "A" && ev.key <= "Z") return true;
      core.coreService!.triggerDataEvent(ev.key, true);
      return core.cancel!(ev, true);
    },
    _keyPress(ev) {
      core._keyPressHandled = false;
      if (core._keyDownHandled) return false;
      core.coreService!.triggerDataEvent(ev.key, true);
      core._keyPressHandled = true;
      return true;
    },
    _inputEvent(ev) {
      // Upstream drops composed input while a keydown is pending.
      if (ev.data && ev.inputType === "insertText" && !core._keyDownSeen && !core._keyPressHandled) {
        core.coreService!.triggerDataEvent(ev.data, true);
        return true;
      }
      return false;
    },
    _keyUp() {
      core._keyDownSeen = false;
      core._keyPressHandled = false;
    },
  };
  patchXtermFastTyping({ _core: core } as unknown as Terminal);
  return { core, sent };
}

function keyEvent(key: string) {
  let prevented = false;
  return {
    key,
    preventDefault: () => {
      prevented = true;
    },
    get defaultPrevented() {
      return prevented;
    },
  } as unknown as KeyboardEvent;
}

function inputEvent(data: string) {
  return { data, inputType: "insertText", isComposing: false, preventDefault() {} } as unknown as InputEvent;
}

const tick = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

/** Replays the browser's keydown → keypress → input → keyup order for one key. */
async function press(core: ReturnType<typeof fakeTerminal>["core"], key: string, { keyUp = true } = {}) {
  const down = keyEvent(key);
  core._keyDown!(down);
  if (!down.defaultPrevented && key.length === 1) {
    const press = keyEvent(key);
    core._keyPress!(press);
    // Microtasks run between dispatching keypress and input.
    await tick();
    if (!press.defaultPrevented) core._inputEvent!(inputEvent(key));
  }
  await tick();
  if (keyUp) core._keyUp(keyEvent(key));
}

describe("patchXtermFastTyping", () => {
  it("sends an upper-case letter once (caps lock / shift)", async () => {
    const { core, sent } = fakeTerminal();
    await press(core, "Shift", { keyUp: false });
    await press(core, "A");
    await press(core, "B");
    expect(sent.join("")).toBe("AB");
  });

  it("keeps lower-case letters and symbols unchanged", async () => {
    const { core, sent } = fakeTerminal();
    await press(core, "a");
    await press(core, "!");
    expect(sent.join("")).toBe("a!");
  });

  it("does not swallow the next keystroke when keys overlap before keyup", async () => {
    const { core, sent } = fakeTerminal();
    await press(core, "A", { keyUp: false });
    // An IME that only reports the next character through `input`.
    core._keyDown!(keyEvent("Process"));
    await tick();
    core._inputEvent!(inputEvent("b"));
    expect(sent.join("")).toBe("Ab");
  });
});
