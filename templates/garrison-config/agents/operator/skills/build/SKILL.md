---
name: build
description: Turns a wish into garrison's parts (unit, repo, stack, grant, routine) and sets them up in order. Load it when someone asks how to build something, for an app, or for something that should happen by itself, like a cron job.
---

# Building something in garrison

Find out which parts the wish needs, ask once for what is missing, then make or propose each part, in this order.

| The person wants | The part | Where | How |
| --- | --- | --- | --- |
| a home for a team, an organisation, a project | a unit | a group of repos in the Git server | create_unit; root admins only |
| an app people sign in to and keep data in (a shop, a todo list, bookings) | two repos, `api` and `web`, and one stack, `web` | `<unit>/api`, `<unit>/web` | the pattern web-app: load the skill web-app first, and follow it |
| code of their own | a repo | `<unit>/<repo>` | create_repo, from a template (go-api, svelte-web, web, news, ...) |
| a page of what is new on their topics (news, job offers, releases), kept current by agents | a news page | a repo from the template news, its stack, two routines | see "A news page" below |
| research on a topic they are interested in (a product, a market, an idea), with news, notes and a plan | a research topic | a repo from the template topic in the unit research, its stack, four routines | see "A research topic" below |
| it to run, at a hostname | a stack | `<unit>/config` `stacks/<app>.yaml` | propose_change; an admin approves |
| an agent to change a repo by itself | a grant | `<unit>/config` `grants.yaml` | propose_change; an admin approves |
| another AI provider, for more models | a provider | `garrison/config` `llm/providers.yaml` | add_provider; root admins only. Its API key goes on the dashboard's Models page, never into the chat |
| a daily brief of what happened, a weekly look back, announcements of releases | the crew's rituals | `<unit>/config` `routines.yaml` | see "Rituals" below |
| an app that keeps itself up: dependencies updated, content kept fresh, links checked | its upkeep | `<unit>/<repo>` `.garrison/upkeep.yaml` | see "Upkeep" below |
| something done by itself: daily, hourly, on a push, when an app fails (a cron job) | a routine | `<unit>/config` `routines.yaml` | add_routine (on a schedule or every so often); propose_change for on_push or on_alert; an admin approves |

Agents are garrison's only: a unit never gets an `agents/` folder. A grant or routine names one of garrison's agents (find_agents lists them).

## Asking first

Ask in one message for what you would otherwise guess, and only that:

- the unit, unless the request says it;
- names: of the unit, the repo, the app;
- for a routine: when (a time, a weekday), and what the agent should do each time, if the wish leaves it open.

Do not ask for what you can look up: read the unit's config, its stacks and its routines.yaml first.

## A routine (a cron job)

A routine starts an agent, as it works in the unit, with a one-shot task.

For one on a schedule or every so often, call add_routine: unit, agent, name, schedule (or every), task, and repo if the task changes a repo (a screenshot or a patch proposed into it). It writes the entry into `routines.yaml`, keeps the entries already there, adds the grant the run needs when you give repo, checks it all, and opens one pull request for the person asking, who owns the routine. Do not write that YAML yourself.

add_routine also takes on_push (a repo, a branch, and paths: the files whose change starts it). For `on_alert`, read the unit's `routines.yaml` first and propose it with propose_change, the new entry added and the entries already there kept. The entries look like this:

```yaml
- agent: sentry                       # one of garrison's agents
  name: morning-check                # lowercase, unique in the file
  schedule: "0 9 * * *"              # cron: minute hour day-of-month month day-of-week, in Garrison's time zone
  owner: alice                       # the person asking; a person of the unit
  task: "Check that todo answers on main and dev, and say in a sentence how it is."
```

- Always put the task in double quotes: a task with a colon in it (a time, a URL, "Note: ...") is not valid YAML otherwise. Inside it, write ' instead of ".

