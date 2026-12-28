# Storage: disks, classes, copies and moves (design)

A proposal, not built yet. How storage works now: [kubernetes.md](kubernetes.md) ("More machines") and Snapshots and restore in [status.md](status.md).

## Now

- Each machine has one ZFS pool, `garrison`: on a disk of its own, or on the rest of the system's. Every dataset lives in it: each environment's volumes (`garrison/ns/<unit>/stacks/<name>/<name>.<unit>.<volume>`, through OpenEBS ZFS LocalPV), the units' shares, the platform's data.
- Snapshots: before each redeploy (`deploy-…`), on a schedule by Sanoid (`autosnap_…`), before a restore (`restore-…`), on request (`manual-…`). A restore, requested in Git, copies an environment's data back from one.
- An app's data stays on the machine that holds it. Snapshots are on the same disk as the data: they help against mistakes and bad deploys, not against a disk that dies.

## Pools by kind of disk

A pool's class is the kind of disk it is made of, which says what it is good for. Its name says which disks: the class for a pool of several, the class and the drive's model for a pool of one. What a person sees on the machine is what they get.

| Class | Disks | For |
| --- | --- | --- |
| `nvme` | NVMe SSDs: fast | databases, apps, the platform |
| `ssd` | SATA SSDs | apps, files used often |
| `hdd` | hard disks: bulk, cheap per terabyte | media, photos, files, large data, copies |

Which pools exist, on which machine and on which disks is a file in Git, `garrison/storage/pools.yaml`, changed by root admins. Disks are named by their stable ID, which holds the maker and model, so the file says which drive is which:

```yaml
pools:
  - machine: main
    name: nvme-9100pro       # one disk: named after it
    disks: [nvme-Samsung_SSD_9100_PRO_2TB_S7YANJ0X123456]
  - machine: main
    name: nvme-sn770         # one disk without DRAM: fine for reading, slow on long writes
    disks: [nvme-WD_Blue_SN770_1TB_23045R800123]
  - machine: main
    name: nvme               # several disks: named after their kind
    layout: mirror           # two disks, either may fail
    disks: [nvme-Samsung_SSD_990_PRO_2TB_S6Z2NJ0W123456, nvme-WD_BLACK_SN850X_2000GB_23045R800124]
  - machine: main
    name: hdd
    layout: raidz1
    disks: [ata-WDC_WD40EFPX-68C6CN0_WD-WX12D3456789, ata-WDC_WD40EFPX-68C6CN0_WD-WX12D3456790, ata-ST4000VN006-3CW104_ZW60ABCD]
    label: the big array in the basement   # optional, shown, never part of a path
  - machine: main
    name: backup
    class: hdd
    backup: true             # only receives copies (Copies and backups, below)
    disks: [usb-WD_Elements_25A3_5758313244...]
```

