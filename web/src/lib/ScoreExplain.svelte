<script>
  import { api, localize } from './api.js';
  import { t, colon, locale, dec, unit } from './i18n.svelte.js';
  import { tidy } from './names.js';

  let { item } = $props();
  let data = $state(null);
  let err = $state('');
  $effect(() => {
    api(`/api/items/${encodeURIComponent(item.key)}/score`).then((d) => (data = d)).catch((e) => (err = e.message));
  });
  const sign = (n) => (n > 0 ? '+' + n : String(n));
  const gb = (n) => (n == null ? '?' : dec(n / 1e9) + ' ' + unit('GB'));
  let missing = $derived(data && data.sum != null && data.score != null ? data.score - data.sum : 0);
</script>

<div class="score">
  {#if err}<p class="hint">{err}</p>
  {:else if !data}<p class="hint">…</p>
  {:else}
    <div class="lab">{t('What makes the score')} {data.score ?? '?'}</div>
    {#if data.profile}<div class="hint">{t('Quality profile')}{colon}{data.profile.name} · {t('minimum')} {data.profile.min} · {t('stops at')} {data.profile.cutoff}</div>{/if}
    {#each data.formats ?? [] as f}
      <div class="row"><span>{f.name}</span><b class:pos={f.points > 0} class:neg={f.points < 0}>{sign(f.points)}</b></div>
    {:else}
      <p class="hint">{t('No custom format matches the file name.')}</p>
    {/each}
    {#if missing}<div class="row"><span>{t('Other (quality, language, cutoff)')}</span><b>{sign(missing)}</b></div>{/if}
    <div class="file">{data.file}</div>

    {#if data.plan?.length}
      <div class="lab">{t('What is planned')}</div>
      {#each localize({ lines: data.plan }).lines as l}<div class="hint">{l}</div>{/each}
    {/if}

    {#if data.changes?.length}
      <div class="lab">{t('Progression')}</div>
      {#each data.changes as c}
        <div class="step">
          <div class="head">
            <span>{new Date(c.ts * 1000).toLocaleString(locale())}</span>
            <span class="pill">{c.score_before ?? '?'} → {c.score_after ?? '?'}
              {#if c.score_before != null && c.score_after != null}({sign(c.score_after - c.score_before)}){/if}</span>
          </div>
          <div class="hint">{tidy(c.video_before ?? '')} → {tidy(c.video_after ?? '')} · {gb(c.size_before)} → {gb(c.size_after)}</div>
          <div class="hint">{t('Audio')}{colon}{(c.audio_before ?? []).map(tidy).join(', ')} → {(c.audio_after ?? []).map(tidy).join(', ')}</div>
          {#if c.note}<pre>{c.note}</pre>{/if}
        </div>
      {/each}
    {/if}
  {/if}
</div>

<style>
  .score { margin-top: .8em; padding-top: .6em; border-top: 1px solid var(--line); }
  .lab { font-size: .8em; color: var(--gold2); margin: .5em 0 .3em; }
  .row { display: flex; justify-content: space-between; padding: .25em 0; border-bottom: 1px solid var(--line); font-size: .88em; }
  .pos { color: #9be0a0; } .neg { color: var(--bad); }
  .file { font-size: .72em; color: var(--dim); word-break: break-all; margin-top: .4em; }
  .step { padding: .5em 0; border-bottom: 1px solid var(--line); }
  .head { display: flex; justify-content: space-between; font-size: .85em; }
  .pill { color: var(--gold2); }
  pre { white-space: pre-wrap; font: inherit; font-size: .8em; color: #cfc6a6; margin: .3em 0 0; }
</style>
