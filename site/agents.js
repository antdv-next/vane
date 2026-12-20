// Vane landing page — the agent grid can open into a stage that shows delegation:
// a lead agent hands its plan to Vane, which dispatches to several agents at once
// and returns their results together. The grid is the default; a button switches.
(() => {
  const sea = document.getElementById('agent-sea');
  const stage = sea?.querySelector('.sea-stage');
  const canvas = sea?.querySelector('.sea-canvas');
  const ctx = canvas?.getContext('2d');
  if (!ctx) return;

  const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const toggle = sea.querySelector('.sea-toggle');
  const hub = sea.querySelector('.sea-hub');
  const statusText = sea.querySelector('.sea-status');
  const modeBtn = document.getElementById('sea-mode');

  // Where everyone floats, as fractions of the stage: the lead on one side of Vane, the
  // first two workers on the other, the rest close to the grid cell they come from.
  const WIDE = [
    [0.14, 0.48], [0.74, 0.3], [0.32, 0.14], [0.56, 0.12], [0.9, 0.15],
    [0.75, 0.68], [0.32, 0.86], [0.57, 0.87], [0.9, 0.47], [0.9, 0.83],
  ];
  const NARROW = [
    [0.5, 0.11], [0.83, 0.27], [0.17, 0.27], [0.83, 0.47], [0.17, 0.47],
    [0.8, 0.69], [0.2, 0.69], [0.5, 0.75], [0.3, 0.89], [0.7, 0.89],
  ];

  const SPEED = 15; // px per second

  const MOVE = 0.8; // seconds between the grid and the stage

  // Delegation rounds: the lead, and who gets which task. Times are in seconds.
  const LEAD = 0;
  const ROUNDS = [
    [[1, '写接口', 'builds the API'], [5, '补测试', 'adds tests']],
    [[6, '改页面', 'updates the page'], [8, '查日志', 'digs through logs'], [9, '写文档', 'writes docs']],
    [[3, '做方案', 'drafts the design'], [7, '跑检查', 'runs the checks']],
    [[4, '审代码', 'reviews the code'], [2, '修类型', 'fixes types']],
  ];
  const TRIP = 1.4;
  const DISPATCH = 1.8;
  const RETURN = 5.4;
  const STAGGER = 1.1;
  const STRANDS = 4;
  const STEPS = 30;

  const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));
  const ease = (v) => (v < 0.5 ? 2 * v * v : 1 - (-2 * v + 2) ** 2 / 2);

  const nodes = [...sea.querySelectorAll('.ag-cell')].map((el, i) => ({
    el,
    i,
    color: el.style.getPropertyValue('--c').trim(),
    x: 0, y: 0, vx: 0, vy: 0, hx: 0, hy: 0, sx: 0, sy: 0, gx: 0, gy: 0, halfW: 0,
    held: false, focus: 0, lit: -1, bend: 0.16, linked: false,
  }));
  for (const n of nodes) n.glow = glowSprite(n.color);
  const backlight = glowSprite('#1677ff');

  let w = 0;
  let h = 0;
  let dpr = 1;
  let time = 0;
  let last = 0;
  let frame = 0;
  let inView = false;
  let paused = false;
  let mode = 'grid'; // grid → opening → open → closing → grid
  let moved = 0; // progress of opening or closing, 0 to 1
  let veil = 0; // links fade in and out with the stage
  let round = 0;
  let clock = 0;
  let step = '';

  function rgba(hex, a) {
    const n = parseInt(hex.slice(1), 16);
    return `rgba(${n >> 16}, ${(n >> 8) & 255}, ${n & 255}, ${a})`;
  }

  function glowSprite(color) {
    const c = document.createElement('canvas');
    c.width = c.height = 128;
    const g = c.getContext('2d');
    const fill = g.createRadialGradient(64, 64, 0, 64, 64, 64);
    fill.addColorStop(0, rgba(color, 1));
    fill.addColorStop(0.2, rgba(color, 0.5));
    fill.addColorStop(0.5, rgba(color, 0.13));
    fill.addColorStop(1, rgba(color, 0));
    g.fillStyle = fill;
    g.fillRect(0, 0, 128, 128);
    return c;
  }

  function glow(sprite, x, y, r, a) {
    if (a <= 0.003) return;
    ctx.globalAlpha = Math.min(1, a);
    ctx.drawImage(sprite, x - r, y - r, r * 2, r * 2);
    ctx.globalAlpha = 1;
  }

  function layout() {
    const sx = w ? stage.clientWidth / w : 1;
    const sy = h ? stage.clientHeight / h : 1;
    w = stage.clientWidth;
    h = stage.clientHeight;
    dpr = Math.min(devicePixelRatio || 1, 2);
    canvas.width = Math.round(w * dpr);
    canvas.height = Math.round(h * dpr);
    const spots = w <= 700 ? NARROW : WIDE;
    for (const n of nodes) {
      n.halfW = n.el.offsetWidth / 2;
      n.hx = clamp(spots[n.i][0] * w, n.halfW + 14, w - n.halfW - 14);
      n.hy = clamp(spots[n.i][1] * h, 38, h - 62);
      n.x *= sx;
      n.y *= sy;
    }
  }

  // Icon centres in the grid. Reads the grid layout without painting it.
  function measureGrid() {
    const live = sea.classList.contains('is-live');
    const transforms = nodes.map((n) => n.el.style.transform);
    sea.classList.remove('is-live');
    for (const n of nodes) n.el.style.transform = '';
    const origin = sea.getBoundingClientRect();
    for (const n of nodes) {
      const r = n.el.querySelector('.ag-i').getBoundingClientRect();
      n.gx = r.left - origin.left + r.width / 2;
      n.gy = r.top - origin.top + r.height / 2;
    }
    sea.classList.toggle('is-live', live);
    nodes.forEach((n, i) => (n.el.style.transform = transforms[i]));
    return origin.height;
  }

  // x/y is the centre of the icon; the name hangs below it.
  function keepInside(n) {
    n.x = clamp(n.x, n.halfW + 14, w - n.halfW - 14);
    n.y = clamp(n.y, 38, h - 62);
  }

  function swim(dt) {
    const narrow = w <= 700;
    const roam = narrow ? 14 : 58;
    const speed = narrow ? SPEED * 0.6 : SPEED;
    for (const n of nodes) {
      // A slowly wandering heading: incommensurate sines, so it never visibly loops.
      const heading = 2.6 * Math.sin(time * 0.13 + n.i * 2.4) + 2.1 * Math.sin(time * 0.071 + n.i * 5.1) + n.i * 1.3;
      let fx = Math.cos(heading) * speed;
      let fy = Math.sin(heading) * speed * 0.8;

      const dx = n.hx - n.x;
      const dy = n.hy - n.y;
      const away = Math.hypot(dx, dy);
      if (away > roam) {
        const pull = (away - roam) * 0.5;
        fx += (dx / away) * pull;
        fy += (dy / away) * pull;
      }
      // Keep clear of the others and of Vane; names need more room sideways than icons do.
      const push = (ox, oy, rx, ry) => {
        const ex = (n.x - ox) / rx;
        const ey = (n.y - oy) / ry;
        // Boxy distance: icon plus name is a rectangle, so corners count too.
        const d = (ex ** 4 + ey ** 4) ** 0.25 || 0.01;
        if (d < 1) {
          fx += (ex / d) * (1 - d) * 220;
          fy += (ey / d) * (1 - d) * 220;
        }
      };
      for (const o of nodes) {
        if (o !== n) push(o.x, o.y, n.halfW + o.halfW + 28, 104);
      }
      push(w / 2, h / 2 + 10, narrow ? 92 : 170, narrow ? 92 : 120);

      // Hovered or focused: hold still so it can be clicked.
      const grip = Math.min(1, dt * (n.held ? 10 : 1.6));
      n.vx += ((n.held ? 0 : fx) - n.vx) * grip;
      n.vy += ((n.held ? 0 : fy) - n.vy) * grip;
      n.x += n.vx * dt;
      n.y += n.vy * dt;
      keepInside(n);
      n.focus += ((n.held ? 1 : 0) - n.focus) * Math.min(1, dt * 5);
    }
  }

  // Take the curve that passes the fewest agents, gentle ones first.
  function pickBend(n) {
    const cost = (bend) => {
      n.bend = bend;
      const c = strand(n, 1);
      let sum = 0;
      for (let s = 2; s < STEPS; s++) {
        const [x, y] = at(c, s / STEPS);
        for (const o of nodes) {
          if (o !== n && Math.abs(x - o.x) < o.halfW + 24 && y > o.y - 44 && y < o.y + 66) sum++;
        }
      }
      return sum;
    };
    let best = Infinity;
    let pick = n.bend;
    for (const bend of [0.16, -0.16, 0.06, -0.06, 0.28, -0.28, 0.4, -0.4]) {
      const c = cost(n.i % 2 ? bend : -bend);
      if (c < best) {
        best = c;
        pick = n.bend;
      }
    }
    n.bend = pick;
  }

  function strand(n, k) {
    const hx = w / 2;
    const hy = h / 2;
    const dx = n.x - hx;
    const dy = n.y - hy;
    const len = Math.hypot(dx, dy) || 1;
    const px = -dy / len;
    const py = dx / len;
    const spread = ((k - (STRANDS - 1) / 2) / ((STRANDS - 1) / 2)) * 11;
    const sway = Math.sin(time * 0.5 + n.i * 1.7 + k * 0.55) * 6;
    const bend = len * n.bend;
    const a = bend + spread + sway;
    const b = bend * 0.5 - spread * 0.6 + sway;
    return [hx, hy, hx + dx * 0.35 + px * a, hy + dy * 0.35 + py * a, hx + dx * 0.7 + px * b, hy + dy * 0.7 + py * b, n.x, n.y];
  }

  function at(c, t) {
    const u = 1 - t;
    const a = u * u * u;
    const b = 3 * u * u * t;
    const d = 3 * u * t * t;
    const e = t * t * t;
    return [a * c[0] + b * c[2] + d * c[4] + e * c[6], a * c[1] + b * c[3] + d * c[5] + e * c[7]];
  }

  function drawLink(n, from, to, alpha) {
    for (let k = 0; k < STRANDS; k++) {
      const c = strand(n, k);
      ctx.strokeStyle = rgba(n.color, (k === 1 ? 0.8 : 0.38) * alpha);
      ctx.lineWidth = k === 1 ? 1.3 : 0.7;
      ctx.beginPath();
      ctx.moveTo(...at(c, from));
      for (let s = 1; s <= STEPS; s++) ctx.lineTo(...at(c, from + (s / STEPS) * (to - from)));
      ctx.stroke();
    }
  }

  function drawComet(n, head, dir, strength) {
    const c = strand(n, 1);
    let prev = at(c, head);
    ctx.lineCap = 'round';
    for (let i = 1; i <= STEPS; i++) {
      const next = at(c, clamp(head - dir * i * 0.011, 0, 1));
      const fade = (1 - i / STEPS) ** 1.6;
      ctx.strokeStyle = rgba(n.color, fade * strength);
      ctx.lineWidth = 0.5 + 1.9 * fade;
      ctx.beginPath();
      ctx.moveTo(prev[0], prev[1]);
      ctx.lineTo(next[0], next[1]);
      ctx.stroke();
      prev = next;
    }
    const p = at(c, head);
    glow(n.glow, p[0], p[1], 16, 0.9 * strength);
  }

  // What a link shows: the visible stretch (0 = Vane, 1 = agent), a comet at `head`
  // travelling in `dir`, its strength and how lit the agent is.
  const IDLE = { from: 0, to: 0, head: 0, dir: 0, alpha: 1, lit: 0 };
  const reaching = (reach, dir) => ({ from: 0, to: reach, head: reach, dir, alpha: 1, lit: clamp((reach - 0.75) * 4, 0, 1) });

  const lastBack = () => RETURN + (ROUNDS[round].length - 1) * STAGGER + TRIP;
  const reportAt = () => lastBack() + 0.4;
  const roundLength = () => reportAt() + TRIP + 2;

  function leadLink(n, still) {
    const worker = ROUNDS[round].findIndex(([i]) => i === n.i);
    if (still) return n.i === LEAD || worker >= 0 ? reaching(1, 0) : IDLE;
    const t = clock;
    if (t < 0) return IDLE;
    if (n.i === LEAD) {
      const end = reportAt() + TRIP;
      const lit = clamp(t / 0.4, 0, 1) * clamp((roundLength() - t) / 1, 0, 1);
      if (t < TRIP) {
        const head = 1 - ease(t / TRIP);
        return { from: head, to: 1, head, dir: -1, alpha: 1, lit };
      }
      // Stays connected, but quiet, until the results come back.
      const quiet = clamp((t - TRIP) / 0.6, 0, 1) * clamp((reportAt() - t) / 0.4, 0, 1);
      const reporting = t >= reportAt() && t < end;
      return {
        from: 0, to: 1, lit,
        head: reporting ? ease((t - reportAt()) / TRIP) : 1,
        dir: reporting ? 1 : 0,
        alpha: (1 - 0.55 * quiet) * (t > end ? lit : 1),
      };
    }
    if (worker < 0) return IDLE;
    const back = RETURN + worker * STAGGER;
    if (t < DISPATCH || t > back + TRIP) return IDLE;
    if (t < DISPATCH + TRIP) return reaching(ease((t - DISPATCH) / TRIP), 1);
    if (t < back) return reaching(1, 0);
    return reaching(1 - ease((t - back) / TRIP), -1);
  }

  // Vane lights up briefly whenever a message or a result reaches it.
  function hubLevel() {
    if (reduceMotion.matches) return 0;
    const arrivals = [TRIP, ...ROUNDS[round].map((_, k) => RETURN + k * STAGGER + TRIP)];
    return Math.max(...arrivals.map((at) => (clock < at ? 0 : clamp(1 - (clock - at) / 0.9, 0, 1)))) * veil;
  }

  const nameOf = (i) => nodes[i].el.querySelector('.ag-foot b').textContent;
  const setText = (el, zh, en) => {
    el.querySelector('[data-l="zh"]').textContent = zh;
    el.querySelector('[data-l="en"]').textContent = en;
  };

  function updateStatus() {
    const t = clock;
    const next = reduceMotion.matches
      ? 'still'
      : `${round}-${t < 0 ? 'ready' : t < DISPATCH ? 'plan' : t < DISPATCH + TRIP + 1 ? 'dispatch' : t < RETURN ? 'work' : t < reportAt() ? 'collect' : 'report'}`;
    if (next === step) return;
    step = next;
    const lead = nameOf(LEAD);
    const team = ROUNDS[round];
    const names = team.map(([i]) => nameOf(i));
    const list = { zh: names.join('、'), en: `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` };
    const text = {
      still: [`${lead} 拆解任务，Vane 同时派给 ${list.zh}，再把结果一起交回。`, `${lead} plans the work, Vane dispatches it to ${list.en}, then returns the results together.`],
      ready: [`${lead} 担任主控，正在拆解任务。`, `${lead} takes the lead and breaks the work down.`],
      plan: [`${lead} 把任务分好，交给 Vane。`, `${lead} hands its plan to Vane.`],
      dispatch: [
        `Vane 同时派出：${team.map(([i, zh]) => `${nameOf(i)} ${zh}`).join('，')}。`,
        `Vane dispatches in parallel: ${team.map(([i, , en]) => `${nameOf(i)} ${en}`).join(', ')}.`,
      ],
      work: [`${list.zh} 各自执行，可以用不同的模型。`, `${list.en} work in parallel, each on its own model.`],
      collect: ['结果陆续回到 Vane。', 'Results come back to Vane.'],
      report: [`Vane 把结果一起交给 ${lead} 汇总。`, `Vane returns everything to ${lead} to sum up.`],
    }[next.split('-').pop()];
    setText(statusText, ...text);
  }

  function render() {
    const still = reduceMotion.matches;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    glow(backlight, w / 2, h / 2, 200, 0.16);
    hub.style.setProperty('--lit', hubLevel().toFixed(2));
    updateStatus();
    const others = Math.max(...nodes.map((n) => n.focus));

    for (const n of nodes) {
      const link = leadLink(n, still);
      const dim = 1 - 0.65 * others * (1 - n.focus);
      const from = link.from * (1 - n.focus);
      const to = Math.max(link.to, n.focus);
      const alpha = Math.max(link.alpha * veil, n.focus) * dim;
      const lit = Math.max(link.lit * veil, clamp((n.focus - 0.75) * 4, 0, 1)) * dim;

      // Decided once per task, while the strand is still tucked away.
      const linked = to - from > 0.01;
      if (linked && !n.linked) pickBend(n);
      n.linked = linked;
      if (linked) drawLink(n, from, to, alpha);
      glow(n.glow, n.x, n.y, 58, 0.26 * lit);
      if (link.dir) drawComet(n, link.head, link.dir, (link.dir === 1 ? Math.min(1, link.head * 6) : 1) * alpha);

      n.el.style.transform = `translate3d(${n.x.toFixed(2)}px, ${n.y.toFixed(2)}px, 0) translate(-50%, ${iconTop()}px)`;
      const level = Math.round(lit * 20) / 20;
      if (level !== n.lit) {
        n.lit = level;
        n.el.style.setProperty('--lit', level);
      }
      const idle = n.i !== LEAD && !ROUNDS[round].some(([i]) => i === n.i);
      if (idle !== n.idle) {
        n.idle = idle;
        n.el.classList.toggle('is-idle', idle);
      }
    }
  }

  const iconTop = () => (w <= 560 ? -21 : -24);

  function place(n, x, y) {
    n.x = x;
    n.y = y;
    n.vx = n.vy = 0;
  }

  function advance(dt) {
    if (mode === 'open') {
      veil = Math.min(1, veil + dt / 0.35);
      clock += dt;
      if (clock >= roundLength()) {
        round = (round + 1) % ROUNDS.length;
        clock = 0;
      }
      swim(dt);
      return;
    }
    veil = Math.max(0, veil - dt / 0.25);
    moved = Math.min(1, moved + dt / MOVE);
    const opening = mode === 'opening';
    const p = ease(moved);
    for (const n of nodes) {
      const tx = opening ? n.hx : n.gx;
      const ty = opening ? n.hy : n.gy;
      place(n, n.sx + (tx - n.sx) * p, n.sy + (ty - n.sy) * p);
      n.focus = Math.max(0, n.focus - dt / 0.25);
    }
    if (moved === 1) opening ? settle() : backToGrid();
  }

  function settle() {
    mode = 'open';
    veil = 0;
    round = 0;
    clock = -0.3;
  }

  function backToGrid() {
    mode = 'grid';
    sea.classList.remove('is-live', 'is-leaving');
    for (const n of nodes) {
      n.el.style.transform = '';
      n.el.style.removeProperty('--lit');
      n.el.classList.remove('is-idle');
      n.lit = -1;
      n.idle = undefined;
      if (reduceMotion.matches) continue;
      for (const el of n.el.querySelectorAll('.ag-num, .ag-foot')) el.animate({ opacity: [0, 1] }, 300);
    }
    sync();
  }

  function resizeTo(from, to) {
    for (const a of sea.getAnimations()) a.cancel();
    if (!reduceMotion.matches) sea.animate({ height: [`${from}px`, `${to}px`] }, { duration: MOVE * 1000, easing: 'cubic-bezier(0.45, 0, 0.55, 1)' });
  }

  function open() {
    const from = sea.getBoundingClientRect().height;
    if (mode === 'grid') {
      measureGrid();
      for (const n of nodes) place(n, n.gx, n.gy);
      w = h = 0;
    }
    sea.classList.add('is-live');
    sea.classList.remove('is-leaving');
    layout();
    for (const n of nodes) [n.sx, n.sy] = [n.x, n.y];
    mode = 'opening';
    moved = 0;
    round = 0;
    clock = -1;
    setPaused(false);
    resizeTo(from, stage.offsetHeight + statusText.offsetHeight + 2);
    if (reduceMotion.matches) showStill();
    else render();
  }

  function close() {
    const from = sea.getBoundingClientRect().height;
    const to = measureGrid();
    for (const n of nodes) [n.sx, n.sy] = [n.x, n.y];
    mode = 'closing';
    moved = 0;
    setPaused(false);
    if (reduceMotion.matches) return backToGrid();
    sea.classList.add('is-leaving');
    resizeTo(from, to);
  }

  function showStill() {
    for (const n of nodes) place(n, n.hx, n.hy);
    settle();
    veil = 1;
    render();
  }

  function labelButton() {
    const opened = mode === 'opening' || mode === 'open';
    setText(modeBtn, opened ? '回到宫格' : '看主控派活', opened ? 'Back to the grid' : 'See a lead delegate');
  }

  function tick(now) {
    const dt = clamp((now - last) / 1000, 0, 0.05);
    last = now;
    time += dt;
    advance(dt);
    if (mode === 'grid') return;
    render();
    frame = requestAnimationFrame(tick);
  }

  function sync() {
    const run = mode !== 'grid' && inView && !document.hidden && !paused && !reduceMotion.matches;
    if (run && !frame) {
      last = performance.now();
      frame = requestAnimationFrame(tick);
    } else if (!run && frame) {
      cancelAnimationFrame(frame);
      frame = 0;
    }
  }

  function setPaused(next) {
    paused = next;
    toggle.setAttribute('aria-pressed', String(paused));
    sync();
  }

  for (const n of nodes) {
    const link = n.el.querySelector('.ag-link');
    const hold = (held) => () => {
      n.held = held;
      if (mode === 'open' && !frame) {
        n.focus = held ? 1 : 0;
        render();
      }
    };
    link.addEventListener('pointerenter', hold(true));
    link.addEventListener('pointerleave', hold(false));
    link.addEventListener('focus', hold(true));
    link.addEventListener('blur', hold(false));
  }

  modeBtn.addEventListener('click', () => {
    if (mode === 'opening' || mode === 'open') close();
    else open();
    labelButton();
  });
  toggle.addEventListener('click', () => setPaused(!paused));
  document.addEventListener('visibilitychange', sync);

  // A new width moves the grid cells too, so finish any transition right away.
  const relayout = () => {
    if (mode === 'grid' || stage.clientWidth === w) return;
    if (mode === 'closing') return backToGrid();
    layout();
    if (reduceMotion.matches) showStill();
    else if (!frame) render();
  };
  new ResizeObserver(relayout).observe(stage);
  reduceMotion.addEventListener('change', () => {
    if (mode === 'closing') backToGrid();
    else if (mode !== 'grid' && reduceMotion.matches) showStill();
    sync();
  });

  labelButton();
  modeBtn.hidden = false;
  new IntersectionObserver((entries) => {
    inView = entries[entries.length - 1].isIntersecting;
    sync();
  }).observe(sea);
})();
