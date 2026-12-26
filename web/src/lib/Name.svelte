<script>
  // The name of a format, or the picture the owner chose for it.
  import { logoOf } from './logos.svelte.js';
  let { k, children } = $props();
  const logo = $derived(logoOf(k));
</script>

{#if logo}<img class="logo {logo.tone}" src={logo.src} alt={k} />{:else}{@render children()}{/if}

<style>
  /* what is drawn in light stands on black, and the contrary: a picture is read on any pill */
  .logo { display: block; height: 1.5em; width: auto; max-width: 9em; object-fit: contain; padding: .15em .5em; border-radius: 99px; background: #fff; margin: 0 -.45em; }
  .light { background: #000; }
</style>
