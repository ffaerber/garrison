# Experiments

Tries beside Garrison, not part of it: each makes an Incus VM of its own (`exp-...`), on the computer that runs the tests, to answer a question before Garrison builds on the answer. The plan they serve is [docs/appliance.md](../docs/appliance.md), "First: two experiments". The tools they need (kubectl, virtctl, talosctl) are fetched into `experiments/bin`.

| Script | Question |
| --- | --- |
| `k3s.sh` | Does KubeVirt run on k3s as Garrison sets it up (crun, gVisor, ZFS), in a VM: a VM inside it, its disk a ZFS volume, its screen over VNC? |
| `talos.sh` | The same on Talos Linux: booted from its ISO, installed and run through its API only, with the ZFS and gVisor extensions |
| `talos-update.sh` | How does Talos update itself on the bare machine: how long is everything down, does a version that cannot start go back by itself, can one that starts without what Garrison needs be taken back, and is the data untouched after each |
| `checks.sh VM` | The checks both run: gVisor, OpenEBS ZFS LocalPV, KubeVirt and CDI, a CirrOS VM on a ZFS volume, VNC |

Each VM takes 8 CPUs and 12 GiB; run one at a time next to a test run (`test/vm/steps.sh`), as the host holds few VMs. `--remove` deletes a script's VM and its disks.

What they found is in [docs/appliance.md](../docs/appliance.md), "What they found".
