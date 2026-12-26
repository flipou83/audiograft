<script>
  import { t } from './i18n.svelte.js';
  import { LEGEND, setColor, resetColors } from './colors.js';
  import { warm, cold } from './quality.js';
  import { wish, setMotion, deviceIsCalm } from './motion.js';
  let rev = $state(0);
  let mo = $state(wish());
  const val = (k) => { rev; return getComputedStyle(document.documentElement).getPropertyValue(k).trim(); };
</script>

<div class="card">
  <h2>{t('Colours')}</h2>
  <h3>{t('Quality')}</h3>
  {#each [[warm, 'Picture', ['H.264 720p', '4K AV1 Dolby Vision']], [cold, 'Sound', ['Opus, MP3', 'TrueHD Atmos']]] as [f, name, ends]}
    <div class="scale" aria-hidden="true">{#each Array(12) as _, i}<i style="background:{f(i / 11).bg}"></i>{/each}</div>
    <div class="ends"><span>{ends[0]}</span><b>{t(name)}</b><span>{ends[1]}</span></div>
  {/each}
  <p class="hint">{t('The deeper the colour, the better. The colour of the bit rate counts its share of the Remux and the codec: AV1 needs less than HEVC, which needs less than H.264. The colour of a sound counts its format and its channels: 7.1 is worth more than 5.1, stereo or mono.')}</p>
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
  .scale { display: flex; border-radius: 8px; overflow: hidden; } .scale i { flex: 1; height: 20px; }
  .ends { display: flex; justify-content: space-between; gap: .6em; font-size: .8em; color: var(--dim); margin: .25em 0 .8em; } .ends b { color: var(--text); font-weight: 600; }
  .mo { margin-bottom: 1em; }
  .g { display: grid; grid-template-columns: repeat(auto-fit, minmax(230px, 1fr)); gap: 1em; margin-bottom: .8em; }
  h3 { font-size: .75em; color: var(--dim); font-weight: 500; text-transform: uppercase; letter-spacing: .05em; margin: 0 0 .4em; }
  label { display: flex; align-items: center; gap: .6em; margin: .3em 0; }
  input[type='color'] { width: 28px; height: 28px; padding: 0; border: 0; background: none; cursor: pointer; }
</style>
