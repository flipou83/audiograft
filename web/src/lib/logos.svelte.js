// The pictures the owner puts in place of the names of the formats (settings, Appearance). Whatever their size, they are
// made alike here: the background and the empty edges are taken out, then all get the same height.
import { api } from './api.js';
import { t } from './i18n.svelte.js';

export const logos = $state({ all: {} }); // format -> { src, tone, mono }
export async function loadLogos() { try { await show(await api('/api/logos')); } catch { /* the names stay */ } }

// SDR has no logo of its own anywhere: this one was drawn for this page, in plain heavy letters, to stand beside the others.
const SDR = 'data:image/svg+xml,' + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 150 62" width="300" height="124"><g fill="none" stroke="#fff" stroke-width="12" stroke-linejoin="round"><path d="M42 10H20a10.5 10.5 0 0 0 0 21h12a10.5 10.5 0 0 1 0 21H8"/><path d="M61 10v42h12a21 21 0 0 0 0-42z"/><path d="M111 58V10h18a12 12 0 0 1 0 24h-18m13 0 16 24"/></g></svg>');
export const logoOf = (k) => logos.all[k] ?? (k === 'sdr' && Object.keys(logos.all).length ? { src: SDR, tone: 'light', mono: true, drawn: true } : undefined);

// Some names are two things: the codec and Atmos, Dolby Vision and HDR10+. Each has its picture, put side by side.
const PARTS = { truehd_atmos: ['truehd', 'atmos'], ddp_atmos: ['ddp', 'atmos'], dv_hdr10plus: ['dv', 'hdr10plus'] };
// The logos of Dolby are two lines of small letters: on a track their names are written large instead.
export const WORDS = { truehd_atmos: ['TRUEHD', 'ATMOS'], ddp_atmos: ['DD+', 'ATMOS'], truehd: ['TRUEHD'], ddp: ['DD+'], ac3: ['DD'], atmos: ['ATMOS'] };
// Names that hold too much for a small picture: the logo of DTS in full size, and the rest written beside it.
export const WITH = { dtshd_ma: ['dts', 'HD MA'], dtshd_hra: ['dts', 'HD HR'], dts_x: ['dts', 'X'] };
export const partsOf = (k) => (logoOf(k) ? [k] : PARTS[k]?.some(logoOf) ? PARTS[k] : null);
export const isPair = (k) => k in PARTS;

// A picture is read on any pill: one that is too close to the colour behind it is turned light or dark, its shape stays.
export const filterOn = (logo, ink) => ((logo.tone === 'dark') !== (ink === '#fff') ? '' : logo.mono ? `brightness(0)${ink === '#fff' ? ' invert(1)' : ''}` : 'invert(1) hue-rotate(180deg)');

// what the server keeps, cleaned again: the pictures put there by an older version may still have their background
async function show(all) {
  const out = {};
  await Promise.all(Object.entries(all).map(async ([k, x]) => {
    const src = `/api/logos/${k}?v=${x.rev}`;
    out[k] = { src, tone: x.tone, mono: false };
    try {
      const m = made(await open(src));
      if (m) out[k] = { src: m.canvas.toDataURL('image/png'), tone: m.tone, mono: m.mono, white: whiten(m.canvas, m.tone, m.mono) };
    } catch { /* as it is */ }
  }));
  logos.all = out;
}

const HIGH = 96, WIDE = 520; // kept three times larger than it is shown, for the fine screens

async function open(file) {
  const src = typeof file === 'string' ? file : URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = src;
    await img.decode();
    let w = img.naturalWidth || 800, h = img.naturalHeight || 400; // (a drawing without a size of its own)
    const k = /svg/.test(file.type) ? Math.max(1, 1200 / w) : Math.min(1, 1600 / Math.max(w, h));
    const c = document.createElement('canvas');
    c.width = w = Math.round(w * k);
    c.height = h = Math.round(h * k);
    c.getContext('2d', { willReadFrequently: true }).drawImage(img, 0, 0, w, h);
    return c;
  } finally { if (src !== file) URL.revokeObjectURL(src); }
}

const lum = (r, g, b) => r * 0.3 + g * 0.59 + b * 0.11;

