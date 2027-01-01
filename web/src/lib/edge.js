// The end of the page, felt: what scrolls stretches a little past its end and comes back like a spring, and a light shows
// on the edge that was reached. A phone or a tablet already stretches the page itself: there, only the light is added.
import { moves } from './motion.js';
import { looks } from './looks.svelte.js';

const root = document.scrollingElement ?? document.documentElement;
const finger = typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches;
const on = () => looks.elastic && moves();
// (a part of the page that fits entirely stretches too, as on an iPad: those have overscroll-behavior none)
function can(e) {
  if (e === root) return true;
  const css = getComputedStyle(e);
  return /auto|scroll/.test(css.overflowY) && (e.scrollHeight > e.clientHeight + 1 || css.overscrollBehaviorY === 'none');
}
const left = (e) => e.scrollHeight - (e === root ? innerHeight : e.clientHeight) - e.scrollTop; // (the bars of a phone come and go)

// what would go past its end when going up (-1) or down (1) from here; null = something can still scroll
function past(from, way) {
  for (let e = from; e; e = e.parentElement) {
    if (e.matches?.('.bar, input[type=range]')) return null;
    if (e === document.body || e === document.documentElement) break;
    if (!can(e)) continue;
    if (way < 0 ? e.scrollTop > 0.5 : left(e) > 1) return null;
    if (getComputedStyle(e).overscrollBehaviorY !== 'auto') return e;
  }
  return (way < 0 ? root.scrollTop > 0.5 : left(root) > 1) ? null : root;
}

let el = null, way = 1, x = 0, push = 0, held = null, last = 0, id = 0;
let light = null, dark = 0;
const rubber = (d, h) => (1 - 1 / ((Math.abs(d) * 0.55) / h + 1)) * h;
const parts = (e) => (e === root ? document.querySelectorAll('.shell > .col') : e.children);

function shine(e, side, far) {
  if (!light) { light = document.createElement('div'); light.className = 'edge'; light.setAttribute('aria-hidden', 'true'); document.body.append(light); }
  const r = e === root ? { left: 0, width: innerWidth, top: 0, bottom: innerHeight } : e.getBoundingClientRect();
  const bottom = e === root ? document.querySelector('nav.bar')?.getBoundingClientRect().top ?? r.bottom : r.bottom;
  const s = light.style;
  s.left = r.left + 'px'; s.width = r.width + 'px';
  s.top = (side < 0 ? Math.max(0, r.top) : Math.min(innerHeight, bottom) - 34) + 'px';
  light.classList.toggle('low', side > 0);
  s.opacity = Math.min(1, far / 46);
}
function draw() {
  const touchable = el !== root || !finger;
  const d = Math.abs(x) < 0.3 ? 0 : x;
  if (touchable) for (const c of parts(el)) c.style.translate = d ? `0 ${(-way * d).toFixed(1)}px` : '';
  shine(el, way, d);
}
function step(now) {
  const dt = Math.min(40, now - last);
  last = now;
  if (held == null) { x = (x + push) * Math.exp(-dt / 95); push = 0; } else x = rubber(held, el.clientHeight || innerHeight);
  draw();
  if (held != null || Math.abs(x) >= 0.3) id = requestAnimationFrame(step);
  else { x = 0; draw(); id = 0; el = null; }
}
function start(e, side) {
  if (el && (el !== e || way !== side)) { x = 0; draw(); }
  el = e; way = side;
  if (!id) { last = performance.now(); id = requestAnimationFrame(step); }
}

export function watchEdges() {
  const wear = () => document.documentElement.classList.toggle('elastic', on());
  wear();
  addEventListener('ag-looks', wear);

  addEventListener('wheel', (e) => {
    if (!on() || e.ctrlKey || e.defaultPrevented || !e.deltaY || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
    const side = Math.sign(e.deltaY), over = past(e.target, side);
    if (!over) return;
    const d = Math.abs(e.deltaY) * (e.deltaMode ? 30 : 1);
    push += (Math.min(d, 120) * 0.24) / (1 + x / 26); // (the further, the harder)
    start(over, side);
  }, { passive: true });

  let y0 = null, from = null, speed = 0, seen = { y: 0, t: 0 }, let_go = 0;
  addEventListener('touchstart', (e) => { y0 = null; from = e.touches.length === 1 ? e.target : null; seen = { y: e.touches[0].clientY, t: e.timeStamp }; speed = 0; }, { passive: true });
  addEventListener('touchmove', (e) => {
    if (!on() || !from || e.touches.length !== 1) return;
    const y = e.touches[0].clientY, side = Math.sign(seen.y - y);
    if (e.timeStamp > seen.t) speed = (seen.y - y) / (e.timeStamp - seen.t);
    seen = { y, t: e.timeStamp };
    if (y0 != null) { // it is stretched: the finger decides, both ways
      const d = (y0 - y) * way;
      if (d <= 0) { y0 = null; held = null; } else held = d;
      return;
    }
    const over = side && past(from, side);
    if (!over || (over === root && finger)) return; // (the device stretches the page: see below)
    y0 = y; held = 0.5;
    start(over, side);
  }, { passive: true });
  const end = () => { y0 = null; held = null; from = null; let_go = performance.now(); };
  addEventListener('touchend', end, { passive: true });
  addEventListener('touchcancel', end, { passive: true });

  addEventListener('scroll', (e) => {
    if (!on()) return;
    const s = e.target === document ? root : e.target;
    if (s === root) { // past its end by the device itself
      const far = Math.max(-root.scrollTop, -left(root));
      if (far > 0.5) {
        shine(root, root.scrollTop < 0 ? -1 : 1, far);
        clearTimeout(dark);
        dark = setTimeout(() => { if (!el) light.style.opacity = 0; }, 160);
        return;
      }
      if (finger && light && !el) light.style.opacity = 0;
      if (finger) return;
    }
    // thrown by the finger, and arrived at the end with some speed left
    if (!el && let_go && performance.now() - let_go < 2500 && Math.abs(speed) > 0.25 && s instanceof Element && can(s)) {
      const side = Math.sign(speed);
      if (side < 0 ? s.scrollTop <= 0.5 : left(s) <= 1) { push = Math.min(34, Math.abs(speed) * 16); speed = 0; start(s, side); }
    }
  }, { passive: true, capture: true });
}
