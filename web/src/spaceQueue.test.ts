import { describe, expect, it } from "vitest";
import {
  isInternalQueuedTask,
  isUserQueuedTask,
  spaceQueuePreviewText,
  spaceQueueSourceLabel,
} from "./spaceQueue";

describe("spaceQueue helpers", () => {
  it("separates user-initiated queued tasks from internal orchestration tasks", () => {
    for (const src of ["lead", "mention", "interrupt", ""]) {
      expect(isUserQueuedTask({ source: src })).toBe(true);
      expect(isInternalQueuedTask({ source: src })).toBe(false);
    }
    for (const src of ["callback", "dispatch", "handoff", "summarize"]) {
      expect(isUserQueuedTask({ source: src })).toBe(false);
      expect(isInternalQueuedTask({ source: src })).toBe(true);
    }
  });

  it("sanitizes raw internal callback prompts into readable summaries", () => {
    expect(
      spaceQueuePreviewText({
        source: "callback",
        preview: "你之前派发的协作子任务已全部执行完毕，以下是各成员回报：",
      }),
    ).toBe("待汇总成员执行回报");
    expect(
      spaceQueuePreviewText({
        source: "callback",
        preview: "待汇总 @规划架构 的回报",
      }),
    ).toBe("待汇总 @规划架构 的回报");
    expect(spaceQueuePreviewText({ source: "summarize", preview: "" })).toBe("整理协作空间长期记忆");
  });

  it("maps source labels cleanly", () => {
    expect(spaceQueueSourceLabel("callback")).toBe("汇总回报");
    expect(spaceQueueSourceLabel("dispatch", "调度工程师")).toBe("调度工程师 派发");
    expect(spaceQueueSourceLabel("mention")).toBe("你的消息");
  });
});