- **The class comes from the disks.** The deployer reads each disk's kind (`/sys/block/<disk>/queue/rotational`, NVMe or not) and refuses a pool whose `class`, given or taken from its name's first part, does not match: an `nvme` pool of hard disks would promise what it cannot keep. A pool of mixed disks has the class of its slowest.
- **Names.** A pool of one disk is named `<class>-<model>`, as Garrison suggests it from the drive (`nvme-9100pro`, `nvme-sn770`, `hdd-red4tb`): the pool lives and dies with that disk, so the name stays true. A pool of several is named after its class (`nvme`, `hdd`; a second one `hdd2`), as its disks may be replaced by other makes. Names never change: a pool's name is in every dataset's path and in each app volume (OpenEBS keeps it in the StorageClass, each ZFSVolume and PV), and renaming one means stopping every app on that machine. A `label` is free text for people and can change at any time.
- **What each drive is, shown beside the pool**, everywhere a pool is: the Storage page, the hardware inventory (nodes.md), the feed, and what the agents read. Per drive: make and model; for NVMe the PCIe link it runs at (`/sys/class/nvme/<n>/device/current_link_speed` and `_width`: "PCIe 5 x4", or "PCIe 4 x2" in a slot that slows it); whether it has DRAM, where the model is known; its wear (SMART "percentage used") and health. `nvme-9100pro · Samsung 9100 Pro 2 TB · PCIe 5 x4 · DRAM · 3% worn · 41% used`.
- **Measured, not as advertised.** When a pool is made, the `zfs` pod runs a short benchmark in a dataset of it (fio, a minute): sustained sequential writes, which show a drive without DRAM falling to a fraction of its speed once its cache is full, and random 4k reads. The results are kept with the pool and shown: `writes 6.8 GB/s, sustained 6.1 · 1.1M IOPS` beside `writes 3.9 GB/s, sustained 0.6 · 380k IOPS`. A root admin can run it again from the Storage page (it slows the pool for that minute).
- Making a pool erases its disks. A disk that holds anything (partitions, a filesystem, an old pool) is used only if the entry's `erase:` names it too, so a person confirms each disk by its name; the file is approved by a root admin, as only people decide it (`agents.PeopleDecide`), whatever an agent's grants. The Storage page proposes the change (A new disk, below).
- **Built:** `storage/pools.yaml` in garrison/config (`stack.ParsePools`: a machine, a name, a class given or from the name, `layout` none for one disk, `mirror`, `raidz1` or `raidz2`, the disks by their names in `/dev/disk/by-id`, `erase`, `label`), checked by the approval check. The deployer makes each pool its machine lacks (`internal/gitops/pools.go`, `apply.MakePool`): a script on the machine checks every disk first and changes nothing unless all pass: there, a whole disk, not mounted or swap, holding nothing unless listed under `erase`, and the pool's class that of its slowest disk (`/sys/block/<disk>/queue/rotational`, NVMe or not); then it makes the pool (`ashift=12`, lz4), its `ns` for apps' data, its headroom (`<pool>/reserved`); Sanoid finds it within a minute. The feed says what was made, or why not; a refused entry is tried again when it changes. A file under `/var/lib/garrison/disks/` stands for a disk in trials and tests, its kind not checked. Not yet: disks added to a pool that exists, pools removed, `backup:` pools, the benchmark. Tested by Go tests (`TestMakePool` runs the script on a fake machine) and the scenario `pools`.
- The installer's one pool keeps its name, `garrison`; its class is read from its disk (often `nvme`), and an installation with one disk needs nothing more.

### A new disk

Garrison never takes a disk by itself: it says that one is there, and a root admin decides.

- **Found:** every minute each machine's `zfs` pod lists its whole disks that nothing uses (`spares` in `garrison/openebs/zfs-metrics.sh`, `garrison_disk_spare_bytes`): in no pool, not mounted, no swap, not held by RAID, LVM or encryption. USB sticks and cards are left out, USB drives are not. What a disk holds is read once, when it appears or its partitions change, so a sleeping hard disk is not woken every minute.
- **Told:** garrison's feed names it once (`internal/gitops/spares.go`): `catterick has an unused disk: WDC WD40EFPX (hdd, 3.6 TiB, sdb), empty`. A disk that comes back is not told again. The tool `storage` tells agents the same.
- **Used:** on the Storage page a root admin ticks the disks of one machine and chooses the kind of pool, with the room each leaves; the one suggested survives a failed disk where there are enough. A disk that holds something takes a tick of its own to be erased. That proposes the entry of `pools.yaml` (`POST /v1/storage/pools`, `storage.Report.Plan`), named by the rule above. Once it is merged, the deployer checks each disk again and makes the pool.
- **Not yet:** adding a disk to a pool that exists, or replacing one that failed; telling that an unused disk is gone.

## Volumes choose a class, or a pool

A stack's volume says what it needs, by class, or names the pool:

```yaml
volumes:
  data:   { path: /var/lib/postgresql, size: 2Gi }      # the fastest pool the machine has
  cache:  { path: /var/cache/app, size: 20Gi, class: nvme }  # any NVMe pool, the fastest first
  photos: { path: /srv/photos, size: 500Gi, class: hdd }
  index:  { path: /srv/index, size: 50Gi, pool: nvme-9100pro }
```

