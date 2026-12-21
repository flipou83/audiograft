<script>
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import Bilan from './Bilan.svelte';
  import Capsule from './Capsule.svelte';
  import Chips from './Chips.svelte';
  import Stepper from './Stepper.svelte';
  import FileCard from './FileCard.svelte';

  const ORDERS = ['worst_video', 'lowest_score', 'oldest', 'lossy_only', 'one_language', 'biggest', 'smallest', 'bitrate_high', 'bitrate_low', 'alphabetical'];
  const ORDER_NAMES = {
    worst_video: 'Worst video first', lowest_score: 'Lowest score first', oldest: 'Checked longest ago first', lossy_only: 'Lossy audio only first',
    one_language: 'Fewest languages first', biggest: 'Biggest files first', smallest: 'Smallest files first', bitrate_high: 'Highest bit rate first',
    bitrate_low: 'Lowest bit rate first', alphabetical: 'Alphabetical',
  };
  const PRIORITIES = { any: 'Movies and series mixed', movies: 'Movies first', series: 'TV shows first' };
  let act = $state(null);
  let lines = $state([]);
  let order = $state('worst_video');
  let msg = $state('');

  async function load() {
    try {
      act = await api('/api/activity');
      if (!ordered) { order = act.order || 'worst_video'; ordered = true; }
    } catch (e) { msg = String(e); }
    try {
      const [a, b] = await Promise.all([api('/api/engine/logs').catch(() => []), api('/api/logs').catch(() => [])]);
      lines = [...a, ...b].sort((x, y) => y.ts - x.ts).slice(0, 200);
    } catch { /* keep what is shown */ }
  }
  let ordered = false;
  $effect(() => {
    load();
    const id = setInterval(load, 3000);
    return () => clearInterval(id);
  });

  async function post(path, body) {
    try { await api(path, 'POST', body ?? {}); } catch (e) { msg = String(e); }
    load();
  }
  const setWorkers = (n) => post('/api/queue/settings', { concurrency: Number(n) });
  const setPrep = (n) => post('/api/queue/settings', { prepare_workers: Number(n) });
  const setOrder = (o) => post('/api/queue/settings', { order: o });
  const setPriority = (p) => post('/api/queue/settings', { priority: p });
  const when = (ts) => new Date(ts * 1000).toLocaleTimeString();
  // the engine reports progress as 0 to 100
  const pct = (p) => Math.max(0, Math.min(100, Math.round(p ?? 0)));
  const enc = encodeURIComponent;
  let feeder = $derived(act?.worker?.feeder);
  let openJob = $state({});
  let card = $state(null); // the key of the file whose card is open
  let allLog = $state(false);
  let onlyProblems = $state(false);
  const LAYOUT = { 1: '1.0', 2: '2.0', 6: '5.1', 8: '7.1' };
  const NAMES = { truehd: 'TrueHD', truehd_atmos: 'TrueHD Atmos', ddp: 'DD+', ddp_atmos: 'DD+ Atmos', ac3: 'DD', dtshd_ma: 'DTS-HD MA', dts_x: 'DTS:X', dts: 'DTS', flac: 'FLAC', aac: 'AAC', opus: 'Opus' };
  // what a downloaded version brings to the final file
  function gives(g) {
    if (g.video) return t('Video') + ' ' + [g.video.codec, g.video.res].filter(Boolean).join(' ').toUpperCase();
    if (g.audio) return t('Audio') + ' ' + (NAMES[g.audio.cls] ?? g.audio.cls) + ' ' + (LAYOUT[g.audio.ch] ?? '') + (g.audio.lang ? ' (' + g.audio.lang + ')' : '');
    return '';
  }
  function dur(sec) {
    if (sec == null) return '';
    const m = Math.round(sec / 60);
    if (m < 1) return t('under a minute');
    if (m < 60) return m + ' min';
    return Math.floor(m / 60) + ' h ' + String(m % 60).padStart(2, '0');
  }
  const gb = (n) => (n ? (n / 1e9).toFixed(1).replace('.', ',') + ' Go' : '?');
  const cur = (j) => {
    const v = j.current?.video;
    return v ? [v.codec, v.res].filter(Boolean).join(' ').toUpperCase() : '';
  };
  const running = (j) => j.job?.downloads?.items?.find((i) => i.state === 'run');
  const quiet = (l) => !l.msg.startsWith('decision') && !l.msg.startsWith('Best combination');
  let shownLog = $derived(
    lines.filter((l) => (onlyProblems ? l.level === 'warning' || l.level === 'error' : allLog || quiet(l))).slice(0, allLog ? 200 : 6),
  );
  const lane = (k) => act?.worker?.lanes?.[k] ?? {};
  let jobs = $derived(act?.jobs ?? []);
  let preps = $derived(jobs.filter((j) => j.stage === 'prepare'));
  let finals = $derived(jobs.filter((j) => j.stage === 'finalize' || j.status === 'awaiting_approval'));
  let dls = $derived(jobs.filter((j) => j.stage === 'process'));
  // one box per download worker; the files being unpacked, which no longer hold a worker, come after
  let boxes = $derived.by(() => {
    const n = act?.worker?.concurrency ?? 1;
    const out = [];
    for (let i = 1; i <= n; i++) out.push({ n: i, job: dls.find((j) => j.slot === i) ?? null });
    dls.filter((j) => !j.slot || j.slot > n).forEach((j, i) => out.push({ n: 100 + i, job: j, extra: true }));
    return out;
  });
  const KEYS = ['prepare', 'ready', 'download', 'assemble'];
  const firstMissing = (r) => { const i = KEYS.findIndex((k) => r.times?.[k] == null); return i < 0 ? 3 : i; };
  const delta = (j) => (j.plan?.target_size && j.size ? j.plan.target_size - j.size : null);
  const dsize = (r) => (r.chips?.before != null && r.chips?.after != null ? r.chips.after - r.chips.before : null);
  async function retryLang() {
    try { const r = await api('/api/retry-language', 'POST', {}); msg = r.queued + ' ' + t('files will be searched again for the missing language'); } catch (e) { msg = String(e); }
    load();
  }