// Takes the background out and finds the part that holds something. The background is the colour of the four corners when
// they agree, or white when most of the edge is white (a white card with round corners).
export function clean(data, w, h) {
  const d = data.data, at = (x, y) => (y * w + x) * 4;
  const far = (i, c) => Math.abs(d[i] - c[0]) + Math.abs(d[i + 1] - c[1]) + Math.abs(d[i + 2] - c[2]);
  const box = (min) => {
    let x0 = w, y0 = h, x1 = -1, y1 = -1;
    for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) if (d[at(x, y) + 3] >= min) {
      if (x < x0) x0 = x; if (x > x1) x1 = x; if (y < y0) y0 = y; if (y > y1) y1 = y;
    }
    return x1 < 0 ? null : { x: x0, y: y0, w: x1 - x0 + 1, h: y1 - y0 + 1 };
  };
  const all = box(40);
  if (!all) return null;
  let back = null;
  const corners = [at(0, 0), at(w - 1, 0), at(0, h - 1), at(w - 1, h - 1)], first = [...d.slice(corners[0], corners[0] + 3)];
  if (corners.every((i) => d[i + 3] > 250 && far(i, first) < 24)) back = first;
  else {
    let white = 0, n = 0;
    const look = (x, y) => { const i = at(x, y); n++; if (d[i + 3] > 200 && Math.min(d[i], d[i + 1], d[i + 2]) > 232) white++; };
    for (let x = all.x; x < all.x + all.w; x++) { look(x, all.y + 1 < h ? all.y + 1 : all.y); look(x, Math.max(0, all.y + all.h - 2)); }
    for (let y = all.y; y < all.y + all.h; y++) { look(Math.min(w - 1, all.x + 1), y); look(Math.max(0, all.x + all.w - 2), y); }
    if (white > n * 0.5) back = [255, 255, 255];
  }
  // the colour it is drawn in, and whether it is the only one
  const core = [];
  for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 200 && (!back || far(i, back) > 240)) core.push(i);
  if (!core.length) for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 100 && (!back || far(i, back) > 90)) core.push(i);
  if (!core.length) return null;
  const mid = (k) => { const v = Uint8Array.from(core, (i) => d[i + k]).sort(); return v[v.length >> 1]; };
  const ink = [mid(0), mid(1), mid(2)];
  const mono = core.filter((i) => far(i, ink) < 130).length > core.length * 0.96;
  if (mono) { // one colour: what is between it and the background is only the softness of the edges
    const l = lum(...ink), b = back ?? (l < 110 ? [255, 255, 255] : l > 170 ? [0, 0, 0] : null);
    const v = b && ink.map((x, k) => x - b[k]), len = b && v.reduce((s, x) => s + x * x, 0);
    for (let i = 0; i < d.length; i += 4) {
      if (!d[i + 3]) continue;
      if (b) d[i + 3] = Math.round(d[i + 3] * Math.max(0, Math.min(1, ((d[i] - b[0]) * v[0] + (d[i + 1] - b[1]) * v[1] + (d[i + 2] - b[2]) * v[2]) / len)));
      [d[i], d[i + 1], d[i + 2]] = ink;
    }
  } else if (back) {
    for (let i = 0; i < d.length; i += 4) {
      const f = far(i, back);
      if (f >= 120) continue;
      const a = Math.max(0, (f - 24) / 96);
      for (let k = 0; k < 3 && a > 0.05; k++) d[i + k] = Math.max(0, Math.min(255, back[k] + (d[i + k] - back[k]) / a));
      d[i + 3] = Math.round(d[i + 3] * a);
    }
  }
  const b = box(40);
  if (!b) return null;
  let light = 0, n = 0;
  for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 128) { light += lum(d[i], d[i + 1], d[i + 2]); n++; }
  return { ...b, mono, tone: light / Math.max(1, n) > 120 ? 'light' : 'dark' };
}