- Without `class` or `pool`, a volume goes on the fastest pool of its machine (by its measured sustained writes); a share goes on the largest (`hdd` first). Within a class, the fastest measured first.
- `pool:` names one; the approval check refuses a pool no machine has, or one without room.
- The deployer puts a new volume on a machine with a pool of its class, as it chooses a machine now (the environment's other volumes, a share it mounts, the most free space).
- A volume stays where it is when its class or pool changes in the file: it moves only by a move (below), which the approval check names: "photos is on nvme-9100pro; class hdd takes a move".
- **Between pools of one machine,** a move is `moves/<name>.yaml` with `to: { pool: hdd }` (or `nvme-sn770`): the same steps as between machines (copied while the app runs, stopped for the last changes only, switched over, the old copy kept as `<dataset>.moved-<time>`), without the network. Asked in words, "put todo's photos on the WD", the commander finds the pool by the drive's model and proposes the file.

**Where is what** (first part built). Each machine's `zfs` pod reports every minute, to Prometheus, the disks of each pool (their stable name, model, kind `nvme`, `ssd`, `hdd` or `file`, and an NVMe's PCIe link as it runs) and each pool's class (`garrison/openebs/zfs-metrics.sh`); `internal/storage` reads them with every app volume and share. The app's Storage page shows the pools with their drives, use and health, and a table of the volumes, filtered by pool; everyone sees the pools and the volumes of their own units, root admins every unit's (`/v1/storage`). The agents' tool `storage` (sentry, commander, operator) answers the same. Wear and health: "Drives that fail, or drop out" below. Not yet: DRAM, the measured speed, moves between pools. The design: the Storage page has a table of every app volume and share: its unit, app and size, its pool, and the drives under it with their link and measured speed: `todo · db · 2 GiB → nvme-9100pro · Samsung 9100 Pro · PCIe 5 x4 · 6.1 GB/s sustained`. Sorted or filtered by pool, it answers "what is on the drive without DRAM?"; the commander and the operator read the same table (a gateway tool), so it can be asked in words too.

**Built, first part:** a volume's `pool:` or `class:`; a machine's pools for apps' data are those with a dataset `<pool>/ns` (the installer's `garrison` always); the deployer places a new volume by them, the kinds of disk read from Prometheus (`internal/apply/pools.go`); snapshots, restores, transfers and the snapshots' list go through every pool of the machine; Sanoid covers every `<pool>/ns`. A pool comes from `pools.yaml` (above); one made by hand works too: `zpool create`, then `zfs create -o mountpoint=none <pool>/ns`, then the installer again for its headroom. Not yet: moves between pools, and moves and copies to another machine of an app with data in more than one pool (refused, saying so). Tested by Go tests and the scenario `pools`.

## Data that needs no snapshots, and drives without ZFS (planned)

Nothing here is built yet. ZFS with snapshots is right for what cannot be made again: apps' data, databases, photos. Some data can be fetched again and changes all the time, a blockchain above all, but also caches and AI models. Its snapshots keep every block that was replaced since and fill the pool, and a database of many small random reads and writes is usually faster on a plain filesystem than on one that never writes in place.

**1. A volume without snapshots:** `snapshots: false` on a stack's volume, on any pool. Sanoid leaves it out, no snapshot is taken before a deploy, and copies leave it out. The approval check and the change's card say in plain words what that means: this data cannot be brought back, only fetched again. Restores of the environment leave it as it is, and say so.

**2. A plain drive for one app:** a whole disk with XFS, given to one volume. In `pools.yaml` an entry of its own kind (`filesystem: xfs`), in a stack `class: plain` or the drive by name. It has no snapshots, no copies, no checksums and no moves; it is mounted by the disk's stable name, and the app stays on that disk's machine. The Storage page shows it beside the pools, with its use and the drive's health, which is read the same way. Before it is built: measure it against a ZFS dataset tuned for the same work (`recordsize`, no snapshots) on the same drive, with fio and with a real node's sync. If ZFS is near enough, 1 is all it takes.

**A blockchain node uses both:** the chain's data on the plain drive, and its configuration in Git and on a pool with snapshots, on another drive. If the plain drive dies, the node starts empty on a new one and syncs again. A validator's keys and its slashing-protection database are something else: the database must never go back to an older state, as the validator could then sign twice, so no snapshot or copy of it is ever restored. The validator stays outside Garrison; a node without keys may run in it.

**3. A pool emptied, and its drive used for something else.** With two NVMe pools, everything on the second moves to the first, and the second drive becomes a plain one:

1. A root admin asks for it on the Storage page, or in words. Garrison lists every volume and share on the pool, with its app and size, and whether the other pool has room for all of it with its headroom; if not, it says what is too much and stops there.
2. The apps move one at a time, each as a move between pools (above): copied while the app runs, stopped for the last changes only. No new volume goes on a pool that is being emptied.
3. Each app must be ready on its new place. The old copies (`.moved-<time>`) stay on the old pool until a person confirms, by the drive's name, that it may be erased. Until then everything can go back.
4. Only then is the pool taken away, its drive erased and made what was chosen: a plain drive, another pool, or nothing yet.

