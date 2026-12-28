<script>
  // The treatment of the files: boxes tied one after the other, one line for the films, one for the series, one for the
  // anime (when the person watches some). Touching a box unfolds it. Each change is saved at once, except in the
  // assistant (held): there the answers wait for the last step.
  import { slide } from 'svelte/transition';
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import { langName } from './names.js';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';

  let { held = null, onheld = null, cleaned = null, anime = null } = $props();
  let d = $state(null);
  let kind = $state('movies');
  let open = $state('');
  let err = $state('');
  let saved = $state(false);
  let adding = $state('');
  let line = 0; // the answers come back in the order they were sent

  const load = async () => {
    try {
      const r = await api('/api/flow');
      for (const k of ['movies', 'series', 'anime']) {
        const f = r[k + '_flow'];
        if (cleaned) { // what the goal chosen in the assistant already said
          f.talk.on = cleaned.includes('commentary'); f.subs.on = cleaned.includes('subs'); f.clean.on = cleaned.includes('posters');
          if (f.clean.on) Object.assign(f.clean, { posters: true, fonts: false, title: false, tags: false });
        }
        Object.assign(f, held?.[k] ?? {});
      }
      d = r;
    } catch (e) { err = e.message; }
  };
  load();
  $effect(() => {
    if (held) return;
    const again = () => { if (!line) load(); };
    addEventListener('ag-settings', again);
    return () => removeEventListener('ag-settings', again);
  });

  const kinds = $derived([['movies', 'Movies'], ['series', 'Series'], ...((anime ?? d?.anime) ? [['anime', 'Anime']] : [])]);
  const at = $derived(kinds.some((k) => k[0] === kind) ? kind : 'movies');
  const f = $derived(d?.[at + '_flow']);
  const BOXES = [['audio', 'volume', 'Audio', '#5aa9ff'], ['talk', 'message-off', 'Commentaries of the director', '#ff9ed2'], ['subs', 'badge-cc', 'Subtitles', '#ffd24d'], ['clean', 'wash', 'Cleaning of the file', '#7fd9ff']];
  const SORTS = [['sdh', 'For the hard of hearing (SDH)', 'They also write the noises: [door slams]'], ['forced', 'Forced', 'Only the passages in another language'], ['images', 'Made of images (PGS)', 'Copied from the disc: heavier, sometimes badly read']];
  const DIRT = [['posters', 'Stuck posters', 'Pictures hidden in the file'], ['fonts', 'Useless fonts', 'Left behind without a subtitle that needs them'], ['title', 'Hidden title', 'Often the name of the site that made the file'], ['tags', 'Hidden labels', 'Notes left by the programs that made the file']];
  const ORDER = [['language', 'By language'], ['quality', 'By quality'], ['file', 'Do not change']];
  const FIRST = [['first', 'The first one'], ['file', 'Do not change']];
  const NAMES = [['standard', 'Language and format'], ['file', 'Do not change']];
  const MORE = ['fra', 'eng', 'spa', 'deu', 'ita', 'por', 'nld', 'pol', 'swe', 'rus', 'jpn', 'zho', 'kor', 'ara', 'hin'];

  function name(code, l = []) {
    if (code === 'original') return t('Original language');
    if (code === 'fra-qc') return t('French (Québec)');
    if (code === 'fra' && l.some((x) => x.code === 'fra-qc')) return t('French (France)');
    return langName(code) || code;
  }

  async function keep(box) {
    const v = $state.snapshot(f[box]);
    if (held) { onheld({ ...held, [at]: { ...held[at], [box]: v } }); return; }
    line++;
    err = '';
    try { await api(`/api/flow/${at}/${box}`, 'POST', v); saved = true; setTimeout(() => (saved = false), 1500); } catch (e) { err = e.message; }
    line--;
    if (!line) dispatchEvent(new Event('ag-settings'));
  }
  function turn(box) { f[box].on = !f[box].on; if (box === 'clean' && f.clean.on) for (const [k] of DIRT) f.clean[k] = true; // all of it, and one unticks what should stay
    open = f[box].on && box !== 'talk' ? box : open === box ? '' : open; keep(box); }
  function touch(box) { if (box === 'talk') turn(box); else if (!f[box].on) turn(box); else open = open === box ? '' : box; }
  function up(box, i) { const l = f[box].langs; [l[i - 1], l[i]] = [l[i], l[i - 1]]; keep(box); }
  function set(box, k, v) { f[box][k] = v; keep(box); }

  const example = $derived.by(() => {
    if (!f) return [];
    const on = f.audio.langs.filter((x) => x.on), named = on.filter((x) => x.code !== 'original');
    const l = (named.length ? named : on).slice(0, 3);
    const out = l.flatMap((x, i) => [[x.code, i, 'Dolby TrueHD Atmos 7.1', 2], [x.code, i, 'Dolby Digital Plus 5.1', 1]]);
    if (f.audio.order === 'quality') out.sort((a, b) => b[3] - a[3] || a[1] - b[1]);
    return out;
  });
  const sum = (b) => {
    const x = f[b];
    if (b === 'talk') return x.on ? t('taken out of the file') : t('stay in the file');
    if (!x.on) return t('Off: nothing is touched');
    if (b === 'clean') return `${DIRT.filter(([k]) => x[k]).length} ${t('thing taken out|things taken out', DIRT.filter(([k]) => x[k]).length)}`;
    return x.langs.filter((l) => l.on).map((l) => name(l.code, x.langs)).join(', ');
  };
