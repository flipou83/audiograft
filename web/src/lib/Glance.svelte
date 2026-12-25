<script>
  // What one part has to say without being opened: the content of a tile. It shows as many lines as its tile has room for.
  import { api, every } from './api.js';
  import { t, dec, unit, locale } from './i18n.svelte.js';
  import { live } from './live.svelte.js';
  import { screen } from './screen.svelte.js';
  import { size, tidy, codecName, videoTone } from './names.js';
  import Comet from './Comet.svelte';
  import Count from './Count.svelte';
  import ScreenChoice from './ScreenChoice.svelte';

  let { id } = $props();
  const n = (v) => (v ?? 0).toLocaleString(locale());
  let h = $state(0);
  let rowH = $state(40);
  const fit = $derived(Math.max(2, Math.floor(h / rowH)));

  const em = $derived(screen.font / 15); // the heights below are for a text of 15 px

  // each part asks only for what it shows, and only while it is shown
  let d = $state(null);
  const ASK = {
    med: ['/api/stats?app=', 60000], hist: ['/api/changes?outcome=applied&q=&limit=40&offset=0', 20000], res: ['/api/summary?period=day&tz=' + new Date().getTimezoneOffset(), 60000],
    prog: ['/api/setup', 120000], mot: ['/api/engine/logs?limit=40', 6000],
  };
  let gains = $state(null); // the library also says which files have the most to gain
  $effect(() => { if (id === 'med') api('/api/atlas').then((x) => (gains = x)).catch(() => {}); });
  $effect(() => {
    const [url, ms] = ASK[id] ?? [];
    if (!url) return;
    const load = async () => { try { d = await api(url, 'GET', undefined, 30000); } catch { /* keep what is shown */ } };
    load();
    return every(load, ms);
  });

  // the files at work: the furthest first is not what is wanted, they keep the order of the server
  const COLOR = { process: 'var(--c-dl)', prepare: 'var(--c-prep)' };
  const work = $derived((live.act?.jobs ?? []).filter((j) => j.status === 'running' || j.status === 'awaiting_approval').map((j) => {
    const check = j.line?.line === 'check' || j.line?.line === 'sound';
    const items = j.job?.downloads?.items ?? [];
    const parts = j.job?.parts ?? [];
    const post = items.some((i) => i.state === 'run' && i.phase === 'post');
    const pct = check ? parts.find((p) => p.kind === 'check')?.pct ?? j.progress : parts.length ? parts.reduce((s, p) => s + p.pct, 0) / parts.length
      : items.length ? items.reduce((s, i) => s + (i.state === 'done' ? 100 : i.pct ?? 0), 0) / items.length : j.progress;
    return { key: j.key, title: j.title, pct: post ? null : Math.round(pct ?? 0), color: check ? 'var(--c-check)' : COLOR[j.stage] ?? 'var(--c-asm)',
      stage: check ? t('Video check') : j.stage === 'prepare' ? t('Preparation') : j.stage === 'process' ? t(post ? 'Unpacking' : 'Download') : t('Assembly') };
  }));

  // what comes next fills the room that is left
  const soon = $derived([...(live.act?.ready ?? []).map((x) => ({ ...x, c: 'var(--c-ready)', s: 'Ready' })), ...(live.act?.next ?? []).map((x) => ({ ...x, c: 'var(--c-prep)', s: 'Queue' }))].slice(0, Math.max(0, Math.floor((h / em - work.length * 58 - 20) / 36))));

  const files = $derived(live.snap?.files ?? {});
  const all = $derived(live.snap?.items ?? 0);
  const share = $derived([['already at best', files.best, 'var(--c-done)'], ['improved', files.improved, 'var(--c-dl)'], ['to treat', files.todo, 'var(--c-ready)'], ['failure|failures', files.failed, 'var(--c-err)']].filter((x) => x[1]));
  const codecs = $derived(Object.entries(d?.codecs ?? {}).sort((a, b) => b[1] - a[1]));
  const signed = (v) => (v < 0 ? '−' : '+') + size(Math.abs(v));
  const days = $derived((id === 'res' ? d?.series ?? [] : []).slice(0, 7).reverse());
  const top = $derived(Math.max(1, ...days.map((x) => x.n)));
  const day = (ts) => new Date(ts * 1000).toLocaleDateString(locale(), { weekday: 'short' });
  const hour = (ts) => new Date(ts * 1000).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' });
  const PROGRAMS = [['radarr', 'Radarr'], ['sonarr', 'Sonarr'], ['prowlarr', 'Prowlarr'], ['sabnzbd', 'SABnzbd'], ['qbittorrent', 'qBittorrent'], ['bazarr', 'Bazarr'], ['jellyfin', 'Jellyfin'], ['emby', 'Emby'], ['plex', 'Plex'], ['seerr', 'Seerr'], ['tdarr', 'Tdarr']];
  const findings = $derived(live.doctor?.report?.findings ?? []);
  const SEV = { high: 'var(--c-err)', medium: 'var(--c-ready)', low: 'var(--dim)' };
