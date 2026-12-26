# Garrison on Talos

The next machine's system is to be Talos Linux in place of Ubuntu: one read-only image without a shell, set up and updated through its API. [appliance.md](appliance.md) says why and what the experiments found. Garrison installs and runs on one Talos machine; the table says what is missing. Ubuntu stays as it is until every scenario passes on Talos.

The order puts first what Ubuntu gains from too. Steps 1 to 4 take away what Garrison needs from its host, each tested by today's scenarios on Ubuntu and merged by itself; only step 5 needs Talos.

| Step | Before, on the host | Now, or then |
| --- | --- | --- |
| 1. Builds (built) | Docker ran the builds' steps, through `docker.sock`, and BuildKit | Each build is a pod in a namespace of its own, and BuildKit is one ([kubernetes.md](kubernetes.md), "Builds"). No Docker, and no `guard` in front of it. The installer gives containerd the first image, on either system |
| 2. Settings and keys (not begun) | Files below `/etc/garrison`, mounted from the host: `install.env`, the certificate, the SOPS key, the LLM keys, logins. On Talos below `/var/lib/garrison/etc`, which works as well | Secrets and ConfigMaps in the namespace `garrison`; the installer moves existing files over |
| 3. Data and snapshots (built) | `/garrison/system/...` as host paths; Sanoid from a package, by a systemd timer | The pool's place is a setting; on Talos Sanoid and rsync are in the `zfs` pod (`garrison/openebs`), on Ubuntu the machine's as before |
| 4. The installer (built) | A shell script on the machine, which also does the platform's part: secrets, stacks, the Git server, the first repos | The machine's part is apart (`installer/node.sh`, `installer/talos/`); the platform's, `install.sh`, is the same on either, and runs in a pod on Talos, which goes when it is done |
| 5. Talos (one machine: built) | - | `installer/talos/install.sh`, from another computer: the machine's configuration, Talos's image with ZFS and gVisor, the pool, then Garrison. Not yet: a second machine joining, renaming one, Let's Encrypt, an NVIDIA GPU, an image to install from without another computer |
| 6. The system's updates (built) | Ubuntu's own | The app offers a root admin the versions of Talos that are out; the machine takes one on trial and goes back by itself if it is no good (below, "Updating Talos") |

**What Talos differs in**, found by installing on it (`installer/talos/`, tried by `test/vm/talos.sh`):

- Only `/var` keeps anything. The pool is mounted at `/var/garrison`, the settings and keys are in `/var/lib/garrison/etc`; the stacks name both by `${POOL_ROOT}` and `${HOST_ETC}` (`internal/system`), whose defaults are Ubuntu's.
- The kubelet runs in a container of its own and sees nothing of the machine it is not given: `extraMounts`, which only the form of its settings from before 1.14 has (`machine.kubelet`).
- Flannel enforces NetworkPolicies only when told to (`kubeNetworkPoliciesEnabled`). Without it every rule of `garrison/platform` would be there and do nothing.
- `/var` is XFS. A file written anew and renamed over the old one may be empty after a power loss, which ext4 prevents by itself: what must survive one is written with `internal/durable`. A deployer whose files were emptied all the same deploys everything once more, and makes a broken checkout anew.
- There is no command on the machine but its own (`zfs`, `zpool`): the `zfs` pod brings rsync and Sanoid. So the script that makes a pool runs in that pod too, and asks the machine's first process what is mounted: `lsblk` there shows only the pod's own mounts, and the disk the system is on would look free.
- A restart ends the pods properly, and Kubernetes keeps them listed, `Failed` with the reason `Terminated`, beside the ones that take their place. Whatever counts pods leaves them out: waiting for an app to stop (`stopStack`), whether an app runs (`appRuns`), the alerts (`internal/health`) and what the agents are shown.
- Nothing mounts ZFS's hidden `.zfs/snapshot/...` for whoever opens it, as the kernel calls a program of the machine's for that: it looks empty, without an error. Snapshots are mounted by themselves (`apply/snapshots.go`).
- The installation's CA is made before the machine is: Talos must trust the registry it signs.
- The CA's key, the cluster's and Talos's are in the folder `--work` on the computer that installed it, and nowhere else but on the machine.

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

The work is done by a job on the machine, as the deployer goes down with it. The job goes on after each restart from a file on the machine's own disk (`/var/lib/garrison/deployer/machine/update.json`), since neither the pool nor the Git server may be there. It is privileged and has every right over the machine from Talos (`KubeTalosAPIAccessConfig`), in a namespace of its own, `garrison-machine`, which is deleted afterwards.

**What it does not do:**

- A version that starts but on which Kubernetes itself does not come up has nobody to restart it: a hand on the reset button leads back, as the version before is still the default. The boot menu is not needed.
- The machine must start through UEFI. With an image of before (no `panic=10`) the update is refused, saying so.
- Kubernetes's own version, which Talos keeps apart, is not updated yet, nor are other machines than the main one, as none can join yet.

**What Talos does by itself**, tried in a VM (`experiments/talos-update.sh`, December 2026) with an app on ZFS asked once a second; its data were unchanged after each:

| What happened | How long the app was away | What it took |
| --- | --- | --- |
| The update from 1.14.9 to 1.15.0 | 72 to 106 s | One command |
| A power loss, to compare | 67 s | Nothing |
| A version that starts, but lacks ZFS | Until someone notices | `talosctl rollback`: 76 s to the app. Talos sees nothing wrong with it |
| A version that never starts (its kernel finds no first process, or Talos starts and gives up) | Until someone is at the machine's screen | The version before, chosen in the boot menu, runs after 8 to 14 s; then two commands |

## The tests

The scenarios run commands on the machine (`zfs`, `garrison`, `kubectl`, some `systemctl`), and Talos has no shell. So they run in the installer's pod: `test/vm/talos.sh` installs Garrison on an empty Talos machine and checks it, and `test/vm/talos-scenarios.sh` runs scenarios of the tree on that. Not yet: those with a browser, and `test/vm/steps.sh` with the system as a setting, whose fixtures would save the time of an install each. `test/vm/talos-update.sh` installs Garrison on the version before and has it update itself, to a good version and to three bad ones (a kernel that finds nothing to start, a Talos that gives up, one without ZFS). These scenarios have passed there: `setup`, `login`, `platform`, `models`, `crud`, `deploy`, `team`, and every check of `agents` and nearly all of `change`, over two runs on one machine. A scenario leaves its changes behind on that machine, unlike in a fresh clone of `steps.sh`, so a second run of the same one may fail on what the first left. `change` needs `team` before it.

**Open:**

- NVIDIA's driver is an extension that must match Talos's kernel; it cannot be tried on the tests' computer, whose GPU is in use.
- Moving an installation from Ubuntu to Talos: by a restore onto the empty machine, which is a ticket of its own.
