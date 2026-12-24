var seq = 0;

/* ── Hardware SVGs (carried forward + muted variant for 022 Empty State) ── */
export function hardwareSVG(access, opts) {
  opts = opts || {};
  var unplugged = !!opts.unplugged;
  var muted = !!opts.muted;
  var state = ['rw', 'ro', 'sync', 'off'].indexOf(access) >= 0 ? access : 'off';
  var uid = 'v2hw' + (++seq);
  var grooves = '';
  for (var i = 0; i < 15; i++) {
    var x1 = (72 + i * 6.4).toFixed(1);
    var x2 = (73.4 + i * 6.4).toFixed(1);
    grooves +=
      '<path d="M' + x1 + ' 46l-8.5 40" stroke="#111f33" opacity="' + (muted ? '.14' : '.26') + '" stroke-width="1.1"/>' +
      '<path d="M' + x2 + ' 46l-8.5 40" stroke="#fff" opacity="' + (muted ? '.42' : '.62') + '" stroke-width="1.3"/>';
  }
  var viewBox = unplugged ? '0 0 306 185' : '4 8 227 155';
  var cls = 'hardware-svg phase-' + state + (unplugged ? ' isolated' : '');
  var cable = unplugged
    ? '<g transform="translate(19 4)" opacity="' + (muted ? '.76' : '1') + '">' +
        '<path d="M85 155H205Q250 155 250 112V71" stroke="#6d7887" stroke-width="10" stroke-linecap="round"/>' +
        '<path d="M85 153H205Q248 153 248 112V71" stroke="#9aa4b2" stroke-width="4.5" stroke-linecap="round"/>' +
        '<rect x="41" y="146" width="21" height="18" rx="4" fill="url(#' + uid + '-lid)" stroke="#7c8796"/>' +
        '<rect x="55" y="142" width="39" height="26" rx="7" fill="url(#' + uid + '-face)"/>' +
        '<rect x="241" y="30" width="18" height="25" rx="4" fill="url(#' + uid + '-side)" stroke="#7c8796"/>' +
        '<rect x="237" y="46" width="26" height="38" rx="7" fill="url(#' + uid + '-face)"/>' +
        '<path d="M250 19V11m-10 12-6-7m26 7 6-7" stroke="' + (muted ? '#7a869d' : 'var(--v2-accent)') + '" stroke-width="2.5" stroke-linecap="round"/>' +
      '</g>'
    : '';

  return (
    '<svg class="' + cls + '" aria-hidden="true" viewBox="' + viewBox + '" fill="none">' +
    '<defs>' +
      '<linearGradient id="' + uid + '-lid" x1=".06" y1=".09" x2=".86" y2="1">' +
        '<stop stop-color="' + (muted ? '#c5cdd8' : '#b2bfcc') + '"/><stop offset=".34" stop-color="#f7fafd"/>' +
        '<stop offset=".64" stop-color="#e5ebf1"/><stop offset="1" stop-color="' + (muted ? '#b0bac6' : '#9aa9b7') + '"/>' +
      '</linearGradient>' +
      '<linearGradient id="' + uid + '-side">' +
        '<stop stop-color="#697788"/><stop offset=".05" stop-color="#cfd8e2"/>' +
        '<stop offset=".16" stop-color="#8b9bae"/><stop offset=".74" stop-color="#c3cdd7"/>' +
        '<stop offset=".95" stop-color="#768799"/><stop offset="1" stop-color="#637486"/>' +
      '</linearGradient>' +
      '<linearGradient id="' + uid + '-face" x2="0" y2="1">' +
        '<stop stop-color="#1b2433"/><stop offset=".22" stop-color="#3f4d61"/>' +
        '<stop offset=".76" stop-color="#2a3547"/><stop offset="1" stop-color="#18202d"/>' +
      '</linearGradient>' +
      '<filter id="' + uid + '-shade" x="-40%" y="-150%" width="180%" height="400%"><feGaussianBlur stdDeviation="5.5"/></filter>' +
      '<filter id="' + uid + '-soft" x="-40%" y="-150%" width="180%" height="400%"><feGaussianBlur stdDeviation="2.5"/></filter>' +
    '</defs>' +
    '<ellipse cx="118" cy="140" rx="90" ry="8.5" fill="#15283c" opacity="' + (muted ? '.10' : '.18') + '" filter="url(#' + uid + '-shade)"/>' +
    '<ellipse cx="117" cy="137" rx="75" ry="3.8" fill="#15283c" opacity="' + (muted ? '.14' : '.24') + '" filter="url(#' + uid + '-soft)"/>' +
    '<rect x="45" y="129" width="26" height="8" rx="3" fill="#2b3547"/>' +
    '<rect x="164" y="129" width="26" height="8" rx="3" fill="#2b3547"/>' +
    '<path d="M21 109L41 38Q44 24 61 24H174Q191 24 194 38L214 109V121Q214 134 199 134H36Q21 134 21 121Z" fill="url(#' + uid + '-side)" stroke="#627080" stroke-width=".8"/>' +
    '<path d="M21 108L41 37Q44 24 61 24H174Q191 24 194 37L214 108Q212 101 200 101H35Q24 101 21 108Z" fill="url(#' + uid + '-lid)"/>' +
    '<path d="M22 107L42 37Q45 25 61 25H174Q190 25 193 37L213 107" stroke="#ffffff" stroke-opacity=".82" stroke-width="1.4"/>' +
    '<g transform="translate(17 0) scale(.9 1)">' + grooves + '</g>' +
    '<path d="M24 110Q24 101.5 36 101.5H199Q211 101.5 211 110V121Q211 131 199 131H36Q24 131 24 121Z" fill="url(#' + uid + '-face)" stroke="#eaf2f8" stroke-width="1.25"/>' +
    '<rect x="29" y="106" width="177" height="20" rx="6" fill="url(#' + uid + '-face)" stroke="#172337" stroke-width=".8"/>' +
    '<rect x="40" y="112" width="36" height="9.5" rx="4.75" stroke="#a7b4c2" stroke-width="1.3" fill="#111c2d"/>' +
    '<path d="M46 116.8h24" stroke="#778a9c" stroke-width="2" stroke-linecap="round"/>' +
    '<rect x="173" y="112.5" width="19" height="7.5" rx="3.75" fill="#162332" stroke="#617185"/>' +
    '<rect x="175" y="114.5" width="15" height="3.5" rx="1.75" fill="var(--lamp)"/>' +
    cable +
    '</svg>'
  );
}

