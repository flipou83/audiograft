<script>
  // The sounds of the library that are not in time with their original one: only measured, nothing is changed.
  import Count from './Count.svelte';
  import Flag from './Flag.svelte';
  import Track from './Track.svelte';
  import { api, every } from './api.js';
  import { t, dec } from './i18n.svelte.js';
  let s = $state(null);
  let all = $state(false);
  async function load() { try { s = await api('/api/dubs'); } catch { /* keep what is shown */ } }
  $effect(() => { load(); return every(load, 60000); });
  let pct = $derived(s?.files ? Math.round((100 * s.seen) / s.files) : 0);
  const said = (x) => t(x.state === 'part' ? (x.off > 0 ? '{n} s late from a scene on' : '{n} s early from a scene on') : x.off > 0 ? '{n} s late' : '{n} s early').replace('{n}', dec(Math.abs(x.off), 2));
</script>

{#if s?.files}
  <div class="card">
    <h2>{t('Sounds out of time')}</h2>
    <p class="hint">{t('Each sound of a file is compared with the original one, by the music and the noises they share. Nothing is changed: it is only measured, little by little.')}</p>
    <div class="bar"><i style="width:{pct}%"></i></div>
    <p class="hint">{s.seen} / {s.files} {t('file|files', s.files)}</p>
    <div class="grid">
      <div><b class:bad={s.off}><Count n={s.off} /></b><span>{t('out of time', s.off)}</span></div>
      <div><b class="good">{s.good}</b><span>{t('in time', s.good)}</span></div>
      <div><b>{s.unsure}</b><span>{t('too different to be sure')}</span></div>
    </div>
    {#each s.rows.slice(0, all ? 200 : 8) as x}
      <div class="r"><b>{x.title}</b><span class="w"><Flag lang={x.track.audio.lang} quebec={x.track.audio.quebec} /><Track cls={x.track.audio.cls} ch={x.track.audio.channels} /><em>{said(x.track)}</em></span></div>
    {/each}
    {#if s.rows.length > 8}<button class="small" onclick={() => (all = !all)}>{all ? t('Show less') : t('Show more')}</button>{/if}
  </div>
{/if}

<style>
  .bar { height: .6em; border-radius: 99px; background: #161616; overflow: hidden; } .bar i { display: block; height: 100%; background: var(--gold); }
  .grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: .6em; margin: .6em 0; }
  .grid div { display: grid; align-content: start; gap: .1em; padding: .6em .7em; border: 1px solid var(--line); border-radius: 10px; background: #0b0b0b; }
  .grid b { font-size: 1.5em; } .grid span { font-size: .8em; color: var(--dim); } .good { color: var(--ok); } .bad { color: var(--c-dl); }
  .r { display: grid; gap: .4em; padding: .6em 0; border-top: 1px solid var(--line); }
  .w { display: flex; flex-wrap: wrap; align-items: center; gap: .5em; } em { font-style: normal; color: var(--dim); font-variant-numeric: tabular-nums; }
</style>
