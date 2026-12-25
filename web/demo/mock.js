// DEMO ONLY: an invented library that answers in the place of the server, so that the page can be shown without one.
import real from './real.json';

const GB = 1e9, T0 = Date.now();
// ?freeze: the figures stand still, to compare two pictures
const gone = () => (location.search.includes('freeze') ? 50 : (Date.now() - T0) / 1000);
const past = (s) => T0 / 1000 - s;
const A = (cls, lang, ch) => ({ cls, lang, ch, channels: ch });
const V = (codec, res, hdr) => ({ codec, res, hdr });
const cur = (video, ...audio) => ({ video, audio });
// a figure that climbs from a to b, then starts again (slowly: a page that is looked at for a few minutes moves on)
const climb = (a, b, secs) => a + ((gone() / secs) % 1) * (b - a);
const wave = (mid, amp, secs) => mid + amp * Math.sin(gone() / secs);

const TITLES = ['Blade Runner 2049 (2017)', 'Dune : deuxième partie (2024)', "Le Seigneur des anneaux : La Communauté de l'anneau (2001)", 'Mad Max: Fury Road (2015)', 'Incendies (2010)', 'Interstellar (2014)', 'Heat (1995)', 'Alien (1979)',
  "Le Fabuleux Destin d'Amélie Poulain (2001)", 'Arrival (2016)', 'Oppenheimer (2023)', 'The Grand Budapest Hotel (2014)', 'Mommy (2014)', 'Ronin (1998)', 'La Haine (1995)', 'Sicario (2015)', 'Ran (1985)', 'C.R.A.Z.Y. (2005)', 'Collateral (2004)', 'Whiplash (2014)',
  'Severance S02E01', 'Severance S02E02', 'Severance S02E03', 'Severance S02E04', 'Severance S02E05', 'Andor S01E01', 'Andor S01E02', 'Andor S01E03', 'The Bear S03E01', 'Foundation S02E07', 'Shōgun S01E04', 'Chernobyl S01E05'];
const FILES = Array.from({ length: 96 }, (_, i) => {
  const title = TITLES[i % TITLES.length].replace(/S(\d+)E(\d+)$/, (m, s, e) => (i < 32 ? m : `S${s}E${String(+e + 5 * Math.floor(i / 32)).padStart(2, '0')}`));
  const film = !/S\d+E\d+$/.test(title);
  const kinds = [cur(V('hevc', '2160p', 'dv_hdr10plus'), A('truehd_atmos', 'eng', 8), A('ddp', 'fra', 6)), cur(V('av1', '2160p', 'hdr10'), A('ddp_atmos', 'eng', 6), A('ac3', 'fra', 6)),
    cur(V('h264', '1080p', 'sdr'), A('dts', 'eng', 6)), cur(V('hevc', '1080p', 'sdr'), A('dtshd_ma', 'eng', 8), A('dts', 'fra', 6), A('ac3', 'fra', 6)), cur(V('h264', '1080p', 'sdr'), A('aac', 'fra', 2), A('aac', 'eng', 2))];
  return { key: (film ? 'radarr-' : 'sonarr-') + (i + 1), app: film ? 'radarr' : 'sonarr', title, path: (film ? '/data/movies/' : '/data/tv/') + title, size: (film ? 9 + (i * 7) % 24 : 2 + (i * 3) % 5) * GB,
    status: i % 23 === 22 ? 'error' : 'analysed', arr_score: 1200 + (i * 137) % 4200, ...kinds[i % 5],
    job: { status: ['done', 'up_to_date', 'no_source', 'running', 'done', 'failed'][i % 6], attempts: i % 9 === 5 ? 3 : 1, target: [], step: '', progress: null } };
});

