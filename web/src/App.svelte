<script>
  import { api } from './lib/api.js';
  import { t, i18n } from './lib/i18n.svelte.js';
  import Library from './lib/Library.svelte';
  import Settings from './lib/Settings.svelte';
  import Activity from './lib/Activity.svelte';
  import History from './lib/History.svelte';
  import Tools from './lib/Tools.svelte';
  import Bilan from './lib/Bilan.svelte';
  import { applyColors } from './lib/colors.js';
  applyColors();

  let tab = $state('activity');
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

  async function refresh() {
    try {
      snap = await api('/api/state');
      offline = false;
    } catch {
      offline = true;
    }
  }

  async function scan() {
    await api('/api/scan', 'POST');
    refresh();
  }

  // Live: the server pushes the state the moment it changes (Server-Sent Events). If the stream breaks, the browser
  // reconnects by itself; meanwhile a slow poll keeps the page honest.
  $effect(() => {
    refresh();
    let es;
    try {
      es = new EventSource('/api/events');
      es.addEventListener('state', (e) => {
        snap = JSON.parse(e.data);
        offline = false;
      });
      es.onerror = () => (offline = true);
    } catch {
      /* no EventSource: the slow poll below is enough */
    }
    const slow = setInterval(refresh, 30000);
    return () => {
      es?.close();
      clearInterval(slow);
    };
  });

  const tabs = [
    ['activity', 'Activity'],
    ['library', 'Library'],
    ['history', 'History'],
    ['settings', 'Settings'],
    ['tools', 'Tools'],
  ];
</script>

<header>
  <div class="brand">
    <img src="/logo.svg" alt="" width="30" height="30" />
    <strong>Audiograft</strong>
    {#if snap}<span class="pill" title={snap.version}>{t('Version')} {snap.release ?? snap.version}</span>{/if}
  </div>
  <nav>
    {#each tabs as [id, label]}
      <button class:active={tab === id} onclick={() => (tab = id)}>{t(label)}</button>
    {/each}
  </nav>
  <div class="right">
    <Bilan compact onopen={() => (tab = 'activity')} />
    {#if offline}<span class="bad">{t('No answer from Audiograft')}</span>{/if}
    {#if updMsg}<span class="pill gold">{updMsg}</span>
    {:else if upd?.auto_state}<span class="pill gold">{t(upd.auto_state)}</span>
    {:else if upd?.newer}<button class="primary" onclick={install} title={upd.published}>{t('Update')} → {upd.published}</button>
    {:else if upd && !upd.error}<span class="pill">{t('Up to date')}</span>{/if}
    {#if upd?.refused}<span class="bad" title={upd.refused}>{t('A new version kept stopping and was put aside')}</span>{/if}
    {#if snap?.scan?.running}<span class="pill gold">{snap.scan.note}</span>{/if}
    <button class="primary" onclick={scan} disabled={snap?.scan?.running}>{t('Scan library')}</button>
    <button onclick={() => (i18n.lang = i18n.lang === 'fr' ? 'en' : 'fr')}>{i18n.lang === 'fr' ? 'EN' : 'FR'}</button>
  </div>
</header>

<main>
  {#if tab === 'library'}
    <Library {snap} />
  {:else if tab === 'settings'}
    <Settings />
  {:else if tab === 'history'}
    <History />
  {:else if tab === 'tools'}
    <Tools />
  {:else}
    <Activity />
  {/if}
</main>

<style>
  header { display: flex; align-items: center; gap: 1em; padding: .7em 1.2em; border-bottom: 1px solid var(--line);
    background: var(--panel); position: sticky; top: 0; z-index: 5; flex-wrap: wrap; }
  .brand { display: flex; align-items: center; gap: .6em; color: var(--gold2); }
  nav { display: flex; gap: .4em; flex: 1; }
  nav button { background: transparent; border-color: transparent; }
  nav button.active { border-color: var(--gold); color: var(--gold2); }
  .right { display: flex; align-items: center; gap: .6em; }
  main { padding: 1.2em 1.6em; max-width: none; margin: 0; }
</style>
