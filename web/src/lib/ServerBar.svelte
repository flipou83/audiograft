<script>
  // The state of the machine, always at the top: processor, graphics chip, network, free space, and
  // what each computer is doing.
  import { api, every } from './api.js';
  import { t, dec, unit } from './i18n.svelte.js';
  import { mbps, size, filmOf } from './names.js';
  import { workName } from './rail.js';
  import Icon from './Icon.svelte';

  let s = $state(null);
  async function load() {
    if (document.hidden) return;
    try { s = await api('/api/server'); } catch { /* the header says it when the server does not answer */ }
  }
  $effect(() => { load(); const soon = setTimeout(load, 2500); const stop = every(load, 5000); return () => { clearTimeout(soon); stop(); }; });

  const pct = (p) => (p == null ? '–' : Math.round(p) + '\u00a0%');
  let disk = $derived(s?.disk);
  let room = $derived(s?.room);
  const big = (d) => { const x = d.free_gb * GIB; return x >= 1e13 ? dec(x / 1e12, 1) + '\u00a0' + unit('TB') : size(x); };
  const GIB = 1.073741824e9;
  // the ring of a drive fills up as the drive does. The one of the films counts nothing but the films and series, and the
  // room that is left: what else is on the same drive is not shown
  const share = (d) => (!d ? 0 : d.used_gb ? (d.used_gb / (d.used_gb + d.free_gb)) * 100 : 100 - (d.free_gb / d.total_gb) * 100);
  // processor, graphics chip, Internet, then the room of the two kinds of drives: the one of the downloads, the one of the films
  let rings = $derived(!s ? [] : [
    { id: 'cpu', name: 'Processor', chip: 'CPU', c: '#ff5ca8', p: s.cpu, ours: s.cpu_ours, v: pct(s.cpu) },
    { id: 'gpu', name: 'Graphics chip', chip: 'GPU', c: s.gpu_on ? '#b06cf0' : '#777', p: s.gpu_on ? s.gpu : 0, ours: s.gpu_ours ? s.gpu : 0, v: s.gpu_on ? pct(s.gpu) : '–' },
    { id: 'net', name: 'SABnzbd receives', icon: 'world-download', c: '#4fd1c5', p: ((s.down ?? 0) / Math.max(s.down_max || 0, s.down ?? 0, 1)) * 100, // full = the fastest ever seen here
      v: s.down == null ? '–' : mbps(s.down < 10 ? Math.round(s.down * 10) / 10 : Math.round(s.down)) },
    { id: 'down', name: room?.same ? 'Free space' : 'Free space of the downloads', icon: 'folder-down', c: disk?.low ? 'var(--c-err)' : '#6bd06b', p: share(disk), v: disk ? size(disk.free_gb * GIB) : '–' },
    ...(room && !room.same ? [{ id: 'films', name: 'Free space of the library', icon: 'movie', c: share(room) > 95 ? 'var(--c-err)' : '#ffc93c', p: share(room), v: big(room) }] : []),
  ]);
  // the other computers that help: their processor and their graphics chip, each under its name
  let helpers = $derived(s?.helpers ?? []);
  const two = (h) => [
    { id: 'cpu', name: 'Processor', chip: 'CPU', c: h.online ? '#ff5ca8' : '#777', p: h.online ? h.cpu : 0, ours: h.cpu_ours, v: h.online ? pct(h.cpu) : '–' },
    { id: 'gpu', name: 'Graphics chip', chip: 'GPU', c: h.online && h.gpu_on ? '#b06cf0' : '#777', p: h.online && h.gpu_on ? h.gpu : 0, ours: h.gpu_ours ? h.gpu : 0, v: h.online && h.gpu_on ? pct(h.gpu) : '–' },
  ];
  // what a computer is doing, each thing on its line; then what takes its processor or its chip besides Audiograft
  const LOT = 8; // percent: under it, the other programs are not worth a line
  function lines(m) {
    if (m.online === false) return [{ id: 'off', icon: 'cpu', c: '#8a928f', a: t('does not answer'), b: '' }];
    const l = (m.works ?? []).map((w, i) => ({ id: i + w.id + w.title, icon: w.chip ? 'photo' : 'cpu', c: w.chip ? '#b06cf0' : '#ff5ca8', a: t(w.care ? 'checks the library' : workName(w.id)), b: w.pause ? t('paused: somebody is watching') : filmOf(w.title), p: !w.pause && w.pct >= 1 ? Math.round(w.pct) + ' %' : '' }))
      .sort((x, y) => (x.icon === y.icon ? 0 : x.icon === 'cpu' ? -1 : 1));
    const rest = (m.cpu ?? 0) - (m.cpu_ours ?? 0);
    if (rest >= LOT) l.push({ id: 'oc', icon: 'cpu', c: OTHERS, a: t('Other programs'), b: Math.round(rest) + ' %' });
    if (m.gpu_on && !m.gpu_ours) {
      if (m.yields) { if (!(m.works ?? []).some((w) => w.chip)) l.push({ id: 'og', icon: 'photo', c: OTHERS, a: t('Graphics chip'), b: t('paused: somebody is watching') }); }
      else if ((m.gpu ?? 0) >= LOT) l.push({ id: 'og', icon: 'photo', c: OTHERS, a: t('Other programs'), b: Math.round(m.gpu) + ' %' });
      else if (s.update) l.push({ id: 'og', icon: 'photo', c: OTHERS, a: t('Graphics chip'), b: t('Waits for the update') });
    }
    return l.length ? l : [{ id: 'no', icon: 'cpu', c: OTHERS, a: t('Nothing for now'), b: '' }];
  }
  const OTHERS = '#8f8f8f'; // the colour of what is not Audiograft
  // only what has really stopped (a program that does not answer, a full drive): said nowhere else
  let stops = $derived((s?.blocks ?? []).filter((b) => b.level === 'bad'));
