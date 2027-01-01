import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as g from '../src/lib/garrison.js';
import { apiBase, dashboard, group, said, ago, query, merge, route, changeActions, touches, concerns, kilo, tokens, took, where, byUnit, diffSummary, screenURL, consoleURL, bytes, drives, latest } from '../src/lib/garrison.js';

test('the API is at api.garrison.<domain>, the dashboard at the domain', () => {
  const loc = { protocol: 'https:', hostname: 'app.garrison.home.test', port: '' };
  assert.equal(apiBase(loc), 'https://api.garrison.home.test');
  assert.equal(apiBase(loc, 'http://localhost:8062/'), 'http://localhost:8062');
  assert.equal(dashboard(loc), 'https://garrison.home.test');
});

test('events are grouped and said as on the dashboard', () => {
  assert.equal(group('push'), 'code');
  assert.equal(group('pr-merged'), 'review');
  assert.equal(group('alert'), 'deploy');
  assert.equal(group('routine'), 'agent');
  assert.equal(said('running'), 'started');
});

test('how long ago', () => {
  const now = Date.parse('2026-12-06T12:00:00Z');
  assert.equal(ago(now, now - 10e3), 'just now');
  assert.equal(ago(now, now - 5 * 60e3), '5 min ago');
  assert.equal(ago(now, now - 3 * 3600e3), '3 h ago');
});

test('the filter leaves out what is empty', () => {
  assert.equal(query({ ns: 'todo', view: '', q: null }), 'ns=todo');
});

test('new events go on top, each once', () => {
  const shown = [{ id: 5 }, { id: 4 }];
  assert.deepEqual(merge(shown, [{ id: 6 }, { id: 5 }, { id: 7 }]).map((e) => e.id), [7, 6, 5, 4]);
  assert.equal(merge(shown, [{ id: 6 }], 2).length, 2);
});

test('the routes', () => {
  assert.deepEqual(route('/'), { page: 'feed' });
  assert.deepEqual(route('/inbox'), { page: 'inbox' });
  assert.deepEqual(route('/e/42'), { page: 'event', id: 42 });
  assert.deepEqual(route('/u/todo/coder'), { page: 'talk', unit: 'todo', agent: 'coder' });
  assert.deepEqual(route('/c/todo/config/4'), { page: 'change', ns: 'todo', repo: 'config', n: 4 });
  assert.deepEqual(route('/b/todo/app/12'), { page: 'build', ns: 'todo', repo: 'app', id: 12 });
  assert.deepEqual(route('/units'), { page: 'units', unit: '' });
  assert.deepEqual(route('/u/todo'), { page: 'units', unit: 'todo' });
  assert.deepEqual(route('/apps'), { page: 'apps' });
  assert.deepEqual(route('/apps/todo/dev-desk.todo/vms/desk'), { page: 'screen', unit: 'todo', stack: 'dev-desk.todo', vm: 'desk' });
  assert.deepEqual(route('/apps/todo/dev-desk.todo/vms/desk/console'), { page: 'console', unit: 'todo', stack: 'dev-desk.todo', vm: 'desk' });
  assert.deepEqual(route('/secrets'), { page: 'secrets' });
  assert.deepEqual(route('/agents/todo/coder'), { page: 'agents', agent: 'todo/coder' });
  assert.deepEqual(route('/runs/12'), { page: 'run', id: 12 });
  assert.deepEqual(route('/nowhere'), { page: 'feed' });
});

test('a change offers what the person may do', () => {
  assert.deepEqual(changeActions({ merged: true }), []);
  assert.deepEqual(changeActions({ mine: true, auto: 'alice' }).map((a) => a[0]), ['hold']);
  assert.deepEqual(changeActions({ mine: true, auto: 'alice', review: 'failure' }), [['merge', 'Merge it anyway']]);
  assert.deepEqual(changeActions({ auto: 'bob' }).map((a) => a[0]), ['approve', 'hold']);
  assert.deepEqual(changeActions({ mine: true }).map((a) => a[0]), ['merge']);
  assert.deepEqual(changeActions({}).map((a) => a[0]), ['approve-and-merge', 'approve']);
});

