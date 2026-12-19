# 3. A unit

A unit is a group of apps, with its own people, its own page in the app
and its own settings. alice wants one called `todo`, for the team's todo
app.

## Asking for it

She opens the commander's panel (Commander, in the header) and asks:

> We need a place for our todo list: a unit called todo.

The commander hands it to the operator, which makes it. The feed beside
shows each step as it happens: the commander asking the operator, the
operator making the unit, the repo `todo/config` and its first commit.

![The commander's answer, and the feed](img/unit-answer.png)

Within seconds, Garrison sets it up:

- the repo `todo/config`, which holds everything about the unit: who
  belongs to it (`members.yaml`), its apps (`stacks/`), what the agents may
  do (`grants.yaml`) and do by themselves (`routines.yaml`), whether people
  or agents decide (`autonomy.yaml`), and its secrets, encrypted;
- alice as its first admin;
- its page in the app, where todo's people talk to its agents.

## The human in the loop

A new unit starts with the human in the loop off: its agents build, merge
and deploy what people ask for by themselves, so a new unit gets going
quickly. When a unit's apps have users or matter, an admin turns it on, on
the unit's page; from then on every change waits for a person. alice turns
it on at once:

![The human in the loop, on](img/unit-loop.png)

## Its welcome

The commander welcomes alice, with the unit's page and examples of what to
ask:

![The commander's welcome](img/unit-welcome.png)

Her feed, filtered to todo, says the unit is set up:

![The feed](img/unit-feed.png)

## A token for git

To work on the repos from her laptop, alice makes a token on the People
page. It is shown once; git over HTTPS takes it as her, and nobody else.
She deletes it again, and git refuses it from then on.

![A token for git](img/token.png)

## A secret

Apps often need a password or a token. alice saves `api-token` on the
Secrets page. The page lists its name and never shows its value again. In
`todo/config` it is stored encrypted, so it can be in Git; only the machine
can read it.

![The Secrets page](img/secrets.png)

Next: [4. An app and its stack](04-app-and-stack.md)
