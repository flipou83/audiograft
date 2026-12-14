<script>
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';

  let lines = $state([]);

  $effect(() => {
    const load = () => api('/api/logs').then((l) => (lines = l)).catch(() => {});
    load();
    const id = setInterval(load, 4000);
    return () => clearInterval(id);
  });

  const when = (ts) => new Date(ts * 1000).toLocaleTimeString();
</script>

<div class="card">
  <h2>{t('Activity')}</h2>
  {#if lines.length === 0}<p class="hint">{t('Nothing here yet.')}</p>{/if}
  {#each lines as l}
    <div class="line {l.level}"><span class="hint">{when(l.ts)}</span> {l.msg}</div>
  {/each}
</div>

<style>
  .line { padding: .25em 0; border-bottom: 1px solid var(--line); }
  .line.warning { color: var(--warn); }
  .line.error { color: var(--bad); }
</style>
