// Cards of different heights in columns, without holes: each one goes at the bottom of the shortest column, in their order.
// A card that is opened does not change column: only a card that comes or goes, or another number of columns, does that.
export function pack(node) {
  const cells = new ResizeObserver(draw);
  let last = '';
  let ids = new WeakMap(), next = 0;
  const id = (e) => { if (!ids.has(e)) ids.set(e, ++next); return ids.get(e); };
  function draw() {
    const css = getComputedStyle(node);
    const n = css.display === 'grid' ? css.gridTemplateColumns.split(' ').length : 1;
    const l = [...node.children];
    if (n < 2) { for (const e of l) e.style.gridArea = ''; node.style.gridAutoRows = node.style.rowGap = ''; last = ''; return; }
    const gap = parseFloat(css.columnGap) || 0;
    const now = n + ':' + l.map(id).join();
    node.style.gridAutoRows = '1px';
    node.style.rowGap = '0';
    const tall = Array(n).fill(0);
    for (const e of l) {
      const h = Math.ceil(e.offsetHeight + gap);
      const c = now === last && +e.dataset.col < n ? +e.dataset.col : tall.indexOf(Math.min(...tall));
      e.dataset.col = c;
      const at = `${tall[c] + 1} / ${c + 1} / span ${h} / auto`;
      if (e.style.gridArea !== at) e.style.gridArea = at;
      tall[c] += h;
    }
    last = now;
  }
  const watch = () => { cells.disconnect(); cells.observe(node); for (const e of node.children) cells.observe(e); draw(); };
  const kids = new MutationObserver(watch);
  kids.observe(node, { childList: true });
  watch();
  return { destroy() { cells.disconnect(); kids.disconnect(); } };
}
