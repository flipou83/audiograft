<script>
  // The state of the machine, always at the top: processor, network, free space, graphics chip; and what the work is
  // waiting for. Touch it for the details.
  import { api, every } from './api.js';
  import { t, dec, unit } from './i18n.svelte.js';
  import { mbps, size } from './names.js';
  import Icon from './Icon.svelte';

  let s = $state(null);
  let open = $state(false);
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
    { id: 'cpu', name: 'Processor', chip: 'CPU', c: '#ff5ca8', p: s.cpu, v: pct(s.cpu) },
    { id: 'gpu', name: 'Graphics chip', chip: 'GPU', c: s.gpu_on ? '#b06cf0' : '#777', p: s.gpu_on ? s.gpu : 0, v: s.gpu_on ? pct(s.gpu) : '–' },
    { id: 'net', name: 'SABnzbd receives', icon: 'world-download', c: '#4fd1c5', p: ((s.down ?? 0) / Math.max(s.down_max || 0, s.down ?? 0, 1)) * 100, // full = the fastest ever seen here
      v: s.down == null ? '–' : mbps(s.down < 10 ? Math.round(s.down * 10) / 10 : Math.round(s.down)) },
    { id: 'down', name: room?.same ? 'Free space' : 'Free space of the downloads', icon: 'folder-down', c: disk?.low ? 'var(--c-err)' : '#6bd06b', p: share(disk), v: disk ? size(disk.free_gb * GIB) : '–' },
    ...(room && !room.same ? [{ id: 'films', name: 'Free space of the library', icon: 'movie', c: share(room) > 95 ? 'var(--c-err)' : '#ffc93c', p: share(room), v: big(room) }] : []),
  ]);
  // the other computers that help: their processor and their graphics chip, each under its name
  let helpers = $derived(s?.helpers ?? []);
  const two = (h) => [
    { id: 'cpu', name: 'Processor', chip: 'CPU', c: h.online ? '#ff5ca8' : '#777', p: h.online ? h.cpu : 0, v: h.online ? pct(h.cpu) : '–' },
    { id: 'gpu', name: 'Graphics chip', chip: 'GPU', c: h.online && h.gpu_on ? '#b06cf0' : '#777', p: h.online && h.gpu_on ? h.gpu : 0, v: h.online && h.gpu_on ? pct(h.gpu) : '–' },
  ];
  let blocks = $derived(s?.blocks ?? []);
  let steps = $derived(s?.steps ?? []);
</script>

