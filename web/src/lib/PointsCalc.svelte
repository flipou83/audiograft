<script>
  // How the points are calculated, written out, plus a calculator that uses the wishes currently SAVED.
  import { api } from './api.js';
  import { t, colon, locale } from './i18n.svelte.js';
  import { tidy } from './names.js';

  let info = $state(null);
  let Vs = $state([
    { name: 'Version A', codec: 'av1', res: '2160p', hdr: 'dv_hdr10plus', edition: 'special', mbps: 12 },
    { name: 'Version B', codec: 'hevc', res: '2160p', hdr: 'dv_hdr10plus', edition: 'theatrical', mbps: 18 },
  ]);
  let res = $state(null);
  let err = $state('');
  let seq = 0;

  async function calc() {
    const mine = ++seq;
    try {
      const r = await api('/api/score-preview', 'POST', { versions: Vs.map(({ mbps, ...v }) => ({ ...v, kbps: Math.round((mbps || 0) * 1000) })) });
      if (mine === seq) {
        res = r;
        info = r;
        err = '';
      }
    } catch (e) {
      err = String(e);
    }
  }

  let timer;
  $effect(() => {
    // read every field so the effect reruns when one changes
    JSON.stringify(Vs);
    clearTimeout(timer);
    timer = setTimeout(calc, 300);
    return () => clearTimeout(timer);
  });

  const fmt = (x) => x.toLocaleString(locale(), { maximumFractionDigits: 2 });
  const winner = $derived(res && res.versions.length === 2 ? (res.versions[0].total === res.versions[1].total ? t('tie') : res.versions[0].total > res.versions[1].total ? res.versions[0].name : res.versions[1].name) : '');
</script>

<div class="card">
  <h3>{t('How the points are calculated')}</h3>
  <p class="hint">{t('Each criterion (codec, resolution, HDR, edition, format) has an importance, worth a number of points. A version gets these points multiplied by its place in your list: first = 100%, second of three = 67%, third of three = 33%, not in the list = 0. The version with the most points in total wins.')}</p>
  {#if info}
    <table class="pts">
      <thead><tr><th>{t('Importance')}</th><th>{t('Points')}</th><th>{t('Meaning')}</th></tr></thead>
      <tbody>
        <tr><td>{t('Nice to have')}</td><td>{info.points.nice}</td><td>{t('a small plus')}</td></tr>
        <tr><td>{t('Important')}</td><td>{info.points.important}</td><td>{t('default value of every criterion')}</td></tr>
        <tr><td>{t('Required')}</td><td>{info.points.required}</td><td>{t('like important, but a version outside your list is refused')}</td></tr>
        <tr><td>{t('Critical')}</td><td>{info.points.critical}</td><td>{t('outweighs everything else without forbidding the others')}</td></tr>
      </tbody>
    </table>
    <p class="hint">{t("Video bit rate: a bonus of at most {n} points (or the points of the chosen importance), depending on “Preferred video bit rate” (the highest, the lowest or the middle of your bit rate window). Audio: each wish is worth 20 points by default, plus up to 3 points depending on the bit rate of the track.").replace('{n}', info.bitrate_max)}</p>
    <p class="hint">{t("For the codec to beat the edition: set the importance of the codec to “Critical” and that of the edition to “Nice to have”. A difference of place in the codec list is then worth more than any edition.")}</p>
  {/if}

  <h3>{t('Calculator')}</h3>
  <p class="hint">{t('Uses your saved settings: save first, then try versions. Possible values: codec (av1, hevc, h264), resolution (2160p, 1080p), HDR (sdr, hdr10, hdr10plus, dv, dv_hdr10plus), edition (theatrical, special...).')}</p>
  <div class="cols">
    {#each Vs as V, i}
      <div class="col">
        <b>{t(V.name)}</b>
        <label>{t('Codec')} <input bind:value={Vs[i].codec} /></label>
        <label>{t('Resolution')} <input bind:value={Vs[i].res} /></label>
        <label>HDR <input bind:value={Vs[i].hdr} /></label>
        <label>{t('Edition')} <input bind:value={Vs[i].edition} /></label>
        <label>{t('Bit rate (Mbps)')} <input type="number" step="0.1" bind:value={Vs[i].mbps} /></label>
        {#if res?.versions?.[i]}
          <table class="pts">
            <tbody>
              {#each res.versions[i].rows as r}
                <tr><td>{r.label}</td><td>{t(tidy(String(r.value)))}</td><td class="n">{fmt(r.pts)} / {fmt(r.max)}</td></tr>
                {#if r.note}<tr class="note"><td colspan="3">{r.note}</td></tr>{/if}
              {/each}
              <tr class="tot"><td colspan="2">{t('Total')}</td><td class="n">{fmt(res.versions[i].total)}</td></tr>
            </tbody>
          </table>
          {#if !res.versions[i].ok}<p class="hint bad">{t('Refused')}{colon}{res.versions[i].why.join(' ; ')}</p>{/if}
        {/if}
      </div>
    {/each}
  </div>
  {#if winner}<p><b>{t('Winner')}{colon}{t(winner)}</b></p>{/if}
  {#if err}<p class="hint bad">{err}</p>{/if}
</div>

<style>
  .cols { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 300px), 1fr)); gap: 1em; }
  .col { display: flex; flex-direction: column; gap: .4em; }
  label { display: flex; justify-content: space-between; gap: .6em; align-items: center; }
  label { flex-wrap: wrap; } input { flex: 0 1 10em; min-width: 0; }
  .pts { width: 100%; border-collapse: collapse; margin: .5em 0; }
  .pts th, .pts td { text-align: left; padding: .2em .4em; border-bottom: 1px solid var(--line, #2a2a2a); }
  .n { text-align: right; font-variant-numeric: tabular-nums; }
  .note td { color: var(--dim); font-size: .8em; }
  .tot td { font-weight: 700; }
  .bad { color: var(--c-err, #f87171); }
</style>
