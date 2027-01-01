<script>
  // The download programs, one block for the torrents and one for Usenet, each with as many programs as wanted. The one at
  // the top receives the next download.
  import { slide } from 'svelte/transition';
  import { api } from './api.js';
  import { t, colon, dec, unit, locale } from './i18n.svelte.js';
  import { fromMBs } from './names.js';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';

  let { found = [], onchange = () => {} } = $props();
  const BLOCKS = [['torrent', 'Torrents', '#a5b4fc', 'download'], ['usenet', 'Usenet', '#86efac', 'cloud-download']];
  const SHARE = [['auto', 'Audiograft decides', 'The most reliable and the fastest goes first. A test of speed and each finished download tell it which one.'],
    ['order', 'My order', 'The first one receives everything. The next one only helps when it does not answer.'],
    ['share', 'In turn', 'Each new download goes to the one that has the fewest.']];
  let d = $state(null);
  let live = $state({});
  let seen = $state([]);
  let gear = $state('');
  let menu = $state('');
  let open = $state(''); // the program whose boxes are shown ("new:torrent" = one being added)
  let f = $state({});
  let msg = $state('');
  let busy = $state(false);
  let silent = $state(false); // it does not answer: saved all the same when asked twice
  let err = $state('');

  const n = (v) => (v ?? 0).toLocaleString(locale());
  const gb = (x) => (x >= 1024 ? dec(x / 1024, 1) + ' ' + unit('TB') : Math.round(x) + ' ' + unit('GB'));
  const dur = () => ({ duration: moves() ? 240 : 0 });
  async function load() {
    try { d = await api('/api/downloaders'); err = ''; } catch (e) { err = e.message; return; }
    api('/api/downloaders/live', 'GET', undefined, 60000).then((r) => (live = r)).catch(() => {});
    api('/api/downloaders/seen', 'GET', undefined, 60000).then((r) => (seen = r)).catch(() => {});
  }
  load();
  $effect(() => {
    if (!d?.trial?.on) return;
    const id = setInterval(async () => { try { d = await api('/api/downloaders'); } catch { /* the next one */ } }, 3000);
    return () => clearInterval(id);
  });
  async function changed() { await load(); onchange(); dispatchEvent(new Event('ag-settings')); }

  const fill = (x) => ({ id: x.id ?? '', kind: x.kind, name: x.id || x.from ? x.name : '', url: x.url ?? '', username: x.username ?? '', password: '', api_key: '', category: x.category ?? 'audiograft', save_path: x.save_path ?? '', rest: !!x.rest, key: !!x.key });
  function edit(x) { open = open === x.id ? '' : x.id; f = fill(x); msg = ''; silent = false; }
  function add(g, x) { menu = ''; open = 'new:' + g; f = fill({ url: found.find((s) => s.svc === x.kind)?.url, ...x }); msg = ''; silent = false; }
  async function send(test) {
    busy = true; msg = t('Testing...');
    try {
      const r = await api('/api/downloaders', 'POST', { ...f, test, anyway: !test && silent }, 60000);
      msg = (r.ok ? '✓ ' : '✗ ') + r.message;
      silent = !r.ok && !!r.silent;
      if (r.ok && !test) { open = ''; await changed(); }
    } catch (e) { msg = '✗ ' + e.message; }
    busy = false;
  }
  async function drop(x) {
    if (!confirm(x.held ? t('It still has downloads for Audiograft: they would be started again elsewhere. “It finishes its own” lets it end them first. Take it out anyway?') : t('Take it out of Audiograft? Nothing is deleted in the program itself.'))) return;
    try { await api('/api/downloaders/' + x.id, 'DELETE'); open = ''; await changed(); } catch (e) { msg = '✗ ' + e.message; }
  }
  const set = async (k, v) => { try { await api('/api/settings', 'POST', { download: { [k]: v } }); await load(); } catch (e) { err = e.message; } };
  function move(g, i, by) {
    const ids = d[g].list.map((x) => x.id);
    [ids[i], ids[i + by]] = [ids[i + by], ids[i]];
    set(g + '_order', ids);
  }
  async function trial() {
    try { const r = await api('/api/downloaders/trial', 'POST', {}); if (!r.ok) err = r.message; await load(); } catch (e) { err = e.message; }
  }
  const how = (x) => (live[x.id]?.error ? ['bad', t('does not answer')] : live[x.id]?.network === false ? ['bad', t('no Internet')] : x.rest ? ['rest', t('finishes its own')] : live[x.id] ? ['ok', t('connected')] : ['', '…']);
  const KEYS = { sabnzbd: 'Config > General' };
  const HOLD = { qbittorrent: 'http://192.168.1.20:8080', transmission: 'http://192.168.1.20:9091', deluge: 'http://192.168.1.20:8112', rtorrent: 'scgi://192.168.1.20:5000', sabnzbd: 'http://192.168.1.20:8080', nzbget: 'http://192.168.1.20:6789' };
  const nameOf = (g, k) => d[g].kinds.find((x) => x.kind === k)?.name ?? k;
