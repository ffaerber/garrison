# 2. Signing in

Everyone has one account, in Keycloak. It signs them in to every part of
Garrison: the app, Gitea and Grafana. After signing in once, the other
parts don't ask for the password again.

| Address | What it is |
| --- | --- |
| `https://app.garrison.test` | The app: the feed, what waits for you, the units and their agents, secrets; the commander beside every page |
| `https://git.garrison.test` | Gitea: the repos, and every change as a pull request |
| `https://garrison.test` | The setup and the links to join; it sends you on to the app |

alice opens the app. Keycloak's form asks for her name and password:

![Keycloak's sign-in form](img/sign-in-keycloak.png)

The app opens on the feed: what waits for her, such as changes to approve
and questions from the agents, and what happened lately. The commander,
which knows all of Garrison, is a click away beside every page:

![The app](img/sign-in-app.png)

Gitea then signs her in without asking again ("Sign in with Keycloak").

Next: [3. A unit](03-unit.md)
