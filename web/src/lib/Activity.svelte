<script>
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';

  const ORDERS = ['worst_video', 'lowest_score', 'oldest', 'lossy_only', 'one_language', 'biggest'];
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
  const when = (ts) => new Date(ts * 1000).toLocaleTimeString();
  const pct = (p) => Math.round((p ?? 0) * 100);
  const enc = encodeURIComponent;
  let feeder = $derived(act?.worker?.feeder);
</script>

{#if act}
  <div class="card">
    <h2>{t('Engine')}</h2>
    <p class="status"><b>{feeder?.text ? t(feeder.text) : t('Idle')}</b>
      {#if feeder?.due}<span class="hint"> · {feeder.due} {t('files waiting')}</span>{/if}</p>
    <div class="row">
      {#if !act.confirmed || !act.auto_search}
        <select bind:value={order}>{#each ORDERS as o}<option value={o}>{o}</option>{/each}</select>
        <button class="primary" onclick={() => post('/api/start-search', { order })}>{t('Start searching')}</button>
      {/if}
      <button onclick={() => post('/api/pause', { paused: !act.worker.paused })}>{act.worker.paused ? t('Resume') : t('Pause')}</button>
      <label class="inline">{t('Simultaneous workers')}
        <select value={act.worker.concurrency} onchange={(e) => setWorkers(e.currentTarget.value)}>
          {#each [1, 2, 3, 4, 5, 6, 7, 8] as n}<option value={n}>{n}</option>{/each}
        </select></label>
      <label class="inline"><input type="checkbox" checked={act.auto_search} onchange={(e) => post('/api/queue/settings', { auto_search: e.currentTarget.checked })} /> {t('Search automatically')}</label>
    </div>
    <p class="hint">{t('After the download')}: <b>{act.mode === 'auto' ? t('applied automatically') : t('you approve each change')}</b> · {t('Order of the files')}: {act.order}</p>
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

  <div class="card">
    <h2>{t('In progress')} ({act.jobs.length})</h2>
    {#if act.jobs.length === 0}<p class="hint">{t('Nothing is being processed right now.')}</p>{/if}
    {#each act.jobs as j (j.key)}
      <div class="job">
        <div class="row"><b>{j.title}</b><span class="pill">{j.status}</span></div>
        <div class="hint">{j.step ? t(j.step) : ''} {j.progress ? '· ' + pct(j.progress) + ' %' : ''} {j.note}</div>
        {#if j.progress > 0}<div class="bar"><i style="width:{pct(j.progress)}%"></i></div>{/if}
        <div class="row">
          {#if j.status === 'awaiting_approval'}
            <button class="primary" onclick={() => post(`/api/items/${enc(j.key)}/approve`)}>{t('Approve')}</button>
            <button onclick={() => post(`/api/items/${enc(j.key)}/reject`)}>{t('Reject')}</button>
          {:else}
            <button onclick={() => post(`/api/items/${enc(j.key)}/cancel`)}>{t('Cancel')}</button>
          {/if}
        </div>
      </div>
    {/each}
  </div>

  {#if act.next.length}
    <div class="card">
      <h2>{t('Next in line')} ({act.worker.next_total ?? act.next.length})</h2>
      {#each act.next as n}<div class="hint">{n.title}</div>{/each}
    </div>
  {/if}
{:else}
  <p class="hint">{msg || '...'}</p>
{/if}

<div class="card">
  <h2>{t('Activity')}</h2>
  {#if lines.length === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
  {#each lines as l}
    <div class="line {l.level}"><span class="hint">{when(l.ts)}</span> {l.msg}</div>
  {/each}
</div>

<style>
  .status { font-size: 1.1em; margin: .2em 0 .8em; }
  .inline { display: inline-flex; align-items: center; gap: .5em; }
  .inline select { width: auto; }
  select { width: auto; }
  .job { padding: .6em 0; border-bottom: 1px solid var(--line); }
  .bar { height: 6px; background: #1e1b13; border-radius: 3px; margin: .4em 0; }
  .bar i { display: block; height: 100%; background: var(--gold); border-radius: 3px; }
  .line { padding: .25em 0; border-bottom: 1px solid var(--line); }
  .line.warning { color: var(--warn); }
  .line.error { color: var(--bad); }
</style>
