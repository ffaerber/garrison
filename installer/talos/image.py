#!/usr/bin/env python3
"""image.py: what the install image adds to Talos's configuration
(installer/talos/install.sh, IMAGE_PART), and how it goes again.

  image.py keep WORK NAME ADDRESS DOMAIN SYSTEM-DISK POOL-DISK INSTALL-IMAGE
      documents to append: the files the setup needs after the restart, for its
      service on the disk, and where Talos's installer is pulled from: the
      machine itself
  image.py forget INSTALL-IMAGE
      a patch that takes them out again; Talos comes from INSTALL-IMAGE then
  image.py clean INSTALL-IMAGE
      the configuration on stdin as that patch leaves it, for the download
"""
import json
import os
import re
import sys

SERVICE = "garrison-disk"
REGISTRY = "127.0.0.1:5011"  # control-plane/cmd/garrison-setup


def doc(d):
    # JSON is YAML; one document a line keeps the files' contents as they are.
    return "---\n" + json.dumps(d) + "\n"


def out(kind, **more):
    sys.stdout.write(doc({"apiVersion": "v1alpha1", "kind": kind, **more}))


if sys.argv[1:2] == ["keep"] and len(sys.argv) == 9:
    work, name, address, domain, system, pool, image = sys.argv[2:]
    files = {n: open(f"{work}/{f}").read() for n, f in {
        "page.json": "page.json", "answers.env": "answers.env", "talosconfig": "talosconfig",
        "ca.key": "ca/ca.key", "ca.crt": "ca/ca.crt"}.items()}
    if os.path.exists(f"{work}/acme-dns.env"):
        files["acme-dns.env"] = open(f"{work}/acme-dns.env").read()
    files["machine.json"] = json.dumps({"Name": name, "Address": address, "Domain": domain, "SystemDisk": system, "PoolDisk": pool})
    out("ExtensionServiceConfig", name=SERVICE,
        configFiles=[{"content": c, "mountPath": f"/config/{n}"} for n, c in files.items()])
    if image.split("/")[0] != REGISTRY:
        sys.exit(f"image.py: {image} is not from {REGISTRY}")
    out("RegistryMirrorConfig", name=REGISTRY, endpoints=[{"url": f"http://{REGISTRY}"}])
elif sys.argv[1:2] == ["forget"] and len(sys.argv) == 3:
    out("ExtensionServiceConfig", name=SERVICE, **{"$patch": "delete"})
    out("RegistryMirrorConfig", name=REGISTRY, **{"$patch": "delete"})
    out("UnattendedInstallConfig", installer={"image": sys.argv[2]})
elif sys.argv[1:2] == ["clean"] and len(sys.argv) == 3:
    docs = re.split(r"(?m)^---\n", sys.stdin.read())
    # Talos keeps each document as it was given: these as JSON (doc).
    mine = [d for d in docs if d.startswith("{") and json.loads(d)["name"] in (SERVICE, REGISTRY)]
    if len(mine) != 2:
        sys.exit(f"image.py: {len(mine)} documents of the setup in Talos's configuration, expected two")
    docs = [re.sub(r"(?m)^( +image: )127\.0\.0\.1:5011/\S+", lambda m: m[1] + sys.argv[2], d) for d in docs if d not in mine]
    sys.stdout.write("---\n".join(docs))
else:
    sys.exit(__doc__)
