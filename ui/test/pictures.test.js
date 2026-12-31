import test from 'node:test';
import assert from 'node:assert/strict';
import { fit, picturesIn } from '../src/lib/pictures.js';

test('a photo is made smaller, never larger, and keeps its shape', () => {
  assert.deepEqual(fit(4000, 3000), [1600, 1200]);
  assert.deepEqual(fit(3000, 4000), [1200, 1600]);
  assert.deepEqual(fit(640, 480), [640, 480]);
  assert.deepEqual(fit(9000, 2), [1600, 1]);
});

test('of what is pasted or dropped, the pictures', () => {
  const files = [{ type: 'image/png' }, { type: 'text/plain' }, { type: 'image/heic' }];
  assert.deepEqual(picturesIn({ files }), [files[0], files[2]]);
  assert.deepEqual(picturesIn(null), []);
});
