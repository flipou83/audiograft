<script>
  // One place per format for a picture of the owner's own. Nothing is supplied: an empty place keeps the name.
  import { t, colon } from './i18n.svelte.js';
  import { logos, logoOf, isPair, filterOn, putLogo, dropLogo } from './logos.svelte.js';
  import { HDR, SOUND, codecName } from './names.js';
  import Icon from './Icon.svelte';
  const GROUPS = [
    ['Picture', [['2160p', '4K Ultra HD'], ['1080p', '1080p'], ['720p', '720p'], ...['dv_hdr10plus', 'dv', 'hdr10plus', 'hdr10', 'sdr'].map((k) => [k, HDR[k]]), ...['av1', 'hevc', 'h264'].map((k) => [k, codecName(k)])]],
    ['Sound', ['atmos', 'truehd', 'ddp', 'truehd_atmos', 'ddp_atmos', 'ac3', 'dts_x', 'dtshd_ma', 'dts', 'flac', 'aac', 'opus'].map((k) => [k, k === 'atmos' ? 'Dolby Atmos' : SOUND[k] ?? k])],
  ];
  let told = $state({});
  let busy = $state('');
  async function take(k, e) {
    const f = e.currentTarget.files?.[0];
    e.currentTarget.value = '';
    if (!f) return;
    busy = k;
    told[k] = '';
    try { await putLogo(k, f); } catch (x) { told[k] = String(x.message ?? x); }
    busy = '';
  }
</script>

<h3>{t('Logos')}</h3>
<p class="hint">{t('Put your own picture in place of a name: it is used at once, everywhere. Its background and its empty edges are taken out, and all get the same height. Atmos goes beside the sound it comes with. An empty place keeps the name.')}</p>
{#each GROUPS as [g, list]}
  <h4>{t(g)}</h4>
  <div class="gr">
    {#each list.filter(([k]) => !isPair(k) || logos.all[k]) as [k, name]}
      {@const logo = logoOf(k)}
      <div class="c" class:has={logo}>
        <label>
          <span class="n">{t('Logo')} {name}</span>
          <span class="b">{#if logo}<img src={logo.src} alt={name} style:filter={filterOn(logo, '#fff') || null} />{:else}<Icon name="photo-plus" />{busy === k ? '…' : t('Insert here')}{/if}</span>
          <input type="file" accept="image/*,.svg" aria-label="{t('Logo')} {name}" onchange={(e) => take(k, e)} />
        </label>
        {#if logo && !logo.drawn}<button aria-label="{t('Remove')}{colon}{name}" onclick={() => dropLogo(k)}><Icon name="x" size="1.1em" /></button>{/if}
        {#if told[k]}<span class="bad">{told[k]}</span>{/if}
      </div>
    {/each}
  </div>
{/each}

<style>
  h3 { margin: 1.4em 0 .2em; font-size: 1em; } h4 { margin: .8em 0 .4em; font-size: .85em; font-weight: 500; color: var(--dim); }
  .gr { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 9.6em), 1fr)); gap: .5em; }
  .c { position: relative; min-width: 0; } label { display: block; cursor: pointer; }
  .n { display: block; font-size: .8em; color: #bbb; margin-bottom: .3em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .b { display: flex; align-items: center; justify-content: center; gap: .4em; height: 52px; border: 1px dashed #4a4a4a; border-radius: 12px; font-size: .85em; color: #8fd3f5; }
  .has .b { border-style: solid; border-color: #333; background: #141414; }
  img { max-width: calc(100% - 92px); height: 30px; object-fit: contain; }
  input { position: absolute; inset: 0; width: 100%; height: 100%; opacity: 0; cursor: pointer; }
  button { all: unset; position: absolute; right: 0; bottom: 0; width: 44px; height: 52px; display: grid; place-items: center; cursor: pointer; color: #ff8fa0; z-index: 1; }
  .bad { font-size: .8em; }
</style>
