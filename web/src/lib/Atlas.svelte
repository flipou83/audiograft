<script>
  // The map of the library: what each file could still gain, worked out ahead with the indexers that run at home.
  import Count from './Count.svelte';
  import { api, every } from './api.js';
  import { t, colon } from './i18n.svelte.js';
  import { HDR, langName, codecName } from './names.js';

  const OWN = 'its sound, taken from another version';
  let s = $state(null);
  let all = $state(false);
  async function load() { try { s = await api('/api/atlas'); } catch { /* keep what is shown */ } }
  $effect(() => { load(); return every(load, 60000); });
  // the gains, in the words of the page
  const WHAT = { resolution: 'Resolution', edition: 'Edition', cut: 'Edition', codec: 'Codec', HDR: 'HDR', score: 'Score' };
  const said = (what, v) => (what === 'codec' ? codecName(v) : what === 'HDR' ? HDR[v] ?? v : v);
  const gain = (x) => x.split('; ').map((g) => {
    let m;
    if ((m = /^\+ language (\w+) \((.+)\)$/.exec(g))) return t('new language') + colon + langName(m[1]) + ' ' + m[2];
    if ((m = /^\+ (\w+) (.+?)( \(lossless\))?$/.exec(g))) return '+ ' + langName(m[1]) + ' ' + m[2];
    if ((m = /^better audio: (.+)$/.exec(g))) return t('better sound') + colon + m[1];
    if ((m = /^(\w+): (.+) -> (.+)$/.exec(g))) return t(WHAT[m[1]] ?? m[1]) + colon + said(m[1], m[2]) + ' → ' + said(m[1], m[3]);
    return g === 'a better combination of tracks' ? t(g) : g.replace('->', '→');
  }).join(' · ');
  let pct = $derived(s?.files ? Math.round((100 * s.mapped) / s.files) : 0);
</script>

{#if s?.files}
  <div class="card">
    <h2>{t('Map of the library')}</h2>
    <p class="hint">{t('What each file could still gain, worked out ahead with the indexers at home. Before a file is treated, all your indexers are asked.')}</p>
    {#if !s.home?.length}<p class="hint">{t('No indexer at home was found in Prowlarr (Spottarr, bitmagnet...).')}</p>
    {:else}
      <div class="bar"><i style="width:{pct}%"></i></div>
      <p class="hint">{s.mapped} / {s.files} {t('file|files', s.files)} · {s.home.join(', ')}</p>
      <div class="grid">
        <div><b class="good"><Count n={s.better} /></b><span>{t('can be improved', s.better)}</span></div>
        <div><b>{s.other}</b><span>{t('only with the other kind of download')}</span></div>
        <div><b>{s.none}</b><span>{t('nothing better at home')}</span></div>
        <div><b>{s.blank}</b><span>{t('not found at home', s.blank)}</span></div>
      </div>
      {#each (s.best ?? []).slice(0, all ? 100 : 8) as x}
        <div class="r"><b>{x.title}</b><span>{gain(x.better)}</span><small>{x.from === OWN ? t(OWN) : x.from}</small></div>
      {/each}
      {#if (s.best ?? []).length > 8}<button class="small" onclick={() => (all = !all)}>{all ? t('Show less') : t('Show more')}</button>{/if}
    {/if}
  </div>
{/if}

<style>
  .bar { height: .6em; border-radius: 99px; background: #161616; overflow: hidden; } .bar i { display: block; height: 100%; background: var(--gold); }
  .grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: .6em; margin: .6em 0; }
  @media (max-width: 700px) { .grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
  .grid div { display: grid; align-content: start; gap: .1em; padding: .6em .8em; border: 1px solid var(--line); border-radius: 10px; background: #0b0b0b; }
  .grid b { font-size: 1.5em; } .grid span { font-size: .8em; color: var(--dim); } .good { color: var(--ok); }
  .r { display: grid; gap: .1em; padding: .5em 0; border-top: 1px solid var(--line); } .r small { color: var(--dim); overflow-wrap: anywhere; }
</style>
