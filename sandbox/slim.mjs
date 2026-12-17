#!/usr/bin/env node
// slim.mjs COMMAND [ARG...]: runs Pi (COMMAND) with its stdin and stderr, and
// passes its stdout on without the copies it repeats. Each message_update of
// Pi's RPC mode carries, besides its few new characters, the whole message so
// far (`partial`, `message`): a 30 000 character answer sent that way is
// hundreds of megabytes, which Node held while the attachment to the agent
// service drained, until Pi ran out of memory and stopped in the middle of a
// turn. The agent service reads only the new characters. Pi's output is
// read as it comes, even while the agent service is slow to take what is left.
import { spawn } from "node:child_process";
import { createWriteStream } from "node:fs";

// Node writes to a pipe on stdout synchronously: a slow reader would stop
// this process, and Pi behind it. A file stream writes from a thread pool.
const out = createWriteStream(null, { fd: 1 });

const [cmd, ...args] = process.argv.slice(2);
const pi = spawn(cmd, args, { stdio: ["inherit", "pipe", "inherit"] });
for (const sig of ["SIGTERM", "SIGINT", "SIGHUP"]) {
  process.on(sig, () => pi.kill(sig));
}

// slim LINE: the record without the repeated message, or LINE as it was.
function slim(line) {
  if (!line.includes('"message_update"')) return line;
  try {
    const ev = JSON.parse(line);
    if (ev.type !== "message_update") return line;
    delete ev.message;
    if (ev.assistantMessageEvent) delete ev.assistantMessageEvent.partial;
    return JSON.stringify(ev);
  } catch {
    return line;
  }
}

// Records end at \n only: JSON strings may hold other line separators.
let rest = "";
pi.stdout.setEncoding("utf8");
pi.stdout.on("data", (chunk) => {
  const lines = (rest + chunk).split("\n");
  rest = lines.pop();
  if (lines.length === 0) return;
  // Never paused: what is left is small, and Pi must not wait to write.
  out.write(lines.map(slim).join("\n") + "\n");
});
pi.stdout.on("end", () => {
  if (rest) out.write(slim(rest));
});
pi.on("error", (err) => {
  console.error(`slim: ${cmd}: ${err.message}`);
  process.exit(127);
});
pi.on("close", (code, signal) => {
  out.end(() => process.exit(code ?? (signal ? 1 : 0)));
});
