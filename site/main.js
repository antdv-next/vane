// X-Chat landing page — progressive enhancements only. Everything readable without JS.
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
    for (const img of document.querySelectorAll('img[data-src-en]')) {
      const src = img.getAttribute(`data-src-${key}`);
      if (src && img.getAttribute('src') !== src) img.src = src;
    }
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

  // Stay in sync if another tab flips the language.
  addEventListener('storage', (e) => {
    if (e.key === 'xchat-lang' && e.newValue) {
      root.lang = e.newValue;
      applyLang();
    }
  });

  applyLang();

  /* ── Nav: gain a surface once the page scrolls ────────────── */
  const nav = document.querySelector('.nav');
  const sentinel = document.createElement('div');
  sentinel.setAttribute('aria-hidden', 'true');
  sentinel.style.cssText = 'position:absolute;top:0;height:8px;width:1px;';
  document.body.prepend(sentinel);
  new IntersectionObserver(([entry]) => {
    nav?.classList.toggle('is-scrolled', !entry.isIntersecting);
  }).observe(sentinel);

  /* ── Download button: name the visitor's OS ───────────────── */
  const platform = (navigator.userAgentData?.platform || navigator.platform || navigator.userAgent || '').toLowerCase();
  const os = /mac|iphone|ipad/.test(platform) ? 'macOS' : /win/.test(platform) ? 'Windows' : /linux|x11/.test(platform) ? 'Linux' : '';
  if (os && !/android|iphone|ipad/.test(navigator.userAgent.toLowerCase())) {
    document.querySelectorAll('[data-os-suffix]').forEach((el) => (el.textContent = ` for ${os}`));
    document.querySelectorAll('[data-os-suffix-zh]').forEach((el) => (el.textContent = ` ${os} 版`));
  }

  /* ── GitHub stars + latest release (cached, best effort) ──── */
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
    } catch {
      /* offline or rate-limited: keep the static fallbacks */
    }
  })();

  /* ── Gallery tabs (WAI-ARIA tabs with arrow-key support) ──── */
  const tabs = [...document.querySelectorAll('[role="tab"]')];
  function selectTab(tab, focus) {
    for (const t of tabs) {
      const on = t === tab;
      t.setAttribute('aria-selected', String(on));
      t.tabIndex = on ? 0 : -1;
      document.getElementById(t.getAttribute('aria-controls')).hidden = !on;
    }
    if (focus) tab.focus();
  }
  tabs.forEach((tab, i) => {
    tab.addEventListener('click', () => selectTab(tab));
    tab.addEventListener('keydown', (e) => {
      const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[e.key];
      if (next === undefined) return;
      e.preventDefault();
      selectTab(tabs[(next + tabs.length) % tabs.length], true);
    });
  });

  /* ── Copy buttons ─────────────────────────────────────────── */
  document.querySelectorAll('[data-copy]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const text = document.getElementById(btn.dataset.copy)?.textContent.trim() ?? '';
      try {
        await navigator.clipboard.writeText(text);
      } catch {
        return;
      }
      const label = btn.querySelector('.copy-label');
      const original = label.innerHTML;
      label.innerHTML = '<span data-l="en">Copied</span><span data-l="zh">已复制</span>';
      btn.classList.add('is-copied');
      setTimeout(() => {
        label.innerHTML = original;
        btn.classList.remove('is-copied');
      }, 1600);
    });
  });

  /* ── Interactive agent & model picker mini-preview ────────── */
  const vizSwitch = document.getElementById('viz-switch');
  const vizModels = document.getElementById('viz-models');
  if (vizSwitch && vizModels) {
    const CATALOG = {
      claude: { icon: '#ag-claude', color: '#d97757', models: ['Claude Opus 4.6', 'Claude Sonnet 4.6', 'Claude Haiku 4.5', 'Default (recommended)'] },
      codex: { icon: '#ag-codex', color: '#e9edf5', models: ['GPT-5.4', 'o3-pro', 'GPT-5.3 Codex', 'Default (recommended)'] },
      qoder: { icon: '#ag-qoder', color: '#2adb5c', models: ['Qoder Auto', 'Qoder Pro', 'Qoder Fast', 'Default (recommended)'] },
      antigravity: { icon: '#ag-antigravity', color: '#4285f4', models: ['Gemini 3 Pro', 'Gemini 3 Flash', 'Claude Opus 4.6', 'Default (recommended)'] },
      opencode: { icon: '#ag-opencode', color: '#e9edf5', models: ['Claude Sonnet 4.6', 'GPT-5.4', 'DeepSeek V3.2', 'Local Ollama'] },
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

  /* ── Live demo: replay an authentic X-Chat turn step by step ─ */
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
  const points = Object.fromEntries([...section.querySelectorAll('[data-phase]')].map((el) => [el.dataset.phase, el]));
  const deck = document.getElementById('demo-deck');
  const perm = win.querySelector('.xc-perm');
  const allowBtn = win.querySelector('.xc-pbtn-allow');
  const planEl = document.getElementById('demo-plan');
  const planItems = [...win.querySelectorAll('[data-plan-item]')];
  const planFill = document.getElementById('demo-plan-fill');
  const planCount = document.getElementById('demo-plan-count');

  // [step, delay after showing (ms), phase, isRunningRow, planDone]
  const SCRIPT = [
    [1, 550, null, false, 0],
    [2, 700, 'trace', false, 0],
    [3, 850, 'trace', true, 0],
    [4, 950, 'trace', true, 0],
    [5, 950, 'trace', true, 1],
    [6, 1150, 'diff', false, 1],
    [7, 2100, 'perm', false, 1],
    [8, 1250, 'trace', true, 2],
    [9, 850, 'diff', false, 3],
    [10, 0, 'diff', false, 3],
  ];

  let run = 0;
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
    for (const [key, el] of Object.entries(points)) el.classList.toggle('is-active', key === phase);
  }

  function showFinal() {
    section.classList.remove('demo-armed');
    steps.forEach((els) => els.forEach((el) => el.classList.add('is-shown')));
    win.querySelectorAll('.is-running').forEach((el) => el.classList.remove('is-running'));
    perm?.classList.add('is-resolved');
    deck?.classList.remove('has-perm');
    win.classList.add('is-done');
    setPlan(3);
    setPhase(null);
  }

  function reset() {
    section.classList.add('demo-armed');
    win.classList.remove('is-done');
    steps.forEach((els) => els.forEach((el) => el.classList.remove('is-shown', 'is-running')));
    perm?.classList.remove('is-resolved');
    deck?.classList.remove('has-perm');
    allowBtn?.classList.remove('is-pressed');
    setPlan(0);
    setPhase(null);
  }

  async function play() {
    const id = ++run;
    reset();
    let running = null;
    for (const [n, wait, phase, isRow, planDone] of SCRIPT) {
      if (id !== run) return;
      running?.classList.remove('is-running');
      running = null;
      const els = steps.get(n) || [];
      for (const el of els) el.classList.add('is-shown');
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
        await sleep(wait - 450);
        if (id !== run) return;
        allowBtn?.classList.add('is-pressed');
        await sleep(450);
        if (id !== run) return;
        perm?.classList.add('is-resolved');
        deck?.classList.remove('has-perm');
        continue;
      }
      await sleep(wait);
    }
    if (id !== run) return;
    running?.classList.remove('is-running');
    win.classList.add('is-done');
    await sleep(800);
    if (id === run) section.classList.remove('demo-armed');
  }

  function init() {
    if (reduceMotion.matches) {
      run++;
      showFinal();
      if (replay) replay.hidden = true;
      return;
    }
    if (replay) replay.hidden = false;
    reset();
    const io = new IntersectionObserver(
      ([entry]) => {
        if (entry.isIntersecting) {
          io.disconnect();
          play();
        }
      },
      { threshold: 0.3 },
    );
    io.observe(win);
  }

  replay?.addEventListener('click', play);
  reduceMotion.addEventListener('change', init);
  init();
})();
