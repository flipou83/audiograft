<script>
  // What Audiograft did to each file: what was added, removed, changed, and why.
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';

  const PAGE = 40;
  const OUTCOMES = [['applied', 'Changed'], ['nothing', 'Nothing to change'], ['failed', 'Failed']];
  let outcome = $state('applied');
  let query = $state('');
  let rows = $state([]);
  let total = $state(0);
  let counts = $state({});
  let open = $state({});
  let loading = $state(false);
  let ticket = 0;

  async function load(append) {
    const mine = ++ticket;
    loading = true;
    const qs = new URLSearchParams({ outcome, q: query, limit: String(PAGE), offset: String(append ? rows.length : 0) });
    try {
      const r = await api('/api/changes?' + qs, 'GET', undefined, 30000);
      if (mine !== ticket) return;
      rows = append ? rows.concat(r.rows ?? []) : (r.rows ?? []);
      total = r.total ?? 0;
      counts = r.counts ?? {};
    } catch {
      /* keep what is shown */
    } finally {
      if (mine === ticket) loading = false;
    }
  }
  $effect(() => {
    void [outcome, query];
    const id = setTimeout(() => load(false), 250);
    return () => clearTimeout(id);
  });

  let msg = $state('');
  let showScore = $state(false);
  async function again(keys, action) {
    // one file: same call as the "Search now" button; all of them: the group action
    try {
      if (keys) {
        for (const k of keys) await api(`/api/items/${encodeURIComponent(k)}/search`, 'POST', {});
        msg = t('Search started');
      } else {
        const r = await api('/api/bulk', 'POST', { action });
        msg = `${r.queued ?? 0} ${t('files put back in line')}`;
      }
    } catch (e) {
      msg = String(e?.message ?? e);
    }
  }
  // "no improvement (best possible 23.66 vs current 23.66)" in plain French
  function plain(line) {
    const m = /^no improvement \(best possible ([\d.\-]+) vs current ([\d.\-]+)\)/.exec(line);
    if (!m) return line;
    return `${t('Best combination found')} : ${m[1]} · ${t('your file today')} : ${m[2]}. ${t('Gain needed to change anything')} : +1.`;
  }
  const gb = (n) => (n == null ? '?' : (n / 1e9).toFixed(1).replace('.', ',') + ' Go');
  const when = (ts) => new Date(ts * 1000).toLocaleString([], { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
  const diff = (a, b) => (a != null && b != null ? (b > a ? '+' : '') + (b - a) : '');
</script>

<div class="row seg">
  {#each OUTCOMES as [k, label]}
    <button class:active={outcome === k} onclick={() => (outcome = k)}>{t(label)} <span class="pill">{counts[k] ?? 0}</span></button>
  {/each}
</div>
<div class="card bar">
  {#if outcome === 'failed'}
    <button class="small primary" onclick={() => again(null, 'retry')}>{t('Retry all the failures')}</button>
    <span class="hint">{t('Puts every failed file back in line, from zero.')}</span>
  {:else if outcome === 'nothing'}
    <button class="small primary" onclick={() => again(null, 'recheck')}>{t('Check them all again')}</button>
    <span class="hint">{t('Useful after you changed your wishes or when new releases may exist.')}</span>
  {/if}
  <button class="small" onclick={() => (showScore = !showScore)}>{t('What is this score?')}</button>
  {#if msg}<span class="hint">{msg}</span>{/if}
  {#if showScore}
    <p class="hint">{t('The score is Audiograft\'s own grade of a file, in points with no unit: it adds up your video wishes (codec, resolution, size) and your audio wishes (languages, Atmos, channels), plus a share of the Radarr/Sonarr score. Audiograft grades your current file, then the best file it could build from every version found, and compares the two. It only changes a file if the new one gains at least 1 point. Same number on both sides means no version found is better than what you already have: neither a better video nor a better audio.')}</p>
  {/if}
</div>
<input class="find" placeholder={t('Search')} bind:value={query} />

{#if rows.length === 0 && !loading}<p class="hint">{t('Nothing here yet.')}</p>{/if}
{#each rows as r (r.id)}
  <div class="card h">
    <button class="head" onclick={() => (open[r.id] = !open[r.id])}>
      <span class="ttl">{r.title}</span>
      <span class="hint">{when(r.ts)}</span>
      <span class="sum">
        {#each r.added ?? [] as a}<span class="tag add">+ {a}</span>{/each}
        {#each r.removed ?? [] as a}<span class="tag del">− {a}</span>{/each}
        {#if r.video_before && r.video_after && r.video_before !== r.video_after}<span class="tag chg">{r.video_before} → {r.video_after}</span>{/if}
        {#if r.score_before != null && r.score_after != null}<span class="tag" class:good={r.score_after > r.score_before} class:bad={r.score_after < r.score_before}>{t('Score')} {r.score_before} → {r.score_after} ({diff(r.score_before, r.score_after)})</span>{/if}
        {#if r.size_before != null && r.size_after != null}<span class="tag">{gb(r.size_before)} → {gb(r.size_after)}</span>{/if}
      </span>
    </button>
    {#if open[r.id]}
      <div class="more">
        {#if (r.audio_before ?? []).length || (r.audio_after ?? []).length}
          <div class="lab">{t('Audio before')}</div><div class="hint">{(r.audio_before ?? []).join(' · ') || '—'}</div>
          <div class="lab">{t('Audio after')}</div><div class="hint">{(r.audio_after ?? []).join(' · ') || '—'}</div>
        {/if}
        {#if r.note}
          <div class="lab">{t('Why')}</div>
          {#each r.note.split('\n') as line}{#if line.trim()}<div class="hint">{plain(line)}</div>{/if}{/each}
        {/if}
        <div class="act"><button class="small primary" onclick={() => again([r.item_key])}>{t('Search again')}</button></div>
      </div>
    {/if}
  </div>
{/each}
{#if total > rows.length}<button onclick={() => load(true)} disabled={loading}>{t('Show more')} ({total - rows.length})</button>{/if}

<style>
  .seg { margin-bottom: .6em; }
  .bar { display: flex; flex-wrap: wrap; align-items: center; gap: .6em; margin-bottom: .6em; }
  .act { margin-top: .8em; }
  .seg button.active { border-color: var(--gold); color: var(--gold2); }
  .find { margin-bottom: .8em; }
  .h { padding: .2em 1em; margin-bottom: .5em; }
  .head { display: grid; gap: .25em; width: 100%; text-align: left; background: transparent; border: 0; padding: .7em 0; }
  .head:hover:not(:disabled) { border: 0; }
  .ttl { font-weight: 600; }
  .sum { display: flex; flex-wrap: wrap; gap: .3em; }
  .tag { font-size: .8em; padding: .1em .6em; border-radius: 99px; border: 1px solid #4a4533; background: #1e1b13; }
  .tag.add { color: var(--ok); border-color: #2e5a31; background: #12200f; }
  .tag.del { color: var(--bad); border-color: #7a2f28; background: #2a1411; }
  .tag.chg { color: var(--gold2); border-color: var(--gold); }
  .tag.good { color: var(--ok); } .tag.bad { color: var(--bad); }
  .lab { font-size: .75em; color: var(--dim); margin: .7em 0 .2em; text-transform: uppercase; letter-spacing: .04em; }
  .more { padding: 0 0 .8em; border-top: 1px solid var(--line); }
</style>
