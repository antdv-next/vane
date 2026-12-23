<script lang="ts">
import { CheckOutlined, CopyOutlined } from "@antdv-next/icons";
import { Mermaid } from "@antdv-next/x";
import { codeToHtml } from "@antdv-next/x/dist/code-highlighter/shiki";
import codeHighlightStyle from "@antdv-next/x/dist/code-highlighter/style/index";
import { Button, Tooltip } from "antdv-next";
import { computed, defineComponent, h, inject, onBeforeUnmount, ref, shallowRef, watch, type VNode } from "vue";
import { markdownDarkKey } from "../theme-keys";

const PREFIX_CLS = "antd-code-highlighter";
const MAX_CACHE_ENTRIES = 256;
const htmlCache = new Map<string, string>();
const pendingHighlights = new Map<string, Promise<void>>();

const textOf = (nodes: VNode[]): string =>
  nodes
    .map((node) => {
      if (typeof node.children === "string") return node.children;
      if (Array.isArray(node.children)) return textOf(node.children as VNode[]);
      return "";
    })
    .join("");

const attr = (attrs: Record<string, unknown>, name: string) => (typeof attrs[name] === "string" ? (attrs[name] as string) : "");

function escapeHtml(str: string): string {
  return str.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#039;");
}

function cacheKey(content: string, language: string, theme: string): string {
  return `${theme}\0${language}\0${content}`;
}

function readCache(key: string): string | undefined {
  const html = htmlCache.get(key);
  if (html === undefined) return undefined;
  htmlCache.delete(key);
  htmlCache.set(key, html);
  return html;
}

function writeCache(key: string, html: string): void {
  htmlCache.delete(key);
  htmlCache.set(key, html);
  while (htmlCache.size > MAX_CACHE_ENTRIES) {
    const oldest = htmlCache.keys().next().value;
    if (oldest === undefined) break;
    htmlCache.delete(oldest);
  }
}

function highlight(key: string, content: string, language: string, theme: string): Promise<void> {
  const existing = pendingHighlights.get(key);
  if (existing) return existing;
  const task = codeToHtml(content, { lang: language, theme: theme === "dark" ? "vitesse-dark" : "vitesse-light" })
    .then((html) => {
      writeCache(key, html);
    })
    .catch((error) => {
      console.error("Failed to highlight code:", error);
      writeCache(key, `<pre><code>${escapeHtml(content)}</code></pre>`);
    })
    .finally(() => {
      pendingHighlights.delete(key);
    });
  pendingHighlights.set(key, task);
  return task;
}

const CachedCodeHighlighter = defineComponent({
  name: "CachedCodeHighlighter",
  inheritAttrs: false,
  props: {
    content: { type: String, required: true },
    language: { type: String, default: "text" },
    theme: { type: String, default: "light" },
  },
  setup(props) {
    const [hashId, cssVarCls] = codeHighlightStyle(computed(() => PREFIX_CLS));
    const copied = ref(false);
    const html = shallowRef("");
    let requestId = 0;
    let copyTimer: ReturnType<typeof setTimeout> | undefined;

    const apply = () => {
      const id = ++requestId;
      const key = cacheKey(props.content, props.language, props.theme);
      const cached = readCache(key);
      if (cached !== undefined) {
        html.value = cached;
        return;
      }
      html.value = `<pre><code>${escapeHtml(props.content)}</code></pre>`;
      void highlight(key, props.content, props.language, props.theme).then(() => {
        if (id !== requestId) return;
        const next = readCache(key);
        if (next !== undefined) html.value = next;
      });
    };

    watch(() => [props.content, props.language, props.theme], apply, { immediate: true });

    const handleCopy = async () => {
      try {
        await navigator.clipboard.writeText(props.content);
        copied.value = true;
        if (copyTimer !== undefined) clearTimeout(copyTimer);
        copyTimer = setTimeout(() => {
          copied.value = false;
          copyTimer = undefined;
        }, 2000);
      } catch (error) {
        console.error("Failed to copy:", error);
      }
    };

    onBeforeUnmount(() => {
      if (copyTimer !== undefined) clearTimeout(copyTimer);
    });

    return () => {
      const theme = props.theme === "dark" ? "dark" : "light";
      return h("div", { class: [PREFIX_CLS, `${PREFIX_CLS}-${theme}`, hashId.value, cssVarCls.value] }, [
        h("div", { class: `${PREFIX_CLS}-header` }, [
          h("span", { class: `${PREFIX_CLS}-lang` }, props.language || "text"),
          h("div", { class: `${PREFIX_CLS}-actions` }, [
            h(Tooltip, { title: copied.value ? "已复制" : "复制代码" }, {
              default: () => [
                h(Button, {
                  type: "text",
                  size: "small",
                  class: `${PREFIX_CLS}-copy-btn`,
                  onClick: handleCopy,
                }, { default: () => [copied.value ? h(CheckOutlined) : h(CopyOutlined)] }),
              ],
            }),
          ]),
        ]),
        h("div", { class: `${PREFIX_CLS}-content` }, [
          h("div", { class: `${PREFIX_CLS}-code`, innerHTML: html.value }),
        ]),
      ]);
    };
  },
});

/** Renders a fenced code block of the answer: highlighted, with a copy button. */
export default defineComponent({
  name: "CodeBlock",
  inheritAttrs: false,
  setup(_, { attrs, slots }) {
    const dark = inject(markdownDarkKey);
    return () => {
      const code = textOf(slots.default?.() ?? []);
      const lang =
        attr(attrs, "data-lang") ||
        attr(attrs, "dataLang") ||
        attr(attrs, "lang") ||
        (attr(attrs, "class").match(/(?:^|\s)language-([^\s]+)/)?.[1] ?? "");
      const isBlock = [attrs["data-block"], attrs.dataBlock, attrs.block].some((v) => v === true || v === "true");
      if (!isBlock && !lang) return h("code", code);
      if (lang === "mermaid") return h(Mermaid, { content: code, theme: dark?.value ? "dark" : "default" });
      if (code.length > 60_000) return h("pre", { class: "xc-plain-code" }, code);
      return h(CachedCodeHighlighter, {
        content: code,
        language: lang || "text",
        theme: dark?.value ? "dark" : "light",
      });
    };
  },
});
</script>
