<script>
  // Every other setting, drawn from one list: a title per card, then one line per setting.
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';

  const ORDERS = ['worst_video', 'lowest_score', 'oldest', 'lossy_only', 'one_language', 'biggest'];
  const LEVELS = ['nice', 'important', 'required'];
  // kind: bool | int | num | text | pass | list (comma separated) | json | sel
  const CARDS = [
    { title: 'Engine', hint: 'How Audiograft works through your library.', fields: [
      { k: 'mode', kind: 'sel', label: 'After the download', opts: ['semi', 'auto'], hint: 'semi = you approve each change; auto = Audiograft applies it by itself' },
      { k: 'auto_search', kind: 'bool', label: 'Search automatically' },
      { k: 'concurrency', kind: 'int', label: 'Simultaneous workers (1 to 8)' },
      { k: 'search_order', kind: 'sel', label: 'Order of the files', opts: ORDERS },
      { k: 'scan_interval_minutes', kind: 'int', label: 'Scan the libraries every N minutes (0 = never by itself)' },
      { k: 'max_items_per_run', kind: 'int', label: 'Most files per round (0 = no limit)' },
      { k: 'recheck_days', kind: 'int', label: 'Look again at a finished file after N days' },
      { k: 'retry_days', kind: 'int', label: 'Retry a failed file after N days' },
    ] },
    { title: 'Prowlarr', test: 'prowlarr', fields: [
      { k: 'prowlarr.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'prowlarr.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'prowlarr.api_key', kind: 'pass', label: 'API key' },
    ] },
    { title: 'SABnzbd', test: 'sabnzbd', fields: [
      { k: 'sabnzbd.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'sabnzbd.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'sabnzbd.api_key', kind: 'pass', label: 'API key' },
      { k: 'sabnzbd.category', kind: 'text', label: 'Category' },
    ] },
    { title: 'qBittorrent', test: 'qbittorrent', fields: [
      { k: 'qbittorrent.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'qbittorrent.username', kind: 'text', label: 'User name' },
      { k: 'qbittorrent.password', kind: 'pass', label: 'Password' },
      { k: 'qbittorrent.category', kind: 'text', label: 'Category' },
      { k: 'qbittorrent.save_path', kind: 'text', label: 'Download folder (as qBittorrent sees it)' },
    ] },
    { title: 'Tdarr', test: 'tdarr', fields: [
      { k: 'tdarr.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'tdarr.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'tdarr.library_movies', kind: 'text', label: 'Movies library (identifier)' },
      { k: 'tdarr.library_tv', kind: 'text', label: 'TV library (identifier)' },
    ] },
    { title: 'Search', fields: [
      { k: 'search.source', kind: 'sel', label: 'Where to search', opts: ['auto', 'prowlarr', 'arr'] },
      { k: 'search.grab_via', kind: 'sel', label: 'How to download', opts: ['direct', 'auto', 'prowlarr'] },
      { k: 'search.protocol_priority', kind: 'sel', label: 'Usenet or torrent', opts: ['arr', 'usenet', 'torrent', 'usenet_only', 'torrent_only'] },
      { k: 'search.max_candidates', kind: 'int', label: 'Versions tried per file' },
      { k: 'search.full_scan_max', kind: 'int', label: 'Versions downloaded in full to be measured, at most' },
      { k: 'search.min_seeders', kind: 'int', label: 'Fewest seeders for a torrent' },
      { k: 'search.indexer_timeout', kind: 'int', label: 'Time allowed to an indexer (seconds)' },
      { k: 'search.prowlarr_max_results', kind: 'int', label: 'Most results asked from Prowlarr' },
      { k: 'search.probe_mode', kind: 'sel', label: 'Look inside versions before choosing', opts: ['none', 'header', 'full'] },
      { k: 'search.probe_top_n', kind: 'int', label: 'How many versions to look inside' },
      { k: 'search.probe_mb', kind: 'int', label: 'Megabytes read when looking inside' },
      { k: 'search.precheck_names', kind: 'bool', label: 'Check the names of the versions first' },
      { k: 'search.respect_profile_min_score', kind: 'bool', label: 'Respect the minimum score of the Radarr/Sonarr profile' },
    ] },
    { title: 'Download', fields: [
      { k: 'download.keep_versions', kind: 'bool', label: 'Keep the downloaded versions while a file is being worked on' },
      { k: 'download.cache_max_gb', kind: 'num', label: 'Most space for kept versions, in GB (0 = no limit)' },
      { k: 'download.max_hours', kind: 'num', label: 'Give up a download after N hours' },
      { k: 'download.stall_minutes', kind: 'int', label: 'A stuck download is abandoned after N minutes' },
      { k: 'download.torrent_start_minutes', kind: 'int', label: 'A torrent must start within N minutes' },
      { k: 'download.torrent_max_minutes', kind: 'int', label: 'A torrent must finish within N minutes' },
    ] },
    { title: 'After the merge', fields: [
      { k: 'after.protect', kind: 'sel', label: 'Protect the original file', opts: ['auto', 'never', 'always'] },
      { k: 'after.keep_backup', kind: 'bool', label: 'Keep a copy of the original file' },
      { k: 'after.backup_dir', kind: 'text', label: 'Folder for those copies' },
      { k: 'after.work_dir', kind: 'text', label: 'Work folder (fast disk)' },
      { k: 'after.archive_dir', kind: 'text', label: 'Archive folder' },
      { k: 'after.delete_donor', kind: 'bool', label: 'Delete the downloaded versions once used' },
      { k: 'after.rename_to_match', kind: 'bool', label: 'Rename the file so Radarr/Sonarr scores it well' },
      { k: 'after.require_score_not_lower', kind: 'bool', label: 'Refuse a change that lowers the Radarr/Sonarr score' },
      { k: 'after.keep_unused_versions', kind: 'bool', label: 'Keep versions that were not used' },
      { k: 'after.backup_days', kind: 'int', label: 'Keep copies for N days' },
    ] },
    { title: 'Checks', fields: [
      { k: 'checks.verify_video_hash', kind: 'bool', label: 'Check that the video was not altered' },
      { k: 'checks.duration_tolerance_s', kind: 'num', label: 'Duration difference allowed (seconds)' },
      { k: 'checks.max_shift_s', kind: 'num', label: 'Largest audio shift corrected (seconds)' },
      { k: 'checks.sync_tolerance_ms', kind: 'num', label: 'Sync difference allowed (milliseconds)' },
      { k: 'checks.sync_every_min', kind: 'int', label: 'Sync check every N minutes of film' },
    ] },
    { title: 'Video wishes', hint: 'Lists are typed with commas, best first (for example: av1, hevc, h264).', fields: [
      { k: 'preferences.follow_arr_profile', kind: 'bool', label: 'Follow the Radarr/Sonarr profile' },
      { k: 'preferences.optimize_arr_score', kind: 'bool', label: 'Aim for the best Radarr/Sonarr score' },
      { k: 'preferences.video.never_downgrade', kind: 'bool', label: 'Never take a worse video than the current one' },
      { k: 'preferences.video.codec_order', kind: 'list', label: 'Codec order' },
      { k: 'preferences.video.codec_level', kind: 'sel', label: 'Importance of the codec', opts: LEVELS },
      { k: 'preferences.video.resolution_order', kind: 'list', label: 'Resolution order' },
      { k: 'preferences.video.resolution_level', kind: 'sel', label: 'Importance of the resolution', opts: LEVELS },
      { k: 'preferences.video.hdr_order', kind: 'list', label: 'HDR order' },
      { k: 'preferences.video.hdr_level', kind: 'sel', label: 'Importance of HDR', opts: LEVELS },
      { k: 'preferences.video.max_gb', kind: 'num', label: 'Largest file in GB (0 = no limit)' },
      { k: 'preferences.video.min_mbps', kind: 'num', label: 'Lowest video bit rate in Mb/s (0 = none)' },
      { k: 'preferences.video.max_mbps', kind: 'num', label: 'Highest video bit rate in Mb/s (0 = none)' },
      { k: 'preferences.video.remux_cap.enabled', kind: 'bool', label: 'Never exceed a share of the Remux size' },
      { k: 'preferences.video.remux_cap.percent', kind: 'num', label: 'Share of the Remux size, in %' },
    ] },
    { title: 'Audio wishes', hint: 'Lists are typed with commas (for example: fr, en).', fields: [
      { k: 'preferences.audio.keep_original_language', kind: 'bool', label: 'Always keep the original language' },
      { k: 'preferences.audio.languages', kind: 'list', label: 'Languages wanted' },
      { k: 'preferences.audio.remove_languages', kind: 'list', label: 'Languages to remove' },
      { k: 'preferences.audio.remove_codecs', kind: 'list', label: 'Audio codecs to remove' },
      { k: 'preferences.audio.pair_lossless', kind: 'bool', label: 'Pair a lossless track with a compatible one' },
    ] },
    { title: 'Folders seen differently', hint: 'Only if Audiograft and Radarr/Sonarr/your downloader do not see the same folder names. A JSON list, for example [{"from":"/data/movies","to":"/movies"}].', fields: [
      { k: 'path_maps.arr', kind: 'json', label: 'Radarr/Sonarr folders' },
      { k: 'path_maps.download', kind: 'json', label: 'Download folders' },
    ] },
    { title: 'Access', hint: 'Leave both empty to open the page without a password.', fields: [
      { k: 'auth.username', kind: 'text', label: 'User name' },
      { k: 'auth.password', kind: 'pass', label: 'Password' },
    ] },
  ];

  let vals = $state(null);
  let msg = $state('');
  let tests = $state({});

  const get = (o, path) => path.split('.').reduce((a, k) => (a == null ? undefined : a[k]), o);
  function put(o, path, v) {
    const ks = path.split('.');
    let cur = o;
    for (const k of ks.slice(0, -1)) cur = cur[k] ??= {};
    cur[ks[ks.length - 1]] = v;
  }

  $effect(() => {
    api('/api/settings').then((s) => {
      const out = {};
      for (const c of CARDS) for (const f of c.fields) {
        let v = get(s, f.k);
        if (f.kind === 'list') v = (v ?? []).join(', ');
        else if (f.kind === 'json') v = JSON.stringify(v ?? []);
        out[f.k] = v ?? (f.kind === 'bool' ? false : '');
      }
      vals = out;
    }).catch((e) => (msg = String(e)));
  });

  async function save() {
    msg = '';
    const body = {};
    try {
      for (const c of CARDS) for (const f of c.fields) {
        let v = vals[f.k];
        if (f.kind === 'int') v = Math.round(Number(v) || 0);
        else if (f.kind === 'num') v = Number(v) || 0;
        else if (f.kind === 'list') v = String(v).split(',').map((x) => x.trim()).filter(Boolean);
        else if (f.kind === 'json') v = JSON.parse(v || '[]');
        put(body, f.k, v);
      }
    } catch (e) {
      msg = t('A list of folders is not valid JSON') + ': ' + e.message;
      return;
    }
    try {
      await api('/api/settings', 'POST', body);
      msg = t('Saved');
    } catch (e) {
      msg = String(e);
    }
  }

  async function test(svc) {
    tests[svc] = t('Testing...');
    const sec = svc;
    try {
      const r = await api(`/api/test/${svc}`, 'POST', { url: vals[sec + '.url'], api_key: vals[sec + '.api_key'], username: vals[sec + '.username'], password: vals[sec + '.password'] }, 60000);
      tests[svc] = (r.ok ? '✓ ' : '✗ ') + r.message;
    } catch (e) {
      tests[svc] = '✗ ' + e.message;
    }
  }
</script>

{#if vals}
  <div class="grid">
    {#each CARDS as c}
      <div class="card">
        <h3>{t(c.title)}</h3>
        {#if c.hint}<p class="hint">{t(c.hint)}</p>{/if}
        {#each c.fields as f}
          {#if f.kind === 'bool'}
            <label class="check"><input type="checkbox" bind:checked={vals[f.k]} /> {t(f.label)}</label>
          {:else if f.kind === 'sel'}
            <label class="field"><span>{t(f.label)}</span>
              <select bind:value={vals[f.k]}>{#each f.opts as o}<option value={o}>{o}</option>{/each}</select></label>
            {#if f.hint}<p class="hint">{t(f.hint)}</p>{/if}
          {:else if f.kind === 'int' || f.kind === 'num'}
            <label class="field"><span>{t(f.label)}</span><input type="number" step={f.kind === 'num' ? 'any' : '1'} bind:value={vals[f.k]} /></label>
          {:else if f.kind === 'pass'}
            <label class="field"><span>{t(f.label)}</span><input type="password" autocomplete="off" bind:value={vals[f.k]} /></label>
          {:else}
            <label class="field"><span>{t(f.label)}</span><input type="text" bind:value={vals[f.k]} /></label>
          {/if}
        {/each}
        {#if c.test}
          <button onclick={() => test(c.test)}>{t('Test')}</button>
          <span class="hint">{tests[c.test] ?? ''}</span>
        {/if}
      </div>
    {/each}
  </div>
  <div class="row">
    <button class="primary" onclick={save}>{t('Save all these settings')}</button>
    <span class="hint">{msg}</span>
  </div>
{:else}
  <p class="hint">{msg || '...'}</p>
{/if}

<style>
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 1em; margin-top: 1em; }
</style>
