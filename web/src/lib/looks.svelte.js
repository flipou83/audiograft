// What each one chose to see, and how: kept on this device. A value that is not here is worth the one of USUAL.
const KEY = 'ag-looks';
export const USUAL = { barStep: 60, barBy: 'files', barWidth: 26, enter: 'spring', elastic: true };
// how things arrive: a wave, a spring, a light, or nothing
export const ENTERS = [['calm', 'Calm'], ['spring', 'Spring'], ['light', 'Light'], ['none', 'None']];
// how long a column of the History lasts, in minutes
export const STEPS = [15, 30, 60, 120, 180, 240, 360, 480, 720, 1440, 10080];

const read = () => {
  const l = { ...USUAL };
  try {
    const was = JSON.parse(localStorage.getItem(KEY)) ?? {};
    for (const k in USUAL) if (typeof was[k] === typeof USUAL[k]) l[k] = was[k];
  } catch { /* private mode, or nothing yet */ }
  if (!STEPS.includes(l.barStep)) l.barStep = USUAL.barStep;
  return l;
};
export const looks = $state(read());
const wear = () => { document.documentElement.dataset.enter = looks.enter; };
wear();
export function setLook(k, v) {
  looks[k] = v;
  wear();
  dispatchEvent(new Event('ag-looks'));
  try { localStorage.setItem(KEY, JSON.stringify(looks)); } catch { /* until the page is closed */ }
}
