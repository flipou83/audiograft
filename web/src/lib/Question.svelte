<script>
  // One question of the assistant as large tiles. Several answers: tapped again, one goes away; for a list, the order counts.
  import { t } from './i18n.svelte.js';
  import { langName } from './names.js';
  let { q, value = null, onpick } = $props();
  const list = $derived(q.kind === 'many' || q.kind === 'list');
  const has = (v) => (list ? (value ?? []).includes(v) : value === v);
  function pick(v) {
    if (!list) return onpick(v);
    const l = value ?? [];
    if (l.includes(v)) onpick(l.filter((x) => x !== v));
    else if (q.kind === 'list') { if (l.length < 6) onpick([...l, v]); }
    else onpick(q.opts.map((o) => o[0]).filter((o) => o === v || l.includes(o)));
  }
  const name = (o) => (q.kind === 'list' && o[0] !== 'original' ? langName(o[0]) : t(o[1]));
</script>

<div class="g" role="group" aria-label={t(q.title)}>
  {#each q.opts as o (o[0])}
    <button class:on={has(o[0])} aria-pressed={has(o[0])} onclick={() => pick(o[0])}>
      {#if q.kind === 'list' && has(o[0])}<b>{value.indexOf(o[0]) + 1}</b>{/if}<span>{name(o)}{#if o[2]}<small>{t(o[2])}</small>{/if}</span>
    </button>
  {/each}
</div>

<style>
  .g { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 150px), 1fr)); gap: .55em; }
  button { display: flex; align-items: center; gap: .6em; text-align: left; background: #000; border: 1px solid #2b3338; border-radius: 10px; padding: .65em .8em; min-height: 46px; line-height: 1.3; }
  button:hover { border-color: var(--c); }
  .on { border-color: var(--c); box-shadow: inset 0 0 0 1px var(--c); color: var(--c); }
  small { display: block; color: var(--dim); font-size: .82em; }
  b { display: grid; place-items: center; min-width: 1.6em; height: 1.6em; border-radius: 99px; background: var(--c); color: #000; font-size: .85em; }
</style>
