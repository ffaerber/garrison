# Garrison's own Git server

Status: built on the branch `feature/own-git`, where it has replaced Gitea, its Actions runners and its container registry in one switch; it is merged once every scenario passes on it.

Why: Gitea, which Garrison used before, was the source of most traps Garrison had found (teams that miss new repos, branch rules rewritten at every sync, merges refused for a while after an approval, approvals that do not count, merges scheduled that never happen), and its upgrades break what Garrison relies on (Gitea 28 stopped delivering webhooks to the cluster's own services). Garrison uses a small part of a forge: repos, branches, pull requests, approvals, merges, commit statuses, and builds of a Dockerfile. It now owns that part.

## What it is

One more role of the control plane's binary, `garrison git`, at `https://git.garrison.<domain>/` and, in the cluster, `git.garrison.svc.cluster.local:3000`.

| Part | How |
| --- | --- |
| Repositories | Bare Git repos, `/data/git/<unit>/<repo>.git`, on a ZFS dataset (`garrison/system/git`, with a reservation) with Sanoid's snapshots |
| Git over HTTPS | Smart HTTP through `git http-backend`. People use a personal token, made in the app (People, "Your tokens for git": shown once; git asks for the username and the token); agents and the platform their accounts' tokens. No SSH |
| Branch rules | Checked by the server itself, in Go, before it accepts a push (a pre-receive step): who may push to a protected branch, and that `main` of a protected repo changes only by a merge. Only the first commit of an empty repo goes straight to `main`, from anyone who may write the repo |
| Metadata | An embedded database (bbolt), `/data/git/garrison.db`, on the same dataset as the repos, so one snapshot holds both as they were together, and the server needs no Postgres to start: people and agents' accounts, units and their teams, tokens, repos, branch rules, pull requests, reviews, comments, commit statuses, builds |
| API | Its own, made for Garrison (below), with a typed Go client (`gitserver.Client`) that every part of the control plane uses. It is not Gitea's API, nor GitHub's |
| Events | After every push, pull request, review, status and build the server records the event in the feed itself and wakes the deployer and the gateway through a stream of Server-Sent Events they hold open (`GET /v1/events`, resumed from `Last-Event-ID`): no webhooks to register, sign or allow |
| Merges | `git merge-tree --write-tree` makes the merge commit without a work tree; a pull request is mergeable when it has no conflict, its approvals are enough, its required checks passed and its files did (`garrison/files`, below). The merge happens at once, or is refused with why: there is no "please try again later" and no scheduled merge |
| Builds | `.garrison/build.yaml` in a repo (below), run by `garrison runner` |
| Images | A registry of its own (`distribution`, `registry:3`), at `git.garrison.<domain>/v2/`, so image names are `git.garrison.<domain>/<unit>/<repo>:<tag>`. It trusts tokens that the Git server issues (Docker's token auth), with the same rights: a unit's build account pushes that unit's images |
| Pages | None of its own: a browser opening one of its addresses is sent to the app (`app.garrison.<domain>`), to the change or unit it names. The app shows changes: the list, one with its diff, its checks and comments, and the buttons approve and merge; the builds of its head, each with a page of its steps and log (`/b/<unit>/<repo>/<id>`, where the Git server's build links lead); a person's tokens for git |

People sign in only to the app, through Keycloak. The Git server knows a person by their Keycloak username; the members sync makes their account within a minute of their first visit, which waits for it.

## main

`main` of every app repo changes only by a change whose build passed, in every unit: also of one person, and where the agents decide. So a push breaks nothing that runs. Where people decide and the unit has more than one person, another of them approves it too. The gateway keeps the rule on every repo (`protectApps`); a repo without a `.garrison/build.yaml`, or whose build does not want the files, has nothing to wait for.

Working on a clone, with a token of one's own (People, "Your tokens for git"):

```
git push origin HEAD:refs/for/main
```

The server puts the commits on a branch of their own, opens the change, and answers with its number and address. It merges the change by itself, in the pusher's name, as soon as the rule allows: at once where there is no build, after the build where there is one, after the approval where one is needed. If the build fails, nothing is merged: commit the repair on top and push again, which goes on the same change. A push to `main` itself is refused with this command in the answer.

- On the change's page, **Merge** during the build means the same, and **Do not merge it by itself** takes it back.
- A commit that someone else adds to the branch ends it: nobody has merged in their name what they have not seen.
- It is for people. Agents merge with their tool, by their grants and the unit's autonomy.
- Only the platform sets checks; nobody can say themselves that their build passed.
- The platform's own account still pushes to `main`: the installer fills repos by it. Garrison's own system repos (`garrison/*`) have no such rule yet: their builds push to `main`, and only root admins write there.
- **What comes from outside is read by an agent.** A change whose commits someone pushed with git, or a program of theirs did, merges itself only once the `reviewer` has read it (`garrison/review`, `control-plane/internal/agentapi/reviews.go`). If it finds something serious, such as a secret, a sign-in taken away or data lost, it says so in the unit's feed and in a comment, and the change waits until a person merges it or pushes a repair, which is read anew. A person's **Merge** counts without it. The reviewer only reads: a change may be written to mislead it, so it is a second look and no wall. Root admins switch it off in `garrison/config`; then nothing waits for it. What agents make, and what people do in the app, is not read again.
- Left alone: branches such as `dev`, which take pushes; and the first commit of an empty repo.

## A program of yours

A coding agent on your computer, or any other program outside Garrison, gets a token of its own instead of yours: People, "Your tokens for git", **only propose changes, for a program**, with the repos it is for and how long (a week to a year). With it the program

- clones and fetches those repos, and sees no other;
- proposes with `git push origin HEAD:refs/for/main`, and pushes nothing else: no branch, no tag;
- reads those repos' changes, checks and builds with their logs over the API (`https://git.garrison.<domain>/v1`), so it sees why a build failed and pushes a repair to the same change;
- cannot merge, approve, make another token, or reach the registry.

Its change shows whose it is and the program's name, its build runs, the reviewer reads it, and **a person merges it**: also when they said "merge it when it is green" and the program then adds commits. The token ends by itself, on its day or when its person leaves the unit, and can be deleted at any time. In a repo's instructions for such an agent (`AGENTS.md`), two lines are enough:

```
Propose your work with: git push origin HEAD:refs/for/main
Never push to another branch. A person reads and merges what you propose.
```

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

- Steps run one after another, each in a container of its image, as `sh -c` of `run`, in a shared work folder `/work`. A build is one pod in the namespace `garrison-builds`, its steps the pod's init containers and, last, its container; of the platform it reaches the Git server, BuildKit and Traefik (and so the registry), nothing else. The runners may start pods there and nowhere else, and an admission policy (`garrison/platform`) refuses one with privileges, the machine's folders, network or processes, or a token of the Kubernetes API.
- Each step gets `GARRISON_TOKEN` (the build's token: read this repo), `REPO`, `SHA`, `BRANCH`, `REGISTRY`, `REGISTRY_CA`, and the unit's build account as `REGISTRY_USER`, `REGISTRY_TOKEN`.
- A build is a check `build` of its commit (pending, success, failure), an event in the feed, and a page in the app with its steps and log. While it runs, the page follows it as Server-Sent Events (the API's `/v1/builds/{unit}/{repo}/{id}/stream`, from the Git server's): each piece of output as the runner sends it, its state and steps as they change, and its end. Nothing on the page is asked for again and again.
- Two runners: one for `garrison`'s repos (it may build the platform's images), one for every other unit's.
- The build file is read strictly: an unknown field, such as options a step might ask for its container, fails the build.

## Its API

JSON over HTTP at `/v1`, for the control plane's parts only: the API (`api.garrison.<domain>`) is what the app and people use, and it calls this one. A caller is the platform's service account, acting as a person or an agent (`As: <name>`), whose rights the server checks; or a build, with its build token.

- Accounts: `PUT /v1/accounts/{name}` (made at a person's first sign-in, or an agent's, a unit's build account), `GET /v1/accounts/{name}`, `DELETE`; `POST /v1/accounts/{name}/tokens`, `GET`, `DELETE /v1/tokens/{id}`.
- Units: `PUT /v1/units/{unit}` with its admins and members (from `members.yaml`, which the gateway applies in one call: no teams to keep in step), `GET /v1/units`, `GET /v1/units/{unit}`, `DELETE`.
- Repos: `PUT /v1/repos/{unit}/{repo}` (private, description, branch rules), `GET`, `DELETE`, `POST .../move` (to another unit), `GET /v1/units/{unit}/repos`.
- Files: `GET /v1/repos/{unit}/{repo}/files/{path}?ref=` (a file, or a folder's entries), `GET .../tree?ref=` (every path), `POST .../commits` (several files changed, added or removed in one commit, on a new or existing branch, or a patch applied), `GET .../commits?ref=&path=`, `GET .../branches`, `POST`/`DELETE .../branches/{name}`, `GET .../compare/{base}...{head}`, `POST .../tags` (with a message, an annotated tag: a release's notes), `GET .../tags`.
- Changes (pull requests): `POST /v1/repos/{unit}/{repo}/changes`, `GET .../changes?state=&head=`, `GET .../changes/{n}` (with its checks, approvals, whether it can merge and why not), `GET .../changes/{n}/diff`, `PATCH .../changes/{n}` (title, text, close), `POST .../changes/{n}/reviews` (approve, ask for changes, comment), `POST .../changes/{n}/comments`, `POST .../changes/{n}/merge`.
- Checks: `POST /v1/repos/{unit}/{repo}/checks/{sha}` (a commit's status, such as `garrison/approval` or `build`), `GET`.
- The check `garrison/files`, which the server itself posts on every pushed commit, of any repo: the YAML and JSON files the branch changed since it left `main` (on `main`, since its last commit) must parse, and Garrison's own files must be what their readers take (`internal/filecheck`): a unit's stacks, `autonomy.yaml`, `upkeep.yaml`, migrations, restores, moves and transfers, and not as `.yml`; a repo's `.garrison/build.yaml` and `.garrison/upkeep.yaml`; `dashboards/*.json`; an `openapi.yaml`; garrison's `storage/` files; the draft of a blueprint in `blueprint/` of a topic in the unit `research`. A template (a `.tmpl`, a `templates/` folder, a file with a line of `{{ }}`) is passed. A change whose head failed it is never merged, whatever its branch's rule; nobody else may set it. A failure is told in the unit's feed (`files-check`), so a broken push straight to `main` is seen too. The agents' tools check what they propose the same way, and `garrison validate [--repo UNIT/REPO] DIR` checks a folder. What needs the rest of the installation (the agents a grant names, where a stack runs) stays with the approval check of the unit's config.
- Builds: `GET /v1/repos/{unit}/{repo}/builds`, `GET /v1/builds/{id}`, `GET /v1/builds/{id}/log`, `GET /v1/builds/{id}/stream` (Server-Sent Events: `log` with the output as a JSON string and the log's length as its `id`, so `?from=` or `Last-Event-ID` resumes; `build` when its state or steps change; `end`).
- Mirrors: `PUT /v1/repos/{unit}/{repo}/mirrors` (copies pushed elsewhere after every push, e.g. to GitHub).
- Events: `GET /v1/events`, Server-Sent Events (`id:`, `event:` the kind, `data:` the event as JSON): pushes, branches, changes, reviews, merges, checks, builds. `?since=N` or `Last-Event-ID` resumes after an event the server still keeps (the last 1000); a listener too far behind is cut off and resumes the same way.
- Registry: `GET /registry/token` (Docker's token auth, for the registry at `/v2/`).

Left out: issues, wikis, projects, stars, forks, releases as objects of their own (a release is an annotated tag), OAuth applications, web pages.

## Install

1. The installer has BuildKit (`garrison/buildkit`, a pod) build the control plane's image and hands it to the machine's containerd (tag `bootstrap`), so the Git server, its registry and the platform's runner start without a build.
2. Bootstrap order: platform, openebs, postgres, traefik, keycloak, sso, then the stack `control-plane`'s bootstrap part (`git`, `registry`, `runner`); `installer/git.sh` makes the unit `garrison` with a repo per system stack and the account the cluster pulls images with.
3. Pushing `garrison/control-plane` starts its build, which pushes the images and sets their tag; the deployer then takes over.

## Tests

- Go tests for every endpoint and rule: branch rules, approvals by the unit's admins and members, merges and conflicts, tokens and acting as an account, moves, the registry's token scopes, build steps.
- `test/e2e/lib.sh`'s `git_api` calls the API with the platform's key, as a person where they act (`X-Garrison-As`); every scenario reads changes, checks and builds there.
- `test/ui/lib.py` signs people in to the app only: they approve and merge on its change page; what they do with git itself (a branch, a commit) goes to the API as them.
