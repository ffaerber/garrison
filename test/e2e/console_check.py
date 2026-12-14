#!/usr/bin/env python3
"""console_check.py HOST PATH ORIGIN JAR CA WANT WAIT: opens a VM's serial
console as the front end does, a WebSocket (subprotocol plain.kubevirt.io)
at https://HOST/PATH with the person's cookies from the curl cookie jar
JAR, through this machine's Traefik, trusting CA; presses Enter and reads
what the VM prints until WANT shows, for up to WAIT seconds. Exits 1 if
it does not. Only the standard library, as vnc_check.py.
"""
import base64, os, socket, ssl, struct, sys, time

host, path, origin, jar, ca = sys.argv[1:6]
cookies = []
for line in open(jar):
    f = line.rstrip("\n").split("\t")
    if line.startswith("#HttpOnly_"):
        f[0] = f[0][len("#HttpOnly_"):]
    elif line.startswith("#") or len(f) < 7:
        continue
    d = f[0].lstrip(".")
    if host == d or host.endswith("." + d):
        cookies.append(f[5] + "=" + f[6])

ctx = ssl.create_default_context(cafile=ca)
s = ctx.wrap_socket(socket.create_connection(("127.0.0.1", 443), timeout=30), server_hostname=host)
key = base64.b64encode(os.urandom(16)).decode()
s.sendall((f"GET {path} HTTP/1.1\r\nHost: {host}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
           f"Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: plain.kubevirt.io\r\n"
           f"Origin: {origin}\r\nCookie: {'; '.join(cookies)}\r\n\r\n").encode())
head = b""
while b"\r\n\r\n" not in head:
    c = s.recv(1)
    if not c:
        sys.exit(f"closed before the upgrade: {head[:200]!r}")
    head += c
status = head.split(b"\r\n", 1)[0].decode()
if " 101 " not in status:
    sys.exit(f"no WebSocket: {status}")

buf = b""
def recv(n):
    global buf
    while len(buf) < n:
        c = s.recv(65536)
        if not c:
            sys.exit(f"the connection closed after {time.time() - start:.0f}s")
        buf += c
    out, buf = buf[:n], buf[n:]
    return out

def frame():
    b0, b1 = recv(2)
    n = b1 & 0x7F
    if n == 126:
        n = struct.unpack(">H", recv(2))[0]
    elif n == 127:
        n = struct.unpack(">Q", recv(8))[0]
    data = recv(n)
    if b0 & 0x0F == 8:
        sys.exit(f"closed by the server: {data!r}")
    return data

def send(data):
    mask = os.urandom(4)
    s.sendall(bytes([0x82, 0x80 | len(data)]) + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

start = time.time()
want, wait = sys.argv[6].encode(), int(sys.argv[7])
s.settimeout(5)
seen, pressed = b"", 0.0
while want not in seen:
    if time.time() - start > wait:
        sys.exit(f"no {want!r} after {wait}s; it said: {seen[-300:]!r}")
    if time.time() - pressed > 10:  # Enter now and then, as a person would
        send(b"\r")
        pressed = time.time()
    try:
        seen += frame()
    except socket.timeout:
        pass
print(f"it said {want.decode()!r} after {time.time() - start:.0f}s")
