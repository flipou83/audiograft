<script>
  // Everything the engine knows about one file, one click away: versions found, forecast, history; and its buttons.
  import { api } from './api.js';
  import { t, code, colon, dec, locale, unit } from './i18n.svelte.js';

  let { item } = $props();
  let panel = $state('');
  let data = $state({});
  let msg = $state('');
  let noPoster = $state(false);
  const enc = encodeURIComponent;

  async function show(name) {
    if (panel === name) { panel = ''; return; }
    panel = name;
    if (data[name] !== undefined) return;
    try {
      data[name] = await api(`/api/${name}/${enc(item.key)}`, 'GET', undefined, 60000);
    } catch (e) {
      data[name] = { error: String(e.message ?? e) };
    }
  }
  async function act(path, body, ok) {
    msg = '';
    try {
      const r = await api(path, 'POST', body ?? {});
      msg = t(r?.queued === false ? 'Already in line, or the work is paused: it starts by itself' : ok);
    } catch (e) {
      msg = String(e.message ?? e);
    }
  }
  const gb = (n) => (n ? dec((n / 1e9), 1) + ' ' + unit('GB') : '?');
  const when = (ts) => new Date(ts * 1000).toLocaleString(locale(), { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
</script>

<div class="ft">
  <div class="top">
    {#if !noPoster}<img class="poster" src={`/api/poster/${enc(item.key)}`} alt="" loading="lazy" onerror={() => (noPoster = true)} />{/if}
    <div class="btns">
      <button class="small primary" onclick={() => act(`/api/items/${enc(item.key)}/search`, {}, 'Search started')}>{t('Search now')}</button>
      <button class="small" onclick={() => act('/api/queue/first', { key: item.key }, 'Moved to the front of the line')}>{t('Put first in line')}</button>
      <button class="small" onclick={() => act('/api/queue/skip', { key: item.key }, 'Skipped for now')}>{t('Skip')}</button>
      <button class="small" onclick={() => confirm(t('Start again from zero? What was found and downloaded for this file is thrown away.')) && act('/api/item/cancel', { key: item.key, restart: true }, 'Starting again from zero')}>{t('Start again from zero')}</button>
    </div>
  </div>
  {#if msg}<p class="hint">{msg}</p>{/if}

  <div class="tabs">
    <button class="small" class:on={panel === 'releases'} onclick={() => show('releases')}>{t('Versions found')}</button>
    <button class="small" class:on={panel === 'forecast'} onclick={() => show('forecast')}>{t('Forecast')}</button>
    <button class="small" class:on={panel === 'history'} onclick={() => show('history')}>{t('History of this file')}</button>
  </div>

  {#if panel && data[panel] === undefined}<p class="hint">…</p>{/if}

  {#if panel === 'releases' && data.releases}
    {#if data.releases.error}<p class="hint">{data.releases.error}</p>
    {:else if (data.releases ?? []).length === 0}<p class="hint">{t('No version has been looked at for this file yet.')}</p>
    {:else}
      <p class="hint">{(data.releases ?? []).length} {t('version seen|versions seen, best score first', data.releases?.length)}</p>
      {#each data.releases ?? [] as r}
        <div class="rel">
          <div class="nm">{r.title}</div>
          <div class="row2">
            <span class="hint">{r.indexer} · {r.protocol} · {gb(r.size)}{r.protocol === 'torrent' ? ' · ' + r.seeders + ' ' + t('seeder|seeders', r.seeders) : ''}</span>
            <span class="pill">{t('Score')} {r.cf_score}</span>
          </div>
        </div>
      {/each}
    {/if}
  {/if}

  {#if panel === 'forecast' && data.forecast}
    {#if data.forecast.error}<p class="hint">{data.forecast.error}</p>{/if}
    <div class="row2 big">
      <div><div class="lab">{t('Now')}</div><b>{data.forecast.current ?? '?'}</b></div>
      <div><div class="lab">{t('Best with what is on your indexers')}</div><b>{data.forecast.best_menu ?? '—'}</b></div>
      <div><div class="lab">{t('Best that could exist')}</div><b>{data.forecast.best_any ?? '—'}</b></div>
    </div>
    <p class="hint">{t('Radarr/Sonarr score of this file now, and the best score a version could reach with your profile.')}</p>
  {/if}

  {#if panel === 'history' && data.history}
    {#if data.history.error}<p class="hint">{data.history.error}</p>
    {:else if !data.history?.length}<p class="hint">{t('Nothing here yet.')}</p>
    {:else}
      {#each data.history as h}<div class="hint"><b>{when(h.ts)}</b> · {code(h.event)}{h.detail ? colon + h.detail : ''}</div>{/each}
    {/if}
  {/if}
</div>

<style>
  .ft { margin-bottom: .8em; padding-bottom: .6em; border-bottom: 1px solid var(--line); }
  .top { display: flex; gap: .8em; align-items: flex-start; }
  .poster { width: 64px; border-radius: 6px; flex: none; }
  .btns, .tabs { display: flex; flex-wrap: wrap; gap: .4em; margin: .3em 0; }
  .small { padding: .3em .7em; font-size: .85em; }
  .tabs .on { border-color: var(--gold); color: var(--gold2); }
  .rel { padding: .4em 0; border-bottom: 1px solid var(--line); }
  .nm { font-size: .85em; overflow-wrap: anywhere; }
  .row2 { display: flex; flex-wrap: wrap; gap: .5em; align-items: center; }
  .big { gap: 1.4em; margin: .6em 0; } .big b { font-size: 1.3em; }
  .lab { font-size: .72em; color: var(--dim); }
  .pill { font-size: .78em; padding: .05em .6em; border-radius: 99px; border: 1px solid var(--gold); color: var(--gold2); }
  .pill.dim { border-color: var(--line); color: var(--dim); }
</style>
