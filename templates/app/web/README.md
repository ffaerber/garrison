# {{repo}}

A web app of the unit {{unit}}, in Go, started from Garrison's template `web`: so far a page that greets whoever signed in. What it does is for the unit's people and agents to write.

What the template gives, and what to keep:

- **The sign-in.** The app runs behind the installation's sign-in (Keycloak, through the login proxy in front of private environments), which tells it who signed in, in the header `X-Auth-Request-Preferred-Username`. `signedIn` in `main.go` serves only such requests, and believes the header only with the environment's ingress key (`GARRISON_INGRESS_KEY`, which Traefik sends as `X-Garrison-Ingress`): another app that calls this one directly, past the sign-in, is refused. Wrap every route a person uses in `signedIn`; only `/healthz` answers without one.
- **Changes from this site only.** `sameOrigin` refuses requests that change something (not GET) sent from another site.
- **Postgres,** when the stack gives the app a database: `App.DB` (`db.go`), nil without one. Create the app's tables at start (`CREATE TABLE IF NOT EXISTS`); `/healthz` fails while the database does not answer.
- **Tests,** `main_test.go`, run with `go vet` by the pipeline before every image (`Dockerfile`, `.garrison/build.yaml`): a failing test means no image, and the last good commit keeps running. Write tests for what you add. The image is built from `*.go` and `page.html`; another file the app needs is added to the Dockerfile's `COPY`.
- **Go modules:** `github.com/jackc/pgx/v5` and the standard library are there (`go.mod`, `go.sum`); a new module needs its lines in `go.sum` too, or the build fails.

How it runs is not in this repo: a stack in the repo `{{unit}}/config` names this repo as its source. As the page of the unit it is `stacks/web.yaml`, which runs `main` at `https://{{unit}}.<domain>` (and `https://web.{{unit}}.<domain>`) and a branch `dev` at `https://dev-web.{{unit}}.<domain>`; another app's file is named for what it is, `stacks/<name>.yaml`, at `https://<name>.{{unit}}.<domain>`; once the commit's image exists. Each environment has its own database on its own ZFS dataset, and its own generated password.

```yaml
source: {{repo}}
entrypoint: web

services:
  web:
    image: "{{registry}}/{{unit}}/{{repo}}:{{commit}}"
    port: 8080
    health: /healthz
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
      data: { dataset: {{repo}}-db, size: 2Gi, path: /var/lib/postgresql }
    secrets: [db-password]
    resources: { memory: 256Mi }

environments:
  main: { private: unit }   # behind the sign-in, for the unit's people; true: for everyone with an account
  dev: { private: unit }
```
