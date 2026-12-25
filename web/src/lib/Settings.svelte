<script>
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import ScoringPanel from './ScoringPanel.svelte';
  import SettingsMore from './SettingsMore.svelte';
  import PointsCalc from './PointsCalc.svelte';
  import Colors from './Colors.svelte';
  import ScreenChoice from './ScreenChoice.svelte';
  import { unsaved } from './live.svelte.js';

  // Two columns: the sections on the left, the settings of the chosen section on the right
  const SECTIONS = [
    ['conn', 'Connections'], ['engine', 'Engine'], ['search', 'Search and wishes'], ['after', 'After the download'],
    ['score', 'Scoring'], ['colors', 'Colours'], ['other', 'Folders and access'],
  ];
  // acc: the sections fold one under the other (the unified page) instead of a list on the left
  let { acc = false } = $props();
  let openSec = $state({});
  const hide = (k) => (acc ? !openSec[k] : section !== k);
  let section = $state('conn');
  let filter = $state('');
  let form = $state(null);
  let message = $state('');
  let tests = $state({ radarr: '', sonarr: '' });
  let busy = $state({ radarr: false, sonarr: false });
  let more = $state({}); // the lists of settings of each section: the one button saves them too
  let read = null; // what the server said when the page was opened: only what was changed since is sent back

  $effect(() => {
    api('/api/settings').then((s) => { s.after ??= {}; read = copy(s); form = s; }).catch((e) => (message = String(e)));
  });

  const copy = (x) => JSON.parse(JSON.stringify(x));
  const num = (v) => (v === '' || v == null ? undefined : Number(v)); // an emptied box changes nothing (it is not a 0)

  // what this page edits: the server keeps everything else as it is
  const edited = (f) => ({
    radarr: f.radarr,
    sonarr: f.sonarr,
    search: {
      avoid_penalized_video: f.search.avoid_penalized_video,
      penalty_block_at: num(f.search.penalty_block_at),
      avoid_fake_4k: f.search.avoid_fake_4k,
    },
    after: {
      name_tag: f.after.name_tag || 'AudioGraft',
      tag_manage: f.after.tag_manage !== false,
      tag_score: num(f.after.tag_score ?? 1000),
    },
    scoring: { use_local: f.scoring.use_local, refresh_hours: num(f.scoring.refresh_hours) },
  });

  function changed(now, was) {
    const out = {};
    for (const [k, v] of Object.entries(now)) {
      if (v === undefined || JSON.stringify(v) === JSON.stringify(was?.[k])) continue;
      out[k] = v && typeof v === 'object' && !Array.isArray(v) ? changed(v, was?.[k]) : v;
    }
    return out;
  }

  // the page must not reload itself on what was typed here and not saved
  const waiting = () => { try { return !!(form && read && Object.values(changed(edited(copy(form)), edited(read))).some((v) => Object.keys(v).length)); } catch { return true; } };
  $effect(() => { unsaved.add(waiting); return () => unsaved.delete(waiting); });

  async function save() {
    message = '';
    for (const part of Object.values(more)) {
      const wrong = await part?.save();
      if (wrong) { message = wrong; return; }
    }
    try {
      // only what was changed here is sent: a page left open for days must not put back old values
      const now = copy(form);
      await api('/api/settings', 'POST', changed(edited(now), edited(read)));
      read = now;
      message = t('Saved');
    } catch (e) {
      message = String(e.message ?? e);
    }
  }

  async function test(svc) {
    busy[svc] = true;
    tests[svc] = t('Testing...');
    try {
      const r = await api(`/api/test/${svc}`, 'POST', { url: form[svc].url, api_key: form[svc].api_key }, 60000);
      tests[svc] = (r.ok ? '✓ ' : '✗ ') + r.message;
    } catch (e) {
      tests[svc] = '✗ ' + e.message;
    }
    busy[svc] = false;
  }
</script>

