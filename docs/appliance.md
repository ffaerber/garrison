# Garrison as a system of its own (plan)

Not built: what comes next, in order. First two experiments, then virtual machines, then the install image. Today Garrison installs onto an Ubuntu machine someone set up (`install.sh`), and other machines join it by hand ([nodes.md](nodes.md)). The goal is the experience of Proxmox: flash an image to a USB stick, install it on a machine, answer a few questions, and the machine is a Garrison. More machines join it into a cluster, Garrison runs virtual machines as well as apps, and the agents manage all of it through Git, as they manage apps now.

The system is to be Talos; the steps there are in [talos.md](talos.md).

## What exists, and what is missing

| Wanted | Exists | Missing |
| --- | --- | --- |
| An image on a USB stick | `install.sh`, safe to run again, takes an answers file | The image: Ubuntu 26.04 with Garrison on it, installing without questions |
| An installer screen: disk, network, hostname, domain, root password | — | A short screen, like Proxmox's |
| Admin, AI providers and their keys, the model | The setup in the browser, at the link `install.sh` ends with | The link shown on the machine's console after boot, as Proxmox shows `https://IP:8006` |
| Everything set up at first boot | `install.sh --answers FILE` | Run once at first boot, with the answers the installer screen wrote |
| Machines in a cluster | `install.sh --join-command` and `--join` | "Join an existing Garrison" on the installer screen; "Add a machine" in the app |
| Virtual machines | A service of a stack with `vm:` (KubeVirt), its disks on ZFS, its screen in the app | Its serial console in the app, start and stop |
| Managed by the agents through Git | The core of Garrison: repos, proposals, approvals, the deployer | Machines and VMs as files in Git, with tools for the agents |

## First: two experiments, beside Garrison

Each in an Incus VM of its own (the host allows nested virtualization), with nothing of Garrison, to answer the risky questions before building on them.

1. **KubeVirt** in a plain k3s: does a VM boot in a VM, from a ZFS volume, next to gVisor and crun, and does its console reach a browser?
2. **Talos Linux**, the operating system made only for Kubernetes (see below), with its ZFS and gVisor extensions: do KubeVirt, OpenEBS ZFS LocalPV and a sandbox under gVisor run there?
   Also hardware added later: a new disk shows up in Talos's API and joins the ZFS pool from a privileged pod (as the `zfs` DaemonSet runs commands now); a GPU needs its driver as a system extension, so the machine's file in Git names it and the machine upgrades to that image, with one reboot; an ESP on the machine's USB needs the USB-serial drivers (CP210x, CH340) in Talos's kernel, passed into a pod as `/dev/ttyUSB0` (Incus can pass a USB device into the test VM). The GPU cannot be tried on this computer, whose GPU runs the LLM and ComfyUI.

### What they found (December 2026)

Both are scripts in [experiments/](../experiments/README.md): `k3s.sh` and `talos.sh` make the machine, and `checks.sh` runs the same checks on either. Versions: k3s v1.37.2 on Ubuntu 26.04, Talos v1.14.8 (Kubernetes v1.37.1), KubeVirt v1.10.0, CDI v1.67.0, OpenEBS ZFS LocalPV v2.11.2.

| Check | k3s on Ubuntu | Talos |
| --- | --- | --- |
| A pod under gVisor | yes | yes, with user namespaces allowed |
| OpenEBS ZFS LocalPV | yes | yes, with its key directory moved under `/var` |
| KubeVirt and CDI | yes | yes |
| `/dev/kvm` for VMs, nested in an Incus VM | yes | yes |
| A VM's disk imported from a URL into a ZFS dataset | yes | yes |
| The VM boots, with hardware virtualization; its serial console in the API | yes | yes |
| Its screen over VNC through the API, a screenshot | yes | yes |

So **KubeVirt fits Garrison as it is**: a VM is objects the deployer can apply, its disk a ZFS volume like an app's data, its console and screen reachable through the Kubernetes API, which the app can proxy as it does the live feed.

**Talos runs everything Garrison needs below the apps**, from an ISO made by its Image Factory with the extensions `zfs`, `gvisor` and `util-linux-tools`. What differs from Ubuntu, each a line in the machine's config or a manifest:

- Talos 1.14 splits its config into documents (`UnattendedInstallConfig`, `KubeNetworkConfig`, `KubeNodeConfig`, ...), and refuses the old keys for the same settings: the install, the pod and service ranges and the control plane's taint are edited in those documents.
- Its default service range, 10.96.0.0/12, holds the test network 10.98.0.0/24, and etcd then found no address of the machine to use: k3s's ranges (10.42/10.43) instead. An install on a real network needs ranges that do not overlap it.
- One machine runs pods on its control plane: the taint goes from `KubeNodeConfig`, as Talos puts back one removed with kubectl.
- User namespaces are off (`user.max_user_namespaces` 0); gVisor needs them.
- The root is read-only: OpenEBS's node plugin keeps keys in `/home/keys`, moved to `/var/openebs/keys`. Every host path Garrison's stacks use must be under `/var`.
- Disks are chosen by serial, not by name: `sda` and `sdb` swapped between two VMs made the same way. Talos 1.14 picks its install disk with a CEL expression (here `'/dev/disk/by-id/...incus_root' in disk.symlinks`); the installer screen and a machine's file in Git name disks the same way.
- There is no shell on the host: the ZFS pool is made from a privileged pod with `nsenter`, one command at a time, as Garrison's `zfs` DaemonSet already runs commands on data.

