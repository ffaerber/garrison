#!/usr/bin/env python3
"""config.py [--worker POOL-DISK] GENERATED NAME ADDRESS REGISTRY SYSTEM-DISK CA-FILE [SIZE]: Talos's
machine configuration for Garrison, on stdout, from what `talosctl gen config`
wrote for a control plane. It is a file of several documents, whose settings
Talos does not let a patch reach (1.14 and later), so they are changed as text;
one that is not there as expected stops this, as after a change in Talos.
With SIZE, Talos takes that much of its disk, and the pool gets the rest.
With --worker, GENERATED is that of a machine that joins, and ADDRESS the main
one's; the deployer finds in the node's annotation garrison.io/pool-disk which
disk its pool goes on: an ID, or `system` for the rest of Talos's own
(control-plane/internal/gitops/joined.go)."""
import re
import sys

pool_disk = None
if sys.argv[1:2] == ["--worker"]:
    pool_disk = sys.argv[2]
    del sys.argv[1:3]
path, name, address, registry, disk, ca_file = sys.argv[1:7]
size = sys.argv[7] if len(sys.argv) > 7 else ""
docs = re.split(r"(?m)^---\n", open(path).read())


def doc(kind):
    """The number of the document of that kind."""
    hits = [i for i, d in enumerate(docs) if re.search(rf"(?m)^kind: {kind}$", d)]
    if len(hits) != 1:
        sys.exit(f"config.py: {len(hits)} documents {kind} in Talos's configuration, expected one")
    return hits[0]


def change(kind, pattern, new):
    i = doc(kind)
    docs[i], n = re.subn(pattern, lambda _: new, docs[i], flags=re.M)
    if n != 1:
        sys.exit(f"config.py: {kind}: {pattern!r} is there {n} times, expected once")


# The disk Talos goes on, by its id: sda and sdb change places.
change("UnattendedInstallConfig", r"^( +)match: .*$", f"        match: \"disk.symlinks.exists(l, l.startsWith('/dev/disk/by-id/') && l.endsWith('{disk}'))\"")
change("HostnameConfig", r"^auto: .*$", f"hostname: {name}")
# The ranges, which the platform's NetworkPolicies and DNS settings know.
change("KubeNetworkConfig", r"^ +- 10\.244\.0\.0/16$", "    - 10.42.0.0/16")
change("KubeNetworkConfig", r"^ +- 10\.96\.0\.0/12$", "    - 10.43.0.0/16")
i = doc("KubeNodeConfig")
if pool_disk:
    docs[i] = docs[i].rstrip("\n") + f"\nannotations:\n    garrison.io/pool-disk: \"{pool_disk}\"\n"
else:
    # The main machine: pods run on the control plane too.
    docs[i] = re.sub(r"(?m)^taints:\n(?:[ -].*\n)+", "", docs[i])
# Who reaches whom is said in NetworkPolicies, which flannel alone ignores.
if not pool_disk:
    i = doc("KubeFlannelCNIConfig")
    docs[i] = docs[i].rstrip("\n") + "\nkubeNetworkPoliciesEnabled: true\n"
# The platform's own admission policies say what may run where
# strangers' code does (garrison/platform); its system pods need the machine.
if not pool_disk:
    change("KubeAdmissionControlConfig", r"^ +enforce: baseline$", "        enforce: privileged")
    change("KubeAdmissionControlConfig", r"^ +warn: restricted$", "        warn: privileged")
# The kubelet, in the form from before 1.14 (machine.kubelet), as only that
# one knows extraMounts and Talos takes just one of the two. It runs in a
# container of its own and sees only what it is given of the machine: the
# pool, whose datasets are mounted while it runs (rshared), and Garrison's
# settings. Without them no pod may mount a folder there that has to exist
# (hostPath, type Directory), which keeps a database from starting on an empty
# one while the pool is away. Images are pulled side by side, and unused ones
# go in time.
i = doc("KubeletConfig")
image = re.search(r"(?m)^image: (\S+)", docs[i])
if not image:
    sys.exit("config.py: KubeletConfig names no image")