const dl = (...items) => ({ items, total: items.length, done: items.filter((i) => i.state === 'done').length });
function jobs() {
  const p = climb(12, 96, 240), q = climb(3, 60, 300);
  return [
    { key: 'radarr-1', title: TITLES[0], stage: 'process', slot: 1, status: 'running', progress: p, since: 512, idle: 1, size: 14.2 * GB, times: { prepare: 41, ready: 96 }, current: FILES[2], plan: { target_size: 21.6 * GB, arr_score_cur: 1450, arr_score: 3980, explain: [] },
      job: { status: 'running', stages: [], downloads: dl({ state: 'run', phase: 'download', pct: p, speed: 142, eta: 260, gives: [{ video: V('hevc', '2160p', 'dv_hdr10plus') }, { audio: A('truehd_atmos', 'eng', 8) }] }, { state: 'done', pct: 100, gives: [{ audio: A('ddp', 'fra', 6) }] }) } },
    { key: 'radarr-3', title: TITLES[2], stage: 'process', slot: 2, status: 'running', progress: q, since: 188, idle: 2, size: 18.9 * GB, times: { prepare: 38, ready: 12 }, current: FILES[3], plan: { target_size: 27.1 * GB, explain: [] },
      job: { status: 'running', stages: [], downloads: dl({ state: 'run', phase: 'download', pct: q, speed: 96, eta: 610, gives: [{ video: V('av1', '2160p', 'hdr10') }] }, { state: 'wait', pct: 0, gives: [{ audio: A('dtshd_ma', 'fra', 6) }] }) } },
    { key: 'radarr-11', title: TITLES[10], stage: 'process', slot: 3, status: 'running', progress: 100, since: 940, idle: 1, size: 22 * GB, times: { prepare: 52, ready: 4 }, current: FILES[1], plan: { target_size: 19.4 * GB, explain: [] },
      job: { status: 'running', stages: [], downloads: dl({ state: 'run', phase: 'post', sub: 'unpack', pct: 0, gives: [{ video: V('hevc', '2160p', 'hdr10') }] }) } },
    { key: 'radarr-7', title: TITLES[6], stage: 'finalize', status: 'running', progress: 64, since: 71, idle: 0, size: 11 * GB, current: FILES[2], plan: { target_size: 17.8 * GB, explain: [] },
      job: { status: 'running', stages: [], reading: { mbs: 612, eta: 34 }, parts: [{ kind: 'video', pct: 100, note: 'Verified' }, { kind: 'audio', ...A('truehd', 'eng', 6), pct: 100, note: 'Synced' }, { kind: 'audio', ...A('ddp', 'fra', 6), pct: climb(20, 100, 60), note: 'Verifying' }, { kind: 'final', pct: 0, note: 'Waiting' }] } },
    { key: 'sonarr-21', title: TITLES[20], stage: 'finalize', status: 'running', progress: 40, since: 210, idle: 0, size: 3.2 * GB, line: { line: 'check', place: 0, of: 3, fps: 412, eta: 310 }, current: FILES[4], plan: { target_size: 4.6 * GB, explain: [] },
      job: { status: 'running', stages: [], parts: [{ kind: 'final', pct: 100, note: 'Done' }, { kind: 'check', pct: climb(8, 99, 200), note: 'Verifying' }] } },
    ...[13, 14].map((i, k) => ({ key: FILES[i].key, title: FILES[i].title, stage: 'prepare', slot: k + 1, status: 'running', progress: 30 + 30 * k, since: 14 + 9 * k, step: 'Searching', job: { status: 'running', stages: [] } })),
  ];
}
const activity = () => ({ ...real['/api/activity'], confirmed: true, auto_search: true, mode: 'auto', jobs: jobs(),
  ready: FILES.slice(14, 21).map((f, i) => ({ key: f.key, title: f.title, size: f.size, times: { ready_at: past(60 * (i + 1)) } })), next: FILES.slice(22, 30).map((f) => ({ key: f.key, title: f.title, size: f.size })),
  recent: FILES.slice(4, 20).map((f, i) => ({ key: f.key, title: f.title, status: i % 7 === 5 ? 'failed' : 'done', times: { prepare: 40, ready: 60, download: 700, assemble: 120 },
    chips: { ts: past(600 * (i + 1)), before: f.size, after: f.size + (i % 3 ? 1 : -1) * (1 + i % 5) * GB, video: f.video.codec, added: ['x', 'y'].slice(0, 1 + (i % 2)), note: i % 7 === 5 ? 'No usable source this time' : '' } })),
  worker: { ...real['/api/activity'].worker, concurrency: 4, ready: 7, next_total: 412, paused: false, workers: { prepare: 4, process: 4, finalize: 2 }, feeder: { text: 'Searching', due: 412 },
    lanes: { prepare: { running: 2 }, process: { running: 3 }, finalize: { running: 2 } }, queues: { auto: true, downloads: 4, ready_ahead: 8, prepare: 4, why: 'balanced', log: [] } } });

