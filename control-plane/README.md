# Control plane

Go: one binary, `garrison`, one role per subcommand (`cmd/garrison/main.go`). It runs in Kubernetes as the stack `control-plane` (`garrison/control-plane/kubernetes.yaml`, built by its `.garrison/build.yaml`), each role a Deployment of the same image:

| Role | Does |
| --- | --- |
| `git` | Garrison's Git server at `git.<domain>` (docs/git.md): the repos over HTTPS, accounts, units and rights, changes with their reviews, checks and merges, builds, and the event stream the other roles follow. Its API (`/v1`) is used through `gitserver.Client`; browsers are sent on to the app. |
| `deploy` | The deployer: makes the cluster match Git. Applies every repo of `garrison` with a `kubernetes.yaml` (this one last) and the apps of every other unit (`config/stacks/*.yaml`), takes down what was deleted, keeps dashboards in Grafana, snapshots an app's data before each redeploy and carries out restores and moves. Holds the SOPS keys. |
| `gateway` | The MCP tools the agents call, as the person they work for, so the Git server checks that person's own rights. Syncs members and accounts to the Git server, runs the approval check `garrison/approval` on config changes, keeps open proposals up to date, and drives the browser for `screenshot` and `browse`. |
| `agents` | The agent service: the app's chats with the agents, each in a sandbox of its own (image from `sandbox/`: Pi under gVisor). Holds the LLM key, proxies the internet per agent, serves `ask_agent` and runs routines. |
| `api`, `home` | The API at `api.<domain>/v1` with its live feed, and the dashboard at the bare domain: the setup, links to join, a person's first visit. The front end is `ui/`, its own container. |
| `runner` | Runs the builds (`.garrison/build.yaml`): `runner` the platform's, with the machine's Docker; `user-runner` every other unit's, through the guard. Images go to the registry beside the Git server. |
| `guard`, `gate` | The Docker API for the user runner, letting through only what build steps need; the sign-in gate in front of apps that trust a header. |

The same binary is installed on the host as `garrison`: the installer uses it before the deployer runs, and admins use it for `applied`, `validate`, `render`, `apply` and `system`.

| Package | Does |
| --- | --- |
| `internal/gitserver` | The Git server: bare repos, metadata in bbolt, smart HTTP, its API and its client |
| `internal/runner` | Builds: the steps of `.garrison/build.yaml` as containers, one after another |
| `internal/hooks` | Follows the Git server's event stream and wakes the sync loops at once |
| `internal/stack` | Parses stack files (`config/stacks/<name>.yaml`), validates them against `schemas/stack.schema.json` and the rules a schema cannot express |
| `internal/hostnames` | Lists the hostnames a stack claims and rejects clashes and reserved names |
| `internal/render` | Renders one environment of a stack as Kubernetes objects |
| `internal/apply` | Applies them: the environment's namespace, volumes (OpenEBS ZFS LocalPV), secrets, the machine it runs on |
| `internal/system` | Renders and applies a system stack: `${VAR}`s, ConfigMaps from files, `kubectl apply --prune` |
| `internal/gitops` | The deployer's loops: system stacks, the apps of every unit from their source repos' branches and changes, upkeep, releases |
| `internal/dashboards` | Keeps `dashboards/*.json` of every repo in Grafana |
| `internal/gateway` | The gateway: MCP tools, members and approvals, agents' accounts and grants, private repos, keeping proposals current |
| `internal/changes` | A change in plain words: what it touches, what it waits for |
| `internal/agentapi` | The agent service: chats, turns in sandboxes and the API they use, `ask_agent`, routines, eval turns |
| `internal/sandbox` | The sandboxes: one container per chat, Pi's RPC protocol |
| `internal/agents` | Agent folders, chains, grants, routines, upkeep; the system prompt |
| `internal/evals`, `internal/evalcheck` | The agents' evals, and the check `garrison/evals` on garrison/config's changes |
| `internal/events` | The feed: one record per thing that happened, shown to each person as far as they may see it |
| `internal/home` | The dashboard and the API |
| `internal/secrets`, `internal/certs` | Units' SOPS secrets; the certificates of units' addresses |
| `internal/models` | The LLM providers and models in garrison/config |
| `internal/health`, `internal/storage` | Metrics for Prometheus: workloads, and where data is |
| `internal/vms`, `internal/kube` | The agents' throwaway VMs on KubeVirt; the Kubernetes API from a pod |
| `internal/guard`, `internal/gate` | The guarded Docker API; the sign-in gate |
| `cmd/garrison` | The CLI over these |

```
make test
make build
bin/garrison validate control-plane/internal/stack/testdata/jellyfin.yaml
bin/garrison claims -reserved garrison/platform/reserved-hostnames.yaml STACK.yaml...
bin/garrison render -domain example.com -env dev STACK.yaml
```

Go runs in a container, so only Docker is needed. `make golden` rewrites the expected render output after an intended change.
