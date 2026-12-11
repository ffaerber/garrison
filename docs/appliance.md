# Garrison as a system of its own (plan)

Not built: what comes next, in order. Today Garrison installs onto an Ubuntu machine someone set up (`install.sh`), and other machines join it by hand ([nodes.md](nodes.md)). The goal is the experience of Proxmox: flash an image to a USB stick, install it on a machine, answer a few questions, and the machine is a Garrison. More machines join it into a cluster, Garrison runs virtual machines as well as apps, and the agents manage all of it through Git, as they manage apps now.

## What exists, and what is missing

| Wanted | Exists | Missing |
| --- | --- | --- |
| An image on a USB stick | `install.sh`, safe to run again, takes an answers file | The image: Ubuntu 26.04 with Garrison on it, installing without questions |
| An installer screen: disk, network, hostname, domain, root password | — | A short screen, like Proxmox's |
| Admin, AI providers and their keys, the model | The setup in the browser, at the link `install.sh` ends with | The link shown on the machine's console after boot, as Proxmox shows `https://IP:8006` |
| Everything set up at first boot | `install.sh --answers FILE` | Run once at first boot, with the answers the installer screen wrote |
| Machines in a cluster | `install.sh --join-command` and `--join` | "Join an existing Garrison" on the installer screen; "Add a machine" in the app |
| Virtual machines | — | KubeVirt: a VM is a stack in a unit's config |
| Managed by the agents through Git | The core of Garrison: repos, proposals, approvals, the deployer | Machines and VMs as files in Git, with tools for the agents |

## Steps

### 1. The install image

An ISO that installs Ubuntu 26.04 with Garrison, from a USB stick, with no internet needed for the installer itself.

- Ubuntu's autoinstall (subiquity) with a Garrison profile: the disk layout (root, and the rest for the ZFS pool, or a second disk for it), the network, the hostname. The screen asks only what cannot be found out: disk, network if there is no DHCP, hostname and domain, the root password.
- The repo and the binaries on the image; at first boot a systemd unit runs `install.sh --answers` once with what the screen collected, and writes its progress to the console.
- When the install is done, the console shows the setup's link (`https://<domain>/setup?token=…` and the address), and the setup in the browser goes on as now: the first admin, the AI providers and their keys, the default model.
- Later: the container images on the image too, for an install without internet; the image built by Garrison's own pipeline.

Tested here: Incus boots ISOs, so a fixture `iso` boots the image in an empty VM with the answers given, and the scenarios that follow check the platform as `install` does now.

### 2. Joining from the installer

The same image's screen offers "Install a new Garrison" or "Join an existing one". Joining asks for the main machine's address and the join code, which the app shows on a machine page for root admins ("Add a machine"); first boot runs the join (`installer/join.sh`). The machine appears in the app, with its pool, CPUs, memory and GPUs. Tested with two VMs, as the scenario `nodes` does.

### 3. Virtual machines

KubeVirt in k3s: a VM is a Kubernetes object, so it fits what Garrison is.

- A stack in a unit's config describes a VM: CPUs, memory, disks (ZFS volumes, snapshotted and restored like an app's data), the image to start from (a cloud image, or an ISO uploaded to the media library), its network, and which machine.
- The deployer applies it like an app; the agents propose VMs and changes to them as pull requests, people approve them as now (or not, where the unit's agents decide).
- The app shows each VM: state, console in the browser (VNC), start and stop.
- Networks per unit: a VM reaches what the unit's NetworkPolicies allow, as its apps do.

Open: Windows guests (drivers, licences); GPUs passed through to a VM.

### 4. Later

- The platform on more than one machine, so it survives one failing (today it runs on the main machine only).
- Machines described in Git (`garrison/config/machines/`): their roles, labels, which units may use them, so an agent can propose moving work.
- Updates of the system itself from the app: Ubuntu's, k3s's, Garrison's, one machine at a time.

## Not planned

Proxmox or Incus inside Garrison: either would be a second system next to k3s, outside what Git describes. Garrison's own test VMs stay on Incus, on the computer that runs the tests.
