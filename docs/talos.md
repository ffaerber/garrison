# Garrison on Talos

Garrison's machines run Talos Linux: one read-only image without a shell, set up and updated through its API. Until December 2026 it installed on Ubuntu with k3s; [appliance.md](appliance.md) says why that changed and what the experiments found.

| Part | Where it is |
| --- | --- |
| Builds | Each is a pod in a namespace of its own, and BuildKit is one ([kubernetes.md](kubernetes.md), "Builds"). The installer gives containerd the first image |
| Settings and keys | Files below `/var/lib/garrison/etc`, mounted from the machine: `install.env`, the certificate, the SOPS key, the LLM keys, logins. To do: Secrets and ConfigMaps in the namespace `garrison` |
| Data and snapshots | The pool, mounted at `/var/garrison`; Sanoid and rsync in the `zfs` pod (`garrison/openebs`) |
| The installer | The machine's part, `installer/talos/`, on the install image (below) or another computer: the machine's configuration, Talos's image with ZFS and gVisor. Then the platform's, `install.sh`, in a pod on the machine, which goes when it is done |
| The system's updates | The app offers a root admin the versions of Talos that are out; the machine takes one on trial and goes back by itself if it is no good (below, "Updating Talos") |

**What is different on Talos** from a Linux with a shell and packages, found by installing on it:

- Only `/var` keeps anything. The pool is mounted at `/var/garrison`, the settings and keys are in `/var/lib/garrison/etc`; the stacks name both by `${POOL_ROOT}` and `${HOST_ETC}` (`internal/system`).
- The kubelet runs in a container of its own and sees nothing of the machine it is not given: `extraMounts`, which only the form of its settings from before 1.14 has (`machine.kubelet`).
- Flannel enforces NetworkPolicies only when told to (`kubeNetworkPoliciesEnabled`). Without it every rule of `garrison/platform` would be there and do nothing.
- `/var` is XFS. A file written anew and renamed over the old one may be empty after a power loss, which ext4 prevents by itself: what must survive one is written with `internal/durable`. A deployer whose files were emptied all the same deploys everything once more, and makes a broken checkout anew.
- There is no command on the machine but its own (`zfs`, `zpool`): the `zfs` pod brings rsync and Sanoid. So the script that makes a pool runs in that pod too, and asks the machine's first process what is mounted: `lsblk` there shows only the pod's own mounts, and the disk the system is on would look free.
- A restart ends the pods properly, and Kubernetes keeps them listed, `Failed` with the reason `Terminated`, beside the ones that take their place. Whatever counts pods leaves them out: waiting for an app to stop (`stopStack`), whether an app runs (`appRuns`), the alerts (`internal/health`) and what the agents are shown.
- Nothing mounts ZFS's hidden `.zfs/snapshot/...` for whoever opens it, as the kernel calls a program of the machine's for that: it looks empty, without an error. Snapshots are mounted by themselves (`apply/snapshots.go`).
- The installation's CA is made before the machine is: Talos must trust the registry it signs.
- The CA's key, the cluster's and Talos's are in the folder `--work` on the computer that installed it, and nowhere else but on the machine.

## The install image

`installer/image/build.sh` (`make image`) makes `bin/garrison.iso`: Talos with a page of Garrison's on it, for a USB stick. The page is a program of Garrison's (`control-plane/cmd/garrison-setup`, `internal/installpage`) that Talos runs as an extension service, on the machine itself. It has the installer's tools and the checkout, and does its work with `installer/talos/install.sh`, in three parts (`IMAGE_PART`):

1. **From the stick** (service `garrison-image`), before anything is on a disk: the page at `https://ADDRESS:8443` asks for the code on the machine's screen, then for the disks, the names, the email, the time zone and the certificate: Garrison's own, or Let's Encrypt's with the DNS provider and its credentials. The installer writes Talos's configuration and hands it to Talos, which installs itself and restarts.
2. **From the disk** (service `garrison-disk`): the same page, with the same certificate and code, installs Kubernetes and Garrison, shows the installer's output, and gives the keys as a zip: Talos's and Kubernetes's, the CA's, the recovery key and the link to Garrison's setup.
3. **The end**, once the keys were downloaded and the person says so: the machine forgets the setup's files, and the page is gone.

How it holds together:

