// The sentences of the page: the key is the English one.

// The words the server uses for a state or an event of a file, and how each is said.
const CODES = {
  failed: 'failed', awaiting_approval: 'waiting for your approval', up_to_date: 'nothing better to take', no_source: 'no better version found',
  skipped: 'left alone', done: 'improved', ready: 'ready to download', wanted: 'to be searched', queued: 'in line', running: 'in progress', ok: 'all good',
  auto_retry: 'Tried again by itself', undone: 'Built file replaced', check_retry: 'Checked again', damaged: 'Damaged file',
  file_changed: 'File changed', language_retry: 'Searched again for a language', unwanted_languages: 'Unwanted languages', resumed: 'Resumed',
  archived: 'Archived', avoid: 'Version avoided', cancelled: 'Cancelled', checked_detail: 'Checked in detail', checked_names: 'Checked by the names',
  announced: 'Better version announced', points: 'Points of the sound tracks', tidied: 'Tidying of the library', cleaned: 'Cleaned', chapters: 'Chapters', signs: 'Lines in another language',
  download_failed: 'Download failed', download_removed: 'Download removed', ignored: 'Left alone', manual_retry: 'Started again by you',
  manual_search: 'Searched by you', modified: 'File improved', prepared: 'Prepared', sources: 'Versions found', upgrade_possible: 'Upgrade possible',
  verify_retry: 'Another version tried', upscale_deleted: 'Fake 4K deleted', replace_asked: 'Replacement asked for', stuck: 'Stuck',
};
export const code = (k) => t(CODES[k] ?? k);

// The languages of the page, each under its own name. Its sentences are in ../lang/<code>.json: "ui" for the page, "server" for
// the messages of the server; what is missing there is shown in English. To add a language: one file and one line here.
export const LANGS = [
  ['en', 'English', 'en-CA'], ['fr', 'Français', 'fr-CA'], ['es', 'Español', 'es'], ['de', 'Deutsch', 'de'], ['it', 'Italiano', 'it'],
  ['pt', 'Português (Brasil)', 'pt-BR'], ['nl', 'Nederlands', 'nl'], ['pl', 'Polski', 'pl'], ['sv', 'Svenska', 'sv'], ['ru', 'Русский', 'ru'],
  ['ja', '日本語', 'ja'], ['zh', '简体中文', 'zh-CN'],
];
const known = new Set(LANGS.map((l) => l[0]));

function firstLang() {
  let saved = null;
  try { saved = localStorage.getItem('lang'); } catch { /* private mode */ }
  const asked = [saved, ...(navigator.languages ?? [navigator.language ?? 'en'])];
  return asked.map((l) => String(l ?? '').slice(0, 2).toLowerCase()).find((l) => known.has(l)) ?? 'en';
}

let lang = firstLang();
const files = import.meta.glob('../lang/*.json');
let words = { ui: {}, server: {} };

// French puts a space before : ; ! ? % » and after «. It must not be cut from its sign at the end of a line.
const spaced = (o) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k, v.replace(/ ([:;!?%»])/g, '\u00a0$1').replace(/« /g, '«\u00a0')]));

// The sentences are read before the page is drawn (see main.js), so that no other language flashes by.
export async function loadLang() {
  const file = files[`../lang/${lang}.json`];
  if (file) {
    try {
      words = (await file()).default;
      if (lang === 'fr') words = { ui: spaced(words.ui), server: spaced(words.server) };
    } catch { lang = 'en'; /* the server is restarting: English until the next visit */ }
  }
  document.documentElement.lang = locale();
}
export const serverWords = () => words.server;

export const i18n = {
  get lang() { return lang; },
  // the page is read again: every answer of the server is translated again too
  set lang(v) { try { localStorage.setItem('lang', v); } catch { /* private mode */ } location.reload(); },
};

// numbers and sizes, written the way the language of the page writes them
const DOT = new Set(['en', 'ja', 'zh']);
export function dec(x, digits = 1) {
  const s = Number(x).toFixed(digits);
  return DOT.has(lang) ? s : s.replace('.', ',');
}
const UNITS = { fr: { GB: 'Go', TB: 'To', MB: 'Mo', 'MB/s': 'Mo/s', d: 'j' }, ru: { GB: 'ГБ', TB: 'ТБ', MB: 'МБ', 'MB/s': 'МБ/с', d: 'д', h: 'ч', min: 'мин' },
  it: { d: 'g' }, de: { d: 'T' }, ja: { d: '日', h: '時間', min: '分' }, zh: { d: '天', h: '小时', min: '分' } };
export const unit = (u) => UNITS[lang]?.[u] ?? u;
export const locale = () => LANGS.find((l) => l[0] === lang)[2];

// what comes between a label and its value
export const colon = { fr: '\u00a0: ', ja: '：', zh: '：' }[lang] ?? ': ';

// "file|files" holds the forms that go with a number (one, many; or one, few, many, as Russian and Polish count).
const rules = new Intl.PluralRules(locale());
export function form(s, n) {
  if (!s.includes('|')) return s;
  const l = s.split('|');
  const i = n == null ? -1 : ['one', 'few'].indexOf(rules.select(Math.abs(n)));
  return l[i < 0 ? l.length - 1 : Math.min(i, l.length - 1)];
}
// t gives a sentence in the language of the page; n: the number it goes with, if any
export const t = (key, n) => form(words.ui[key] ?? key, n);
