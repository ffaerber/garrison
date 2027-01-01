#!/bin/sh
# The file browser on loopback, with its users named by the gate's header,
# and the gate on :8080. The media library is /srv, the file browser's own
# data /database. If either stops, the container stops, and Kubernetes
# starts it again.
#
# Everyone signed in sees the whole library (folder /), and may change
# files as far as the file browser knows: the gate refuses changes from
# anyone not of the unit. No share links of its own (public links past the
# sign-in), and the gate closes their paths too: Garrison's links open one
# file, which the gate hands out by itself (docs/sharing.md). Runs as root: the agents write the
# library as root.
set -eu
filebrowser --root /srv --database /database/filebrowser.json \
  --address 127.0.0.1 --port 8081 \
  --auth-header X-Garrison-User --auth-header-perms write,delete \
  --oidc-default-scope / --shares false &
fb=$!
garrison gate -listen :8080 -upstream http://127.0.0.1:8081 -files /srv &
gate=$!
while kill -0 "$fb" 2>/dev/null && kill -0 "$gate" 2>/dev/null; do sleep 5; done
echo "the file browser or the gate stopped" >&2
exit 1
