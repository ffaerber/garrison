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
==> [0m00s] Talos v1.15.0's tools, in /work/bin

==> [0m01s] Waiting for Kubernetes

==> [1m14s] The storage class local-path, below /var

==> [1m15s] The installer's pod

==> [0m00s] Waiting for Kubernetes

==> [0m00s] Setting up the ZFS pool

==> [0m00s] Generating secrets

==> [0m03s] Deploying platform

==> [0m10s] Deploying openebs

==> [0m26s] Deploying postgres
Defaulted container "postgres" out of: postgres, own-data (init)
CREATE ROLE
CREATE DATABASE

==> [0m37s] Deploying traefik

==> [0m43s] Deploying keycloak
Created new realm with id 'garrison'
Created new group with id '135405a9-d615-4fbb-ab19-79f8ab41adb9'
Created new client with id 'f7ee098c-859b-41f1-b8cb-0e52e11f78ff'
Created new model with id 'bd1920b9-0882-4bc0-941b-76c7be2c2284'
Created new client with id 'd07a8059-85d2-44db-bba1-c7a574806eb8'
Created new model with id '99bef349-3ac1-4caa-af11-99bb44151d2e'
Created new model with id 'a13d1511-ddfd-47a9-b2b9-f546a80d0fea'
Created new user with id '152e4f9d-26b9-4050-b6d9-d29c84841473'
Created new realm with id 'public'
Created new client with id 'f62c86f6-f405-4275-9ded-155fca1347c1'
Created new model with id 'c41698bb-608b-44b8-a009-2f4589a644fe'

==> [1m45s] Deploying sso

==> [1m52s] Deploying buildkit

==> [1m57s] Building the control plane's first image
…

==> [2m07s] It was not built; trying again in 20 seconds

==> [2m45s] Deploying the Git server, the registry and the platform's runner
  garrison/buildkit: created
  garrison/control-plane: created
  garrison/grafana: created
  garrison/keycloak: created
  garrison/kubevirt: created
  garrison/loki: created
  garrison/openebs: created
  garrison/platform: created
  garrison/postgres: created
  garrison/prometheus: created
  garrison/searxng: created
  garrison/sso: created
  garrison/traefik: created

==> [2m53s] Building the control plane
  built garrison/control-plane:1ec2c4d50285

==> [3m43s] Handing over to the deployer
deployed buildkit at f7ab5e633bd1
deployed grafana at 985bb12a3412
deployed keycloak at e8bb04bd9321
…
deployed control-plane at 0aabf5a3a1e0
applied 13 stacks
  the deployer runs git.garrison.home.test/garrison/control-plane:1ec2c4d50285

==> [4m52s] Done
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
