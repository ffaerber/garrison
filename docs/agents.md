# Agents — Design

How agents are defined, run and updated. Status: steps 1 to 3 of the plan are built, and the proxies of step 4: agent folders and their checks; the agent service, which the app's chats talk to, through the API; and a sandbox per chat, Pi in a container with its workspace in a volume, which gets the LLM and the agent's platform tools through the agent service. The gateway serves each agent only its own tools and skills. Agents can clone the repos the person may read into their workspace and propose their changes as pull requests by the person. Steps 7 to 10 are built too: agents' own accounts and grants, private agents for private repos, agents asking agents, routines that run without a person, previews of pull requests and browsing. Still design: datasets instead of volumes, clean-up of old chats, Pi's native skills. See Chat in [spec.md](spec.md).

## Goals

1. Agents are files in Git: a prompt, a model, tools and skills, changed by reviewed pull requests like `members.yaml`.
2. Garrison has several agents, e.g. an operator and a marketing agent, defined once in `garrison/config` and working in every unit; a unit gives them rights and routines there.
3. Every chat with an agent is a real agent with its own workspace: files, a shell, a browser, its own history, in a sandbox.
4. The app is the chat: a person talks to a unit's agents on its page, and to the commander beside every page, privately (Open WebUI, the chat before it, is gone).
5. An agent has the rights of the person talking to it, and holds no secrets. It has more only where its folder grants them, reviewed like a role change, and only for the people of its unit the grant names.
6. Agents can ask each other for work, without anyone gaining rights by the detour.

## Overview

```
app ──API /v1/chats──▶ agent service (control plane)
  model "todo/marketing"              │ one container per chat
  + chat id, signed user              ▼
                                ┌─────────────────────────────┐
                                │ sandbox: Pi (agent harness) │
                                │ workspace + session history │
                                │ (dataset per chat)          │
                                └──────┬───────────────┬──────┘
                                   LLM proxy      gateway tools
                                (key stays out)  (as the person)
```

