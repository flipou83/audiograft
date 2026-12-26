<script>
  // A small outlined bubble on a closed line: a figure and what it counts.
  // vals: three figures (hour, day, week): the bubble then turns between them by itself, and a tap moves it on.
  import { t } from './i18n.svelte.js';
  import Count from './Count.svelte';
  import { per, PERIODS } from './live.svelte.js';

  let { value = '', label = '', tone = '', vals = null } = $props();
  const L = { hour: 'hour', day: 'day', week: 'week' };
  function next(e) { e.stopPropagation(); per.idx = (per.idx + 1) % 3; }
</script>

{#if vals}
  <span class="p per" role="button" tabindex="0" aria-label={t('Change the period')} onclick={next}
    onkeydown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); next(e); } }}>
    {#key per.idx + ':' + vals[per.idx]}<b class="flash">{vals[per.idx]}</b>{/key}
    <em>{t(label, Number(vals[per.idx]))} / {t(L[PERIODS[per.idx]])}</em>
  </span>
{:else}
  <span class="p {tone}"><b>{#if typeof value === 'number'}<Count n={value} />{:else}{value}{/if}</b><em>{t(label, typeof value === 'number' ? value : null)}</em></span>
{/if}

<style>
  .p { display: inline-flex; align-items: baseline; gap: .4em; border: 1px solid var(--c4, #333); border-radius: 10px; padding: .15em .6em; background: #000; white-space: nowrap; min-width: 0; }
  b { font-variant-numeric: tabular-nums; font-weight: 600; color: var(--cf, var(--text)); font-size: 1.05em; }
  em { font-style: normal; font-size: .78em; color: var(--dim); }
  .per { cursor: pointer; }
  .g { border-color: #3b6d11; } .g b { color: #97c459; }
  .y { border-color: #854f0b; } .y b { color: #ef9f27; }
  .q { border-color: #333; } .q b { color: var(--dim); }
  .r { border-color: #a32d2d; } .r b { color: #f09595; }
  :global(html.mv) .flash { animation: fl .5s; }
  @keyframes fl { from { opacity: 0; transform: translateY(4px); } to { opacity: 1; transform: none; } }
</style>