{#snippet hd(k)}
  {#if acc}
    <button class="sechd" class:on={openSec[k]} onclick={() => (openSec[k] = !openSec[k])}>
      <span>{t(SECTIONS.find((x) => x[0] === k)[1])}</span><span class="cv">{openSec[k] ? '▴' : '▾'}</span>
    </button>
  {/if}
{/snippet}

{#if !form}
  <p class="hint">{message || '...'}</p>
{:else}
  <div class="layout" class:acc>
    {#if !acc}
    <nav class="nav">
      <input placeholder={t('Search')} bind:value={filter} />
      {#each SECTIONS.filter(([, l]) => !filter || t(l).toLowerCase().includes(filter.toLowerCase())) as [k, label]}
        <button class:on={section === k} onclick={() => (section = k)}>{t(label)}</button>
      {/each}
    </nav>
    {/if}

    <div class="pane">
      <div class="row as"><button onclick={() => dispatchEvent(new Event('ag-assistant'))}>{t('Open the assistant')}</button><span class="hint">{t('Questions, steps and backups to set everything up. Nothing changes before the end.')}</span></div>
      {@render hd('conn')}
      <div class="sec" class:hide={hide('conn')}>
        <div class="grid">
          {#each ['radarr', 'sonarr'] as svc}
            <div class="card">
              <h3>{svc === 'radarr' ? 'Radarr' : 'Sonarr'} — {t('Connection')}</h3>
              <label class="check"><input type="checkbox" bind:checked={form[svc].enabled} /> {t('Enabled')}</label>
              <label class="field"><span>{t('Address (with the port)')}</span><input bind:value={form[svc].url} placeholder="http://192.168.1.20:7878" /></label>
              <label class="field"><span>{t('API key')}</span><input type="password" bind:value={form[svc].api_key} /></label>
              <div class="row">
                <button onclick={() => test(svc)} disabled={busy[svc]}>{t('Test')}</button>
                <span class:ok={tests[svc].startsWith('✓')} class:bad={tests[svc].startsWith('✗')}>{tests[svc]}</span>
              </div>
            </div>
          {/each}
        </div>
        <SettingsMore flat bind:this={more.conn} only={['Prowlarr', 'Care of the indexers', 'SABnzbd', 'Usenet account', 'qBittorrent', 'qBittorrent (backup)', 'Bazarr', 'Jellyfin', 'Emby', 'Plex', 'Seerr', 'Tdarr']} />
      </div>

      {@render hd('engine')}
      <div class="sec" class:hide={hide('engine')}>
        <SettingsMore flat bind:this={more.engine} only={['Engine', 'Download', 'Torrent line']} />
      </div>

      {@render hd('search')}
      <div class="sec" class:hide={hide('search')}>
        <SettingsMore flat bind:this={more.search} only={['Search', 'Video wishes', 'Audio wishes']} />
        <PointsCalc />
        <div class="card">
          <h3>{t('Penalised versions')}</h3>
          <p class="hint">{t('A version rated very low in your profile (a fake 4K upscale at -10000, for example) is never used as the video of a file. Its sound can still be used.')}</p>
          <label class="check"><input type="checkbox" bind:checked={form.search.avoid_penalized_video} /> {t('Never take the video of a version that my profile penalises')}</label>
          <label class="field"><span>{t('Penalised means a score at or below')}</span><input type="number" bind:value={form.search.penalty_block_at} /></label>
          <label class="check"><input type="checkbox" bind:checked={form.search.avoid_fake_4k} /> {t('Also refuse fake 4K (upscale in the name, or 2160p without HDR)')}</label>
        </div>
      </div>

      {@render hd('after')}
      <div class="sec" class:hide={hide('after')}>
        <SettingsMore flat bind:this={more.after} only={['After the merge', 'Checks', 'File integrity', 'Cleaning of the files', 'Comparison and map', 'Waiting line of Radarr and Sonarr', 'Points of the sound tracks']} />
        <div class="card">
          <h3>{t('Audiograft tag')}</h3>
          <p class="hint">{t('Every file Audiograft makes gets this tag in its name. Audiograft creates the matching custom format in Radarr/Sonarr itself, gives it points in your profiles, keeps it in place, and raises the points if needed so a processed file is never rated below zero.')}</p>
          <label class="field"><span>{t('Tag in the file name (off = none)')}</span><input bind:value={form.after.name_tag} placeholder="AudioGraft" /></label>
          <label class="field"><span>{t('Points given to the tag (a release that is really better can still beat it)')}</span><input type="number" bind:value={form.after.tag_score} placeholder="1000" /></label>
          <label class="check"><input type="checkbox" checked={form.after.tag_manage !== false} onchange={(e) => (form.after.tag_manage = e.currentTarget.checked)} /> {t('Let Audiograft create and maintain the custom format in Radarr/Sonarr')}</label>
        </div>
      </div>

      {@render hd('score')}
      <div class="sec" class:hide={hide('score')}>
        <div class="card">
          <h3>{t('Copy of the Radarr/Sonarr scoring system')}</h3>
          <p class="hint">{t('Audiograft keeps a local copy of the custom formats and profile scores of Radarr and Sonarr. It reads them again at every start-up, then every day, and tells you what changed.')}</p>
          <label class="check"><input type="checkbox" bind:checked={form.scoring.use_local} />
            {t('Work out scores here instead of asking Radarr/Sonarr every time (only when the copy matches their scores)')}</label>
          <label class="field"><span>{t('Check for changes every N hours (0 = only when Audiograft starts)')}</span>
            <input type="number" min="0" bind:value={form.scoring.refresh_hours} /></label>
          <ScoringPanel />
        </div>
      </div>

      {@render hd('colors')}
      <div class="sec" class:hide={hide('colors')}><div class="card"><ScreenChoice /></div><Colors /></div>

      {@render hd('other')}
      <div class="sec" class:hide={hide('other')}>
        <SettingsMore flat bind:this={more.other} only={['Access', 'Updates', 'Watch by Claude', 'Folders seen differently']} />
      </div>

      {#if acc ? Object.keys(openSec).some((k) => k !== 'colors' && openSec[k]) : section !== 'colors'}
        <div class="row savebar">
          <button class="primary" onclick={save}>{t('Save')}</button>
          <span class="hint">{message}</span>
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .layout { display: grid; grid-template-columns: 230px minmax(0, 1fr); gap: 1.2em; align-items: start; --accent: var(--acc, #5eead4); }
  .nav { position: sticky; top: 4.5em; border: 1px solid #1e1e1e; border-radius: 12px; padding: 8px; display: grid; gap: 2px; }
  .nav input { margin-bottom: .4em; }
  .nav button { text-align: left; background: transparent; border: 1px solid transparent; border-radius: 99px; color: #8a928f; padding: 6px 12px; }
  .nav button.on { color: var(--accent); border-color: var(--accent); }
  .as { margin-bottom: .8em; }
  .sec.hide { display: none; }
  .layout.acc { display: block; }
  .sechd { display: flex; justify-content: space-between; width: 100%; margin: 0 0 .5em; padding: .7em 1em; border-radius: 10px; background: #000; border: 1px solid #1a1a1a; color: var(--text); text-align: left; }
  .sechd.on { border-color: var(--accent); }
  .sechd .cv { color: var(--dim); }
  .grid, .pane :global(.grid) { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(420px, 100%), 1fr)); gap: 1em; align-items: start; }
  .savebar { margin-top: 1em; position: sticky; bottom: 0; background: #000; padding: .7em 0; z-index: 2; }
  @media (max-width: 900px) { .layout { grid-template-columns: 1fr; } .nav { position: static; } }
</style>
