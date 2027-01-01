# Installer

Garrison's installer has two parts: `installer/talos/install.sh` sets up the machine with Talos Linux, from another computer or on the install image, and runs `/install.sh` in a pod there, which installs the platform ([docs/talos.md](../docs/talos.md)). The rest of the setup (the first root admin, the AI providers, the default model) happens in the browser, at the link the installer prints.

```
installer/talos/install.sh --answers my.env --node ADDRESS --system-disk ID [--pool-disk ID] --name catterick
```

Answers file keys (shell `KEY=value`):

| Key | Meaning | Default |
| --- | --- | --- |
| `DOMAIN` | Installation domain | required |
| `TLS_MODE` | `selfsigned`, or `letsencrypt`: certificates from an ACME server by DNS challenge (below) | `selfsigned` |
| `ACME_DNS_PROVIDER` | With `letsencrypt`: the DNS provider's name as Traefik knows it (its documentation, "DNS providers"), e.g. `namecheap` | required then |
| `ACME_DNS_ENV` | A file of the provider's credentials, `KEY=value` lines as Traefik names them (e.g. `NAMECHEAP_API_USER`, `NAMECHEAP_API_KEY`); kept only as the Secret `acme-dns` | none |
| `ACME_SERVER`, `ACME_EMAIL` | The ACME directory, and the account's address | Let's Encrypt's, `ADMIN_EMAIL` |
| `ACME_ROOTS` | The roots the ACME server issues under, if not Let's Encrypt's (a test's Pebble) | Let's Encrypt's, from the package ca-certificates |
| `ACME_DNS_RESOLVERS`, `ACME_DNS_CHECKS` | Name servers (`host:port`, comma-separated) to find the domain's zone and see the challenge at; `off` skips that check (only for a test's DNS server) | `1.1.1.1:53,9.9.9.9:53`, as the cluster's own lead the domain to the machine; checked |
| `ADMIN_USER`, `ADMIN_EMAIL` | First admin account | `admin`, `admin@<domain>` |
| `ADMIN_PASSWORD` | Admin password | generated |
| `LLM_BASE_URL`, `LLM_MODEL` | OpenAI-compatible API and default model of the agents; only the agent service talks to it | `https://ollama.com/v1`, `gpt-oss:120b` |
| `LLM_API_KEY` | Its key; stored root-only in `/etc/garrison/llm-api-key`, which may also be filled by hand | none: the agents cannot answer |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM` | Outgoing mail, for Keycloak: the realm `public`'s sign-ups confirm their address, and reset forgotten passwords (docs/public.md) | none: no mail, and nobody can sign up; `587`, `garrison@<domain>` |
| `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_TLS` | Its account, kept only as the Secret `smtp-password`; `starttls`, `ssl` or `none` | none; `starttls` |
| `DOMAINS_DNS` | Name servers (`host:port`, comma-separated) asked where the units' own domains lead | `1.1.1.1:53,9.9.9.9:53` |
| `PUSH_SERVICES` | Push services (scheme and host, comma-separated) notifications may go to besides the browsers' makers' ([notifications.md](../docs/notifications.md)) | none |
| `REGISTRY_MIRROR` | Pull-through mirror for Docker Hub images, e.g. `https://mirror.gcr.io` | none |

The installer keeps its state in `/etc/garrison` (root only): the admin password, the TLS certificate and key, and `install.env`.

**Let's Encrypt.** With `TLS_MODE=letsencrypt`, Traefik gets the certificates itself (`garrison/traefik`), by DNS challenge, so the machine needs no open port for it and wildcards work: one for `<domain>`, `*.<domain>` and `*.garrison.<domain>`, the platform's names, and one per unit for `<unit>.<domain>` and `*.<unit>.<domain>`, which the apps' ingresses ask for (a wildcard covers one level only). They are kept in the pool, in `system/traefik/acme.json` and renewed by Traefik. The installer waits for the platform's after deploying Traefik, up to 10 minutes, and stops with Traefik's reason, without the credentials in it, once Traefik gives up (`acme_error.py`). Run again, it has Traefik read the credentials anew. Asked without a name, Traefik serves the installation's own certificate, signed by its CA; with Let's Encrypt it names neither `<domain>` nor `*.<domain>`, as Traefik asks the ACME server for no name that a certificate it holds covers, its default one included. What the installation's parts trust is `trust.crt` (the Secret `tls`, which pods mount as `tls.crt`, and `/etc/garrison/trust.crt` in the installer's pod): its own certificate and CA and, with Let's Encrypt, the roots it issues under. Running the installer again with other answers switches the mode, from another computer ([docs/talos.md](../docs/talos.md), "Certificates from Let's Encrypt"). Tested with Pebble, Let's Encrypt's test server (the scenario `letsencrypt`); with Let's Encrypt itself and a real DNS provider, not yet.

| Script | Does |
| --- | --- |
| `talos/` | The machine: its configuration (`config.py`), a joining machine's (`join.py`), what the install image keeps (`image.py`), and what `/install.sh` needs of it (`host.sh`) |
| `push-repo.sh` | Creates a repo in the Git server and fills it from a directory; `--update` commits changes to an existing one |
| `git.sh` | Sets up the Git server: the unit `garrison` and its repos, the registry's pull account |
| `control-plane-tree.sh` | Assembles the repo `garrison/control-plane`: its stack, the source, Dockerfile and build workflow |
| `lib.sh` | Helpers for the `configure.sh` steps of the bootstrap stacks |

## The install image

`installer/image/build.sh` (`make image`) makes `bin/garrison.iso`, which installs Talos and Garrison on a machine from a USB stick, on a page in a browser (docs/talos.md, "The install image"). Write it to a stick with `sudo dd if=bin/garrison.iso of=/dev/sdX bs=4M status=progress conv=fsync` (`sdX` the stick: `lsblk` shows it). `--defaults FILE` gives it answers the page does not ask for, such as `REGISTRY_MIRROR`. The machine needs the internet while it installs.
