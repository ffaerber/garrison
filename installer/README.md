# Installer

The installer's helpers. The machine's settings come from an answers file; the rest of the setup (the first root admin, the AI providers, the default model) happens in the browser, at the link the installer prints.

Only the headless mode exists, in `/install.sh`:

```
sudo ./install.sh --answers test/answers/selfsigned.env
```

Answers file keys (shell `KEY=value`):

| Key | Meaning | Default |
| --- | --- | --- |
| `DOMAIN` | Installation domain | required |
| `TLS_MODE` | `selfsigned`, or `letsencrypt`: certificates from an ACME server by DNS challenge (below) | `selfsigned` |
| `ACME_DNS_PROVIDER` | With `letsencrypt`: the DNS provider's name as Traefik knows it (its documentation, "DNS providers"), e.g. `namecheap` | required then |
| `ACME_DNS_ENV` | A file of the provider's credentials, `KEY=value` lines as Traefik names them (e.g. `NAMECHEAP_API_USER`, `NAMECHEAP_API_KEY`); kept only as the Secret `acme-dns` | none |
| `ACME_SERVER`, `ACME_EMAIL` | The ACME directory, and the account's address | Let's Encrypt's, `ADMIN_EMAIL` |
| `ACME_ROOTS` | The roots the ACME server issues under, if not Let's Encrypt's (a test's Pebble) | Let's Encrypt's, from Ubuntu's store |
| `ACME_DNS_RESOLVERS`, `ACME_DNS_CHECKS` | Name servers (`host:port`, comma-separated) to see the challenge at; `off` skips that check (only for a test's DNS server) | the system's; checked |
| `ADMIN_USER`, `ADMIN_EMAIL` | First admin account | `admin`, `admin@<domain>` |
| `ADMIN_PASSWORD` | Admin password | generated |
| `POOL_DEVICE` | Device for the ZFS pool | a sparse file on the root disk |
| `POOL_SIZE` | Size of that sparse file | `20G` |
| `LLM_BASE_URL`, `LLM_MODEL` | OpenAI-compatible API and default model of the agents; only the agent service talks to it | `https://ollama.com/v1`, `gpt-oss:120b` |
| `LLM_API_KEY` | Its key; stored root-only in `/etc/garrison/llm-api-key`, which may also be filled by hand | none: the agents cannot answer |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM` | Outgoing mail, for Keycloak: the realm `public`'s sign-ups confirm their address, and reset forgotten passwords (docs/public.md) | none: no mail, and nobody can sign up; `587`, `garrison@<domain>` |
| `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_TLS` | Its account, kept only as the Secret `smtp-password`; `starttls`, `ssl` or `none` | none; `starttls` |
| `REGISTRY_MIRROR` | Pull-through mirror for Docker Hub images, e.g. `https://mirror.gcr.io` | none |

The installer keeps its state in `/etc/garrison` (root only): the admin password, the TLS certificate and key, and `install.env`.

**Let's Encrypt.** With `TLS_MODE=letsencrypt`, Traefik gets the certificates itself (`garrison/traefik`), by DNS challenge, so the machine needs no open port for it and wildcards work: one for `<domain>`, `*.<domain>` and `*.garrison.<domain>`, the platform's names, and one per unit for `<unit>.<domain>` and `*.<unit>.<domain>`, which the apps' ingresses ask for (a wildcard covers one level only). They are kept in `/garrison/system/traefik/acme.json` and renewed by Traefik. The installer waits for the platform's after deploying Traefik, up to 10 minutes, and says to look at Traefik's log if it does not come (the DNS provider's credentials, mostly). Asked without a name, Traefik serves the installation's own certificate, signed by its CA, which is what a joining machine checks the fingerprint of; with Let's Encrypt it names neither `<domain>` nor `*.<domain>`, as Traefik asks the ACME server for no name that a certificate it holds covers, its default one included. What the installation's parts trust is `trust.crt` (the Secret `tls`, which pods mount as `tls.crt`, and `/etc/garrison/trust.crt` on the host): its own certificate and CA and, with Let's Encrypt, the roots it issues under. Running the installer again with other answers switches the mode. Tested with Pebble, Let's Encrypt's test server (the scenario `letsencrypt`); with Let's Encrypt itself and a real DNS provider, not yet.

| Script | Does |
| --- | --- |
| `push-repo.sh` | Creates a repo in the Git server and fills it from a directory; `--update` commits changes to an existing one |
| `git.sh` | Sets up the Git server: the unit `garrison` and its repos, the registry's pull account |
| `control-plane-tree.sh` | Assembles the repo `garrison/control-plane`: its stack, the source, Dockerfile and build workflow |
| `lib.sh` | Helpers for the `configure.sh` steps of the bootstrap stacks |

## The install image

`installer/iso/build.sh` makes `bin/garrison.iso`, which installs Ubuntu and then Garrison on a machine from a USB stick: Ubuntu's installer asks for the disk (all of it is erased) and the login, the machine starts from that disk, and on its console Garrison's setup screen asks what it needs and the installer runs. The console and every login prompt then give the link to finish the setup in a browser. Write the image to a stick with `sudo dd if=bin/garrison.iso of=/dev/sdX bs=4M status=progress conv=fsync` (`sdX` the stick: `lsblk` shows it). `--answers FILE` puts an answers file on it, so the setup screen asks nothing; `--ssh-key FILE` lets that key log in. The machine needs the internet while it installs.
