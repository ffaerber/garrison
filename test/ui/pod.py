"""The pod of a browser scenario, as JSON, from the environment run.sh sets."""

import json
import os

e = os.environ
env = {"OUT": "/out", "HOME": "/tmp", "PYTHONDONTWRITEBYTECODE": "1"}
for n in ("GARRISON_IP", "DOMAIN", "TIMEZONE", "ADMIN_USER", "ADMIN_PASSWORD", "PASSWORD", "UI_PART", "UI_SITE", "SEE_WHO", "SEE_PAGE", "SEE_TEXT"):
    if e.get(n):
        env[n] = e[n]
dirs = {"ui": ("/ui", e["UI_DIR"], True), "apps": ("/apps", e["APPS_DIR"], True), "out": ("/out", e["OUT_DIR"], False)}
# Without a type: with one the kubelet looks for the directory itself, and on
# Talos it is in a container that does not see these.
volumes = [{"name": n, "hostPath": {"path": path}} for n, (_, path, _) in dirs.items()]
mounts = [{"name": n, "mountPath": at, "readOnly": ro} for n, (at, _, ro) in dirs.items()]
# Chromium's shared memory: a container's 64 MB is too little for some pages.
volumes.append({"name": "shm", "emptyDir": {"medium": "Memory"}})
mounts.append({"name": "shm", "mountPath": "/dev/shm"})
print(json.dumps({"apiVersion": "v1", "kind": "Pod", "metadata": {"name": e["POD"], "labels": {"app": "ui"}}, "spec": {
    "restartPolicy": "Never", "automountServiceAccountToken": False, "terminationGracePeriodSeconds": 1,
    "containers": [{
        "name": "ui", "image": "docker.io/library/garrison-ui:test", "imagePullPolicy": "Never", "workingDir": "/ui",
        "command": ["python3", "-u", e["SCRIPT"]], "env": [{"name": k, "value": v} for k, v in env.items()], "volumeMounts": mounts}],
    "volumes": volumes}}))
