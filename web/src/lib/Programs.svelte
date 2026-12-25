<script>
  // One page for each program Audiograft works with: what was read from it, and the choices that are Audiograft's own.
  import { api, localize } from './api.js';
  import { t, colon, dec, unit, locale } from './i18n.svelte.js';
  import { fromMBs, langName } from './names.js';

  const P = [['radarr', 'Radarr', '#fcd34d'], ['sonarr', 'Sonarr', '#7dd3fc'], ['prowlarr', 'Prowlarr', '#f0997b'], ['sabnzbd', 'SABnzbd', '#86efac'], ['qbittorrent', 'qBittorrent', '#a5b4fc'], ['bazarr', 'Bazarr', '#5eead4'], ['tdarr', 'Tdarr', '#f9a8d4']];
  let svc = $state((() => { try { return localStorage.getItem('ag-program') ?? 'radarr'; } catch { return 'radarr'; } })());
  let d = $state(null);
  let err = $state('');
  let msg = $state('');
  let open = $state(null);
  let q = $state('');
  let items = $state([]);
  let ticket = 0;
  const tab = $derived(P.find((p) => p[0] === svc) ?? P[0]);
  const n = (v) => (v ?? 0).toLocaleString(locale());
  const gb = (x) => (x >= 1024 ? dec(x / 1024, 1) + ' ' + unit('TB') : Math.round(x) + ' ' + unit('GB'));

  async function load() {
    const mine = ++ticket;
    err = '';
    try { const r = await api('/api/programs/' + svc, 'GET', undefined, 60000); if (mine === ticket) d = r; } catch (e) { if (mine === ticket) err = e.message; }
  }
  $effect(() => { void svc; d = null; msg = ''; open = null; load(); });
  function pick(k) { svc = k; try { localStorage.setItem('ag-program', k); } catch { /* ok */ } }

  $effect(() => {
    if (svc !== 'radarr' && svc !== 'sonarr') return;
    const p = new URLSearchParams({ app: svc, filter: 'all', q, offset: '0', limit: '20' });
    const id = setTimeout(async () => { try { items = (await api('/api/items?' + p)).items; } catch { /* keep */ } }, 250);
    return () => clearTimeout(id);
  });

  async function follow(p) {
    if (!confirm(t('Your video and audio wishes will be replaced by those of the profile. Go on?'))) return;
    msg = '…';
    try {
      const r = await api(`/api/import/${svc}?profile=${p.id}`, 'POST', {}, 60000);
      msg = r.ok ? '✓ ' + t('Your wishes now follow this profile') + colon + p.name : '✗ ' + r.message;
      dispatchEvent(new Event('ag-settings'));
    } catch (e) { msg = '✗ ' + e.message; }
  }
  async function toggle(x) {
    if (x.on && d.indexers.filter((i) => i.on).length < 2) { msg = t('At least one indexer must stay on'); return; }
    x.on = !x.on;
    msg = '';
    try { await api('/api/programs/indexer', 'POST', { key: x.key, on: x.on }); } catch (e) { x.on = !x.on; msg = '✗ ' + e.message; }
  }
  const WHAT = ['in its list, no longer on the disk', 'on the disk, but it does not see them', 'of another size than it believes', 'folder not recognised|folders not recognised', 'folder of a film that has a file elsewhere|folders of a film that has a file elsewhere'];
  async function compare() {
    try { await api('/api/compare', 'POST', {}); msg = '✓ ' + t('The comparison has started: it takes a few minutes.'); } catch (e) { msg = '✗ ' + e.message; }
  }
  let adding = $state('');
  async function add(o) {
    adding = o.name; msg = '';
    try { await api('/api/programs/indexer/add', 'POST', { key: o.name }, 200000); msg = '✓ ' + o.name; await load(); } catch (e) { msg = '✗ ' + e.message; }
    adding = '';
  }
  const until = (s) => new Date(s * 1000).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' });
</script>

