<script>
  // The start-up assistant: the same questions as steps with large tiles, or asked one by one by the robot. Nothing is
  // saved before the end, except the connections, each one once it works.
  import { api, every } from './api.js';
  import { t, i18n, LANGS } from './i18n.svelte.js';
  import { langName } from './names.js';
  import { setAccent, accent } from './colors.js';
  import { unsaved } from './live.svelte.js';
  import Powers from './Powers.svelte';
  import { ROWS, POWERS, isOn } from './styles.js';
  import { GOALS, stepsFor, asked, patchFrom } from './wizard.js';
  import Question from './Question.svelte';
  import WizardPrograms from './WizardPrograms.svelte';
  import WizardServer from './WizardServer.svelte';
  import Harmony from './Harmony.svelte';
  import Flow from './Flow.svelte';
  import Lists from './Lists.svelte';

  let { fresh = false, onclose } = $props();

  // choosing another language reloads the page: the answers wait in the tab
  const KEY = 'ag-wizard';
  const kept = (() => { try { return JSON.parse(sessionStorage.getItem(KEY) ?? 'null'); } catch { return null; } })();
  let a = $state(kept?.a ?? { color: accent() });
  let at = $state(kept?.at ?? 0);
  let robot = $state(kept?.robot ?? false);
  let q = $state(kept?.q ?? 0);
  $effect(() => { try { sessionStorage.setItem(KEY, JSON.stringify({ a, at, robot, q })); } catch { /* private mode */ } });
  const busy = () => true; // the page must not reload itself in the middle of the questions
  $effect(() => { unsaved.add(busy); return () => unsaved.delete(busy); });

  let info = $state(null);
  let machine = $state(null);
  let bench = null; // what the server can do, once measured
  let err = $state('');
  let saving = $state(false);
  let tried = $state(null); // after "try one film": the film to choose
  const load = async () => { try { info = await api('/api/setup'); } catch (e) { err = e.message; } };
  load();

  const steps = $derived(stepsFor(a));
  const step = $derived(steps[Math.min(at, steps.length - 1)]);
  const flat = $derived(steps.flatMap((s) => s.qs.map((x) => ({ ...x, step: s }))));
  const cur = $derived(flat[Math.min(q, flat.length - 1)]);
  const here = $derived(robot ? cur?.step : step);
  const hasArr = $derived(!!(info?.programs?.radarr?.on || info?.programs?.sonarr?.on));

  // the machine is looked at when its step (or the end) is reached: the programs are connected by then
  $effect(() => {
    if (here?.id === 'server') { machine = null; api('/api/setup/machine', 'GET', undefined, 60000).then((m) => (machine = m)).catch((e) => (err = e.message)); }
  });

  const NAMES = { radarr: 'Radarr', sonarr: 'Sonarr', prowlarr: 'Prowlarr', sabnzbd: 'SABnzbd', qbittorrent: 'qBittorrent', tdarr: 'Tdarr', bazarr: 'Bazarr' };
  const three = { en: 'eng', fr: 'fra', es: 'spa', de: 'deu', it: 'ita', pt: 'por', nl: 'nld', pl: 'pol', sv: 'swe', ru: 'rus', ja: 'jpn', zh: 'zho' };
  function answer(x, v) {
    a[x.id] = v;
    if (x.id === 'color') setAccent(v);
    if (x.id === 'goal') { // the goal fills in the rest; each answer can still be changed
      const g = GOALS[v];
      for (const [k, w] of Object.entries(g)) a[k] = Array.isArray(w) ? [...w] : w;
      if (g.langs) a.langs = [...new Set(['original', three[i18n.lang]])];
      if (g.after) a.way = way();
    }
    if (robot && !x.kind) setTimeout(() => ahead(), 220);
  }
  // what it may do: as saved, then as chosen here
  let saved = $state({});
  $effect(() => { api('/api/settings').then((s) => { saved = Object.fromEntries(Object.entries(ROWS).map(([k, f]) => [k, k.split('.').reduce((o, x) => o?.[x], s) ?? f.def])); }).catch(() => {}); });
  const may = $derived({ ...saved, ...(a.may ?? {}) });
  const way = () => {
    const p = info?.programs ?? {};
    return p.sabnzbd?.on && !p.qbittorrent?.on ? 'usenet_only' : p.qbittorrent?.on && !p.sabnzbd?.on ? 'torrent_only' : 'usenet';
  };
  // the programs come after the goal: how to download is suggested again once they are known
  let wayTouched = false;
  $effect(() => { if (fresh && info && a.goal && !wayTouched && GOALS[a.goal]?.after) a.way = way(); });

  const top = () => scrollTo({ top: 0, behavior: 'instant' });
  function ahead() {
    err = '';
    if (robot) { if (q < flat.length - 1) q++; } else if (at < steps.length - 1) { at++; top(); }
  }
  function back() { err = ''; if (robot) q = Math.max(0, q - 1); else { at = Math.max(0, at - 1); top(); } }
  function swap() {
    if (robot) at = Math.max(0, steps.findIndex((s) => s.id === cur.step.id));
    else q = Math.max(0, flat.findIndex((x) => x.step.id === step.id));
    robot = !robot;
  }
  const last = $derived(robot ? q >= flat.length - 1 : at >= steps.length - 1);
  // in the robot's talk, what was asked just before
  const before = $derived(robot ? flat.slice(Math.max(0, q - 3), q) : []);

  function said(x) {
    const v = a[x.id];
    if (x.part === 'lang') return LANGS.find((l) => l[0] === i18n.lang)[1];
    if (x.part === 'programs') return Object.entries(info?.programs ?? {}).filter(([, p]) => p.on).map(([k]) => NAMES[k]).join(', ') || t('None');
    if (x.part === 'server' || x.part === 'harmony' || x.part === 'lists') return 'OK';
    if (x.part === 'may') return a.may ? `${POWERS.slice(1).flatMap((g) => g.items).filter(([k]) => isOn(may, k)).length} / ${POWERS.slice(1).flatMap((g) => g.items).length}` : t('Not changed');
    if (x.part === 'flow') return v ? t('Chosen') : t('Not changed');
    if (v == null) return t('Not changed');
    const one = (k) => (x.kind === 'list' && k !== 'original' ? langName(k) : t(x.opts.find((o) => o[0] === k)?.[1] ?? k));
    return Array.isArray(v) ? v.map(one).join(', ') || t('None') : one(v);
  }
  const recap = $derived(flat.filter((x) => !['hello', 'ready', 'programs', 'harmony', 'lists', 'server'].includes(x.step.id) && (fresh || asked(x, a))));

  async function finish() {
    err = '';
    if (fresh && !a.start) { err = t('Choose how to begin first'); return; }
    if (fresh && a.start !== 'later' && !hasArr) { err = t('Connect Radarr or Sonarr first: they hold the list of your films and series'); return; }
    saving = true;
    try {
      if (fresh && !machine) machine = await api('/api/setup/machine', 'GET', undefined, 60000).catch(() => null);
      const p = patchFrom($state.snapshot(a), machine, fresh, bench);
      if (fresh && info && !info.programs.qbittorrent.on) p.qbittorrent = { url: '' }; // the address every new installation begins with
      await api('/api/settings', 'POST', p);
      for (const [k, l] of Object.entries($state.snapshot(a.flow ?? {}))) for (const [box, v] of Object.entries(l)) await api(`/api/flow/${k}/${box}`, 'POST', v);
      if (fresh && hasArr) {
        await api('/api/scoring/refresh', 'POST', {}).catch(() => {});
        await api('/api/preflight', 'POST', {}).catch(() => {});
        if (a.start === 'all' && a.goal !== 'check') await api('/api/start-search', 'POST', { order: 'worth' });
        await api('/api/scan', 'POST', {});
      }
      dispatchEvent(new Event('ag-settings'));
      if (fresh && a.start === 'try' && a.goal !== 'check') tried = { q: '', items: [], scan: true };
      else close();
    } catch (e) { err = e.message; }
    saving = false;
  }
  function close() {
    try { sessionStorage.removeItem(KEY); } catch { /* ok */ }
    onclose();
  }
  async function later() {
    if (fresh) await api('/api/settings', 'POST', { setup: { done: true } }).catch(() => {});
    close();
  }

  // the try: the library is being read, then one film is chosen
  async function films() {
    try {
      const [s, r] = await Promise.all([api('/api/state'), api('/api/items?' + new URLSearchParams({ app: 'all', filter: 'all', q: tried.q, offset: '0', limit: '12' }))]);
      tried.scan = !!s.scan?.running;
      tried.items = r.items;
    } catch { /* asked again in a moment */ }
  }
  $effect(() => { if (!tried) return; void tried.q; const id = setTimeout(films, 250); return () => clearTimeout(id); });
  $effect(() => { if (tried) return every(films, 5000); });
  async function go(it) {
    try { await api(`/api/items/${encodeURIComponent(it.key)}/search`, 'POST', {}); close(); } catch (e) { err = e.message; }
  }
