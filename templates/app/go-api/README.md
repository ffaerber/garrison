# {{repo}}

The back end of a web app of the unit {{unit}}, in Go, started from Garrison's template `go-api`, after the pattern **web-app**: a JSON API below `/api`, its front end in a repo of its own (template `svelte-web`), both on one hostname. What it does is for the unit's people and agents to write.

What the template gives, and what to keep:

- **The contract, `openapi.yaml`.** Every route of `Routes` in `main.go` is in it, and every route in it has a test in `e2e/`. Change the three together. Errors are always `{"error": "..."}` (`problem`).
- **The sign-in.** The API runs behind the installation's sign-in, which tells it who signed in, in the header `X-Auth-Request-Preferred-Username`. `signedIn` serves only such requests, and believes the header only with the environment's ingress key (`GARRISON_INGRESS_KEY`), so another app that calls this one directly is refused. Wrap every route a person uses in `signedIn`; only `/api/health` answers without one. `sameOrigin` refuses changes sent from other sites.
- **Live updates, `/api/events`.** Server-sent events: `hello` first, then one event per change. After a change, call `a.Events.Publish(ctx, "item-changed", map[string]any{"id": id})`: the name says what changed and the data which (ids, not whole records), and the front end fetches it again. Events travel through Postgres (LISTEN/NOTIFY), so every replica passes on every event.
- **Postgres,** when the stack gives the API a database: `App.DB` (`db.go`). The schema is in `migrations/`, one file per change, `0002_<what>.sql` after `0001_start.sql`, applied in order, each once, by `app migrate`, which the stack runs before each deploy. A file once deployed is never edited. Write each so that the version before still runs on the new schema: add a column, then use it; stop using one, then drop it in a later change.
- **Tests,** two kinds:
  - `main_test.go`, run with `go vet` by the pipeline before every image (`Dockerfile`, `.garrison/build.yaml`): a failing test means no image, and the last good commit keeps running.
  - `e2e/`, the end-to-end tests: from outside, over HTTP, against `BASE_URL`. They are built into the image as `/usr/local/bin/e2e`, and the stack runs them after each deploy, in each environment (main, dev, a preview); a failure shows in the unit's feed with its log.
- **Go modules:** `github.com/jackc/pgx/v5` and the standard library are there (`go.mod`, `go.sum`); a new module needs its lines in `go.sum` too, or the build fails.

## On a laptop

```
export LOCAL_DB_PASSWORD=local
docker compose up --build -d api     # http://localhost:8080/api/health; API_PORT=18080 if 8080 is taken
docker compose run --rm e2e          # the end-to-end tests
docker compose down -v
```

The front end's repo has a `compose.yaml` that runs both together.

## In Garrison

How it runs is not in this repo: a stack in `{{unit}}/config` names this repo as its `source`, so its branches are the environments: `stacks/<app>.yaml` runs `main` at `https://<app>.<domain>` and `dev` at `https://dev-<app>.<domain>`. The front end's image is the front end repo's commit on the same branch (`{{commit:<app>-web}}`, else its main), so a push to either repo deploys the environment again. Each environment has its own database on its own ZFS dataset, and its own generated password.

```yaml
source: {{repo}}
entrypoint: web

services:
  web:
    image: "{{registry}}/{{unit}}/<app>-web:{{commit:<app>-web}}"
    port: 8080
    health: /healthz
    resources: { memory: 64Mi }

  api:
    image: "{{registry}}/{{unit}}/{{repo}}:{{commit}}"
    port: 8080
    path: /api              # the hostname's /api goes here, the rest to web
    health: /api/health
    replicas: 2
    env:
      DATABASE_HOST: db
      DATABASE_NAME: app
      DATABASE_USER: app
      DATABASE_PASSWORD_FILE: /run/secrets/db-password
    secrets: [db-password]
    resources: { memory: 128Mi }

  db:
    image: postgres:19-alpine
    env:
      POSTGRES_DB: app
      POSTGRES_USER: app
      POSTGRES_PASSWORD_FILE: /run/secrets/db-password
    volumes:
      data: { dataset: <app>-db, size: 2Gi, path: /var/lib/postgresql }
    secrets: [db-password]
    resources: { memory: 256Mi }

jobs:
  schema:                   # before the new version starts: a failure stops the deploy
    service: api
    command: [/usr/local/bin/app, migrate]
  e2e:                      # once it is up: a failure is told in the feed
    service: api
    command: [/usr/local/bin/e2e, -test.v]
    env: { BASE_URL: "http://api:8080" }
    when: after
    timeout: 5m

environments:
  main: { private: true }   # behind the sign-in: the API needs to know who you are
  dev: { private: true }
```
