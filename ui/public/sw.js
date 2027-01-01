// The service worker: it shows what Garrison tells this device while the app
// is closed (docs/notifications.md), and opens the page it is about. It
// keeps nothing of the app: pages and data always come from the machine.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (ev) => ev.waitUntil(self.clients.claim()));

self.addEventListener('push', (ev) => {
  let n = {};
  try { n = ev.data.json(); } catch { /* shown anyway: a browser wants to see something for each message */ }
  ev.waitUntil(self.registration.showNotification(n.title || 'Something new in Garrison', {
    body: n.body || 'Open Garrison to see it.',
    tag: n.tag || 'garrison',
    renotify: true,
    icon: '/icon-192.png',
    badge: '/badge.png',
    data: { path: typeof n.path === 'string' ? n.path : '/inbox' },
  }));
});

self.addEventListener('notificationclick', (ev) => {
  ev.notification.close();
  // Only a page of the app, whatever the message says.
  let to = new URL('/inbox', self.location.origin);
  try {
    const asked = new URL(ev.notification.data.path, self.location.origin);
    if (asked.origin === self.location.origin) to = asked;
  } catch { /* the inbox */ }
  ev.waitUntil((async () => {
    const open = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const c of open) {
      if (new URL(c.url).origin !== self.location.origin) continue;
      try {
        await c.focus();
        c.postMessage({ open: to.pathname + to.search });
        return;
      } catch { /* not ours to focus: a new window */ }
    }
    await self.clients.openWindow(to.href);
  })());
});