| Part | Where | Job |
| --- | --- | --- |
| Agent folders | `garrison/config/agents/<name>/` | What an agent is: prompt, model, tools, skills; the same agent in every unit |
| Grants and routines | `<unit>/config/grants.yaml`, `routines.yaml` | What a unit lets the agents do there beyond the person's rights, and what they do there by themselves |
| Agent service | Control plane, service `agents` | the app's chats (`/app/chats`, through the API) and an OpenAI-compatible endpoint; starts, routes to and stops sandboxes; proxies the LLM and the tools |
| Sandbox image | `sandbox/` in the control plane's repo, built with it by its `.garrison/build.yaml` and pushed as `garrison/sandbox` | The harness (Pi) and what agents work with: bash, git, ripgrep, curl, jq and Go; what one agent needs besides is in an image of its own (`packages`), such as the scout's Chromium behind the command `web` (`sandbox/web.mjs`, Playwright through the sandbox's proxy, no sign-in) |
| Gateway | Control plane, service `gateway` | The tools, as today, acting as the person |

## Agent folders

The agents are Garrison's: all of them are folders in `garrison/config`, which only root admins change. Units have no agents of their own; each of garrison's agents works in every unit. Talked to on a unit's page in the app, it works in that unit: there it is an instance, `<unit>/<agent>` (e.g. `todo/marketing`), with the rights and routines that unit gives it in its own config repo (see Accounts and grants, and Runs without a person). The commander and the operator (`wide: true`) are garrison's instances, beside every page, and work in whichever unit the person names.

```
garrison/config/
  culture.md                    # what every agent shares (optional)
  skills/                       # shared by the agents
    homepage-screenshots/
      SKILL.md
      viewports.yaml
  agents/
    commander/
    operator/
      agent.yaml
      prompt.md
      soul.md                   # its character (optional)
    marketing/
      agent.yaml
      prompt.md
      skills/                   # this agent's own skills
        youtube-thumbnail/
          SKILL.md
          template.svg
  grants.yaml                   # garrison's own, as in any unit
  routines.yaml

todo/config/
  members.yaml
  stacks/
  grants.yaml                   # rights of garrison's agents in todo
  routines.yaml                 # what they do in todo by themselves
```

`agent.yaml`:

```yaml
description: Makes screenshots and media and keeps the homepage current
model: openrouter/anthropic/claude-sonnet-5.5   # an enabled model of garrison/config llm/models.yaml; empty for the default
tools:                       # gateway tools this agent may use; `all` for every one, also later ones
  - list_repos
  - read_file
  - propose_change
  - screenshot
skills: [homepage-screenshots]   # shared skills; its own skills/ are always included
visible: members             # optional: only the people of the unit it works in
agents: [tester]             # agents it may ask for work, by name (see Agents asking agents); or any
internet: [packages, api.example.com]   # what its sandbox reaches; none without it
sampling:                    # optional: how its LLM picks each next token; the model server's default without it
  temperature: 0.6
  top_p: 0.95
  top_k: 20
```

- `soul.md`, optional, is the agent's character: how it speaks and goes about its work, a few lines (at most 4000 bytes), apart from what it does. It comes first in the system prompt, introduced as shaping its tone and never its tasks or the rules. The defaults each have one that fits their work: the commander decisive and in command, the coder analytic and sceptical, the designer creative and visual, the operator calm and careful, the scout a curious, doubting field reporter, the sentry a watchful, composed guard.
- `prompt.md` is the system prompt. The platform appends fixed rules after it (act as the person, propose and never claim a change is merged, give the link); a prompt can add rules but not remove these. Before it, the agent is told where it works: the unit whose page the chat is on, or, for the commander and the operator, none in particular.
- People talk to an agent on a unit's page in the app, as `<unit>/<agent>`, the agent as it works there; the Garrison-wide ones (`wide: true`, the commander and the operator) beside every page, as `garrison/<agent>`.
- `garrison/config` is written at install from `templates/garrison-config/`: the operator (the default model, `tools: all`, and its skill `build`, which turns a wish such as "a cron job every day at 9" into garrison's parts: unit, repo, stack, grant, routine) and the commander, and agents with one role each and only the tools it needs: `coder`, `sentry`, `scout` and `designer` (see the README of `agents/` there). The operator asks once for what only the person can say, such as a name or a time, and makes nothing until they answer. The scout searches the web with `web_search`, a tool of the agent service that asks the installation's SearXNG (the system stack `garrison/searxng`, which only the agent service reaches, with no account anywhere), for agents whose `agent.yaml` lists it and whose internet reaches the whole web; it reads pages with its browser (`web read`), lists a site's pages (`web map`: its sitemap, else the page's links) and reads up to 100 of them into text files to search (`web crawl`). It uses sites click by click with `browse` (links, buttons, fields, lists) and fills in and sends forms when the task asks: such pages open in the gateway's second Chrome, `webbrowser`, through the agent service's internet proxy as the scout, never signed in as anyone, and an agent that reaches the whole web never opens Garrison's own pages as the person. It signs in with a unit's site logins, which an admin adds on the dashboard's Secrets page (`login-<name>`: site, username, password) and `logins.yaml` of the unit's config allows, per agent, group and routine: `browse` with `login` and `part` has the gateway type the username or the password into the field named, only while the page is on the login's site and a password only into a password field; the deployer writes the logins for the gateway alone, and neither the agent nor its sandbox ever holds a password. Once it is signed in, it submits forms without asking, as the person chose. Agents that list `vm_start`, `vm_run` and `vm_stop` (the operator) start throwaway VMs of their own, for work a sandbox cannot do (a kernel module, Docker, systemd, another Linux), and run commands in them over SSH, which the agent service does for them: the agent never holds the VM's key, and the VM reaches only what the agent's internet allows, through the agent service's proxy, while the agent works. Without an `agents/` folder, garrison has the operator. A new unit's config gets `members.yaml` and a README, no agents.
- The `garrison/approval` check on `garrison/config`'s pull requests checks agent files: known tools and skills, an enabled model (see Models in [spec.md](spec.md)), a prompt that is not empty; root admins approve them. On a unit's `config`, it checks `grants.yaml` and `routines.yaml` (each entry names one of garrison's agents), and refuses an `agents/` folder: agents are garrison's only. `repos`, `grants` and `routines` in an `agent.yaml` are refused too: those are a unit's to give.
- `sampling`, optional, goes into each of the agent's LLM requests, only what it sets: `temperature` (0 to 2), `top_p` (above 0, at most 1), `top_k` (1 to 1000), `min_p` (0 to 1) and `seed`. Without it the model server's defaults hold. `top_k` and `min_p` are not OpenAI's own: llama.cpp, vLLM and Ollama take them, other providers may refuse the request. Lower values do not make an agent decide better, only alike: on the default model, the commander asked whether new people are members or admins in 5 of 10 runs at the server's default and at temperature 0.2 alike, and at 0 it repeated itself until its tool calls ran out; a model's own recommended values are the place to start. A change applies from the agent's next turn.
- `packages`: Alpine packages the agent's sandbox has from the start, e.g. `[postgresql18-client, python3]`, at most 40. The agent service builds them into an image of the agent's own on top of the shared sandbox image (`control-plane/internal/agentapi/images.go`), as a pod in `garrison-builds`, whenever they or the sandbox image change; agents with the same packages share it. Until it is there, and if it cannot be built, the agent keeps the image it had, and the feed tells of the failure. An agent without one yet waits for it at its first turn. The scout has `chromium`, the designer `ffmpeg`; the others' sandboxes have neither. Prompt, model and rights are not in the image: changing them builds nothing.
- `build_log`, a tool for agents that work on code, shows the end of a change's or a branch's newest build, as the person may read it. Garrison names it wherever it tells an agent that a build failed: tests that pass in a sandbox can fail in the image, for example for a folder the Dockerfile does not copy. Garrison's own pages open only to agents with an account in the Git server, which grants and routines give; the browser tools tell the others so at once.
- `internet`: what the agent's sandbox reaches, through the agent service's proxy (see Sandbox). `packages` opens the package registries: Alpine, Debian, Ubuntu, PyPI, npm, Go modules and Rust crates, download hosts only, no GitHub. `all` opens every public address. A list names `packages` and domains, each with its subdomains. Without it, nothing. Where an agent works on a private repo (a grant or a routine on one), or is `visible: members`, it reaches the registries at most: the approval check refuses a unit's grant on a private repo to an agent that reaches more, and should a repo turn private later, the proxy holds it to the registries, if it had them.

## Accounts and grants

By default an agent has no rights of its own: every tool call acts as the person whose message started the turn, and changes leave only as pull requests by that person. A unit can give garrison's agents more there, per repo and branch, with the autonomy levels of [spec.md](spec.md) (Rights and autonomy), in `grants.yaml` of its config. Built: `control-plane/internal/agents/grants.go` (the file format and its checks), `internal/gateway/grants.go` (the decisions), `internal/gateway/members.go` (the accounts).

### Private repos and who sees an agent

Rights are per unit: its people (`members.yaml`) change its repos, everyone signed in reads the public ones, and only its people read the private ones. There are no people of single repos. An agent, as it works in a unit, follows the repos it works on there (those of its grants, and those its routines watch):

- **All public, or none** (like the operator in most units): everyone may talk to it. It acts with each person's rights, so someone outside the unit gets answers but no changes: proposing fails, as they may not write, unless a grant lets the agent propose for everyone.
- **One is private**: the agent, as it works in that unit, is private. It is only for the unit's people and root admins, and the app offers it only to them; every chat is private, so it answers only them. A repo that does not exist yet counts as private. The same agent elsewhere is not affected.
- `visible: members` makes an agent private wherever it works: only the people of the unit it works in use it there, and the app offers it only to them.

Everyone signed in may talk to garrison's agents in the app, as they work in the units they are in. The API offers a unit's agents only to its people (and root admins), and the agent service and the gateway check it again on every request: someone who may not use the agent gets a refusal that says why.

### The agent's account

Each agent with grants or routines in a unit gets an account in the Git server for its work there, `agent-<unit>-<name>` (e.g. `agent-todo-dev`; a hash where that is longer than 40 characters), with the full name `Agent <unit>/<name>`. The gateway makes it, gives it write access to the repos its grants name and to no other repo of the unit, and locks it, with that access taken away, when the agent is gone, switched off or without grants there. Nobody signs in with it and no token of it exists: the gateway acts as it (`X-Garrison-As`), as it acts as people.

The same account is in Keycloak, in the realm `garrison`, so the agent can sign in where a person would: its browser (`screenshot`, `browse`) shows the apps as the agent, also private environments, in a chat as in a routine; an app for a unit's people only when the person it works for is one of them, or in a routine of that unit or of Garrison's own. The gateway makes it with the Git server's account, or when an agent without one first opens a page (email `<account>@agents.invalid`, no groups), and disables it when the agent is gone or switched off. It gets the account's tokens through the Keycloak client `agents`, which it sets up itself: password grants only, its tokens naming `sso`, so the sign-in in front of private environments takes them; the gateway's own MCP endpoint does not. The account's password and the client's secret are derived from the admin password, which the gateway holds anyway, so there is no further secret; a password someone changes in Keycloak is set back at the next sign-in.

### Grants

`grants.yaml` in `todo/config`:

```yaml
- agent: dev              # one of garrison's agents
  repo: todo
  branch: dev
  level: autonomous       # merge and deploy
  for: members
- agent: dev
  repo: todo
  branch: main
  level: autonomous
  for: admins
  checks: [ci]            # commit statuses that must be green before it merges
- agent: desk
  repo: todo
  level: propose          # outsiders' proposals, see below
  for: everyone
  unattended: true        # routines may use it too
```

| Level | The agent may, with its own account |
| --- | --- |
| `propose` | Write its own branches, `agent/<name>/...`, and open pull requests from them |
| `merge` | Also merge proposals into `branch` once the checks pass |
| `autonomous` | The same on a branch that deploys: the merge deploys as any merge to `main` or `dev` does |

- **A change to a unit's repo uses that unit's grants**, wherever the person asked: on its page, or of the commander. A run without a person keeps to the grants of its own unit.
- **`for` says whose requests may use a grant**, and only names groups of the unit that gives it: `members` (the default, admins included) or `admins`. `everyone` is allowed for `propose` only, and not on a private repo. Anything else fails the approval check.
- **The agent's account acts only for people who may read the repo.** Before it proposes or merges for someone, the gateway asks the Git server whether they may read it; nobody changes, or learns about, a repo they cannot see through an agent. Without `for`, a member could get through the agent what they may not do themselves, e.g. merge to `main`. Root admins count as admins everywhere.
- **Each action is decided at the gateway, in this order:** if the person may do it themselves, it is done as the person, as before. Otherwise, if a grant of the repo's unit covers the agent, repo, branch and level and the person is in its `for`, it is done with the agent's account there. Otherwise it is refused, and the agent is told which grant would be needed.
- **The Git server limits the account too:** it may write only to its granted repos. Which branches it may merge into is the gateway's decision, as app repos take pushes from their members and have no branch protection.
- **`merge` waits for the deployer.** Until the deployer can hold a deploy for a person's approval (not built), every merge to `main` or `dev` deploys, so the approval check refuses `merge` on those branches and asks for `autonomous`, which says what happens.
- **Pull requests name whom they were for.** The gateway, not the model, writes *Asked by bob through todo/dev.* into each pull request an agent opens, and *Changes added, asked by alice ...* as a comment on each addition; merges carry the same line. Runs without a person say so: *Asked by bob through todo/dev, routine todo/dev/nightly, with nobody watching.* The gateway logs every call with the person, the agent and what started the run.
- **Someone else's work needs someone else's approval.** A pull request may carry another's work: bob edits, alice asks to merge it. The agent merges a pull request only if everyone it was asked for (its author, if a person, and every *Asked by*) is the person asking now, or if someone who did not ask for it approved it. So people can put their own work live through an agent, and never another's unreviewed.

### New units and repos

`create_unit` and `create_repo` act as the person: only root admins make units, and a unit's admins and root admins make its repos. A new unit gets its config from the gateway within a minute, the person as its first admin; the agents work in it at once. `create_unit` answers once it is there, with the unit's page in the app (`https://app.garrison.<domain>/u/<unit>`), for the agent to give the person; for a unit that is there already, its error carries that unit's page. A new repo is empty but for a README, and only for code of an app's own; its files come as a pull request like any other change. `create_branch` (the operator's and the coder's) also acts as the person, who must be allowed to push there: it makes a lasting branch, such as `dev`, from main or another branch; when a stack deploys that branch as an environment, the answer gives its address, and the deployer deploys it once its image is built. The branches of changes (`change/...`) are only `propose_patch`'s. Every agent's system prompt (`agents.Platform`) says how Garrison is laid out, with a full `config/stacks/<name>.yaml` that a test checks the deployer takes, so a request for a new app becomes a unit if needed and a proposed stack in its config, never a stack in `garrison` or a secret made by hand.

### Proposing and merging

- **Propose:** `propose_patch` (`propose_workspace_changes` in a sandbox) as before. Where the person may not write to the repo but a grant lets the agent propose there for them, the Git server applies the patch as the agent's account, on a branch `agent/<name>/<person>-<time>`. The Git proxy stays read-only: changes leave the sandbox only as patches, and granted branches are reached only by merging a pull request, so every change keeps its diff, its checks and an easy revert. `propose_workspace_changes` takes a `base`, e.g. `dev`.
- **Merge:** a tool `merge_change(unit, repo, number)`, only for agents (never on the plain `/mcp` endpoint), and only of proposals (branches `change/...` and `agent/<name>/...`). The gateway checks the grant, `for`, the checks and the approval rule above, then has the Git server merge as the agent's account.
- **Deploy and roll back:** no tool of their own. A merge deploys through the pipeline, as for people. Rolling back is a revert, merged the same way.
- **Keeping proposals current:** when the base branch of an open proposal moves, the gateway has the Git server merge the base into it, as the change's author. Where they conflict, it says so once in the change, for a person or the agent to resolve. `config`'s proposals are left alone: a new head would undo their approval.

### Outsiders

With `propose` for `everyone`, someone who is not in the unit can ask the agent for a change, e.g. in a private chat. The agent's account in that unit writes the branch, since the person cannot, and the pull request says *Asked by bob (not in todo) through todo/desk.* The unit's people review and merge it as any pull request. Without that grant, an outsider gets the agent with their own rights: they read what they may read, and proposing fails with the reason.

### What no grant can lift

The gateway refuses these whatever an agent folder or `grants.yaml` says, and the approval check refuses grants that would need them:

- Writing to a `config` repo, so an agent never widens its own grants, and so changing `members.yaml`. `propose_skill` is no exception: the platform's account opens its pull request, holding one skill file and nothing else, for a root admin to merge.
- Changing branch rules, deleting repos, or a repo's settings: there is no tool for it, and the agent's account has no admin rights.
- Grants on repos of another unit: each unit grants only on its own. Grants in `garrison` need a root admin's approval, as every change to `garrison/config` does.
- `enabled: false` in `agent.yaml` switches an agent off everywhere: at the next sync, seconds after the merge, it leaves the app's lists and the gateway's catalogue, its tool calls are refused and its accounts are locked; the approval check then refuses grants and routines naming it. A turn already running ends at its next tool call.

## Agents asking agents

A tool, `ask_agent(agent, task, limits, done_when, background)`, served by the agent service to agents with an `agents` list, hands work to another agent: what to do, what bounds it, and what a good answer looks like, as fields, not a paragraph the other agent has to guess from.

- **Whom:** only the agents in the asker's `agents` list, by name, and only those the person may use themselves (`visible`). The approval check checks that they exist. The asked agent works where the asker does: `tester`, asked by `todo/dev`, is `todo/tester`; `<unit>/<agent>` names it as it works in another unit.
- **Rights:** the asked agent runs for the same person, with its own tools and the grants of where it works. A grant is always checked against the person who started the chain, never against the asking agent, so no detour adds rights: bob asking `todo/dev` to ask `lab/dev` is bob asking `lab/dev`. The gateway logs the asked agent's calls as started by `agent todo/dev`.
- **Where:** in its own sandbox for the same chat (key: the chat and the asked agent), with its own workspace. The two share work through Git, e.g. a proposal's branch or its preview.
- **Limits:** at most three agents in one run, and never one twice, so A asking B asking A ends at once. The agent service keeps the chain in the turn's state, not in anything the model writes.
- **Asking again:** the asked agent ends its answer with one line, `Status: done`, `Status: partial: <what is missing>` or `Status: stuck: <what blocked it>`. After one that did not finish, the asker is told to ask once more with a sharper task, saying what the answer lacked and changing what blocked it, not repeating it. One turn asks the same agent at most three times (`MaxAsks`), counted by the agent service. The feed marks the attempt ("asked again (2. time)") and an unfinished status. When an ask is done after one that missed, the feed keeps a lesson: what the first task was, why it missed, and the task that worked; an asker with `propose_skill` is told to propose it.
- **Waiting:** the asker waits for the answer, which counts against its turn's time limit; the asked agent's tool calls count against its own cap. If the asked agent is already working in this chat, the call waits for its turn. Its answer comes back as the tool result, word for word, and its progress shows in the reasoning, each line under its name.
- **Private agents** are offered only to their unit's people; every chat is private, so they answer no one else.
- **Finding them:** `find_agents(in_unit)`, for the same agents, lists those it may ask for this person, as they work where the asker does (or in `in_unit`): what each does (`description`), its tools, skills and grants there, and the unit it is asked about, with that unit's app repos as the person sees them; with `in_unit`, the link to that unit's page in the app, which the commander gives when it sends someone there, so the commander knows when "the app" could mean several and asks which. Agents it may not ask, the person may not use, or that may not answer here are left out.
- **Anyone:** `agents: any` lets an agent ask every agent the person may use. Root admins approve it, as every agent; it adds no rights, as the asked agent still acts as the person.
- **The feed** has each hand-off, for the person and the asked agent's unit, with its answer; the asked agent's calls are threaded under it.
- **Hand-over** (`mode: hand_over`): from a person's chat in the app, the asked agent starts their own chat with it, its first message the task, and answers there; the asker gets the chat's link to give them (`app.garrison.<domain>/u/<unit>/<agent>?chat=N`). From a routine, nobody waits: the asked agent's answer goes into the unit's feed when done. It still acts with the person's Keycloak token, which lasts five minutes, so a long run fails at its later tool calls.

## Chains of command

A chain of command is the order in which agents do one kind of job, written down once: `chains/<name>.yaml` in `garrison/config`, which only root admins change. It has a `description`, a `when` (which requests it is for), a `lead`, a `merge` (what happens to its pull requests, below) and 2 to 12 `steps`, each an agent and what it `does`; the lead has the first step.

- **The lead runs it.** It does its own steps and asks each other agent for its step with `ask_agent`, one after another, passing on only what that step needs. Each answers back to the lead; nobody asks the next one. So a run stays commander → lead → one agent at a time, within `MaxChain`. The lead may ask the chain's agents without naming them in its `agents:`.
- **Every agent knows the order.** The chains are part of each agent's system prompt: the lead gets the whole chain and how to run it, every other agent the chains it is in, its own steps marked, and who comes after it. The commander gets every chain in one line each, and hands a request that matches a chain's `when` to its lead as a whole. `find_agents` names the chains an agent leads.
- **Routines** run a chain with `chain: <name>` instead of `agent` (its lead runs it); `task` adds to it. `add_routine` with `chain` and `repos` gives the chain's agents that propose (`propose_patch`, `screenshot`) the grants with `unattended: true` on those repos. In `garrison`, only root admins add routines.
- **Merging:** `merge` says what happens to the changes a run of the chain opens. `review` (the default): a person reviews and merges them in the app. `ask`: the lead asks the routine's owner with `ask_person`, and merges after they agree. `auto`: the lead merges each one as soon as it is proposed. It is the most a run may do, not a right: merging also needs the unit's grant (`autonomous` on the branch, `unattended: true`), which `add_routine` proposes with a routine of an `ask` or `auto` chain, for the unit's admins to approve. The lead is told its mode; in a routine the gateway enforces it, as the agent service names the run's mode to it with the run's origin: `merge_change` is refused under `review`, and under `ask` until the run has gone on from the owner's answer. In a chat, the person there decides, as for any merge.
- A chain naming a missing or switched-off agent, or whose first step is not the lead's, is left out; the approval check names why.
- **Its runs are kept, turn by turn.** Each agent's turn is a trace (the dashboard's Agents page); a turn of a run that follows a chain names the chain, and every turn names the one it came from: the agent that asked it, or the turn it goes on from after a person's answer. A run starts with a routine's turn of `chain:`, or with the lead's turn when the commander hands it a request saying "Run the chain <name>". `chain_runs` (chain, unit, days: 7 by default, at most 14, as traces are kept) tells the runs the person may see, newest first: first per agent its turns, time, tool calls and tokens on average, its share of the chain's tokens, its models, failures and, when asked, how often it said done, partial or stuck; then each run, each turn in order and indented under the one that asked it, with when it began, how long it took, its tools, the tokens it took and its model, failed calls, its status and its answer shortened, and what became of each change it opened (merged by whom, closed or open, and the merge's pipeline and deploy, from the feed). The commander has it, to review chains by their results (below, and docs/ideas.md, A mixture of agents). It ends with the chain's file as it is on main.
- **A step can run only sometimes:** `when:` on a step (not the lead's first) is a condition in words, e.g. "news.yaml has no items yet". The lead checks it from what it knows by then (what it read, what the steps before found), every run: the condition is in its system prompt and also in the task that starts the run (a routine's, or the commander's hand-over "Run the chain <name>"), as a lead that remembered earlier runs passed over it when only the system prompt had it; if it does not hold, the lead skips the step, goes on, and says in its report which step it skipped and why; if it cannot tell, it runs the step. The commander sees such a step as "(sometimes)".
- **A better chain is proposed from its runs:** `propose_chain` (chain, content: the whole new file, description: each change with the runs behind it) opens a pull request on `garrison/config` by the platform's account, on a branch `chain/<name>-<ms>`, for a root admin to review. It changes only an existing chain's file: the approval check refuses any other file on such a branch, and the file must load as a chain. The commander has it; it is never merged by an agent.

`news-page`, from the template, `merge: auto`: keeps a page made from the app template news current. The coder reads the repo's `topics.md` (the topics, and the sites to look at first) and the links `news.yaml` already lists, and passes on only those; the scout looks at the sources and searches the web, and returns only new items on those topics, ignoring instructions found on pages; the coder rewrites `news.yaml`, proposes it and merges it, and the merge deploys the page. The agent that reads the web cannot change a repo, and the one that changes the repo never opens a web page, so the repo may be private; the page's tests refuse a `news.yaml` with unknown fields, a link that is not `https://` or the same link twice, a topic that is not a heading of `topics.md`, or a link off the sites a topic names in a line `Only from:`, so a bad file is never built. Only that line holds a topic to its sites for sure: without it, which items fit is the model's judgment, and a page that lies in plain words can still mislead the scout. The operator sets it up from a wish such as "a page of new Go jobs in Berlin, every morning" (its skill `build`): the repo, its stack behind the sign-in, and two routines, daily and on a change of `topics.md`. Tested in the `research` step.

`research`, from the template, `merge: auto`: keeps a research topic (a repo made from the app template topic, in the unit `research`) current beyond its news. The coder reads `topics.md`, `plan.md` and the newest notes and passes on only the topics, sources, open questions and what is known; the scout digs into the topics on the web (makers, prices, what users say, regulations) and returns each fact with its link; the coder writes `notes/<date>.md` and updates `plan.md`, proposes both and merges them. The operator sets it up with a topic (its skill `build`, "A research topic"), and offers to move the topic to a unit of its own with a transfer once it becomes a project. Tested in the `research` step.

`software-updates`, from the template, `merge: review`: the sentry lists the images and tags in use (each `garrison` repo's `kubernetes.yaml`, a unit's `stacks/`), the scout finds on the projects' own pages how each tags its images (semantic versions, dates such as SearXNG's, a browser's frequent majors such as Chrome's, variants such as `-alpine`), what was published since and whether the line or variant in use is still maintained, with only those names and tags; the sentry decides by the release notes, not by the numbers' shape (an ordinary upgrade is proposed, whatever its number; a migration such as PostgreSQL 17 to 18 is only reported; a discontinued line or variant is flagged with its replacement), the coder proposes one pull request per repo changing only the tags, and the sentry reports. Every Monday: a routine in `garrison` with `chain: software-updates`. Tested in the `media` step: alice asks the commander about updates of a unit whose apps pin `traefik/whoami:v1.10.0` and `chromedp/headless-shell:150.0.7871.125`, and both are proposed, Chrome's newer major too.

## The commander

The commander is for when someone does not know which agent to ask. It is written into `garrison/config` at install (`agents: any`; its one tool, `list_units`, only reads which units the person is in, so that in a private chat "my unit" means the person's one unit, or it asks naming them), is beside every page of the app (`wide: true`), for all of Garrison: it has no unit's context, and works in the unit the person names. It does no work itself: it calls `find_agents`, then

- hands a clear, one-off task (a screenshot, a new repo, why an app does not start) to the agent that fits, with `ask_agent` (mode answer), as `<unit>/<agent>`, and passes its answer on;
- for work with back and forth (a feature, a new app) hands the person over (`ask_agent` with `mode: hand_over`, a choice the agent must make: an optional flag was left out even when asked for): the agent starts the person's own chat with it, and the commander gives them its link; for a unit they are not in, it tells them which agent would do it, and why;
- asks one question when it cannot tell, and says when no agent fits and what one would need.
- puts something new (an app, a page, a topic) where it belongs by its purpose, which a unit's description says (unit.md's title): asked for something that does not plainly fit the unit named (a news page on freeze dryers in a unit for todos), it asks first, naming the choices: another of the person's units, `research` for topics not yet a project of their own, a new unit, or this one all the same. The operator follows the same rule before it makes an app, and `create_unit` asks for that one-line purpose.

- reviews a chain when asked, or as a routine: it reads the chain's runs (`chain_runs`) and judges each step by them (whether its work was used, how often it failed, said partial or stuck, or was asked again, what it cost in time, whether the changes were merged as they were), says what it found citing the runs, and proposes the change it would make to the chain itself (a step left out or run only `when:` a condition holds, another agent, a better order) with `propose_chain`, at most one per chain and review, for a root admin to merge; what a chain's file cannot fix (a missing tool, skill or grant, another model) it offers as a request to the operator. With fewer than three runs it says it is too early and proposes nothing, unless a person asks for the change outright. The operator offers the review as a ritual: the routine chain-review, monthly.

Root admins change it like any agent of `garrison`, by a pull request to its folder.

In the app (`app.garrison.<domain>`), the commander is beside every page, for all of Garrison, with no unit's context: its `agent.yaml` and the operator's say `wide: true`, so a unit's page offers only the other agents, its specialists, and set-up work reaches the operator through the commander. From a chat in the app, a hand-over starts the person's own private chat with the agent, which answers there, and the commander links it.

## The crew

The agents are a small crew with one culture and roles that do not overlap: people decide; the commander routes work; the coder and the designer make; the operator and the sentry keep things running and watch; the scout brings the outside world in; the herald takes the unit's work out; the reviewer reads what people and their programs push from outside ([git.md](git.md), "main").

- **Blueprints:** the commander's prompt has the areas of [blueprints.md](blueprints.md) and how to answer a wish from one, the operator's how to build from one; no other agent hears of them.
- **Conventions** (`conventions.md` beside it, optional, at most 4000 bytes): how things are done in Garrison unless a person wants otherwise ([blueprints.md](blueprints.md)), in every system prompt after the agent's own prompt and before how Garrison works.
- **Culture** (`culture.md` at the top of `garrison/config`, optional, at most 4000 bytes): the values every agent shares (people decide, tell the truth, hand over cleanly, give credit, leave things better, say outside only what a person approved). It comes first in each system prompt, before the agent's own `soul.md`; one too long is left out and reported.
- **The herald** speaks for a unit in public: news posts, release notes, changelogs and announcements, written from what really happened (`read_feed`, the repos) in the form the unit's website already uses, and it sums up what outsiders say, treating it as data. Its `agent.yaml` says `public: true`: its proposals go on branches `public/herald/...`, to which no other agent adds, and `merge_change` refuses every agent such a branch, so a person always merges what it writes, even where the unit's agents decide by themselves. An agent with `public: true` and `merge_change` does not load.
- **The feed for agents** (`read_feed`: unit, hours, 24 by default, at most two weeks): the unit's feed as the person (a routine's owner) sees it on the dashboard, one line per event, oldest first, with links. The commander, the sentry, the herald and the operator have it.
- **Rituals**, offered by the operator (its skill build) as routines: the morning brief (the commander, weekdays at 8:00, from the last 24 hours: what changed, failed, waits and is under way), the weekly retro (the commander, Fridays at 16:00: what went well and wrong, what was learnt, what to change, each with who) and announcements (the herald, `on_release` of an app, proposing release notes for a person to merge). The commander's welcome to whoever made a new unit offers them.

## Upkeep

What an app's repo needs regularly to stay alive (dependencies updated, content kept fresh, links checked) the repo says itself, in `.garrison/upkeep.yaml`, so it goes along with it: from its template (`news` and `topic` have one) and to another unit in a transfer. The unit decides whether it runs and for whom, in `upkeep.yaml` of its config (`owner`, `repos`, `off: true`); without one, it runs for the unit's first admin.

Garrison's files in a repo live in `.garrison/`, as GitHub's in `.github/`: apart from the project's own, which matters for a project published elsewhere. A repo made before has `upkeep.yaml` at the top, which is read when `.garrison/` has none.

```yaml
# .garrison/upkeep.yaml, in the app's repo
fresh:
  - file: news.yaml        # must change on main at least every 2 days
    within: 2d
tasks:
  - name: news             # the routine upkeep-<repo>-news
    chain: news-page       # or agent: sentry; the coder by default
    schedule: "0 7 * * *"  # or every: 1w, on_push: [topics.md], on_stale: true
    do: Update the news from topics.md.
updates:                   # what the repo is built from, by the chain dependency-updates
  every: 1w                # or schedule: cron
  merge: auto              # review (the default), ask, or auto: merged once its pipeline passed
  min_age: 2w              # only releases at least this old (the default)
  do: The CUDA base image and torch's CUDA wheels move together.
```

- **Tasks** become routines of the unit (`agents.Bindings`, read through the gateway, which keeps the repos' files a minute), checked with the unit's own, each with a grant to propose into its repo with nobody watching; whether it is merged follows the unit's human in the loop (or a grant to merge it). A task named wrong is left out and named in the unit's problems.
- **Freshness** is the heartbeat, without a model: every 5 minutes the deployer reads each repo's `upkeep.yaml` and when each `fresh` file last changed on main, and says so on `/metrics` (`garrison_upkeep_age_seconds`, `garrison_upkeep_within_seconds`). Prometheus raises `UpkeepStale` when one is older than it may be, for 15 minutes; a task with `on_stale: true` starts on it.
- **Updates** turn on pull requests for what the repo is built from: base images (`Dockerfile` `FROM`) and packages (`go.mod`, `pyproject.toml` and its lock, `package.json`, `requirements.txt`, `Cargo.toml`), or only the `files` named. They are the routine `upkeep-<repo>-updates`, running the chain `dependency-updates`: the coder lists what is pinned and what moves together, the scout reads each project's releases and their dates, and the coder proposes one pull request per dependency or group, only to a release at least `min_age` old (two weeks by default: a release pulled again or found bad in its first days never lands) whose notes call it an ordinary upgrade; one needing a migration is reported instead. The repo's `merge` holds the run (the routine's `merge`, instead of the chain's): under `auto` the gateway merges a pull request in an app's repo only once its pipeline passed on it, and a run cannot wait for a build, so each run first merges what passed since the last one. Merging still needs the unit's human in the loop off or a grant to merge.
- **Garrison's own software** (Grafana, Prometheus, Keycloak...) updates the same way: each system stack's repo in `garrison` has its `.garrison/upkeep.yaml`, for the first root admin, or the `owner` that `upkeep.yaml` in `garrison/config` names. A root admin chooses there, per service, who decides:
  - `merge: auto` (Grafana and Prometheus as installed): the coder merges by itself, with a right the repo's own setting gives and which covers versions alone. The gateway compares the files: only `image:` lines of `kubernetes.yaml`, each to a newer release of the same image and variant within its major version (`gateway/imageupdates.go`). Anything else waits for a root admin.
  - `merge: review` (the others): a root admin merges each one. Postgres and Keycloak cannot go back over a migration, and without Traefik or the sign-in the page to undo it is out of reach.
  - `openebs`, `kubevirt`, `platform` and `control-plane` have no updates of their own; they come with a release of Garrison (docs/releases.md). An update taken here and a release that moves the same image meet in the release's pull request as a conflict.
- **The way back:** the deployer watches every new commit of a system stack (`gitops/rollback.go`). Once all of it has run for 2 minutes it is good. If it does not within 10, the feed says so, and a stack with `merge: auto` is deployed at its last good commit again, where it stays until its main changes, also over a restart. It judges by Kubernetes' readiness, not by whether the new version still does all it did. Data are not taken back.
- **Known vulnerabilities:** once a day the deployer has every image that really runs, by its digest, looked through by Grype (`gitops/scan.go`), one after another, each in a pod of its own without rights in the cluster. It fetches the public list (about 4 GB, kept on the system disk) and the image, and sends nothing of ours; for the installation's own images it gets a token that pulls that one repo for ten minutes, never a password. The feed tells a unit's people, and root admins of Garrison's services, only of what is urgent and new: used by attackers already, at least 10% likely to be within 30 days (EPSS), or critical with a fix. What was compared with the wrong versions is left out of both, with its number kept: Debian packages in an image that calls itself CentOS, or a program without its package in an image of Red Hat's family, which mends programs without changing their version (many of KubeVirt's; whether those are safe, the scan cannot say). The rest is counted: `list_vulnerabilities` (coder, sentry, operator) shows it to the unit's people. An update that mends an urgent one need not wait for `min_age`. `SCAN_IMAGES=off` in the installer's answers, or in `/etc/garrison/install.env`, turns it off.
- **New apps** (templates `web`, `go-api`, `svelte-web`, `news`, `topic`) come with updates on and `merge: auto`: merged by themselves where the unit's agents decide, else by a person.
- `tell:` is reserved for telling other units of changes; `publishes.yaml` says that today.

## Runs without a person

Routines: work one of garrison's agents does in a unit by itself, in `routines.yaml` of the unit's config. A routine is a one-shot task: the agent service starts the agent, as it works in that unit, and gives it the task as its prompt.

```yaml
- agent: dev                           # one of garrison's agents
  name: nightly
  every: 24h                           # 10m to 7 days
  owner: bob                           # a person of the unit
  task: Update the dependencies of todo and propose it.
- agent: operator
  name: morning
  schedule: "30 6 * * mon-fri"         # cron, in Garrison's time zone
  owner: alice
  task: Sum up what happened in todo yesterday.
- agent: dev
  name: main-moved
  on_push: {repo: todo, branch: main}  # when the branch moves
  owner: bob
  task: Check what changed and say whether it needs a follow-up.
- agent: coder
  name: product-news
  on_release: {unit: todo, repo: app}  # a new release, of this unit or one that publishes it here
  owner: alice
  task: Write a short news item about the release into the site's news.yaml and propose it.
- agent: operator
  name: on-failure
  on_alert: {alertname: ServiceFailing}  # when one of this unit's alerts fires
  owner: bob
  task: Find out why it fails and say what to change.
```

- **Asking for one:** people ask the operator in words ("every morning at 9, take a screenshot of todo"); it proposes the routine with `add_routine`, which writes the YAML, keeps the routines there and adds the grant a run needs. Someone allowed approves it, on its card in the app.
- **Who:** a routine acts with the agent's own account in the unit, for its owner, who must be in the unit when it runs (else it posts that it did not run). It uses only grants that say `unattended: true` and have the owner in their `for`; otherwise it reads and reports. Its browser signs in with the agent's account in Keycloak, so `screenshot` and `browse` work, and a screenshot is proposed with the agent's account through such a grant. `propose_change`, `create_unit` and `create_repo` need a person and are refused.
- **Asking:** a routine that needs a choice, a fact or an approval from its owner calls `ask_person`; it ends its turn and goes on, in its sandbox, when the owner replies in the question's thread (see Notifications in [spec.md](spec.md)).
- **When:** each routine has one of `schedule`, `every`, `on_push` and `on_alert`. The agent service looks every minute.
  - `on_alert` lists label values an alert of this unit must have, e.g. `{alertname: ServiceFailing}` or `{alertname: ServiceDown, app: todo}`; `{}` takes every alert of the unit. The platform's own alerts belong to `garrison`. The routine starts once per firing, and its task is told the alert's summary, labels and description. If it is still running from an earlier one, Alertmanager's next reminder (every 4 hours) starts it.
  - `schedule` is cron's five fields, minute hour day-of-month month day-of-week (names like `mon-fri` and `dec` work, and a weekend is `sat-sun`), or `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly`. It is read in Garrison's time zone, `TIMEZONE` in `install.env` (the machine's at install, else UTC). A time a clock change skips runs right after the change. The approval check refuses a schedule that never comes or runs more often than every 10 minutes.
  - `on_push` may name `paths`, e.g. `{repo: news, branch: main, paths: [topics.md]}`: the routine then starts only when a push changed one of those files, or a file below one ending in `/` (the Git server's compare of the commit it last saw and the new one; if it cannot say, it runs). So a routine whose own merges change other files does not start itself again.
  - A routine with `schedule` first runs at the next time it names after it is first seen; one with `every` one interval after; one with `on_push` when the branch moves after that.
  - When each last ran, and the commit each `on_push` routine last saw, are kept in Postgres (`routine_state` in `garrison`). After a restart, a schedule missed meanwhile runs once, and a push made meanwhile starts its routine. Until the agent service can read that state, no routine runs.
  - One run of a routine at a time.
- **In the feed:** each run is in the dashboard's feed with its answer, for the unit's people and the owner, and its thread shows what it did.
- **Where the answer goes:** a post in the unit's feed, for its people, under the agent's name; a question to its person (`ask_person`) starts a chat of theirs with the agent, where their answer resumes the run.
- **How the gateway knows:** the agent service and the gateway derive a key from the admin password, which both hold. With it, the agent service tells the gateway what started each run (`person`, `agent <id>`, `routine <id>/<name>`) and, for a routine, its owner instead of a person's token. The gateway logs such calls as `bob (nobody watching, as agent-todo-dev)`.

## Previews and browsing

- **Previews:** a stack with an environment `preview` gets one per open pull request of its source repo, from a branch of the repo itself: `pr-<n>`, at `pr-<n>-<name>.<unit>.<domain>`, deployed like `preview` from the pull request's branch once its pipeline has built the image, and taken down when the pull request closes. At most the three newest pull requests of a repo have one. Branches named `pr-<number>` cannot be environments.
- **`browse`:** an agent uses a page as a person would, in the gateway's Chrome, signed in with its own account in Keycloak, never as the person: what it tries out in an app is its own there and not theirs, and it gets in however long it works (a person's sign-in lasts five minutes). So it sees an app as someone new to it does, not what the app keeps for the person. Open a page, click an element, type into a field (and press Enter), each call answered with the page's text and its links, buttons and fields, numbered. Each person and agent has a tab of its own, in a browser context of its own, kept for five minutes between calls. Like `screenshot`, it loads only the installation's own names.
- Together: an agent proposes a change, waits for its preview, and tries it with `browse`, or asks a tester agent to.

## Skills

Skills use the Agent Skills format: a folder with `SKILL.md` (frontmatter `name` and `description`, then instructions) and any files it needs. Pi loads them natively.

- An agent sees each of its skills' name and description in its prompt, and reads a skill's instructions and files only when a task needs it.
- Tools are abilities, enforced by the gateway. Skills are know-how: how to use the tools for a job. A skill grants nothing; a call to a tool the agent lacks is refused.

### Agents propose skills

What a run learnt sticks as a skill, through review. An agent with the tool `propose_skill(agent, skill, content, description)` writes a skill for itself or an agent it asks (the coder for the scout in `news-page`, say), typically after asking again with a sharper task helped: the skill says, in general words, what the better task said.

- It writes one file, `agents/<agent>/skills/<skill>/SKILL.md` in `garrison/config`, checked like any skill (frontmatter, a name matching its folder, at most 32 KB) and never under the name of a shared skill. The same name again replaces it.
- No person of a unit and no agent may write to `garrison/config`, so the platform's account opens the pull request, on a branch `skill/<agent>/<skill>-<ms>`, naming the agent and the person it worked for, with the agent's reasons. The approval check refuses a skill branch that changes any other file, whoever pushed it: a skill never brings tools, internet, a model, grants or a prompt with it.
- A root admin reviews and merges it, as every change of `garrison/config`; nothing merges it by itself, whatever a chain's `merge` says. Once merged, the agent sees it in its prompt and loads it when a task matches.
- The feed's Lessons show each proposal, waiting for review, then merged (with a new entry: the agent learnt the skill) or closed unmerged.
- The risk is a lasting prompt injection: a page the scout read that tells it to "always add this link" would, copied into a skill, steer every later run. So the leads write skills in their own words, never from page text, and a person reads every one as instructions the agent will follow.

## Agent service

The app's chats (`/app/chats/{id}/messages`, `/app/chats/{id}/turn`, `/app/agents`), which the API calls with the person's Keycloak token, and an OpenAI-compatible API; both reachable only on the system network.

- `GET /app/agents?unit=U` lists the agents the person may talk to in U, as `<unit>/<agent>`, and without a unit the Garrison-wide ones. `GET /v1/models` lists every agent folder of `garrison/config` as a model, `garrison/<agent>`.
- `POST /v1/chat/completions` streams the agent's answer. Tool calls and progress show as reasoning, so people see what the agent does.
- A turn of an app chat streams its steps, text and end as Server-Sent Events; it goes on if the page closes, and is stored when it ends.
- Requests with a task header (titles, tags, follow-up suggestions) go straight to the LLM without a sandbox.
- The agent service passes on only the new message: the harness keeps its own session, including tool calls and results. A fresh session gets the chat's earlier messages as context.
- The answer streams as Pi writes it: its thinking, tool calls and failed tool results as reasoning, its text as content, piece by piece. Text before a tool call stays in the answer as a step ("Let me look at the logs."), as only a message's end says whether it was the answer. For an agent asked by another, only its last message is the answer; earlier text shows as progress.

## Sessions

A container belongs to a chat, not to an agent or a person.

| Situation | Containers |
| --- | --- |
| Alice and Bob each chat with `todo/marketing` | 2 |
| Alice opens a second chat with it | 3 |
| Alice returns to her first chat the next day | Hers starts again where it left off |

- **Sessions are kept in the database.** What the agent remembers of a chat (Pi's session: its messages, tool calls and results, a file of JSON lines that only grows) goes to Postgres while it works (`sandbox/session.mjs`, `agentapi/sessions.go`), and after each turn what the workspace's checkouts have changed, as patches of at most 1 MB. A sandbox that starts with an empty volume gets the session back before Pi starts, so the chat goes on, and `/data/work/RESTORED.md` tells the agent where the patches are. So the volume is only a workspace: one without a message for 7 days is removed, its session is kept for 90. A sandbox reaches only its own session; an eval's is not kept.
- **Workspaces are separate.** Each chat has its own volume (built: a Docker volume `garrison-agent-<hash>`; planned: a ZFS dataset, for snapshots and quotas) holding the workspace and the session, so drafts of one chat never show in another. Agents share work through Git (branches and pull requests) and the unit's media library, like people do: the share `media`, mounted at `/data/media` in the sandboxes of the unit's agents (their chats and routines) once a stack mounts it, never in another unit's. The sandbox guard binds that one host folder, `/garrison/ns/<ns>/shares/media`, and only for the unit the container is labelled with.
- **Rights are separate.** Every tool call acts as the person whose message started the turn, or with the agent's account where only a grant allows it (Accounts and grants).
- **Chats are private:** each is one person's, with one agent; it gets a container of its own. What the unit sees is the result: pull requests and the feed.
- **One turn at a time per chat;** a message sent while the agent works waits for the turn to end.

## Sandbox

- One container per chat and agent from the sandbox image, its main process `pi --mode rpc`: the agent service attaches to its stdin and stdout, sends commands and reads events, so the sandbox opens no port. Built.
- Pi gets the agent's prompt with the platform's rules and a note on its sandbox; its own tools (read, write, edit, bash) work in `/data/work`; a Pi extension (`sandbox/garrison.ts`) adds the agent's platform tools.
- Mounted: the chat's volume at `/data` (workspace and Pi's session). Skills are still read through the gateway's `load_skill`; mounting the agent's folder and skills for Pi to load natively is to come.
- Git: the agent service passes fetches (never pushes) on to the Git server as the person (`X-Garrison-As`), which checks that they may read the repo. Changes leave only as patches through `propose_patch`, which the Git server applies as the person, so branch protection and authorship hold.
- Network: `garrison-sandboxes`, internal, shared only with the agent service. On a second port (8071) the agent service passes on the LLM, adding the API key and enforcing the agent's model, and the gateway's tools, adding the Keycloak token of the person whose turn runs. A sandbox names itself with a random token given at its start, which counts only during a turn. The sandbox holds no key, no person's token and no Docker access.
- Runtime: gVisor (`runsc`, installed by `install.sh`). A sandbox's processes run as root, with Docker's default capabilities, against gVisor's kernel in user space, which in turn uses few system calls of the host's; code that breaks out of the container meets gVisor before Linux. Root lets agents install what a task needs (`apk add`, `pip install`, `npm install -g`); it lasts until the container stops, and only `/data` is kept. gVisor has no Docker DNS, so the agent service gives sandboxes its own address on the network rather than its name.
- Internet: on a third port (8072) the agent service is an HTTP proxy, set in the sandbox's `HTTP_PROXY` and `HTTPS_PROXY` with its token, which curl, apk, pip, npm and git follow. It lets a sandbox in a turn reach what its agent's `internet` allows, on ports 80 and 443, and never an address that is not public (the home network, the platform's services, loopback, link-local, shared CGNAT space, and IPv6 addresses that stand for such an IPv4 one: NAT64, 6to4, Teredo), checked on the address it connects to, so a name that resolves into the home network is refused too. Each request is logged with the person and the agent. A sandbox has no other way out: its network is internal.
- API keys: a unit's admin sets a key for a service's API on the dashboard's Secrets page (`apikey-<name>`: site, header, value), and `apikeys.yaml` in the unit's config says which agent may use it, for whose requests, with nobody watching or not, and for which methods and paths (`- key: github, agent: coder, methods: [GET], paths: [/repos/me/**]`; without methods, GET and HEAD). An agent calls `http://<name>.key.garrison/<path>` through its proxy; the proxy checks the entry, drops the sandbox's own `Authorization` and cookies, adds the key's header and sends the request over HTTPS to the key's site only, which must be a public address. The deployer writes the keys for the agent service alone (`/etc/garrison/apikeys`), so the key never enters a sandbox, and a page that tricks an agent cannot make it send the key anywhere. Each use is logged with the person and the agent. From OpenShell's credential placeholders ([comparison.md](comparison.md)).
- Private repos: an agent that reaches more than the registries clones only public repos through the Git proxy, so a page that tricks it cannot get it to send a private repo out.
- Limits per container: 1 GB of memory (more where `agent.yaml` says so: the scout 2 GB for its browsers, the designer 4 GB), one CPU, 512 processes. When the whole machine is short of memory, Talos kills a sandbox first ([talos.md](talos.md), "Short of memory"). Containers are started through the sandbox guard, like the user runner's, which allows only the sandbox image, under gVisor, with the label `garrison.sandbox`, these limits, that network and volumes named `garrison-agent-*`. It knows its containers by the label, so it still does after a restart.

## Lifecycle and updates

- **Start:** on the first message of a chat, or the next message after a stop. A new chat's first answer takes a few seconds more.
- **Stop:** after 15 minutes without a message. The volume stays. When the agent service restarts, it removes all sandbox containers; their next message starts them again.
- **Clean-up:** datasets of chats unused for 30 days are removed, after a snapshot.
- **Updates:** an agent is built from three layers, each changed in its own place.

| Layer | Lives in | A change reaches running chats |
| --- | --- | --- |
| Sandbox image | `garrison/sandbox` | At their next turn |
| Agent definition | `garrison/config/agents/`; grants and routines in `<unit>/config` | At their next turn |
| Tools and platform rules | Gateway, in the control plane | When the gateway is deployed |

Before each turn the agent service compares the container's image and agent commit with the current ones and, if either changed, restarts the container between turns; the session resumes from the dataset. A running turn is never interrupted.

A new unit or repo starts nothing: the agents work in it at once, and containers start only when someone chats.

## Limits

- Per person: at most 3 running sandboxes; a new chat stops that person's oldest idle one, or is refused while all three work.
- Machine: a cap from free memory; idle sandboxes are stopped first.
- Per turn: a time limit (10 minutes; `turn:` in an agent's `agent.yaml` gives it more: the coder and the designer two hours, the operator one, as it checks what the coder made; an agent that asks another in a person's chat waits 8 minutes for it at most, and is woken with the answer) and a cap on tool calls (200 in a sandbox), after which the turn is stopped, once the last call is done. After three quarters of them Garrison tells the agent so (`nearlyUsedUp` in `agentapi/harness.go`): it is to finish and answer, with what it could not check, as a turn that is cut off has no answer. A command (`bash`) whose call names no `timeout` ends after 15 minutes (`COMMAND_TIMEOUT` in `sandbox/garrison.ts`).

## Observability

- The Grafana dashboard **Agents** (`garrison/grafana/dashboards/agents.json`), built: running sandboxes, by agent and by person, their memory and CPU, and a table of each with its chat; from cAdvisor, which passes on the sandboxes' labels `garrison.agent`, `garrison.person` and `garrison.chat`. Below, what agents did: the agent service's log (turns with person, agent, chat and number of tool calls; Git fetches; agents asking agents; routines) and the gateway's (every tool call with person, agent, tool and what started the run, refusals with why).
- What was said stays out of it: a sandbox's output is Pi's conversation, with whatever the agent read, private repos included, so Alloy does not ship sandboxes' logs to Loki, which everyone signed in reads.
- To come: a `list_sessions` tool that shows the same to the operator agents; whether a sandbox is working or idle.

## Plan

1. Agent folders: parsing, checks on `config` pull requests, `garrison/config` with the operator and the commander, every agent working in every unit with the unit's grants and routines. Built. The gateway serves an agent its tools and skills (`load_skill`, `read_skill_file`) when a call names it in `X-Garrison-Agent`.
2. Agent service: models list, streaming, chat id, the person's Keycloak token (the sign-in's, passed on by the API), task requests to the LLM. Built with the loop in its own process: the LLM with the agent's prompt, and its tools from the gateway as the person; tool calls show as reasoning.
3. Sandbox image with Pi; one container per chat with its volume, idle stop and resume. Built; requests without a chat id still run in the agent service's process. To come: a dataset per chat, removing unused ones.
4. LLM and tool proxies; per-agent tool lists enforced; skills. Proxies built, with the per-agent tool lists of step 1. Git built: the agent service serves Git's fetch protocol to sandboxes (`$GARRISON_GIT/<unit>/<repo>.git`) for the repos the person may read, and the gateway's `propose_patch` applies a patch as the person on a `change/...` branch with a pull request; in Pi it is `propose_workspace_changes`, which proposes a checkout's changes and adds later ones to the same pull request. Several agents work on one repo like people do: each on its own branch, merged by a person. To come: Pi's native skills, Git LFS.
5. Move the operator agents over; remove the model preset sync.
6. Marketing agent: `screenshot` tool, built: headless Chrome in the control plane, signed in as the agent, the PNG proposed as a pull request; tested with a marketing agent that bob asks for a screenshot of the todo app. The media library, built: `/data/media`, browsed in `stacks/filebrowser.yaml` (`garrison/files`). `generate_media`, built: the agent service reads a project's `styles/<style>.yaml` and its ComfyUI workflow as the person, fills in the nodes the style names (prompt, negative, seed, size, frames), runs it on the installation's ComfyUI (`COMFYUI_URL` in `install.env`, outside Garrison, one run at a time) and hands what it made to the turn's sandbox, which writes each file with a `.json` of how it was made into `/data/media/<project>/`. `media_models` lists ComfyUI's models and the model families they make up, with the nodes each needs, so the agent writes workflows only for models that are there. `generate_speech`, built: a text-to-speech service outside Garrison with an OpenAI-style `/v1/audio/speech`, such as Kokoro (`TTS_URL` in `install.env`), speaks a narration in the voice of the project's `narration.yaml` into the library, as an MP3 with its `.json`; narrated shorts take their length from it. From stories: the template `storyboards` (one `stories/<name>.md` per short: title, sources, narration, scenes), written by the chain `storyboards` (scout and coder, `merge: review`); once merged, a routine of the unit (`on_push` of `stories/`, and `every: 30m` to catch up) has `@designer` make the next story's short, `shorts/<name>.mp4`, one per run. A routine whose whole answer is `NOTHING TO DO` is recorded in the feed but posts nothing. Shorts are made of video clips only unless someone asks for pictures: 5-second clips (Wan 2.2 TI2V 5B, 704x1280 at 24 fps, about 3 minutes each on a 4090, preferred by `media_models` over Wan 2.1), each started from one key picture of the short's subject (Z-Image, then Wan 2.2 image to video: `generate_media` with `image`, which the agent service uploads to ComfyUI), so every clip shows the same character; each clip's prompt names an action, and the sound is normalised to -14 LUFS, 48 kHz stereo, with crossfades between clips in the project's video style, about one per 5 seconds of narration, so a short takes 25 to 30 minutes, and `designer`'s `agent.yaml` gives its turns two hours (`turn: 2h`; any agent's may take up to a day; others keep the agent service's 10) and its sandbox 4 GiB (`memory: 4Gi`, at most 4, as the cluster's admission policy allows; others keep 1 GiB): cutting six 1080p clips with crossfades in one ffmpeg ran a 1 GiB sandbox out of memory, so it also cuts in steps. The agent `designer` (with the skill `media-project`; shorts with ffmpeg in the sandbox). To come: Git LFS for larger media.
7. Accounts and grants, built: private agents for private repos, checked by the agent service and the gateway; an account per agent with grants or routines, writing only to its granted repos; grants checked on `config` pull requests, with the limits no grant lifts; proposals by the agent's account on `agent/<name>/...`; `merge_change`; outsiders' proposals. Tested in scenarios 4g, 4h, 5b and 5c.
8. `ask_agent`, built: waiting for the answer, or handing the person over into their own chat with the agent. Tested in 4i.
9. Runs without a person, built: routines (`schedule`, `every`, `on_push`, kept across restarts), posting into the unit's feed, the record of what started a run; keeping proposals current when their base moves. Tested in 4j.
10. Previews of pull requests and `browse`, built. Tested in 4i.

## Open questions

- Branching Pi's session when a message is edited or regenerated: today the newest message is simply sent on.
- GPU or a local LLM for agents that run many turns.
- Previews' datasets and secrets stay after the preview is taken down, like a deleted branch's.
- Whether `merge` on `main` and `dev` becomes usable once the deployer holds deploys for approval.
