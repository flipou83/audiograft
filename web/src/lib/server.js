// Turns the server's English messages into the language of the page (see ../lang). In English nothing is changed.
import { colon, dec, form, i18n, serverWords, unit } from './i18n.svelte.js';
import { langName, tidy } from './names.js';

const exact = new Map([['radarr', 'Radarr'], ['sonarr', 'Sonarr']]); // (the server names them by their code)
const patterns = [];
const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const VAR = /%%|%\+?\.?\d*[dfsvqwx]/g;
for (const [en, said] of Object.entries(serverWords())) {
  const parts = en.split(VAR);
  const marks = en.match(VAR) ?? [];
  if (marks.every((m) => m === '%%')) { exact.set(en.replace(/%%/g, '%'), said); continue; }
  let re = esc(parts[0]);
  let fixed = parts[0].length;
  marks.forEach((m, i) => {
    if (m === '%%') re += '%';
    else re += /d$/.test(m) ? '([+-]?\\d+|N)' : /f$/.test(m) ? '([+-]?\\d+(?:\\.\\d+)?|N)' : '([\\s\\S]*?)'; // (N: the doctor hides the numbers)
    re += esc(parts[i + 1]);
    fixed += parts[i + 1].length;
  });
  if (fixed >= 3) patterns.push({ re: new RegExp('^' + re + '$'), said, fixed, marks: marks.filter((m) => m !== '%%'), sound: en.startsWith('Audio') });
}
// the most precise sentences first
patterns.sort((a, b) => b.fixed - a.fixed);

// "3.5 GB" as the page writes it
const POINT = dec(1.5)[1];
const units = (s) => s.replace(/(\d)\.(\d+)(?= ?(GB|MB|TB|Go|Mo|To|ГБ|МБ|ТБ|Mb\/s)| s\b| h\b)/g, (_, a, b) => a + POINT + b)
  .replace(/(\d) ?(GB|MB|TB)\b/g, (_, n, u) => n + ' ' + unit(u));

// track lists name their language in English ("English TrueHD 5.1")
const LANGS = { English: 'eng', French: 'fra', Spanish: 'spa', German: 'deu', Italian: 'ita', Portuguese: 'por', Japanese: 'jpn', Korean: 'kor', Chinese: 'zho', Russian: 'rus', Dutch: 'nld', Swedish: 'swe', Danish: 'dan', Norwegian: 'nor', Finnish: 'fin', Polish: 'pol', Arabic: 'ara', Turkish: 'tur' };
const NAMES = new RegExp('\\b(' + Object.keys(LANGS).join('|') + ')\\b(?= )', 'g');
const languages = (s) => s.replace(NAMES, (m) => langName(LANGS[m]));

function one(s, depth) {
  const hit = exact.get(s);
  if (hit !== undefined) return hit;
  for (const p of patterns) {
    const m = p.re.exec(s);
    if (m) {
      const out = p.said.replace(/\{(\d+)(?:\|([^}]*))?\}/g, (_, i, forms) => {
        const v = m[+i] ?? '';
        if (forms) return form(forms, Number(v));
        return /[fv]$/.test(p.marks[i - 1]) && /^[+-]?\d+\.\d+$/.test(v) ? v.replace('.', POINT) : sentence(v, depth + 1);
      });
      return p.sound ? languages(out) : out;
    }
  }
  return null;
}

// a message, possibly indented, or several messages glued together
// complete: only a sentence known from end to end (never half in one language, half in the other)
function sentence(s, depth, complete = false) {
  if (!s || depth > 3) return s;
  const [, lead, body] = /^(\s*(?:[•·→✓✗-]\s+)?)([\s\S]*)$/.exec(s);
  const whole = one(body, depth);
  if (whole !== null) return lead + whole;
  if (complete) return s;
  for (const sep of [' | ', ' · ', '; ', ' — ']) {
    if (!body.includes(sep)) continue;
    let found = false;
    const out = body.split(sep).map((x) => { const r = one(x, depth); if (r !== null) found = true; return r ?? x; });
    if (found) return lead + out.join(sep);
  }
  const prefix = /^([^:]{2,60}): ([\s\S]+)$/.exec(body);
  if (prefix) {
    const a = one(prefix[1], depth);
    const b = sentence(prefix[2], depth + 1);
    if (a !== null || b !== prefix[2]) return lead + (a ?? prefix[1]) + colon + b;
  }
  return s;
}

// The same sentences come back every few seconds (the journal, the notes): each is worked out once. There are hundreds
// of patterns, so this is what keeps the page light on a phone or an old computer.
const done = new Map();
function said(s) {
  let out = done.get(s);
  if (out !== undefined) return out;
  out = tidy(translated(s));
  if (done.size >= 6000) done.clear(); // never grows without end
  done.set(s, out);
  return out;
}

function translated(s) {
  // a journal line starts with its date: the sentence comes after
  const dated = /^((?:\d{4}-\d\d-\d\d )?\d\d:\d\d(?::\d\d)? )([\s\S]*)$/.exec(s);
  if (dated) return dated[1] + said(dated[2]);
  // a note may hold several lines: each one is a sentence of its own
  return units(s.split('\n').map((l) => sentence(l, 0) === l && l.endsWith('.') ? sentence(l.slice(0, -1), 0) + '.' : sentence(l, 0)).join('\n'));
}

// the fields of the server's answers that hold sentences meant to be read
const TEXT = new Set(['msg', 'message', 'note', 'step', 'detail', 'details', 'proposal', 'title', 'hypotheses', 'try_first', 'explain', 'why',
  'story', 'said', 'text', 'what', 'name', 'label', 'reason', 'error', 'log', 'journal', 'advice', 'decision', 'lines', 'notes', 'err', 'done', 'release_note', 'cause_text', 'gpu_problem', 'tip', 'messages']);
// never translated: the person's own files and settings
const SKIP = new Set(['path', 'release', 'settings', 'preferences', 'item_key', 'key']);

const english = i18n.lang === 'en';
// The lines of the journal are only all translated in French. Elsewhere those that are not stay in English, whole.
const partial = i18n.lang !== 'fr';
const line = (s) => { const m = /^(\d{4}-\d\d-\d\d \d\d:\d\d )?([\s\S]*)$/.exec(s); return tidy((m[1] ?? '') + units(sentence(m[2], 0, true))); };
export function translate(data, key = '') {
  if (typeof data === 'string') return TEXT.has(key) ? (!english ? (partial && key === 'msg' ? line(data) : said(data)) : key === 'title' ? data : tidy(data)) : data;
  if (Array.isArray(data)) return data.map((x) => translate(x, key));
  if (data && typeof data === 'object') {
    const out = {};
    const film = 'arr_id' in data || 'item_key' in data || 'key' in data || 'guid' in data || 'gain' in data; // its title is a name, not a sentence
    for (const [k, v] of Object.entries(data)) out[k] = SKIP.has(k) || (film && k === 'title') ? v : translate(v, k);
    // the journal is filtered on its original wording
    if (typeof data.msg === 'string') out.raw = data.msg;
    return out;
  }
  return data;
}
