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

  /* ── Luminous motion: scroll reveal, pointer spotlight, parallax ─ */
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
              }, 900 + Number(el.style.getPropertyValue('--i') || 0) * 70);
            }
          }
        },
        { rootMargin: '0px 0px -8% 0px', threshold: 0.08 },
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

    // Pointer spotlight: hairline gaps of a grid light up around the cursor,
    // and every cell in that grid gets a matching wash of light.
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

    // Hero aurora parallax (-1 … 1 on each axis).
    const hero = document.querySelector('.hero');
    const aurora = hero?.querySelector('.aurora');

    function onMove(e) {
      last = e;
      if (!frame) frame = requestAnimationFrame(paintSpot);
      if (aurora && !reduceMotion.matches) {
        const r = hero.getBoundingClientRect();
        if (e.clientY >= r.top && e.clientY <= r.bottom) {
          aurora.style.setProperty('--px', ((e.clientX / innerWidth) * 2 - 1).toFixed(3));
          aurora.style.setProperty('--py', (((e.clientY - r.top) / r.height) * 2 - 1).toFixed(3));
        }
      }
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

  /* ── Gallery tabs (WAI-ARIA + caption sync) ───────────────── */
  const gTabs = [...document.querySelectorAll('.gallery-tabs [role="tab"]')];
  const gCap = document.getElementById('gallery-caption');

  function selectGalleryTab(tab, focus) {
    for (const t of gTabs) {
      const on = t === tab;
      t.setAttribute('aria-selected', String(on));
      t.tabIndex = on ? 0 : -1;
      document.getElementById(t.getAttribute('aria-controls')).hidden = !on;
    }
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
