// What the front end knows of Garrison: where its API is, how the feed
// names and groups events, and how long ago something happened. Plain
// functions, tested without a browser (test/).

// apiBase is the API's address for a page at app.garrison.<domain>: api.garrison.<domain>.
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
    case 'review-approved': case 'review-rejected': case 'approval-check': case 'files-check':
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

// route reads the app's address: the feed, the inbox, an event, a change,
// the units or one, a chat with one of a unit's agents, the apps, the agents or one, a turn, the people, the
// secrets, the models.
export function route(path) {
  let m;
  if (path === '/inbox') return { page: 'inbox' };
  if (path === '/units') return { page: 'units', unit: '' };
  if ((m = path.match(/^\/u\/([a-z0-9-]+)$/))) return { page: 'units', unit: m[1] };
  if ((m = path.match(/^\/u\/([a-z0-9-]+)\/([a-z0-9-]+)$/))) return { page: 'talk', unit: m[1], agent: m[2] };
  if (['/apps', '/storage', '/people', '/secrets', '/models'].includes(path)) return { page: path.slice(1) };
  if ((m = path.match(/^\/apps\/([a-z0-9-]+)\/([a-z0-9.-]+)\/vms\/([a-z0-9-]+)$/))) return { page: 'screen', unit: m[1], stack: m[2], vm: m[3] };
  if ((m = path.match(/^\/apps\/([a-z0-9-]+)\/([a-z0-9.-]+)\/vms\/([a-z0-9-]+)\/console$/))) return { page: 'console', unit: m[1], stack: m[2], vm: m[3] };
  if (path === '/agents') return { page: 'agents', agent: '' };
  if ((m = path.match(/^\/agents\/([^/]+)\/([^/]+)$/))) return { page: 'agents', agent: `${m[1]}/${m[2]}` };
  if ((m = path.match(/^\/runs\/(\d+)$/))) return { page: 'run', id: +m[1] };
  if ((m = path.match(/^\/e\/(\d+)$/))) return { page: 'event', id: +m[1] };
  if ((m = path.match(/^\/c\/([^/]+)\/([^/]+)\/(\d+)$/))) return { page: 'change', ns: m[1], repo: m[2], n: +m[3] };
  if ((m = path.match(/^\/b\/([^/]+)\/([^/]+)\/(\d+)$/))) return { page: 'build', ns: m[1], repo: m[2], id: +m[3] };
  return { page: 'feed' };
}

// screenURL is the WebSocket of a VM's screen at the API at base
// (https://api.garrison.<domain>): wss:// on the same name.
export function screenURL(base, unit, stack, vm) {
  return base.replace(/^http/, 'ws') + `/v1/apps/${encodeURIComponent(unit)}/${encodeURIComponent(stack)}/vms/${encodeURIComponent(vm)}/screen`;
}

// consoleURL is the WebSocket of a VM's serial console, as screenURL.
export function consoleURL(base, unit, stack, vm) {
  return base.replace(/^http/, 'ws') + `/v1/apps/${encodeURIComponent(unit)}/${encodeURIComponent(stack)}/vms/${encodeURIComponent(vm)}/console`;
}

// diffSummary says in words how much a diff changes: "2 files, 5 lines
// added, 1 removed".
export function diffSummary(files) {
  const added = files.reduce((n, f) => n + (f.added || 0), 0);
  const removed = files.reduce((n, f) => n + (f.removed || 0), 0);
  const parts = [`${files.length} ${files.length === 1 ? 'file' : 'files'}`];
  if (added) parts.push(`${added} ${added === 1 ? 'line' : 'lines'} added`);
  if (removed) parts.push(`${removed} removed`);
  return parts.join(', ');
}

// changeActions are the buttons a change offers the person: what the Git server
// may let them do. It decides; the API answers why not.
export function changeActions(c) {
  if (c.merged || c.closed) return [];
  // An agent read what came from outside and holds it back: a person decides.
  if (c.review === 'failure' || c.review === 'error') return c.mine || c.approved || c.no_approval ? [['merge', 'Merge it anyway']] : [['approve-and-merge', 'Approve and merge anyway'], ['approve', 'Approve only']];
  if (c.auto) return [...(c.mine || c.approved || c.no_approval ? [] : [['approve', 'Approve']]), ['hold', 'Do not merge it by itself']];
  if (c.mine || c.approved || c.no_approval) return [['merge', 'Merge']];
  return [['approve-and-merge', 'Approve and merge'], ['approve', 'Approve only']];
}

