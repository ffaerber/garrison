// The API at api.garrison.<domain>, called with the person's sign-in (the cookie
// holds for every name under the domain), and its live feed.
import { apiBase } from './garrison.js';
import { sseReader } from './chat.js';

export const base = apiBase(location, import.meta.env.VITE_API);

// ApiError carries the API's reason, in plain words.
export class ApiError extends Error {
  constructor(status, message, body) {
    super(message);
    this.status = status;
    this.body = body;
  }
}

// A read whose answer never comes is asked for once more, then given up:
// one that got lost left its page at "Loading…" until someone reloaded it.
const readLimit = 30000;

async function call(method, path, body, again = method === 'GET') {
  let r, text;
  const headers = { Accept: 'application/json' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  try {
    r = await fetch(base + path, { method, credentials: 'include', cache: 'no-store', headers,
      signal: method === 'GET' ? AbortSignal.timeout(readLimit) : undefined,
      body: body === undefined ? undefined : JSON.stringify(body) });
    text = await r.text();
  } catch (e) {
    if (e.name === 'TimeoutError') {
      if (again) return call(method, path, body, false);
      throw new ApiError(0, 'Garrison takes too long to answer. Reload the page to try again.');
    }
    // The sign-in in front answers a lapsed session with a redirect the
    // browser may not follow across sites: sign in again from here.
    throw new ApiError(0, 'Garrison cannot be reached, or your sign-in lapsed. Reload the page.');
  }
  let answer;
  try { answer = text ? JSON.parse(text) : null; } catch { answer = null; }
  if (!r.ok) throw new ApiError(r.status, answer?.error || text.trim() || `the API answered ${r.status}`, answer);
  return answer;
}

export const get = (path) => call('GET', path);

// send sends body as it is (a recording, JSON), with type, and answers the
// response, or throws the API's reason: for answers that are not JSON.
export async function send(method, path, body, type) {
  let r;
  try {
    r = await fetch(base + path, { method, credentials: 'include', cache: 'no-store',
      headers: type ? { 'Content-Type': type } : {}, body });
  } catch {
    throw new ApiError(0, 'Garrison cannot be reached, or your sign-in lapsed. Reload the page.');
  }
  if (!r.ok) {
    const text = await r.text();
    let answer;
    try { answer = JSON.parse(text); } catch { answer = null; }
    throw new ApiError(r.status, answer?.error || text.trim() || `the API answered ${r.status}`, answer);
  }
  return r;
}
// post, put and del send body, if any, as JSON.
export const post = (path, body) => call('POST', path, body);
export const put = (path, body) => call('PUT', path, body);
export const del = (path) => call('DELETE', path);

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

// followBuild follows a build of ns/repo as it runs, from the log's byte
// from: more of its log to onLog(text), its state and steps to
// onBuild(build), and onEnd() once it is over, when the stream stops. The
// browser reconnects by itself, from the last of the log it got. Returns
// a function that stops it.
export function followBuild(ns, repo, id, from, { onLog, onBuild, onEnd }) {
  const es = new EventSource(`${base}/v1/builds/${encodeURIComponent(ns)}/${encodeURIComponent(repo)}/${id}/stream?from=${from || 0}`, { withCredentials: true });
  es.addEventListener('log', (m) => onLog(JSON.parse(m.data)));
  es.addEventListener('build', (m) => onBuild(JSON.parse(m.data)));
  es.addEventListener('end', () => { es.close(); onEnd && onEnd(); });
  return () => es.close();
}

// stream sends a request whose answer is a stream of Server-Sent Events
// (a chat's turn), calling onEvent(kind, data) with each as it comes.
// Resolves true when the stream ended, false when there was none (204).
export async function stream(method, path, body, onEvent) {
  let r;
  const headers = { Accept: 'text/event-stream' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  try {
    r = await fetch(base + path, { method, credentials: 'include', cache: 'no-store', headers,
      body: body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw new ApiError(0, 'Garrison cannot be reached, or your sign-in lapsed. Reload the page.');
  }
  if (r.status === 204) return false;
  if (!r.ok) {
    const text = await r.text();
    let answer;
    try { answer = JSON.parse(text); } catch { answer = null; }
    throw new ApiError(r.status, answer?.error || text.trim() || `the API answered ${r.status}`, answer);
  }
  const read = sseReader(onEvent);
  const reader = r.body.getReader();
  const decoder = new TextDecoder();
  for (;;) {
    let chunk;
    // A connection lost mid-stream ends it: the caller sees no done event
    // and follows the turn again.
    try { chunk = await reader.read(); } catch { break; }
    if (chunk.done) break;
    read(decoder.decode(chunk.value, { stream: true }));
  }
  return true;
}
