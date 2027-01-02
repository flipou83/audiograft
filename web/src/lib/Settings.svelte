<script>
  // The settings: everything on one page, in cards that unfold. What each setting is called and what it explains is in
  // options.js; how it looks is in Setting.svelte. The library, the programs, the engine and the tools live here too:
  // once Audiograft runs, they are seldom looked at.
  import { slide } from 'svelte/transition';
  import { api } from './api.js';
  import { t, colon } from './i18n.svelte.js';
  import { loadDoctor, live, unsaved } from './live.svelte.js';
  import { alertsOf } from './alerts.js';
  import { moves } from './motion.js';
  import { codecName, langName } from './names.js';
  import { wishes } from './quality.js';
  import { GROUPS, OPTS } from './options.js';
  import Node from './Node.svelte';
  import Setting from './Setting.svelte';
  import Shares from './Shares.svelte';
  import Tiles from './Tiles.svelte';
  import Powers from './Powers.svelte';
  import { STYLES, wears, levelOf, LEVELS } from './styles.js';
  import Activity from './Activity.svelte';
  import Library from './Library.svelte';
  import Programs from './Programs.svelte';
  import Dubs from './Dubs.svelte';
  import Atlas from './Atlas.svelte';

  let { snap = null } = $props();
  let vals = $state(null);
  let was = $state({}); // the values as the server has them: only what differs is sent
  let msg = $state('');
  let busy = $state(false);
  let tests = $state({});
  let open = $state((() => { try { return JSON.parse(localStorage.getItem('ag-cards')) ?? {}; } catch { return {}; } })());
  let more = $state({}); // the seldom used rows
  let told = $state({}); // the explanations of the sections
  let inner = $state({}); // the sections with a title fold too

  // (the sounds are one row for the fourteen settings that are in the card of the points)
  const STORED = GROUPS.flatMap((g) => g.cards).flatMap((c) => c.sections ?? []).flatMap((s) => s.rows).filter((f) => f.kind !== 'sounds' && f.kind !== 'shares');
  const get = (o, path) => path.split('.').reduce((a, k) => (a == null ? undefined : a[k]), o);
  function into(o, path, v) {
    const ks = path.split('.');
    let cur = o;
    for (const k of ks.slice(0, -1)) cur = cur[k] ??= {};
    cur[ks[ks.length - 1]] = v;
  }
  const isList = (f) => ['list', 'order', 'langs', 'many'].includes(f.kind);

  async function read(keep = false) {
    try {
      const s = await api('/api/settings');
      const out = {}, had = {};
      for (const f of STORED) {
        let v = get(s, f.k);
        if (isList(f)) v = (v ?? []).join(', ');
        else if (f.kind === 'json') v = JSON.stringify(v ?? []);
        v = v ?? f.def ?? (f.kind === 'bool' ? false : ''); // def: what the program does when nothing is set
        // a box changed here and not saved yet keeps what was typed
        out[f.k] = keep && vals && vals[f.k] !== was[f.k] ? vals[f.k] : v;
        had[f.k] = v;
      }
      was = had;
      vals = out;
      wishes(s); // the colours follow the orders
    } catch (e) { msg = String(e.message ?? e); }
  }
  $effect(() => {
    read();
    const again = () => read(true); // the same settings can be changed elsewhere (an import, another window)
    addEventListener('ag-settings', again);
    return () => removeEventListener('ag-settings', again);
  });

  // what was changed, ready to send
  function changes(only = '') {
    const body = {};
    let n = 0;
    for (const f of STORED) {
      let v = vals[f.k];
      if (v === was[f.k] || !f.k.startsWith(only)) continue;
      if (f.kind === 'int' || f.kind === 'num') {
        if (v === '' || v == null) continue; // an emptied box is not a zero: the value stays
        v = f.kind === 'int' ? Math.round(Number(v)) : Number(v);
      } else if (isList(f)) v = String(v).split(',').map((x) => x.trim()).filter(Boolean);
      else if (f.kind === 'json') v = JSON.parse(v || '[]');
      else if (f.empty && !v) v = f.empty;
      into(body, f.k, v);
      n++;
    }
    return { n, body };
  }
  const touched = $derived(vals ? STORED.filter((f) => vals[f.k] !== was[f.k]).length : 0);
  $effect(() => { const waiting = () => touched > 0; unsaved.add(waiting); return () => unsaved.delete(waiting); }); // the page must not reload itself on them
  async function save(only = '') {
    busy = true;
    msg = '';
    try {
      const c = changes(only);
      if (c.n) await api('/api/settings', 'POST', c.body);
      await read(!!only);
      dispatchEvent(new Event('ag-settings'));
      const done = (msg = t('Saved'));
      setTimeout(() => { if (msg === done) msg = ''; }, 2500);
    } catch (e) {
      msg = e instanceof SyntaxError ? t('A list of folders is not valid JSON') + colon + e.message : String(e.message ?? e);
    }
    busy = false;
  }
  const undo = () => { vals = { ...was }; msg = ''; };

  async function test(k) {
    tests[k] = t('Testing...');
    if (k === 'surveillance') await save(); // what was typed is kept: the journal then leaves by itself
    const x = (n) => vals[k + '.' + n];
    try {
      const r = await api(`/api/test/${k}`, 'POST', { url: x('url'), api_key: x('api_key'), username: x('username'), password: x('password'), repo: x('repo'), token: x('token') }, 60000);
      tests[k] = (r.ok ? '✓ ' : '✗ ') + r.message;
      if (r.ok && k !== 'usenet' && k + '.url' in vals && k + '.enabled' in vals) { // a program that answers is kept, and used: nobody should have to press Save as well
        vals[k + '.enabled'] = true;
        if (changes(k + '.').n) { await save(k + '.'); tests[k] += ' · ' + t('Saved'); }
      }
    } catch (e) { tests[k] = '✗ ' + e.message; }
  }
  function toggle(id) {
    open[id] = !open[id];
    try { localStorage.setItem('ag-cards', JSON.stringify(open)); } catch { /* private mode: not remembered */ }
  }

  // the line under the title of a card: what it is set to now
  const items = (k) => String(vals?.[k] ?? '').split(',').map((x) => x.trim()).filter(Boolean);
  const alerts = $derived(alertsOf(live.doctor));
  const on = (id) => alerts.filter((a) => a.card === id);
  const APPS = { radarr: 'Radarr', sonarr: 'Sonarr', prowlarr: 'Prowlarr', bazarr: 'Bazarr', jellyfin: 'Jellyfin', emby: 'Emby', plex: 'Plex', seerr: 'Seerr' };
  const NOW = {
    may: () => [t(LEVELS.find((l) => l[0] === levelOf(vals))?.[1] ?? 'Made to measure')],
    image: () => [items('preferences.video.resolution_order')[0]?.replace('2160p', '4K'), codecName(items('preferences.video.codec_order')[0]), vals['preferences.video.no_remux'] && t('no Remux')],
    sound: () => items('preferences.audio.languages').map(langName),
    subs: () => items('clean.subtitle_languages').map(langName),
    down: () => [OPTS[vals['search.protocol_priority']]].filter(Boolean).map((x) => t(x)),
    pace: () => [OPTS[vals.search_order]].filter(Boolean).map((x) => t(x)),
    safe: () => [vals['integrity.new'] && t('Everything is checked first')],
    med: () => [snap?.items && `${snap.items} ${t('title|titles', snap.items)}`],
    apps: () => Object.keys(APPS).filter((k) => vals[k + '.enabled']).map((k) => APPS[k]),
    mot: () => [live.act?.worker && (live.act.worker.paused ? t('Paused') : t('Running'))],
    door: () => [snap?.release && `${t('Version')} ${snap.release}`],
  };
  const under = (id) => (on(id).length ? `${on(id).length} ${t('point to look at|points to look at', on(id).length)}` : vals && NOW[id] ? NOW[id]().filter(Boolean).join(' · ') : '');
  const shown = (f) => !f.when || !!vals[f.when];
  const put = (k, v) => (vals[k] = v);
