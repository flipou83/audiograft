<script>
  // One card of "Right now", the same frame for every step: closed it shows the title, the step, the five-part bar and
  // the work under way; touch it to see how long each step took, the file before and after, and the buttons.
  import { t, dec, unit } from './i18n.svelte.js';
  import { moves } from './motion.js';
  import { SOUND as NAMES, soundName, videoName as video, fromMBs, SHORTLY, layout } from './names.js';
  import Flag from './Flag.svelte';
  import Rail from './Rail.svelte';
  import { nameOf, colorOf } from './rail.js';
  import Comet from './Comet.svelte';
  import Chevron from './Chevron.svelte';
  import Track from './Track.svelte';
  import Pills from './Pills.svelte';
  import Change from './Change.svelte';
  import Icon from './Icon.svelte';
  import { withChange } from './left.js';
  import { wanted } from './tries.js';
  import { slide } from 'svelte/transition';

  // r: a row of the Activity list (kind 'dl' or 'asm'); children: what goes at the bottom of the open card
  let { r, i = 0, open = false, ontoggle, children } = $props();

  const STEPS = ['Preparation', 'Prepared', 'Download', 'Assembly', 'Video check', 'Done'];
  const KEYS = ['prepare', 'ready', 'download'];
  const reduce = !moves();

  const audio = (a) => soundName(a.cls, a.ch, a.lang);
  const gb = (n) => (n ? dec((n / 1e9), 1) + ' ' + unit('GB') : '');
  const list = (tracks) => [...new Set(tracks.map(audio).filter(Boolean))];
  function fmt(s) {
    s = Math.round(s ?? 0);
    if (s < 60) return s + ' s';
    if (s < 3600) return Math.floor(s / 60) + ' min ' + String(s % 60).padStart(2, '0');
    return Math.floor(s / 3600) + ' h ' + String(Math.floor((s % 3600) / 60)).padStart(2, '0');
  }

  let j = $derived(r.job ?? {});
  let rail = $derived(r.approve ? null : j.job?.rail); // the whole work, from the download to the last move
  let items = $derived(j.job?.downloads?.items ?? []);
  let queued = $derived(items.some((i) => i.state === 'run') && items.every((i) => i.state !== 'run' || i.phase === 'queued')); // in the line of the download program
  // what comes in now, all the files of this film together
  let speed = $derived(items.reduce((s, i) => s + (i.state === 'run' && (i.phase ?? 'download') === 'download' ? i.speed ?? 0 : 0), 0));
  // how fast the step goes: what comes in, the pictures read per second, the megabytes, or how many times faster than the film
  let fast = $derived.by(() => {
    if (speed) return fromMBs(speed);
    if (r.wait || !r.live) return '';
    const s = j.job?.speed;
    if (j.line?.fps && j.doing !== 'sound') return Math.round(j.line.fps) + ' ' + t('frames/s');
    if (!s) return '';
    return s.unit === 'mbs' ? fromMBs(s.value) : t('{n}× the film').replace('{n}', s.value < 10 ? dec(s.value, 1) : Math.round(s.value));
  });
  let want = $derived(wanted(items)); // one line per thing to get, with its tries
  let gives = $derived(want.filter((w) => !w.lost));
  const SIGN = { fail: ['x', 'var(--c-err)', 'Failed'], done: ['check', 'var(--c-done)', 'Received'], run: ['download', 'var(--c-dl)', 'Downloading'], post: ['package', 'var(--c-dl)', 'Unpacking'], wait: ['clock', '#8a928f', 'Waiting its turn'] };
  // what it is doing exactly, beside the name of the step
  const DOING = { join: 'Merges the tracks', place: 'Puts it in place', look: 'Reads the file', video: 'Compares the video', audio: 'Compares the audio', sync: 'Audio in time', subs: 'Subtitles in time', same: 'Same film?',
    listen: 'Which language?', extract: 'Takes the audio', clean: 'Cleans', whole: 'Whole film', ends: 'Start and end', room: 'Waits for room', watched: 'Being watched' };
  // (never nothing while a file is being made or checked: it waits, or the whole name of what it does is written)
  let doing = $derived(r.what ?? (r.kind === 'dl' && !r.over ? '' : r.wait ? t('Waiting its turn') : !r.live ? '' : DOING[j.doing] ? t(DOING[j.doing]) : (j.step ?? '').replace(/\s*[(:].*$/, '')));
  let step = $derived(r.kind === 'check' ? 4 : r.kind === 'asm' || r.over ? 3 : 2);
  const stepColor = ['var(--c-prep)', 'var(--c-ready)', 'var(--c-dl)', 'var(--c-asm)', 'var(--c-check)', 'var(--c-done)'];

  function state(it) {
    if (it.state === 'done') return t('Received');
    if (it.state === 'fail') return t('Failed');
    if (it.state === 'wait') return t('Waiting its turn');
    if (it.phase === 'queued') return t('Queue');
    if (it.phase === 'post') return it.sub === 'repair' || it.sub === 'verify' ? t('Repair') : t('Unpacking');
    const bits = [Math.round(it.pct ?? 0) + ' %'];
    if (it.speed) bits.push(fromMBs(it.speed));
    return bits.join(' · ');
  }
  // the lines of work under way: what is being fetched, or the step of the assembly
  let work = $derived.by(() => {
    if (r.kind === 'dl' && items.length) {
      return items.flatMap((it) => (it.gives?.length ? it.gives : [{}]).map((g) => ({
        label: g.video ? t('Video') + ' ' + video(g.video) : g.audio ? audio(g.audio) : t('Content'), value: state(it), bad: it.state === 'fail' })));
    }
    const all = j.job?.stages ?? [];
    const busy = all.filter((s) => s.state === 'run' || s.state === 'fail');
    const shown = busy.length ? busy : all.slice(-1);
    if (!shown.length) return r.sub ? [{ label: r.sub, value: '' }] : [];
    return shown.map((s) => ({ label: t(s.name.replace(/\s*\(.*$/, '')), bad: s.state === 'fail',
      value: s.state === 'run' && s.pct != null ? Math.round(s.pct) + ' %' : s.state === 'done' ? '✓' : s.state === 'fail' ? '✗' : '' }));
  });

  // the big bar in pieces: the picture, each sound track, the final assembly (during downloads, from what each one brings)
  let parts = $derived.by(() => {
    if (j.job?.parts?.length) return j.job.parts;
    if (r.kind !== 'dl' || !items.length) return [];
    const again = new Set(gives.map((g) => g.key)); // what failed and is tried again is one piece only
    const out = items.flatMap((it) => (it.gives ?? []).filter((g) => it.state !== 'fail' || !again.has(g.video ? 'video' : [g.audio?.lang, g.audio?.cls, g.audio?.ch].join('|'))).map((g) => ({ kind: g.video ? 'video' : 'audio', cls: g.audio?.cls, ch: g.audio?.ch, lang: g.audio?.lang,
      pct: it.state === 'done' ? 50 : Math.max(0, Math.min(100, it.pct ?? 0)) / 2, note: it.state === 'done' ? 'Downloaded' : it.state === 'wait' || it.phase === 'queued' ? 'Waiting' : it.state === 'fail' ? 'Failed' : it.phase && it.phase !== 'download' ? (it.sub === 'repair' ? 'Repair' : 'Unpacking') : 'Downloading' })));
    return out.length ? [...out.sort((a, b) => (a.kind === 'video' ? -1 : b.kind === 'video' ? 1 : 0)), { kind: 'final', pct: 0, note: 'Waiting' }] : [];
  });
  // a piece that waits, or whose turn is over, does not shine
  const OVER = ['Downloaded', 'Kept', 'Synced', 'Verified', 'Done'];
  const ARRIVING = ['Downloading', 'Unpacking', 'Repair', 'Waiting'];
  const STILL = [...OVER, 'Waiting', 'Failed'];
  const moving = (p) => p.pct < 100 && !STILL.includes(p.note);
  // what is shown of a piece is the step it is in, from 0 to 100, then a tick: not its share of the whole work, where a
  // piece that has arrived counts for half
  const pctOf = (p) => (OVER.includes(p.note) ? 100 : p.kind === 'final' || p.kind === 'check' ? p.pct : ARRIVING.includes(p.note) ? p.pct * 2 : Math.max(0, p.pct - 50) * 2);
  const said = (p) => (OVER.includes(p.note) ? '✓' : p.note === 'Failed' ? '✕' : p.note === 'Unpacking' && !p.pct ? '…' : Math.round(pctOf(p)) + ' %');
  // a piece downloaded and not assembled yet keeps the colour of the downloads
  const tone = (p) => (p.note === 'Failed' ? 'var(--c-err)' : p.note === 'Downloaded' ? 'var(--c-dl)' : pctOf(p) >= 100 ? 'var(--c-done)' : 'var(--c)');
  const short = (p) => (p.kind === 'video' ? t('Video') : p.kind === 'final' ? t(r.kind === 'check' ? 'Assembly' : 'Final') : p.kind === 'check' ? t(p.cls === 'audio' ? 'Sound check' : 'Video check') : NAMES[p.cls] ?? p.cls ?? '');
  const full = (p) => (p.kind === 'video' ? t('Video') : p.kind === 'final' ? t('Final assembly') : p.kind === 'check' ? t(p.cls === 'audio' ? 'Check of the added sound' : 'Video check') : [SHORTLY[p.cls] ?? p.cls, layout(p.ch)].filter(Boolean).join(' '));
  // a film at the video check is already assembled: two pieces say it all, the others come back when the card is open
  let shown = $derived(r.kind === 'check' && !open ? [{ kind: 'final', pct: 100, note: 'Done' }, ...parts.filter((p) => p.kind === 'check')] : parts);
  let total = $derived(r.over ? r.pct : r.kind === 'check' ? Math.round(parts.find((p) => p.kind === 'check')?.pct ?? r.pct ?? 0) : parts.length ? Math.round(whole(parts)) : r.pct);
  const mean = (l, f) => l.reduce((s, p) => s + f(p), 0) / l.length;
  // of the whole step: the download, then the assembly, each from 0 to 100
  function whole(l) {
    if (r.kind === 'dl') return mean(l.filter((p) => p.kind !== 'final'), pctOf);
    const start = (50 * l.filter((p) => p.kind === 'video' || p.kind === 'audio').length) / l.length;
    return Math.max(0, ((mean(l, (p) => p.pct) - start) * 100) / (100 - start));
  }
  let reading = $derived(j.job?.reading);

  let before = $derived([video(j.current?.video), gb(j.size), ...list(j.current?.audio ?? [])].filter(Boolean).join(' · '));
  let after = $derived.by(() => {
    const newVideo = gives.find((g) => g.video)?.video;
    const added = gives.length ? list(gives.filter((g) => g.audio).map((g) => g.audio)) : parts.filter((x) => x.kind === 'audio').map(full);
    const size = gb(j.plan?.target_size);
    if (!newVideo && !added.length && !size) return t('Known once the plan is ready');
    return [video(newVideo ?? j.current?.video), size, ...added.map((a) => (gives.length ? '+ ' : '') + a)].filter(Boolean).join(' · ');
  });
  // the film, one thing per line. From the plan once it is made (everything is downloaded and compared): what stays,
  // what goes away (-), then what comes (+). Before that nothing is sure: only what is being downloaded is shown;
  // with nothing to download yet, the file as it is
  let lines = $derived.by(() => {
    if (j.plan?.parts?.length) return withChange(j.plan.parts);
    const flat = (a) => ({ ...a, channels: a.ch ?? a.channels });
    const got = gives.length ? gives.filter((g) => g.audio).map((g) => g.audio) : parts.filter((p) => p.kind === 'audio' && p.note !== 'Kept');
    const own = j.current?.video?.codec ? j.current.video : null, next = gives.find((g) => g.video)?.video;
    if (want.length) return want.map((w) => ({ act: w.lost ? 'removed' : 'added', video: w.video, audio: w.audio && flat(w.audio), tries: w.tries, lost: w.lost }));
    const coming = [...(next ? [{ act: 'added', video: next }] : []), ...got.map((a) => ({ act: 'added', audio: flat(a) }))];
    if (coming.length) return coming;
    return [...(own ? [{ act: 'kept', video: own }] : []), ...(j.current?.audio ?? []).map((a) => ({ act: 'kept', audio: flat(a) }))];
  });
  const stepTime = (i) => {
    const s = j.times?.[KEYS[i]];
    if (i < step) return s != null ? fmt(s) : '✓';
    if (i === step) return r.approve ? t('to approve') : t('under way');
    return '';
  };
</script>

<div class="ac en" style="--c: {r.color}; --i:{i * 2}">
  <button class="top" aria-expanded={open} onclick={ontoggle}>
    <span class="hl">
      <b class="title">{r.title}</b>
      <Chevron {open} />
    </span>
    {#if r.job}
      <span class="ls">
        {#each lines as l}
          <span class="ln" class:plus={l.act === 'added'} class:gone={l.act === 'removed'}><b aria-label={l.act === 'added' ? t('To add') : l.lost ? t('not found') : l.act === 'removed' ? t('removed', 1) : undefined}>{l.act === 'added' ? '+' : l.act === 'removed' ? '−' : ''}</b>{#if l.act === 'change'}<Change was={l.was} now={l.now} />{:else}<span class="tr"><Pills tight video={l.video} audio={l.audio ? [l.audio] : []} />{#if l.tries}<span class="sg">{#each l.tries as s}<i style="color:{SIGN[s][1]}" class:dn={s === 'run' && r.live} title={t(SIGN[s][2])}><Icon name={SIGN[s][0]} size="1.2em" /><span class="sr">{t(SIGN[s][2])}</span></i>{/each}{#if l.lost}<em>{t('not found')}</em>{/if}</span>{/if}</span>{/if}</span>
        {/each}
      </span>
    {/if}
    {#if rail}<Rail {rail} live={r.live} wait={r.wait ? r.sub : queued ? t('Waiting its turn') : ''} {fast} note={[r.kind === 'dl' && !r.over && items.length > 1 ? r.what : '', r.time].filter(Boolean).join(' · ')} />{#if r.warn}<span class="meta warn">⚠ {r.warn}</span>{/if}{:else}
    <span class="go">
      <span class="badge">{r.stage}</span>
      {#if doing}<span class="do" class:num={/^\d/.test(doing)}>{doing}</span>{/if}
      <span class="bar"><Comet pct={r.live && !total ? null : total ?? 0} live={r.live} color="var(--c)" height={7} words={fast} /></span>
      <span class="pc">{total != null ? total + ' %' : ''}</span>
    </span>
    <span class="meta">{[r.kind === 'dl' || r.kind === 'check' || r.wait ? r.sub : '', r.time].filter(Boolean).join(' · ')}{#if r.warn}<span class="warn"> · ⚠ {r.warn}</span>{/if}</span>
    {/if}
    {#each r.kind === 'dl' ? [] : work.filter((w) => w.bad) as w}<span class="wl bad"><span class="wn">{w.label}</span><span class="wv">{w.value}</span></span>{/each}
  </button>
  {#if open}
    <div class="more" transition:slide={{ duration: reduce ? 0 : 180 }}>
      {#if rail}<div>{#each rail.steps as s, i (s.id)}<span class="wl st" class:off={i > rail.at}><span class="wn"><u class="dot" style="background:{i > rail.at ? '#444' : colorOf(s)}"></u>{i + 1}. {t(nameOf(s))}</span><span class="wv">{[...(s.by ?? []), i < rail.at ? '✓' : i === rail.at ? Math.round(s.pct) + ' %' : ''].filter(Boolean).join(' · ')}</span></span>{/each}</div>{/if}
      <div>
    {#if parts.length}
      <span class="pseg" style="grid-template-columns: repeat({shown.length}, minmax(0, 1fr))">
        {#each shown as p}<span><Comet pct={moving(p) && r.live && !pctOf(p) ? null : pctOf(p)} live={r.live && moving(p)} color={tone(p)} height={7} /><small>{short(p)}</small><em>{said(p)}</em></span>{/each}
      </span>
      {#each r.kind === 'check' && !open ? [] : shown as p}
        <span class="pl" class:au={p.kind === 'audio'}><span class="wn"><u style="background:{tone(p)}"></u>{#if p.lang && p.lang !== 'und'}<Flag lang={p.lang} quebec={p.quebec} /> {/if}{#if p.kind === 'audio' && p.cls}<Track cls={p.cls} ch={p.ch} />{:else}{full(p)}{/if}</span><span class="wv">{t(p.note)}</span><span class="pp">{said(p)}</span></span>
      {/each}
      <span class="meta">{[reading ? fromMBs(reading.mbs) : '', j.idle != null && !r.wait ? t('last movement {n} ago').replace('{n}', fmt(j.idle)) : '', reading ? fmt(reading.eta) + ' ' + t('left for this reading') : ''].filter(Boolean).join(' · ')}</span>
    {:else}
      {#if !rail}<span class="seg" aria-hidden="true">
        {#each STEPS as _, i}{#if i === step && r.live}<span class="on"><Comet live height={5} /></span>{:else}<i class:done={i < step} class:cur={i === step}></i>{/if}{/each}
      </span>{/if}
      {#each work as w}
        <span class="wl" class:bad={w.bad}><span class="wn">{w.label}</span><span class="wv">{w.value}</span></span>
      {/each}
    {/if}
      </div>
      <div class="tl">
        {#each STEPS as name, i}
          <div class:done={i < step} class:cur={i === step} style="--s: {stepColor[i]}"><span>{t(name)}</span><small>{stepTime(i)}</small></div>
        {/each}
      </div>
      <div class="ba">
        <div><small>{t('Before')}</small>{before || '?'}</div>
        <div><small>{t('After (planned)')}</small>{after}</div>
      </div>
      {@render children?.()}
    </div>
  {/if}
</div>

<style>
  .ac { border: 1px solid var(--c); border-radius: 14px; background: #000; padding: .2em .9em; margin-top: .6em; min-width: 0; }
  .top { all: unset; box-sizing: border-box; display: block; width: 100%; cursor: pointer; padding: .5em 0 .4em; }
  .top:focus-visible { outline: 2px solid var(--gold); outline-offset: 2px; }
  .hl { display: flex; align-items: center; gap: .7em; }
  .title { flex: 1; min-width: 0; overflow-wrap: anywhere; font-weight: 600; line-height: 1.3; }
  .ls { display: grid; gap: .45em; margin-top: .7em; }
  .ln { display: grid; grid-template-columns: 1.1em minmax(0, 1fr); align-items: center; }
  .ln b { font-size: 1.15em; font-weight: 600; color: var(--dim); } .plus b { color: var(--c-done); } .gone b { color: #ff6b6b; }
  .gone :global(.cap) { --l: #ff6b6b !important; color: #b5b5b5; } .gone :global(.ce) { text-decoration: line-through; text-decoration-color: #ff6b6b; } .gone :global(.flag) { opacity: .55; }
  .ln :global(.cap) { font-size: 13px; justify-self: start; } .ln :global(.ce) { padding: 0 .5em; }
  .tr { display: flex; align-items: center; gap: .7em; min-width: 0; flex-wrap: wrap; } .sg { display: inline-flex; align-items: center; gap: .35em; } .sg i { display: grid; place-items: center; position: relative; } .sg em { font-style: normal; color: var(--c-err); font-size: .84em; margin-left: .2em; }
  .sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  :global(html.mv) .sg .dn { animation: fall 1.6s ease-in-out infinite; } @keyframes fall { 50% { opacity: .45; } }
  .go { display: flex; align-items: center; gap: .8em; margin-top: .9em; } .bar { flex: 1; min-width: 0; }
  .badge { background: var(--c); color: #000; font-weight: 600; padding: .1em .75em; border-radius: 99px; white-space: nowrap; }
  .do { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; border: 1px solid var(--c); color: var(--c); padding: .05em .75em; border-radius: 99px; }
  .badge, .do { font-size: .84em; } .do.num { font-size: 1em; font-weight: 600; padding: 0 .8em; font-variant-numeric: tabular-nums; }
  .pc { font-weight: 600; min-width: 3.2em; text-align: right; font-variant-numeric: tabular-nums; }
  .ac { container: card / inline-size; }
  @container card (max-width: 500px) { .go { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; gap: .5em .6em; } .do { grid-area: 1 / 2; justify-self: start; max-width: 100%; box-sizing: border-box; } .pc { grid-area: 1 / 3; min-width: 0; } .bar { grid-area: 2 / 1 / 3 / 4; } }
  .meta { display: block; color: var(--dim); font-size: .82em; margin-top: .1em; }
  .warn { color: var(--bad); }
  .seg { display: flex; gap: 3px; margin: .5em 0 .3em; }
  .seg i { flex: 1; height: 5px; border-radius: 99px; background: #151515; }
  .seg i.done { background: var(--c-done); }
  .seg i.cur { background: var(--c); }
  .seg .on { flex: 1; }
  .pseg { display: grid; gap: 7px; margin: .6em 0 .5em; }
  .pseg > span { min-width: 0; display: flex; flex-direction: column; }
  .pl u.ok { background: var(--c-done); }
  .pseg small { font-size: .74em; color: var(--dim); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; margin-top: .45em; }
  .pseg em { font-style: normal; font-size: .82em; font-weight: 600; font-variant-numeric: tabular-nums; }
  .pl { display: grid; grid-template-columns: minmax(0, 1.7fr) minmax(0, 1fr) 3.4em; gap: .6em; align-items: center; padding: .35em 0; border-top: 1px solid #1a1a1a; font-size: .88em; }
  .pl.au { grid-template-columns: auto minmax(0, 1fr) 3.4em; } .pl.au .wn { display: flex; align-items: center; gap: .45em; overflow: visible; } .pl.au u { margin: 0; flex: none; } .pl.au .wv { white-space: nowrap; }
  @media (max-width: 430px) { .pl.au .wv { visibility: hidden; } }
  .pl u { display: inline-block; width: 7px; height: 7px; border-radius: 50%; background: var(--c); margin-right: .5em; text-decoration: none; }
  .pl .wv { overflow: hidden; text-overflow: ellipsis; }
  .pp { text-align: right; font-weight: 600; font-variant-numeric: tabular-nums; }
  .wl { display: flex; justify-content: space-between; gap: 1em; padding: .35em 0; border-top: 1px solid #1a1a1a; font-size: .9em; }
  .wn { min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .wv { color: var(--dim); white-space: nowrap; font-variant-numeric: tabular-nums; }
  .wl.st .wn { white-space: normal; }
  .wl.off .wn { color: var(--dim); } .dot { display: inline-block; width: 7px; height: 7px; border-radius: 50%; margin-right: .6em; text-decoration: none; }
  .wl.bad, .wl.bad .wv { color: var(--c-err); }
  .more { display: flex; flex-direction: column; gap: .7em; border-top: 1px solid #1a1a1a; padding: .7em 0 .5em; }
  .tl { display: flex; gap: 4px; }
  .tl div { flex: 1; min-width: 0; text-align: center; padding: .35em .1em; border-radius: 8px; background: #0d0d0d; color: #6b7370; font-size: .76em; display: flex; flex-direction: column; overflow: hidden; }
  .tl span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .tl small { font-size: .95em; min-height: 1.3em; }
  .tl div.done { color: var(--s); }
  .tl div.cur { background: var(--s); color: #000; font-weight: 600; }
  .ba { display: grid; grid-template-columns: 1fr 1fr; gap: .5em; }
  .ba > div { background: #0d0d0d; border-radius: 10px; padding: .5em .7em; font-size: .88em; overflow-wrap: anywhere; }
  .more :global(.hint) { overflow-wrap: anywhere; min-width: 0; }
  .ba small { display: block; color: var(--dim); margin-bottom: .15em; }
  @media (max-width: 500px) { .ba { grid-template-columns: 1fr; } .tl div { font-size: .66em; } }
</style>
