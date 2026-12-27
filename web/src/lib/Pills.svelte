<script>
  // What a file holds, at a glance: the picture in one capsule with a warm line, each sound track in one with a cold line with the flag of its language.
  // video: {codec, res, hdr, kbps}; share: its bit rate in % of the Remux of the same film; audio: [{cls, lang, channels, quebec}]
  import Flag from './Flag.svelte';
  import Shot from './Shot.svelte';
  import Track from './Track.svelte';
  import { codecQ, sizeQ, hdrQ, rateQ } from './quality.js';
  import { codecName, HDR, LIGHTS, mbps } from './names.js';
  import { SOUND } from './icons.js';
  import { t } from './i18n.svelte.js';
  let { video = null, share = 0, audio = [], rate = true, tight = false } = $props(); // tight: the bit rate, rounded, in the capsule of the picture
  const codecKey = (c) => ({ h265: 'hevc', x265: 'hevc', avc: 'h264', x264: 'h264' }[c.toLowerCase()] ?? c.toLowerCase());
  const V = $derived(!video?.codec ? [] : [
    ...(video.res ? [[video.res, video.res === '2160p' ? '4K' : video.res]] : []),
    [codecKey(video.codec), codecName(video.codec)],
    ...(video.hdr ? (LIGHTS[video.hdr] ?? [HDR[video.hdr] ?? video.hdr]).map((w) => [video.hdr, w]) : [])]);
  const Q = $derived(!video?.codec ? 0 : (sizeQ(video.res) + codecQ(video.codec) + hdrQ(video.hdr || 'sdr')) / 3);
</script>

{#if V.length}<Shot cells={V} q={Q} extra={tight && video.kbps > 0 ? mbps(Math.round(video.kbps / 1000) || video.kbps / 1000).replace(/[.,]0(?=\D)/, '') : ''} />{/if}
{#if rate && !tight && video?.codec && video.kbps > 0}<span title={share > 0 ? t('{n} % of the Remux').replace('{n}', Math.round(share)) : undefined}><Shot cells={[['rate', mbps(video.kbps / 1000)]]} q={rateQ(video, share)} /></span>{/if}
{#each audio as a}<span class="au" data-why={SOUND[a.cls] ?? 'sound-bars'}>{#if a.lang && a.lang !== 'und'}<Flag lang={a.lang} quebec={a.quebec} />{/if}<Track cls={a.cls} ch={a.channels} /></span>{/each}

<style>
  .au { display: inline-flex; align-items: center; gap: .4em; max-width: 100%; min-width: 0; vertical-align: middle; }
</style>
