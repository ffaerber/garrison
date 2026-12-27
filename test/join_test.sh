#!/usr/bin/env bash
# test/join_test.sh: the configuration of a machine that joins another on Talos
# (installer/talos/install.sh --join, config.py, join.py), from talosctl's own
# output with throwaway keys: it has the cluster's secrets for joining and none
# of the keys that command it. Needs talosctl: TALOSCTL, or the one the test
# VMs' keys come with (bin/vm/bin); without it, says so and passes.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
t=${TALOSCTL:-bin/vm/bin/talosctl}
[ -x "$t" ] || { echo "not checked: no talosctl"; exit 0; }
umask 077
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
bad() { echo "FAIL  $*"; exit 1; }
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -subj /CN=test -keyout "$d/ca.key" -out "$d/ca.crt" 2>/dev/null
"$t" gen config catterick https://192.0.2.7:6443 --output "$d/main" --force >/dev/null 2>&1 || bad "talosctl made no configuration"
python3 installer/talos/config.py "$d/main/controlplane.yaml" catterick 192.0.2.7 git.garrison.home.test nvme-A "$d/ca.crt" 60GiB > "$d/main.yaml" || bad "the main machine's"
of() { python3 installer/talos/join.py "$1" "$d/main.yaml"; }
[ "$(of address) $(of registry) $(of cluster)" = "192.0.2.7 git.garrison.home.test catterick" ] || bad "read back: $(of address) $(of registry) $(of cluster)"
[ "$(of ca)" = "$(cat "$d/ca.crt")" ] || bad "the registry's certificate is not read back whole"
version=$(of kubernetes); [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || bad "Kubernetes's version: $version"
"$t" gen secrets --from-controlplane-config "$d/main.yaml" --output-file "$d/secrets.yaml" >/dev/null 2>&1 || bad "talosctl does not read the secrets back"
"$t" gen config catterick https://192.0.2.7:6443 --with-secrets "$d/secrets.yaml" --kubernetes-version "$version" --talos-version v1.15.0 --output-types worker --output "$d/worker.yaml" >/dev/null 2>&1 || bad "no worker's"
for pool in system ata-B; do
  # shellcheck disable=SC2046
  python3 installer/talos/config.py --worker "$pool" "$d/worker.yaml" aldershot 192.0.2.7 git.garrison.home.test nvme-C "$(of ca > "$d/read.crt"; echo "$d/read.crt")" $([ $pool != system ] || echo 60GiB) > "$d/new.yaml" || bad "the new machine's, pool on $pool"
  "$t" validate --config "$d/new.yaml" --mode metal >/dev/null 2>"$d/why" || bad "Talos refuses it, pool on $pool: $(tail -n 3 "$d/why")"
  grep -q "garrison.io/pool-disk: \"$pool\"" "$d/new.yaml" || bad "it does not say where its pool goes"
  grep -q "^hostname: aldershot" "$d/new.yaml" || bad "its name"
  ! grep -q "PRIVATE KEY" "$d/new.yaml" || bad "it holds a private key"
  ! grep -qE "^kind: (KubeTalosAPIAccessConfig|EtcdCAConfig|KubeEtcdEncryptionConfig|KubeServiceAccountConfig)" "$d/new.yaml" || bad "it has what is the main machine's alone"
done
python3 - "$d/main.yaml" "$d/new.yaml" <<'PY' || exit 1
import re, sys
main, new = (open(p).read() for p in sys.argv[1:])
for what, p in {"the machine's token": r"(?m)^    token: (\S+)", "Talos's CA": r"(?m)^        crt: (\S+)", "the cluster's secret": r"(?m)^clusterSecret: (\S+)"}.items():
    a, b = re.search(p, main), re.search(p, new)
    if not a or not b or a[1] != b[1]:
        sys.exit(f"FAIL  {what} differs")
key = re.search(r"(?m)^        key: (\S+)", new)
if key and key[1].strip('"'):
    sys.exit("FAIL  it holds Talos's CA's key")
PY
