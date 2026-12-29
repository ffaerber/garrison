# Comparison

How garrison compares with other tools for running AI agents, and what is worth borrowing from them. Written in November 2026, Pi Roam, OpenClaw and Hermes Agent added in December, from each project's README, docs and third-party write-ups, not from running them; check the sources before relying on details.

## The picture

An agent harness gives a model hands: tools, memory, skills, a place to run. Garrison is meant as what comes after that: not one more assistant, but the body they live in, for agents, apps, data and people on one's own machine. As a picture, OpenClaw and Hermes are like a very capable single cell, and Garrison like an organism of many:

| In an organism | In Garrison |
| --- | --- |
| Cells that specialise | The commander, operator, coder, sentry, scout and designer, each with its own tools and no others |
| Organs | Units, each with its apps, data and people |
| DNA | Git: everything that runs is described there, and the machine is made to match it |
| Cell walls | Sandboxes, and rights that end where the person's do |
| An immune system | Checks, reviews, the sentry, the search for known vulnerabilities |
| Healing | The deployer puts back what drifts, snapshots bring data back |

The point is not the number of agents: the others run several, too. It is that the body outlives each of them. An agent or a model is swapped, and the apps, their data and their history stay.

The picture has limits. A single cell is quick to start, light, and goes anywhere; for one person who wants an assistant, Garrison is too much. And this organism heals towards what Git says, but does not yet get better by itself, where Hermes already writes skills from its own work. It is also an operating system only in the wide sense: it runs apps, keeps storage, people and rights, and installs from one image, while the kernel and the scheduling are Talos Linux's and Kubernetes's.

## In short

Most of the others are tools for one developer at one computer: they run several coding agents side by side and help pick or merge their work. Pi Roam is the closest to Garrison: a server of one's own that people and agents share, but as a workspace to craft in, while Garrison is closer to a software factory, which plans, builds, ships and maintains. Garrison is a server that a household or team shares: agents are files in Git, act with the rights of the person they work for, run in sandboxes, and their changes go out through reviewed pull requests and GitOps deploys. They complement each other more than they compete: someone can use Zed or Orca at their desk while the agents they talk to run in garrison.

## The tools

