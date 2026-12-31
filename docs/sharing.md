# Sharing an app by a link

A private app is for people with an account in Garrison. A link opens one such app for someone without: a game for a friend, a page for the family. Whoever has the link is in at once, without a sign-in or a form, until the link ends.

## Making one

On the Apps page, **Share** on the app: how long it works (a day to three months; a week unless changed), then the link, to copy or to send with the phone's own share menu. It is shown once: only a hash of it is kept. The same place lists the links that work, with who made each and until when, and takes them back.

Any person of the unit makes links of its apps, as do root admins, for the environment `main` of an app behind the sign-in (`private: true`). An app that is open already needs none, and Garrison's own pages have none. The feed records each link made and taken back, without the link.

**Only a person makes a link.** Agents have no tool for it: asked for one, they give the page, `https://app.garrison.<domain>/apps?share=<unit>/<app>`, and say who could open the app then.

A link ends when its time is over, when it is taken back (within seconds), when its maker leaves the unit, and when the app is gone or not private any more (within a minute). A connection that is open already, such as a WebSocket, lives until it closes.

A link opens nothing from the outside by itself: the machine must be reachable from there, under a domain whose certificate browsers trust ([public.md](public.md), "What it needs").

## Guests

Whoever opens the link is a **guest** of that app: `guest-<random>`, in the headers a person's name comes in (`X-Auth-Request-User` and `X-Auth-Request-Preferred-Username`), with the ingress key as always. So an app written for signed-in people works for guests as it is, and each guest has things of their own in it. `X-Garrison-Guest` holds a name to show, such as "Swift Otter"; only guests have that header. Names may repeat; the id does not. An app gives a guest no rights by a name they picked.

The id stays in the browser for 90 days after it last opened a link of the app, so someone who comes back is the same guest, also by a new link. Another browser, or another app, makes another guest. Nothing about guests is stored on the machine but what the app keeps.

A guest sees what the app shows to anyone signed in. Look at that before sending a link: an app that shows everyone's photos shows them to guests.

## How it works

Traefik asks the **door** (`garrison door`, `control-plane/internal/door`) about every request to a private app, by the middleware `sso-app@file`. The door:

- answers `https://<app>/.garrison/link/<token>` itself: if the link works for that address, it sets a cookie and sends the browser on to the app;
- lets a guest in whose cookie it signed, while their link works for the address they ask for: the app's page and its public services, as they were when the link was made. The cookie is the unit's (`<unit>.<domain>`), as a back end has an address of its own, but it names its app and counts for no other;
- passes everyone else on to the login proxy, whose answer it gives. Someone with an account who opens a link stays who they are.

If the links cannot be read, guests stay out; people with an account do not notice.

Tested in the scenario `share`.
