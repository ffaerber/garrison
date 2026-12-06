// What the front end knows of Garrison: where its API is, how the feed
// names and groups events, and how long ago something happened. Plain
// functions, tested without a browser (test/).

// apiBase is the API's address for a page at app.<domain>: api.<domain>.
// VITE_API overrides it, e.g. for `npm run dev` against an install.
export function apiBase(loc, override) {
  if (override) return override.replace(/\/$/, '');
  const host = loc.hostname.replace(/^app\./, 'api.');
  return `${loc.protocol}//${host}${loc.port ? ':' + loc.port : ''}`;
}

// dashboard is the dashboard's address, for what the app does not show yet.
export function dashboard(loc) {
  return `${loc.protocol}//${loc.hostname.replace(/^app\./, '')}`;
}

// group is the colour family of an event's kind, as the dashboard's.
export function group(kind) {
  switch (kind) {
    case 'push': case 'branch-created': case 'branch-deleted': case 'repo-created': case 'repo-deleted':
      return 'code';
    case 'pr-opened': case 'pr-updated': case 'pr-merged': case 'pr-closed': case 'pr-reopened':
    case 'review-approved': case 'review-rejected': case 'approval-check':
      return 'review';
    case 'pipeline': case 'deploy': case 'undeploy': case 'restore': case 'alert':
      return 'deploy';
  }
  return 'agent';
}

// said is an event's status as the feed says it: one recorded as running
// says that it started; how it ended is a later event.
export function said(status) {
  return status === 'running' ? 'started' : status || '';
}

// ago says how long ago t was, from now, as the dashboard does.
export function ago(now, t) {
  const d = (now - t) / 1000;
  if (d < 45) return 'just now';
  if (d < 3600) return `${Math.round(d / 60)} min ago`;
  if (d < 86400) return `${Math.floor(d / 3600)} h ago`;
  const date = new Date(t);
  const hm = date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });
  if (d < 7 * 86400) return `${date.toLocaleDateString('en', { weekday: 'short' })} ${hm}`;
  return `${date.getDate()} ${date.toLocaleDateString('en', { month: 'short' })} ${hm}`;
}

// views are the feed's tabs, as the API's view filter names them.
export const views = [
  ['', 'Everything'],
  ['changes', 'Code and reviews'],
  ['deploys', 'Deploys and alerts'],
  ['agents', 'Agents'],
  ['lessons', 'Lessons'],
  ['problems', 'Problems'],
];

// query encodes the feed's filter, leaving out what is empty.
export function query(filter) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(filter)) if (v !== '' && v != null) q.set(k, v);
  return q.toString();
}

// merge puts newly arrived events above those shown, newest first, each
// once, and keeps at most max.
export function merge(shown, arrived, max = 500) {
  const ids = new Set(shown.map((e) => e.id));
  const fresh = arrived.filter((e) => !ids.has(e.id)).sort((a, b) => b.id - a.id);
  return [...fresh, ...shown].slice(0, max);
}

// route reads the app's address: the feed, the inbox, an event, a change.
export function route(path) {
  let m;
  if (path === '/inbox') return { page: 'inbox' };
  if ((m = path.match(/^\/e\/(\d+)$/))) return { page: 'event', id: +m[1] };
  if ((m = path.match(/^\/c\/([^/]+)\/([^/]+)\/(\d+)$/))) return { page: 'change', ns: m[1], repo: m[2], n: +m[3] };
  return { page: 'feed' };
}

// changeActions are the buttons a change offers the person: what Gitea
// may let them do. It decides; the API answers why not.
export function changeActions(c) {
  if (c.merged || c.closed) return [];
  if (c.mine || c.approved || c.no_approval) return [['merge', 'Merge']];
  return [['approve-and-merge', 'Approve and merge'], ['approve', 'Approve only']];
}

// touches says what a new event from the live feed changes for the person
// me, so the app reads again only that, as small handlers per kind:
// inbox, whether what waits for them may have changed (a question, a
// change's review, a pipeline, deploy or alert ending); change, the unit,
// repo and pull request it concerns, if any (pr 0: any of the repo's, e.g.
// a pipeline of its commit); notice, a line to show at once, or null: a
// question to them, or something of theirs that failed.
export function touches(e, me) {
  const inbox =
    e.kind === 'question' ||
    /^(pr-|review-)/.test(e.kind) || e.kind === 'approval-check' ||
    (['pipeline', 'deploy', 'alert'].includes(e.kind) && e.status !== 'running');
  const change = e.repo ? { unit: e.unit || '', repo: e.repo, pr: e.pr || 0 } : null;
  let notice = null;
  if (e.kind === 'question' && e.status === 'waiting' && me && e.actor === me.person) {
    notice = { text: e.title, tone: 'ask', link: '/inbox' };
  } else if (e.status === 'failed' && ['pipeline', 'deploy', 'alert'].includes(e.kind)) {
    notice = { text: e.title, tone: 'failed', link: `/e/${e.id}` };
  }
  return { inbox, change, notice };
}

// concerns tells whether what an event touched (touches(...).change) is
// the change unit/repo#n.
export function concerns(change, unit, repo, n) {
  return !!change && change.unit === unit && change.repo === repo && (change.pr === 0 || change.pr === n);
}
