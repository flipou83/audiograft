<script>
  // One folding line of the unified page: a title, the figures that matter on the right (even when closed), and the
  // content underneath when opened. Lines can hold other lines.
  import { slide } from 'svelte/transition';

  let { id = '', color = 'gray', icon = '', title = '', sub = '', open = false, ontoggle = () => {}, nested = false, preview, line, children } = $props();
  function key(e) {
    if (e.target !== e.currentTarget) return;
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); ontoggle(); }
  }
</script>

<section class="n" class:open class:nested {id} data-c={color}>
  <div class="hd" role="button" tabindex="0" aria-expanded={open} onclick={ontoggle} onkeydown={key}>
    {#if icon}<span class="ic" aria-hidden="true">{icon}</span>{/if}
    <span class="t">{title}{#if sub} <small>{sub}</small>{/if}</span>
    {#if preview}<div class="pv">{@render preview()}</div>{/if}
    <span class="sp"></span>
    <span class="cv" aria-hidden="true">▾</span>
    {#if line}<div class="ln">{@render line()}</div>{/if}
  </div>
  {#if open}
    <div class="bd" transition:slide={{ duration: 250 }}>{@render children?.()}</div>
  {/if}
</section>

<style>
  .n { border: 1px solid #1f1f1f; border-radius: 12px; background: #000; margin: 0 0 .5em; transition: border-color .3s, box-shadow .3s; }
  .n.nested { border-radius: 10px; border-color: #1a1a1a; margin: .5em 0 0; }
  .n.open { border-color: var(--c4); box-shadow: 0 0 12px -4px var(--c4); }
  .n.nested.open { box-shadow: none; }
  .hd { display: flex; flex-wrap: wrap; align-items: center; gap: .4em .7em; padding: .6em .8em; cursor: pointer; }
  .hd:focus-visible { outline: 2px solid var(--cf); outline-offset: -2px; border-radius: 12px; }
  .ic { color: var(--cf); font-size: 1.25em; width: 1.2em; text-align: center; }
  .t { font-weight: 600; white-space: nowrap; }
  .t small { margin-left: .5em; font-weight: 400; color: var(--dim); font-size: .8em; }
  .sp { flex: 1; }
  .cv { color: #6b6b6b; transition: transform .25s; }
  .open > .hd .cv { transform: rotate(180deg); }
  .pv, .ln { flex-basis: 100%; order: 3; display: flex; flex-wrap: wrap; gap: .4em; align-items: center; }
  .ln { color: var(--dim); font-size: .82em; gap: .5em; }
  .bd { padding: 0 .8em .8em; border-top: 1px solid #141414; padding-top: .7em; }
  @media (min-width: 900px) { .hd > .pv { flex: 1 1 0; flex-basis: 0; order: 0; flex-wrap: nowrap; min-width: 0; } .sp { display: none; } }
</style>
