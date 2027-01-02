// How much work is under way and how long it still takes: what is asked first when an update waits for it.
// A file that waits for a torrent is apart: it can take days, and nothing waits for it.
export function workOf(act) {
  const running = (act?.jobs ?? []).filter((j) => (j.job?.status ?? j.status) === 'running');
  const torrents = running.filter((j) => j.torrent).length;
  const files = running.filter((j) => !j.torrent);
  // seconds left for each one at work: known for the assembly and the check; for a download, its slowest version
  const left = (j) => j.job?.rail?.eta || j.line?.eta || Math.max(0, ...(j.job?.downloads?.items ?? []).filter((i) => i.state === 'run').map((i) => i.eta ?? 0)) || null;
  const active = files.filter((j) => !(j.line?.place > 0)).map(left).filter(Boolean);
  // those in line for the check go one after the other: each is counted as long as the one being read, from its first picture
  let all = active.length ? Math.max(...active) : null;
  for (const line of ['check', 'sound', 'assembly']) {
    const now = files.find((j) => j.line?.line === line && !j.line.place && j.line.eta);
    const wait = files.filter((j) => j.line?.line === line && j.line.place > 0).length;
    if (now && wait) all = Math.max(all ?? 0, now.line.eta + (wait * now.line.eta * 100) / Math.max(1, 100 - now.line.pct));
  }
  return { files: files.length, torrents, first: active.length ? Math.min(...active) : null, all };
}
// "~1 h 05": short enough for a title
export const about = (s) => {
  const m = Math.max(1, Math.round(s / 60));
  return '~' + (m < 60 ? m + ' min' : Math.floor(m / 60) + ' h' + (m % 60 ? ' ' + String(m % 60).padStart(2, '0') : ''));
};

// The pieces of a plan: your file first (what stays, what goes away), then what is added.
const TURN = { kept: 0, removed: 2, added: 4 };
const inOrder = (parts) => parts.map((p, i) => [TURN[p.act] + (p.video ? 0 : 1), i, p]).sort((a, b) => a[0] - b[0] || a[1] - b[1]).map((x) => x[2]);
// When the picture changes, the old one and the new one are one thing to show: {act: 'change', was, now, from}.
export function withChange(parts) {
  const was = parts.find((p) => p.act === 'removed' && p.video), now = parts.find((p) => p.act === 'added' && p.video);
  const l = inOrder(parts);
  return was && now ? [{ act: 'change', was: was.video, now: now.video, from: now.from, note: now.note }, ...l.filter((p) => !p.video)] : l;
}