</script>

{#if card}<FileCard fkey={card} onclose={() => (card = null)} onchange={load} />{/if}
<div class="page">
 <div class="main">
{#if act}
  <!-- 1. PREPARATION -->
  <section class="sect" style="--c: var(--c-prep)">
    <h2><span>{t('Preparation')}</span><em>{lane('prepare').running ?? 0} / {act.worker.workers.prepare} workers{#if act.worker.queues?.auto} · {t('chosen by the server')}{/if}</em></h2>
    {#each preps as j (j.key)}
      <div class="file" style="--c: var(--c-prep)">
        <div class="top"><b><span class="wn">Worker {j.slot}</span> · {@render ttl(j.key, j.title)}</b><span class="hint">{j.step ? t(j.step.replace(/\s*\(.*$/, '')) : ''}{#if j.since > 30} · {dur(j.since)}{/if}</span></div>
        <Capsule row={j} phase={0} big names />
        {#if j.stuck}<div class="warn">⚠ {t('No sign of life for')} {j.stuck} min</div>{/if}
      </div>
    {/each}
    {#if preps.length === 0}<p class="hint">{t('Nothing is being prepared right now.')}</p>{/if}
    <h3>{t('Queue')} · {act.worker.next_total ?? act.next.length}</h3>
    <div class="queue">{#each act.next.slice(0, 8) as n, i}<span class="q"><i>{i + 1}</i>{@render ttl(n.key, n.title)}</span>{/each}</div>
    {#if (act.worker.next_total ?? 0) > 8}<p class="hint">+ {act.worker.next_total - 8} {t('others')}</p>{/if}
  </section>

  <!-- 2. DOWNLOAD -->
  <section class="sect" style="--c: var(--c-dl)">
    <h2><span>{t('Download')}</span><em>{lane('process').running ?? 0} / {act.worker.workers.process} workers{#if act.worker.queues?.auto && act.worker.queues.downloads} · {t('now')} {act.worker.queues.downloads}{/if}</em></h2>
    {#each boxes as b (b.n)}
      {#if b.job}
        {@const j = b.job}
        {@const run = running(j)}
        {@const dl = j.job?.downloads}
        <div class="file" style="--c: var(--c-dl)">
          <div class="top"><b><span class="wn">{b.extra ? t('Unpacking') : 'Worker ' + b.n}</span> · {@render ttl(j.key, j.title)}</b>
            <span class="chips"><Chips cur={j.current} delta={delta(j)} /></span></div>
          <Capsule row={{ ...j, progress: run ? run.pct : j.progress }} phase={2} big names />
          <div class="hint">{j.step ? t(j.step.replace(/\s*\(.*$/, '')) : t('Starting…')}
            {#if dl && dl.total > 1} · {t('version')} {Math.min(dl.done + 1, dl.total)} / {dl.total}{/if}
            {#if run?.eta != null} · {t('about')} {dur(run.eta)} {t('left')}{/if}
            {#if run?.speed} · {run.speed.toFixed(1)} MB/s{/if}
            {#if j.since > 30} · {t('in this step for')} {dur(j.since)}{/if}</div>
          {#if j.stuck}<div class="warn">⚠ {t('No sign of life for')} {j.stuck} min — {t('the journal says why; Cancel starts it again from zero')}</div>{/if}
          {@render more(j, dl)}
        </div>
      {:else}
        <div class="file idle"><b class="wn">Worker {b.n}</b> <span class="hint">· {t('free')}</span></div>
      {/if}
    {/each}
    <h3>{t('Queue')} · {act.worker.ready} {t('prepared')} (≤ {act.worker.ready_ahead})</h3>
    {#each (act.ready ?? []).slice(0, 8) as n}
      <div class="qrow"><span class="t">{@render ttl(n.key, n.title)}</span><span></span><Capsule row={n} phase={1} mini /></div>
    {/each}
    {#if act.worker.ready > 8}<p class="hint">+ {act.worker.ready - 8} {t('others')}</p>{/if}
  </section>

  <!-- 3. ASSEMBLY -->
  <section class="sect" style="--c: var(--c-asm)">
    <h2><span>{t('Assembly')}</span><em>{finals.length} {t('at the same time, no waiting line')}</em></h2>
    {#each finals as j (j.key)}
      <div class="file" style="--c: var(--c-asm)">
        <div class="top"><b>{@render ttl(j.key, j.title)}</b><span class="chips"><Chips cur={j.current} delta={delta(j)} /></span></div>
        <Capsule row={j} phase={3} approve={j.status === 'awaiting_approval'} big names />
        <div class="hint">{j.step ? t(j.step.replace(/\s*\(.*$/, '')) : ''}{#if j.since > 30} · {dur(j.since)}{/if}</div>
        {#if j.stuck}<div class="warn">⚠ {t('No sign of life for')} {j.stuck} min</div>{/if}
        {@render more(j, j.job?.downloads)}
      </div>
    {/each}
    {#if finals.length === 0}<p class="hint">{t('No file is being assembled.')}</p>{/if}
    <h3>{t('Finished recently')}</h3>
    {#each act.recent ?? [] as r (r.key + r.chips?.ts)}
      <div class="qrow" class:bad={r.status === 'failed'}>
        <span class="t">{@render ttl(r.key, r.title)}</span>
        <span class="chips"><Chips cur={{ video: r.chips?.video ? { codec: r.chips.video } : null, audio: [] }} delta={dsize(r)} /></span>
        <Capsule row={r} phase={r.status === 'applied' ? 4 : firstMissing(r)} failed={r.status === 'failed'} mini />
      </div>
    {/each}
  </section>
{:else}
  <p class="hint">{msg || '...'}</p>
{/if}
 </div>

 <aside class="side">
  <Bilan />
  {#if act}
  <div class="card">
    <h2>{t('Engine')}</h2>
    <p class="status"><b>{feeder?.text ? t(feeder.text) : t('Idle')}</b>{#if feeder?.due}<span class="hint"> · {feeder.due} {t('files waiting')}</span>{/if}</p>
    <div class="row">
      {#if !act.confirmed || !act.auto_search}
        <button class="primary" onclick={() => post('/api/start-search', { order: act.order || order })}>{t('Start searching')}</button>
      {/if}
      <button onclick={() => post('/api/pause', { paused: !act.worker.paused })}>{act.worker.paused ? t('Resume') : t('Pause')}</button>
      <label class="inline"><input type="checkbox" checked={act.auto_search} onchange={(e) => post('/api/queue/settings', { auto_search: e.currentTarget.checked })} /> {t('Search automatically')}</label>
    </div>
    <div class="row">
      <label class="inline" title={t('The server adjusts the searches, the buffer of prepared files and the downloads so that something is always downloading. The numbers below become ceilings.')}>
        <input type="checkbox" checked={act.worker.queues?.auto} onchange={(e) => post('/api/queue/settings', { queues_auto: e.currentTarget.checked })} /> {t('Dynamic queues (the server adjusts)')}</label>
    </div>
    {#if act.worker.queues?.auto}
      <p class="hint">{t('Now')}: {act.worker.workers.prepare} {t('searches')} · {t('buffer')} ≤ {act.worker.ready_ahead} · {act.worker.queues.downloads || act.worker.concurrency} {t('downloads')}
        {#if act.worker.queues.why} — {act.worker.queues.why}{/if}</p>
      {#if act.worker.queues.log?.length}
        <details><summary class="hint">{t('What the server changed')}</summary>
          {#each act.worker.queues.log.slice().reverse() as l}<div class="hint">{l}</div>{/each}</details>
      {/if}
    {/if}
    <div class="row">
      <label class="inline">{t('Preparation workers')}
        <Stepper value={act.worker.workers.prepare} min={1} max={6} onchange={setPrep} /></label>
      <label class="inline">{t('Download workers')}
        <Stepper value={act.worker.concurrency} min={1} max={8} onchange={setWorkers} /></label>
    </div>
    <div class="row">
      <label class="inline">{t('Prepare first')}
        <select value={act.priority ?? 'any'} onchange={(e) => setPriority(e.currentTarget.value)}>{#each Object.entries(PRIORITIES) as [k, l]}<option value={k}>{t(l)}</option>{/each}</select></label>
      <label class="inline">{t('Order')}
        <select value={act.order} onchange={(e) => setOrder(e.currentTarget.value)}>{#each ORDERS as o}<option value={o}>{t(ORDER_NAMES[o])}</option>{/each}</select></label>
    </div>
    <div class="row"><button onclick={retryLang}>{t('Search again for missing languages')}</button></div>
    {#if msg}<p class="hint">{msg}</p>{/if}
    <p class="hint">{t('After the download')}: <b>{act.mode === 'auto' ? t('applied automatically') : t('you approve each change')}</b></p>
    {#if act.worker.preflight}
      <details>
        <summary>{t('Start-up checks')}: <b class:ok={act.worker.preflight.state === 'ok'} class:bad={act.worker.preflight.state === 'failed'}>{act.worker.preflight.state}</b></summary>
        {#each act.worker.preflight.checks ?? [] as c}<div class:ok={c.ok} class:bad={!c.ok}>{c.ok ? '✓' : '✗'} {c.name}: <span class="hint">{c.detail}</span></div>{/each}
        <button onclick={() => post('/api/preflight')}>{t('Run the checks again')}</button>
      </details>
    {/if}
  </div>
  {/if}
  <div class="card">
    <h2>{t('Journal')}</h2>
    {#if lines.length === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
    {#each shownLog as l}
      <div class="line {l.level}"><span class="hint">{when(l.ts)}</span> {l.msg.length > 140 && !allLog ? l.msg.slice(0, 140) + '…' : l.msg}</div>
    {/each}
    <div class="row">
      <button class="small" onclick={() => (allLog = !allLog)}>{allLog ? t('Summary') : t('Full journal')}</button>
      <label class="inline"><input type="checkbox" bind:checked={onlyProblems} /> {t('Only problems')}</label>
    </div>
  </div>
 </aside>
</div>

{#snippet ttl(key, title)}
  {#if key}<button class="lnk" title={t('Open the card of this file')} onclick={() => (card = key)}>{title}</button>{:else}{title}{/if}
{/snippet}

{#snippet more(j, dl)}
  <div class="row">
    <button class="small" onclick={() => (openJob[j.key] = !openJob[j.key])}>{openJob[j.key] ? t('Fewer details') : t('Details')}</button>
    {#if j.status === 'awaiting_approval'}
      <button class="primary small" onclick={() => post(`/api/items/${enc(j.key)}/approve`)}>{t('Approve')}</button>
      <button class="small" onclick={() => post(`/api/items/${enc(j.key)}/reject`)}>{t('Reject')}</button>
    {:else}
      <button class="small" onclick={() => post(`/api/items/${enc(j.key)}/cancel`)}>{t('Cancel')}</button>
    {/if}
  </div>
  {#if openJob[j.key]}
    <div class="more">
      {#if dl?.items?.length}
        <div class="lab">{t('Fetching')}</div>
        {#each dl.items as d}
          <div class="fetch"><span class="mark">{d.state === 'done' ? '✓' : d.state === 'run' ? '⟳' : '…'}</span>
            {#each d.gives as g}<span class="gv">{gives(g)}</span>{/each} <span class="hint">{d.gb} Go</span></div>
        {/each}
      {/if}
      {#if j.plan}
        <div class="lab">{t('Effect on the final file')}</div>
        <div class="hint">{#if cur(j)}{t('Video now')}: {cur(j)} · {/if}{t('Size')}: {gb(j.size)} → {gb(j.plan.target_size)}
          {#if j.plan.arr_score != null && j.plan.arr_score_cur != null} · {t('Radarr/Sonarr score')}: {j.plan.arr_score_cur} → {j.plan.arr_score}{/if}</div>
        {#each j.plan.explain ?? [] as line}<div class="hint">• {line}</div>{/each}
      {/if}
      {#each j.job?.stages ?? [] as st}
        <div class="hint">{st.state === 'done' ? '✓' : st.state === 'run' ? '⟳' : '·'} {t(st.name)}{st.detail ? ': ' + st.detail : ''}</div>
      {/each}
      {#if j.note}<div class="hint">{j.note}</div>{/if}
    </div>
  {/if}
{/snippet}

<style>
  .page { display: grid; grid-template-columns: minmax(0, 2.3fr) minmax(330px, 1fr); gap: 1em; align-items: start; }
  @media (max-width: 1000px) { .page { grid-template-columns: 1fr; } }
  .sect { border: 1px solid var(--c); border-radius: 14px; padding: .8em 1em; margin-bottom: 1em; }
  .sect h2 { display: flex; justify-content: space-between; align-items: baseline; margin: 0 0 .6em; color: var(--c); }
  .sect h2 em { font-style: normal; font-size: .6em; font-weight: 500; opacity: .85; }
  .sect h3 { margin: 1em 0 .4em; font-size: .78em; color: var(--dim); font-weight: 500; text-transform: uppercase; letter-spacing: .05em; }
  .file { border: 1px solid color-mix(in srgb, var(--c) 55%, #000); border-radius: 12px; padding: .6em .8em; margin-bottom: .6em; }
  .file.idle { opacity: .5; border-color: #1f1f1f; padding: .4em .8em; }
  .file .top { display: flex; justify-content: space-between; gap: .6em; align-items: center; margin-bottom: .5em; flex-wrap: wrap; }
  .chips { display: flex; gap: 5px; flex-wrap: wrap; }
  .wn { color: var(--c); }
  .queue { display: grid; grid-template-columns: repeat(auto-fill, minmax(15em, 1fr)); gap: 4px 12px; }
  .q { color: var(--dim); font-size: .9em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; } .q i { font-style: normal; color: var(--c); margin-right: .5em; }
  .qrow { display: grid; grid-template-columns: minmax(8em, 1fr) auto minmax(14em, 1.6fr); gap: .8em; align-items: center; padding: .25em 0; border-bottom: 1px solid #111; }
  .qrow .t { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .qrow.bad .t { color: var(--c-err); }
  .lnk { background: none; border: 0; padding: 0; color: inherit; font: inherit; text-align: left; cursor: pointer; text-decoration: underline dotted; text-underline-offset: 3px; }
  .lnk:hover { color: var(--c); }
  .warn { color: var(--bad); font-size: .9em; margin: .3em 0; }
  .status { font-size: 1.05em; margin: .2em 0 .6em; }
  .inline { display: inline-flex; align-items: center; gap: .5em; }
  select { width: auto; }
  .lab { font-size: .75em; color: var(--dim); margin: .8em 0 .25em; text-transform: uppercase; letter-spacing: .04em; }
  .more { margin-top: .4em; }
  .gv { background: #0b0b0b; border-radius: 99px; padding: 0 .6em; margin-right: .3em; font-size: .85em; }
  .line { font-size: .85em; padding: .15em 0; } .line.error { color: var(--bad); } .line.warning { color: var(--warn); }
</style>
