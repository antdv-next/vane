# Vane landing page

A zero-build static landing page: `index.html`, `styles.css`, `main.js`, `agents.js` and `assets/`.

```bash
cd site && python3 -m http.server 4399   # or any static file server
```

- **Bilingual**: both English and Simplified Chinese copy live in the markup as
  `data-l="en"` / `data-l="zh"` siblings; CSS shows one based on `<html lang>`.
  The language is resolved before first paint (stored choice, else browser language)
  and toggled from the nav. Language-specific screenshots use `data-src-en` / `data-src-zh`.
- **Progressive enhancement**: the page is fully readable without JS. Scroll reveals
  and the hero tilt use native scroll-driven animations only where supported; all
  motion is gated on `prefers-reduced-motion: no-preference`. The live demo shows its
  final state when motion is reduced.
- **Drifting agents** (`agents.js`): the agent list is a plain grid of links without JS. With
  JS the agents drift around Vane and a strand links them only while they have a task. It
  pauses offscreen and from its own button, holds still on hover or focus, and renders one
  static frame when motion is reduced. The button below the stage switches to delegation,
  which mirrors a collaboration space: the lead plans, Vane dispatches to several agents at
  once, then returns the whole batch to the lead.
- **AE-grade motion & Hero WebGL shader** (bottom of `styles.css` + `main.js`): minimalist
  obsidian surfaces, Apple Liquid Glass pill buttons, and a restrained dark cobalt-silk
  WebGL GLSL shader behind the Hero (pauses offscreen via `IntersectionObserver`, renders
  a single static frame under `prefers-reduced-motion: reduce`), paired with staggered
  typography & rule-draw choreography, specular glass glint, 3D scroll-driven hero settle,
  rotating registration crosshairs, magnetic CTA, monochrome pointer hairline tracking,
  sliding segmented permission pill & gallery tab ink, clip-path diff unfolds, and
  synchronized architecture bus wave. All motion is gated on
  `prefers-reduced-motion: no-preference`.
- **Assets**: `assets/*-real.webp` are genuine 2× Retina (`2720 × 1700`) captures from the live X-Chat v0.0.20 workbench encoded as pixel-exact lossless WebP (`cwebp -lossless -z 9`). Agent SVG icons mirror `web/src/components/ProviderIcon.vue` and brand colors mirror `uno.config.ts`.
- **GitHub stats**: star count and latest release tag are fetched from the public
  GitHub API (cached for an hour); the static fallbacks stay if the request fails.

## Deployment

`pnpm build:site` assembles `site-dist/`: this landing page at the root and the Vue remote web console under `app/`. All paths are relative, so one bundle serves both targets below. Legacy `?pair=`, `?data=`, `?host=`, and `?conv=` links arriving at the root are redirected to `./app/` before first paint.

### GitHub Pages

`.github/workflows/pages-remote.yml` publishes it to `https://antdv-next.github.io/vane/` (console at `https://antdv-next.github.io/vane/app/`, the app's default pairing URL).

### 1Panel servers

`.github/workflows/deploy-site.yml` deploys every push to `main` that passes CI, through [deploy-1panel](https://github.com/aibayanyu20/deploy-1panel); it can also be started by hand on `main`. Each server is a GitHub Environment, so adding one is a settings change:

| Where | Name | Kind | Example |
|---|---|---|---|
| Each environment | `ONEPANEL_BASE_URL` | secret | `https://203.0.113.7:12345` |
| Each environment | `ONEPANEL_API_KEY` | secret | |
| Each environment | `ONEPANEL_KEY_ID` | secret, optional | |
| Each environment | `ONEPANEL_SITE` | variable | `vane.example.com` |
| Each environment | `ONEPANEL_VERIFY_URL` | variable, optional | `https://vane.example.com` |
| Each environment | `ONEPANEL_SIGNATURE` | variable, optional | `hmac-sha256` |
| Repository | `DEPLOY_TARGETS` | variable | `["production","production-cn"]` |

Create the static website in 1Panel first, and set `DEPLOY_TARGETS` last: the workflow is skipped until it exists. The site must own its website, since a deploy switches the website's whole root. Serve it over HTTPS.

`.github/workflows/rollback-site.yml` points a server back at an earlier release (the last 5 are kept).