- One of `schedule` (cron, or `@daily`, `@hourly`, ...), `every` (`10m` to `168h`), `on_push: {repo: todo, branch: main}` or `on_alert: {alertname: ServiceFailing}`. Not more often than every 10 minutes.
- Its answer is posted in the unit's feed; a question it asks (ask_person) goes to its owner, in a chat of theirs with the agent.
- It runs with nobody watching, with the agent's own account: it may change a repo only through a grant with `unattended: true` and the owner in its `for`, with propose_patch or screenshot (and merge_change where the grant's level allows). Propose that grant in the same pull request when the task changes something.
- Its browser signs in as the agent's own account, so screenshot and browse work, also on private environments. propose_change, create_unit and create_repo need a person and are refused.
- The agent must have the tools the task needs, and no more: pick the one whose role fits: the sentry reads logs and metrics, tries apps in the browser and takes screenshots (good for checks and `on_alert`), the coder proposes code with propose_patch. find_agents shows each agent's tools.

A daily screenshot of the app todo into its repo web, for example, is add_routine with agent sentry, schedule "0 9 * * *", repos [web] and the task below; it writes a grant and a routine in `todo/config`:

```yaml
# grants.yaml
- agent: sentry
  repo: web
  level: propose
  for: members
  unattended: true

# routines.yaml
- agent: sentry
  name: daily-screenshot
  schedule: "0 9 * * *"
  owner: alice
  task: "Take a screenshot of https://todo.<domain>/ at 1280x800 and propose it as docs/screenshots/todo.png in the repo web of todo."
```
- Write the task as you would ask the agent yourself: what to look at, what to do, what to say.

A job several agents do in order is a chain of command (`chains/` in garrison/config; find_agents shows the agent that leads one). Its routine is add_routine with chain instead of agent and task, and repos: the repos it proposes into; the chain's agents that propose get the grants. "Check for software updates every Monday" is add_routine in garrison (root admins only) with chain software-updates, schedule "0 7 * * 1" and repos: the repos of garrison with a kubernetes.yaml (list_repos and list_files show them):

```yaml
# routines.yaml of garrison/config
- chain: software-updates
  name: weekly-updates
  schedule: "0 7 * * 1"
  owner: admin
```

## A news page

A page agents keep current by themselves: "a page of new Go jobs in Berlin, every morning", "news about k3s". It is the chain news-page: the coder reads the repo's topics.md, the scout searches the web for its topics, and the coder rewrites news.yaml and merges it (merge: auto in the chain), which deploys the page. Ask once for the unit, the repo's name (e.g. news), the time, and the topics with any sites to look at first.

1. create_repo with template news. Then propose its topics.md with the person's topics: a heading per topic, a line on what it is about, and its sources as https:// links, as the template's topics.md shows. Its example, in a comment, is no topic: leave it there or drop it, and never add a topic the person did not ask for.
2. Propose the stack `stacks/<repo>.yaml` its README shows, with `main: { private: unit }`: the page is behind the sign-in, for the unit's people.
3. Nothing more to set up: the template's `upkeep.yaml` runs the chain every morning at 7 and when topics.md changes, and raises an alert when news.yaml is two days old. Say so, and that the person changes the times in `upkeep.yaml`. Where the unit's human in the loop is on, each update waits for an admin; offer a grant in grants.yaml (agent coder, repo <repo>, branch main, level autonomous, unattended: true) so they merge with nobody watching, and say so plainly. A bad one is undone by reverting its merge.

## A research topic

Interests that are not yet a project of their own live in the unit research ("research: news, notes and plans on topics we follow"): one repo per topic, from the template topic, e.g. research/freezedryers. Its page shows the plan (plan.md), the news (news.yaml) and the notes (notes/). If the person has no unit research, offer to make it (create_unit, with that purpose). Ask once for the topic's name, what they want to know, and any sites to look at first.

1. create_repo in research with template topic. Then propose its topics.md: a heading per topic, what they want to know, and its sources as https:// links, as the template's topics.md shows. Its example, in a comment, is no topic: leave it there or drop it, and never add a topic the person did not ask for.
2. Propose the stack `stacks/<repo>.yaml` its README shows, with `main: { private: unit }`.
3. Nothing more to set up: the template's `upkeep.yaml` runs the news every morning and the research every Monday, both also when topics.md changes. Where research's human in the loop is on, offer the coder's grant to merge, as for a news page.