// stateClass is the status class of a check's or build's state: ok,
// waiting or failed.
export function stateClass(state) {
  if (state === 'success') return 'ok';
  if (state === 'pending' || state === 'running') return 'waiting';
  return 'failed';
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
    /^(pr-|review-)/.test(e.kind) || e.kind === 'approval-check' || e.kind === 'files-check' ||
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

// kilo writes n short, as the dashboard does: 950, 12.3k, 1.2M.
export function kilo(n) {
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}

// tokens says what a turn's LLM calls took, e.g. "12.3k tokens (12.0k in,
// 300 out)"; '' while none are known.
export function tokens(t) {
  const { in: i = 0, out = 0 } = t.tokens || {};
  if (!i && !out) return '';
  return `${kilo(i + out)} tokens (${kilo(i)} in, ${kilo(out)} out)`;
}

// took is how long a turn ran, or has run so far at now.
export function took(t, now) {
  const end = t.status === 'running' ? now : Date.parse(t.updated);
  const s = Math.max(0, Math.round((end - Date.parse(t.at)) / 1000));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  return `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min`;
}

// where says in words where a turn ran, as the dashboard does.
export function where(t) {
  const how = (by) => {
    if (!by || by === 'person') return 'in a chat';
    if (by.startsWith('routine ')) return 'routine ' + by.split('/').pop();
    if (by.startsWith('agent ')) return 'asked by ' + by.slice(6);
    return by;
  };
  if (t.chat?.startsWith('channel:')) return `in ${t.unit}'s channel`;
  if (t.chat?.startsWith('routine:')) return how(t.started_by);
  if (t.started_by?.startsWith('agent ')) return how(t.started_by) + ', in a private chat';
  return 'in a private chat';
}

// asksToShare is the app a page's address asks to share, <unit>/<app>, as
// agents link it (/apps?share=todo/web); '' for none.
export function asksToShare(search) {
  const app = new URLSearchParams(search).get('share') || '';
  return /^[a-z0-9-]+\/[a-z0-9-]+$/.test(app) ? app : '';
}

// asksForFile is the one file of its library such an address asks to share
// (&file=videos/x.mp4); '' for the app itself.
export function asksForFile(search) {
  const q = new URLSearchParams(search);
  return asksToShare(search) ? (q.get('file') || '').replace(/^\/?(data\/media\/)?/, '').slice(0, 1000) : '';
}

// asksDomains is the unit whose domains a page's address asks to show, as
// agents link it (/apps?domains=todo); '' for none.
export function asksDomains(search) {
  const unit = new URLSearchParams(search).get('domains') || '';
  return /^[a-z0-9-]+$/.test(unit) ? unit : '';
}

// domainSays is a domain's state in two or three words, and its colour.
export function domainSays(d) {
  if (d.state === 'refused') return ['cannot be used', 'failed'];
  if (d.live) return d.state === 'right' || d.state === 'unknown' ? ['in use', 'ok'] : ['in use, but its records changed', 'failed'];
  return { missing: ['waiting for its records', 'running'], elsewhere: ['leads elsewhere', 'failed'], unknown: ['not looked up yet', 'running'], right: ['getting ready', 'running'] }[d.state] || [d.state, 'running'];
}

// whoOpens says in plain words who may open an app, by its access.
export function whoOpens(access) {
  return { unit: 'the unit’s people', people: 'everyone with an account', signup: 'anyone who signs up', everyone: 'everyone, without an account' }[access] || '';
}

// byUnit groups apps by unit, garrison's first, as the dashboard does.
export function byUnit(apps) {
  const units = [];
  for (const a of apps) {
    let u = units.find((x) => x.name === a.unit);
    if (!u) units.push((u = { name: a.unit, apps: [] }));
    u.apps.push(a);
  }
  return units.sort((a, b) => (a.name === 'garrison' ? -1 : b.name === 'garrison' ? 1 : a.name.localeCompare(b.name)));
}

// bytes writes a size for people: 1.5 GiB.
export function bytes(n) {
  if (!n) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return i === 0 ? `${n} B` : `${n.toFixed(1)} ${units[i]}`;
}

// drives says what a pool is made of, the same drives counted once:
// "Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)", "WDC WD40EFPX (hdd) ×2".
export function drives(pool) {
  if (!pool?.disks?.length) return '';
  const n = new Map();
  for (const d of pool.disks) {
    let s = d.model || d.disk;
    if (d.kind !== 'file') s += ` (${d.kind}${d.link ? ', ' + d.link : ''})`;
    n.set(s, (n.get(s) || 0) + 1);
  }
  return [...n].map(([s, k]) => (k > 1 ? `${s} ×${k}` : s)).join(', ');
}

// latest numbers a page's loads: start() gives a new one, now() the newest
// (for a load that adds to it, as a next page), and current(n) tells
// whether n is still the newest; end() makes none current (the page
// is gone). A load whose answer comes after a newer one began is dropped:
// the feed of one filter would otherwise show the rows of an earlier one.
export function latest() {
  let n = 0;
  return { start: () => ++n, now: () => n, current: (k) => k === n, end: () => { n = -1; } };
}

// machineState says how the last update of the machine's system went, or
// how far it is: its class (statusClass's words) and a sentence.
export function machineState(u) {
  if (!u) return null;
  switch (u.phase) {
    case 'done': return { over: true, status: 'ok', text: `Talos ${u.to} was installed in place of ${u.from}, and stays.` };
    case 'failed': return { over: true, status: 'failed', text: `Talos ${u.to} was not taken: ${u.why || 'no reason is known'}` };
    case 'trying': return { over: false, status: 'running', text: `Talos ${u.to} is on trial: it stays once everything has run on it for a while, else ${u.from} comes back by itself.` };
    case 'back': return { over: false, status: 'running', text: `Talos ${u.to} was no good; ${u.from} is being started again.` };
    default: return { over: false, status: 'running', text: `Talos ${u.to} is being installed. The machine restarts after that: everything is away for a minute or two.` };
  }
}

// poolLayouts are the ways to make one pool of the disks chosen, the one to
// suggest first, each with what it means and the room it leaves: the
// smallest disk counts for all.
export function poolLayouts(disks) {
  const n = disks.length;
  if (!n) return [];
  const least = Math.min(...disks.map((d) => d.size));
  if (n === 1) return [{ layout: '', room: least, text: 'One disk: if it fails, what is on it is gone.' }];
  const mirror = { layout: 'mirror', room: least, text: n === 2 ? 'Mirror: both hold the same, so either may fail.' : `Mirror: all ${n} hold the same, so all but one may fail.` };
  const one = { layout: 'raidz1', room: least * (n - 1), text: 'RAID-Z1: any one disk may fail.' };
  const two = { layout: 'raidz2', room: least * (n - 2), text: 'RAID-Z2: any two disks may fail.' };
  if (n === 2) return [mirror];
  return n === 3 ? [one, mirror] : [two, one, mirror];
}
