// The questions of the start-up assistant, and what each answer writes in the settings. Nothing here is assumed: a
// question without an answer changes nothing. The steps and the "robot" show the same questions in two ways.
import { ADVISED, FINEST, SMALL } from './shares.js';

export const GOALS = {
  best: { codecs: ['av1', 'hevc', 'h264'], res: '4k', hdr: 'best', size: 'mid', langs: ['original'], others: 'keep', sound: 'both', check: 'new', clean: [], after: 'semi', copy: 'no' },
  space: { codecs: ['av1', 'hevc'], res: '4k', hdr: 'best', size: 'light', langs: ['original'], others: 'drop', sound: 'light', check: 'new', clean: ['subs', 'posters', 'commentary'], after: 'semi', copy: 'no' },
  sound: { langs: ['original'], others: 'keep', sound: 'both', check: 'new', clean: [], after: 'semi', copy: 'no' },
  check: { check: 'all', clean: [] },
  compat: { codecs: ['hevc', 'h264'], res: '4k', hdr: 'best', size: 'mid', langs: ['original'], others: 'keep', sound: 'both', check: 'new', clean: [], after: 'semi', copy: 'no' },
  custom: {},
};

const picture = (a) => a.goal !== 'check' && a.goal !== 'sound';
const change = (a) => a.goal !== 'check';
const LANGS = ['original', 'eng', 'fra', 'spa', 'deu', 'ita', 'por', 'nld', 'pol', 'swe', 'rus', 'jpn', 'zho', 'kor', 'ara', 'hin'];

