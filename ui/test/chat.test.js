import { test } from 'node:test';
import assert from 'node:assert/strict';
import { markdown, sseReader, turnState, applyTurn, one, whoDecides, news } from '../src/lib/chat.js';

test('an answer as HTML, with nothing passing as HTML', () => {
  assert.equal(markdown('Hello <b>you</b> & "them"'), '<p>Hello &lt;b&gt;you&lt;/b&gt; &amp; &quot;them&quot;</p>');
  assert.equal(markdown('**Done** — see *this*.'), '<p><strong>Done</strong> — see <em>this</em>.</p>');
  assert.equal(markdown('_Answer here; it waits._ Not my_file_name.'), '<p><em>Answer here; it waits.</em> Not my_file_name.</p>');
  assert.equal(markdown('Run `rm <x>`'), '<p>Run <code>rm &lt;x&gt;</code></p>');
  assert.equal(markdown('```\n<script>x</script>\n```'), '<pre><code>&lt;script&gt;x&lt;/script&gt;</code></pre>');
  assert.equal(markdown('## Apps\n- todo: up\n- quotes: down'), '<h4>Apps</h4>\n<ul><li>todo: up</li><li>quotes: down</li></ul>');
  assert.equal(markdown('1. one\n2. two'), '<ol><li>one</li><li>two</li></ol>');
  assert.equal(markdown('a\nb\n\nc'), '<p>a<br>b</p>\n<p>c</p>');
});

test('links and pictures, only to web addresses', () => {
  assert.equal(markdown('Grafana: https://grafana.garrison.home.test/d/1.'), '<p>Grafana: <a href="https://grafana.garrison.home.test/d/1">https://grafana.garrison.home.test/d/1</a>.</p>');
  assert.equal(markdown('[the change](https://git.x.test/todo/app/pulls/3)'), '<p><a href="https://git.x.test/todo/app/pulls/3">the change</a></p>');
  assert.equal(markdown('![todo](https://x.test/shots/a.png)'), '<p><img src="https://x.test/shots/a.png" alt="todo"></p>');
  assert.equal(markdown('![Film](https://x.test/shots/a.webm)'), '<p><video src="https://x.test/shots/a.webm" aria-label="Film" controls muted playsinline preload="metadata"></video></p>');
  assert.equal(markdown('[x](javascript:alert(1))'), '<p>[x](javascript:alert(1))</p>');
  assert.equal(markdown('[x](https://a.test/" onclick="y)'), '<p>[x](<a href="https://a.test/">https://a.test/</a>&quot; onclick=&quot;y)</p>');
});

test('tables', () => {
  assert.equal(markdown('| app | state |\n|---|---|\n| todo | **up** |'),
    '<table><thead><tr><th>app</th><th>state</th></tr></thead><tbody><tr><td>todo</td><td><strong>up</strong></td></tr></tbody></table>');
});

test('a turn read from its stream, in pieces', () => {
  const got = [];
  const read = sseReader((k, d) => got.push([k, d]));
  read('event: step\ndata: {"text":"read_file(\\n');
  read('"}\n\n: working\n\nevent: text\r\ndata: {"text":"Bl"}\r\n\r\n');
  read('event: text\ndata: {"text":"ue."}\n\nevent: done\ndata: {"text":"Blue."}\n\n');
  assert.deepEqual(got.map((g) => g[0]), ['step', 'text', 'text', 'done']);
  let s = turnState();
  for (const [k, d] of got) s = applyTurn(s, k, d);
  assert.deepEqual(s, { steps: 'read_file(\n', text: 'Blue.', next: [], done: true, error: '' });
  assert.deepEqual(applyTurn(turnState(), 'done', { text: 'Done.', next: ['Have @coder fix it'] }).next, ['Have @coder fix it']);
  assert.equal(applyTurn({ ...s, text: 'I will look' }, 'retract', {}).text, '');
  assert.equal(applyTurn(turnState(), 'failed', { error: 'no' }).error, 'no');
});

test('a message sent twice while the first is on its way goes once', async () => {
  let calls = 0, release;
  const send = one(async () => { calls++; await new Promise((ok) => { release = ok; }); });
  const first = send();
  assert.equal(await send(), false);
  release();
  assert.equal(await first, true);
  assert.equal(calls, 1);
  const again = send(); // after it, another goes
  release();
  await again;
  assert.equal(calls, 2);
});

test('an empty chat says who decides in its unit, and promises no review it does not make', () => {
  assert.match(whoDecides('todo', 'people'), /waits for a person's approval/);
  const off = whoDecides('todo', 'agents');
  assert.match(off, /merge and deploy ordinary changes by themselves/);
  assert.match(off, /restores/);
  assert.doesNotMatch(off, /waits for a person's approval/);
  assert.match(whoDecides('garrison', ''), /that unit says whether/);
});

test('a message come later is news, the same chat read again is not', () => {
  const a = [{ id: 1 }, { id: 2 }];
  assert.equal(news(a, [{ id: 1 }, { id: 2 }]), false);
  assert.equal(news(a, [...a, { id: 3 }]), true);
  assert.equal(news([], []), false);
  assert.equal(news([], a), true);
});