<div class="p" style="--c:{tab[2]}">
  <div class="tabs" role="group" aria-label={t('Programs')}>
    {#each P as [k, name, c]}<button class:on={svc === k} aria-pressed={svc === k} style="--c:{c}" onclick={() => pick(k)}>{name}</button>{/each}
  </div>
  {#if err}<p class="bad">{err}</p>
  {:else if !d}<p class="hint">…</p>
  {:else}
    {#if d.error}<p class="bad">{d.error}</p>{/if}
    {#if !d.on && !(d.indexers?.length)}
      <p class="hint">{t('not connected')}</p>
      <button onclick={() => dispatchEvent(new Event('ag-assistant'))}>{t('Open the assistant')}</button>
    {:else}
      {#if d.url && d.on}<p class="hint"><a href={d.url} target="_blank" rel="noreferrer">{d.url}</a>{d.version && !d.error ? ' · ' + d.version : ''}</p>{/if}
      {#if msg}<p class:ok={msg.startsWith('✓')} class:bad={msg.startsWith('✗')} aria-live="polite">{msg}</p>{/if}

      {#if d.profiles}
        <div class="m">
          <div><b>{n(d.files)}</b>{t(svc === 'radarr' ? 'movie|movies' : 'episode|episodes', d.files)}</div>
          <div><b>{n(d.best)}</b>{t('already at best', d.best)}</div>
          <div><b>{n(d.profiles.length)}</b>{t('quality profile|quality profiles', d.profiles.length)}</div>
          <div><b>{n(d.formats)}</b>{t('custom format|custom formats', d.formats)}</div>
        </div>
        {#if d.compare}
          <h3>{t('The disk compared with')} {tab[1]}</h3>
          {#if d.compare.d}
            {#each d.compare.d.away ?? [] as x}<p class="bad">{t('This folder cannot be read:')} {x}</p>{/each}
            <div class="m">
              <div><b>{n(d.compare.d.files)}</b>{t('file compared|files compared', d.compare.d.files)}</div>
              <div><b>{n(d.compare.d.n[0])}</b>{t('in its list, no longer on the disk', d.compare.d.n[0])}</div>
              <div><b>{n(d.compare.d.n[1])}</b>{t('on the disk, but it does not see them', d.compare.d.n[1])}</div>
              <div><b>{n(d.compare.d.n[2])}</b>{t('of another size than it believes', d.compare.d.n[2])}</div>
              <div><b>{n(d.compare.d.n[3])}</b>{t('folder not recognised|folders not recognised', d.compare.d.n[3])}</div>
              <div><b>{n(d.compare.d.n[4])}</b>{t('folder of a film that has a file elsewhere|folders of a film that has a file elsewhere', d.compare.d.n[4])}</div>
              <div><b>{n(d.compare.fixed)}</b>{t('difference put right|differences put right', d.compare.fixed)}</div>
              <div><b>{n(d.compare.added)}</b>{t('folder added|folders added', d.compare.added)}</div>
            </div>
            {#each ['lost', 'unseen', 'changed', 'unknown', 'double'] as k, i}
              {#if d.compare.d[k]?.length}
                <details><summary>{t(WHAT[i])} ({n(d.compare.d.n[i])})</summary>{#each d.compare.d[k] as x}<div class="r"><span class="path">{x}</span></div>{/each}</details>
              {/if}
            {/each}
            {#each d.compare.lines as l}<div class="r"><span>{l.text}</span><span class="nb">{new Date(l.ts * 1000).toLocaleDateString(locale(), { day: 'numeric', month: 'short' })}</span></div>{/each}
          {:else}<p class="hint">{t('Not compared yet.')}</p>{/if}
          <button onclick={compare}>{t('Compare now')}</button>
        {/if}
        {#if d.queue?.last}
          <h3>{t('Waiting line')}</h3>
          <div class="m">
            <div><b>{n(d.queue.waiting)}</b>{t('in the line now', d.queue.waiting)}</div>
            <div><b>{n(d.queue.imported)}</b>{t('imported by Audiograft', d.queue.imported)}</div>
            <div><b>{n(d.queue.refused)}</b>{t('refused, another one searched', d.queue.refused)}</div>
            <div><b>{n(d.queue.stalled)}</b>{t('stopped torrent removed|stopped torrents removed', d.queue.stalled)}</div>
          </div>
          {#if d.queue.limits?.length}
            <h3>{t('Limits learned from your torrents')}</h3>
            {#each d.queue.limits as l}<div class="r"><span>{t(l.name)}<small>{l.seen ? n(l.seen) + ' ' + t('case seen|cases seen', l.seen) : t('nothing seen yet: first value')}</small></span><span class="nb">{dec(l.value, l.value % 1 ? 1 : 0)}{l.unit ? ' ' + l.unit : ''}</span></div>{/each}
          {/if}
          {#each d.queue.left ?? [] as l}<p class="bad">{l.text}</p>{/each}
          {#each d.queue.lines as l}<div class="r"><span>{l.text}</span><span class="nb">{new Date(l.ts * 1000).toLocaleDateString(locale(), { day: 'numeric', month: 'short' })}</span></div>{/each}
        {/if}
        {#if d.seek?.last}
          <h3>{t('Missing')}</h3>
          <div class="m">
            <div><b>{n(d.seek.missing)}</b>{t('missing and out already', d.seek.missing)}</div>
            <div><b>{n(d.seek.resting)}</b>{t('resting before the next search', d.seek.resting)}</div>
            <div><b>{n(d.seek.asked)}</b>{t('search made|searches made', d.seek.asked)}</div>
            <div><b>{n(d.seek.found)}</b>{t('that brought something', d.seek.found)}</div>
          </div>
        {/if}
        {#if d.orphans?.last && (d.orphans.n || d.orphans.aside)}
          <h3>{t('Orphans of the download folders')}</h3>
          <div class="m">
            <div><b>{n(d.orphans.n)}</b>{t('belongs to no download|belong to no download', d.orphans.n)}</div>
            <div><b>{gb(d.orphans.gb)}</b>{t('of room wasted')}</div>
            <div><b>{n(d.orphans.aside)}</b>{t('put aside', d.orphans.aside)}</div>
          </div>
          {#each d.orphans.list ?? [] as x}<div class="r"><span class="path">{x.path}</span><span class="nb">{gb(x.gb)}</span></div>{/each}
        {/if}
        {#if d.tidy?.last}
          <h3>{t('Tidying of the library')}</h3>
          <div class="m">
            <div><b>{n(d.tidy.doubles)}</b>{t('duplicate deleted|duplicates deleted', d.tidy.doubles)}</div>
            <div><b>{gb(d.tidy.gb)}</b>{t('freed')}</div>
            <div><b>{n(d.tidy.relinked)}</b>{t('film linked to its new number|films linked to their new number', d.tidy.relinked)}</div>
            <div><b>{n(d.tidy.gone)}</b>{t('film gone from TheMovieDB, deleted|films gone from TheMovieDB, deleted', d.tidy.gone)}</div>
          </div>
          {#each d.tidy.lines as l}<div class="r"><span>{l.text}</span><span class="nb">{new Date(l.ts * 1000).toLocaleDateString(locale(), { day: 'numeric', month: 'short' })}</span></div>{/each}
        {/if}
        <div class="cols">
          <div>
            <h3>{t('Quality profiles')}</h3>
            {#each d.profiles as p (p.id)}
              <div class="r"><button class="nm" aria-expanded={open === p.id} onclick={() => (open = open === p.id ? null : p.id)}>{open === p.id ? '▾' : '▸'} {p.name}</button>
                <span>{n(p.files)} {t('file|files', p.files)}</span></div>
              {#if open === p.id}
                <div class="in">
                  <button onclick={() => follow(p)}>{t('Take my wishes from this profile')}</button>
                  <div class="r"><span>{t('Minimum score')}</span><span>{p.min}</span></div>
                  {#each p.formats as f}<div class="r"><span>{f.name}</span><span class:ok={f.value > 0} class:bad={f.value < 0}>{f.value > 0 ? '+' : ''}{f.value}</span></div>{/each}
                </div>
              {/if}
            {:else}<p class="hint">{t('Nothing here yet.')}</p>{/each}
          </div>
          <div>
            <h3>{svc === 'radarr' ? t('Movies') : t('Series')}</h3>
            <input placeholder={t('Search')} bind:value={q} />
            {#each items as it (it.key)}<div class="r"><span>{it.title}</span><span>{it.arr_score ?? '–'}</span></div>{/each}
          </div>
        </div>
      {:else if d.subs}
        {#if d.subs.problem}<p class="bad">{d.subs.problem}</p>{/if}
        {#if !d.subs.last}<p class="hint">{t('The first look comes within half an hour.')}</p>{:else}
          <div class="m">
            {#each Object.keys({ ...d.subs.movies, ...d.subs.shows }).sort() as k}
              <div><b>{n(d.subs.movies?.[k])}</b>{t('movie without subtitles|movies without subtitles', d.subs.movies?.[k] ?? 0)} · {langName(k)}</div>
              <div><b>{n(d.subs.shows?.[k])}</b>{t('episode without subtitles|episodes without subtitles', d.subs.shows?.[k] ?? 0)} · {langName(k)}</div>
            {:else}<div><b>0</b>{t('without subtitles')}</div>{/each}
          </div>
          <h3>{t('Subtitle sites')}</h3>
          {#each d.subs.sites ?? [] as x (x.key)}<div class="r"><span>{x.key}{#if x.mine}<small>{t('added by Audiograft, free')}</small>{/if}</span><span class:ok={x.status === 'Good'} class:bad={x.status !== 'Good'}>{x.status === 'Good' ? '✓' : localize({ message: x.status }).message}</span></div>{/each}
          {#if d.subs.offers?.length}<p class="hint">{t('These sites need a free account, to be typed in Bazarr:')} {d.subs.offers.join(', ')}</p>{/if}
          {#each d.subs.lines as l}<div class="r"><span>{l.text}</span><span class="nb">{new Date(l.ts * 1000).toLocaleDateString(locale(), { day: 'numeric', month: 'short' })}</span></div>{/each}
        {/if}
      {:else if d.indexers}
        <div class="m">
          <div><b>{n(d.indexers.filter((i) => i.on).length)}</b>{t('indexer asked|indexers asked', d.indexers.filter((i) => i.on).length)}</div>
          <div><b>{n(d.indexers.filter((i) => i.until).length)}</b>{t('put aside by Prowlarr', d.indexers.filter((i) => i.until).length)}</div>
          {#if d.used}<div><b>{d.best_pct} %</b>{t('of the versions used come from')} {d.best.join(' + ')}</div>{/if}
          {#if d.news?.rounds}<div><b>{n(d.news.read)}</b>{t('announcement read (RSS)|announcements read (RSS)', d.news.read)}</div><div><b>{n(d.news.good)}</b>{t('improvement found in them|improvements found in them', d.news.good)}</div>{/if}
        </div>
        {#if d.care?.last}
          <h3>{t('Care of the indexers')}</h3>
          <div class="m">
            <div><b>{n(d.care.repaired)}</b>{t('repaired', d.care.repaired)}</div>
            <div><b>{n(d.care.failing.length)}</b>{t('failing now', d.care.failing.length)}</div>
            <div><b>{n(d.care.deleted)}</b>{t('dead one deleted|dead ones deleted', d.care.deleted)}</div>
          </div>
          {#each d.care.failing as x (x.key)}<div class="r"><span>{x.key}<small>{x.why}</small></span><span class="nb">{n(x.days)} {t('day|days', x.days)}</span></div>{/each}
          {#each d.care.lines as l}<div class="r"><span>{l.text}</span><span class="nb">{new Date(l.ts * 1000).toLocaleDateString(locale(), { day: 'numeric', month: 'short' })}</span></div>{/each}
          {#if d.care.offers?.length}
            <h3>{t('Public indexers that answer and that you do not have')}</h3>
            {#each d.care.offers as o (o.name)}<div class="r"><span>{o.name}<small>{o.language}{o.solver ? ' · FlareSolverr / Byparr' : ''}</small></span><button disabled={adding === o.name} onclick={() => add(o)}>{t('Add')}</button></div>{/each}
          {/if}
        {/if}
        <h3>{t('Indexers, the most useful first')}</h3>
        <p class="hint">{t('Off: Audiograft no longer asks it. Nothing changes in Prowlarr.')}</p>
        {#each d.indexers as x (x.key)}
          <label class="r ix" class:off={!x.on}>
            <input type="checkbox" checked={x.on} onclick={(e) => { e.preventDefault(); toggle(x); }} />
            <span class="nm">{x.key}<small>{x.protocol}{x.own ? ' · ' + t('without Prowlarr') : ''}{x.until ? ' · ' + t('resting until') + ' ' + until(x.until) : ''}</small></span>
            <span>{#if x.asked}{n(x.had)} {t('version used|versions used', x.had)} · {dec(x.secs, 1)} s{#if x.fails} · <i class="bad">{n(x.fails)} {t('failure|failures', x.fails)}</i>{/if}{:else}{t('not asked yet')}{/if}</span>
          </label>
        {/each}
      {:else}
        <div class="m">
          {#if d.speed != null}<div><b>{fromMBs(d.speed)}</b>{t('at this moment')}</div>{/if}
          {#if d.now}<div><b>{n(d.now.length)}</b>{t('in progress', d.now.length)}</div>{/if}
          {#if d.finished != null}<div><b>{n(d.finished)}</b>{t('finished', d.finished)}</div>{/if}
          {#if d.free_gb != null}<div><b>{gb(d.free_gb)}</b>{t('free')}</div>{/if}
          {#if d.network === false}<div><b class="bad">✗</b>{t('no connection to the other peers')}</div>{/if}
        </div>
        <div class="cols">
          {#if d.lines}<div><h3>{t('Read from the program')}</h3>{#each d.lines as l}<div class="r"><span>{l.name}</span><span class="path">{l.value}</span></div>{/each}</div>{/if}
          {#if d.now}<div><h3>{t('In progress')}</h3>{#each d.now.slice(0, 20) as x}<div class="r"><span class="path">{x}</span></div>{:else}<p class="hint">{t('Nothing at the moment.')}</p>{/each}</div>{/if}
        </div>
      {/if}
    {/if}
  {/if}
</div>

<style>
  .tabs { display: flex; flex-wrap: wrap; gap: .4em; margin-bottom: .8em; }
  .tabs button { border-radius: 99px; background: #000; color: var(--dim); min-height: 38px; }
  @media (pointer: coarse) { .tabs button { min-height: 44px; } }
  .tabs .on { background: var(--c); border-color: var(--c); color: #000; }
  .m { display: grid; grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); gap: .6em; margin: .8em 0 1em; }
  .m div { border: 1px solid #2b3338; border-radius: 10px; padding: .55em .8em; font-size: .85em; color: var(--dim); }
  .m b { display: block; font-size: 1.6em; font-weight: 500; color: var(--c); }
  .cols { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 380px), 1fr)); gap: 0 1.6em; align-items: start; }
  h3 { font-size: .9em; color: var(--dim); font-weight: 500; margin: .8em 0 .3em; }
  .r { display: flex; justify-content: space-between; align-items: center; gap: .8em; border-top: 1px solid #1b2023; padding: .5em .1em; min-width: 0; }
  .r > span:first-child { min-width: 0; overflow-wrap: anywhere; }
  .r > span:last-child { text-align: right; font-variant-numeric: tabular-nums; }
  button.nm { background: transparent; border: 0; padding: .2em 0; text-align: left; color: var(--c); }
  .in { border-left: 2px solid var(--c); padding: .3em 0 .3em .9em; margin-bottom: .6em; }
  .ix { cursor: pointer; min-height: 46px; }
  .ix input { width: 1.2em; height: 1.2em; accent-color: var(--c); flex: none; }
  .ix .nm { flex: 1; min-width: 0; overflow-wrap: anywhere; } .ix.off .nm { color: var(--dim); text-decoration: line-through; }
  .ix > span:last-child { font-size: .88em; color: var(--dim); }
  small { display: block; color: var(--dim); font-size: .8em; text-decoration: none; }
  i { font-style: normal; }
  .path { overflow-wrap: anywhere; }
  details { border-top: 1px solid #1b2023; padding: .5em .1em; } summary { cursor: pointer; min-height: 28px; }
  .nb { white-space: nowrap; flex: none; }
</style>
