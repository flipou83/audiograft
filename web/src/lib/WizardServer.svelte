<script>
  // What the assistant sees of the machine: the graphics chip is tried for real, not guessed.
  import { t, dec, unit } from './i18n.svelte.js';
  let { m = null } = $props();
  const gb = (x) => (x >= 1000 ? dec(x / 1024, 1) + ' ' + unit('TB') : Math.round(x) + ' ' + unit('GB'));
  const chip = $derived(m?.gpus?.find((g) => g.ok));
</script>

{#if !m}
  <p class="hint">{t('Looking at your server...')}</p>
{:else}
  <div class="l">
    {#each m.gpus as g}
      <div><span>{t('Graphics chip')} {g.name}{#if g.why}<small>{g.why}</small>{/if}</span><em class={g.ok ? 'g' : 'r'}>{g.ok ? t('works') : t('does not work')}</em></div>
    {:else}
      <div><span>{t('Graphics chip')}</span><em>{t('none seen')}</em></div>
    {/each}
    <div><span>{t('Processor')}</span><em class="b">{m.cores} {t('cores')}</em></div>
    {#if m.mem_gb}<div><span>{t('Memory')}</span><em class="b">{gb(m.mem_gb)}</em></div>{/if}
    {#if m.free_gb != null}<div><span>{t('Download drive')}</span><em class={m.free_gb < (m.keep_gb ?? 0) ? 'r' : 'g'}>{gb(m.free_gb)} {t('free of')} {gb(m.total_gb)}</em></div>{/if}
    {#each m.paths ?? [] as p}
      <div><span>{p.what}<small>{p.path}{p.error ? p.error : ''}</small></span><em class={p.ok ? 'g' : 'r'}>{p.ok ? t('visible') : t('not visible')}</em></div>
    {/each}
  </div>
  <div class="bot">{chip ? t('The graphics chip will check the HEVC and H.264 films. AV1 goes through the processor: slower, one at a time.') : t('Without a graphics chip the processor checks the films: it works, more slowly. In Docker, the chip must be given to the container (/dev/dri).')}</div>
  {#if (m.paths ?? []).some((p) => !p.ok)}<div class="bot warn">{t('A folder is not visible: in Docker, give Audiograft the same folders, at the same place, as Radarr and Sonarr.')}</div>{/if}
{/if}

<style>
  .l { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 330px), 1fr)); gap: .5em; }
  .l > div { display: flex; justify-content: space-between; align-items: center; gap: .7em; border: 1px solid #2b3338; border-radius: 10px; padding: .6em .8em; min-width: 0; }
  small { display: block; color: var(--dim); font-size: .82em; overflow-wrap: anywhere; }
  em { font-style: normal; font-size: .82em; border-radius: 99px; padding: .15em .7em; background: #2b3338; color: #cbd5d1; white-space: nowrap; }
  .g { background: #86efac; color: #000; } .b { background: #7dd3fc; color: #000; } .r { background: #fca5a5; color: #000; }
  .bot { border: 1px solid #2f5a54; color: var(--gold2); border-radius: 10px; padding: .55em .8em; margin-top: .7em; font-size: .92em; }
  .bot.warn { border-color: #854f0b; color: var(--warn); }
</style>
