import { defineConfig, type Plugin } from "vitest/config";
import vue from "@vitejs/plugin-vue";
import UnoCSS from "unocss/vite";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { extname, join, resolve } from "node:path";

const require = createRequire(import.meta.url);
const outDir = resolve(__dirname, "internal/webdist/dist");
const webSrcDir = resolve(__dirname, "web/src");

type IconifyData = {
  prefix: string;
  icons: Record<string, unknown>;
  aliases?: Record<string, { parent: string; [k: string]: unknown }>;
  width?: number;
  height?: number;
};

function subsetIconifyCollection(pkgJsonPath: string, names: Iterable<string>): IconifyData {
  const full = require(pkgJsonPath) as IconifyData;
  const icons: Record<string, unknown> = {};
  const aliases: Record<string, { parent: string; [k: string]: unknown }> = {};
  const add = (name: string, depth = 0) => {
    if (depth > 8 || name in icons || name in aliases) return;
    if (full.icons && name in full.icons) {
      icons[name] = full.icons[name];
      return;
    }
    const alias = full.aliases?.[name];
    if (alias) {
      aliases[name] = alias;
      if (alias.parent) add(alias.parent, depth + 1);
    }
  };
  for (const name of names) add(name);
  const out: IconifyData = { prefix: full.prefix, icons };
  if (Object.keys(aliases).length > 0) out.aliases = aliases;
  if (full.width !== undefined) out.width = full.width;
  if (full.height !== undefined) out.height = full.height;
  return out;
}

function collectLucideNames(dir: string): Set<string> {
  const names = new Set<string>();
  const walk = (cur: string) => {
    for (const ent of readdirSync(cur, { withFileTypes: true })) {
      const full = join(cur, ent.name);
      if (ent.isDirectory()) {
        if (ent.name === "gen") continue;
        walk(full);
      } else if (ent.isFile()) {
        const ext = extname(ent.name);
        if (ext !== ".vue" && ext !== ".ts" && ext !== ".tsx") continue;
        if (ent.name.endsWith(".test.ts") || ent.name.endsWith(".spec.ts")) continue;
        const src = readFileSync(full, "utf8");
        for (const m of src.matchAll(/\blucide:([a-z0-9-]+)\b/g)) {
          names.add(m[1]);
        }
      }
    }
  };
  walk(dir);
  return names;
}

function collectCatppuccinNames(fileIconsPath: string): Set<string> {
  const names = new Set<string>(["file", "folder", "folder-open", "folder-src"]);
  const src = readFileSync(fileIconsPath, "utf8");
  for (const m of src.matchAll(/\b(?:icon|resolveName)\(([^)]+)\)/g)) {
    for (const str of m[1].matchAll(/"([a-z0-9-]+)"/g)) {
      names.add(str[1]);
    }
  }
  return names;
}

function iconifySubsetPlugin(): Plugin {
  const LUCIDE_ID = "virtual:iconify-lucide";
  const CATPPUCCIN_ID = "virtual:iconify-catppuccin";
  const RESOLVED_LUCIDE = "\0" + LUCIDE_ID;
  const RESOLVED_CATPPUCCIN = "\0" + CATPPUCCIN_ID;
  const fileIconsPath = resolve(webSrcDir, "fileIcons.ts");

  return {
    name: "iconify-subset",
    resolveId(id) {
      if (id === LUCIDE_ID) return RESOLVED_LUCIDE;
      if (id === CATPPUCCIN_ID) return RESOLVED_CATPPUCCIN;
    },
    load(id) {
      if (id === RESOLVED_LUCIDE) {
        const subset = subsetIconifyCollection("@iconify-json/lucide/icons.json", collectLucideNames(webSrcDir));
        return `export default ${JSON.stringify(subset)};`;
      }
      if (id === RESOLVED_CATPPUCCIN) {
        const subset = subsetIconifyCollection(
          "@iconify-json/catppuccin/icons.json",
          collectCatppuccinNames(fileIconsPath),
        );
        return `export default ${JSON.stringify(subset)};`;
      }
    },
    handleHotUpdate({ file, server }) {
      const normFile = file.replace(/\\/g, "/");
      const normSrcDir = webSrcDir.replace(/\\/g, "/");
      const normFileIcons = fileIconsPath.replace(/\\/g, "/");
      if (!normFile.startsWith(normSrcDir + "/")) return;
      const invalidate = (resolvedId: string) => {
        const mod = server.moduleGraph.getModuleById(resolvedId);
        if (mod) server.moduleGraph.invalidateModule(mod);
      };
      if (normFile === normFileIcons) {
        invalidate(RESOLVED_CATPPUCCIN);
      }
      if (normFile.endsWith(".vue") || normFile.endsWith(".ts") || normFile.endsWith(".tsx")) {
        invalidate(RESOLVED_LUCIDE);
      }
    },
  };
}

export default defineConfig({
  root: "web",
  base: "./",
  plugins: [
    iconifySubsetPlugin(),
    UnoCSS(),
    vue(),
    {
      // go:embed needs the directory to exist even before the first build.
      name: "keep-dist",
      closeBundle() {
        writeFileSync(resolve(outDir, ".gitkeep"), "");
      },
    },
  ],
  server: {
    port: 5183,
    strictPort: true,
    host: "127.0.0.1",
    // `pnpm dev:web` alone (no window): proxy the API to `x-chat serve -no-auth`.
    proxy: { "/api": { target: "http://127.0.0.1:4311", changeOrigin: true } },
  },
  test: {
    include: ["src/**/*.test.ts", "../packages/*/src/**/*.test.ts"],
  },
  build: {
    outDir,
    emptyOutDir: true,
    chunkSizeWarningLimit: 2500,
    target: "es2022",
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return;
          if (
            (id.includes("@codemirror/") && !id.includes("@codemirror/lang-")) ||
            id.includes("/codemirror/")
          ) {
            return "vendor-codemirror";
          }
          if (id.includes("@xterm/")) {
            return "vendor-xterm";
          }
          if (id.includes("@meowsora/bloub")) {
            return "vendor-bloub";
          }
          if (id.includes("@antdv-next/x") || id.includes("antdv-next")) {
            return "vendor-antdv";
          }
        },
      },
    },
  },
});
