import { toRaw } from "vue";
import type { Block } from "./types";

// Draft attachment blocks keep only protocol fields; the picked File lives here so
// the tray can preview its contents until the message is sent.
const attachmentFiles = new WeakMap<object, File>();

export function bindAttachmentFile(block: Block, file: File): void {
  attachmentFiles.set(toRaw(block), file);
}

export function fileForAttachment(block: Block): File | undefined {
  return attachmentFiles.get(toRaw(block));
}

function basename(path: string): string {
  const withoutScheme = path.replace(/^file:\/\//i, "").split(/[?#]/)[0] ?? "";
  const part = withoutScheme.split(/[/\\]/).filter(Boolean).pop() || "";
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

export function attachmentName(block: Block): string {
  if (block.type === "resource_link") return block.name || basename(block.uri) || "文件";
  if (block.type === "image") return basename(block.uri || "") || "图片";
  return "附件";
}
