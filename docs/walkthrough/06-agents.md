# 6. The agents at work

The agents are the same in every unit, and work in the unit whose page a
chat is on. A unit's page lists them: the operator runs units and apps, the coder changes code and reviews pull requests,
the sentry watches apps, tries them and takes screenshots, and so on. An agent acts with the rights of the person asking. What
it changes is a pull request, which only people allowed to merge can apply.

## A screenshot for the repo

alice asks the commander for a screenshot of the app, for the repo's docs:

> Take a screenshot of https://todo.todo.garrison.test/ and propose it
> as docs/todo.png in the repo todo/app.

![alice asks for a screenshot](img/agents-ask-screenshot.png)

The agent opens the app in a browser in its sandbox, signed in as itself, and proposes the image
as a pull request. Gitea shows it in the files changed:

![The screenshot in the pull request](img/agents-screenshot.png)

## Not sure whom to ask?

The commander, beside every page, finds the agent for what you want. It
hands the work over, or tells you whom to ask. bob asks it who changes the todo app:

![bob asks the commander](img/agents-commander.png)

Next: [7. A second person](07-members.md)
