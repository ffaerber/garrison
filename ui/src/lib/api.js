// The API at api.<domain>, called with the person's sign-in (the cookie
// holds for every name under the domain), and its live feed.
import { apiBase } from './garrison.js';

export const base = apiBase(location, import.meta.env.VITE_API);

// ApiError carries the API's reason, in plain words.
export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function call(method, path) {
  let r;
  try {
    r = await fetch(base + path, { method, credentials: 'include', cache: 'no-store', headers: { Accept: 'application/json' } });
  } catch {
    // The sign-in in front answers a lapsed session with a redirect the
    // browser may not follow across sites: sign in again from here.
    throw new ApiError(0, 'Garrison cannot be reached, or your sign-in lapsed. Reload the page.');
  }
  const text = await r.text();
  let body;
  try { body = text ? JSON.parse(text) : null; } catch { body = null; }
  if (!r.ok) throw new ApiError(r.status, body?.error || text.trim() || `the API answered ${r.status}`);
  return body;
}

export const get = (path) => call('GET', path);
export const post = (path) => call('POST', path);

// follow listens to the live feed with the filter q from the event after
// (or from now): each event to onEvent, and onReset when too many came at
// once and what is shown should be read again. The browser reconnects by
// itself, from the last event it got. Returns a function that stops it.
export function follow(q, after, { onEvent, onReset, onState }) {
  const params = new URLSearchParams(q);
  if (after) params.set('after', after);
  const es = new EventSource(`${base}/v1/stream?${params}`, { withCredentials: true });
  es.addEventListener('event', (m) => onEvent(JSON.parse(m.data)));
  es.addEventListener('reset', () => onReset && onReset());
  es.onopen = () => onState && onState(true);
  es.onerror = () => onState && onState(false);
  return () => es.close();
}
