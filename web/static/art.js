// Paints the abstract landscapes on the sign-in page. They are decorative and fixed; the sign-in
// page never shows your photos, so nothing private is visible before you log in.
(() => {
  'use strict';

  const rng = (seed) => () => {
    seed |= 0; seed = seed + 0x6D2B79F5 | 0;
    let t = Math.imul(seed ^ seed >>> 15, 1 | seed);
    t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t;
    return ((t ^ t >>> 14) >>> 0) / 4294967296;
  };

  const SCENES = {
    lake: { sky: ['#26386b', '#82689f', '#ef9f87', '#ffd8b6'], horizon: .62, sun: { x: .5, y: .58, r: .03, c: '#ffe9cf', glow: '#ffb48a' }, water: ['#7a6290', '#191a3c'], ridges: [{ y: .5, amp: .15, c: '#51456e', peaky: 1 }, { y: .58, amp: .1, c: '#2e2952', peaky: 1 }] },
    dunes: { sky: ['#efc298', '#f6d9bb', '#fbeedd'], horizon: .7, sun: { x: .26, y: .27, r: .06, c: '#fff6e5', glow: '#ffd3a1' }, ridges: [{ y: .6, amp: .05, c: '#e3a770' }, { y: .72, amp: .07, c: '#cd8850' }, { y: .84, amp: .08, c: '#a4663a' }, { y: .95, amp: .06, c: '#7a4829' }] },
    forest: { sky: ['#c4d3cb', '#e4ebe5'], horizon: .7, sun: { x: .35, y: .25, r: .04, c: '#fffef2', glow: '#ffffff' }, ridges: [{ y: .5, amp: .05, c: '#8ca698', fog: .5 }, { y: .62, amp: .05, c: '#5f8272', trees: .06, fog: .45 }, { y: .76, amp: .05, c: '#3d6150', trees: .09 }, { y: .9, amp: .04, c: '#1f3a2e', trees: .13 }] },
  };

  function ridge(ctx, W, H, r, R) {
    const phase = [r() * 6, r() * 6, r() * 6];
    const freq = [3 + r() * 2, 7 + r() * 4, 15 + r() * 8];
    const points = [];
    ctx.beginPath();
    ctx.moveTo(0, H);
    for (let x = 0; x <= W; x += 3) {
      const u = x / W;
      let v = .5 * Math.sin(u * freq[0] + phase[0]) + .3 * Math.sin(u * freq[1] + phase[1]) + .2 * Math.sin(u * freq[2] + phase[2]);
      if (R.peaky) v = 1 - 2 * Math.abs(v);
      const y = H * R.y - H * R.amp * v;
      points.push([x, y]);
      ctx.lineTo(x, y);
    }
    ctx.lineTo(W, H);
    ctx.closePath();
    ctx.fillStyle = R.c;
    ctx.fill();
    if (R.trees) {
      for (let i = 0; i < points.length; i += 2) {
        const h = H * R.trees * (.6 + r() * .8);
        ctx.beginPath();
        ctx.moveTo(points[i][0] - h * .28, points[i][1] + 2);
        ctx.lineTo(points[i][0], points[i][1] - h);
        ctx.lineTo(points[i][0] + h * .28, points[i][1] + 2);
        ctx.fill();
      }
    }
    if (R.fog) {
      const g = ctx.createLinearGradient(0, H * (R.y - .12), 0, H * (R.y + .06));
      g.addColorStop(0, 'rgba(236,240,243,0)');
      g.addColorStop(1, `rgba(236,240,243,${R.fog})`);
      ctx.fillStyle = g;
      ctx.fillRect(0, H * (R.y - .12), W, H * .18);
    }
  }

  function paint(canvas) {
    const scene = SCENES[canvas.dataset.scene];
    const ctx = canvas.getContext('2d');
    if (!scene || !ctx) return;
    const W = canvas.width, H = canvas.height;
    const r = rng(+canvas.dataset.seed * 7919);

    let g = ctx.createLinearGradient(0, 0, 0, H * scene.horizon);
    scene.sky.forEach((c, i) => g.addColorStop(i / (scene.sky.length - 1), c));
    ctx.fillStyle = g;
    ctx.fillRect(0, 0, W, H);

    const sun = scene.sun;
    const sx = W * (sun.x + (r() - .5) * .12), sy = H * (sun.y + (r() - .5) * .04), sr = W * sun.r;
    g = ctx.createRadialGradient(sx, sy, 0, sx, sy, sr * 7);
    g.addColorStop(0, sun.glow + 'cc');
    g.addColorStop(.25, sun.glow + '55');
    g.addColorStop(1, sun.glow + '00');
    ctx.fillStyle = g;
    ctx.fillRect(0, 0, W, H);
    ctx.fillStyle = sun.c;
    ctx.beginPath();
    ctx.arc(sx, sy, sr, 0, 7);
    ctx.fill();

    if (scene.water) {
      g = ctx.createLinearGradient(0, H * scene.horizon, 0, H);
      g.addColorStop(0, scene.water[0]);
      g.addColorStop(1, scene.water[1]);
      ctx.fillStyle = g;
      ctx.fillRect(0, H * scene.horizon, W, H);
    }
    scene.ridges.forEach((R) => ridge(ctx, W, H, r, R));

    g = ctx.createRadialGradient(W / 2, H / 2, W * .35, W / 2, H / 2, W * .85);
    g.addColorStop(0, 'rgba(0,0,0,0)');
    g.addColorStop(1, 'rgba(0,0,0,.25)');
    ctx.fillStyle = g;
    ctx.fillRect(0, 0, W, H);
  }

  document.querySelectorAll('canvas.art').forEach(paint);
})();
