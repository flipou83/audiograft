<script>
  import PlanParts from './PlanParts.svelte';
  import Count from './Count.svelte';
  import { still } from './still.js';
  import Icon from './Icon.svelte';
  import { moves } from './motion.js';
  import { api, every } from './api.js';
  import { t, code, colon, dec, locale, unit } from './i18n.svelte.js';
  import Chips from './Chips.svelte';
  import { soundName, videoName, fromMBs } from './names.js';
  import Stepper from './Stepper.svelte';
  import FileCard from './FileCard.svelte';
  import ActivityCard from './ActivityCard.svelte';
  import Chevron from './Chevron.svelte';
  import Fetches from './Fetches.svelte';
  import { slide } from 'svelte/transition';
  import { live, loadAct } from './live.svelte.js';

  const ORDERS = ['worth', 'worst_video', 'lowest_score', 'oldest', 'lossy_only', 'one_language', 'biggest', 'smallest', 'bitrate_high', 'bitrate_low', 'alphabetical'];
  const ORDER_NAMES = {
    worth: 'Best gain first', worst_video: 'Worst video first', lowest_score: 'Lowest score first', oldest: 'Checked longest ago first', lossy_only: 'Lossy audio first',
    one_language: 'Fewest languages first', biggest: 'Biggest files first', smallest: 'Smallest files first', bitrate_high: 'Highest bit rate first',
    bitrate_low: 'Lowest bit rate first', alphabetical: 'Alphabetical',
  };
  const PRIORITIES = { any: 'Movies and series together', movies: 'Movies first', series: 'Series first' };
  // part: all (the old page), live (the list of files), engine, journal: the same page cut in pieces for the unified page
  let { part = 'all' } = $props();
  let act = $derived(live.act);
  let lines = $state([]);
  let order = $state('worth');
  let msg = $state('');

  let after = 0; // the last line of the journal already here: only the new ones are asked for
  async function load(now = false) {
    await loadAct(now === true);
    if (live.trouble) msg = live.trouble;
    if (!ordered && live.act) { order = live.act.order || 'worth'; ordered = true; }
    if (part !== 'all' && part !== 'journal') return;
    try {
      const [a, b] = await Promise.all([api('/api/engine/logs?after=' + after).catch(() => []), api('/api/logs').catch(() => [])]);
      for (const l of a) after = Math.max(after, l.id ?? 0);
      const mine = [...a, ...lines.filter((l) => l.id)];
      lines = [...mine, ...b].sort((x, y) => y.ts - x.ts).slice(0, 300);
    } catch { /* keep what is shown */ }
  }
  let ordered = false;
  $effect(() => {
    load();
    return every(load, 3000);
  });

  async function post(path, body) {
    try { await api(path, 'POST', body ?? {}); } catch (e) { msg = String(e.message ?? e); }
    load(true);
  }
  const setWorkers = (n) => post('/api/queue/settings', { concurrency: Number(n) });
  const setPrep = (n) => post('/api/queue/settings', { prepare_workers: Number(n) });
  const setOrder = (o) => post('/api/queue/settings', { order: o });
  const setPriority = (p) => post('/api/queue/settings', { priority: p });
  const when = (ts) => new Date(ts * 1000).toLocaleTimeString(locale());
  // the engine reports progress as 0 to 100
  const pct = (p) => Math.max(0, Math.min(100, Math.round(p ?? 0)));
  const enc = encodeURIComponent;
  let feeder = $derived(act?.worker?.feeder);
  let openJob = $state({});
  let card = $state(null); // the key of the file whose card is open
  let allLog = $state(false);
  let onlyProblems = $state(false);
  // what a downloaded version brings to the final file
  function gives(g) {
    if (g.video) return t('Video') + ' ' + videoName(g.video);
    if (g.audio) return t('Audio') + ' ' + soundName(g.audio.cls, g.audio.ch, g.audio.lang);
    return '';
  }
  function dur(sec) {
    if (sec == null) return '';
    const m = Math.round(sec / 60);
    if (m < 1) return t('under a minute');
    if (m < 60) return m + ' min';
    return Math.floor(m / 60) + ' h ' + String(m % 60).padStart(2, '0');
  }
  const gb = (n) => (n ? dec((n / 1e9), 1) + ' ' + unit('GB') : '?');
  const running = (j) => j.job?.downloads?.items?.find((i) => i.state === 'run');
  const quiet = (l) => !(l.raw ?? l.msg).startsWith('decision') && !(l.raw ?? l.msg).startsWith('Best combination');
  let shownLog = $derived(
    lines.filter((l) => (onlyProblems ? l.level === 'warning' || l.level === 'error' : allLog || quiet(l))).slice(0, allLog ? 200 : 6),
  );
  let jobs = $derived(act?.jobs ?? []);
  let preps = $derived(jobs.filter((j) => j.stage === 'prepare'));
  let finals = $derived(jobs.filter((j) => j.stage === 'finalize' || j.status === 'awaiting_approval'));
  let dls = $derived(jobs.filter((j) => j.stage === 'process' && !j.torrent));
  // the files that only wait for a torrent have their own list: they can take days and hold no download worker
  const count = (k) => nowAll.filter((r) => r.at === k).length;
  const way = $derived([
    { id: 'prep', why: 'prep', name: 'Preparation', icon: 'search', c: 'var(--c-prep)', n: count('prep') },
    { id: 'dl', why: 'dl', name: 'Download', icon: 'download', c: 'var(--c-dl)', n: count('dl') },
    { id: 'asm', why: 'asm', name: 'Assembly', icon: 'puzzle', c: 'var(--c-asm)', n: count('asm') },
    { id: 'check', why: 'check', name: 'Checks', icon: 'shield-check', c: 'var(--c-check)', n: count('check') },
  ]);
  // the first to finish on top; then those whose time left is not known, the ones that have received nothing for the longest last
  let torrents = $derived(jobs.filter((j) => j.torrent).map((j) => ({ ...j, left: leftOf(j) })).sort((a, b) => (a.left ?? Infinity) - (b.left ?? Infinity) || (a.still ?? 0) - (b.still ?? 0) || b.progress - a.progress));
  // seconds left for a file: its slowest torrent (null = one of them gives no sign)
  function leftOf(j) {
    const it = (j.job?.downloads?.items ?? []).filter((i) => i.state === 'run' || i.state === 'wait');
    return it.length && it.every((i) => i.eta != null) ? Math.max(...it.map((i) => i.eta)) : null;
  }
  const speedOf = (j) => (j.job?.downloads?.items ?? []).find((i) => i.state === 'run')?.speed;
  const TSTEP = 5;
  let tshow = $state(TSTEP); // how many torrents are listed
  const torrentText = (j) => (j.left != null ? t('about {n} left').replace('{n}', clock(j.left)) : j.still >= 900 ? t('nothing for {n}').replace('{n}', clock(j.still)) : '');
  // one box per download worker; the files being unpacked, which no longer hold a worker, come after
  let boxes = $derived.by(() => {
    const n = act?.worker?.concurrency ?? 1;
    const out = [];
    for (let i = 1; i <= n; i++) out.push({ n: i, job: dls.find((j) => j.slot === i) ?? null });
    // a file whose box number is beyond the workers (torrents took the lower ones) fills a free box
    const rest = dls.filter((j) => !j.slot || j.slot > n);
    for (const b of out) if (!b.job && rest.length) b.job = rest.shift();
    rest.forEach((j, i) => out.push({ n: 100 + i, job: j, extra: true }));
    return out;
  });
  const KEYS = ['prepare', 'ready', 'download', 'assemble'];
  const delta = (j) => (j.plan?.target_size && j.size ? j.plan.target_size - j.size : null);
  const dsize = (r) => (r.chips?.before != null && r.chips?.after != null ? r.chips.after - r.chips.before : null);
  async function retryLang() {
    try { const r = await api('/api/retry-language', 'POST', {}); msg = r.queued + ' ' + t('file will be searched again for the missing language|files will be searched again for the missing language', r.queued); } catch (e) { msg = String(e.message ?? e); }
    load(true);
  }

  // ---- the single list -------------------------------------------------------------------------------------------
  const reduce = !moves();
  const clock = (s) => {
    if (s == null) return '';
    s = Math.round(s);
    if (s < 60) return s + ' s';
    if (s < 3600) return Math.floor(s / 60) + ' min';
    return Math.floor(s / 3600) + ' h ' + String(Math.floor((s % 3600) / 60)).padStart(2, '0');
  };
  const stepText = (j) => (j.step ? t(j.step.replace(/\s*\(.*$/, '')) : '');
  const REPAIR = '#e0a030';
  const UNPACK = '#9b6be0';
  // which stage the downloads of one file are in, for the colour and the name of its row
  function dlStage(dl) {
    const live = (dl?.items ?? []).filter((i) => i.state === 'run');
    if (live.some((i) => i.phase !== 'queued' && i.phase !== 'post')) return { name: t('Download'), color: 'var(--c-dl)' };
    const post = live.find((i) => i.phase === 'post');
    if (post) return post.sub === 'repair' || post.sub === 'verify' ? { name: t('Repair'), color: REPAIR } : { name: t('Unpacking'), color: UNPACK };
    return { name: t('Queue'), color: '#8a8a8a' };
  }
  function dlMean(dl) {
    const it = dl?.items ?? [];
    if (!it.length) return null;
    return Math.round(it.reduce((s, i) => s + (i.state === 'done' ? 100 : Math.max(0, Math.min(100, i.pct ?? 0))), 0) / it.length);
  }
  const sumTimes = (r) => KEYS.reduce((s, k) => s + (r.times?.[k] ?? 0), 0);
  const warnOf = (j) => (j.stuck ? t('No sign of life for') + ' ' + j.stuck + ' min' : '');
  let rows = $derived.by(() => {
    if (!act) return [];
    const out = [];
    for (const j of finals) {
      const ap = j.status === 'awaiting_approval';
      const line = j.line;
      const check = line?.line === 'check' || line?.line === 'sound';
      const wait = (line?.place ?? 0) > 0;
      const left = (line?.eta ? ' · ' + t('about {n} left').replace('{n}', clock(line.eta)) : '');
      out.push({ id: j.key, kind: check ? 'check' : 'asm', key: j.key, title: j.title, color: check ? 'var(--c-check)' : 'var(--c-asm)', stage: ap ? t('to approve') : check ? t('Checks') : t('Assembly'), what: !ap && check ? t(line.line === 'sound' ? 'Audio' : 'Video') : undefined,
        sub: wait ? t('In the queue: {a} of {b}').replace('{a}', line.place).replace('{b}', line.of) : check ? t({ whole: 'Whole film', ends: 'Start and end' }[j.doing] ?? 'Under way') + left : stepText(j), pct: pct(j.progress), time: wait ? '' : clock(j.since),
        wait, live: !ap && !wait, approve: ap, warn: warnOf(j), job: j, chips: { cur: j.current, delta: delta(j) } });
    }
    for (const b of boxes) {
      if (!b.job) { out.push({ id: 'free' + b.n, kind: 'free', n: b.n }); continue; }
      const j = b.job;
      const dl = j.job?.downloads;
      const over = !!dl?.items?.length && dl.items.every((i) => i.state === 'done' || i.state === 'fail'); // everything is here: it is being compared
      // a card is of the step where its round button counts it, in its colour: once everything is here, that is the assembly
      const st = over ? { name: t('Comparison') } : dl?.items?.length ? dlStage(dl) : { name: t('Download'), color: 'var(--c-dl)' };
      const run = running(j);
      const p = over ? pct(j.progress) : dl?.items?.length ? dlMean(dl) : pct(run ? run.pct : j.progress);
      // left the step, right what it is at: which file of how many, and the unpacking when it comes
      const nth = dl?.items?.length ? Math.min((dl.done ?? 0) + 1, dl.total) + ' / ' + dl.total : '';
      const what = over ? st.name : !nth ? stepText(j) : st.color === 'var(--c-dl)' ? nth : `${st.name} · ${nth}`;
      out.push({ id: j.key, kind: 'dl', key: j.key, title: j.title, color: over ? 'var(--c-asm)' : 'var(--c-dl)', stage: t(over ? 'Assembly' : 'Download'), what, sub: [b.extra ? '' : t('Worker') + ' ' + b.n, over ? stepText(j) : ''].filter(Boolean).join(' · '), pct: p, over, time: clock(j.since),
        live: true, warn: warnOf(j), job: j, chips: { cur: j.current, delta: delta(j) } });
    }
    for (const j of preps) {
      out.push({ id: j.key, kind: 'prep', key: j.key, title: j.title, color: 'var(--c-prep)', stage: t('Preparation'), sub: [t('Worker') + ' ' + j.slot, stepText(j)].filter(Boolean).join(' · '), pct: pct(j.progress), time: clock(j.since),
        live: true, warn: warnOf(j), job: j });
    }
    const rd = act.ready ?? [];
    rd.slice(0, 8).forEach((n) => out.push({ id: 'r' + n.key, kind: 'ready', key: n.key, title: n.title, color: 'var(--c-ready)', stage: t('Prepared'), sub: t('waiting for a download worker'), pct: 100,
      time: n.times?.ready_at ? clock(Date.now() / 1000 - n.times.ready_at) : '' }));
    if ((act.worker.ready ?? 0) > 8) out.push({ id: 'rmore', kind: 'more', n: act.worker.ready - 8 });
    (act.next ?? []).slice(0, 8).forEach((n, i) => out.push({ id: 'n' + n.key, kind: 'next', key: n.key, title: n.title, color: 'var(--c-prep)', stage: t('Queue') + ' n° ' + (i + 1), sub: '', pct: 0, time: '' }));
    if ((act.worker.next_total ?? 0) > 8) out.push({ id: 'nmore', kind: 'more', n: act.worker.next_total - 8 });
    for (const [i, r] of (act.recent ?? []).entries()) {
      const bad = r.status === 'failed';
      const d = dsize(r);
      out.push({ id: 'd' + i + r.key, kind: bad ? 'fail' : 'done', key: r.key, title: r.title, color: bad ? 'var(--c-err)' : 'var(--c-done)', stage: bad ? t('Failed') : t('Done'),
        sub: d != null && d !== 0 ? (d < 0 ? '−' : '+') + dec((Math.abs(d) / 1e9), 1) + ' ' + unit('GB') : '', pct: 100, time: clock(sumTimes(r)),
        chips: { cur: { video: r.chips?.video ? { codec: r.chips.video } : null, audio: [] }, delta: d } });
    }
    return out;
  });
  // ---- under "right now": three closed lines (ready, queue, finished) with their number; touch one to see the titles ----
  let grp = $state({ ready: false, torrent: false, next: false, done: false });
  let win = $state('day');
  const WINDOWS = [['hour', 1], ['day', 24], ['week', 168]];
  const WSUB = { hour: 'in the last hour', day: 'in the last 24 hours', week: 'in the last 7 days' };
  const n = (v) => (v ?? 0).toLocaleString(locale());
  // Right now: only the films that something is being done to, the step nearest to the end first. Those that wait are behind the
  // round button of their step: touched, it shows all the films of that step and nothing else.
  let only = $state(''); // the step that was touched
  const RANK = { check: 0, asm: 1, dl: 2, prep: 3 };
  function waits(r) {
    if (r.approve || r.warn) return false;
    const it = r.job?.job?.downloads?.items ?? [];
    if (r.kind !== 'dl') return !!(r.wait || r.job?.wait);
    if (r.over) return !!r.job?.wait;
    return it.length ? !it.some((i) => i.state === 'run' && i.phase !== 'queued') : !!r.job?.wait;
  }
  let nowAll = $derived.by(() => {
    const at = new Map(jobs.map((j, i) => [j.key, i]));
    return rows.filter((r) => r.kind in RANK && r.key).map((r) => ({ ...r, at: r.over ? 'asm' : r.kind, idle: waits(r) })).sort((a, b) => RANK[a.at] - RANK[b.at] || a.idle - b.idle || (a.idle && b.idle && (a.job.line?.place ?? 0) - (b.job.line?.place ?? 0)) || at.get(a.key) - at.get(b.key));
  });
  let nowRows = $derived(only ? nowAll.filter((r) => r.at === only) : nowAll.filter((r) => r.kind !== 'prep' && !r.idle));
  let hidden = $derived(only ? 0 : nowAll.filter((r) => r.idle && r.kind !== 'prep').length);
  let readyN = $derived(act?.worker?.ready ?? 0);
  let nextN = $derived(act?.worker?.next_total ?? 0);
  let readyList = $derived((act?.ready ?? []).slice(0, 8));
  let nextList = $derived((act?.next ?? []).slice(0, 8));
  // the figures of the finished banner: counted from now over the last hour, 24 hours or 7 days
  let W = $derived((live.sum.day ?? live.sum.hour ?? live.sum.week)?.windows?.[win] ?? null);
  let okN = $derived((W?.changed ?? 0) + (W?.nothing ?? 0));
  let rate = $derived(W ? dec((W.changed / WINDOWS.find((w) => w[0] === win)[1]), 1) : '–');
  const f = (v) => (W ? n(v) : '–');
  const signed = (v) => {
    if (!v) return '0 ' + unit('GB');
    const x = Math.abs(v) / 1e9;
    return (v < 0 ? '−' : '+') + dec(x, x >= 100 ? 0 : 1) + ' ' + unit('GB');
  };
  const tracks = (r) => { const k = r.chips?.added?.length ?? 0; return k ? '+' + k + ' ' + t('track|tracks', k) : ''; };
  const outcome = (r) => {
    if (r.status === 'failed') { const x = r.chips?.note ?? ''; return x.length > 48 ? x.slice(0, 48) + '…' : x || t('Failed'); }
    const d = dsize(r);
    return [tracks(r), d ? signed(d) : ''].filter(Boolean).join(' · ') || t('Done');
  };
  // a file waiting for your approval opens by itself
  const isOpen = (r) => openJob[r.id] ?? !!r.approve;
</script>

{#if card}<FileCard fkey={card} onclose={() => (card = null)} onchange={load} />{/if}
<div class="page" class:one={part !== 'all'} use:still>
 {#if part === 'all' || part === 'live'}
 <div class="main">
{#if act}
  <!-- one list for everything: what is running, what waits, what just finished -->
  <!-- the way of a film, from left to right; the figure is how many films are at that step now -->
  <div class="way">
    {#each way as w, i (w.id)}
      {#if i}<i class="to" class:on={w.n && way[i - 1].n} aria-hidden="true"></i>{/if}
      <span class="wy" class:none={!w.n} class:on={w.n} class:sel={only === w.id} style="--c:{w.c}"><button aria-pressed={only === w.id} aria-label="{t(w.name)}{colon}{w.n}" title={t(w.name)} onclick={() => (only = only === w.id ? '' : w.id)}><Icon name={w.icon} size="23px" /></button>{#if w.n}<b>{w.n}</b>{/if}</span>
    {/each}
  </div>
  <div class="now">
    {#if only}{@const w = way.find((x) => x.id === only)}
      <div class="gtitle one" style="--c:{w.c}"><b data-why={w.why} role="button" tabindex="0">{t(w.name)}</b> <span>{nowRows.filter((r) => !r.idle).length} {t('in progress')} · {nowRows.filter((r) => r.idle).length} {t('waiting')}</span><button class="small" onclick={() => (only = '')}>✕ {t('Back')}</button></div>
    {:else}<div class="gtitle">{t('Right now')}{#if hidden}{' · '}{hidden} {t('waiting: touch a step to see them')}{/if}</div>{/if}
  <div class="list">
    {#each nowRows as r (r.id)}
      {#if r.kind === 'more'}
        <p class="hint rest">+ {r.n} {t('other|others', r.n)}</p>
      {:else if r.kind === 'free'}
        <div class="item idle" style="--c: var(--c-dl)"><span class="dot"></span><span class="who"><b>{t('Worker')} {r.n}</b><span class="sub">{t('free', 1)}</span></span></div>
      {:else}
        {@const open = isOpen(r)}
        <ActivityCard {r} {open} ontoggle={() => (openJob[r.id] = !open)}>
          {#if r.job?.job?.downloads?.items?.length && r.kind === 'dl'}<Fetches dl={r.job.job.downloads} />{/if}
          {#if r.job}{@render more(r.job)}{/if}
          <div class="row-actions">
            {#if r.job && r.approve}
              <button class="primary small" onclick={() => post(`/api/items/${enc(r.key)}/approve`)}>{t('Approve')}</button>
              <button class="small" onclick={() => confirm(t('Reject this change? Its downloads are removed.')) && post(`/api/items/${enc(r.key)}/reject`)}>{t('Reject')}</button>
            {:else if r.job}
              <button class="small" onclick={() => confirm(t('Cancel the work on this file? Its downloads are removed.')) && post(`/api/items/${enc(r.key)}/cancel`)}>{t('Cancel')}</button>
            {/if}
            {#if r.key}<button class="small" onclick={() => (card = r.key)}>{t('Full card of this file')}</button>{/if}
          </div>
        </ActivityCard>
      {/if}
    {/each}
    {#if nowRows.length === 0}<p class="hint">{only ? t('Nothing here yet.') : t('Nothing is being downloaded or assembled right now.')}</p>{/if}
  </div>
  </div>

  <div class="grp" class:open={grp.ready} style="--c: var(--c-ready)">
    <button class="gh" aria-expanded={grp.ready} onclick={() => (grp.ready = !grp.ready)}>
      <span class="gt"><b>{t('Ready')}</b><span class="sub">{t('wait for a download worker')}</span></span>
      <span class="cnt">{n(readyN)}</span><Chevron open={grp.ready} />
    </button>
    {#if grp.ready}
      <div class="gl" transition:slide={{ duration: reduce ? 0 : 160 }}>
        {#each readyList as r (r.key)}
          <button class="li" onclick={() => (card = r.key)}><span class="lt">{r.title}</span><span class="lr">{gb(r.size)}</span></button>
        {/each}
        {#if readyN > readyList.length}<p class="hint rest">+ {n(readyN - readyList.length)} {t('other|others', readyN - readyList.length)}</p>{/if}
        {#if readyN === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
      </div>
    {/if}
  </div>

  {#if torrents.length}
    <div class="grp" class:open={grp.torrent} style="--c: var(--c-dl)">
      <button class="gh" aria-expanded={grp.torrent} onclick={() => { grp.torrent = !grp.torrent; tshow = TSTEP; }}>
        <span class="gt"><b>{t('Waiting for a torrent')}</b><span class="sub">{t('slow: the other files go on')}</span></span>
        <span class="cnt">{n(torrents.length)}</span><Chevron open={grp.torrent} />
      </button>
      {#if grp.torrent}
        <div class="gl" transition:slide={{ duration: reduce ? 0 : 160 }}>
          {#each torrents.slice(0, tshow) as j (j.key)}
            <button class="li" onclick={() => (card = j.key)}><span class="lt">{j.title}</span>
              <span class="lr two" class:bad={j.left == null && j.still >= 900}><b>{torrentText(j) || '–'}</b><span>{[Math.round(j.progress) + ' %', speedOf(j) ? fromMBs(speedOf(j)) : ''].filter(Boolean).join(' · ')}</span></span></button>
          {/each}
          {#if torrents.length > TSTEP}
            <div class="pager">
              {#if tshow < torrents.length}
                <button onclick={() => (tshow += TSTEP)}>{t('Show the next 5')}</button>
                <button onclick={() => (tshow = Infinity)}>{t('Show all')} ({n(torrents.length)})</button>
              {/if}
              {#if tshow > TSTEP}<button onclick={() => (tshow = TSTEP)}>{t('Show less')}</button>{/if}
            </div>
          {/if}
        </div>
      {/if}
    </div>
  {/if}

  <div class="grp" class:open={grp.next} style="--c: var(--c-prep)">
    <button class="gh" aria-expanded={grp.next} onclick={() => (grp.next = !grp.next)}>
      <span class="gt"><b>{t('Queue')}</b><span class="sub">{t('to analyse, in order')}</span></span>
      <span class="cnt">{n(nextN)}</span><Chevron open={grp.next} />
    </button>
    {#if grp.next}
      <div class="gl" transition:slide={{ duration: reduce ? 0 : 160 }}>
        {#each nextList as r (r.key)}
          <button class="li" onclick={() => (card = r.key)}><span class="lt">{r.title}</span><span class="lr">{gb(r.size)}</span></button>
        {/each}
        {#if nextN > nextList.length}<p class="hint rest">+ {n(nextN - nextList.length)} {t('other|others', nextN - nextList.length)}</p>{/if}
        {#if nextN === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
      </div>
    {/if}
  </div>

  <div class="grp" class:open={grp.done} style="--c: var(--c-done)">
    <button class="gh" aria-expanded={grp.done} onclick={() => (grp.done = !grp.done)}>
      <span class="gt"><b>{t('Finished')}</b><span class="sub">{t(WSUB[win])}</span></span>
      <Chevron open={grp.done} />
    </button>
    <div class="big">
      <div style="--c: var(--c-done)"><b>{#if W}<Count n={okN} />{:else}–{/if}</b><small>{t('succeeded', okN)}</small></div>
      <div style="--c: var(--c-err)"><b>{#if W}<Count n={W.failed ?? 0} />{:else}–{/if}</b><small>{t('failure|failures', W?.failed)}</small></div>
    </div>
    <div class="st">
      <span>{t('Rate')} <b>{rate} {t('per hour')}</b></span>
      <span>{t('Changed')} <b>{f(W?.changed)}</b></span>
      <span>{t('already at best')} <b>{f(W?.nothing)}</b></span>
      <span>{t('track added|tracks added')} <b>{f(W?.audio)}</b></span>
      <span>{t('net space')} <b>{W ? signed(W.net) : '–'}</b></span>
    </div>
    <div class="per" role="group" aria-label={t('Change the period')}>
      {#each WINDOWS as [k]}<button class="pb" class:on={win === k} aria-pressed={win === k} onclick={() => (win = k)}>{t(k)}</button>{/each}
    </div>
    {#if grp.done}
      <div class="gl" transition:slide={{ duration: reduce ? 0 : 160 }}>
        {#each act.recent ?? [] as r (r.key + '|' + r.chips?.ts)}
          <button class="li" onclick={() => (card = r.key)}><span class="lt">{r.title}</span><span class="lr" class:bad={r.status === 'failed'}>{outcome(r)}</span></button>
        {/each}
        {#if (act.recent ?? []).length === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
      </div>
    {/if}
  </div>
{:else}
  <p class="hint">{msg || '...'}</p>
{/if}
 </div>
 {/if}

 {#if part !== 'live'}
 <aside class="side">
  {#if act && (part === 'all' || part === 'engine')}
  <div class="card">
    <h2>{t('Engine')}</h2>
    <p class="status"><b>{feeder?.text ? t(feeder.text) : t('Idle')}</b>{#if feeder?.due}<span class="hint"> · {feeder.due} {t('file waiting|files waiting', feeder.due)}</span>{/if}</p>
    <div class="row">
      {#if !act.confirmed || !act.auto_search}
        <button class="primary" onclick={() => post('/api/start-search', { order: act.order || order })}>{t('Start searching')}</button>
      {/if}
      <button onclick={() => post('/api/pause', { paused: !act.worker.paused })}>{act.worker.paused ? t('Resume') : t('Pause')}</button>
      <label class="inline"><input type="checkbox" checked={act.auto_search} onchange={(e) => post('/api/queue/settings', { auto_search: e.currentTarget.checked })} /> {t('Search automatically')}</label>
    </div>
    <div class="row">
      <label class="inline" title={t('The server adjusts the searches, the buffer of prepared files and the downloads so that something is always downloading. The numbers below become ceilings.')}>
        <input type="checkbox" checked={act.worker.queues?.auto} onchange={(e) => post('/api/queue/settings', { queues_auto: e.currentTarget.checked })} /> {t('Dynamic queues (the server adjusts)')}</label>
    </div>
    {#if act.worker.queues?.auto}
      <p class="hint">{t('Now')}{colon}{act.worker.workers.prepare} {t('search|searches', act.worker.workers.prepare)} · {t('buffer')} ≤ {act.worker.ready_ahead} · {act.worker.queues.downloads || act.worker.concurrency} {t('download|downloads', act.worker.queues.downloads || act.worker.concurrency)}
        {#if act.worker.queues.why} — {act.worker.queues.why}{/if}</p>
      {#if act.worker.queues.log?.length}
        <details><summary class="hint">{t('What the server changed')}</summary>
          {#each act.worker.queues.log.slice().reverse() as l}<div class="hint">{l}</div>{/each}</details>
      {/if}
    {/if}
    <div class="row">
      <label class="inline">{t('Preparation workers')}
        <Stepper value={act.worker.workers.prepare} min={1} max={6} onchange={setPrep} /></label>
      <label class="inline">{t('Download workers')}
        <Stepper value={act.worker.concurrency} min={1} max={8} onchange={setWorkers} /></label>
    </div>
    <div class="row">
      <label class="inline">{t('Prepare first')}
        <select value={act.priority || 'any'} onchange={(e) => setPriority(e.currentTarget.value)}>{#each Object.entries(PRIORITIES) as [k, l]}<option value={k}>{t(l)}</option>{/each}</select></label>
      <label class="inline">{t('Order')}
        <select value={act.order} onchange={(e) => setOrder(e.currentTarget.value)}>{#each ORDERS as o}<option value={o}>{t(ORDER_NAMES[o])}</option>{/each}</select></label>
    </div>
    <div class="row"><button onclick={retryLang}>{t('Search again for missing languages')}</button></div>
    {#if msg}<p class="hint">{msg}</p>{/if}
    <p class="hint">{t('After the download')}{colon}<b>{act.mode === 'auto' ? t('applied automatically') : t('you approve each change')}</b></p>
    {#if act.worker.preflight}
      <details>
        <summary>{t('Start-up checks')}{colon}<b class:ok={act.worker.preflight.state === 'ok'} class:bad={act.worker.preflight.state === 'failed'}>{code(act.worker.preflight.state)}</b></summary>
        {#each act.worker.preflight.checks ?? [] as c}<div class:ok={c.ok} class:bad={!c.ok}>{c.ok ? '✓' : '✗'} {c.name} → <span class="hint">{c.detail}</span></div>{/each}
        <button onclick={() => post('/api/preflight')}>{t('Run the checks again')}</button>
      </details>
    {/if}
  </div>
  {/if}
  {#if part === 'all' || part === 'journal'}
  <div class="card">
    <h2>{t('Journal')}</h2>
    {#if lines.length === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
    {#each shownLog as l}
      <div class="line {l.level}"><span class="hint">{when(l.ts)}</span> {l.msg.length > 140 && !allLog ? l.msg.slice(0, 140) + '…' : l.msg}</div>
    {/each}
    <div class="row">
      <button class="small" onclick={() => (allLog = !allLog)}>{allLog ? t('Summary') : t('Full journal')}</button>
      <label class="inline"><input type="checkbox" bind:checked={onlyProblems} /> {t('Only problems')}</label>
    </div>
  </div>
 {/if}
 </aside>
 {/if}
</div>

{#snippet more(j)}
  {@const coming = (j.job?.downloads?.items ?? []).filter((i) => i.state !== 'fail').flatMap((i) => (i.gives ?? []).map((g) => ({ act: 'added', from: i.title, video: g.video, audio: g.audio && { ...g.audio, channels: g.audio.ch } })))}
  {#if !j.plan && coming.length}
    <div class="lab">{t('Why this choice')}</div>
    <PlanParts parts={coming} />
  {/if}
  {#if j.plan}
    <div class="lab">{t('Why this choice')}</div>
    {#if j.plan.arr_score != null && j.plan.arr_score_cur != null}<div class="hint">{t('Radarr/Sonarr score')}{colon}{j.plan.arr_score_cur} → {j.plan.arr_score}</div>{/if}
    {#if j.plan.parts?.length}<PlanParts parts={j.plan.parts} />
    {:else}{#each j.plan.explain ?? [] as line}<div class="hint">• {line}</div>{/each}{/if}
  {/if}
  {#each j.job?.stages ?? [] as st}
    <div class="hint">{st.state === 'done' ? '✓' : st.state === 'run' ? '⟳' : '·'} {t(st.name)}{st.detail ? colon + st.detail : ''}</div>
  {/each}
  {#if j.note}<div class="hint">{j.note}</div>{/if}
{/snippet}

<style>
  .page { display: grid; grid-template-columns: minmax(0, 2.3fr) minmax(330px, 1fr); gap: 1.4em; align-items: start; }
  .page.one { grid-template-columns: minmax(0, 1fr); }
  @media (max-width: 1000px) { .page { grid-template-columns: 1fr; } }
  .way { display: flex; align-items: center; justify-content: space-between; max-width: 26em; margin: .2em auto 1em; padding: 0 6px; }
  .wy { position: relative; flex: none; width: 48px; height: 48px; box-sizing: border-box; border: 2px solid var(--c); border-radius: 50%; color: var(--c); } .wy button { all: unset; display: grid; place-items: center; width: 100%; height: 100%; border-radius: 50%; cursor: pointer; -webkit-tap-highlight-color: transparent; } .wy button:focus-visible { outline: 2px solid #fff; outline-offset: 4px; } .wy.sel { background: var(--c); color: #000; opacity: 1; } .wy.sel b { background: #fff; } .wy.none { opacity: .38; }
  .wy b { position: absolute; top: -7px; right: -9px; min-width: 20px; height: 20px; padding: 0 5px; box-sizing: border-box; border-radius: 99px; background: var(--c); color: #000; font-size: 12px; font-weight: 700; line-height: 20px; text-align: center; font-variant-numeric: tabular-nums; }
  .to { flex: 1; height: 2px; margin: 0 6px; border-radius: 9px; background: #2b2b2b; } .to.on { background: #5a5a5a; }
  :global(html.mv) .wy.on { animation: beat 2.4s ease-in-out infinite; } @keyframes beat { 50% { box-shadow: 0 0 0 5px color-mix(in srgb, var(--c) 22%, transparent); } }
  .hd:focus-visible, .gh:focus-visible, .li:focus-visible, .pb:focus-visible { outline: 2px solid var(--gold); outline-offset: 2px; }
  .gtitle.one { display: flex; align-items: center; gap: .6em; flex-wrap: wrap; } .gtitle.one b { color: var(--c); font-size: 1.15em; } .gtitle.one button { margin-left: auto; }
  .gtitle { color: var(--dim); font-size: .8em; margin: 0 0 .2em .2em; letter-spacing: .03em; }
  .grp { border: 1px solid var(--c); border-radius: 14px; padding: .4em .9em .6em; margin-top: .7em; background: #000; }
  .gh { all: unset; box-sizing: border-box; width: 100%; cursor: pointer; display: flex; align-items: center; gap: .8em; min-height: 3em; }
  .gt { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: .1em; }
  .gt b { font-weight: 600; }
  .cnt { border: 1px solid var(--c); color: var(--c); border-radius: 99px; padding: .1em .85em; font-weight: 600; font-variant-numeric: tabular-nums; }
  .gl { border-top: 1px solid #1a1a1a; margin-top: .5em; padding-top: .3em; }
  .li { all: unset; box-sizing: border-box; width: 100%; cursor: pointer; display: flex; justify-content: space-between; gap: 1em; padding: .45em .2em; font-size: .92em; }
  .li:hover .lt { color: var(--c); }
  .lt { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .lr { color: var(--dim); white-space: nowrap; font-size: .9em; } .lr.bad { color: var(--c-err); }
  .big { display: grid; grid-template-columns: 1fr 1fr; gap: .6em; margin-top: .3em; }
  .big > div { border: 1px solid var(--c); border-radius: 12px; padding: .5em .8em; }
  .big b { display: block; font-size: 1.7em; font-weight: 600; color: var(--c); font-variant-numeric: tabular-nums; }
  .big small { color: var(--dim); }
  .st { display: grid; grid-template-columns: 1fr 1fr; gap: .3em 1.2em; margin-top: .8em; color: var(--dim); font-size: .88em; }
  .st b { color: var(--text); font-weight: 600; }
  .per { display: flex; gap: .4em; margin-top: .8em; justify-content: center; }
  @media (pointer: coarse) { button.pb { min-height: 44px; } }
  .pb { all: unset; box-sizing: border-box; cursor: pointer; display: inline-flex; align-items: center; min-height: 2em; padding: 0 .95em; border: 1px solid #2a2a2a; border-radius: 99px; font-size: .85em; color: var(--dim); text-transform: capitalize; }
  .pb.on { border-color: var(--c-done); color: var(--c-done); }
  .list { display: flex; flex-direction: column; }
  .item { border-top: 1px solid #151515; }
  .hd { all: unset; box-sizing: border-box; width: 100%; cursor: pointer; display: grid; grid-template-columns: 14px minmax(0, 1.4fr) minmax(8em, 2fr) 4.2em 5.5em; gap: 1.1em; align-items: center; min-height: 3.6em; padding: .35em .2em; }
  .hd:hover .who b { color: var(--c); }
  .dot { width: 10px; height: 10px; border-radius: 99px; background: var(--c); }
  .dot.live { animation: dotpulse 1.6s ease-in-out infinite; }
  .who { display: flex; flex-direction: column; gap: .1em; min-width: 0; }
  .who b { font-size: 1.02em; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; transition: color .2s; }
  .sub { color: var(--dim); font-size: .82em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .sub .warn { color: var(--bad); }
  .pc { text-align: right; font-weight: 600; font-variant-numeric: tabular-nums; }
  .tm { text-align: right; color: var(--dim); font-size: .85em; font-variant-numeric: tabular-nums; }
  .item.bad .who b { color: var(--c-err); }
  .pane { margin: 0 0 .9em 2em; padding: .9em 1.1em; background: #0a0a0a; border: 1px solid #1a1a1a; border-radius: 14px; display: flex; flex-direction: column; gap: .7em; }
  .chips { display: flex; gap: 5px; flex-wrap: wrap; }
  .row-actions { display: flex; gap: .5em; flex-wrap: wrap; }
  .lr.two { display: flex; flex-direction: column; align-items: flex-end; } .lr.two b { color: #ddd; font-weight: 600; } .lr.two.bad b { color: var(--c-err); }
  .pager { display: flex; flex-wrap: wrap; gap: .5em; margin: .5em 0 .2em; } .pager button { flex: 1 1 auto; min-height: 42px; }
  .rest { margin: .3em 0 .3em 2em; }
  .lab { font-size: .75em; color: var(--dim); margin: .4em 0 .1em; text-transform: uppercase; letter-spacing: .04em; }
  .status { font-size: 1.05em; margin: .2em 0 .6em; }
  .inline { display: inline-flex; align-items: center; gap: .5em; }
  select { width: auto; }
  .line { font-size: .85em; padding: .15em 0; } .line.error { color: var(--bad); } .line.warning { color: var(--warn); }
  @keyframes dotpulse { 50% { opacity: .35; } }
  @media (max-width: 700px) { .hd { grid-template-columns: 14px minmax(0, 1fr) 3.6em; } .tm { display: none; } }
  :global(html:not(.mv)) .dot.live { animation: none; }
</style>