del docs[i]
mounts = "".join(f"""            - destination: {d}
              type: bind
              source: {d}
              options: [rbind, rshared, rw]
""" for d in ("/var/garrison", "/var/lib/garrison"))
machine = [i for i, d in enumerate(docs) if re.search(r"(?m)^machine:$", d)]
if len(machine) != 1:
    sys.exit("config.py: no machine: in Talos's configuration")
docs[machine[0]] = re.sub(r"(?m)^machine:\n", lambda _: f"""machine:
    kubelet:
        image: {image[1]}
        defaultRuntimeSeccompProfileEnabled: true
        extraConfig:
            serializeImagePulls: false
            imageGCHighThresholdPercent: 75
            imageGCLowThresholdPercent: 60
        extraMounts:
{mounts}""", docs[machine[0]], count=1)

ca = open(ca_file).read().strip().replace("\n", "\n    ")
docs.append(f"""apiVersion: v1alpha1
kind: RegistryTLSConfig
name: {registry}
ca: |-
    {ca}
""")
# The deployer updates Talos itself: from a job in this namespace, which holds
# nothing else and is there only meanwhile (control-plane/internal/gitops/
# machine.go).
if not pool_disk:
    docs.append("""apiVersion: v1alpha1
kind: KubeTalosAPIAccessConfig
allowedRoles:
    - os:admin
allowedKubernetesNamespaces:
    - garrison-machine
""")
# The Kubernetes API server reserves what it uses here, some 800 MB, not
# Talos's 512: the kernel, when memory is gone before Talos acts, takes first
# whoever uses more than it reserved, and nothing works without this one.
if not pool_disk:
    i = doc("KubeAPIServerConfig")
    docs[i] = docs[i].rstrip("\n") + """
resources:
    requests:
        cpu: 200m
        memory: 768Mi
"""
# Whom Talos kills when the machine is short of memory. On its own it spares
# every pod with a memory limit, and so the agents and the apps, and takes the
# largest without one: Keycloak, Postgres or the Git server. Here the agents'
# sandboxes go first, which may take far more than they reserve and whose work
# is tried again: their limit is 4096 bytes below a whole MiB
# (control-plane/internal/sandbox/kube.go), as Talos knows no pod by its name.
# Then the largest other pod with a limit; one without never.
docs.append("""apiVersion: v1alpha1
kind: OOMConfig
strictCgroupClassOrdering: false
cgroupRankingExpression: |-
    class != Burstable || !memory_max.hasValue() ? 0.0 :
    (memory_max.orValue(0u) % 1048576u == 1044480u ? 1000.0 : 1.0) * double(memory_current.orValue(0u))
""")
docs.append(f"""apiVersion: v1alpha1
kind: StaticHostConfig
name: {address}
hostnames:
    - {registry}
""")
if size:
    # The pool's partition, whose label is r-pool (host.sh, talos_pool).
    mine = [i for i, d in enumerate(docs) if re.search(r"(?m)^kind: VolumeConfig$", d) and re.search(r"(?m)^name: EPHEMERAL\b", d)]
    if len(mine) != 1 or re.search(r"(?m)^provisioning:", docs[mine[0]]):
        sys.exit("config.py: Talos's configuration has no VolumeConfig EPHEMERAL to limit")
    docs[mine[0]] = docs[mine[0]].rstrip("\n") + f"\nprovisioning:\n    maxSize: {size}\n"
    docs.append("""apiVersion: v1alpha1
kind: RawVolumeConfig
name: pool
provisioning:
    diskSelector:
        match: system_disk
    minSize: 10GiB
""")
sys.stdout.write("---\n".join(d if d.endswith("\n") else d + "\n" for d in docs))
