# Tests

End-to-end tests on throwaway Incus VMs that run Talos Linux, in modules, the agents' evals, and the checks that need no VM.

| Run | Takes | Covers |
| --- | --- | --- |
| `make check` | a minute | gofmt, go vet, the Go tests, every shell script and Python test parses, every step of the tree has its scenario (`test/check.sh`) |
| in `make check`: `control-plane/internal/together` | seconds | the services with each other: the real Git server, the gateway and the sync of rights, over HTTP. The test calls the tools in the model's place, so what a person may not do through an agent is refused whatever a model tries. What needs no machine belongs here first, and on a VM only to see it with real agents |
| `make evals` | a few minutes | what the agents decide: each case of `agents/<name>/evals.yaml` (in `templates/garrison-config`) several times on the real LLM, in the agent's real sandbox, with a fake answering every tool (`test/evals.sh`, see below). The sandbox's shell is real, so its network is closed: it reaches the eval and nothing else. No VM |
| `test/evals.sh -talks` | a few minutes | whole conversations: a model plays someone with a rough wish (`agents/<name>/talks.yaml`), the agent answers until they agree to a plan (docs/blueprints.md, "Testing it"). `-out DIR` writes each one down. No VM |
| `test/vm/steps.sh` | half an hour to a few hours | the modules what you changed touches, and the core: install with its setup, sign-in, every kind of thing a unit holds (`crud`), an app its agents write, built and deployed (`deploy`) |
| `test/vm/steps.sh --all` | a night | the evals and every module; for `main` |

Branches: work goes on `feature/<name>` branches from `dev`, checked with `make check`; then `test/vm/steps.sh` runs the modules it touches, and green it is merged into `dev`; `dev` runs every module at night (`--all`), which also finds what a change broke in a part nobody thought it touches, and green it is merged into `main`. VM runs go from a worktree of their own (`git worktree add ../garrison-ci dev`, with `.env` and `bin/green`, `bin/times` copied), never from a checkout being edited: bash reads `steps.sh` while it runs it, and only one run may use the VMs at a time (each checkout has its own `bin/lock-run`).

What each scenario plays, and which feature it covers, is in `docs/scenarios.md` (Coverage).

```
make check                       # without a VM: Go, scripts, the tree's files
make evals                       # the agents' evals, 5 runs of each case
make evals AGENT=commander CASE='which app' RUNS=10   # some of them, more often
test/vm/steps.sh                 # the modules touched since dev (on dev: since main), what of them is not green yet
test/vm/steps.sh --plan          # only says which, why, and how long they take; with any of the options below too
test/vm/steps.sh --since HEAD~3  # those touched since that commit
test/vm/steps.sh --module people,apps   # these modules
test/vm/steps.sh --all           # every module, one VM at a time
test/vm/steps.sh routines people # only these, and the fixtures they start from
test/vm/steps.sh --from install  # rerun from `install`: it and all that grows from it
test/vm/steps.sh --list          # the tree: each step's kind, state and minutes
test/vm/steps.sh --clean         # delete the VMs, their snapshots and the green marks
KEEP=1 test/vm/steps.sh guided   # keep a passing scenario's VM, to look around in it
FREE_GB=12 test/vm/steps.sh      # a VM boots only while this much memory is free (default 10), besides what running VMs may still take
SCENARIO_GB=6 test/vm/steps.sh   # a scenario's VM's memory (default 8, as a fixture's)
test/vm/watch.py                 # the run, live, in the browser: http://localhost:8099
test/vm/agents-live.py garrison-test-animalfacts   # the agents in a VM, live: thinking, tool calls, results
COMFYUI_URL= test/vm/steps.sh media  # media with the fake ComfyUI, though .env names a real one
test/vm/steps.sh animalfacts     # three hours, so only by name: five narrated shorts on the real ComfyUI and Kokoro (COMFYUI_URL, TTS_URL in .env); watch them in bin/animalfacts/
LOCAL_MODEL=nemotron-3.5-lightning:latest test/vm/steps.sh   # another model of the local Ollama, without PROVIDERS
test/e2e/smoke.sh roles          # in a VM: one scenario, test/e2e/scenarios/roles.sh
test/e2e/smoke.sh newsdemo       # in a VM: one to run by hand, test/e2e/manual/newsdemo.sh
test/vm/ask-bank.sh garrison-test-commander   # ask the agents the questions of test/e2e/questions.tsv, each in a fresh private chat; the answers, with flags for known mistakes, in bin/ask-bank/
```

