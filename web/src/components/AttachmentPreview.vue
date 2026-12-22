<script setup lang="ts">
import { Modal } from "antdv-next";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { attachmentName, fileForAttachment } from "../attachmentPreview";
import type { Block } from "../types";

const props = defineProps<{ block: Block | null }>();
const emit = defineEmits<{ close: [] }>();

type Preview =
  | { kind: "image"; url: string; name: string }
  | { kind: "text"; text: string; truncated: boolean; name: string }
  | { kind: "pdf"; url: string; name: string }
  | { kind: "video"; url: string; name: string }
  | { kind: "audio"; url: string; name: string }
  | { kind: "unsupported"; name: string; detail: string; reason: string };

const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "avif", "ico", "bmp", "svg"]);
const AUDIO_EXTS = new Set(["mp3", "wav", "ogg", "m4a", "flac", "aac", "opus"]);
const VIDEO_EXTS = new Set(["mp4", "m4v", "webm", "mov", "ogv"]);
const TEXT_EXTS = new Set([
  "txt", "md", "markdown", "mdx", "json", "jsonl", "yaml", "yml", "toml", "xml", "csv", "tsv",
  "log", "ini", "conf", "env", "go", "py", "js", "mjs", "cjs", "ts", "tsx", "jsx", "vue",
  "rs", "java", "kt", "c", "h", "cc", "cpp", "hpp", "cs", "rb", "php", "swift", "css",
  "scss", "less", "html", "htm", "sh", "bash", "zsh", "fish", "sql", "graphql", "proto",
]);
const TEXT_MIMES = new Set([
  "application/json", "application/xml", "application/javascript", "application/x-javascript",
  "application/typescript", "application/x-typescript", "application/x-yaml", "application/yaml",
  "application/toml", "application/x-sh", "application/sql",
]);
const TEXT_PREVIEW_LIMIT = 1024 * 1024;

const preview = ref<Preview | null>(null);
const loading = ref(false);
let objectUrl = "";
let loadSeq = 0;

function extOf(name: string): string {
  const dot = name.lastIndexOf(".");
  return dot >= 0 ? name.slice(dot + 1).toLowerCase() : "";
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function releaseObjectUrl() {
  if (!objectUrl) return;
  URL.revokeObjectURL(objectUrl);
  objectUrl = "";
}

function makeObjectUrl(file: File, type?: string): string {
  releaseObjectUrl();
  objectUrl = URL.createObjectURL(type ? new Blob([file], { type }) : file);
  return objectUrl;
}

function unsupported(block: Block, name: string, reason: string): Preview {
  const size = block.type === "resource_link" ? block.size : undefined;
  return {
    kind: "unsupported",
    name,
    detail: typeof size === "number" ? formatBytes(size) : "",
    reason,
  };
}

watch(
  () => props.block,
  (block) => {
    const seq = ++loadSeq;
    releaseObjectUrl();
    preview.value = null;
    loading.value = false;
    if (!block) return;

    const name = attachmentName(block);
    if (block.type === "image" && block.data) {
      preview.value = {
        kind: "image",
        url: `data:${block.mimeType || "image/*"};base64,${block.data}`,
        name,
      };
      return;
    }

    const file = fileForAttachment(block);
    if (!file) {
      preview.value = unsupported(block, name, "无法读取该附件的本地内容，无法预览。");
      return;
    }

    const ext = extOf(file.name || name);
    const mime = ((block.type === "resource_link" ? block.mimeType : "") || file.type || "").toLowerCase();
    if (mime.startsWith("image/") || mime === "image/svg+xml" || IMAGE_EXTS.has(ext)) {
      preview.value = { kind: "image", url: makeObjectUrl(file), name };
      return;
    }
    if (mime === "application/pdf" || ext === "pdf") {
      preview.value = { kind: "pdf", url: makeObjectUrl(file, "application/pdf"), name };
      return;
    }
    if (mime.startsWith("video/") || VIDEO_EXTS.has(ext)) {
      preview.value = { kind: "video", url: makeObjectUrl(file), name };
      return;
    }
    if (mime.startsWith("audio/") || AUDIO_EXTS.has(ext)) {
      preview.value = { kind: "audio", url: makeObjectUrl(file), name };
      return;
    }
    if (mime.startsWith("text/") || TEXT_MIMES.has(mime) || TEXT_EXTS.has(ext)) {
      loading.value = true;
      const truncated = file.size > TEXT_PREVIEW_LIMIT;
      const slice = truncated ? file.slice(0, TEXT_PREVIEW_LIMIT) : file;
      void slice
        .text()
        .then((text) => {
          if (seq !== loadSeq) return;
          preview.value = { kind: "text", text, truncated, name };
        })
        .catch(() => {
          if (seq !== loadSeq) return;
          preview.value = unsupported(block, name, "读取文件内容失败。");
        })
        .finally(() => {
          if (seq === loadSeq) loading.value = false;
        });
      return;
    }
    preview.value = unsupported(block, name, "暂不支持预览此类文件。");
  },
  { immediate: true },
);

onBeforeUnmount(() => {
  loadSeq++;
  releaseObjectUrl();
});

const title = computed(() => preview.value?.name ?? (props.block ? attachmentName(props.block) : ""));
const modalWidth = computed(() => (preview.value?.kind === "pdf" ? 860 : preview.value?.kind === "image" ? 760 : 820));

function close() {
  emit("close");
}
</script>

<template>
  <Modal
    :open="Boolean(props.block)"
    :title="title"
    :width="modalWidth"
    centered
    :footer="null"
    destroy-on-close
    @cancel="close"
  >
    <div class="min-h-[120px] flex items-center justify-center">
      <div v-if="loading" class="text-[12px] text-ink-3">正在读取文件内容…</div>
      <template v-else-if="preview">
        <img
          v-if="preview.kind === 'image'"
          :src="preview.url"
          :alt="preview.name"
          class="block max-w-full max-h-[68vh] object-contain rounded-[8px]"
        />
        <iframe
          v-else-if="preview.kind === 'pdf'"
          :src="preview.url"
          :title="preview.name"
          class="w-full h-[68vh] border-0 rounded-[8px] bg-surface-2"
        />
        <video
          v-else-if="preview.kind === 'video'"
          :src="preview.url"
          controls
          class="block max-w-full max-h-[68vh] rounded-[8px]"
        />
        <audio v-else-if="preview.kind === 'audio'" :src="preview.url" controls class="w-full" />
        <div v-else-if="preview.kind === 'text'" class="w-full">
          <pre class="m-0 max-h-[64vh] overflow-auto whitespace-pre-wrap break-words rounded-[10px] border border-solid border-line bg-surface-2 p-3 text-[12px] leading-[1.55] font-mono text-ink selectable">{{ preview.text }}</pre>
          <div v-if="preview.truncated" class="mt-1.5 text-[11px] text-ink-3">文件较大，仅预览前 1 MB 内容。</div>
        </div>
        <div v-else class="flex flex-col items-center gap-1.5 py-6 px-4 text-center">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            stroke-linejoin="round"
            class="w-9 h-9 text-ink-3"
            aria-hidden="true"
          >
            <path d="M14.5 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7.5L14.5 2z" />
            <polyline points="14 2 14 8 20 8" />
          </svg>
          <div class="text-[12.5px] text-ink-2 break-all">{{ preview.name }}</div>
          <div v-if="preview.detail" class="text-[11px] text-ink-3 font-mono">{{ preview.detail }}</div>
          <div class="text-[11.5px] text-ink-3">{{ preview.reason }}</div>
        </div>
      </template>
    </div>
  </Modal>
</template>
