<script>
  // The toolbox: everything that helps to understand or repair, each in its own folded card that loads when opened.
  import Count from './Count.svelte';
  import { api, localize } from './api.js';
  import { t, colon, dec, locale } from './i18n.svelte.js';

  import Machine from './Machine.svelte';
  let open = $state({});
  let res = $state({});
  let busy = $state({});
  let appSel = $state('');
  const NAMES = { radarr: 'Radarr', sonarr: 'Sonarr' };
  const handled = $derived((res.unreadable_done?.items ?? []).filter((x) => ['asked', 'forgotten', 'rescan'].includes(x.done)).length);
  const PHASES = { 'job:prepare': 'Preparation', 'job:process': 'Download job', 'job:finalize': 'Assembly', 'dl:queued': 'Waiting in the downloader queue', 'dl:download': 'Downloading', 'dl:post': 'Unpacking by the downloader', 'dl:analyse': 'Analysing the download',
    'dl:look': 'Reading the start of a version', 'dl:measure': 'Measuring a version', 'job:scan': 'Reading of the library', 'job:house': 'Upkeep', 'job:preflight': 'Start-up checks' };
  const fmt = (s) => (s >= 3600 ? dec(s / 3600) + ' h' : s >= 60 ? Math.round(s / 60) + ' min' : Math.round(s) + ' s');

  const KINDS = {
    path: 'A file cannot be found', space: 'Not enough disk space', changed: 'The file changed during the work', score: 'The Radarr/Sonarr score would drop',
    verify: 'The new file did not pass the checks (retried by itself)', network: 'A service does not answer', clients: 'The downloader had a problem', unsupported: 'Format not handled', nothing: 'Nothing better found', error: 'Another error',
  };
  const ACTIONS = {
    rescan: 'Look for the file again', remove: 'Forget this file', free_space: 'Free some space and retry', retry: 'Try another version', ignore: 'Leave as it is',
    test: 'Test the services', fresh: 'Start again from zero', scan: 'Scan the libraries again',
  };

  async function run(name, path, method = 'GET', body) {
    busy[name] = true;
    try {
      res[name] = await api(path, method, body, 120000);
    } catch (e) {
      res[name] = { error: String(e.message ?? e) };
    }
    busy[name] = false;
  }
  const LOADERS = {
    tofix: () => run('tofix', '/api/tofix'),
    timings: () => run('timings', '/api/timings'),
    advice: () => loadAdvice(false),
    selfcheck: () => run('selfcheck', '/api/selfcheck', 'POST'),
    penalties: () => run('penalties', '/api/penalties'),
    indexers: () => run('indexers', '/api/indexers'),
    testsearch: () => run('testsearch', '/api/test-search', 'POST'),
    paths: () => run('paths', '/api/check-paths', 'POST'),
    tools: () => run('tools', '/api/tools'),
    cleanup: () => run('cleanup', '/api/cleanup', 'POST', { dry: true }),
    unreadable: () => run('unreadable', '/api/unreadable'),
    care: () => run('care', '/api/care'),
    doctor: () => run('doctor', '/api/doctor'),
    architect: () => run('architect', '/api/architect'),
    upscaled: () => run('upscaled', '/api/upscaled'),
  };
  function toggle(name) {
    open[name] = !open[name];
    if (open[name] && LOADERS[name] && res[name] === undefined) LOADERS[name]();
  }

  let adviceTimer;
  async function loadAdvice(refresh) {
    busy.advice = true;
    try {
      res.advice = await api('/api/advice' + (refresh ? '?refresh=1' : ''), 'GET', undefined, 60000);
    } catch (e) {
      res.advice = { error: String(e.message ?? e) };
    }
    busy.advice = false;
    clearTimeout(adviceTimer);
    if (res.advice?.pending && open.advice) adviceTimer = setTimeout(() => loadAdvice(false), 3000);
  }

  async function fix(action, kind) {
    if (action === 'check_paths') { open.paths = true; LOADERS.paths(); return; }
    if (action === 'logs') return;
    if (action === 'remove' && !confirm(t('Forget all these files? They come back at the next scan if they still exist.'))) return;
    const g = (res.tofix ?? []).find?.((x) => x.kind === kind);
    if (['ignore', 'fresh'].includes(action) && !confirm(t(ACTIONS[action]) + colon + (g?.count ?? '') + ' ' + t('file|files', g?.count))) return;
    await run('fixed', '/api/fix', 'POST', { action, kind });
    LOADERS.tofix();
  }
  const UNREAD = { both: 'neither Audiograft nor Radarr/Sonarr can read it', missing: 'Audiograft cannot see it: Radarr/Sonarr will check, nothing will be deleted', arr_reads: 'Radarr/Sonarr can read it: kept', arr_unknown: 'Radarr/Sonarr do not answer', gone_everywhere: 'forgotten by Radarr/Sonarr too' }; // shown through t()
  async function deleteUnreadable() {
    const keys = (res.unreadable?.items ?? []).filter((x) => x.status === 'both' || x.status === 'missing' || x.status === 'gone_everywhere').map((x) => x.key);
    if (!keys.length || !confirm(t('Look for a replacement for {n} file nobody can read? The old file stays until the new one is ready and checked.|Look for a replacement for {n} files nobody can read? Each old file stays until the new one is ready and checked.', keys.length).replace('{n}', keys.length))) return;
    await run('unreadable_done', '/api/unreadable/delete', 'POST', { keys });
    LOADERS.unreadable();
  }
  async function fixUpscaled() {
    const keys = (res.upscaled?.rows ?? []).map((x) => x.key);
    if (!keys.length || !confirm(t('Look for a real version of {n} file built from an “upscale”? The present file stays until the new one is ready and checked.|Look for a real version of {n} files built from an “upscale”? Each present file stays until the new one is ready and checked.', keys.length).replace('{n}', keys.length))) return;
    await run('upscaled_done', '/api/upscaled/fix', 'POST', { keys });
    LOADERS.upscaled();
  }
  async function bulk(action) {
    if (!confirm(t('Do this for every matching file?'))) return;
    await run('bulk', '/api/bulk', 'POST', { action, app: appSel });
  }
  // a short text report to paste into a chat with Claude (saves a lot of exploring, so fewer credits)
  let report = $state('');
  async function makeReport() {
    try {
      const r = await fetch('/api/report');
      report = await r.text();
      try { await navigator.clipboard.writeText(report); } catch { /* the text stays on screen */ }
    } catch (e) { report = String(e); }
  }
  let doctorCopied = $state(false);
  async function copyDoctor() {
    try {
      const r = await fetch('/api/doctor.txt');
      const txt = await r.text();
      await navigator.clipboard.writeText(txt);
      doctorCopied = true;
      setTimeout(() => (doctorCopied = false), 3000);
    } catch (e) { /* the text is also shown in the card */ }
  }
  async function applyFix(id) {
    await run('architect_done', '/api/architect/apply', 'POST', { id });
    LOADERS.architect();
  }
  const CAT = { config: 'Configuration', radarr: 'Radarr / Sonarr', intent: 'Asked versus done', risk: 'Upcoming risks', speed: 'Speed' };
  const SEV = { high: 'var(--c-err)', medium: 'var(--c-prep)', low: 'var(--dim)' };
  const say = (r) => (r == null ? '' : r.message ?? r.error ?? (typeof r.done === 'number' ? `${r.done} ${t('file|files', r.done)} ✓` : r.lines?.length ? r.lines.join(' · ') : r.notes?.length ? r.notes.join(' · ') : r.ok === false ? '✗' : '✓'));
  const sign = (n) => (n > 0 ? '+' + n : String(n));
