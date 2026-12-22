<script>
  import { t, dec, unit } from './i18n.svelte.js';

  // What the downloads of one file are for: one line per wanted item (a video, a sound), each with its own bar.
  let { dl } = $props();

  const NAMES = { truehd: 'TrueHD', truehd_atmos: 'TrueHD Atmos', ddp: 'DD+', ddp_atmos: 'DD+ Atmos', ac3: 'DD', dtshd_ma: 'DTS-HD MA', dts_x: 'DTS:X', dts: 'DTS', flac: 'FLAC', aac: 'AAC', opus: 'Opus', pcm: 'PCM', mp3: 'MP3' };
  const LAYOUT = { 1: '1.0', 2: '2.0', 3: '2.1', 6: '5.1', 7: '6.1', 8: '7.1' };
  const LANG = { eng: 'Anglais', fra: 'Français', fre: 'Français', spa: 'Espagnol', deu: 'Allemand', ger: 'Allemand', ita: 'Italien', por: 'Portugais', jpn: 'Japonais', kor: 'Coréen', zho: 'Chinois', chi: 'Chinois', rus: 'Russe', nld: 'Néerlandais', dut: 'Néerlandais', swe: 'Suédois', dan: 'Danois', nor: 'Norvégien', fin: 'Finnois', pol: 'Polonais', hin: 'Hindi', ara: 'Arabe', tur: 'Turc', und: '' };
  const HDR = { dv_hdr10plus: 'Dolby Vision + HDR10+', dv: 'Dolby Vision', hdr10plus: 'HDR10+', hdr10: 'HDR10', hdr: 'HDR', sdr: '' };
  const CODEC = { av1: 'AV1', hevc: 'HEVC', h264: 'H.264' };

  function goal(g) {
    if (g.video) {
      const v = g.video;
      return t('Video') + ' ' + [CODEC[v.codec] ?? (v.codec ?? '').toUpperCase(), v.res, HDR[v.hdr] ?? ''].filter(Boolean).join(' ');
    }
    if (g.audio) {
      const a = g.audio;
      const lang = a.lang in LANG ? t(LANG[a.lang]) : a.lang;
      return [NAMES[a.cls] ?? a.cls, LAYOUT[a.ch] ?? '', lang].filter(Boolean).join(' · ');
    }
    return t('Content');
  }
  const mins = (s) => (s == null ? '' : s < 90 ? Math.round(s) + ' s' : Math.round(s / 60) + ' min');

  // one row per wanted thing; the rows of one release share its download
  let rows = $derived(
    (dl?.items ?? []).flatMap((it) => {
      const gs = it.gives?.length ? it.gives : [{}];
      return gs.map((g, i) => ({ it, label: goal(g), first: i === 0, n: gs.length }));
    }),
  );
  // the stages a download goes through, each with its own colour
  const STAGES = [['queue', 'Queue'], ['download', 'Download'], ['repair', 'Repair'], ['unpack', 'Unpacking']];
  function stageOf(it) {
    if (it.state === 'done') return 4;
    if (it.state === 'wait') return 0;
    if (it.phase === 'queued') return 0;
    if (it.phase === 'post') return it.sub === 'repair' || it.sub === 'verify' ? 2 : 3;
    return 1;
  }
  // "Download of TrueHD Atmos · 7.1 · English": what is happening, and to what
  function status(it, label) {
    if (it.state === 'done') return t('Received') + ' — ' + label;
    if (it.state === 'fail') return t('Failed') + ' — ' + label + (it.err ? ' : ' + it.err : '');
    if (it.state === 'wait') return t('Waiting its turn') + ' — ' + label;
    if (it.phase === 'queued') return t("Waiting in the downloader's queue") + ' — ' + label;
    if (it.phase === 'post') {
      const verb = { verify: 'Verification of', repair: 'Repair of', unpack: 'Unpacking of', move: 'Moving of', script: 'Script on' }[it.sub] ?? 'Unpacking of';
      return t(verb) + ' ' + label + (it.pct > 0 && it.pct < 100 ? ' · ' + Math.round(it.pct) + ' %' : '');
    }
    const bits = [t('Download of') + ' ' + label + ' · ' + Math.round(it.pct ?? 0) + ' %'];
    if (it.speed) bits.push(dec(it.speed) + ' ' + unit('MB/s'));
    if (it.eta != null) bits.push(t('about') + ' ' + mins(it.eta) + ' ' + t('left'));
    return bits.join(' · ');
  }
