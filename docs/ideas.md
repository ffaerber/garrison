# Ideas

Things worth building later, written down so they are not lost. Not planned yet; what is planned is in [status.md](status.md), what cannot be fixed in [unfixable.md](unfixable.md).

## Apps of private repos only for their unit's people

**Problem:** an environment with `private: true` in `stack.yaml` sits behind the sign-in (`sso@file`, oauth2-proxy with Keycloak), which only asks who someone is. So the app of a private repo, its `dev-<stack>` and its previews `pr-<n>-<stack>` can be opened by everyone with an account, though only the unit's people may read the repo.

**Idea:** a second check after the sign-in, which knows the unit. Automatic, no setup per repo:

1. The deployer, which reads each repo from Gitea anyway, adds to every environment of a private repo a second forward-auth middleware after `sso@file`, pointing at the gateway: `http://control-plane_gateway:8080/access/<unit>`. Making a repo private or public changes it at the next sync.
2. The gateway lets in the people of the unit's `members.yaml` and root admins, as for private agents (`AgentPrivate`), reading `members.yaml` on each check (cached for seconds), so a change to it applies at once. Everyone else gets a 403 page that says whom to ask.
3. Previews and `dev-` get it too, being environments of the same repo. Agents' `screenshot` and `browse` keep working: the check sees the person behind the agent's token.

