<script>
  import { size } from './names.js';
  import { every } from './api.js';
  // The unified page: every part of the software is one folding line with its main figures visible when closed.
  // A left bar (wide screens) jumps to a line and opens it.
  import { t, locale } from './i18n.svelte.js';
  import { live, per, PERIODS, loadAct, loadLast, loadSum, loadDoctor } from './live.svelte.js';
  import { moves } from './motion.js';
  import Node from './Node.svelte';
  import Pill from './Pill.svelte';
  import Activity from './Activity.svelte';
  import Library from './Library.svelte';
  import History from './History.svelte';
  import Bilan from './Bilan.svelte';
  import Atlas from './Atlas.svelte';
  import Programs from './Programs.svelte';

  let { snap = null, upd = null } = $props();

  // what is open is remembered in the browser
  let open = $state((() => {
    try { return JSON.parse(localStorage.getItem('ag-open') || '{"act":true}'); } catch { return { act: true }; }
  })());
  function toggle(id) {
    open[id] = !open[id];
    try { localStorage.setItem('ag-open', JSON.stringify(open)); } catch { /* private mode: not remembered */ }
  }
  let current = $state('act');
  export function show(id) {
    open[id] = true;
    try { localStorage.setItem('ag-open', JSON.stringify(open)); } catch { /* ok */ }
    setTimeout(() => document.getElementById(id)?.scrollIntoView({ behavior: moves() ? 'smooth' : 'instant', block: 'start' }), 60);
  }

  // live figures
  $effect(() => {
    loadAct(); loadLast(); loadSum(); loadDoctor();
    const l = every(loadLast, 15000);
    const a = every(() => { if (!open.act) loadAct(); }, 8000); // (open, the section asks by itself)
    const b = every(loadSum, 60000);
    const c = every(loadDoctor, 300000);
    const calm = typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
    const d = calm ? null : setInterval(() => (per.idx = (per.idx + 1) % 3), 4000);
    return () => { a(); b(); c(); l(); if (d) clearInterval(d); };
  });

  const n = (v) => (v ?? 0).toLocaleString(locale());
  const go = size;
  // where the files of the library stand now, counted by the server
  const files = $derived(snap?.files ?? {});
  const total = $derived(snap?.items ?? 0);
  const nothing = $derived((files.best ?? 0) + (files.improved ?? 0));
  const failed = $derived(files.failed ?? 0);
  const todo = $derived(files.todo ?? 0);
  const act = $derived(live.act);
  const jobs = $derived(act?.jobs ?? []);
  const running = $derived(jobs.filter((j) => j.job?.status === 'running').length);
  const lane = (k) => act?.worker?.lanes?.[k] ?? {};
  const waiting = $derived((act?.worker?.ready ?? 0) + (act?.worker?.next_total ?? 0));
  const bucket = (p) => { const w = live.sum[p]?.windows?.[p]; return w && { n: w.changed ?? 0, audio: w.audio ?? 0, net: w.net ?? 0 }; };
  const perOf = (f) => PERIODS.map((p) => { const b = bucket(p); return b ? f(b) : '–'; });
  const netOf = (b) => (Math.abs(b.net) < 5e7 ? '' : b.net < 0 ? '−' : '+') + go(b.net);
  const sumDay = $derived(live.sum.day);
  const findings = $derived((live.doctor?.report?.findings ?? live.doctor?.report?.Findings ?? []).length);

  const NODES = [
    ['act', 'teal', '↯', 'Activity'], ['med', 'purple', '▦', 'Media library'], ['hist', 'coral', '↺', 'History'],
    ['res', 'green', '▥', 'Results'], ['prog', 'coral', '⧉', 'Programs'], ['mot', 'gray', '⚙︎', 'Engine and journal'], ['set', 'blue', '☰', 'Settings'],
    ['san', 'pink', '✚', 'Health and tools'],
  ];
  function go2(id) { current = id; show(id); }
  // the small bar at the bottom of a phone. A first touch goes to a part and opens it; a touch on the part you are in
  // closes it, and the page stays where it is
  const SHORT = { act: 'Activity', med: 'Media', hist: 'History', res: 'Results', prog: 'Programs', mot: 'Engine', set: 'Settings', san: 'Health' };
  let still = 0; // the page is on its way: what passes by is not where you are
  let col;
  let pad = $state(64); // room under the last part, so that any of them can come to the top of the screen
  const roomNeeded = () => Math.ceil(scrollY + innerHeight - (col.getBoundingClientRect().bottom + scrollY));
  function tap(id) {
    if (id === current && open[id]) { // closed: the page does not move
      pad = innerHeight;
      toggle(id);
      still = Date.now() + 700;
      setTimeout(() => (pad = Math.max(64, roomNeeded())), 650);
      return;
    }
    current = id;
    if (!open[id]) toggle(id);
    pad = innerHeight;
    glide(id);
  }
  // glide brings a part to the top, following it while what it holds arrives. A finger on the page stops it.
  function glide(id) {
    const el = document.getElementById(id);
    const from = scrollY, t0 = performance.now(), run = moves() ? 620 : 1;
    let stop = false;
    const quit = () => (stop = true);
    addEventListener('touchmove', quit, { once: true, passive: true });
    addEventListener('wheel', quit, { once: true, passive: true });
    still = Date.now() + 1300;
    const step = (now) => {
      if (stop || !el.isConnected) return;
      const k = Math.min(1, Math.max(0, (now - t0) / run));
      const to = el.getBoundingClientRect().top + scrollY - 6;
      scrollTo({ top: from + (to - from) * (1 - (1 - k) ** 3), behavior: 'instant' });
      if (now - t0 < 1200) requestAnimationFrame(step);
      else { pad = Math.max(64, roomNeeded()); removeEventListener('touchmove', quit); removeEventListener('wheel', quit); }
    };
    requestAnimationFrame(step);
  }
  const at = $derived(NODES.findIndex((x) => x[0] === current));
  function spy() {
    if (Date.now() < still) return;
    if (pad > 64 && col) pad = Math.max(64, Math.min(pad, roomNeeded())); // the empty room goes as you go back up
    let best = 'act';
    for (const [id] of NODES) {
      const el = document.getElementById(id);
      if (el && el.getBoundingClientRect().top < 140) best = id;
    }
    current = best;
  }
