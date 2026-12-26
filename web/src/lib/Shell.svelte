<script>
  import { tick } from 'svelte';
  import { size } from './names.js';
  import { every } from './api.js';
  // The three parts of the page: what is going on, what was done, and the settings (with the library, the programs and the
  // tools, which are seldom looked at). A phone shows one at a time, chosen in the dock at the bottom; a wide screen shows
  // them side by side as upright shutters.
  import { t, locale } from './i18n.svelte.js';
  import { live, per, PERIODS, loadAct, loadLast, loadSum, loadDoctor } from './live.svelte.js';
  import { alertsOf } from './alerts.js';
  import { workOf, about } from './left.js';
  import { moves } from './motion.js';
  import Node from './Node.svelte';
  import Pill from './Pill.svelte';
  import Activity from './Activity.svelte';
  import History from './History.svelte';
  import ServerBar from './ServerBar.svelte';
  import Icon from './Icon.svelte';
  import { screen } from './screen.svelte.js';

  let { snap = null, upd = null } = $props();

  const PARTS = [['act', 'teal', 'activity', 'Activity'], ['set', 'blue', 'settings', 'Settings'], ['hist', 'coral', 'history', 'History']];
  let current = $state('act');
  let seen = $state(false); // the settings stay alive once opened: what was typed there and not saved is not lost
  // ---- wide screens: the shutters, as many open as the screen can hold; one more closes the one opened the longest ago ----
  let doors = $state((() => { try { return JSON.parse(localStorage.getItem('ag-doors')); } catch { return null; } })() ?? ['act', 'hist', 'set']); // the last ones opened come first
  const up = $derived(Object.fromEntries(PARTS.map(([id]) => [id, screen.wide ? doors.slice(0, screen.cols).includes(id) : id === current])));
  $effect(() => { if (up.set) seen = true; });
  function toggle(id) {
    if (!screen.wide) return go(id);
    const on = doors.slice(0, screen.cols);
    doors = on.includes(id) ? on.filter((x) => x !== id) : [id, ...on];
    try { localStorage.setItem('ag-doors', JSON.stringify(doors)); } catch { /* private mode: not remembered */ }
  }
  // ---- a phone: each part keeps its place while another is looked at; touching the one you are in goes back to its top ----
  const place = {};
  function go(id) {
    if (id === current) return scrollTo({ top: 0, behavior: moves() ? 'smooth' : 'instant' });
    place[current] = scrollY;
    current = id;
    tick().then(() => scrollTo({ top: place[id] ?? 0, behavior: 'instant' }));
  }
  $effect(() => { live.snap = snap; });
  // live figures
  $effect(() => {
    loadAct(); loadLast(); loadSum(); loadDoctor();
    const l = every(loadLast, 15000);
    const a = every(() => { if (!up.act) loadAct(); }, 8000); // (open, the section asks by itself)
    const b = every(loadSum, 60000);
    const c = every(loadDoctor, 300000);
    const d = !moves() ? null : setInterval(() => (per.idx = (per.idx + 1) % 3), 4000);
    return () => { a(); b(); c(); l(); if (d) clearInterval(d); };
  });

  const n = (v) => (v ?? 0).toLocaleString(locale());
  // where the files of the library stand now, counted by the server
  const files = $derived(snap?.files ?? {});
  const failed = $derived(files.failed ?? 0);
  const act = $derived(live.act);
  const work = $derived(workOf(act));
  const waiting = $derived((act?.worker?.ready ?? 0) + (act?.worker?.next_total ?? 0));
  const bucket = (p) => { const w = live.sum[p]?.windows?.[p]; return w && { n: w.changed ?? 0, audio: w.audio ?? 0, net: w.net ?? 0 }; };
  const perOf = (f) => PERIODS.map((p) => { const b = bucket(p); return b ? f(b) : '–'; });
  const netOf = (b) => (Math.abs(b.net) < 5e7 ? '' : b.net < 0 ? '−' : '+') + size(b.net);
  const findings = $derived(alertsOf(live.doctor).length);

  // ---- the dock: under the finger the icons grow, the nearest most, and it tells its name; it is chosen when the finger goes ----
  let bar = $state(), near = $state(''), grow = $state({}), held = false;
  function feel(e) {
    const all = bar.getBoundingClientRect(), side = all.height > all.width; // (a phone on its side: the dock is upright)
    let best = 1e9;
    for (const b of bar.querySelectorAll('button')) {
      const r = b.getBoundingClientRect(), far = side ? Math.abs(e.clientY - (r.top + r.height / 2)) : Math.abs(e.clientX - (r.left + r.width / 2));
      if (moves()) grow[b.dataset.id] = 1 + 0.45 * Math.max(0, 1 - far / 110);
      if (far < best) { best = far; near = b.dataset.id; }
    }
  }
  const rest = () => { grow = {}; near = ''; held = false; };
  const dock = {
    onpointerdown(e) { if (e.button) return; held = true; try { bar.setPointerCapture(e.pointerId); } catch { /* the finger already left */ } feel(e); },
    onpointermove(e) { if (held || e.pointerType === 'mouse') feel(e); },
    onpointerup(e) { if (held && near && e.clientY > bar.getBoundingClientRect().top - 60 && e.clientX > bar.getBoundingClientRect().left - 60) go(near); rest(); }, // (slid far above: nothing)
    onpointercancel: rest,
    onpointerleave() { if (!held) rest(); },
  };
  const count = $derived({ act: work.files, set: findings }); // the small figure on an icon
</script>

