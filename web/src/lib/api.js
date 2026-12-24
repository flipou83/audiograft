import { i18n } from './i18n.svelte.js';
import { translate } from './server.js';

// the server speaks English: its sentences are translated here, in one place, when the page is in French
export const localize = (data) => (i18n.lang === 'fr' ? translate(data) : data);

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
    if (!res.ok) throw new Error(`${res.status} ${res.statusText}`);
    return localize(await res.json());
  } catch (e) {
    if (e.name === 'AbortError') throw new Error('no answer from Audiograft');
    throw e;
  } finally {
    clearTimeout(timer);
  }
}