This computer's settings come from this checkout's `.env`, which git ignores, so addresses on your network and keys stay out of the repo; `.env.example` lists them all. `PROVIDERS` are the AI providers the setup adds after the install, `name=url` each (OpenAI-style APIs; `GATEWAY` in a URL is this computer as a VM reaches it), with their keys as `<NAME>_API_KEY` (`OLLAMA_CLOUD_API_KEY` for `ollama-cloud`), which go into the VM as files; `DEFAULT_MODEL` is the default model, and `AGENT_MODELS` puts agents on models of their own. Without `PROVIDERS`, the agents run on Ollama on this computer (`LOCAL_MODEL`, default `qwen3.8-64k`), which must listen on more than localhost (`OLLAMA_HOST=0.0.0.0`). `COMFYUI_URL` and `TTS_URL` are the real ComfyUI and text-to-speech service for `media` and `animalfacts`, and `TTS_URL` with `STT_URL` (a Whisper ASR web service) the speech services for `voice`; without them, the ones on this computer when they answer. The providers are set in the setup, at install, so changing them reruns everything from install.

## Modules, and what a change runs

Every scenario belongs to one module, the part of Garrison it tests:

| Module | Tests | Scenarios |
| --- | --- | --- |
| `system` | Garrison itself: the platform, the installer, its updates | `platform`, `crud`, `releases`, `rollback`, `cve`, `sysupdate`, `letsencrypt` |
| `apps` | a unit's apps: built, deployed, their jobs, updates and moves | `webapp`, `jobs`, `updates`, `transfer`, `vms` |
| `people` | people, units and what each may do | `roles`, `invites`, `people`, `leaving`, `rights`, `signup`, `share`, `domains`, `notify`, `outside`, `autonomy`, `club`, `rotation` |
| `agents` | the agents: talking, working, handing over, and what breaks partway | `agents`, `onboarding`, `vmwork`, `change`, `marketing`, `routines`, `commander`, `operator`, `play`, `photos`, `guided`, `threads`, `crew`, `chats`, `faults`, `late`, `longchat`, `crowd`, `soak` |
| `app` | the app's pages, in the browser | `ui`, `stories` |
| `media` | the designer and the voice | `media`, `voice`, `animalfacts` |
| `machines` | the machine and more of them | `pools`, `rename`, `reboot`, and only by name `nodes` |
| `journeys` | from nothing to something people use, over many parts | `journey`, `films`, `shop`, `wishes`, `research`, `live`, `incident`, `smallbiz` |

`touched_by` in `test/vm/modules.sh` says which modules a file touches: the Git server's code those of people and apps, a scenario's file that scenario alone, documentation none, and a file it does not know all of them. `--plan` prints what was chosen and why. It is a choice, not a proof: what a change breaks elsewhere is found by the nightly run of everything, and then its rule belongs in the table. A new folder of code gets a line there; `test/vm/modules_test.sh` (in `make check`) checks that every scenario has its module.

**Only by name:** `animalfacts`, three hours on a real GPU, and `nodes`, which needs a second VM beside the first (8 GB of free memory more). `test/vm/steps.sh nodes` runs it; a run of everything names them.

## The agents' evals

