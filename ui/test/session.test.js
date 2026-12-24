// The keeper of the agents' sessions (sandbox/session.mjs) against a small
// stand-in for the agent service.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createServer } from 'node:http';
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const module = new URL('../../sandbox/session.mjs', import.meta.url);
const there = existsSync(module); // not where only ui/ is mounted

// service keeps files and patches, as agentapi/sessions.go does.
async function service() {
  const s = { files: new Map(), patches: [], fail: 0, posts: 0 };
  const server = createServer((req, res) => {
    const u = new URL(req.url, 'http://x');
    const parts = [];
    req.on('data', (c) => parts.push(c));
    req.on('end', () => {
      const body = Buffer.concat(parts);
      const json = (v) => res.end(JSON.stringify(v));
      if (req.headers.authorization !== 'Bearer t') return res.writeHead(401).end();
      if (s.fail > 0) return s.fail--, res.writeHead(500).end('away');
      if (u.pathname === '/session/patches') {
        if (req.method === 'GET') return json(s.patches);
        s.patches = JSON.parse(body);
        return res.writeHead(204).end();
      }
      const file = u.searchParams.get('file');
      if (req.method === 'GET') return file ? res.end(s.files.get(file)) : json([...s.files].map(([f, d]) => ({ file: f, size: d.length })));
      s.posts++;
      const at = Number(u.searchParams.get('offset'));
      const had = at === 0 ? Buffer.alloc(0) : (s.files.get(file) ?? Buffer.alloc(0));
      if (had.length !== at) return res.writeHead(409).end();
      s.files.set(file, Buffer.concat([had, body]));
      res.writeHead(204).end();
    });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  s.url = `http://127.0.0.1:${server.address().port}`;
  s.close = () => server.close();
  return s;
}

function sandbox(s) {
  const dir = mkdtempSync(join(tmpdir(), 'session-'));
  mkdirSync(join(dir, 'sessions'));
  mkdirSync(join(dir, 'work'));
  Object.assign(process.env, { GARRISON_API: s.url, GARRISON_TOKEN: 't', GARRISON_DATA: dir });
  return dir;
}

test('a session is kept as it grows, and a new sandbox goes on from it', { skip: !there }, async () => {
  const { Keeper, restore } = await import(module);
  const s = await service();
  const quiet = console.error;
  console.error = () => {};
  try {
    let dir = sandbox(s);
    const file = join(dir, 'sessions', 'a.jsonl');
    writeFileSync(file, '{"type":"session"}\n');
    const k = new Keeper();
    await k.sync();
    appendFileSync(file, '{"text":"grüße"}\n');
    await k.sync();
    assert.equal(s.files.get('a.jsonl').toString(), readFileSync(file, 'utf8'));
    const posts = s.posts;
    await k.sync();
    assert.equal(s.posts, posts, 'nothing new was sent again');

    // The service away for a moment: sent with the next beat.
    appendFileSync(file, '{"n":3}\n');
    s.fail = 1;
    await k.sync();
    await k.sync();
    assert.equal(s.files.get('a.jsonl').toString(), readFileSync(file, 'utf8'));

    // Written anew, and shorter.
    writeFileSync(file, '{"v":2}\n');
    await k.sync();
    assert.equal(s.files.get('a.jsonl').toString(), '{"v":2}\n');

    // A checkout with a changed file, a new one and an ignored one.
    const repo = join(dir, 'work', 'app');
    mkdirSync(repo);
    const git = (...args) => execFileSync('git', ['-C', repo, '-c', 'user.name=t', '-c', 'user.email=t@t', ...args], { encoding: 'utf8' });
    git('init', '-q');
    writeFileSync(join(repo, 'a.txt'), 'one\n');
    writeFileSync(join(repo, '.gitignore'), 'big\n');
    git('add', '.');
    git('commit', '-qm', 'x');
    git('remote', 'add', 'origin', s.url + '/git/todo/app.git');
    writeFileSync(join(repo, 'a.txt'), 'two\n');
    writeFileSync(join(repo, 'new.txt'), 'new\n');
    writeFileSync(join(repo, 'big'), 'ignored\n');
    const before = git('status', '--porcelain');
    await k.patches();
    assert.equal(git('status', '--porcelain'), before, 'the checkout is as it was');
    assert.equal(s.patches.length, 1);
    assert.equal(s.patches[0].remote, '$GARRISON_GIT/todo/app.git');
    assert.match(s.patches[0].patch, /new\.txt/);
    assert.doesNotMatch(s.patches[0].patch, /ignored/);

    // Another sandbox, with an empty volume.
    dir = sandbox(s);
    await restore();
    assert.equal(readFileSync(join(dir, 'sessions', 'a.jsonl'), 'utf8'), '{"v":2}\n');
    assert.match(readFileSync(join(dir, 'work', 'RESTORED.md'), 'utf8'), /restored-1\.patch/);
    assert.equal(readFileSync(join(dir, 'work', 'restored-1.patch'), 'utf8'), s.patches[0].patch);
    // Its keeper goes on after what is there, and a sandbox with its
    // session is left alone.
    appendFileSync(join(dir, 'sessions', 'a.jsonl'), '{"n":4}\n');
    await new Keeper().sync();
    assert.equal(s.files.get('a.jsonl').toString(), '{"v":2}\n{"n":4}\n');
    await restore();
    assert.equal(readFileSync(join(dir, 'sessions', 'a.jsonl'), 'utf8'), '{"v":2}\n{"n":4}\n');

    // A chat without a session yet: nothing is written.
    s.files.clear();
    dir = sandbox(s);
    await restore();
    assert.equal(existsSync(join(dir, 'work', 'RESTORED.md')), false);
  } finally {
    console.error = quiet;
    s.close();
  }
});