function made(c) {
  const g = c.getContext('2d');
  const data = g.getImageData(0, 0, c.width, c.height);
  const box = clean(data, c.width, c.height);
  if (!box) return null;
  g.putImageData(data, 0, 0);
  const k = Math.min(HIGH / box.h, WIDE / box.w);
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(box.w * k));
  canvas.height = HIGH; // the same height for all, a wide one stays in the middle
  const o = canvas.getContext('2d');
  o.imageSmoothingQuality = 'high';
  o.drawImage(c, box.x, box.y, box.w, box.h, 0, Math.round((HIGH - box.h * k) / 2), canvas.width, Math.round(box.h * k));
  return { canvas, tone: box.tone, mono: box.mono };
}

// The same drawing in white, whatever its colours: all the sounds then look alike on black. A drawing cut out of a plate
// (the black letters on the white plate of DTS) keeps the letters, not the plate.
export function whiten(c, tone, mono) {
  const w = c.width, h = c.height, g = c.getContext('2d'), im = g.getImageData(0, 0, w, h), d = im.data;
  const a = new Float32Array(w * h);
  for (let i = 0, p = 0; p < a.length; i += 4, p++) {
    const l = lum(d[i], d[i + 1], d[i + 2]) / 255, v = d[i + 3] / 255;
    a[p] = mono ? v : v * Math.max(0, Math.min(1, ((tone === 'light' ? l : 1 - l) - 0.08) * 2.4));
  }
  let x0 = 0, y0 = 0, x1 = w, y1 = h;
  const rows = [], cols = [];
  for (let y = 0; y < h; y++) { let n = 0; for (let x = 0; x < w; x++) if (a[y * w + x] > 0.5) n++; if (n > w * 0.5) rows.push(y); }
  for (let x = 0; x < w; x++) { let n = 0; for (let y = 0; y < h; y++) if (a[y * w + x] > 0.5) n++; if (n > h * 0.4) cols.push(x); }
  const top = rows[0], end = rows.at(-1), left = cols[0], right = cols.at(-1);
  if (rows.length > h * 0.5 && cols.length > w * 0.5) {
    let edge = 0, seen = 0; // a plate is full all along its edge
    const look = (x, y) => { seen++; if (a[y * w + x] > 0.5) edge++; };
    for (let x = left; x <= right; x++) { look(x, top + 1); look(x, end - 1); }
    for (let y = top; y <= end; y++) { look(left + 1, y); look(right - 1, y); }
    if (edge > seen * 0.85) {
      const m = Math.max(2, Math.round((end - top) * 0.05));
      [x0, y0, x1, y1] = [left + m, top + m, right + 1 - m, end + 1 - m];
      for (let p = 0; p < a.length; p++) a[p] = 1 - a[p];
    }
  }
  let bx0 = x1, by0 = y1, bx1 = x0, by1 = y0;
  for (let y = y0; y < y1; y++) for (let x = x0; x < x1; x++) if (a[y * w + x] > 0.35) { bx0 = Math.min(bx0, x); bx1 = Math.max(bx1, x); by0 = Math.min(by0, y); by1 = Math.max(by1, y); }
  if (bx1 <= bx0 || by1 <= by0) return null;
  const o = document.createElement('canvas');
  o.width = bx1 - bx0 + 1; o.height = by1 - by0 + 1;
  const n = o.getContext('2d'), out = n.createImageData(o.width, o.height);
  for (let y = 0; y < o.height; y++) for (let x = 0; x < o.width; x++) {
    const i = (y * o.width + x) * 4;
    out.data[i] = out.data[i + 1] = out.data[i + 2] = 255;
    out.data[i + 3] = Math.round(255 * a[(y + by0) * w + x + bx0]);
  }
  n.putImageData(out, 0, 0);
  return o.toDataURL('image/png');
}

export async function putLogo(key, file) {
  let c;
  try { c = await open(file); } catch { throw new Error(t('This picture could not be read')); }
  const m = made(c);
  if (!m) throw new Error(t('This picture is empty'));
  const blob = await new Promise((r) => m.canvas.toBlob(r, 'image/png'));
  const res = await fetch(`/api/logos/${key}?tone=${m.tone}`, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: blob });
  if (!res.ok) throw new Error((await res.json().catch(() => null))?.message ?? `${res.status}`);
  await show(await res.json());
}
export async function dropLogo(key) { await show(await api('/api/logos/' + key, 'DELETE')); }
