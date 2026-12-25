<script>
  import { api } from './api.js';
  import { t, colon } from './i18n.svelte.js';

  const NAMES = { radarr: 'Radarr', sonarr: 'Sonarr' };
  let status = $state(null);

  async function load() {
    try {
      status = await api('/api/scoring');
    } catch {
      /* the page keeps what it had */
    }
  }

  async function refreshNow() {
    await api('/api/scoring/refresh', 'POST');
    setTimeout(load, 1500);
    setTimeout(load, 6000);
  }

  // a chain of timers started once (see App.svelte: reading `status` inside the effect would loop)
  $effect(() => {
    let timer;
    let alive = true; // closed while a question was on its way: no new timer must start
    async function loop() {
      if (!document.hidden) await load();
      if (alive) timer = setTimeout(loop, status?.busy ? 2000 : 15000);
    }
    loop();
    return () => {
      alive = false;
      clearTimeout(timer);
    };
  });

  function ago(ts) {
    const m = Math.max(0, Math.round((Date.now() / 1000 - ts) / 60));
    if (m < 2) return t('just now');
    return m < 120 ? `${m} min` : `${Math.round(m / 60)} h`;
  }
</script>

<div class="row">
  <button onclick={refreshNow} disabled={status?.busy}>{t('Import now')}</button>
</div>

{#if status && (status.apps ?? []).length === 0}
  <p class="hint">{t('Nothing imported yet: connect Radarr or Sonarr and press Test.')}</p>
{/if}

{#each status?.apps ?? [] as a (a.app)}
  <div class="hint">
    <b>{NAMES[a.app] ?? a.app}</b> — {a.formats} {t('custom format|custom formats', a.formats)}, {a.all_profiles} {t('profile|profiles', a.all_profiles)}, {t('last read')}{colon}{ago(a.fetched)}<br />
    {#if a.checked}
      <span class={a.trusted ? 'ok' : 'bad'}>{a.trusted ? '✓' : '✗'}</span>
      {t('Local scores match Radarr/Sonarr on')} {a.agree}/{a.checked} {t('release|releases', a.checked)} —
      {a.trusted ? t('used') : t('not used (Radarr/Sonarr are asked instead)')}
    {:else}
      {t('Not checked yet: needs releases already seen by a search')}
    {/if}
  </div>
  {#each a.profiles ?? [] as p (p.name)}
    <div class="hint"><b>{p.name}</b> ({p.media} {t('file|files', p.media)}, {t('minimum')} {p.min}, {t('stops at')} {p.cutoff})</div>
    {#each p.penalties ?? [] as f (f.name)}
      <div class:bad={f.blocked}>{f.blocked ? '✗ ' : ''}{f.name}{colon}<b>{f.score}</b></div>
    {/each}
  {/each}
  {#if a.examples?.length}
    <div class="hint">{t('Differences seen')}{colon}</div>
    {#each a.examples ?? [] as x}
      <div class="hint">{x.title} — {t('here')} {x.local}, Radarr/Sonarr {x.arr}</div>
    {/each}
  {/if}
{/each}

{#if status?.changes?.length}
  <div class="hint"><b>{t('Changes found')}</b></div>
  {#each status.changes as c}
    <div class="hint">{ago(c.ts)} — {c.text}</div>
  {/each}
{/if}
