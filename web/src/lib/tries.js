// One line for each thing a film is to receive, however many versions were tried to get it. A version that failed is no
// line of its own: it is one more sign beside the line it was meant for.
const keyOf = (g) => (g.video ? 'video' : [g.audio?.lang, g.audio?.cls, g.audio?.ch].join('|'));

// signOf: where one version is. fail | done | run | post (repaired, unpacked) | wait
const signOf = (i) => (i.state === 'run' ? (i.phase === 'post' ? 'post' : i.phase === 'queued' ? 'wait' : 'run') : i.state);

// wanted: [{ video | audio, tries: [sign…], lost }]. lost = every version of it failed, and no other one is coming.
export function wanted(items) {
  const out = [];
  for (const i of items.filter((x) => x.state !== 'fail')) for (const g of i.gives ?? []) out.push({ ...g, key: keyOf(g), tries: [signOf(i)] });
  const alive = out.length;
  for (const i of items.filter((x) => x.state === 'fail')) {
    for (const g of i.gives ?? []) {
      const key = keyOf(g), same = out.filter((w) => w.key === key);
      // two tracks of the same kind: the one that is still on its way is the one that is tried again
      const at = same.find((w) => w.lost) ?? same.find((w) => w.tries.at(-1) !== 'done') ?? same[0];
      if (!at) out.push({ ...g, key, tries: ['fail'], lost: true });
      else if (at.lost) at.tries.push('fail');
      else at.tries.splice(at.tries.length - 1, 0, 'fail');
    }
  }
  const first = (w) => (w.video ? 0 : 1);
  return [...out.slice(0, alive), ...out.slice(alive)].sort((a, b) => first(a) - first(b));
}
