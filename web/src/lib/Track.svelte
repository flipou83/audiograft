<script>
  // One sound track, always drawn the same way: a black capsule, its name in white, large (or its logo), every one in a place of
  // the same size, then the channels. Only the line around it has a colour: the deeper the blue, the better the sound.
  import { logoOf, partsOf, WITH, WORDS } from './logos.svelte.js';
  import { SHORTLY, layout } from './names.js';
  import { cold, soundQ, line } from './quality.js';
  let { cls, ch = 0, extra = '', tint = null } = $props();
  const beside = $derived(WITH[cls] && logoOf(WITH[cls][0]) && (cls !== 'dts_x' || !logoOf(cls)) ? WITH[cls] : null);
  const parts = $derived(beside ? [beside[0]] : WORDS[cls] ? null : partsOf(cls));
  const word = (x) => (x === 'atmos' ? 'Atmos' : SHORTLY[x] ?? x);
  const c = $derived(tint ?? line(cold(soundQ(cls, ch))));
</script>

<span class="tr" style="--l:{c}">
  {#if parts}{#each parts as p}{@const l = logoOf(p)}<span class="ce" class:lg={l && !beside} class:be={beside}>{#if l}<img src={l.white ?? l.src} alt={word(p)} />{:else}{word(p)}{/if}{#if beside}<em>{beside[1]}</em>{/if}</span>{/each}{:else}{#each WORDS[cls] ?? [word(cls)] as w}<span class="ce">{w}</span>{/each}{/if}
  {#if ch}<span class="ce nb">{layout(ch)}</span>{/if}
  {#if extra}<span class="ce nb">{extra}</span>{/if}
</span>

<style>
  /* a free typeface (SIL Open Font License, see fonts/) whose square letters look like those of the sound logos */
  @font-face { font-family: Saira; font-weight: 700; font-display: swap; src: url('../fonts/saira-700.woff2') format('woff2'); }
  .tr { display: inline-flex; flex: 0 1 auto; align-items: stretch; height: 28px; min-width: 0; max-width: 100%; box-sizing: border-box; border: 1.5px solid var(--l); border-radius: 9px; background: #0c0c0c; color: #fff; font: 700 14px/1 Saira, Inter, sans-serif; letter-spacing: .02em; vertical-align: middle; overflow: hidden; }
  .ce { display: grid; place-items: center; min-width: 0; padding: 0 .6em; white-space: nowrap; font-variant-numeric: tabular-nums; }
  .ce + .ce { border-left: 1px solid color-mix(in srgb, var(--l) 50%, #000); }
  .lg { flex: 0 1 68px; width: 68px; padding: 0 5px; box-sizing: border-box; } .nb { flex: none; min-width: 34px; padding: 0 .5em; box-sizing: border-box; }
  img { display: block; max-width: 100%; max-height: 17px; min-width: 0; object-fit: contain; }
  .be { display: flex; align-items: center; gap: .45em; padding: 0 8px; } .be em { font-style: normal; font-size: 14px; }
  @media (max-width: 360px) { .lg { flex-basis: 58px; } }
</style>
