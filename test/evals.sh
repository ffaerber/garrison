#!/usr/bin/env bash
# test/evals.sh [garrison eval's flags]: the agents' evals on this machine
# (docs/ideas.md, "Evals"): the sandbox image built from sandbox/, and
# garrison eval in a Go container beside this machine's Docker, on the LLM
# of .env (DEFAULT_MODEL among PROVIDERS, its key from <NAME>_API_KEY), or
# EVAL_LLM and EVAL_MODEL. A few minutes; no VM.
set -euo pipefail
cd "$(dirname "$0")/.."
ENV_FILE=${ENV_FILE:-.env}
# setting NAME: NAME from the environment, else from ENV_FILE.
setting() {
  local v=${!1:-}
  if [ -z "$v" ] && [ -f "$ENV_FILE" ]; then
    v=$(sed -n "s/^$1=//p" "$ENV_FILE" | tail -1)
    v=${v#\"}; v=${v%\"}
  fi
  printf '%s' "$v"
}
llm=$(setting EVAL_LLM) model=$(setting EVAL_MODEL) key=$(setting EVAL_LLM_KEY)
if [ -z "$llm" ] || [ -z "$model" ]; then
  default=$(setting DEFAULT_MODEL)
  provider=${default%%/*} model=${default#*/}
  for p in $(setting PROVIDERS); do
    [ "${p%%=*}" = "$provider" ] && llm=${p#*=}
  done
  if [ -z "$llm" ]; then
    llm=http://127.0.0.1:11434/v1 model=$(setting LOCAL_MODEL)
    model=${model:-qwen3.8-64k:latest}
  fi
  var=$(tr 'a-z-' 'A-Z_' <<<"$provider")_API_KEY
  key=$(setting "$var")
fi
# Paths in this checkout, as the container sees it: it is at /src there.
args=()
for a in "$@"; do
  case $a in "$PWD"/*) args+=("/src/${a#"$PWD"/}") ;; *) args+=("$a") ;; esac
done
set -- "${args[@]}"
# GATEWAY is this computer as a test VM reaches it; here it is the loopback.
llm=${llm//GATEWAY/127.0.0.1}
# -record, -replay and -answers only read recorded turns: no sandbox, no LLM.
if [[ " $* " != *" -record "* && " $* " != *" -replay "* && " $* " != *" -answers "* ]]; then
  echo "==> the sandbox image"
  docker build -q --build-arg PACKAGES='chromium ffmpeg font-dejavu' -t garrison-sandbox:eval sandbox >/dev/null
  echo "==> garrison eval on $model at $llm"
fi
docker volume create garrison-gocache >/dev/null
# The key goes to the container as an environment variable, never on its
# command line.
exec docker run --rm --network host \
  -u "$(id -u):$(id -g)" --group-add "$(stat -c %g /var/run/docker.sock)" \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$PWD:/src" -w /src \
  -v garrison-gocache:/cache -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e CGO_ENABLED=0 \
  -e EVAL_LLM="$llm" -e EVAL_MODEL="$model" -e EVAL_LLM_KEY="$key" \
  golang:1.27-alpine go run ./control-plane/cmd/garrison eval "$@"