An eval is a case next to an agent, in `templates/garrison-config/agents/<name>/evals.yaml`: what a person says (`say`, and the chat before in `history`), what the agent is told of the unit (`unit_md`), what its tools answer (`tools`, by name, a text or a list with `when:` patterns on the arguments), and what must hold of the turn (`expect`: `calls` in order, tools it must `not` call, `args` as `tool.argument` patterns, the `answer` and the `next` steps it offers). `garrison eval` (`control-plane/internal/evals`) runs each case several times: the agent service's real path of an app chat, the agent's real prompt in its real sandbox image on this machine's Docker, the LLM of `.env` (`DEFAULT_MODEL`, or `EVAL_LLM` and `EVAL_MODEL`), and a fake answering every tool and recording the calls, so nothing real exists or changes. A case passes when at least 80% of its runs did (`-min`); the runs, with their calls and answers, are in `bin/evals/`.

A case's tool answers should be real ones, not invented: every scenario's VM leaves its agents' turns in `bin/traces/<step>.jsonl` (`agent_traces`: what each agent was told, every tool call with its arguments and its real answer). `test/evals.sh -record bin/traces/people.jsonl` lists them, and `-record … -turn N` prints turn N as a case: what the person said, the chat before, what the agent was told of its units, each tool's recorded answers (one per unit, repo, path or the like it was called with), and as its expectations the calls that changed something or handed work over. Write what must hold under `expect`, then add it to the agent's `evals.yaml`. A run that calls a tool the case has no answer for is told the tool is not available here, and the result notes it (`note: 2× called list_repos, which the case has no answer for`): the agent went where the recording did not, so the case may need that answer.

The gateway's wording changes, and a case's answers then describe a world that is gone. After a run of everything, `test/evals.sh -answers bin/traces` compares every answer of every case with the real answers of its tool in the run's turns (of the calls its `when` matches, else any call of the tool), and lists those of which more than a third of the words appear in no real answer, with the closest real one to copy: `bin/steps-answers.log`, and its last line in the run's output. It only reports.

What the agents lost time on in a run of everything is in `bin/steps-waste.log` (`test/vm/waste.py bin/traces/*.jsonl`): the minutes and calls of each agent, the turns that did not end well, the errors its tools gave most and the longest calls. A green scenario can hide all of these.

A harness bug (the answer, its steps or links made wrong of what the model did) needs no LLM to test: each turn keeps Pi's events, and `test/evals.sh -replay bin/traces/<step>.jsonl -turn N` shows what the agent service makes of them now. `-save control-plane/internal/agentapi/testdata/replay/<name>.json` writes the turn as a Go test (`TestReplay`, in `make check`) expecting that; edit its `expect` to what it should be, fix the harness, and it stays fixed.

Run i of a case has seed i, so on a model server that takes seeds the runs differ, as an LLM's answers do, while one run is the same again: the output names the seeds of the runs that missed, and `-seed N -runs 1` shows that run again. A server under other load (a VM run's agents on the same server) may answer one seed differently. `-temperature`, `-top-p`, `-top-k` and `-min-p` set every agent's sampling for the run, over its `agent.yaml`, to compare settings.

To see what a prompt change does, run the same cases on the prompt before it: `test/evals.sh -files DIR` reads garrison/config from DIR, e.g. another checkout's `templates/garrison-config`. To compare several wordings at once, copy `templates/garrison-config` once per variant (under `bin/`), change one part in each, and run `test/evals.sh -agent commander -compare bin/variants/a,bin/variants/b -target 'which app' -runs 10`: each case on the built-in config and on each variant, a table with ↑ and ↓ where a variant moved a case by more than chance, and the best variant, if one raises the targeted cases without lowering any other. A failure found by a scenario, in what an agent decided, becomes a case, so it stays fixed. Scenarios and cases speak as people do, not in Garrison's words (docs/scenarios.md, "Ask as people do"). Design: `docs/ideas.md`, "Evals".

## Looking at the app too

The scenarios act and check through the API, as the app does. Where a scenario says what the app should then show, `see WHO PAGE TEXT` (`test/e2e/lib.sh`) does nothing in a plain run; with `UI=1` (`test/vm/steps.sh --ui <steps>`), WHO opens that page of the app in Playwright's Chromium (`test/ui/see.py`) and the check passes once TEXT shows there, with a screenshot among the step's. So one suite runs quickly without a browser, or with one, looking at the pages as well. Green steps stay green, so name the steps to look at.

## Waiting for what happened