const windows = { hour: { changed: 4, nothing: 3, failed: 0, audio: 5, net: 6.2 * GB }, day: { changed: 63, nothing: 41, failed: 3, audio: 88, net: 112 * GB }, week: { changed: 391, nothing: 260, failed: 17, audio: 540, net: 684 * GB } };
const summary = () => ({ ...real['/api/summary?period=day&tz=300'], windows, changed: 2184, nothing: 1306, failed: 41, size_before: 21.4e12, size_after: 23.1e12, gained: 1.9e12, lost: 3.6e12, score_gain: 512340, score_n: 2100, audio_added: { TrueHD: 402, 'DTS-HD': 331, 'DD+': 905, AC3: 260 }, audio_removed: 77,
  moved: { 'h264 → hevc': 911, 'h264 → av1': 402, 'hevc → av1': 288 }, library: { hevc: 2710, h264: 1902, av1: 1188 }, series: Array.from({ length: 7 }, (_, i) => ({ t: past(86400 * i), n: [63, 58, 71, 44, 66, 39, 50][i], net: [112, -31, 88, 140, -12, 63, 97][i] * GB, audio: [88, 71, 95, 60, 81, 50, 72][i] })) });
const server = () => ({ ...real['/api/server'], cpu: wave(62, 14, 9), iowait: 6, cores: 4, mem_used: 21.4, mem_total: 64, down: wave(1980, 320, 7), down_max: 3000, lib_read: wave(1400, 500, 6), lib_write: wave(900, 300, 11), lib_max: 10000, gpu: wave(71, 18, 5), gpu_on: true,
  disk: { free_gb: 812, total_gb: 1863, keep_gb: 200, low: false }, steps: [{ n: 1, name: 'Assembly' }, { n: 1, name: 'Video check' }], check: { busy: true, title: TITLES[20], pct: 41, fps: 412, speed: 17.2, gpu: true, waiting: 2 }, blocks: [] });
const finding = (id, severity, title, count) => ({ id, severity, title, count, recent: 2, last_hour: 0, hypotheses: [], try_first: [], examples: [], files: count, healed: count - 2 });
const doctor = { ...real['/api/doctor'], report: { ...real['/api/doctor'].report, fail_rate: 0.04, failed_24h: 3, applied_24h: 63, findings: [finding('a', 'high', 'Files that failed 5 times or more', 12), finding('b', 'medium', 'The disk cleanup removed a download the file still needed', 2)] } };
const CHANGES = FILES.filter((f) => f.status !== 'error').map((f, i) => ({ id: 1000 - i, item_key: f.key, title: f.title, app: f.app, ts: past(1500 * (i + 1)), outcome: 'applied', size_before: f.size, size_after: f.size + (i % 3 ? 1 : -1) * (1 + i % 6) * GB, score_before: 1100 + i, score_after: 3900 + i,
  video_before: 'H264 1080p', video_after: i % 2 ? 'HEVC 2160p Dolby Vision HDR10+' : 'AV1 2160p HDR10', audio_before: ['English DTS 5.1'], audio_after: ['English TrueHD Atmos 7.1', 'French DD+ 5.1', 'English DTS 5.1'], added: ['English TrueHD Atmos 7.1', 'French DD+ 5.1'], removed: [], sources: null, note: '' }));
const bilan = { bilan: { files: 63, size_before: 640 * GB, size_after: 752 * GB, gained: 41 * GB, lost: 153 * GB, bigger: 44, video_from: { H264: 41, HEVC: 22 }, video_to: { HEVC: 38, AV1: 25 }, audio_added: { TrueHD: 21, 'DTS-HD': 12, 'DD+': 55 }, languages_added: { fra: 47, eng: 9 }, failed: 3, nothing: 41 }, causes: { sync: 2, video: 1 }, period: 'day',
  repair: [{ key: 'radarr-8', title: TITLES[7], cause: 'sync', tries: 1, max: 3, next: past(-2400), note: '' }] };
const PREVIEW = { points: { nice: 8, important: 20, required: 20, critical: 100 }, bitrate_max: 12, versions: [{ name: 'Version A', total: 212, ok: true, why: [], rows: [] }, { name: 'Version B', total: 248, ok: true, why: [], rows: [] }] };
const LOG = ['Start-up checks: all good', 'Working out the best combination', 'Searching through Prowlarr', 'Checking that the sound lines up', 'SABnzbd downloads resumed', 'Checking the integrity of the new file', 'Sonarr: reading the series', 'Checking that it is the same film'];
const logs = (n) => Array.from({ length: n }, (_, i) => ({ id: 900 - i, ts: past(38 * i), item_key: '', level: i % 11 === 6 ? 'warning' : 'info', msg: LOG[i % 8] }));

