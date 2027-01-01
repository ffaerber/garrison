# Garrison — MVP Spec

A home cloud you run by talking to it, with Git underneath. This spec defines the first buildable version: a single Ubuntu machine running Docker Swarm, set up by one command, managed through a dashboard with a team chat where agents propose changes as pull requests.

It has moved on since: Garrison runs on Kubernetes on Talos Linux ([talos.md](talos.md)), and what differs from this page is in [status.md](status.md).

## Goals

1. Install on a fresh Ubuntu machine with one command and a setup wizard.
2. Deploy apps (a homepage, Jellyfin, Immich) by conversation, each reachable on its own hostname with TLS.
3. Every change to the cluster goes through Git and leaves a change record with a snapshot.
4. People and agents share one team chat per level; agents act with the rights of whoever mentions them.
5. Coding agents build apps with the user, triggered from chat.

## Scope

| In the MVP | Later |
| --- | --- |
| Single node, Docker Swarm | Multi-node, Kubernetes (k3s) with Longhorn or OpenEBS ZFS |
| Flat units | — (nesting rejected) |
| Subdomains only, one level deep | — (path routing rejected) |
| One Let's Encrypt wildcard via DNS challenge | Workaround for Namecheap IP whitelisting |
| In-app team chat with @agent | Matrix or mobile chat app |
| The app's own notifications for phone push | — |
| Coding agents in gVisor sandboxes, internet per agent through a proxy | NVIDIA OpenShell as sandbox runtime |
| ZFS snapshots, backup drive, restic to cloud | Storage shared across nodes over NFS |

## Core concepts

- **Root (garrison):** the platform itself and its shared services, the unit `garrison`. One per installation.
- **Unit:** a unit of Garrison's Git server: a flat group of stacks with its own members, feed, page in the app and network. No nesting.
- **Stack:** one app, possibly several services, described in the platform's stack format in its unit's config repo, `config/stacks/<name>.yaml`. An app with code of its own names the repo holding it as its source; the repo itself holds nothing of Garrison. System stacks are plain Compose files, one repo each, because they are the platform itself.
- **Service:** one container in a stack. Exactly one is the entry point.
- **Environment:** a branch mapped to a running copy of a stack, for example `dev` to dev-web.todo.domain.com.
- **Agents:** Garrison's agents, defined once in `garrison` and working in every unit: the operator runs the cluster and its units; coding agents build apps.

## How it works

```
 you ──chat──> the app ──> API ──> agent service ──> sandbox (Pi agent, gVisor)
                                   │                    │ tools (MCP)
                                   v                    v
                               LLM provider          gateway ──acts as you──> Git server: changes
                                                                                 │ you merge
                                                                                 v
                          Kubernetes       <──deploys── deployer <──events── Git server (main)
```

