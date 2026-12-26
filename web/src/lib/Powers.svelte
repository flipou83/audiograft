<script>
  // What Audiograft may do by itself, all in one place: a level fills in the switches, each one can then be changed. What
  // each switch does is written under its name, with the program known for it, and what deletes something says so.
  import Icon from './Icon.svelte';
  import Tiles from './Tiles.svelte';
  import { t } from './i18n.svelte.js';
  import { POWERS, LEVELS, ROWS, isOn, turn, setLevel, levelOf } from './styles.js';
  let { vals, put, skip = '' } = $props(); // skip: a group that is asked about elsewhere
  const groups = $derived(POWERS.filter((g) => g.id !== skip));
  const levels = $derived(skip ? LEVELS.filter((l) => l[0] !== 'check' && l[0] !== 'careful') : LEVELS);
  const now = $derived(levelOf(vals, groups));
</script>

<Tiles list={levels} {now} pick={(l) => setLevel(vals, put, l, groups)} />
{#each groups as g (g.id)}
  <div class="g" style="--g:{g.c}">
    <div class="h"><Icon name={g.icon} size="1.35em" /><b>{t(g.title)}</b><span>{g.items.filter(([k]) => isOn(vals, k)).length} / {g.items.length}</span></div>
    {#each g.items as [k, , app, sort] (k)}
      {@const f = ROWS[k]}{@const on = isOn(vals, k)}
      <button class="r" role="switch" aria-checked={on} onclick={() => turn(vals, put, k, !on)}>
        <span class="n"><b>{t(f.n)}</b>{#if app}<i>{t('like {app}').replace('{app}', app)}</i>{/if}{#if sort === 'deletes'}<i class="del">{t('deletes')}</i>{:else if sort === 'reads'}<i class="see">{t('only reads')}</i>{/if}
          <small>{t(f.on ?? f.label)}</small></span>
        <span class="sw" class:on></span>
      </button>
    {/each}
  </div>
{/each}

<style>
  .g { border: 1px solid #2a2a2a; border-radius: 14px; margin: 0 .8em .8em; overflow: hidden; }
  .h { display: flex; align-items: center; gap: .6em; padding: .7em .8em; } .h :global(.ico) { color: var(--g); } .h b { flex: 1; font-weight: 600; } .h span { color: #a5a5a5; font-size: .85em; }
  .r { all: unset; box-sizing: border-box; display: flex; align-items: center; gap: .8em; width: 100%; padding: .7em .8em; border-top: 1px solid #1b1b1b; cursor: pointer; -webkit-tap-highlight-color: transparent; }
  .r:focus-visible { outline: 2px solid #6cc4f5; outline-offset: -2px; border-radius: 8px; }
  .n { flex: 1; min-width: 0; line-height: 1.35; } .n b { font-weight: 500; margin-right: .5em; } .n small { display: block; color: #a5a5a5; font-size: .84em; line-height: 1.4; margin-top: .15em; }
  i { font-style: normal; display: inline-block; font-size: .72em; border-radius: 99px; padding: .05em .7em; margin-right: .4em; background: #26215c; color: #cecbf6; white-space: nowrap; } .del { background: #501313; color: #f7c1c1; } .see { background: #173404; color: #c0dd97; }
  .sw { flex: none; width: 52px; height: 32px; box-sizing: border-box; border-radius: 16px; background: #000; border: 2px solid #4a4a4a; position: relative; transition: background .22s, border-color .22s; }
  .sw::after { content: ''; position: absolute; top: 2px; left: 2px; width: 24px; height: 24px; border-radius: 50%; background: #9a9a9a; transition: transform .25s cubic-bezier(.3, 1.4, .5, 1), background .22s; }
  .sw.on { background: #1e9bf0; border-color: #1e9bf0; } .sw.on::after { transform: translateX(20px); background: #fff; }
</style>
