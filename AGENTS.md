# Working on Garrison

A guide for people and coding agents changing this repository: how the system fits together, where things live, how to test, and the traps already found. Read [README.md](README.md) first for what Garrison is. [docs/spec.md](docs/spec.md) is the design and [docs/status.md](docs/status.md) is what is built; when they disagree, status is the truth and its "Differs from the spec" table says why.

## The system in one page

Garrison runs on a machine with Talos Linux, its Kubernetes and ZFS (docs/talos.md). The earlier installation on Ubuntu with k3s, where other machines can join for apps and sandboxes (docs/nodes.md), is still in the repo but no longer tested; its parts go once Talos can do the same. **Git is the source of truth**, in Garrison's own Git server (docs/git.md): everything that runs is described in a repo, and the control plane makes the machine match `main`. How it uses Kubernetes, for learning: [docs/kubernetes.md](docs/kubernetes.md).

Garrison moved from Docker Swarm to k3s: the platform, the agents' sandboxes (pods under gVisor) and the apps (a namespace per environment) run on it. Apps' data are OpenEBS ZFS LocalPV volumes on the machine that runs them (docs/kubernetes.md, "More machines").

- **Units** are the Git server's units: groups of repos with their admins and members. `garrison` is the platform's own: one repo per system stack (`garrison/<stack>` in this repo, with a `kubernetes.yaml` each: Kubernetes manifests, applied in the namespace `garrison`), plus `garrison/config`, which holds **the agents** (`agents/<name>/agent.yaml`, `prompt.md`, skills), the chains of command (`chains/`) and the LLM providers and models (`llm/`). Every other unit has a `config` repo (`members.yaml`, `stacks/<name>.yaml`, `grants.yaml`, `routines.yaml`, `secrets/`, `restores/`) and app repos holding only code.
- **The control plane** (`control-plane/`) is one Go binary, `garrison`, with one role per subcommand (`control-plane/cmd/garrison/main.go`):
  - `git`: the Git server at `https://git.garrison.<domain>` (`internal/gitserver`): repos over HTTPS, accounts, units, changes with reviews, checks and merges, builds of `.garrison/build.yaml` (run by `runner`, `internal/runner`, each a pod in the namespace `garrison-builds`) and the registry. The other roles use its API through `gitserver.Client`.
  - `deploy`: the **deployer**, which applies Git to the cluster on each event of the Git server and every 15 s. System stacks come from `garrison/*/kubernetes.yaml` (`internal/system`: `${VAR}`s, the label `garrison.io/stack`, ConfigMaps from files, `kubectl apply --prune`); apps come from `<ns>/config/stacks/*.yaml`, rendered by `internal/render`, with environments per branch, previews, snapshots before deploys, restores and secrets.
  - `gateway`: MCP tools for the agents (`internal/gateway/tools.go`), acting with each person's own token. It also syncs people, units' admins and members, and agents' accounts to the Git server (`members.go`). It runs the approval check `garrison/approval` on config changes.
  - `agents`: the **agent service**. The API passes it each message of a person's chat in the app (`/app/chats`, `internal/agentapi/appchat.go`), with the person's own token. It runs each chat in a sandbox container (`internal/sandbox`, image `sandbox/`: Pi, under gVisor), holds the LLM key, proxies the internet per agent, and runs routines and `ask_agent` (`internal/agentapi`).
  - `home`: the dashboard at `https://garrison.<domain>/` (`internal/home`): the setup, links to join, a person's first visit and `unit.md`; every other page sends people to the front end.
  - `api`: the API at `https://api.garrison.<domain>/v1` (`internal/home/api*.go`), with its OpenAPI description and the live feed (`/v1/stream`). The front end at `https://app.garrison.<domain>/` is a Svelte app (`ui/`, its own container) with every page: feed, inbox, changes, units, agents, apps, people, secrets, models.
  - `gate`: the sign-in gate in front of apps.
  - `validate`, `render`, `apply`, `applied`, `claims`: the CLI on the host.
- **Agents** are defined only in `garrison/config` and work in every unit. A unit gives them rights (`grants.yaml`, which gives an agent account of its own in the Git server) and routines (`routines.yaml`). The defaults come from `templates/garrison-config/agents/`: operator, commander, coder, sentry, scout, designer. Design: [docs/agents.md](docs/agents.md).
- **People** sign in through Keycloak (realm `garrison`). The group `root-admins` may change the platform. Unit roles come from `members.yaml`, applied to the unit's `admins` and `members` in the Git server; nobody approves their own role change.
- **Data**: Postgres (`garrison` database: events, routine state), ZFS datasets per app environment, Sanoid snapshots, and SOPS-encrypted secrets in Git.