</script>

<div class="fx">
  {#each rows as r}
    {@const it = r.it}
    {@const st = stageOf(it)}
    <div class="g" class:fail={it.state === 'fail'} class:done={it.state === 'done'}>
      <span class="mark">{it.state === 'done' ? '✓' : it.state === 'fail' ? '✗' : it.state === 'run' ? '⟳' : '…'}</span>
      <span class="lab">{r.label}</span>
      <span class="steps">
        {#each STAGES as [k, name], n}
          <em class="s {k}" class:now={n === st && it.state === 'run'} class:past={n < st} class:fut={n > st}>{t(name)}</em>
        {/each}
      </span>
      <span class="bar {STAGES[Math.min(st, 3)][0]}" class:live={it.state === 'run' && it.phase === 'download'} class:pulse={it.state === 'run' && it.phase !== 'download' && !(it.pct > 0 && it.pct < 100)}>
        <i style="width:{it.state === 'done' || it.state === 'fail' ? 100 : Math.max(0, Math.min(100, it.pct ?? 0))}%"></i>
      </span>
      <span class="st">{status(it, r.label)}</span>
    </div>
  {/each}
</div>

<style>
  .fx { display: grid; grid-template-columns: minmax(0, 1fr); gap: .7em; min-width: 0; }
  .g { display: grid; grid-template-columns: 1.4em minmax(9em, 1.2fr) auto minmax(8em, 1fr); gap: .3em .7em; align-items: center; }
  .st { grid-column: 2 / -1; color: var(--dim); font-size: .85em; }
  .mark { color: var(--c-dl); text-align: center; }
  .done .mark { color: var(--ok, #4c4); }
  .fail .mark, .fail .lab, .fail .st { color: var(--c-err); }
  .lab { font-weight: 500; }
  .steps { display: inline-flex; gap: 4px; }
  .s { font-style: normal; font-size: .7em; padding: .1em .6em; border-radius: 99px; border: 1px solid #262626; color: #555; }
  .s.past { color: var(--dim); border-color: #333; }
  .s.now.queue { color: #bbb; border-color: #888; }
  .s.now.download { color: #fff; background: var(--c-dl); border-color: var(--c-dl); }
  .s.now.repair { color: #000; background: #e0a030; border-color: #e0a030; }
  .s.now.unpack { color: #fff; background: #9b6be0; border-color: #9b6be0; }
  .bar { display: block; height: .6em; border-radius: 99px; background: #151515; overflow: hidden; }
  .bar i { display: block; height: 100%; border-radius: 99px; background: var(--c-dl); transition: width .8s ease; }
  .bar.queue i { background: #666; }
  .bar.repair i { background: #e0a030; }
  .bar.unpack i { background: #9b6be0; }
  .done .bar i { background: var(--ok, #4c4); }
  .fail .bar i { background: var(--c-err); }
  .bar.live i { background-image: linear-gradient(110deg, transparent 30%, #ffffff55 50%, transparent 70%); background-size: 200% 100%; animation: sweep 1.4s linear infinite; }
  .bar.pulse i { animation: pulse 1.2s ease-in-out infinite; }
  @keyframes sweep { from { background-position: 200% 0; } to { background-position: -200% 0; } }
  @keyframes pulse { 50% { opacity: .45; } }
  @media (max-width: 700px) {
    .g { grid-template-columns: 1.4em minmax(0, 1fr); }
    .steps, .bar, .st { grid-column: 2; min-width: 0; }
    .steps { display: flex; flex-wrap: wrap; }
    .lab, .st { overflow-wrap: anywhere; }
    /* always two lines tall: speed and time left change length every few seconds */
    .st { line-height: 1.4; min-height: 2.8em; font-variant-numeric: tabular-nums; }
    .g:not(.fail) .st { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; line-clamp: 2; overflow: hidden; }
  }
</style>
