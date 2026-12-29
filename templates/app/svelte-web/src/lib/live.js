import { address } from './api.js';

// live keeps a page current: it listens to the API's /events and calls
// onEvent(name, data) for each event; on hello (the first one, and again
// after each reconnect, when events may have been missed) it calls
// onEvent('hello'), so the page fetches what it shows. The browser's
// EventSource reconnects by itself. It returns a function that stops it.
export function live(onEvent, Source = EventSource) {
  const source = new Source(address('/events'), { withCredentials: true });
  const handle = (name) => (e) => onEvent(name, e.data ? JSON.parse(e.data) : null);
  const names = new Set(['hello']);
  source.addEventListener('hello', handle('hello'));
  return {
    // on listens for an event by name as well (the API's events are named).
    on(name) {
      if (!names.has(name)) {
        names.add(name);
        source.addEventListener(name, handle(name));
      }
      return this;
    },
    stop: () => source.close(),
  };
}
