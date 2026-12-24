#!/usr/bin/env python3
"""config.py GENERATED NAME ADDRESS REGISTRY SYSTEM-DISK CA-FILE: Talos's
machine configuration for Garrison, on stdout, from what `talosctl gen config`
wrote for a control plane. It is a file of several documents, whose settings
Talos does not let a patch reach (1.14 and later), so they are changed as text;
one that is not there as expected stops this, as after a change in Talos."""
import re
import sys

path, name, address, registry, disk, ca_file = sys.argv[1:]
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
# k3s's ranges, which the platform's NetworkPolicies and DNS settings know.
change("KubeNetworkConfig", r"^ +- 10\.244\.0\.0/16$", "    - 10.42.0.0/16")
change("KubeNetworkConfig", r"^ +- 10\.96\.0\.0/12$", "    - 10.43.0.0/16")
# One machine: pods run on the control plane too.
i = doc("KubeNodeConfig")
docs[i] = re.sub(r"(?m)^taints:\n(?:[ -].*\n)+", "", docs[i])
# Who reaches whom is said in NetworkPolicies, which flannel alone ignores.
i = doc("KubeFlannelCNIConfig")
docs[i] = docs[i].rstrip("\n") + "\nkubeNetworkPoliciesEnabled: true\n"
# As with k3s: the platform's own admission policies say what may run where
# strangers' code does (garrison/platform); its system pods need the machine.
change("KubeAdmissionControlConfig", r"^ +enforce: baseline$", "        enforce: privileged")
change("KubeAdmissionControlConfig", r"^ +warn: restricted$", "        warn: privileged")
# Images side by side, and unused ones gone in time (installer/node.sh).
change("KubeletConfig", r"^config: \{\}$", """config:
    serializeImagePulls: false
    imageGCHighThresholdPercent: 75
    imageGCLowThresholdPercent: 60""")

ca = open(ca_file).read().strip().replace("\n", "\n    ")
docs.append(f"""apiVersion: v1alpha1
kind: RegistryTLSConfig
name: {registry}
ca: |-
    {ca}
""")
docs.append(f"""apiVersion: v1alpha1
kind: StaticHostConfig
name: {address}
hostnames:
    - {registry}
""")
sys.stdout.write("---\n".join(d if d.endswith("\n") else d + "\n" for d in docs))
