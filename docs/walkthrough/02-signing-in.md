# 2. Signing in

Everyone has one account, in Keycloak. It signs them in to every part of
Garrison: the app and Grafana. After signing in once, the other parts don't
ask for the password again. Git itself takes tokens, made in the app
([3. A unit](03-unit.md)).

| Address | What it is |
| --- | --- |
| `https://app.garrison.home.test` | The app: the feed, what waits for you, the units and their agents, apps, people, secrets; every change, with its build and its approvals; the commander beside every page |
| `https://git.garrison.home.test` | Garrison's Git server: git over HTTPS for the repos, and its API |
| `https://garrison.home.test` | The setup and the links to join; it sends you on to the app |

alice opens the app. Keycloak's form asks for her name and password:

![Keycloak's sign-in form](img/sign-in-keycloak.png)

The app opens on the feed: what waits for her, such as changes to approve
and questions from the agents, and what happened lately. The commander,
which knows all of Garrison, is a click away beside every page:

![The app](img/sign-in-app.png)

Next: [3. A unit](03-unit.md)
