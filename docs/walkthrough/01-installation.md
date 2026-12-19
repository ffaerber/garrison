# 1. Installation

Garrison installs on a fresh Ubuntu machine with one command. It sets up
Kubernetes (k3s), a ZFS pool and the platform: Keycloak for signing in,
Garrison's own Git server for code and config, the app (the feed, the units
and the chats with the agents), Grafana, and Garrison's control plane. From
then on the control plane deploys everything from Git, the platform
included.

## What you need

- A machine with Ubuntu, and root on it.
- A domain whose names all point at the machine: `garrison.test`,
  `git.garrison.test`, `app.garrison.test`, … (a wildcard DNS entry).
- An LLM the agents use: any OpenAI-compatible API, such as Ollama on your
  own computer, or a provider's API with a key. It is chosen in the browser
  after the installation.

## An answers file

The installer asks nothing: it reads its answers from a file. This is the
one the tests use (`test/answers/selfsigned.env`):

```sh
DOMAIN=garrison.test
TLS_MODE=selfsigned            # a self-signed wildcard certificate
ADMIN_USER=admin
ADMIN_EMAIL=admin@garrison.test
POOL_DEVICE=/dev/loop40        # the drive (here a file) for the ZFS pool
REGISTRY_MIRROR=https://mirror.gcr.io
```

## Running it

From a checkout of this repository, on the machine:

```sh
make build                                   # the garrison binary, built in Docker
sudo ./install.sh --answers test/answers/selfsigned.env
```

It takes a few minutes, and can be run again: every step checks what is
already there. What it printed in the latest full test run:

<!-- install output: made by make.py -->
```text
==> [4m18s] Handing over to the deployer
deployed grafana at 10c985259e0c
deployed keycloak at d1a924cb08ce
deployed kubevirt at 78f1369d2af2
…
deployed control-plane at 0efdd2c540d3
applied 12 stacks
  the deployer runs git.garrison.test/garrison/control-plane:b2a176dcc3c8

==> [5m35s] Done
  Keycloak  https://keycloak.garrison.test  (people sign in to the realm "garrison")
  Git       https://git.garrison.test  (git over HTTPS, with tokens from the app; the registry at /v2)
  App       https://app.garrison.test  (the feed, units, and chats with the agents)
  Grafana   https://grafana.garrison.test
  Platform  admin, Garrison's own account (password in /etc/garrison/admin-password);
            people get accounts of their own, the first one in the setup
  TLS       self-signed; certificate in /etc/garrison/tls.crt

  Complete the setup in your browser: the first root admin, the AI providers
  and the default model. Until then, the agents have no model to think with.

    https://garrison.test/setup?token=…

  (also in /etc/garrison/setup-link, readable by root only)

  Recovery key for every secret. Keep it offline, e.g. printed or in a
  password manager; it is not kept on this machine and is not shown again.

  …
```
<!-- end of install output -->

## The setup, in the browser

The link it prints opens the setup: the first root admin, the AI providers
and the default model the agents think with. The link is also in
`/etc/garrison/setup-link`, readable by root only.

Keep the recovery key it shows at the end: with it, any secret in a config
repo can be read even if the machine is lost. It is shown only once.

## People

Root admins invite people on the app's People page, each with a link of
their own, or add them in Keycloak (`https://keycloak.garrison.test`, realm
`garrison`). On a test installation, `test/e2e/add-test-users.sh` adds
alice, bob and carol.

## Trying it on a VM

`test/vm/steps.sh` does all of this on a throwaway Incus VM, then runs the
tests. After a green run, this computer's DNS points `garrison.test` at the
VM (`test/vm/dns.sh`), so every page opens in your browser. The browser
warns about the self-signed certificate.

Next: [2. Signing in](02-signing-in.md)
