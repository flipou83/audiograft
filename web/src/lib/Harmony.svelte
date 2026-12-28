<script>
  // Getting along with the connected programs: what Audiograft proposes to change in them. Each one waits for a yes. In the
  // assistant (one), they come one after the other.
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import { slide } from 'svelte/transition';
  import { moves } from './motion.js';

  let { one = false } = $props();
  let items = $state(null);
  let busy = $state('');
  let err = $state({ id: '', text: '' });
  let open = $state('');
  let told = false;
  const load = async () => { try { items = (await api('/api/harmony', 'GET', undefined, 60000)).items; } catch (e) { if (!told) { told = true; err = { id: '', text: e.message }; } } };
  load();
  const RANK = { undone: 0, todo: 1, done: 2 };
  const asks = (a) => a.state === 'undone' || (a.state === 'todo' && !a.no);
  const all = $derived([...(items ?? [])].sort((a, b) => (asks(b) - asks(a)) || RANK[a.state] - RANK[b.state]));
  const shown = $derived(one ? all.filter((a) => asks(a) && !a.extra).slice(0, 1) : all);
  async function say(a, what) {
    busy = a.id; err = { id: '', text: '' };
    try {
      items = (await api(`/api/harmony/${a.id}/${what}`, 'POST', {}, 180000)).items ?? items;
      if (what === 'no') await load();
      dispatchEvent(new Event('ag-settings'));
    } catch (e) { err = { id: a.id, text: e.message }; }
    busy = '';
  }
</script>

{#if !items}<p class="hint">{err.text || '…'}</p>
{:else if !shown.length}<p class="hint">{one && items.length ? '✓ ' + t('All set') : t('Connect Radarr or Sonarr first: they hold the list of your films and series')}</p>
{:else}
  <div class="h">
    {#each shown as a (a.id)}
      {@const wide = one || asks(a) || open === a.id}
      <div class="i" class:un={a.state === 'undone'}>
        <button class="t" aria-expanded={wide} onclick={() => (open = open === a.id ? '' : a.id)}>
          <span class="m {a.state}" aria-hidden="true">{a.state === 'done' ? '✓' : a.state === 'undone' ? '!' : a.no ? '✕' : a.extra ? '+' : '?'}</span>
          <b>{a.title}{#if a.state === 'undone'}<small class="bad">{t('Another program changed it back')}</small>{/if}</b>
        </button>
        {#if wide}
          <div class="d" transition:slide={{ duration: moves() ? 200 : 0 }}>
            <p>{a.why}</p>
            {#each a.lines ?? [] as l}<p class="l">{l}</p>{/each}
            {#if err.id === a.id}<p class="bad" role="alert">{err.text}</p>{/if}
            <div class="b">
              {#if a.state !== 'done'}
                <button class="primary" disabled={!!busy} onclick={() => say(a, 'yes')}>{busy === a.id ? '…' : a.state === 'undone' ? t('Do it again') : t('Yes, do it')}</button>
                {#if a.state === 'undone' || !a.no}<button disabled={!!busy} onclick={() => say(a, 'no')}>{a.state === 'undone' ? t('Leave it so') : t('No')}</button>{/if}
              {:else if a.back}<button disabled={!!busy} onclick={() => say(a, 'back')}>{busy === a.id ? '…' : t('Put back as before')}</button>{/if}
            </div>
          </div>
        {/if}
      </div>
    {/each}
  </div>
{/if}

<style>
  .h { border: 1px solid #2a2a2a; border-radius: 14px; overflow: hidden; }
  .i + .i { border-top: 1px solid #1b1b1b; } .un { background: #1c1206; }
  .t { all: unset; box-sizing: border-box; display: flex; align-items: center; gap: .8em; width: 100%; min-height: 48px; padding: .6em .8em; cursor: pointer; -webkit-tap-highlight-color: transparent; }
  .t:focus-visible { outline: 2px solid #6cc4f5; outline-offset: -2px; border-radius: 10px; }
  .t b { flex: 1; min-width: 0; font-weight: 500; line-height: 1.35; } .t small { display: block; font-weight: 400; font-size: .85em; }
  .m { flex: none; width: 1.7em; height: 1.7em; border-radius: 50%; display: grid; place-items: center; border: 1.5px solid #6cc4f5; color: #6cc4f5; font-weight: 600; }
  .m.done { border-color: #4ade80; color: #4ade80; } .m.undone { border-color: #ffc93c; color: #ffc93c; }
  .d { padding: 0 .8em .8em; } .d p { margin: 0 0 .5em; font-size: .9em; line-height: 1.45; color: #b5b5b5; overflow-wrap: anywhere; }
  .d .l { color: var(--text); padding-left: .8em; border-left: 2px solid #333; }
  .d .bad { color: #ff8a8a; } .t .bad { color: #ffc93c; }
  .b { display: flex; flex-wrap: wrap; gap: .6em; } .b button { min-height: 44px; padding-inline: 1.1em; }
</style>
