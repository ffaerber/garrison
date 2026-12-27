# 1. Installation

Garrison installs on an empty machine from a USB stick, on a page in your
browser. It puts Talos Linux with its Kubernetes on the machine, makes a ZFS
pool and sets up the platform: Keycloak for signing in, Garrison's own Git
server for code and config, the app (the feed, the units and the chats with
the agents), Grafana, and Garrison's control plane. From then on the control
plane deploys everything from Git, the platform included.

## What you need

- A machine (64-bit PC, starting through UEFI, with Secure Boot off) with one
  disk or more, on a network cable, with internet.
- A USB stick of 4 GB or more, and a Linux computer with Docker and `make` to
  make it.
- A domain whose names all point at the machine: `garrison.home.test`,
  `git.garrison.home.test`, `todo.home.test`, … (a wildcard DNS entry). Without a domain of
  your own, any name your router can answer for will do.
- An LLM the agents use: any OpenAI-compatible API, such as Ollama on your
  own computer, or a provider's API with a key. It is chosen after the
  installation, which itself needs none.

## The stick

In a checkout of this repository:

```sh
make image                                                              # bin/garrison.iso
sudo dd if=bin/garrison.iso of=/dev/sdX bs=4M status=progress conv=fsync   # sdX: the stick; lsblk shows it
```

Start the machine from it, on a network you trust. Nothing is written to its
disks yet. Its screen shows an address and a code.

## On the page

Open the address in a browser on the same network. The browser warns once, as
the machine made the page's certificate itself: the screen shows its
fingerprint, to compare. Then type the code.

![The page asks for the code of the machine's screen](img/install-code.png)

It lists the machine's disks, and what they hold. Choose one for the system
and, if there is another, one for the data. Garrison leaves the other disks alone; they become
pools later ([storage](../storage.md)).

**What the disks you choose hold is lost.** If one holds something, you type
`erase` first. A machine that had Talos or Garrison before is asked about that
at the start: its old system is erased, and it starts from the stick once more.

![The disks, the machine's name, the domain, the email and the time zone](img/install-questions.png)

The machine puts Talos on the disk and restarts. The page comes back by itself
after a minute or so; if the machine starts from the stick again, take the
stick out. Then it installs Garrison and shows what it does.

![The installer's output on the page](img/install-installing.png)

What it printed in an earlier full test run:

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

## The keys

![The keys' download, the machine's address for the DNS entry, and the way on](img/install-keys.png)

At the end the page gives you `garrison-<name>.zip`. Nothing else has these
keys, and they are not shown again:

- `talosconfig` and `kubeconfig` command the machine and its Kubernetes,
- `recovery-key.txt` reads any secret in a config repo, even if the machine is lost,
- `ca/` is the installation's own certificate authority: with `ca/ca.crt` in your
  devices, their browsers trust Garrison,
- `machine.yaml` is Talos's configuration, and `setup-link` the link to go on.

Once you have downloaded them and say so, the machine forgets the setup's
files, and the page is gone.

## Garrison's own setup

The page leads on to it: the first root admin, the AI providers and the default
model the agents think with.

## People

Root admins invite people on the app's People page, each with a link of
their own, or add them in Keycloak (`https://keycloak.garrison.home.test`, realm
`garrison`). On a test installation, `test/e2e/add-test-users.sh` adds
alice, bob and carol.

## From another computer

Without the page, `installer/talos/install.sh` does the same from a Linux
computer, with an answers file, on a machine that started from Talos's own
image (`installer/talos/install.sh iso` prints its address); its first lines
say how.

## Trying it on a VM

`test/vm/steps.sh` does all of this on a throwaway Incus VM, in a browser, then runs the
tests. After a green run, this computer's DNS points `home.test` at the
VM (`test/vm/dns.sh`), so every page opens in your browser. The browser
warns about the self-signed certificate.

Next: [2. Signing in](02-signing-in.md)