export function miniDriveSVG(access) {
  var state = ['rw', 'ro', 'sync', 'off'].indexOf(access) >= 0 ? access : 'off';
  return (
    '<svg aria-hidden="true" class="mini-drive phase-' + state + '" viewBox="0 0 40 36">' +
      '<path d="M3 23 7.5 7Q8 4 12 4H28Q32 4 32.5 7L37 23V27Q37 31 33 31H7Q3 31 3 27Z" fill="#a8b5c5" stroke="#6d7d90" stroke-width=".85"/>' +
      '<path d="M3.7 22 8 7Q8.6 4.6 12 4.6H28Q31.4 4.6 32 7L36.3 22Q35.6 20.2 33 20.2H7Q4.4 20.2 3.7 22Z" fill="#dde4ec"/>' +
      '<path d="M9 8 6 18H34L31 8Z" fill="#f0f4f8"/>' +
      '<rect x="4.3" y="20.8" width="31.4" height="8.7" rx="3.3" fill="#324256" stroke="#f5f9fb"/>' +
      '<rect x="7" y="24" width="7" height="2.3" rx="1.2" fill="#132336"/>' +
      '<circle cx="30" cy="25" r="1.9" fill="var(--lamp)"/>' +
    '</svg>'
  );
}

/* ── 031 Parametric Closed-Curve Superellipse Loader (64-unit space, 240 arc-length points) ── */
function parseColor(hex) {
  hex = (hex || '#12161f').trim();
  if (hex.startsWith('#')) {
    var h = hex.slice(1);
    if (h.length === 3) h = h[0]+h[0]+h[1]+h[1]+h[2]+h[2];
    return [parseInt(h.slice(0,2),16), parseInt(h.slice(2,4),16), parseInt(h.slice(4,6),16)];
  }
  var m = hex.match(/(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/);
  return m ? [+m[1], +m[2], +m[3]] : [18, 22, 31];
}

function mixRGB(bg, fg, t) {
  var r = Math.round(bg[0] + (fg[0] - bg[0]) * t);
  var g = Math.round(bg[1] + (fg[1] - bg[1]) * t);
  var b = Math.round(bg[2] + (fg[2] - bg[2]) * t);
  return 'rgb(' + r + ',' + g + ',' + b + ')';
}

function sampleSuperellipse(n, radius, count) {
  var raw = [];
  var steps = 480;
  for (var i = 0; i <= steps; i++) {
    var th = (i / steps) * Math.PI * 2;
    var c = Math.cos(th), s = Math.sin(th);
    var x = 32 + radius * Math.sign(c) * Math.pow(Math.abs(c), 2 / n);
    var y = 32 + radius * Math.sign(s) * Math.pow(Math.abs(s), 2 / n);
    raw.push([x, y]);
  }
  var cum = [0];
  for (var j = 1; j < raw.length; j++) {
    var dx = raw[j][0] - raw[j - 1][0], dy = raw[j][1] - raw[j - 1][1];
    cum.push(cum[j - 1] + Math.hypot(dx, dy));
  }
  var total = cum[cum.length - 1] || 1;
  var out = [];
  var idx = 0;
  for (var k = 0; k < count; k++) {
    var target = (k / count) * total;
    while (idx < cum.length - 2 && cum[idx + 1] < target) idx++;
    var span = cum[idx + 1] - cum[idx] || 1;
    var f = (target - cum[idx]) / span;
    out.push([
      raw[idx][0] + (raw[idx + 1][0] - raw[idx][0]) * f,
      raw[idx][1] + (raw[idx + 1][1] - raw[idx][1]) * f
    ]);
  }
  return { pts: out, length: total };
}

var CURVES = {
  thinking: sampleSuperellipse(4.0, 22, 240),    /* rounded square */
  working:  sampleSuperellipse(0.68, 25, 240),   /* crisp astroid */
  waiting:  sampleSuperellipse(2.0, 22.5, 240)   /* calm circle */
};

var PARAMS = {
  thinking: { speed: 60, spin: 0.0, trail: 0.28, guide: 1.0 },
  working:  { speed: 96, spin: 0.9, trail: 0.22, guide: 1.0 },
  waiting:  { speed: 26, spin: 0.0, trail: 0.42, guide: 0.6 },
  done:     { speed: 0,  spin: 0.0, trail: 0.0,  guide: 0.0 },
  error:    { speed: 0,  spin: 0.0, trail: 0.0,  guide: 0.0 }
};

export function createCurveLoader(canvas, initialState) {
  var ctx = canvas.getContext('2d');
  var size = parseInt(canvas.getAttribute('data-size') || '28', 10);
  var dpr = Math.max(2, window.devicePixelRatio || 2);
  canvas.width = size * dpr;
  canvas.height = size * dpr;
  canvas.style.width = size + 'px';
  canvas.style.height = size + 'px';

  var state = initialState || 'working';
  var fromPts = (CURVES[state] || CURVES.working).pts;
  var toPts = fromPts;
  var morphT = 1;
  var headArc = 0.22;
  var rot = 0;
  var speed = (PARAMS[state] || PARAMS.working).speed;
  var spin = (PARAMS[state] || PARAMS.working).spin;
  var trail = (PARAMS[state] || PARAMS.working).trail;
  var guide = (PARAMS[state] || PARAMS.working).guide;
  var markProgress = (state === 'done' || state === 'error') ? 1 : 0;
  var lastTime = performance.now();
  var reduced = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  function getThemeColors() {
    var cs = getComputedStyle(canvas);
    var ink = canvas.getAttribute('data-ink') || cs.getPropertyValue('--v2-loader-ink') || '#12161f';
    var bg = canvas.getAttribute('data-bg') || cs.getPropertyValue('--v2-loader-surface') || '#ffffff';
    return { fg: parseColor(ink), bg: parseColor(bg) };
  }

  function drawFrame(now) {
    if (!canvas.isConnected) return;
    var dt = Math.min(0.05, Math.max(0.001, (now - lastTime) / 1000));
    lastTime = now;

    var target = PARAMS[state] || PARAMS.working;
    var rate = Math.min(1, dt * (state === 'error' ? 16 : state === 'done' ? 4 : 7));
    speed += (target.speed - speed) * rate;
    spin += (target.spin - spin) * rate;
    trail += (target.trail - trail) * rate;
    guide += (target.guide - guide) * rate;

    if (morphT < 1) morphT = Math.min(1, morphT + dt / 0.52);
    var easeMorph = 1 - Math.pow(1 - morphT, 3);

    if (!reduced) {
      headArc = (headArc + (speed * dt) / 150) % 1;
      rot += spin * dt;
    }

    var isTerminal = state === 'done' || state === 'error';
    if (isTerminal) {
      markProgress = reduced ? 1 : Math.min(1, markProgress + dt / 0.42);
    } else {
      markProgress = Math.max(0, markProgress - dt / 0.16);
    }

    var colors = getThemeColors();
    if (state === 'error') {
      var danger = getComputedStyle(canvas).getPropertyValue('--danger') || '#b3382a';
      colors.fg = parseColor(danger);
    } else if (state === 'done') {
      var ok = getComputedStyle(canvas).getPropertyValue('--ok') || '#117350';
      colors.fg = parseColor(ok);
    }

    ctx.save();
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    var scale = (size * dpr) / 64;
    ctx.scale(scale, scale);

    if (guide > 0.02) {
      ctx.save();
      ctx.translate(32, 32);
      ctx.rotate(rot);
      ctx.translate(-32, -32);

      /* Blend 240 points */
      var pts = [];
      for (var i = 0; i < 240; i++) {
        pts.push([
          fromPts[i][0] + (toPts[i][0] - fromPts[i][0]) * easeMorph,
          fromPts[i][1] + (toPts[i][1] - fromPts[i][1]) * easeMorph
        ]);
      }

      /* Guide curve at 16% opaque mix */
      ctx.beginPath();
      ctx.moveTo(pts[0][0], pts[0][1]);
      for (var j = 1; j < 240; j++) ctx.lineTo(pts[j][0], pts[j][1]);
      ctx.closePath();
      ctx.strokeStyle = mixRGB(colors.bg, colors.fg, 0.16 * guide);
      ctx.lineWidth = 2.8;
      ctx.lineCap = 'round';
      ctx.lineJoin = 'round';
      ctx.stroke();

      /* Tapered trail segments with opaque tone mixes (never darkening beads) */
      var segs = Math.max(4, Math.round(240 * trail));
      var headIdx = Math.floor(headArc * 240);
      for (var k = 0; k < segs; k++) {
        var s = k / segs;
        var idxA = (headIdx - segs + k + 240) % 240;
        var idxB = (idxA + 1) % 240;
        var tone = (0.16 + 0.84 * Math.pow(s, 1.6)) * guide;
        var w = 2.8 + 2.4 * Math.pow(s, 1.1);
        ctx.beginPath();
        ctx.moveTo(pts[idxA][0], pts[idxA][1]);
        ctx.lineTo(pts[idxB][0], pts[idxB][1]);
        ctx.strokeStyle = mixRGB(colors.bg, colors.fg, tone);
        ctx.lineWidth = w;
        ctx.lineCap = 'round';
        ctx.stroke();
      }
      ctx.restore();
    }

    if (markProgress > 0.01) {
      var p = markProgress;
      ctx.strokeStyle = mixRGB(colors.bg, colors.fg, 1);
      ctx.lineWidth = 4.8;
      ctx.lineCap = 'round';
      ctx.lineJoin = 'round';
      if (state === 'done') {
        ctx.beginPath();
        var seg1 = Math.min(1, p / 0.42);
        ctx.moveTo(17, 33);
        ctx.lineTo(17 + 10 * seg1, 33 + 10 * seg1);
        if (p > 0.42) {
          var seg2 = (p - 0.42) / 0.58;
          ctx.lineTo(27 + 20 * seg2, 43 - 21 * seg2);
        }
        ctx.stroke();
      } else if (state === 'error') {
        ctx.beginPath();
        var e1 = Math.min(1, p / 0.5);
        ctx.moveTo(21, 21);
        ctx.lineTo(21 + 22 * e1, 21 + 22 * e1);
        if (p > 0.5) {
          var e2 = (p - 0.5) / 0.5;
          ctx.moveTo(43, 21);
          ctx.lineTo(43 - 22 * e2, 21 + 22 * e2);
        }
        ctx.stroke();
      }
    }

    ctx.restore();
    if (!reduced && (!isTerminal || markProgress < 1)) {
      requestAnimationFrame(drawFrame);
    }
  }

  drawFrame(performance.now());

  return {
    setState: function (next) {
      if (next === state) return;
      if (CURVES[next]) {
        fromPts = CURVES[state] ? CURVES[state].pts : toPts;
        toPts = CURVES[next].pts;
        morphT = reduced ? 1 : 0;
      }
      if (next === 'done' || next === 'error') {
        markProgress = reduced ? 1 : 0;
      }
      state = next;
      if (reduced) drawFrame(performance.now());
    }
  };
}

