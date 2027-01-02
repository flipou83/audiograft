// One way to write names and rates, for the whole page: "Dolby Vision HDR10+", "Anglais DTS-HD MA 7.1", "24,0 Mbps".
import { dec, locale, unit } from './i18n.svelte.js';

export const SOUND = { truehd: 'Dolby TrueHD', truehd_atmos: 'Dolby TrueHD Atmos', ddp: 'Dolby Digital Plus', ddp_atmos: 'Dolby Digital Plus Atmos',
  ac3: 'Dolby Digital', dtshd_ma: 'DTS-HD MA', dts_x: 'DTS:X', dts: 'DTS', dtshd_hra: 'DTS-HD HRA', flac: 'FLAC', aac: 'AAC', opus: 'Opus', pcm: 'PCM', mp3: 'MP3',
  vorbis: 'Vorbis', alac: 'ALAC', wavpack: 'WavPack', ape: "Monkey's Audio", mp2: 'MP2' };
export const HDR = { dv_hdr10plus: 'Dolby Vision HDR10+', dv: 'Dolby Vision', hdr10plus: 'HDR10+', hdr10: 'HDR10', hdr: 'HDR', hlg: 'HLG', sdr: 'SDR' };
export const CODEC = { av1: 'AV1', hevc: 'HEVC', h265: 'HEVC', h264: 'H.264', avc: 'H.264', vc1: 'VC-1', mpeg2: 'MPEG-2', mpeg2video: 'MPEG-2', vp9: 'VP9' };
// in a pill, beside the flag of the language
export const SHORTLY = { ...SOUND, truehd: 'TrueHD', truehd_atmos: 'TrueHD Atmos' };
const LAYOUT = { 1: '1.0', 2: '2.0', 3: '2.1', 4: '4.0', 5: '5.0', 6: '5.1', 7: '6.1', 8: '7.1' };

export const layout = (ch) => (ch ? LAYOUT[ch] ?? String(ch) : '');
export const codecName = (c) => (c ? CODEC[c.toLowerCase()] ?? c.toUpperCase() : '');
const langs = new Map();
export function langName(code) {
  if (!code || code === 'und' || code === '?') return '';
  const k = locale() + code;
  if (!langs.has(k)) {
    let n = code;
    try { n = new Intl.DisplayNames([locale()], { type: 'language' }).of(code) ?? code; } catch { /* not a code */ }
    langs.set(k, n.charAt(0).toUpperCase() + n.slice(1));
  }
  return langs.get(k);
}
const join = (...l) => l.filter(Boolean).join(' ');
export const soundName = (cls, ch, lang) => join(langName(lang), SOUND[cls] ?? cls, layout(ch));
// the light of a picture as it is written in its capsule, one place per word
export const LIGHTS = { dv_hdr10plus: ['DV', 'HDR10+'], dv: ['DV'], hdr10plus: ['HDR10+'], hdr10: ['HDR10'], sdr: ['SDR'], hlg: ['HLG'] };
export const videoName = (v) => (v ? join(codecName(v.codec), v.res, v.hdr && v.hdr !== 'sdr' ? HDR[v.hdr] ?? v.hdr : '') : '');

// A rate is always in Mbps, with more decimals when it is small.
export function mbps(x) {
  const a = Math.abs(x);
  return dec(x, a >= 100 ? 0 : a >= 1 || a === 0 ? 1 : 2) + '\u00a0Mbps';
}
export const fromMBs = (x) => mbps(x * 8); // the download programs count in megabytes per second

