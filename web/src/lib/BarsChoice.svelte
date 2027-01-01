<script>
  // How the columns of the History look: the same choices under the gear of the chart and in the card of the appearance.
  import { t, colon } from './i18n.svelte.js';
  import { looks, setLook, STEPS } from './looks.svelte.js';
  let { part = 'all' } = $props(); // step: how long a column lasts; rest: the other choices; all: both
  const long = (m) => (m < 60 ? m + ' min' : m < 1440 ? m / 60 + ' h' : `${m / 1440} ${t('day|days', m / 1440)}`);
  const at = $derived(STEPS.indexOf(looks.barStep));
  const go = (d) => setLook('barStep', STEPS[Math.max(0, Math.min(STEPS.length - 1, at + d))]);
</script>

{#if part !== 'rest'}
  <div class="st">
    <button disabled={at === 0} aria-label={t('Less time in each column')} onclick={() => go(-1)}>−</button>
    <span aria-live="polite">{t('1 column')} = <b>{long(looks.barStep)}</b></span>
    <button disabled={at === STEPS.length - 1} aria-label={t('More time in each column')} onclick={() => go(1)}>+</button>
  </div>
{/if}
{#if part !== 'step'}
  <h4>{t('Height of the columns')}</h4>
  <div class="o" role="group" aria-label={t('Height of the columns')}>
    {#each [['files', 'Number of files'], ['space', 'Space']] as [k, name]}<button class:on={looks.barBy === k} aria-pressed={looks.barBy === k} onclick={() => setLook('barBy', k)}>{t(name)}</button>{/each}
  </div>
  <label>{t('Width of the columns')}<input type="range" min="8" max="64" step="2" value={looks.barWidth} oninput={(e) => setLook('barWidth', +e.currentTarget.value)} /></label>
{/if}

<style>
  .st { flex: 1; display: flex; align-items: center; gap: .5em; } .st span { flex: 1; text-align: center; color: #bdbdbd; } .st b { color: #fff; font-weight: 600; }
  button { min-height: 44px; border: 1px solid #333; border-radius: 10px; background: #000; color: #bdbdbd; padding: 0 .9em; } .st button { width: 48px; padding: 0; font-size: 1.25em; }
  .on { background: #14506e; border-color: #3fb6ec; color: #fff; }
  h4 { margin: .9em 0 .35em; font-size: .88em; font-weight: 500; color: var(--dim); } .o { display: flex; flex-wrap: wrap; gap: .4em; }
  label { display: block; margin-top: .9em; font-size: .88em; color: var(--dim); } input { display: block; width: 100%; min-height: 36px; margin: 0; padding: 0; accent-color: #3fb6ec; }
</style>