// ask: what the robot says; opts: [value, label, small line]; kind: one | many | list (many, in the order they are picked)
export const STEPS = [
  { id: 'hello', title: 'Welcome', c: '#a5b4fc', qs: [
    { id: 'lang', title: 'Language', ask: 'Hello! Which language shall we use?', part: 'lang' },
    { id: 'color', title: 'Colour', ask: 'Which colour do you like?', opts: [['teal', 'Turquoise'], ['violet', 'Mauve'], ['blue', 'Blue'], ['coral', 'Coral']], now: true },
  ] },
  { id: 'goal', title: 'What do you want to do?', c: '#5eead4', qs: [
    { id: 'goal', title: 'Goal', ask: 'What do you want to use Audiograft for?', tip: 'Each goal fills in the next steps. You can change everything.', opts: [
      ['best', 'Best picture and best sound', 'in a file of a reasonable size'], ['space', 'Save space', 'modern codecs, light sound'],
      ['sound', 'Add languages and better sound', 'your picture stays as it is'], ['check', 'Only check my files', 'finds the damaged ones, replaces nothing'],
      ['compat', 'Plays everywhere', 'no AV1, a Dolby track all devices read'], ['custom', 'I choose everything', '']] },
  ] },
  { id: 'programs', title: 'Your programs', c: '#7dd3fc', qs: [
    { id: 'programs', title: 'Programs', ask: 'Which programs do you already have? I can look for them on your network, or read one of their backups.', part: 'programs' },
  ] },
  { id: 'harmony', title: 'Getting along with your programs', c: '#ff9d7a', qs: [
    { id: 'harmony', title: 'Getting along with your programs', ask: 'May I change these settings in your programs, so that we do not work against each other?', part: 'harmony', tip: 'Each yes is done at once, and can be put back as before in the settings.' },
  ] },
  { id: 'lists', title: 'Lists for your tastes', c: '#2dd4bf', qs: [
    { id: 'lists', title: 'Lists for your tastes', ask: 'What do you like to watch? I can add ready-made lists to Radarr and Sonarr.', part: 'lists', tip: 'You can skip this: it is in the settings too. Nothing is added before you press the button.' },
  ] },
  { id: 'may', title: 'What Audiograft may do', c: '#8fd3f5', qs: [
    { id: 'may', title: 'What Audiograft may do', ask: 'What may I do by myself, besides improving your films? All of it is off until you say so.', part: 'may', tip: 'A level fills in the switches. Each one can be changed, now or later in the settings.' },
  ] },
  { id: 'server', title: 'Your server', c: '#c4b5fd', qs: [
    { id: 'server', title: 'Server', ask: 'Here is what I see of your server.', part: 'server' },
  ] },
  { id: 'picture', title: 'The picture', c: '#fcd34d', when: picture, qs: [
    { id: 'codecs', title: 'Codecs accepted, best first', ask: 'Which video codecs do you accept?', kind: 'many', tip: 'AV1 makes the smallest files, but many televisions made before 2021 cannot play it.', opts: [['av1', 'AV1', 'smallest'], ['hevc', 'HEVC', 'small, widely played'], ['h264', 'H.264', 'bigger, plays everywhere']] },
    { id: 'res', title: 'Resolution', ask: 'Which resolution do you want?', opts: [['4k', '4K first', 'then 1080p'], ['1080', '1080p at most', 'lighter'], ['any', 'As in Radarr and Sonarr', '']] },
    { id: 'hdr', title: 'HDR', ask: 'Does HDR matter to you?', opts: [['best', 'Dolby Vision and HDR10+ first', ''], ['any', 'No preference', ''], ['sdr', 'My screens have no HDR', '']] },
    { id: 'size', title: 'File size', ask: 'How big may the picture be?', tip: 'The limit is a share of the bit rate of the Remux, the untouched copy of the disc.', opts: [['light', 'Small files', '25% of the Remux'], ['mid', 'Balanced', '50% of the Remux'], ['big', 'Finest picture', '80% of the Remux'], ['remux', 'Remux accepted', 'no limit']] },
  ] },
  { id: 'sound', title: 'Sound and languages', c: '#f9a8d4', when: change, qs: [
    { id: 'langs', title: 'Languages wanted, in order', ask: 'Which languages do you want in each film?', kind: 'list', tip: 'Tap them in the order you prefer.', opts: LANGS.map((l) => [l, l === 'original' ? 'Original language' : l]) },
    { id: 'others', title: 'The other languages of a file', ask: 'And the other languages a file already has?', opts: [['keep', 'Keep them', ''], ['drop', 'Remove them', 'smaller files']] },
    { id: 'sound', title: 'Sound quality', ask: 'Which sound do you want?', opts: [['both', 'Lossless and a light track', 'best quality, and plays everywhere'], ['best', 'Lossless only', 'home theatre'], ['light', 'Light tracks only', 'small files'], ['missing', 'Only the missing languages', 'leaves the sound that is there']] },
  ] },
  { id: 'flow', title: 'Treatment', c: '#c9a6ff', when: change, qs: [
    { id: 'anime', title: 'Anime', ask: 'Do you watch anime?', opts: [['no', 'No', 'only films and series'], ['yes', 'Yes', 'they get choices of their own']] },
    { id: 'flow', title: 'Treatment', ask: 'What shall I do with the files I improve? Nothing is encoded again.', part: 'flow', tip: 'Touch a box to see what it does. All of it can be changed later in the settings.' },
  ] },
  { id: 'safe', title: 'Checks and safety', c: '#86efac', qs: [
    { id: 'way', when: change, title: 'Downloads', ask: 'How do you download?', opts: [['usenet_only', 'Usenet only', 'fastest'], ['usenet', 'Usenet, then torrents', ''], ['torrent_only', 'Torrents only', ''], ['arr', 'As in Radarr and Sonarr', '']] },
    { id: 'check', title: 'Check that films are not damaged', ask: 'Which files shall I check from start to end?', opts: [['new', 'Each new file', 'before it replaces yours'], ['all', 'The whole library too', 'slowly, in the background'], ['none', 'None', '']] },
    { id: 'after', when: change, title: 'Before replacing a file', ask: 'Do I ask you before replacing a file?', opts: [['semi', 'Ask me every time', 'safest to begin with'], ['auto', 'Do it by itself', '']] },
    { id: 'copy', when: change, title: 'Copy of the original', ask: 'Do I keep a copy of the original for 7 days?', opts: [['yes', 'Keep it 7 days', 'needs room'], ['no', 'No copy', 'it can be downloaded again']] },
  ] },
  { id: 'ready', title: 'All set', c: '#5eead4', qs: [
    { id: 'start', title: 'How do we begin?', ask: 'All set. How do we begin?', part: 'ready', fresh: true, tip: 'I advise a try on a single film. Nothing else starts before you agree.', opts: [['try', 'Try one film', 'you see before and after'], ['all', 'Start on everything', ''], ['later', 'Only save', 'nothing starts']] },
  ] },
];

export const stepsFor = (a) => STEPS.filter((s) => !s.when || s.when(a)).map((s) => ({ ...s, qs: s.qs.filter((q) => !q.when || q.when(a)) }));
export const asked = (q, a) => (Array.isArray(a[q.id]) ? true : a[q.id] != null);

const ALL = ['av1', 'hevc', 'h264'];
const KINDS = { both: ['lossless_spatial', 'lossless', 'lossy_spatial'], best: ['lossless_spatial', 'lossless'], light: ['lossy_spatial', 'lossy'], missing: [] };
const LOSSLESS = ['truehd_atmos', 'truehd', 'dts_x', 'dtshd_ma', 'flac', 'pcm'];
const TWO = { eng: 'en', fra: 'fr', spa: 'es', deu: 'de', ita: 'it', por: 'pt', nld: 'nl', pol: 'pl', swe: 'sv', rus: 'ru', jpn: 'ja', zho: 'zh', kor: 'ko', ara: 'ar', hin: 'hi' };

