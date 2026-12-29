// Tests of the front end's code without a browser: node --test.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { address, call } from '../src/lib/api.js';
import { live } from '../src/lib/live.js';

const answer = (status, body) => async () => new Response(body === undefined ? '' : JSON.stringify(body), { status });

test('call returns the JSON answer', async () => {
  assert.deepEqual(await call('GET', '/me', undefined, answer(200, { name: 'alice' })), { name: 'alice' });
});

test('the API is where the environment says', async () => {
  assert.equal(address('/me'), '/api/me');
  globalThis.API_URL = 'https://api.todo.example.com/';
  let asked;
  await call('GET', '/me', undefined, async (url, options) => { asked = [url, options.credentials]; return new Response('{}'); });
  delete globalThis.API_URL;
  assert.deepEqual(asked, ['https://api.todo.example.com/me', 'include']);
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
