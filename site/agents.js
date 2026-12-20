// Vane landing page — the agents drift freely; Vane reaches out to one when it
// has a task and lets go once the result is back. A button switches to delegation:
// a lead agent hands its plan to Vane, which dispatches to several agents at once
// and returns their results together. Without JS the list stays a grid.
(() => {
  const sea = document.getElementById('agent-sea');
  const canvas = sea?.querySelector('.sea-canvas');
  const ctx = canvas?.getContext('2d');
  if (!ctx) return;

  const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const toggle = sea.querySelector('.sea-toggle');
  const hub = sea.querySelector('.sea-hub');
  const bar = document.getElementById('sea-bar');
  const statusText = bar.querySelector('.sea-status');
  const modeBtn = document.getElementById('sea-mode');

  // Scattered resting spots, as fractions of the stage. Each agent roams around its own.
  const WIDE = [
    [0.09, 0.6], [0.67, 0.74], [0.18, 0.2], [0.38, 0.2], [0.2, 0.85],
    [0.62, 0.17], [0.82, 0.24], [0.33, 0.66], [0.91, 0.6], [0.81, 0.84],
  ];
  const NARROW = [
    [0.5, 0.21], [0.8, 0.56], [0.2, 0.12], [0.8, 0.14], [0.22, 0.88],
    [0.17, 0.3], [0.82, 0.33], [0.32, 0.7], [0.18, 0.47], [0.74, 0.79],
  ];
  // Delegation: the lead on one side of Vane, the others mostly on the far side. Every
  // spot is a short swim from the drifting one, so nobody has to pass through Vane.
  const LEAD_WIDE = [
    [0.14, 0.48], [0.75, 0.68], [0.32, 0.14], [0.56, 0.12], [0.32, 0.86],
    [0.74, 0.3], [0.9, 0.15], [0.57, 0.87], [0.9, 0.47], [0.9, 0.83],
  ];
  const LEAD_NARROW = [
    [0.5, 0.11], [0.8, 0.69], [0.17, 0.27], [0.83, 0.27], [0.3, 0.89],
    [0.17, 0.47], [0.83, 0.47], [0.5, 0.75], [0.2, 0.69], [0.7, 0.89],
  ];
  // Coloured and monochrome brands take turns, so the stage never goes all white.
  const ORDER = [0, 5, 8, 2, 7, 3, 1, 9, 6, 4];

  // One task: reach out, work, bring the result back, then idle. Fractions of CYCLE seconds.
  const CYCLE = 17;
  const OUT = 0.09;
  const WORK = 0.2;
  const BACK = 0.29;
  const SPEED = 15; // px per second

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
    x: 0, y: 0, vx: 0, vy: 0, hx: 0, hy: 0, halfW: 0,
    held: false, focus: 0, lit: -1, bend: 0.16, linked: false,
  }));
  for (const n of nodes) n.glow = glowSprite(n.color);
  const backlight = glowSprite('#1677ff');

  let w = 0;
  let h = 0;
  let dpr = 1;
  let time = 6;
  let last = 0;
  let frame = 0;
  let inView = false;
  let paused = false;
  let leading = false; // what the button asks for
  let shownLeading = false; // what the links show; lags behind while they fade
  let veil = 1;
  let round = 0;
  let clock = 0;
  let settling = 0;
  let hurry = 0; // seconds left of swimming briskly to a new place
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
    const rect = sea.getBoundingClientRect();
    const first = !w;
    const sx = first ? 1 : rect.width / w;
    const sy = first ? 1 : rect.height / h;
    w = rect.width;
    h = rect.height;
    dpr = Math.min(devicePixelRatio || 1, 2);
    canvas.width = Math.round(w * dpr);
    canvas.height = Math.round(h * dpr);
    setHomes();
    for (const n of nodes) {
      n.halfW = n.el.offsetWidth / 2;
      n.x = first || reduceMotion.matches ? n.hx : n.x * sx;
      n.y = first || reduceMotion.matches ? n.hy : n.y * sy;
      keepInside(n);
    }
    if (!frame) render();
  }

  function setHomes() {
    const narrow = w <= 700;
    const spots = leading ? (narrow ? LEAD_NARROW : LEAD_WIDE) : narrow ? NARROW : WIDE;
    for (const n of nodes) {
      n.hx = spots[n.i][0] * w;
      n.hy = spots[n.i][1] * h;
    }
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
        const pull = hurry > 0 ? Math.min(190, (away - roam) * 2) : (away - roam) * 0.5;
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
      const grip = Math.min(1, dt * (n.held ? 10 : hurry > 0 ? 3.5 : 1.6));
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

  function driftLink(n, still) {
    if (still) return { ...reaching(1, 0), alpha: 0.45 };
    const phase = (time / CYCLE + ORDER[n.i] / nodes.length) % 1;
    if (phase < OUT) return reaching(ease(phase / OUT), 1);
    if (phase < WORK) return reaching(1, 0);
    if (phase < BACK) return reaching(1 - ease((phase - WORK) / (BACK - WORK)), -1);
    return IDLE;
  }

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
    if (!shownLeading || reduceMotion.matches) return 0;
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
    const next = !leading
      ? 'drift'
      : reduceMotion.matches
        ? 'still'
        : `${round}-${t < 0 ? 'ready' : t < DISPATCH ? 'plan' : t < DISPATCH + TRIP + 1 ? 'dispatch' : t < RETURN ? 'work' : t < reportAt() ? 'collect' : 'report'}`;
    if (next === step) return;
    step = next;
    const lead = nameOf(LEAD);
    const team = ROUNDS[round];
    const names = team.map(([i]) => nameOf(i));
    const list = { zh: names.join('、'), en: `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` };
    const text = {
      drift: ['需要哪个 Agent，Vane 就连上哪个。', 'Vane reaches out to whichever agent you need.'],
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
      const link = shownLeading ? leadLink(n, still) : driftLink(n, still);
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
      const idle = leading && n.i !== LEAD && !ROUNDS[round].some(([i]) => i === n.i);
      if (idle !== n.idle) {
        n.idle = idle;
        n.el.classList.toggle('is-idle', idle);
      }
    }
  }

  const iconTop = () => (w <= 560 ? -21 : -24);

  // Links of the old mode fade out before the new mode starts.
  function advance(dt) {
    if (leading !== shownLeading) {
      veil = Math.max(0, veil - dt / 0.35);
      if (veil === 0) {
        shownLeading = leading;
        round = 0;
        clock = -0.5;
        settling = 0;
      }
      return;
    }
    veil = Math.min(1, veil + dt / 0.35);
    if (!leading) return;
    // The first round waits until everyone has swum to their new place.
    if (clock < 0 && settling < 6 && nodes.some((n) => Math.hypot(n.hx - n.x, n.hy - n.y) > (w <= 700 ? 40 : 90))) {
      settling += dt;
      return;
    }
    clock += dt;
    if (clock >= roundLength()) {
      round = (round + 1) % ROUNDS.length;
      clock = 0;
    }
  }

  function setLeading(next) {
    hurry = next === leading ? 0 : 3;
    leading = next;
    sea.classList.toggle('is-leading', next);
    setText(modeBtn, next ? '回到自由游动' : '看主控派活', next ? 'Back to free drift' : 'See a lead delegate');
    setHomes();
    if (reduceMotion.matches) {
      shownLeading = next;
      round = 0;
      layout();
    }
  }

  function tick(now) {
    const dt = clamp((now - last) / 1000, 0, 0.05);
    last = now;
    time += dt;
    hurry = Math.max(0, hurry - dt);
    advance(dt);
    swim(dt);
    render();
    frame = requestAnimationFrame(tick);
  }

  function sync() {
    const run = inView && !document.hidden && !paused && !reduceMotion.matches;
    if (run && !frame) {
      last = performance.now();
      frame = requestAnimationFrame(tick);
    } else if (!run && frame) {
      cancelAnimationFrame(frame);
      frame = 0;
    }
  }

  for (const n of nodes) {
    const link = n.el.querySelector('.ag-link');
    const hold = (held) => () => {
      n.held = held;
      if (!frame) {
        n.focus = held ? 1 : 0;
        render();
      }
    };
    link.addEventListener('pointerenter', hold(true));
    link.addEventListener('pointerleave', hold(false));
    link.addEventListener('focus', hold(true));
    link.addEventListener('blur', hold(false));
  }

  toggle.addEventListener('click', () => {
    paused = !paused;
    toggle.setAttribute('aria-pressed', String(paused));
    sync();
  });
  modeBtn.addEventListener('click', () => {
    if (!shownLeading) {
      round = 0;
      clock = -1;
    }
    setLeading(!leading);
    if (paused && !reduceMotion.matches) toggle.click();
  });
  document.addEventListener('visibilitychange', sync);
  reduceMotion.addEventListener('change', () => {
    layout();
    sync();
    render();
  });

  sea.classList.add('is-live');
  bar.hidden = false;
  setLeading(false);
  new ResizeObserver(layout).observe(sea);
  document.fonts?.ready.then(layout);
  layout();
  new IntersectionObserver((entries) => {
    inView = entries[entries.length - 1].isIntersecting;
    sync();
  }).observe(sea);
})();
