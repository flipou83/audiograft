<script>
  // The bubble that explains the word that was touched. One at a time, just above the dock; touching anywhere closes it.
  import { fly } from 'svelte/transition';
  import { moves } from './motion.js';
  import { bubble, WHY } from './explain.svelte.js';
  import { t } from './i18n.svelte.js';
  let last = null; // the word that opened it gets the keyboard back
  function look(e) {
    const el = e.target.closest?.('[data-why]');
    const other = e.target.closest?.('button, a, summary, label, input, select');
    if (el && WHY[el.dataset.why] && (!other || other === el || !other.contains(el))) {
      if (bubble.key === el.dataset.why) return close();
      last = el;
      bubble.key = el.dataset.why;
      bubble.name = el.textContent.trim().replace(/\s+/g, ' ') || el.querySelector('img')?.alt || '';
    } else if (bubble.key && !e.target.closest?.('.bubble')) bubble.key = '';
  }
  function close() { bubble.key = ''; last?.focus?.(); }
  function press(e) {
    if (e.key === 'Escape' && bubble.key) close();
    else if ((e.key === 'Enter' || e.key === ' ') && e.target.matches?.('[data-why]:not(button)')) { e.preventDefault(); look(e); }
  }
</script>

<svelte:window onclick={look} onkeydown={press} />
{#if bubble.key}
  <div class="bubble" role="dialog" aria-label={bubble.name} transition:fly={{ y: 24, duration: moves() ? 200 : 0 }}>
    <b>{bubble.name}</b><p aria-live="polite">{t(WHY[bubble.key])}</p>
    <button aria-label={t('Close')} onclick={close}>✕</button>
  </div>
{/if}

<style>
  .bubble { position: fixed; z-index: 90; left: 50%; bottom: calc(100px + env(safe-area-inset-bottom)); transform: translateX(-50%); width: min(94vw, 30em); box-sizing: border-box; padding: .9em 3em .9em 1em; background: #0a1c27; border: 1px solid #3fb6ec; border-radius: 16px; }
  :global(html[data-wide]) .bubble { bottom: 24px; }
  p { margin: .3em 0 0; line-height: 1.5; font-size: .95em; }
  button { all: unset; position: absolute; top: 0; right: 0; width: 44px; height: 44px; display: grid; place-items: center; cursor: pointer; color: #bbb; }
  button:focus-visible { outline: 2px solid #6cc4f5; border-radius: 12px; }
</style>
