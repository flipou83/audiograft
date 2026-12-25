<script>
  import { ICONS } from './icons.js';
  let { name, size = '1.35em' } = $props();
</script>

<i class="ico" style="--w:{size}" aria-hidden="true">{@html ICONS[name] ?? ''}</i>

<style>
  .ico { display: inline-flex; flex: none; width: var(--w); height: var(--w); vertical-align: -.3em; }
  .ico :global(svg) { width: 100%; height: 100%; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
</style>