{#snippet one(r)}
        <span class="m" style="--c:{r.c}" role="img" aria-label="{t(r.name)} {r.v}" title={t(r.name)}>
          <span class="ring"><svg viewBox="0 0 48 48" aria-hidden="true"><circle cx="24" cy="24" r="21" /><circle class="on" cx="24" cy="24" r="21" pathLength="100" stroke-dasharray="{Math.max(0, Math.min(100, r.p ?? 0))} 100" class:none={!r.p} transform="rotate(-90 24 24)" />
            {#if r.chip}<rect x="12" y="14.5" width="24" height="19" rx="3" /><path d="M17 11.5v3M24 11.5v3M31 11.5v3M17 33.5v3M24 33.5v3M31 33.5v3" /><text x="24" y="27.4">{r.chip}</text>{/if}</svg>{#if r.icon}<Icon name={r.icon} size="22px" />{/if}</span>
          <b>{r.v}</b></span>
{/snippet}

{#if s}
  <section class="sb" aria-label={t('State of the server')}>
    <button class="row" class:many={helpers.length} aria-expanded={open} onclick={() => (open = !open)}>
      {#if helpers.length}
        <span class="who"><small>{s.label}</small><span>{#each rings.slice(0, 2) as r (r.id)}{@render one(r)}{/each}</span></span>
        {#each helpers as h (h.name)}<span class="who" class:off={!h.online}><small>{h.label}</small><span>{#each two(h) as r (r.id)}{@render one(r)}{/each}</span></span>{/each}
        <span class="who rest"><small>{'\u00a0'}</small><span>{#each rings.slice(2) as r (r.id)}{@render one(r)}{/each}</span></span>
      {:else}{#each rings as r (r.id)}{@render one(r)}{/each}{/if}
    </button>
    <button class="why" onclick={() => (open = !open)}>
      {#if blocks.length}<span class="tag {blocks[0].level}">{blocks[0].level === 'bad' ? t('Blocked') : t('Slowed down')}</span> <span>{open ? '' : blocks[0].text}{!open && blocks.length > 1 ? ' · ' + t('and {n} other cause|and {n} other causes', blocks.length - 1).replace('{n}', blocks.length - 1) : ''}</span>
      {:else}<span class="tag ok">{t('Nothing is blocking')}</span>{/if}
      <span class="ch" class:up={open}>▾</span>
    </button>
    {#if open}
      <div class="more">
        {#each blocks as b}<div class="bl {b.level}"><b>{b.text}</b>{#if b.tip}<div class="hint">{b.tip}</div>{/if}</div>{/each}
        {#if steps.length}
          <div class="lab">{t('Files being assembled')}</div>
          <div class="st">{#each steps as x}<span class:w={x.wait}><b>{x.n}</b> {t(x.name)}</span>{/each}</div>
        {/if}
        <div class="lab">{t('Details')}</div>
        <div class="kv"><span data-why="cpu" role="button" tabindex="0">{t('Processor')}</span><b>{pct(s.cpu)} · {s.cores} {t('core|cores', s.cores)}</b></div>
        <div class="kv"><span>{t('Time lost waiting for the disks')}</span><b>{pct(s.iowait)}</b></div>
        <div class="kv"><span>{t('Memory')}</span><b>{dec(s.mem_used, 1)} / {dec(s.mem_total, 0)} {unit('GB')}</b></div>
        <div class="kv"><span>{t('SABnzbd receives')}</span><b>{s.down == null ? '–' : mbps(s.down)}</b></div>
        {#if room && !room.same}<div class="kv"><span>{t('Free space of the library')}</span><b>{size(room.free_gb * GIB)}</b></div>
        <div class="kv"><span>{t('Taken by the films and series')}</span><b>{size(room.used_gb * GIB)}</b></div>{/if}
        {#if disk}<div class="kv"><span data-why="disk" role="button" tabindex="0">{t('Download drive')}</span><b>{t('{a} GB free of {b}, limit {c}').replace('{a}', Math.round(disk.free_gb)).replace('{b}', Math.round(disk.total_gb)).replace('{c}', Math.round(disk.keep_gb))}</b></div>{/if}
        <div class="kv"><span data-why="check" role="button" tabindex="0">{t('Video check')}</span><b>{s.check.busy ? s.check.title + ' · ' + Math.round(s.check.pct) + ' %' + (s.check.fps ? ` · ${Math.round(s.check.fps)} ${t('frames/s')} (${dec(s.check.speed, 1)}×)` : '') + (s.check.gpu ? ' · ' + t('Graphics chip') : ' · ' + t('Processor')) : t('Idle')}{s.check.waiting ? ` · ${s.check.waiting} ${t('in the queue')}` : ''}</b></div>
      </div>
    {/if}
  </section>
{/if}

<style>
  .sb { border: 1px solid #1f1f1f; border-radius: 14px; background: #000; padding: .55em .8em; margin-bottom: 1em; }
  button { all: unset; box-sizing: border-box; cursor: pointer; width: 100%; }
  button:focus-visible { outline: 2px solid var(--gold); outline-offset: 2px; border-radius: 8px; }
  .row { display: flex; justify-content: space-between; gap: .3em; max-width: 34em; margin: 0 auto; }
  .m { flex: 1 1 0; min-width: 0; text-align: center; color: var(--c); }
  .row.many { max-width: none; flex-wrap: wrap; justify-content: center; gap: .5em .5em; }
  .who { flex: 1 1 8.2em; max-width: 13em; min-width: 0; border: 1px solid #1f1f1f; border-radius: 12px; padding: .3em .2em .35em; } .who > span { display: flex; justify-content: space-around; } .who.off { opacity: .6; }
  .who small { display: block; text-align: center; font-size: 11.5px; color: var(--dim); margin-bottom: .35em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 0 .4em; } .who.rest { flex: 1.6 1 13em; max-width: 20em; border-color: transparent; }
  .ring { position: relative; display: block; width: 48px; height: 48px; margin: 0 auto 4px; } .ring svg { width: 100%; height: 100%; display: block; } .ring > :global(.ico) { position: absolute; inset: 0; margin: auto; }
  circle { fill: none; stroke: #1c1c1c; stroke-width: 4; } .on { stroke: var(--c); stroke-linecap: round; transition: stroke-dasharray .8s ease; } .none { opacity: 0; }
  rect, path { fill: none; stroke: var(--c); stroke-width: 1.6; stroke-linecap: round; } text { fill: var(--c); font-size: 9.5px; font-weight: 700; text-anchor: middle; font-family: inherit; }
  .m b { display: block; font-size: 12px; font-weight: 600; color: var(--text); font-variant-numeric: tabular-nums; white-space: nowrap; letter-spacing: -.01em; }
  .why { display: flex; align-items: center; gap: .6em; margin-top: .6em; font-size: .88em; min-width: 0; }
  .why > span:nth-child(2):not(.ch) { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .tag { color: #000; font-weight: 600; font-size: .85em; padding: .1em .75em; border-radius: 99px; background: var(--c-done); white-space: nowrap; }
  .tag.wait { background: var(--c-ready); } .tag.bad { background: var(--c-err); }
  .ch { margin-left: auto; color: var(--dim); transition: transform .15s; } .ch.up { transform: rotate(180deg); }
  .more { border-top: 1px solid #1a1a1a; margin-top: .6em; padding-top: .6em; }
  .bl { border-left: 3px solid var(--c-ready); padding: .1em 0 .1em .7em; margin-bottom: .6em; font-size: .9em; } .bl.bad { border-color: var(--c-err); }
  .lab { font-size: .75em; color: var(--dim); text-transform: uppercase; letter-spacing: .04em; margin: .6em 0 .3em; }
  .st { display: flex; flex-wrap: wrap; gap: .4em; }
  .st span { border: 1px solid var(--c-asm); border-radius: 99px; padding: .1em .8em; font-size: .85em; } .st .w { border-color: var(--c-ready); }
  .kv { display: flex; justify-content: space-between; gap: 1em; font-size: .88em; padding: .2em 0; } .kv span { color: var(--dim); } .kv b { font-weight: 500; text-align: right; overflow-wrap: anywhere; }
  @media (max-width: 360px) { .m b { font-size: 11px; } }
  @media (max-width: 600px) { .why > span:nth-child(2):not(.ch) { white-space: normal; } }
</style>