</script>

{#snippet yx(on, go, label)}<button class="k" class:y={on} class:x={!on} aria-pressed={on} aria-label="{label} : {on ? t('Stays') : t('Taken out')}" onclick={go}>{on ? '✓' : '✕'}</button>{/snippet}
{#snippet langs(b)}
  {#each f[b].langs as l, i (l.code)}
    <div class="r"><span class:off={!l.on}>{i + 1}. {name(l.code, f[b].langs)}</span>
      {#if i}<button class="k" aria-label="{t('Move up')} : {name(l.code, f[b].langs)}" onclick={() => up(b, i)}>↑</button>{/if}
      {@render yx(l.on, () => { l.on = !l.on; keep(b); }, name(l.code, f[b].langs))}</div>
  {/each}
  <div class="r"><span class:off={!f[b].others}>{t('All the others')}</span>{@render yx(f[b].others, () => set(b, 'others', !f[b].others), t('All the others'))}</div>
  <select class="add" aria-label={t('Add a language')} bind:value={adding} onchange={() => { if (adding) { f[b].langs.push({ code: adding, on: true }); keep(b); } adding = ''; }}>
    <option value="">+ {t('Add a language')}</option>
    {#each MORE.filter((c) => !f[b].langs.some((l) => l.code === c)) as c}<option value={c}>{langName(c)}</option>{/each}
  </select>
{/snippet}
{#snippet pick(b, k, l)}<div class="ch">{#each l as [v, n]}<button class:on={f[b][k] === v} aria-pressed={f[b][k] === v} onclick={() => set(b, k, v)}>{t(n)}</button>{/each}</div>{/snippet}

{#if !f}<p class="hint">{err || '…'}</p>
{:else}
  <div class="f">
    <div class="tabs" role="group" aria-label={t('Treatment')}>{#each kinds as [k, n]}<button class:on={at === k} aria-pressed={at === k} onclick={() => (kind = k)}>{t(n)}</button>{/each}</div>
    <div class="end">{t('The file chosen')}</div>
    {#each BOXES as [b, icon, title, c] (b)}
      {@const on = f[b].on}{@const wide = open === b && on && b !== 'talk'}
      <div class="ln"></div>
      <div class="bx" class:on style="--c:{c}">
        <div class="hd">
          <button class="t" aria-expanded={b === 'talk' ? undefined : wide} onclick={() => touch(b)}><Icon name={icon} size="1.4em" /><span><b>{t(title)}</b><small>{#if b === 'talk'}<i class:y={!on} class:x={on}>{on ? '✕' : '✓'}</i>{/if}{sum(b)}</small></span>{#if on && b !== 'talk'}<em class:up={wide}>▾</em>{/if}</button>
          <button class="sw" class:on role="switch" aria-checked={on} aria-label={t(title)} onclick={() => turn(b)}></button>
        </div>
        {#if wide}
          <div class="in" transition:slide={{ duration: moves() ? 260 : 0 }}>
            {#if b === 'audio'}
              <p>{t('Languages, in the order wanted')}</p>{@render langs(b)}
              <p>{t('Order of the tracks')}</p>{@render pick(b, 'order', ORDER)}
              <p>{t('Track played by itself')}</p>{@render pick(b, 'default', FIRST)}
              <p>{t('Names of the tracks')}</p>{@render pick(b, 'names', NAMES)}
              {#if example.length}<p>{t('What it gives for a film')}</p>
              <div class="ex">{#if f.audio.order === 'file'}{t('The tracks stay in the order of the file.')}{:else}{#each example as x, i}<div>{i + 1}. {name(x[0], f.audio.langs)} · {x[2]}{#if i === 0 && f.audio.default === 'first'} <i class="y">{t('by default')}</i>{/if}</div>{/each}{/if}</div>{/if}
              <small class="note">{t('A language ticked here is kept when it is there. The languages to look for are chosen in “Sound and languages”.')}</small>
            {:else if b === 'subs'}
              <p>{t('Languages, in the order wanted')}</p>{@render langs(b)}
              <p>{t('Sorts of subtitles')}</p>
              {#each SORTS as [k, n, h]}<div class="r"><span class:off={!f.subs[k]}>{t(n)}<small>{t(h)}</small></span>{@render yx(f.subs[k], () => set(b, k, !f.subs[k]), t(n))}</div>{/each}
              <div class="r"><span>{t('Copy beside the film (.srt)')}<small>{t('A small file that every player reads')}</small></span><button class="sw" class:on={f.subs.srt} role="switch" aria-checked={f.subs.srt} aria-label={t('Copy beside the film (.srt)')} onclick={() => set(b, 'srt', !f.subs.srt)}></button></div>
              <small class="note">{t('The last subtitle of a language always stays, whatever its sort.')}</small>
            {:else}
              {#each DIRT as [k, n, h]}<div class="r"><span class:off={f.clean[k]}>{t(n)}<small>{t(h)}</small></span>{@render yx(!f.clean[k], () => set(b, k, !f.clean[k]), t(n))}</div>{/each}
            {/if}
          </div>
        {/if}
      </div>
    {/each}
    <div class="ln"></div>
    <div class="end">{t('The final file')}</div>
    <div class="lg"><span><i class="y">✓</i> {t('Stays')}</span><span><i class="x">✕</i> {t('Taken out')}</span><span>↑ {t('Goes first')}</span></div>
    <p class="say" role="status">{err || (saved ? t('Saved') : '')}</p>
  </div>
{/if}

<style>
  .f { line-height: 1.4; } .f button { font: inherit; }
  .tabs { display: flex; gap: 6px; margin-bottom: .9em; } .tabs button { flex: 1; min-height: 44px; border: 1px solid #333; border-radius: 10px; background: #000; color: #b5b5b5; } .tabs .on { border-color: #6cc4f5; color: #6cc4f5; }
  .end { border: 1px solid #333; border-radius: 12px; padding: .6em .9em; text-align: center; color: #b5b5b5; } .ln { width: 2px; height: 16px; background: #444; margin: 0 auto; }
  .bx { border: 1px solid #333; border-radius: 14px; overflow: hidden; } .bx.on { border-color: var(--c); }
  .hd { display: flex; align-items: center; gap: .7em; padding-right: .8em; }
  .t { all: unset; box-sizing: border-box; flex: 1; min-width: 0; min-height: 56px; padding: .5em 0 .5em .8em; display: flex; align-items: center; gap: .7em; cursor: pointer; -webkit-tap-highlight-color: transparent; } .t :global(.ico) { flex: none; color: var(--c); }
  .t:focus-visible, .sw:focus-visible, .k:focus-visible { outline: 2px solid #6cc4f5; outline-offset: -2px; border-radius: 10px; }
  .t span { flex: 1; min-width: 0; } .t b { font-weight: 500; } .t em { flex: none; font-style: normal; color: #8a928f; transition: transform .25s; } .t .up { transform: rotate(180deg); }
  small { display: block; color: #a5a5a5; font-size: .84em; overflow-wrap: anywhere; } i { font-style: normal; } .t i { margin-right: .35em; } .y { color: #4ade80; } .x { color: #ff7a7a; }
  .sw { all: unset; cursor: pointer; flex: none; width: 52px; height: 32px; box-sizing: border-box; border-radius: 16px; background: #000; border: 2px solid #4a4a4a; position: relative; transition: background .22s, border-color .22s; }
  .sw::after { content: ''; position: absolute; top: 2px; left: 2px; width: 24px; height: 24px; border-radius: 50%; background: #9a9a9a; transition: transform .25s cubic-bezier(.3, 1.4, .5, 1), background .22s; } .sw.on { background: #1e9bf0; border-color: #1e9bf0; } .sw.on::after { transform: translateX(20px); background: #fff; }
  .in { border-top: 1px solid #222; padding: .2em .8em .8em; } .in p { color: #a5a5a5; font-size: .85em; margin: .9em 0 .3em; }
  .r { display: flex; align-items: center; gap: .5em; min-height: 50px; border-top: 1px solid #1b1b1b; } .r > span { flex: 1; min-width: 0; } .off { color: #8a8a8a; }
  .k { width: 44px; height: 44px; min-height: 0; padding: 0; flex: none; border: 1px solid #333; border-radius: 10px; background: #000; font-size: 1.1em; color: #ddd; } .k.y { color: #4ade80; } .k.x { color: #ff7a7a; }
  .add { width: 100%; min-height: 44px; background: #000; color: #8fd3f5; border: 1px solid #333; border-radius: 10px; }
  .ch { display: flex; flex-wrap: wrap; gap: 6px; } .ch button { min-height: 44px; border: 1px solid #333; border-radius: 10px; padding: .4em .8em; background: #000; } .ch .on { border-color: var(--c); color: var(--c); }
  .ex { background: #101010; border-radius: 10px; padding: .6em .8em; font-size: .92em; } .note { margin-top: .7em; }
  .lg { display: flex; flex-wrap: wrap; gap: .2em 1.1em; justify-content: center; color: #a5a5a5; font-size: .85em; margin-top: .9em; } .say { min-height: 1.4em; margin: .4em 0 0; text-align: center; color: #a5a5a5; font-size: .85em; }
</style>
