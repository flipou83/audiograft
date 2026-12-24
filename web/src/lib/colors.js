// The legend of colours: one colour per step, codec, language and size change. Kept in the browser and applied to the whole page.
export const LEGEND = [
  ['Steps', [['--c-prep', 'Preparation'], ['--c-ready', 'Prepared'], ['--c-dl', 'Download'], ['--c-asm', 'Assembly'], ['--c-done', 'Done'], ['--c-err', 'Error']]],
  ['Video codec', [['--v-av1', 'AV1'], ['--v-hevc', 'HEVC'], ['--v-h264', 'H.264'], ['--v-other', 'Other']]],
  ['Audio codec', [['--a-truehd', 'Dolby TrueHD / Atmos'], ['--a-ddp', 'Dolby Digital Plus'], ['--a-dtshd', 'DTS-HD MA'], ['--a-dtsx', 'DTS:X'], ['--a-dts', 'DTS'], ['--a-ac3', 'Dolby Digital'], ['--a-aac', 'AAC'], ['--a-flac', 'FLAC'], ['--a-opus', 'Opus'], ['--a-other', 'Other']]],
  ['Languages', [['--l-fr', 'French'], ['--l-en', 'English'], ['--l-other', 'Other']]],
  ['Size', [['--s-small', 'Smaller (space won)'], ['--s-big', 'Bigger (space lost)']]],
];
const KEY = 'ag_colors';
export function loadColors() {
  try { return JSON.parse(localStorage.getItem(KEY) ?? '{}'); } catch { return {}; }
}
export function applyColors(m = loadColors()) {
  for (const [k, v] of Object.entries(m)) document.documentElement.style.setProperty(k, v);
}
export function setColor(k, v) {
  const m = loadColors(); m[k] = v;
  try { localStorage.setItem(KEY, JSON.stringify(m)); } catch { /* private mode: the colour lasts until the page is closed */ }
  document.documentElement.style.setProperty(k, v);
}
export function resetColors() {
  try { localStorage.removeItem(KEY); } catch { /* nothing kept */ }
  for (const [, l] of LEGEND) for (const [k] of l) document.documentElement.style.removeProperty(k);
}

// The main colour of the page (the assistant asks for it).
export const ACCENTS = { teal: ['#2dd4bf', '#7ee8d8'], violet: ['#a78bfa', '#cfc1ff'], blue: ['#60a5fa', '#a9cdfd'], coral: ['#fb8f72', '#ffc2b0'] };
export function accent() { try { return localStorage.getItem('ag_accent') ?? 'teal'; } catch { return 'teal'; } }
export function setAccent(k = accent()) {
  const st = document.documentElement.style;
  ['--gold', '--gold2', '--acc'].forEach((n, i) => (k !== 'teal' && ACCENTS[k] ? st.setProperty(n, ACCENTS[k][i ? 1 : 0]) : st.removeProperty(n)));
  try { localStorage.setItem('ag_accent', k); } catch { /* private mode */ }
}
