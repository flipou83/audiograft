<script>
  // The result, piece by piece: the picture, then each sound, what happens to it and the release it comes from.
  // parts: [{act: kept|added|removed, video, audio, from, why}]
  import Change from './Change.svelte';
  import { withChange } from './left.js';
  import Pills from './Pills.svelte';
  import { t } from './i18n.svelte.js';
  let { parts = [] } = $props();
  const WHY = { better: 'replaced by better', commentary: 'commentary', language: 'a language you do not keep' };
  // the sounds that share the same fate and the same release go on one line
  const rows = $derived.by(() => {
    const out = [];
    for (const p of withChange(parts)) {
      const id = [p.act, p.video || p.was ? 'v' : 'a', p.from, p.why].join('|');
      const last = out.at(-1);
      if (last?.id === id && p.audio) last.audio.push(p.audio);
      else out.push({ id, act: p.act, note: p.note, video: p.video, was: p.was, now: p.now, audio: p.audio ? [p.audio] : [], from: p.from || (p.act === 'removed' ? t(WHY[p.why] ?? '') : t('kept from your file')) });
    }
    return out;
  });
</script>

{#each rows as r (r.id)}
  <div class="pp" class:plus={r.act === 'added'} class:gone={r.act === 'removed'}>
    <b>{r.act === 'added' ? '+ ' : r.act === 'removed' ? '− ' : ''}{r.video || r.was ? t('Video') : t('Audio')}</b>
    <span class="pi">{#if r.was}<Change was={r.was} now={r.now} />{:else}<Pills video={r.video} audio={r.audio} />{/if}</span>
    <small>{r.from}</small>
    {#if r.note}<small class="note">{r.note}</small>{/if}
  </div>
{/each}

<style>
  .pp { display: grid; grid-template-columns: 4.6em minmax(0, 1fr); gap: .35em .6em; align-items: center; padding: .75em 0; border-top: 1px solid var(--line); }
  .pp:first-of-type { border-top: 0; }
  b { font-weight: 500; color: var(--dim); }
  .plus b { color: var(--c-done); }
  .pi { display: flex; flex-wrap: wrap; gap: .5em; min-width: 0; }
  .gone .pi { opacity: .55; }
  .gone .pi :global(.cap) { text-decoration: line-through; }
  .note { color: #ffc93c; white-space: pre-line; }
  small { grid-column: 2; color: var(--dim); font-size: .85em; overflow-wrap: anywhere; }
</style>
