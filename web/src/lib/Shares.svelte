<script>
  // The least and the most bit rate of a picture against the Remux, by resolution and codec, with the size that it gives for
  // a film of the usual length and how many files stand outside.
  import { api } from './api.js';
  import { t, unit, dec, locale, colon } from './i18n.svelte.js';
  import { K, TABLE, ADVISED } from './shares.js';
  import { codecName } from './names.js';
  import { moves } from './motion.js';
  import { slide } from 'svelte/transition';

  let { vals, put } = $props();
  const TONE = { hevc: '#ff9f5a', av1: '#4ade80', h264: '#8ab4ff' };
  const USUAL = { '2160p': 58000, '1080p': 27000 };
  let d = $state(null);
  let minutes = $state(120);
  let why = $state(false);
  api('/api/shares').then((x) => { d = x; if (x.minutes > 30) minutes = Math.round(x.minutes / 5) * 5; }).catch(() => (d = {}));

  const mine = (r) => (d?.films?.[r] ?? 0) >= 5;
  const kbps = (r) => (mine(r) ? d.kbps[r] : USUAL[r]);
  const gb = (r, p) => (kbps(r) * (p / 100) * minutes * 60) / 8e6; // kb/s to GB
  const say = (x) => dec(x, x < 10 ? 1 : 0);
  const val = (k) => Number(vals[k] ?? ADVISED[k]);
  function move(r, c, end, v) {
    const lo = K + r + '.' + c + '.min', hi = K + r + '.' + c + '.max';
    if (end === 'min') { v = Math.min(v, 95); put(lo, v); if (val(hi) < v + 5) put(hi, v + 5); } else { v = Math.max(v, 5); put(hi, v); if (val(lo) > v - 5) put(lo, v - 5); }
  }
  const outside = (r, c) => {
    const l = d?.files?.[r]?.[c]; if (!l) return '';
    const lo = val(K + r + '.' + c + '.min'), hi = val(K + r + '.' + c + '.max') * 1.02;
    let a = 0, b = 0, all = 0;
    l.forEach((n, i) => { all += n; if (i < lo) a += n; else if (i > hi) b += n; });
    const n = (x) => x.toLocaleString(locale());
    return `${t('Your files')}${colon}${n(all)} · ${n(a)} ${t('too light')} · ${n(b)} ${t('too heavy')}`;
  };
  const same = $derived(Object.entries(ADVISED).every(([k, v]) => val(k) === v));
</script>

<div class="sh">
  <button class="q" aria-expanded={why} onclick={() => (why = !why)}>{t('Least and most of the Remux')} <i class:up={why}>▾</i></button>
  {#if why}
    <div transition:slide={{ duration: moves() ? 220 : 0 }}>
      <p>{t('Under the least, the picture suffers; over the most, the file grows and nothing more is seen. Yours, outside these limits, goes back in line before the others when you save.')}</p>
      <p>{t('The advice: the Encode Efficiency Index of Profilarr sees nothing more to gain over 40 % for HEVC in 1080p and 60 % in 4K. AV1 needs about a quarter less than HEVC, H.264 a little more. The least ones are my judgement.')}</p>
    </div>
  {/if}
  {#each TABLE as [r, name, disc, codecs] (r)}
    <div class="c">
      <div class="h"><b>{name}</b><small>{`Remux ${disc} ≈ ${say(gb(r, 100))} ${unit('GB')} · ${dec(kbps(r) / 1000, 0)} Mbps`}<br />{mine(r) ? t('average of your films') : t('usual average')}</small></div>
      {#each codecs as c (c)}
        {@const lo = val(K + r + '.' + c + '.min')}{@const hi = val(K + r + '.' + c + '.max')}
        <div class="k" style="--l:{TONE[c]}">
          <div class="h"><span class="b">{codecName(c)}</span><b>{say(gb(r, lo))} - {say(gb(r, hi))} {unit('GB')}</b></div>
          <div class="bar" aria-hidden="true"><i style="left:{lo}%;width:{hi - lo}%"></i></div>
          {#each [['min', 'Least', lo], ['max', 'Most', hi]] as [end, word, v] (end)}
            <div class="s"><label for="sh-{r}-{c}-{end}">{t(word)}</label><input id="sh-{r}-{c}-{end}" type="range" min="0" max="100" step="5" value={v} aria-valuetext="{v} %" aria-label="{name} {codecName(c)} {t(word)}" oninput={(e) => { move(r, c, end, Number(e.currentTarget.value)); e.currentTarget.value = val(K + r + '.' + c + '.' + end); }} /><b>{v + '\u00a0%'}</b></div>
          {/each}
          <small>{t('Advised')}{colon}{ADVISED[K + r + '.' + c + '.min']} - {ADVISED[K + r + '.' + c + '.max']} %{#if outside(r, c)}<br />{outside(r, c)}{/if}</small>
        </div>
      {/each}
    </div>
  {/each}
  <div class="s wide"><label for="sh-len">{t('Length of the film')}</label><input id="sh-len" type="range" min="20" max="240" step="5" bind:value={minutes} /><b>{Math.floor(minutes / 60) + '\u00a0h\u00a0' + String(minutes % 60).padStart(2, '0')}</b></div>
  <small>{t('The picture only: the sound comes on top.')}</small>
  {#if !same}<button class="back" onclick={() => Object.entries(ADVISED).forEach(([k, v]) => put(k, v))}>{t('Put the advice back')}</button>{/if}
</div>

<style>
  .sh { border-top: 1px solid #1b1b1b; padding: 0 .8em 1em; line-height: 1.4; } small { color: #a5a5a5; font-size: .84em; } p { margin: 0 0 .6em; font-size: .9em; color: #cfcfcf; line-height: 1.5; }
  .q { all: unset; box-sizing: border-box; width: 100%; min-height: 3.2em; display: flex; align-items: center; justify-content: space-between; gap: .6em; cursor: pointer; } .q:focus-visible, .back:focus-visible { outline: 2px solid #6cc4f5; outline-offset: 2px; border-radius: 8px; } i { font-style: normal; } .q i { color: #8a928f; transition: transform .25s; } .q .up { transform: rotate(180deg); }
  .c { border: 1px solid #333; border-radius: 14px; padding: .8em; margin-bottom: .7em; }
  .h { display: flex; justify-content: space-between; align-items: center; gap: .6em; } .h b { font-weight: 600; } .h small { text-align: right; }
  .k { border-top: 1px solid #1f1f1f; margin-top: .8em; padding-top: .8em; } .b { border: 1.5px solid var(--l); border-radius: 9px; padding: .1em .6em; font-weight: 600; }
  .bar { position: relative; height: 10px; border-radius: 9px; background: #1c1c1c; margin: .7em 0 .4em; } .bar i { position: absolute; top: 0; bottom: 0; border-radius: 9px; background: var(--l); }
  .s { display: grid; grid-template-columns: 5.4em minmax(0, 1fr) 3.2em; gap: .5em; align-items: center; font-size: .92em; color: #bbb; } .s b { font-weight: 500; color: #fff; text-align: right; } .s label { overflow-wrap: anywhere; } .wide { grid-template-columns: 7em minmax(0, 1fr) 4.4em; }
  input[type='range'] { width: 100%; min-height: 36px; margin: 0; padding: 0; accent-color: var(--l, #2dd4bf); }
  .back { all: unset; box-sizing: border-box; display: block; width: 100%; min-height: 44px; line-height: 44px; margin-top: .8em; text-align: center; border: 1px solid #2dd4bf; border-radius: 10px; color: #2dd4bf; cursor: pointer; }
</style>
