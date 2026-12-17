# Garrison's own Git server

Status: design, being built on the branch `feature/own-git`. It replaces Gitea, its Actions runners and its container registry in one switch: nothing of it is merged until every scenario passes without Gitea.

Why: Gitea was the source of most traps in AGENTS.md (teams that miss new repos, branch rules rewritten at every sync, merges refused for a while after an approval, approvals that do not count, merges scheduled that never happen), and its upgrades break what Garrison relies on (Gitea 28 stopped delivering webhooks to the cluster's own services). Garrison uses a small part of a forge: repos, branches, pull requests, approvals, merges, commit statuses, and builds of a Dockerfile. It now owns that part.

## What it is

One more role of the control plane's binary, `garrison git`, at `https://git.<domain>/` and, in the cluster, `git.garrison.svc.cluster.local:3000`.

| Part | How |
| --- | --- |
| Repositories | Bare Git repos, `/data/git/<unit>/<repo>.git`, on a ZFS dataset (`garrison/git`) with Sanoid's snapshots, as Gitea's data was |
| Git over HTTPS | Smart HTTP through `git http-backend`. People use a personal token, made in the app (Account, Tokens); agents and the platform their accounts' tokens. No SSH |
| Branch rules | Checked by the server itself, in Go, before it accepts a push (a pre-receive step): who may push to a protected branch, and that `main` of a protected repo changes only by a merge |
| Metadata | Postgres, database `garrison`, schema `git`: users, units (organisations), teams and their members and repos, tokens, repos, branch rules, pull requests, reviews, comments, commit statuses, webhooks, builds |
| API | The subset of Gitea's API `/api/v1` that Garrison calls, with the same paths and JSON (below), so the control plane and the tests change little. Behaviour is Garrison's own and is tested in Go |
| Events | After every push, pull request, review, status and build the server calls the webhooks registered (the deployer's, the gateway's) with the same payloads and signature as before; no host list to configure, since the server is Garrison's |
| Merges | `git merge-tree --write-tree` makes the merge commit without a work tree; a pull request is mergeable when it has no conflict, its approvals are enough and its required checks passed. The merge happens at once, or is refused with why: there is no "please try again later" and no scheduled merge |
| Builds | `.garrison/build.yaml` in a repo (below), run by `garrison runner` |
| Images | A registry of its own (`distribution`, `registry:3`), at `git.<domain>/v2/` as Gitea's was, so image names stay `git.<domain>/<unit>/<repo>:<tag>`. It trusts tokens that the Git server issues (Docker's token auth), with the same rights: a unit's build account pushes that unit's images |
| Pages | None of its own. The app (`app.<domain>`) shows pull requests: the list, one with its diff, its checks and comments, and the buttons approve, merge and close; builds with their logs; personal tokens |

People sign in only to the app, through Keycloak. The Git server knows a person by their Keycloak username; their account is made at their first visit, as Gitea's was.

## Builds: `.garrison/build.yaml`

```yaml
# Runs on every push to a branch that matches.
on:
  push:
    branches: ["**"]
steps:
  - name: Test, build and push
    image: moby/buildkit:v0.35.2
    run: |
      set -eu
      ...
```

- Steps run one after another, each in a container of its image, as `sh -c` of `run`, in a shared work folder `/work`, on the builds network (where BuildKit and the Git server are, nothing else of the platform). The runner reaches Docker only through the guard, as the Actions runners did.
- Each step gets `GARRISON_TOKEN` (the build's token: read this repo), `REPO`, `SHA`, `BRANCH`, `REGISTRY`, `REGISTRY_CA`, and the unit's build account as `REGISTRY_USER`, `REGISTRY_TOKEN`.
- A build is a commit status `build` of its commit (pending, success, failure), an event in the feed, and a log the app shows.
- Two runners as before: one for `garrison`'s repos (it may build the platform's images), one for every other unit's.
- The app templates' `.gitea/workflows/pipeline.yaml` becomes `.garrison/build.yaml` with the same script.

## The API it answers

Paths as Gitea's, below `/api/v1`. Everything else answers 404.

- Users and admin: `GET/POST/PATCH/DELETE /admin/users`, `GET /users/{name}`, `POST /users/{name}/tokens`, `GET /admin/orgs`; the header `Sudo: <user>` from the platform's admin account.
- Units: `GET/POST /orgs`, `GET /orgs/{org}`, `GET /orgs/{org}/repos`, `/orgs/{org}/teams`, `/teams/{id}/members`, `/teams/{id}/repos`, `/orgs/{org}/hooks`.
- Repos: `GET/POST/PATCH/DELETE /repos/{o}/{r}`, `POST /repos/{o}/{r}/transfer`, `/branches`, `/branch_protections`, `/commits`, `/commits/{ref}/status`, `/statuses/{sha}`, `/compare/{a}...{b}`, `/contents/{path}` (read, create, update, delete in one commit), `/raw/{path}`, `/git/trees/{ref}`, `/diffpatch`, `/tags`, `/push_mirrors`, `/releases/latest`.
- Pull requests: `/pulls` (list, open), `/pulls/{n}` (read, edit, close), `/pulls/{n}.diff`, `/pulls/{n}/files`, `/pulls/{n}/reviews`, `/pulls/{n}/merge`, `/issues/{n}/comments` (a pull request's comments).
- Builds: `/repos/{o}/{r}/builds`, `/builds/{id}`, `/builds/{id}/log`.
- Registry: `GET /v2/token` (Docker's token auth).

Left out: issues, wikis, projects, stars, forks, releases beyond the latest's tag, OAuth applications, Gitea's own web pages.

## Install

1. The registry and the Git server need no build: the installer builds the control plane's image on the machine with BuildKit (already there for pipelines) and pushes it to the new registry, where Gitea Actions built it before.
2. Bootstrap order: platform, openebs, postgres, traefik, keycloak, sso, `registry`, `git`, `runner`; then the deployer, which takes over as before.
3. The stacks `garrison/gitea` and the act_runners go.

## Tests

- Go tests for every endpoint and rule: branch rules, approvals by members of the approving team at the time, merges and conflicts, tokens and Sudo, transfers, the registry's token scopes, build steps.
- `test/e2e/lib.sh` keeps `gitea_api` (renamed `git_api`): the paths are the same.
- `test/ui/lib.py` signs people in to the app only; what they did on Gitea's pages (a new unit, merging, approving, making a branch) they do in the app.
- AGENTS.md's Gitea traps go with Gitea.

## Steps on the branch

1. This design; the schema; the server with repos, users, units, teams, tokens, Git over HTTPS and branch rules; Go tests.
2. Pull requests, reviews, statuses, merges, comments, contents and webhooks; Go tests against the calls the control plane makes.
3. The registry and its token auth; `garrison runner` and `.garrison/build.yaml`; the templates moved.
4. The app's pages: pull requests, builds, tokens.
5. The installer and the stacks; the control plane pointed at `git`; Gitea removed.
6. The scenarios and the browser tests moved; the full tier green; docs (spec, status, kubernetes, scenarios, AGENTS.md) in step.
