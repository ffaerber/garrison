#!/usr/bin/env bash
# play.sh [FILM]: the agents' tool play in a real Chrome, the image the
# platform runs, against a small game (TestPlayInChrome): seconds, no VM.
# FILM, a file name, keeps the film in bin/.
set -euo pipefail
cd "$(dirname "$0")/.."
image=$(grep -oE 'chromedp/headless-shell:[0-9.]+' garrison/control-plane/kubernetes.yaml | head -n 1)
name=garrison-play-$$
trap 'docker stop "$name" >/dev/null 2>&1 || true' EXIT
mkdir -p bin
docker run -d --rm --network host --name "$name" --entrypoint /headless-shell/headless-shell "$image" --no-sandbox --use-gl=angle --use-angle=swiftshader \
  --remote-debugging-address=127.0.0.1 --remote-debugging-port=19223 --ignore-certificate-errors '--host-resolver-rules=MAP * 127.0.0.1:19443' >/dev/null
for _ in $(seq 50); do curl -sf http://127.0.0.1:19223/json/version >/dev/null && break; sleep 0.2; done
docker run --rm --network host -u "$(id -u):$(id -g)" -v "$PWD:/src" -w /src/control-plane -v garrison-gocache:/cache \
  -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e CGO_ENABLED=0 -e PLAY_CHROME=http://127.0.0.1:19223 -e PLAY_LISTEN=127.0.0.1:19443 \
  ${1:+-e PLAY_FILM=/src/bin/$1} garrison-go:1.27 go test -count=1 -v -run TestPlayInChrome ./internal/gateway
