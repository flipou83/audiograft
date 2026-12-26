<script>
  // What a picture is, in one capsule: its size, its codec, its light. The deeper the red of the line, the better.
  // cells: [format, words]; touching one says what it is.
  import { warm, line } from './quality.js';
  let { cells = [], q = 0, extra = '' } = $props();
</script>

<span class="cap" style="--l:{line(warm(q))}">
  {#each cells as [k, word]}<span class="ce" data-why={k || undefined}>{word}</span>{/each}
  {#if extra}<span class="ce">{extra}</span>{/if}
</span>
