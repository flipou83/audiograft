<script>
  // The picture before and after, one line for each thing that changes, and always the bit rate. was, now: {codec, res, hdr, kbps}
  import Shot from './Shot.svelte';
  import { codecQ, sizeQ, hdrQ, rateQ } from './quality.js';
  import { codecName, HDR, LIGHTS, mbps } from './names.js';
  import { t } from './i18n.svelte.js';
  let { was = {}, now = {} } = $props();
  const res = (r) => (r === '2160p' ? '4K' : r);
  const light = (h) => LIGHTS[h] ?? [HDR[h] ?? h];
  const rate = (k) => mbps(Math.round(k / 1000) || k / 1000).replace(/[.,]0(?=\D)/, '');
  const row = (a, b, words, q) => [words(a).map((w) => ['', w]), words(b).map((w) => ['', w]), q(b)];
  const rows = $derived([
    ...(was.res && now.res && was.res !== now.res ? [row(was.res, now.res, (r) => [res(r)], sizeQ)] : []),
    ...(was.codec && now.codec && codecName(was.codec) !== codecName(now.codec) ? [row(was.codec, now.codec, (c) => [codecName(c)], codecQ)] : []),
    ...((was.hdr || 'sdr') !== (now.hdr || 'sdr') ? [row(was.hdr || 'sdr', now.hdr || 'sdr', light, hdrQ)] : []),
    ...(was.kbps > 0 && now.kbps > 0 ? [row(was.kbps, now.kbps, (k) => [rate(k)], () => rateQ(now, 0))] : []),
  ]);
</script>

{#if rows.length}
  <span class="box"><span class="ch">
    <small>{t('Before')}</small><i></i><small>{t('After')}</small>
    {#each rows as [a, b, q]}<span class="old"><Shot cells={a} /></span><i aria-hidden="true">→</i><Shot cells={b} {q} />{/each}
  </span></span>
{/if}

<style>
  /* beside a label the room is short: the capsules are drawn tighter so that "DV | HDR10+" fits */
  .box { display: block; width: 100%; container-type: inline-size; }
  @container (max-width: 250px) { .ch { grid-template-columns: minmax(0, max-content) 1.5em minmax(0, 1fr) !important; } .old { min-width: 0 !important; } .ch :global(.cap > .ce) { padding: 0 .38em; } }
  .ch { display: grid; grid-template-columns: minmax(0, max-content) 2em minmax(0, 1fr); gap: .4em .2em; align-items: center; justify-items: start; }
  small { color: var(--dim); font-size: .8em; }
  i { justify-self: center; font-style: normal; font-size: 1.15em; color: var(--c-done); }
  .old { display: inline-flex; min-width: 5.2em; } .old :global(.cap) { --l: #777 !important; color: #b5b5b5; }
</style>
