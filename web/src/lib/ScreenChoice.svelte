<script>
  // The size of the text and the density, and what the page has found out about this screen.
  import { t, colon } from './i18n.svelte.js';
  import { choice, choose, screen } from './screen.svelte.js';
  import BarsChoice from './BarsChoice.svelte';
  import { looks, setLook, ENTERS } from './looks.svelte.js';
  import { player } from './play.svelte.js';
  const SIZES = [['small', 'Small'], ['normal', 'Normal'], ['large', 'Large'], ['huge', 'Very large'], ['device', 'Like my device']];
  const show = player(1800);
  const apple = CSS.supports('font', '-apple-system-body') && navigator.maxTouchPoints > 0; // (only Apple's phones and tablets say it)
</script>

<div class="sc">
  <h3>{t('Size of the text')}</h3>
  <div class="o" role="group" aria-label={t('Size of the text')}>
    {#each SIZES.filter((x) => apple || x[0] !== 'device') as [k, name], i}
      <button class:on={choice.text === k} aria-pressed={choice.text === k} style="--z:{[0.8, 0.95, 1.1, 1.3, 1][i]}em" onclick={() => choose('text', k)}><b aria-hidden="true">A</b>{t(name)}</button>
    {/each}
  </div>
  <h3>{t('Spacing')}</h3>
  <div class="o" role="group" aria-label={t('Spacing')}>
    {#each [[false, 'Comfortable'], [true, 'Tight']] as [k, name]}
      <button class:on={choice.dense === k} aria-pressed={choice.dense === k} onclick={() => choose('dense', k)}>{t(name)}</button>
    {/each}
  </div>
  <h3>{t('How things arrive')}</h3>
  <p class="hint">{t('When a block is opened or its period changes. Touch one to see it.')}</p>
  <div class="o" role="group" aria-label={t('How things arrive')}>
    {#each ENTERS as [k, name]}<button class:on={looks.enter === k} aria-pressed={looks.enter === k} onclick={() => { setLook('enter', k); show.go(); }}>{t(name)}</button>{/each}
  </div>
  <div class="demo" class:play={show.on} aria-hidden="true">
    <div class="ba">{#each [14, 30, 22, 44, 36, 52, 28, 40, 18, 48] as h, i}<i class="up" style="height:{h}px;--i:{i * 2}"></i>{/each}</div>
    <div class="ch">{#each ['4K', 'HEVC', 'ATMOS', 'DTS'] as w, i}<span class="cap en" style="--l:#3fb6ec;--i:{i * 2}"><span class="ce">{w}</span></span>{/each}</div>
  </div>
  <h3>{t('End of the page')}</h3>
  <div class="o" role="group" aria-label={t('End of the page')}>
    {#each [[true, 'Elastic'], [false, 'Plain']] as [k, name]}<button class:on={looks.elastic === k} aria-pressed={looks.elastic === k} onclick={() => setLook('elastic', k)}>{t(name)}</button>{/each}
  </div>
  <h3>{t('Columns of the History')}</h3>
  <div class="bars"><BarsChoice /></div>
  <p class="hint">{t('This screen')}{colon}{screen.w} × {screen.h}{screen.dpr > 1 ? ` (×${+screen.dpr.toFixed(2)})` : ''} · {t(screen.tv ? 'television' : screen.touch ? 'finger' : 'mouse')}</p>
</div>

<style>
  .sc { min-width: 0; } .bars { max-width: 26em; margin-bottom: 1em; }
  h3 { font-size: .8em; color: var(--dim); font-weight: 500; margin: .2em 0 .4em; }
  .o { display: flex; flex-wrap: wrap; gap: .4em; margin-bottom: .8em; }
  button { display: inline-flex; align-items: center; gap: .45em; border-radius: 99px; background: #000; color: var(--dim); padding: .3em .85em; }
  button b { font-size: var(--z); font-weight: 600; }
  .demo { display: flex; flex-wrap: wrap; align-items: flex-end; gap: .6em 1em; margin: .2em 0 1.1em; } .ba { display: flex; align-items: flex-end; gap: 4px; height: 54px; } .ba i { width: 12px; border-radius: 4px 4px 0 0; background: #4ade80; } .ch { display: flex; flex-wrap: wrap; gap: 5px; }
  .on { border-color: var(--gold); color: var(--gold2); }
</style>
