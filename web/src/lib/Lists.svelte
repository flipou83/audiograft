<script>
  // The choice of lists by taste: genres, decades, platforms, themes, people. What is ticked is counted at once: titles that
  // are missing, room they would take, room that would be left. Only then is it added to Radarr and Sonarr.
  import { slide } from 'svelte/transition';
  import { api } from './api.js';
  import { t, dec, unit, locale } from './i18n.svelte.js';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';

  let d = $state(null);
  let tab = $state('');
  let open = $state('');
  let ids = $state([]);
  let people = $state([]);
  let q = $state('');
  let found = $state([]);
  let c = $state(null); // what the choice would do
  let counting = $state(false);
  let limit = $state(50);
  let search = $state(true);
  let busy = $state('');
  let err = $state('');
  let msg = $state('');
  let ticket = 0;

  const GROUPS = { genres: ['Genres', 'movie', '#ff7a4d'], new: ['New releases', 'sparkles', '#3fe0c5'], decades: ['Decades', 'calendar', '#ffd24d'], platforms: ['Streaming platforms', 'device-tv', '#5aa9ff'], themes: ['Themes and sagas', 'bulb', '#ff9ed2'], charts: ['Rankings and trends', 'trophy', '#b9a2ff'] };
  // the names that are words; the others (Netflix, Pixar...) are the same everywhere
  const WORDS = new Set(['Action', 'Comedy', 'Drama', 'Horror', 'Science fiction', 'Thriller', 'Romance', 'Romantic comedy', 'Crime', 'Mystery', 'Fantasy', 'War', 'History', 'Documentary', 'Animation', 'Kids', 'Family', 'Anime', 'Korean', 'Miniseries', 'Reality',
    'All genres', 'Superheroes', 'In theatres soon', 'Nostalgia of the 80s and 90s', 'True stories', 'Surprise endings', 'Films that twist the mind', 'Heists', 'Sports', 'Space', 'Parodies', 'True crime', 'Modern horror', 'The scariest', 'Christmas', 'British series',
    'Originals of Disney+', 'Top 250 of IMDb', 'Trending now', 'Most seen today', '100 % on Rotten Tomatoes', 'Films of the year', 'The worst films', 'Most seen this year', 'Popular', 'New', 'Best rated', 'Trending']);
  const name = (x) => (WORDS.has(x) ? t(x) : /^(19|20)\d0s$/.test(x) ? t('The {n}s').replace('{n}', x.slice(0, 4)) : x);
  const n = (v) => Math.round(v ?? 0).toLocaleString(locale());
  const room = (g) => (Math.abs(g) >= 1024 ? dec(g / 1024, 1) + '\u00a0' + unit('TB') : n(g) + '\u00a0' + unit('GB'));

  const take = (r) => { d = r; if (!tab) tab = r.movies ? 'movies' : 'series'; };
  api('/api/lists', 'GET', undefined, 120000).then(take).catch((e) => (err = e.message));

  const show = $derived(tab === 'series');
  const groups = $derived((d?.groups ?? []).map((g) => ({ ...g, rows: g.rows.filter((r) => !!r.show === show) })).filter((g) => g.rows.length));
  const all = $derived((d?.groups ?? []).flatMap((g) => g.rows));
  const some = $derived(ids.length + people.length);
  const picked = (g) => g.rows.filter((r) => ids.includes(r.id)).length;
  const same = (a, b) => a.id === b.id && !!a.director === !!b.director;
  const isIn = (p) => (d?.followed ?? []).some((x) => same(x, p));

  function turn(r) { ids = ids.includes(r.id) ? ids.filter((x) => x !== r.id) : [...ids, r.id]; msg = ''; }
  function follow(p) { people = people.some((x) => same(x, p)) ? people.filter((x) => !same(x, p)) : [...people, p]; msg = ''; }

  $effect(() => {
    if (open !== 'people') return;
    const p = new URLSearchParams({ q });
    const id = setTimeout(async () => { try { found = (await api('/api/lists/people?' + p, 'GET', undefined, 200000)).people; } catch (e) { err = e.message; } }, 300);
    return () => clearTimeout(id);
  });
  $effect(() => {
    const l = [...ids], mine = ++ticket;
    if (!l.length) { c = null; counting = false; return; }
    counting = true;
    const id = setTimeout(async () => {
      try { const r = await api('/api/lists/count', 'POST', { ids: l }, 200000); if (mine === ticket) { c = r; err = ''; } } catch (e) { if (mine === ticket) err = e.message; }
      if (mine === ticket) counting = false;
    }, 500);
    return () => clearTimeout(id);
  });
  const now = $derived(c?.counts?.find((x) => x.limit === limit));
  const dead = $derived((c?.failed ?? []).map((id) => name(all.find((r) => r.id === id)?.label_key ?? id)));

  async function add() {
    busy = 'add'; err = ''; msg = '';
    try {
      const r = await api('/api/lists/add', 'POST', { ids: ids.filter((x) => !(c?.failed ?? []).includes(x)), people, limit, search }, 600000);
      take(r.lists); ids = []; people = [];
      msg = `✓ ${r.added} ${t('list added|lists added', r.added)}`;
    } catch (e) { err = e.message; api('/api/lists?fresh=1', 'GET', undefined, 120000).then(take).catch(() => {}); }
    busy = '';
  }
  async function remove(id) {
    busy = id; err = '';
    try { take((await api('/api/lists/remove', 'POST', { id }, 120000)).lists); } catch (e) { err = e.message; }
    busy = '';
  }
  const missing = (x) => [x.films ? `${n(x.films)} ${t('film|films', x.films)}` : '', x.series ? `${n(x.series)} ${t('series', x.series)}` : ''].filter(Boolean).join(' + ') || t('nothing: you have them all');