function answer(url, method) {
  const u = new URL(url, 'http://demo');
  const p = u.pathname, q = u.searchParams;
  if (p === '/api/score-preview') return PREVIEW;
  if (method !== 'GET') return { ok: true, message: '', queued: 0 };
  if (p === '/api/state') return { ...real['/api/state'], items: 5800, files: { best: 2417, improved: 2184, todo: 1158, failed: 41 }, mode: 'auto', sonarr: true, release: '2.16' };
  if (p === '/api/activity') return activity();
  if (p === '/api/summary') return summary();
  if (p === '/api/server') return server();
  if (p === '/api/doctor') return doctor;
  if (p === '/api/history-bilan') return bilan;
  if (p === '/api/engine/logs') return logs(q.get('limit') ? +q.get('limit') : 60);
  if (p === '/api/logs') return [];
  if (p === '/api/update-check') return { running: '2.16', newer: false, auto: true };
  if (p === '/api/stats') return { total: 5800, codecs: { hevc: 2710, h264: 1902, av1: 1188 }, status: { analysed: 5760, error: 12, new: 28 } };
  if (p === '/api/changes') {
    const rows = q.get('outcome') === 'applied' ? CHANGES.filter((r) => r.title.toLowerCase().includes((q.get('q') ?? '').toLowerCase())) : CHANGES.slice(3, 9);
    return { rows: rows.slice(+q.get('offset'), +q.get('offset') + +q.get('limit')), total: rows.length, counts: { applied: 2184, failed: 41, nothing: 1306 } };
  }
  if (p === '/api/items') {
    let l = FILES.filter((f) => (q.get('app') === 'all' || f.app === q.get('app')) && f.title.toLowerCase().includes((q.get('q') ?? '').toLowerCase()));
    if (q.get('filter') === 'h264') l = l.filter((f) => f.video.codec === 'h264');
    if (q.get('filter') === 'error') l = l.filter((f) => f.status === 'error');
    return { items: l.slice(+q.get('offset'), +q.get('offset') + +q.get('limit')), total: l.length === FILES.length ? 5800 : l.length, counts: { all: 5800, lossy: 1430, h264: 1902, sdr: 3110, error: 12, new: 28 } };
  }
  if (p.startsWith('/api/programs/')) {
    const r = { ...real[p], error: undefined, on: true, version: '5.9' };
    if (p.endsWith('prowlarr')) Object.assign(r, { used: 900, best_pct: 71, best: ['Indexeur A', 'Indexeur B'], indexers: ['Indexeur A', 'Indexeur B', 'Indexeur C', 'EZTV', 'YTS'].map((key, i) => ({ key, on: true, protocol: i > 2 ? 'torrent' : 'usenet', asked: 900 - i * 90, had: 400 - i * 80, secs: 1.2 + i, fails: i * 3 })) });
    if (/sab|qbit|tdarr/.test(p)) Object.assign(r, { speed: 238, now: TITLES.slice(0, 3), finished: 214, free_gb: 812 });
    if (p.endsWith('radarr') || p.endsWith('sonarr')) Object.assign(r, { ...(p.endsWith('sonarr') ? real['/api/programs/radarr'] : {}), files: p.endsWith('radarr') ? 2310 : 3490, best: 1180, formats: 64, profiles: [{ id: 1, name: 'Films 2160p', files: 1900, min: 0, formats: [] }, { id: 2, name: 'Films 1080p', files: 410, min: 0, formats: [] }] });
    return r;
  }
  if (p === '/api/atlas') return { files: 5800, mapped: 4210, better: 1158, other: 212, none: 2417, blank: 423, home: ['Spottarr', 'bitmagnet'], kinds: {}, best: FILES.slice(8, 28).map((f, i) => ({ title: f.title, better: ['codec: h264 -> av1', '+ en TrueHD Atmos (lossless)', 'resolution: 1080p -> 2160p'][i % 3], from: 'Spottarr', gain: 60 - i, other: false })) };
  if (p === '/api/setup') { const r = structuredClone(real[p]); for (const k in r.programs) r.programs[k].on = k !== 'tdarr'; return r; }
  const same = Object.keys(real).find((k) => k.split('?')[0] === p);
  if (same) return real[same];
  if (/\/detail$/.test(p)) return real['/api/items/radarr-1/detail'];
  return {};
}
window.fetch = async (url, o = {}) => {
  await new Promise((r) => setTimeout(r, 25));
  const body = JSON.stringify(answer(String(url), o.method ?? 'GET'));
  return new Response(body, { status: 200, headers: { 'Content-Type': 'application/json' } });
};
window.EventSource = class { addEventListener() {} close() {} };
