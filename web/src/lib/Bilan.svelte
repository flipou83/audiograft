<script>
  // The totals of what Audiograft has done: files treated, space won or lost, what changed per codec, what was added.
  import { inkOn } from './quality.js';
  import Count from './Count.svelte';
  import { api, every } from './api.js';
  import { t, colon, locale } from './i18n.svelte.js';
  import { size, codecName, familyName, familyTone, videoTone } from './names.js';
  const moved = (k) => k.split(/ ?(?:→|->) ?/).map(codecName).join(' → ');

  let { compact = false, onopen = () => {} } = $props();
  let s = $state(null);
  let period = $state('day');

  async function load() {
    try { s = await api('/api/summary?period=' + period + '&tz=' + new Date().getTimezoneOffset(), 'GET', undefined, 30000); } catch { /* keep what is shown */ }
  }
  const label = (ts) => {
    const d = new Date(ts * 1000);
    if (period === 'hour') return d.toLocaleString(locale(), { day: 'numeric', month: 'short', hour: '2-digit' }) ;
    if (period === 'week') return t('Week of') + ' ' + d.toLocaleDateString(locale(), { day: 'numeric', month: 'short' });
    return d.toLocaleDateString(locale(), { weekday: 'short', day: 'numeric', month: 'short' });
  };
  $effect(() => {
    void period;
    load();
    return every(load, compact ? 60000 : 30000);
  });

  const go = size;
  let net = $derived(s ? s.size_after - s.size_before : 0);
  const rows = (o) => Object.entries(o ?? {}).sort((a, b) => b[1] - a[1]);
  let libTotal = $derived(Object.values(s?.library ?? {}).reduce((a, b) => a + b, 0));
</script>

{#if s && compact}
  <button class="pill gold chip" onclick={onopen} title={t('Open the summary')}>
    {s.changed} {t('treated', s.changed)} · {net <= 0 ? '−' : '+'}{go(net)}
  </button>
{:else if s}
  <div class="card bilan">
    <h2>{t('Results so far')}</h2>
    <div class="grid">
      <div class="big"><b><Count n={s.changed} /></b><span>{t('file changed|files changed', s.changed)}</span></div>
      <div class="big"><b><Count n={s.nothing} /></b><span>{t('already the best')}</span></div>
      <div class="big"><b class:bad={s.failed > 0}><Count n={s.failed} /></b><span>{t('failed attempt|failed attempts', s.failed)}</span></div>
      <div class="big"><b class:good={net <= 0} class:bad={net > 0}>{net <= 0 ? '−' : '+'}<Count n={Math.abs(net)} show={go} /></b><span>{t('space, net')}</span></div>
    </div>
    <p class="hint">
      {t('Space freed')}{colon}{go(s.gained)} · {t('Space added')}{colon}{go(s.lost)}
      {#if s.score_n} · {t('Score gained')}{colon}{s.score_gain >= 0 ? '+' : ''}{s.score_gain} {t('point over|points over', s.score_gain)} {s.score_n} {t('file|files', s.score_n)}{/if}
    </p>

    <div class="lab">{t('Over time')}</div>
    <div class="row seg">
      {#each [['hour', 'Per hour'], ['day', 'Per day'], ['week', 'Per week']] as [k, l]}
        <button class="small" class:active={period === k} onclick={() => (period = k)}>{t(l)}</button>
      {/each}
    </div>
    {#each s.series ?? [] as b}
      <div class="per"><span class="k2">{label(b.t)}</span><span>{b.n} {t('file|files', b.n)}</span><span class:good={b.net <= 0} class:bad={b.net > 0}>{b.net <= 0 ? '−' : '+'}{go(b.net)}</span><span class="hint">{b.audio ? '+' + b.audio + ' ' + t('audio') : ''}</span></div>
    {/each}
    {#if !(s.series ?? []).length}<p class="hint">{t('Nothing here yet.')}</p>{/if}

    {#if rows(s.moved).length}
      <div class="lab">{t('Video codec changes')}</div>
      <div class="chips">{#each rows(s.moved) as [k, n]}<span class="chip2">{moved(k)} <b>×{n}</b></span>{/each}</div>
    {/if}
    {#if rows(s.audio_added).length}
      <div class="lab">{t('Audio tracks added')} ({rows(s.audio_added).reduce((a, [, n]) => a + n, 0)})</div>
      <div class="chips">{#each rows(s.audio_added) as [k, n]}<span class="fam" style="--cc:{familyTone(k)};color:{inkOn(familyTone(k))}">{k === 'other' ? t('other') : familyName(k)} +{n}</span>{/each}
        {#if s.audio_removed}<span class="chip2 del">{t('removed', s.audio_removed)} <b>−{s.audio_removed}</b></span>{/if}</div>
    {/if}
    {#if rows(s.library).length}
      <div class="lab">{t('Your library by video codec')} ({libTotal})</div>
      {#each rows(s.library) as [k, n]}
        <div class="line"><span class="k">{codecName(k)}</span><div class="bar"><i style="background:{videoTone(k)};width:{Math.round((100 * n) / libTotal)}%"></i></div><span class="hint n">{n} · {Math.round((100 * n) / libTotal)} %</span></div>
      {/each}
    {/if}
  </div>
{/if}

<style>
  .seg { display: flex; gap: .4em; margin-bottom: .4em; } .seg .active { border-color: var(--gold); color: var(--gold2); }
  .per { display: grid; grid-template-columns: minmax(0, 1.5fr) minmax(0, 1.2fr) minmax(0, 1.2fr) minmax(0, 1fr); gap: .5em; white-space: nowrap; align-items: baseline; padding: .25em 0; border-bottom: 1px solid var(--line); font-size: .9em; }
  .k2 { color: var(--dim); }
  .chip { cursor: pointer; }
  .grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: .6em; margin: .6em 0; }
  @media (max-width: 700px) { .grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
  .fam { background: var(--cc); color: #000; font-weight: 600; font-size: .8em; padding: .1em .8em; border-radius: 99px; }
  .big { display: grid; gap: .1em; padding: .6em .8em; border: 1px solid var(--line); border-radius: 10px; background: #0b0b0b; }
  .big b { font-size: 1.5em; } .big span { font-size: .8em; color: var(--dim); }
  .good { color: var(--ok); } .bad { color: var(--bad); }
  .lab { font-size: .75em; color: var(--dim); margin: .9em 0 .3em; text-transform: uppercase; letter-spacing: .04em; }
  .chips { display: flex; flex-wrap: wrap; gap: .35em; }
  .chip2 { font-size: .85em; padding: .1em .65em; border-radius: 99px; border: 1px solid #333; background: #111; }
  .chip2.del { color: var(--bad); border-color: #7a2f28; }
  .line { display: grid; grid-template-columns: 5em 1fr auto; gap: .6em; align-items: center; margin: .25em 0; }
  .bar { height: .6em; border-radius: 99px; background: #161616; overflow: hidden; }
  .bar i { display: block; height: 100%; background: var(--gold); }
</style>
