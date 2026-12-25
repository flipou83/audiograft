<script>
  // What this server can do, measured for real, and what Audiograft decides from it.
  import Comet from './Comet.svelte';
  import { api, every } from './api.js';
  import { t, colon, dec, unit } from './i18n.svelte.js';
  import { mbps } from './names.js';
  let { onmeasured = () => {} } = $props();

  const PLACES = { downloads: 'Downloads', work: 'Work folder', library: 'Library' };
  const KINDS = [['h264', 'H.264'], ['hevc', 'HEVC'], ['av1', 'AV1']];
  let s = $state(null);
  let err = $state('');
  const b = $derived(s?.bench);
  const running = $derived(!!b?.running);
  async function load() {
    try {
      s = await api('/api/bench'); err = '';
      if (s.bench && !s.bench.running) onmeasured(s.bench);
    } catch (e) { err = e.message; }
  }
  async function start(body = {}) {
    try { await api('/api/bench', 'POST', body); s = await api('/api/bench'); } catch (e) { err = e.message; }
  }
  $effect(() => { load(); return every(() => { if (running || !s) load(); }, 1500); });

  const speed = (v) => (v ? Math.round(v) + '\u00a0' + unit('MB') + '/s' : '–');
  const reads = (c) => KINDS.filter(([k]) => c.reads?.[k + '_8'] || c.reads?.[k + '_10']).map(([k, n]) => n + (c.reads[k + '_10'] ? '' : ' (8 bits)')).join(', ');
  const lacks = (c) => [...new Set(c.lacks.map((k) => k.split('_')[0]))].map((k) => KINDS.find((x) => x[0] === k)?.[1] ?? k).join(', ');
  const ssd = $derived((b?.drives ?? []).some((d) => !d.network && !d.error && d.what !== 'library'));
  // the narrow place of this machine, among what was measured
  const narrow = $derived.by(() => {
    if (!b?.at) return '';
    const l = (b.drives ?? []).filter((d) => !d.error).flatMap((d) => [[(d.steady || d.write_all) * 8, d.network ? 'The network to the library' : 'The drive'], [d.read_all * 8, d.network ? 'The network to the library' : 'The drive']]);
    if (b.internet) l.push([b.internet, 'The Internet']);
    if (b.cpu && !(b.chips ?? []).some((c) => c.ok)) l.push([b.cpu * 60, 'The processor']); // (it reads the pictures too)
    return l.filter((x) => x[0] > 0).sort((x, y) => x[0] - y[0])[0]?.[1] ?? '';
  });
</script>