</script>

{#if !d}<p class="hint">{err || '…'}</p>
{:else if !d.movies && !d.series}<p class="hint">{t('Connect Radarr or Sonarr first: they hold the list of your films and series')}</p>
{:else}
  <div class="f">
    {#if d.movies && d.series}<div class="tabs" role="group">{#each [['movies', 'Movies'], ['series', 'Series']] as [k, x]}<button class:on={tab === k} aria-pressed={tab === k} onclick={() => { tab = k; open = ''; }}>{t(x)}</button>{/each}</div>{/if}
    {#each groups as g (g.id)}
      {@const [title, icon, color] = GROUPS[g.id]}{@const many = picked(g)}
      <div class="bx" class:on={open === g.id || many} style="--c:{color}">
        <button class="t" aria-expanded={open === g.id} onclick={() => (open = open === g.id ? '' : g.id)}><Icon name={icon} size="1.4em" /><span><b>{t(title)}</b><small>{many ? `✓ ${many}` : `${g.rows.length} ${t('list|lists', g.rows.length)}`}</small></span><em class:up={open === g.id}>▾</em></button>
        {#if open === g.id}
          <div class="in" transition:slide={{ duration: moves() ? 260 : 0 }}>
            {#each g.rows as r (r.id)}
              {@const on = ids.includes(r.id)}
              <div class="r" class:on><span>{name(r.label_key)}<small>{[r.sort ? name(r.sort) : '', `${n(c?.totals?.[r.id] ?? r.n)} ${t('title|titles', r.n)}`, r.in && !r.mine ? t('already there') : ''].filter(Boolean).join(' · ')}</small></span>
                {#if r.mine}<button class="small" disabled={!!busy} onclick={() => remove(r.id)}>{busy === r.id ? '…' : t('Take out')}</button>
                {:else if r.in}<i class="y" aria-hidden="true">✓</i>
                {:else}<button class="k" class:y={on} aria-pressed={on} aria-label="{name(r.label_key)} {r.sort ? name(r.sort) : ''}" onclick={() => turn(r)}>{on ? '✓' : '+'}</button>{/if}</div>
            {/each}
          </div>
        {/if}
      </div>
    {/each}
    {#if d.movies && !show}
      <div class="bx" class:on={open === 'people' || people.length} style="--c:#7fd9ff">
        <button class="t" aria-expanded={open === 'people'} onclick={() => (open = open === 'people' ? '' : 'people')}><Icon name="user" size="1.4em" /><span><b>{t('Actors and directors')}</b><small>{people.length ? people.map((p) => p.name).join(', ') : t('those of your films')}</small></span><em class:up={open === 'people'}>▾</em></button>
        {#if open === 'people'}
          <div class="in" transition:slide={{ duration: moves() ? 260 : 0 }}>
            {#each d.followed as p (p.id + '' + p.director)}<div class="r"><span>{p.name}<small>{p.director ? t('director') : t('plays in')} · {t('already there')}</small></span><button class="small" disabled={!!busy} onclick={() => remove('person|' + p.id)}>{t('Take out')}</button></div>{/each}
            <input class="se" placeholder={t('Search a name')} aria-label={t('Search a name')} bind:value={q} />
            {#each found.filter((p) => !isIn(p)) as p (p.id + '' + p.director)}
              {@const on = people.some((x) => same(x, p))}
              <div class="r" class:on><span>{p.name}<small>{p.director ? t('director') : t('plays in')} · {n(p.films)} {t('in your films')}</small></span><button class="k" class:y={on} aria-pressed={on} aria-label={p.name} onclick={() => follow(p)}>{on ? '✓' : '+'}</button></div>
            {:else}<p class="hint">{q ? t('Nobody with this name in your films.') : '…'}</p>{/each}
          </div>
        {/if}
      </div>
    {/if}

    {#if some}
      <div class="sum" transition:slide={{ duration: moves() ? 260 : 0 }}>
        <b>{some} {t('list chosen|lists chosen', some)}</b>
        {#if ids.length}
          <p>{t('How many titles of each list?')}</p>
          {#each c?.counts ?? [] as x (x.limit)}
            <button class="o" class:on={limit === x.limit} class:tight={x.tight} aria-pressed={limit === x.limit} onclick={() => (limit = x.limit)}>
              <span>{x.limit ? t('The first {n}').replace('{n}', x.limit) : t('All of them')}<small>{t('Missing')} : {missing(x)}</small></span>
              <span class="nb">{#if x.gb}≈ {room(x.gb)}<small>{x.left ? (x.left > 0 ? t('{n} left').replace('{n}', room(x.left)) : t('not enough room')) : ''}</small>{/if}</span>
            </button>
          {/each}
          {#if counting}<p>{t('Counting…')}</p>{/if}
          {#if now?.gb}<small>{t('About, from the average of what you have:')} {[now.films && c.avg.radarr ? `${dec(c.avg.radarr, 1)} ${unit('GB')} ${t('per film')}` : '', now.series && c.avg.sonarr ? `${dec(c.avg.sonarr, 1)} ${unit('GB')} ${t('per series')}` : ''].filter(Boolean).join(', ')}.</small>{/if}
          {#if now?.tight}<p class="warn">⚠ {t('It would nearly fill your drive: take fewer titles.')}</p>{/if}
          {#if dead.length}<p class="warn">{t('These lists do not answer and are left out:')} {dead.join(', ')}</p>{/if}
        {/if}
        {#if people.length}<small>{t('For a person, all the films are followed: their number is not known in advance.')}</small>{/if}
        <p>{t('And then?')}</p>
        {#each [[true, 'Look for the titles at once', 'They are downloaded little by little.'], [false, 'Only show them', 'They appear in Radarr and Sonarr, but nothing is downloaded before you follow them.']] as [v, a, b]}
          <button class="o" class:on={search === v} aria-pressed={search === v} onclick={() => (search = v)}><span>{t(a)}<small>{t(b)}</small></span></button>
        {/each}
        <button class="primary go" disabled={!!busy || counting} onclick={add}>{busy === 'add' ? '…' : `${t('Add')} (${some})`}</button>
      </div>
    {/if}
    {#if err}<p class="bad" role="alert">{err}</p>{/if}{#if msg}<p class="ok" role="status">{msg}</p>{/if}
    <small class="by">{t('The lists come from MDBList and follow the tastes of the day by themselves.')}</small>
  </div>
{/if}

<style>
  .f { display: grid; gap: .6em; line-height: 1.4; } small { display: block; color: #a5a5a5; font-size: .84em; overflow-wrap: anywhere; }
  .tabs { display: flex; gap: 6px; } .tabs button { flex: 1; min-height: 44px; border: 1px solid #333; border-radius: 10px; background: #000; color: #b5b5b5; } .tabs .on { border-color: #6cc4f5; color: #6cc4f5; }
  .bx { border: 1px solid #333; border-radius: 14px; overflow: hidden; } .bx.on { border-color: var(--c); }
  .t { all: unset; box-sizing: border-box; width: 100%; min-height: 56px; padding: .5em .8em; display: flex; align-items: center; gap: .7em; cursor: pointer; -webkit-tap-highlight-color: transparent; } .t :global(.ico) { flex: none; color: var(--c); }
  .t:focus-visible, .o:focus-visible { outline: 2px solid #6cc4f5; outline-offset: -2px; border-radius: 12px; } .t span { flex: 1; min-width: 0; } .t b { font-weight: 500; } em { flex: none; font-style: normal; color: #8a928f; transition: transform .25s; } .up { transform: rotate(180deg); }
  .in { border-top: 1px solid #222; padding: 0 .8em .6em; } .r { display: flex; align-items: center; gap: .6em; min-height: 52px; border-top: 1px solid #1b1b1b; } .r:first-child { border-top: 0; } .r > span { flex: 1; min-width: 0; }
  .k { width: 44px; height: 44px; min-height: 0; padding: 0; flex: none; border: 1px solid #333; border-radius: 10px; background: #000; font-size: 1.15em; color: #ddd; } .y { color: #4ade80 !important; border-color: #4ade80; } i { font-style: normal; width: 44px; text-align: center; }
  .se { width: 100%; box-sizing: border-box; min-height: 44px; margin: .6em 0; }
  .sum { border: 1px solid #2dd4bf; border-radius: 14px; padding: .8em; } .sum p { margin: .8em 0 .4em; color: #a5a5a5; font-size: .9em; } .sum .warn { color: #ffc93c; }
  .o { all: unset; box-sizing: border-box; display: flex; gap: .8em; align-items: center; width: 100%; min-height: 52px; padding: .45em .8em; border: 1px solid #333; border-radius: 10px; margin-bottom: 6px; cursor: pointer; } .o span { flex: 1; min-width: 0; } .o .nb { flex: none; text-align: right; } .o.on { border-color: #2dd4bf; box-shadow: inset 0 0 0 1px #2dd4bf; } .o.tight .nb, .o.tight .nb small { color: #ff8a8a; }
  .go { width: 100%; min-height: 48px; margin-top: .8em; } .ok { color: #4ade80; margin: 0; } .bad { margin: 0; } .by { text-align: center; }
</style>
