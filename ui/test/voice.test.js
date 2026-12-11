import { test } from 'node:test';
import assert from 'node:assert/strict';
import { quiet } from '../src/lib/chat.js';

const at = (...levels) => levels.map((l, i) => [i * 100, l]);

test('quiet waits for the person to speak, then for a pause', () => {
  assert.equal(quiet(at(...Array(30).fill(0.01))), false, 'silence before speaking is not the end');
  assert.equal(quiet(at(0.01, 0.2, 0.3, ...Array(10).fill(0.01))), false, 'a short pause is not the end');
  assert.equal(quiet(at(0.01, 0.2, 0.3, ...Array(16).fill(0.01))), true, 'a pause of 1.5 s is');
  assert.equal(quiet(at(0.2, ...Array(10).fill(0.01), 0.2, ...Array(10).fill(0.01))), false, 'speaking again starts the pause anew');
});
