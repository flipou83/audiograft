<script>
  // History: a summary over a chosen period on top, then three columns: results and causes, the list, and the
  // before -> after sheet of the chosen file. Files whose new version failed the checks repair themselves.
  import { api, every } from './api.js';
  import { t, dec, locale, unit } from './i18n.svelte.js';
  import { tidy, mbps, codecName, langName } from './names.js';

  const PAGE = 200;
  const PERIODS = [['hour', '1 h'], ['day', "Aujourd'hui"], ['week', '7 days'], ['month', '30 days'], ['all', 'Total']];
  const CAUSES = { video: 'Different video', sync: 'Sound out of sync', audio: 'Audio problem', flags: 'HDR/Atmos flags', other: 'Other' };
  let period = $state('day');
  let bilan = $state(null);
  let repair = $state([]);
  let causes = $state({});
  let view = $state('applied'); // applied | repair | failed | nothing
  let cause = $state('');
  let query = $state('');
  let rows = $state([]);
  let total = $state(0);
  let counts = $state({});
  let loading = $state(false);
  let sel = $state(null);
  let sheet = $state(false); // on a phone, the sheet of the chosen file rises from the bottom
  const STEP = 5; // the list shows a few lines at a time
  let limit = $state(STEP);
  let showEp = $state(false);
  let selG = $state(''); // the season group shown on the right ('' = a single file)
  const EP = /^(.*?)\s+S(\d{1,2})E(\d{1,3})$/;
  // Episodes of the same season are shown as one line: "Show S01 (12 episodes)"
  let groups = $derived.by(() => {
    const out = [], idx = new Map();
    for (const r of view === 'repair' ? [] : rows) {
      const m = EP.exec(r.title);
      if (!m) { out.push({ id: 'f' + r.id, title: r.title, rows: [r], group: false }); continue; }
      const id = `${m[1]}|${+m[2]}`;
      let g = idx.get(id);
      if (!g) { g = { id, title: `${m[1]} S${String(+m[2]).padStart(2, '0')}`, rows: [], group: true }; idx.set(id, g); out.push(g); }
      g.rows.push(r);
    }
    return out;
  });
  const sizeOf = (r) => r.size_after ?? r.size_before ?? null;
  const sumSize = (rs) => rs.reduce((a, r) => a + (sizeOf(r) ?? 0), 0);
  const sumDelta = (rs) => rs.reduce((a, r) => a + (delta(r) ?? 0), 0);
  let curG = $derived(selG ? groups.find((g) => g.id === selG) ?? null : null);
  function pickGroup(g) { sheet = true; showEp = false; if (g.group) { selG = g.id; sel = g.rows[0]; } else { selG = ''; sel = g.rows[0]; } }
  function count(rs, f) { const m = {}; for (const r of rs) { const k = f(r); if (k) m[k] = (m[k] ?? 0) + 1; } return Object.entries(m); }
  let msg = $state('');
  let ticket = 0;

  async function loadBilan() {
    try {
      const r = await api(`/api/history-bilan?period=${period}&tz=${new Date().getTimezoneOffset()}`, 'GET', undefined, 30000);
      bilan = r.bilan; repair = r.repair ?? []; causes = r.causes ?? {};
    } catch { /* keep what is shown */ }
  }
  $effect(() => { void period; loadBilan(); return every(loadBilan, 30000); });

  async function load(append) {
    if (view === 'repair') { rows = []; total = repair.length; return; }
    const mine = ++ticket;
    loading = true;
    const qs = new URLSearchParams({ outcome: view, q: query, limit: String(PAGE), offset: String(append ? rows.length : 0) });
    try {
      const r = await api('/api/changes?' + qs, 'GET', undefined, 30000);
      if (mine !== ticket) return;
      const here = new Set(append ? rows.map((x) => x.id) : []);
      rows = append ? rows.concat((r.rows ?? []).filter((x) => !here.has(x.id))) : (r.rows ?? []);
      total = r.total ?? 0;
      counts = r.counts ?? {};
      if (!append) { sel = rows[0] ?? null; selG = ''; }
    } catch { /* keep what is shown */ } finally { if (mine === ticket) loading = false; }
  }
  $effect(() => { void [view, query, cause]; limit = STEP; sheet = false; });
  $effect(() => { void [view, query]; const id = setTimeout(() => load(false), 250); return () => clearTimeout(id); });

  let shown = $derived(view === 'repair' ? repair.filter((r) => (!cause || r.cause === cause) && (!query || r.title.toLowerCase().includes(query.toLowerCase()))) : rows);
  let count_ = $derived(view === 'repair' ? shown.length : groups.length);
  async function next() {
    limit += STEP;
    if (view !== 'repair' && limit > groups.length && total > rows.length) await load(true);
  }
  let selRepair = $derived(view === 'repair' ? (sel && sel.cause ? sel : shown[0] ?? null) : null);
  let selRow = $derived(view !== 'repair' ? sel ?? null : null);

  async function again(keys) {
    try { for (const k of keys) await api(`/api/items/${encodeURIComponent(k)}/search`, 'POST', {}); msg = t('Search started'); }
    catch (e) { msg = String(e?.message ?? e); }
  }
  async function retryVerifications() {
    try { const r = await api('/api/retry-verifications', 'POST', {}); msg = `${r.queued ?? 0} ${t('files put back in line')}`; loadBilan(); }
    catch (e) { msg = String(e?.message ?? e); }
  }

  async function retryAllFailed() {
    if (!confirm(t('Try again every file that failed or has no source?'))) return;
    try { const r = await api('/api/retry-failed', 'POST', {}); msg = `${r.queued ?? 0} ${t('files put back in line')}`; loadBilan(); }
    catch (e) { msg = String(e?.message ?? e); }
  }
  async function reanalyseAll() {
    if (!confirm(t('Start ALL the analyses again, finished files included? Files being worked on right now are left alone.'))) return;
    try { const r = await api('/api/reanalyse-all', 'POST', {}); msg = `${r.queued ?? 0} ${t('files put back in line')}`; loadBilan(); }
    catch (e) { msg = String(e?.message ?? e); }
  }
  async function cleanLanguages() {
    if (!confirm(t('Search again every file that holds a language you did not ask for?'))) return;
    try { const r = await api('/api/retry-unwanted-languages', 'POST', {}); msg = `${r.queued ?? 0} ${t('files with unwanted languages put back in line')}`; }
    catch (e) { msg = String(e?.message ?? e); }
  }

  // colours of the legend for the text of a codec / sound / language
  function pill(s) {
    const u = String(s).toUpperCase();
    const V = [['AV1', 'av1'], ['HEVC', 'hevc'], ['H265', 'hevc'], ['X265', 'hevc'], ['H264', 'h264'], ['X264', 'h264'], ['AVC', 'h264']];
    for (const [k, c] of V) if (u.startsWith(k)) return `var(--v-${c})`;
    const A = [['DDP', 'ddp'], ['DD+', 'ddp'], ['PLUS', 'ddp'], ['ATMOS', 'truehd'], ['TRUEHD', 'truehd'], ['DTSHD', 'dtshd'], ['DTS_X', 'dtsx'], ['E-AC', 'ddp'], ['DTS-HD', 'dtshd'], ['DTS:X', 'dtsx'], ['DTS', 'dts'], ['FLAC', 'flac'], ['AAC', 'aac'], ['OPUS', 'opus'], ['AC3', 'ac3'], ['AC-3', 'ac3']];
    for (const [k, c] of A) if (u.includes(k)) return `var(--a-${c})`;
    if (/\b(FR|FRA|FRE|FRENCH)\b/.test(u)) return 'var(--l-fr)';
    if (/\b(EN|ENG|ENGLISH)\b/.test(u)) return 'var(--l-en)';
    return 'var(--a-other)';
  }
  const gb = (n) => (n == null ? '?' : dec((n / 1e9), 1) + '\u00a0' + unit('GB'));
  const big = (n) => { const a = Math.abs(n ?? 0); return a >= 1e12 ? dec((n / 1e12), 2) + ' ' + unit('TB') : dec((n / 1e9), a >= 1e11 ? 0 : 1) + ' ' + unit('GB'); };
  const when = (ts) => new Date(ts * 1000).toLocaleString(locale(), { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
  const delta = (r) => (r.size_before != null && r.size_after != null ? r.size_after - r.size_before : null);
  const dtxt = (d) => (d == null ? '' : (d < 0 ? '−' : '+') + gb(Math.abs(d)));
  const FAMILY = { Atmos: 'Dolby Atmos', TrueHD: 'Dolby TrueHD', 'DD+': 'Dolby Digital Plus', DD: 'Dolby Digital', AC3: 'Dolby Digital', 'DTS-HD': 'DTS-HD MA' };
  const pct = (a, b) => { const p = (b / a - 1) * 100; return (p < 0 ? '−' : '+') + dec(Math.abs(p), Math.abs(p) < 10 ? 1 : 0) + '\u00a0%'; };
  const dpct = (r) => (r.size_before > 0 && r.size_after != null ? ' · ' + pct(r.size_before, r.size_after) : '');
  // the comparison with the biggest Remux, which is the limit; older lines only have it as a sentence in their note
  function remuxOf(r) {
    const m = /Vid[eé]o :? ?[\d.,]+ M\S+ = (\d+) ?%/.exec(r.note ?? '');
    const x = r.remux ?? (m ? {} : null);
    return x && { ...x, share: x.share || (m ? +m[1] : 0), res: x.res ?? /\d+p/.exec(r.video_after ?? '')?.[0] ?? '' };
  }
  const isRemuxLine = (l) => /^Vid[eé]o :? ?[\d.,]+ M/.test(l);
  const rel = (ts) => { const s = ts - Date.now() / 1000; if (s <= 0) return t('right away'); return s < 3600 ? Math.ceil(s / 60) + ' min' : dec((s / 3600), 1) + ' h'; };
  function plain(line) {
    const m = /^no improvement \(best possible ([\d.\-]+) vs current ([\d.\-]+)\)/.exec(line);
    return m ? `${t('Best combination found')} : ${m[1]} · ${t('your file today')} : ${m[2]}. ${t('Gain needed to change anything')} : +1.` : line;
  }
  let vmax = $derived(bilan ? Math.max(1, ...Object.values(bilan.video_from ?? {}), ...Object.values(bilan.video_to ?? {})) : 1);
  const VK = (k) => ({ AV1: 'av1', HEVC: 'hevc', H265: 'hevc', H264: 'h264', AVC: 'h264' }[k] ?? 'other');
  let vids = $derived(bilan ? [...new Set([...Object.keys(bilan.video_from ?? {}), ...Object.keys(bilan.video_to ?? {})])] : []);
  let nRepair = $derived(repair.length);
  // Which tracks of the new file were ADDED: the ones that have no match among the tracks of the old file. It is not the
  // position that tells (a better added track is placed first, so the kept ones move down).
  function addedMask(row) {
    const pool = {};
    for (const l of row.audio_before ?? []) pool[l] = (pool[l] ?? 0) + 1;
    return (row.audio_after ?? []).map((l) => {
      if (pool[l] > 0) { pool[l]--; return false; }
      return true;
    });
  }
</script>

<div class="bar">
  <span class="hint">{t('Summary over')}</span>
  {#each PERIODS as [k, label]}<button class="p" class:on={period === k} onclick={() => (period = k)}>{t(label)}</button>{/each}
</div>

{#if bilan}
  <div class="top">
    <div class="box" style="--c:var(--c-done)">
      <h3><span>{t('Space')}</span><span class="hint">{bilan.files} {t('files')}</span></h3>
      <div class="cmp">
        <div><div class="lab">{t('Before')}</div><div class="num old">{big(bilan.size_before)}</div></div>
        <div class="arrow">→</div>
        <div><div class="lab">{t('After')}</div><div class="num">{big(bilan.size_after)}</div></div>
      </div>
      <div class="hint"><span class="sm-g">−{big(bilan.gained)}</span> {t('gained')}{#if bilan.bigger} · {bilan.bigger} {t('bigger files')} (+{big(bilan.lost)}){/if}</div>
    </div>
    <div class="box" style="--c:var(--c-dl)">
      <h3><span>{t('Video')}</span></h3>
      {#each vids as k}
        <div class="vb"><span class="vn">{k}</span>
          <span class="bars"><i style="background:var(--v-{VK(k)});opacity:.4;width:{(bilan.video_from?.[k] ?? 0) / vmax * 100}%"></i><i style="background:var(--v-{VK(k)});width:{(bilan.video_to?.[k] ?? 0) / vmax * 100}%"></i></span>
          <span class="hint">{bilan.video_from?.[k] ?? 0} → <b style="color:var(--v-{VK(k)})">{bilan.video_to?.[k] ?? 0}</b></span></div>
      {:else}<div class="hint">—</div>{/each}
    </div>
    <div class="box" style="--c:var(--c-prep)">
      <h3><span>{t('Audio and languages')}</span></h3>
      <div class="hint">{t('Tracks added over the period')}</div>
      <div class="chips">
        {#each Object.entries(bilan.languages_added ?? {}) as [l, n]}<span class="chip" style="--cc:{pill(l)}">{langName(l) || l} +{n}</span>{/each}
        {#each Object.entries(bilan.audio_added ?? {}) as [k, n]}<span class="chip" style="--cc:{pill(k)}">{FAMILY[k] ?? k} +{n}</span>{/each}
      </div>
    </div>
  </div>
{/if}

<div class="page">
  <div class="side">
    {#each [['applied', 'Changed', 'var(--c-done)', counts.applied], ['repair', 'Repairing by itself', 'var(--c-ready)', nRepair], ['failed', 'Failed', 'var(--c-err)', counts.failed], ['nothing', 'Nothing to change', 'var(--s-big)', counts.nothing]] as [k, label, c, n]}
      <button class:on={view === k} style="--c:{c}" onclick={() => { view = k; cause = ''; }}><span><i class="dot"></i>{t(label)}</span><b>{n ?? 0}</b></button>
    {/each}
    {#if Object.keys(causes).length}
      <div class="lab sp">{t('Causes')}</div>
      {#each Object.entries(causes) as [k, n]}
        <button class:on={cause === k && view === 'repair'} style="--c:var(--c-err)" onclick={() => { view = 'repair'; cause = cause === k ? '' : k; }}><span><i class="dot"></i>{t(CAUSES[k] ?? k)}</span><b>{n}</b></button>
      {/each}
    {/if}
    <div class="sp">
      <button class="primary small" onclick={retryAllFailed}>{t('Try again ALL the failures')}</button>
      <button class="small" onclick={reanalyseAll}>{t('Analyse EVERYTHING again')}</button>
      <button class="small" onclick={cleanLanguages}>{t('Clean the unwanted languages')}</button>
      <button class="small" onclick={retryVerifications}>{t('Retry the failed checks now')}</button>
      <div class="hint">{t('Optional: Audiograft already tries again by itself.')}</div>
      {#if msg}<div class="hint">{msg}</div>{/if}
    </div>
  </div>

  <div class="list">
    <input class="find" placeholder={t('Search')} bind:value={query} />
    {#if shown.length === 0 && !loading}<p class="hint">{t('Nothing here yet.')}</p>{/if}
    {#if view === 'repair'}
      {#each shown.slice(0, limit) as r (r.key)}
        <button class="r" class:sel={selRepair?.key === r.key} style="--c:var(--c-ready)" onclick={() => { sel = r; sheet = true; }}>
          <span class="t">{r.title}</span>
          <span class="chip" style="--cc:var(--c-ready)">{r.gave_up ? t('gave up') : `${t('try')} ${r.tries + 1}/${r.max}`}</span>
        </button>
      {/each}
    {:else}
      {#each groups.slice(0, limit) as g (g.id)}
        {@const gs = g.rows.length > 1 || g.group ? sumSize(g.rows) : sizeOf(g.rows[0])}
        <button class="r" class:sel={g.group ? selG === g.id : (!selG && sel?.id === g.rows[0].id)}
          style="--c:{view === 'failed' ? 'var(--c-err)' : view === 'nothing' ? 'var(--s-big)' : 'var(--c-done)'}" onclick={() => pickGroup(g)}>
          <span class="t">{g.title}{#if g.group} <span class="hint">({g.rows.length} {g.rows.length > 1 ? t('episodes') : t('episode')})</span>{/if}</span>
          <span class="sz">
            {#if gs}{gb(gs)}{#if g.group && g.rows.length > 1} <span class="hint">({gb(gs / g.rows.length)} {t('per episode')})</span>{/if}{:else}<span class="hint">{when(g.rows[0].ts)}</span>{/if}
            {#if g.rows.length === 1 && delta(g.rows[0]) != null}<span class="chip" style="--cc:{delta(g.rows[0]) <= 0 ? 'var(--s-small)' : 'var(--s-big)'}">{dtxt(delta(g.rows[0]))}</span>{/if}
          </span>
        </button>
      {/each}
    {/if}
    <div class="pager">
      {#if count_ > limit || (view !== 'repair' && total > rows.length)}<button onclick={next} disabled={loading}>{t('Show the next 5')}</button>{/if}
      {#if limit > STEP}<button onclick={() => (limit = STEP)}>{t('Show less')}</button>{/if}
    </div>
  </div>

  {#if sheet}<button class="veil" aria-label={t('Close')} onclick={() => (sheet = false)}></button>{/if}
  <div class="fiche" class:open={sheet}>
    <button class="x" aria-label={t('Close')} onclick={() => (sheet = false)}>✕</button>
    {#if selRepair}
      <div class="box" style="--c:var(--c-err)">
        <h3><span>{selRepair.title}</span><span class="hint">{selRepair.gave_up ? t('gave up') : selRepair.next ? `${t('next try in')} ${rel(selRepair.next)}` : t('next try soon')}</span></h3>
        <div class="row2"><span class="chip" style="--cc:var(--c-err)">{t(CAUSES[selRepair.cause] ?? selRepair.cause)}</span>
          <span class="dots">{#each Array(selRepair.max) as _, i}<i class:bad={i < selRepair.tries}></i>{/each}</span>
          <span class="hint">{t('try')} {Math.min(selRepair.tries + 1, selRepair.max)} / {selRepair.max}</span></div>
        <p class="hint">{t('Audiograft puts aside the source that caused it, downloads again and builds the file with another combination. Your original file is never touched.')}</p>
        <div class="hint">{selRepair.note}</div>
        <button class="small primary" onclick={() => again([selRepair.key])}>{t('Try again now')}</button>
      </div>
    {:else if curG && sel && curG.rows.includes(sel) && !showEp}
      {@const rs = curG.rows}
      <div class="box" style="--c:{view === 'failed' ? 'var(--c-err)' : 'var(--c-done)'}">
        <h3><span>{curG.title}</span><span class="hint">{rs.length} {t('episodes')}</span></h3>
        <table>
          <thead><tr><th></th><th>{t('Before')}</th><th>{t('After')}</th></tr></thead>
          <tbody>
            <tr><td>{t('Video')}</td>
              <td>{#each count(rs, (r) => (r.video_before || '').split(' ')[0]) as [k, n]}<span class="chip" style="--cc:{pill(k)}">{codecName(k)} ×{n}</span> {/each}</td>
              <td>{#each count(rs, (r) => (r.video_after || '').split(' ')[0]) as [k, n]}<span class="chip" style="--cc:{pill(k)}">{codecName(k)} ×{n}</span> {/each}</td></tr>
            <tr><td>{t('Added')}</td><td></td>
              <td>{#each count(rs.flatMap((r) => r.added ?? []).map((a) => ({ a })), (x) => x.a) as [k, n]}<span class="chip" style="--cc:{pill(k)}">{tidy(k)} ×{n}</span> {/each}</td></tr>
            <tr><td>{t('Size')}</td><td>{gb(rs.reduce((a, r) => a + (r.size_before ?? 0), 0))}</td>
              <td style="color:{sumDelta(rs) <= 0 ? 'var(--s-small)' : 'var(--s-big)'}">{gb(sumSize(rs))} · {dtxt(sumDelta(rs))}{dpct({ size_before: rs.reduce((a, r) => a + (r.size_before ?? 0), 0), size_after: sumSize(rs) })} <span class="hint">({gb(sumSize(rs) / rs.length)} {t('per episode')})</span></td></tr>
          </tbody>
        </table>
        <div class="lab">{t('Episodes')}</div>
        {#each rs as r (r.id)}
          <button class="ep" onclick={() => { sel = r; showEp = true; }}>
            <span>{EP.exec(r.title)?.[0].replace(/^.*?\s+(S\d+E\d+)$/, '$1')}</span>
            <span class="hint">{gb(sizeOf(r))}</span>
            <span class="chip" style="--cc:{(delta(r) ?? 0) <= 0 ? 'var(--s-small)' : 'var(--s-big)'}">{dtxt(delta(r))}</span>
          </button>
        {/each}
      </div>
    {:else if selRow}
      {@const d = delta(selRow)}
      {@const mask = addedMask(selRow)}
      {#if curG}<button class="link" onclick={() => (showEp = false)}>← {curG.title}</button>{/if}
      <div class="box" style="--c:{view === 'failed' ? 'var(--c-err)' : 'var(--c-done)'}">
        <h3><span>{selRow.title}</span><span class="hint">{when(selRow.ts)}</span></h3>
        <table>
          <thead><tr><th></th><th>{t('Before')}</th><th>{t('After')}</th></tr></thead>
          <tbody>
            {#if selRow.video_before || selRow.video_after}
              <tr><td>{t('Video')}</td>
                <td>{#if selRow.video_before}<span class="chip" style="--cc:{pill(selRow.video_before)}">{tidy(selRow.video_before)}</span>{/if}</td>
                <td>{#if selRow.video_after}<span class="chip" style="--cc:{pill(selRow.video_after)}">{tidy(selRow.video_after)}</span>{/if}</td></tr>
            {/if}
            {#each Array(Math.max((selRow.audio_before ?? []).length, (selRow.audio_after ?? []).length)) as _, i}
              {@const a = (selRow.audio_before ?? [])[i]}{@const b = (selRow.audio_after ?? [])[i]}
              <tr><td>{t('Audio')} {i + 1}</td>
                <td>{#if a}<span class="chip" style="--cc:{pill(a)}">{tidy(a)}</span>{:else}<span class="hint">—</span>{/if}</td>
                <td>{#if b}<span class="chip" style="--cc:{pill(b)}">{tidy(b)}</span>{#if mask[i]} <span class="chip" style="--cc:var(--c-done)">{t('added')}</span>{/if}{:else}<span class="hint">—</span>{/if}</td></tr>
            {/each}
            {#if selRow.size_before != null}
              <tr><td>{t('Size')}</td><td>{gb(selRow.size_before)}</td><td style="color:{d <= 0 ? 'var(--s-small)' : 'var(--s-big)'}">{gb(selRow.size_after)} · {dtxt(d)}{dpct(selRow)}</td></tr>
            {/if}
            {#if remuxOf(selRow)}
              {@const x = remuxOf(selRow)}
              <tr><td>Remux {x.res}</td>
                <td>{#if x.size}{gb(x.size)}{/if}{#if x.kbps}<div class="hint">{mbps(x.kbps / 1000)}</div>{/if}{#if !x.size && !x.kbps}<span class="hint">—</span>{/if}</td>
                <td>{#if x.size && selRow.size_after}{dec(selRow.size_after / x.size * 100, 0)} % {t('of its size')}{/if}
                  {#if x.share}<div class="hint">{t('Video')} : {x.share} % {t('of its bit rate')}{x.limit ? ` (${t('limit')} ${x.limit} %)` : ''}</div>{/if}</td></tr>
            {/if}
            {#if selRow.score_before != null}
              <tr><td>{t('Score')}</td><td>{selRow.score_before}</td><td style="color:{selRow.score_after >= selRow.score_before ? 'var(--c-done)' : 'var(--c-err)'}">{selRow.score_after} · {selRow.score_after > selRow.score_before ? '+' : ''}{selRow.score_after - selRow.score_before}</td></tr>
            {/if}
          </tbody>
        </table>
        {#if selRow.note}
          <div class="lab">{t('Why')}</div>
          {#each selRow.note.split('\n') as line}{#if line.trim() && !isRemuxLine(line)}<div class="hint">{plain(line)}</div>{/if}{/each}
        {/if}
        <div class="act"><button class="small primary" onclick={() => again([selRow.item_key])}>{t('Search again')}</button></div>
      </div>
    {:else}
      <p class="hint">{t('Choose a file in the list.')}</p>
    {/if}
  </div>
</div>

<style>
  .bar { display: flex; flex-wrap: wrap; gap: .4em; align-items: center; margin-bottom: .6em; }
  .p { border-radius: 99px; padding: .15em .9em; }
  .p.on { background: var(--accent, var(--c-dl)); color: #000; border-color: transparent; }
  .top { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: .8em; margin-bottom: .8em; }
  .box { border: 1px solid var(--c); border-radius: 14px; padding: .7em 1em; }
  .box h3 { display: flex; justify-content: space-between; align-items: baseline; margin: 0 0 .5em; color: var(--c); font-size: 1em; }
  .cmp { display: grid; grid-template-columns: 1fr auto 1fr; gap: .8em; align-items: center; }
  .num { font-size: 1.7em; font-weight: 600; } .num.old { color: #cfd3d1; }
  .arrow { color: var(--dim); font-size: 1.4em; }
  .sm-g { color: var(--s-small); }
  .vb { display: grid; grid-template-columns: 3.5em 1fr auto; gap: .6em; align-items: center; padding: .15em 0; }
  .bars i { display: block; height: 5px; border-radius: 9px; margin: 2px 0; }
  .chips { display: flex; gap: 5px; flex-wrap: wrap; margin-top: .4em; }
  .chip { background: var(--cc); color: #000; font-weight: 600; font-size: 11.5px; padding: 1px 9px; border-radius: 99px; white-space: nowrap; }
  .page { display: grid; grid-template-columns: 260px minmax(0, 1fr) minmax(0, 1.3fr); gap: .8em; align-items: start; }
  @media (max-width: 1100px) { .page, .top { grid-template-columns: minmax(0, 1fr); } }
  .side { border: 1px solid #1e1e1e; border-radius: 12px; padding: 8px; }
  .side button { display: flex; justify-content: space-between; width: 100%; text-align: left; border: 1px solid transparent; border-radius: 99px; background: transparent; color: #8a928f; padding: 5px 8px; }
  .side button.on { color: var(--c); border-color: var(--c); }
  .dot { display: inline-block; width: 9px; height: 9px; border-radius: 50%; background: var(--c); margin-right: .5em; }
  .sp { margin-top: 10px; padding: 0 4px; }
  .lab { font-size: .75em; color: var(--dim); margin: .7em 0 .2em; text-transform: uppercase; letter-spacing: .04em; }
  .list .r { display: flex; justify-content: space-between; gap: .6em; align-items: center; width: 100%; text-align: left; background: transparent; border: 0; border-bottom: 1px solid #111; border-radius: 0; box-shadow: inset 3px 0 var(--c); padding: .45em .7em; }
  .list .r.sel { background: #0b0b0b; }
  .list .t { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .find { margin-bottom: .5em; }
  table { width: 100%; border-collapse: collapse; table-layout: fixed; }
  th:first-child { width: 20%; }
  td { vertical-align: top; overflow-wrap: anywhere; }
  td .chip { display: inline-block; white-space: normal; border-radius: 10px; margin: 0 0 2px; }
  th { text-align: left; font-size: .75em; color: var(--dim); font-weight: 500; text-transform: uppercase; }
  td, th { padding: .35em .4em; border-bottom: 1px solid #111; }
  .row2 { display: flex; gap: .8em; align-items: center; margin: .5em 0; }
  .dots { display: inline-flex; gap: 4px; } .dots i { width: 11px; height: 11px; border-radius: 50%; background: #2a2a2a; } .dots i.bad { background: var(--c-err); }
  .act { margin-top: .8em; }
  .sz { display: inline-flex; gap: .5em; align-items: center; white-space: nowrap; }
  .ep { display: grid; grid-template-columns: 5em 1fr auto; gap: .6em; width: 100%; text-align: left; background: transparent; border: 0; border-bottom: 1px solid #111; border-radius: 0; padding: .25em .2em; }
  .pager { display: flex; gap: .5em; margin-top: .5em; }
  .pager button { flex: 1; min-height: 40px; }
  .list, .side, .fiche { min-width: 0; }
  .veil, .x { display: none; }
  @media (max-width: 700px) {
    .fiche { display: none; }
    .fiche.open { display: block; position: fixed; left: 0; right: 0; bottom: 0; max-height: 82vh; overflow-y: auto; overscroll-behavior: contain;
      z-index: 41; background: #0b0b0b; border-top: 1px solid #333; border-radius: 18px 18px 0 0; padding: 8px 8px calc(12px + env(safe-area-inset-bottom)); }
    .veil { display: block; position: fixed; inset: 0; z-index: 40; background: rgba(0, 0, 0, .6); border: 0; border-radius: 0; padding: 0; }
    .x { display: block; margin: 0 0 6px auto; min-width: 44px; min-height: 36px; }
    .box { padding: .6em .6em; }
    table { table-layout: fixed; font-size: 13px; }
    th:first-child { width: 22%; }
    td, th { padding: .35em .25em; overflow-wrap: anywhere; vertical-align: top; }
    .chip { display: inline-block; white-space: normal; border-radius: 9px; margin: 0 0 2px; }
    .top { grid-template-columns: minmax(0, 1fr); }
    .side { display: flex; flex-wrap: wrap; gap: 4px; }
    .side > button { width: auto; gap: .5em; border-color: #222; }
    .side .lab, .side .sp { flex-basis: 100%; }
    .side .sp button { margin: 0 0 4px; max-width: 100%; }
    .list .t { min-width: 0; white-space: normal; }
    .sz { flex: none; }
  }
  .link { background: transparent; border: 0; color: var(--accent, var(--c-dl)); padding: 0 0 .5em; }
</style>
