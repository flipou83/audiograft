<script>
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import { flip } from 'svelte/animate';
  import { fade, slide } from 'svelte/transition';
  import Chip from './Chip.svelte';
  import Details from './Details.svelte';
  import Dashboard from './Dashboard.svelte';

  let { snap } = $props();

  const PAGE = 60;
  let items = $state([]);
  let total = $state(0);
  let counts = $state({});
  let app = $state('radarr');
  let filter = $state('all');
  let query = $state('');
  let selected = $state(null);
  let loading = $state(false);

  const LOSSLESS = new Set(['truehd', 'truehd_atmos', 'dtshd_ma', 'dts_x', 'flac', 'pcm']);
  const isLossless = (a) => LOSSLESS.has(a.cls);
  const filterNames = [
    ['all', 'All'],
    ['lossy', 'Lossy audio only'],
    ['h264', 'H.264 video'],
    ['sdr', 'SDR'],
    ['error', 'Could not be read'],
    ['new', 'Waiting to be analysed'],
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
      items = append ? items.concat(page.items) : page.items;
      total = page.total;
      counts = page.counts;
    } catch {
      /* keep what is shown */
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
    e.video?.codec && e.video.codec.toUpperCase(),
    e.video?.res,
    e.video?.hdr && e.video.hdr.toUpperCase(),
    ...(e.audio ?? []).map((a) => pretty(a.cls) + ' ' + layout(a.channels)),
  ].filter(Boolean);

  const gb = (n) => (n / 1e9).toFixed(1) + ' GB';
  const layout = (c) => ({ 1: '1.0', 2: '2.0', 6: '5.1', 8: '7.1' })[c] ?? c + 'ch';
  const pretty = (c) => ({ truehd: 'TrueHD', truehd_atmos: 'TrueHD Atmos', ddp: 'DD+', ddp_atmos: 'DD+ Atmos', ac3: 'DD', dtshd_ma: 'DTS-HD MA',
    dts_x: 'DTS:X', dts: 'DTS', flac: 'FLAC', aac: 'AAC', opus: 'Opus' })[c] ?? c;
</script>

<div class="layout">
  <aside class="rail">
    <div class="row seg">
      <button class:active={app === 'radarr'} onclick={() => (app = 'radarr')}>{t('Movies')}</button>
      <button class:active={app === 'sonarr'} onclick={() => (app = 'sonarr')}>{t('TV shows')}</button>
    </div>
    <input placeholder={t('Search')} bind:value={query} />
    <Dashboard {app} />
    <h3>{t('Filters')}</h3>
    {#each filterNames as [k, label]}
      <button class="f" class:active={filter === k} onclick={() => (filter = k)}>
        <span>{t(label)}</span><span class="pill">{counts[k] ?? 0}</span>
      </button>
    {/each}
  </aside>

  <section class="cards">
    {#if items.length === 0 && !loading}
      <p class="hint">{t('Nothing here yet.')}</p>
    {/if}
    {#each items as e (e.key)}
      <div class="card item" class:sel={selected?.key === e.key} animate:flip={{ duration: 250 }} in:fade={{ duration: 150 }}>
        <button class="rowbtn" onclick={() => (selected = selected?.key === e.key ? null : e)}>
          <div class="title">
            <span>{e.title}</span>
            {#if e.job?.attempts > 1}<span class="x">x{e.job.attempts}</span>{/if}
          </div>
          <div class="cols">
            <div>
              <div class="lab">{t('Current')}</div>
              <div class="chips">
                {#each haveChips(e) as c}<Chip label={c} kind="have" />{/each}
              </div>
            </div>
            <div class="arrow">›</div>
            <div>
              <div class="lab">{t('Target')}</div>
              <div class="chips">
                {#each e.job?.target ?? [] as c}
                  <Chip label={c.label} kind={c.state} progress={c.progress} />
                {/each}
              </div>
            </div>
          </div>
          {#if e.job?.step}<div class="step">{t(e.job.step)}{e.job.progress != null ? ', ' + Math.max(0, Math.min(100, Math.round(e.job.progress))) + ' %' : ''}</div>{/if}
        </button>
        {#if selected?.key === e.key}
          <div transition:slide={{ duration: 200 }}><Details item={e} /></div>
        {/if}
      </div>
    {/each}
    {#if total > items.length}
      <button onclick={() => load(true)} disabled={loading}>{t('Show more')} ({total - items.length})</button>
    {/if}
  </section>

</div>

<style>
  .layout { display: grid; grid-template-columns: 240px minmax(0, 1fr); gap: 1.2em; align-items: start; }
  .rail { position: sticky; top: 4.5em; }
  .rail input { margin: .8em 0; }
  .seg button { flex: 1; } .seg button.active, .f.active { border-color: var(--gold); color: var(--gold2); }
  .f { width: 100%; display: flex; justify-content: space-between; margin-bottom: .3em; text-align: left; }
  .cards { display: grid; grid-template-columns: 1fr; gap: .6em; }
  .item { padding: 0; margin: 0; }
  .rowbtn { all: unset; display: block; width: 100%; box-sizing: border-box; padding: .7em .9em; cursor: pointer; }
  .cols { display: grid; grid-template-columns: minmax(0, 1fr) 1.2em minmax(0, 1fr); gap: .3em; align-items: start; }
  .lab { font-size: .72em; color: var(--dim); margin-bottom: .25em; }
  .chips { display: flex; flex-wrap: wrap; gap: .3em; }
  .arrow { color: var(--dim); text-align: center; padding-top: 1.1em; }
  .step { font-size: .78em; color: var(--dim); margin-top: .5em; }
  .item.sel { border-color: var(--gold); }
  .title { font-weight: 600; margin-bottom: .6em; display: flex; justify-content: space-between; gap: .5em; }
  .x { font-size: .78em; color: var(--bad); border: 1px solid #7a2f28; background: #2a1411; border-radius: 99px; padding: 0 .5em; }
  .meta { gap: .35em; }
  @media (max-width: 1000px) { .layout { grid-template-columns: 1fr; } .rail { position: static; } }
</style>
