// Notifications on this device (docs/notifications.md): what the browser
// can do, and turning its subscription into what the API keeps.

// KINDS are what a person can be told of, as the API names them.
export const KINDS = [
  { id: 'waits', says: 'Something waits for me', more: 'an agent asks me something, or a change is mine to approve or merge' },
  { id: 'done', says: 'An agent wrote to me', more: 'an answer, or work I asked for is done' },
  { id: 'alerts', says: 'Something is wrong in my units', more: 'an alert, or a deploy that failed' },
];

// ability says what stands between this browser and notifications: '' for
// nothing, 'home-screen' for an iPhone or iPad whose page is not on the home
// screen yet, 'blocked' if the person said no before, 'insecure' without a
// certificate the browser trusts, 'none' if it cannot.
export function ability(w) {
  const n = w.navigator;
  // An iPad says it is a Mac; only it has a touch screen.
  const apple = /iPhone|iPad|iPod/.test(n.userAgent) || (/Macintosh/.test(n.userAgent) && n.maxTouchPoints > 1);
  const installed = n.standalone === true || !!w.matchMedia?.('(display-mode: standalone)').matches;
  if (apple && !installed) return 'home-screen';
  if (!w.isSecureContext) return 'insecure';
  if (!n.serviceWorker || !w.PushManager || !w.Notification) return 'none';
  if (w.Notification.permission === 'denied') return 'blocked';
  return '';
}

// deviceName names the browser as a person would, from its user agent.
export function deviceName(ua) {
  const browser = /Edg(e|A|iOS)?\//.test(ua) ? 'Edge' : /OPR\//.test(ua) ? 'Opera' : /SamsungBrowser/.test(ua) ? 'Samsung Internet'
    : /Firefox|FxiOS/.test(ua) ? 'Firefox' : /Chrome|CriOS/.test(ua) ? 'Chrome' : /Safari/.test(ua) ? 'Safari' : 'Browser';
  const on = /iPhone|iPod/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android' : /Windows/.test(ua) ? 'Windows'
    : /Macintosh/.test(ua) ? 'Mac' : /CrOS/.test(ua) ? 'ChromeOS' : /Linux/.test(ua) ? 'Linux' : '';
  return on ? `${browser} on ${on}` : browser;
}

// keyBytes is the API's key as the browser takes it.
export function keyBytes(key) {
  const s = atob(key.replaceAll('-', '+').replaceAll('_', '/'));
  return Uint8Array.from(s, (c) => c.charCodeAt(0));
}

// sameKey says whether a subscription was made with key: one of an earlier
// installation is of no use.
export function sameKey(buffer, key) {
  if (!buffer) return true; // the browser does not say
  const a = new Uint8Array(buffer), b = keyBytes(key);
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

// deviceID is this subscription's device in the API's list, made as there
// (deviceID in control-plane/internal/home/push.go).
export async function deviceID(endpoint) {
  const sum = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(endpoint));
  return [...new Uint8Array(sum).slice(0, 16)].map((b) => b.toString(16).padStart(2, '0')).join('');
}
