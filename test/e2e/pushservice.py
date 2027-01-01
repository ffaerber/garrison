#!/usr/bin/env python3
# pushservice.py PORT: a push service as the browsers' makers run one, for
# the scenario notify. It keeps what Garrison sends each device, sealed as it
# is, and gives it to the browser of the test:
#   POST /<device>   a message; refused without what the standard asks
#   GET  /<device>   the messages so far, as JSON, each body in base64
import base64
import http.server
import json
import sys
import threading

got, lock = {}, threading.Lock()


class Service(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def answer(self, status, body=b""):
        self.send_response(status)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        h = self.headers
        ok = (h.get("Authorization") or "").startswith("vapid t=") and h.get("Content-Encoding") == "aes128gcm" and (h.get("TTL") or "").isdigit() and len(body) <= 4096
        print(self.path, len(body), "taken" if ok else "refused", flush=True)
        if not ok:
            return self.answer(400)
        with lock:
            got.setdefault(self.path, []).append(base64.b64encode(body).decode())
        self.answer(201)

    def do_GET(self):
        with lock:
            self.answer(200, json.dumps(got.get(self.path, [])).encode())


http.server.ThreadingHTTPServer(("0.0.0.0", int(sys.argv[1])), Service).serve_forever()
