<script>
  // The commands that act on the whole library. Each one says what it does, how many files it concerns, and then what
  // happened: under way, done (with the number and the time) or refused (with the reason).
  import { api } from './api.js';
  import { t, colon, locale } from './i18n.svelte.js';
  import { loadAct } from './live.svelte.js';
  let { snap = null } = $props();
  const files = $derived(snap?.files ?? {});

  const LIST = [
    { k: 'failed', icon: '↻', c: 'var(--c-err)', name: 'Retry the failures', what: 'Searches again, right now, every file whose last attempt failed or that had no better version. Without this button Audiograft does it by itself, a little later.',
      url: '/api/retry-failed', count: () => files.failed, ask: 'Try again every file that failed or has no source?' },
    { k: 'langs', icon: '✂', c: 'var(--c-prep)', name: 'Remove the unwanted languages', what: 'Finds the files that still hold a language you did not choose, and builds them again without it.',
      url: '/api/retry-unwanted-languages', ask: 'Search again every file that holds a language you did not ask for?' },
    { k: 'scan', icon: '⟳', c: 'var(--c-dl)', name: 'Read the library again', what: 'Asks Radarr and Sonarr for their list and notes the new, changed and removed files. Your files are not changed.', url: '/api/scan' },
    { k: 'all', icon: '⚠', c: 'var(--c-ready)', name: 'Start everything again', what: 'Puts ALL the files back in line, even the finished ones. Only useful after a big change of your wishes: it takes weeks.',
      url: '/api/reanalyse-all', count: () => snap?.items, ask: 'Start ALL the analyses again, finished files included? Files being worked on right now are left alone.' },
  ];
  let st = $state({}); // k -> { state: 'run' | 'ok' | 'none' | 'bad', text, at }
  const hour = () => new Date().toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' });
  async function go(a) {
    if (st[a.k]?.state === 'run' || (a.ask && !confirm(t(a.ask)))) return;
    st[a.k] = { state: 'run', text: t('Sending the command…') };
    try {
      const r = await api(a.url, 'POST', {}, 120000);
      if (a.k === 'scan') st[a.k] = { state: 'ok', text: t('The reading has started: its progress is at the top of the page'), at: hour() };
      else if (!r?.queued) st[a.k] = { state: 'none', text: t('Command received: no file is concerned'), at: hour() };
      else st[a.k] = { state: 'ok', text: `${r.queued} ${t('file put back in line: follow it in Activity|files put back in line: follow them in Activity', r.queued)}`, at: hour() };
      loadAct(true);
    } catch (e) { st[a.k] = { state: 'bad', text: t('Not done') + colon + (e?.message ?? e), at: hour() }; }
  }
</script>

<div class="acts">
  {#each LIST as a}
    {@const s = st[a.k]}
    <div class="a" style="--c:{a.c}">
      <span class="ic" aria-hidden="true">{a.icon}</span>
      <div class="tx"><b>{t(a.name)}</b>{#if a.count?.()}<span class="n">{a.count().toLocaleString(locale())} {t('file|files', a.count())}</span>{/if}<p>{t(a.what)}</p></div>
      <button onclick={() => go(a)} disabled={s?.state === 'run'} aria-busy={s?.state === 'run'}>{#if s?.state === 'run'}<i class="spin"></i>{t('Under way')}{:else}{t('Start')}{/if}</button>
      {#if s}<div class="res {s.state}" role="status">{s.state === 'ok' ? '✓' : s.state === 'bad' ? '✗' : s.state === 'none' ? '–' : '…'} {s.text}{s.at ? ` · ${s.at}` : ''}</div>{/if}
    </div>
  {/each}
</div>

<style>
  .acts { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(300px, 100%), 1fr)); gap: .7em; margin-bottom: 1em; }
  .a { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: .4em .8em; align-items: start; align-content: start; border: 1px solid var(--c); border-radius: 14px; padding: .8em .9em; background: color-mix(in srgb, var(--c) 6%, #000); }
  .ic { width: 2.1em; height: 2.1em; display: grid; place-items: center; border-radius: 10px; background: var(--c); color: #000; font-weight: 700; font-size: 1.05em; }
  .tx b { font-size: 1em; } .tx p { margin: .25em 0 0; color: var(--dim); font-size: .85em; line-height: 1.4; }
  .n { margin-left: .5em; font-size: .78em; color: var(--c); white-space: nowrap; }
  .a button { grid-column: 1 / -1; background: var(--c); color: #000; font-weight: 700; border: 0; border-radius: 10px; padding: .6em 1em; min-height: 44px; cursor: pointer; transition: transform .08s, filter .15s; display: flex; align-items: center; justify-content: center; gap: .6em; }
  .a button:hover { filter: brightness(1.12); } .a button:active { transform: scale(.97); filter: brightness(.85); }
  .a button:disabled { opacity: .7; cursor: progress; }
  .spin { width: 1em; height: 1em; border-radius: 50%; border: 2px solid #0005; border-top-color: #000; animation: sp .8s linear infinite; }
  @keyframes sp { to { transform: rotate(1turn); } }
  .res { grid-column: 1 / -1; font-size: .86em; padding: .45em .7em; border-radius: 8px; background: #101010; border-left: 3px solid var(--dim); }
  .res.ok { border-color: var(--c-done); color: var(--c-done); } .res.bad { border-color: var(--c-err); color: var(--c-err); }
  @media (prefers-reduced-motion: reduce) { .spin { animation-duration: 3s; } }
</style>
