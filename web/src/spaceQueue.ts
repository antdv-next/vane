import type { SpaceQueuedTask } from "./types";

/**
 * User-initiated queued sends belong in the Sender deck above the input box.
 * Internal orchestration invokes (callback, dispatch, handoff, summarize) are
 * surfaced on the target member's card and active run bubble instead.
 */
export function isUserQueuedTask(task: Pick<SpaceQueuedTask, "source">): boolean {
  return task.source === "mention" || task.source === "lead" || task.source === "interrupt" || !task.source;
}

export function isInternalQueuedTask(task: Pick<SpaceQueuedTask, "source">): boolean {
  return !isUserQueuedTask(task);
}

export function spaceQueueSourceLabel(source: string, dispatchedBy?: string): string {
  switch (source) {
    case "dispatch":
      return dispatchedBy ? `${dispatchedBy} 派发` : "超管派发";
    case "handoff":
      return "任务移交";
    case "interrupt":
      return "紧急纠偏";
    case "callback":
      return "汇总回报";
    case "summarize":
      return "整理记忆";
    default:
      return "你的消息";
  }
}

export function spaceQueuePreviewText(task: Pick<SpaceQueuedTask, "source" | "preview">): string {
  const raw = (task.preview ?? "").trim();
  if (task.source === "callback") {
    if (!raw || raw.startsWith("你之前派发的协作子任务")) {
      return "待汇总成员执行回报";
    }
  }
  if (task.source === "summarize" && (!raw || raw.startsWith("请整理"))) {
    return "整理协作空间长期记忆";
  }
  return raw || "排队中的协作任务";
}
