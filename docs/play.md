# Playing an app with several people

An app that people use together, such as a game or a shared list, is right only if what one does shows on the others' screens. An agent's browser is one person's, so it cannot see that. The tool `play` tries an app with several people at once. The sentry and the operator have it.

## What it does

One call names the app's page, one to four players, and steps in order. Each player gets a browser session of their own and opens the page. A step is one thing a player does or must see:

| Step | What happens |
| --- | --- |
| `click`, `type_into` with `text`, `press`, `click_at` | as a person would: with the mouse on what has these words, or a key, also held down. What is disabled, covered or not there is a step that failed |
| `sees`, with `gone` | the text must show, or not show any more, within a second of the last thing anyone did, or within `within_ms` |
| `leave`, `return` | the player closes the page, and opens it again in the same browser |
| `wait_ms` | nobody does anything |

`together` makes a step happen at the same moment as the one before. The steps take at most 50 seconds, as an agent's tool call ends after two minutes.

The answer says of each step whether it worked, what was new on whose screen and after how many milliseconds, errors of the page's scripts, and what every screen shows at the end. A step that fails does not stop the others.

## Who the players are

In an app behind the sign-in each player is a **guest**, as someone who opened a share link is ([sharing.md](sharing.md)): `guest-<random>`, with a name to show. So the app is tried as the friends will use it, and nothing is done as the person who asked. In an app open to everyone they are anyone. An app with a sign-in page of its own cannot be played.

No link is made for this, and nothing is opened. The gateway signs a cookie for each player, which the door takes for the apps of that one unit, for 15 minutes. It goes only into the gateway's own browser, where an agent gets into the same apps with its account anyway. Garrison's own pages are not played.

What the players do in the app stays there: it is the real app, with its data. Try a preview or `dev` where that matters.

## The film

The screens are recorded while they play, and put side by side: the names above, what happens below. Times in which nothing changes are cut short, and what is said stays long enough to read, so the film does not show how fast the app is: the times in the answer do. It is at most 40 seconds long.

It is a WebM, which the platform's Chrome makes itself, and is kept like a screenshot shown in a chat: 14 days, for the person who asked, the unit's people and root admins, at `https://garrison.<domain>/shots/<id>.webm`. The chat shows it as a video.

Code: `control-plane/internal/gateway/play.go` and `playfilm.go`. Tested by `test/play.sh` (in a real Chrome, seconds, no VM) and the scenario `play`.
