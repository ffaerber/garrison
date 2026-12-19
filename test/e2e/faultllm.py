#!/usr/bin/env python3
# faultllm.py UPSTREAM KEYFILE PORT MODEFILE: an OpenAI-compatible LLM API
# that passes every request on to UPSTREAM (a provider's base URL, with the
# key in KEYFILE, which may be missing for a provider without one) and
# breaks on command, for the scenario faults. MODEFILE holds the mode, read
# at each chat request:
#   pass       passes it on
#   error N    the next N chat requests get a 500, then pass again
#   down       every chat request gets a 503
#   stall S    each chat request waits S seconds before it is passed on
#   cut N      the next N answers break off halfway through their first
#              chunk (the connection closes in the middle of it)
# A request's own Authorization is dropped: the provider's key is added
# here, so the key never travels through Garrison's config. Prints a line
# per chat request: the time, the mode, what was done.
import http.server
import os
import socketserver
import sys
import threading
import time
import urllib.error
import urllib.request

UPSTREAM, KEYFILE, PORT, MODEFILE = sys.argv[1].rstrip("/"), sys.argv[2], int(sys.argv[3]), sys.argv[4]
lock = threading.Lock()


def key():
    try:
        with open(KEYFILE) as f:
            return f.read().strip()
    except OSError:
        return ""


def take_mode():
    """The mode for this request; a counted mode counts one down."""
    with lock:
        try:
            with open(MODEFILE) as f:
                words = f.read().split()
        except OSError:
            words = []
        if not words:
            return "pass", 0
        mode, n = words[0], int(words[1]) if len(words) > 1 else 0
        if mode in ("error", "cut"):
            if n <= 0:
                return "pass", 0
            with open(MODEFILE, "w") as f:
                f.write(f"{mode} {n - 1}\n" if n > 1 else "pass\n")
        return mode, n


def log(*words):
    print(time.strftime("%H:%M:%S"), *words, flush=True)


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def upstream(self, body):
        req = urllib.request.Request(UPSTREAM + self.path.removeprefix("/v1"), data=body, method=self.command)
        req.add_header("Content-Type", "application/json")
        if key():
            req.add_header("Authorization", "Bearer " + key())
        try:
            return urllib.request.urlopen(req, timeout=600)
        except urllib.error.HTTPError as e:
            return e

    def plain(self, status, body, ctype="application/json"):
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        resp = self.upstream(None)
        self.plain(resp.status, resp.read(), resp.headers.get("Content-Type", "application/json"))

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if not self.path.endswith("/chat/completions"):
            resp = self.upstream(body)
            self.plain(resp.status, resp.read(), resp.headers.get("Content-Type", "application/json"))
            return
        mode, n = take_mode()
        if mode == "error":
            log("error", n, "-> 500")
            self.plain(500, b'{"error":{"message":"faultllm: internal error, as asked"}}')
            return
        if mode == "down":
            log("down -> 503")
            self.plain(503, b'{"error":{"message":"faultllm: the provider is down, as asked"}}')
            return
        if mode == "stall":
            log("stall", n)
            time.sleep(n)
        resp = self.upstream(body)
        if resp.status != 200:
            log(mode, "-> upstream", resp.status)
            self.plain(resp.status, resp.read(), resp.headers.get("Content-Type", "application/json"))
            return
        self.send_response(200)
        self.send_header("Content-Type", resp.headers.get("Content-Type", "application/json"))
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        sent = 0
        while True:
            chunk = resp.read1(16384) if hasattr(resp, "read1") else resp.read(16384)
            if not chunk:
                break
            if mode == "cut":
                # Half a chunk, and the connection goes: the stream broke.
                self.wfile.write(b"%x\r\n" % (len(chunk) + 100) + chunk[: len(chunk) // 2])
                self.wfile.flush()
                log("cut", n, "-> broke off after", sent, "bytes")
                self.close_connection = True
                self.connection.shutdown(2)
                return
            self.wfile.write(b"%x\r\n" % len(chunk) + chunk + b"\r\n")
            self.wfile.flush()
            sent += len(chunk)
        self.wfile.write(b"0\r\n\r\n")
        self.wfile.flush()
        log(mode, "-> passed", sent, "bytes")


class Server(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True


if __name__ == "__main__":
    if not os.path.exists(MODEFILE):
        with open(MODEFILE, "w") as f:
            f.write("pass\n")
    Server(("0.0.0.0", PORT), Handler).serve_forever()
