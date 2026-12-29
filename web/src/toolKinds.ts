import type { Transcript } from "./transcript";
import type { ToolCall } from "./types";

export interface ToolKindMeta {
  label: string;
  activeText: string;
  icon: string;
}

export const TOOL_KIND_META: Record<string, ToolKindMeta> = {
  read: { label: "读取", activeText: "正在读取文件", icon: "lucide:file-text" },
  edit: { label: "编辑", activeText: "正在编辑代码", icon: "lucide:file-pen-line" },
  delete: { label: "删除", activeText: "正在清理文件", icon: "lucide:trash-2" },
  move: { label: "移动", activeText: "正在调整文件", icon: "lucide:move" },
  search: { label: "搜索", activeText: "正在搜索内容", icon: "lucide:search" },
  execute: { label: "执行", activeText: "正在执行命令", icon: "lucide:terminal" },
  think: { label: "分析", activeText: "正在深入分析", icon: "lucide:lightbulb" },
  fetch: { label: "抓取", activeText: "正在获取资料", icon: "lucide:search" },
  switch_mode: { label: "切换模式", activeText: "正在切换模式", icon: "lucide:git-branch" },
};

export function toolKindMeta(kind?: string): ToolKindMeta {
  return (kind && TOOL_KIND_META[kind]) || { label: "工具", activeText: "正在调用工具", icon: "lucide:wrench" };
}

/** Latest still-running tool call of the live turn; ignores tools from turns that already ended. */
export function activeToolCall(tr?: Transcript): ToolCall | null {
  const turn = tr?.turns[tr.turns.length - 1];
  if (!turn || turn.end) return null;
  for (let i = turn.segments.length - 1; i >= 0; i--) {
    const seg = turn.segments[i];
    if (seg.kind === "permission" && !seg.resolved) return null;
    if (seg.kind !== "tools") continue;
    for (let k = seg.calls.length - 1; k >= 0; k--) {
      if (seg.calls[k].status === "in_progress") return seg.calls[k];
    }
  }
  return null;
}
