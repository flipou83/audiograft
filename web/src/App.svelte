<script>
  import { unsaved } from './lib/live.svelte.js';
  import { api, localize, every } from './lib/api.js';
  import { live } from './lib/live.svelte.js';
  import { t } from './lib/i18n.svelte.js';
  import LangMenu from './lib/LangMenu.svelte';
  import Shell from './lib/Shell.svelte';
  import Login from './lib/Login.svelte';
  import { paint, wishes } from './lib/quality.js';
  import Icon from './lib/Icon.svelte';
  import Bubble from './lib/Bubble.svelte';
  import { workOf, about } from './lib/left.js';
  import { applyColors, setAccent } from './lib/colors.js';
  applyColors();
  paint();
  setAccent();

  let shell = $state();
  let door = $state(null); // null = not known yet; { needed, inside, user }
  addEventListener('ag-login', () => { door = { ...(door ?? {}), needed: true, inside: false }; });
  fetch('/api/session').then((r) => r.json()).then((d) => (door = d)).catch(() => (door = { needed: false, inside: true }));
  // the assistant: by itself on a new installation only, otherwise when it is asked for
  let wizard = $state(null); // { fresh }
  async function assistant(ask) {
    try {
      const s = await api('/api/setup');
      let open = ask || s.needed;
      try { open ||= sessionStorage.getItem('ag-wizard') !== null; } catch { /* private mode */ }
      if (open) wizard = { fresh: s.needed };
    } catch { /* the page works without it */ }
  }
  addEventListener('ag-assistant', () => assistant(true));
  $effect(() => { if (door && (!door.needed || door.inside)) assistant(false); });
  let snap = $state(null);
  let offline = $state(false);
  let upd = $state(null);
  let updMsg = $state('');

  async function checkUpdate() {
    try { upd = await api('/api/update-check', 'GET', undefined, 25000); } catch { upd = null; }
  }
  async function install() {
    updMsg = t('Updating...');
    try {
      const r = await api('/api/update/install', 'POST', {}, 300000);
      updMsg = r.message || '';
      if (r.ok) setTimeout(() => location.reload(), 8000);
    } catch (e) { updMsg = e.message; }
  }
  checkUpdate();
  setInterval(checkUpdate, 6 * 3600 * 1000);

  let asked = false; // the wishes and the points give the colours of the qualities
  async function refresh() {
    try {
      snap = await api('/api/state');
      offline = false;
      if (!asked) { asked = true; api('/api/settings').then(wishes).catch(() => (asked = false)); }
    } catch {
      offline = true;
    }
  }

  // after an update the page that is open is still the old one: it loads the new one, but never while something is typed.
  // The page knows by its own file that it is old: a browser that wakes up may open again one it had kept
  let first = '';
  const mine = new URL(import.meta.url).pathname.split('/').pop();
  $effect(() => {
    const v = snap?.version;
    if (!v) return;
    first ||= v;
    const old = snap.page && mine.startsWith('App-') ? snap.page !== mine : v !== first;
    if (old && ![...unsaved].some((f) => f()) && !['INPUT', 'TEXTAREA', 'SELECT'].includes(document.activeElement?.tagName)) {
      const id = snap.page || v;
      try { // once for each new page, whatever the server answers afterwards
        if (sessionStorage.getItem('ag-reload') === id) return;
        sessionStorage.setItem('ag-reload', id);
      } catch { return; }
      location.reload();
    }
  });

  async function scan() {
    try { await api('/api/scan', 'POST'); } catch (e) { updMsg = String(e.message ?? e); }
    refresh();
  }

  // Live: the server pushes the state the moment it changes (Server-Sent Events). If the stream breaks, the browser
  // reconnects by itself; meanwhile a slow poll keeps the page honest.
  // While the tab is hidden the stream is closed: the server then has nothing to work out for this page.
  $effect(() => {
    let es = null;
    const listen = () => {
      try {
        es = new EventSource('/api/events');
        es.addEventListener('state', (e) => {
          snap = localize(JSON.parse(e.data));
          offline = false;
        });
        es.onerror = () => (offline = true);
      } catch {
        /* no EventSource: the slow poll below is enough */
      }
    };
    const watch = () => {
      if (document.hidden) {
        es?.close();
        es = null;
      } else if (!es) listen();
    };
    refresh();
    watch();
    document.addEventListener('visibilitychange', watch);
    const slow = every(refresh, 30000);
    return () => {
      es?.close();
      slow();
      document.removeEventListener('visibilitychange', watch);
    };
  });

  // Work controls in the banner: pause / resume, and stop (cancels what is running).
  const wk = $derived(live.act?.worker);
  const busy = $derived(!!wk && Object.values(wk.lanes ?? {}).some((l) => (l?.running ?? 0) > 0));
  // an update waits: nothing new starts, the files under way finish
  const waits = $derived(!!wk?.draining && !wk.paused);
  $effect(() => { if (waits) checkUpdate(); });
  const work = $derived(workOf(live.act));
  const mode = $derived(wk?.paused ? 'paused' : waits ? 'waits' : busy ? 'running' : 'idle');
  const MODES = { paused: 'Paused', waits: 'Waiting', running: 'Running', idle: 'Idle' };
  let ctlBusy = $state(false);
  async function togglePause() {
    if (ctlBusy || !wk) return;
    ctlBusy = true;
    try {
      const to = !wk.paused;
      await api('/api/pause', 'POST', { paused: to });
      wk.paused = to;
    } catch (e) { updMsg = String(e.message ?? e); }
    ctlBusy = false;
  }
  async function stopAll() {
    if (ctlBusy || !confirm(t('Stop everything? The work in progress is cancelled and its downloads are removed. Nothing new starts until you press Resume.'))) return;
    ctlBusy = true;
    try {
      await api('/api/stop', 'POST', {});
      if (wk) wk.paused = true;
    } catch (e) { updMsg = String(e.message ?? e); }
    ctlBusy = false;
  }

