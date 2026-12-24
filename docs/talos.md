# Garrison on Talos (plan)

The next machine's system is to be Talos Linux in place of Ubuntu: one read-only image without a shell, set up and updated through its API. [appliance.md](appliance.md) says why and what the experiments found. Nothing here is built yet. Ubuntu stays as it is until every scenario passes on Talos.

The order puts first what Ubuntu gains from too. Steps 1 to 4 take away what Garrison needs from its host, each tested by today's scenarios on Ubuntu and merged by itself; only step 5 needs Talos.

| Step | Today, on the host | Then |
| --- | --- | --- |
| 1. Builds | Docker runs the builds' steps (`runner`, through `docker.sock`) and BuildKit (`garrison-buildkit.service`); the installer builds the first image with it and hands it to containerd | Each step is a pod in a namespace of its own, with a work folder they share; BuildKit is a pod; the first image comes ready made, from a registry or the install image. No `docker.sock` anywhere, so `guard` goes |
| 2. Settings and keys | Files below `/etc/garrison`, mounted from the host: `install.env`, the certificate, the SOPS key, the LLM keys, logins | Secrets and ConfigMaps in the namespace `garrison`, encrypted at rest by Kubernetes; the installer moves existing files over |
| 3. Data and snapshots | `/garrison/system/...` as host paths; Sanoid from a package, by a systemd timer | The pool's place is a setting (`/var/...` on Talos, whose root is read-only); Sanoid as a CronJob in the pods that already run ZFS commands |
| 4. The installer | A shell script on the machine, which also does the platform's part: secrets, stacks, the Git server, the first repos | Two parts: the machine's (Ubuntu's packages and k3s, as now), and the platform's, which runs in a pod and needs only Kubernetes |
| 5. Talos | - | The machine's part for Talos: its config with the extensions (ZFS, gVisor), k3s's address ranges, user namespaces, the registry's certificate; the pool made from a pod. Then the install image and joining a machine |
| 6. The system's updates | Ubuntu's own | A new Talos version is rehearsed in a VM, then offered to a root admin in the app, and installed at a time they choose; rollback in the app |

**The tests.** The scenarios run commands on the machine (`zfs`, `garrison`, `kubectl`, some `systemctl`), and Talos has no shell. From step 4 they run in a privileged pod with those tools; the few that stop a host's service get another way per system. The tree of `test/vm/steps.sh` gets the system as a setting, so the same scenarios run on either.

**Open:**

- A step of a build may start containers of its own today (the platform's do, to build). Whether any unit's build needs that, or BuildKit covers all of it.
- NVIDIA's driver is an extension that must match Talos's kernel; it cannot be tried on the tests' computer, whose GPU is in use.
- A version that never starts stays the boot menu's default (`experiments/talos-update.sh`), so step 6 rehearses, and the machine needs its screen reachable from afar.
- Moving an installation from Ubuntu to Talos: by a restore onto the empty machine, which is a ticket of its own.
