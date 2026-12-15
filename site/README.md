# X-Chat landing page

A zero-build static landing page: `index.html`, `styles.css`, `main.js` and `assets/`.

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
- **Luminous layer** (bottom of `styles.css`): flowing light in the logo's palette
  (`--lu-*` tokens, sampled from `assets/logo.svg`) layered on the hairline grid: a hero
  aurora with pointer parallax, flowing gradient headlines, conic "border beams" on the
  primary CTA, hero capture and the demo window (only while the agent is working), a pointer
  spotlight that lights up grid hairlines, light tracing the page rails on scroll, and a
  one-pass sweep along each section's top line. Animated angles use `@property`. Scroll
  reveals only hide content under `html.motion`, which `main.js` sets, so the page stays
  visible without JS. With reduced motion the gradients stay and only the movement stops.
- **Assets**: `assets/*-real.webp` are genuine 2× Retina (`2720 × 1700`) captures from the live X-Chat v0.0.20 workbench encoded as pixel-exact lossless WebP (`cwebp -lossless -z 9`). Agent SVG icons mirror `web/src/components/ProviderIcon.vue` and brand colors mirror `uno.config.ts`.
- **GitHub stats**: star count and latest release tag are fetched from the public
  GitHub API (cached for an hour); the static fallbacks stay if the request fails.

## Deployment (GitHub Pages)

`.github/workflows/pages-remote.yml` publishes this landing page at the GitHub Pages root (`https://antdv-next.github.io/x-chat/`) and places the Vue remote web console at `/app/` (`https://antdv-next.github.io/x-chat/app/`). Legacy `?pair=`, `?data=`, `?host=`, and `?conv=` links arriving at the root are redirected to `./app/` before first paint.
