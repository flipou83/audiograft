<script>
  import { t } from './i18n.svelte.js';
  import { LEGEND, setColor, resetColors } from './colors.js';
  import { wish, setMotion, deviceIsCalm } from './motion.js';
  let rev = $state(0);
  let mo = $state(wish());
  const val = (k) => { rev; return getComputedStyle(document.documentElement).getPropertyValue(k).trim(); };
</script>

<div class="card">
  <h2>{t('Colours')}</h2>
  <p class="hint">{t('One colour per step, codec, language and size change, used everywhere in the interface.')}</p>
  <div class="g">
    {#each LEGEND as [title, items]}
      <div>
        <h3>{t(title)}</h3>
        {#each items as [k, name]}
          <label><input type="color" value={val(k)} oninput={(e) => setColor(k, e.currentTarget.value)} /> {t(name)}</label>
        {/each}
      </div>
    {/each}
  </div>
  <h3>{t('Animations')}</h3>
  <div class="row mo">{#each [['auto', 'As the device asks'], ['on', 'Always'], ['off', 'Never']] as [k, name]}<button class:primary={mo === k} aria-pressed={mo === k} onclick={() => { mo = k; setMotion(k); }}>{t(name)}</button>{/each}</div>
  {#if mo === 'auto' && deviceIsCalm()}<p class="hint">{t('This device asks for less motion: nothing moves for now. Choose “Always” to see the animations.')}</p>{/if}
  <div class="row"><button onclick={() => { resetColors(); rev++; }}>{t('Default colours')}</button></div>
</div>

<style>
  .mo { margin-bottom: 1em; }
  .g { display: grid; grid-template-columns: repeat(auto-fit, minmax(230px, 1fr)); gap: 1em; margin-bottom: .8em; }
  h3 { font-size: .75em; color: var(--dim); font-weight: 500; text-transform: uppercase; letter-spacing: .05em; margin: 0 0 .4em; }
  label { display: flex; align-items: center; gap: .6em; margin: .3em 0; }
  input[type='color'] { width: 28px; height: 28px; padding: 0; border: 0; background: none; cursor: pointer; }
</style>
