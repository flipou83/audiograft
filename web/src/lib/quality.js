// One colour says how good a thing is. Picture: warm, from pale yellow to deep red. Sound: cold, from pale blue to deep blue.
// The deeper, the better: by the wishes of the settings for the codec and the resolution, by the points for the sound.
const WARM = ['#fff3cf', '#ffd45e', '#ff9d2e', '#fb5a1c', '#e4180f', '#a80018'];
const COLD = ['#dff8ff', '#92e4ff', '#41b5ff', '#1f76ff', '#2440e0', '#1a1a9e'];
const rgb = (h) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));
function ramp(stops, q) {
  const x = Math.max(0, Math.min(0.9999, q)) * (stops.length - 1);
  const i = Math.floor(x);
  const a = rgb(stops[i]);
  const b = rgb(stops[i + 1]);
  const c = a.map((v, k) => Math.round(v + (b[k] - v) * (x - i)));
  return { bg: `rgb(${c.join(',')})`, ink: c[0] * 0.3 + c[1] * 0.59 + c[2] * 0.11 > 125 ? '#000' : '#fff' };
}
export const warm = (q) => ramp(WARM, q);
export const cold = (q) => ramp(COLD, q);
// the same colour as a line on black: the deepest blues would not be seen
export const line = (c) => `color-mix(in srgb, ${c.bg} 72%, #fff)`;

// what is wished for, best first, and the points of each sound: the usual ones until the settings are read
let codecs = ['av1', 'hevc', 'h264'];
let sizes = ['2160p', '1080p', '720p', '576p', '480p'];
const POINTS = { truehd_atmos: 5000, dts_x: 4500, ddp_atmos: 3000, truehd: 2750, dtshd_ma: 2500, flac: 2250, pcm: 2250, dtshd_hra: 2000, ddp: 1750, dts: 1250, aac: 1000, ac3: 750, mp3: 500, opus: 250 };
let points = { ...POINTS };
const SAME = { h265: 'hevc', x265: 'hevc', avc: 'h264', x264: 'h264', uhd: '2160p', '4k': '2160p' };
const same = (x) => SAME[String(x ?? '').toLowerCase()] ?? String(x ?? '').toLowerCase();
export function wishes(s) {
  const v = s?.preferences?.video ?? {};
  if (v.codec_order?.length) codecs = v.codec_order.map(same);
  if (v.resolution_order?.length) sizes = v.resolution_order.map(same);
  points = { ...POINTS };
  for (const k of Object.keys(POINTS)) { const n = Number(s?.after?.['points_' + k]); if (n > 0) points[k] = n; }
  paint();
}
const rank = (list, x, steps) => { const i = list.indexOf(same(x)); return i < 0 ? 0.04 : Math.max(0.1, 1 - i * steps); };
export const codecQ = (c) => rank(codecs, c, 0.38);
export const sizeQ = (r) => rank(sizes, r, 0.42);
const LIGHT = { dv_hdr10plus: 1, dv: 0.9, hdr10plus: 0.75, hdr10: 0.55, hdr: 0.5, hlg: 0.45, sdr: 0.06 };
export const hdrQ = (h) => LIGHT[h] ?? 0.06;
// The sound: its format and its number of channels. The format weighs the most. TrueHD Atmos 7.1 is the best there is.
const WIDTH = { 1: 0, 2: 0.3, 3: 0.4, 4: 0.5, 5: 0.65, 6: 0.75, 7: 0.85 };
export const soundQ = (cls, ch = 0) => {
  const q = (points[cls] ?? 0) / Math.max(...Object.values(points));
  return ch > 0 ? 0.72 * q + 0.28 * (WIDTH[ch] ?? 1) : q;
};

// The bit rate is judged as a share of the Remux of the same film, in steps of 10 % up to 50, and with its codec: an AV1 at
// 20-30 % is worth an HEVC at 30-40 % and an H.264 at 40-50 %. Without a known Remux, the usual one of that size is taken.
const REMUX = { '2160p': 58, '1080p': 27, '720p': 13 };
export const shareOf = (v, share) => (share > 0 ? share : v?.kbps > 0 ? v.kbps / 10 / (REMUX[same(v.res)] ?? 8) : 0);
export function rateQ(v, share) {
  const step = Math.min(4, Math.floor(shareOf(v, share) / 10));
  const bonus = { av1: 2, vp9: 1, hevc: 1, h264: 0 }[same(v?.codec)] ?? -1;
  return Math.max(0.03, (step + bonus) / 6);
}

// The colours of the bars and of the texts, which name a codec or a sound and nothing more.
export function paint() {
  const st = document.documentElement.style;
  const set = (k, c) => { st.setProperty(k, c.bg); st.setProperty(k + '-i', c.ink); };
  for (const [k, x] of [['av1', 'av1'], ['hevc', 'hevc'], ['h264', 'h264'], ['other', '?']]) set('--v-' + k, warm(codecQ(x)));
  for (const [k, x] of [['truehd', 'truehd_atmos'], ['ddp', 'ddp'], ['dtshd', 'dtshd_ma'], ['dtsx', 'dts_x'], ['dts', 'dts'], ['ac3', 'ac3'], ['aac', 'aac'], ['flac', 'flac'], ['opus', 'opus'], ['other', '?']]) set('--a-' + k, cold(soundQ(x)));
}
// the text that can be read on one of these colours
export const inkOn = (c) => (/^var\(--[va]-/.test(c) ? c.replace(')', '-i)') : '#000');
