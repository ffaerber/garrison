// The API, below /api on the same hostname: the sign-in in front of both
// sends its cookie with every call, so there is no token to handle here.
// Every error of the API is {"error": "..."}; call throws it as an Error.

/** call sends method to /api + path with body as JSON, and returns the answer's JSON. */
export async function call(method, path, body, fetchImpl = fetch) {
  const res = await fetchImpl('/api' + path, {
    method,
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401) {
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
