// Ready-made choices. LEVELS and POWERS: what Audiograft may do by itself, all on one page. STYLES: for a card of the
// settings, a few usual ways to set it. Each one only fills in the switches below it, which can all be changed after.
import { GROUPS } from './options.js';

export const ROWS = Object.fromEntries(GROUPS.flatMap((g) => g.cards).flatMap((c) => c.sections ?? []).flatMap((s) => s.rows).map((f) => [f.k, f]));

// [setting, from which level on, the program known for it, 'deletes' | 'reads']
export const POWERS = [
  { id: 'films', title: 'Your films', icon: 'movie', c: '#ff7a4d', items: [
    ['preferences.video.keep_mine', 2], ['auto_search', 2], ['integrity.new', 1, 'Tdarr', 'reads'], ['integrity.library', 1, 'Tdarr', 'reads'], ['dubs.on', 0, '', 'reads'], ['clean.library', 3, 'Tdarr']] },
  { id: 'downloads', title: 'Downloads', icon: 'download', c: '#3fe0c5', items: [
    ['queue.stalled', 3, 'Cleanuparr'], ['queue.useless', 3, 'Cleanuparr'], ['queue.not_better', 3, 'Cleanuparr'], ['queue.too_heavy', 3], ['download.pause_torrents', 2], ['search.news', 3], ['seek.on', 3, 'Huntarr'], ['seek.own', 3]] },
  { id: 'arrs', title: 'Radarr, Sonarr and Prowlarr', icon: 'plug-connected', c: '#9b8cff', items: [
    ['queue.import_waiting', 3], ['after.tag_manage', 3, 'Profilarr'], ['after.track_points', 3, 'Profilarr'], ['compare.on', 0, '', 'reads'], ['prowlarr.care', 4], ['prowlarr.offers', 4], ['prowlarr.delete_dead', 4, '', 'deletes']] },
  { id: 'subs', title: 'Subtitles', icon: 'badge-cc', c: '#ffd24d', items: [['signs.library', 2], ['bazarr.sync', 3, 'Bazarr'], ['bazarr.free_sites', 4, 'Bazarr'], ['seerr.reports', 3, 'Seerr']] },
  { id: 'tidy', title: 'Tidying', icon: 'wash', c: '#ff6b84', items: [
    ['clean.doubles', 4, 'Maintainerr', 'deletes'], ['clean.join', 4], ['clean.gone', 4, 'Maintainerr', 'deletes'], ['orphans.on', 4, 'Cleanuparr']] },
  { id: 'self', title: 'Audiograft itself', icon: 'robot', c: '#8fd3f5', items: [['atlas.on', 0, '', 'reads'], ['chapters.library', 2], ['update.auto', 1]] },
];
const DOWN = ['queue.stalled', 'queue.useless', 'queue.not_better', 'queue.import_waiting', 'download.pause_torrents', 'compare.on', 'atlas.on', 'update.auto'];
export const LEVELS = [
  ['watch', 'Only look', 'Nothing changes anywhere'], ['check', 'Check my films', 'Finds the damaged ones'], ['careful', 'Improve my films', 'The other programs are left alone'],
  ['line', 'Only the downloads', 'Unblocks the line, leaves the films'], ['balanced', 'Balanced', 'Films and downloads'], ['all', 'Everything', 'With the tidying, which deletes'],
];
const AT = { watch: 0, check: 1, careful: 2, balanced: 3, all: 4 };
export const wantedAt = (level, k, from) => (level === 'line' ? DOWN.includes(k) : from <= AT[level]);

// A switch as it is seen: the ones of the line of Radarr/Sonarr only work when that line is looked after at all.
export const isOn = (vals, k) => (!!vals[k] !== !!ROWS[k]?.inv) && (!k.startsWith('queue.') || !!vals['queue.on']);
const LINE = ['queue.stalled', 'queue.useless', 'queue.not_better', 'queue.import_waiting', 'queue.too_heavy'];
export function turn(vals, put, k, on) {
  if (!k.startsWith('queue.')) { put(k, on !== !!ROWS[k]?.inv); return; }
  const now = LINE.map((x) => (x === k ? on : isOn(vals, x))); // read before anything is written
  LINE.forEach((x, i) => put(x, now[i]));
  put('queue.on', now.some(Boolean));
}
export function setLevel(vals, put, level, groups = POWERS) {
  for (const g of groups) for (const [k, from] of g.items) turn(vals, put, k, wantedAt(level, k, from));
}
export const levelOf = (vals, groups = POWERS) => LEVELS.map((l) => l[0]).find((l) => groups.every((g) => g.items.every(([k, from]) => isOn(vals, k) === wantedAt(l, k, from)))) ?? '';

