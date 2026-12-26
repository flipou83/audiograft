<script>
  // The language of the page: its flag, and each one under its own name, so that it can be found again from any other.
  import { i18n, LANGS, t } from './i18n.svelte.js';
  import { flagOf } from './flags.js';
</script>

<label class="lang" title={t('Language')}>
  <i style="background-image:{flagOf(i18n.lang)}" aria-hidden="true"></i>
  <select aria-label={t('Language')} value={i18n.lang} onchange={(e) => { i18n.lang = e.currentTarget.value; }}>
    {#each LANGS as [code, name]}<option value={code} lang={code}>{name}</option>{/each}
  </select>
</label>

<style>
  .lang { display: inline-flex; align-items: center; gap: .4em; padding-left: .5em; border: 1px solid transparent; border-radius: 99px; color: var(--dim); font-size: .85em; }
  .lang:hover, .lang:focus-within { border-color: var(--line); }
  i { flex: none; width: 1.5em; height: 1.1em; border-radius: 3px; background-size: cover; background-position: center; }
  /* only as wide as the name it shows, where the browser can do it */
  select { width: auto; field-sizing: content; border: 0; background: transparent; color: var(--dim); color-scheme: dark; padding: .3em .2em .3em 0; min-height: 36px; cursor: pointer; }
  @media (max-width: 899px) { /* the flag alone: touching it opens the list */
    .lang { position: relative; padding: 0; width: 44px; height: 40px; justify-content: center; } select { position: absolute; inset: 0; width: 100%; height: 100%; opacity: 0; font-size: 16px; }
  }
  option { background: #111; color: var(--text); }
</style>