// bestChip is the graphics chip that reads the most kinds of films; a film it cannot read still goes to the others.
const bestChip = (l) => [...(l ?? [])].filter((g) => g.ok).sort((x, y) => Object.keys(y.reads ?? {}).length - Object.keys(x.reads ?? {}).length)[0]?.device ?? '';

// startFrom: how many searches and downloads at once to begin with; the server then moves by itself below these numbers.
// A search costs the processor little; a finished download is unpacked, read and compared: that takes cores and a drive.
export function startFrom(b) {
  const drive = Math.min(...(b.drives ?? []).filter((d) => !d.error).map((d) => Math.min(d.write, d.read_all)), Infinity);
  let down = b.cores <= 2 ? 1 : b.cores <= 4 ? 2 : b.cores <= 8 ? 3 : 4;
  if (drive < 60 || (b.mem_gb && b.mem_gb < 4)) down = 1; // a slow share or little memory: one film after the other
  return { concurrency: down, prepare_workers: b.cores <= 2 || (b.mem_gb && b.mem_gb < 4) ? 2 : 4 };
}

// patchFrom turns the answers into settings. fresh: a new installation, where what was not found is also written down.
export function patchFrom(a, machine = null, fresh = false, bench = null) {
  const p = { setup: { done: true } };
  const set = (path, v) => {
    const ks = path.split('.');
    let o = p;
    for (const k of ks.slice(0, -1)) o = o[k] ??= {};
    o[ks.at(-1)] = v;
  };
  const V = 'preferences.video.';
  const A = 'preferences.audio.';
  for (const [k, v] of Object.entries(a.may ?? {})) set(k, v);
  if (a.goal && a.goal !== 'custom') set(V + 'keep_mine', a.goal === 'sound');
  if (picture(a)) {
    if (a.codecs?.length) { set(V + 'codec_order', ALL.filter((c) => a.codecs.includes(c))); set(V + 'codec_ban', ALL.filter((c) => !a.codecs.includes(c))); }
    if (a.res) { set(V + 'resolution_order', { '4k': ['2160p', '1080p'], 1080: ['1080p', '720p'], any: [] }[a.res]); set(V + 'resolution_ban', a.res === '1080' ? ['2160p'] : []); }
    if (a.hdr) { set(V + 'hdr_order', { best: ['dv_hdr10plus', 'dv', 'hdr10plus', 'hdr10', 'sdr'], any: [], sdr: ['sdr', 'hdr10', 'hdr10plus', 'dv_hdr10plus', 'dv'] }[a.hdr]); }
    if (a.size) {
      set(V + 'remux_cap.enabled', a.size !== 'remux');
      for (const [k, v] of Object.entries({ light: SMALL, mid: ADVISED, big: FINEST }[a.size] ?? {})) set(k, v);
      set(V + 'no_remux', a.size !== 'remux');
      set(V + 'kbps_pick', a.size === 'light' ? 'lowest' : 'highest');
    }
  }
  if (change(a)) {
    if (a.langs?.length) { set(A + 'languages', [...a.langs]); set(A + 'keep_original_language', a.langs.includes('original')); }
    if (a.others) set(A + 'keep_other_languages', a.others === 'keep');
    if (a.sound && a.langs?.length) set(A + 'kinds', Object.fromEntries(a.langs.map((l) => [l, KINDS[a.sound]])));
    if (a.sound) { set('search.hunt_best_sound', a.sound === 'both' || a.sound === 'best'); set(A + 'remove_codecs', a.sound === 'light' ? LOSSLESS : []); }
    if (a.way) set('search.protocol_priority', a.way);
    if (a.clean) {
      const keep = (a.langs ?? []).map((l) => TWO[l]).filter(Boolean);
      set('clean.subtitles', a.clean.includes('subs') && keep.length > 0);
      if (keep.length) set('clean.subtitle_languages', keep);
      set('clean.posters', a.clean.includes('posters'));
      set('clean.commentary', a.clean.includes('commentary'));
    }
    if (a.after) set('mode', a.after);
    if (a.copy) { set('after.keep_backup', a.copy === 'yes'); if (a.copy === 'yes') set('after.backup_days', 7); }
  }
  if (a.anime) set('anime.on', a.anime === 'yes');
  if (a.check) { set('integrity.new', a.check !== 'none'); set('integrity.library', a.check === 'all'); }
  if (a.goal === 'check') set('auto_search', false);
  if (fresh) {
    if (bench?.at) for (const [k, v] of Object.entries(startFrom(bench))) set(k, v);
    if (machine) {
      set('integrity.gpu_device', bestChip(machine.gpus));
      if (machine.keep_gb) set('download.keep_free_gb', machine.keep_gb);
    }
    if (a.start === 'try') { set('mode', 'semi'); set('auto_search', false); }
    if (a.start === 'later') set('auto_search', false);
    if (a.start === 'all' && a.goal !== 'check') set('auto_search', true);
  }
  return p;
}
