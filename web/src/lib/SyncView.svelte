<script>
  import { t, colon } from './i18n.svelte.js';
  import { api } from './api.js';

  let { item } = $props();
  let syncs = $state([]);
  let err = $state('');
  let which = $state(0);
  let step = $state(15); // minutes between the marks of the ruler
  let sel = $state(0);

  async function load() {
    try {
      syncs = await api(`/api/items/${encodeURIComponent(item.key)}/syncs`);
      err = '';
    } catch (e) {
      err = e.message;
    }
  }
  $effect(() => {
    item.key;
    load();
  });

  const median = (a) => {
    const s = [...a].sort((x, y) => x - y);
    return s.length ? s[Math.floor(s.length / 2)] : 0;
  };
  const fmt = (sec) => {
    const m = Math.round(sec / 60);
    return Math.floor(m / 60) + ':' + String(m % 60).padStart(2, '0');
  };
  const fmtS = (sec) => {
    const s = Math.round(sec);
    return Math.floor(s / 3600) + ':' + String(Math.floor((s % 3600) / 60)).padStart(2, '0') + ':' + String(s % 60).padStart(2, '0');
  };

  let cur = $derived(syncs[Math.min(which, syncs.length - 1)]);
  let d = $derived(cur?.data);
  let win = 40;
  let dur = $derived(d?.dur || Math.max(1, ...[...(d?.points ?? []), ...(d?.tried ?? [])].map((p) => p.t + win)) / 0.96);

  // every place where the two sounds were compared, with whether the two shapes agree there
  let marks = $derived.by(() => {
    if (!d) return [];
    const [n, dn] = (d.ratio || '1/1').split('/').map(Number);
    const k = n && dn ? n / dn : 1;
    const pts = d.points ?? [];
    const a = median(pts.map((p) => p.t + p.offset - k * p.t));
    const all = [
      ...pts.map((p) => ({ ...p, resid: Math.abs(p.t + p.offset - k * p.t - a) * 1000, found: true })),
      ...(d.tried ?? []).map((p) => ({ ...p, conf: 0, offset: 0, resid: 9999, found: false })),
    ].sort((x, y) => x.t - y.t);
    return all.map((p) => ({ ...p, good: p.found && p.resid <= 60 }));
  });
  $effect(() => {
    if (sel >= marks.length) sel = 0;
  });
  let m = $derived(marks[sel]);
  let nBad = $derived(marks.filter((p) => !p.good).length);
  let spread = $derived(d?.points?.length ? Math.round(Math.max(...marks.filter((p) => p.found).map((p) => p.resid))) : 0);

  const W = 1000;
  const X = (sec) => 10 + (sec / dur) * (W - 20);
  const shape = (e, x0, w, y0, h, up) => {
    if (!e?.length) return '';
    let p = `M${x0} ${y0}`;
    e.forEach((v, i) => (p += ` L${(x0 + (i / (e.length - 1)) * w).toFixed(1)} ${(y0 + (up ? -1 : 1) * (v / 100) * h).toFixed(1)}`));
    return p + ` L${x0 + w} ${y0}Z`;
  };
  let ticks = $derived.by(() => {
    const out = [];
    for (let s = 0; s <= dur; s += step * 60) out.push(s);
    return out;
  });
</script>

