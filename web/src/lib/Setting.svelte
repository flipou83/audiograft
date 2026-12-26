<script>
  // One setting: an icon, a short name and its control. Touching the name unfolds what it is, what it does when it is on
  // and when it is off.
  import { slide } from 'svelte/transition';
  import { moves } from './motion.js';
  import Icon from './Icon.svelte';
  import Name from './Name.svelte';
  import Track from './Track.svelte';
  import Flag from './Flag.svelte';
  import { t, unit } from './i18n.svelte.js';
  import { OPTS } from './options.js';
  import { warm, cold, line } from './quality.js';
  import { LIGHT, SOUND } from './icons.js';
  import { codecName, HDR, SHORTLY, langName } from './names.js';

  let { f, vals, put } = $props();
  let more = $state(false);
  const name = $derived(f.name ?? t(f.n ?? f.label));
  const v = $derived(vals[f.k]);
  const on = $derived(f.kind === 'bool' && !!v !== !!f.inv);
  const told = $derived(!!(f.on || f.what || f.hint || (f.label && f.n) || f.kind === 'order' || f.kind === 'sounds'));

  // ---- lists shown as pills, best first ----
  const typed = $derived(String(v ?? '').split(',').map((x) => x.trim()).filter(Boolean));
  const list = $derived(typed.length || f.kind !== 'order' ? typed : f.all); // (nothing chosen yet: the usual order)
  const rest = $derived((f.all ?? []).filter((x) => !list.includes(x)));
  const flip = (x) => save(typed.includes(x) ? typed.filter((y) => y !== x) : [...typed, x]); // refused or not
  const save = (l) => put(f.k, l.join(', '));
  const sayPicture = (x) => (f.of === 'sound' ? SHORTLY[x] ?? x : f.of === 'hdr' ? HDR[x] ?? x : f.of === 'codec' ? codecName(x) : x === '2160p' ? '4K' : x);
  const shade = (i, n) => (n < 2 ? 1 : 1 - (i / (n - 1)) * (n > 3 ? 0.96 : 0.9));
  const css = (c) => `background:${c.bg};color:${c.ink}`;
  function raise(i) { const l = [...list]; [l[i - 1], l[i]] = [l[i], l[i - 1]]; save(l); }
  // the sounds: their order is the one of their points, and raising one swaps its points with the sound above
  const sounds = $derived(f.kind === 'sounds' ? f.of.map(([k, def], i) => ({ k, i, p: Number(vals[f.k + k] ?? def) })).sort((a, b) => b.p - a.p || a.i - b.i) : []);
  function louder(i) {
    const a = sounds[i - 1], b = sounds[i];
    put(f.k + a.k, b.p);
    put(f.k + b.k, a.p === b.p ? a.p + 50 : a.p);
  }
  const KNOWN = ['fr', 'en', 'es', 'it', 'pt', 'de', 'nl', 'sv', 'pl', 'ru', 'ja', 'zh', 'ko', 'ar', 'hi', 'tr', 'da', 'no', 'fi', 'el', 'he', 'cs', 'hu', 'ro', 'uk', 'vi', 'th'];

  function step(d) {
    const s = f.step, n = Number(v) || 0;
    const x = d > 0 ? (Math.floor(n / s) + 1) * s : (Math.ceil(n / s) - 1) * s;
    put(f.k, Math.max(f.min ?? 0, Math.min(f.max ?? 1e9, x)));
  }
  const said = $derived(f.unit === '%' ? '%' : f.unit ? unit(f.unit) : '');
</script>