- **Everything is a file in Git**, in Garrison's own Git server on the machine (docs/git.md): each app (`<unit>/config/stacks/<name>.yaml`, answering at `https://<name>.<unit>.<domain>`, a branch such as `dev` at `dev-<name>.<unit>.<domain>`, pull requests with previews), each unit's people (`config/members.yaml`, changed only with someone else's approval), the agents' rights and routines, secrets (SOPS-encrypted), restores and moves. Nothing changes behind Git's back.
- **A change travels** from a chat to an agent in its sandbox, to a gateway tool acting with the person's own rights, to a pull request; a person approves and merges it; the Git server's event wakes the deployer, which makes the cluster match `main`. The dashboard's feed records each step.
- **The control plane** (Go, `control-plane/`) is one binary with several roles: the **deployer** applies Git to Kubernetes; the **gateway** gives agents their tools and keeps units, members and chat in sync; the **agent service** runs each chat in a gVisor sandbox, holds the LLM keys and proxies the internet per agent; **home** serves the dashboard.
- **Agents** (`@operator`, `@coder`, `@sentry`, `@scout`, `@designer`, `@commander`) are defined once in `garrison/config` and work in every unit, for whoever mentions them, with that person's rights; a unit gives them more only by a reviewed grant. They run routines (on a schedule, when a branch moves, on an alert, on a release), ask people when they need an answer, and follow chains of command for jobs with several steps.
- **Safety nets:** ZFS snapshots of all data (hourly, daily, monthly, and before every deploy), restores and moves by pull request, and monitoring with Grafana, Prometheus and Loki, whose alerts reach the feed and can start a routine.

### After the install

The installer (a page on the machine itself, or `installer/talos/install.sh` with an answers file; [talos.md](talos.md), and installer/README.md for every setting) ends with a link, valid until the setup is done (also in `/etc/garrison/setup-link`, root only):

1. **The first root admin:** username, email and password, for signing in everywhere.
2. **The AI providers:** each OpenAI-compatible API the agents think with (an inference server on the network, Ollama's cloud, OpenRouter, Anthropic), with its key, tested by listing its models.
3. **The default model:** every agent uses it, in every unit; tested with a question, then saved to `llm/` of `garrison/config`. Later, on the dashboard's Models page, a root admin adds providers and puts single agents on another model.

Then `https://garrison.<domain>/` is the dashboard, `https://app.garrison.<domain>` the app with the chats, `https://git.garrison.<domain>` the Git server (for git; its pages are the app's), all behind Keycloak. People join by a link from the dashboard's People page, sent by whoever made it (Garrison sends no mail); a link into a unit proposes them in its `members.yaml`. A forgotten password is reset the same way. Installs use a self-signed certificate, or Let's Encrypt's by DNS challenge (`TLS_MODE=letsencrypt`, installer/README.md).

### This repository

| Path | Contents |
| --- | --- |
| `install.sh`, `installer/` | The installer and its helpers |
| `garrison/` | The system stacks, one directory per repo of the unit `garrison` in the Git server, pushed at install |
| `control-plane/` | Go: deployer, gateway, agent service, dashboard, the `garrison` CLI |
| `templates/` | Starting contents of new config repos and app repos, the agents among them; compiled into the control plane |
| `sandbox/` | The agents' sandbox image: Pi, its tools, a headless browser |
| `files/` | The media library's file browser image |
| `schemas/` | JSON Schema for stack files, unit config, change records |
| `host/` | Host-side scripts: BuildKit, repairing services after a reboot |
| `docs/` | Spec, status, agents, scenarios, walkthrough, designs |
| `test/` | End-to-end tests on throwaway Incus VMs |

## System stack

Each component is a repo of the unit `garrison` in the Git server, named after its stack. The installer deploys the first five in this order, because each depends on the ones before it; they are what it takes to build and run the deployer. The deployer then deploys every repo of `garrison`, these included.

| Order | Repo | Component | Purpose |
| --- | --- | --- | --- |
| 1 | `postgres` | Postgres | Shared database for Keycloak, Grafana, the feed |
| 2 | `traefik` | Traefik | Routing, wildcard TLS, login check for tools without their own |
| 3 | `keycloak` | Keycloak | Single sign-on for all people, in the realm `garrison` |
| 4 | `sso` | Login proxy (oauth2-proxy) | Answers Traefik's login check and sends people without a session to Keycloak |
| 5 | `control-plane` (its bootstrap part) | Git server, registry, the platform's runner | Code, config, history, images; builds the platform's own images (`garrison` only) |
| 6 | `control-plane` | Deployer, gateway, agent service and user runner | The deployer applies Git to the cluster, holds the SOPS key and writes change records; the gateway serves the agents' MCP tools and keeps units' members and build accounts; the agent service runs each chat with an agent in a sandbox of its own (Pi, image `garrison/sandbox`). Its repo holds its source; its `.garrison/build.yaml` builds its image and the deployer deploys it, replacing itself |
| — | `grafana`, `prometheus`, `loki` | Grafana; Prometheus, node-exporter, cAdvisor; Loki, Alloy | Dashboards, metrics, logs |
| — | | Platform UI | Dashboard |
| — | | Alertmanager | Alerts |

A repo of `garrison` without a `compose.yaml` is not deployed: `garrison/platform` holds the public contracts and Grafana dashboards.

On the host, not in containers: ZFS, Sanoid for scheduled snapshots, restic for offsite backup.

## Installation

1. Run the install script on fresh Ubuntu. It installs Docker and ZFS tools and starts a bootstrap container with Docker Compose.
2. The setup wizard opens on a local port, protected by a one-time code printed in the terminal.
3. The wizard scans hardware and drives, warns if there is no second drive for backups, and asks for: LLM API key, domain, DNS provider token, admin account.
4. It runs swarm init, creates the ZFS pool, and deploys the system stack in order.
5. It pushes one repo per system stack into the unit `garrison`. Its build (`.garrison/build.yaml`) makes the control plane image from `garrison/control-plane`; the control plane is deployed from it, its deployer takes over, and the bootstrap container removes itself.

Acceptance: on a clean machine, the user reaches the dashboard at their domain with valid TLS and logs in through Keycloak, with no manual steps beyond the wizard.

The first steps after the install are as needed as the install itself, and happen in the browser, at the link the installer prints (a one-time token; the page closes once done): the first root admin, the AI providers with their keys, each tested by listing its models, and the default model, tested with a question. Without a provider and a default, the agents cannot work.

## Repositories

| Repository | Scope | Contents | Who writes |
| --- | --- | --- | --- |
| Platform repos | The `garrison` organisation, one per system stack | `compose.yaml` and the files it uses; for the deployer also its source and build | Root admins, garrison's operator via PR |
| Platform repo | `garrison/platform` | Grafana dashboards, public contracts (e.g. Traefik label schema) | Root admins, garrison's operator via PR |
| Config repo | One per unit, `<unit>/config` | `members.yaml` (admins and members; not in `garrison`), `grants.yaml` and `routines.yaml` (what the agents may do and do by themselves there), `stacks/` (its apps; not in `garrison`), `secrets/`; in `garrison` only, `agents/`, `skills/` and `chains/`: every agent of Garrison, and the order agents do a job in | Unit admins (root admins in `garrison`), agents via PR |
| History repo | One per unit, `<unit>/history` | Change records, one per deploy | Deployer only |
| App repos | Inside a unit, one per app with code of its own | Code, Dockerfile, tests, the pipeline that builds its image, numbered migrations | Members, coding agents |

Config files are JSON or YAML, validated by JSON Schema. Every repo, including the platform repos and every unit's config and history, is readable by everyone who is signed in; nothing is readable without signing in. Secret values stay SOPS-encrypted and readable by no one.

## Stack format

`media/config/stacks/jellyfin.yaml`: its place names the stack and its unit.

```yaml
entrypoint: app

services:
  app:
    image: jellyfin/jellyfin:10.10
    port: 8096
    devices: [gpu]
    resources: { memory: 4Gi }
    volumes:
      config: { dataset: jellyfin-config, size: 5Gi }
      media:  { share: media-library, readonly: true }
    secrets: [jellyfin-api-key]
  admin:
    image: example/jellyfin-admin:1.0
    port: 8080
    public: admin
  redis:
    image: redis:7

environments:
  main: {}
```

An app with code of its own names its repo as `source`; its branches and pull requests are then its environments, each deployed at its newest commit:

```yaml
# todo/config/stacks/web.yaml: its code is the repo todo/web
source: web
entrypoint: web
services:
  web: { image: "{{registry}}/todo/web:{{commit}}", port: 8080 }
environments:
  main:    { private: unit }   # for the unit's people; true: everyone with an account
  dev:     { private: unit }   # the branch dev
  preview: { private: unit }   # each open pull request, as pr-<n>
```

- The entry point gets the environment's hostname, `<name>.<unit>`; `public: admin` gives a service `admin.<unit>`, so admin.media.domain.com on main and dev-admin.media.domain.com on dev; other services stay internal.
- A front end and a back end have an address each, `web.<unit>` and `api.<unit>`; there are no paths to services. To a browser they are two sites, so the deployer has Traefik allow calls to a public service from the environment's own page (at both its names on main), with the person's sign-in, and from no other page. It answers the browser's question before a call ahead of the sign-in, as that carries none. In an `env` value, `{{url:api}}` is that service's address, and `{{origins}}` the page's, for the API to know its own page:

  ```yaml
  entrypoint: web
  services:
    web: { image: "{{registry}}/shop/web:{{commit}}", port: 8080, replicas: 2, health: /healthz, env: { API_URL: "{{url:api}}" } }
    api:
      image: "{{registry}}/shop/api:{{commit}}"
      command: [shop, api]         # in place of the image's CMD: one image, several roles
      port: 8081
      public: api
      replicas: 2                  # copies; not with a volume of the stack's own
      health: /healthz             # ready while it answers 2xx: requests and rollouts wait for it
    worker: { image: "{{registry}}/shop/api:{{commit}}", command: [shop, worker] }
  jobs:
    schema: { service: api, command: [shop, migrate] }                        # before each rollout
    reindex: { service: api, command: [shop, reindex], when: after, timeout: 30m }
  ```
- **Jobs** are scripts the deployer runs at every deploy of an environment, each a Kubernetes Job in a service's container (its image at the new commit, env, secrets, volumes; or an `image` of its own), running `command` in place of the image's ENTRYPOINT and CMD. `when: before` (the default) runs after the deploy's snapshot and before the new version is applied: one that fails stops the deploy, the old version keeps running, the feed shows its log, and it is tried again at the next commit or change of the stack. On an environment's first deploy the stack starts first, so its database is there, and the job tries again while it starts. `when: after` runs once every service rolled out; one that fails leaves the new version running and says so in the feed. Old copies serve until the new are ready, so a migration before must suit both versions (add first, remove later). A job runs at every deploy and must be safe to run again; a change of data made once is a migration's `run` step ([storage.md](storage.md), Migrations). Restores, moves and migrations' `apply` deploy without jobs.
- A front end and a back end in repos of their own deploy as one stack: the stack's `source` (here the back end) gives its environments, and `{{commit:<repo>}}` in an image is another repo's commit, on the environment's branch where that repo has one, else on main (a preview's too). Its new commit redeploys the environment, which waits for that image like for its own:

  ```yaml
  source: api
  entrypoint: web
  services:
    web: { image: "{{registry}}/bakery/web:{{commit:web}}", port: 8080 }
    api: { image: "{{registry}}/bakery/api:{{commit}}", port: 8081, public: api }
  ```
- The unit is in every app's address, so each unit's apps are its own (two units may both have a `filebrowser`), Garrison's own pages follow the same rule under its unit's name (`grafana.garrison.<domain>`), nothing in a unit has the unit's own name (the check refuses it), the app `web` answers on main at `<unit>.<domain>` too (`todo.<domain>` is `web.todo.<domain>`), and a domain of the unit's own can later take the place of `<unit>.<domain>`. A wildcard certificate covers one level of names, so the installation's own CA signs one per unit, `*.<unit>.<domain>` (Addresses and certificates in [kubernetes.md](kubernetes.md)).
- A stack claims exactly the hostnames it declares: one per environment, plus one for each public service, whose name is the unit's to give once. The main environment's hostname is `<stack>.<unit>`; every other environment's is `<environment>-<stack>.<unit>`. The hostname follows from the rule, so `hostname` is optional and must match the rule when given. Nothing is claimed by prefix.
- The deployer rejects a deploy whose claimed hostnames are already held by another stack of the unit (two stacks with a public service of the same name, or a stack named like another's). Claims are first come, first served.
- `dataset` is a ZFS dataset owned by the stack; `share` is a library other stacks in the unit can read.
- The share `media` is the unit's **media library**: once a stack mounts it, the unit's agents see it at `/data/media` in their chats and routines, and put the pictures and videos they make there. `{{members}}` in a service's env is the unit's people (admins and members of `members.yaml`, comma-separated); a stack that names it redeploys when they change. The image `garrison/files` ([ffaerber/filebrowser](https://github.com/ffaerber/filebrowser) behind `garrison gate`) is the library's file browser: the gate takes only requests with the environment's ingress key, names the signed-in person to the file browser (its sign-in by header), closes public share links (the file browser also runs with them off), and lets only the people in `GARRISON_WRITERS` change files; everyone signed in looks and downloads.
- A volume is mounted at `/<volume name>` in the container, so `config` appears at `/config`; `path` overrides this.
- Each environment is its own copy of the stack with its own data and secrets. `private: unit` puts it behind the sign-in for the unit's people and root admins, `private: true` for everyone with an account in Garrison ([sharing.md](sharing.md)). Apps share Traefik's network, so one could call another directly and name any person in the login's headers: a private environment's services get an ingress key (`GARRISON_INGRESS_KEY`), which Traefik adds to every request it passes on (`X-Garrison-Ingress`), and an app believes the login's headers only with it.
- A service with `vm:` in place of `image:` is a **virtual machine** (KubeVirt, the system stack `garrison/kubevirt`), deployed, snapshotted, restored and removed with its stack like a container. Its volumes are its disks, datasets of the stack; the one named by `disk` boots, filled once from the disk image at `from` (raw or qcow2, by CDI); `cpus` (1) and `resources.memory` (1Gi) size it, and `userData` is its cloud-init. It takes no `env`, `secrets` or `devices`, and no shares; its `port` is reached through its Service and Ingress like a container's, and its screen from the Apps page, by the unit's people:

  ```yaml
  # lab/config/stacks/desk.yaml
  entrypoint: desk
  services:
    desk:
      vm:
        from: https://cloud-images.ubuntu.com/minimal/releases/noble/release/ubuntu-24.04-minimal-cloudimg-amd64.img
        disk: root
        cpus: 2
        userData: |
          #cloud-config
          packages: [nginx]
      resources: { memory: 2Gi }
      port: 80
      volumes:
        root: { dataset: root, size: 20Gi }
  environments:
    main: { private: unit }
  ```
- `devices: [gpu]` asks Kubernetes for `nvidia.com/gpu` and NVIDIA's runtime. The installer installs NVIDIA's container toolkit and labels the node where it finds an NVIDIA GPU with its driver, and NVIDIA's device plugin offers the GPU there ([nodes.md](nodes.md)).
- The stack file carries no policy, and lives in the unit's config repo, so changing how an app runs needs an admin's approval, like `members.yaml`; nobody who can only write an app repo can change it. The deployer and the approval check reject any key the schema does not know.
- `env` sets environment variables; `{{url}}` and `{{host}}` in a value become the environment's address. An image may say `{{registry}}/<unit>/<name>:{{commit}}`: the deployer then deploys a commit only once the unit's pipeline has pushed that image, so a failing pipeline leaves the app at its last good commit.
- In a unit other than `garrison`, every file `config/stacks/<name>.yaml` on `main` is an app named `<name>`. With a `source`, each environment is deployed from the source repo's branch of the same name, at its newest commit, and taken down when the branch is deleted; with `preview`, each open pull request of the source repo gets its environment `pr-<n>`. Without a source, only `main` exists, deployed as the file says. Removing the file takes the app down; a change to it redeploys it.
- The format names no orchestrator; the deployer renders it to Swarm in the MVP.

## Pipelines

The Git server's builds (`.garrison/build.yaml`, docs/git.md) run on two runners:

- The **system runner** serves only the unit `garrison`, which only root admins can change; it builds the control plane.
- The **user runner** serves every other unit. Either's builds are pods in the namespace `garrison-builds`, where they reach the Git server, BuildKit and the registry and nothing else of the platform. Kubernetes refuses, by an admission policy, any pod there that asks for more: privileges, the machine's folders, network or processes, or a token of its API.
- **Scheduled work** of an app is a routine (below), not a build: builds run on pushes only.

Each unit has a build account, kept by the gateway, which may push that unit's images and nothing else; its token reaches the unit's builds as `REGISTRY_TOKEN`. Units are created by root admins only.

## Deployer and change history

The deployer watches the Git server and applies merged changes. It follows the unit `garrison`: every repo there that holds a `compose.yaml` on its default branch is deployed as the stack named after the repo, and a stack whose repo is deleted is taken down. The Git server tells the deployer and the gateway about every push, branch, repo, change, review, check and finished build through an event stream they hold open; they act on it at once, and still check on their own every few seconds in case a call is lost.

1. **Pre-deploy:** take ZFS snapshots of affected datasets; record running services, versions and config.
2. **Apply:** decrypt secrets into Swarm secrets, render the stack, deploy, run migrations if present.
3. **Post-deploy:** record new state and health checks.
4. **Record:** commit one change record to the history repo, linking commit, PR, snapshots and before/after state; add a Grafana annotation.

Migrations exist only when a change needs a step a redeploy cannot do. Each change record notes whether a migration ran.

Restore from the History tab rolls back to a change record as a whole: the deployer restores the recorded snapshots and redeploys the commit and config recorded with them, so data and code always match and a migration is undone together with the version that needed it. Before confirming, the History tab lists the deploys and migrations that will be undone and warns that data written since the snapshot is lost. The deployer snapshots the current state first, and the restore gets its own change record, so a restore can itself be undone.

## Rights and autonomy

- An agent acts with the rights of the person who mentioned it. It has more only through grants a unit gives it in `grants.yaml` of its config repo: an autonomy level per repo and branch of that unit, and the groups of that unit whose requests may use it (`for`). An outsider never uses an agent's grants beyond proposing, and no detour through another agent adds rights. See [agents.md](agents.md), Accounts and grants.
- When an agent acts without a mention, for example on an alert, it has read-only rights in its own scope (logs, metrics, state, repos) and may only propose, unless a grant allows unattended use for the run's owner. Its proposals always need a human to approve them; the approver's rights are the ones checked.
- Everyone who is signed in can see everything: every repo, stack, log and history, except private repos, which only their unit's people see. Seeing is not changing. Rights are per unit, never per repo: a unit's people change all its repos. An agent that works on a private repo is private too: only the unit's people see it and may talk to it.
- Rights to change flow downward only: root, then unit, then repository. No scope can change the one above it.
- Agents propose; the deployer enforces. Approvals are checked by the deployer, never by the agent.
- Nobody approves their own role change. Unit config changes always need a human merge.
- A unit's `config/members.yaml` names its admins and members; the gateway keeps the unit's `admins` and `members` in the Git server in line with it. Its `main` branch takes changes only by pull request, approved by an admin of the unit or a root admin who neither wrote it (opened it or pushed to its branch) nor has their role changed by it; the gateway checks this and posts the required status `garrison/approval`. A unit of one person has nobody else to approve: its person's own change passes by itself, as long as it keeps them its admin, and its `main` asks for no approval in the Git server. Once a second person is in `members.yaml`, the rule above applies again. The scenarios in `docs/scenarios.md` play this out through the agents.
- A unit is set up within seconds of being made, by an agent (`create_unit`): the gateway and the deployer list the units every two seconds and wake every sync when one is new (the Git server's events do the rest: repos, pushes, changes, builds). `create_unit` answers only once the config repo is there, with the link to the unit's page in the app, and the dashboard's feed says the unit is set up.
- `main` of a unit's other repos, its apps', takes no direct pushes: it changes by a change whose build passed, in every unit, also of one person ([git.md](git.md), "main"). With two people or more, and where people decide, it also needs the approval of another of them (an approval goes stale with new commits); so nobody deploys alone what the others have not seen. Other branches, `dev` among them, stay free. The gateway keeps this rule on every app repo as people join and leave; an agent's `merge_change` into `main` is held to it too.
- Per repo and branch, an autonomy level decides how far agents go:

| Level | Agent may | Human does |
| --- | --- | --- |
| Propose | Push a branch, open a PR, build a preview | Review, merge, deploy |
| Merge | Merge after checks pass | Approve deployment |
| Autonomous | Merge and deploy | Watch, roll back if needed |

- Per repo and branch autonomy is set in the unit config repo and nowhere else, as grants in `grants.yaml`, each naming one of garrison's agents. An agent with grants in a unit has an account of its own there in the Git server; it reaches a granted branch only by merging a pull request, and pushes only its own `agent/<name>/*` branches.
- Secrets: see Secrets below.
- Every request, including rejected ones, stays in Git as the audit log.

## Secrets

- **Where:** a unit's secrets are files in `<unit>/config/secrets/`, SOPS-encrypted with age. Everyone signed in can read the repos, so they see names and encrypted values, never the values; the same holds for backups, mirrors and the Git history.
- **Entering:** a unit's admins and root admins set, replace and delete its secrets in a write-only form, the dashboard's Secrets page. The dashboard encrypts the value with the unit's public keys, which the deployer gives it, so it can write secrets but never read one, and commits the file to config's `main` as the platform's account, the only one that may push there, with the person as the commit's author; the feed records it. The value is never shown again, only replaced. With sops, a person can also propose an encrypted file by pull request: config's `.sops.yaml` names the keys. The LLM providers' keys are stored the same way in `garrison`, from the Models page; the install's LLM key and the DNS token will be too.
- **Use:** an app's `main` environment gets each stored secret its stack file names under `secrets:`, decrypted by the deployer into a Swarm secret named by its version, and is redeployed when one changes. Other environments (`dev`, previews), which run code not yet merged, get generated values, as does every secret with no stored value.
- **Keys:** one age key per unit, so a unit's backup or export opens on its own, and a unit is rotated or deleted without touching the others. The deployer makes a unit's key the first time its public half is asked for. The keys live in `/etc/garrison/sops/` (root only), mounted only into the deployer: not the Git server, not the dashboard, not the agents' sandboxes, not the LLM.
- **Sealed to the machine:** where the machine has a TPM, the keys are sealed to it with `systemd-creds`, so a stolen disk or disk image decrypts nothing, while the machine still starts unattended. Without a TPM they are files readable by root only.
- **Recovery:** every secret is also encrypted for the installation's recovery key. The installer makes it, keeps only its public half (`/etc/garrison/sops/recovery.pub`) and shows the private half once, at the end of the first install, to be kept offline: with it and sops, any secret in a config repo can be decrypted should the machine be lost.
- **Rotation:** `garrison secrets rotate <unit>` makes a new key and re-encrypts the unit's files (`sops updatekeys`). Old commits stay encrypted with the old key, so after a suspected leak the values themselves are changed too.
- **Limit:** root on the machine can read everything, as it already can `/etc/garrison` and Docker. No scheme protects a secret from the machine that must use it; a secret worth more than the machine (a main wallet key) is not kept on it.

### Agents and secrets

An agent never holds a secret: anything in its sandbox or its context could be leaked by a page that tricks it. It uses one by name, through a tool the agent service carries out, and gets back the result, never the value.

- **Declared in its folder:** `agent.yaml` names the secrets the agent may use, what kind each is, and where it may go. The file is reviewed like a grant, and only the people its grants name can have it used.

```yaml
secrets:
  shop-login:
    kind: login                 # username and password for a web app
    hosts: [shop.example.com]   # the only place it is ever sent
  shop-api:
    kind: token                 # added to requests as a header
    hosts: [api.shop.example.com]
  wallet:
    kind: ethereum              # a hot wallet: little in it
    chain: 1
    to: [0xAbc...]              # the only addresses and contracts it pays or calls
    max_per_tx: 0.01 ETH
    max_per_day: 0.05 ETH
    confirm_above: 0.01 ETH     # above this a person approves in chat
```

- **Delivery:** the deployer decrypts an agent's declared secrets into Swarm secrets mounted only into the agent service.
- **Tokens:** `http_request(secret, url, ...)`, run by the agent service, adds the token only on requests to the secret's hosts.
- **Logins:** `browser_login(secret, url)` has the browser service fill in the login form and keep the session for that agent; the agent gets screenshots and page text.
- **Ethereum:** a signer in the agent service holds the key. `send_transaction` and `sign_message` are checked against the chain, the addresses and the limits; above `confirm_above` the transaction waits for a person's approval in chat. A main key stays on a hardware wallet or a remote signer that asks on the phone.
- **Feed:** every use is an event: who, which agent, which secret, which host or transaction.
- **What it cannot stop:** an agent logged in can do whatever the account can, if tricked. Agents get accounts of their own with the fewest rights, and wallets with little in them.
- **Order:** storage and the form, then tokens, then logins, then the signer.

## Agents

| Agent | Scope | Lifetime | Job |
| --- | --- | --- | --- |
| System agent | Root | Long-running | Platform repos, platform alerts, cross-unit upgrades via PRs into each unit |
| Unit agent | One unit | Long-running | Unit config, members, stacks, unit alerts |
| Coding agent | One repo | Per task, sandboxed | Builds the app with the user, pushes to a branch, replies in thread |

- Agents use OpenAI-compatible LLM providers (Ollama by default) through the agent service, which alone holds their keys, and the gateway's MCP tools (see Chat).
- Coding agents start from chat. Each task gets a fresh Docker container with the repo checked out, removed when done.
- An agent working in a unit that finds a cause above its scope (e.g. a full disk) escalates a request to the operator working in garrison.
- Users can still work locally with their own coding tools and push to the same repos.
- Agents are folders in `garrison/config`, each working in every unit (see Chat). Each chat runs in its own sandbox, run by the agent service. See [agents.md](agents.md).

## Dashboard

Served at the installation's domain, behind the sign-in. Built so far: the **Apps** page and `/api/apps`, every address of Garrison and its units' apps, as each person may see them; the agents **at work now**, counted in every page's header and listed on the feed (see [status.md](status.md)); and the **feed**, Home's first page, one timeline of everything that happens and how it was handled: pushes, reviews and merges, pipeline runs, deploys and restores, what agents change for whom, routines' runs, and every refusal and failure, each person seeing what they may read; an entry opens its thread (its pull request, commits and runs). See [status.md](status.md).

Pages follow the levels: Home (cluster), Unit, Stack, Service. Every page has the same tabs:

- **Overview:** status, hostnames, warnings (e.g. missing backup drive).
- **Logs and metrics:** one generic Grafana dashboard with template variables, embedded and filtered to the current level.

Dashboards are code: any repo can hold Grafana dashboards as `dashboards/*.json`. The deployer keeps them in a Grafana folder named after the unit, as they are on `main`; edits made in Grafana are put back.
- **Config:** a form generated from the JSON Schema, plus a Monaco code editor. Save validates and commits. Includes the write-only secrets form.
- **History:** change records and snapshots, with restore and a warning listing what a restore will undo.

An inbox collects everything waiting for the user: PRs to approve, previews to review, failed deploys.

## Chat

- The chat is the app's, at `app.garrison.<domain>`, behind the sign-in (Keycloak). A person talks to an agent privately: a chat is theirs alone. A unit's page offers its agents (coder, designer, sentry, scout, herald and the like), each working in that unit as the person; the commander is beside every page, for all of Garrison, and hands work over into the person's own chat with the agent the work is for. What the unit sees is the result: a pull request, and the feed.
- The agents are folders under `agents/` in `garrison/config`, which only root admins change: `agent.yaml` (description, model, tools, skills) and `prompt.md`, with skills in the Agent Skills format (`SKILL.md`) under `skills/`. `garrison/config` starts with the operator (`tools: all`) and the commander, from `templates/garrison-config/`, compiled into the control plane; without an `agents/` folder it has the operator. Units have no agents of their own (the approval check refuses an `agents/` folder there); every agent works in every unit, as `<unit>/<agent>`, with the rights (`grants.yaml`) and routines (`routines.yaml`) that unit gives it. See [agents.md](agents.md).
- The app passes each message, through the API, to the agent service with the person's Keycloak token, which it checks and replaces by a signed note of who asked; the agent service runs the turn: the LLM, whose key only it holds, with the agent's prompt and the platform's rules after it, calling the agent's tools at the gateway as the person. The turn's steps (its thinking, every tool call) and its answer stream back as they come, and are kept with the chat.
- Models: `llm/providers.yaml` in `garrison/config` lists the LLM providers, OpenAI-compatible APIs (e.g. Ollama's cloud, OpenRouter, a local Ollama), and the default model; `llm/models.yaml` lists every model they offer, each `enabled` or not and, once its provider stops offering it, `gone` with the date. Root admins change both by pull request; everyone signed in reads them, and agents with `list_models`. The install writes the first provider from its answers. The agent service asks each provider for its models once a day, soon after `providers.yaml` changes, and minutes later again if a provider could not be asked. New models go to `main` at once, turned off, as listing them changes nothing an agent uses; other changes are proposed as a pull request (on a branch `garrison/models-<time>`): retired ones are marked, and the agents still naming them listed; a provider that cannot be reached keeps its models. Root admins choose the default model and the agents that use another on the dashboard's Models page, as one pull request. An agent names its model as `<provider>/<model>` (a bare name is the default provider's), and the approval check refuses one that is not enabled. The agent service sends each request to the model's provider; an agent whose model is turned off or retired gets the default, and its unit's feed says so once a day. Each provider's key is a root-only file on the machine, `/etc/garrison/llm-keys/<provider>` (the install's LLM keeps `/etc/garrison/llm-api-key`), read only by the agent service. Root admins add a provider on the dashboard's **Models** page: its name, base URL and API key. The key is encrypted like a unit's secret, as `secrets/llm-<provider>.yaml` of `garrison/config` (the only secrets `garrison` keeps), and the deployer, which alone can decrypt it, writes it to that folder, removing the files it wrote once their secret is gone; the provider is proposed in `providers.yaml` as a pull request. In the chat, the operator's `add_provider` proposes a provider for a root admin and links the Models page for its key: a key never goes through the chat, whose messages the app keeps and the model's provider sees.
- The gateway serves an agent only the tools its `agent.yaml` lists (plus `load_skill` and `read_skill_file` if it has skills); a call that names no agent of a unit gets none. An agent that works on a private repo is offered only to the unit's people.
- The `garrison/approval` check on config pull requests also checks the agent files: an agent with an unknown tool or skill, or without a prompt, fails it.
- The gateway is an MCP server. The agent service calls it with the signed-in person's Keycloak access token, so every tool acts with that person's rights: reads and proposals go to the Git server as them. Neither is reachable from outside.
- Agents can list units and stacks, show a stack's tasks and errors, read service logs, show CPU and memory use, run Prometheus queries, read repos, list open changes, propose a change to a file, and take a screenshot of a page. As the person, they make units (root admins only) and empty repos (a unit's admins); everything in a repo still comes as a pull request. Every agent's system prompt says how Garrison works: units, `garrison` only for the platform, apps as files in `config/stacks/`, secrets made by the deployer.
- `screenshot` loads a page of the installation in the control plane's headless Chrome, signed in with the agent's own account in Keycloak (client `agents`), never as the person: to private environments and the dashboard the browser sends that account's token, which the sign-in in front of them accepts (the sign-in's tokens name `sso` as an audience; for an app of a unit's people the gateway adds a pass, once the person the agent works for is one of them), and Traefik removes it before the request reaches the app. Other pages, which have no sign-in in front to remove it, get no token. The browser's only network reaches Traefik and the gateway, every name it looks up goes to Traefik, and the gateway refuses its requests to other names. Each screenshot gets a fresh browser context. The PNG becomes a pull request, as with `propose_change`. A routine, which has no person, proposes through a grant with `unattended: true`; see [agents.md](agents.md).
- `propose_change` opens a pull request as the person. It cannot merge or deploy: a person allowed to merges in the app, and the deployer deploys `main`. The agent always gives the link.
- `add_routine` proposes a routine on a schedule ("every day at 9") or every so often, for the person asking, who owns it: the gateway writes the entry into the unit's `routines.yaml`, keeps the entries there, and, if the task changes a repo, adds the `unattended: true` grant its runs need to `grants.yaml`, in one pull request. Both files are checked as the approval check checks them first, so a routine that would be refused is never proposed.
- `propose_change` and `propose_patch` check a unit's `grants.yaml` and `routines.yaml` the same way: a file that would be refused is not proposed (a new patch's change is closed again), and the agent hears what to fix. `propose_change` also refuses, in a unit's config, a stack the deployer would refuse and a path under `config/` (the repo's own files are `stacks/<name>.yaml`, not `config/stacks/…`).
- Agents with grants have accounts of their own: they propose for people who may not write themselves, and merge with `merge_change` where a grant allows it for the person asking. Agents ask each other with `ask_agent`; `garrison/commander` finds the agent for a task and hands it over or names it. Agents run routines with nobody watching, and use pages with `browse`; pull requests of an app's source repo get a preview each if its stack has a `preview` environment. See [agents.md](agents.md).
- Not yet: conversational setup on a draft branch.

## Notifications

- **Sources:** Alertmanager (disk, node, backup, service health), deployer (failed deploys, PRs waiting), agents (task updates, questions). Built: Alertmanager's alerts go to the dashboard's feed by unit and start the agents' `on_alert` routines; see [status.md](status.md).
- **Routing:** by unit to its members, its feed and the agents its routines name; platform alerts to root admins and garrison's routines.
- **Delivery:** in-app inbox, plus notifications on the phone, from the app itself (web push; planned, [status.md](status.md)).
- **Changes as cards:** every pull request has a card on the dashboard, `/c/<unit>/<repo>/<number>`: what it changes in plain words (`routines.yaml` is "what agents do on their own", `stacks/shop.yaml` "how the app shop is deployed"), who proposed it and why, its checks, who approved it, what it still waits for, whether merging it deploys, and the buttons **Approve** and **Merge**. The card reads and acts as the person (`X-Garrison-As`), so the Git server's own rules decide what they see and may approve or merge, and its refusals come back in plain words ("It needs an approval first, from someone allowed to approve here who did not propose it"). Like the secrets form, it takes posts only from the dashboard's own page. **Waiting for you** refreshes on its own while the page is open (every 20 seconds, and whenever the feed gets something new); anything new there plays a short tone, once the person has clicked on the page (browsers allow sound only then), and the tab's title counts what waits. It lists, besides questions, the person's own open changes and those of others in the units they are an admin of that they have not approved. An agent that opens a change ends its answer with the card's link; if the model leaves the card's link out, the agent service adds it at the end of the answer.
- **Follow-ups:** an agent that opened a change hears when it is merged, and says so in the person's chat with it, with what comes next: routines run from now on, grants hold, or, when merging deploys it (an app's `main` or `dev`, a stack in the config), that it will say when it is live. Once the deployer deploys it, the agent posts its address, or that deploying it failed, with the first line of why. An agent that merged with its own account (`merge_change`) said so already, so only the deploy is followed up. The agent service follows the feed for this, from where it was when it started; what waits for a deploy, at most 45 minutes, is kept in memory.
- **Welcome:** once a unit is set up, the commander greets the person who made it in their chat with it: its page in the app, a few things to ask for in words (a repo and its app, a routine, a new member), and that what it proposes waits on the dashboard under Waiting for you.
- **Questions from agents:** a routine that needs something only its person can tell it (a choice, a missing fact, an approval) calls `ask_person`. The question starts a chat of its owner's own with the agent, unread until they open it, and is listed in their inbox. The run ends its turn and waits, up to 24 hours: the owner's next message in that chat is the answer. The run then goes on in the same sandbox, with its workspace and history, and posts what it did in the thread; it may ask again there. Without an answer it stops waiting and says so in the thread. Questions are kept in Postgres (`questions`), so a restart does not lose them, and the feed records each one, waiting, answered or not. Only a routine's own agent asks this way: in a chat the person reads the answer, and an agent another one asked puts its question in its answer. Not yet: phone push (ntfy).
- People are notified immediately; agents investigate in parallel with read-only rights and follow up with a cause and a proposed fix for a person to approve.

## Storage and backup

- ZFS on the main drive, one dataset per stack volume, shared libraries as separate datasets; a unit's media library is its share `media`.
- Sanoid takes scheduled snapshots; the deployer snapshots before every deploy.
- A second drive is a dedicated backup drive; snapshots are copied to it regularly. Without it, the dashboard warns until one is added.
- restic sends the backup drive's contents, encrypted, to cloud storage.

## MVP acceptance

1. One-command install on fresh Ubuntu ends at a working dashboard with TLS and SSO.
2. The user creates a unit "todo" by chat, adds a member, and approves it with change cards.
3. A coding agent, mentioned on an issue, changes the todo app in its repo; the change appears at dev-web.todo.domain.com, and merging dev into main publishes todo.domain.com.
4. Jellyfin deploys from a stack file with GPU access and a shared media library.
5. Every deploy has a change record and snapshot; a restore from History works.
6. A member without admin rights cannot gain them through the agent, nor raise an autonomy level by editing an app repo.
7. A failed service triggers a phone push and an agent follow-up in the unit's feed.

## Testing

The installer and user stories are tested end to end on throwaway VMs.

1. **Scripted VMs:** Incus creates a fresh Ubuntu VM per run, clones the repo and runs the install script. Variants with and without a second virtual disk cover both the backup-drive warning and the normal path.
2. **Snapshots:** a VM snapshot after the system stack is up lets later tests start from there instead of reinstalling Postgres, Traefik, Keycloak and the Git server each time.
3. **Headless install:** the installer accepts an answers file, so tests run without typing. Playwright drives the flows that must go through the real UI, such as login and approving a change card.
4. **Fake externals:** Pebble replaces Let's Encrypt, a local DNS server replaces the DNS provider, and a mock LLM returns fixed answers so runs are deterministic.
5. **AI exploratory testing:** separately from the scripted suite, an agent works through the user stories like a real person and reports anything that breaks.

6. **GPU on real hardware:** the VMs have no GPU, so the GPU part of acceptance item 4 is tested on a physical machine. It confirms that a pod with `devices: [gpu]` gets the GPU through NVIDIA's device plugin and runtime.

The MVP acceptance list above becomes the end-to-end test suite.

## Next: Garrison as a system of its own

An install image to flash on a USB stick, an installer screen like Proxmox's, machines that join into a cluster from it, and virtual machines (KubeVirt) described in Git like apps: the plan, in order, is [appliance.md](appliance.md).

## Open questions

- Namecheap DNS challenge with a changing home IP.
- Build the agent loop in-house or wrap existing agents.
- Whether agents may provision secrets for sub-agents.
- Whether the browser service may keep an agent's login session across turns, or logs in each time.
- When to move from gVisor sandboxes to OpenShell.