</script>

{#if door?.needed && !door.inside}
<Login user={door.user} />
{:else if door}
<header>
  <div class="brand">
    <img src="/logo.svg" alt="" width="30" height="30" />
    <strong>Audiograft</strong>
    {#if snap}<span class="pill ver" class:next={waits} title={waits ? t('An update is waiting for the running files to finish') : snap.version}><em>{t('Version')}</em> {snap.release ?? snap.version}{#if waits}<span>→ {upd?.newer ? upd.published : '…'}</span> <i class="hg"><Icon name="hourglass" size="1.1em" /></i>{#if work.all}<span>{about(work.all)}</span>{/if}{/if}</span>{/if}
  </div>
  {#if wk}
    <div class="ctl" role="group" aria-label={t('Work controls')}>
      <span class="state {mode}" aria-live="polite"><i class="dot"></i>{t(MODES[mode])}</span>
      <button onclick={togglePause} disabled={ctlBusy} aria-label={wk.paused ? t('Resume') : t('Pause')}><Icon name={wk.paused ? 'player-play' : 'player-pause'} /><span>{wk.paused ? t('Resume') : t('Pause')}</span></button>
      <button class="stop" onclick={stopAll} disabled={ctlBusy} aria-label={t('Stop')}><Icon name="player-stop" /><span>{t('Stop')}</span></button>
    </div>
  {/if}
  <div class="right">
    {#if offline}<span class="bad">{t('No answer from Audiograft')}</span>{/if}
    {#if updMsg}<span class="pill gold">{updMsg}</span>
    {:else if upd?.auto_state && !waits}<span class="pill gold">{t(upd.auto_state)}</span>
    {:else if upd?.newer && !waits}<button class="primary" onclick={install} title={upd.published}>{t('Update')} → {upd.published}</button>
    {:else if upd && !upd.error && !upd.newer}<span class="pill fine">{t('Up to date')}</span>{/if}
    {#if upd?.refused}<span class="bad" title={upd.refused}>{t('A new version kept stopping and was put aside')}</span>{/if}
    {#if snap?.scan?.running}<span class="pill gold">{snap.scan.note}</span>{/if}
    <button class="primary scan" onclick={scan} disabled={snap?.scan?.running}>{t('Scan library')}</button>
    <LangMenu />
  </div>
</header>

<main>
  {#if wizard}
    {#await import('./lib/Wizard.svelte') then m}<m.default fresh={wizard.fresh} onclose={() => { wizard = null; refresh(); }} />{/await}
  {:else}
    <Shell bind:this={shell} {snap} {upd} />
  {/if}
</main>
<Bubble />
{/if}

<style>
  .ctl { display: flex; align-items: center; gap: .5em; flex-wrap: wrap; }
  .ctl .state { display: inline-flex; align-items: center; gap: .4em; border: 1px solid var(--c4, #333); border-radius: 10px; padding: .15em .6em; font-size: .85em; }
  .ctl .dot { width: .6em; height: .6em; border-radius: 50%; background: #888; display: inline-block; }
  .ctl .running .dot { background: #7ddc8a; }
  .ctl .paused .dot, .ctl .waits .dot { background: #f0b24a; } .ctl .waits .dot, .hg { animation: wait 1.6s infinite; } @keyframes wait { 50% { opacity: .25; } }
  .ver { display: inline-flex; align-items: center; gap: .35em; white-space: nowrap; } .ver em { font-style: normal; } .ver.next { border-color: #854f0b; color: #ffc93c; } .hg { display: inline-flex; }
  @media (prefers-reduced-motion: reduce) { .waits .dot, .hg { animation: none; } }
  .ctl button { display: inline-flex; align-items: center; gap: .4em; }
  .ctl .stop { color: #f09595; }
  header { display: flex; align-items: center; gap: 1em; padding: .7em 1.2em; border-bottom: 1px solid var(--line);
    background: var(--panel); position: sticky; top: 0; z-index: 5; flex-wrap: wrap; }
  .brand { display: flex; align-items: center; gap: .6em; color: var(--gold2); }
  .right { display: flex; align-items: center; gap: .6em; margin-left: auto; flex-wrap: wrap; }
  @media (max-width: 899px) {
    header { position: static; gap: .5em; } /* the bar at the bottom goes everywhere: the part you open has the whole screen */
    /* one line: what is said in the settings (reading the library, up to date) is not said here too */
    .brand strong, .scan, .fine, .ctl button span { display: none; } .ctl button { min-width: 44px; justify-content: center; }
    .ctl { flex-wrap: nowrap; } .right { width: auto !important; }
  }
  @media (max-width: 899px) { .ver em { display: none; } .state { font-size: 0 !important; padding: .5rem !important; } .state .dot { width: 10px; height: 10px; } }
  main { padding: 1.2em 1.6em; max-width: none; margin: 0; }
</style>