The pool `garrison` holds the platform itself and cannot be emptied this way. So where a drive is to be freed later, the installer's pool goes on the other one. An app's snapshots move with it, so the way back in time is kept.

**4. A new drive left alone for now.** Beside "Make a pool" the Storage page gets "Not now": the drive stays listed as unused, with who said so, and nothing reminds of it. Later it can become a pool or a plain drive.

**5. Asked for as a goal:** "I want to run a blockchain node." The commander asks which one, reads what it needs (room, memory, network), looks at the drives, and proposes one plan in plain words: which drive, what moves away from it first, how long the apps are down, what is erased. A person approves it, and the erasing of a drive once more by its name (`agents.PeopleDecide`); no agent decides that, whatever its rights.

**Order:** 1; moves between pools of one machine (above, not built); 3 and 4; the measurement, and with it 2; 5 last, as it only joins the others.

## Drives that fail, or drop out

A drive can vanish while it looks perfect: an NVMe drive whose controller does not wake cleanly from a power-saving state (APST, ASPM; seen with a Samsung 990 PRO) drops off the PCIe bus, the kernel logs timeouts and resets, then "Identify namespace failed" every 15 seconds, and only a power cycle brings it back. Its SMART stays clean: no media errors, nothing in its error log. ZFS then has the disk `REMOVED`; a pool with no other copy of its data is `SUSPENDED`, and every app with a volume on it hangs until the drive is back.

**Built:** each machine's `zfs` pod reports per disk of a pool, every minute (`garrison/openebs/zfs-metrics.sh`):

- its state in ZFS (`garrison_zfs_pool_disk_online`, the state in a label) and ZFS's read, write and checksum errors (`garrison_zfs_pool_disk_errors`), from `zpool status`. A disk that vanished keeps its stable name (`/dev/disk/by-id`), as ZFS knows it;
- the kernel's complaints since boot (`garrison_disk_kernel_errors`): I/O errors on the disk, and an NVMe controller's timeouts, resets, aborts and failures. This is what sees a drive dropping out before ZFS loses it, and while SMART says nothing; devices and controllers with errors that are in no pool any more are reported too, under their kernel name;
- what SMART says, every 10 minutes, with `smartctl` (the installer adds `smartmontools`), a sleeping HDD not woken for it: its self-assessment, wear (NVMe's percentage used, a SATA SSD's wear levelling), spare blocks, media errors (NVMe's, or a disk's reallocated, pending and uncorrectable sectors), error log entries and temperature (`garrison_disk_smart_*`).

Alerts (`garrison/prometheus/alerts.yml`), to garrison's feed and its sentry: `ZfsPoolNotOnline`, `ZfsDiskNotOnline` (with what to do once the drive is back: `zpool clear`, a scrub), `ZfsDiskErrors`, `DiskKernelErrors` (naming the usual fix for an NVMe drive that drops out: `nvme_core.default_ps_max_latency_us=0 pcie_aspm=off` on the kernel's command line, else the warranty), `DiskSmartFailing`, `DiskWornOut` and `DiskHot`. The Storage page and the tool `storage` show each drive's state and SMART, and its trouble in plain words (`internal/storage`, `Disk.Trouble`). Garrison changes no kernel options itself: that stays the machine's owner's choice.

