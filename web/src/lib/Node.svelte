<script>
  // One folding line of the unified page: a title, the figures that matter on the right (even when closed), and the
  // content underneath when opened. Lines can hold other lines.
  import { untrack } from 'svelte';
  import { slide } from 'svelte/transition';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';

  let { id = undefined, color = 'gray', icon = '', glyph = '', tint = '', under = '', alert = 0, title = '', sub = '', open = false, ontoggle = () => {}, nested = false, preview, line, aside, children } = $props();
  let opened = $state(0); // the figures climb again each time the part is opened
  let was = false;
  $effect.pre(() => { if (open && !was) untrack(() => opened++); was = open; });
  function key(e) {
    if (e.target !== e.currentTarget) return;
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); ontoggle(); }
  }
</script>

<section class="n" class:open class:nested class:theme={!!glyph} {id} data-c={color} style={tint ? `--cf:${tint};--c4:${tint}` : undefined}>
  <div class="hd" role="button" tabindex="0" aria-expanded={open} onclick={ontoggle} onkeydown={key}>
    {#if glyph}<span class="gl"><Icon name={glyph} size="1.6em" /></span>{:else if icon}<span class="ic" aria-hidden="true">{icon}</span>{/if}
    <span class="t">{title}{#if sub} <small>{sub}</small>{/if}{#if under}<span class="un">{under}</span>{/if}</span>
    {#if aside}<span class="as">{@render aside()}</span>{/if}
    {#if preview}<div class="pv">{#key opened}{@render preview()}{/key}</div>{/if}
    {#if alert}<b class="al" aria-hidden="true">{alert}</b>{/if}
    <span class="cv" aria-hidden="true">▾</span>
    {#if line}<div class="ln">{@render line()}</div>{/if}
  </div>
  {#if open}
    <div class="bd" transition:slide={{ duration: moves() ? 380 : 0 }}>{@render children?.()}</div>
  {/if}
</section>

<style>
  .n { border: 1px solid #1f1f1f; border-radius: 12px; background: #000; margin: 0 0 .5em; transition: border-color .3s, box-shadow .3s; }
  .n.nested { border-radius: 10px; border-color: #1a1a1a; margin: .5em 0 0; }
  .n.open { border-color: var(--c4); box-shadow: 0 0 12px -4px var(--c4); }
  .n.nested.open { box-shadow: none; }
  .hd { position: relative; display: flex; flex-wrap: wrap; align-items: center; gap: .4em .7em; padding: .6em .8em; cursor: pointer; }
  .hd:focus-visible { outline: 2px solid var(--cf); outline-offset: -2px; border-radius: 12px; }
  .al { flex: none; min-width: 1.7em; height: 1.7em; box-sizing: border-box; padding: 0 .4em; border-radius: 99px; background: #ffc93c; color: #000; display: grid; place-items: center; font-size: .85em; margin-right: 40px; }
  .as { margin-left: auto; font-variant-numeric: tabular-nums; white-space: nowrap; } .n:has(> .hd > .as) > .hd > .t { padding-right: 0; }
  .n:has(> .hd > .al) > .hd > .t { padding-right: 0; }
  .ic { color: var(--cf); font-size: 1.25em; width: 1.2em; text-align: center; }
  .t { font-weight: 600; white-space: nowrap; min-width: 0; }
  .gl { color: var(--cf); display: flex; } .un { display: block; font-weight: 400; font-size: .82em; color: var(--dim); overflow: hidden; text-overflow: ellipsis; }
  .theme { border-radius: 14px !important; } .theme > .hd { flex-wrap: nowrap; min-height: 3.9em; } .theme > .hd > .t { flex: 1; overflow: hidden; white-space: normal; } .theme .un { white-space: nowrap; } .theme > .hd > .cv { height: 100%; }
  .t small { margin-left: .5em; font-weight: 400; color: var(--dim); font-size: .8em; }
  /* always in the same corner, whatever the line holds: the finger only goes up and down */
  .cv { position: absolute; top: 0; right: 0; width: 48px; height: 46px; display: grid; place-items: center; color: #8a928f; font-size: 1.15em; }
  .open > .hd .cv { color: var(--cf); }
  :global(html.mv) .cv { transition: transform .35s cubic-bezier(.3, 1.6, .5, 1), color .3s; }
  .t { padding-right: 44px; }
  .open > .hd .cv { transform: rotate(180deg); }
  .pv, .ln { flex-basis: 100%; order: 3; display: flex; flex-wrap: wrap; gap: .4em; align-items: center; }
  .ln { color: var(--dim); font-size: .82em; gap: .5em; }
  /* what opens comes in one block after the other */
  :global(html.mv) .bd > :global(*) { animation: come .5s cubic-bezier(.2, .8, .2, 1) backwards; animation-delay: 420ms; }
  :global(html.mv) .bd > :global(:nth-child(1)) { animation-delay: 60ms; } :global(html.mv) .bd > :global(:nth-child(2)) { animation-delay: 160ms; }
  :global(html.mv) .bd > :global(:nth-child(3)) { animation-delay: 260ms; } :global(html.mv) .bd > :global(:nth-child(4)) { animation-delay: 340ms; }
  @keyframes come { from { opacity: 0; transform: translateX(-42px); } }
  .bd { padding: 0 .8em .8em; border-top: 1px solid #141414; padding-top: .7em; }
  @media (min-width: 900px) { .hd > .pv { flex: 1 1 0; flex-basis: 0; order: 0; flex-wrap: nowrap; min-width: 0; } .hd { padding-right: 3.4em; } }
</style>
