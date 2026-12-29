# {{repo}}

The front end of a web app of the unit {{unit}}, in Svelte, started from Garrison's template `svelte-web`, after the pattern **web-app**: static pages served by nginx, on the app's API, which has an address of its own, `api.{{unit}}.<domain>`. The API is a repo of its own (template `go-api`), with the contract `openapi.yaml`. What the pages do is for the unit's people and agents to write.

What the template gives, and what to keep:

- **The API, `src/lib/api.js`:** `get`, `post`, `put`, `del` with the API's paths (`/items`), which return the answer's JSON and throw the API's `{"error": "..."}` as an Error. The sign-in in front of the app sends its cookie with every call: there is no token to handle, and no CORS to set up: Garrison lets this page, and no other, call the API. Its address comes from `/config.js`, which nginx fills in from `API_URL` in the stack: never write an address into the code. Call only routes the API's `openapi.yaml` lists.
- **Live, `src/lib/live.js`:** listens to the API's `/events`. On `hello` (the first event, and again after a reconnect) fetch what the page shows; on another event, fetch what it names. Pages stay current in every open browser without polling.
- **One page app:** `src/App.svelte`, Svelte 5 (`$state`, `$derived`, `onclick`). nginx (`nginx.conf.template`) answers every address that is no file with `index.html`; the page reads the address itself.
- **Tests,** `test/*.test.js`, run by `npm run check` (node's own test runner) before every image (`Dockerfile`, `.garrison/build.yaml`): a failing test means no image, and the last good commit keeps running. Keep logic in `src/lib/*.js`, where these tests reach it.
- **Packages:** `package.json` and `package-lock.json` change together (`npm install <package>`), or the build's `npm ci` fails.

## On a laptop

With the API's repo checked out beside this one:

```
npm ci && npm run dev                 # Vite, with /api passed to API_URL (http://localhost:8080)
```

or the whole app in containers, as Garrison runs it:

```
export API_DIR=../api LOCAL_DB_PASSWORD=local
docker compose up --build -d          # http://localhost:8000
docker compose down -v
```

## In Garrison

The stack is in the API's README: it names the API's repo as its `source`, and this repo's image as `{{registry}}/{{unit}}/{{repo}}:{{commit:{{repo}}}}`, its commit on the same branch, else on main. A push here deploys every environment whose branch it changed.