{#if screen.wide || up.act}<ServerBar />{/if}
<div class="shell">
  <div class="col">
    {#if screen.wide || up.act}<Node id="act" color="teal" icon="↯" title={t('Activity')} open={up.act} ontoggle={() => toggle('act')}>
      {#snippet preview()}
        <Pill value={work.files} label="now running" />
        <Pill value={waiting} label="in the queue" tone="y" />
        <Pill value={failed} label="failure|failures" tone={failed ? 'r' : ''} />
        {#if work.torrents}<Pill value={work.torrents} label="torrent|torrents" tone="q" />{/if}
      {/snippet}
      {#snippet aside()}
        {#if act?.worker?.paused}{t('Paused')}
        {:else if work.files}<b>1 / {work.files}</b>{#if work.first}<span class="lf">· {about(work.first)}</span>{/if}{/if}
      {/snippet}
      <Activity part="live" />
    </Node>{/if}
    {#if screen.wide || up.set || seen}<div class="keep" class:away={!screen.wide && !up.set}><Node id="set" color="blue" icon="⚙︎" title={t('Settings')} open={up.set || (!screen.wide && seen)} ontoggle={() => toggle('set')}>
      {#snippet preview()}
        <Pill value={snap?.release ?? ''} label="version" />
        <Pill value={upd?.newer ? t('Update available') : !upd || upd.error ? t('Update not checked') : t('Up to date')} label="" tone={upd?.newer ? 'y' : !upd || upd.error ? '' : 'g'} />
        {#if findings}<Pill value={findings} label="point to look at|points to look at" tone="y" />{/if}
      {/snippet}
      {#await import('./Settings.svelte')}<p class="hint">…</p>{:then m}<m.default {snap} />{:catch}<p class="hint">{t('This part could not be loaded: reload the page.')}</p>{/await}
    </Node></div>{/if}
    {#if screen.wide || up.hist}<Node id="hist" color="coral" icon="↺" title={t('History')} open={up.hist} ontoggle={() => toggle('hist')}>
      {#snippet preview()}
        <Pill vals={perOf((b) => n(b.n))} label="change made|changes made" />
        <Pill vals={perOf((b) => n(b.audio))} label="track added|tracks added" />
        <Pill vals={perOf(netOf)} label="net space" />
        {#if failed}<Pill value={failed} label="failure|failures" tone="r" />{/if}
      {/snippet}
      <History />
    </Node>{/if}
  </div>
</div>

{#if !screen.wide}
<nav class="bar" aria-label={t('Sections')} bind:this={bar} {...dock}>
  {#each PARTS as [id, c, ic, name]}
    <button data-id={id} data-c={c} class:on={current === id} class:near={near === id} aria-label={t(name)} aria-current={current === id ? 'page' : undefined} onclick={(e) => { if (!e.detail) go(id); }}>
      <span class="i {id}" style={grow[id] ? `--z:${grow[id]}` : undefined}><Icon name={ic} size="56%" />{#if count[id]}<b>{count[id]}</b>{/if}</span>
      <small>{t(name)}</small>
    </button>
  {/each}
</nav>
{/if}

<style>
  .lf { margin-left: .35em; }
  .bar { position: fixed; left: 0; right: 0; bottom: 0; z-index: 20; display: flex; justify-content: space-evenly; align-items: flex-end; height: 84px; box-sizing: content-box; background: #000; border-top: 1px solid #1f1f1f; padding: 0 0 max(6px, env(safe-area-inset-bottom)); touch-action: none; user-select: none; -webkit-user-select: none; -webkit-touch-callout: none; }
  .bar button { all: unset; box-sizing: border-box; cursor: pointer; width: 30%; max-width: 150px; height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: flex-end; color: var(--cf); -webkit-tap-highlight-color: transparent; }
  .bar .i { --s: 44px; position: relative; display: grid; place-items: center; width: var(--s); height: var(--s); border-radius: 30%; border: 1px solid #2d2d2d; background: #0d0d0d; transform: scale(var(--z, 1)); transform-origin: 50% 100%; }
  .bar .act { --s: 52px; } .bar .hist { --s: 46px; } .bar .set { --s: 36px; }
  .bar .on .i { --z: 1.1; background: color-mix(in srgb, var(--c4) 45%, #000); border-color: var(--cf); }
  .bar button:focus-visible .i { outline: 2px solid var(--cf); outline-offset: 3px; }
  .bar .i b { position: absolute; top: -6px; right: -8px; min-width: 18px; line-height: 18px; padding: 0 3px; box-sizing: border-box; border-radius: 9px; font-size: 11px; font-weight: 600; text-align: center; background: var(--cf); color: #000; } .bar .set b { background: #ffc93c; }
  .bar small { height: 0; opacity: 0; font-size: 12px; font-weight: 500; line-height: 18px; white-space: nowrap; }
  .bar .on small, .bar .near small { height: 18px; opacity: 1; margin-top: 3px; }
  .bar:has(.near) .on:not(.near) small { height: 0; opacity: 0; margin: 0; }
  :global(html.mv) .bar .i { transition: transform .22s cubic-bezier(.3, 1.7, .5, 1), background .2s, border-color .2s; } :global(html.mv) .bar small { transition: height .2s, opacity .2s; }
  .shell { --dock: calc(90px + env(safe-area-inset-bottom)); padding-bottom: calc(var(--dock) + 20px); }
  .col { min-width: 0; } .keep { display: contents; } .away { display: none; }
  /* a phone: the part is chosen in the dock, there is nothing to fold, and its figures are just below */
  :global(html:not([data-wide])) .col :global(:is(#hist, #set) > .hd .pv) { display: none; }
  :global(html:not([data-wide])) .col > :global(.n > .hd .cv), :global(html:not([data-wide])) .keep > :global(.n > .hd .cv) { display: none; }
</style>
