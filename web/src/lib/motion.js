// Movements of the page. "auto" does what the device asks: an iPhone set to "Reduce motion" shows none.
const KEY = 'ag-motion';
const calm = () => typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
export const wish = () => { try { return localStorage.getItem(KEY) ?? 'auto'; } catch { return 'auto'; } };
export const moves = () => (wish() === 'on' ? true : wish() === 'off' ? false : !calm());
export const deviceIsCalm = calm;
export function applyMotion() { document.documentElement.classList.toggle('mv', moves()); }
export function setMotion(v) {
  try { localStorage.setItem(KEY, v); } catch { /* private mode */ }
  applyMotion();
  dispatchEvent(new Event('ag-looks'));
}
