// One place that talks to the server. Every call has a time limit and turns failures into readable errors.
export async function api(path, method = 'GET', body = undefined, ms = 20000) {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), ms);
  try {
    const res = await fetch(path, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: ctl.signal,
    });
    if (!res.ok) throw new Error(`${res.status} ${res.statusText}`);
    return await res.json();
  } catch (e) {
    if (e.name === 'AbortError') throw new Error('no answer from Audiograft');
    throw e;
  } finally {
    clearTimeout(timer);
  }
}