</script>

<div class="gl {id}" bind:clientHeight={h}>
  {#if id === 'act'}
    {#each work as w (w.key)}
      <div class="job" style="--c:{w.color}"><b>{w.title}</b><em>{w.stage}</em><span class="cm"><Comet pct={w.pct} live color={w.color} height={7} /></span><span class="nb">{w.pct == null ? '' : w.pct + ' %'}</span></div>
    {:else}<p class="hint">{t('Nothing is being downloaded or assembled right now.')}</p>{/each}
    {#each soon as x (x.s + x.key)}<div class="nx"><i style="background:{x.c}"></i><span>{x.title}</span><small>{t(x.s)}</small></div>{/each}
  {:else if id === 'med'}
    <div class="stack" role="img" aria-label={share.map(([l, v]) => n(v) + ' ' + t(l, v)).join(', ')}>{#each share as [l, v, c]}<i style="flex:{v};background:{c}" title="{n(v)} {t(l, v)}"></i>{/each}</div>
    <div class="leg">{#each share as [l, v, c]}<span><i style="background:{c}"></i><b>{n(v)}</b> {t(l, v)}</span>{/each}</div>
    {#each codecs as [k, v]}<div class="cod"><span>{codecName(k)}</span><span class="tr"><i style="width:{(100 * v) / (codecs[0][1] || 1)}%;background:{videoTone(k)}"></i></span><span class="nb">{n(v)}</span></div>{/each}
    <div class="gain">{#each (gains?.best ?? []).slice(0, Math.max(0, Math.floor((h / em - 175) / 36))) as x (x.title)}<div class="nx"><i style="background:var(--c-ready)"></i><span>{x.title}</span><small>{t('can be improved')}</small></div>{/each}</div>
  {:else if id === 'hist'}
    {#each (d?.rows ?? []).slice(0, fit) as r (r.id)}
      {@const s = r.size_before != null && r.size_after != null ? r.size_after - r.size_before : null}
      <div class="ln" bind:clientHeight={rowH}><b>{r.title}</b><span class="nb" style="color:{s <= 0 ? 'var(--s-small)' : 'var(--s-big)'}">{s == null ? '' : signed(s)}</span><small>{tidy(r.video_after || r.video_before || '')}</small><small class="nb">{hour(r.ts)}</small></div>
    {/each}
  {:else if id === 'res'}
    {#if d}
      <div class="big"><div><b class="ok"><Count n={d.changed} /></b><small>{t('file changed|files changed', d.changed)}</small></div><div><b><Count n={d.nothing} /></b><small>{t('already at best', d.nothing)}</small></div><div><b>{signed(d.size_after - d.size_before)}</b><small>{t('net space')}</small></div></div>
      <div class="days">{#each days as x}<div title="{x.n} {t('file|files', x.n)} · {signed(x.net)}"><small>{x.n}</small><i style="height:{(100 * x.n) / top}%"></i><small>{day(x.t)}</small></div>{/each}</div>
    {/if}
  {:else if id === 'prog'}
    <div class="pr">{#each PROGRAMS.filter(([k]) => d?.programs?.[k]) as [k, name]}<span class:off={!d.programs[k].on}><i></i>{name}</span>{/each}</div>
  {:else if id === 'mot'}
    {#each (Array.isArray(d) ? d : []).slice(0, fit) as l (l.id)}<div class="log {l.level}" bind:clientHeight={rowH}><small>{hour(l.ts)}</small><span>{l.msg}</span></div>{/each}
  {:else if id === 'set'}
    <ScreenChoice />
  {:else if id === 'san'}
    {#each findings.slice(0, fit) as f (f.id)}<div class="ln"><b style="color:{SEV[f.severity]}">{f.title}</b><span class="nb">{f.count}</span></div>
    {:else}<p class="ok">✓ {t('Nothing to report.')}</p>{/each}
  {/if}
</div>

<style>
  .gl { min-width: 0; overflow: hidden; height: 100%; }
  b { font-weight: 600; } small { color: var(--dim); font-size: .82em; }
  .nb { font-variant-numeric: tabular-nums; text-align: right; white-space: nowrap; }
  .job { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: .2em .8em; align-items: center; border-top: 1px solid #161616; padding: .55em 0; }
  .job:first-child { border-top: 0; }
  .job b, .ln b { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .job em { font-style: normal; font-size: .78em; font-weight: 600; color: #000; background: var(--c); border-radius: 99px; padding: .05em .75em; white-space: nowrap; }
  .job .nb { min-width: 3.2em; font-weight: 600; }
  .nx { display: grid; grid-template-columns: 8px minmax(0, 1fr) auto; gap: .7em; align-items: center; border-top: 1px solid #161616; padding: .42em 0; font-size: .95em; } .nx i { width: 8px; height: 8px; border-radius: 99px; } .nx span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .gain { margin-top: .6em; }
  .stack { display: flex; gap: 2px; height: 12px; border-radius: 4px; overflow: hidden; margin: .2em 0 .7em; } .stack i { min-width: 3px; }
  .leg { display: flex; flex-wrap: wrap; gap: .2em 1.1em; color: var(--dim); font-size: .88em; margin-bottom: .8em; } .leg b { color: var(--text); }
  .leg i, .pr i { display: inline-block; width: 8px; height: 8px; border-radius: 99px; margin-right: .45em; }
  .cod { display: grid; grid-template-columns: 4em minmax(0, 1fr) 4em; gap: .7em; align-items: center; padding: .22em 0; font-size: .92em; }
  .tr { height: 7px; } .tr i { display: block; height: 100%; border-radius: 0 4px 4px 0; }
  .ln { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 0 .8em; border-top: 1px solid #161616; padding: .4em 0; } .ln:first-child { border-top: 0; }
  .ln small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .big { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: .8em; } .big b { display: block; font-size: 1.45em; white-space: nowrap; } .big small { display: block; line-height: 1.25; }
  .days { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 8px; height: 7.5em; margin-top: .9em; } .days div { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; text-align: center; } .days i { align-self: end; background: #639922; border-radius: 4px 4px 0 0; }
  .pr { display: flex; flex-wrap: wrap; gap: .45em; } .pr span { border: 1px solid #2b3338; border-radius: 99px; padding: .2em .85em; font-size: .92em; white-space: nowrap; } .pr i { background: var(--c-done); } .pr .off { color: var(--dim); border-style: dashed; } .pr .off i { background: #444; }
  .log { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: .8em; padding: .25em 0; font-size: .92em; align-items: baseline; } .log span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; } .log.warning span { color: var(--warn); } .log.error span { color: var(--bad); }
</style>
