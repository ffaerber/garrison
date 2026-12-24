---
name: web-app
description: The pattern web-app, how Garrison's web apps are built - a Go API and a Svelte front end in two repos, one stack, REST below /api, live updates by server-sent events, migrations and end-to-end tests as the stack's jobs. Load it before making or changing a web app with people's data (a shop, a todo list, a booking page, a dashboard), or before writing its code.
---

# The pattern web-app

Every web app in Garrison is built the same way, so that any agent or person who knows one knows them all. Use it for an app people sign in to and change data in. Not for a static page or a page agents keep current (the templates `news`, `topic`), and not for a job without pages (a routine).

## The parts

| Part | Repo | Template | What it is |
| --- | --- | --- | --- |
| The API | `<app>-api` | `go-api` | Go, the standard library's `net/http` and Postgres (pgx). JSON below `/api`, described in `openapi.yaml`. Migrations in `migrations/`, end-to-end tests in `e2e/`. |
| The front end | `<app>-web` | `svelte-web` | Svelte 5 and Vite, static files served by nginx. Calls only `/api`, on the same hostname: no CORS, no tokens. |
| The stack | `<unit>/config`, `stacks/<app>.yaml` | in the API's README | Both, the database, the jobs and the environments. Its file name is its hostname. |

Each template's README says what its files do and what to keep: read it before changing the repo.

## How they talk

- **REST, JSON.** Resources are nouns in the plural: `GET /api/items`, `POST /api/items`, `GET /api/items/{id}`, `PUT /api/items/{id}`, `DELETE /api/items/{id}`. Answers are JSON objects (a list is `{"items": [...]}`, never a bare array, so it can grow). Every error is `{"error": "<a sentence a person can read>"}` with its status code: 400 for what was sent wrong, 401 not signed in, 403 not allowed, 404 not there, 409 a conflict.
- **The contract is `openapi.yaml`.** A route is added to `openapi.yaml`, `Routes` in `main.go` and a test in `e2e/` in the same change. The front end calls only what it lists.
- **Who it is.** The sign-in in front of the app passes the person's name to the API (`signedIn`); data belongs to people by that name. Nothing else identifies anyone: no accounts or passwords of the app's own.
- **Live updates by server-sent events.** After a change the API publishes an event (`a.Events.Publish(ctx, "item-changed", {"id": ...})`): what changed and which, ids only. The front end listens (`live` in `src/lib/live.js`) and fetches again what an event names, and everything on `hello`, which comes again after a reconnect. No polling, no WebSockets. Events go through Postgres, so they reach every replica's listeners.
- **Who is told.** Publish to the people the change concerns. An event's data names the resource, and the API checks on the fetch that the person may see it; an event never carries data the listener may not see.

## Data

- **Postgres, one database per environment,** on its own ZFS dataset. Garrison snapshots it before every deploy, so a bad migration can be undone by a restore (`restores/` in the unit's config, which a person approves).
- **Migrations** are SQL files in `migrations/`, numbered, applied in order, each once, by the stack's job `schema` before the new version starts. A failing migration stops the deploy, and the version before keeps running. Never edit a file that was deployed; write the next one. Keep the version before working on the new schema: add, then use; stop using, then drop later.
- **One-off data changes** (fix rows, backfill a column, move data) are not code: they are a `run` step of a migration in the unit's config (`migrations/<name>.yaml`), which a person approves and which runs once, after a snapshot.

## Tests

- **Unit tests** in each repo run before every image: `go test` in the API, `npm run check` in the front end. A failing test means no image, and the last good version keeps running.
- **End-to-end tests** are the API's `e2e/`: over HTTP against `BASE_URL`, one or more per route of `openapi.yaml`, the error cases too. They are in the API's image, and the stack's job `e2e` runs them after every deploy, in every environment (main, dev, each preview). A failure goes to the unit's feed with its log.
- **On a laptop,** each repo's `compose.yaml` runs it; the front end's runs both, with a proxy in Traefik's place.

## Running it

- **Environments are branches** of the API's repo (the stack's `source`): `main` at `https://<app>.<domain>`, `dev` at `https://dev-<app>.<domain>`, a pull request as a preview. The front end's image is its repo's commit on the same branch (`{{commit:<app>-web}}`), else its main. A push to either repo deploys again.
- **The API** has `path: /api` (Traefik sends the hostname's `/api` to it, the rest to the front end), `health: /api/health` (2xx only while its database answers; the front end's is `/healthz`), and `replicas: 2` once people use it, so a deploy or a crash of one copy is not noticed.
- **Both environments `private: true`,** behind the sign-in. A page for the public is `public: true` on the front end only, and the API refuses what needs a person.
- **Logs** go to stdout, one line per event worth knowing (a request that failed, a job's result), never personal data or secrets. Loki keeps them; Grafana's Stack and Logs dashboards show them by stack and service, and Traffic shows the requests and errors Traefik counts by route. A dashboard of the app's own is a `dashboards/<app>.json` in the API's repo, which Garrison puts in the unit's Grafana folder.

## Building one, in order

1. Ask once for what is missing: the unit, the app's name, what people do in it (the resources, who sees what).
2. `create_repo` `<app>-api` from `go-api`, and `<app>-web` from `svelte-web`.
3. Propose the stack from the API's README as `stacks/<app>.yaml` in the unit's config, with the app's name in place of `<app>`.
4. The coder writes the API: a migration per table, the routes in `openapi.yaml`, `main.go` and `e2e/`, events after each change. Then the front end: its pages on those routes, live.
5. Where the stack has `dev`, merge there first: the jobs run the migrations and the end-to-end tests in it. Then `main`.
