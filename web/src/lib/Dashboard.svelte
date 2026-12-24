<script>
  import { codecName } from './names.js';
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';

  let { app = 'radarr' } = $props();
  let stats = $state(null);

  $effect(() => {
    app;
    api('/api/stats?app=' + app).then((s) => (stats = s)).catch(() => {});
  });

  const R = 44, C = 2 * Math.PI * R;
  const CODEC_COLORS = { av1: 'var(--v-av1)', hevc: 'var(--v-hevc)', h265: 'var(--v-hevc)', h264: 'var(--v-h264)' };
  // turns {a: n, b: m} into ring segments: [{key, color, dash, offset}]
  function segments(parts, colors, total) {
    let acc = 0;
    return parts.filter(([, n]) => n > 0 && total > 0).map(([key, n]) => {
      const len = (n / total) * C;
      const seg = { key, color: colors[key] ?? '#444', dash: `${len} ${C - len}`, offset: -acc };
      acc += len;
      return seg;
    });
  }
  let codecSegs = $derived(stats ? segments(Object.entries(stats.codecs), CODEC_COLORS, stats.total) : []);
  const STATUS_COLORS = { analysed: 'var(--c-done)', error: 'var(--c-err)', new: '#333' };
  const NAMES = { analysed: 'Read files', error: 'Unreadable', new: 'Waiting to be read' };
  let statusSegs = $derived(stats ? segments(Object.entries(stats.status), STATUS_COLORS, stats.total) : []);
</script>

{#if stats && stats.total > 0}
  <div class="grid">
    {#each [[t('Codecs'), codecSegs, CODEC_COLORS], [t('Progress'), statusSegs, STATUS_COLORS]] as [name, segs, colors]}
      <div class="ring">
        <svg width="120" height="120" viewBox="0 0 130 130" role="img" aria-label={name}>
          <circle cx="65" cy="65" r={R} fill="none" stroke="#1a1a1a" stroke-width="16" />
          {#each segs as s (s.key)}
            <circle cx="65" cy="65" r={R} fill="none" stroke={s.color} stroke-width="16" stroke-dasharray={s.dash}
              stroke-dashoffset={s.offset} transform="rotate(-90 65 65)" />
          {/each}
          <text x="65" y="69" text-anchor="middle" fill="#eee" font-size="12">{name}</text>
        </svg>
        <div class="legend">
          {#each segs as s (s.key)}<span><i style="background:{s.color}"></i>{NAMES[s.key] ? t(NAMES[s.key]) : codecName(s.key)}</span>{/each}
        </div>
      </div>
    {/each}
  </div>
{/if}

<style>
  .grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: .8em; margin-bottom: 1em; }
  .ring { text-align: center; }
  .legend { display: flex; gap: .8em; justify-content: center; flex-wrap: wrap; font-size: .8em; color: var(--dim); }
  .legend i { display: inline-block; width: .6em; height: .6em; border-radius: 50%; margin-right: .3em; }
</style>
