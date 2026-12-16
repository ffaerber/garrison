# {{repo}}

A small todo app on Postgres, of the unit {{unit}}. Everyone has a list of their own, and may make lists to share with others, by the name they sign in with or by an invite link; everyone on a list may add, tick and delete its todos, and only its owner shares it, removes people, renames or deletes it. Every change shows at once on the pages of everyone on the list: the app stores it in Postgres, which tells every replica of the app (`NOTIFY`/`LISTEN`), and the app pushes it to the open pages as a server-sent event (`/events`). People sign in with Garrison's sign-in (Keycloak, through the login proxy in front of private environments), which tells the app who they are. A request without a signed-in person is refused; only `/healthz` answers without one. Who signed in is believed only with the environment's ingress key (`GARRISON_INGRESS_KEY`, which Traefik sends as `X-Garrison-Ingress`): another app that calls this one directly, past the sign-in, is refused.

- `main.go`, `store.go`, `page.html`: the app. It shows who added each todo of a shared list, as the installation's sign-in reports it. The page works without JavaScript; with it, forms are sent in the background and only the parts of the page that changed are read again, so what someone is typing stays.
- The API: `GET/POST /api/todos` (`?list=N`, or `"list": N`; without, a person's own), `POST /api/todos/{id}/toggle`, `DELETE /api/todos/{id}`, `GET/POST /api/lists`, `POST /api/lists/{id}/members` (`{"name": "bob"}`), `DELETE /api/lists/{id}/members/{name}`; `GET /events`, the stream of changes.
- `main_test.go`: its tests, run in the Dockerfile's test stage.
- `Dockerfile`: its image: tests first, then the build, with Go's caches kept between builds.
- `.gitea/workflows/pipeline.yaml`: on every push, one BuildKit build that tests, builds and pushes `{{registry}}/{{unit}}/{{repo}}:<commit>`, with its layer cache kept in Gitea's registry as `:buildcache`.

A failing test stops the pipeline, so no image is built and the app keeps running at its last good commit.

## Running it

How it runs is not in this repo: a stack in the repo `{{unit}}/config` names this repo as its source. Its file name is its hostname: `stacks/todo.yaml` runs `main` at `https://todo.<domain>` and a branch `dev` at `https://dev-todo.<domain>`, once the commit's image exists. Each environment has its own database on its own ZFS dataset, and its own generated password.

```yaml
source: {{repo}}
entrypoint: web

services:
  web:
    image: "{{registry}}/{{unit}}/{{repo}}:{{commit}}"
    port: 8080
    env:
      DATABASE_HOST: db
      DATABASE_NAME: todo
      DATABASE_USER: todo
      DATABASE_PASSWORD_FILE: /run/secrets/db-password
    secrets: [db-password]
    resources: { memory: 128Mi }

  db:
    image: postgres:17-alpine
    env:
      POSTGRES_DB: todo
      POSTGRES_USER: todo
      POSTGRES_PASSWORD_FILE: /run/secrets/db-password
    volumes:
      data: { dataset: todo-db, size: 2Gi, path: /var/lib/postgresql/data }
    secrets: [db-password]
    resources: { memory: 256Mi }

environments:
  main: { private: true }   # behind the sign-in: the app needs to know who you are
  dev: { private: true }
```
