<script>
  // The number of channels of a sound, in its own small bubble beside the name or the logos of the format: 1.0, 2.0, 5.1, 7.1.
  // ink: the colour of the text around it; on: the colour behind it. The bubble takes the first and is cut in the second.
  import { layout } from './names.js';
  let { n = 0, ink = '#fff', on = '#000' } = $props();
</script>

{#if n}<span class="ch" style="background:{ink};color:{on}">{layout(n)}</span>{/if}

<style>
  .ch { flex: none; display: inline-flex; align-items: center; justify-content: center; min-width: 2.2em; height: 1.65em; box-sizing: border-box; padding: 0 .5em; border-radius: 99px;
    font-weight: 700; font-size: .92em; line-height: 1; font-variant-numeric: tabular-nums; white-space: nowrap; vertical-align: middle; }
</style>
