<script>
  // The state of the machine, always at the top: processor, network, free space, graphics chip; and what the work is
  // waiting for. Touch it for the details.
  import { api, every } from './api.js';
  import { t, dec, unit } from './i18n.svelte.js';
  import { mbps, size } from './names.js';

  let s = $state(null);
  let open = $state(false);
  async function load() {
    if (document.hidden) return;
    try { s = await api('/api/server'); } catch { /* the header says it when the server does not answer */ }
  }
  $effect(() => { load(); const soon = setTimeout(load, 2500); const stop = every(load, 5000); return () => { clearTimeout(soon); stop(); }; });

  const tone = (p) => (p == null ? '#444' : p >= 90 ? 'var(--c-err)' : p >= 70 ? 'var(--c-ready)' : 'var(--c-done)');
  const pct = (p) => (p == null ? '–' : Math.round(p) + '\u00a0%');
  let disk = $derived(s?.disk);
  let used = $derived(disk ? 100 - (disk.free_gb / disk.total_gb) * 100 : null);
  let lib = $derived(s?.lib_read == null ? null : s.lib_read + (s.lib_write ?? 0));
  let blocks = $derived(s?.blocks ?? []);
  let steps = $derived(s?.steps ?? []);
</script>

{#if s}
  <section class="sb" aria-label={t('State of the server')}>
    <button class="row" aria-expanded={open} onclick={() => (open = !open)}>
      <span class="m" style="--c:{tone(s.cpu)}"><small>{t('Processor')}</small><b>{pct(s.cpu)}</b><i><u style="width:{s.cpu ?? 0}%"></u></i></span>
      <span class="m" style="--c:var(--c-dl)" title={t('What SABnzbd receives from the Internet')}><small>{t('Internet')}</small><b>{s.down == null ? '–' : mbps(s.down)}</b><i><u style="width:{Math.min(100, (s.down ?? 0) / (s.down_max || 3000) * 100)}%"></u></i></span>
      {#if lib != null}<span class="m" style="--c:var(--c-prep)" title={t('Films read and written on your other servers, without the Internet')}><small>{t('Home network')}</small><b>{mbps(lib)}</b><i><u style="width:{Math.min(100, lib / (s.lib_max || 10000) * 100)}%"></u></i></span>{/if}
      <span class="m" style="--c:{disk?.low ? 'var(--c-err)' : tone(used)}"><small>{t('Free space')}</small><b>{disk ? size(disk.free_gb * 1.073741824e9) : '–'}</b><i><u style="width:{used ?? 0}%"></u></i></span>
      <span class="m" style="--c:var(--c-asm)"><small>{t('Graphics chip')}</small><b>{s.gpu_on ? pct(s.gpu) : t('not used')}</b><i><u style="width:{s.gpu ?? 0}%"></u></i></span>
    </button>
    <button class="why" onclick={() => (open = !open)}>
      {#if blocks.length}<span class="tag {blocks[0].level}">{blocks[0].level === 'bad' ? t('Blocked') : t('Slowed down')}</span> <span>{open ? '' : blocks[0].text}{!open && blocks.length > 1 ? ' · ' + t('and {n} other cause|and {n} other causes', blocks.length - 1).replace('{n}', blocks.length - 1) : ''}</span>
      {:else}<span class="tag ok">{t('Nothing is blocking')}</span>{/if}
      <span class="ch" class:up={open}>▾</span>
    </button>
    {#if open}
      <div class="more">
        {#each blocks as b}<div class="bl {b.level}"><b>{b.text}</b>{#if b.tip}<div class="hint">{b.tip}</div>{/if}</div>{/each}
        {#if steps.length}
          <div class="lab">{t('Files being assembled')}</div>
          <div class="st">{#each steps as x}<span class:w={x.wait}><b>{x.n}</b> {t(x.name)}</span>{/each}</div>
        {/if}
        <div class="lab">{t('Details')}</div>
        <div class="kv"><span data-why="cpu" role="button" tabindex="0">{t('Processor')}</span><b>{pct(s.cpu)} · {s.cores} {t('core|cores', s.cores)}</b></div>
        <div class="kv"><span>{t('Time lost waiting for the disks')}</span><b>{pct(s.iowait)}</b></div>
        <div class="kv"><span>{t('Memory')}</span><b>{dec(s.mem_used, 1)} / {dec(s.mem_total, 0)} {unit('GB')}</b></div>
        <div class="kv"><span>{t('SABnzbd receives')}</span><b>{s.down == null ? '–' : mbps(s.down)}</b></div>
        {#if s.lib_read != null}<div class="kv"><span data-why="net" role="button" tabindex="0">{t('Library over the network')}</span><b>↓ {mbps(s.lib_read)} · ↑ {mbps(s.lib_write)}</b></div>{/if}
        {#if disk}<div class="kv"><span data-why="disk" role="button" tabindex="0">{t('Download drive')}</span><b>{t('{a} GB free of {b}, limit {c}').replace('{a}', Math.round(disk.free_gb)).replace('{b}', Math.round(disk.total_gb)).replace('{c}', Math.round(disk.keep_gb))}</b></div>{/if}
        <div class="kv"><span data-why="check" role="button" tabindex="0">{t('Video check')}</span><b>{s.check.busy ? s.check.title + ' · ' + Math.round(s.check.pct) + ' %' + (s.check.fps ? ` · ${Math.round(s.check.fps)} ${t('frames/s')} (${dec(s.check.speed, 1)}×)` : '') + (s.check.gpu ? ' · ' + t('Graphics chip') : ' · ' + t('Processor')) : t('Idle')}{s.check.waiting ? ` · ${s.check.waiting} ${t('in the queue')}` : ''}</b></div>
      </div>
    {/if}
  </section>
{/if}

<style>
  .sb { border: 1px solid #1f1f1f; border-radius: 14px; background: #000; padding: .55em .8em; margin-bottom: 1em; }
  button { all: unset; box-sizing: border-box; cursor: pointer; width: 100%; }
  button:focus-visible { outline: 2px solid var(--gold); outline-offset: 2px; border-radius: 8px; }
  .row { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 1.2em; }
  .m { display: grid; grid-template-columns: 1fr auto; align-items: baseline; gap: .1em .5em; min-width: 0; }
  .m small { color: var(--dim); font-size: .78em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .m b { font-size: .95em; font-variant-numeric: tabular-nums; white-space: nowrap; }
  .m i { grid-column: 1 / -1; height: 5px; border-radius: 99px; background: #161616; overflow: hidden; }
  .m u { display: block; height: 100%; background: var(--c); border-radius: 99px; transition: width .8s ease; }
  .why { display: flex; align-items: center; gap: .6em; margin-top: .6em; font-size: .88em; min-width: 0; }
  .why > span:nth-child(2):not(.ch) { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .tag { color: #000; font-weight: 600; font-size: .85em; padding: .1em .75em; border-radius: 99px; background: var(--c-done); white-space: nowrap; }
  .tag.wait { background: var(--c-ready); } .tag.bad { background: var(--c-err); }
  .ch { margin-left: auto; color: var(--dim); transition: transform .15s; } .ch.up { transform: rotate(180deg); }
  .more { border-top: 1px solid #1a1a1a; margin-top: .6em; padding-top: .6em; }
  .bl { border-left: 3px solid var(--c-ready); padding: .1em 0 .1em .7em; margin-bottom: .6em; font-size: .9em; } .bl.bad { border-color: var(--c-err); }
  .lab { font-size: .75em; color: var(--dim); text-transform: uppercase; letter-spacing: .04em; margin: .6em 0 .3em; }
  .st { display: flex; flex-wrap: wrap; gap: .4em; }
  .st span { border: 1px solid var(--c-asm); border-radius: 99px; padding: .1em .8em; font-size: .85em; } .st .w { border-color: var(--c-ready); }
  .kv { display: flex; justify-content: space-between; gap: 1em; font-size: .88em; padding: .2em 0; } .kv span { color: var(--dim); } .kv b { font-weight: 500; text-align: right; overflow-wrap: anywhere; }
  @media (max-width: 600px) { .m { gap: .1em .3em; } .m small { font-size: .74em; } .m b { font-size: .88em; } .row { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: .6em 1em; } .why > span:nth-child(2):not(.ch) { white-space: normal; } }
</style>
