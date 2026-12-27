# Garrison's front end

The app at `https://app.garrison.<domain>`: the feed and the inbox, an event's thread, and a change with its Approve and Merge buttons. It is Svelte 5 on Vite, served as static files by nginx in its own container (`garrison/app`), and does everything through the API at `https://api.garrison.<domain>` (`control-plane/internal/home/api.go`, described at `/v1/openapi.json`, with Swagger UI at its root). New events come live from the API's stream (Server-Sent Events); everything sent is REST. The sign-in in front of both names the person; its cookie holds for every name under the domain.

The dashboard at `https://garrison.<domain>/` still has the other pages (units, agents, apps, people, secrets, models); the app links to it until it has them too.

- `src/lib/garrison.js`: what the app knows of Garrison, plain functions with tests in `test/` (`npm run check`).
- `src/lib/api.js`: calls to the API, and the live feed.
- `src/pages/`: the feed, the inbox, an event, a change.
- `Dockerfile`, `nginx.conf`: the image, built with the control plane (`control-plane/ci/build.yaml`).

To work on it against an install: `VITE_API=https://api.garrison.home.test npm run dev`. The API takes calls from a browser only from `https://app.garrison.<domain>` (CORS), so open the dev server under that name, or try the API itself in Swagger UI.
