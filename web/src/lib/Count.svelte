<script>
  // A figure that climbs to its value when it appears, then slides from the old one to the new one.
  import { untrack } from 'svelte';
  import { locale } from './i18n.svelte.js';
  import { moves } from './motion.js';

  let { n = 0, show = (v) => Math.round(v).toLocaleString(locale()) } = $props();
  let now = $state(untrack(() => (moves() ? 0 : n)));
  $effect(() => {
    const to = Number(n) || 0;
    const from = untrack(() => now);
    if (from === to) return;
    if (!moves() || document.hidden) { now = to; return; }
    const t0 = performance.now();
    let id = requestAnimationFrame(function step(at) {
      const k = Math.min(1, Math.max(0, (at - t0) / 1100));
      now = k === 1 ? to : from + (to - from) * (1 - (1 - k) ** 3);
      if (k < 1) id = requestAnimationFrame(step);
    });
    return () => cancelAnimationFrame(id);
  });
</script>

{show(now)}
