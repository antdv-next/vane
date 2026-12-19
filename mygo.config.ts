import { defineConfig } from "mygo-cli";
import pkg from "./package.json" with { type: "json" };

export default defineConfig({
  // `name` decides the Windows executable file name (Vane.exe). mygo's
  // updater keeps the *running* executable's name across an update
  // (updater.go swapFiles), so renaming this after a release leaves old
  // installs running the old version forever while the update window keeps
  // offering the new one. scripts/check-app-name.mjs guards this baseline.
  name: "Vane",
  slug: "vane",
  identifier: "com.antdvnext.vane",
  version: pkg.version,
  copyright: "© 2026 Antdv Next Team",
  license: "MIT",
  icon: "resources/icon.png",

  devUrl: "http://127.0.0.1:5183",
  devCommand: "pnpm dev:web",
  buildCommand: "pnpm build:web",
  // The frontend is embedded by internal/webdist (go:embed) so that the
  // `serve` mode can reach it too; mygo.SetFrontend hands it to the window.
  bindings: "web/src/gen/mygo.ts",
  out: "build",
  linux: { maintainer: "Antdv Next Team <aibayanyu@gmail.com>" },
  // Signed updates: `mygo build` signs the release archives and manifests
  // with the private half of this key, the MYGO_UPDATER_PRIVATE_KEY secret.
  // A build without it (development, `pnpm build` from a checkout) still
  // works but writes no update files.
  updates: {
    publicKey: "cCsxdOFK4zIUtzDmAU2UihR0ly3rV6YJXrT7n1qZjR8=",
    // The project was renamed x-chat -> vane in 0.0.23. Point the update
    // feed at the current repository instead of relying on GitHub's 301
    // redirect from the old name, which is not guaranteed forever.
    github: "antdv-next/vane",
  },
});
