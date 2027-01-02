<script>
  // How far the library has come, one touch at a time: a closed line, then the films and the series with their bar, then
  // what each colour of the bar is made of.
  import { slide } from 'svelte/transition';
  import { api, every } from './api.js';
  import { t, dec, locale } from './i18n.svelte.js';
  import { moves } from './motion.js';
  import Chevron from './Chevron.svelte';

  let d = $state(null);
  let open = $state(false);
  let more = $state({}); // the films, the series: unfolded
  async function load() { try { d = await api('/api/headway', 'GET', undefined, 60000); } catch { /* keep what is shown */ } }
  $effect(() => { load(); return every(load, open ? 30000 : 120000); });

  const n = (v) => (v ?? 0).toLocaleString(locale());
  const KINDS = [
    ['rest', '#4ade80', 'Treated, at rest'], ['again', '#6b5518', 'To look at again'], ['now', '#5eead4', 'In progress'], ['never', '#6b757c', 'Never treated']];
  const two = $derived([['radarr', 'Movies'], ['sonarr', 'Series']].filter(([k]) => d?.apps?.[k]?.total).map(([k, name]) => {
    const h = d.apps[k], done = h.rest, p = (done / h.total) * 100;
    // (those treated in an earlier round and back in line are still to do: they are not counted as done)
    // a hundred only when nothing is left
    return { k, name, h, done, left: h.total - done, pct: dec(done < h.total ? Math.min(p, 99.9) : 100, p < 10 || p > 99 && p < 100 ? 1 : 0) + '\u00a0%' };
  }));
  const days = (x) => (x < 1 ? t('less than a day') : t('about {n} left').replace('{n}', `${n(Math.round(x))} ${t('day|days', Math.round(x))}`));
  const when = (x) => (x.h.after ? t(x.k === 'sonarr' ? 'after the movies' : 'after the series') : x.h.days ? days(x.h.days) : '');
  const hint = (k) => ({ rest: t('looked at again after {n} days').replace('{n}', n(d.rest_days)), again: t('treated once, and back in line'), now: '', never: t('what is really left to do') }[k]);
  const time = $derived({ duration: moves() ? 200 : 0 });
</script>

{#if two.length}
  <div class="hw">
    <button class="top" aria-expanded={open} onclick={() => (open = !open)}>
      <span><b>{t('Progress')}</b><small>{two.map((x) => `${t(x.name)} ${x.pct}`).join(' · ')}</small></span><Chevron {open} />
    </button>
    {#if open}
      <div transition:slide={time}>
        {#each two as x (x.k)}
          <div class="one">
            <button aria-expanded={!!more[x.k]} onclick={() => (more[x.k] = !more[x.k])}>
              <span class="hd"><span>{t(x.name)}</span><b>{x.pct}</b><i class:up={more[x.k]} aria-hidden="true">▾</i></span>
              <span class="br" aria-hidden="true">{#each KINDS as [k, c]}{#if k !== 'never' && x.h[k]}<i style="width:{(x.h[k] / x.h.total) * 100}%;background:{c}"></i>{/if}{/each}</span>
              <span class="tx">{x.k === 'sonarr' ? t('{a} episodes treated out of {b}').replace('{a}', n(x.done)).replace('{b}', n(x.h.total)) : t('{a} movies treated out of {b}').replace('{a}', n(x.done)).replace('{b}', n(x.h.total))}</span>
              <small>{[`${t('Left:')} ${n(x.left)}`, when(x)].filter(Boolean).join(' · ')}</small>
              {#if x.h.shows}<small>{t('{a} series complete out of {b}, {c} left').replace('{a}', n(x.h.shows_done)).replace('{b}', n(x.h.shows)).replace('{c}', n(x.h.shows - (x.h.shows_done ?? 0)))}</small>{/if}
            </button>
            {#if more[x.k]}
              <div class="ls" transition:slide={time}>
                {#each KINDS as [k, c, name]}<div class="ln"><u style="background:{c}"></u><span>{t(name)}{#if hint(k)}<small>{hint(k)}</small>{/if}</span><b>{n(x.h[k])}</b></div>{/each}
                {#if x.h.per_day}<div class="ln"><u></u><span>{t('Treated per day')}<small>{t('average of the last 7 days')}</small></span><b>{dec(x.h.per_day, x.h.per_day < 10 ? 1 : 0)}</b></div>{/if}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </div>
{/if}

<style>
  .hw { --c: #6cc4f5; border: 1px solid var(--c); border-radius: 14px; padding: .4em .9em .6em; margin-top: .7em; background: #000; }
  button { all: unset; box-sizing: border-box; width: 100%; cursor: pointer; -webkit-tap-highlight-color: transparent; } button:focus-visible { outline: 2px solid #6cc4f5; outline-offset: 2px; border-radius: 8px; }
  .top { display: flex; align-items: center; gap: .8em; min-height: 3em; } .top > span:first-child { flex: 1; min-width: 0; } .top b { font-weight: 600; }
  small { display: block; color: var(--dim); font-size: .85em; line-height: 1.4; overflow-wrap: anywhere; }
  .one { border: 1px solid #2a2a2a; border-radius: 12px; padding: .7em .85em; margin-top: .6em; }
  .hd { display: flex; align-items: baseline; gap: .5em; } .hd > span { flex: 1; font-weight: 600; } .hd b { font-size: 1.3em; font-weight: 600; font-variant-numeric: tabular-nums; } .hd i { font-style: normal; color: #8a928f; transition: transform .2s; } .up { transform: rotate(180deg); }
  .br { display: flex; height: 12px; margin: .45em 0 .5em; border-radius: 99px; overflow: hidden; background: #24292c; } .br i { height: 100%; min-width: 2px; } .tx { display: block; }
  :global(html.mv) .br i { transition: width .6s cubic-bezier(.2, .8, .2, 1); }
  .ls { margin-top: .6em; } .ln { display: flex; align-items: center; gap: .7em; min-height: 46px; border-top: 1px solid #1b1b1b; } .ln u { flex: none; width: 10px; height: 10px; border-radius: 50%; } .ln span { flex: 1; min-width: 0; line-height: 1.3; } .ln b { font-weight: 600; font-variant-numeric: tabular-nums; }
</style>
