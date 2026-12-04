# More machines

A Garrison installation starts on one machine, the **main** one. Other machines join it to give the apps and the agents' sandboxes more room, each with a ZFS pool of its own. The platform (Gitea, Keycloak, Traefik, the control plane, the monitoring, the pipelines) stays on the main machine. How it works inside: [kubernetes.md](kubernetes.md), "More machines".

## Joining a machine

The new machine runs Ubuntu 26.04 and reaches the main one on ports 443 (the registry, through Traefik) and 6443 (Kubernetes), and the machines reach each other for the pod network (flannel's VXLAN, UDP 8472).

1. On the main machine, ask for the command:

   ```
   sudo ./install.sh --join-command
   ```

   It prints `sudo ./install.sh --join ADDRESS --domain DOMAIN --token TOKEN --ca-sha256 FINGERPRINT`. The token lets a machine into the cluster: treat it as a password.
2. On the new machine, with this repository checked out, run that command. Add `--pool-device /dev/sdX` to make its pool on a disk of its own (otherwise a sparse file of `--pool-size`, 20G by default, on the root disk).

The script (`installer/join.sh`):
- checks the certificate of the main machine against the fingerprint;
- installs ZFS, gVisor and crun;
- points `git.<domain>` at the main machine and trusts its certificate, for pulling images;
- makes the pool and has Sanoid snapshot it;
- joins as a k3s agent.

Running it again changes only what differs. On the main machine, `kubectl get nodes` lists the new machine; once it is Ready, it takes work.

## What runs where

| What | Where |
| --- | --- |
| The platform's services | The main machine (their Deployments name it, `system.Render`) |
| An app's services with data | The machine that holds its data |
| An app's services without data | Any machine |
| An agent's sandbox | Any machine; with its unit's media library, that library's machine. Its workspace stays where its first pod ran |
| The zfs pod, OpenEBS's agent, node-exporter, Alloy, the sandbox image | Every machine |

**Where an app's data goes.** When an environment is first deployed with data, the deployer picks its machine:
1. the machine of a share the stack mounts;
2. otherwise the machine whose pool has the most free space.

The environment's volumes stay on that machine. Its datasets are at `garrison/ns/<unit>/stacks/<name>/<name>.<unit>.<dataset>` in that machine's pool, a share's at `garrison/ns/<unit>/shares/<unit>.shares.<share>`. Before a redeploy, the deployer snapshots them there. A restore copies a snapshot back there.

## Hardware an app needs (design)

**GPUs, built, not yet tried on real hardware** (the test VMs have none). A service asks for one with `devices: [gpu]`, which becomes a limit of `nvidia.com/gpu: 1` and NVIDIA's runtime (`runtimeClassName: nvidia`). Where the installer (`install.sh`, `--join`) finds an NVIDIA GPU (PCI vendor 10de, a display controller) whose driver answers (`nvidia-smi -L`), it installs NVIDIA's container toolkit, whose runtime k3s adds to containerd as `nvidia`, and labels the node `garrison.io/gpu=nvidia`; there NVIDIA's device plugin (`garrison/platform`) offers each GPU to Kubernetes, which runs such a pod only on a machine with a free one. A GPU without its driver is named and left alone: install it (`ubuntu-drivers install --gpgpu`), reboot, and run the installer again. Everything else runs on any machine, or on its data's.

The rest is a design (and beyond machines, sensors and other devices: [devices.md](devices.md), an idea):

**Machines say what they have.** At install and join, and again at every boot, each machine's hardware becomes labels on its node: `garrison.io/gpu: nvidia`, `garrison.io/gpu-memory: 24Gi`, `garrison.io/arch: arm64`, `garrison.io/disk: nvme`, and one per known USB device (`garrison.io/usb-zigbee`, `garrison.io/usb-coral`). The labels are written by the platform, never by a stack, so an app cannot claim hardware it lacks.

**Services say what they need,** not where:

```yaml
services:
  ollama:
    needs: { gpu: nvidia, gpu-memory: 16Gi }   # at least
  zigbee2mqtt:
    needs: [usb-zigbee]
```

- `needs` becomes the pod's node affinity: a machine with every label, and at least the amounts asked.
- **With data:** the deployer places new data only on a machine that has what the environment's services need, as it now looks at shares and free space. An environment whose data is already on a machine without it is refused, like data on two machines, with the way out: move it there first (`moves/`).
- **Checked on review:** the approval check fails a config pull request that needs what no machine has ("no machine has gpu-memory 16Gi: the largest is 8Gi on main"), and one whose data would be on a machine without it.
- **Shown:** the dashboard lists each machine with its labels, and unit.md each app with what it needs and where it runs.

## Limits

- **Data moves on request.** An app's data stays on the machine that holds it; if that machine is down, so is the app (there are no copies on other machines yet). A request in the unit's config moves an environment with its data: `moves/<name>.yaml` with `stack`, `environment` (main by default) and `to:` the machine's name. Once merged, the deployer stops the environment, sends its datasets to that machine (`zfs send -R`, with their properties and snapshots), points its volumes there and starts it there; the old copy stays on the old machine as `<dataset>.moved-<time>`, a way back, until someone destroys it. The feed records it. It copies everything first while the app runs, and stops it only for the copy of what changed meanwhile; it streams through the Kubernetes API, which suits small data; an environment that mounts a unit's share cannot move alone.
- **A sandbox's workspace stays where it was made.** A chat whose workspace is on one machine cannot also mount a media library on another.
- **The main machine runs the platform.** If it is down, nothing is deployed and nobody signs in, though apps elsewhere keep running.
- **Leaving.** A machine leaves with `kubectl drain <node> --ignore-daemonsets` and `kubectl delete node <node>` on the main one, and `/usr/local/bin/k3s-agent-uninstall.sh` on it. Its apps' data stays in its pool: move them first (`moves/`, above).
