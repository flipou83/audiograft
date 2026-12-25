<script>
  // The programs of the assistant: found on the network, read from a backup, or typed. A connection is saved as soon as
  // its test succeeds; one that already works is never changed by a search or a backup.
  import { api, localize } from './api.js';
  import { t, colon } from './i18n.svelte.js';

  let { info, fresh = false, onchange } = $props();
  const P = [
    ['radarr', 'Radarr', 'Your films', ''], ['sonarr', 'Sonarr', 'Your series', ''],
    ['prowlarr', 'Prowlarr', 'Asks all your indexers', 'Without it, Radarr and Sonarr do the searches: slower, one after the other.'],
    ['sabnzbd', 'SABnzbd', 'Downloads from Usenet', ''], ['qbittorrent', 'qBittorrent', 'Downloads torrents', ''],
    ['tdarr', 'Tdarr', 'Converts files (optional)', ''], ['bazarr', 'Bazarr', 'Finds subtitles (optional)', ''],
  ];
  const KEYS = { radarr: 'Settings > General', sonarr: 'Settings > General', prowlarr: 'Settings > General', sabnzbd: 'Config > General', bazarr: 'Settings > General' };
  let found = $state([]);
  let looking = $state(false);
  let looked = $state(false);
  let form = $state({});
  let open = $state('');
  let msg = $state({});
  let read = $state([]);
  let sending = $state('');
  let own = $state({ name: '', url: '', api_key: '', protocol: 'usenet' });
  let ownMsg = $state('');

  const st = (s) => info?.programs?.[s] ?? {};
  const spot = (s) => found.find((f) => f.svc === s);
  const field = (s) => (form[s] ??= { url: spot(s)?.url || (fresh ? '' : st(s).url) || '', api_key: '', username: st(s).user || '', password: '' });

  async function look(wide) {
    looking = true;
    try {
      found = (await api('/api/setup/find', 'POST', { wide }, 60000)).found;
      for (const f of found) if (form[f.svc] && !form[f.svc].url) form[f.svc].url = f.url;
    } catch { /* nothing found */ }
    looking = false;
    looked = true;
  }
  $effect(() => { if (fresh) look(false); });

  async function connect(s) {
    const f = field(s);
    msg[s] = t('Testing...');
    const sec = s === 'qbittorrent' ? { url: f.url, username: f.username, password: f.password } : { url: f.url, api_key: f.api_key };
    if (s === 'tdarr') delete sec.api_key;
    for (const k of ['api_key', 'password']) if (sec[k] === '') delete sec[k]; // an empty box: the one saved is used
    try {
      const r = await api(`/api/test/${s}`, 'POST', sec, 60000);
      if (r.ok) {
        await api('/api/settings', 'POST', { [s]: { ...sec, enabled: true } });
        open = '';
        await onchange();
        dispatchEvent(new Event('ag-settings'));
      }
      msg[s] = (r.ok ? '✓ ' : '✗ ') + r.message;
    } catch (e) { msg[s] = '✗ ' + e.message; }
  }

  // the file is read by the server, then thrown away; what it holds of secret never comes back here
  async function send(e) {
    const files = [...e.currentTarget.files];
    e.currentTarget.value = '';
    for (const file of files) {
      sending = file.name;
      try {
        const res = await fetch('/api/setup/backup', { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: file });
        const r = localize(await res.json());
        read = [...read, ...(r.ok ? r.found.map((x) => ({ ...x, file: file.name })) : [{ file: file.name, state: 'error', message: r.message }])];
        for (const x of r.found ?? []) if (x.state === 'address') form[x.svc] = { url: x.url ?? '', api_key: '', username: x.user ?? '', password: '' };
      } catch (err) { read = [...read, { file: file.name, state: 'error', message: err.message }]; }
    }
    sending = '';
    await onchange();
  }
  const nameOf = (s) => (s === 'usenet' ? t('Usenet account') : P.find((p) => p[0] === s)?.[1] ?? '');
  const SAYS = { ok: 'connected', kept: 'already connected, not changed', address: 'read, but nothing answers at this address: correct it', key: 'read, but the account does not answer' };

  async function addOwn() {
    ownMsg = t('Testing...');
    try {
      const r = await api('/api/setup/indexer', 'POST', { ...own }, 40000);
      if (r.ok) {
        const s = await api('/api/settings');
        await api('/api/settings', 'POST', { indexers: [...(s.indexers ?? []), { ...own, name: own.name || own.url.replace(/^https?:\/\/(www\.|api\.)?/, '').split('/')[0], enabled: true }] });
        own = { name: '', url: '', api_key: '', protocol: own.protocol };
        await onchange();
      }
      ownMsg = (r.ok ? '✓ ' : '✗ ') + r.message;
    } catch (e) { ownMsg = '✗ ' + e.message; }
  }
</script>

<div class="row">
  <button onclick={() => look(true)} disabled={looking}>{looking ? t('Searching your network...') : t('Search all my network')}</button>
  <label class="up"><input type="file" multiple accept=".zip,.ini,.xml,.conf" onchange={send} /><span>{sending ? t('Reading') + ' ' + sending : t('Read a backup')}</span></label>
