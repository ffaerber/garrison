# App templates

What a new app repo can start with: `create_repo` with `template` writes one folder's files into the repo's main branch, as the person asking. `{{unit}}` and `{{repo}}` in them become the repo's; `{{registry}}` and `{{commit}}` stay, for the stack. A file stored as `NAME.tmpl` is written as `NAME`: Go files and `go.mod` are kept that way, so that Go does not take them for the control plane's code.

| Template | What it is |
| --- | --- |
| `storyboards/` | The stories of a channel's shorts, one file each (title, sources, narration, scenes). The chain `storyboards` writes them for a person to review; once merged, `@designer` makes each one's short. Its README has the routines. |
| `channel/` | The public page of a unit's channel: every short `@designer` made in its media library, newest first, to watch, with its title and spoken text. Reads the library read-only and serves only the shorts. Its README has the stack. |
| `go-api/` | The API of a web app after the pattern web-app (`skills/web-app` in garrison/config): Go on Postgres, JSON below `/api` described in `openapi.yaml`, live updates at `/api/events`, migrations and end-to-end tests that the stack runs as its jobs. Its README has the stack, for the API and its front end. |
| `svelte-web/` | The front end of such an app: Svelte and Vite, served by nginx, calling only `/api` and fetching again on its events. Its `compose.yaml` runs it with the API. |
| `web/` | A web app in Go of one piece, pages and Postgres, behind the sign-in, with its tests, Dockerfile and pipeline. Its README has the stack to propose. |
| `news/`, `topic/` | A page agents keep current (the chain news-page), and a research topic (the chains news-page and research); see the operator's skill build. |