Not tried yet: Docker for BuildKit and the pipelines' guard (on Talos they would be pods), Sanoid (a pod or a CronJob), a second machine joining, and upgrading Talos to an image with more extensions.

Devices, whatever the system: ESPHome updates over the network from a pod, and the first flash can be done from the person's browser (Web Serial), the server only serving the firmware; devices on the network are found by a pod on the host's network (mDNS, SSDP) or with Akri, which makes each found device a Kubernetes resource a unit's pod can ask for.

## Which operating system

Garrison's machines are servers without a screen, run through the browser and the API, as Proxmox's are. Today that is Ubuntu Server, set up by `install.sh` with `apt`, and Garrison needs from it: ZFS (apps' data, Sanoid, OpenEBS), Docker (BuildKit, the pipelines' guard), k3s and gVisor.

| System | What it is | For Garrison |
| --- | --- | --- |
| Ubuntu Server (now) | A general Linux, changed in place | Everything works; the host can drift from what Git says, and updates happen package by package |
| Talos Linux | Only Kubernetes: no shell, no SSH, no packages; run through an API, its whole setup one YAML file; read-only, updated by swapping the image | The closest to Garrison's pattern: a machine is a file in Git (`garrison/config/machines/`) the agents propose changes to. Costs a large rewrite: the installer becomes a machine config, BuildKit and Sanoid move into pods, k3s becomes Talos's Kubernetes |
| Kairos | Ubuntu made read-only, with k3s and A/B updates | Keeps most of what exists, but not the API-only model |
| Flatcar, Fedora CoreOS | Small read-only container systems | ZFS is awkward on them |

If the Talos experiment works, the install image is Talos's with Garrison's config, and much of step 2 goes away; if not, the image installs Ubuntu as now.

## Steps

### 1. Virtual machines

KubeVirt in k3s: a VM is a Kubernetes object, so it fits what Garrison is.