</script>

{#snippet rows(s, id)}
  {#each s.rows.filter((f) => !f.adv && !f.flow && !f.share && shown(f)) as f (f.k)}{#if f.kind === 'shares'}<Shares {vals} {put} />{:else}<Setting {f} {vals} {put} />{/if}{/each}
  {@const deep = s.rows.filter((f) => f.adv)}
  {#if deep.length}
    <button class="deep" aria-expanded={!!more[id]} onclick={() => (more[id] = !more[id])}>{more[id] ? t('Fewer options') : t('More options')} ({deep.length})</button>
    {#if more[id]}<div transition:slide={{ duration: moves() ? 260 : 0 }}>{#each deep as f (f.k)}<Setting {f} {vals} {put} />{/each}</div>{/if}
  {/if}
{/snippet}

{#snippet section(s, id)}
  {#if s.title}
    <button class="sec" aria-expanded={!!inner[id]} onclick={() => (inner[id] = !inner[id])}><span>{t(s.title)}</span>
      {#if s.rows[0].k.endsWith('.enabled')}<small class:yes={vals[s.rows[0].k]}>{vals[s.rows[0].k] ? t('On') : t('Off')}</small>{/if}<i class:up={inner[id]}>▾</i></button>
    {#if inner[id]}
      <div transition:slide={{ duration: moves() ? 260 : 0 }}>
        {#if s.hint}<button class="tell" aria-expanded={!!told[id]} onclick={() => (told[id] = !told[id])}>{told[id] ? t(s.hint) : t('What is it for?')}</button>{/if}
        {@render rows(s, id)}
        {#if s.test}<div class="row test"><button class="small" onclick={() => test(s.test)}>{t(s.testLabel ?? 'Test')}</button><span class="hint" role="status">{tests[s.test] ?? ''}</span></div>{/if}
        {#if s.logout && was['auth.password']}<div class="row test"><button class="small" onclick={async () => { await api('/api/logout', 'POST', {}); location.reload(); }}>{t('Log out')}</button></div>{/if}
      </div>
    {/if}
  {:else}{@render rows(s, id)}{/if}
{/snippet}

{#snippet later(p)}{#await p}<p class="hint">…</p>{:then m}<m.default />{:catch}<p class="hint">{t('This part could not be loaded: reload the page.')}</p>{/await}{/snippet}

{#if vals}
  {#each GROUPS as g}
    <h3 class="g">{t(g.name)}</h3>
    {#each g.cards as c (c.id)}
      <Node nested id={c.id} glyph={c.icon} tint={c.c} title={t(c.title)} under={under(c.id)} alert={on(c.id).length} open={!!open[c.id]} ontoggle={() => toggle(c.id)}>
        {#if on(c.id).length}<div class="al">{#each on(c.id) as a}<details><summary><b>{a.title}</b>{#if !a.advice}<span>{a.recent} {t('in 24 h')}</span>{/if}</summary>
          {#each a.try_first ?? [] as h}<p>→ {h}</p>{/each}{#each (a.examples ?? []).slice(0, 2) as x}<p class="hint">{x}</p>{/each}
          {#if a.advice}<p><button class="small" onclick={async () => { await api(`/api/advice/${encodeURIComponent(a.id)}/hide`, 'POST', {}); loadDoctor(); }}>{t('Stop telling me')}</button></p>{/if}
          {#if a.tried}<p class="hint">{t('Audiograft tries again by itself.')}</p>{/if}</details>{/each}</div>{/if}
        {#if c.part === 'powers'}<div class="rows"><Powers {vals} {put} /></div>
        {:else if c.part === 'media'}<Library {snap} /><Dubs /><Atlas />
        {:else if c.part === 'programs'}<h3 class="g">{t('Getting along with your programs')}</h3>{@render later(import('./Harmony.svelte'))}<h3 class="g">{t('What they say')}</h3><Programs /><h3 class="g">{t('Download programs')}</h3>{@render later(import('./Loaders.svelte'))}<h3 class="g">{t('Addresses and keys')}</h3>
        {:else if c.part === 'farm'}{@render later(import('./Farm.svelte'))}
        {:else if c.part === 'lists'}{@render later(import('./Lists.svelte'))}
        {:else if c.part === 'flow'}{@render later(import('./Flow.svelte'))}
        {:else if c.part === 'engine'}<Activity part="engine" /><h3 class="g">{t('Journal')}</h3><Activity part="journal" />
        {:else if c.part === 'tools'}{@render later(import('./Tools.svelte'))}
        {:else if c.part === 'look'}{@render later(import('./ScreenChoice.svelte'))}{@render later(import('./Colors.svelte'))}{/if}
        {#if STYLES[c.id]}{@const L = STYLES[c.id]}<div class="rows"><Tiles list={L.map(([n, h], i) => [i, n, h])} now={(() => { const i = L.findIndex((x) => wears(vals, x[2])); return i < 0 ? '' : i; })()} pick={(i) => { for (const [k, v] of Object.entries(L[i][2])) put(k, v); }} /></div>{/if}
        {#if c.sections}<div class="rows">{#each c.sections as s, i}{@render section(s, c.id + i)}{/each}</div>{/if}
        {#if c.part === 'points'}<div class="after">{@render later(import('./PointsCalc.svelte'))}<div class="card">{@render later(import('./ScoringPanel.svelte'))}</div></div>{/if}
        {#if c.id === 'door'}<div class="after"><button class="small" onclick={() => dispatchEvent(new Event('ag-assistant'))}>{t('Open the assistant')}</button></div>{/if}
      </Node>
    {/each}
  {/each}
  {#if touched || msg}
    <div class="save" transition:slide={{ duration: moves() ? 200 : 0 }}>
      {#if touched}<button class="primary" disabled={busy} onclick={() => save()}>{t('Save')} ({touched})</button><button disabled={busy} onclick={undo}>{t('Cancel')}</button>{/if}
      {#if msg}<span class="hint" role="status">{msg}</span>{/if}
    </div>
  {/if}
{:else}
  <p class="hint">{msg || '…'}</p>
{/if}

<style>
  .g { font-size: .85em; font-weight: 500; color: var(--dim); margin: 1.2em .15em .1em; }
  .g:first-child { margin-top: .1em; }
  .rows { margin: 0 -.8em; } .rows:first-child { margin-top: -.7em; } .rows > :global(.o:first-child) { border-top: 0; } .rows:last-child { margin-bottom: -.8em; } .after { margin-top: .9em; }
  .deep, .sec, .tell { display: block; width: 100%; box-sizing: border-box; text-align: left; background: transparent; border: 0; border-top: 1px solid #1b1b1b; border-radius: 0; padding: .8em; color: #8fd3f5; min-height: 3em; }
  .sec { display: flex; align-items: center; gap: .6em; color: var(--text); font-weight: 600; background: #0b0b0b; }
  .sec small { font-weight: 400; color: var(--dim); } .sec .yes { color: #4ade80; }
  .sec i { margin-left: auto; font-style: normal; color: #8a928f; transition: transform .25s; } .sec .up { transform: rotate(180deg); }
  .tell { font-size: .9em; line-height: 1.5; min-height: 0; }
  .test { padding: .8em; }
  .al { border: 1px solid #ffc93c; border-radius: 12px; margin-bottom: 1em; overflow: hidden; } .al details + details { border-top: 1px solid #3a3115; } .al p { margin: 0 .8em .6em; font-size: .9em; line-height: 1.45; overflow-wrap: anywhere; }
  .al summary { display: flex; align-items: center; gap: .8em; min-height: 44px; padding: .5em .8em; cursor: pointer; } .al summary b { flex: 1; font-weight: 500; } .al summary span { flex: none; color: #ffc93c; font-size: .85em; }
  .save { position: sticky; bottom: calc(var(--dock, 0px) + 8px); z-index: 8; display: flex; align-items: center; gap: .6em; margin-top: .8em; padding: .6em .7em; border: 1px solid #1e9bf0; border-radius: 14px; background: #06202f; }
</style>