</div>
<p class="hint">{t('A backup of Radarr, Sonarr, Prowlarr or SABnzbd (System > Backup) gives me the addresses and the keys. The file is erased once read.')}</p>
{#each read as r}
  <div class="rd" class:ok={r.state === 'ok'} class:bad={r.state === 'error'} class:warn={r.state === 'address' || r.state === 'key'}>{r.svc ? nameOf(r.svc) : r.file}{colon}{r.message ?? t(SAYS[r.state])}</div>
{/each}

<div class="ps">
  {#each P as [s, name, what, without]}
    {@const on = st(s).on}
    <div class="p" class:on>
      <button class="h" onclick={() => { field(s); open = open === s ? '' : s; }} aria-expanded={open === s}>
        <span><b>{name}</b><small>{t(what)}</small></span>
        <em class={on ? 'g' : spot(s) ? 'y' : ''}>{on ? t('connected') : spot(s) ? t('found: key to give') : looked || !looking ? t('not connected') : '…'}</em>
      </button>
      {#if open === s}
        <div class="f">
          <label class="field"><span>{t('Address (with the port)')}</span><input bind:value={form[s].url} placeholder="http://192.168.1.20:7878" autocapitalize="off" spellcheck="false" /></label>
          {#if s === 'qbittorrent'}
            <label class="field"><span>{t('User name')}</span><input bind:value={form[s].username} autocapitalize="off" /></label>
            <label class="field"><span>{t('Password')}</span><input type="password" autocomplete="off" bind:value={form[s].password} /></label>
          {:else if s !== 'tdarr'}
            <label class="field"><span>{t('API key')} — {name}{colon}{t(KEYS[s])}</span><input type="password" autocomplete="off" placeholder={st(s).key ? '********' : ''} bind:value={form[s].api_key} /></label>
          {/if}
          <button class="primary" onclick={() => connect(s)}>{t('Connect')}</button>
        </div>
      {/if}
      {#if msg[s]}<p class="m" class:ok={msg[s].startsWith('✓')} class:bad={msg[s].startsWith('✗')}>{msg[s]}</p>{/if}
      {#if without && !on && open === s}<p class="hint">{t(without)}</p>{/if}
    </div>
  {/each}
</div>

{#if !st('prowlarr').on}
  <details>
    <summary>{t('Add an indexer without Prowlarr')}{info?.indexers ? ` (${info.indexers})` : ''}</summary>
    <div class="f two">
      <label class="field"><span>{t('Address')}</span><input bind:value={own.url} placeholder="https://api.example.com" autocapitalize="off" spellcheck="false" /></label>
      <label class="field"><span>{t('API key')}</span><input type="password" autocomplete="off" bind:value={own.api_key} /></label>
      <label class="field"><span>{t('Name')}</span><input bind:value={own.name} /></label>
      <label class="field"><span>{t('Kind')}</span><select bind:value={own.protocol}><option value="usenet">Usenet (Newznab)</option><option value="torrent">Torrent (Torznab)</option></select></label>
      <button class="primary" onclick={addOwn}>{t('Connect')}</button>
      {#if ownMsg}<p class="m" class:ok={ownMsg.startsWith('✓')} class:bad={ownMsg.startsWith('✗')}>{ownMsg}</p>{/if}
    </div>
  </details>
{/if}

<style>
  .up { display: inline-flex; border: 1px solid var(--c); border-radius: 8px; padding: .45em .9em; cursor: pointer; color: var(--c); }
  .up:focus-within { outline: 2px solid var(--c); }
  .up input { position: absolute; opacity: 0; width: 1px; height: 1px; }
  .rd { border-left: 2px solid currentColor; padding: .1em .7em; margin: .3em 0; font-size: .9em; }
  .ps { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 330px), 1fr)); gap: .6em; margin-top: .8em; align-items: start; }
  .p { border: 1px solid #2b3338; border-radius: 10px; min-width: 0; }
  .p.on { border-color: #3b6d11; }
  .h { display: flex; justify-content: space-between; align-items: center; gap: .6em; width: 100%; background: transparent; border: 0; padding: .6em .8em; text-align: left; min-height: 48px; }
  .h b { font-weight: 600; }
  small { display: block; color: var(--dim); font-size: .82em; }
  em { font-style: normal; font-size: .8em; border-radius: 99px; padding: .15em .7em; background: #2b3338; color: #cbd5d1; text-align: center; }
  em.g { background: #86efac; color: #000; } em.y { background: #fcd34d; color: #000; }
  .f { padding: 0 .8em .8em; }
  .m { margin: 0; padding: 0 .8em .7em; font-size: .88em; }
  .p .hint { padding: 0 .8em .6em; margin: 0; }
  details { margin-top: .9em; border: 1px solid #2b3338; border-radius: 10px; }
  summary { padding: .7em .8em; cursor: pointer; }
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 0 .8em; align-items: end; }
</style>
