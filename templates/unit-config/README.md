# config

What this unit is: who belongs to it, its apps, and what Garrison's agents may do here. Every change goes by pull request and needs the approval of an admin who did not write it.

- `members.yaml`: its admins and members.
- `stacks/<name>.yaml`: its apps, one per file, each deployed at `https://<name>.<unit>.<domain>`: the unit is in every app's address.
- `restores/<name>.yaml`: bringing an app's data back from a snapshot.
- `moves/<name>.yaml`: moving an app's environment, with its data, to another machine (`stack`, `environment`, `to`).

## Media

The unit's media library is the share `media`: a folder of pictures, videos and other files its people and agents share. It exists once a stack mounts it. Then the agents see it at `/data/media` in this unit's channel and routines, and `@designer` makes pictures, videos and short videos into it. This file browser, `stacks/filebrowser.yaml`, shows it at `https://filebrowser.<unit>.<domain>`: this unit's people (`{{members}}`, from `members.yaml`) look, download, upload, rename and delete. With `private: true` everyone else with an account looks and downloads too, and changes nothing.

```yaml
entrypoint: web
services:
  web:
    image: "{{registry}}/garrison/files:current"
    port: 8080
    env:
      GARRISON_WRITERS: "{{members}}"
    volumes:
      library: { share: media, path: /srv }
      data: { dataset: database, size: 1Gi, path: /database }
    resources: { memory: 128Mi }
environments:
  main: { private: unit }   # for this unit's people; true: for everyone with an account
```

An app's name is its file's name, for what it is (`filebrowser`, `shop`), never the unit's own. The page people see is `web`, which answers at `https://<unit>.<domain>` too. An app's address and its data carry its unit: `https://filebrowser.<unit>.<domain>`, `garrison/ns/<unit>/stacks/filebrowser/filebrowser.<unit>.database`, so that every unit has its own. A domain of the unit's own, for an app or the whole unit, is an entry of `domains.yaml` (`domains: [{ domain: freshdry.example, app: shop }]`); the Apps page lists the DNS records it needs. The data here are the file browser's own database (its users and settings), never the media, which is the unit's share.

## Agents

The agents are Garrison's, defined in `garrison/config`; each works in every unit. Mention one by its name in this unit's channel, e.g. `@operator`, and it works here, with your rights. A unit has no agents of its own, but it may give them more:

`grants.yaml`: rights of an agent's own, here, each for some of this unit's people:

```yaml
- agent: operator
  repo: web
  branch: dev
  level: autonomous     # propose, merge or autonomous (merge into a branch that deploys)
  for: members          # admins, members or everyone (propose only)
  checks: [ci]          # commit statuses that must pass before it merges
  unattended: true      # routines may use it too
```

`routines.yaml`: work an agent does here by itself, for an `owner` of this unit, with a `task`; its answer goes to this unit's channel:

```yaml
- agent: operator
  name: morning
  schedule: "30 6 * * mon-fri"      # cron, in Garrison's time zone; or every: 6h,
  owner: alice                      # on_push: {repo: web, branch: main}, on_alert: {alertname: ServiceFailing},
                                    # on_release: {unit: todo, repo: app}, on_check: {repo: config},
                                    # on_event: {kind: deploy} (a failed deploy; or move, copy, migration)
  task: Look at the apps' logs of the night and tell us what failed.
```

A routine with `on_release: {unit: todo, repo: app}` runs on each new release of that repo (a new tag in the Git server), with its notes; another unit's releases only while that unit publishes them here.

A routine with `on_check: {repo: config}` runs when the approval check starts failing on a pull request of this config, with the pull requests it fails on. The check writes in each what it refuses, in full, with the ways out where there are some (data on two machines: move the app first, or leave the share out). The routine gets that, and its answer goes to this unit's channel. For example, the operator explains it and offers the fixes:

```yaml
- agent: operator
  name: failed-checks
  on_check: { repo: config }
  owner: alice
  task: Explain to the pull request's author what the check refuses, in plain words, and offer its ways out as next steps (suggest). Propose a fix only when they choose one.
```

`publishes.yaml`: what other units may use of this one. Its admins decide what leaves the unit:

```yaml
- releases: app        # the releases of the repo app
  to: [site]           # may start routines of these units (on_release)
- share: media         # this unit's share media
  to: [cinema]         # may mount it, read-only; ["*"]: every unit
  write: false         # true: they may write to it too
```

A stack of another unit mounts a share published to it as `<unit>/<share>`, read-only unless `write: true` says otherwise: `films: { share: todo/media, readonly: true, path: /media }`. It runs on the share's machine. Taken back here, it is unmounted there at the next deploy.

An agent with grants or routines here acts with an account of its own, `agent-<unit>-<agent>`, which writes only to the repos its grants name.

`mirrors.yaml`: copies of this unit's repos elsewhere, e.g. on GitHub, pushed after every push. Garrison's Git server stays the master: a commit made only on the copy is lost at the next push. The token is a secret of this unit, set on the dashboard's Secrets page, with write access to that one repo:

```yaml
mirrors:
  - repo: app
    to: https://github.com/<owner>/todo-app.git
    token: github-todo     # the secret
    every: 8h              # besides after each push
```

`apikeys.yaml`: which agent may call a service with one of this unit's API keys, set on the Secrets page as `apikey-<name>`; the agent calls `http://<name>.key.garrison/<path>` and never sees the key:

```yaml
- key: github
  agent: coder
  for: members          # admins, members or everyone
  methods: [GET]        # GET and HEAD if none
  paths: [/repos/<owner>/**]
```

`logins.yaml`: which agent may sign in to a web site with one of this unit's site logins, for whose requests. An admin adds the login itself (site, username, password) on the dashboard's Secrets page, as `login-<name>`; Garrison's browser types it into that site's own pages only, and the agent never sees the password:

```yaml
- login: shop           # the secret login-shop
  agent: scout
  for: members          # admins, members or everyone
  unattended: true      # routines may use it too
```
