#!/usr/bin/env node
// session.mjs: Pi's session outside the sandbox. Pi keeps a chat in files of
// JSON lines below /data/sessions, which only grow. keep() sends what is new
// of them to the agent service, which keeps it in the database, while Pi
// runs, and after each turn what the workspace's checkouts have changed.
// `session.mjs restore`, before Pi starts, fetches both when the sandbox's
// volume is new, so the chat goes on where it was (start.sh).
//
// Nothing here may stop Pi: what fails is said on stderr and tried again.
import { execFile } from "node:child_process";
import { existsSync } from "node:fs";
import { copyFile, mkdir, open, readdir, rm, stat, writeFile } from "node:fs/promises";
import { join, relative } from "node:path";
import { pathToFileURL } from "node:url";
import { promisify } from "node:util";

const run = promisify(execFile);
const PIECE = 4 << 20; // the most sent at once
const PATCH = 1 << 20; // the largest patch kept
const REPOS = 10;

const dataDir = () => process.env.GARRISON_DATA || "/data";
const sessions = () => join(dataDir(), "sessions");
const work = () => join(dataDir(), "work");

async function api(path, init = {}) {
  const r = await fetch(process.env.GARRISON_API + path, {
    ...init,
    headers: { Authorization: "Bearer " + process.env.GARRISON_TOKEN, ...init.headers },
    signal: AbortSignal.timeout(60_000),
  });
  if (!r.ok) {
    const err = new Error(`${path}: ${r.status} ${(await r.text()).slice(0, 200)}`);
    err.status = r.status;
    throw err;
  }
  return r;
}

const jsonl = async () =>
  (await readdir(sessions()).catch(() => [])).filter((f) => f.endsWith(".jsonl")).sort();

// Keeper sends the session's files as they grow.
export class Keeper {
  sent = null; // bytes the agent service has, by file; null: not asked yet
  busy = Promise.resolve();

  // sync sends what is new, one call after another.
  sync() {
    this.busy = this.busy.then(() => this.#sync()).catch((err) => console.error(`session: ${err.message}`));
    return this.busy;
  }

  async #sync() {
    if (!this.sent) {
      const files = await (await api("/session")).json();
      this.sent = new Map(files.map((f) => [f.file, f.size]));
    }
    for (const file of await jsonl()) {
      const path = join(sessions(), file);
      const { size } = await stat(path);
      let at = this.sent.get(file) ?? 0;
      if (size < at) at = 0; // written anew: so it is there
      while (at < size) {
        const buf = Buffer.alloc(Math.min(PIECE, size - at));
        const f = await open(path);
        let n;
        try {
          n = (await f.read(buf, 0, buf.length, at)).bytesRead;
        } finally {
          await f.close();
        }
        if (n === 0) break;
        try {
          await api(`/session?file=${encodeURIComponent(file)}&offset=${at}`, { method: "POST", body: buf.subarray(0, n) });
        } catch (err) {
          this.sent = null; // asked again what is there
          throw err;
        }
        at += n;
        this.sent.set(file, at);
      }
    }
  }

  // patches sends what the checkouts in the workspace have changed.
  patches() {
    this.busy = this.busy
      .then(async () => {
        await api("/session/patches", { method: "PUT", body: JSON.stringify(await changes()) });
      })
      .catch((err) => console.error(`session: ${err.message}`));
    return this.busy;
  }
}

// checkouts are the Git checkouts in the workspace, down to three folders.
async function checkouts(dir = work(), depth = 3) {
  if (existsSync(join(dir, ".git"))) return [dir];
  if (depth === 0) return [];
  const out = [];
  for (const e of await readdir(dir, { withFileTypes: true }).catch(() => [])) {
    if (e.isDirectory() && e.name !== "node_modules" && !e.name.startsWith(".")) out.push(...(await checkouts(join(dir, e.name), depth - 1)));
    if (out.length >= REPOS) break;
  }
  return out.slice(0, REPOS);
}

// changes are the checkouts with changes, new files included, each as a
// patch against the commit it is on. The checkout's own index is not touched.
export async function changes() {
  const out = [];
  for (const dir of await checkouts()) {
    const index = join("/tmp", `session-index-${process.pid}`);
    const git = async (...args) =>
      (await run("git", ["-C", dir, ...args], { env: { ...process.env, GIT_INDEX_FILE: index }, maxBuffer: 64 << 20, timeout: 60_000 })).stdout;
    const change = { path: relative(work(), dir) || "." };
    try {
      change.remote = (await git("remote", "get-url", "origin").catch(() => "")).trim();
      change.commit = (await git("rev-parse", "HEAD")).trim();
      await copyFile(join(dir, ".git", "index"), index).catch(() => {});
      await git("add", "--all");
      const patch = await git("diff", "--cached", "--binary", "HEAD");
      if (!patch) continue;
      if (patch.length > PATCH) change.left = `its changes are ${patch.length} bytes, too many to keep`;
      else change.patch = patch;
    } catch (err) {
      change.left = `its changes could not be read: ${err.message.slice(0, 200)}`;
    } finally {
      await rm(index, { force: true });
    }
    // Where it came from, without the address of this sandbox's API.
    change.remote = (change.remote ?? "").replace(`${process.env.GARRISON_API}/git`, "$GARRISON_GIT");
    out.push(change);
  }
  return out;
}

// restore fetches the session into a new volume.
export async function restore() {
  if ((await jsonl()).length > 0) return;
  const files = await (await api("/session")).json();
  if (files.length === 0) return;
  await mkdir(sessions(), { recursive: true });
  for (const { file } of files) {
    const data = Buffer.from(await (await api(`/session?file=${encodeURIComponent(file)}`)).arrayBuffer());
    await writeFile(join(sessions(), file), data);
  }
  const patches = await (await api("/session/patches")).json();
  let note = `# Your workspace is new

This conversation goes on, but the folder /data/work was cleaned up after days without a message, or lost. Clone again what you need.
`;
  for (const [i, p] of patches.entries()) {
    note += `\n- ${p.path}, a checkout of ${p.remote || "a repo made here"} at commit ${p.commit || "unknown"}: `;
    if (p.patch) {
      const name = `restored-${i + 1}.patch`;
      await writeFile(join(work(), name), p.patch);
      note += `what you had changed and not proposed is in /data/work/${name}; clone the repo, check out that commit and apply it with git apply.`;
    } else {
      note += `${p.left}.`;
    }
  }
  await writeFile(join(work(), "RESTORED.md"), note + "\n");
  console.error(`session: went on from ${files.length} kept file(s), ${patches.length} checkout(s) with changes`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href && process.argv[2] === "restore") {
  for (let i = 0; ; i++) {
    try {
      await restore();
      break;
    } catch (err) {
      // The agent service knows this sandbox's token a moment after its pod
      // was made.
      if (i === 5) {
        console.error(`session: not restored: ${err.message}`);
        break;
      }
      await new Promise((r) => setTimeout(r, 500 * (i + 1)));
    }
  }
}
