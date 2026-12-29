// The API is at an address of its own, which differs by environment:
// /config.js, served beside this page, says it (window.API_URL). The sign-in
// in front of both sends its cookie with every call, so there is no token to
// handle here. Every error of the API is {"error": "..."}; call throws it as
// an Error.

/** address is where path (/items) is at the API. */
export const address = (path) => (globalThis.API_URL || '/api/') + path.replace(/^\//, '');

/** call sends method to the API's path with body as JSON, and returns the answer's JSON. */
export async function call(method, path, body, fetchImpl = fetch) {
  const res = await fetchImpl(address(path), {
    method,
    credentials: 'include',
    redirect: 'manual', // to the sign-in, which only a page can follow
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401 || res.type === 'opaqueredirect') {
    // The sign-in has run out: load the page again, which signs in again.
    location.reload();
    throw new Error('sign in again');
  }
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) throw new Error((data && data.error) || `${res.status}`);
  return data;
}

export const get = (path, f) => call('GET', path, undefined, f);
export const post = (path, body, f) => call('POST', path, body, f);
export const put = (path, body, f) => call('PUT', path, body, f);
export const del = (path, f) => call('DELETE', path, undefined, f);