// The same in the sentences and labels of the server, old and new: "hevc 2160p dv_hdr10plus ~24.0 Mb/s", "eng ddp 7.1".
const CLS = Object.keys(SOUND).sort((a, b) => b.length - a.length).join('|');
// the short names the server writes in its sentences and on the tracks of the files
const SHORT = { 'DD+ Atmos': 'ddp_atmos', 'DD+': 'ddp', DD: 'ac3', 'TrueHD Atmos': 'truehd_atmos', TrueHD: 'truehd', 'DTS-HD MA': 'dtshd_ma', 'DTS-HD HRA': 'dtshd_hra',
  'DTS:X': 'dts_x', DTS: 'dts', FLAC: 'flac', PCM: 'pcm', AAC: 'aac', Opus: 'opus', MP3: 'mp3', Vorbis: 'vorbis' };
const KINDS = Object.keys(SHORT).sort((a, b) => b.length - a.length).map((x) => x.replace('+', '\\+')).join('|');
const CODES = ['eng', 'fra', 'spa', 'deu', 'ita', 'por', 'jpn', 'kor', 'zho', 'rus', 'nld', 'swe', 'dan', 'nor', 'fin', 'pol', 'ara', 'tur', 'hin', 'ces', 'hun', 'ell', 'heb', 'tha',
  'vie', 'yue', 'ukr', 'ron', 'ind'];
const WORDS = {}; // "English" and "Anglais" -> eng
for (const l of ['en', 'fr', locale()]) {
  try {
    const d = new Intl.DisplayNames([l], { type: 'language' });
    for (const c of CODES) { const n = d.of(c); WORDS[n.charAt(0).toUpperCase() + n.slice(1)] = c; }
  } catch { /* a very old browser: the names stay as the server wrote them */ }
}
const NAMED = new RegExp(`(^|[^\\p{L}])(${Object.keys(WORDS).join('|') || 'English'}) (${KINDS})(?= \\d\\.\\d|[,;)'’"]|$)`, 'gu');
const CODED = new RegExp(`\\b([a-z]{3}) (${CLS})\\b( \\d\\.\\d)?`, 'g');
const known = new Set([...CODES, 'fre', 'ger', 'dut', 'chi', 'cze', 'gre', 'rum', 'und']);
const num = (s) => Number(String(s).replace(',', '.'));
export function tidy(s) {
  if (!/\d|_|[a-z]{3} [a-z]|DD|DTS/.test(s)) return s;
  return s
    .replace(/(\d+) kb\/s (outside|hors de) (\d+)-(\d+|any)/g, (_, v, w, a, b) => `${mbps(v / 1000)} ${w} ${dec(a / 1000)}-${b === 'any' ? b : dec(b / 1000)}`)
    .replace(/~?(\d+(?:[.,]\d+)?) (to|à|-) (\d+(?:[.,]\d+)?) kb\/s/g, (_, a, w, b) => mbps(num(a) / 1000).replace('\u00a0Mbps', '') + ` ${w} ` + mbps(num(b) / 1000))
    .replace(/~?(\d+(?:[.,]\d+)?) kb\/s/g, (_, a) => mbps(num(a) / 1000))
    .replace(/~?(\d+(?:[.,]\d+)?) (?:Mb\/s|Mbps)/g, (_, a) => mbps(num(a)))
    .replace(/(\d+(?:[.,]\d+)?) (?:MB|Mo)\/s/g, (_, a) => fromMBs(num(a)))
    .replace(/\bkb\/s\b/g, 'kbps').replace(/\bMb\/s\b/g, 'Mbps')
    .replace(CODED, (m, l, c, ch) => (ch || known.has(l) ? join(langName(l), SOUND[c]) + (ch ?? '') : m))
    .replace(/\b(truehd_atmos|ddp_atmos|dtshd_ma|dtshd_hra|dts_x|truehd|ddp)\b/g, (m) => SOUND[m])
    // after a language only: release names, which also say "DD+" or "TrueHD", are left as they are
    .replace(NAMED, (_, before, l, k) => before + join(langName(WORDS[l]), SOUND[SHORT[k]]))
    .replace(/\b(dv_hdr10plus|hdr10plus)\b/g, (m) => HDR[m])
    .replace(/\b(hevc|h264|av1) (\d{3,4}p)(?: (dv|hdr10|sdr)\b)?/g, (_, c, r, h) => join(CODEC[c], r, h && h !== 'sdr' ? HDR[h] : ''));
}