<div class="sy">
  {#if err}
    <p class="hint">{err}</p>
  {:else if !syncs.length}
    <p class="hint">{t('No sound comparison has been made for this file yet.')}</p>
  {:else}
    <div class="vers">
      {#each syncs as s, i}
        <button class="vb" class:on={i === which} onclick={() => ((which = i), (sel = 0))}>
          <span class="dot" class:ok={s.ok}></span>{s.title.slice(0, 60)}
        </button>
      {/each}
    </div>

    {#if d}
      <div class="bar">
        <span class="verdict" class:ok={cur.ok}>
          {#if cur.ok}
            {t('Accepted')}{colon}{t('the delay varies by')} {spread} ms {t('over the whole film')} · {d.delay_ms} ms
          {:else}
            {t('Refused')}{colon}{cur.reason}
          {/if}
        </span>
        <span class="seg">
          <button class:on={step === 15} onclick={() => (step = 15)}>{t('every 15 min')}</button>
          <button class:on={step === 30} onclick={() => (step = 30)}>{t('every 30 min')}</button>
        </span>
      </div>

      <div class="grid">
        <div>
          <svg viewBox="0 0 {W} 190" role="img" aria-label={t('Sound of the file and of the version, with a mark at each comparison')}>
            <text x="10" y="12" class="lab">{t('Your file')}</text>
            <text x="10" y="100" class="lab">{t('Version to add')}</text>
            {#each marks as p, i}
              {@const x = X(p.t + win / 2)}
              {@const c = p.good ? '#0aac23' : '#ec4647'}
              <line x1={x} y1="16" x2={x} y2="150" stroke={c} stroke-width={i === sel ? 2.5 : 1} stroke-dasharray={i === sel ? '0' : '3 3'} />
              <path d={shape(p.base, x - 7, 14, 50, 28, true) + shape(p.base, x - 7, 14, 50, 28, false)} fill="#4ea1ff" fill-opacity=".65" />
              <path d={shape(p.donor, x - 7, 14, 125, 28, true) + shape(p.donor, x - 7, 14, 125, 28, false)} fill="#f47230" fill-opacity=".65" />
              <circle cx={x} cy="88" r={i === sel ? 7 : 5} fill={c} stroke="#000" stroke-width="2" />
              <rect x={x - 9} y="16" width="18" height="134" fill="transparent" role="button" tabindex="0" aria-label={fmtS(p.t)}
                onclick={() => (sel = i)} onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && (sel = i)} />
            {/each}
            <line x1="10" y1="160" x2={W - 10} y2="160" stroke="#5a5545" stroke-width="1" />
            {#each ticks as s}
              <line x1={X(s)} y1="160" x2={X(s)} y2={s % 3600 === 0 ? 172 : 167} stroke="#8a8470" stroke-width="1" />
              <text x={X(s)} y="186" text-anchor="middle" class="lab">{fmt(s)}</text>
            {/each}
          </svg>
          <div class="lg">
            <span><i style="background:#4ea1ff"></i>{t('Your file')}</span>
            <span><i style="background:#f47230"></i>{t('Version to add')}</span>
            <span><i style="background:#0aac23"></i>{t('Matches')}</span>
            <span><i style="background:#ec4647"></i>{t("Doesn't match")}</span>
          </div>

          {#if m}
            <div class="zh">
              <b class:okc={m.good} class:badc={!m.good}>{m.good ? t('Matches') : t("Doesn't match")} · {fmtS(m.t)}</b>
              <span>
                {#if m.found}{t('delay')} {Math.round(m.offset * 1000)} ms · {t('likeness')} {Math.round(m.conf * 100)} %{:else}{t('nothing reliable found here')}{/if}
              </span>
            </div>
            <svg viewBox="0 0 {W} 150" role="img" aria-label={t('Zoom on the chosen mark, the two sounds drawn over each other')}>
              <line x1="0" y1="75" x2={W} y2="75" stroke="#5a5545" stroke-width="1" />
              <path d={shape(m.base, 0, W, 75, 68, true) + shape(m.base, 0, W, 75, 68, false)} fill="#4ea1ff" fill-opacity=".55" />
              <path d={shape(m.donor, 0, W, 75, 68, true) + shape(m.donor, 0, W, 75, 68, false)} fill="#f47230" fill-opacity=".5" />
              <text x="4" y="146" class="lab">{fmtS(m.t)}</text>
              <text x={W - 4} y="146" text-anchor="end" class="lab">{fmtS(m.t + win)}</text>
            </svg>
          {/if}
        </div>

        <div class="list">
          {#each marks as p, i}
            <button class="cp" class:on={i === sel} onclick={() => (sel = i)}>
              <span class="dot" style="background:{p.good ? '#0aac23' : '#ec4647'}"></span>
              <span class="tm">{fmtS(p.t)}</span>
              <span class="df">{p.found ? Math.round(p.offset * 1000) + ' ms' : '—'}</span>
              <b>{Math.round(p.conf * 100)} %</b>
            </button>
          {/each}
          <p class="hint">{marks.length - nBad} / {marks.length} {t('mark matches|marks match', marks.length - nBad)}</p>
        </div>
      </div>
    {/if}
  {/if}
</div>

<style>
  .sy { padding: .3em 0; }
  .vers { display: flex; flex-wrap: wrap; gap: .4em; margin-bottom: .6em; }
  .vb { font-size: .78em; padding: .2em .7em; border-radius: 99px; border: 1px solid var(--line); background: #1e1b13; color: var(--dim); cursor: pointer; display: inline-flex; align-items: center; gap: .4em; }
  .vb.on { border-color: var(--gold); color: var(--gold2); }
  .dot { width: .6em; height: .6em; border-radius: 50%; background: #ec4647; display: inline-block; flex: none; }
  .dot.ok { background: #0aac23; }
  .bar { display: flex; justify-content: space-between; align-items: center; gap: .8em; flex-wrap: wrap; margin-bottom: .6em; }
  .verdict { font-size: .85em; color: #ec7a7a; }
  .verdict.ok { color: #7bd88a; }
  .seg button { font-size: .75em; padding: .15em .7em; border: 1px solid var(--line); background: #1e1b13; color: var(--dim); cursor: pointer; }
  .seg button.on { color: var(--gold2); border-color: var(--gold); }
  .grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 1em; }
  @media (min-width: 1000px) { .grid { grid-template-columns: minmax(0, 1fr) 20em; } }
  svg { width: 100%; display: block; }
  .lab { font-size: 11px; fill: #8a8470; }
  .lg { display: flex; flex-wrap: wrap; gap: 1em; font-size: .75em; color: var(--dim); margin: .3em 0 .8em; }
  .lg i { display: inline-block; width: .7em; height: .7em; border-radius: 2px; margin-right: .3em; }
  .zh { display: flex; justify-content: space-between; flex-wrap: wrap; gap: .5em; font-size: .85em; margin-bottom: .3em; }
  .okc { color: #7bd88a; font-weight: 500; }
  .badc { color: #ec7a7a; font-weight: 500; }
  .list { display: flex; flex-direction: column; gap: .25em; max-height: 28em; overflow-y: auto; }
  .cp { display: flex; align-items: center; gap: .6em; font-size: .82em; padding: .35em .6em; border: 1px solid var(--line); border-radius: 8px; background: #12100b; color: inherit; cursor: pointer; text-align: left; }
  .cp.on { border-color: var(--gold); }
  .tm { min-width: 4.6em; }
  .df { flex: 1; color: var(--dim); }
  .hint { font-size: .78em; color: var(--dim); }
</style>
