<script>
  // A bar that is moving on: a bright head at the front, and light that runs up to it from behind.
  // pct: how far (null = under way without a figure: the comet then crosses the bar). live: false = a still bar.
  let { pct = null, live = false, color = 'var(--c)', height = 6 } = $props();
  const free = $derived(live && pct == null);
  const p = $derived(free ? 100 : Math.max(0, Math.min(100, Number(pct) || 0)));
  const head = $derived(live && p > 0 && (free || p < 100));
</script>

<span class="comet" class:free class:head style="--k:{color};--p:{p}%;height:{height}px">
  <span class="tr"><span class="fl">{#if head}<i></i>{/if}</span></span>
  {#if head && !free}<b></b>{/if}
</span>

<style>
  .comet { position: relative; display: block; min-width: 0; }
  .tr, .fl { display: block; height: 100%; border-radius: 99px; overflow: hidden; }
  .tr { background: #151515; }
  .fl { position: relative; width: var(--p); background: var(--k); transition: width .9s ease; }
  .head .fl { background: linear-gradient(90deg, color-mix(in srgb, var(--k) 25%, #000), var(--k)); }
  .free .fl { background: none; }
  i { position: absolute; inset: 0 auto 0 0; width: 40%; border-radius: 99px; background: linear-gradient(90deg, transparent, color-mix(in srgb, var(--k) 15%, #fff) 80%, transparent); transform: translateX(-105%); }
  .free i { width: 55%; background: linear-gradient(90deg, transparent, var(--k) 70%, #fff); }
  b { position: absolute; top: 50%; left: max(5px, var(--p)); width: 10px; height: 10px; margin: -5px 0 0 -7px; border-radius: 99px; background: color-mix(in srgb, var(--k) 12%, #fff);
    box-shadow: 0 0 10px 2px color-mix(in srgb, var(--k) 65%, transparent), -8px 0 12px 0 color-mix(in srgb, var(--k) 45%, transparent); transition: left .9s ease; }
  :global(html.mv) i { animation: run 2.1s cubic-bezier(.5, 0, .3, 1) infinite; }
  :global(html.mv) .free i { animation: cross 1.9s cubic-bezier(.5, .1, .4, .9) infinite; }
  :global(html.mv) b { animation: glow 2.1s ease-in-out infinite; }
  :global(html:not(.mv)) .free i { transform: none; width: 100%; opacity: .7; }
  :global(html:not(.mv)) :is(.fl, b) { transition: none; }
  @keyframes run { 0% { transform: translateX(-105%); opacity: 0; } 50% { opacity: .9; } 88% { transform: translateX(165%); opacity: .9; } 100% { transform: translateX(175%); opacity: 0; } }
  @keyframes cross { from { transform: translateX(-105%); } to { transform: translateX(190%); } }
  @keyframes glow { 0%, 100% { transform: scale(.82); } 85% { transform: scale(1.12); } }
</style>