</script>

{#snippet body(x)}
  {#if x.part === 'lang'}
    <div class="lg">
      {#each LANGS as [code, name]}
        <button class:on={i18n.lang === code} aria-pressed={i18n.lang === code} lang={code} onclick={() => { if (i18n.lang !== code) i18n.lang = code; else if (robot) ahead(); }}>{name}</button>
      {/each}
    </div>
  {:else if x.part === 'programs'}
    <WizardPrograms {info} {fresh} onchange={load} />
    {#if fresh && !hasArr}<div class="bot">{t('Radarr or Sonarr is needed: they hold the list of your files. For the best results: Prowlarr for the searches and SABnzbd for the downloads.')}</div>
    {:else if hasArr}<div class="bot">{t('For more results: two or three good Usenet indexers, one of them made for your language. Twenty slow ones add nothing.')}</div>{/if}
  {:else if x.part === 'harmony'}
    <Harmony one />
  {:else if x.part === 'flow'}
    <Flow held={a.flow ?? {}} onheld={(v) => (a.flow = v)} cleaned={a.clean ?? null} anime={a.anime ? a.anime === 'yes' : null} />
  {:else if x.part === 'lists'}
    <Lists />
  {:else if x.part === 'may'}
    <Powers vals={may} put={(k, v) => (a.may = { ...(a.may ?? {}), [k]: v })} skip="films" />
  {:else if x.part === 'server'}
    <WizardServer m={machine} onmeasured={(b) => (bench = b)} />
  {:else}
    {#if !(x.fresh && !fresh)}<Question q={x} value={a[x.id]} onpick={(v) => { if (x.id === 'way') wayTouched = true; answer(x, v); }} />{/if}
  {/if}
{/snippet}

{#snippet list()}
  <div class="rc">
    {#each recap as x (x.id)}<div><span>{t(x.title)}</span><b>{said(x)}</b></div>{:else}<p class="hint">{t('Nothing was changed.')}</p>{/each}
  </div>
{/snippet}

<section class="w" style="--c:{here?.c ?? '#5eead4'}">
  {#if tried}
    <h2>{t('Which film shall we try?')}</h2>
    <p class="hint">{tried.scan ? t('Your library is being read: the films appear little by little.') : t('Audiograft looks for a better version, builds it, then asks you before replacing anything.')}</p>
    <input placeholder={t('Search')} bind:value={tried.q} />
    <div class="tr">{#each tried.items as it (it.key)}<button onclick={() => go(it)}>{it.title}</button>{/each}</div>
    <div class="nav"><button onclick={close}>{t('Later')}</button></div>
  {:else}
    <div class="hd">
      <span class="hint">{robot ? q + 1 : at + 1} / {robot ? flat.length : steps.length}</span>
      <button class="mini" onclick={swap}>{robot ? t('Show the steps') : t('Ask me the questions')}</button>
      <button class="mini" onclick={later}>{fresh ? t('Later') : t('Close')}</button>
    </div>
    <div class="bar" aria-hidden="true">{#each steps as s, i}<i style="background:{i <= steps.findIndex((z) => z.id === here.id) ? s.c : '#20262a'}"></i>{/each}</div>

    {#if robot}
      <div class="talk" aria-live="polite">
        {#each before as x (x.id)}<p class="ask old">{t(x.ask)}</p><p class="me">{said(x)}</p>{/each}
        {#key cur.id}<p class="ask now">{cur.fresh && !fresh ? t('Here is what will change.') : t(cur.ask)}{#if cur.tip && !(cur.fresh && !fresh)}<small>{t(cur.tip)}</small>{/if}</p>{/key}
        {#if cur.step.id === 'ready'}{@render list()}{/if}
        <div class="ans">{@render body(cur)}</div>
      </div>
    {:else}
      <h2>{t(step.title)}</h2>
      {#if !fresh && at === 0}<div class="bot">{t('Audiograft already works here: what you do not answer stays as it is, and nothing is saved before the last step.')}</div>{/if}
      {#if step.id === 'ready'}{@render list()}{/if}
      {#each step.qs as x (x.id)}
        <div class="q">
          {#if step.qs.length > 1 || step.id === 'ready'}{#if !(x.fresh && !fresh)}<h3>{t(x.title)}</h3>{/if}{/if}
          {@render body(x)}
          {#if x.tip && !(x.fresh && !fresh)}<div class="bot">{t(x.tip)}</div>{/if}
        </div>
      {/each}
    {/if}
    {#if err}<p class="bad" role="alert">{err}</p>{/if}
    <div class="nav">
      <button onclick={back} disabled={robot ? q === 0 : at === 0}>{t('Back')}</button>
      {#if last}<button class="primary" onclick={finish} disabled={saving}>{saving ? '…' : fresh ? t('Finish') : t('Save the changes')}</button>
      {:else}<button class="primary" onclick={ahead}>{t('Next')}</button>{/if}
    </div>
  {/if}
</section>

<style>
  .w { max-width: 980px; margin: 0 auto; border: 1px solid #1f1f1f; border-radius: 14px; padding: 1.1em 1.3em 1.3em; background: #000; }
  .hd { display: flex; align-items: center; gap: .5em; }
  .hd .hint { margin: 0 auto 0 0; }
  .mini { font-size: .85em; }
  .bar { display: flex; gap: 4px; margin: .7em 0 1.1em; }
  .bar i { flex: 1; height: 6px; border-radius: 3px; }
  h2 { color: var(--c); margin: .2em 0 .5em; }
  h3 { font-size: .9em; font-weight: 500; color: var(--dim); margin: 0 0 .5em; }
  .q { margin: 0 0 1.3em; }
  .lg { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 140px), 1fr)); gap: .55em; }
  .lg button { background: #000; border-color: #2b3338; min-height: 44px; text-align: left; }
  .lg button.on { border-color: var(--c); box-shadow: inset 0 0 0 1px var(--c); color: var(--c); }
  .bot { border: 1px solid #2f5a54; color: var(--gold2); border-radius: 10px; padding: .55em .8em; margin-top: .7em; font-size: .92em; }
  .rc { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 330px), 1fr)); gap: 0 1.6em; margin-bottom: 1.2em; }
  .rc div { display: flex; justify-content: space-between; gap: 1em; border-bottom: 1px solid #1b2023; padding: .5em 0; }
  .rc span { color: var(--dim); } .rc b { font-weight: 500; text-align: right; }
  .nav { display: flex; justify-content: space-between; margin-top: 1.2em; }
  .nav button { min-height: 44px; padding-inline: 1.3em; }
  .talk { display: flex; flex-direction: column; gap: .6em; }
  .talk p { margin: 0; border-radius: 12px; padding: .6em .9em; max-width: 85%; }
  .ask { border: 1px solid #2f5a54; align-self: flex-start; }
  .ask small { display: block; color: var(--dim); margin-top: .3em; }
  .old { color: var(--dim); border-color: #1f2f2c; }
  .now { border-color: var(--c); font-size: 1.08em; animation: in .3s; }
  .me { background: #1c2a3a; color: #cfe3f7; align-self: flex-end; }
  .ans { margin-top: .5em; }
  .tr { display: grid; gap: .4em; margin-top: .8em; }
  .tr button { text-align: left; background: #000; min-height: 44px; }
  @keyframes in { from { opacity: 0; transform: translateY(6px); } to { opacity: 1; transform: none; } }
  :global(html:not(.mv)) .now { animation: none; }
  @media (max-width: 700px) { .w { padding: .9em .8em 1em; } }
</style>