- **What must last over the restart** (the answers, the page's certificate and code, Talos's and the CA's keys) goes along in Talos's configuration, as files of the service `garrison-disk` (`installer/talos/image.py`). The end takes them out; without them that service ends at once. It must not wait for them: to Talos a service that waits is a boot that is not done, and it restarts the machine after 70 minutes of that, again and again.
- **Talos's installer is on the image.** It has the page's extension too, which the Image Factory cannot add, so `build.sh` makes it, and the page serves it to Talos as a registry on the machine's own address `127.0.0.1:5011`. Its extension `schematic` names the Image Factory's image with the same ZFS and gVisor, which the first update of Talos installs: the page's extension goes with it, and until then takes memory but does nothing.
- **The code** (8 letters and digits, new at each start, one try a second) keeps others on the network from the page. It is shown on a screen of its own (`/dev/tty3`, Alt+F3) and not in Talos's log, which anyone on the network can read as long as Talos has no configuration. For as long Talos also takes a configuration from anyone, as from any stick of Talos's: install on a network you trust.
- **The certificate** is the machine's own, so the browser warns once; the screen shows its fingerprint.
- **An old system goes first.** Talos started from a stick goes on with the settings of a Talos it finds on a disk, and then takes no others. The page sees such a disk itself (its partitions `STATE` and `META`), says so, and once a person typed `erase` wipes it and restarts the machine, from the stick again. The disks chosen for the installation are wiped the same way, at both ends of every partition, so that an old pool is not found again.
- **Wrong credentials** for the DNS provider show only in the second part, when Let's Encrypt is asked. The page then says what Traefik was told, without the credentials, and takes others, or goes on with Garrison's own certificate.
- **No AI is asked** during the installation: the page lists the disks Talos sees, and a person chooses. A disk that holds something is erased only once they type so.

It needs the internet: the platform's images are fetched while it installs. UEFI with Secure Boot off.

## Short of memory

Talos kills a pod when the machine runs so short of memory that it stalls. By default it spares every pod with a memory limit, so the agents and the apps, and takes the largest without one, which here is Keycloak or another part of the platform. Garrison's configuration (`OOMConfig`, from `installer/talos/config.py`) turns that around:

1. the agents' sandboxes, the largest first: they may take far more than they reserve, and their work is tried again;
2. then the largest other pod with a limit: an app, or one of the platform's browsers;
3. never a pod without a limit: Keycloak, Postgres, the Git server, the control plane, Kubernetes itself.

When memory fills up faster than Talos looks, the Linux kernel kills by itself, and it begins with pods that say nothing of their memory: Keycloak, once. What nothing works without (Keycloak, Postgres, the Git server, the control plane, Traefik, the sign-in, the registry and the ZFS pod) therefore has the priority `system-node-critical`, which the kernel spares, and which Kubernetes never pushes off a full machine. Monitoring, builds and the browsers have not: they come back by themselves. The Kubernetes API server, which Talos starts itself with a priority the kernel does not spare, reserves 768 MiB instead of 512, near the 800 MB it uses: the kernel takes first whoever uses the most beyond what it reserved. It once took the API server on an 8 GB machine.

Talos sees a pod's limit but not its name, so a sandbox's limit is 4096 bytes below a whole MiB (`control-plane/internal/sandbox/kube.go`). What it killed: `talosctl get oomactions -o yaml`.

## Certificates from Let's Encrypt

Chosen on the install image's page, or later, on a machine that runs, with the installer from another computer (Linux, with this checkout built by `make build`). The folder is the one the page gave to download, with its keys and `answers.env`. Add to that file

```
TLS_MODE=letsencrypt
ACME_DNS_PROVIDER=namecheap
ACME_DNS_ENV=acme-dns.env
```

put the DNS provider's credentials into `acme-dns.env` beside it, a `KEY=value` line each as [Traefik's list](https://doc.traefik.io/traefik/https/acme/#providers) names them, and run

```
installer/talos/install.sh --answers garrison-catterick/answers.env --work garrison-catterick --node ADDRESS
```

`TLS_MODE=selfsigned` leads back the same way. The machine's containerd, which pulls from Garrison's registry at its public name, trusts Let's Encrypt as Talos does; another ACME server's roots (`ACME_ROOTS`) are added to Talos's configuration. What the modes do: [installer/README.md](../installer/README.md), "Let's Encrypt".

## Another machine

The same stick has a second machine join ([nodes.md](nodes.md)): on the page a person chooses *One more machine for a Garrison that runs already* and gives it the zip of keys the main machine's page gave. `installer/talos/install.sh --join` does the work, also from another computer. It asks the main machine's Talos for its present configuration and has `talosctl` make of its secrets the configuration of a worker: the tokens and certificates that let a machine in, none of the private keys that command the others. It runs the Talos and Kubernetes versions of the main machine, and comes from the Image Factory, without the page. The keys themselves stay in memory and are gone with the restart.

The new machine has nothing on it that could make its pool. Its configuration says, as the node's annotation `garrison.io/pool-disk`, which disk the person chose, and the deployer makes the pool there through the zfs pod (`internal/gitops/joined.go`), then marks the node `garrison.io/joined`.

## Updating Talos

A root admin sees on the Storage page which Talos the machine runs and which versions it may go to: the latest patch of its own minor version, and the latest of the next, as Talos goes one minor version at a time. The deployer looks for them once a day, and the feed says when one is out. Asked for, at once or from a time on, the update is a change of `machines/system.yaml` in `garrison/config`, which always waits for a person:

```yaml
talos: v1.15.1
at: 2027-01-02T03:00:00Z      # the earliest moment; at once without it
# schematic: 71bc0a70...      # an image with other extensions, by the Image Factory's ID; else as it is
```

**A bad version goes away by itself.** Talos makes a new version the boot loader's default as it installs it, and one that never starts is then started again and again (table below). Garrison does it differently (`control-plane/internal/machineos`):

1. It begins only if all of the platform runs, and notes what runs.
2. Talos's own installer puts the new version on the disk. The version before is made the default again, and the new one is entered as what systemd-boot starts **one time** (`LoaderEntryOneShot`).
3. The machine restarts through its firmware. If the new version's kernel dies, it restarts itself (`panic=10` in the image), and any other end leads back too: a power loss, the reset button.
4. On the new version, everything that ran before must run for 3 minutes without a break, and gVisor must start a pod. Then the new version becomes the default. If that has not happened after 20 minutes, or it has no ZFS after 2, the machine restarts, into the version before.

The feed says how it went, and why. One that went back is tried again only when it is asked for again.

The work is done by a job on the machine, as the deployer goes down with it. The job goes on after each restart from a file on the machine's own disk (`/var/lib/garrison/deployer/machine/update.json`), since neither the pool nor the Git server may be there. It is privileged and has every right over the machine from Talos (`KubeTalosAPIAccessConfig`), in a namespace of its own, `garrison-machine`, which is deleted afterwards. Renaming the machine ([nodes.md](nodes.md), "Names") works in the same namespace, and the two wait for each other.

**What it does not do:**

- A version that starts but on which Kubernetes itself does not come up has nobody to restart it: a hand on the reset button leads back, as the version before is still the default. The boot menu is not needed.
- The machine must start through UEFI. With an image of before (no `panic=10`) the update is refused, saying so.
- Kubernetes's own version, which Talos keeps apart, is not updated yet, nor are other machines than the main one.

**What Talos does by itself**, tried in a VM (`experiments/talos-update.sh`, December 2026) with an app on ZFS asked once a second; its data were unchanged after each:

| What happened | How long the app was away | What it took |
| --- | --- | --- |
| The update from 1.14.9 to 1.15.0 | 72 to 106 s | One command |
| A power loss, to compare | 67 s | Nothing |
| A version that starts, but lacks ZFS | Until someone notices | `talosctl rollback`: 76 s to the app. Talos sees nothing wrong with it |
| A version that never starts (its kernel finds no first process, or Talos starts and gives up) | Until someone is at the machine's screen | The version before, chosen in the boot menu, runs after 8 to 14 s; then two commands |

## The tests

The end-to-end tests run on Talos, and only there (`test/vm/steps.sh`, [test/README.md](../test/README.md)): each VM is a machine that the install image set up, in a browser, and what the scenarios do on the machine (`zfs`, `garrison`, `kubectl`) runs in a pod with its namespaces, as Talos has no shell. The scenario `nodes` runs two of them, and only by name.

`test/vm/talos-update.sh` is apart from them, as it needs a machine on an older Talos: it installs Garrison on the version before (`test/vm/talos.sh`, `test/vm/talos-scenarios.sh setup`) and has it update itself, to a good version and to three bad ones (a kernel that finds nothing to start, a Talos that gives up, one without ZFS).

**Open:**

- NVIDIA's driver is an extension that must match Talos's kernel; it cannot be tried on the tests' computer, whose GPU is in use.
- Moving an installation from before, on Ubuntu, to Talos: by a restore onto the empty machine, which is not built.