**Placement and risk** (built). A new volume goes on a pool without trouble where one fits, even a slower one: a pool whose health is not ONLINE, or one of whose drives shows trouble (not ONLINE in ZFS, ZFS errors, the kernel's errors since boot, which is how a drive that dropped out and came back shows, SMART failing), is chosen only when nothing else fits the volume's class, or when the volume names it (`choosePool`, from `storage.Pool.Trouble`, read with the kinds of disk once a minute). A volume made stays where it is. A pool of one disk is marked at risk on the Storage page and in the tool `storage`: the installer's until another machine keeps a copy of its machine's data (`storage/copies.yaml`), any other always, as copies take only the installer's pool. Not yet: when a drive last dropped out across reboots, and the apps that would stop.

## Copies and backups

What is copied where, how often, and how long it is kept: `garrison/storage/backup.yaml`, per class or unit.

```yaml
copies:                     # to another disk or machine, with zfs send
  - what: { class: nvme }
    to: { pool: backup }    # or { machine: second, pool: backup }
    every: 1h
    keep: { hourly: 24, daily: 30 }
offsite:                    # encrypted, to another place
  - what: { class: nvme }
    to: s3://bucket/garrison   # its key: a secret of garrison
    every: 1d
    keep: { daily: 30, monthly: 12 }
```

- **Copies** send snapshots with `zfs send`, incremental after the first (`-i`), resumable (`-t`): a dead data disk leaves the copy.
- **Built, first version:** copies between machines, in `garrison/config`'s `storage/copies.yaml`, which root admins change and the approval check reads:

  ```yaml
  copies:
    - to: { machine: node2 }     # every other machine's data, into node2's pool garrison
      every: 1h                  # at least 10m
      keep: 24                   # copy snapshots kept, on both sides
    - from: [node2]
      to: { machine: main, pool: garrison }
      every: 1h
      keep: 24
  ```

  The deployer snapshots each machine's `garrison/ns` and `garrison/system` (the platform's data, on the main machine) as `copy-<machine>-<pool>-<time>`, its own per target, and sends each as one replication stream (`zfs send -R`, then `-I` from the last copy both have) to `<pool>/copies/<machine>/ns` and `/system` there, received with `-F` (it follows its source: what is gone there goes here) and never mounted (its parent has `mountpoint=none`). Sanoid's and the deployer's snapshots come along, so any of them can be taken from the copy. Each runs beside the syncs; the feed records it ("copied main's data to node2: what changed, in 4s"), and the Storage dashboard shows the copies as `kind="copy"`, by unit. The deployer exports when each copy last succeeded (`garrison_copy_last_success_seconds`, since when it is asked for if never) and how often it is to run (`garrison_copy_every_seconds`); the alert `CopyLate` fires when one has not succeeded for three of its turns. Not yet: copies by class or unit, resuming a broken stream (`-t`), streams straight between the machines' zfs pods (now through the Kubernetes API, like moves).
