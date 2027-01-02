<script>
  // The computers that do the work: this one and those that help it. Who does what is decided by the server; here one sees
  // it, gives the computers a name, says what each may lend, and gets the text that installs another one.
  import { slide } from 'svelte/transition';
  import { api, every } from './api.js';
  import { t, colon, dec, unit } from './i18n.svelte.js';
  import { mbps } from './names.js';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';

  const CPU = '#ff5c9e', GPU = '#c084fc', NET = '#2dd4bf', DOWN = '#6bd06b', LIB = '#ffc93c';
  const RES = { cpu: ['Processor', CPU, 'cpu'], gpu: ['Graphics chip', GPU, 'photo'], net: ['Network', NET, 'world'], down: ['Downloads', DOWN, 'folder-down'], lib: ['Library', LIB, 'movie'] };
  // run: the name the server gives to this step when it can go to another computer; here: why it never does
  const GROUPS = [
    { id: 'get', name: 'Download', c: '#2dd4bf', icon: 'download', steps: [
      { name: 'Download it', uses: ['net', 'down'], tell: 'Done by your download programs. To download on two computers, add a second program in “Connected programs”.' },
      { name: 'Repair and unpack', uses: ['cpu', 'down'], tell: 'Done by your download programs.' },
      { name: 'Read what it holds', uses: ['down'] },
      { name: 'Compare the sound', uses: ['cpu', 'down', 'lib'], run: 'align' },
      { name: 'Compare the picture', uses: ['cpu', 'down', 'lib'] }] },
    { id: 'asm', name: 'Assembly', c: '#c084fc', icon: 'stack-2', steps: [
      { name: 'Put the tracks together', uses: ['net', 'down', 'lib'], run: 'glue' },
      { name: 'Chapters and subtitles', uses: ['cpu'] },
      { name: 'Put the file in its place', uses: ['lib'], run: 'place', tell: 'Always by the main Audiograft: it alone replaces a film and tells Radarr and Sonarr.' }] },
    { id: 'chk', name: 'Checks', c: '#ff9d4a', icon: 'shield-check', steps: [
      { name: 'Same copy, bit for bit', uses: ['cpu', 'down', 'lib'], run: 'proof' },
      { name: 'The sound is in time', uses: ['cpu', 'lib'], run: 'aligned' },
      { name: 'Listen to the added sound', uses: ['cpu', 'lib'], run: 'sound' },
      { name: 'The whole picture', uses: ['gpu', 'lib'], run: 'video' },
      { name: 'The whole picture, without a chip (AV1)', uses: ['cpu', 'lib'], run: 'slow' }] },
  ];
  const ELSEWHERE = ['align', 'glue', 'proof', 'aligned', 'sound', 'video', 'slow'];
  const POOL = [[1, 'One at a time', 'Best for hard disks: they are fast with one film, slow with several.'], [2, 'Two', ''], [3, 'Three', ''], [0, 'No limit', 'For a library on SSD.']];

  let d = $state(null);
  let err = $state('');
  let open = $state({}); // computers and groups unfolded
  let names = $state({}); // what is being typed
  let adding = $state(false);
  let rec = $state(null);
  let copied = $state(false);
  const dur = () => ({ duration: moves() ? 240 : 0 });
  async function load() { try { d = await api('/api/farm'); err = ''; } catch (e) { err = e.message; } }
  $effect(() => { load(); return every(load, 2000); });
  async function post(body) { try { d = await api('/api/farm', 'POST', body); err = ''; } catch (e) { err = e.message; } }
  const pref = (m, k, v) => post({ name: m.name, pref: { ...m.pref, [k]: v } });
  function rename(m) {
    const v = names[m.name];
    delete names[m.name];
    if (v != null && v.trim() !== m.label) post({ name: m.name, pref: { ...m.pref, label: v } });
  }
  async function forget(m) { try { await api('/api/farm/' + encodeURIComponent(m.name), 'DELETE'); await load(); } catch (e) { err = e.message; } }

  const labelOf = (w) => d.machines.find((m) => m.name === w)?.label ?? w;
  const now = (s) => (s.run ? d.runs.filter((r) => r.name === s.run && !r.wait) : []);
  const waits = (s) => (s.run ? d.runs.filter((r) => r.name === s.run && r.wait).length : 0);
  const does = (m) => d.runs.filter((r) => r.where === m.name && !r.wait);
  const stepName = (r) => GROUPS.flatMap((g) => g.steps).find((s) => s.run === r.name)?.name ?? '';
  const pct = (v) => Math.round(v) + '\u00a0%';
  const chipOf = (m) => m.info.chips?.find((c) => c.ok) ?? m.info.chips?.[0];
  const how = (m) => (!m.online ? ['bad', t('does not answer')] : m.old ? ['mid', t('is getting the new version')] : m.main ? ['ok', t('main')] : ['ok', t('connected')]);
  const PH = ['node-1', '/mnt/…', '192.168.1.10', 'films'];
  const SECRET = 'YOUR_PASSWORD'; // typed by the person on the other computer, never here
  const KINDS = [['nfs', 'Network share (NFS)', 'The simplest between servers such as TrueNAS: no password.'], ['smb', 'Network share (SMB)', 'The sharing of Windows, with a user name and a password.'], ['local', 'Folder of the new computer', 'The files are on the new computer itself.']];
  const WHY = { denied: 'access refused', missing: 'this folder is not there', other: 'this folder is there, but it does not hold the same files' };

  // ---- another computer
  async function begin() {
    adding = !adding;
    if (adding && !rec) {
      try {
        const r = await api('/api/farm/recipe');
        rec = { ...r, name: '', chip: true, mounts: r.mounts.map((m) => ({ ...m, kind: m.kind || 'nfs', share: m.share ?? '', user: '', server: m.server || location.hostname })) };
      } catch (e) { err = e.message; }
    }
  }
  let newName = $derived(rec?.name.trim() || PH[0]);
  let empty = $derived(rec?.mounts.some((m) => (m.kind === 'smb' ? !m.server.trim() || !m.share.trim() || !m.user.trim() : !m.folder.trim() || (m.kind === 'nfs' && !m.server.trim()))));
  let since = $state(0); // when the text was copied: from then on the new computer is waited for
  let come = $derived(rec && d?.machines.find((m) => !m.main && m.online && m.name === newName));
  let late = $derived(!!d && since > 0 && Date.now() - since > 120000); // (d changes every two seconds)
  // ($ starts a variable in these files: it is written twice)
  const q = (s) => JSON.stringify(String(s ?? '')).replaceAll('$', '$$$$');
  let yaml = $derived.by(() => {
    if (!rec) return '';
    const root = rec.user[0] === 0;
    const l = ['services:', '  audiograft-node:', '    image: ghcr.io/flipou83/audiograft:latest', '    container_name: audiograft-node', '    command: node', '    restart: unless-stopped', '    cpu_shares: 256'];
    if (!root) l.push(`    user: "${rec.user[0]}:${rec.user[1]}"`);
    l.push('    environment:', `      AUDIOGRAFT_URL: ${q(rec.url)}`, `      AUDIOGRAFT_CODE: ${q(rec.code)}`, `      NODE_NAME: ${q(newName)}`, '      AUDIOGRAFT_CONFIG_DIR: /tmp/audiograft');
    if (rec.chip) { l.push('    devices:', '      - /dev/dri:/dev/dri'); if (!root) l.push('    group_add:', '      - "44"', '      - "107"'); }
    l.push('    volumes:');
    const ro = (m) => m.what === 'downloads';
    rec.mounts.forEach((m, i) => l.push('      - ' + q(`${m.kind === 'local' ? m.folder.trim() : 'films' + (i + 1)}:${m.path}${ro(m) ? ':ro' : ''}`)));
    const far = rec.mounts.map((m, i) => [m, i]).filter(([m]) => m.kind !== 'local');
    if (far.length) l.push('', 'volumes:');
    for (const [m, i] of far) {
      const smb = m.kind === 'smb', at = m.server.trim();
      const o = smb ? `addr=${at},username=${m.user.trim()},password=${SECRET},vers=3.0,iocharset=utf8,uid=${rec.user[0]},gid=${rec.user[1]},file_mode=0664,dir_mode=0775` : `addr=${at},nfsvers=4`;
      l.push(`  films${i + 1}:`, '    driver: local', '    driver_opts:', `      type: ${smb ? 'cifs' : 'nfs'}`, `      o: ${q(`${o},${ro(m) ? 'ro' : 'rw'}`)}`,
        `      device: ${q(smb ? `//${at}/${m.share.trim().replace(/^[\\/]+/, '').replaceAll('\\', '/')}` : ':' + m.folder.trim())}`);
    }
    return l.join('\n') + '\n';
  });
  let text = $state();
  async function copy() {
    try { await navigator.clipboard.writeText(yaml); } catch { // (a page without https has no clipboard)
      const r = document.createRange(); r.selectNodeContents(text);
      const s = getSelection(); s.removeAllRanges(); s.addRange(r); document.execCommand('copy'); s.removeAllRanges();
    }
    since = Date.now(); copied = true; setTimeout(() => (copied = false), 2500);
  }
</script>

{#snippet ring(v, c, word, on = true)}
  <span class="r" style="--c:{on ? c : '#555'}"><svg viewBox="0 0 48 48" aria-hidden="true"><circle cx="24" cy="24" r="20" />{#if on && v > 0.5}<circle class="on" cx="24" cy="24" r="20" pathLength="100" stroke-dasharray="{Math.min(100, v)} 100" transform="rotate(-90 24 24)" />{/if}<text x="24" y="27.6">{word}</text></svg></span>
{/snippet}
{#snippet chips(uses)}<span class="us">{#each uses as u}<i style="--c:{RES[u][1]}" title={t(RES[u][0])}><Icon name={RES[u][2]} size="1.15em" /><span class="sr">{t(RES[u][0])}</span></i>{/each}</span>{/snippet}

{#if err}<p class="bad">{err}</p>{/if}
{#if d}
  <div class="top"><h3>{t('Computers')}</h3><span class="tag">{t('Automatic sharing')}</span></div>
  <p class="hint">{t('Each piece of work goes to the computer with the most processor left. If one goes away, its work is done again here.')}</p>
  {#each d.machines as m (m.name)}
    {@const [cl, word] = how(m)}
    {@const chip = chipOf(m)}
    {@const on = m.online && !m.old}
    <section class="c" class:off={!m.online}>
      <button class="h" aria-expanded={!!open['m' + m.name]} onclick={() => (open['m' + m.name] = !open['m' + m.name])}>
        <span class="nm"><b>{m.label}</b><small>{m.addr ? m.addr + ' · ' : ''}<em class={cl}>{word}</em></small></span>
        {#if on}<span class="rs">
          <span>{@render ring(m.load.cpu, CPU, 'CPU')}<small>{pct(m.load.cpu)}</small></span>
          <span>{@render ring(m.load.gpu, GPU, 'GPU', !!chip?.ok && (m.main || m.pref.chip))}<small>{chip?.ok && (m.main || m.pref.chip) ? pct(m.load.gpu) : '–'}</small></span>
          <span>{@render ring(m.load.net / 100, NET, 'NET')}<small>{mbps(Math.round(m.load.net))}</small></span></span>{/if}
        <span class="cv" class:up={open['m' + m.name]} aria-hidden="true">▾</span>
      </button>
      {#if on}
        <div class="do">{#each does(m) as r (r.id)}<div><b>{t(stepName(r))}</b><span>{r.pause ? t('paused: somebody is watching') : pct(r.pct)}</span><small title={r.file}>{r.file}</small></div>{:else}<div class="dim">{t('Nothing for now')}</div>{/each}</div>
      {/if}
      {#if open['m' + m.name]}
        <div class="in" transition:slide={dur()}>
          <label class="field"><span>{t('Name')}</span><input maxlength="40" value={names[m.name] ?? m.label} oninput={(e) => (names[m.name] = e.currentTarget.value)} onblur={() => rename(m)} onkeydown={(e) => e.key === 'Enter' && e.currentTarget.blur()} /></label>
          <div class="kv"><span>{t('Processor')}</span><b>{m.info.model ? m.info.model + ' · ' : ''}{m.info.cores} {t('core|cores', m.info.cores)}</b></div>
          <div class="kv"><span>{t('Graphics chip')}</span><b>{chip ? (chip.ok ? chip.name + ' ' + (chip.model ?? '') : t('does not work')) : t('none')}</b></div>
          {#if m.load.mem_total}<div class="kv"><span>{t('Memory')}</span><b>{dec(m.load.mem_used, 1)} / {dec(m.load.mem_total, 0)} {unit('GB')}</b></div>{/if}
          {#each m.roots ?? [] as r}
            <div class="kv"><span>{t(r.what === 'downloads' ? 'Downloads' : 'Library')}<small>{r.path}</small></span><b class:bad={!r.seen || (r.what === 'library' && !r.write)} class:ok={r.seen && (r.write || r.what === 'downloads')}>{!r.seen ? t(WHY[r.why] ?? 'this folder is not there') : r.write ? t('reads and writes') : t('reads only')}</b></div>
          {/each}
          {#if (m.roots ?? []).some((r) => r.why === 'denied')}<p class="warn">{t('The folder is there, but its server refuses to open it. On the server that shares it, look at the permissions of the dataset, then, for NFS, at the Maproot User of the share (Advanced Options).')}</p>{/if}
          {#if !m.main}
            {#if m.online && !m.old && !m.proofs}<p class="warn">{t('Its tools are not the same version as here: it compares and checks, but does not assemble.')}</p>{/if}
            <label class="sw"><span><b>{t('Use its processor')}</b><small>{t('Always with a low priority: the other programs of this computer go first.')}</small></span><input type="checkbox" role="switch" checked={m.pref.cpu} onchange={(e) => pref(m, 'cpu', e.currentTarget.checked)} /></label>
            <label class="sw"><span><b>{t('Use its graphics chip')}</b><small>{t('To read whole films, new ones first, then those of the library.')}</small></span><input type="checkbox" role="switch" checked={m.pref.chip} onchange={(e) => pref(m, 'chip', e.currentTarget.checked)} /></label>
            {#if m.pref.chip}<label class="sw"><span><b>{t('Stop the chip while somebody is watching')}</b><small>{t('It pauses at once. After 10 minutes, the film is given to another computer.')}</small></span><input type="checkbox" role="switch" checked={m.pref.yield} onchange={(e) => pref(m, 'yield', e.currentTarget.checked)} /></label>
              {#if m.pref.yield && !d.player}<p class="warn">{t('The chip waits: Audiograft cannot know whether somebody is watching. Connect Jellyfin, Emby or Plex in “Connected programs”.')}</p>{:else if m.pref.yield && d.watching}<p class="warn">{t('Somebody is watching something now: the chip is left alone.')}</p>{/if}{/if}
            {#if !m.online}<button class="del" onclick={() => forget(m)}>{t('Take out')}</button>{/if}
          {/if}
        </div>
      {/if}
    </section>
  {/each}
  <button class="add" aria-expanded={adding} onclick={begin}>+ {t('Create the YAML of a new computer (node)')}</button>
  {#if adding && rec}
    <div class="new" transition:slide={dur()}>
      <h4>{t('YAML generator for a node')}</h4>
      <p class="hint">{t('This page only writes a text: nothing is saved here, and filling in the fields adds nothing. Fill them in, copy the text, and paste it on the new computer. It adds itself above once the text runs there.')}</p>
      <label class="field"><span>{t('Name of the new computer')}</span><input bind:value={rec.name} placeholder={PH[0]} maxlength="40" /></label>
      <p class="hint">{t('The name it will have on this page. It can be changed later.')}</p>
      <label class="field"><span>{t('Address of the main Audiograft')}</span><input bind:value={rec.url} autocapitalize="off" autocorrect="off" spellcheck="false" /></label>
      <p class="hint">{t('The one you are looking at now, not the new computer: it is there that the new one asks for work. Choose its address on your home network.')}</p>
      {#if !/^http:\/\/[\d.]+:\d+\/?$/.test(rec.url.trim())}<p class="warn">{t('This address goes through the Internet or a proxy. The one of your home network is safer, for example http://192.168.1.19:8201')}</p>{/if}
      <label class="sw"><span><b>{t('Use its graphics chip')}</b><small>{t('Gives it access to its graphics chip (/dev/dri). Uncheck it when it has none.')}</small></span><input type="checkbox" role="switch" bind:checked={rec.chip} /></label>
      {#each rec.mounts as m}
        <h5>{t(m.what === 'downloads' ? 'Downloads' : 'Library')} <small>{m.path}</small></h5>
        <p class="hint">{t(m.what === 'downloads' ? 'Where your download programs put the files. Reading is enough.' : 'Where your films and series are. The new computer must be able to write there.')}</p>
        <div class="ch">{#each KINDS as [k, name, tell]}<button class:on={m.kind === k} aria-pressed={m.kind === k} onclick={() => (m.kind = k)}><b>{t(name)}</b><small>{t(tell)}</small></button>{/each}</div>
        {#if m.kind !== 'local'}<label class="field"><span>{t('Address of the server that holds it')}</span><input bind:value={m.server} placeholder={PH[2]} autocapitalize="off" spellcheck="false" /></label>
          <p class="hint">{t('The IP address of the server that holds this folder, for example 192.168.1.10.')}</p>{/if}
        {#if m.kind === 'smb'}
          <label class="field"><span>{t('Name of the SMB share')}</span><input bind:value={m.share} placeholder={PH[3]} autocapitalize="off" autocorrect="off" spellcheck="false" /></label>
          <p class="hint">{t('As it is written in the SMB shares of that server. For a subfolder: share/folder.')}</p>
          <label class="field"><span>{t('SMB user')}</span><input bind:value={m.user} autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" /></label>
          <p class="hint">{t('A user of that server who may open this share. The password is never asked here: on the new computer, replace {p} in the text.').replace('{p}', SECRET)}</p>
        {:else}
          <label class="field"><span>{t(m.kind === 'nfs' ? 'Folder on that server' : 'Path on the new computer')}</span><input bind:value={m.folder} placeholder={PH[1]} autocapitalize="off" autocorrect="off" spellcheck="false" /></label>
          <p class="hint">{t(m.kind === 'nfs' ? 'The full path, as it is written in the NFS shares of that server.' : 'The full path of this folder on the new computer.')}</p>
        {/if}
      {/each}
      <ol><li>{t('Share these folders with that computer, by NFS or SMB: reading is enough for the downloads, the library must be writable.')}</li><li>{t('In TrueNAS: Apps, Discover Apps, ⋮, Install via YAML. Paste this text.')}</li><li>{t('It appears above within a minute, with its check-up. Later versions install themselves.')}</li></ol>
      {#if empty}<p class="warn">{t('Some fields are empty: the text will not work yet.')}</p>{/if}
      <pre bind:this={text}>{yaml}</pre>
      <button class="primary" onclick={copy}><Icon name="copy" size="1.1em" /> {copied ? t('Copied') : t('Copy the text')}</button>
      {#if come}<p class="ok" role="status">✓ {t('“{n}” is connected.').replace('{n}', come.label)}</p>{:else if since}<p class="warn" role="status">{t('Waiting for “{n}”… It appears here by itself once the text runs on it.').replace('{n}', newName)}</p>{#if late}<p class="bad">{t('Still nothing after 2 minutes: check on the new computer that AUDIOGRAFT_URL is the address of this Audiograft, and look at what its application says (Logs).')}</p>{/if}{/if}
      <p class="hint">{t('The code inside is a secret: whoever has it can read and write your films through Audiograft.')}</p>
    </div>
  {/if}

  <h3>{t('Big copies on the same disks')}</h3>
  <p class="hint">{t('How many films may be copied or compared at the same time on the disks of the library, all computers together. The video checks read slowly and do not count.')}{#if d.turns}<br /><b>{d.turns} {t('in the queue')}</b>{/if}</p>
  <div class="ch four" role="group" aria-label={t('Big copies on the same disks')}>{#each POOL as [n, name, tell]}<button class:on={d.pool === n} aria-pressed={d.pool === n} onclick={() => post({ pool: n })}><b>{t(name)}</b>{#if tell}<small>{t(tell)}</small>{/if}</button>{/each}</div>

  <h3>{t('The steps')}</h3>
  {#each GROUPS as g (g.id)}
    {@const at = g.steps.flatMap(now)}
    <section class="c gr" style="--c:{g.c}">
      <button class="h" aria-expanded={!!open[g.id]} onclick={() => (open[g.id] = !open[g.id])}>
        <Icon name={g.icon} size="1.5em" /><span class="nm"><b>{t(g.name)}</b><small>{at.length ? t('Now') + colon + [...new Set(at.map((r) => labelOf(r.where)))].join(', ') : t('{n} steps').replace('{n}', g.steps.length)}</small></span>
        {@render chips([...new Set(g.steps.flatMap((s) => s.uses))])}
        <span class="cv" class:up={open[g.id]} aria-hidden="true">▾</span>
      </button>
      {#if open[g.id]}
        <div class="in" transition:slide={dur()}>
          {#each g.steps as s}
            {@const l = now(s)}
            <div class="s"><span class="nm"><b>{t(s.name)}</b><small>{ELSEWHERE.includes(s.run) ? t('Any computer') : t('This computer only')}{#if l.length} · <em class="ok">{t('Now')}{colon}{[...new Set(l.map((r) => labelOf(r.where)))].join(', ')}</em>{/if}{#if waits(s)} · {waits(s)} {t('in the queue')}{/if}</small>{#if s.tell}<small>{t(s.tell)}</small>{/if}</span>{@render chips(s.uses)}</div>
          {/each}
        </div>
      {/if}
    </section>
  {/each}
  <div class="lg">{#each Object.values(RES) as [name, c, icon]}<span style="--c:{c}"><Icon name={icon} size="1.15em" /> {t(name)}</span>{/each}</div>
{:else if !err}<p class="hint">…</p>{/if}

<style>
  h3 { margin: 1.3em 0 .3em; font-size: 1.05em; font-weight: 600; } .top { display: flex; align-items: center; gap: .7em; } .top h3 { margin: .3em 0; }
  .tag { border: 1px solid #4ade80; color: #4ade80; border-radius: 99px; padding: .1em .8em; font-size: .78em; }
  .hint { margin: .2em 0 .6em; } .warn { color: #fcd34d; font-size: .86em; margin: .4em 0; line-height: 1.45; }
  .c { border: 1px solid #262626; border-radius: 14px; background: #000; margin: .55em 0; overflow: hidden; } .c.off { opacity: .75; }
  .gr { border-color: color-mix(in srgb, var(--c) 55%, #000); } .gr .h { color: var(--c); } .gr .h b { color: var(--text); }
  .h { width: 100%; display: flex; align-items: center; gap: .7em; background: transparent; border: 0; border-radius: 0; text-align: left; padding: .65em .8em; min-height: 62px; }
  .nm { flex: 1; min-width: 0; } .nm b { font-weight: 600; overflow-wrap: anywhere; }
  small { display: block; color: var(--dim); font-size: .8em; font-weight: 400; line-height: 1.4; }
  em { font-style: normal; } em.ok, .ok { color: #4ade80; } em.bad, b.bad { color: var(--bad); } em.mid { color: #fcd34d; }
  .rs { display: flex; gap: .45em; flex: none; } .rs > span { text-align: center; min-width: 42px; } .rs small { color: var(--text); font-size: .68em; white-space: nowrap; font-variant-numeric: tabular-nums; }
  .r { display: block; width: 38px; height: 38px; margin: 0 auto 2px; } .r svg { width: 100%; height: 100%; display: block; }
  circle { fill: none; stroke: #1f1f1f; stroke-width: 4; } .on { stroke: var(--c); stroke-linecap: round; transition: stroke-dasharray .8s ease; } text { fill: var(--c); font-size: 12px; font-weight: 700; text-anchor: middle; font-family: inherit; }
  .cv { flex: none; color: #8a928f; transition: transform .2s; } .cv.up { transform: rotate(180deg); }
  .do { border-top: 1px solid #1b1b1b; padding: .45em .8em; font-size: .84em; } .do div { display: flex; flex-wrap: wrap; gap: 0 .35em; padding: .12em 0; color: var(--dim); min-width: 0; overflow-wrap: anywhere; } .do b { color: var(--text); font-weight: 500; } .do span { margin-left: auto; padding-left: .5em; color: var(--text); white-space: nowrap; }
  .do small { flex: 1 0 100%; width: 100%; font-size: .9em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .in { border-top: 1px solid #1b1b1b; padding: .5em .8em .8em; background: #070707; }
  .kv { display: flex; justify-content: space-between; gap: 1em; padding: .35em 0; font-size: .9em; } .kv > span { color: var(--dim); flex: none; max-width: 55%; overflow-wrap: anywhere; } .kv b { font-weight: 500; text-align: right; }
  .sw { display: flex; align-items: center; gap: .8em; min-height: 48px; padding: .3em 0; cursor: pointer; } .sw span { flex: 1; } .sw b { font-weight: 500; } .sw input { width: 24px; height: 24px; flex: none; accent-color: #c084fc; }
  .s { display: flex; align-items: center; gap: .8em; padding: .55em 0; border-top: 1px solid #1b1b1b; } .s:first-child { border-top: 0; } .s b { font-weight: 500; }
  .us { display: flex; gap: .3em; flex: none; } .us i { color: var(--c); display: grid; place-items: center; width: 1.75em; height: 1.75em; border: 1px solid color-mix(in srgb, var(--c) 50%, #000); border-radius: 8px; }
  .gr > .h .us i { border: 0; width: 1.3em; }
  .sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  .lg { display: flex; flex-wrap: wrap; gap: .4em 1em; font-size: .8em; color: var(--dim); margin: .7em 0; } .lg span { display: inline-flex; align-items: center; gap: .35em; } .lg :global(.ico) { color: var(--c); }
  .ch { display: grid; gap: .4em; grid-template-columns: repeat(auto-fit, minmax(min(100%, 140px), 1fr)); } .ch button { background: #000; border-color: #2b3338; padding: .55em .8em; text-align: left; } .ch .on { border-color: #ffc93c; color: #ffc93c; }
  .add { display: block; width: 100%; margin: .6em 0; border: 1.5px dashed #8fd3f5; background: transparent; color: #8fd3f5; border-radius: 12px; min-height: 48px; }
  .new { border: 1px solid #25333b; border-radius: 14px; padding: .7em .8em; } h5 { margin: .9em 0 .4em; font-size: .92em; font-weight: 600; } h5 small { display: inline; }
  h4 { margin: .2em 0 .3em; font-size: 1.05em; font-weight: 600; } .new .field { margin-bottom: 0; } .new .field + .hint { margin: .3em 0 .9em; font-size: .84em; line-height: 1.45; } .new .ch { margin-bottom: .7em; } .new .ch b { font-weight: 500; }
  pre { background: #0b0b0b; border: 1px solid #222; border-radius: 10px; padding: .8em; overflow-x: auto; font-size: .76em; line-height: 1.5; user-select: all; max-width: 100%; } ol { padding-left: 1.3em; font-size: .88em; line-height: 1.5; color: var(--dim); }
  .del { color: var(--bad); border-color: #4a2323; background: transparent; margin-top: .5em; }
  @media (max-width: 430px) { .h { gap: .5em; padding-inline: .65em; } .rs { gap: .2em; } .rs > span { min-width: 39px; } }
</style>
