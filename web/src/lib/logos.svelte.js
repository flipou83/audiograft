// The pictures the owner puts in place of the names of the formats (settings, Appearance). Whatever their size, they are
// made alike here, before they are sent: the empty edges are cut, then all get the same height.
import { api } from './api.js';
import { t } from './i18n.svelte.js';

export const logos = $state({ all: {} }); // format -> { tone, rev }
export async function loadLogos() { try { logos.all = await api('/api/logos'); } catch { /* the names stay */ } }
export const logoOf = (k) => logos.all[k] && { src: `/api/logos/${k}?v=${logos.all[k].rev}`, tone: logos.all[k].tone };

const HIGH = 96, WIDE = 520; // kept three times larger than it is shown, for the fine screens

async function open(file) {
  const src = URL.createObjectURL(file);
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
  } finally { URL.revokeObjectURL(src); }
}

// The part of the picture that holds something. A picture without transparency has a background: the colour of its corners,
// which is made transparent when the four agree.
export function trim(data, w, h) {
  const d = data.data, at = (x, y) => (y * w + x) * 4;
  const corners = [at(0, 0), at(w - 1, 0), at(0, h - 1), at(w - 1, h - 1)];
  const c = corners[0];
  const near = (a, b) => Math.abs(d[a] - d[b]) + Math.abs(d[a + 1] - d[b + 1]) + Math.abs(d[a + 2] - d[b + 2]);
  if (corners.every((x) => d[x + 3] > 250 && near(x, c) < 24)) {
    const r = d[c], g = d[c + 1], b = d[c + 2];
    for (let i = 0; i < d.length; i += 4) {
      const far = Math.abs(d[i] - r) + Math.abs(d[i + 1] - g) + Math.abs(d[i + 2] - b);
      if (far < 90) d[i + 3] = Math.round(Math.max(0, (far - 24) / 66) * 255); // soft edges stay soft
    }
  }
  let x0 = w, y0 = h, x1 = -1, y1 = -1, light = 0, n = 0;
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) {
    const i = at(x, y);
    if (d[i + 3] < 40) continue;
    if (x < x0) x0 = x;
    if (x > x1) x1 = x;
    if (y < y0) y0 = y;
    if (y > y1) y1 = y;
    light += d[i] * 0.3 + d[i + 1] * 0.59 + d[i + 2] * 0.11;
    n++;
  }
  return n ? { x: x0, y: y0, w: x1 - x0 + 1, h: y1 - y0 + 1, tone: light / n > 110 ? 'light' : 'dark' } : null;
}

export async function putLogo(key, file) {
  let c;
  try { c = await open(file); } catch { throw new Error(t('This picture could not be read')); }
  const g = c.getContext('2d');
  const data = g.getImageData(0, 0, c.width, c.height);
  const box = trim(data, c.width, c.height);
  if (!box) throw new Error(t('This picture is empty'));
  g.putImageData(data, 0, 0);
  const k = Math.min(HIGH / box.h, WIDE / box.w);
  const out = document.createElement('canvas');
  out.width = Math.max(1, Math.round(box.w * k));
  out.height = HIGH; // the same height for all, a wide one stays in the middle
  const o = out.getContext('2d');
  o.imageSmoothingQuality = 'high';
  o.drawImage(c, box.x, box.y, box.w, box.h, 0, Math.round((HIGH - box.h * k) / 2), out.width, Math.round(box.h * k));
  const blob = await new Promise((r) => out.toBlob(r, 'image/png'));
  const res = await fetch(`/api/logos/${key}?tone=${box.tone}`, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: blob });
  if (!res.ok) throw new Error((await res.json().catch(() => null))?.message ?? `${res.status}`);
  logos.all = await res.json();
}
export async function dropLogo(key) { logos.all = await api('/api/logos/' + key, 'DELETE'); }