**To watch:**
- The check must trust only the username oauth2-proxy returned (Traefik's `authResponseHeaders`), never one a visitor sends; the router removes those headers from incoming requests.
- The gateway becomes part of the path to every private app: when it is down, those apps are refused, never opened.

**Maybe:** `private: team` in `stack.yaml`, for a public repo whose app should still be for its people only.

Basic auth in front of such apps was considered: SSO covers the same need, without passwords to hand around.

## A front end of our own, with Gitea's web UI only for root admins

**Problem:** people use Gitea's web UI directly, where they can click around in settings and delete things (see [unfixable.md](unfixable.md)). Garrison has no front end of its own that shows it as one thing: units, repos, apps, agents.

**Idea:** the dashboard the spec plans becomes the main front end, and Gitea's web UI is for root admins only.

- **Gitea's UI closed to others:** Gitea cannot switch its UI off, but Traefik can put a check in front of the web pages of `git.<domain>` that lets only root admins in, keeping Git over HTTP (clone, fetch), the registry and the sign-in paths open. The control plane reaches Gitea internally anyway.
- **Units and repos:** a list of units, their repos, a repo's files and history, its pull requests and its apps and previews, all read and changed as the signed-in person through the gateway, which already has these as tools; it would need a plain API for a web page next to its MCP endpoint.
- **Agents in the page:** "start agent" on a unit or a repo opens a chat with its agent, or a coding agent with the repo already set, talking to the agent service directly (it speaks the OpenAI streaming API that Open WebUI uses). Sandboxes, workspaces and pull requests stay as they are.
- **Routines:** per agent a list of its routines (schedule, owner, last run and its answer), with a button to run one now. Editing one opens a pull request on `agent.yaml`, so Git stays the truth and changes stay reviewed.
- **Inbox:** pull requests to approve, previews to look at, failed deploys and pipelines, as the spec describes.

**Before Gitea's UI can close,** the front end must cover what people do there: pull requests (diff, approve, merge, including the approvals of `members.yaml`), files and history, and pipeline status and logs.

**Order:** a read-only overview with the inbox; pull requests; the agent chat with "start agent"; routines; then close Gitea's UI. Whether Open WebUI stays for team channels and free chat is decided later.

## Metrics and logs by unit and repo

**Problem:** Prometheus (through cAdvisor) and Loki have every container's metrics and logs, but know them only by Swarm stack and service, e.g. `pr-7-todo` and `pr-7-todo_web`. Which unit, repo and branch a stack belongs to only the deployer knows: the services it renders carry Traefik labels and nothing more.

**Idea:**

1. The deployer labels every container it starts with `garrison.unit`, `garrison.repo`, `garrison.environment` (`main`, `dev`, `pr-7`) and `garrison.commit`; the `garrison` stacks too, with unit `garrison` and the stack as repo.
2. cAdvisor passes these labels on, so Prometheus has them as they are; one rule in Alloy makes them Loki labels, as `stack` and `service` are today.
3. Then everything of a unit, of a repo or of its previews is one query. Grafana's Stack dashboard can offer unit, repo and environment instead of the stack's name; the front end (above) shows a unit's apps (CPU, memory, errors, restarts) on its page, and a repo's per environment, with their logs next to its pipeline logs and its agents' activity.

**To watch:** everyone signed in reads everything in Grafana, the logs of private repos' apps too. The front end would read metrics and logs through the gateway as the person, and show a private repo's only to its unit's people; Grafana itself would need the same, e.g. data per unit, together with the idea on private repos' apps above.

## Repos kept in step with GitHub

**Built, push mirrors:** `mirrors.yaml` (`repo`, `to`, `token`: a secret of the unit, `username`, `every`); the deployer makes each push mirror in Gitea with the token, which Gitea keeps, and removes those taken out; the approval check reads the file; the feed records each mirror and an error Gitea reports (tested in `nodes`, without reaching GitHub). Not yet: the import (`from`), unit.md and the Units page listing them, the alert after a day without a sync.

**Problem:** some of a unit's code lives on GitHub, where it is public, where others know it, or where GitHub Actions build it. Garrison deploys only from its own Gitea, so such a repo has to be copied over by hand, and the two drift apart.

**Idea:** Gitea is the master; GitHub gets a copy after every push. Declared in the unit's config, like everything else:

```yaml
# todo/config/mirrors.yaml
mirrors:
  - repo: app
    from: https://github.com/<owner>/todo-app.git   # once: brought in with its history
    to: https://github.com/<owner>/todo-app.git     # after every push, and every few hours
    token: github-todo                              # a secret of the unit
```

1. **Import, once:** `from` brings the repo in with Gitea's migration (its history, optionally its issues, pull requests and releases), if it does not exist yet in the unit.
2. **Push mirror:** `to` becomes a push mirror in Gitea (`POST /repos/{owner}/{repo}/push_mirrors`, `sync_on_commit` and an interval), set up by the gateway when an admin merges the file, removed when the entry goes.
3. **The token** is a fine-grained GitHub token with write access to that one repo only, set on the dashboard's Secrets page; never in a chat or a prompt.
4. **Shown:** unit.md and the Units page list each mirror and its last sync; the feed records failures, and an alert fires when a mirror has not synced for a day.

**To watch:**
- It goes one way. The mirror pushes every branch and tag and removes those Gitea lacks, so a commit made on GitHub is lost at the next sync: the GitHub repo is read-only for people (its README or description says where to contribute).
- Only Git travels: Gitea's releases, pull requests and issues stay in Gitea, GitHub's on GitHub. A pull request someone opens on GitHub is brought over by hand (fetch its branch, push it to Gitea); an agent could do that on request.
- Two-way sync was considered: both sides take commits, so they conflict and one side's work gets overwritten. Not worth it.

**Maybe:** a pull mirror instead, for a repo whose master stays on GitHub (Garrison only follows it and deploys it); then nobody changes it in Garrison, and agents propose their changes as pull requests on GitHub.

## Keys as placeholders, internet by endpoint and method

From NVIDIA's OpenShell ([comparison.md](comparison.md)). Built in another form: API keys (`apikey-<name>`, `apikeys.yaml`, [agents.md](agents.md), Sandbox), with methods and paths per key; an agent calls `http://<name>.key.garrison/…` instead of the service, so the proxy needs to see into no TLS. Still ideas: rules per path and method for plain `internet`, and the warning on wider rules.

**Problem:** an agent that calls an outside service with a key (a GitHub token for mirrors, a weather API) would hold it in its sandbox, where a page that tricks it can make it send the key anywhere it may reach. And `internet` opens whole domains: an agent that may read GitHub may also push to it.

**Idea:**
1. **Placeholders.** A unit's secret given to an agent for a service (`keys: { github: github-todo }` in a grant) reaches the sandbox only as a placeholder, `GARRISON_KEY_GITHUB`. The agent service's proxy, which already sees every request, swaps it for the real key only in requests to that service's hosts, and only in the header the service expects. The real key never enters the sandbox, so it cannot leak from it.
2. **Rules per endpoint.** `internet` entries can name a path and methods: `{ host: api.github.com, path: /repos/<owner>/todo-app/**, methods: [GET] }`. HTTPS needs the proxy to see inside the request: it terminates TLS for such hosts with the installation's own CA, which only sandboxes trust.
3. **A warning on wider rules.** The approval check of `garrison/config` lists, in plain words, what a change lets an agent reach that it could not before, and flags addresses that are never right (cloud metadata, the home network), so a root admin sees the risk before approving.

**To watch:** terminating TLS means the proxy sees the content of those requests: only for hosts named with paths or methods, logged as now, never for the rest.

