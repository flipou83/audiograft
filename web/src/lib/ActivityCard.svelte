<script>
  // One card of "Right now", the same frame for every step: closed it shows the title, the step, the five-part bar and
  // the work under way; touch it to see how long each step took, the file before and after, and the buttons.
  import { t, dec, unit, locale } from './i18n.svelte.js';
  import { slide } from 'svelte/transition';

  // r: a row of the Activity list (kind 'dl' or 'asm'); children: what goes at the bottom of the open card
  let { r, open = false, ontoggle, children } = $props();

  const NAMES = { truehd: 'TrueHD', truehd_atmos: 'TrueHD Atmos', ddp: 'DD+', ddp_atmos: 'DD+ Atmos', ac3: 'DD', dtshd_ma: 'DTS-HD MA', dts_x: 'DTS:X', dts: 'DTS', flac: 'FLAC', aac: 'AAC', opus: 'Opus', pcm: 'PCM', mp3: 'MP3' };
  const LAYOUT = { 1: '1.0', 2: '2.0', 3: '2.1', 6: '5.1', 7: '6.1', 8: '7.1' };
  const CODEC = { av1: 'AV1', hevc: 'HEVC', h265: 'HEVC', h264: 'H.264', avc: 'H.264' };
  const HDR = { dv_hdr10plus: 'DV + HDR10+', dv: 'Dolby Vision', hdr10plus: 'HDR10+', hdr10: 'HDR10', hdr: 'HDR' };
  const STEPS = ['Preparation', 'Prepared', 'Download', 'Assembly', 'Done'];
  const KEYS = ['prepare', 'ready', 'download', 'assemble'];
  const reduce = typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches;

  const video = (v) => (v ? [CODEC[v.codec] ?? (v.codec ?? '').toUpperCase(), v.res, HDR[v.hdr] ?? ''].filter(Boolean).join(' ') : '');
  const audio = (a) => [NAMES[a.cls] ?? a.cls, LAYOUT[a.ch] ?? '', a.lang && a.lang !== 'und' ? a.lang : ''].filter(Boolean).join(' ');
  const gb = (n) => (n ? dec((n / 1e9), 1) + ' ' + unit('GB') : '');
  const list = (tracks) => [...new Set(tracks.map(audio).filter(Boolean))];
  function fmt(s) {
    s = Math.round(s ?? 0);
    if (s < 60) return s + ' s';
    if (s < 3600) return Math.floor(s / 60) + ' min ' + String(s % 60).padStart(2, '0');
    return Math.floor(s / 3600) + ' h ' + String(Math.floor((s % 3600) / 60)).padStart(2, '0');
  }

  let j = $derived(r.job ?? {});
  let items = $derived(j.job?.downloads?.items ?? []);
  let gives = $derived(items.flatMap((i) => i.gives ?? []));
  let step = $derived(r.kind === 'asm' ? 3 : 2);
  const stepColor = ['var(--c-prep)', 'var(--c-ready)', 'var(--c-dl)', 'var(--c-asm)', 'var(--c-done)'];

  function state(it) {
    if (it.state === 'done') return t('Received');
    if (it.state === 'fail') return t('Failed');
    if (it.state === 'wait') return t('Waiting its turn');
    if (it.phase === 'queued') return t('Queue');
    if (it.phase === 'post') return it.sub === 'repair' || it.sub === 'verify' ? t('Repair') : t('Unpacking');
    const bits = [Math.round(it.pct ?? 0) + ' %'];
    if (it.speed) bits.push(dec(it.speed, 1) + ' ' + unit('MB/s'));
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
  const langName = (l) => { if (!l || l === 'und') return ''; try { return new Intl.DisplayNames([locale()], { type: 'language' }).of(l); } catch { return l; } };
  const cap = (s) => s.charAt(0).toUpperCase() + s.slice(1);
  let parts = $derived.by(() => {
    if (j.job?.parts?.length) return j.job.parts;
    if (r.kind !== 'dl' || !items.length) return [];
    const out = items.flatMap((it) => (it.gives ?? []).map((g) => ({ kind: g.video ? 'video' : 'audio', cls: g.audio?.cls, ch: g.audio?.ch, lang: g.audio?.lang,
      pct: it.state === 'done' ? 50 : Math.max(0, Math.min(100, it.pct ?? 0)) / 2, note: it.state === 'done' ? 'Downloaded' : it.state === 'wait' ? 'Waiting' : it.state === 'fail' ? 'Failed' : 'Downloading' })));
    return out.length ? [...out.sort((a, b) => (a.kind === 'video' ? -1 : b.kind === 'video' ? 1 : 0)), { kind: 'final', pct: 0, note: 'Waiting' }] : [];
  });
  const short = (p) => (p.kind === 'video' ? t('Video') : p.kind === 'final' ? t('Final') : NAMES[p.cls] ?? p.cls ?? '');
  const full = (p) => (p.kind === 'video' ? t('Video') : p.kind === 'final' ? t('Final assembly') : cap([langName(p.lang), NAMES[p.cls] ?? p.cls, LAYOUT[p.ch] ?? ''].filter(Boolean).join(' ')));
  let total = $derived(parts.length ? Math.round(parts.reduce((s, p) => s + p.pct, 0) / parts.length) : r.pct);
  let reading = $derived(j.job?.reading);

  let before = $derived([video(j.current?.video), gb(j.size), ...list(j.current?.audio ?? [])].filter(Boolean).join(' · '));
  let after = $derived.by(() => {
    const newVideo = gives.find((g) => g.video)?.video;
    const added = gives.length ? list(gives.filter((g) => g.audio).map((g) => g.audio)) : parts.filter((x) => x.kind === 'audio').map(full);
    const size = gb(j.plan?.target_size);
    if (!newVideo && !added.length && !size) return t('Known once the plan is ready');
    return [video(newVideo ?? j.current?.video), size, ...added.map((a) => (gives.length ? '+ ' : '') + a)].filter(Boolean).join(' · ');
  });
  const stepTime = (i) => {
    const s = j.times?.[KEYS[i]];
    if (i < step) return s != null ? fmt(s) : '✓';
    if (i === step) return r.approve ? t('to approve') : t('under way');
    return '';
  };
</script>

<div class="ac" style="--c: {r.color}">
  <button class="top" aria-expanded={open} onclick={ontoggle}>
    <span class="hl">
      <b class="title">{r.title}</b>
      <span class="badge">{r.stage}</span>
      <span class="pc">{total != null ? total + ' %' : ''}</span>
      <span class="chev" class:up={open} aria-hidden="true">▾</span>
    </span>
    <span class="meta">{[r.kind === 'dl' ? r.sub : '', r.time].filter(Boolean).join(' · ')}{#if r.warn}<span class="warn"> · ⚠ {r.warn}</span>{/if}</span>
    {#if parts.length}
      <span class="pseg" style="grid-template-columns: repeat({parts.length}, minmax(0, 1fr))">
        {#each parts as p}<span><i><b class:ok={p.pct >= 100} style="width:{p.pct}%"></b></i><small>{short(p)}</small><em>{Math.round(p.pct)} %</em></span>{/each}
      </span>
      {#each parts as p}
        <span class="pl"><span class="wn"><u class:ok={p.pct >= 100}></u>{full(p)}</span><span class="wv">{t(p.note)}</span><span class="pp">{Math.round(p.pct)} %</span></span>
      {/each}
      <span class="meta">{[reading ? Math.round(reading.mbs) + ' ' + unit('MB/s') : '', j.idle != null ? t('last movement') + ' ' + fmt(j.idle) : '', reading ? fmt(reading.eta) + ' ' + t('left for this reading') : ''].filter(Boolean).join(' · ')}</span>
    {:else}
      <span class="seg" aria-hidden="true">
        {#each STEPS as _, i}<i class:done={i < step} class:cur={i === step} class:live={i === step && r.live}></i>{/each}
      </span>
      {#each work as w}
        <span class="wl" class:bad={w.bad}><span class="wn">{w.label}</span><span class="wv">{w.value}</span></span>
      {/each}
    {/if}
  </button>
  {#if open}
    <div class="more" transition:slide={{ duration: reduce ? 0 : 180 }}>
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
  .title { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-weight: 600; }
  .badge { background: var(--c); color: #000; font-weight: 600; font-size: .78em; padding: .1em .75em; border-radius: 99px; white-space: nowrap; }
  .pc { font-weight: 600; min-width: 3.2em; text-align: right; font-variant-numeric: tabular-nums; }
  .chev { color: var(--dim); transition: transform .15s; }
  .chev.up { transform: rotate(180deg); }
  .meta { display: block; color: var(--dim); font-size: .82em; margin-top: .1em; }
  .warn { color: var(--bad); }
  .seg { display: flex; gap: 3px; margin: .5em 0 .3em; }
  .seg i { flex: 1; height: 5px; border-radius: 99px; background: #151515; }
  .seg i.done { background: var(--c-done); }
  .seg i.cur { background: var(--c); }
  .seg i.live { animation: pulse 1.6s ease-in-out infinite; }
  .pseg { display: grid; gap: 4px; margin: .6em 0 .5em; }
  .pseg > span { min-width: 0; display: flex; flex-direction: column; }
  .pseg i { display: block; height: 9px; border-radius: 4px; background: #151515; overflow: hidden; }
  .pseg b { display: block; height: 100%; background: var(--c); }
  .pseg b.ok, .pl u.ok { background: var(--c-done); }
  .pseg small { font-size: .74em; color: var(--dim); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; margin-top: .25em; }
  .pseg em { font-style: normal; font-size: .82em; font-weight: 600; font-variant-numeric: tabular-nums; }
  .pl { display: grid; grid-template-columns: minmax(0, 1.7fr) minmax(0, 1fr) 3.4em; gap: .6em; align-items: center; padding: .35em 0; border-top: 1px solid #1a1a1a; font-size: .88em; }
  .pl u { display: inline-block; width: 7px; height: 7px; border-radius: 50%; background: var(--c); margin-right: .5em; text-decoration: none; }
  .pl .wv { overflow: hidden; text-overflow: ellipsis; }
  .pp { text-align: right; font-weight: 600; font-variant-numeric: tabular-nums; }
  .wl { display: flex; justify-content: space-between; gap: 1em; padding: .35em 0; border-top: 1px solid #1a1a1a; font-size: .9em; }
  .wn { min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .wv { color: var(--dim); white-space: nowrap; font-variant-numeric: tabular-nums; }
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
  @keyframes pulse { 50% { opacity: .45; } }
  @media (prefers-reduced-motion: reduce) { .seg i.live { animation: none; } }
  @media (max-width: 500px) { .ba { grid-template-columns: 1fr; } .tl div { font-size: .66em; } }
</style>