{#if running}
  <div class="run"><span>{t('Measuring')}{colon}{t(b.running)}</span><b>{b.pct} %</b><div class="cm"><Comet pct={b.pct} live color="var(--gold)" height={7} /></div></div>
{/if}
{#if b?.at}
  <div class="l">
    <div><span>{t('Processor')}<small>{b.model ? b.model + ' · ' : ''}{b.threads > b.cores ? t('{a} cores of {b} given to Audiograft').replace('{a}', b.cores).replace('{b}', b.threads) : b.cores + ' ' + t('core|cores', b.cores)}</small>
      <small>{t('a 1080p film read by it alone')}{b.cpu_one ? ' · ' + t('one core') + colon + dec(b.cpu_one, 1) + '×' : ''}</small>
      {#if b.load >= 20}<small>{t('{a}% was taken by other programs during the measure: {b}× then, {c}× estimated at rest').replace('{a}', b.load).replace('{b}', dec(b.cpu_now, 1)).replace('{c}', dec(b.cpu, 1))}</small>{/if}</span><em>{b.cpu ? dec(b.cpu, 1) + '×' : '–'}</em></div>
    <div><span>{t('Memory')}{#if s.pace?.cost?.n > 20}<small>{t('one film being assembled takes about')} {dec(s.pace.cost.mem_gb, 1)} {unit('GB')}</small>{/if}</span><em>{dec(b.mem_gb, 0)} {unit('GB')}</em></div>
    <div><span>{t('Internet')}</span><em>{b.internet ? mbps(b.internet) : t('not reached')}</em></div>
    {#each b.drives ?? [] as d}
      <div><span>{t(PLACES[d.what] ?? d.what)}{d.network ? ' · ' + t('network share') : ''}<small>{d.path}</small>{#if d.error}<small class="bad">{d.error}</small>{:else}
        <small>{t('One file')}{colon}↓ {speed(d.read)} · ↑ {speed(d.write)}</small>
        <small>{t('Reading and writing together')}{colon}{speed(d.both)}</small>
        {#if d.alone}<small>{t('Slower with several files at once: Audiograft does them one after the other.')}</small>{:else if Math.max(d.files, d.write_files) > 1}<small>{t('faster with {n} files at once').replace('{n}', Math.max(d.files, d.write_files))}</small>{/if}
        {#if d.long_gb}<small>{(d.cache_gb ? t('After {a} GB written, it falls to {b}') : t('Still {b} after {a} GB written')).replace('{a}', d.cache_gb || d.long_gb).replace('{b}', speed(d.steady))}</small>{/if}{/if}</span>
        {#if !d.error}<em>↓ {speed(d.read_all)}<br />↑ {speed(d.write_all)}</em>{/if}</div>
    {/each}
    {#each b.chips ?? [] as c}
      <div><span>{c.model ? c.name + ' ' + c.model : t('Graphics chip') + ' ' + c.name}<small>{c.ok ? t('reads') + ' ' + (reads(c) || '–') : c.why}</small>{#if c.lacks?.length}<small class="warn">{t('This model should also read {x}, but the test failed: its driver is missing or too old.').replace('{x}', lacks(c))}</small>{/if}</span><em class={c.ok ? 'g' : 'r'}>{c.ok ? t('works') : t('does not work')}</em></div>
    {/each}
  </div>
  {#if narrow}<div class="bot">{t('Slowest part of this server')}{colon}<b>{t(narrow)}</b>. {#if s.pace?.auto}{t('Audiograft assembles {n} film at a time for now, and adapts by itself.|Audiograft assembles {n} films at a time for now, and adapts by itself.', s.pace.films).replace('{n}', s.pace.films)}{/if}</div>{/if}
  {#if b.busy}<p class="hint">{t('Files were being worked on during the measure: the real figures are higher.')}</p>{/if}
{/if}
{#if s && !running}<button class="again" onclick={() => start()}>{b?.at ? t('Measure again') : t('Measure my server')}</button>
{/if}
{#if s && !running}<details open={!b?.at}><summary>{t('What is tested, and why')}</summary><ul>
  <li>{t('Processor: a small film is read as fast as possible, once it is calm. It says how many films can be prepared and assembled together.')}</li>
  <li>{t('Graphics chips: their model, and a tiny film of each kind. Each film then goes to a chip that reads it.')}</li>
  <li>{t('Drives and network shares: up to 20 GB are written on each, then removed, with one, two and four files at once. It says whether to do several films together or one after the other.')}</li>
  <li>{t('Internet: a public speed test (Cloudflare) for a few seconds, a few GB on a fast line. It gives the scale of the speeds shown.')}</li>
  </ul><p class="hint">{t('One to three minutes, and the server works hard meanwhile. Nothing is sent about you or your films. You can skip it: Audiograft then learns little by little while it works.')}</p></details>{/if}
{#if running && b.running === 'The drive, for a long time'}<button class="again" onclick={() => start({ stop: true })}>{t('Stop')}</button>
{:else if ssd && !running}<details><summary>{t('Long test of the SSD')}</summary><p class="hint">{t('An SSD writes the first gigabytes very fast, then slows down once its cache is full. This test writes until the drop is seen, 150 GB at most, then removes everything. It takes a few minutes, slows the work down meanwhile and wears the SSD very little.')}</p><button onclick={() => start({ long: true })}>{t('Start the long test')}</button></details>{/if}
{#if err}<p class="hint bad">{err}</p>{/if}

<style>
  .l { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 330px), 1fr)); gap: .5em; }
  .l > div { display: flex; justify-content: space-between; align-items: center; gap: .7em; border: 1px solid #2b3338; border-radius: 10px; padding: .6em .8em; min-width: 0; }
  .l span { min-width: 0; }
  small { display: block; color: var(--dim); font-size: .82em; overflow-wrap: anywhere; } small.bad { color: var(--bad); }
  em { font-style: normal; font-size: .85em; border-radius: 12px; padding: .15em .7em; background: #7dd3fc; color: #000; white-space: nowrap; text-align: right; font-variant-numeric: tabular-nums; }
  .g { background: #86efac; } .r { background: #fca5a5; }
  .bot { border: 1px solid #2f5a54; color: var(--gold2); border-radius: 10px; padding: .55em .8em; margin-top: .7em; font-size: .92em; }
  .run { display: grid; grid-template-columns: 1fr auto; gap: .35em; margin-bottom: .8em; }
  .cm { grid-column: 1 / -1; margin: .2em 0; }
  ul { margin: .4em 0; padding-left: 1.2em; color: var(--dim); font-size: .9em; line-height: 1.45; } li { margin: .3em 0; }
  .again { margin-top: .7em; } details { margin-top: .7em; } summary { cursor: pointer; color: var(--dim); } small.warn { color: var(--warn); }
</style>
