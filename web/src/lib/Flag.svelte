<script>
  // The flag of a language: round in a pill, a small rectangle beside a title. A language without one keeps its name.
  import { flagOf } from './flags.js';
  import { langName } from './names.js';
  import { t } from './i18n.svelte.js';
  let { lang = '', quebec = false, square = false, word = false } = $props();
  const img = $derived(flagOf(lang, quebec));
  const name = $derived(quebec ? t('French of Québec') : langName(lang));
</script>

{#if img}<i class="flag" class:square role="img" aria-label={name} title={name} style="background-image:{img}"></i>{/if}{#if name && (word || !img)}<span class="fw">{name}</span>{/if}

<style>
  .flag { display: inline-block; flex: none; width: 1.55em; height: 1.55em; border-radius: 99px; background-size: cover; background-position: center; vertical-align: -.38em; }
  .square { width: 1.5em; height: 1.1em; border-radius: 3px; vertical-align: -.12em; margin-right: .5em; }
  .fw { margin-left: .4em; }
</style>
