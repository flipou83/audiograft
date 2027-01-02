// Cards of different heights in columns, without holes: each one goes at the bottom of the shortest column, in their order.
// A card that is opened does not change column: only a card that comes or goes, or another number of columns, does that.
export function pack(node) {
  const cells = new ResizeObserver(draw);
  let last = '';
  let ids = new WeakMap(), next = 0;
  const id = (e) => { if (!ids.has(e)) ids.set(e, ++next); return ids.get(e); };
  function draw() {
    const css = getComputedStyle(node);
    const l = [...node.children];
    // the columns are counted with every card in the first one: a card left in a column that is no longer there keeps it
    // alive, as thin as a letter, and the block never found its right number again when it was made narrower
    if (last) for (const e of l) e.style.gridColumn = '1';
    const n = css.display === 'grid' ? css.gridTemplateColumns.split(' ').length : 1;
    if (n < 2) { for (const e of l) e.style.gridArea = ''; node.style.gridAutoRows = node.style.rowGap = ''; last = ''; return; }
    // and measured with every column in use: an empty one gives its room to the others, and the cards would be too wide
    l.forEach((e, i) => (e.style.gridColumn = String((i % n) + 1)));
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