test('an event refreshes only what it touches', () => {
  const me = { person: 'alice' };
  const push = touches({ id: 1, kind: 'push', status: 'info', unit: 'todo', repo: 'app' }, me);
  assert.equal(push.inbox, false);
  assert.equal(push.notice, null);
  const merged = touches({ id: 2, kind: 'pr-merged', status: 'ok', unit: 'todo', repo: 'config', pr: 4 }, me);
  assert.equal(merged.inbox, true);
  assert.ok(concerns(merged.change, 'todo', 'config', 4));
  assert.ok(!concerns(merged.change, 'todo', 'config', 5));
  assert.ok(!concerns(merged.change, 'deals', 'config', 4));
  // A pipeline names a commit, not a pull request: any change of its repo.
  const built = touches({ id: 3, kind: 'pipeline', status: 'failed', unit: 'todo', repo: 'app', title: 'the pipeline failed' }, me);
  assert.ok(built.inbox && concerns(built.change, 'todo', 'app', 9));
  assert.deepEqual(built.notice, { text: 'the pipeline failed', tone: 'failed', link: '/e/3' });
  assert.equal(touches({ id: 4, kind: 'pipeline', status: 'running', repo: 'app' }, me).inbox, false);
  // A question is told to whom it asks, not to everyone who sees it.
  const q = { id: 5, kind: 'question', status: 'waiting', unit: 'todo', actor: 'alice', title: 'The operator asks alice' };
  assert.equal(touches(q, me).notice.tone, 'ask');
  assert.equal(touches(q, { person: 'carol' }).notice, null);
  assert.equal(touches({ id: 6, kind: 'unit', status: 'ok' }, me).change, null);
});

test('a turn in words', () => {
  assert.equal(kilo(950), '950');
  assert.equal(kilo(12345), '12.3k');
  assert.equal(tokens({ tokens: { in: 12000, out: 345 } }), '12.3k tokens (12.0k in, 345 out)');
  assert.equal(tokens({ tokens: { in: 0, out: 0 } }), '');
  const t = { at: '2026-12-06T10:00:00Z', updated: '2026-12-06T10:02:30Z', status: 'ok' };
  assert.equal(took(t, 0), '2 min');
  assert.equal(took({ ...t, status: 'running' }, Date.parse('2026-12-06T10:00:40Z')), '40 s');
  assert.equal(where({ chat: 'channel:x', unit: 'todo' }), "in todo's channel");
  assert.equal(where({ chat: 'routine:todo/dev/n', started_by: 'routine todo/dev/morning' }), 'routine morning');
  assert.equal(where({ chat: 'c', started_by: 'agent todo/coder' }), 'asked by todo/coder, in a private chat');
});

test('apps by unit, garrison first', () => {
  const units = byUnit([{ unit: 'todo', app: 'a' }, { unit: 'garrison', app: 'g' }, { unit: 'lab', app: 'l' }, { unit: 'todo', app: 'b' }]);
  assert.deepEqual(units.map((u) => u.name), ['garrison', 'lab', 'todo']);
  assert.equal(units[2].apps.length, 2);
});

test('how much a diff changes, in words', () => {
  assert.equal(diffSummary([{ added: 1, removed: 1 }, { added: 4, removed: 0 }]), '2 files, 5 lines added, 1 removed');
  assert.equal(diffSummary([{ added: 1, removed: 0 }]), '1 file, 1 line added');
  assert.equal(diffSummary([{ added: 0, removed: 0, binary: true }]), '1 file');
});

test("a VM's screen is a WebSocket at the API", () => {
  assert.equal(screenURL('https://api.example.com', 'todo', 'desk.todo', 'desk'), 'wss://api.example.com/v1/apps/todo/desk.todo/vms/desk/screen');
  assert.equal(screenURL('http://localhost:8062', 'a', 'b', 'c'), 'ws://localhost:8062/v1/apps/a/b/vms/c/screen');
  assert.equal(consoleURL('https://api.example.com', 'todo', 'desk.todo', 'desk'), 'wss://api.example.com/v1/apps/todo/desk.todo/vms/desk/console');
});

