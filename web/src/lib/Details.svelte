<script>
  import { t } from './i18n.svelte.js';
  import ScoreExplain from './ScoreExplain.svelte';
  import FileTools from './FileTools.svelte';
  import SyncView from './SyncView.svelte';

  let { item } = $props();
  let showNames = $state(false);
  let showScore = $state(false);
  let showSync = $state(false);

  const STEPS = ['Looking', 'Choice', 'Download', 'Merge', 'Check'];
  let at = $derived(item.job?.stepIndex ?? -1);
  const tone = { refused: 'bad', kept: 'ok', audio: 'add' };
  const words = { refused: 'Video refused', kept: 'Video kept', audio: 'Audio taken' };
</script>

<div class="det">
  <FileTools {item} />
  {#if item.arr_score != null}
    <button class="link scorebtn" onclick={() => (showScore = !showScore)}>{t('Radarr score')}: <b>{item.arr_score}</b> ▾</button>
    {#if showScore}<ScoreExplain {item} />{/if}
  {/if}
  <button class="link scorebtn" onclick={() => (showSync = !showSync)}>{t('Synchronisation')} ▾</button>
  {#if showSync}<SyncView {item} />{/if}
  {#if item.job}
    <div class="tl">
      {#each STEPS as s, i}
        <div class:done={i < at} class:now={i === at}>{t(s)}</div>
      {/each}
    </div>
  {/if}

  {#if item.job?.versions?.length}
    <div class="lab">{t('Why this choice')}</div>
    {#each item.job.versions as v}
      <div class="v">
        <div>
          <span>{v.short}</span>
          {#if showNames}<div class="name">{v.name}</div>{/if}
        </div>
        <span class="pill {tone[v.verdict]}">{t(words[v.verdict] ?? v.verdict)}</span>
      </div>
    {/each}
    <button class="link" onclick={() => (showNames = !showNames)}>{showNames ? t('Hide full names') : t('Show full names')}</button>
  {:else}
    <p class="hint">{item.path}</p>
  {/if}

  {#if item.job?.attempts > 1}
    <div class="v"><span>{t('Attempts')}</span><span class="pill bad">{item.job.attempts} — {item.job.lastError ?? ''}</span></div>
  {/if}
</div>

<style>
  .det { border-top: 1px solid var(--line); padding: .7em .9em; background: #12100b; border-radius: 0 0 12px 12px; }
  .tl { display: flex; gap: .3em; margin-bottom: .8em; }
  .tl div { flex: 1; font-size: .72em; text-align: center; padding: .25em 0; border-radius: 6px; background: #1e1b13; color: #6b6656; border: 1px solid var(--line); }
  .tl .done { background: #12200f; color: #9be0a0; border-color: #2e5a31; }
  .tl .now { color: var(--gold2); border-color: var(--gold); }
  .lab { font-size: .72em; color: var(--dim); margin-bottom: .3em; }
  .v { display: flex; justify-content: space-between; align-items: center; gap: .6em; padding: .4em 0; border-bottom: 1px solid var(--line); }
  .name { font-size: .78em; color: var(--dim); word-break: break-all; }
  .pill { font-size: .78em; padding: .05em .6em; border-radius: 99px; border: 1px solid; white-space: nowrap; }
  .pill.bad { color: var(--bad); border-color: #7a2f28; background: #2a1411; }
  .pill.ok { color: #9be0a0; border-color: #2e5a31; background: #12200f; }
  .pill.add { color: var(--gold2); border-color: var(--gold); background: #241d0c; }
  .link { all: unset; cursor: pointer; font-size: .78em; color: #7fb9b0; text-decoration: underline; margin-top: .5em; display: inline-block; }
</style>
