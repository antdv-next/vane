import { describe, expect, it } from "vitest";
import { parseInjectedPrompt, stripInjectedContext } from "./promptContext";

describe("parseInjectedPrompt", () => {
  it("peels an imported history block before the user's message", () => {
    const raw =
      "<import-context>\n之前的对话\n</import-context>\n\n" +
      "<bot-context>\n人设与记忆\n</bot-context>\n\n" +
      "继续完成迁移";
    const parsed = parseInjectedPrompt(raw);
    expect(parsed.kind).toBe("import");
    expect(parsed.context).toContain("之前的对话");
    expect(parsed.context).toContain("人设与记忆");
    expect(parsed.task).toBe("继续完成迁移");
    expect(stripInjectedContext(raw)).toBe("继续完成迁移");
  });

  it("handles more than three nested injected blocks", () => {
    let raw = "真实输入";
    for (let i = 0; i < 6; i++) raw = `<bot-context>层 ${i}</bot-context>\n\n${raw}`;
    expect(parseInjectedPrompt(raw).task).toBe("真实输入");
  });

  it("keeps plain user text untouched", () => {
    const parsed = parseInjectedPrompt("普通消息");
    expect(parsed.kind).toBeNull();
    expect(parsed.context).toBe("");
    expect(parsed.task).toBe("普通消息");
  });
});
