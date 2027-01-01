# Sharing an app by a link

A private app is for the people of its unit, or for everyone with an account in Garrison ("Who opens a private app", below). A link opens one such app for someone else: a game for a friend, a page for the family. Whoever has the link is in at once, without a sign-in or a form, until the link ends.

## Making one

On the Apps page, **Share** on the app: how long it works (a day to three months; a week unless changed), then the link, to copy or to send with the phone's own share menu. It is shown once: only a hash of it is kept. The same place lists the links that work, with who made each and until when, and takes them back.

Any person of the unit makes links of its apps, as do root admins, for the environment `main` of an app behind the sign-in (`private: unit` or `private: true`). An app that is open already needs none, and Garrison's own pages have none. The feed records each link made and taken back, without the link.

**Only a person makes a link.** Agents have no tool for it: asked for one, they give the page, `https://app.garrison.<domain>/apps?share=<unit>/<app>`, and say who could open the app then.

A link ends when its time is over, when it is taken back (within seconds), when its maker leaves the unit, and when the app is gone or not private any more (within a minute). A connection that is open already, such as a WebSocket, lives until it closes.

A link opens nothing from the outside by itself: the machine must be reachable from there, under a domain whose certificate browsers trust ([public.md](public.md), "What it needs").

## One file

*"Someone asked me for the video of the strawberries."* A link to one file of the unit's library opens that file for whoever has it, and nothing else: neither the file browser nor the file beside it.

It is made in the same place, on the unit's file browser: **Share**, and the file's path in the library, such as `videos/strawberries.mp4`. An agent asked for such a link finds the file and gives the page with the path filled in (`/apps?share=shop/filebrowser&file=videos/strawberries.mp4`); making it stays with a person. Ends, lists and the way back are those of every link.

The link is a page with the picture, the video or the sound, its name and a download. A messenger shows a picture from it beside the message. What a browser could run as a program (a web page, an SVG) is only downloaded.

**A JPEG photo loses what the phone wrote into it:** place, time, phone and the small copy inside. Only how it is turned stays. Other files go as they are, and a video or an iPhone's HEIC photo may hold the place where it was taken; the page says so before the link is made. To be sure, have an agent make a clean copy.

The link names the file by its path: moved or deleted, the link says that it is not there any more; replaced, it shows the new one. Garrison does not look whether the file is there when the link is made, so **Look at it** beside the new link opens it.

How: the door checks the link and names its file in a header only it can set (`X-Garrison-File`); the gate in front of the file browser (`garrison gate`, `control-plane/internal/gate`) hands out that file from the library itself. So the file browser never sees the visitor, who is no guest and gets no cookie.

## Who opens a private app

Each environment in the stack file says it:

| `private` | Who gets in, after signing in |
| --- | --- |
| `unit` | the unit's people (`members.yaml`) and root admins; what the agents write for a new app |
| `true` | everyone with an account in Garrison, for what a whole household uses, such as its films |

Without `private`, everyone who reaches the machine gets in, or with `signin: public` whoever signs up ([public.md](public.md)). The Apps page says for each app who it is for. Opening one further, also from `unit` to `true`, waits for an admin of the unit, where agents decide too.

Someone with an account who is not in the unit gets a page that says whose app it is. Who joins or leaves the unit is in or out within seconds. The door asks the Git server, which knows the units; while that does not answer, what it said last holds, and a door that never heard lets nobody in. A link opens either kind, and someone with an account who follows one comes as themselves.

An agent's browser signs in with the agent's own account, which is in no unit. The gateway gives it a pass for the one unit, good for a minute and for the door alone, once it has looked that the person the agent works for is in the unit. In a routine, which has no person, a unit's agents see its own apps, and Garrison's own agents every unit's.

## Guests

Whoever opens the link is a **guest** of that app: `guest-<random>`, in the headers a person's name comes in (`X-Auth-Request-User` and `X-Auth-Request-Preferred-Username`), with the ingress key as always. So an app written for signed-in people works for guests as it is, and each guest has things of their own in it. `X-Garrison-Guest` holds a name to show, such as "Swift Otter"; only guests have that header. Names may repeat; the id does not. An app gives a guest no rights by a name they picked.

The id stays in the browser for 90 days after it last opened a link of the app, so someone who comes back is the same guest, also by a new link. Another browser, or another app, makes another guest. Nothing about guests is stored on the machine but what the app keeps.

A guest sees what the app shows to anyone signed in. Look at that before sending a link: an app that shows everyone's photos shows them to guests.

## How it works

Traefik asks the **door** (`garrison door`, `control-plane/internal/door`) about every request to a private app, by the middleware `sso-app@file` or, for apps of a unit's people, `sso-unit@file`. The door:

- answers `https://<app>/.garrison/link/<token>` itself: if the link works for that address, it sets a cookie and sends the browser on to the app;
- lets a guest in whose cookie it signed, while their link works for the address they ask for: the app's page and its public services, as they were when the link was made. The cookie is the unit's (`<unit>.<domain>`), as a back end has an address of its own, but it names its app and counts for no other;
- passes everyone else on to the login proxy, whose answer it gives. Someone with an account who opens a link stays who they are.

If the links cannot be read, guests stay out; people with an account do not notice.

Tested in the scenarios `share` and, for one file, `media`.
