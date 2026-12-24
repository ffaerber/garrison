# Garrison on Talos

The next machine's system is to be Talos Linux in place of Ubuntu: one read-only image without a shell, set up and updated through its API. [appliance.md](appliance.md) says why and what the experiments found. Garrison installs and runs on one Talos machine; the table says what is missing. Ubuntu stays as it is until every scenario passes on Talos.

The order puts first what Ubuntu gains from too. Steps 1 to 4 take away what Garrison needs from its host, each tested by today's scenarios on Ubuntu and merged by itself; only step 5 needs Talos.

| Step | Before, on the host | Now, or then |
| --- | --- | --- |
| 1. Builds (built) | Docker ran the builds' steps, through `docker.sock`, and BuildKit | Each build is a pod in a namespace of its own, and BuildKit is one ([kubernetes.md](kubernetes.md), "Builds"). No Docker, and no `guard` in front of it. The installer gives containerd the first image, on either system |
| 2. Settings and keys (not begun) | Files below `/etc/garrison`, mounted from the host: `install.env`, the certificate, the SOPS key, the LLM keys, logins. On Talos below `/var/lib/garrison/etc`, which works as well | Secrets and ConfigMaps in the namespace `garrison`; the installer moves existing files over |
| 3. Data and snapshots (built) | `/garrison/system/...` as host paths; Sanoid from a package, by a systemd timer | The pool's place is a setting; on Talos Sanoid and rsync are in the `zfs` pod (`garrison/openebs`), on Ubuntu the machine's as before |
| 4. The installer (built) | A shell script on the machine, which also does the platform's part: secrets, stacks, the Git server, the first repos | The machine's part is apart (`installer/node.sh`, `installer/talos/`); the platform's, `install.sh`, is the same on either, and runs in a pod on Talos, which goes when it is done |
| 5. Talos (one machine: built) | - | `installer/talos/install.sh`, from another computer: the machine's configuration, Talos's image with ZFS and gVisor, the pool, then Garrison. Not yet: a second machine joining, renaming one, a pool made in the app, Let's Encrypt, an NVIDIA GPU, an image to install from without another computer |
| 6. The system's updates (not begun) | Ubuntu's own | A new Talos version is rehearsed in a VM, then offered to a root admin in the app, and installed at a time they choose; rollback in the app |

**What Talos differs in**, found by installing on it (`installer/talos/`, tried by `test/vm/talos.sh`):

- Only `/var` keeps anything. The pool is mounted at `/var/garrison`, the settings and keys are in `/var/lib/garrison/etc`; the stacks name both by `${POOL_ROOT}` and `${HOST_ETC}` (`internal/system`), whose defaults are Ubuntu's.
- The kubelet runs in a container of its own and sees nothing of the machine it is not given: `extraMounts`, which only the form of its settings from before 1.14 has (`machine.kubelet`).
- Flannel enforces NetworkPolicies only when told to (`kubeNetworkPoliciesEnabled`). Without it every rule of `garrison/platform` would be there and do nothing.
- There is no command on the machine but its own (`zfs`, `zpool`): the `zfs` pod brings rsync and Sanoid.
- Nothing mounts ZFS's hidden `.zfs/snapshot/...` for whoever opens it, as the kernel calls a program of the machine's for that: it looks empty, without an error. Snapshots are mounted by themselves (`apply/snapshots.go`).
- The installation's CA is made before the machine is: Talos must trust the registry it signs.
- The CA's key, the cluster's and Talos's are in the folder `--work` on the computer that installed it, and nowhere else but on the machine.

## Updating Talos

Tried in a VM (`experiments/talos-update.sh`, December 2026) with an app on ZFS asked once a second; its data were unchanged after each.

| What happened | How long the app was away | What it took |
| --- | --- | --- |
| The update from 1.14.9 to 1.15.0 | 72 to 106 s | One command |
| A power loss, to compare | 67 s | Nothing |
| A version that starts, but lacks ZFS | Until someone notices | `talosctl rollback`: 76 s to the app. Talos sees nothing wrong with it |
| A version that never starts (its kernel finds no first process, or Talos starts and gives up) | Until someone is at the machine's screen | The version before, chosen in the boot menu, runs after 8 to 14 s; then two commands |

A version that never starts stays the boot menu's default: a reset boots it again, and again after the good one was chosen by hand, until `talosctl rollback` makes the good one the default. And the update took the node out of use before it restarted the machine, so no app starts until `kubectl uncordon`. Talos's documentation says that it goes back by itself; in these two cases it did not.

So Garrison's own way (step 6) is to rehearse an update in a VM first, and to do both commands by itself when it finds itself on the version before; and the machine's screen and keyboard should be reachable from afar.

## The tests

The scenarios run commands on the machine (`zfs`, `garrison`, `kubectl`, some `systemctl`), and Talos has no shell. So they run in the installer's pod: `test/vm/talos.sh` installs Garrison on an empty Talos machine and checks it, and `test/vm/talos-scenarios.sh` runs scenarios of the tree on that. Not yet: those with a browser, and `test/vm/steps.sh` with the system as a setting, whose fixtures would save the time of an install each. These have passed there: `setup`, `login`, `platform`, `models`, `crud`, `deploy`, `team`, and every check of `agents` and nearly all of `change`, over two runs on one machine. A scenario leaves its changes behind on that machine, unlike in a fresh clone of `steps.sh`, so a second run of the same one may fail on what the first left. `change` needs `team` before it.

**Open:**

- NVIDIA's driver is an extension that must match Talos's kernel; it cannot be tried on the tests' computer, whose GPU is in use.
- Moving an installation from Ubuntu to Talos: by a restore onto the empty machine, which is a ticket of its own.
