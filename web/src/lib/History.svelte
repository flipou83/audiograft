<script>
  // The history and the results in one: over a chosen period, four figures that also choose what the list shows, the space
  // part by part (touching a bar keeps that moment only), what was won, then the list, and the before -> after sheet of the
  // chosen file. Files whose new version failed the checks repair themselves.
  import Pills from './Pills.svelte';
  import Shot from './Shot.svelte';
  import Track from './Track.svelte';
  import Flag from './Flag.svelte';
  import Icon from './Icon.svelte';
  import Count from './Count.svelte';
  import { flagOf } from './flags.js';
  import { LIGHT, SOUND } from './icons.js';
  import { inkOn, warm, cold, codecQ, sizeQ, hdrQ, soundQ, line } from './quality.js';
  import { api, every, localize } from './api.js';
  import { t, colon, dec, locale, unit } from './i18n.svelte.js';
  import { tidy, mbps, HDR, LIGHTS, CODEC, codecName, langName, soundTone, familyName, familyTone, readVideo, readTrack } from './names.js';

  const PAGE = 200;
  const PERIODS = [['hour', '1 h'], ['day', '24 h'], ['week', '7 days'], ['month', '30 days'], ['all', 'Total']];
  const CAUSES = { video: 'Different video', sync: 'Sound out of sync', audio: 'Audio problem', flags: 'HDR/Atmos flags', other: 'Other' };
  // the last one chosen on this device comes back; the first time, the last 24 hours
  const kept = () => { try { return localStorage.getItem('ag-period'); } catch { return null; } };
  let period = $state(PERIODS.some(([k]) => k === kept()) ? kept() : 'day');
  function choose(k) { period = k; try { localStorage.setItem('ag-period', k); } catch { /* private mode: until the page is closed */ } }
  let since = $state(0); // the beginning of the period, as the server counted it
  let counted = $state(''); // the period it was counted for
  let bar = $state(null); // the part of the period that was touched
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
      if (r.period !== period) return; // (another one was chosen meanwhile)
      bilan = r.bilan; since = r.since; counted = r.period; counts = r.counts ?? {}; repair = r.repair ?? []; causes = r.causes ?? {};
    } catch { if (counted !== period) { since = 0; counted = period; } }
  }
  $effect(() => { void period; bar = null; loadBilan(); return every(loadBilan, 30000); });
  // what is asked for the list: the kind, the words looked for and the moment
  const ask = (offset) => { const p = { outcome: view, q: query, limit: String(PAGE), offset: String(offset) }; const a = bar?.from ?? since; if (a) p.since = String(a); if (bar) p.until = String(bar.to); return new URLSearchParams(p); };
  const moment = $derived(bar?.from ?? counted); // (the beginning of a period slides with the clock: the list follows by itself, see fresh)

  async function load(append) {
    if (view === 'repair') { rows = []; total = repair.length; return; }
    const mine = ++ticket;
    loading = true;
    try {
      const r = await api('/api/changes?' + ask(append ? rows.length : 0), 'GET', undefined, 30000);
      if (mine !== ticket) return;
      const here = new Set(append ? rows.map((x) => x.id) : []);
      rows = append ? rows.concat((r.rows ?? []).filter((x) => !here.has(x.id))) : (r.rows ?? []);
      total = r.total ?? 0;
      if (!append && !sheet) { sel = rows[0] ?? null; selG = ''; } // an open sheet stays on its film
    } catch { /* keep what is shown */ } finally { if (mine === ticket) loading = false; }
  }
  // while the section is open, what has just been finished joins the list; the file being looked at stays
  async function fresh() {
    if (view === 'repair' || loading || rows.length > PAGE) return;
    const mine = ticket;
    try {
      const r = await api('/api/changes?' + ask(0), 'GET', undefined, 30000);
      if (mine !== ticket || !r.rows?.length || r.rows[0].id === rows[0]?.id) return;
      rows = r.rows; total = r.total ?? 0;
      sel = rows.find((x) => x.id === sel?.id) ?? sel ?? rows[0];
    } catch { /* keep what is shown */ }
  }
  $effect(() => every(fresh, 30000));
  $effect(() => { void [view, query, cause, period, bar]; limit = STEP; sheet = false; });
  $effect(() => { void [view, query, moment]; if (!counted) return; const id = setTimeout(() => load(false), 250); return () => clearTimeout(id); });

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


  // colours of the legend for the text of a codec / sound / language
  function pill(s) {
    const u = String(s).toUpperCase();
    const V = [['AV1', 'av1'], ['HEVC', 'hevc'], ['H265', 'hevc'], ['X265', 'hevc'], ['H264', 'h264'], ['X264', 'h264'], ['AVC', 'h264']];
    for (const [k, c] of V) if (u.startsWith(k)) return `var(--v-${c})`;
    const c = soundTone(s);
    if (c !== 'var(--a-other)') return c;
    return 'var(--a-other)';
  }
  const gb = (n) => (n == null ? '?' : dec((n / 1e9), 1) + '\u00a0' + unit('GB'));
  const big = (n) => { const a = Math.abs(n ?? 0); return a >= 1e12 ? dec((n / 1e12), 2) + ' ' + unit('TB') : dec((n / 1e9), a >= 1e11 ? 0 : 1) + ' ' + unit('GB'); };
  const when = (ts) => new Date(ts * 1000).toLocaleString(locale(), { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
  const delta = (r) => (r.size_before != null && r.size_after != null ? r.size_after - r.size_before : null);
  const dtxt = (d) => (d == null ? '' : (d < 0 ? '−' : '+') + gb(Math.abs(d)));
  const pct = (a, b) => { const p = (b / a - 1) * 100; return (p < 0 ? '−' : '+') + dec(Math.abs(p), Math.abs(p) < 10 ? 1 : 0) + '\u00a0%'; };
  const dpct = (r) => (r.size_before > 0 && r.size_after != null ? ' · ' + pct(r.size_before, r.size_after) : '');
  // the comparison with the biggest Remux, which is the limit; older lines only have it as a sentence in their note
  function remuxOf(r) {
    const m = /Vid[eé]o\s:?\s?[\d.,]+\sM\S+ = (\d+)\s?%/.exec(r.note ?? '');
    const x = r.remux ?? (m ? {} : null);
    return x && { ...x, share: x.share || (m ? +m[1] : 0), res: x.res ?? /\d+p/.exec(r.video_after ?? '')?.[0] ?? '' };
  }
  // before and after are judged against the same Remux: the same bit rate has the same colour on both sides
  function shareIn(r, s) {
    const share = remuxOf(r)?.share ?? 0;
    const [v, end] = [readVideo(s), readVideo(r.video_after)];
    return s === r.video_after ? share : share > 0 && v?.kbps > 0 && end?.kbps > 0 && v.res === end.res ? (share * v.kbps) / end.kbps : 0;
  }
  // the limit is for what is downloaded: a picture that was already yours stays until a lighter one takes its place
  const ownPicture = (r) => /taken from your own file|prise de ton propre fichier/i.test(r.note ?? '') || (r.video_before && r.video_before === r.video_after);
  const isRemuxLine = (l) => /^Vid[eé]o\s:?\s?[\d.,]+\sM/.test(l);
  const rel = (ts) => { const s = ts - Date.now() / 1000; if (s <= 0) return t('right away'); return s < 3600 ? Math.ceil(s / 60) + ' min' : dec((s / 3600), 1) + ' h'; };
  // the table above already gives the picture before and after: only where it comes from is worth a line, once
  function whyOf(note) {
    let video = false;
    const out = [];
    for (const l of note.split('\n')) {
      if (!l.trim() || isRemuxLine(l)) continue;
      if (/^Vid[eé]o\s?: /.test(l)) {
        if (video) continue;
        video = true;
        const m = / (?:->|→) .*, (?:taken from|prise de) ([\s\S]+)$/.exec(l);
        out.push(m ? `${t('Picture taken from')} ${localize({ note: m[1] }).note}` : l);
      } else out.push(l);
    }
    return out;
  }
  function plain(line) {
    line = line.replace(/ -> /g, ' → ').replace(/ \((?:delay|décalage) 0 ms\)/, '');
    const m = /^no improvement \(best possible ([\d.\-]+) vs current ([\d.\-]+)\)/.exec(line);
    return m ? `${t('Best combination found')}${colon}${m[1]} · ${t('your file today')}${colon}${m[2]}. ${t('Gain needed to change anything')}${colon}+1.` : line;
  }
  // ---- what was won: the picture in warm colours, the sound in cold ones ----
  const won = $derived(!bilan ? [] : [
    ...Object.entries(bilan.pictures ?? {}).map(([k, n]) => (/^\d+p$/.test(k) ? { k, q: sizeQ(k), s: k === '2160p' ? '4K' : k, n, o: 0, w: k } : CODEC[k] ? { k: { h265: 'hevc' }[k] ?? k, q: codecQ(k), s: codecName(k), n, o: 1, w: { h265: 'hevc' }[k] ?? k } : HDR[k] && k !== 'sdr' ? { k, q: hdrQ(k), s: HDR[k], n, o: 2, w: k, ic: LIGHT[k] } : null)).filter(Boolean).map((x) => ({ ...x, c: warm(x.q) })).sort((a, b) => a.o - b.o || b.q - a.q),
    ...Object.entries(bilan.audio_added ?? {}).map(([k, n]) => { const c = KIND[k] ?? 'ac3'; return { snd: true, k: k === 'Atmos' ? 'atmos' : c, q: soundQ(c), s: familyName(k), n, ic: SOUND[c] ?? 'sound-bars', w: SOUND[c] ?? 'sound-bars', c: cold(soundQ(c)) }; }).sort((a, b) => b.q - a.q),
  ]);
  const KIND = { Atmos: 'truehd_atmos', TrueHD: 'truehd', 'DTS-HD': 'dtshd_ma', 'DTS:X': 'dts_x', 'DD+': 'ddp', DTS: 'dts', FLAC: 'flac', AAC: 'aac', AC3: 'ac3' };
  // ---- the space, part by part ----
  const days = $derived(bilan?.days ?? []);
  const high = $derived(Math.max(1, ...days.map((d) => d.files)));
  const said = (d, long = false) => {
    const x = new Date(d.from * 1000), f = (o) => x.toLocaleString(locale(), o);
    return period === 'hour' ? f({ hour: '2-digit', minute: '2-digit' }) : period === 'day' ? (long ? f({ hour: 'numeric', minute: '2-digit' }) : f({ hour: 'numeric' }).replace(/[^\d]+$/, '')) : period === 'week' ? f({ weekday: long ? 'long' : 'narrow', ...(long && { day: 'numeric' }) }) : period === 'month' ? f(long ? { day: 'numeric', month: 'long' } : { day: 'numeric' }) : f({ month: long ? 'long' : 'narrow', ...(long && { year: 'numeric' }) });
  };
  const net = $derived(bar ? bar.net : bilan ? bilan.size_after - bilan.size_before : 0);
  // the list says the day once above its files
  const dayOf = (ts) => {
    const d = new Date(ts * 1000), ago = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
    const s = ago < 2 ? new Intl.RelativeTimeFormat(locale(), { numeric: 'auto' }).format(-ago, 'day') : d.toLocaleDateString(locale(), { weekday: 'long', day: 'numeric', month: 'long' });
    return s.charAt(0).toUpperCase() + s.slice(1);
  };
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

{#snippet picture(s, share)}{@const v = readVideo(s)}{#if v}<span class="ps"><Pills video={v} {share} /></span>{:else if s}<span class="chip" style="--cc:var(--v-other)">{tidy(s)}</span>{/if}{/snippet}
{#snippet track(s)}{@const a = readTrack(s)}{#if a}<span class="ps"><Pills audio={[a]} /></span>{:else}<span class="chip" style="--cc:{pill(s)};color:{inkOn(pill(s))}">{tidy(s)}</span>{/if}{/snippet}

<div class="pick" role="group" aria-label={t('Summary over')}>
  {#each PERIODS as [k, label]}<button class:on={period === k} aria-pressed={period === k} onclick={() => choose(k)}>{t(label)}</button>{/each}
</div>

<div class="four">
  {#each [['applied', 'Improved', 'sparkles', '#4ade80', counts.applied], ['nothing', 'Already perfect', 'circle-check', '#6cc4f5', counts.nothing], ['failed', 'Failures', 'alert-triangle', '#ff6b84', counts.failed], ['repair', 'Repairing by itself', 'refresh', '#ffc93c', nRepair]] as [k, label, ic, c, n]}
    <button class:on={view === k} aria-pressed={view === k} style="--c:{c}" onclick={() => { view = k; cause = ''; }}><b><Icon name={ic} /><Count n={n ?? 0} /></b><span>{t(label)}</span></button>
  {/each}
</div>

{#if bilan}
  <div class="top">
    <div class="box">
      <h3><span data-why="saved" role="button" tabindex="0"><Icon name="database" />{net <= 0 ? t('Space freed') : t('Space added')}</span><b class:good={net <= 0} class:warm={net > 0}>{big(Math.abs(net))}</b></h3>
      <div class="cols">
        {#each days as d}<button class:on={!bar || bar.from === d.from} aria-pressed={bar?.from === d.from} aria-label="{said(d, true)} · {d.files} {t('file|files', d.files)}" onclick={() => (bar = bar?.from === d.from ? null : d)}><i style="height:{d.files ? 6 + (d.files / high) * 50 : 2}px"></i><small>{said(d)}</small></button>{/each}
      </div>
      <p class="hint" aria-live="polite">{#if bar}{said(bar, true)} · {bar.files} {t('file|files', bar.files)}{:else}{big(bilan.size_before)} → {big(bilan.size_after)} · {bilan.files} {t('file|files', bilan.files)}{/if}</p>
    </div>
    <div class="box">
      <h3><span data-why="won" role="button" tabindex="0"><Icon name="sparkles" />{t('What was won')}</span></h3>
      <div class="chips">
        {#each won as x}{#if x.snd}<span class="au" data-why={x.w}><Track cls={x.k} extra="+{x.n}" tint={line(x.c)} /></span>{:else}<span class="au"><Shot cells={(LIGHTS[x.k] ?? [x.s]).map((w) => [x.w, w])} q={x.q} extra="+{x.n}" /></span>{/if}{/each}
        {#each Object.entries(bilan.languages_added ?? {}) as [l, n]}<span class="w fl"><Flag lang={l} />{#if !flagOf(l)}{l}{/if}+{n}</span>{/each}
        {#if !won.length && !Object.keys(bilan.languages_added ?? {}).length}<span class="hint">{t('Nothing here yet.')}</span>{/if}
      </div>
    </div>
  </div>
{/if}

<div class="page">
  {#if msg || (view === 'repair' && Object.keys(causes).length)}
    <div class="side">
      {#if view === 'repair'}{#each Object.entries(causes) as [k, n]}
        <button class:on={cause === k} aria-pressed={cause === k} style="--c:var(--c-err)" onclick={() => (cause = cause === k ? '' : k)}><span>{t(CAUSES[k] ?? k)}</span><b>{n}</b></button>
      {/each}{/if}
      {#if msg}<div class="hint" role="status">{msg}</div>{/if}
    </div>
  {/if}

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
      {#each groups.slice(0, limit) as g, i (g.id)}
        {#if i === 0 || dayOf(g.rows[0].ts) !== dayOf(groups[i - 1].rows[0].ts)}<h4>{dayOf(g.rows[0].ts)}</h4>{/if}
        {@const gs = g.rows.length > 1 || g.group ? sumSize(g.rows) : sizeOf(g.rows[0])}
        <button class="r" class:sel={g.group ? selG === g.id : (!selG && sel?.id === g.rows[0].id)}
          style="--c:{view === 'failed' ? 'var(--c-err)' : view === 'nothing' ? 'var(--s-big)' : 'var(--c-done)'}" onclick={() => pickGroup(g)}>
          <span class="t">{g.title}{#if g.group} <span class="hint">({g.rows.length} {t('episode|episodes', g.rows.length)})</span>{/if}</span>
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
        <h3><span>{curG.title}</span><span class="hint">{rs.length} {t('episode|episodes', rs.length)}</span></h3>
        <table>
          <thead><tr><th></th><th>{t('Before')}</th><th>{t('After')}</th></tr></thead>
          <tbody>
            <tr><td>{t('Video')}</td>
              <td>{#each count(rs, (r) => (r.video_before || '').split(' ')[0]) as [k, n]}<span class="chip" style="--cc:{pill(k)};color:{inkOn(pill(k))}">{codecName(k)} ×{n}</span> {/each}</td>
              <td>{#each count(rs, (r) => (r.video_after || '').split(' ')[0]) as [k, n]}<span class="chip" style="--cc:{pill(k)};color:{inkOn(pill(k))}">{codecName(k)} ×{n}</span> {/each}</td></tr>
            <tr><td>{t('Added')}</td><td></td>
              <td>{#each count(rs.flatMap((r) => r.added ?? []).map((a) => ({ a })), (x) => x.a) as [k, n]}{@render track(k)}<small>×{n}</small> {/each}</td></tr>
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
                <td>{@render picture(selRow.video_before, shareIn(selRow, selRow.video_before))}</td>
                <td>{@render picture(selRow.video_after, shareIn(selRow, selRow.video_after))}</td></tr>
            {/if}
            {#each Array(Math.max((selRow.audio_before ?? []).length, (selRow.audio_after ?? []).length)) as _, i}
              {@const a = (selRow.audio_before ?? [])[i]}{@const b = (selRow.audio_after ?? [])[i]}
              <tr><td>{t('Audio')} {i + 1}</td>
                <td>{#if a}{@render track(a)}{:else}<span class="hint">—</span>{/if}</td>
                <td>{#if b}{@render track(b)}{#if mask[i]} <span class="chip" style="--cc:var(--c-done)">{t('added')}</span>{/if}{:else}<span class="hint">—</span>{/if}</td></tr>
            {/each}
            {#if selRow.size_before != null}
              <tr><td>{t('Size')}</td><td>{gb(selRow.size_before)}</td><td style="color:{d <= 0 ? 'var(--s-small)' : 'var(--s-big)'}">{gb(selRow.size_after)} · {dtxt(d)}{dpct(selRow)}</td></tr>
            {/if}
            {#if remuxOf(selRow)}
              {@const x = remuxOf(selRow)}
              <tr><td>Remux {x.res}</td>
                <td>{#if x.size}{gb(x.size)}{/if}{#if x.kbps}<div class="hint">{mbps(x.kbps / 1000)}</div>{/if}{#if !x.size && !x.kbps}<span class="hint">—</span>{/if}</td>
                <td>{#if x.size && selRow.size_after}{dec(selRow.size_after / x.size * 100, 0)} % {t('of its size')}{/if}
                  {#if x.share}<div class="hint">{t('Video')}{colon}{x.share} % {t('of its bit rate')}{!x.limit || (ownPicture(selRow) && x.share <= x.limit) ? '' : ` (${t('limit')} ${x.limit} %${ownPicture(selRow) ? `, ${t('a lighter one is looked for')}` : ''})`}</div>{/if}</td></tr>
            {/if}
            {#if selRow.score_before != null}
              <tr><td>{t('Score')}</td><td>{selRow.score_before}</td><td style="color:{selRow.score_after >= selRow.score_before ? 'var(--c-done)' : 'var(--c-err)'}">{selRow.score_after} · {selRow.score_after > selRow.score_before ? '+' : ''}{selRow.score_after - selRow.score_before}</td></tr>
            {/if}
          </tbody>
        </table>
        {#if selRow.note}
          <div class="lab">{t('Why')}</div>
          {#each whyOf(selRow.note) as line}<div class="hint why">{plain(line)}</div>{/each}
        {/if}
        <div class="act"><button class="small primary" onclick={() => again([selRow.item_key])}>{t('Search again')}</button></div>
      </div>
    {:else}
      <p class="hint">{t('Choose a file in the list.')}</p>
    {/if}
  </div>
</div>

<style>
  .why { overflow-wrap: anywhere; margin-bottom: .35em; }
  .pick { display: flex; flex-wrap: wrap; gap: .4em; margin-bottom: .7em; }
  .pick button { min-height: 38px; border: 1px solid #333; border-radius: 10px; background: #000; color: #b0b0b0; padding: 0 .8em; font-size: .9em; } .pick .on { background: #14506e; border-color: #3fb6ec; color: #fff; }
  .four { display: grid; grid-template-columns: repeat(auto-fit, minmax(9em, 1fr)); gap: .55em; margin-bottom: .6em; }
  .four button { text-align: left; border: 1px solid #262626; border-radius: 14px; background: #000; padding: .6em .8em; }
  .four b { display: flex; align-items: center; gap: .35em; color: var(--c); font-size: 1.45em; font-weight: 600; line-height: 1.3; } .four span { font-size: .88em; color: #bdbdbd; }
  .four .on { background: color-mix(in srgb, var(--c) 20%, #000); border-color: var(--c); }
  .top { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: .6em; margin-bottom: .6em; }
  .top .box { border-color: #262626; } .top h3 { color: var(--text); font-weight: 500; } .top h3 :global(.ico) { margin-right: .4em; color: #4ade80; }
  .cols { display: flex; align-items: flex-end; gap: 5px; height: 78px; }
  .cols button { all: unset; flex: 1; min-width: 0; height: 100%; display: flex; flex-direction: column; justify-content: flex-end; text-align: center; cursor: pointer; -webkit-tap-highlight-color: transparent; }
  .cols button:focus-visible { outline: 2px solid #6cc4f5; border-radius: 5px; }
  .cols i { display: block; border-radius: 5px 5px 0 0; background: #1c5c3c; } .cols .on i { background: #4ade80; } .cols small { font-size: 11px; line-height: 18px; color: #999; white-space: nowrap; overflow: hidden; } .cols .on small { color: #ddd; }
  :global(html.mv) .cols i { transition: height .5s cubic-bezier(.2, .8, .2, 1), background .2s; }
  .top p { margin: .4em 0 0; } .good { color: #4ade80; } .warm { color: #ff9d2e; }
  .au { display: inline-flex; } .w { display: inline-flex; align-items: center; gap: .4em; min-height: 30px; border-radius: 99px; padding: 0 .8em; font-weight: 600; font-size: .84em; white-space: nowrap; } .w.fl { background: #20262a; }
  .list h4 { margin: .8em 0 .3em; font-size: .85em; font-weight: 500; color: var(--dim); }
  .box { border: 1px solid var(--c); border-radius: 14px; padding: .7em 1em; }
  .box h3 { display: flex; justify-content: space-between; align-items: baseline; margin: 0 0 .5em; color: var(--c); font-size: 1em; }
  .ps { display: inline-flex; flex-wrap: wrap; gap: 4px; max-width: 100%; vertical-align: middle; } td .ps :global(.ls) { flex-wrap: wrap; row-gap: .3em; } td .ps :global(.pl) { white-space: normal; padding-block: .3em; line-height: 1.15; }
  .chips { display: flex; gap: 5px; flex-wrap: wrap; margin-top: .4em; }
  .chip { background: var(--cc); color: #000; font-weight: 600; font-size: 11.5px; padding: 1px 9px; border-radius: 99px; white-space: nowrap; }
  .page { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1.3fr); gap: .8em; align-items: start; }
  @media (max-width: 1100px) { .page, .top { grid-template-columns: minmax(0, 1fr); } }
  .side { grid-column: 1 / -1; display: flex; flex-wrap: wrap; gap: .4em; }
  .side button { display: inline-flex; gap: .5em; border: 1px solid #333; border-radius: 99px; background: transparent; color: #b0b0b0; padding: 5px 12px; }
  .side button.on { color: var(--c); border-color: var(--c); }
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
    .list .t { min-width: 0; white-space: normal; }
    .sz { flex: none; }
  }
  .link { background: transparent; border: 0; color: var(--accent, var(--c-dl)); padding: 0 0 .5em; }
  @media (max-width: 500px) { .box :global(.cap) { font-size: 12px; flex: none; } .box :global(.ce) { padding: 0 .4em; } .box td :global(.au) { flex-wrap: wrap; } 
    /* two halves for before and after, and the name of the row above them: a whole capsule fits */
    .box tr { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 .5em; border-bottom: 1px solid #1a1a1a; } .box td, .box th { border: 0; }
    .box tr > :first-child { grid-column: 1 / -1; width: auto; padding-bottom: 0; color: var(--dim); font-size: 12px; } .box th:first-child { display: none; } .box th { width: auto; } }
  @media (max-width: 370px) { .box td :global(.cap) { font-size: 11px; } .box td :global(.ce) { padding: 0 .3em; } }
</style>
