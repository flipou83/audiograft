// What the closed lines of the unified page show without being opened. Every number comes from the server, nothing is invented.
import { api } from './api.js';

export const live = $state({ act: null, sum: { hour: null, day: null, week: null }, doctor: null, lastLine: '' });
// the period shown by the counters that change between hour, day and week (shared, so they all turn together)
export const per = $state({ idx: 0 });
export const PERIODS = ['hour', 'day', 'week'];

export async function loadAct() {
  try { live.act = await api('/api/activity'); } catch { /* keep the last values */ }
  try {
    const l = await api('/api/engine/logs');
    const last = (l ?? []).slice().sort((a, b) => b.ts - a.ts)[0];
    if (last) live.lastLine = last.msg;
  } catch { /* keep */ }
}
export async function loadSum() {
  for (const p of PERIODS) {
    try { live.sum[p] = await api('/api/summary?period=' + p + '&tz=' + new Date().getTimezoneOffset(), 'GET', undefined, 30000); } catch { /* keep */ }
  }
}
export async function loadDoctor() {
  try { live.doctor = await api('/api/doctor', 'GET', undefined, 30000); } catch { /* keep */ }
}
