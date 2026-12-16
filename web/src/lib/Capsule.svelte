<script>
  // The capsule of a file: four segments (Preparation, Prepared, Download, Assembly) that fill with the colour of their
  // step. The number is white on black and turns black on the colour. A finished step shows how long it took; the last
  // bubble is the total time.
  import { t } from './i18n.svelte.js';
  // phase: 0..3 = the step under way, 4 = all done. failed: the step under way ended in error.
  let { row, phase = 0, failed = false, mini = false, big = false, names = false, approve = false } = $props();
  const NAMES = ['Preparation', 'Prepared', 'Download', 'Assembly'];
  const KEYS = ['prepare', 'ready', 'download', 'assemble'];
  function fmt(s) {
    s = Math.round(s ?? 0);
    if (s < 60) return s + ' s';
    if (s < 3600) return Math.floor(s / 60) + ' min ' + String(s % 60).padStart(2, '0');
    return Math.floor(s / 3600) + ' h ' + String(Math.floor((s % 3600) / 60)).padStart(2, '0');
  }
  let now = $state(Date.now() / 1000);
  $effect(() => {
    const id = setInterval(() => (now = Date.now() / 1000), 1000);
    return () => clearInterval(id);
  });
  let segs = $derived.by(() => {
    const times = row?.times ?? {};
    const p = Math.max(0, Math.min(100, Math.round(row?.progress ?? 0)));
    return KEYS.map((k, i) => {
      if (i < phase) return { st: 'done', p: 100, txt: times[k] != null ? fmt(times[k]) : '✓' };
      if (i === phase) {
        if (failed) return { st: 'err', p: Math.max(p, 4), txt: '✗ ' + (p ? p + ' %' : '') };
        if (k === 'ready') return { st: 'run', p: 100, txt: times.ready_at ? fmt(now - times.ready_at) : '…' };
        if (k === 'assemble' && approve) return { st: 'run', p: 100, txt: t('to approve') };
        return { st: 'run', p, txt: p + ' %' };
      }
      return { st: 'wait', p: 0, txt: '' };
    });
  });
  let total = $derived.by(() => {
    const times = row?.times ?? {};
    let sum = 0;
    KEYS.forEach((k, i) => { if (i < phase) sum += times[k] ?? 0; });
    if (phase < 4 && !failed) {
      const k = KEYS[phase];
      if (k === 'ready' && times.ready_at) sum += now - times.ready_at;
    }
    return sum > 0 ? fmt(sum) : '';
  });
</script>

<div class="cap" class:mini class:big>
  {#each segs as s, i}
    <div class="seg s{i + 1} {s.st}" style="--p:{s.p}%">
      {#each [0, 1] as layer}
        <div class="l" class:f={layer === 1}>{#if names && !mini}<b>{t(NAMES[i])}</b>{/if}<span>{s.txt || '–'}</span></div>
      {/each}
    </div>
  {/each}
  <div class="tot" title={t('Total time of this file')}>{total ? 'Σ ' + total : 'Σ –'}</div>
</div>

<style>
  .cap { display: flex; gap: 3px; padding: 3px; border: 1px solid #242424; border-radius: 99px; min-width: 0; background: #000; }
  .seg { position: relative; flex: 1; height: 26px; border-radius: 99px; background: #0d0d0d; overflow: hidden; color: #fff; min-width: 0; }
  .seg.wait { color: #555c59; background: #0a0a0a; }
  .l { position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; font-size: 11.5px; font-weight: 600; white-space: nowrap; gap: 5px; padding: 0 6px; }
  .l b { font-weight: 500; opacity: .85; }
  .f { background: var(--c); color: #000; clip-path: inset(0 calc(100% - var(--p, 0%)) 0 0); transition: clip-path .8s linear; }
  .seg.wait .f { display: none; }
  .seg.done .f { clip-path: none; }
  .s1 { --c: var(--c-prep); } .s2 { --c: var(--c-ready); } .s3 { --c: var(--c-dl); } .s4 { --c: var(--c-asm); }
  .seg.err { --c: var(--c-err); }
  .tot { flex: .8; height: 26px; border-radius: 99px; border: 1px solid color-mix(in srgb, var(--c-done) 40%, #000); color: var(--c-done); display: flex; align-items: center; justify-content: center; font-size: 11.5px; font-weight: 600; white-space: nowrap; padding: 0 8px; }
  .mini .seg, .mini .tot { height: 17px; } .mini .l, .mini .tot { font-size: 10px; padding: 0 3px; }
  .big .seg, .big .tot { height: 38px; } .big .l, .big .tot { font-size: 13px; }
</style>
