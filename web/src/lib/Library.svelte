<script>
  import { api } from './api.js';
  import { t, dec, unit } from './i18n.svelte.js';
  import Chip from './Chip.svelte';
  import Chips from './Chips.svelte';
  import Flag from './Flag.svelte';
  import { soundName, codecName, HDR } from './names.js';
  import Details from './Details.svelte';
  import Actions from './Actions.svelte';
  import Dashboard from './Dashboard.svelte';

  let { snap } = $props();

  const PAGE = 60;
  let items = $state([]);
  let total = $state(0);
  let counts = $state({});
  let app = $state('all');
  let filter = $state('all');
  let query = $state('');
  let selected = $state(null);
  // the file shown on the right: the one clicked, else the first of the list
  let sel = $derived(items.find((x) => x.key === selected?.key) ?? items[0] ?? null);
  let loading = $state(false);
  let trouble = $state(''); // the server did not answer: an empty list would say something else

  const LOSSLESS = new Set(['truehd', 'truehd_atmos', 'dtshd_ma', 'dts_x', 'flac', 'pcm']);
  const filterNames = [
    ['all', 'All', '--text'],
    ['lossy', 'Lossy audio only', '--a-ac3'],
    ['h264', 'H.264 video', '--v-h264'],
    ['sdr', 'SDR', '--v-hevc'],
    ['error', 'Could not be read', '--c-err'],
    ['new', 'Waiting to be analysed', '--c-prep'],
  ];

  // The server filters, sorts and cuts the list: the page never holds more than a few pages of it.
  let ticket = 0; // an answer that arrives late for an old question is ignored
  async function load(append) {
    const mine = ++ticket;
    loading = true;
    const offset = append ? items.length : 0;
    const qs = new URLSearchParams({ app, filter, q: query, offset: String(offset), limit: String(PAGE) });
    try {
      const page = await api('/api/items?' + qs, 'GET', undefined, 60000);
      if (mine !== ticket) return;
      const here = new Set(append ? items.map((x) => x.key) : []);
      items = append ? items.concat(page.items.filter((x) => !here.has(x.key))) : page.items;
      total = page.total;
      counts = page.counts;
      trouble = '';
    } catch (e) {
      if (mine === ticket) trouble = String(e.message ?? e);
    } finally {
      if (mine === ticket) loading = false;
    }
  }

  // deriveds only signal a change when the number itself changes (the whole `state` object is new at every poll)
  let fileCount = $derived(snap?.items ?? 0);
  let scanning = $derived(!!snap?.scan?.running);

  // Reload when the choice changes (after a short pause while typing) or when the server's file count changes.
  $effect(() => {
    void [app, filter, query, fileCount, scanning];
    const id = setTimeout(() => load(false), 250);
    return () => clearTimeout(id);
  });

  // The grey chips of what the file has now: video codec, resolution, HDR, then one chip per audio track.
  const haveChips = (e) => [
    codecName(e.video?.codec),
    e.video?.res,
    HDR[e.video?.hdr] ?? e.video?.hdr,
    ...(e.audio ?? []).map((a) => soundName(a.cls, a.channels, a.lang)),
  ].filter(Boolean);

  // what to say when no better version is known: only a file that was really searched is "the best"
  const standing = (e) => {
    const s = e.job?.status;
    if (e.status === 'error') return 'Could not be read';
    if (s === 'done' || s === 'up_to_date') return 'Already the best found';
    if (s === 'failed') return 'The last attempt failed';
    if (s === 'no_source') return 'No better version found';
    if (s === 'skipped') return 'Left alone';
    return 'Not searched yet';
  };

  // while the section is open, the files shown follow what happens to them
  async function refresh() {
    if (!items.length || loading || document.hidden) return;
    const mine = ticket;
    const n = Math.min(items.length, 200);
    try {
      const page = await api('/api/items?' + new URLSearchParams({ app, filter, q: query, offset: '0', limit: String(n) }), 'GET', undefined, 60000);
      if (mine !== ticket) return;
      const now = new Map(page.items.map((x) => [x.key, x]));
      items = items.map((x) => now.get(x.key) ?? x);
      counts = page.counts;
    } catch { /* keep what is shown */ }
  }
  $effect(() => {
    const id = setInterval(refresh, 10000);
    return () => clearInterval(id);
  });
  // on a phone the details rise from the bottom instead of opening far below the list
  let raised = $state(false);

  const gb = (n) => dec(n / 1e9) + ' ' + unit('GB');
</script>

