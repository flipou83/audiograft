<script>
  // The columns of the History, from the oldest to now: they slide under the finger, and the older ones come when the left
  // end is reached. How long a column lasts, what its height says and its width are chosen under it.
  import { slide } from 'svelte/transition';
  import { t, locale, unit, dec } from './i18n.svelte.js';
  import { looks } from './looks.svelte.js';
  import { moves } from './motion.js';
  import BarsChoice from './BarsChoice.svelte';
  import Icon from './Icon.svelte';

  let { days, chosen = null, pick, older = null } = $props(); // older: asks for more of the past (null = there is none)
  const GAP = 4; // between two columns
  let gear = $state(false);
  let box = $state(null);
  let fromEnd = 0; // how far the view is from now: new columns on the right or older ones on the left do not move it
  let far = $state(false);

  const first = $derived(days.length - Math.ceil((box?.clientWidth ?? 400) / (looks.barWidth + GAP))); // the first one that is seen
  const step = $derived(looks.barStep);
  const wide = $derived(looks.barWidth + GAP);
  const size = (d) => (looks.barBy === 'space' ? Math.abs(d.net) : d.files);
  const high = $derived(Math.max(1, ...days.map(size)));
  const gb = (n) => (n < 0 ? '−' : '+') + dec(Math.abs(n) / 1e9, 1) + ' ' + unit('GB');

  const place = () => { if (box) { box.scrollLeft = box.scrollWidth - box.clientWidth - fromEnd; } };
  $effect(() => { void step; fromEnd = 0; });
  $effect(() => { void [days, wide, box]; place(); });
  let asked = 0; // the number of columns when more were asked for: once is enough
  function moved() {
    fromEnd = box.scrollWidth - box.clientWidth - box.scrollLeft;
    far = fromEnd > box.clientWidth;
    if (older && box.scrollLeft < 200 && asked !== days.length) { asked = days.length; older(); }
  }
  const now = () => box.scrollTo({ left: box.scrollWidth, behavior: moves() ? 'smooth' : 'auto' });

  // under the columns: the hours as often as there is room for them, at round hours, and the day where it begins
  const every = $derived([15, 30, 60, 120, 180, 240, 360, 720, 1440].find((m) => m >= step && (m / step) * wide >= (step < 60 ? 42 : 34)) ?? 1440);
  const daily = $derived(Math.max(1, Math.ceil((step < 1440 ? 52 : 26) / ((1440 / Math.min(step, 1440)) * wide))));
  const nth = (x) => Math.round(Date.UTC(x.getFullYear(), x.getMonth(), x.getDate()) / 864e5);
  function under(d, i) {
    const x = new Date(d.from * 1000), m = x.getHours() * 60 + x.getMinutes();
    if (step >= 1440) {
      const n = nth(x) / (step / 1440);
      return [Math.floor(n) % daily ? '' : x.getDate(), !i || x.getMonth() !== new Date(days[i - 1].from * 1000).getMonth() ? x.toLocaleDateString(locale(), { month: 'short' }) : ''];
    }
    return [m % every ? '' : step < 60 ? x.toLocaleTimeString(locale(), { hour: 'numeric', minute: '2-digit' }) : x.toLocaleTimeString(locale(), { hour: 'numeric' }).replace(/:00/, ''),
      m < step && !(nth(x) % daily) ? x.toLocaleDateString(locale(), { weekday: 'short', day: 'numeric' }) : ''];
  }
  const span = $derived(new Intl.DateTimeFormat(locale(), { weekday: 'short', day: 'numeric', month: 'short', ...(step < 1440 && { hour: 'numeric', minute: '2-digit' }) }));
  const said = (d) => (step === 1440 ? span.format(d.from * 1000) : span.formatRange(d.from * 1000, d.to * 1000 - (step > 1440 ? 1000 : 0)));
</script>

<div class="cols" bind:this={box} onscroll={moved} style="--w:{looks.barWidth}px;--g:{GAP}px">
  {#each days as d, i (d.from)}
    {@const [hour, day] = under(d, i)}
    <button class:off={chosen && chosen.from !== d.from} class:more={looks.barBy === 'space' && d.net > 0} aria-pressed={chosen?.from === d.from} aria-label="{said(d)} · {d.files} {t('file|files', d.files)}" onclick={() => pick(chosen?.from === d.from ? null : d)}>
      <i class="up" style="--i:{Math.max(0, i - first)};height:{d.files ? 5 + (size(d) / high) * 72 : 2}px"></i><small>{hour}</small><small class="d">{day}</small></button>
  {/each}
</div>
{#if chosen}<p class="hint" aria-live="polite">{said(chosen)} · {chosen.files} {t('file|files', chosen.files)} · {gb(chosen.net)}</p>{/if}
<div class="under">
  <BarsChoice part="step" />
  <button class:on={gear} aria-expanded={gear} aria-label={t('More options')} onclick={() => (gear = !gear)}><Icon name="settings" size="1.3em" /></button>
</div>
{#if far}<button class="now" onclick={now}>{t('Back to now')} →</button>{/if}
{#if gear}<div transition:slide={{ duration: moves() ? 220 : 0 }}><BarsChoice part="rest" /></div>{/if}

<style>
  .cols { display: flex; align-items: flex-end; gap: var(--g); height: 116px; overflow-x: auto; overscroll-behavior-x: contain; -webkit-overflow-scrolling: touch; scrollbar-width: thin; scrollbar-color: #333 transparent; }
  .cols button { all: unset; flex: none; width: var(--w); height: 100%; display: flex; flex-direction: column; justify-content: flex-end; cursor: pointer; -webkit-tap-highlight-color: transparent; }
  .cols button:first-child { margin-left: auto; } .cols button:focus-visible { outline: 2px solid #6cc4f5; outline-offset: -2px; border-radius: 5px; }
  i { display: block; border-radius: 5px 5px 0 0; background: #4ade80; } .more i { background: #ff9d2e; } .off i { opacity: .35; }
  :global(html.mv) i { transition: height .4s cubic-bezier(.2, .8, .2, 1), opacity .2s; }
  small { height: 17px; font-size: 11px; line-height: 17px; color: #a5a5a5; white-space: nowrap; display: flex; justify-content: center; } .d { color: #6cc4f5; justify-content: flex-start; width: 0; }
  p { margin: .4em 0 0; } .under { display: flex; gap: .5em; margin-top: .6em; }
  .under > button, .now { min-height: 44px; border: 1px solid #333; border-radius: 10px; background: #000; color: #bdbdbd; } .under > button { width: 48px; padding: 0; display: grid; place-items: center; } .under .on { border-color: #3fb6ec; color: #3fb6ec; }
  .now { width: 100%; margin-top: .5em; }
</style>