- **Back from a copy:** when a machine is gone or down, a move with `from: copy` (`moves/<name>.yaml` in the unit's config: `stack`, `environment`, `to`, `from: copy`) brings an app's environment back on `to` from the newest snapshot of its copy there: the deployer receives it where the environment keeps its data, force-deletes its pods (Kubernetes never hears that those on a dead machine ended), points its volumes at `to` and starts it there. What it wrote after that snapshot is lost; the feed names the snapshot. Refused while its machine is up (a plain move takes the live data then), and for environments with shares. The copy stays, and so does the old data on the machine, should it come back: destroy it there before moving the app back.
- **Off-site** with restic, encrypted, over HTTPS: a machine that burns leaves the copy. The key is a secret of garrison, as the LLM providers' are.
- **Built, off-site:** `storage/offsite.yaml` in `garrison/config` (`to`: a restic repository, `s3:`, `rest:`, `b2:`…; `password` and optional `env`: garrison's secrets `offsite-<name>`, the repository's password and KEY=VALUE credentials; `every`, at least 1h; `keep`: daily, weekly, monthly). The deployer makes the repository if it is new, snapshots each machine's `garrison/ns` and `garrison/system` (`offsite-<time>`, the earlier ones dropped) and sends each as one `zfs send -R` stream into `restic backup --stdin` (`/<machine>/ns.zfs`), encrypted by restic; then `restic forget --prune` by `keep`. Back from there: `restic dump … /<machine>/ns.zfs | zfs receive` (tested in `nodes`, with a restic REST server standing in for the other place). Each run is a full stream, which restic's deduplication keeps small in the repository but not on the wire; not yet: a restore requested in Git, and an alert when one is late (copies have `CopyLate`).
- The feed records each run; the Storage page says when each last succeeded, and an alert fires when one is late.

## How data travels between machines

Without SSH. Each machine runs Garrison's privileged `zfs` pod (a DaemonSet), through which the deployer runs every ZFS command there.

- For a copy or a move, the receiving machine's `zfs` pod opens a port for this one transfer, with a one-time token; the sending machine's streams `zfs send` straight to it over the cluster's network. The deployer runs both sides.
- The network between machines is not encrypted (flannel with VXLAN): keep them on a network you trust. To do: WireGuard between them.
- Small amounts could go through the Kubernetes API (`kubectl exec … zfs send | kubectl exec … zfs receive`), but every byte would pass the main machine; it is not used for data of any size.
- SSH (as syncoid uses it) would need keys between every two machines and an open `sshd`: one more door, where the machines are joined already.

## Moving an app to another machine

**First version built** (see [nodes.md](nodes.md)): steps 1 and 3 to 7 below, with one copy before the stop (step 1) and then only what changed (step 4), so the app is down for that last copy only, without the rounds of step 2; the stream goes through the Kubernetes API, not straight between the machines' `zfs` pods; the old copy is kept, renamed, with no `keep` yet. Tested by the scenario `nodes`, both ways.

A request in Git, like a restore: `moves/<name>.yaml` in the unit's config (`stack`, `environment`, `to: <machine>`), merged by an admin, as a move stops the app for a moment. The deployer then:

| Step | What | The app |
| --- | --- | --- |
| 1 | A snapshot (`move-…`), copied in full to the target machine | runs on the old machine |
| 2 | Further snapshots, copied incrementally, until what is left is small | runs |
| 3 | Stops the environment on the old machine | down |
| 4 | A last snapshot, copied incrementally: seconds | down |
| 5 | Points the volumes (ZFSVolume, PersistentVolume) at the target machine and starts the environment there | starting |
| 6 | Waits for it to be healthy | runs on the new machine |
| 7 | Keeps the old copy, read-only, for a while (`keep`), as a way back; then destroys it | runs |

- If step 5 or 6 fails, the environment starts again on the old machine, whose data has not changed since step 3: nothing is lost.
- The app runs on one machine at a time: it stops before the last copy, never after the start elsewhere, so no write is lost.
- An environment that mounts a share moves only with the share and every other stack that mounts it; the deployer refuses a part of them, and names the others.
- The feed records each step ("copying 12 GB to second", "todo stopped", "todo runs on second, down 9 s").

## When data would be on two machines: refusals that say how out, and migrations

An environment's data and the shares it mounts must be on one machine (built: the approval check fails such a config pull request, and the deployer refuses such a stack). Built too: the refusal names the ways out a and "leave the share out"; an agent that proposes such a stack hears it first; the approval check comments its refusal in full in the pull request, and a routine `on_check` hears of it; migrations with the steps `move` and `apply` (tested in `nodes`). Next: ways b and c.

**The ways out**, named in the refusal, each something an agent can propose:

| | Fix | Then |
| --- | --- | --- |
| a | Move the environment to the share's machine first, then mount it | its data moves, the share stays |
| b | Move the share, with every stack that mounts it, to the environment's machine | the share's group moves |
| c | Mount a read-only copy of the share on the environment's machine | needs copies between machines (Shares between units) |

**Who hears of it:**
- An agent that proposes it (`propose_change`, `propose_patch` on a config repo): the gateway checks placement before it opens the pull request (a patch's is closed again), as it checks stack files, and answers with the refusal and the ways out. The agent explains them to the person and asks which; nothing broken is opened. Built.
- A person's pull request: the approval check comments in it what it refuses, in full, with the ways out (built). A routine with `on_check: {repo: config}` starts when the check starts failing, with what it refuses, and its agent (the operator) explains it in the unit's feed and offers the ways out with `suggest` ("Move todo to node2 first, then mount media"); built, as a routine a unit adds.
- A stack that reaches `main` without the check (nobody merges past it, admins included; but a share can move after a stack that mounts it was merged): the deployer's failed deploy in the feed starts the same.

**Migrations.** Way a) is two steps in order, as a move refuses an environment that mounts a share. A migration is one file of steps the deployer runs in order, stopping at the first that fails, the feed recording each:

```yaml
# todo/config/migrations/todo-media.yaml
steps:
  - move: { stack: todo, environment: main, to: node2 }     # its data first, without the share
  - apply: { stack: todo, file: stacks/todo.yaml }          # then the stack that mounts media
```

- The approval check plays the whole plan through: each step must be possible after the ones before it (step 2's placement after step 1's move). One review covers it; a person merges it.
- Built: the steps `move` (an environment's own data, without the shares its new stack mounts), `apply` (deploy a stack as on main) and `run` (a script, once):

  ```yaml
  # todo/config/migrations/due-dates.yaml
  steps:
    - run: { stack: todo, service: db, command: [sh, -c, "psql -c 'UPDATE todos SET due = created + 7'"] }
  ```

  `run` takes a snapshot of the environment's data first, then runs the command as a Kubernetes Job in the service's container as deployed (or an `image`, with `env` and `secrets` as a stack's jobs have), once: the deployer notes each run step that succeeded (its `ran.json`), so neither a restart nor a redeploy runs it again; one that failed runs again when its migration changes, and says which snapshot holds the data from before it.
- Until a migration ran at the commit that last changed it, the deployer holds back the stacks it applies; it runs each once per commit, and again after a restart, which finds its moves done and skips its run steps that ran.
- Not built: `move: { share: media, to: main }` moves a share with every stack of the unit that mounts it, as one group: all stop, the share's and their datasets go in one stream, all start there (way b).
- `moves/<name>.yaml` stays, as a migration of one step.
- An agent writes the plan from the refusal's ways out; it never merges it, whatever its grants: a migration stops apps.

## Shares between units

A share belongs to one unit, and only its stacks and agents mount it. A unit can offer one to others, as it offers its releases: in `publishes.yaml`, read-only unless it says otherwise. The owner is the one that writes; the others read. Example: a downloader fills films for Jellyfin and models for Ollama, each in another unit.

```yaml
# downloads/config/publishes.yaml
- share: movies
  to: [cinema]               # read-only; ["*"]: every unit
- share: models
  to: [ai]
```

```yaml
# cinema/config/stacks/cinema-jellyfin.yaml
volumes:
  movies: { share: downloads/movies, readonly: true, path: /media/movies }
```

- **Checked on review:** a stack that mounts `<unit>/<share>` is refused, in the config pull request and by the deployer, unless that unit publishes it to this one. Taken back, it is unmounted at the next deploy.
- **Read-only by default:** the owner decides what is in it. `write: true` lets others write too, only on purpose: the owner's say over its data is the rule.
- **One share per kind of content,** not one folder for all: Jellyfin never sees the models, Ollama never the films.
- **Agents** see it read-only at `/data/shares/<unit>/<share>`, beside the unit's own `/data/media`.
- **Shown:** unit.md lists what a unit shares and with whom, and what it mounts of others; the Storage dashboard lists each share with its owner and readers.
- **Ollama** keeps models in a store of its own (blobs and manifests): a downloaded GGUF goes in once with `ollama create` from a Modelfile naming it, which copies it into Ollama's volume. The share is its inbox, not its store; a routine can import each new model.

Built on what shares are now: one ZFSVolume with `shared: "yes"`, a PersistentVolume per namespace that mounts it. New: the name `<unit>/<share>` and the check.

**Built, first version:** `publishes.yaml` entries `share` (with `to`, `"*"` for every unit, and `write`); stacks mount `<unit>/<share>`. The approval check refuses a stack that mounts one not published to its unit, or writes to one published read-only; the deployer, reading the owner's `publishes.yaml` at every sync, mounts it read-only unless published with `write`, leaves out one taken back (it redeploys without it), and refuses one that does not exist yet (the owner's stack makes it). Placement follows the share's machine. Tested in `nodes`. Not yet: agents' `/data/shares/<unit>/<share>`, unit.md and the Storage dashboard naming owners and readers, and copies to readers on other machines.

**More machines.** A share lives on one machine. An app that reads it is placed on the same machine when it is new (as for its own unit's shares). One that runs elsewhere gets a read-only copy there, sent incrementally with `zfs send` every few minutes (see How data travels): a few minutes behind, and its space taken twice, which matters for films. Writing to one share from several machines would take a network file system: not planned.

## Space: limits, room and warnings

On another machine of the home lab, a download filled its ZFS pool, and every app on it stopped writing. In Garrison one app cannot do that to the others: each volume has a `size`, which the deployer sets as its dataset's `quota`. But quotas only cap; they promise no room. What else can still fill a pool, or the system disk:

- **Overcommit.** Nothing keeps the apps' sizes from adding up to more than the pool holds; full volumes together fill it.
- **Datasets without a quota:** the platform's data (the Git server, Postgres, Prometheus, Loki) and anything written to the pool outside Garrison.
- **Snapshots count against an app's quota** (`quota`, not `refquota`): with enough of them, an app whose live data is small cannot write.
- **A full pool is hard to get out of:** ZFS needs room even to delete.
- **The system disk:** container images, BuildKit's cache, local-path volumes (CDI's scratch space) and logs are not on the pool, and nothing limits them.
- **The warning comes late:** `DiskAlmostFull` fires at 10% free for 10 minutes; a fast download passes that in minutes.

What Garrison does about it:

1. **Headroom** (built). Every pool has an empty dataset `<pool>/reserved` with a `refreservation` of a tenth of the pool (at least 1G), so nothing fills it to 100% (`headroom` in `installer/talos/host.sh` at install, `apply.JoinPool` at join, `apply.MakePool` for a pool of `pools.yaml`; set only where none is). To get out of a full pool, a root admin lowers it (`zfs set refreservation=1G garrison/reserved`), deletes, and sets it back. The Storage page counts it in what each pool keeps free.
2. **Room for the platform** (built). `garrison/system/git` has a `reservation` of 2G and `garrison/system/postgres` of 1G, so a full pool never stops Git, sign-in and deploys, through which it is fixed. Set by `install.sh` where none is; a root admin may change them.
3. **An earlier warning** (built). `DiskFullWithinADay`: a pool (its top dataset's room, after headroom and reservations) or the system disk will be full within a day at the rate of the last six hours. `VolumeAlmostFull`: an app's volume holds more than 90% of its size for 15 minutes, to its unit (the alert's `unit`), so its people or agents give it a bigger size by pull request before the app cannot write. `DiskAlmostFull` stays, at 10% free.
4. **A budget per unit** (to do). A quota on each unit's parent dataset (`garrison/ns/<unit>`), set in Git (the unit's `members.yaml` or a root admin's file in `garrison/config`), so one unit never takes another's room. Its use shows in unit.md, so the unit's agents see it before they propose a bigger volume.
5. **No overcommit** (built in the deployer; the approval check to do). The deployer refuses a new or bigger volume when the sizes of the apps' volumes on a machine's pool would add up past its room for them: what `<pool>/ns` uses plus what it may still use, which the headroom and the platform's room already leave out (`checkRoom`, `internal/apply/room.go`). Shares are not counted (their size is nominal). Only a growth is refused, so a machine over its room from before keeps deploying what it has. The refusal says by how much, and the ways out: a smaller size, another pool or machine (`moves/`), or room made there. Saying so already in the pull request's check is to do, as the refusals of moves do (Refusals, above).
6. **Snapshots apart from live data** (built). A volume's `size` is its dataset's `refquota`: its live data alone; it has no `quota`, so snapshots never stop an app's writes. New volumes get it from OpenEBS (`quotaType: refquota`); those made before get it at their next deploy, which marks the ZFSVolume `garrison.io/limits: refquota`. The zfs pod keeps each volume's snapshots to as much as its size (`SNAPSHOT_ROOM`, 1): past that, its oldest snapshot goes, one a minute (`prune` in `garrison/openebs/zfs-metrics.sh`), so they cannot fill the pool either. The Storage page shows a volume's data against its size, and its snapshots apart.
7. **The system disk** (built, in part). BuildKit's cache is kept to a fifth of the disk and pruned while less than 15% is free (`maxUsedSpace`, `minFreeSpace` in `buildkitd.toml`); the kubelet removes unused images from 75% full down to 60% (Kubernetes's defaults: 85 and 80). `DiskFullWithinADay` watches it. Local-path volumes and logs are not limited yet.

## The Storage page

On the dashboard, for root admins: the disks each machine has, its pools with their health (`zpool status`), use and last scrub, the disks' SMART health, and the copies and off-site backups with their last run. From it, a new pool or a disk added is proposed as a change to `pools.yaml`, never made directly.

## Order

1. Pools by kind of disk (`nvme`, `ssd`, `hdd`) in `pools.yaml`, one-disk pools named after their drive, the drives shown beside them with their link, wear and measured speed, the table of where is what, volumes by class or pool, the deployer placing them, moves between pools of a machine.
2. Copies to another machine (built, through the Kubernetes API); transfers between the machines' `zfs` pods, WireGuard between machines; copies to a backup pool by class.
3. Moves (`moves/<name>.yaml`).
4. Refusals with their ways out, agents told of them, the check's comment and `on_check`, migrations of moves and applies (built); moving a share with its stacks.
5. Shares between units, read-only, on one machine (built); then copies to the machines of their readers.
6. Off-site backups with restic (built, full streams; restores by hand).
7. The Storage page.
8. Space: headroom, room for the platform, earlier warnings, no overcommit in the deployer, snapshots apart, the system disk's caches (built); budgets per unit, the overcommit refusal in the approval check (to do) (Space, above).
