<script>
  // One bar for the whole work on a film, cut into its steps: each is as wide as it usually takes long. Under it, the step
  // under way, what comes next, and the time that is left.
  import { t, colon } from './i18n.svelte.js';
  import Icon from './Icon.svelte';
  import { about } from './left.js';
  import { nameOf, colorOf } from './rail.js';
  let { rail, live = false, wait = '', fast = '', note = '' } = $props();
  const at = $derived(rail.steps[rail.at]);
  const next = $derived(rail.steps.slice(rail.at + 1));
  const all = $derived(rail.steps.reduce((s, x) => s + x.secs, 0));
  // (a very short step stays wide enough to be seen)
  const wide = (x) => Math.max(x.secs / all, 0.018);
</script>

<span class="rl">
  <span class="l1"><b class="pc">{Math.round(rail.pct)} %</b><span class="eta">{rail.eta ? about(rail.eta) : ''}</span>{#if rail.where && !wait}<span class="who" title={t('Computers')}><Icon name="cpu" size="1.15em" /><em>{rail.where}</em></span>{/if}</span>
  <span class="bar" role="img" aria-label="{Math.round(rail.pct)} %, {t('Step {a} of {b}').replace('{a}', rail.at + 1).replace('{b}', rail.steps.length)}">
    {#each rail.steps as s, i (s.id)}<i style="flex:{wide(s)} 1 0;--k:{colorOf(s)}" class:now={i === rail.at} title={t(nameOf(s))}><u class:live={live && i === rail.at && s.pct < 100} style="width:{i < rail.at ? 100 : s.pct}%"></u></i>{/each}
  </span>
  <span class="l2" style="--k:{colorOf(at)}"><b>{t('Step {a} of {b}').replace('{a}', rail.at + 1).replace('{b}', rail.steps.length)} · {t(nameOf(at))}</b><span>{wait ? '' : Math.round(at.pct) + ' %'}</span></span>
  <span class="l3"><span>{#if wait}<em>{wait}</em>{:else if next.length}{t('Then')}{colon}{next.slice(0, 2).map((s) => t(nameOf(s)).toLowerCase()).join(', ')}{next.length > 2 ? '…' : ''}{/if}</span><span class="f">{[wait ? '' : fast, note].filter(Boolean).join(' · ')}</span></span>
</span>

<style>
  .rl { display: block; margin-top: .8em; } .rl > span { display: flex; align-items: baseline; gap: .6em; }
  .pc { font-size: 1.5em; font-weight: 600; font-variant-numeric: tabular-nums; line-height: 1.2; } .eta { color: var(--text); font-variant-numeric: tabular-nums; }
  .who { margin-left: auto; min-width: 0; display: inline-flex; align-items: center; gap: .4em; color: #ff8fbd; font-size: .88em; border: 1px solid #7a3552; border-radius: 99px; padding: .05em .75em; }
  .who em { font-style: normal; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
  .rl > .bar { align-items: stretch; gap: 3px; height: 20px; margin: .45em 0 .5em; }
  .bar i { display: block; min-width: 4px; background: #1c1c1c; border-radius: 4px; overflow: hidden; } .bar i.now { box-shadow: 0 0 0 1px color-mix(in srgb, var(--k) 65%, #000); }
  .bar u { position: relative; display: block; height: 100%; background: var(--k); transition: width .9s ease; overflow: hidden; }
  .bar u.live::after { content: ''; position: absolute; inset: 0; background: linear-gradient(90deg, transparent, #ffffff70, transparent); transform: translateX(-100%); }
  :global(html.mv) .bar u.live::after { animation: pass 2.1s ease-in-out infinite; } @keyframes pass { to { transform: translateX(100%); } }
  .rl > .l2 { justify-content: space-between; } .l2 b { color: var(--k); font-weight: 600; min-width: 0; } .l2 span { font-weight: 600; font-variant-numeric: tabular-nums; white-space: nowrap; }
  .rl > .l3 { justify-content: space-between; color: var(--dim); font-size: .82em; line-height: 1.4; margin-top: .15em; } .l3 em { font-style: normal; color: var(--c-ready); } .l3 > span { min-width: 0; } .l3 .f { flex: none; white-space: nowrap; font-variant-numeric: tabular-nums; }
</style>