<Actions {snap} />
<div class="layout">
  <aside class="rail">
    <input placeholder={t('Search')} bind:value={query} />
    <div class="grp">
      {#each [['all', 'All', '--text'], ['radarr', 'Movies', '--c-dl'], ['sonarr', 'Series', '--c-prep']] as [k, label, c]}
        <button class="f" class:on={app === k} style="--c:{c === '--text' ? 'var(--text)' : 'var(' + c + ')'}" onclick={() => (app = k)}><span>{t(label)}</span></button>
      {/each}
    </div>
    <div class="lab2">{t('Filters')}</div>
    {#each filterNames as [k, label, c]}
      <button class="f" class:on={filter === k} style="--c:{c === '--text' ? 'var(--text)' : 'var(' + c + ')'}" onclick={() => (filter = k)}>
        <span><i class="dot"></i>{t(label)}</span><b>{counts[k] ?? 0}</b>
      </button>
    {/each}
    {#if app !== 'all'}<Dashboard {app} />{/if}
  </aside>

  <section class="cards">
    {#if trouble}<p class="bad">{trouble}</p>{:else if items.length === 0 && !loading}
      <p class="hint">{t('Nothing here yet.')}</p>
    {/if}
    {#each items as e (e.key)}
      <button class="r" class:sel={sel?.key === e.key} style="--c:{e.job?.status === 'running' || e.job?.status === 'queued' ? 'var(--c-dl)' : e.status === 'error' ? 'var(--c-err)' : 'var(--c-done)'}" onclick={() => { selected = e; raised = true; }}>
        <span class="t"><Flag square lang={e.orig} />{e.title}</span>
        {#if e.job?.attempts > 1}<span class="x">x{e.job.attempts}</span>{/if}
        <span class="chips"><Chips cur={e} /></span>
      </button>
    {/each}
    {#if total > items.length}
      <button onclick={() => load(true)} disabled={loading}>{t('Show more')} ({total - items.length})</button>
    {/if}
  </section>

  <section class="mid">
    {#if sel}
      <div class="box">
        <h3><Flag square lang={sel.orig} />{sel.title}</h3>
        <div class="lab">{t('Current')}</div>
        <div class="chips"><Chips cur={sel} /></div>
        <div class="lab">{t('Target')}</div>
        <div class="chips">
          {#each sel.job?.target ?? [] as c}<Chip label={c.label} kind={c.state} progress={c.progress} />{:else}<span class="hint">{t(standing(sel))}</span>{/each}
        </div>
        {#if sel.job?.step}<div class="step">{t(sel.job.step)}{sel.job.progress != null ? ', ' + Math.max(0, Math.min(100, Math.round(sel.job.progress))) + ' %' : ''}</div>{/if}
      </div>
    {/if}
  </section>

  <section class="det" class:raised>
    <div class="shut"><b>{sel?.title ?? ''}</b><button class="small" aria-label={t('Close')} onclick={() => (raised = false)}>✕</button></div>
    {#if sel}{#key sel.key}<Details item={sel} />{/key}{/if}
  </section>
</div>

<svelte:window onkeydown={(e) => e.key === 'Escape' && (raised = false)} />

<style>
  .shut { display: none; }
  .layout { display: grid; grid-template-columns: 240px minmax(0, 1.5fr) minmax(300px, 1fr) minmax(320px, 1.1fr); gap: 1em; align-items: start; }
  .rail, .mid, .det { position: sticky; top: 4.5em; max-height: calc(100vh - 5.5em); overflow: auto; }
  .rail input { margin-bottom: .6em; }
  .grp { display: grid; gap: 2px; margin-bottom: .4em; }
  .f { width: 100%; display: flex; justify-content: space-between; margin-bottom: 2px; text-align: left; background: transparent; border: 1px solid transparent; border-radius: 99px; color: #8a928f; padding: 5px 10px; }
  .f.on { color: var(--c); border-color: var(--c); }
  .dot { display: inline-block; width: 9px; height: 9px; border-radius: 50%; background: var(--c); margin-right: .5em; }
  .lab2 { font-size: .72em; color: var(--dim); text-transform: uppercase; letter-spacing: .05em; margin: .8em .4em .3em; }
  .cards { display: block; }
  .r { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: .2em .8em; width: 100%; text-align: left; background: transparent; border: 0; border-bottom: 1px solid #111; border-radius: 0; box-shadow: inset 3px 0 var(--c); padding: .45em .8em; }
  .r.sel { background: #0b0b0b; }
  .r .t { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-weight: 600; }
  .r .chips { grid-column: 1 / -1; }
  .box { border: 1px solid var(--c-prep); border-radius: 14px; padding: .8em 1em; }
  .box h3 { margin: 0 0 .5em; color: var(--c-prep); }
  .lab { font-size: .72em; color: var(--dim); margin: .7em 0 .25em; text-transform: uppercase; letter-spacing: .04em; }
  .chips { display: flex; flex-wrap: wrap; gap: 4px; }
  .step { font-size: .85em; color: var(--dim); margin-top: .6em; }
  .x { font-size: .78em; color: var(--bad); border: 1px solid #7a2f28; background: #2a1411; border-radius: 99px; padding: 0 .5em; }
  @media (max-width: 1300px) { .layout { grid-template-columns: 220px minmax(0, 1fr) minmax(300px, 1fr); } .mid { display: none; } }
  @media (max-width: 900px) { .layout { grid-template-columns: 1fr; } .rail, .mid { position: static; max-height: none; }
    .det { display: none; }
    .det.raised { display: block; position: fixed; inset: auto 0 0 0; top: auto; z-index: 35; max-height: 82vh; overflow: auto; background: #000; border-top: 1px solid #333; border-radius: 16px 16px 0 0; padding: .8em; box-shadow: 0 -20px 60px #000; }
    .shut { display: flex; justify-content: space-between; align-items: center; gap: 1em; position: sticky; top: -.8em; background: #000; padding: .3em 0; z-index: 1; } }
</style>
