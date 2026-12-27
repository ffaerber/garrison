# More machines

A Garrison installation starts on one machine, the **main** one. Other machines join it to give the apps and the agents' sandboxes more room, each with a ZFS pool of its own. The platform (the Git server, Keycloak, Traefik, the control plane, the monitoring, the pipelines) stays on the main machine. How it works inside: [kubernetes.md](kubernetes.md), "More machines".

## Joining a machine

The machines are on one network: the new one reaches the main one on ports 443 (the registry, through Traefik), 6443 (Kubernetes), 50000 and 50001 (Talos), and they reach each other for the pod network (flannel's VXLAN, UDP 8472, on Talos 4789). Tested on Talos with two VMs (the scenario `nodes`), not yet on real machines.

1. Start the new machine from the stick that installed the main one ([talos.md](talos.md), "The install image"), open the page its screen names, and type the code.
2. Choose *One more machine for a Garrison that runs already* and the zip of keys the main machine gave you when you installed it. Give the machine a name and choose its disks. **What they hold is lost.**
3. It installs itself, restarts and joins; the page ends there. A few minutes later the feed says that it joined and the Storage page lists its pool. From then on it takes work.

From another computer instead, with the machine started from Talos's own ISO: `installer/talos/install.sh --join garrison-catterick --node ADDRESS --name aldershot --system-disk ID [--pool-disk ID]`, where `garrison-catterick` is the folder of keys.

A name another machine has is refused, before any disk is touched. If the pool cannot be made, the feed says why, and no data goes to the machine until it can.

### On Ubuntu (no longer tested)

The new machine runs Ubuntu 26.04 and reaches the main one on ports 443 (the registry, through Traefik) and 6443 (Kubernetes), and the machines reach each other for the pod network (flannel's VXLAN, UDP 8472).

1. On the main machine, ask for the command:

   ```
   sudo ./install.sh --join-command
   ```

   It prints `sudo ./install.sh --join ADDRESS --domain DOMAIN --token TOKEN --ca-sha256 FINGERPRINT`, and the names the machines have already. The token lets a machine into the cluster: treat it as a password.
2. On the new machine, with this repository checked out, run that command. Add `--name aldershot` to name it (see "Names"; otherwise its host name), and `--pool-device /dev/sdX` to make its pool on a disk of its own (otherwise a sparse file of `--pool-size`, 20G by default, on the root disk).

The script (`installer/join.sh`):
- checks the certificate of the main machine against the fingerprint;
- installs ZFS, gVisor and crun;
- points `git.garrison.<domain>` at the main machine and trusts its certificate, for pulling images;
- makes the pool and has Sanoid snapshot it;
- joins as a k3s agent.

Running it again changes only what differs. On the main machine, `kubectl get nodes` lists the new machine; once it is Ready, it takes work.

## Names

Each machine has a name: its host name, and the node's name in Kubernetes, which the Storage page, alerts, `moves/` (`to: aldershot`) and `storage/copies.yaml` use. Lowercase letters, digits and hyphens, starting with a letter, at most 63 long: `catterick`, `aldershot`, `node-2`.

**At install:** `sudo ./install.sh --answers my.env --name catterick` (or `MACHINE_NAME=catterick` in the answers file), and `--name aldershot` on a machine that joins. The installer sets the host name (`hostnamectl`, `/etc/hosts`; cloud-init leaves a name changed so alone) and k3s's `node-name`. Without `--name`, a machine is called by its host name. Joining with a name another machine has is refused, saying so.

**Later:** a machine keeps the name it was installed with, also when its host name changes (a cloned test VM gets a new one): Garrison does not follow the host name. To rename a machine, a root admin approves a request in garrison/config, `machines/renames/<any>.yaml`:

```yaml
from: node2
to: aldershot
```

The approval check refuses a name that cannot be a machine's, or two requests for one name. Kubernetes cannot rename a node, so the machine comes back as a new one. Once merged, the deployer (`internal/gitops/renames.go`, `internal/apply/rename.go`) tells the machine its new name:

- **On Talos** by a pod of a DaemonSet (`internal/machineos/rename.go`), in the namespace `garrison-machine`, which alone gets rights over the machine from Talos and is deleted afterwards. It writes the name into Talos's configuration and restarts the machine. Kubernetes starts the DaemonSet's pod on the new node by itself; there it deletes the pods still bound to the old one, the deployer's among them, which nothing else would for minutes. The file `machine.yaml` you keep with the machine's keys still has the old name: change it there, should you ever set the machine up from it again.
- **On Ubuntu** through its zfs pod: host name, `/etc/hosts` and k3s's `node-name`; k3s restarts, with the old node's pod network cleared first.

The new node gets a new range of pod addresses, and a pod that still got an old one, which nothing routes to, is deleted and made again. Once that node is ready, every volume on the machine is pointed at it (its ZFSVolume's owner; its PersistentVolume and claim made again over the same dataset, as a PV's machine cannot change), and the old node goes, with its k3s password and ZFSNode. Nothing is copied: the data stays where it is. What runs on the machine stops meanwhile, a minute or two; renaming the main machine restarts the whole platform, the deployer included, which goes on where it was. The feed records the start and the end, and names `storage/copies.yaml` and `storage/pools.yaml` if they still use the old name. On Ubuntu, running the installer again with an old name refuses, pointing here. Tested in the scenario `rename` (the main machine).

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

**What changed is told (to do, but for new disks: [storage.md](storage.md), "A new disk").** At every boot, and every few minutes after (for what is plugged in while it runs: USB sticks, disks), each machine takes stock of its hardware: CPUs and memory, disks (by their IDs, size, model, SMART health) and the pools on them, GPUs, USB devices, network interfaces with their links, and the kernel. A container of the node's DaemonSet (the `zfs` pod's, which already reads the host) writes it as the machine's inventory; the deployer keeps the last one of each machine (Postgres) and compares.

- **A reboot is told:** when, after how long down, and why where it can tell (an update, a power loss: no clean shutdown in the journal).
- **Every difference is told:** a disk added or gone, a pool degraded, memory or CPUs changed, a GPU found or lost (or its driver), a USB device plugged in or out, a link up or down or slower. As a system message in the commander's chat of each root admin, and a post in garrison's feed: `catterick: a new disk, WD Red 4 TB (ata-WDC_WD40EFRX-…), not in a pool`, `aldershot: the Zigbee stick is gone; zigbee2mqtt in home needs it`.
- **What needs a person is offered, never done:** a new disk to add to a pool or make a new one of (as a change to `pools.yaml`, storage.md), a GPU whose driver is missing, apps that now cannot run for lack of what they need. The commander proposes; a root admin approves.
- **A disk gone or failing is an alert,** not only a message (`ZpoolDegraded`, SMART), as it may cost data.
- Labels follow the inventory: what a machine has becomes its node's labels (above), so the scheduler sees new hardware at once.

Tested in the test VMs: Incus adds and removes disks and USB devices on a running VM, and a reboot of a scenario's VM gives the first message.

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
- **Leaving.** On Talos a machine leaves with `kubectl drain <node> --ignore-daemonsets --delete-emptydir-data`, `talosctl --nodes <its address> --endpoints <the main one's> reset` (which empties its disk) and `kubectl delete node <node>`. On Ubuntu with `kubectl drain <node> --ignore-daemonsets` and `kubectl delete node <node>` on the main one, and `/usr/local/bin/k3s-agent-uninstall.sh` on it. Its apps' data stays in its pool: move them first (`moves/`, above).
