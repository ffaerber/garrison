# 1. Installation

Garrison installs on an empty machine with one command, run on another
computer. It puts Talos Linux with its Kubernetes on the machine, makes a ZFS
pool and sets up the platform: Keycloak for signing in, Garrison's own Git
server for code and config, the app (the feed, the units and the chats with
the agents), Grafana, and Garrison's control plane. From then on the control
plane deploys everything from Git, the platform included.

## What you need

- A machine (64-bit PC, starting through UEFI, with Secure Boot off) with one empty disk or more.
- Another computer to install it from: Linux, with Docker, `make`, `curl`,
  `python3` and `openssl`, and a checkout of this repository.
- A domain whose names all point at the machine: `home.test`,
  `git.garrison.home.test`, `app.garrison.home.test`, … (a wildcard DNS entry).
- An LLM the agents use: any OpenAI-compatible API, such as Ollama on your
  own computer, or a provider's API with a key. It is chosen in the browser
  after the installation.

## Starting the machine

```sh
make build                          # the garrison binary, built in Docker
installer/talos/install.sh iso      # prints the address of the image
```

Write the image to a USB stick and start the machine from it. Nothing is
installed yet: Talos waits, and its screen shows the machine's address.

The installer takes a disk by its stable name, as `sda` and `sdb` may change
places. Talos's tool lists them
([installing talosctl](https://docs.siderolabs.com/talos/latest/getting-started/talosctl)):

```sh
talosctl get disks --insecure --nodes ADDRESS                               # sizes and models
talosctl get disks --insecure --nodes ADDRESS --output yaml | grep by-id    # stable names
```

## An answers file

The installer asks nothing: it reads its answers from a file, here `my.env`:

```sh
DOMAIN=home.test
TLS_MODE=selfsigned            # certificates of the installation's own CA
ADMIN_USER=admin
ADMIN_EMAIL=admin@home.test
```

## Running it

**What the disks named here hold is lost.**

```sh
installer/talos/install.sh --answers my.env --node ADDRESS --system-disk DISK --name catterick
```

`DISK` is the name without `/dev/disk/by-id/`. Talos takes 60 GiB of it
(`--system-size`) and the pool gets the rest. With a second disk, add
`--pool-disk OTHER`: then Talos can be installed anew without touching the
data.

The folder `garrison-catterick` holds the machine's keys and tools. Whoever has
it commands the machine, and nothing else has a copy: keep it safe.

It can be run again: every step checks what is already there. What it
printed in an earlier full test run:

<!-- install output: made by make.py -->
```text
==> [4m18s] Handing over to the deployer
deployed grafana at 10c985259e0c
deployed keycloak at d1a924cb08ce
deployed kubevirt at 78f1369d2af2
…
deployed control-plane at 0efdd2c540d3
applied 12 stacks
  the deployer runs git.garrison.home.test/garrison/control-plane:b2a176dcc3c8

==> [5m35s] Done
  Keycloak  https://keycloak.garrison.home.test  (people sign in to the realm "garrison")
  Git       https://git.garrison.home.test  (git over HTTPS, with tokens from the app; the registry at /v2)
  App       https://app.garrison.home.test  (the feed, units, and chats with the agents)
  Grafana   https://grafana.garrison.home.test
  Platform  admin, Garrison's own account (password in /etc/garrison/admin-password);
            people get accounts of their own, the first one in the setup
  TLS       self-signed; certificate in /etc/garrison/tls.crt

  Complete the setup in your browser: the first root admin, the AI providers
  and the default model. Until then, the agents have no model to think with.

    https://garrison.home.test/setup?token=…

  (also in /etc/garrison/setup-link, readable by root only)

  Recovery key for every secret. Keep it offline, e.g. printed or in a
  password manager; it is not kept on this machine and is not shown again.

  …
```
<!-- end of install output -->

## The setup, in the browser

The link it prints opens the setup: the first root admin, the AI providers
and the default model the agents think with. The link is also on
the machine; from the folder with its keys:

```sh
bin/talosctl --talosconfig talosconfig --endpoints ADDRESS --nodes ADDRESS read /var/lib/garrison/etc/setup-link
```

Keep the recovery key it shows at the end: with it, any secret in a config
repo can be read even if the machine is lost. It is shown only once.

## People

Root admins invite people on the app's People page, each with a link of
their own, or add them in Keycloak (`https://keycloak.garrison.home.test`, realm
`garrison`). On a test installation, `test/e2e/add-test-users.sh` adds
alice, bob and carol.

## Trying it on a VM

`test/vm/steps.sh` does all of this on a throwaway Incus VM, then runs the
tests. After a green run, this computer's DNS points `home.test` at the
VM (`test/vm/dns.sh`), so every page opens in your browser. The browser
warns about the self-signed certificate.

Next: [2. Signing in](02-signing-in.md)
