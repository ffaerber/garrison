#!/bin/sh
# tools.sh PACKAGES: the zfs container of the zfs DaemonSet: installs what the
# machine itself lacks (PACKAGES, separated by commas; none on Ubuntu, whose
# machine has all), with the machine's own zfs and zpool, whose version is its
# kernel module's; is ready, and waits for the deployer's kubectl exec.
if [ -n "$1" ]; then
  # shellcheck disable=SC2046
  until apk add --no-cache $(echo "$1" | tr , ' ') >/dev/null; do sleep 10; done
  for c in zfs zpool; do
    printf '#!/bin/sh\nexec nsenter -t 1 -m -- %s "$@"\n' "$c" > "/usr/local/bin/$c"
    chmod 755 "/usr/local/bin/$c"
  done
fi
touch /ready
exec sleep infinity