- **Built:** a VM is a service of a stack, `vm:` in place of `image:` (docs/spec.md, Stack format), so it reuses what apps have: datasets on ZFS as its disks (snapshotted before deploys, restored, moved like an app's data), the unit's NetworkPolicies, its hostname and Ingress, environments. The deployer applies it like an app; the agents propose VMs and changes to them as pull requests, people approve them as now (or not, where the unit's agents decide). `garrison/kubevirt` installs KubeVirt and CDI on every installation; a machine without hardware virtualization runs no VMs. Tested in `vms`.
- **Built:** the Apps page shows each VM's state and opens its screen in the browser (noVNC; KubeVirt's VNC subresource through the API, for the unit's people and root admins).
- **Built:** throwaway VMs for the agents (`vm_start`, `vm_run`, `vm_stop`): a fresh Ubuntu, Debian or Fedora to work in over SSH and throw away, kept nowhere (docs/status.md).
- **Next:** its serial console in the app, start and stop there.
- **Later:** an ISO uploaded to the media library to install from (CDI's upload); which machine a VM runs on, as for apps; who may open its screen.

The stack holds the VM's description; its disks' contents are data, like an app's database: on ZFS, snapshotted and backed up, not in Git. Open: Windows guests (drivers, licences); GPUs passed through to a VM. Not planned: a Kubernetes cluster inside VMs; units are kept apart by namespaces and NetworkPolicies on Garrison's own cluster.

### 2. The install image

An ISO that installs Garrison on the system the second experiment chose (Ubuntu 26.04 as now, or Talos), from a USB stick, with no internet needed for the installer itself.

- Ubuntu's autoinstall (subiquity) with a Garrison profile: the disk layout (root, and the rest for the ZFS pool, or a second disk for it), the network, the hostname. The screen asks only what cannot be found out: disk, network if there is no DHCP, hostname and domain, the root password.
- Proxmox VE's installer (9.x) is the model for the screens, in order: the target disk, with the filesystem behind "Options" (ext4 by default; ZFS with RAID levels across two or more disks; it cannot change without reinstalling); country, time zone and keyboard, guessed from the network; the root password and an administrator's email, where alerts about disks and backups go; the management network, prefilled from DHCP: a fully qualified host name (`pve01.example.com`, whose first part becomes the node's name), a static address, gateway, DNS and the interface (bonds and a VLAN under advanced options); then a summary and install. For Garrison: the system disk, and the disks for the ZFS pool, each shown with its model, kind and size as the Storage page shows them, with the pool's layout (one disk, mirror, RAIDZ) and its name by kind (`nvme`, `ssd`, `hdd`); the machine's name and the domain (`catterick`, `home.example`); the first admin's email. The screen writes the answers file, `MACHINE_NAME` included (`install.sh --name`, docs/nodes.md "Names"). Proxmox calls renaming a node later painful and has no way to; in Garrison it is a request in Git (`machines/renames/`).
- The repo and the binaries on the image; at first boot a systemd unit runs `install.sh --answers` once with what the screen collected, and writes its progress to the console.
- When the install is done, the console shows the setup's link (`https://garrison.<domain>/setup?token=…` and the address), and the setup in the browser goes on as now: the first admin, the AI providers and their keys, the default model.
- Later: the container images on the image too, for an install without internet; the image built by Garrison's own pipeline.

Tested here: Incus boots ISOs, so a fixture `iso` boots the image in an empty VM with the answers given, and the scenarios that follow check the platform as `install` does now.
- **Built: the install image** (`installer/iso/build.sh`): Ubuntu 26.04.1's server ISO, checked against its SHA-256, with Garrison's autoinstall, this checkout and `bin/garrison` on it, and a boot entry "Install Garrison" chosen after 5 seconds. Ubuntu's installer asks only for the disk to install on and the login (or neither, given `--disk largest` and `--login`), installs the whole disk without LVM, and starts the machine from it; `garrison-firstboot.service` then runs `install.sh` on the console, with the image's answers (`--answers`) or else the setup screen, and every login prompt gives the setup's link. It still needs the internet while it installs. Tested in the scenario `iso`, in an empty VM.
- **Built: the setup screen** (`installer/setup.sh`), what the install image starts on the console after the system is installed, and what `sudo ./install.sh` without `--answers` runs on a terminal now: the machine's name (its host name), the domain, the first admin's email, and the disk for the ZFS pool chosen from a list of the machine's whole disks not in use (by model, kind and size; the system disk left out), or a file on the system disk; a disk that holds anything is erased only if its name is typed, then a summary to install or go back. whiptail draws it (Ubuntu Server has it), plain questions without. It writes `/etc/garrison/answers.env`, and the installer goes on from there. Tested on a fake machine by `test/setup_test.sh` (`make check`). Not yet: the image itself, which waits on the choice of system (above), more than one disk (a mirror) at install, and TLS and the LLM on the screen (the browser's setup asks for providers).

### 3. Joining from the installer

The same image's screen offers "Install a new Garrison" or "Join an existing one". Joining asks for the main machine's address and the join code, which the app shows on a machine page for root admins ("Add a machine"); first boot runs the join (`installer/join.sh`). The machine appears in the app, with its pool, CPUs, memory and GPUs. Tested with two VMs, as the scenario `nodes` does.

### 4. Later

- The platform on more than one machine, so it survives one failing (today it runs on the main machine only).
- Machines described in Git (`garrison/config/machines/`): their roles, labels, which units may use them, so an agent can propose moving work.
- Updates of the system itself from the app: Ubuntu's, k3s's, Garrison's, one machine at a time.

## Compared with Harvester

[Harvester](https://github.com/harvester/harvester) (SUSE) is the nearest existing system: an ISO that installs an immutable OS (Elemental, on SLE Micro) with Kubernetes (RKE2), KubeVirt for VMs, Longhorn for replicated storage, Multus for VMs on real networks, and Rancher to manage it. It is a replacement for VMware or Proxmox, run from its UI.

Garrison does not build on it:

- **VMs first, there; Git and agents first, here.** In Harvester, Kubernetes is what VMs run on; in Garrison, a VM is one kind of service of a stack, changed by pull request like the rest.
- **Hardware.** It asks for 8 cores and 32 GB at least, 64 GB recommended; Garrison is for a home machine or a small server, and KubeVirt and CDI were cut to under 1 GiB to fit a 6 GB one (`garrison/kubevirt`).
- **Storage.** Longhorn replicates over the network and suits three or more machines; Garrison's apps live on ZFS, with snapshots before deploys, Sanoid and a dataset per environment.
- **The host.** Its OS leaves no room for what Garrison sets up on the machine: gVisor for the agents' sandboxes, crun, ZFS. Garrison inside it, as a guest cluster, would run its sandboxes and VMs in Harvester's VMs, nested, on two layers of storage.

What to take from it, at the steps that need it:

- **VMs on the home network** (step 1, later): Harvester bridges VMs to the LAN and VLANs with Multus. Garrison's VMs have only the pod network; a VM that must be on the LAN (Home Assistant OS, say) needs the same.
- **Images** (step 1, later): its images are downloaded once and cloned for each VM. Garrison's VMs each copy theirs over HTTP (a CDI DataVolume); a unit's image store would be faster and work offline.
- **The installer and updates** (steps 2 to 4): its ISO offers creating or joining a cluster, as step 3 plans, and its upgrade controller updates OS and Kubernetes one machine at a time. Read both before designing ours.

## Not planned

Proxmox or Incus inside Garrison: either would be a second system next to k3s, outside what Git describes. Garrison's own test VMs stay on Incus, on the computer that runs the tests.
