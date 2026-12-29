# 5. A dev environment

The stack named two environments, `main` and `dev`. Each is a branch of the
app's repo, and runs as its own copy of the app, with its own database:
`main` at `https://web.todo.home.test`, `dev` at
`https://dev-web.todo.home.test`. Changes go to dev first. When they
look right, dev is merged into main.

## The branch

alice makes the branch `dev` from main, with git or the Git server's API.
Nobody has to merge anything for it: the stack names dev already. The image
of that commit was built for main, so `dev-web` comes up within a minute.

## A change on dev

She asks the commander for a green background, on dev only:

> Change the background colour of the todo list of todo/web to #2e7d32, on
> its branch dev. Change nothing else.

The commander hands it to todo's coder, which proposes a change into `dev`
that changes `page.html` only. The feed shows each step: the hand-over, the
branch, the push, the change, its build. The answer links the change, and
offers a next step as a button:

![The coder's answer, and the feed](img/dev-answer.png)

She merges it into dev. The build tests and builds the new image, and
dev-web turns green, while web, on main, stays light grey.

![Merged into dev](img/dev-merged.png)

## dev into main

She proposes dev for main, "Green background", and merges it:

![dev, merged into main](img/dev-main-merged.png)

web turns green too:

![todo, green](img/dev-green.png)

Next: [6. The agents at work](06-agents.md)
