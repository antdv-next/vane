/**
 * Builds the public site into `site-dist/`: the landing page (`site/`) at the
 * root and the remote web console (`web/`) under `app/`. Every path in it is
 * relative, so the same bundle is served by GitHub Pages (under /vane/) and by
 * the 1Panel servers (at the domain root).
 */
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("..", import.meta.url));
const webDist = join(root, "internal/webdist/dist");
const out = join(root, "site-dist");

const build = spawnSync("pnpm", ["exec", "vite", "build"], {
  cwd: root,
  stdio: "inherit",
  shell: process.platform === "win32",
});
if (build.status !== 0) process.exit(build.status ?? 1);

rmSync(out, { recursive: true, force: true });
cpSync(join(root, "site"), out, { recursive: true });
rmSync(join(out, "README.md"));
cpSync(webDist, join(out, "app"), { recursive: true });
rmSync(join(out, "app/.gitkeep"), { force: true });
writeFileSync(join(out, ".nojekyll"), "");

for (const file of ["index.html", "app/index.html"]) {
  if (!existsSync(join(out, file))) {
    console.error(`build-site: site-dist/${file} is missing`);
    process.exit(1);
  }
}
console.log("build-site: wrote site-dist/");