</script>

<svelte:window onscroll={spy} />

<div class="shell" style="--pad:{pad}px">
  <nav class="side" aria-label={t('Sections')}>
    {#each NODES as [id, c, ic, name]}
      <button data-c={c} class:on={current === id} onclick={() => go2(id)}>
        <span class="i">{ic}</span><span>{t(name)}</span>
        {#if id === 'act' && waiting}<b>{waiting}</b>{/if}
        {#if id === 'san' && findings}<b>{findings}</b>{/if}
      </button>
    {/each}
  </nav>

  <div class="col" bind:this={col}>
    <Node id="act" color="teal" icon="↯" title={t('Activity')} open={open.act} ontoggle={() => toggle('act')}>
      {#snippet preview()}
        <Pill value={n(running)} label="now running" />
        <Pill value={n(waiting)} label="in the queue" tone="y" />
        <Pill value={n(failed)} label="failures" tone={failed ? 'r' : ''} />
      {/snippet}
      {#snippet line()}
        {#if act?.worker?.paused}<span>⏸ {t('Paused')}</span>
        {:else if jobs.find((j) => j.job?.status === 'running')}
          {@const j = jobs.find((x) => x.job?.status === 'running')}
          <span>{j.title}</span>
        {/if}
      {/snippet}
      {#if open.act}<Activity part="live" />{/if}
    </Node>

    <Node id="med" color="purple" icon="▦" title={t('Media library')} sub={t('movies and series')} open={open.med} ontoggle={() => toggle('med')}>
      {#snippet preview()}
        <Pill value={n(total)} label="titles" />
        <Pill value={n(todo)} label="to treat" tone="y" />
        <Pill value={n(nothing)} label="already at best" tone="g" />
      {/snippet}
      {#if open.med}<Library {snap} />{/if}
    </Node>

    <Node id="hist" color="coral" icon="↺" title={t('History')} open={open.hist} ontoggle={() => toggle('hist')}>
      {#snippet preview()}
        <Pill vals={perOf((b) => n(b.n))} label="changes made" />
        <Pill vals={perOf((b) => n(b.audio))} label="tracks added" />
        <Pill value={n(failed)} label="failures" tone={failed ? 'r' : ''} />
      {/snippet}
      {#if open.hist}<History />{/if}
    </Node>

    <Node id="res" color="green" icon="▥" title={t('Results')} open={open.res} ontoggle={() => toggle('res')}>
      {#snippet preview()}
        <Pill value={n(sumDay?.changed)} label="files changed" tone="g" />
        <Pill vals={perOf(netOf)} label="net space" />
        <Pill value={n(sumDay?.nothing)} label="already at best" />
      {/snippet}
      {#if open.res}<Bilan /><Atlas />{/if}
    </Node>

    <Node id="prog" color="coral" icon="⧉" title={t('Programs')} sub="Radarr, Sonarr, Prowlarr…" open={open.prog} ontoggle={() => toggle('prog')}>
      {#if open.prog}<Programs />{/if}
    </Node>

    <Node id="mot" color="gray" icon="⚙︎" title={t('Engine and journal')} open={open.mot} ontoggle={() => toggle('mot')}>
      {#snippet preview()}
        <Pill value={act?.worker?.paused ? t('Paused') : running ? t('Running') : t('Idle')} label="" tone={act?.worker?.paused ? 'y' : 'g'} />
        <Pill value={(lane('prepare').running ?? 0) + ' / ' + (act?.worker?.workers?.prepare ?? 0)} label="Preparation" />
        <Pill value={(lane('process').running ?? 0) + ' / ' + (act?.worker?.workers?.process ?? 0)} label="Download" />
      {/snippet}
      {#snippet line()}{#if live.lastLine}<span>{live.lastLine.length > 110 ? live.lastLine.slice(0, 110) + '…' : live.lastLine}</span>{/if}{/snippet}
      <Node nested color="gray" title={t('Engine')} open={open['mot-e']} ontoggle={() => toggle('mot-e')}>
        {#if open['mot-e']}<Activity part="engine" />{/if}
      </Node>
      <Node nested color="gray" title={t('Journal')} open={open['mot-j']} ontoggle={() => toggle('mot-j')}>
        {#if open['mot-j']}<Activity part="journal" />{/if}
      </Node>
    </Node>

    <Node id="set" color="blue" icon="☰" title={t('Settings')} open={open.set} ontoggle={() => toggle('set')}>
      {#snippet preview()}
        <Pill value={snap?.release ?? ''} label="version" />
        <Pill value={upd?.newer ? t('Update available') : !upd || upd.error ? t('Update not checked') : t('Up to date')} label="" tone={upd?.newer ? 'y' : !upd || upd.error ? '' : 'g'} />
        <Pill value={snap?.mode === 'auto' ? t('automatic') : t('with approval')} label="mode" />
      {/snippet}
      {#if open.set}{#await import('./Settings.svelte')}<p class="hint">…</p>{:then m}<m.default acc />{:catch}<p class="hint">{t('This part could not be loaded: reload the page.')}</p>{/await}{/if}
    </Node>

    <Node id="san" color="pink" icon="✚" title={t('Health and tools')} open={open.san} ontoggle={() => toggle('san')}>
      {#snippet preview()}
        <Pill value={n(findings)} label="points to look at" tone={findings ? 'y' : 'g'} />
        <Pill value={n(failed)} label="failures" tone={failed ? 'r' : ''} />
      {/snippet}
      {#if open.san}{#await import('./Tools.svelte')}<p class="hint">…</p>{:then m}<m.default />{:catch}<p class="hint">{t('This part could not be loaded: reload the page.')}</p>{/await}{/if}
    </Node>
  </div>
</div>

<nav class="bar" aria-label={t('Sections')}>
  <i class="line" data-c={NODES[at]?.[1]} style="transform:translateX({at * 100}%)"></i>
  {#each NODES as [id, c, ic, name]}
    <button data-c={c} class:on={current === id} class:up={open[id]} aria-label={t(name)} aria-expanded={!!open[id]} onclick={() => tap(id)}>
      <span class="i">{ic}</span>
      {#if (id === 'act' && running) || (id === 'san' && findings)}<b class="dot"></b>{/if}
      <small>{current === id ? t(SHORT[id]) : ''}</small>
    </button>
  {/each}
</nav>

<style>
  .bar { position: fixed; left: 0; right: 0; bottom: 0; z-index: 20; display: grid; grid-template-columns: repeat(8, 1fr); background: #000; border-top: 1px solid #1f1f1f; padding-bottom: env(safe-area-inset-bottom); }
  .bar button { all: unset; box-sizing: border-box; position: relative; cursor: pointer; height: 50px; text-align: center; color: var(--cf); opacity: .55; -webkit-tap-highlight-color: transparent; }
  .bar .up { opacity: .85; } .bar .on { opacity: 1; }
  .bar button:focus-visible { outline: 2px solid var(--cf); outline-offset: -3px; border-radius: 10px; }
  .bar .i { display: block; font-size: 19px; line-height: 22px; padding-top: 8px; }
  .bar small { display: block; font-size: 11px; line-height: 14px; white-space: nowrap; }
  .bar .dot { position: absolute; top: 8px; right: 22%; width: 6px; height: 6px; border-radius: 99px; background: var(--cf); }
  .bar .line { position: absolute; top: -1px; left: 0; width: 12.5%; height: 2px; background: var(--cf); }
  :global(html.mv) .bar .line { transition: transform .42s cubic-bezier(.3, 1.4, .5, 1), background .4s; }
  :global(html.mv) .bar .i { transition: transform .3s cubic-bezier(.3, 1.8, .5, 1); } :global(html.mv) .bar .on .i { transform: scale(1.18); }
  :global(html.mv) .bar .dot { animation: beat 1.4s infinite; } @keyframes beat { 50% { transform: scale(1.8); opacity: .35; } }
  .shell { padding-bottom: var(--pad); }
  @media (min-width: 900px) { .bar { display: none; } .shell { padding-bottom: 0; } }
  .shell { display: block; }
  .side { display: none; }
  .col { min-width: 0; }
  @media (min-width: 900px) {
    .shell { display: grid; grid-template-columns: 210px minmax(0, 1fr); gap: 1em; align-items: start; }
    .side { display: grid; gap: 2px; position: sticky; top: 3.6em; align-self: start; border: 1px solid #1f1f1f; border-radius: 12px; padding: 8px; }
    .side button { display: flex; align-items: center; gap: .6em; text-align: left; background: #000; border: 1px solid transparent; border-radius: 8px; padding: .45em .6em; }
    .side button .i { color: var(--cf); width: 1.2em; text-align: center; }
    .side button b { margin-left: auto; font-size: .75em; font-weight: 500; color: var(--cf); }
    .side button:hover { border-color: var(--c4); }
    .side button.on { border-color: var(--c4); }
  }
</style>
