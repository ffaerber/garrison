import { test } from 'node:test';
import assert from 'node:assert/strict';
import { apiBase, dashboard, group, said, ago, query, merge, route, changeActions } from '../src/lib/garrison.js';

test('the API is at api.<domain>, the dashboard at the domain', () => {
  const loc = { protocol: 'https:', hostname: 'app.garrison.test', port: '' };
  assert.equal(apiBase(loc), 'https://api.garrison.test');
  assert.equal(apiBase(loc, 'http://localhost:8062/'), 'http://localhost:8062');
  assert.equal(dashboard(loc), 'https://garrison.test');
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
  assert.deepEqual(route('/c/todo/config/4'), { page: 'change', ns: 'todo', repo: 'config', n: 4 });
});

test('a change offers what the person may do', () => {
  assert.deepEqual(changeActions({ merged: true }), []);
  assert.deepEqual(changeActions({ mine: true }).map((a) => a[0]), ['merge']);
  assert.deepEqual(changeActions({}).map((a) => a[0]), ['approve-and-merge', 'approve']);
});
