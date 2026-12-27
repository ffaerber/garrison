#!/usr/bin/env bash
# test/image_test.sh: what the install image adds to Talos's configuration
# (installer/talos/image.py): the setup's files go in whole, whatever they
# hold, and the configuration given for download has none of them, nor the
# address of the image's own registry. test/check.sh runs it.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
python3 - <<'PY'
import json, os, subprocess, sys, tempfile

def image(*args, stdin=""):
    r = subprocess.run([sys.executable, "installer/talos/image.py", *args], input=stdin, capture_output=True, text=True)
    if r.returncode:
        sys.exit("FAIL  image.py " + args[0] + ": " + r.stderr)
    return r.stdout

base = "machine:\n    type: controlplane\n---\napiVersion: v1alpha1\nkind: UnattendedInstallConfig\ninstaller:\n    image: 127.0.0.1:5011/garrison/installer:v1 # why\n"
files = {"page.json": '{"Code":"AB"}', "answers.env": "DOMAIN=home.test\n", "talosconfig": "context: x\n---\n", "ca/ca.key": "-----BEGIN\nkey\n", "ca/ca.crt": "crt", "acme-dns.env": "NAMECHEAP_API_KEY='$x\n"}
with tempfile.TemporaryDirectory() as d:
    os.mkdir(d + "/ca")
    for n, c in files.items():
        open(f"{d}/{n}", "w").write(c)
    added = image("keep", d, "catterick", "10.0.0.5", "home.test", "nvme-A", "", "127.0.0.1:5011/garrison/installer:v1")
service = json.loads(added.split("---\n")[1])
got = {f["mountPath"]: f["content"] for f in service["configFiles"]}
if [got["/config/" + os.path.basename(n)] for n in files] != list(files.values()):
    sys.exit("FAIL  the setup's files are not whole in the configuration")
if json.loads(got["/config/machine.json"])["Address"] != "10.0.0.5":
    sys.exit("FAIL  the machine's address is not kept")
clean = image("clean", "factory.example/installer:v1", stdin=base + added)
if clean != base.replace("127.0.0.1:5011/garrison/installer:v1", "factory.example/installer:v1"):
    sys.exit("FAIL  the download still holds what is the setup's:\n" + clean)
PY