const V = 'preferences.video.', A = 'preferences.audio.';
const LOSSLESS = 'truehd_atmos, truehd, dts_x, dtshd_ma, flac, pcm';
export const STYLES = {
  image: [
    ['Finest picture', 'Up to 80% of the Remux', { [V + 'keep_mine']: false, [V + 'remux_cap.enabled']: true, [V + 'remux_cap.percent']: 80, [V + 'remux_cap.floor']: 40, [V + 'codec_order']: 'hevc, av1, h264', [V + 'resolution_order']: '2160p, 1080p', [V + 'kbps_pick']: 'highest' }],
    ['Balanced', 'Half of the Remux, AV1 first', { [V + 'keep_mine']: false, [V + 'remux_cap.enabled']: true, [V + 'remux_cap.percent']: 50, [V + 'remux_cap.floor']: 25, [V + 'codec_order']: 'av1, hevc, h264', [V + 'resolution_order']: '2160p, 1080p', [V + 'kbps_pick']: 'highest' }],
    ['Small files', '1080p, a quarter of the Remux', { [V + 'keep_mine']: false, [V + 'remux_cap.enabled']: true, [V + 'remux_cap.percent']: 25, [V + 'remux_cap.floor']: 12, [V + 'codec_order']: 'av1, hevc, h264', [V + 'resolution_order']: '1080p, 720p', [V + 'kbps_pick']: 'lowest' }],
    ['Every television', 'HEVC then H.264, AV1 last', { [V + 'keep_mine']: false, [V + 'remux_cap.enabled']: true, [V + 'remux_cap.percent']: 50, [V + 'remux_cap.floor']: 25, [V + 'codec_order']: 'hevc, h264, av1', [V + 'resolution_order']: '2160p, 1080p', [V + 'kbps_pick']: 'highest' }],
    ['My picture stays', 'Only the sound is improved', { [V + 'keep_mine']: true }],
  ],
  sound: [
    ['Home theatre', 'The best format, always', { [A + 'first']: 'codec', 'search.hunt_best_sound': true, [A + 'remove_codecs']: '', [A + 'keep_light']: true, [A + 'everywhere']: true }],
    ['Most speakers', '7.1 before a better format', { [A + 'first']: 'channels', 'search.hunt_best_sound': true, [A + 'remove_codecs']: '', [A + 'keep_light']: true, [A + 'everywhere']: true }],
    ['Light sound', 'No lossless track', { [A + 'first']: 'codec', 'search.hunt_best_sound': false, [A + 'remove_codecs']: LOSSLESS, [A + 'keep_light']: true, [A + 'everywhere']: true }],
    ['Only what is missing', 'Adds the languages you lack', { [A + 'first']: 'codec', 'search.hunt_best_sound': false, [A + 'remove_codecs']: '', [A + 'any_sound']: true }],
  ],
  subs: [
    ['Only my languages', 'The others are removed', { 'clean.subtitles': true, 'clean.keep_my_subtitles': true }],
    ['Keep everything', 'Nothing is removed', { 'clean.subtitles': false, 'clean.keep_my_subtitles': true }],
    ['With Bazarr', 'It completes and sets the time', { 'clean.subtitles': true, 'clean.keep_my_subtitles': true, 'bazarr.sync': true, 'bazarr.free_sites': true }],
  ],
  down: [
    ['Fast', '4 films at once', { 'search.protocol_priority': 'usenet', concurrency: 4 }],
    ['Quiet', 'One film at a time', { 'search.protocol_priority': 'usenet', concurrency: 1 }],
    ['Usenet only', 'Never a torrent', { 'search.protocol_priority': 'usenet_only' }],
    ['Torrents only', 'Never Usenet', { 'search.protocol_priority': 'torrent_only' }],
  ],
  pace: [
    ['Day and night', 'Everything by itself', { auto_search: true, mode: 'auto' }],
    ['It asks me', 'You accept each change', { auto_search: true, mode: 'semi' }],
    ['On demand', 'Only the films you choose', { auto_search: false }],
  ],
  safe: [
    ['Safest', 'Everything is read, originals kept', { 'integrity.new': true, 'integrity.library': true, 'integrity.quick': false, 'checks.verify_video_hash': true, 'after.keep_backup': true }],
    ['Balanced', 'A quick look first when it is long', { 'integrity.new': true, 'integrity.library': true, 'integrity.quick': true, 'checks.verify_video_hash': true, 'after.keep_backup': false }],
    ['Fastest', 'Only the new films', { 'integrity.new': true, 'integrity.library': false, 'integrity.quick': true, 'checks.verify_video_hash': false, 'after.keep_backup': false }],
  ],
  clean: [
    ['Nothing', 'Everything stays', { 'clean.library': false, 'clean.posters': false, 'clean.doubles': false, 'clean.gone': false, 'orphans.on': false }],
    ['Light', 'The files, never the films', { 'clean.library': true, 'clean.posters': true, 'clean.doubles': false, 'clean.gone': false, 'orphans.on': false }],
    ['Complete', 'Doubles and lost films too', { 'clean.library': true, 'clean.posters': true, 'clean.doubles': true, 'clean.gone': true, 'orphans.on': true }],
  ],
};
const flat = (v) => String(v ?? '').replace(/\s/g, '');
export const wears = (vals, set) => Object.entries(set).every(([k, v]) => flat(vals[k]) === flat(v));