How a change travels: chat → agent (sandbox) → gateway tool, as the person → a change in the Git server → a person approves and merges in the app → the Git server's event → deployer → the cluster. The feed records each step.

## Where to change what

| To change | Edit | Notes |
| --- | --- | --- |
| A chain of command, and whether its work is merged by itself | `templates/garrison-config/chains/<name>.yaml` (`merge: review`, `ask` or `auto`) | Parsed in `control-plane/internal/agents/chains.go`; a routine's run, or one handed to the chain's lead (`follow` in `agentapi/ask.go`), is held to `merge` in `gateway/grants.go` (`mergeChange`) |
| What an app needs to stay alive (upkeep) | `upkeep.yaml` in its repo; `control-plane/internal/agents/upkeep.go`, `internal/gitops/upkeep.go` | Tasks become the unit's routines; fresh files are watched by the deployer (`UpkeepStale` in `garrison/prometheus/alerts.yml`) |
| An app template | `templates/app/<name>/` | Offered by `create_repo`; Go files and go.mod as `.tmpl`. `web` (an empty Go web app, for the coder to write), `news` for the chain `news-page`, `topic` for a research topic (chains `news-page` and `research`) |
| An agent's prompt, tools, skills | `templates/garrison-config/agents/<name>/` | Compiled into the control plane (`templates/templates.go`). The agent list is tested in `control-plane/internal/agents/agents_test.go` |
| A tool agents can call | `control-plane/internal/gateway/tools.go` plus its handler | Also list it in the agent's `agent.yaml` `tools:` |
| How a stack file becomes Kubernetes objects | `control-plane/internal/render/kubernetes.go`, `schemas/stack.schema.json` | Golden files: `make golden` |
| Members, teams, branch protection | `control-plane/internal/gateway/members.go` | |
| The chats with the agents in the app | `control-plane/internal/agentapi/appchat.go`, `apppost.go`; `internal/home/apichat.go`; `ui/src/lib/Chat.svelte`, `Commander.svelte` | A routine's question starts a chat of the person's own (`AppPoster`); a unit's report is a post in its feed |
| Routines, `ask_agent`, sandboxes | `control-plane/internal/agentapi`, `internal/sandbox`, `sandbox/` | |
| A system stack | `garrison/<stack>/kubernetes.yaml` | Pushed at install; on a running machine, `test/vm/push-repos.sh`. `garrison system -render DIR` shows what is applied |
| Who may reach which pod | `garrison/platform/kubernetes.yaml` | NetworkPolicies, deny by default; checked by the scenario `system` |
| New repos' starting contents | `templates/` | `unit-config`, `garrison-config`, `app/web` |
| The installer | `installer/talos/install.sh` (the machine, from another computer), then `install.sh` (the platform) in a pod on it | Safe to run again: every step checks what exists. Ubuntu only: `installer/node.sh`, what every machine needs, and `installer/join.sh`, which joins another |
| Where an app's data goes, its volumes | `control-plane/internal/apply/volumes.go`, `nodes.go` | ZFSVolumes, PVs, the choice of machine; commands on data run there through the `zfs` DaemonSet |

## Build and test

```
make test     # go vet and go test ./..., in a golang container (GO=go for a local toolchain)
make check    # make test, gofmt, every script parses, every step has its scenario: no VM, a minute
make build    # bin/garrison
make golden   # regenerate render's golden files
```

The end-to-end tests run on throwaway Incus VMs with Talos Linux (set up once with `test/vm/setup-incus.sh`); see [test/README.md](test/README.md).
- `test/vm/steps.sh` runs the modules (`test/vm/modules.sh`) that the changes since `dev` touch; `--plan` says which and why, `--module people` names some, `--all` runs every one. They are a tree: **fixtures** (base, install, login, models, deploy, team), saved as VM snapshots, and **scenarios**, each on its fixture as it was saved (they share a VM, their lane, and jump back to its snapshot with memory between them), one VM at a time, as all share one address.
- `test/vm/steps.sh --list` shows what is green or stale, and `test/vm/steps.sh <scenario>` reruns one.
- Each step is `test/e2e/scenarios/<step>.sh` on `test/e2e/lib.sh`. The browser scenarios are `test/ui/<step>.py` (Playwright) on `test/ui/lib.py`, which holds every selector of the app's pages; what people do with git goes to the Git server's API as them.
- The agents use a real LLM: the providers of `PROVIDERS` in `.env` (see `.env.example`), else Ollama on this computer. So agent checks look at what happened (changes, authors, approvals, deploys), not at wording, and retry once with a plainer request.
- Logs: `bin/steps-<step>.log`, the run's own output `bin/steps.out`; `test/vm/watch.py` shows them live in the browser. A failed scenario's VM is kept as `garrison-test-<step>`: `test/vm/vm.sh exec garrison-test-<step> -- sudo ...` to look around.