// The labels of the History, read back: "hevc 2160p dv ~24.0 Mb/s", "eng ddp 7.1", "French DD+ 5.1".
export function readVideo(s) {
  const m = /^(\S+) (\d{3,4}p)(?: ([a-z]\w+))?(?:.*?~?(\d+(?:[.,]\d+)?) ?(Mb\/s|Mbps|kb\/s))?/i.exec(String(s ?? ''));
  return m && { codec: m[1].toLowerCase(), res: m[2], hdr: HDR[m[3]] ? m[3] : '', kbps: m[4] ? num(m[4]) * (m[5] === 'kb/s' ? 1 : 1000) : 0 };
}
const CHANNELS = Object.fromEntries(Object.entries(LAYOUT).map(([n, l]) => [l, +n]));
const TRACK = new RegExp(`^(?:(\\S+) )?(${CLS}|${KINDS})(?: (\\d\\.\\d))?\\b(.*)$`, 'u');
export function readTrack(s) {
  const m = TRACK.exec(String(s ?? ''));
  return m && { lang: WORDS[m[1]] ?? (known.has(m[1]) ? m[1] : ''), cls: SHORT[m[2]] ?? m[2], channels: CHANNELS[m[3]] ?? 0, quebec: /\bVFQ\b/.test(m[4]) };
}

// The colour of a sound format, the same everywhere: from its class, or from any of its names ("eng dts 5.1", "English DD+ 5.1").
const TONE = { truehd: 'truehd', truehd_atmos: 'truehd', ddp: 'ddp', ddp_atmos: 'ddp', ac3: 'ac3', dtshd_ma: 'dtshd', dtshd_hra: 'dtshd', dts_x: 'dtsx', dts: 'dts',
  flac: 'flac', aac: 'aac', opus: 'opus' };
const ANY = new RegExp(`(?:^|[^\\p{L}\\d])(?:(${CLS})|(${KINDS}))(?=$|[^\\p{L}\\d+])`, 'u');
export function soundTone(s) {
  const m = ANY.exec(String(s));
  return `var(--a-${TONE[s] ?? (m && TONE[m[1] ?? SHORT[m[2]]]) ?? 'other'})`;
}

// A size, from a number of bytes: "940 Go", "3,99 To".
export function size(bytes) {
  const x = Math.abs(bytes ?? 0) / 1e9;
  return x >= 1000 ? dec(x / 1000, 2) + '\u00a0' + unit('TB') : dec(x, x >= 100 ? 0 : 1) + '\u00a0' + unit('GB');
}
// The families of the statistics ("Atmos", "DD+", "DTS-HD"...) in full.
const FAMILY = { Atmos: 'Dolby Atmos', TrueHD: 'Dolby TrueHD', 'DD+': 'Dolby Digital Plus', DD: 'Dolby Digital', AC3: 'Dolby Digital', 'DTS-HD': 'DTS-HD MA' };
export const familyName = (k) => FAMILY[k] ?? k;
const FAMTONE = { Atmos: 'truehd', AC3: 'ac3', 'DTS-HD': 'dtshd' };
export const familyTone = (k) => (FAMTONE[k] ? `var(--a-${FAMTONE[k]})` : soundTone(k));
export const videoTone = (k) => `var(--v-${{ AV1: 'av1', HEVC: 'hevc', H265: 'hevc', H264: 'h264', AVC: 'h264' }[String(k).toUpperCase().replace('.', '')] ?? 'other'})`;

// the name of a film without what follows it in the name of its file
export const filmOf = (f) => f.replace(/\.[a-z0-9]{2,4}$/i, '').replace(/\s*[[{].*$/, '').replace(/(\(\d{4}\)).*$/, '$1').trim() || f;
