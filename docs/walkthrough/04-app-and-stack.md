# 4. An app and its stack

alice wants a todo list for her team online. She asks the commander for it.
Garrison has no ready-made apps: the commander hands the work to the
operator, which makes a repo from Garrison's template `web` (an empty web
app with its build), and the coder writes the app in it and proposes it.
Then the operator proposes how to run it. With the human in the loop on,
nothing goes live until she merges.

## Asking

> Make a todo app for the unit todo, and put it online as web, the page of
> the unit. Everyone has a list of their own; the page headed Todo, on a
> light grey background, with a form to add a todo and a button to tick it
> off; its todos in Postgres, with tests. (Her request goes on with the
> details: `test/apps/todo.md`.)

![alice asks the commander](img/app-ask.png)

## The build

The operator made the repo `todo/web` from the template `web`: a Dockerfile
whose test stage runs the app's tests, and `.garrison/build.yaml`, which
builds it on every push. A failing test means no image, so the app keeps
running as it was. The coder wrote the app (`main.go`, `db.go`,
`page.html`, `main_test.go`) and proposed it. Its page in the app shows the
build, with its log as it runs:

![The build of the change, with its log](img/app-build.png)

## The change

The change's page says what it does, which files it changes (**Show the
lines it changes** shows the diff), its approvals and checks, and its
builds. alice merges it:

![The app's change, merged](img/app-merged.png)

## The stack

Then she asks for its stack, and the operator proposes
`stacks/web.yaml` in `todo/config`, which says how the app runs: its
image, its database and the database's volume, the environments `main` and
`dev`, and that they are behind the sign-in. The file's name is the app's
name: it answers at `web.todo.home.test`, `<app>.<unit>.<domain>`. An app
named `web` is its unit's page, and answers at the short `todo.home.test`
as well.

The change's page says in plain words what merging does: here, it deploys
the app web. alice is todo's only person, so her own change needs nobody
else's approval:

![The stack's change, waiting to be merged](img/app-answer.png)

When someone else proposed a change, the page offers to approve it first;
one click merges it once the approvals and checks allow.

## Live

Once it is merged, the deployer runs the app and its database. A few
minutes later it is at `https://web.todo.home.test`, behind the
sign-in: alice is signed in already, and sees her own list.

![todo, live](img/app-live.png)

Next: [5. A dev environment](05-dev-environment.md)
