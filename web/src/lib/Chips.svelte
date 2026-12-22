<script>
  import { dec, unit } from './i18n.svelte.js';
  // Small filled bubbles, black text on the colour of the codec / language. Colours come from the legend (Settings > Colors).
  let { cur = null, delta = null, extra = [] } = $props();
  const A = { truehd: 'truehd', truehd_atmos: 'truehd', ddp: 'ddp', ddp_atmos: 'ddp', ac3: 'ac3', dtshd_ma: 'dtshd', dts_x: 'dtsx', dts: 'dts', flac: 'flac', aac: 'aac', opus: 'opus' };
  const AN = { truehd: 'TrueHD', truehd_atmos: 'TrueHD Atmos', ddp: 'DD+', ddp_atmos: 'DD+ Atmos', ac3: 'AC3', dtshd_ma: 'DTS-HD', dts_x: 'DTS:X', dts: 'DTS', flac: 'FLAC', aac: 'AAC', opus: 'Opus' };
  const V = { av1: 'av1', hevc: 'hevc', h265: 'hevc', h264: 'h264', avc: 'h264' };
  const L = { fra: 'fr', fre: 'fr', fr: 'fr', eng: 'en', en: 'en' };
  let items = $derived.by(() => {
    const out = [];
    const v = cur?.video?.codec;
    if (v) out.push([`var(--v-${V[v] ?? 'other'})`, v === 'hevc' || v === 'h265' ? 'HEVC' : v.toUpperCase()]);
    const seen = new Set();
    for (const a of cur?.audio ?? []) {
      if (a.cls && !seen.has(a.cls)) { seen.add(a.cls); out.push([`var(--a-${A[a.cls] ?? 'other'})`, AN[a.cls] ?? a.cls]); }
    }
    const lg = new Set();
    for (const a of cur?.audio ?? []) {
      const l = L[(a.lang ?? '').toLowerCase()] ?? (a.lang ?? '').slice(0, 3);
      if (l && l !== 'und' && !lg.has(l)) { lg.add(l); out.push([`var(--l-${l === 'fr' || l === 'en' ? l : 'other'})`, l]); }
    }
    for (const e of extra) out.push(e);
    if (delta != null && delta !== 0) {
      const g = dec((Math.abs(delta) / 1e9), 1);
      out.push([delta < 0 ? 'var(--s-small)' : 'var(--s-big)', (delta < 0 ? '−' : '+') + g + ' ' + unit('GB')]);
    }
    return out;
  });
</script>

{#each items as [c, x]}<span class="chip" style="--cc:{c}">{x}</span>{/each}

<style>
  .chip { background: var(--cc); color: #000; font-weight: 600; font-size: 11.5px; padding: 1px 9px; border-radius: 99px; white-space: nowrap; }
</style>
