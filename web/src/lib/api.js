import { i18n } from './i18n.svelte.js';
import { translate } from './server.js';

// the server speaks English: its sentences are translated here, in one place, when the page is in French
export const localize = (data) => translate(data, '', i18n.lang === 'fr');

// One place that talks to the server. Every call has a time limit and turns failures into readable errors.
export async function api(path, method = 'GET', body = undefined, ms = 20000) {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), ms);
  try {
    const res = await fetch(path, {
      method,
      // the server only takes changes from its own page: saying "this is JSON" is how the page proves it
      headers: method === 'GET' ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: ctl.signal,
    });
    if (!res.ok) {
      const j = await res.json().catch(() => null);
      if (res.status === 401 && j?.login) dispatchEvent(new Event('ag-login')); // the session is over: back to the login form
      throw new Error(j?.message ? localize({ message: j.message }).message : `${res.status} ${res.statusText}`);
    }
    return localize(await res.json());
  } catch (e) {
    if (e.name === 'AbortError') throw new Error('no answer from Audiograft');
    throw e;
  } finally {
    clearTimeout(timer);
  }
}

// every repeats a question to the server while the page is looked at, and asks nothing while its tab is hidden (a tab
// left open all day costs the server nothing). Coming back to the tab asks at once. Returns the function that stops it.
export function every(fn, ms) {
  const id = setInterval(() => { if (!document.hidden) fn(); }, ms);
  const back = () => { if (!document.hidden) fn(); };
  document.addEventListener('visibilitychange', back);
  return () => { clearInterval(id); document.removeEventListener('visibilitychange', back); };
}
