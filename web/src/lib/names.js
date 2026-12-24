// One way to write names and rates, for the whole page: "Dolby Vision HDR10+", "Anglais DTS-HD MA 7.1", "24,0 Mbps".
import { dec, locale } from './i18n.svelte.js';

export const SOUND = { truehd: 'Dolby TrueHD', truehd_atmos: 'Dolby TrueHD Atmos', ddp: 'Dolby Digital Plus', ddp_atmos: 'Dolby Digital Plus Atmos',
  ac3: 'Dolby Digital', dtshd_ma: 'DTS-HD MA', dts_x: 'DTS:X', dts: 'DTS', flac: 'FLAC', aac: 'AAC', opus: 'Opus', pcm: 'PCM', mp3: 'MP3' };
export const HDR = { dv_hdr10plus: 'Dolby Vision HDR10+', dv: 'Dolby Vision', hdr10plus: 'HDR10+', hdr10: 'HDR10', hdr: 'HDR', hlg: 'HLG', sdr: 'SDR' };
export const CODEC = { av1: 'AV1', hevc: 'HEVC', h265: 'HEVC', h264: 'H.264', avc: 'H.264', vc1: 'VC-1', mpeg2: 'MPEG-2', vp9: 'VP9' };
const LAYOUT = { 1: '1.0', 2: '2.0', 3: '2.1', 6: '5.1', 7: '6.1', 8: '7.1' };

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
export const videoName = (v) => (v ? join(codecName(v.codec), v.res, v.hdr && v.hdr !== 'sdr' ? HDR[v.hdr] ?? v.hdr : '') : '');

// A rate is always in Mbps, with more decimals when it is small.
export function mbps(x) {
  const a = Math.abs(x);
  return dec(x, a >= 100 ? 0 : a >= 1 || a === 0 ? 1 : 2) + '\u00a0Mbps';
}
export const fromMBs = (x) => mbps(x * 8); // the download programs count in megabytes per second

// The same in the sentences and labels of the server, old and new: "hevc 2160p dv_hdr10plus ~24.0 Mb/s", "eng ddp 7.1".
const CLS = 'truehd_atmos|truehd|ddp_atmos|ddp|dtshd_ma|dts_x|dts|ac3|flac|aac|opus|pcm|mp3';
const TRACK = new RegExp('(' + ['English', 'French', 'Spanish', 'German', 'Italian', 'Portuguese', 'Japanese', 'Korean', 'Chinese', 'Russian', 'Dutch', 'Swedish',
  'Danish', 'Norwegian', 'Finnish', 'Polish', 'Arabic', 'Turkish', 'Hindi', 'Und', 'Anglais', 'Français', 'Espagnol', 'Allemand', 'Italien', 'Portugais',
  'Japonais', 'Coréen', 'Chinois', 'Russe', 'Néerlandais', 'Suédois', 'Danois', 'Norvégien', 'Finnois', 'Polonais', 'Arabe', 'Turc'].join('|') + ') (DD\\+|DD|TrueHD)(?= )', 'g');
const num = (s) => Number(String(s).replace(',', '.'));
export function tidy(s) {
  if (!/Mb\/s|Mbps|kb\/s|MB\/s|Mo\/s|_|ddp|DD|hdr|hevc|h26|av1|truehd|ac3/i.test(s)) return s;
  return s
    .replace(/(\d+) kb\/s (outside|hors de) (\d+)-(\d+|any)/g, (_, v, w, a, b) => `${mbps(v / 1000)} ${w} ${dec(a / 1000)}-${b === 'any' ? b : dec(b / 1000)}`)
    .replace(/~?(\d+(?:[.,]\d+)?) (to|à|-) (\d+(?:[.,]\d+)?) kb\/s/g, (_, a, w, b) => mbps(num(a) / 1000).replace('\u00a0Mbps', '') + ` ${w} ` + mbps(num(b) / 1000))
    .replace(/~?(\d+(?:[.,]\d+)?) kb\/s/g, (_, a) => mbps(num(a) / 1000))
    .replace(/~?(\d+(?:[.,]\d+)?) (?:Mb\/s|Mbps)/g, (_, a) => mbps(num(a)))
    .replace(/(\d+(?:[.,]\d+)?) (?:MB|Mo)\/s/g, (_, a) => fromMBs(num(a)))
    .replace(/\bkb\/s\b/g, 'kbps').replace(/\bMb\/s\b/g, 'Mbps')
    .replace(new RegExp(`\\b([a-z]{3}) (${CLS})\\b( \\d\\.\\d)?`, 'g'), (_, l, c, ch) => join(langName(l), SOUND[c]) + (ch ?? ''))
    .replace(/\b(truehd_atmos|ddp_atmos|dtshd_ma|dts_x|truehd|ddp)\b/g, (m) => SOUND[m])
    // after a language only: release names, which also say "DD+" or "TrueHD", are left as they are
    .replace(TRACK, (_, l, c) => l + ' ' + { 'DD+': 'Dolby Digital Plus', DD: 'Dolby Digital', TrueHD: 'Dolby TrueHD' }[c])
    .replace(/\b(dv_hdr10plus|hdr10plus)\b/g, (m) => HDR[m])
    .replace(/\b(hevc|h264|av1) (\d{3,4}p)(?: (dv|hdr10|sdr)\b)?/g, (_, c, r, h) => join(CODEC[c], r, h && h !== 'sdr' ? HDR[h] : ''));
}