</script>

{#snippet head(name, title, sum)}
  <button class="head" onclick={() => toggle(name)}>
    <span class="ttl">{t(title)}</span><span class="sum">{t(sum)}</span><span class="caret">{open[name] ? '▾' : '▸'}</span>
  </button>
{/snippet}

<div class="card sc" style="margin-bottom:1em">
  {@render head('architect', 'The architect: check the whole software', 'Settings against each other, Radarr/Sonarr import, what you ask versus what is done, upcoming risks')}
  {#if open.architect}
    <button class="small" onclick={LOADERS.architect} disabled={busy.architect}>{t('Run the check again')}</button>
    {#if res.architect?.error}<p class="hint bad">{res.architect.error}</p>{/if}
    {#if res.architect?.report}
      <p class="hint">{res.architect.report.checked} {t('check done|checks done', res.architect.report.checked)} · {(res.architect.report.findings ?? []).length} {t('point|points', (res.architect.report.findings ?? []).length)}</p>
      {#if (res.architect.report.findings ?? []).length === 0}<p class="hint ok">{t('Nothing to report.')}</p>{/if}
      {#each res.architect.report.findings ?? [] as f}
        <div class="grp">
          <b style="color:{SEV[f.severity]}">{f.title}</b> <span class="pill">{t(CAT[f.category] ?? f.category)}</span>
          <div class="hint">{f.detail}</div>
          {#if f.proposal}<div class="hint">→ {f.proposal}</div>{/if}
          {#if f.fix}<button class="small" onclick={() => applyFix(f.id)}>{f.fix.label}</button>{/if}
        </div>
      {/each}
      {#if res.architect_done?.said}<p class="hint ok">✓ {res.architect_done.said}</p>{/if}
    {/if}
  {/if}
</div>

<div class="card sc" style="margin-bottom:1em">
  {@render head('doctor', 'The doctor: why it fails', 'Failure causes grouped, with leads, and a report to copy for Claude')}
  {#if open.doctor}
    <button class="primary" onclick={copyDoctor}>{doctorCopied ? t('Copied!') : t('Copy the report for Claude')}</button>
    <button class="small" onclick={LOADERS.doctor} disabled={busy.doctor}>{t('Refresh')}</button>
    {#if res.doctor?.error}<p class="hint bad">{res.doctor.error}</p>{/if}
    {#if res.doctor?.report}
      <p class="hint">{t('Files that failed over the last 7 days')}{colon}{Math.round(res.doctor.report.fail_rate * 100)} % · {t('24 h')}{colon}{res.doctor.report.failed_24h ?? 0} {t('failure|failures', res.doctor.report.failed_24h ?? 0)}, {res.doctor.report.applied_24h ?? 0} {t('succeeded', res.doctor.report.applied_24h ?? 0)}</p>
      {#each res.doctor.report.findings ?? [] as f}
        <div class="grp">
          <b style="color:{SEV[f.severity]}">{f.title}</b> <span class="pill">{f.count}</span>
          <span class="hint">{t('24 h')}{colon}{f.recent} · {t('last hour')}{colon}{f.last_hour}</span>
          {#if f.files}<div class="hint" class:ok={f.healed === f.files}>{f.healed} / {f.files} {t('film fixed since|films fixed since', f.healed)}{f.wave ? ' · ⚠ ' + t('many films at once right now') : ''}</div>{/if}
          {#if f.tried}<div class="hint">{t('What Audiograft tried by itself (successes / tries)')}{colon}{f.tried.replace('the same again', t('the same again')).replace('another version', t('another version')).replace('a new search', t('a new search'))}</div>{/if}
          {#each f.hypotheses ?? [] as h}<div class="hint">• {t('probable cause')}{colon}{h}</div>{/each}
          {#each f.try_first ?? [] as h}<div class="hint">→ {t('to try')}{colon}{h}</div>{/each}
        </div>
      {/each}
      {#if res.doctor.journal?.length}
        <details><summary class="hint">{t("Doctor's journal")}</summary>
          {#each res.doctor.journal.slice(-15) as l}<div class="hint">{l}</div>{/each}
        </details>
      {/if}
    {/if}
  {/if}
</div>

<div class="card" style="margin-bottom:1em">
  <button class="primary" onclick={makeReport}>{t('Copy a short report for Claude')}</button>
  <span class="hint">{t('One click: the state of Audiograft in a few lines, to paste in the chat instead of explaining.')}</span>
  {#if report}<pre class="rep">{report}</pre>{/if}
</div>
<div class="zones">
  <div class="zone" style="--z:var(--c-err)">
    <h2>{t('Needs fixing')}</h2>
  <div class="card sc">
    {@render head('tofix', 'Files to fix', t('Files that need a hand, with the right button'))}
    {#if open.tofix}
      {#if busy.tofix && !res.tofix}<p class="hint">…</p>{/if}
      {#if res.tofix?.error}<p class="hint bad">{res.tofix.error}</p>{/if}
      {#if res.tofix?.length === 0}<p class="hint ok">{t('Nothing to fix.')}</p>{/if}
      {#each res.tofix?.error ? [] : (res.tofix ?? []) as g}
        <div class="grp">
          <b>{t(KINDS[g.kind] ?? g.kind)}</b> <span class="pill">{g.count}</span>
          {#if g.auto}<span class="hint">{t('Audiograft tries again by itself.')}</span>{/if}
          <div class="row">
            {#each g.actions.filter((a) => a !== 'logs') as a}
              <button class="small" onclick={() => fix(a, g.kind)}>{t(ACTIONS[a] ?? (a === 'check_paths' ? 'Check the folders' : a))}</button>
            {/each}
          </div>
          <details><summary class="hint">{t('See the files')}</summary>
            {#each g.items as f}<div class="hint">• {f.title} — {f.note}</div>{/each}
          </details>
        </div>
      {/each}
      {#if res.fixed}<p class="hint">{say(res.fixed)}</p>{/if}
    {/if}
  </div>

  <div class="card sc">
    {@render head('upscaled', 'Files built from an “upscale”', '“AI Upscale” versions: to replace with a real one')}
    {#if open.upscaled}
      {#if busy.upscaled && !res.upscaled}<p class="hint">…</p>{/if}
      {#if res.upscaled?.rows?.length === 0}<p class="hint ok">{t('No file made from an upscale.')}</p>{/if}
      {#each res.upscaled?.rows ?? [] as x}
        <div class="hint">• <b>{x.title}</b> — {x.release}</div>
      {/each}
      {#if res.upscaled?.rows?.length}
        <button class="small" onclick={fixUpscaled}>{t('Look for a real version (the present one stays until then)')}</button>
        <p class="hint">{t('Nothing is deleted: the old file only leaves once the new one is ready and checked. Its sound may be used again. “Upscale” versions are never taken again.')}</p>
      {/if}
      {#if res.upscaled_done}{#each res.upscaled_done.rows ?? [] as x}<div class="hint">{x.title}{colon}{x.done === 'asked' ? t('another version is looked for') : say(x.done)}</div>{/each}{/if}
    {/if}
  </div>

  <div class="card sc">
    {@render head('machine', 'What your server can do', 'Drives, network, Internet, processor and graphics chips, measured for real')}
    {#if open.machine}<Machine />{/if}
  </div>
  <div class="card sc">
    {@render head('care', 'Integrity and cleaning', 'Films checked, damaged films, cleaned files')}
    {#if open.care}
      {#if busy.care && !res.care}<p class="hint">…</p>{/if}
      {#if res.care?.error}<p class="hint bad">{res.care.error}</p>{/if}
      {#if res.care?.total != null}
        {@const c = res.care}
        <div class="cz">
          <div><b class="g"><Count n={c.ok + c.slight} /></b><small>{t('checked', c.ok + c.slight)} / {c.total}</small></div>
          <div><b class:r={c.damaged > 0}><Count n={c.damaged} /></b><small>{t('damaged', c.damaged)}</small></div>
          <div><b>{c.cpu_waiting}</b><small>{t('waits for the processor|wait for the processor', c.cpu_waiting)}</small></div>
          <div><b class="g"><Count n={c.cleaned} /></b><small>{t('clean', c.cleaned)} / {c.total}</small></div>
        </div>
        {#if c.now}<p class="hint">{t(c.now.what === 'cleaning' ? 'Cleaning' : 'Checking')}{colon}<b>{c.now.title}</b>{c.now.pct ? ' · ' + Math.round(c.now.pct) + ' %' : ''}{c.now.gpu ? ' · ' + t('graphics chip') : ''}</p>{/if}
        {#if c.improving && c.cpu_waiting}<p class="hint">{t('Films the chip cannot read (AV1): the start and the end first, the whole film once nothing is left to improve.')}{c.light ? ' ' + t('Start and end already checked') + colon + c.light : ''}</p>{/if}
        {#if c.gpu_problem}<p class="hint bad">{t('Graphics chip')}{colon}{t(c.gpu_problem)}</p>{/if}
        {#each c.bad ?? [] as x}<div class="hint">• <b>{x.title}</b> — {x.detail}</div>{/each}
        {#if (c.glitchy ?? []).length}<details><summary class="hint">{c.slight} {t('with a small harmless glitch')}</summary>{#each c.glitchy as x}<div class="hint">• {x.title} — {x.detail}</div>{/each}</details>{/if}
        <button class="small" onclick={LOADERS.care} disabled={busy.care}>{t('Refresh')}</button>
      {/if}
    {/if}
    {@render head('unreadable', 'Unreadable files', 'The ones Audiograft cannot read: can Radarr/Sonarr read them?')}
    {#if open.unreadable}
      {#if busy.unreadable && !res.unreadable}<p class="hint">…</p>{/if}
      {#if res.unreadable?.error}<p class="hint bad">{res.unreadable.error}</p>{/if}
      {#if res.unreadable?.items?.length === 0}<p class="hint ok">{t('No unreadable file.')}</p>{/if}
      {#each res.unreadable?.items ?? [] as x}
        <div class="hint">• {x.title} — {t(UNREAD[x.status] ?? x.status)}{x.error ? ' (' + x.error + ')' : ''}</div>
      {/each}
      {#if (res.unreadable?.items ?? []).some((x) => x.status === 'both' || x.status === 'missing' || x.status === 'gone_everywhere')}
        <button class="small" onclick={deleteUnreadable}>{t('Look for a replacement for those nobody can read')}</button>
      {/if}
      {#if res.unreadable_done}<p class="hint">{handled} {t('handled', handled)}</p>{/if}
    {/if}
  </div>

  <div class="card sc">
    {@render head('selfcheck', 'Full diagnostic', t('Every service, folder, tool and cleanup checked in one go'))}
    {#if open.selfcheck}
      <button class="small" onclick={LOADERS.selfcheck} disabled={busy.selfcheck}>{busy.selfcheck ? t('Checking…') : t('Check again')}</button>
      {#if res.selfcheck?.error}<p class="hint bad">{res.selfcheck.error}</p>{/if}
      {#each Array.isArray(res.selfcheck) ? res.selfcheck : [] as r}
        <div class="ln"><span class:ok={r.ok} class:bad={!r.ok}>{r.ok ? '✓' : '✗'}</span> <b>{r.what}</b> <span class="hint">{r.message}</span></div>
      {/each}
    {/if}
  </div>

  <div class="card sc">
    {@render head('paths', 'Check the folders', t('Are the movie, series and download folders visible from here?'))}
    {#if open.paths}
      <button class="small" onclick={LOADERS.paths} disabled={busy.paths}>{t('Check again')}</button>
      {#each Array.isArray(res.paths) ? res.paths : [] as p}
        <div class="ln"><span class:ok={p.ok} class:bad={!p.ok}>{p.ok ? '✓' : '✗'}</span> <b>{p.what}</b> <span class="hint">{p.path}{p.error ? ' — ' + p.error : ''}</span></div>
      {/each}
    {/if}
  </div>

  <div class="card sc">
    {@render head('testsearch', 'Test the search', t('Searches a known title to see that Prowlarr and Radarr answer'))}
    {#if open.testsearch}
      <button class="small" onclick={LOADERS.testsearch} disabled={busy.testsearch}>{busy.testsearch ? t('Searching…') : t('Run the test')}</button>
      {#each res.testsearch?.steps ?? [] as s}
        <div class="ln"><span class:ok={s.ok} class:bad={!s.ok}>{s.ok ? '✓' : '✗'}</span> {s.what} <span class="hint">({s.seconds} s) {s.message}</span></div>
      {/each}
      {#if res.testsearch?.error}<p class="hint bad">{res.testsearch.error}</p>{/if}
    {/if}
  </div>

  </div>
  <div class="zone" style="--z:var(--c-ready)">
    <h2>{t('Upkeep')}</h2>
  <div class="card sc">
    {@render head('cleanup', 'Download cleanup', t('Leftovers of Audiograft in SABnzbd and in its download folder'))}
    {#if open.cleanup}
      <p class="hint">{t('Audiograft removes by itself, every 5 minutes, what it downloaded and no longer needs (only its own category, never what Radarr/Sonarr download). Here you can see what is left and clean at once.')}</p>
      {#if res.cleanup?.error}<p class="hint bad">{res.cleanup.error}</p>{/if}
      {#if res.cleanup && !res.cleanup.error}
        {#if res.cleanup.dry}
          {#each res.cleanup.items ?? [] as x}<div class="ln hint">{x}</div>{/each}
          {#if !(res.cleanup.items ?? []).length}<p class="hint ok">{t('Nothing to clean: all is tidy.')}</p>{/if}
        {:else}
          <p class="hint ok">{(res.cleanup.items ?? []).length} {t('leftover removed|leftovers removed', (res.cleanup.items ?? []).length)}</p>
          {#each res.cleanup.items ?? [] as x}<div class="ln hint">{x}</div>{/each}
        {/if}
      {/if}
      <div class="row">
        <button class="small" onclick={LOADERS.cleanup} disabled={busy.cleanup}>{t('Look again')}</button>
        <button class="small primary" onclick={() => confirm(t('Remove what is listed here from the download drive?')) && run('cleanup', '/api/cleanup', 'POST', { dry: false })} disabled={busy.cleanup}>{t('Clean now')}</button>
      </div>
    {/if}
  </div>

  <div class="card sc">
    {@render head('bulk', 'Group actions', t('Act on many files at once'))}
    {#if open.bulk}
      <label class="field"><span>{t('For')}</span>
        <select bind:value={appSel}><option value="">{t('Movies and series')}</option><option value="radarr">{t('Movies')}</option><option value="sonarr">{t('Series')}</option></select></label>
      <div class="row">
        <button class="small" onclick={() => bulk('search')}>{t('Search every waiting file')}</button>
        <button class="small" onclick={() => bulk('approve')}>{t('Approve every file waiting for approval')}</button>
        <button class="small" onclick={() => bulk('retry')}>{t('Try again the files without a source or in error')}</button>
        <button class="small" onclick={() => bulk('recheck')}>{t('Look again at the finished files')}</button>
      </div>
      {#if res.bulk}<p class="hint">{res.bulk.queued ?? 0} {t('file put in line|files put in line', res.bulk.queued ?? 0)}{res.bulk.error ? ' — ' + res.bulk.error : ''}</p>{/if}
    {/if}
  </div>

  <div class="card sc">
    {@render head('import', 'Import settings', t('Copy settings from Radarr, Sonarr and Prowlarr'))}
    {#if open.import}
      <p class="hint">{t('Fills in Audiograft wishes from the quality profile you use most, and the downloaders from Radarr, Sonarr and Prowlarr.')}</p>
      <div class="row">
        <button class="small" onclick={() => confirm(t('Your video and audio wishes will be replaced by those of the profile. Go on?')) && run('imp', '/api/import/radarr', 'POST')}>{t('From Radarr')}</button>
        <button class="small" onclick={() => confirm(t('Your video and audio wishes will be replaced by those of the profile. Go on?')) && run('imp', '/api/import/sonarr', 'POST')}>{t('From Sonarr')}</button>
        <button class="small" onclick={() => run('imp', '/api/import-clients', 'POST')}>{t('Import the downloaders')}</button>
      </div>
      {#if res.imp}<p class="hint">{say(res.imp)}</p>{/if}
    {/if}
  </div>

  <div class="card sc">
    {@render head('tools', 'Software tools', t('ffmpeg, mkvmerge and the others: versions and update'))}
    {#if open.tools}
      {#each Object.entries(res.tools?.versions ?? {}) as [n, v]}<div class="ln"><b>{n}</b> <span class="hint">{localize({ message: v }).message}</span></div>{/each}
      {#if res.tools?.check}<p class="hint">{t('Checked once a day, and updated by themselves')} · {res.tools.check.running ? t('Under way') : res.tools.check.at ? t('last check') + ' ' + new Date(res.tools.check.at * 1000).toLocaleString(locale()) : t('not checked yet')}{#each res.tools.check.messages ?? [] as m}<br />{m}{/each}</p>{/if}
      <button class="small" onclick={async () => { await run('toolsUp', '/api/tools/update', 'POST'); setTimeout(() => run('tools', '/api/tools'), 1500); }}>{t('Update the tools now')}</button>
      {#if res.toolsUp}<p class="hint">{say(res.toolsUp)}</p>{/if}
    {/if}
  </div>
  <div class="card sc">
    {@render head('indexers', 'Indexers', t('Which ones are really useful, and how fast they answer'))}
    {#if open.indexers && res.indexers}
      {#if res.indexers.used}
        <p class="hint">{res.indexers.used} {t('versions really used were compared with what each indexer had.')} {t('The smallest useful group')}{colon}<b>{(res.indexers.best ?? []).join(' + ')}</b> ({res.indexers.best_pct} %)</p>
      {:else}<p class="hint">{t('Nothing here yet.')}</p>{/if}
      {#each (res.indexers.rows ?? []).filter((x) => x.had || x.asked) as x}
        <div class="ln ix"><span><b>{x.name}</b> <span class="hint">{x.asked ? `${dec(x.secs, 1)} s · ${Math.round(x.results)} ${t('result|results', Math.round(x.results))}${x.fails ? ` · ${x.fails} ${t('failure|failures', x.fails)}` : ''}` : ''}</span></span><b>{x.pct} %{x.only ? ` · ${x.only} ${t('only there')}` : ''}</b></div>
      {/each}
      {#if res.indexers.looks && res.indexers.looks.ok + res.indexers.looks.failed + res.indexers.looks.useless}
        <p class="hint">{t('Start of the Usenet versions')}{colon}{res.indexers.looks.ok} {t('read', res.indexers.looks.ok)} · {res.indexers.looks.useless} {t('unusable, avoided', res.indexers.looks.useless)} · {res.indexers.looks.failed} {t('not readable, downloaded as before', res.indexers.looks.failed)} · {Math.round(res.indexers.looks.saved_gb)} {t('GB not downloaded', res.indexers.looks.saved_gb)}</p>
      {/if}
    {/if}
  </div>
  <div class="card sc">
    {@render head('penalties', 'Penalised versions', t('What your profile punishes, and by how much'))}
    {#if open.penalties}
      <p class="hint">{t('A version carrying one of these custom formats is never used as the video of a file; its sound can still be used.')}</p>
      {#each res.penalties?.profiles ?? [] as p}
        <div class="grp">
          <b>{NAMES[p.app] ?? p.app} · {p.name}</b> <span class="hint">{t('minimum')} {p.min} · {t('stops at')} {p.cutoff}</span>
          {#each p.formats as f}<div class="ln"><span>{f[0]}</span><b class:bad={f[1] < 0} class:ok={f[1] > 0}>{sign(f[1])}</b></div>{/each}
        </div>
      {/each}
    {/if}
  </div>

  </div>
  <div class="zone" style="--z:var(--c-prep)">
    <h2>{t('Understanding')}</h2>
  <div class="card sc">
    {@render head('advice', 'Advice', t('What to change in your Radarr/Sonarr profile to get better results'))}
    {#if open.advice}
      <button class="small" onclick={() => loadAdvice(true)}>{t('Analyse again')}</button>
      {#if res.advice?.pending}<p class="hint">{t('Analysing your library… this can take a minute.')}</p>{/if}
      {#if res.advice?.error}<p class="hint bad">{res.advice.error}</p>{/if}
      {#each res.advice?.profiles ?? [] as p}
        <div class="grp">
          <b>{NAMES[p.app] ?? p.app} · {p.profile}</b> {#if p.items != null}<span class="hint">{p.items} {t('file|files', p.items)}</span>{/if}
          {#if p.error}<div class="hint bad">{p.error}</div>{/if}
          {#each p.advice ?? [] as a}<div class="adv {a.level}">• {a.text}</div>{/each}
          {#if p.best_menu}<div class="hint">{t('Best score with what indexers offer')}{colon}<b>{p.best_menu.score}</b></div>{/if}
          {#if p.best_any}<div class="hint">{t('Best score that could exist')}{colon}<b>{p.best_any.score}</b></div>{/if}
        </div>
      {/each}
    {/if}
  </div>

  <div class="card sc">
    {@render head('timings', 'Where the time goes', t('Average time of every step, to spot what slows things down'))}
    {#if open.timings}
      {#if res.timings?.error}<p class="hint bad">{res.timings.error}</p>{/if}
      {#each (Array.isArray(res.timings) ? res.timings : []) as x}
        <div class="ln hint"><b>{t(PHASES[x.phase] ?? x.phase)}</b> · {x.n}× · {t('average')} {fmt(x.total / Math.max(1, x.n))} · {t('longest')} {fmt(x.max)}</div>
      {/each}
      {#if Array.isArray(res.timings) && !res.timings.length}<p class="hint">{t('Nothing measured yet.')}</p>{/if}
      <div class="row"><button onclick={() => run('timings', '/api/timings')}>{t('Look again')}</button></div>
    {/if}
  </div>

  </div>
</div>

<style>
  .cz { display: grid; grid-template-columns: repeat(auto-fit, minmax(110px, 1fr)); gap: .5em; margin: .5em 0; }
  .cz div { border: 1px solid #242424; border-radius: 12px; padding: .45em .7em; }
  .cz b { display: block; font-size: 1.35em; }
  .cz b.g { color: var(--c-done); }
  .cz b.r { color: var(--c-err); }
  .cz small { color: var(--dim); }
  .rep { white-space: pre-wrap; font-size: .8em; color: var(--dim); max-height: 14em; overflow: auto; }
  .zones { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 1em; align-items: start; }
  .zone { border: 1px solid var(--z); border-radius: 14px; padding: .6em .9em; }
  .zone h2 { color: var(--z); margin: .2em 0 .6em; font-size: 1.1em; }
  @media (max-width: 1100px) { .zones { grid-template-columns: 1fr; } }
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 1em; align-items: start; }
  .sc { padding: .2em 1.1em; }
  .head { display: grid; grid-template-columns: 1fr auto; gap: .1em .8em; width: 100%; text-align: left; background: transparent; border: 0; padding: .8em 0; }
  .head:hover:not(:disabled) { border: 0; }
  .ttl { font-weight: 600; font-size: 1.05em; }
  .sum { grid-column: 1; color: var(--dim); font-size: .85em; }
  .caret { grid-row: 1; grid-column: 2; color: var(--gold2); }
  .small { padding: .3em .7em; font-size: .85em; }
  .grp { padding: .6em 0; border-top: 1px solid var(--line); }
  .ln { display: flex; flex-wrap: wrap; gap: .5em; justify-content: flex-start; padding: .2em 0; }
  .adv { font-size: .9em; margin: .3em 0; } .adv.warning { color: var(--warn); } .adv.error, .adv.bad { color: var(--bad); }
  .pill { font-size: .78em; padding: .05em .6em; border-radius: 99px; border: 1px solid var(--gold); color: var(--gold2); }
</style>
