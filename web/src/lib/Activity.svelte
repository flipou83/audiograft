<script>
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import Bilan from './Bilan.svelte';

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
  // one fixed box per download worker, then the assemblies (one per file, no waiting line), then files to approve
  let boxes = $derived.by(() => {
    const jobs = act?.jobs ?? [];
    const n = act?.worker?.concurrency ?? 1;
    const out = [];
    for (let i = 1; i <= n; i++) out.push({ n: i, label: 'Worker ' + i, job: jobs.find((j) => j.stage === 'process' && j.slot === i) ?? null, head: i === 1 ? t('Downloads') : '' });
    jobs.filter((j) => j.stage === 'process' && (!j.slot || j.slot > n)).forEach((j, i) => out.push({ n: 100 + i, label: t('Download'), job: j }));
    jobs.filter((j) => j.stage === 'finalize').forEach((j, i) => out.push({ n: 200 + i, label: t('Assembly'), job: j, head: i === 0 ? t('Assembly (no waiting line)') : '' }));
    jobs.filter((j) => !j.stage && j.status !== 'queued').forEach((j, i) => out.push({ n: 300 + i, label: '', job: j, head: i === 0 ? t('To approve') : '' }));
    return out;
  });
  let preps = $derived((act?.jobs ?? []).filter((j) => j.stage === 'prepare'));
  const lane = (k) => act?.worker?.lanes?.[k] ?? {};
  let nRun = $derived((act?.jobs ?? []).filter((j) => j.status === 'running').length);
  let nWait = $derived(act?.waiting ?? 0);
</script>

<Bilan />

