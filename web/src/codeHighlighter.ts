import type { HighlighterCore, LanguageInput } from "shiki/core";

const PLAIN_TEXT_LANGUAGES = new Set(["", "text", "plaintext", "txt", "plain"]);

const aliases: Record<string, string> = {
  rb: "ruby",
  rs: "rust",
  ts: "typescript",
  js: "javascript",
  sh: "bash",
  shell: "bash",
  zsh: "bash",
  console: "bash",
  yml: "yaml",
  md: "markdown",
  "c++": "cpp",
  "c#": "csharp",
  py: "python",
  golang: "go",
};

const loaders: Record<string, () => Promise<{ default: LanguageInput }>> = {
  typescript: () => import("shiki/dist/langs/typescript.mjs"),
  javascript: () => import("shiki/dist/langs/javascript.mjs"),
  jsx: () => import("shiki/dist/langs/jsx.mjs"),
  tsx: () => import("shiki/dist/langs/tsx.mjs"),
  json: () => import("shiki/dist/langs/json.mjs"),
  bash: () => import("shiki/dist/langs/bash.mjs"),
  python: () => import("shiki/dist/langs/python.mjs"),
  go: () => import("shiki/dist/langs/go.mjs"),
  rust: () => import("shiki/dist/langs/rust.mjs"),
  vue: () => import("shiki/dist/langs/vue.mjs"),
  html: () => import("shiki/dist/langs/html.mjs"),
  css: () => import("shiki/dist/langs/css.mjs"),
  scss: () => import("shiki/dist/langs/scss.mjs"),
  markdown: () => import("shiki/dist/langs/markdown.mjs"),
  yaml: () => import("shiki/dist/langs/yaml.mjs"),
  toml: () => import("shiki/dist/langs/toml.mjs"),
  sql: () => import("shiki/dist/langs/sql.mjs"),
  java: () => import("shiki/dist/langs/java.mjs"),
  kotlin: () => import("shiki/dist/langs/kotlin.mjs"),
  swift: () => import("shiki/dist/langs/swift.mjs"),
  c: () => import("shiki/dist/langs/c.mjs"),
  cpp: () => import("shiki/dist/langs/cpp.mjs"),
  csharp: () => import("shiki/dist/langs/csharp.mjs"),
  ruby: () => import("shiki/dist/langs/ruby.mjs"),
  php: () => import("shiki/dist/langs/php.mjs"),
  diff: () => import("shiki/dist/langs/diff.mjs"),
  dockerfile: () => import("shiki/dist/langs/dockerfile.mjs"),
  xml: () => import("shiki/dist/langs/xml.mjs"),
  ini: () => import("shiki/dist/langs/ini.mjs"),
};

export function escapeHtml(str: string): string {
  return str
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#039;");
}

let highlighter: HighlighterCore | null = null;
let highlighterPromise: Promise<HighlighterCore> | null = null;
const loadedLangs = new Set<string>();
const failedLangs = new Set<string>();
const languageLoadPromises = new Map<string, Promise<boolean>>();

async function getHighlighter(): Promise<HighlighterCore> {
  if (highlighter) return highlighter;
  if (!highlighterPromise) {
    highlighterPromise = Promise.all([
      import("shiki/core"),
      import("shiki/engine/javascript"),
      import("shiki/dist/themes/vitesse-light.mjs"),
      import("shiki/dist/themes/vitesse-dark.mjs"),
    ]).then(([{ createHighlighterCore }, { createJavaScriptRegexEngine }, lightTheme, darkTheme]) =>
      createHighlighterCore({
        themes: [lightTheme.default, darkTheme.default],
        langs: [],
        engine: createJavaScriptRegexEngine(),
      }),
    );
  }
  highlighter = await highlighterPromise;
  return highlighter;
}

function normalizeLanguage(language: string): string {
  const raw = (language || "text").trim().toLowerCase();
  return aliases[raw] ?? raw;
}

async function loadLang(lang: string): Promise<boolean> {
  if (loadedLangs.has(lang)) return true;
  if (failedLangs.has(lang) || PLAIN_TEXT_LANGUAGES.has(lang)) return false;
  const pending = languageLoadPromises.get(lang);
  if (pending) return pending;
  const loader = loaders[lang];
  if (!loader) {
    failedLangs.add(lang);
    return false;
  }
  const task = (async () => {
    try {
      const [mod, hl] = await Promise.all([loader(), getHighlighter()]);
      await hl.loadLanguage(mod.default);
      loadedLangs.add(lang);
      return true;
    } catch (error) {
      failedLangs.add(lang);
      console.warn(`[CodeHighlighter] Failed to load language: ${lang}`, error);
      return false;
    } finally {
      languageLoadPromises.delete(lang);
    }
  })();
  languageLoadPromises.set(lang, task);
  return task;
}

/**
 * Highlight code once with Shiki dual themes (`vitesse-light` + `--shiki-dark`
 * CSS variables from `vitesse-dark`) so switching light/dark mode requires zero
 * re-tokenization and zero DOM replacement.
 */
export async function highlightCodeDualTheme(code: string, language: string): Promise<string> {
  const lang = normalizeLanguage(language);
  if (!(await loadLang(lang))) {
    return `<pre><code>${escapeHtml(code)}</code></pre>`;
  }
  const hl = await getHighlighter();
  return hl.codeToHtml(code, {
    lang,
    themes: {
      light: "vitesse-light",
      dark: "vitesse-dark",
    },
    defaultColor: "light",
  });
}
