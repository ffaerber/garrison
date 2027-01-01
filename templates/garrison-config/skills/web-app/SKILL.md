---
name: web-app
description: The pattern web-app, how Garrison's web apps are built - a Go API and a Svelte front end in two repos, one stack, REST, live updates by server-sent events, migrations and end-to-end tests as the stack's jobs. Load it before making or changing a web app with people's data (a shop, a todo list, a booking page, a dashboard), or before writing its code.
---

# The pattern web-app

Every web app in Garrison is built the same way, so that any agent or person who knows one knows them all. Use it for an app people sign in to and change data in. Not for a static page or a page agents keep current (the templates `news`, `topic`), and not for a job without pages (a routine).

## The parts

| Part | Repo | Template | What it is |
| --- | --- | --- | --- |
| The API | `api` | `go-api` | Go, the standard library's `net/http` and Postgres (pgx). JSON, described in `openapi.yaml`. Migrations in `migrations/`, end-to-end tests in `e2e/`. |
| The front end | `web` | `svelte-web` | Svelte 5 and Vite, static files served by nginx. Calls only the API, at the address the stack gives it: no tokens, no CORS code. |
| The stack | `<unit>/config`, `stacks/web.yaml` | in the API's README | Both, the database, the jobs and the environments. |

Nothing has the unit's own name: the unit todo has `todo/web` and `todo/api`. A second app of this kind in the unit puts its word before both: `shop-web`, `shop-api`.

Each template's README says what its files do and what to keep: read it before changing the repo.

## How they talk

- **REST, JSON.** Resources are nouns in the plural: `GET /items`, `POST /items`, `GET /items/{id}`, `PUT /items/{id}`, `DELETE /items/{id}`. Answers are JSON objects (a list is `{"items": [...]}`, never a bare array, so it can grow). Every error is `{"error": "<a sentence a person can read>"}` with its status code: 400 for what was sent wrong, 401 not signed in, 403 not allowed, 404 not there, 409 a conflict.
- **The contract is `openapi.yaml`.** A route is added to `openapi.yaml`, `Routes` in `main.go` and a test in `e2e/` in the same change. The front end calls only what it lists.
- **Two addresses, one app.** The page is `web.<unit>.<domain>` (and `<unit>.<domain>`), the API `api.<unit>.<domain>`. Garrison lets the browser call the API from the app's own page, with the person's sign-in, and from no other page. The page gets the API's address from the stack (`API_URL: "{{url:api}}"`), the API the page's (`PAGE_ORIGINS: "{{origins}}"`): neither is written into the code, so one image works in main, dev and every preview.
- **Who it is.** The sign-in in front of the app passes the person's name to the API (`signedIn`); data belongs to people by that name. Nothing else identifies anyone: no accounts or passwords of the app's own. Someone who came by a share link is a guest, `guest-<random>` in the same header, always the same one in their browser, with a name to show in `X-Garrison-Guest`: an app written for signed-in people works for guests, and gives no rights by a name.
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

- **Several people at once:** an app that people use together (a game, a shared list, a chat) is tried with play before it is done, and before anyone gets a link to it: the sentry or the operator has two players or more use it at the same time, each a guest of their own, sees that what one does is on the others' screens within a second, and shows the film.

## Running it

- **Environments are branches** of the API's repo (the stack's `source`): `main` at `https://<unit>.<domain>`, `dev` at `https://dev-web.<unit>.<domain>` with its API at `https://dev-api.<unit>.<domain>`, a pull request as a preview. The front end's image is its repo's commit on the same branch (`{{commit:web}}`), else its main. A push to either repo deploys again.
- **The API** has `public: api` (its own address), `health: /health` (2xx only while its database answers; the front end's is `/healthz`), and `replicas: 2` once people use it, so a deploy or a crash of one copy is not noticed.
- **Both environments `private: unit`,** behind the sign-in, for the unit's people; `private: true` when everyone with an account in Garrison should use it. A page for the public leaves `private` out of its environment (`main: {}`), which opens the API's address with it: the API then refuses whatever needs a person. An admin always merges that change.
- **Logs** go to stdout, one line per event worth knowing (a request that failed, a job's result), never personal data or secrets. Loki keeps them; Grafana's Stack and Logs dashboards show them by stack and service, and Traffic shows the requests and errors Traefik counts by route. A dashboard of the app's own is a `dashboards/<app>.json` in the API's repo, which Garrison puts in the unit's Grafana folder.

## Building one, in order

1. Ask once for what is missing: the unit, what people do in it (the resources, who sees what).
2. `create_repo` `api` from `go-api`, and `web` from `svelte-web`.
3. Propose the stack from the API's README as `stacks/web.yaml` in the unit's config.
4. The coder writes the API: a migration per table, the routes in `openapi.yaml`, `main.go` and `e2e/`, events after each change. Then the front end: its pages on those routes, live.
5. Where the stack has `dev`, merge there first: the jobs run the migrations and the end-to-end tests in it. Then `main`.