{#if act}
  <div class="card">
    <h2>{t('Engine')}</h2>
    <p class="status"><b>{feeder?.text ? t(feeder.text) : t('Idle')}</b>
      {#if feeder?.due}<span class="hint"> · {feeder.due} {t('files waiting')}</span>{/if}</p>
    <div class="lanes">
      <div class="lane"><b>{t('Preparation')}</b><span>{lane('prepare').running ?? 0} / {act.worker.workers.prepare}</span><small>{t('search and plan, done ahead')}</small></div>
      <div class="lane"><b>{t('Ready')}</b><span>{act.worker.ready} / {act.worker.ready_ahead}</span><small>{t('prepared, waiting to download')}</small></div>
      <div class="lane"><b>{t('Downloads')}</b><span>{lane('process').running ?? 0} / {act.worker.workers.process}</span><small>{t('only from prepared files')}</small></div>
      <div class="lane"><b>{t('Assembly')}</b><span>{lane('finalize').running ?? 0}</span><small>{t('one worker per file, no waiting line')}</small></div>
    </div>
    <div class="row">
      {#if !act.confirmed || !act.auto_search}
        <button class="primary" onclick={() => post('/api/start-search', { order: act.order || order })}>{t('Start searching')}</button>
      {/if}
      <button onclick={() => post('/api/pause', { paused: !act.worker.paused })}>{act.worker.paused ? t('Resume') : t('Pause')}</button>
      <label class="inline">{t('Preparation workers')}
        <select value={act.worker.workers.prepare} onchange={(e) => setPrep(e.currentTarget.value)}>
          {#each [1, 2, 3, 4, 5, 6] as n}<option value={n}>{n}</option>{/each}
        </select></label>
      <label class="inline">{t('Download workers')}
        <select value={act.worker.concurrency} onchange={(e) => setWorkers(e.currentTarget.value)}>
          {#each [1, 2, 3, 4, 5, 6, 7, 8] as n}<option value={n}>{n}</option>{/each}
        </select></label>
    </div>
    <div class="row">
      <label class="inline">{t('Prepare first')}
        <select value={act.priority ?? 'any'} onchange={(e) => setPriority(e.currentTarget.value)}>
          {#each Object.entries(PRIORITIES) as [k, l]}<option value={k}>{t(l)}</option>{/each}
        </select></label>
      <label class="inline">{t('Order')}
        <select value={act.order} onchange={(e) => setOrder(e.currentTarget.value)}>
          {#each ORDERS as o}<option value={o}>{t(ORDER_NAMES[o])}</option>{/each}
        </select></label>
      <label class="inline"><input type="checkbox" checked={act.auto_search} onchange={(e) => post('/api/queue/settings', { auto_search: e.currentTarget.checked })} /> {t('Search automatically')}</label>
    </div>
    <p class="hint">{t('After the download')}: <b>{act.mode === 'auto' ? t('applied automatically') : t('you approve each change')}</b></p>
    {#if act.worker.preflight}
      <details>
        <summary>{t('Start-up checks')}: <b class:ok={act.worker.preflight.state === 'ok'} class:bad={act.worker.preflight.state === 'failed'}>{act.worker.preflight.state}</b></summary>
        {#each act.worker.preflight.checks ?? [] as c}
          <div class:ok={c.ok} class:bad={!c.ok}>{c.ok ? '✓' : '✗'} {c.name}: <span class="hint">{c.detail}</span></div>
        {/each}
        <button onclick={() => post('/api/preflight')}>{t('Run the checks again')}</button>
      </details>
    {/if}
  </div>

  {#each boxes as b (b.n)}
   {#if b.head}<h2 class="sec">{b.head}</h2>{/if}
   {#if b.job}
    {@const j = b.job}
    {@const run = running(j)}
    {@const dl = j.job?.downloads}
    <div class="card job">
      <div class="row top"><b class="name">{#if b.label}<span class="wn">{b.label}</span> · {/if}{j.title}</b><span class="pill">{t(j.status === 'running' ? 'working' : j.status === 'awaiting_approval' ? 'to approve' : j.status)}</span></div>
      <div class="now">{j.step ? t(j.step.replace(/\s*\(.*$/, '')) : t('Starting…')}
        {#if dl && dl.total > 1}<span class="hint"> · {t('version')} {Math.min(dl.done + 1, dl.total)} / {dl.total}</span>{/if}
        {#if j.since > 30}<span class="hint"> · {t('in this step for')} {dur(j.since)}</span>{/if}</div>
      {#if j.stuck}<div class="warn">⚠ {t('No sign of life for')} {j.stuck} min — {t('the journal says why; Cancel starts it again from zero')}</div>{/if}
      {#if run || j.progress > 0}
        <div class="bar"><i style="width:{pct(run ? run.pct : j.progress)}%"></i></div>
        <div class="hint">{pct(run ? run.pct : j.progress)} %
          {#if run?.eta != null} · {t('about')} {dur(run.eta)} {t('left')}{/if}
          {#if run?.speed} · {run.speed.toFixed(1)} MB/s{/if}</div>
      {/if}

      {#if dl?.items?.length}
        <div class="lab">{t('Fetching')}</div>
        {#each dl.items as d}
          <div class="fetch" class:done={d.state === 'done'}>
            <span class="mark">{d.state === 'done' ? '✓' : d.state === 'run' ? '⟳' : '…'}</span>
            {#each d.gives as g}<span class="chip">{gives(g)}</span>{/each}
            <span class="hint">{d.gb} Go</span>
          </div>
        {/each}
      {/if}

      {#if j.plan}
        <div class="lab">{t('Effect on the final file')}</div>
        <div class="hint">
          {#if cur(j)}{t('Video now')}: {cur(j)} · {/if}{t('Size')}: {gb(j.size)} → {gb(j.plan.target_size)}
          {#if j.plan.arr_score != null && j.plan.arr_score_cur != null} · {t('Radarr/Sonarr score')}: {j.plan.arr_score_cur} → {j.plan.arr_score}{/if}
        </div>
        {#each (j.plan.explain ?? []).slice(0, openJob[j.key] ? 99 : 2) as line}<div class="hint">• {line}</div>{/each}
      {/if}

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
          {#each j.job?.stages ?? [] as st}
            <div class="hint">{st.state === 'done' ? '✓' : st.state === 'run' ? '⟳' : '·'} {t(st.name)}{st.detail ? ': ' + st.detail : ''}</div>
          {/each}
          {#each dl?.items ?? [] as d}<div class="hint">{d.title} · {d.proto} · {d.state} {d.state === 'run' ? pct(d.pct) + ' %' : ''}</div>{/each}
          {#if j.note}<div class="hint">{j.note}</div>{/if}
        </div>
      {/if}
    </div>
   {:else}
    <div class="card job idle"><div class="row top"><b class="name"><span class="wn">{b.label}</span></b><span class="pill">{t('free')}</span></div><p class="hint">{t('Waiting for a file')}</p></div>
   {/if}
  {/each}

  <h2 class="sec">{t('Preparation')} ({lane('prepare').running ?? 0})</h2>
  <div class="card">
    {#each preps as j (j.key)}
      <div class="prep"><span class="wn">#{j.slot}</span> <b>{j.title}</b> <span class="hint">{j.step ? t(j.step.replace(/\s*\(.*$/, '')) : ''}{#if j.since > 30} · {dur(j.since)}{/if}</span>
        {#if j.stuck}<span class="warn"> ⚠ {j.stuck} min</span>{/if}</div>
    {/each}
    {#if preps.length === 0}<p class="hint">{t('Nothing is being prepared right now.')}</p>{/if}
    {#if lane('prepare').queued}<p class="hint">{lane('prepare').queued} {t('waiting for a preparation worker')}</p>{/if}
  </div>
  {#if act.worker.ready > 0}
    <div class="card">
      <h2>{t('Ready to download')} ({act.worker.ready})</h2>
      {#each act.ready ?? [] as n}<div class="hint">{n.title}</div>{/each}
    </div>
  {/if}

  {#if act.next.length}
    <div class="card">
      <h2>{t('Next in line')} ({act.worker.next_total ?? act.next.length})</h2>
      {#each act.next.slice(0, 5) as n}<div class="hint">{n.title}</div>{/each}
    </div>
  {/if}
{:else}
  <p class="hint">{msg || '...'}</p>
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

<style>
  .lanes { display: grid; grid-template-columns: repeat(auto-fit, minmax(9em, 1fr)); gap: .5em; margin: .5em 0 .8em; }
  .lane { display: grid; gap: .1em; padding: .5em .7em; border: 1px solid var(--line); border-radius: 10px; background: #14120d; }
  .lane span { font-size: 1.3em; font-weight: 600; color: var(--gold2); } .lane small { color: var(--dim); font-size: .72em; }
  .prep { padding: .25em 0; border-bottom: 1px solid var(--line); }
  .warn { color: var(--bad); font-size: .9em; margin: .3em 0; }
  .wn { color: var(--gold2); }
  .idle { opacity: .55; }
  .status { font-size: 1.1em; margin: .2em 0 .8em; }
  .inline { display: inline-flex; align-items: center; gap: .5em; }
  .inline select { width: auto; }
  select { width: auto; }
  .sec { margin: 1em 0 .5em; }
  .job .top { justify-content: space-between; flex-wrap: nowrap; }
  .name { overflow-wrap: anywhere; }
  .now { font-size: 1.05em; margin: .4em 0 .3em; }
  .lab { font-size: .75em; color: var(--dim); margin: .8em 0 .25em; text-transform: uppercase; letter-spacing: .04em; }
  .fetch { display: flex; flex-wrap: wrap; gap: .3em .4em; align-items: center; margin: .2em 0; }
  .fetch.done { opacity: .6; }
  .mark { color: var(--gold2); width: 1.2em; }
  .chip { font-size: .8em; padding: .1em .6em; border-radius: 99px; border: 1px solid #4a4533; background: #1e1b13; }
  .small { padding: .3em .7em; font-size: .88em; }
  .more { margin-top: .5em; padding-top: .5em; border-top: 1px solid var(--line); }
  .bar { height: 6px; background: #1e1b13; border-radius: 3px; margin: .4em 0; overflow: hidden; }
  .bar i { display: block; height: 100%; background: var(--gold); border-radius: 3px; }
  .line { padding: .25em 0; border-bottom: 1px solid var(--line); overflow-wrap: anywhere; }
  .line.warning { color: var(--warn); }
  .line.error { color: var(--bad); }
</style>
