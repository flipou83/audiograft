<script>
  // Lists of one's own: from ready-made lists, those Radarr and Sonarr have already, or the films of a person, only the titles
  // that pass (ratings, years, genres), sorted. Every title and the room they take are seen before anything is added; the
  // server does the sorting (see engine/listrule.go), so that what is seen here is what will be added, today and later.
  import { slide } from 'svelte/transition';
  import { api } from './api.js';
  import { t, dec, unit, locale } from './i18n.svelte.js';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';

  const THIS = new Date().getFullYear(), FIRST = 1920;
  const blank = () => ({ id: '', name: '', lists: [], pub: 6, pub_by: ['imdb'], crit: 0, crit_by: ['tomato', 'meta'], fame: 0, from: FIRST, to: THIS, genres: [], no: [], sort: 'public', part: 100, out: [], search: true, no_tag: false });

  let d = $state(null);
  let tab = $state('');
  let open = $state('');
  let r = $state(blank());
  let people = $state([]);
  let q = $state('');
  let c = $state(null); // what the choice gives
  let rows = $state(10);
  let looking = $state(false);
  let again = $state(0);
  let busy = $state('');
  let err = $state('');
  let msg = $state('');
  let ticket = 0;

  const GROUPS = { active: ['Already in your programs', 'checklist', '#4ade80'], genres: ['Genres', 'movie', '#ff7a4d'], new: ['New releases', 'sparkles', '#3fe0c5'], decades: ['Decades', 'calendar', '#ffd24d'], platforms: ['Streaming platforms', 'device-tv', '#5aa9ff'], themes: ['Themes and sagas', 'bulb', '#ff9ed2'], charts: ['Rankings and trends', 'trophy', '#b9a2ff'] };
  // the names that are words; the others (Netflix, Pixar...) are the same everywhere
  const WORDS = new Set(['Action', 'Comedy', 'Drama', 'Horror', 'Science fiction', 'Thriller', 'Romance', 'Romantic comedy', 'Crime', 'Mystery', 'Fantasy', 'War', 'History', 'Documentary', 'Animation', 'Kids', 'Family', 'Anime', 'Korean', 'Miniseries', 'Reality',
    'All genres', 'Superheroes', 'In theatres soon', 'Nostalgia of the 80s and 90s', 'True stories', 'Surprise endings', 'Films that twist the mind', 'Heists', 'Sports', 'Space', 'Parodies', 'True crime', 'Modern horror', 'The scariest', 'Christmas', 'British series',
    'Originals of Disney+', 'Top 250 of IMDb', 'Trending now', 'Most seen today', '100 % on Rotten Tomatoes', 'Films of the year', 'The worst films', 'Most seen this year', 'Popular', 'New', 'Best rated', 'Trending']);
  const name = (x) => (WORDS.has(x) ? t(x) : /^(19|20)\d0s$/.test(x) ? t('The {n}s').replace('{n}', x.slice(0, 4)) : x);
  // the genres as Radarr and Sonarr write them
  const GENRES = { Action: 'Action', Adventure: 'Adventure', Animation: 'Animation', Anime: 'Anime', Children: 'Kids', Comedy: 'Comedy', Crime: 'Crime', Documentary: 'Documentary', Drama: 'Drama', Family: 'Family', Fantasy: 'Fantasy', History: 'History', Horror: 'Horror', 'Martial Arts': 'Martial arts', 'Mini-Series': 'Miniseries', Music: 'Music', Musical: 'Musical', Mystery: 'Mystery', Reality: 'Reality', Romance: 'Romance', 'Science Fiction': 'Science fiction', Sport: 'Sports', Suspense: 'Suspense', Thriller: 'Thriller', War: 'War', Western: 'Western' };
  const SITES = { imdb: 'IMDb', tmdb: 'TMDB', trakt: 'Trakt', tomato: 'Rotten Tomatoes', meta: 'Metacritic' };
  const FAME = [0, 25000, 50000, 100000, 250000];
  const n = (v) => Math.round(v ?? 0).toLocaleString(locale());
  const room = (g) => (Math.abs(g) >= 1024 ? dec(g / 1024, 1) + '\u00a0' + unit('TB') : n(g) + '\u00a0' + unit('GB'));
  const genre = (g) => (GENRES[g] ? t(GENRES[g]) : '');

  const take = (x) => { d = x; if (!tab) tab = x.movies ? 'movies' : 'series'; };
  const start = (fresh) => api('/api/lists' + (fresh ? '?fresh=1' : ''), 'GET', undefined, 200000).then(take).catch((e) => (err = e.message));
  start();

  const show = $derived(tab === 'series');
  const mine = $derived((d?.rules ?? []).filter((x) => !!x.show === show));
  const groups = $derived([{ id: 'active', rows: (d?.active ?? []).filter((x) => x.read) }, ...(d?.groups ?? [])].map((g) => ({ ...g, rows: g.rows.filter((x) => !!x.show === show) })).filter((g) => g.rows.length));
  const sealed = $derived((d?.active ?? []).filter((x) => !x.read && !!x.show === show).length); // only the program itself can read them
  const all = $derived([...(d?.active ?? []), ...(d?.groups ?? []).flatMap((g) => g.rows)]);
  const named = (x) => (x?.called ?? (name(x?.label_key ?? '') + (x?.sort ? ` (${name(x.sort)})` : '')));
  const ofList = (id) => named(all.find((x) => x.id === id)) || '?';
  const picked = (g) => g.rows.filter((x) => r.lists.includes(x.id)).length;
  const share = $derived(r.part >= 100 ? (c?.fit ?? 0) : Math.ceil(((c?.fit ?? 0) * r.part) / 100));
  const usual = $derived(r.lists.slice(0, 2).map((id) => ofList(id).replace(/ \(.*\)$/, '')).join(' + ') + (r.lists.length > 2 ? ` +${r.lists.length - 2}` : '') + (r.pub ? ` ★ ${dec(r.pub, 1)}` : ''));
  const what = (k) => (show ? t('series', k) : t('film|films', k));

  const flip = (l, x) => (l.includes(x) ? l.filter((y) => y !== x) : [...l, x]);
  function turn(id) { r.lists = flip(r.lists, id); rows = 10; msg = ''; }
  function site(k, x) { const l = flip(r[k], x); if (l.length) r[k] = l; } // (one at least)
  function kind(g) { // wanted, then not wanted, then neither
    if (r.genres.includes(g)) { r.genres = flip(r.genres, g); r.no = [...r.no, g]; } else if (r.no.includes(g)) r.no = flip(r.no, g); else r.genres = [...r.genres, g];
  }
  function other(k) { tab = k; open = ''; r = blank(); c = null; msg = ''; }
  function change(x) { r = { ...blank(), ...x, from: x.from || FIRST, to: x.to || THIS, part: x.part || 100, pub_by: x.pub_by ?? ['imdb'], crit_by: x.crit_by ?? ['tomato', 'meta'], genres: x.genres ?? [], no: x.no ?? [], out: x.out ?? [] }; rows = 10; msg = ''; }

  const ask = (x) => ({ id: x.id, name: x.name.trim() || usual, show, lists: x.lists, pub: x.pub, pub_by: x.pub_by, crit: show ? 0 : x.crit, crit_by: x.crit_by, fame: x.fame, from: x.from <= FIRST ? 0 : x.from, to: x.to >= THIS ? 0 : x.to, genres: x.genres, no: x.no, sort: x.sort, part: x.part, out: x.out, search: x.search, no_tag: x.no_tag });

  $effect(() => {
    if (open !== 'people') return;
    const p = new URLSearchParams({ q });
    const id = setTimeout(async () => { try { people = (await api('/api/lists/people?' + p, 'GET', undefined, 200000)).people; } catch (e) { err = e.message; } }, 300);
    return () => clearTimeout(id);
  });
  $effect(() => {
    void again;
    const body = { rule: ask($state.snapshot(r)), rows }, mine = ++ticket;
    if (!body.rule.lists.length) { c = null; looking = false; return; }
    looking = true;
    let later;
    const id = setTimeout(async () => {
      try {
        const x = await api('/api/lists/find', 'POST', body, 300000);
        if (mine !== ticket) return;
        c = x; err = '';
        if (x.left_to_read && !x.trouble) later = setTimeout(() => again++, 1500);
      } catch (e) { if (mine === ticket) err = e.message; }
      if (mine === ticket) looking = false;
    }, 250);
    return () => { clearTimeout(id); clearTimeout(later); };
  });

  async function send(what, body, after) {
    busy = body.id || what; err = ''; msg = '';
    try { const x = await api('/api/lists/' + what, 'POST', body, 600000); take(x.lists); after?.(x); } catch (e) { err = e.message; }
    busy = '';
  }
  const save = () => send('save', { rule: ask($state.snapshot(r)) }, () => { r = blank(); c = null; open = ''; msg = '✓ ' + t('It is done. New titles that pass will enter by themselves.'); });
  const sums = (x) => [x.pub ? `${t('Public')} ${dec(x.pub, 1)}+` : '', x.crit ? `${t('Critics')} ${dec(x.crit, 1)}+` : '', x.from || x.to ? `${x.from || t('the beginning')} → ${x.to || t('now')}` : '', (x.genres ?? []).map(genre).join(', ')].filter(Boolean).join(' · ');
  const chosen = $derived(c && !c.left_to_read && c.add);
