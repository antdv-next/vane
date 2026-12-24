import type { SpaceIndexItem, SpaceQueuedTask } from "./types";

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

type QueuedTaskIdentity = Pick<SpaceQueuedTask, "source"> &
  Partial<Pick<SpaceQueuedTask, "messageId" | "triggerSeq">>;

type MessageMetadataSummary = Partial<
  Pick<SpaceIndexItem, "triggerMessageId" | "cancelledMessageIds" | "cancelledMessageSeqs">
>;

export interface SpaceMessageVisibility {
  queuedIds: Set<string>;
  queuedSeqs: Set<number>;
  startedIds: Set<string>;
  cancelledIds: Set<string>;
  cancelledSeqs: Set<number>;
}

/**
 * A user bubble is normally emitted before the host knows whether a target is
 * busy. Keep it out of the transcript while it only exists in the Sender queue
 * (or was cancelled before running); once any target starts the same message it
 * becomes visible, which matters when one message fans out to several actors.
 */
export function spaceMessageVisibility(input: {
  queuedTasks: QueuedTaskIdentity[];
  summaries: MessageMetadataSummary[];
  startedMessageIds?: Iterable<string>;
  cancelledMessageIds?: Iterable<string>;
  cancelledMessageSeqs?: Iterable<number>;
}): SpaceMessageVisibility {
  const visibility: SpaceMessageVisibility = {
    queuedIds: new Set(),
    queuedSeqs: new Set(),
    startedIds: new Set(),
    cancelledIds: new Set(),
    cancelledSeqs: new Set(),
  };
  for (const task of input.queuedTasks) {
    if (!isUserQueuedTask(task)) continue;
    if (task.messageId) visibility.queuedIds.add(task.messageId);
    if (task.triggerSeq && task.triggerSeq > 0) visibility.queuedSeqs.add(task.triggerSeq);
  }
  for (const summary of input.summaries) {
    if (summary.triggerMessageId) visibility.startedIds.add(summary.triggerMessageId);
    for (const id of summary.cancelledMessageIds ?? []) {
      if (id) visibility.cancelledIds.add(id);
    }
    for (const seq of summary.cancelledMessageSeqs ?? []) {
      if (seq > 0) visibility.cancelledSeqs.add(seq);
    }
  }
  for (const id of input.startedMessageIds ?? []) {
    if (id) visibility.startedIds.add(id);
  }
  for (const id of input.cancelledMessageIds ?? []) {
    if (id) visibility.cancelledIds.add(id);
  }
  for (const seq of input.cancelledMessageSeqs ?? []) {
    if (seq > 0) visibility.cancelledSeqs.add(seq);
  }
  return visibility;
}

export function isSpaceUserMessageHidden(
  summary: { kind: string; itemId: string; seqStart?: number },
  visibility: SpaceMessageVisibility,
): boolean {
  if (summary.kind !== "user") return false;
  if (visibility.startedIds.has(summary.itemId)) return false;
  if (visibility.queuedIds.has(summary.itemId) || visibility.cancelledIds.has(summary.itemId)) return true;
  const seq = summary.seqStart ?? 0;
  return seq > 0 && (visibility.queuedSeqs.has(seq) || visibility.cancelledSeqs.has(seq));
}
