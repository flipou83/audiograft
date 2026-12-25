<script>
  import { dec, unit } from './i18n.svelte.js';
  import Pills from './Pills.svelte';
  // A line of the library: its picture and its sounds, then what a change did to its size.
  let { cur = null, delta = null, extra = [] } = $props();
</script>

{#if cur}<Pills video={cur.video} share={cur.share} audio={cur.audio ?? []} />{/if}
{#each extra as [c, x]}<span class="chip" style="--cc:{c}">{x}</span>{/each}
{#if delta}<span class="chip" style="--cc:{delta < 0 ? 'var(--s-small)' : 'var(--s-big)'}">{(delta < 0 ? '−' : '+') + dec(Math.abs(delta) / 1e9, 1) + ' ' + unit('GB')}</span>{/if}

<style>
  .chip { background: var(--cc); color: #000; font-weight: 600; font-size: 11.5px; padding: 1px 9px; border-radius: 99px; white-space: nowrap; }
</style>
