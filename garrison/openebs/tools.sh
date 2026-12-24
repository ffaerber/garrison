#!/bin/sh
# tools.sh PACKAGES: the zfs container of the zfs DaemonSet: installs what the
# machine itself lacks (PACKAGES, separated by commas; none on Ubuntu, whose
# machine has all), is ready, and waits for the deployer's kubectl exec.
if [ -n "$1" ]; then
  # shellcheck disable=SC2046
  until apk add --no-cache $(echo "$1" | tr , ' ') >/dev/null; do sleep 10; done
fi
touch /ready
exec sleep infinity
