<script>
  // The language of the page: each one under its own name, so that it can be found again from any other.
  import { i18n, LANGS, t } from './i18n.svelte.js';
</script>

<label class="lang" title={t('Language')}>
  <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><g fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="12" cy="12" r="9" /><path d="M3 12h18M12 3c3 2.7 3.8 5.6 3.8 9s-.8 6.3-3.8 9c-3-2.700-3.8-5.600-3.8-9s.8-6.300 3.800-9z" /></g></svg>
  <select aria-label={t('Language')} value={i18n.lang} onchange={(e) => { i18n.lang = e.currentTarget.value; }}>
    {#each LANGS as [code, name]}<option value={code} lang={code}>{name}</option>{/each}
  </select>
</label>

<style>
  .lang { display: inline-flex; align-items: center; gap: .4em; border: 1px solid var(--line); border-radius: 8px; padding-left: .6em; background: var(--panel2); color: var(--dim); }
  .lang:hover, .lang:focus-within { border-color: var(--gold); }
  select { width: auto; border: 0; background: var(--panel2); color: var(--text); color-scheme: dark; padding: .45em .5em .45em 0; min-height: 36px; cursor: pointer; }
</style>
