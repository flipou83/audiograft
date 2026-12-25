<script>
  import { t, colon } from './i18n.svelte.js';
  import ScoreExplain from './ScoreExplain.svelte';
  import FileTools from './FileTools.svelte';
  import SyncView from './SyncView.svelte';

  let { item } = $props();
  let showScore = $state(false);
  let showSync = $state(false);
</script>

<div class="det">
  <FileTools {item} />
  {#if item.arr_score != null}
    <button class="link scorebtn" onclick={() => (showScore = !showScore)}>{t(item.app === 'sonarr' ? 'Sonarr score' : 'Radarr score')}{colon}<b>{item.arr_score}</b> ▾</button>
    {#if showScore}<ScoreExplain {item} />{/if}
  {/if}
  <button class="link scorebtn" onclick={() => (showSync = !showSync)}>{t('Synchronisation')} ▾</button>
  {#if showSync}<SyncView {item} />{/if}
  <p class="hint">{item.path}</p>
</div>

<style>
  .det { border-top: 1px solid var(--line); padding: .7em .9em; background: #12100b; border-radius: 0 0 12px 12px; }
  .link { all: unset; cursor: pointer; font-size: .78em; color: #7fb9b0; text-decoration: underline; margin-top: .5em; display: inline-block; }
</style>