</script>

{#snippet one(r)}
        <span class="m" style="--c:{r.c}" role="img" aria-label="{t(r.name)} {r.v}" title={t(r.name)}>
          <span class="ring"><svg viewBox="0 0 48 48" aria-hidden="true"><circle cx="24" cy="24" r="21" /><circle class="on" class:ot={r.ours != null} cx="24" cy="24" r="21" pathLength="100" stroke-dasharray="{Math.max(0, Math.min(100, r.p ?? 0))} 100" class:none={!r.p} transform="rotate(-90 24 24)" />{#if r.ours != null}<circle class="on" cx="24" cy="24" r="21" pathLength="100" stroke-dasharray="{Math.max(0, Math.min(100, r.ours))} 100" class:none={r.ours < 0.5} transform="rotate(-90 24 24)" />{/if}
            {#if r.chip}<rect x="12" y="14.5" width="24" height="19" rx="3" /><path d="M17 11.5v3M24 11.5v3M31 11.5v3M17 33.5v3M24 33.5v3M31 33.5v3" /><text x="24" y="27.4">{r.chip}</text>{/if}</svg>{#if r.icon}<Icon name={r.icon} size="22px" />{/if}</span>
          <b>{r.v}</b></span>
{/snippet}

{#snippet doing(m)}
  <span class="ws">{#each lines(m) as w (w.id)}<span class="wk" style="--c:{w.c}"><Icon name={w.icon} size="15px" /><span>{w.a}{#if w.p}<b class="wp">{w.p}</b>{/if}{#if w.b}<small>{w.b}</small>{/if}</span></span>{/each}</span>
{/snippet}

{#if s}
  <section class="sb" aria-label={t('State of the server')}>
    <div class="row" class:many={helpers.length}>
      {#if helpers.length}
        <span class="who"><small>{s.label}</small><span>{#each rings.slice(0, 2) as r (r.id)}{@render one(r)}{/each}</span>{@render doing(s)}</span>
        {#each helpers as h (h.name)}<span class="who" class:off={!h.online}><small>{h.label}</small><span>{#each two(h) as r (r.id)}{@render one(r)}{/each}</span>{@render doing(h)}</span>{/each}
        <span class="who rest"><small>{'\u00a0'}</small><span>{#each rings.slice(2) as r (r.id)}{@render one(r)}{/each}</span></span>
      {:else}{#each rings as r (r.id)}{@render one(r)}{/each}{/if}
    </div>
    {#each stops as b (b.text)}<div class="bl"><b>{b.text}</b>{#if b.tip}<div class="hint">{b.tip}</div>{/if}</div>{/each}
  </section>
{/if}

<style>
  .sb { border: 1px solid #1f1f1f; border-radius: 14px; background: #000; padding: .55em .8em; margin-bottom: 1em; }
  .row { display: flex; justify-content: space-between; gap: .3em; max-width: 34em; margin: 0 auto; }
  .m { flex: 1 1 0; min-width: 0; text-align: center; color: var(--c); }
  .row.many { align-items: stretch; width: 100%; max-width: none; flex-wrap: wrap; justify-content: center; gap: .5em .5em; }
  .who { flex: 1 1 8.2em; max-width: 17em; min-width: 0; border: 1px solid #1f1f1f; border-radius: 12px; padding: .3em .2em .35em; } .who > span:not(.ws) { display: flex; justify-content: space-around; } .who.off { opacity: .6; }
  .who small { display: block; text-align: center; font-size: 11.5px; color: var(--dim); margin-bottom: .35em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 0 .4em; } .who.rest { flex: 1.6 1 13em; max-width: 20em; border-color: transparent; }
  .ws { display: grid; gap: .4em; border-top: 1px solid #1f1f1f; margin-top: .5em; padding: .5em .45em .15em; } .wk { display: flex; gap: .45em; align-items: flex-start; font-size: 12px; line-height: 1.3; min-width: 0; text-align: left; } .wk > :global(.ico) { color: var(--c); flex: none; margin-top: 1px; } .wk > span { min-width: 0; overflow-wrap: anywhere; } .wk small { text-align: left; margin: 0; padding: 0; white-space: normal; font-size: 11.5px; display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; }
  .wp { font-weight: 600; margin-left: .5em; white-space: nowrap; font-variant-numeric: tabular-nums; }
  .on.ot { stroke: #8f8f8f; }
  .ring { position: relative; display: block; width: 48px; height: 48px; margin: 0 auto 4px; } .ring svg { width: 100%; height: 100%; display: block; } .ring > :global(.ico) { position: absolute; inset: 0; margin: auto; }
  circle { fill: none; stroke: #1c1c1c; stroke-width: 4; } .on { stroke: var(--c); stroke-linecap: round; transition: stroke-dasharray .8s ease; } .none { opacity: 0; }
  rect, path { fill: none; stroke: var(--c); stroke-width: 1.6; stroke-linecap: round; } text { fill: var(--c); font-size: 9.5px; font-weight: 700; text-anchor: middle; font-family: inherit; }
  .m b { display: block; font-size: 12px; font-weight: 600; color: var(--text); font-variant-numeric: tabular-nums; white-space: nowrap; letter-spacing: -.01em; }
  .bl { border-left: 3px solid var(--c-err); padding: .1em 0 .1em .7em; margin-top: .7em; font-size: .9em; }
  @media (max-width: 360px) { .m b { font-size: 11px; } }
</style>
