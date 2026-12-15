// Antdv Next X-Chat landing page — progressive enhancements only. Fully readable without JS.
(() => {
  const root = document.documentElement;
  const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const isZh = () => root.lang.toLowerCase().startsWith('zh');

  /* ── Language ─────────────────────────────────────────────── */
  const META = {
    en: {
      title: 'Antdv Next X-Chat — every coding agent, one transparent workbench',
      desc: 'A local-first desktop and web workbench for Claude Code, Codex, Qoder, Antigravity, OpenCode and any ACP agent — every thought, tool call and diff laid out for review.',
    },
    zh: {
      title: 'Antdv Next X-Chat — 本机所有编程 Agent，一个透明的工作台',
      desc: '本地优先的桌面与 Web 编程工作台，通过 ACP 连接 Claude Code、Codex、Qoder、Antigravity、OpenCode 等 Agent，思考、工具调用与代码 Diff 每一步清晰可见。',
    },
  };

  function applyLang() {
    const key = isZh() ? 'zh' : 'en';
    document.title = META[key].title;
    document.querySelector('meta[name="description"]')?.setAttribute('content', META[key].desc);
    for (const img of document.querySelectorAll('img[data-alt-en]')) {
      img.alt = img.getAttribute(`data-alt-${key}`);
    }
  }

  function setLang(lang) {
    root.lang = lang;
    try {
      localStorage.setItem('xchat-lang', lang);
    } catch {}
    applyLang();
  }

  document.getElementById('lang-toggle')?.addEventListener('click', () => {
    setLang(isZh() ? 'en' : 'zh-CN');
  });

  addEventListener('storage', (e) => {
    if (e.key === 'xchat-lang' && e.newValue) {
      root.lang = e.newValue;
      applyLang();
    }
  });

  applyLang();

  /* ── Tactile motion: scroll reveal & optical hairline tracking ─ */
  // Everything here is decorative; the page is complete without it.
  (() => {
    const finePointer = matchMedia('(hover: hover) and (pointer: fine)');

    // Scroll reveal. Hidden state only exists under html.motion, which is set
    // here, so the page stays fully visible without JS or with reduced motion.
    // [selector, class]: rv-c reveals a grid cell's contents, not the cell.
    const REVEAL = [
      ['.band-head', 'rv'],
      ['.agent-matrix > li', 'rv-c'],
      ['.agent-custom-bar', 'rv'],
      ['.demo-split', 'rv'],
      ['.bento-matrix > .cell', 'rv-c'],
      ['.gallery-frame', 'rv'],
      ['.arch-grid > li', 'rv-c'],
      ['.facts-grid > li', 'rv-c'],
      ['.start-split > *', 'rv'],
      ['.final-inner', 'rv'],
    ];
    if (!reduceMotion.matches && 'IntersectionObserver' in window) {
      root.classList.add('motion');
      const io = new IntersectionObserver(
        (entries) => {
          for (const e of entries) {
            if (!e.isIntersecting) continue;
            const el = e.target;
            io.unobserve(el);
            el.classList.add('is-in');
            if (el.classList.contains('rv') || el.classList.contains('rv-c')) {
              // Drop the reveal classes afterwards so hover transitions are not delayed.
              setTimeout(() => {
                el.classList.remove('rv', 'rv-c', 'is-in');
                el.style.removeProperty('--i');
              }, 700 + Number(el.style.getPropertyValue('--i') || 0) * 42);
            }
          }
        },
        { rootMargin: '0px 0px -6% 0px', threshold: 0.06 },
      );
      for (const [sel, cls] of REVEAL) {
        document.querySelectorAll(sel).forEach((el) => {
          const siblings = el.parentElement ? [...el.parentElement.children] : [];
          const i = sel.includes('>') ? siblings.indexOf(el) : 0;
          el.classList.add(cls);
          if (i > 0) el.style.setProperty('--i', String(Math.min(i, 9)));
          io.observe(el);
        });
      }
      document.querySelectorAll('.band').forEach((b) => io.observe(b));
    }

    // Monochrome optical hairline tracking: 1px grid gaps catch subtle light
    // near the cursor without colored glow.
    const GRIDS = '.agent-matrix, .bento-matrix, .arch-grid, .facts-grid';
    let lit = null;
    let frame = 0;
    let last = null;

    function paintSpot() {
      frame = 0;
      const e = last;
      const grid = e && e.target instanceof Element ? e.target.closest(GRIDS) : null;
      if (grid !== lit) {
        lit?.classList.remove('is-lit');
        grid?.classList.add('is-lit');
        lit = grid;
      }
      if (!grid) return;
      const r = grid.getBoundingClientRect();
      grid.style.setProperty('--gx', `${e.clientX - r.left}px`);
      grid.style.setProperty('--gy', `${e.clientY - r.top}px`);
      for (const cell of grid.children) {
        const c = cell.getBoundingClientRect();
        cell.style.setProperty('--mx', `${e.clientX - c.left}px`);
        cell.style.setProperty('--my', `${e.clientY - c.top}px`);
      }
    }

    function onMove(e) {
      last = e;
      if (!frame) frame = requestAnimationFrame(paintSpot);
    }

    function bindPointer() {
      if (finePointer.matches) {
        addEventListener('pointermove', onMove, { passive: true });
      } else {
        removeEventListener('pointermove', onMove);
        lit?.classList.remove('is-lit');
        lit = null;
      }
    }
    document.documentElement.addEventListener('pointerleave', () => {
      lit?.classList.remove('is-lit');
      lit = null;
    });
    finePointer.addEventListener('change', bindPointer);
    bindPointer();

    // Subtle magnetic micro-pull on primary CTAs (fine pointer + motion only)
    document.querySelectorAll('.btn-primary').forEach((btn) => {
      btn.addEventListener('pointermove', (e) => {
        if (!finePointer.matches || reduceMotion.matches) return;
        const r = btn.getBoundingClientRect();
        const dx = ((e.clientX - r.left) / r.width - 0.5) * 7;
        const dy = ((e.clientY - r.top) / r.height - 0.5) * 5;
        btn.style.setProperty('--mag-x', `${dx.toFixed(2)}px`);
        btn.style.setProperty('--mag-y', `${dy.toFixed(2)}px`);
      });
      btn.addEventListener('pointerleave', () => {
        btn.style.setProperty('--mag-x', '0px');
        btn.style.setProperty('--mag-y', '0px');
      });
    });

    /* ── Finale WebGL Shader: Obsidian Fluted-Glass Caustics ──── */
    const canvas = document.getElementById('final-shader');
    const finalSection = canvas?.closest('.final');
    if (canvas && finalSection) {
      const gl = canvas.getContext('webgl', {
        alpha: false,
        antialias: false,
        depth: false,
        stencil: false,
        powerPreference: 'low-power',
      });
      if (gl) {
        const VERT = `
          attribute vec2 a_pos;
          void main() { gl_Position = vec4(a_pos, 0.0, 1.0); }
        `;
        const FRAG = `
          precision highp float;
          uniform vec2 u_res;
          uniform float u_time;
          uniform vec2 u_mouse;
          uniform float u_hover;

          float hash(vec2 p) {
            p = fract(p * vec2(123.34, 456.21));
            p += dot(p, p + 45.32);
            return fract(p.x * p.y);
          }

          float noise(vec2 p) {
            vec2 i = floor(p);
            vec2 f = fract(p);
            f = f * f * (3.0 - 2.0 * f);
            float a = hash(i);
            float b = hash(i + vec2(1.0, 0.0));
            float c = hash(i + vec2(0.0, 1.0));
            float d = hash(i + vec2(1.0, 1.0));
            return mix(mix(a, b, f.x), mix(c, d, f.x), f.y);
          }

          float fbm(vec2 p) {
            float v = 0.0;
            float a = 0.5;
            mat2 rot = mat2(0.80, -0.60, 0.60, 0.80);
            for (int i = 0; i < 5; i++) {
              v += a * noise(p);
              p = rot * p * 2.03 + vec2(17.1, 31.7);
              a *= 0.5;
            }
            return v;
          }

          float field(vec2 p, float t, float rib, out vec2 qOut, out vec2 rOut) {
            qOut = vec2(
              fbm(p * 1.42 + vec2(0.0, t * 0.62) + rib),
              fbm(p * 1.42 + vec2(5.2, -t * 0.48) - rib)
            );
            rOut = vec2(
              fbm(p * 1.85 + 2.55 * qOut + vec2(1.7, 9.2) + t * 0.34),
              fbm(p * 1.85 + 2.55 * qOut + vec2(8.3, 2.8) - t * 0.26)
            );
            return fbm(p * 1.62 + 2.35 * rOut);
          }

          void main() {
            vec2 uv = gl_FragCoord.xy / u_res;
            float minDim = min(u_res.x, u_res.y);
            vec2 p = (gl_FragCoord.xy - 0.5 * u_res) / minDim;

            // Subtle architectural fluted-glass vertical ribs
            float ribFreq = 28.0;
            float rib = sin(uv.x * ribFreq * 3.14159265) * 0.013;

            // Damped optical lens pull toward cursor
            vec2 m = (u_mouse - 0.5) * (u_res / minDim);
            vec2 dM = p - m;
            float distM = length(dM);
            float lens = exp(-distM * distM * 5.2) * u_hover;
            p -= dM * lens * 0.17;

            float t = u_time * 0.17;
            vec2 q, r;
            float f = field(p, t, rib, q, r);

            // Micro optical dispersion along sharp caustic ridge (borosilicate glass feel, zero neon)
            vec2 q2, r2;
            float fShift = field(p + vec2(0.012, 0.0), t, rib, q2, r2);

            float ridge = pow(clamp(1.0 - abs(f * 2.0 - 1.0), 0.0, 1.0), 4.0);
            float ridgeShift = pow(clamp(1.0 - abs(fShift * 2.0 - 1.0), 0.0, 1.0), 4.2);
            float ridgeSub = pow(clamp(1.0 - abs(length(q - 0.5) * 2.15 - 0.54), 0.0, 1.0), 4.8);
            float caustic = ridge * 0.78 + ridgeSub * 0.44;

            // Fluted-glass specular catch modulated by fluid warp
            float fluteSpec = pow(0.5 + 0.5 * cos(uv.x * ribFreq * 6.2831853 + r.x * 2.6), 6.0);
            float glassCatch = fluteSpec * (0.14 + ridge * 0.52);

            // Radial architectural falloff centered behind the glass-box headline
            float rad = length((uv - vec2(0.5, 0.48)) * vec2(1.28, 1.42));
            float mask = smoothstep(0.98, 0.06, rad);

            float cursorBloom = exp(-distM * distM * 6.8) * u_hover * 0.26;

            // Pure obsidian -> cool slate -> brushed platinum -> crisp optical white
            vec3 baseCol = vec3(0.0353, 0.0392, 0.0510); // #090a0d
            vec3 slateCol = vec3(0.115, 0.140, 0.192);
            vec3 silverCol = vec3(0.70, 0.76, 0.86);
            vec3 whiteCol = vec3(0.96, 0.98, 1.0);

            vec3 col = baseCol;
            col = mix(col, slateCol, smoothstep(0.16, 0.80, f) * mask * 0.92);
            col += silverCol * (caustic * 0.38 + glassCatch * 0.18) * mask;

            // Delicate borosilicate specular dispersion (cool silver-white + whisper ice edge)
            vec3 disp = vec3(ridge * 0.96, mix(ridge, ridgeShift, 0.5), ridgeShift * 1.06);
            col += whiteCol * (pow(disp, vec3(2.1)) * 0.30 + cursorBloom * (0.45 + caustic * 0.95)) * mask;

            // Seamless fade into #090a0d at all four borders
            float edgeY = smoothstep(0.0, 0.24, uv.y) * smoothstep(1.0, 0.76, uv.y);
            float edgeX = smoothstep(0.0, 0.14, uv.x) * smoothstep(1.0, 0.86, uv.x);
            col = mix(baseCol, col, edgeY * edgeX);

            // Filmic dither to eliminate dark-tone 8-bit banding
            col += (hash(gl_FragCoord.xy + fract(u_time)) - 0.5) / 255.0;

            gl_FragColor = vec4(col, 1.0);
          }
        `;

        const compile = (type, src) => {
          const sh = gl.createShader(type);
          gl.shaderSource(sh, src);
          gl.compileShader(sh);
          if (!gl.getShaderParameter(sh, gl.COMPILE_STATUS)) {
            gl.deleteShader(sh);
            return null;
          }
          return sh;
        };

        const vs = compile(gl.VERTEX_SHADER, VERT);
        const fs = compile(gl.FRAGMENT_SHADER, FRAG);
        if (vs && fs) {
          const prog = gl.createProgram();
          gl.attachShader(prog, vs);
          gl.attachShader(prog, fs);
          gl.linkProgram(prog);
          if (gl.getProgramParameter(prog, gl.LINK_STATUS)) {
            gl.useProgram(prog);
            const buf = gl.createBuffer();
            gl.bindBuffer(gl.ARRAY_BUFFER, buf);
            gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW);
            const loc = gl.getAttribLocation(prog, 'a_pos');
            gl.enableVertexAttribArray(loc);
            gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);

            const uRes = gl.getUniformLocation(prog, 'u_res');
            const uTime = gl.getUniformLocation(prog, 'u_time');
            const uMouse = gl.getUniformLocation(prog, 'u_mouse');
            const uHover = gl.getUniformLocation(prog, 'u_hover');

            let w = 1;
            let h = 1;
            let inView = false;
            let rafId = 0;
            let simTime = 3.8;
            let prevTs = 0;
            let tx = 0.5;
            let ty = 0.5;
            let mx = 0.5;
            let my = 0.5;
            let hoverTarget = 0;
            let hoverVal = 0;

            const resize = () => {
              const r = finalSection.getBoundingClientRect();
              const dpr = Math.min(window.devicePixelRatio || 1, 1.5);
              w = Math.max(1, Math.round(r.width * dpr));
              h = Math.max(1, Math.round(r.height * dpr));
              if (canvas.width !== w || canvas.height !== h) {
                canvas.width = w;
                canvas.height = h;
                gl.viewport(0, 0, w, h);
              }
            };

            const draw = (ts) => {
              rafId = 0;
              const dt = prevTs ? Math.min((ts - prevTs) / 1000, 0.05) : 0;
              prevTs = ts;
              if (!reduceMotion.matches) simTime += dt;

              const ease = Math.min(1, dt * 6.5 || 0.12);
              mx += (tx - mx) * ease;
              my += (ty - my) * ease;
              hoverVal += (hoverTarget - hoverVal) * ease;

              gl.uniform2f(uRes, w, h);
              gl.uniform1f(uTime, simTime);
              gl.uniform2f(uMouse, mx, my);
              gl.uniform1f(uHover, hoverVal);
              gl.drawArrays(gl.TRIANGLES, 0, 3);
              canvas.classList.add('is-ready');

              if (inView && !document.hidden && !reduceMotion.matches) {
                rafId = requestAnimationFrame(draw);
              }
            };

            const kick = () => {
              resize();
              if (!rafId) {
                prevTs = 0;
                rafId = requestAnimationFrame(draw);
              }
            };

            const stop = () => {
              if (rafId) {
                cancelAnimationFrame(rafId);
                rafId = 0;
              }
            };

            finalSection.addEventListener('pointermove', (e) => {
              if (!finePointer.matches || reduceMotion.matches) return;
              const r = finalSection.getBoundingClientRect();
              tx = (e.clientX - r.left) / Math.max(1, r.width);
              ty = 1 - (e.clientY - r.top) / Math.max(1, r.height);
              hoverTarget = 1;
            }, { passive: true });
            finalSection.addEventListener('pointerleave', () => {
              hoverTarget = 0;
            });

            if ('ResizeObserver' in window) {
              new ResizeObserver(() => {
                resize();
                if (inView) kick();
              }).observe(finalSection);
            } else {
              addEventListener('resize', () => {
                resize();
                if (inView) kick();
              });
            }

            const shIO = new IntersectionObserver(
              ([entry]) => {
                inView = entry.isIntersecting;
                if (inView) kick();
                else stop();
              },
              { rootMargin: '120px 0px' },
            );
            shIO.observe(finalSection);

            document.addEventListener('visibilitychange', () => {
              if (document.hidden) stop();
              else if (inView) kick();
            });
            reduceMotion.addEventListener('change', () => {
              stop();
              if (inView) kick();
            });
          }
        }
      }
    }
  })();

  /* ── Active-section nav tracking ──────────────────────────── */
  const navLinks = [...document.querySelectorAll('.nav-links a[data-nav]')];
  const sections = navLinks.map((a) => document.getElementById(a.dataset.nav)).filter(Boolean);
  if (sections.length) {
    const setCurrent = (id) => {
      navLinks.forEach((a) => a.classList.toggle('is-current', a.dataset.nav === id));
    };
    const navIO = new IntersectionObserver(
      (entries) => {
        const visible = entries
          .filter((e) => e.isIntersecting)
          .sort((a, b) => b.intersectionRatio - a.intersectionRatio)[0];
        if (visible) setCurrent(visible.target.id);
      },
      { rootMargin: '-22% 0px -60% 0px', threshold: [0, 0.25, 0.5] },
    );
    sections.forEach((s) => navIO.observe(s));
  }

  /* ── Download button: name visitor OS ─────────────────────── */
  const platform = (navigator.userAgentData?.platform || navigator.platform || navigator.userAgent || '').toLowerCase();
  const os = /mac|iphone|ipad/.test(platform) ? 'macOS' : /win/.test(platform) ? 'Windows' : /linux|x11/.test(platform) ? 'Linux' : '';
  if (os && !/android|iphone|ipad/.test(navigator.userAgent.toLowerCase())) {
    document.querySelectorAll('[data-os-suffix]').forEach((el) => (el.textContent = ` for ${os}`));
    document.querySelectorAll('[data-os-suffix-zh]').forEach((el) => (el.textContent = ` ${os} 版`));
  }

  /* ── GitHub stars + latest release (1h cache, best effort) ── */
  const CACHE_KEY = 'xchat-gh';
  const fmt = (n) => (n >= 1000 ? `${(n / 1000).toFixed(n >= 10000 ? 0 : 1)}k` : String(n));

  function paintGitHub({ stars, tag }) {
    if (typeof stars === 'number') {
      document.querySelectorAll('[data-stars]').forEach((el) => {
        el.textContent = fmt(stars);
        el.hidden = false;
      });
    }
    if (tag) document.querySelectorAll('[data-version]').forEach((el) => (el.textContent = tag));
  }

  (async () => {
    try {
      const cached = JSON.parse(localStorage.getItem(CACHE_KEY) || 'null');
      if (cached && Date.now() - cached.at < 3600_000) return paintGitHub(cached);
    } catch {}
    try {
      const [repo, rel] = await Promise.all([
        fetch('https://api.github.com/repos/antdv-next/x-chat').then((r) => (r.ok ? r.json() : null)),
        fetch('https://api.github.com/repos/antdv-next/x-chat/releases/latest').then((r) => (r.ok ? r.json() : null)),
      ]);
      const data = { stars: repo?.stargazers_count, tag: rel?.tag_name, at: Date.now() };
      paintGitHub(data);
      try {
        localStorage.setItem(CACHE_KEY, JSON.stringify(data));
      } catch {}
    } catch {}
  })();

  /* ── Gallery tabs (WAI-ARIA + caption sync + sliding ink) ─── */
  const gTabList = document.querySelector('.gallery-tabs');
  const gInk = gTabList?.querySelector('.gallery-ink');
  const gTabs = [...document.querySelectorAll('.gallery-tabs [role="tab"]')];
  const gCap = document.getElementById('gallery-caption');

  function syncGalleryInk(tab) {
    if (!gTabList || !gInk || !tab) return;
    gInk.style.width = `${tab.offsetWidth}px`;
    gInk.style.transform = `translate3d(${tab.offsetLeft}px, ${tab.offsetTop + tab.offsetHeight - 1.5}px, 0)`;
    gTabList.classList.add('has-ink');
  }

  function selectGalleryTab(tab, focus) {
    for (const t of gTabs) {
      const on = t === tab;
      t.setAttribute('aria-selected', String(on));
      t.tabIndex = on ? 0 : -1;
      document.getElementById(t.getAttribute('aria-controls')).hidden = !on;
    }
    syncGalleryInk(tab);
    if (gCap) {
      const en = tab.dataset.capEn || '';
      const zh = tab.dataset.capZh || '';
      gCap.innerHTML = `<span data-l="en">${en}</span><span data-l="zh">${zh}</span>`;
    }
    if (focus) tab.focus();
  }

  gTabs.forEach((tab, i) => {
    tab.addEventListener('click', () => selectGalleryTab(tab));
    tab.addEventListener('keydown', (e) => {
      const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: gTabs.length - 1 }[e.key];
      if (next === undefined) return;
      e.preventDefault();
      selectGalleryTab(gTabs[(next + gTabs.length) % gTabs.length], true);
    });
  });

  if (gTabList && gInk && gTabs.length) {
    const syncActiveInk = () => {
      const active = gTabs.find((t) => t.getAttribute('aria-selected') === 'true') || gTabs[0];
      syncGalleryInk(active);
    };
    requestAnimationFrame(syncActiveInk);
    if ('ResizeObserver' in window) {
      new ResizeObserver(syncActiveInk).observe(gTabList);
    }
    document.getElementById('lang-toggle')?.addEventListener('click', () => requestAnimationFrame(syncActiveInk));
  }

  /* ── Quick-start CLI tabs + smart Copy button ─────────────── */
  const cTabs = [...document.querySelectorAll('[data-code-tab]')];
  const cPanels = [...document.querySelectorAll('[data-code-panel]')];
  const copyBtn = document.getElementById('code-copy-btn');
  let activeCode = 'serve';

  function selectCodeTab(tab, focus) {
    activeCode = tab.dataset.codeTab;
    cTabs.forEach((t) => {
      const on = t === tab;
      t.setAttribute('aria-selected', String(on));
      t.tabIndex = on ? 0 : -1;
    });
    cPanels.forEach((p) => {
      p.hidden = p.dataset.codePanel !== activeCode;
    });
    if (focus) tab.focus();
  }

  cTabs.forEach((tab, i) => {
    tab.addEventListener('click', () => selectCodeTab(tab));
    tab.addEventListener('keydown', (e) => {
      const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: cTabs.length - 1 }[e.key];
      if (next === undefined) return;
      e.preventDefault();
      selectCodeTab(cTabs[(next + cTabs.length) % cTabs.length], true);
    });
  });

  copyBtn?.addEventListener('click', async () => {
    const panel = document.querySelector(`[data-code-panel="${activeCode}"]`);
    const text = panel?.textContent.trim() ?? '';
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      return;
    }
    const label = copyBtn.querySelector('.copy-label');
    const original = label.innerHTML;
    label.innerHTML = '<span data-l="en">Copied</span><span data-l="zh">已复制</span>';
    copyBtn.classList.add('is-copied');
    setTimeout(() => {
      label.innerHTML = original;
      copyBtn.classList.remove('is-copied');
    }, 1500);
  });

  /* ── Interactive agent & model picker mini-preview ────────── */
  const vizSwitch = document.getElementById('viz-switch');
  const vizModels = document.getElementById('viz-models');
  if (vizSwitch && vizModels) {
    const CATALOG = {
      claude: { icon: '#ag-claude', color: '#d97757', models: ['Claude Opus 4.6', 'Claude Sonnet 4.6', 'Claude Haiku 4.5', 'Default (recommended)'] },
      codex: { icon: '#ag-codex', color: '#f1f4f9', models: ['GPT-5.4', 'o3-pro', 'GPT-5.3 Codex', 'Default (recommended)'] },
      qoder: { icon: '#ag-qoder', color: '#2adb5c', models: ['Auto (default)', 'Ultimate', 'Fast', 'Efficient'] },
      antigravity: { icon: '#ag-antigravity', color: '#4285f4', models: ['Gemini 3 Pro', 'Gemini 3 Flash', 'Claude Opus 4.6', 'Default (recommended)'] },
      opencode: { icon: '#ag-opencode', color: '#f1f4f9', models: ['Claude Sonnet 4.6', 'GPT-5.4', 'DeepSeek V3.2', 'Local Ollama'] },
    };
    const railBtns = [...vizSwitch.querySelectorAll('.rail-dot[data-agent]')];
    let selectedModel = 0;

    function renderAgent(id) {
      const cfg = CATALOG[id];
      if (!cfg) return;
      railBtns.forEach((b) => {
        const on = b.dataset.agent === id;
        b.classList.toggle('is-on', on);
        b.setAttribute('aria-selected', String(on));
      });
      vizModels.innerHTML = cfg.models
        .map(
          (m, idx) =>
            `<li class="${idx === selectedModel ? 'is-on' : ''}" data-idx="${idx}"><svg class="ag-i ag-i-sm" style="--c:${cfg.color}" aria-hidden="true"><use href="${cfg.icon}"/></svg><span>${m}</span>${idx === selectedModel ? '<svg class="i i-xs" aria-hidden="true"><use href="#i-check"/></svg>' : ''}</li>`,
        )
        .join('');
    }

    railBtns.forEach((btn) => {
      btn.addEventListener('click', () => {
        selectedModel = 0;
        renderAgent(btn.dataset.agent);
      });
    });

    vizModels.addEventListener('click', (e) => {
      const li = e.target.closest('li[data-idx]');
      if (!li) return;
      selectedModel = Number(li.dataset.idx);
      const active = railBtns.find((b) => b.classList.contains('is-on'))?.dataset.agent || 'claude';
      renderAgent(active);
    });
  }

  /* ── Interactive Live Demo: phase scrubbing + clickable perm ─ */
  const section = document.querySelector('.demo-section');
  const win = document.getElementById('demo-window');
  const replay = document.getElementById('demo-replay');
  if (!section || !win) return;

  const steps = new Map();
  for (const el of win.querySelectorAll('[data-step]')) {
    const n = Number(el.dataset.step);
    if (!steps.has(n)) steps.set(n, []);
    steps.get(n).push(el);
  }
  const phaseBtns = [...section.querySelectorAll('.phase-btn[data-phase]')];
  const deck = document.getElementById('demo-deck');
  const perm = win.querySelector('.xc-perm');
  const allowBtn = win.querySelector('.xc-pbtn-allow');
  const deniedBanner = document.getElementById('demo-denied');
  const planEl = document.getElementById('demo-plan');
  const planItems = [...win.querySelectorAll('[data-plan-item]')];
  const planFill = document.getElementById('demo-plan-fill');
  const planCount = document.getElementById('demo-plan-count');

  // [step, delay (ms), phase, isRunningRow, planDone]
  const SCRIPT = [
    [1, 500, null, false, 0],
    [2, 650, 'trace', false, 0],
    [3, 800, 'trace', true, 0],
    [4, 900, 'trace', true, 0],
    [5, 900, 'trace', true, 1],
    [6, 1100, 'diff', false, 1],
    [7, 2300, 'perm', false, 1],
    [8, 1150, 'trace', true, 2],
    [9, 800, 'diff', false, 3],
    [10, 0, 'diff', false, 3],
  ];

  let run = 0;
  let permResolver = null;
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  function setPlan(done) {
    const total = planItems.length || 3;
    if (planFill) planFill.style.width = `${Math.round((done / total) * 100)}%`;
    if (planCount) planCount.textContent = `${done}/${total}`;
    planEl?.classList.toggle('all-done', done >= total);
    planItems.forEach((li, i) => {
      li.dataset.state = i < done ? 'completed' : i === done ? 'in_progress' : 'pending';
    });
  }

  function setPhase(phase) {
    phaseBtns.forEach((btn) => btn.classList.toggle('is-active', btn.dataset.phase === phase));
  }

  function clearRunning() {
    win.querySelectorAll('.is-running').forEach((el) => el.classList.remove('is-running'));
  }

  function showFinal() {
    section.classList.remove('demo-armed');
    steps.forEach((els) => els.forEach((el) => el.classList.add('is-shown')));
    clearRunning();
    perm?.classList.add('is-resolved');
    deck?.classList.remove('has-perm');
    if (deniedBanner) deniedBanner.hidden = true;
    win.classList.add('is-done');
    setPlan(3);
    setPhase('diff');
  }

  function reset() {
    section.classList.add('demo-armed');
    win.classList.remove('is-done');
    steps.forEach((els) => els.forEach((el) => el.classList.remove('is-shown', 'is-running')));
    perm?.classList.remove('is-resolved');
    deck?.classList.remove('has-perm');
    allowBtn?.classList.remove('is-pressed');
    if (deniedBanner) deniedBanner.hidden = true;
    setPlan(0);
    setPhase(null);
  }

  // Jump directly to a phase when user clicks one of the 3 numbered phase buttons.
  function jumpTo(targetStep) {
    run++;
    permResolver = null;
    if (targetStep >= 10) return showFinal();
    reset();
    let lastPlan = 0;
    let lastPhase = null;
    for (const [n, , phase, isRow, planDone] of SCRIPT) {
      if (n > targetStep) break;
      clearRunning();
      const els = steps.get(n) || [];
      els.forEach((el) => el.classList.add('is-shown'));
      if (n === targetStep && isRow) {
        els.find((el) => el.tagName === 'LI')?.classList.add('is-running');
      }
      lastPlan = planDone;
      if (phase) lastPhase = phase;
    }
    setPlan(lastPlan);
    setPhase(lastPhase);
    if (targetStep === 7) {
      deck?.classList.add('has-perm');
      // Wait for user click on Allow / Deny interactively!
      const id = run;
      permResolver = (decision) => {
        if (id !== run) return;
        permResolver = null;
        perm?.classList.add('is-resolved');
        deck?.classList.remove('has-perm');
        if (decision === 'deny') {
          if (deniedBanner) deniedBanner.hidden = false;
          return;
        }
        continueFrom(8, id);
      };
    }
  }

  async function continueFrom(startStep, id) {
    let running = null;
    for (const [n, wait, phase, isRow, planDone] of SCRIPT) {
      if (n < startStep) continue;
      if (id !== run) return;
      running?.classList.remove('is-running');
      running = null;
      const els = steps.get(n) || [];
      els.forEach((el) => el.classList.add('is-shown'));
      if (isRow) {
        const row = els.find((el) => el.tagName === 'LI');
        if (row) {
          row.classList.add('is-running');
          running = row;
        }
      }
      setPlan(planDone);
      if (phase) setPhase(phase);
      if (n === 7) {
        deck?.classList.add('has-perm');
        const decision = await new Promise((resolve) => {
          permResolver = resolve;
          setTimeout(() => {
            if (permResolver === resolve) {
              permResolver = null;
              allowBtn?.classList.add('is-pressed');
              setTimeout(() => resolve('auto-allow'), 400);
            }
          }, wait - 400);
        });
        if (id !== run) return;
        perm?.classList.add('is-resolved');
        deck?.classList.remove('has-perm');
        if (decision === 'deny') {
          if (deniedBanner) deniedBanner.hidden = false;
          return;
        }
        continue;
      }
      await sleep(wait);
    }
    if (id !== run) return;
    running?.classList.remove('is-running');
    win.classList.add('is-done');
    await sleep(600);
    if (id === run) section.classList.remove('demo-armed');
  }

  function play() {
    const id = ++run;
    permResolver = null;
    reset();
    continueFrom(1, id);
  }

  // Interactive permission buttons inside the demo window
  win.querySelectorAll('[data-perm-act]').forEach((btn) => {
    btn.addEventListener('click', () => {
      if (!permResolver) return;
      const resolve = permResolver;
      permResolver = null;
      resolve(btn.dataset.permAct);
    });
  });

  // Clickable left-hand phase scrubbers
  phaseBtns.forEach((btn) => {
    btn.addEventListener('click', () => {
      jumpTo(Number(btn.dataset.jump));
    });
  });

  function init() {
    if (reduceMotion.matches) {
      run++;
      showFinal();
      return;
    }
    reset();
    const io = new IntersectionObserver(
      ([entry]) => {
        if (entry.isIntersecting) {
          io.disconnect();
          play();
        }
      },
      { threshold: 0.25 },
    );
    io.observe(win);
  }

  replay?.addEventListener('click', play);
  reduceMotion.addEventListener('change', init);
  init();
})();
