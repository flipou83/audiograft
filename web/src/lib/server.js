// Turns the server's English messages into French (see server-fr.js). In English nothing is changed.
import FR from './server-fr.js';
import { tidy } from './names.js';

const exact = new Map();
const patterns = [];
const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const VAR = /%%|%\+?\.?\d*[dfsvqwx]/g;
for (const [en, fr] of FR) {
  const parts = en.split(VAR);
  const marks = en.match(VAR) ?? [];
  if (marks.every((m) => m === '%%')) { exact.set(en.replace(/%%/g, '%'), fr); continue; }
  let re = esc(parts[0]);
  let fixed = parts[0].length;
  marks.forEach((m, i) => {
    if (m === '%%') re += '%';
    else re += /d$/.test(m) ? '([+-]?\\d+)' : /f$/.test(m) ? '([+-]?\\d+(?:\\.\\d+)?)' : '([\\s\\S]*?)';
    re += esc(parts[i + 1]);
    fixed += parts[i + 1].length;
  });
  if (fixed >= 3) patterns.push({ re: new RegExp('^' + re + '$'), fr, fixed });
}
// the most precise sentences first
patterns.sort((a, b) => b.fixed - a.fixed);

const units = (s) => s.replace(/(\d)\.(\d+)(?= ?(GB|MB|Go|Mo|Mb\/s|TB| s\b| h\b))/g, '$1,$2').replace(/(\d) ?GB\b/g, '$1 Go').replace(/(\d) ?MB\b/g, '$1 Mo');

// track lists name their language in English ("English TrueHD 5.1")
const LANGS = { English: 'Anglais', French: 'Français', Spanish: 'Espagnol', German: 'Allemand', Italian: 'Italien', Portuguese: 'Portugais', Japanese: 'Japonais', Korean: 'Coréen', Chinese: 'Chinois', Russian: 'Russe', Dutch: 'Néerlandais', Swedish: 'Suédois', Danish: 'Danois', Norwegian: 'Norvégien', Finnish: 'Finnois', Polish: 'Polonais', Arabic: 'Arabe', Turkish: 'Turc' };
const languages = (s) => s.replace(new RegExp('\\b(' + Object.keys(LANGS).join('|') + ')\\b(?= )', 'g'), (m) => LANGS[m]);

function one(s, depth) {
  const hit = exact.get(s);
  if (hit !== undefined) return hit;
  for (const p of patterns) {
    const m = p.re.exec(s);
    if (m) {
      const out = p.fr.replace(/\{(\d+)\}/g, (_, i) => sentence(m[+i] ?? '', depth + 1));
      return out.startsWith('Audio') ? languages(out) : out;
    }
  }
  return null;
}

// a message, possibly indented, or several messages glued together
function sentence(s, depth) {
  if (!s || depth > 3) return s;
  const [, lead, body] = /^(\s*(?:[•·→✓✗-]\s+)?)([\s\S]*)$/.exec(s);
  const whole = one(body, depth);
  if (whole !== null) return lead + whole;
  for (const sep of [' | ', ' · ', '; ', ' — ']) {
    if (!body.includes(sep)) continue;
    let found = false;
    const out = body.split(sep).map((x) => { const r = one(x, depth); if (r !== null) found = true; return r ?? x; });
    if (found) return lead + out.join(sep);
  }
  const prefix = /^([^:]{2,60}): ([\s\S]+)$/.exec(body);
  if (prefix) {
    const a = one(prefix[1], depth);
    const b = one(prefix[2], depth);
    if (a !== null || b !== null) return lead + (a ?? prefix[1]) + ' : ' + (b ?? prefix[2]);
  }
  return s;
}

// The same sentences come back every few seconds (the journal, the notes): each is worked out once. There are hundreds
// of patterns, so this is what keeps the page light on a phone or an old computer.
const done = new Map();
export function fr(s) {
  let out = done.get(s);
  if (out !== undefined) return out;
  out = tidy(translated(s));
  if (done.size >= 6000) done.clear(); // never grows without end
  done.set(s, out);
  return out;
}

function translated(s) {
  // a journal line starts with its date: the sentence comes after
  const dated = /^(\d{4}-\d\d-\d\d \d\d:\d\d )([\s\S]*)$/.exec(s);
  if (dated) return dated[1] + fr(dated[2]);
  // a note may hold several lines: each one is a sentence of its own
  return units(s.split('\n').map((l) => sentence(l, 0) === l && l.endsWith('.') ? sentence(l.slice(0, -1), 0) + '.' : sentence(l, 0)).join('\n'));
}

// the fields of the server's answers that hold sentences meant to be read
const TEXT = new Set(['msg', 'message', 'note', 'step', 'detail', 'details', 'proposal', 'title', 'hypotheses', 'try_first', 'explain', 'why',
  'story', 'said', 'text', 'what', 'name', 'label', 'reason', 'error', 'log', 'journal', 'advice', 'decision', 'lines', 'notes', 'err', 'done', 'release_note', 'cause_text', 'gpu_problem', 'tip', 'messages']);
// never translated: the person's own files and settings
const SKIP = new Set(['path', 'release', 'settings', 'preferences', 'item_key', 'key']);

export function translate(data, key = '', french = true) {
  if (typeof data === 'string') return TEXT.has(key) ? (french ? fr(data) : key === 'title' ? data : tidy(data)) : data;
  if (Array.isArray(data)) return data.map((x) => translate(x, key, french));
  if (data && typeof data === 'object') {
    const out = {};
    for (const [k, v] of Object.entries(data)) out[k] = SKIP.has(k) ? v : translate(v, k, french);
    // the journal is filtered on its original wording
    if (typeof data.msg === 'string') out.raw = data.msg;
    return out;
  }
  return data;
}
