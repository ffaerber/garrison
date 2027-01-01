# Told on the phone

Garrison tells a person on their phone or computer what is new, also while its page is closed. It comes from the app itself (Web Push), so there is no second app to install and no account elsewhere.

## Turning it on

In the **Inbox**, under Notifications, on the device itself: choose what for, then **Turn on for this device**. The browser asks once, and a first message shows that it works.

| Choice | When |
| --- | --- |
| Something waits for me | an agent asks the person something; a change of someone else's is theirs to approve, its checks done; their own change can be merged |
| An agent wrote to me | an answer, or work they asked for is done, and they have not read it within seconds |
| Something is wrong in my units | an alert, or a deploy that failed, in a unit they belong to (for root admins: in any) |

Each device has choices of its own. The list below shows all the person's devices, and takes one away, such as a phone that was lost.

**On an iPhone or iPad** the page is put on the home screen first (Share, Add to Home Screen) and opened from there: Apple allows notifications only then. The Inbox says so.

The browser takes notifications only from a page whose certificate it trusts, so Garrison's domain needs a real one ([public.md](public.md)). The machine must reach the internet, and the phone need not be at home to be told; to open the page it must reach Garrison.

## What a message says

Little, as it shows on a locked screen: "A change waits for you", "An agent wrote to you". No name, no unit, no text. A tap opens the page, behind the sign-in as always.

Each thing is told once. More than two new things of a kind at once come as one message. What waited before the first device was turned on is not told.

A chat open before the person counts as read. One in a tab behind others does not: the phone tells of the answer.

## Who can read it

The message goes through the push service of the browser's maker (Google, Mozilla, Apple, Microsoft), which brings it to the device. It is encrypted for that one browser (RFC 8291), so the service cannot read it. What the service does learn is that this machine's address sent this browser a message, when, and how long it was. Garrison does not tell it its domain; the browser may, when it subscribes. Who does not want that leaves notifications off: nothing is sent for them.

Garrison keeps, in Postgres, each device's address at its push service with the key to encrypt for it, its name ("Chrome on Android") and its choices, and a key of its own that signs what it sends. The API shows a person their own devices only, without the addresses, and the log holds none.

**Where it sends.** The address comes from the browser, and Garrison sends from inside the machine's network. So it takes only the push services it knows (`Services` in `control-plane/internal/push`) and follows no redirect. `PUSH_SERVICES` in `install.env` names others.

## How it works

The API (`control-plane/internal/home/push.go`) reads what is new for each person with a device as they see it in the inbox, so there is one rule for what waits for whom: what agents wrote every ten seconds, the rest when the feed has something new and every two minutes. A table holds what each was told. Someone without an account any more loses their devices.

In the browser a service worker (`ui/public/sw.js`) shows the message and opens the page. It keeps nothing of the app.

A device that is off gets the message within a day, or not at all. One whose browser dropped its subscription is forgotten.

Tested in the scenario `notify`, with a push service of the test's own. Not tried on a real phone yet, nor with the makers' services.