A scenario waits for what the platform does (a merge, a deploy, an agent's run) on the dashboard's live feed, not by asking again and again: `mark=$(feed_mark alice ns=research)` before the action, then `await_event alice ns=research 1200 "e['kind'] == 'pr-merged' and e['repo'] == 'zorblat'" "$mark"` follows `/api/stream` as alice from that event. It returns the moment such an event is recorded, misses nothing recorded after the mark, and on a timeout says which events did come. `in_feed_soon alice ns=todo 60 "..."` is the same for something that may have happened already: it looks once, then waits on the stream from before it looked. `api_as` and `app_as` call the API and the front end as a person, with the same sign-in; checks of what a page shows read the API, as the dashboard's pages now send people to the app. The browser tests (`test/ui/lib.py`: `Person.app`, `api_json`, `act_in_app`) click in the app. A scenario can also follow a person's feed for its whole length, as with the app open, and ask afterwards, as the cipherdolls tests collect each person's events: `listen bob` collects bob's stream in the background, `heard bob 30 "..."` waits for an event in it, and `not_heard bob "..." ID` says bob was not told of such an event, once his stream has looked past event ID (as someone else saw it; the stream says how far it has looked, `: upto N`), with no fixed wait. `heard_valid alice` checks every event she was told of is well-formed (IDs rising, a known source and status, a kind, a title, a time). `settled [SECONDS] [QUIET]` waits until no agent works anywhere and nothing was recorded for QUIET seconds, for checks that nothing else happened. `in_feed` still looks at the feed once, and `until_true` waits for what the feed does not record (a file in a repo, a page). The browser tests check only what a person sees and clicks.

## The tree

A **fixture** is a state scenarios start from; green, it is saved as a snapshot of its own VM. A **scenario** is a test: it starts from its fixture as it was saved, and its VM is kept, stopped, when it fails (`garrison-test-<scenario>`), so one failure stops nothing else. One VM runs at a time, as all are copies of one machine and share its address and keys (each has 8 GB, a scenario's `SCENARIO_GB`: KubeVirt and CDI alone take 0.9 GiB, and in 6 GB the agents' scenarios ran out of memory), `vmwork` 10. Each boots only while `FREE_GB` is free besides what the running VMs may still take: a VM takes its memory as its guest first touches it, its disk cache too, and does not give it back. One run at a time (`bin/lock-run`): a run first stops any VM of ours still running, left by a run that was killed or a computer that crashed. Its output also goes to `bin/steps.out`.

The scenarios of one fixture run one after another in one VM, their **lane** (`garrison-test-lane-<fixture>`): a clone of the fixture, started once and, with Garrison running, snapshotted together with its memory. Each scenario begins by jumping back to that moment (`vm_jump`), which takes half a minute; a clone of its own took five to boot and shut down, longer than most scenarios. Nothing of the scenario before is left. After the jump the VM's clock is set to now, as if Garrison had stood still for a while. `reboot` and `vmwork` have VMs of their own (`OWN`): a hard reset, and more memory.

Talos has no shell. What a scenario runs on "the machine" (`zfs`, `kubectl`, `garrison`, files) runs in a pod of the machine's, the **box** (`test/vm/box.yaml`), which is in its namespaces; `test/vm/vm.sh exec` goes there. The box keeps `/home/ubuntu` and `/var/tmp` on the machine's disk, below `/var/lib/garrison-tests`. A mount made in the box is seen only there.

`test/vm/watch.py` serves a page that follows a run as it goes: the tree with each step's state and time, the memory and the running VMs, and the log of the step you pick, growing as it is written. It only reads `bin/`, so it can start before, during or after a run.

The VMs run Garrison on Talos's own Kubernetes (`docs/talos.md`, `docs/kubernetes.md`). Part of the tree; `--list` prints all of it:

```
1 base [F] - 2 install [F] - 3 login [F] -+- 4.1 platform
                                          +- 4.2 crud
                                          +- 4.3 ui
                                          +- 4.4 models [F] -+- 5.1 media
                                          |                  +- 5.7 animalfacts
                                          |                  +- 5.8 agents
                                          +- 4.5 deploy [F] -+- 5.2 journey
                                                             +- 5.3 people
                                                             +- 5.6 research
                                                             +- 5.4 team [F] -+- 6.1 roles      6.5 commander
                                                                              +- 6.2 change     6.6 operator
                                                                              +- 6.3 marketing  6.7 leaving
                                                                              +- 6.4 routines   6.8 guided
                                                                                                6.9 threads
```

Each step is `test/e2e/scenarios/<step>.sh` on the helpers of `test/e2e/lib.sh`; the browser scenarios (`ui`, `people`, `guided`, `threads`) run `test/ui/<step>.py` in Playwright's Chromium, and their screenshots land in `bin/ui-shots/<step>/`. What each scenario plays is in `docs/scenarios.md`.

| Step | Kind | Does |
| --- | --- | --- |
| `base` | fixture | The install image, built from this checkout (`installer/image/build.sh`), starts a new VM with one empty disk; a browser installs Garrison on its page (`test/ui/install.py`): a wrong code is refused, the disk and names are chosen, the keys downloaded, and the page is gone afterwards. Garrison's pool is on what Talos leaves of the disk. With those keys the box is started, with this repo at `~/garrison` |
| `install` | fixture | Garrison's own setup in the browser (`scenarios/setup.sh`): the first root admin `owner`, the AI providers of `PROVIDERS`, each tested (a wrong key refused), and the default, tested and saved; the test people; the system stack checked (`system`) |
| `login` | fixture | Signs in through Keycloak as admin, alice and bob, to Grafana and the app, and checks what each may do in the Git server and elsewhere (the agents they may talk to too) |
| `platform` | scenario | The deployer deploying from the Git server, monitoring data, dashboards from Git, app stacks, private environments, hostname claims, the model sync with a fake provider, the dashboard's Models page (a provider's key, choosing an agent's model), a skill an agent proposes for another (`propose_skill`) and its lessons in the feed, the agents' web search (SearXNG), the API at `api.garrison.<domain>` with Swagger UI (alice approves and merges through it; every page's route and who may use it), the front end at `app.garrison.<domain>`, where the bare domain sends each page |
| `crud` | scenario | Every kind of thing a unit holds, made, read, changed and removed without the LLM |
| `ui` | scenario | In the browser, as alice, bob and the admin: the unit `todo` and its app, built as `deploy` builds it, a dev branch, a screenshot, a second person, routines and a scheduled job. `docs/walkthrough/make.py` takes the walkthrough's pictures from its screenshots |
| `models` | fixture | With `AGENT_MODELS` (e.g. `coder=ollama-cloud/glm-5.3`, from the environment or `.env`), alice puts those agents on those models on the Models page, one pull request that the install's admin approves (`scenarios/models.sh`); without it, nothing to do. No checks of the agents: those are scenarios, so one flaky answer stops no other |
| `agents` | scenario | Bob and alice ask garrison's operator in the app: logs, metrics, proposals with each one's rights, an LLM provider through the chat, the scout's browser under gVisor |
| `media` | scenario | A unit's media library and file browser, `@designer` with the real ComfyUI of this computer when it answers on port 8188 with a GPU (else a fake one), a short, and the chain `software-updates`, which must propose both a semantic-version update and Chrome's next major |
| `animalfacts` | scenario, only by name | A YouTube channel as a unit: `@designer` sets up its project with no workflow given (only models ComfyUI has), then makes five narrated 30-second shorts that must look and sound alike, and `@operator` puts them on a public website (template `channel`). Needs the real ComfyUI on this computer and a text-to-speech service such as Kokoro (`TTS_URL` in `.env`, or one on port 8880 here), else skipped; the shorts land in `bin/animalfacts/` |
| `voice` | scenario | bob talks with the commander: his question, which Kokoro speaks into a WAV that Chromium plays as its microphone, is written down by the speech-to-text service and sent when he pauses, and the answer is read aloud. Needs a text-to-speech and a speech-to-text service (`TTS_URL`, `STT_URL` in `.env`, or ones on ports 8880 and 9000 here), else skipped |
| `deploy` | fixture | The unit `todo`, alice its only person: `todo/web` and `todo/quotes` pushed, the app built on the user runner and deployed as `web.todo` and `dev-web.todo` (`https://web.todo.<domain>`), with the deployer's refusals, snapshots and a restore, secrets and alerts |
| `journey` | scenario | Scenario 10: an app from nothing to main, through the operator |
| `people` | scenario | In the browser: alice asks the commander, vaguely, to bring bob and carol in; it asks which roles. Bob and carol may then talk to todo's agents in the app; after bob leaves, he may no longer |
| `stories` | scenario | The user stories of `docs/stories.md`, in the browser: news asked for in plain words, cut off by a restart and asked again (S2, S8) |
| `autonomy` | scenario | The human in the loop in the browser: a new unit's page built and merged by its agents, members waiting for alice, the switch turned on, bob's SEO change approved and merged in the app, the switch turned off by carol's approval and merge in the app at `app.garrison.<domain>` while alice's app shows it live (S9, S4) |
| `crew` | scenario | The agents as a crew: in a new unit whose agents decide, the herald proposes a news post on a `public/herald/` branch, the coder may not merge it, alice does; the commander's morning brief reads the feed and names it |
| `research` | scenario | A research topic in the unit research, kept current by the chains `news-page` and `research`: a fake news site and forum, the coder and the scout, news, a note with its sources and the plan, merged with nobody watching, then asking first (`docs/scenarios.md`) |
| `team` | fixture | Carol an admin and bob a member, by a config pull request; the developer, tester and desk in `garrison/config`, with their grants in todo. No LLM |
| `roles` | scenario | Bob cannot raise his own rights; nobody's approval of their own role change counts; no agent may have a grant on config |
| `change` | scenario | Bob changes the app through an agent and carol merges; the developer with Git, on dev, with previews the tester tries; an agent installs packages |
| `marketing` | scenario | The marketing agent's screenshots, its skill, what it may not do, its sandbox, and its routine shooting the app behind the sign-in |
| `routines` | scenario | A routine runs when main moves, with nobody watching; a routine asks its person and goes on with the answer |
| `commander` | scenario | The commander finds the agent and hands the work over; the operator asks what it cannot know, then does it |
| `operator` | scenario | Why an app does not run; a new app from nothing; todo's data back |
| `leaving` | scenario | Alice removes bob; the desk takes his request; a private repo with a private agent; an agent that may only read |
| `guided` | scenario | In the browser: bob asks, vaguely, for a blue background; the commander asks which app, and the change goes to the app's code, carol merges and the page turns blue. An address of its own goes to the stack, in todo's config |
| `threads` | scenario | In the browser: bob talks to todo's coder on its page; a follow-up goes on with what was said, the chat is kept, and a new one starts afresh beside it |
| `invites` | scenario | In the browser, the People page's links: carol, an admin of todo, invites frank, who makes his account with the link; the pull request on todo's `members.yaml` in carol's name waits for alice's approval; alice's link without a unit, revoked; her password link for bob |

A fixture's snapshot, or a scenario's green mark (`bin/green/<step>`), stays valid while the files its step depends on, and those of every step on its way from `base`, are unchanged; `--list` shows which are. Change one scenario's file and only it reruns; change `lib.sh` or `smoke.sh` and everything from `login` does; change the installer and everything from `install`. Starting from a snapshot boots the VM, so every step also tests a restart.

A run of everything takes about six hours; one scenario, about 3 minutes to boot a clone of its fixture and let its services settle, plus its own time. Each step copies this checkout into its VM first: tracked and new files, never ignored ones such as `.env`.

## A news page on the real web

`test/e2e/scenarios/newsdemo.sh` is not in the tree: it sets up a news page like the one of `research` with topics of your own, and the agents look on the real web, so what it finds depends on the day. Run it on the fixture `deploy`, played on (see below), with your `topics.md` copied into the VM:

```
test/vm/steps.sh --play deploy
test/vm/vm.sh exec garrison-test-deploy -- bash -c 'cat > topics.md' < bin/news-topics.md
test/vm/vm.sh exec garrison-test-deploy -- sudo bash -c 'cd garrison && NEWS_TOPICS=/home/ubuntu/topics.md WAIT_READY=600 test/e2e/smoke.sh newsdemo'
```

It prints `news.yaml` and leaves the page running at `https://news.<domain>/` (see below for opening it).

## The test people

`test/e2e/add-test-users.sh` creates three people with the password `12345678`: `alice`, a root admin, and `bob` and `carol`, regular users.

## Opening the test installation in a browser

To try the newest Garrison yourself, play on one of the test fixtures; there is no VM of your own to keep in step:

```
test/vm/steps.sh --play          # models: installed, sign-in and AI models set up, no units yet
test/vm/steps.sh --play team     # or todo with its app, alice, bob and carol, the agents
test/vm/steps.sh --play off      # done: runs may use it again
```

It builds the fixture if it is stale, resets its VM (`garrison-test-<fixture>`) to its snapshot, boots it and points `*.home.test` at it. Test runs leave it running and refuse to start anything that would reset it, with a message, until `--play off`. `--play` again resets it to the newest snapshot, which throws away what you did there. It takes one VM's memory, so runs meanwhile have room for one VM fewer.

A green run of everything (`--all`) of main's own commit publishes what it showed (`test/vm/publish.sh`; `PUBLISH=0` skips it): `docs/walkthrough/make.py` makes the walkthrough's pictures from the browser test's screenshots and puts the installer's output into its first page, `docs/walkthrough/talks.py` takes the conversations the website replays from the agents' recorded turns and the feed, changes and containers after each scenario (`bin/traces`, `bin/feed`; one with something like a secret in it is not taken), the website's footer says when it was tested and how many steps were green, and the commit goes onto main, from where `.github/workflows/pages.yml` publishes the website. A run of anything but main's current commit publishes nothing.

Otherwise, a green run points this computer's DNS at the VM and opens Keycloak (`OPEN=0` skips that). By hand:

```
test/vm/dns.sh          # *.home.test resolves to the VM from this computer
test/vm/dns.sh --off    # undo
test/vm/vm.sh exec garrison-test -- sudo cat /etc/garrison/admin-password
```

Then open `https://garrison.home.test`, `https://git.garrison.home.test`, `https://grafana.garrison.home.test`, `https://keycloak.garrison.home.test` or any deployed stack. The certificate is self-signed, so the browser asks once per hostname. The DNS setting lasts until a reboot or until the VM is recreated. It needs systemd-resolved on this computer.

## Getting changes onto an installed machine

`test/vm/push-repos.sh`, run in the VM, commits `garrison/` to the repos of the unit `garrison` and waits for the deployer to deploy them, the way an admin's push would. A changed control plane is built by the platform's runner first.

`test/vm/steps.sh` needs Incus, set up once with `test/vm/setup-incus.sh`: Incus and the ZFS tools, a ZFS storage pool in a file (300 GiB; no repartitioning on an ext4 disk), the bridge `incusbr0` (10.98.0.1/24) and the default profile. The VMs are QEMU on KVM. A scenario's VM is a copy of its fixture's snapshot, made without stopping or restoring the fixture. A copy is based on the image (the pool's `zfs.clone_copy=rebase`), not a ZFS clone of the VM it came from: a clone kept that VM, deleted, in Incus's `deleted`, and as `vm_restore` makes the trunk's VM anew from its snapshot at every run, they piled up until the pool was full (276 GB of 300, on 15 December 2026). Incus runs as you when you are in the group `incus-admin` (`sudo usermod -aG incus-admin $USER`, then log in again), else through `sudo -n`.

`test/vm/vm.sh` is the one place that talks to Incus: `test/vm/vm.sh exec VM -- COMMAND` runs a command in the VM's box, in `/home/ubuntu`, `test/vm/vm.sh list` lists the VMs, and `sudo incus ...` does everything else (`incus console VM`, `incus snapshot list VM`).