</script>

{#snippet pick(list, on, press, label)}<div class="ch">{#each list as x (x)}<button class="p" class:on={on(x)} aria-pressed={on(x)} onclick={() => press(x)}>{label(x)}</button>{/each}</div>{/snippet}
{#snippet bar(id, label, value, min, max, step, k)}<div class="l"><label for="ls-{id}">{label}</label><b>{value}</b></div><input id="ls-{id}" type="range" {min} {max} {step} aria-valuetext={value} bind:value={r[k]} />{/snippet}

{#if !d}<p class="hint">{err || '…'}</p>
{:else if !d.movies && !d.series}<p class="hint">{t('Connect Radarr or Sonarr first: they hold the list of your films and series')}</p>
{:else}
  <div class="f">
    {#if d.movies && d.series}<div class="tabs" role="group">{#each [['movies', 'Movies'], ['series', 'Series']] as [k, x]}<button class:on={tab === k} aria-pressed={tab === k} onclick={() => other(k)}>{t(x)}</button>{/each}</div>{/if}
    {#if mine.length}
      <div class="c"><h4>{t('Your lists')}</h4>
        {#each mine as x (x.id)}
          <div class="r"><span>{x.name}<small>{x.lost ? t('It is no longer in your programs: save it again.') : `${n(x.had)} / ${n(x.n)} ${t('have arrived')}`}{sums(x) ? ' · ' + sums(x) : ''}{#if x.label && !x.no_tag}<br />{t('Tag')} : {x.label}{/if}</small></span>
            <button class="small" disabled={!!busy} onclick={() => change(x)}>{t('Change')}</button><button class="small x" disabled={!!busy} aria-label="{t('Take out')} {x.name}" onclick={() => send('remove', { id: x.id }, () => { if (r.id === x.id) r = blank(); })}>{busy === x.id ? '…' : '✕'}</button></div>
        {/each}
      </div>
    {/if}

    <h4>1. {t('The lists')}</h4>
    {#each groups as g (g.id)}
      {@const [title, icon, color] = GROUPS[g.id]}{@const many = picked(g)}
      <div class="bx" class:on={open === g.id || many} style="--c:{color}">
        <button class="t" aria-expanded={open === g.id} onclick={() => (open = open === g.id ? '' : g.id)}><Icon name={icon} size="1.4em" /><span><b>{t(title)}</b><small>{many ? `✓ ${many}` : `${g.rows.length} ${t('list|lists', g.rows.length)}`}</small></span><em class:up={open === g.id}>▾</em></button>
        {#if open === g.id}
          <div class="in" transition:slide={{ duration: moves() ? 260 : 0 }}>
            {#each g.rows as x (x.id)}
              {@const on = r.lists.includes(x.id)}{@const size = c?.totals?.[x.id] ?? x.n}
              <div class="r"><span>{x.called ?? name(x.label_key)}<small>{[x.sort ? name(x.sort) : '', size >= 0 ? `${n(size)} ${t('title|titles', size)}` : '', g.id === 'active' ? (x.auto ? t('adds everything') : t('adds nothing')) : ''].filter(Boolean).join(' · ')}</small></span>
                {#if g.id === 'active'}<button class="small" disabled={!!busy} onclick={() => send('auto', { id: x.id, on: !x.auto })}>{busy === x.id ? '…' : x.auto ? t('Stop') : t('Start')}</button>{/if}
                <button class="k" class:y={on} aria-pressed={on} aria-label="{x.called ?? name(x.label_key)} {x.sort ? name(x.sort) : ''}" onclick={() => turn(x.id)}>{on ? '✓' : '+'}</button></div>
            {/each}
            {#if g.id === 'active' && sealed}<p class="hint">{sealed} {t('more can only be read by Sonarr itself.')}</p>{/if}
          </div>
        {/if}
      </div>
    {/each}
    {#if d.movies && !show}
      <div class="bx" class:on={open === 'people'} style="--c:#7fd9ff">
        <button class="t" aria-expanded={open === 'people'} onclick={() => (open = open === 'people' ? '' : 'people')}><Icon name="user" size="1.4em" /><span><b>{t('Actors and directors')}</b><small>{t('those of your films')}</small></span><em class:up={open === 'people'}>▾</em></button>
        {#if open === 'people'}
          <div class="in" transition:slide={{ duration: moves() ? 260 : 0 }}>
            <input class="se" placeholder={t('Search a name')} aria-label={t('Search a name')} bind:value={q} />
            {#each people as p (p.id + '' + p.director)}
              {@const key = 'p' + p.id + !!p.director}
              <div class="r"><span>{p.name}<small>{p.director ? t('director') : t('plays in')} · {n(p.films)} {t('in your films')}</small></span><button class="k" disabled={!!busy} aria-label={p.name} onclick={() => { send('person', { person: p, id: key }, (x) => { if (!r.lists.includes(x.id)) turn(x.id); }); }}>{busy === key ? '…' : '+'}</button></div>
            {:else}<p class="hint">{q ? t('Nobody with this name in your films.') : '…'}</p>{/each}
            <small>{t('Their films are read by Radarr (half a minute), then you choose among them below.')}</small>
          </div>
        {/if}
      </div>
    {/if}

    {#if r.lists.length}
      <div class="c" transition:slide={{ duration: moves() ? 260 : 0 }}>
        <h4>2. {t('Your criteria')}</h4>
        <div class="chosen">{#each r.lists as id (id)}<button class="p on" aria-label="{t('Take out')} {ofList(id)}" onclick={() => turn(id)}>{ofList(id)} ✕</button>{/each}</div>
        {@render bar('pub', t('Rating of the public'), r.pub ? `${dec(r.pub, 1)} / 10 +` : t('All'), 0, 9.5, 0.5, 'pub')}
        {#if show}<small>{SITES.imdb}</small>{:else}{@render pick(['imdb', 'tmdb', 'trakt'], (x) => r.pub_by.includes(x), (x) => site('pub_by', x), (x) => SITES[x])}
          {@render bar('crit', t('Rating of the critics'), r.crit ? `${dec(r.crit, 1)} / 10 +` : t('All'), 0, 9.5, 0.5, 'crit')}
          {@render pick(['tomato', 'meta'], (x) => r.crit_by.includes(x), (x) => site('crit_by', x), (x) => SITES[x])}
          <small>{t('With several sites, their average out of 10. A film that no critic has rated stays if the public likes it (6 or more).')}</small>{/if}
        <div class="l"><span>{t('Keep the very well-known ones too, whatever their rating')}</span></div>
        {@render pick(FAME, (x) => r.fame === x, (x) => (r.fame = x), (x) => (x ? n(x) + '+' : t('No')))}
        <small>{t('Number of people who rated it. From 50 000, it is a film that everybody has heard of.')}</small>
        {@render bar('from', t('Starting from'), r.from <= FIRST ? t('the beginning') : r.from, FIRST, THIS, 1, 'from')}
        {@render bar('to', t('Up to'), r.to >= THIS ? t('now') : r.to, FIRST, THIS, 1, 'to')}
        {#if r.from > r.to}<p class="warn">⚠ {t('The first year is after the last one.')}</p>{/if}
        {#if c?.genres?.some(genre)}
          <div class="l"><span>{t('Genres')}</span></div>
          <div class="ch">{#each [...new Set([...r.genres, ...r.no, ...c.genres.filter(genre).slice(0, 16)])] as g (g)}<button class="p" class:on={r.genres.includes(g)} class:no={r.no.includes(g)} aria-label="{genre(g)}: {r.genres.includes(g) ? t('wanted') : r.no.includes(g) ? t('not wanted') : t('All')}" onclick={() => kind(g)}>{r.no.includes(g) ? '✕ ' : ''}{genre(g)}</button>{/each}</div>
          <small>{t('Touch once to want it, twice to leave it out.')}</small>
        {/if}
        <div class="l"><span>{t('Sort by')}</span></div>
        {@render pick(show ? ['public', 'new', 'popular'] : ['public', 'critics', 'new', 'popular'], (x) => r.sort === x, (x) => (r.sort = x), (x) => t({ public: 'Best rated by the public', critics: 'Best rated by the critics', new: 'Most recent', popular: 'Best known' }[x]))}
        {@render bar('part', t('Keep the first'), `${r.part} % (≈ ${n(share)} ${what(share)})`, 5, 100, 5, 'part')}
      </div>

      <div class="c res">
        <h4>3. {t('The result')}</h4>
        {#if c}
          <div class:old={looking && !c.left_to_read}>
            <p class="big">{n(c.add)} {what(c.add)} {t('to add')}</p>
            <small>{n(c.all)} {t('in the lists')} → {n(c.pass)} {t('pass your criteria')} → {n(c.had)} {t('that you have already')}</small>
            {#if c.gb}<p class="gb" class:bad={c.tight}>≈ {room(c.gb)}{#if c.free}{' · '}{c.remains > 0 ? t('{n} left').replace('{n}', room(c.remains)) : t('not enough room')}{/if}<small>{t('About, from the average of what you have:')} {dec(c.avg, 1)} {unit('GB')} {show ? t('per series') : t('per film')}</small></p>{/if}
            {#if c.trouble}<p class="warn">{t('Some ratings cannot be read now:')} {c.trouble}</p>{:else if c.left_to_read}<p class="warn">{t('Reading the ratings, still to come:')} {n(c.left_to_read)}</p>{/if}
            {#if c.failed?.length}<p class="warn">{t('These lists do not answer and are left out:')} {c.failed.map(ofList).join(', ')}</p>{/if}
            {#each c.rows as x (x.id)}
              <div class="r" class:off={x.x}><span>{x.t}<small>{[x.y, (x.g ?? []).map(genre).filter(Boolean).join(', ')].filter(Boolean).join(' · ')}</small></span>
                <span class="nb">{x.p ? '★ ' + dec(x.p, 1) : '-'}{#if !show}<small>{t('Critics')} {x.c ? dec(x.c, 1) : '-'}</small>{:else}<small>{n(x.v)} {t('votes')}</small>{/if}</span>
                <button class="k" class:y={!x.x} aria-pressed={!x.x} aria-label={x.t} onclick={() => { x.x = !x.x; r.out = flip(r.out, x.id); }}>{x.x ? '+' : '✓'}</button></div>
            {/each}
            {#if c.long > c.rows.length}<button class="more" onclick={() => (rows += 50)}>{t('Show more')} ({n(c.long - c.rows.length)})</button>{/if}
          </div>
          <div class="l"><label for="ls-name">{t('Name of the list')}</label></div><input id="ls-name" class="se" maxlength="70" placeholder={usual} bind:value={r.name} />
          {#each [[true, 'Look for the titles at once', 'They are downloaded little by little.'], [false, 'Only show them', 'They appear in Radarr and Sonarr, but nothing is downloaded before you follow them.']] as [v, a, b]}
            <button class="o" class:on={r.search === v} aria-pressed={r.search === v} onclick={() => (r.search = v)}><span>{t(a)}<small>{t(b)}</small></span></button>
          {/each}
          <div class="r"><span>{t('Give its titles a tag of their own')}<small>{r.no_tag ? '' : c.label}</small></span><button class="k" class:y={!r.no_tag} aria-pressed={!r.no_tag} aria-label={t('Give its titles a tag of their own')} onclick={() => (r.no_tag = !r.no_tag)}>{r.no_tag ? '' : '✓'}</button></div>
          {#if !r.no_tag}<small>{t('To find them all in Radarr or Sonarr, and delete them together. Those you had before the list do not get it.')}</small>{/if}
          {#if r.lists.some((id) => all.find((x) => x.id === id)?.auto)}<small>{t('The lists you took from your programs stay there, but no longer add everything: this one takes their place.')}</small>{/if}
          <button class="primary go" disabled={!!busy || looking || !!c.left_to_read || r.from > r.to || (!r.id && !chosen)} onclick={save}>{busy === 'save' || (r.id && busy === r.id) ? '…' : r.id ? t('Save') : `${t('Add')} (${n(c.add)})`}</button>
          <button class="more" onclick={() => { r = blank(); c = null; }}>{t('Cancel')}</button>
        {:else}<p>{err ? '' : t('Counting…')}</p>{/if}
      </div>
    {/if}
    {#if err}<p class="bad" role="alert">{err}</p>{/if}{#if msg}<p class="ok" role="status">{msg}</p>{/if}
    <small class="by">{t('The lists come from MDBList and follow the tastes of the day by themselves.')}</small>
  </div>
{/if}

<style>
  .f { display: grid; gap: .6em; line-height: 1.4; } .f > * { min-width: 0; } small { display: block; color: #a5a5a5; font-size: .84em; overflow-wrap: anywhere; } h4 { margin: .4em 0 .2em; color: #2dd4bf; font-weight: 500; font-size: 1em; } p { margin: .5em 0; }
  .tabs { display: flex; gap: 6px; } .tabs button { flex: 1; min-height: 44px; border: 1px solid #333; border-radius: 10px; background: #000; color: #b5b5b5; } .tabs .on { border-color: #6cc4f5; color: #6cc4f5; }
  .bx { border: 1px solid #333; border-radius: 14px; overflow: hidden; } .bx.on { border-color: var(--c); }
  .t { all: unset; box-sizing: border-box; width: 100%; min-height: 56px; padding: .5em .8em; display: flex; align-items: center; gap: .7em; cursor: pointer; -webkit-tap-highlight-color: transparent; } .t :global(.ico) { flex: none; color: var(--c); }
  .t:focus-visible, .o:focus-visible, .p:focus-visible { outline: 2px solid #6cc4f5; outline-offset: -2px; border-radius: 12px; } .t span { flex: 1; min-width: 0; } .t b { font-weight: 500; } em { flex: none; font-style: normal; color: #8a928f; transition: transform .25s; } .up { transform: rotate(180deg); }
  .in { border-top: 1px solid #222; padding: 0 .8em .6em; } .r { display: flex; align-items: center; gap: .6em; min-height: 52px; border-top: 1px solid #1b1b1b; } .r:first-child { border-top: 0; } .r > span { flex: 1; min-width: 0; overflow-wrap: anywhere; } .r > .nb { flex: none; text-align: right; font-size: .95em; }
  .off > span { opacity: .4; text-decoration: line-through; } .r .small { flex: none; } .r .x { color: #ff8a8a; }
  .k { width: 44px; height: 44px; min-height: 0; padding: 0; flex: none; border: 1px solid #333; border-radius: 10px; background: #000; font-size: 1.15em; color: #ddd; } .y { color: #4ade80; border-color: #4ade80; }
  .se { width: 100%; box-sizing: border-box; min-height: 44px; margin: .3em 0 .6em; }
  .c { border: 1px solid #333; border-radius: 14px; padding: .5em .8em .8em; } .res { border-color: #2dd4bf; }
  .l { display: flex; justify-content: space-between; gap: .8em; margin: 1.1em 0 .4em; } .l b { flex: none; font-weight: 500; color: #fff; } input[type='range'] { width: 100%; min-height: 32px; margin: 0; padding: 0; accent-color: #2dd4bf; }
  .ch, .chosen { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: .3em; } .p { min-height: 40px; padding: 0 .8em; border: 1px solid #3a3a3a; border-radius: 10px; background: #000; color: #bbb; font-size: .92em; max-width: 100%; } .p.on { border-color: #2dd4bf; color: #2dd4bf; } .p.no { border-color: #ff8a8a; color: #ff8a8a; }
  .big { font-size: 1.5em; font-weight: 500; color: #fff; margin: .1em 0; } .gb.bad { color: #ff8a8a; } .old { opacity: .55; } .warn { color: #ffc93c; font-size: .9em; } .more { width: 100%; min-height: 44px; margin-top: .5em; }
  .o { all: unset; box-sizing: border-box; display: flex; gap: .8em; align-items: center; width: 100%; min-height: 52px; padding: .45em .8em; border: 1px solid #333; border-radius: 10px; margin-bottom: 6px; cursor: pointer; } .o span { flex: 1; min-width: 0; } .o.on { border-color: #2dd4bf; box-shadow: inset 0 0 0 1px #2dd4bf; }
  .go { width: 100%; min-height: 48px; margin-top: .6em; } .ok { color: #4ade80; margin: 0; } .bad { margin: 0; } .by { text-align: center; }
</style>