What reruns: a scenario's own file reruns only it; `test/e2e/lib.sh` or `smoke.sh` everything from login; anything the installer uses (`control-plane/`, `templates/`, `garrison/`, `sandbox/`, `files/`, `installer/`) everything from install, about six hours in all.

**To add a scenario:**
1. Write `test/e2e/scenarios/<name>.sh` defining `section_<name>`. Use `talk_setup || return 0` first if it talks to the agents of todo.
2. Add it to `STEPS`, `PARENT` and `NUMBER` in `test/vm/steps.sh`, with a `step_<name>`, and to its module in `test/vm/modules.sh`.
3. Describe it in `docs/scenarios.md`.

## Conventions

- **Everything through Git.** Platform state lives in a repo and changes by a reviewed change (a pull request). Code that pushes to `main` directly is the exception (secrets, by the platform's account) and says why.
- **Human in the loop, per unit.** A new unit starts with it off (`autonomy.yaml`, `decide: agents`): its agents build, merge and deploy by themselves, to bootstrap quickly. An admin turns it on when the unit's apps have users or matter, at once; then agents propose and people approve, and rights beyond the person's come only from a reviewed grant. Members, the switch itself, restores, moves, transfers and secrets always wait for a person (`agents.PeopleDecide`), and so does what an agent with `public: true` (the herald) writes for the public: its branches `public/...` are never merged by an agent.
- **Comments and docs** say what and why in plain sentences, present tense. A comment above a function starts with its name and arguments, e.g. `# set_config NS PATH FILE [APPROVER]: ...`. Keep `docs/status.md` and the relevant doc in step with a change.
- **Tests** go with changes: a Go test for logic, one in `control-plane/internal/together` for the services with each other (rights, changes, checks; seconds, no VM), a scenario check for behaviour on a real install.
- Never put secrets, API keys or personal data in the repo, in prompts, or in requests to outside services. The LLM key reaches a VM only as a file (`put_llm_key` in `test/vm/steps.sh`).

## Traps already found

- **gVisor:** a sandbox has no Docker DNS. Reach containers by IP, or through the agent service's proxy, which looks names up.
- **The test VMs (Incus):**
  - A clone keeps its fixture's `/etc/machine-id`, and DHCP's client ID is made of it: two clones got the same address. `test/vm/vm.sh` has each VM ask by its MAC (`dhcp-identifier: mac` in its cloud-init network config), which Incus makes anew for every copy.
  - A VM takes its memory as its guest first touches it, cache included, up to its limit (8 GB, a scenario's too), and keeps it. Too many at once ran the host out of memory and crashed it, and four booted while memory was free came down to 3 GB free as they grew. `steps.sh` stops leftover VMs first, lowers `JOBS` to what the free memory holds and boots a VM only while `FREE_GB` is free besides what the running VMs may still take.
  - Saving a fixture's snapshot is instant; shutting the VM down for it takes most of two minutes.
- **A cloned VM** gets a new address and hostname. k3s keeps its node name (`node-name` in `/etc/rancher/k3s/config.yaml`, set by the installer); `settle` in `steps.sh` waits for the rollouts.
- **k3s:**
  - Its own runc puts containers under a stacked AppArmor label on Ubuntu 26.04 that cannot signal its own processes (Postgres never started). Pods run with crun (`default-runtime: crun`).
  - A pod's API token is mounted below `/var/run/secrets`, which is our read-only `/run/secrets`: pods set `automountServiceAccountToken: false`, or get the token inside their projected secrets volume (docs/kubernetes.md, Secrets).
  - A StatefulSet does not replace a pod that never became ready; one pod on a host directory is a Deployment with `strategy: Recreate`.
  - Liveness probes kill slow starters after a reboot: the Git server, Keycloak and Postgres have startup probes. Containers that exit while what they need is away fall into a growing crash-loop backoff: they wait for it in an init container.
  - Kubernetes's container metrics name only namespace, pod and container: join with `garrison_pod_info` (the deployer's) for stack and service.
  - `garrison system` re-encodes manifests as YAML 1.2, where `yes` and `no` are strings; kubectl reads YAML 1.1, where they are booleans. Such strings stay quoted (`system.plain`); OpenEBS's CRDs need it.
  - A claim can never shrink: app claims request 1Mi, and a volume's size lives on its ZFSVolume and PV (docs/kubernetes.md, "More machines").
- **Bash:** `set -e` is ignored inside anything run after `&&`, `||` or in an `if`, subshells included. `steps.sh` runs steps as plain statements and checks `$?` after.
- **The LLM:** a check that needs a vague request to be clarified first depends on the prompts' rule to ask back (commander, operator, coder). Keep those rules when editing prompts.
