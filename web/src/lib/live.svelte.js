// What the closed lines of the unified page show without being opened. Every number comes from the server, nothing is invented.
import { api } from './api.js';

export const live = $state({ snap: null, act: null, sum: { hour: null, day: null, week: null }, doctor: null, lastLine: '', trouble: '' });
// the period shown by the counters that change between hour, day and week (shared, so they all turn together)
export const per = $state({ idx: 0 });
export const PERIODS = ['hour', 'day', 'week'];

// Several parts of the page need the same answer: it is asked once, whoever asks first. now = after pressing a button.
let asked = 0, asking = null;
export function loadAct(now = false) {
  if (!now && (asking || Date.now() - asked < 2500)) return asking ?? Promise.resolve();
  asked = Date.now();
  asking = (async () => {
    try { live.act = await api('/api/activity'); live.trouble = ''; } catch (e) { live.trouble = String(e.message ?? e); }
    asking = null;
  })();
  return asking;
}
// the last line of the journal, shown while the journal is closed (one line, not the whole journal)
export async function loadLast() {
  try {
    const last = (await api('/api/engine/logs?limit=1'))?.[0];
    if (last) live.lastLine = last.msg;
  } catch { /* keep */ }
}
export async function loadSum() {
  try { // one answer holds the hour, the day and the week
    const s = await api('/api/summary?period=day&tz=' + new Date().getTimezoneOffset(), 'GET', undefined, 30000);
    for (const p of PERIODS) live.sum[p] = s;
  } catch { /* keep */ }
}
export async function loadDoctor() {
  try { live.doctor = await api('/api/doctor', 'GET', undefined, 30000); } catch { /* keep */ }
}

// what still holds changes that were typed and not saved (each entry answers yes or no)
export const unsaved = new Set();