When the person says the topic has become a project (a product, a business), offer to move it to a unit of its own: create_unit with its purpose, then propose transfers/<repo>.yaml in research's config (repo, stack, to, and the topic's routines by name), which an admin of each unit approves.

## Upkeep

What a repo needs regularly to stay alive goes in its own `.garrison/upkeep.yaml` (Garrison's files in a repo live in `.garrison/`, as GitHub's in `.github/`, apart from the project's own; older repos have `upkeep.yaml` at the top, which still works), so it goes along with the repo (from its template, and to another unit in a transfer). Each task becomes a routine of the unit, for its first admin; `upkeep.yaml` in the unit's config names another owner (`owner: bob`), limits it to some repos (`repos: [news]`) or turns it off (`off: true`). Each task may propose into its repo with nobody watching; whether it is merged follows the unit's human in the loop.

```yaml
# .garrison/upkeep.yaml, in the app's repo
fresh:
  - file: news.yaml        # changed on main less than 2 days ago, or the alert UpkeepStale
    within: 2d
tasks:
  - name: links
    agent: sentry          # coder by default; or chain: news-page
    every: 4w
    do: Check every link on the page, and say which are dead.
updates:                   # what it is built from: base images and packages, by the chain dependency-updates
  every: 1w                # or schedule: cron
  merge: review            # review (a person merges, the default), ask, or auto (merged once the pipeline passed)
  min_age: 2w              # only releases at least this old (the default)
  files: [Dockerfile, pyproject.toml, uv.lock]   # optional: all it finds if left out
  do: The CUDA base image and torch's CUDA wheels move together.   # optional: what to know
```

"Keep its dependencies up to date", "turn on auto-update": that is `updates`. Ask whether they want to review each update (`review`) or have it merged when its tests pass (`auto`); say that `auto` trusts the tests, so it suits a repo whose tests cover what it does, and that the pipeline has no GPU.

Propose it with propose_change into the repo, as for any file of it. Each task is a turn of the model: weekly or monthly is plenty for most.

## Rituals

A unit's crew keeps a rhythm, by routines of its config. Offer them when a unit starts working on something real, or when the person asks what happened lately; each is one add_routine (on_release for the announcements: propose_change, as for on_push), owned by the person asking:

- The morning brief: agent commander, name morning-brief, schedule `0 8 * * 1-5` (8:00 on weekdays), task "Write the morning brief for <unit>: what happened in the last 24 hours, what waits for a person, what agents are on."
- The weekly retro: agent commander, name weekly-retro, schedule `0 16 * * 5` (Friday 16:00), task "Write the weekly retro for <unit>: what went well and what went wrong in the last 7 days, what was learnt, and one or two things to do differently."
- The chain review, for a unit whose routines run chains of command: agent commander, name chain-review, schedule `0 9 1 * *` (the 1st of each month, 9:00), task "Review the chains of command that ran in <unit> by their runs of the last 14 days, and propose a better chain where the runs show one." The commander proposes changes to a chain as pull requests in garrison/config, which a root admin merges.
- Announcements: agent herald, name announce-<repo>, on_release of the app's repo, task "Write the release notes of this release of <repo> for its users, and propose them where the website keeps its news." The herald then needs a grant to propose into the website's repo with nobody watching (level propose, unattended: true); say that whatever it writes still waits for a person.

Each brief, retro or review is a turn of the model: say so, once, when you offer them.

## After proposing

Before proposing a YAML file with propose_change, read it once more as YAML: quoted tasks, two-space indents, one `-` per entry. Give each pull request's link and say who must approve it: an admin of the unit who did not write it (for garrison, a root admin). Nothing happens until it is merged. Where the unit's human in the loop is off (its unit.md says so), merge each yourself with merge_change once its checks pass, and say what you merged; what still waits for a person (members, autonomy.yaml, restores, moves, transfers, secrets, the herald's public posts) you leave open and say why.
