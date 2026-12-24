# Host configuration

Things that run on the host, not in containers: Sanoid and restic configs, systemd units.

| File | Installed as | Does |
| --- | --- | --- |
| `hosts.sh` | `/usr/local/lib/garrison/hosts.sh`, run by `garrison-hosts.service` at boot, before k3s | Puts back the registry's `/etc/hosts` entry if cloud-init or Multipass wrote the file anew |