| | Kind | Agents | Main idea | People | License |
| --- | --- | --- | --- | --- | --- |
| **garrison** | Self-hosted platform (Kubernetes on Talos Linux, its own Git server, Keycloak) | Own agent loop (Pi) in a sandbox per chat; local or cloud models via Ollama | Agents and apps defined in Git, changed by reviewed pull requests, deployed by GitOps | Many: units, roles, SSO | MIT |
| **Claude Code** | CLI agent | Itself, with subagents | One strong agent with tools, worktrees, review and tests | One | Proprietary |
| **[multi-agents](https://github.com/BichengWang/multi-agents)** | Python CLI | Claude Code, Codex, an SDK agent (any model via litellm) | Teams of agents on one task (solo, reviewer, best-of-N, planner), measured against one agent | One | MIT |
| **[Herdr](https://github.com/ogulcancelik/herdr)** | Terminal multiplexer (Rust) | Detects Claude Code, Codex, Amp… in your terminals | Agent sessions that survive a dropped SSH connection; agents can drive it through a socket API | One | Apache-2.0 |
| **[Orca](https://github.com/stablyai/orca)** | Desktop app (Stably AI) | Claude Code, Codex, OpenCode, Pi and more | One prompt fanned out to several agents in their own worktrees; compare and merge the best | One | Open source |
| **[Pi Roam](https://pi.dev/roam)** | Server on your machine, used from a browser; a desktop app for macOS (Earendil, the makers of Pi; alpha) | Pi | A shared space for people and agents to work and build in, nearly all of it plugins | Several: invites, roles | MIT |
| **[OpenClaw](https://github.com/openclaw/openclaw)** | Assistant on your computer or a server: a gateway, with apps for computer and phone (OpenClaw Foundation) | Its own loop; Codex, Copilot and Claude Code as plugins | An assistant in the chats you already use (WhatsApp, Slack, Telegram and 20+ more) | One, or a team that trusts each other: roles, shared sessions | MIT |
| **[Hermes Agent](https://github.com/NousResearch/hermes-agent)** | Assistant on your computer or a server: terminal, desktop and phone apps, a gateway to chats (Nous Research) | Its own loop, with subagents and separate profiles | An agent that learns: it keeps its own memory and writes its own skills | One, as its guides describe it | MIT |
| **[Zed](https://zed.dev)** | Code editor | Its own agent, agents over ACP, agent CLIs as terminal threads | Parallel agent threads in a sidebar, inside the editor | One (plus Zed's collaboration) | GPL / AGPL |
| **[OpenShell](https://github.com/NVIDIA/OpenShell)** | Sandbox runtime for agents (NVIDIA, now at the CNCF) | Any agent CLI, in a sandbox per agent | Deny-by-default policies in YAML for files, processes and the network, enforced outside the agent | Not its concern | Apache-2.0 |

## Side by side

| | garrison | Claude Code | multi-agents | Herdr | Orca | Zed |
| --- | --- | --- | --- | --- | --- | --- |
| Runs | Always on, on a server | When you start it | One run per task | While its session lives | While the app is open | While the editor is open |
| Agents defined | `agent.yaml` + `prompt.md` in Git, by pull request | Settings, CLAUDE.md, subagent files | A spec string on the command line | By starting them | By starting them | Settings, ACP servers |
| Output | Pull requests, deploys | Edits in your checkout | A patch, `--apply` or a draft PR | Whatever the agents do | Worktrees to compare and merge | Edits in the editor |
| Rights | The person's, plus reviewed grants | Your account's | Your account's | Your account's | Your account's | Your account's |
| Sandbox | Container per chat, internet by allow-list | Optional OS sandbox | The CLIs' own; a bypass mode | None of its own | None of its own | None of its own |
| Secrets | SOPS/age, a key per unit, dashboard form | Your environment | Your logins and `.env` | Your environment | Your environment | Your environment |
| Without a person | Routines: schedule, push, alert | Headless `claude -p` from cron or CI | From CI | No | No | No |
| Watching | Event feed, Grafana, Loki | The terminal | JSON records with tokens and cost | Its panes | Its window, a phone app | The threads sidebar |
| Cost tracking | Not yet | Per session | Per agent call, with `--max-cost` | No | No | Per thread |
| Models | Local (Ollama) or cloud | Claude | Any | Whatever the agents use | Whatever the agents use | Many |

## Pi Roam: the closest in idea

Pi is the coding agent that runs in Garrison's sandboxes. Its makers' Pi Roam (alpha, looked at in December 2026: "expect changes") puts a server around it: each person runs their own, on their own machine, and works in it with others and with agents, from a laptop or a phone. "Not described" below means that its website, setup guide and README say nothing of it, not that it cannot do it.

| | Garrison | Pi Roam |
| --- | --- | --- |
| Made for | Running software for a household or team: plan, build, ship, maintain | A shared workspace: coding, email and calendar, whatever its plugins make of it |
| Agents work | In a sandbox per chat (a pod under gVisor), internet by allow-list | In a folder on the machine, on one over SSH or on a Radius machine, with a shell and terminals; no sandbox described |
| Agents' rights | The person's, plus reviewed grants | Scoped to their session |
| A change goes live | Through Git: a pull request, checks, a person's approval where the unit wants it, then the deployer | Not described |
| After it is live | Alerts, snapshots, updates, routines that keep it up | Not described |
| People | Units with members and admins, sign-in through Keycloak | An owner who invites others: viewer, participant, editor, admin |
| Sessions with an agent | Private to a person | Shared by people and agents |
| Extended by | Apps in repos, each with a stack; skills; agents in Git | Plugins |
| Reached from outside | The installation's own domain | Your own tunnel or proxy, or Radius, Earendil's paid service |
| Runs on | A machine of its own, with Talos Linux | A computer you have, with Node; Windows in progress |

They could be used side by side: Roam as a person's workspace, Garrison for what others rely on. Garrison is not built on it: Roam has its own sign-in, roles, sessions and secrets, so there would be two of each, its agents have a shell on the machine they work on, and it is an alpha. Two of its ideas would fit here (9 and 10 below).

## OpenClaw and Hermes: assistants

The two best-known open assistants, looked at in December 2026. "Not described" means that the pages listed under Sources say nothing of it, not that it cannot be done.

| | Garrison | OpenClaw | Hermes Agent |
| --- | --- | --- | --- |
| Made for | Running software for a household or team | Doing things for you, or for a team, from any chat | Doing things for you, and getting better at it |
| To start | A machine of its own, installed from an image | One command on Linux, macOS or Windows | One command, on the same |
| Reached through | Its own app in the browser | The chats you use, its own apps | The chats you use, its own apps |
| Several agents | A job each, handing over along chains of command | Each with its own files, accounts and sessions | Profiles, each with its own keys, memory and skills; subagents |
| Several people | Units with members and admins; an agent has the rights of the person it works for | Roles and shared sessions within one circle of trust; everyone who can message an agent shares its tools. People who do not trust each other get a gateway each | Lists of who may write to it; accounts and roles not described |
| Sandbox | Always: a pod per chat under gVisor | Off by default; Docker, Podman, SSH and others | By default commands run as you; Docker, SSH, Modal and others |
| A person decides on | Changes, before they go live | Commands, by mode: ask, an automatic reviewer, or none | Commands: a check of its own decides, the serious ones are asked |
| By itself | Routines: schedule, push, alert | Schedules, webhooks, Gmail | Schedules |
| Learns | Skills and prompts change by a reviewed change; not by itself | Memory | Memory and skills, by itself, without asking by default |
| Runs apps for others, with their data, updates and a way back | Its core | Not described | Not described; it backs up itself, and can restore files it changed if that is turned on |

The last row is the real difference. An assistant with a shell can write a website and start it, too. But then it is a program somebody started on a computer: what runs, which version, with which data, who may change it and how to go back is left to the person who asked. Garrison is a software factory with a line for the whole of it: plan, build, release, maintain. What it releases stays described in Git, watched, updated and backed up, whichever agent built it.

They could be used side by side: an assistant on someone's phone, and Garrison for what others rely on. An assistant would then be one more person's hand in Garrison, with that person's rights and no more. Not tried.

## Worth borrowing

1. **ACP, from Zed.** If garrison's agent service spoke the Agent Client Protocol, Zed and other ACP editors could talk to garrison's agents directly, not only in the app's chats. Garrison keeps the rights, sandbox and review; people keep their editor. The most useful of these.
2. **Cost per agent call, from multi-agents.** Tokens and money per call in the event feed, with a budget per unit.
3. **Checks as the reviewer, from multi-agents.** Tests or a build gate a pull request before it is opened, rather than a second LLM.
4. **Attaching to a running agent, from Herdr.** Garrison's sandboxes already outlive a chat; `garrison attach <unit>/<agent>` from a terminal would be the equivalent of Herdr's sessions.
5. **Fan-out, from Orca.** One task to several agents, each pull request with its own preview to compare. Low priority: multi-agents' own benchmark (48 tasks: solo 27 solved, reviewer 29, best-of-3 28) found the gain not significant.
6. **Credential placeholders, from OpenShell.** Keys an agent needs for outside services (a GitHub token for mirrors, an API's key) stay in the agent service; the sandbox sees a placeholder, and the proxy puts the real key in only on requests to that service's endpoints.
7. **Rules per endpoint and method, from OpenShell.** `internet` names hosts today; a rule could name paths and HTTP methods: may read packages, may not POST.
8. **A warning on wider rules, from OpenShell.** The approval check of `garrison/config` says plainly when a change gives an agent more internet than before ("scout may now reach api.example.com with POST").
9. **Shared sessions, from Pi Roam.** Several people of a unit in one chat with an agent, each message with its writer's rights ([ideas.md](ideas.md)).
10. **Small tools in the workspace, from Pi Roam.** A page an agent makes in the unit, without a repo and a stack of its own ([ideas.md](ideas.md)).
11. **Learning from work, from Hermes.** After a hard task it writes a skill for the next time. In Garrison an agent would propose that skill as a change to `garrison/config`, tried with the evals and merged by a person: what one agent learns, every unit gets, and nothing changes an agent unseen.

## OpenShell: the sandbox layer

NVIDIA's OpenShell (0.1.x in November 2026, announced in March with its Agent Toolkit) does one part of what Garrison does, the sandbox, in more depth. A gateway starts sandboxes, hands them policies and attaches credentials; in each, a supervisor outside the agent checks every request against the policy, resolves names and opens only approved connections. The agent runs without root and without Linux capabilities, under Landlock for files and seccomp for network calls; on Kubernetes (a Helm chart, with the Agent Sandbox CRDs) a NetworkPolicy closes the rest.

| | Garrison | OpenShell |
| --- | --- | --- |
| Isolation | A pod under gVisor, root in gVisor's kernel | Landlock and seccomp, no root |
| Internet | The agent service's proxy, per agent: package registries and domains | Per program and endpoint, down to HTTP methods |
| Keys | The LLM key stays in the agent service; site logins are typed by `browse`, unseen | Placeholders in the sandbox, the real key added at the network edge for approved endpoints only |
| Policy changes | Reviewed in `garrison/config` | A prover warns of risky new rules (e.g. cloud metadata) |
| Who acts, approvals, Git, units | The core of Garrison | Not its concern |

Not adopted: it is young, its telemetry is on by default (`OPENSHELL_TELEMETRY_ENABLED=false` turns it off; nothing should leave the machines), it adds the Agent Sandbox CRDs, and whether it needs NVIDIA hardware and supports Pi is unclear from the sources. Its ideas are worth borrowing (6 to 8 above, and [ideas.md](ideas.md)).

## Claude Code as a garrison agent

Instead of going through multi-agents, a unit could have agents that run `claude -p` in the sandbox for coding work and open a pull request like any other agent. It needs an Anthropic API key, or a subscription's token from `claude setup-token` (`CLAUDE_CODE_OAUTH_TOKEN`). A subscription is for one person: on a garrison several people use, each would store their own token as a personal secret, and the agent would run only for them. Garrison has no personal secrets yet; secrets belong to units. Check Anthropic's current terms before relying on this.

## Sources

- multi-agents: [GitHub](https://github.com/BichengWang/multi-agents)
- Herdr: [Tecmint](https://www.tecmint.com/herdr-run-ai-coding-agents-in-linux-terminal/), [README on docs.rs](https://docs.rs/crate/herdr/0.1.0/source/README.md), [DEV Community](https://dev.to/pvgomes/herdr-is-the-throughput-layer-for-coding-agents-1ied)
- Orca: [Better Stack guide](https://betterstack.com/community/guides/ai/orca-ai/), [PyShine](https://pyshine.com/Orca-Agent-Development-Environment-Parallel-AI-Coding/)
- OpenShell: [docs](https://docs.nvidia.com/openshell), [GitHub](https://github.com/NVIDIA/OpenShell), [The Register](https://www.theregister.com/ai-and-ml/2026/10/21/nvidia-picks-openshell-to-tame-ai-gents/5304319), [Futurum](https://futurumgroup.com/insights/openshell-redraws-the-agent-control-plane-open-standard-or-product-launch/), [Campus Technology](https://campustechnology.com/articles/2026/03/25/nvidia-intros-open-source-tools-for-building-and-deploying-ai-agents.aspx)
- OpenClaw: [GitHub](https://github.com/openclaw/openclaw), [multiplayer](https://docs.openclaw.ai/start/multiplayer), [security](https://docs.openclaw.ai/gateway/security), [sandboxing](https://docs.openclaw.ai/gateway/sandboxing), [several agents](https://docs.openclaw.ai/concepts/multi-agent), [permission modes](https://docs.openclaw.ai/tools/permission-modes), [automations](https://docs.openclaw.ai/automation/cron-jobs), [why OpenClaw](https://docs.openclaw.ai/start/why-openclaw) (its own comparison with Hermes)
- Hermes Agent: [GitHub](https://github.com/NousResearch/hermes-agent), [security](https://hermesagent.com/docs/user-guide/security), [profiles](https://hermesagent.com/docs/user-guide/profiles), [delegation](https://hermesagent.com/docs/user-guide/features/delegation), [memory](https://hermesagent.com/docs/user-guide/features/memory), [skills](https://hermesagent.com/docs/user-guide/features/skills), [cron](https://hermesagent.com/docs/user-guide/features/cron), [backup](https://hermesagent.com/docs/user-guide/backup-and-transfer), [checkpoints](https://hermesagent.com/docs/user-guide/checkpoints-and-rollback)
- Pi Roam: [website](https://pi.dev/roam), [docs](https://docs.earendil.com/pi/latest/roam), [GitHub](https://github.com/earendil-works/pi/tree/main/apps/roam)
- Zed: [Parallel agents](https://zed.dev/blog/parallel-agents), [docs](https://zed.dev/docs/ai/parallel-agents.md), [Terminal threads](https://zed.dev/blog/terminal-threads)
