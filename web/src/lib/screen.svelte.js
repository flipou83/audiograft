// The screen the page is shown on, and what the page does with it. Nothing here knows the name of a device: what counts
// is how many characters fit across (the "room"), how tall the screen is, and whether it is touched, pointed at or looked
// at from a sofa. A bigger text therefore asks for fewer columns by itself.
import { tick } from 'svelte';

const KEY = 'ag-screen';
const read = () => { try { return JSON.parse(localStorage.getItem(KEY) ?? '{}'); } catch { return {}; } };
const mq = (q) => typeof matchMedia === 'function' && matchMedia(q).matches;
const root = document.documentElement;

export const TEXT = { small: 0.9, normal: 1, large: 1.15, huge: 1.35 };
// what was chosen by hand; everything else is worked out
export const choice = $state({ text: 'normal', dense: false, ...read() });
export const screen = $state({ w: 0, h: 0, dpr: 1, font: 15, room: 0, touch: false, tv: false, low: false, wide: '', cols: 1 });

// ?wide=a|b|c: the three arrangements proposed for a wide screen. Temporary, until one of them is chosen.
const ask = new URLSearchParams(location.search);
const wanted = ['a', 'b', 'c'].includes(ask.get('wide')) ? ask.get('wide') : '';
const TV = /SMART-?TV|Tizen|Web0S|webOS|BRAVIA|GoogleTV|Android TV|AFT[A-Z]|CrKey|HbbTV/i;

// The smallest measures, for a text of 15 px: a part that is read needs 520, the activity beside it 380, the list of the
// parts 190. Two of them and the list therefore need 1080: that is where a wide arrangement begins.
export const WIDE = 1080;

function look() {
  const s = screen;
  s.w = innerWidth;
  s.h = innerHeight;
  s.dpr = devicePixelRatio || 1;
  s.touch = mq('(pointer: coarse)');
  s.tv = ask.get('tv') === '1' || TV.test(navigator.userAgent);
  s.low = s.touch && s.h <= 480 && s.w > s.h; // a phone on its side
  root.toggleAttribute('data-tv', s.tv);
  root.toggleAttribute('data-low', s.low);
  root.toggleAttribute('data-dense', choice.dense);
  root.toggleAttribute('data-device-text', choice.text === 'device');
  root.style.setProperty('--ts', TEXT[choice.text] ?? 1);
  s.font = parseFloat(getComputedStyle(document.body).fontSize) || 15;
  s.room = Math.round((s.w * (s.tv ? 0.9 : 1) * 15) / s.font);
  s.wide = wanted && s.room >= WIDE && (s.h * 15) / s.font >= 480 ? wanted : '';
  // a wall of tiles: one more column each time 480 more fit; upright shutters: closed ones take 48 each, open ones 430 (390 when that makes two)
  const doors = (each) => Math.floor((s.room - 8 * 48 - 24) / each);
  s.cols = s.wide === 'c' ? Math.max(Math.min(2, doors(390)), Math.min(5, doors(430)), 1) : Math.max(1, Math.min(5, Math.floor(s.room / 520)));
  if (s.wide) root.dataset.wide = s.wide; else delete root.dataset.wide;
  root.dataset.cols = s.cols;
}

export function choose(k, v) {
  choice[k] = v;
  try { localStorage.setItem(KEY, JSON.stringify(choice)); } catch { /* private mode: until the page is closed */ }
  look();
}

export function watchScreen() {
  look();
  let id = 0;
  const soon = () => { cancelAnimationFrame(id); id = requestAnimationFrame(() => tick().then(look)); };
  addEventListener('resize', soon);
  addEventListener('orientationchange', soon);
  // another screen, another zoom, a mouse plugged into a tablet
  matchMedia('(pointer: coarse)').addEventListener?.('change', soon);
}
