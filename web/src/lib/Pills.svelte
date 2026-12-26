<script>
  // What a file holds, at a glance: the picture in warm colours, each sound track in cold ones with the flag of its language.
  // video: {codec, res, hdr, kbps}; share: its bit rate in % of the Remux of the same film; audio: [{cls, lang, channels, quebec}]
  import Flag from './Flag.svelte';
  import Name from './Name.svelte';
  import Channels from './Channels.svelte';
  import { warm, cold, codecQ, sizeQ, hdrQ, rateQ, soundQ } from './quality.js';
  import { codecName, HDR, SHORTLY, layout, mbps } from './names.js';
  import { SOUND } from './icons.js';
  import { t } from './i18n.svelte.js';
  let { video = null, share = 0, audio = [], rate = true } = $props();
  const V = $derived(video?.codec ? [
    video.res && [sizeQ(video.res), video.res === '2160p' ? '4K' : video.res, '', video.res],
    [codecQ(video.codec), codecName(video.codec), '', codecKey(video.codec)],
    video.hdr && [hdrQ(video.hdr), HDR[video.hdr] ?? video.hdr, '', video.hdr],
    rate && video.kbps > 0 && [rateQ(video, share), mbps(video.kbps / 1000), share > 0 ? t('{n} % of the Remux').replace('{n}', Math.round(share)) : ''],
  ].filter(Boolean) : []);
  const codecKey = (c) => ({ h265: 'hevc', x265: 'hevc', avc: 'h264', x264: 'h264' }[c.toLowerCase()] ?? c.toLowerCase());
  const css = (c) => `background:${c.bg};color:${c.ink}`;
</script>

{#each V as [q, text, tip, key]}<span class="pl" style={css(warm(q))} title={tip || undefined} data-why={key || 'rate'}><Name k={key} ink={warm(q).ink}>{text}</Name></span>{/each}
{#each audio as a}{@const c = cold(soundQ(a.cls, a.channels))}<span class="pl" data-why={SOUND[a.cls] ?? 'sound-bars'} style={css(c)}>{#if a.lang && a.lang !== 'und'}<Flag lang={a.lang} quebec={a.quebec} />{/if}<Name k={a.cls} ink={c.ink}>{SHORTLY[a.cls] ?? a.cls}</Name>{#if a.channels}<Channels n={a.channels} ink={c.ink} on={c.bg} />{/if}</span>{/each}

<style>
  .pl { display: inline-flex; align-items: center; gap: .45em; font-weight: 600; font-size: 11.5px; line-height: 1; min-height: 1.9em; padding: 0 .8em; border-radius: 99px; white-space: nowrap; max-width: 100%; box-sizing: border-box; }
  .pl :global(.flag) { margin-left: -.5em; } .pl :global(.ch) { margin-right: -.45em; }
</style>
