# 4. An app and its stack

alice wants a todo list for her team online. She asks the commander for it,
in its panel beside every page of the app. Garrison has no ready-made
apps: the commander hands the work to the operator, which makes a repo from
Garrison's template `web` (an empty web app with its pipeline), and the
coder writes the app in it and proposes it. Then the operator proposes how
to run it. Nothing goes live until she merges.

## Asking

She opens the commander's panel (Commander, in the header) and asks:

> Make a todo app for the unit todo, and put it online as todo. Everyone
> has a list of their own; the page headed Todo, on a light grey background,
> with a form to add a todo and a button to tick it off; its todos in
> Postgres, with tests. (Her request goes on with the details:
> `test/apps/todo.md`.)

![alice asks the commander](img/app-ask.png)

The commander hands it on and passes on the answer. The operator made the
repo `todo/app` from the template `web`: a Dockerfile and a pipeline that
tests the code and builds an image on every push (a failing test means no
image, so the app keeps running as it was), and an empty app behind the
sign-in. The coder wrote the todo app in it (`main.go`, `page.html`, its
tests) and proposed it; alice merges it. Then she asks for its stack, and
the operator proposes `stacks/todo.yaml`, which says how
the app runs: its image and its database, the environments, and that they
are behind the sign-in. The file's name is the app's name: it answers at
`todo.todo.garrison.test`, `<app>.<unit>.<domain>`. The answer links the
change in the app:

![The operator's answer](img/app-answer.png)

## The change, in plain words

The link opens the change's page in the app. The page says in plain
words what merging does: here, it deploys the app todo. alice is todo's only
person, so her own change needs nobody else's approval:

![The change in the app](img/app-card.png)

When someone else proposed a change, the page offers **Approve and merge**:
one click approves it and merges it as soon as Gitea's checks allow.

The same change is a pull request in Gitea, where it can also be merged:

![The pull request, merged](img/app-merged.png)

## Live

Once it is merged, the deployer runs the app and its database. A few
minutes later it is at `https://todo.todo.garrison.test`, behind the sign-in:
alice is signed in already, and sees her own list. Everyone signed in has a
list of their own there. The operator says so in alice's chat with it, with
the address.

![todo, live](img/app-live.png)

Next: [5. A dev environment](05-dev-environment.md)
