<script>
  // The name of a format, or the picture the owner chose for it; two of them for a pair (TrueHD and Atmos).
  // ink: the colour of the text there ('#000' on a light pill, '#fff' on a dark one).
  import { logoOf, partsOf, filterOn } from './logos.svelte.js';
  import { SHORTLY, HDR } from './names.js';
  let { k, ink = '#fff', children } = $props();
  const parts = $derived(partsOf(k));
  const word = (x) => (x === 'atmos' ? 'Atmos' : SHORTLY[x] ?? HDR[x] ?? x);
</script>

{#if parts}<span class="ls">{#each parts as p}{@const l = logoOf(p)}{#if l}<img class="logo" src={l.src} alt={word(p)} style:filter={filterOn(l, ink) || null} />{:else}<span>{word(p)}</span>{/if}{/each}</span>{:else}{@render children()}{/if}

<style>
  .ls { display: inline-flex; align-items: center; gap: .55em; vertical-align: middle; min-width: 0; }
  /* side by side in a narrow place, they get smaller rather than run over */
  .logo { display: block; height: 1.3em; width: auto; max-width: min(8em, 100%); min-width: 0; flex: 0 1 auto; object-fit: contain; }
</style>
