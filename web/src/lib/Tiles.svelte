<script>
  // Ready-made choices as tiles: a name, what it does, and which one is worn now ("Made to measure" when none is).
  import { t } from './i18n.svelte.js';
  let { list, now, pick } = $props(); // list: [id, name, small line]
</script>

<div class="tl" role="group">
  {#each list as [id, name, hint]}<button class:on={now === id} aria-pressed={now === id} onclick={() => pick(id)}><b>{t(name)}</b><small>{t(hint)}</small></button>{/each}
  {#if now === ''}<span class="me">{t('Made to measure')}</span>{/if}
</div>

<style>
  .tl { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 9.4em), 1fr)); gap: .5em; padding: .2em .8em 1em; }
  button { all: unset; box-sizing: border-box; cursor: pointer; min-height: 62px; border: 1px solid #333; border-radius: 12px; padding: .55em .75em; background: #0d0d0d; -webkit-tap-highlight-color: transparent; }
  button:focus-visible { outline: 2px solid #6cc4f5; outline-offset: 2px; }
  b { display: block; font-weight: 600; font-size: .95em; line-height: 1.25; } small { display: block; color: #a5a5a5; font-size: .8em; line-height: 1.35; margin-top: .15em; }
  .on { border-color: #1e9bf0; background: #06202f; } .on small { color: #b9dcf5; }
  .me { display: grid; place-items: center; min-height: 62px; border: 1px dashed #555; border-radius: 12px; color: #a5a5a5; font-size: .9em; }
</style>
