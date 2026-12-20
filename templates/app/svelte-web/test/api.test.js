// Tests of the front end's code without a browser: node --test.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { call } from '../src/lib/api.js';
import { live } from '../src/lib/live.js';

const answer = (status, body) => async () => new Response(body === undefined ? '' : JSON.stringify(body), { status });

test('call returns the JSON answer', async () => {
  assert.deepEqual(await call('GET', '/me', undefined, answer(200, { name: 'alice' })), { name: 'alice' });
});

test('call throws the API error', async () => {
  await assert.rejects(call('POST', '/items', {}, answer(400, { error: 'a name, please' })), /a name, please/);
});

test('live passes hello and named events with their data', () => {
  const listeners = {};
  class FakeSource {
    addEventListener(name, f) { listeners[name] = f; }
    close() {}
  }
  const got = [];
  live((name, data) => got.push([name, data]), FakeSource).on('changed');
  listeners.hello({ data: '{}' });
  listeners.changed({ data: '{"id":7}' });
  assert.deepEqual(got, [['hello', {}], ['changed', { id: 7 }]]);
});