</script>

{#snippet boxes(g, x)}
  <form class="f" transition:slide={dur()} onsubmit={(e) => { e.preventDefault(); send(false); }}>
    {#if x}
      {@const l = live[x.id]}
      {#if l?.error}<p class="bad">{l.error}</p>{/if}
      {#if l && !l.error}
        <div class="m">
          {#if l.speed != null}<div><b>{fromMBs(l.speed)}</b>{t('at this moment')}</div>{/if}
          <div><b>{n(l.now?.length)}</b>{t('in progress', l.now?.length ?? 0)}</div>
          {#if l.finished != null}<div><b>{n(l.finished)}</b>{t('finished', l.finished)}</div>{/if}
          {#if l.free_gb != null}<div><b>{gb(l.free_gb)}</b>{t('free')}</div>{/if}
          {#if x.mbs}<div><b>{fromMBs(x.mbs)}</b>{t('usual speed')}</div>{/if}
          {#if x.trial}<div><b>{x.trial > 0 ? fromMBs(x.trial) : '0'}</b>{t('in the speed test')}</div>{/if}
          {#if x.good + x.bad >= 1}<div><b>{Math.round((100 * x.good) / (x.good + x.bad))} %</b>{t('of its downloads succeed')}</div>{/if}
        </div>
        <p class="hint">{[l.version, l.folder, ...(l.news ?? [])].filter(Boolean).join(' · ')}</p>
      {/if}
      <label class="sw"><span><b>{t('It finishes its own')}</b><small>{t('It receives nothing new, but ends what it has.')}</small></span><input type="checkbox" role="switch" bind:checked={f.rest} /></label>
    {/if}
    <label class="field"><span>{t('Address (with the port)')}</span><input bind:value={f.url} placeholder={HOLD[f.kind]} autocapitalize="off" autocorrect="off" spellcheck="false" /></label>
    {#if f.kind === 'sabnzbd'}
      <label class="field"><span>{t('API key')} — SABnzbd{colon}{t(KEYS.sabnzbd)}</span><input type="password" autocomplete="off" placeholder={f.key ? '********' : ''} bind:value={f.api_key} /></label>
    {:else}
      {#if f.kind !== 'deluge'}<label class="field"><span>{t('User name')}</span><input bind:value={f.username} autocapitalize="off" autocorrect="off" spellcheck="false" /></label>{/if}
      <label class="field"><span>{t('Password')}</span><input type="password" autocomplete="off" placeholder={f.key ? '********' : ''} bind:value={f.password} /></label>
    {/if}
    <label class="field"><span>{t('Name')}</span><input bind:value={f.name} placeholder={nameOf(g, f.kind)} /></label>
    <details><summary>{t('More options')}</summary>
      <label class="field"><span>{t('Category')}</span><input bind:value={f.category} autocapitalize="off" spellcheck="false" /></label>
      {#if g === 'torrent'}<label class="field"><span>{t('Download folder (as this program sees it)')}</span><input bind:value={f.save_path} autocapitalize="off" spellcheck="false" /></label>{/if}
      <p class="hint">{t('A category of its own: Audiograft empties it once the files are used.')}</p>
    </details>
    {#if msg}<p class:ok={msg.startsWith('✓')} class:bad={msg.startsWith('✗')} role="status">{msg}</p>{/if}
    <div class="row">
      <button class="primary" disabled={busy}>{silent ? t('Save anyway') : t('Save')}</button>
      <button type="button" disabled={busy} onclick={() => send(true)}>{t('Test')}</button>
      <button type="button" onclick={() => (open = '')}>{t('Cancel')}</button>
      {#if x}<button type="button" class="del" onclick={() => drop(x)}>{t('Take out')}</button>{/if}
    </div>
  </form>
{/snippet}

{#if err}<p class="bad">{err}</p>{/if}
{#if d}
  {#each BLOCKS as [g, title, c, icon]}
    {@const list = d[g].list}
    {@const other = seen.filter((x) => d[g].kinds.some((k) => k.kind === x.kind))}
    <section class="b" style="--c:{c}">
      <header>
        <Icon name={icon} size="1.5em" />
        <h4>{title}</h4>
        <span class="un">{list.length > 1 ? t(SHARE.find((x) => x[0] === d[g].share)?.[1] ?? SHARE[0][1]) : ''}</span>
        <button class="gr" class:on={gear === g} aria-expanded={gear === g} aria-label={t('Options of this block')} onclick={() => (gear = gear === g ? '' : g)}><Icon name="settings" size="1.3em" /></button>
      </header>
      {#if gear === g}
        <div class="g" transition:slide={dur()}>
          <h5>{t('Who receives the next download?')}</h5>
          <div class="ch" role="group" aria-label={t('Who receives the next download?')}>
            {#each SHARE as [k, name, tell]}<button class:on={d[g].share === k} aria-pressed={d[g].share === k} onclick={() => set(g + '_share', k)}><b>{t(name)}</b><small>{t(tell)}</small></button>{/each}
          </div>
          {#if g === 'torrent'}
            <h5>{t('Speed test')}</h5>
            <p class="hint">{t('Each program downloads the same free torrent (Debian) for a minute or two, one after the other. It is deleted right after.')}</p>
            <div class="row"><button disabled={d.trial.on || !list.length} onclick={trial}>{d.trial.on ? t('Testing...') + ' ' + (list.find((x) => x.id === d.trial.now)?.name ?? '') : t('Test them now')}</button></div>
            {#if d.trial.error}<p class="bad">{d.trial.error}</p>{/if}
            <label class="sw"><span><b>{t('Again every month')}</b><small>{t('Only when Audiograft decides the order, and when there are at least two.')}</small></span><input type="checkbox" role="switch" checked={d.trials} onchange={(e) => set('trials', e.currentTarget.checked)} /></label>
          {/if}
        </div>
      {/if}
      {#each list as x, i (x.id)}
        {@const [cl, word] = how(x)}
        <div class="p" class:op={open === x.id}>
          <div class="l">
            <button class="h" aria-expanded={open === x.id} onclick={() => edit(x)}>
              <i class="no" class:rest={x.rest}>{x.rest ? '–' : i + 1}</i>
              <span class="nm"><b>{x.name}</b><small>{nameOf(g, x.kind)} · {x.url.replace(/^https?:\/\//, '')}</small></span>
              <em class={cl}>{word}</em>
            </button>
            {#if d[g].share === 'order' && list.length > 1}
              <span class="mv"><button disabled={i === 0} aria-label={t('Move up')} onclick={() => move(g, i, -1)}>▲</button><button disabled={i === list.length - 1} aria-label={t('Move down')} onclick={() => move(g, i, 1)}>▼</button></span>
            {/if}
          </div>
          {#if open === x.id}{@render boxes(g, x)}{/if}
        </div>
      {:else}<p class="hint none">{t('None yet.')}</p>{/each}
      {#each other as x}
        {#if open !== 'new:' + g || f.url !== x.url}
          <div class="p seen"><span class="nm"><b>{x.name}</b><small>{nameOf(g, x.kind)} · {x.url.replace(/^https?:\/\//, '')}<br />{t('used by')} {x.from.join(', ')}</small></span><button onclick={() => add(g, x)}>{t('Add')}</button></div>
        {/if}
      {/each}
      {#if open === 'new:' + g}
        <div class="p op"><div class="nw"><b>{t('New')}{colon}{nameOf(g, f.kind)}</b></div>{@render boxes(g, null)}</div>
      {:else}
        <button class="add" aria-expanded={menu === g} onclick={() => (menu = menu === g ? '' : g)}>+ {t(g === 'torrent' ? 'Add a torrent program' : 'Add a Usenet program')}</button>
        {#if menu === g}<div class="kinds" transition:slide={dur()}>{#each d[g].kinds as k}<button onclick={() => add(g, { kind: k.kind })}>{k.name}</button>{/each}</div>{/if}
      {/if}
    </section>
  {/each}
{:else if !err}<p class="hint">…</p>{/if}

<style>
  .b { border: 1px solid color-mix(in srgb, var(--c) 55%, #000); border-radius: 14px; margin: .7em 0; overflow: hidden; background: #000; }
  header { display: flex; align-items: center; gap: .6em; padding: .35em .4em .35em .8em; color: var(--c); }
  h4 { margin: 0; font-size: 1.05em; font-weight: 600; color: var(--text); } .un { flex: 1; min-width: 0; color: var(--dim); font-size: .82em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .gr { width: 46px; height: 46px; display: grid; place-items: center; background: transparent; border: 0; color: #8a928f; } .gr.on { color: var(--c); }
  .g { border-top: 1px solid #1b1b1b; background: #0b0b0b; padding: .2em .8em .8em; } h5 { margin: .8em 0 .4em; font-size: .88em; font-weight: 500; color: var(--dim); }
  .ch { display: grid; gap: .4em; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); }
  .ch button { text-align: left; background: #000; border-color: #2b3338; padding: .6em .8em; } .ch .on { border-color: var(--c); } .ch .on b { color: var(--c); }
  small { display: block; color: var(--dim); font-size: .82em; font-weight: 400; line-height: 1.4; }
  .p { border-top: 1px solid #1b1b1b; } .p.op { background: #070707; }
  .l { display: flex; align-items: center; } .h { flex: 1; min-width: 0; display: flex; align-items: center; gap: .75em; background: transparent; border: 0; border-radius: 0; padding: .6em .8em; text-align: left; min-height: 58px; }
  .no { flex: none; width: 1.9em; height: 1.9em; display: grid; place-items: center; border-radius: 99px; font-style: normal; font-size: .9em; font-weight: 600; border: 1.5px solid var(--c); color: var(--c); } .no.rest { border-color: #3a3a3a; color: #8a928f; }
  .nm { flex: 1; min-width: 0; } .nm b { font-weight: 600; } .nm small, .nm b { overflow-wrap: anywhere; }
  em { flex: none; max-width: 42%; font-style: normal; font-size: .82em; text-align: right; color: var(--dim); } em.ok { color: #4ade80; } em.bad { color: var(--bad); } em.rest { color: #fcd34d; }
  .mv { display: flex; flex: none; } .mv button { width: 42px; min-height: 44px; padding: 0; background: transparent; border: 0; color: var(--c); }
  .f { padding: 0 .8em .9em; } .nw { padding: .8em .8em 0; }
  .m { display: grid; grid-template-columns: repeat(auto-fit, minmax(104px, 1fr)); gap: .45em; margin: .2em 0 .5em; } .m div { border: 1px solid #222; border-radius: 10px; padding: .45em .6em; font-size: .78em; color: var(--dim); } .m b { display: block; font-size: 1.35em; font-weight: 600; color: var(--c); white-space: nowrap; }
  .f .hint { overflow-wrap: anywhere; }
  .sw { display: flex; align-items: center; gap: .8em; min-height: 48px; padding: .3em 0; cursor: pointer; } .sw span { flex: 1; } .sw b { font-weight: 500; } .sw input { width: 24px; height: 24px; flex: none; accent-color: var(--c); }
  details { margin: .3em 0 .6em; } summary { color: #8fd3f5; cursor: pointer; }
  .del { margin-left: auto; color: var(--bad); border-color: #4a2323; background: transparent; }
  .add { display: block; width: calc(100% - 1.6em); margin: .7em .8em .8em; border: 1.5px dashed color-mix(in srgb, var(--c) 60%, #000); background: transparent; color: var(--c); border-radius: 12px; min-height: 48px; }
  .kinds { display: flex; flex-wrap: wrap; gap: .5em; padding: 0 .8em .9em; } .kinds button { border-radius: 99px; background: #000; border-color: var(--c); padding-inline: 1.1em; }
  .seen { display: flex; align-items: center; gap: .8em; padding: .6em .8em; } .seen button { flex: none; color: var(--c); border-color: var(--c); background: transparent; }
  .none { padding: 0 .8em; }
</style>
