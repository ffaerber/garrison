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
| Metadata | An embedded database (bbolt), `/data/git/garrison.db`, on the same dataset as the repos, so one snapshot holds both as they were together, and the server needs no Postgres to start: people and agents' accounts, units and their teams, tokens, repos, branch rules, pull requests, reviews, comments, commit statuses, builds |
| API | Its own, made for Garrison (below), with a typed Go client (`gitserver.Client`) that every part of the control plane uses. Nothing of Gitea's API is kept |
| Events | After every push, pull request, review, status and build the server records the event in the feed itself and wakes the deployer and the gateway through a stream they hold open (`GET /v1/events`): no webhooks to register, sign or allow |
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

## Its API

JSON over HTTP at `/v1`, for the control plane's parts only: the API (`api.<domain>`) is what the app and people use, and it calls this one. A caller is the platform's service account, acting as a person or an agent (`As: <name>`), whose rights the server checks; or a build, with its build token.

- Accounts: `PUT /v1/accounts/{name}` (made at a person's first sign-in, or an agent's, a unit's build account), `GET /v1/accounts/{name}`, `DELETE`; `POST /v1/accounts/{name}/tokens`, `GET`, `DELETE /v1/tokens/{id}`.
- Units: `PUT /v1/units/{unit}` with its admins and members (from `members.yaml`, which the gateway applies in one call: no teams to keep in step), `GET /v1/units`, `GET /v1/units/{unit}`, `DELETE`.
- Repos: `PUT /v1/repos/{unit}/{repo}` (private, description, branch rules), `GET`, `DELETE`, `POST .../move` (to another unit), `GET /v1/units/{unit}/repos`.
- Files: `GET /v1/repos/{unit}/{repo}/files/{path}?ref=` (a file, or a folder's entries), `GET .../tree?ref=` (every path), `POST .../commits` (several files changed, added or removed in one commit, on a new or existing branch, or a patch applied), `GET .../commits?ref=&path=`, `GET .../branches`, `POST`/`DELETE .../branches/{name}`, `GET .../compare/{base}...{head}`, `POST .../tags`.
- Changes (pull requests): `POST /v1/repos/{unit}/{repo}/changes`, `GET .../changes?state=&head=`, `GET .../changes/{n}` (with its checks, approvals, whether it can merge and why not), `GET .../changes/{n}/diff`, `PATCH .../changes/{n}` (title, text, close), `POST .../changes/{n}/reviews` (approve, ask for changes, comment), `POST .../changes/{n}/comments`, `POST .../changes/{n}/merge`.
- Checks: `POST /v1/repos/{unit}/{repo}/checks/{sha}` (a commit's status, such as `garrison/approval` or `build`), `GET`.
- Builds: `GET /v1/repos/{unit}/{repo}/builds`, `GET /v1/builds/{id}`, `GET /v1/builds/{id}/log`.
- Mirrors: `PUT /v1/repos/{unit}/{repo}/mirrors` (copies pushed elsewhere after every push, e.g. to GitHub).
- Events: `GET /v1/events` (a stream: pushes, branches, changes, reviews, merges, checks, builds).
- Registry: `GET /registry/token` (Docker's token auth, for the registry at `/v2/`).

Left out: issues, wikis, projects, stars, forks, releases, OAuth applications, web pages.

## Install

1. The registry and the Git server need no build: the installer builds the control plane's image on the machine with BuildKit (already there for pipelines) and pushes it to the new registry, where Gitea Actions built it before.
2. Bootstrap order: platform, openebs, postgres, traefik, keycloak, sso, `registry`, `git`, `runner`; then the deployer, which takes over as before.
3. The stacks `garrison/gitea` and the act_runners go.

## Tests

- Go tests for every endpoint and rule: branch rules, approvals by members of the approving team at the time, merges and conflicts, tokens and Sudo, transfers, the registry's token scopes, build steps.
- `test/e2e/lib.sh`'s `gitea_api` becomes `git_api` on the new API; every scenario's calls move to it.
- `test/ui/lib.py` signs people in to the app only; what they did on Gitea's pages (a new unit, merging, approving, making a branch) they do in the app.
- AGENTS.md's Gitea traps go with Gitea.

## Steps on the branch

1. This design; the store; the server with accounts, units, tokens, repos, Git over HTTPS and branch rules; Go tests.
2. Files, commits, changes, reviews, checks, merges, comments, the event stream; `gitserver.Client`; Go tests.
3. The registry and its token auth; `garrison runner` and `.garrison/build.yaml`; the templates moved.
4. The app's pages: pull requests, builds, tokens.
5. The control plane moved to `gitserver.Client`, package by package; the installer and the stacks; Gitea removed.
6. The scenarios and the browser tests moved; the full tier green; docs (spec, status, kubernetes, scenarios, AGENTS.md) in step.
