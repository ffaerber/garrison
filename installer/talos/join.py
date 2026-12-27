#!/usr/bin/env python3
"""join.py WHAT FILE: what a machine that joins must know of the main one, from
FILE, the main one's configuration for Talos (config.py wrote it):

  address     where the main machine is
  registry    the name of Garrison's registry
  ca          the certificates its registry is trusted with
  cluster     the cluster's name
  kubernetes  the version of its Kubernetes

One that is not there as expected stops this, as after a change in Talos."""
import re
import sys

what, path = sys.argv[1:3]
docs = re.split(r"(?m)^---\n", open(path).read())


def doc(kind, having=""):
    hits = [d for d in docs if re.search(rf"(?m)^kind: {kind}\b", d) and having in d]
    if len(hits) != 1:
        sys.exit(f"join.py: {len(hits)} documents {kind} in {path}, expected one")
    return hits[0]


def value(text, pattern):
    m = re.search(pattern, text, re.M)
    if not m:
        sys.exit(f"join.py: {pattern!r} is not in {path}")
    return m[1].strip("\"'")


if what == "address":
    print(value(doc("StaticHostConfig", "git.garrison."), r"^name: (\S+)"))
elif what == "registry":
    print(value(doc("RegistryTLSConfig", "git.garrison."), r"^name: (\S+)"))
elif what == "ca":
    certs = re.findall(r"-----BEGIN CERTIFICATE-----.*?-----END CERTIFICATE-----", doc("RegistryTLSConfig", "git.garrison."), re.S)
    if not certs:
        sys.exit(f"join.py: the registry has no certificate in {path}")
    print("\n".join(re.sub(r"(?m)^\s+", "", c) for c in certs))
elif what == "cluster":
    print(value(doc("KubeClusterConfig"), r"^clusterName: (\S+)"))
elif what == "kubernetes":
    print(value("\n".join(docs), r"^\s*image: \S+/kubelet:v(\d+\.\d+\.\d+)"))
else:
    sys.exit(__doc__)
