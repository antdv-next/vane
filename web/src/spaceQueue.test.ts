import { describe, expect, it } from "vitest";
import {
  isInternalQueuedTask,
  isSpaceUserMessageHidden,
  isUserQueuedTask,
  spaceMessageVisibility,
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

describe("spaceMessageVisibility", () => {
  it("hides a user message while its task is queued and ignores internal tasks", () => {
    const visibility = spaceMessageVisibility({
      queuedTasks: [
        { source: "mention", messageId: "msg-1", triggerSeq: 12 },
        { source: "callback", messageId: "msg-internal", triggerSeq: 13 },
      ],
      summaries: [],
    });
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-1", seqStart: 12 }, visibility)).toBe(true);
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-internal", seqStart: 13 }, visibility)).toBe(false);
    // Older queued tasks without a message id still resolve by trigger seq.
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "legacy-msg", seqStart: 12 }, visibility)).toBe(true);
    expect(isSpaceUserMessageHidden({ kind: "bot_run", itemId: "msg-1", seqStart: 12 }, visibility)).toBe(false);
  });

  it("shows the message as soon as any target starts the same trigger", () => {
    const visibility = spaceMessageVisibility({
      queuedTasks: [{ source: "mention", messageId: "msg-1", triggerSeq: 12 }],
      summaries: [{ triggerMessageId: "msg-1" }],
    });
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-1", seqStart: 12 }, visibility)).toBe(false);

    const liveVisibility = spaceMessageVisibility({
      queuedTasks: [{ source: "mention", messageId: "msg-1", triggerSeq: 12 }],
      summaries: [],
      startedMessageIds: ["msg-1"],
    });
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-1", seqStart: 12 }, liveVisibility)).toBe(false);
  });

  it("keeps cancelled messages hidden until a target has started them", () => {
    const cancelled = spaceMessageVisibility({
      queuedTasks: [],
      summaries: [{ cancelledMessageIds: ["msg-2"], cancelledMessageSeqs: [14] }],
    });
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-2", seqStart: 14 }, cancelled)).toBe(true);
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-legacy", seqStart: 14 }, cancelled)).toBe(true);

    const liveCancelled = spaceMessageVisibility({
      queuedTasks: [],
      summaries: [],
      cancelledMessageIds: ["msg-2"],
      cancelledMessageSeqs: [14],
    });
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-2", seqStart: 14 }, liveCancelled)).toBe(true);

    const startedAndCancelled = spaceMessageVisibility({
      queuedTasks: [],
      summaries: [{ triggerMessageId: "msg-2", cancelledMessageIds: ["msg-2"], cancelledMessageSeqs: [14] }],
    });
    expect(isSpaceUserMessageHidden({ kind: "user", itemId: "msg-2", seqStart: 14 }, startedAndCancelled)).toBe(false);
  });
});
