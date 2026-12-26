<script>
  // One sound track: its name in white then the channels. The deeper the blue of the line, the
  // better the sound.
  import { SHORTLY, layout } from './names.js';
  import { cold, soundQ, line } from './quality.js';
  let { cls, ch = 0, extra = '', tint = null } = $props();
  const WORDS = { truehd_atmos: ['TRUEHD', 'ATMOS'], ddp_atmos: ['DD+', 'ATMOS'], truehd: ['TRUEHD'], ddp: ['DD+'], ac3: ['DD'], atmos: ['ATMOS'], opus: ['OPUS'], dts: ['DTS'], dts_x: ['DTS', 'X'], dtshd_ma: ['DTS', 'HD MA'], dtshd_hra: ['DTS', 'HD HR'] };
  const words = $derived(WORDS[cls] ?? [SHORTLY[cls] ?? cls]);
  const c = $derived(tint ?? line(cold(soundQ(cls, ch))));
</script>

<span class="cap" style="--l:{c}">
  {#each words as w}<span class="ce" class:big={w === 'X'}>{w}</span>{/each}
  {#if ch}<span class="ce">{layout(ch)}</span>{/if}
  {#if extra}<span class="ce">{extra}</span>{/if}
</span>

<style>
  .big { font-size: 20px; padding: 0 .4em; } /* one letter alone is lost at the size of the others */
</style>