test('sizes and drives', () => {
  assert.equal(bytes(0), '0 B');
  assert.equal(bytes(1536), '1.5 KiB');
  assert.equal(bytes(1610612736), '1.5 GiB');
  assert.equal(drives({ disks: [{ disk: 'nvme0n1', model: 'Samsung SSD 9100 PRO 2TB', kind: 'nvme', link: 'PCIe 5 x4' }] }), 'Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)');
  assert.equal(drives({ disks: [{ disk: 'sda', model: 'WDC WD40EFPX', kind: 'hdd' }, { disk: 'sdb', model: 'WDC WD40EFPX', kind: 'hdd' }] }), 'WDC WD40EFPX (hdd) ×2');
  assert.equal(drives({ disks: [{ disk: '/var/lib/p.img', model: 'a file on the system disk', kind: 'file' }] }), 'a file on the system disk');
  assert.equal(drives(undefined), '');
  assert.deepEqual(route('/storage'), { page: 'storage' });
});

test('a load answered after a newer one began is dropped', () => {
  const loads = latest();
  const a = loads.start();
  const b = loads.start();
  assert.equal(loads.current(a), false);
  assert.equal(loads.current(b), true);
  assert.equal(loads.current(loads.now()), true); // a next page of b
  loads.end();
  assert.equal(loads.current(b), false);
});

test('machineState tells how an update of the machine went', async () => {
  const { machineState } = await import('../src/lib/garrison.js');
  assert.equal(machineState(undefined), null);
  const u = { from: 'v1.15.0', to: 'v1.15.1' };
  assert.deepEqual(['asked', 'installing', 'trying', 'back', 'done', 'failed'].map((phase) => machineState({ ...u, phase }).over),
    [false, false, false, false, true, true]);
  assert.match(machineState({ ...u, phase: 'failed', why: 'it did not start' }).text, /v1\.15\.1 was not taken: it did not start/);
  assert.equal(machineState({ ...u, phase: 'done' }).status, 'ok');
});

test('poolLayouts suggests what survives a failed disk, with the room left', async () => {
  const { poolLayouts } = await import('../src/lib/garrison.js');
  const of = (...sizes) => poolLayouts(sizes.map((size) => ({ size }))).map((l) => [l.layout, l.room]);
  assert.deepEqual(of(), []);
  assert.deepEqual(of(4), [['', 4]]);
  assert.deepEqual(of(4, 3), [['mirror', 3]]);
  assert.deepEqual(of(4, 4, 4), [['raidz1', 8], ['mirror', 4]]);
  assert.deepEqual(of(4, 4, 4, 4).map((l) => l[0]), ['raidz2', 'raidz1', 'mirror']);
});

test('an address may ask to share an app, and nothing else', () => {
  assert.equal(g.asksToShare('?share=todo/web'), 'todo/web');
  assert.equal(g.asksToShare('?share=<b>/web'), '');
  assert.equal(g.asksToShare(''), '');
  assert.equal(g.asksForFile('?share=shop/filebrowser&file=videos/a%20b.mp4'), 'videos/a b.mp4');
  assert.equal(g.asksForFile('?share=shop/filebrowser&file=/data/media/x.jpg'), 'x.jpg');
  assert.equal(g.asksForFile('?share=shop/filebrowser'), '');
  assert.equal(g.asksForFile('?file=x.jpg'), '');
  assert.equal(g.whoOpens('unit'), 'the unit’s people');
  assert.equal(g.whoOpens('people'), 'everyone with an account');
});

test('a domain says in words where it stands', () => {
  assert.equal(g.asksDomains('?domains=todo'), 'todo');
  assert.equal(g.asksDomains('?domains=<b>'), '');
  assert.deepEqual(g.domainSays({ state: 'missing', live: false }), ['waiting for its records', 'running']);
  assert.deepEqual(g.domainSays({ state: 'right', live: true }), ['in use', 'ok']);
  assert.deepEqual(g.domainSays({ state: 'elsewhere', live: true }), ['in use, but its records changed', 'failed']);
  assert.deepEqual(g.domainSays({ state: 'refused', live: false }), ['cannot be used', 'failed']);
});
