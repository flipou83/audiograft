<script>
  import { api, every, localize } from './api.js';
  import { t, code, colon, locale } from './i18n.svelte.js';

  let { fkey, onclose, onchange = () => {} } = $props();
  let info = $state(null);
  let said = $state('');
  let busy = $state(false);
  const enc = encodeURIComponent;

  async function load() {
    try { info = await api(`/api/items/${enc(fkey)}/inspect`); } catch (e) { said = String(e.message ?? e); }
  }
  $effect(() => {
    fkey;
    load();
    return every(load, 3000);
  });

  const LABELS = {
    retry: ['Try again now', 'Forget the failures and search again at once'],
    first: ['Go first', 'Put this file at the head of the line'],
    avoid: ['Avoid this error', 'Never use the versions that failed, for this file, then search again'],
    flag: ['Put in the report', 'It will appear in the report you copy for Claude'],
    unflag: ['Take out of the report', ''],
    ignore: ['Leave alone', 'Stop working on this file until you ask again'],
    cancel: ['Cancel', 'Stop the work in progress'],
    approve: ['Approve', 'Apply the change'],
    reject: ['Reject', 'Do not apply the change'],
  };
  async function act(a) {
    busy = true;
    try {
      if (['cancel', 'approve', 'reject'].includes(a)) { await api(`/api/items/${enc(fkey)}/${a}`, 'POST', {}); said = t(LABELS[a][0]) + ' ✓'; }
      else { const r = await api(`/api/items/${enc(fkey)}/act`, 'POST', { action: a }); said = t(r.said ?? 'Done'); }
    } catch (e) { said = String(e.message ?? e); }
    busy = false;
    await load();
    onchange();
  }
  function dur(s) {
    if (s == null) return '';
    if (s < 1) return '< 1 s';
    s = Math.round(s); // (never "4 min 60 s")
    if (s < 90) return s + ' s';
    const m = Math.floor(s / 60);
    return m < 60 ? m + ' min ' + String(s % 60).padStart(2, '0') + ' s' : Math.floor(m / 60) + ' h ' + String(m % 60).padStart(2, '0');
  }
  let total = $derived((info?.phases ?? []).reduce((a, p) => a + p.secs, 0) || 1);
  let longest = $derived(Math.max(1, ...(info?.steps ?? []).map((s) => s.secs)));
  const ago = (ts) => (ts ? new Date(ts * 1000).toLocaleString(locale()) : '');
  let actions = $derived((info?.actions ?? []).map((a) => (a === 'flag' && info?.flagged ? 'unflag' : a)));
</script>

<div class="back" role="presentation" onclick={onclose}></div>
<svelte:window onkeydown={(e) => e.key === 'Escape' && onclose()} />
<div class="card dlg" role="dialog" aria-modal="true" aria-label={info?.item?.title ?? fkey}>
  <div class="head"><h2>{info?.item?.title ?? fkey}</h2><button class="small" aria-label={t('Close')} onclick={onclose}>✕</button></div>
  {#if info}
    <p class="hint">{t('Status')}{colon}<b>{code(info.item.status)}</b>{#if info.item.step} · {t(info.item.step.replace(/\s*\(.*$/, ''))}{/if}
      {#if info.tries > 0} · {t('tries')}{colon}{info.tries}{/if}</p>

    {#if info.failure}
      <div class="fail">
        <b>{t('What went wrong')}</b>
        {#if info.failure.cause}<div class="cause">{localize({ message: info.failure.cause }).message}</div>{/if}
        <div class="hint note">{info.failure.note}</div>
        {#if info.failure.when}<div class="hint">{ago(info.failure.when)}</div>{/if}
        {#each info.failure.hypotheses ?? [] as h}<div class="hint">• {h}</div>{/each}
        {#each info.failure.try_first ?? [] as h}<div class="hint">→ {h}</div>{/each}
        {#if info.failure.releases?.length}
          <div class="lab">{t('Versions involved')}</div>
          {#each info.failure.releases as r}<div class="hint">{r.avoided ? '⛔' : '•'} {r.title}</div>{/each}
        {/if}
      </div>
    {/if}

    {#if info.phases?.length}
      <div class="lab">{t('Time per stage')}</div>
      {#each info.phases as p}
        <div class="bar"><span class="n">{t(p.name)}</span><i style="width:{Math.max(2, (p.secs / total) * 100)}%"></i><span class="v">{dur(p.secs)}</span></div>
      {/each}
    {/if}
    {#if info.dl?.length}
      <div class="lab">{t('Where the download time went')}</div>
      {#each info.dl as d}
        <div class="bar step"><span class="n">{t(d.name)}</span><i style="width:{Math.max(2, (d.secs / Math.max(1, ...info.dl.map((x) => x.secs))) * 100)}%"></i><span class="v">{dur(d.secs)}</span></div>
      {/each}
      <p class="hint">{t("The 'Download' stage above also counts the wait in the downloader's queue and the repair: only 'Really downloading' is the transfer.")}</p>
    {/if}
    {#if info.steps?.length}
      <div class="lab">{t('Detail of the steps')}</div>
      {#each info.steps as s}
        <div class="bar step"><span class="n">{t(s.name)}</span><i style="width:{Math.max(2, (s.secs / longest) * 100)}%"></i><span class="v">{dur(s.secs)}</span></div>
      {/each}
    {/if}
    {#if !info.phases?.length && !info.steps?.length}<p class="hint">{t('No time recorded yet for this file.')}</p>{/if}

    <div class="lab">{t('What do you want to do?')}</div>
    <div class="row">
      {#each actions as a}
        <button class:primary={a === 'retry' || a === 'approve'} class="small" disabled={busy} title={t(LABELS[a]?.[1] ?? '')} onclick={() => act(a)}>{t(LABELS[a]?.[0] ?? a)}</button>
      {/each}
    </div>
    {#if said}<p class="hint">{said}</p>{/if}
  {:else}
    <p class="hint">{said || '...'}</p>
  {/if}
</div>

<style>
  .back { position: fixed; inset: 0; background: #000a; z-index: 40; }
  .dlg { position: fixed; z-index: 41; top: 6vh; left: 50%; transform: translateX(-50%); width: min(46em, 94vw); max-height: 86vh; overflow: auto; }
  .head { display: flex; justify-content: space-between; align-items: center; gap: 1em; }
  .head h2 { margin: 0; font-size: 1.2em; }
  .lab { font-size: .75em; color: var(--dim); margin: 1em 0 .3em; text-transform: uppercase; letter-spacing: .04em; }
  .fail { border: 1px solid var(--c-err); border-radius: 12px; padding: .6em .8em; margin: .6em 0; }
  .cause { color: var(--c-err); margin: .2em 0; }
  .note { word-break: break-word; }
  .bar { display: grid; grid-template-columns: 11em 1fr 6.5em; gap: .6em; align-items: center; padding: .15em 0; }
  .bar i { display: block; height: .55em; border-radius: 99px; background: var(--c-asm); }
  .bar.step i { background: var(--c-dl); }
  .bar .v { text-align: right; color: var(--dim); font-size: .9em; }
  .bar .n { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
