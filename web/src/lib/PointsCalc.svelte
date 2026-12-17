<script>
  // How the points are calculated, written out, plus a calculator that uses the wishes currently SAVED.
  import { api } from './api.js';

  let info = $state(null);
  let Vs = $state([
    { name: 'Version A', codec: 'av1', res: '2160p', hdr: 'dv_hdr10plus', edition: 'special', kbps: 12000 },
    { name: 'Version B', codec: 'hevc', res: '2160p', hdr: 'dv_hdr10plus', edition: 'theatrical', kbps: 18000 },
  ]);
  let res = $state(null);
  let err = $state('');
  let seq = 0;

  async function calc() {
    const mine = ++seq;
    try {
      const r = await api('/api/score-preview', 'POST', { versions: Vs.map((v) => ({ ...v })) });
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

  const fmt = (x) => (Math.round(x * 100) / 100).toString();
  const winner = $derived(res && res.versions.length === 2 ? (res.versions[0].total === res.versions[1].total ? 'égalité' : res.versions[0].total > res.versions[1].total ? res.versions[0].name : res.versions[1].name) : '');
</script>

<div class="card">
  <h3>Comment les points sont calculés</h3>
  <p class="hint">Chaque critère (codec, résolution, HDR, édition, format) a une <b>importance</b>, qui vaut un nombre de points. Une version reçoit ces points <b>multipliés par sa place dans ta liste</b> : 1re place = 100 %, 2e place sur 3 = 67 %, 3e sur 3 = 33 %, absente de la liste = 0. La version qui a le plus de points au total gagne.</p>
  {#if info}
    <table class="pts">
      <thead><tr><th>Importance</th><th>Points</th><th>Utilité</th></tr></thead>
      <tbody>
        <tr><td>nice</td><td>{info.points.nice}</td><td>un petit plus</td></tr>
        <tr><td>important</td><td>{info.points.important}</td><td>valeur par défaut de tous les critères</td></tr>
        <tr><td>required</td><td>{info.points.required}</td><td>comme important, mais une version hors de ta liste est refusée</td></tr>
        <tr><td>critical</td><td>{info.points.critical}</td><td>domine tout le reste sans interdire les autres</td></tr>
      </tbody>
    </table>
    <p class="hint">Débit vidéo : bonus de {info.bitrate_max} points au plus (ou les points de l'importance choisie), selon « Débit préféré » (le plus haut, le plus bas ou le milieu de ta fenêtre de débit). Audio : chaque souhait vaut 20 points par défaut + jusqu'à 3 points selon le débit de la piste.</p>
    <p class="hint">Pour que le codec l'emporte sur l'édition : mets l'importance du codec à <b>critical</b> (50) et celle de l'édition à <b>nice</b> (5). Un écart de place dans la liste de codecs vaut alors plus que n'importe quelle édition.</p>
  {/if}

  <h3>Calculateur</h3>
  <p class="hint">Utilise tes réglages enregistrés : enregistre d'abord, puis essaie des versions. Valeurs possibles : codec (av1, hevc, h264), résolution (2160p, 1080p), HDR (sdr, hdr10, hdr10plus, dv, dv_hdr10plus), édition (theatrical, special...).</p>
  <div class="cols">
    {#each Vs as V, i}
      <div class="col">
        <b>{V.name}</b>
        <label>Codec <input bind:value={Vs[i].codec} /></label>
        <label>Résolution <input bind:value={Vs[i].res} /></label>
        <label>HDR <input bind:value={Vs[i].hdr} /></label>
        <label>Édition <input bind:value={Vs[i].edition} /></label>
        <label>Débit (kb/s) <input type="number" bind:value={Vs[i].kbps} /></label>
        {#if res?.versions?.[i]}
          <table class="pts">
            <tbody>
              {#each res.versions[i].rows as r}
                <tr><td>{r.label}</td><td>{r.value}</td><td class="n">{fmt(r.pts)} / {fmt(r.max)}</td></tr>
                {#if r.note}<tr class="note"><td colspan="3">{r.note}</td></tr>{/if}
              {/each}
              <tr class="tot"><td colspan="2">Total</td><td class="n">{fmt(res.versions[i].total)}</td></tr>
            </tbody>
          </table>
          {#if !res.versions[i].ok}<p class="hint bad">Refusée : {res.versions[i].why.join(' ; ')}</p>{/if}
        {/if}
      </div>
    {/each}
  </div>
  {#if winner}<p><b>Gagnante : {winner}</b></p>{/if}
  {#if err}<p class="hint bad">{err}</p>{/if}
</div>

<style>
  .cols { display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 1em; }
  .col { display: flex; flex-direction: column; gap: .4em; }
  label { display: flex; justify-content: space-between; gap: .6em; align-items: center; }
  input { width: 10em; }
  .pts { width: 100%; border-collapse: collapse; margin: .5em 0; }
  .pts th, .pts td { text-align: left; padding: .2em .4em; border-bottom: 1px solid var(--line, #2a2a2a); }
  .n { text-align: right; font-variant-numeric: tabular-nums; }
  .note td { color: var(--dim); font-size: .8em; }
  .tot td { font-weight: 700; }
  .bad { color: var(--c-err, #f87171); }
</style>