<div class="o" class:plain={!f.n}>
  <div class="l">
    {#if told}<button class="w" aria-expanded={more} onclick={() => (more = !more)}>{#if f.i}<Icon name={f.i} />{/if}<span>{name}</span></button>
    {:else}<span class="w">{#if f.i}<Icon name={f.i} />{/if}<span>{name}</span></span>{/if}
    {#if f.kind === 'bool'}
      <button class="sw" class:on role="switch" aria-checked={on} aria-label={name} onclick={() => put(f.k, !v)}></button>
    {:else if f.kind === 'int' || f.kind === 'num'}
      <span class="st">
        {#if f.step}<button aria-label={t('Less')} onclick={() => step(-1)}><Icon name="minus" size="1em" /></button>{/if}
        <span class="nb"><input type="number" inputmode="decimal" step="any" aria-label={name} value={v} oninput={(e) => put(f.k, e.currentTarget.value === '' ? '' : Number(e.currentTarget.value))} />{#if said}<small>{said}</small>{/if}</span>
        {#if f.step}<button aria-label={t('More')} onclick={() => step(1)}><Icon name="plus" size="1em" /></button>{/if}
      </span>
    {/if}
  </div>
  {#if more}
    <div class="x" transition:slide={{ duration: moves() ? 220 : 0 }}>
      {#if f.on}<p><b class="yes">{t('On')}</b>{t(f.on)}</p><p><b>{t('Off')}</b>{t(f.off)}</p>{/if}
      {#if f.what}<p>{t(f.what)}</p>{/if}
      {#if f.label && f.n}<p>{t(f.label)}</p>{/if}
      {#if f.hint}<p>{t(f.hint)}</p>{/if}
      {#if f.kind === 'order' || f.kind === 'sounds'}<p>{t('Best first. Touch a pill to move it up one place.')}</p>{/if}
    </div>
  {/if}
  {#if f.kind === 'order'}
    <div class="ps">
      {#each list as x, i (x)}
        <span class="pw"><button class="p" style={css(warm(shade(i, Math.max(list.length, 2))))} disabled={!i} onclick={() => raise(i)}><Name k={x} ink={warm(shade(i, Math.max(list.length, 2))).ink}>{#if f.of === 'hdr' && LIGHT[x]}<Icon name={LIGHT[x]} />{/if}{sayPicture(x)}</Name></button>{#if more && list.length > 1}<button class="rm" aria-label="{t('Remove')} {sayPicture(x)}" onclick={() => save(list.filter((y) => y !== x))}><Icon name="x" size="1em" /></button>{/if}</span>
      {/each}
      {#each rest as x (x)}<button class="p out" onclick={() => save([...list, x])}><Icon name="plus" size="1em" />{sayPicture(x)}</button>{/each}
    </div>
  {:else if f.kind === 'many'}
    <div class="ps">{#each f.all as x}<button class="c" class:no={typed.includes(x)} aria-pressed={typed.includes(x)} onclick={() => flip(x)}>{#if typed.includes(x)}<Icon name="x" size="1em" />{/if}{sayPicture(x)}</button>{/each}</div>
  {:else if f.kind === 'sounds'}
    <div class="ps">{#each sounds as s, i (s.k)}<button class="q" disabled={!i} onclick={() => louder(i)}><Track cls={s.k} tint={line(cold(shade(i, sounds.length)))} /></button>{/each}</div>
  {:else if f.kind === 'langs'}
    <div class="ps">
      {#each list as x (x)}<span class="p lg"><Flag lang={x} word /><button class="rm" aria-label="{t('Remove')} {langName(x)}" onclick={() => save(list.filter((y) => y !== x))}><Icon name="x" size="1em" /></button></span>{/each}
      <label class="p out"><Icon name="plus" size="1em" />{t('Add')}
        <select aria-label={t('Add')} value="" onchange={(e) => { const x = e.currentTarget.value; e.currentTarget.value = ''; if (x) save([...list, x]); }}>
          <option value=""></option>{#each KNOWN.filter((x) => !list.includes(x)) as x}<option value={x}>{langName(x)}</option>{/each}
        </select></label>
    </div>
  {:else if f.kind === 'sel' && f.n && !f.menu}
    <div class="ps">{#each f.opts as x}<button class="c" class:y={v === x} aria-pressed={v === x} onclick={() => put(f.k, x)}>{t(OPTS[x])}</button>{/each}</div>
  {:else if f.kind === 'sel'}
    <select class="in" aria-label={name} value={v} onchange={(e) => put(f.k, e.currentTarget.value)}>{#each f.opts as x}<option value={x}>{OPTS[x] ? t(OPTS[x]) : '–'}</option>{/each}</select>
  {:else if ['text', 'pass', 'list', 'json'].includes(f.kind)}
    <input class="in" type={f.kind === 'pass' ? 'password' : 'text'} aria-label={name} autocomplete={f.k === 'auth.password' ? 'new-password' : 'off'} autocapitalize="off" spellcheck="false" value={v} oninput={(e) => put(f.k, e.currentTarget.value)} />
  {/if}
</div>

<style>
  .o { border-top: 1px solid #1b1b1b; padding: 0 .8em; }
  .l { display: flex; align-items: center; gap: .6em; min-height: 3.2em; }
  button { all: unset; box-sizing: border-box; cursor: pointer; -webkit-tap-highlight-color: transparent; }
  button:focus-visible { outline: 2px solid #6cc4f5; outline-offset: 2px; border-radius: 8px; }
  .w { flex: 1; min-width: 0; min-height: 3.2em; display: flex; align-items: center; gap: .65em; line-height: 1.25; }
  .w span { min-width: 0; overflow-wrap: anywhere; hyphens: auto; }
  .w :global(.ico) { color: #8fd3f5; } .plain .w { color: #bbb; font-size: .92em; }
  /* off: the colour of the page inside a thin edge; on: filled with blue, the knob on the right */
  .sw { flex: none; width: 52px; height: 32px; border-radius: 16px; background: #000; border: 2px solid #4a4a4a; position: relative; transition: background .22s, border-color .22s; }
  .sw:focus-visible { border-radius: 16px; }
  .sw::after { content: ''; position: absolute; top: 2px; left: 2px; width: 24px; height: 24px; border-radius: 50%; background: #9a9a9a; transition: transform .25s cubic-bezier(.3, 1.4, .5, 1), background .22s; }
  .sw.on { background: #1e9bf0; border-color: #1e9bf0; } .sw.on::after { transform: translateX(20px); background: #fff; }
  .x { font-size: .9em; line-height: 1.5; color: #cfcfcf; padding-bottom: .7em; }
  .x p { margin: 0 0 .35em; max-width: 44em; } .x b { font-weight: 600; color: #aaa; margin-right: .5em; } .x .yes { color: #5cc8ff; }
  .st { display: flex; align-items: center; gap: .35em; flex: none; }
  .st button { width: 36px; height: 36px; border: 1px solid #383838; border-radius: 10px; display: grid; place-items: center; }
  .nb { display: flex; align-items: center; justify-content: center; gap: .2em; }
  .nb input { width: 3.1em; min-height: 36px; padding: 0 .2em; text-align: center; background: transparent; border: 0; border-bottom: 1px solid #333; border-radius: 0; font-size: 16px; appearance: textfield; -moz-appearance: textfield; }
  .nb input::-webkit-inner-spin-button { display: none; } .nb small { color: #a5a5a5; }
  .ps { display: flex; flex-wrap: wrap; gap: .45em; padding-bottom: .85em; }
  .p { display: inline-flex; align-items: center; gap: .4em; min-height: 36px; padding: 0 .85em; border-radius: 99px; font-weight: 600; font-size: .88em; white-space: nowrap; }
  .q { all: unset; cursor: pointer; display: inline-flex; align-items: center; min-height: 36px; } .q[disabled] { cursor: default; } .q:focus-visible { outline: 2px solid var(--gold); outline-offset: 2px; border-radius: 9px; }
  .p[disabled] { cursor: default; }
  .out { position: relative; border: 1px dashed #555; box-sizing: border-box; color: #b5b5b5; font-weight: 400; cursor: pointer; } .out select { position: absolute; inset: 0; opacity: 0; width: 100%; font-size: 16px; cursor: pointer; }
  .lg { background: #20262a; font-weight: 500; padding-right: .2em; }
  .pw { display: inline-flex; align-items: center; } .rm { width: 32px; height: 36px; display: grid; place-items: center; color: #b5b5b5; }
  .c { min-height: 36px; display: inline-flex; align-items: center; border: 1px solid #383838; border-radius: 10px; padding: 0 .8em; font-size: .9em; color: #b5b5b5; }
  .no { border-color: #ff6b84; background: #2a0a10; color: #ffb3c0; gap: .35em; }
  .y { background: #14506e; border-color: #3fb6ec; color: #fff; }
  @media (max-width: 380px) { .st button { width: 32px; } .st { gap: .15em; } .l { gap: .3em; } .w { gap: .45em; } }
  .in { display: block; width: 100%; box-sizing: border-box; margin: 0 0 .85em; font-size: 16px; }
</style>
