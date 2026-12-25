// Keeps what you are reading where it is while the page refreshes itself. The numbers change; the page does not move,
// even when something above grows, shrinks, appears or goes away. iPhone browsers do not do this on their own.
const MARKS = '.strip, .gtitle, .ac .top, .wl, .g, .tl, .ba, .lab, .hint, .row-actions, .grp, .item, .rest';

export function still(node) {
  // what scrolls: the part itself on a wide screen, else the page
  const box = () => {
    for (let e = node.parentElement; e && e !== document.body; e = e.parentElement) if (e.scrollHeight > e.clientHeight + 1 && /auto|scroll/.test(getComputedStyle(e).overflowY)) return e;
    return document.scrollingElement;
  };
  let el = null;
  let top = 0;
  const hold = (e) => { el = e; top = e ? e.getBoundingClientRect().top : 0; };
  // what is being read: the mark closest to the upper third of the screen
  const look = () => {
    const eye = innerHeight * 0.35;
    let best = null;
    let near = Infinity;
    for (const e of node.querySelectorAll(MARKS)) {
      const r = e.getBoundingClientRect();
      if (r.bottom <= 0 || r.top >= innerHeight) continue;
      const d = Math.abs(r.top - eye);
      if (d < near) { near = d; best = e; }
    }
    hold(best);
  };
  // what was touched stays put, so that what it opens unfolds below it
  const touch = (e) => { const m = e.target.closest?.(MARKS); if (m) hold(m); };
  const fix = () => {
    if (!el || !el.isConnected) return look();
    const d = el.getBoundingClientRect().top - top;
    // at the very top of the page there is nothing to hold: new things simply show
    const b = Math.abs(d) >= 1 && box();
    if (b && b.scrollTop > 0) b.scrollBy({ top: d, behavior: 'instant' });
    top = el.getBoundingClientRect().top;
  };
  const native = document.documentElement.style.overflowAnchor;
  document.documentElement.style.overflowAnchor = 'none'; // one of the two must do it, not both
  const changes = new MutationObserver(fix);
  changes.observe(node, { childList: true, subtree: true, characterData: true });
  const sizes = new ResizeObserver(fix);
  sizes.observe(node);
  addEventListener('scroll', look, { passive: true, capture: true });
  node.addEventListener('pointerdown', touch, { passive: true });
  look();
  return {
    destroy() {
      changes.disconnect();
      sizes.disconnect();
      removeEventListener('scroll', look, { capture: true });
      node.removeEventListener('pointerdown', touch);
      document.documentElement.style.overflowAnchor = native;
    },
  };
}
