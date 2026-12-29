# Garrison as an ontology of the organisation (design)

A proposal; its first part, `unit.md`, is built (see [status.md](status.md)). It starts with what Garrison is for and the words it uses: artifacts (static, only read) and web apps (with logic), their kinds, and the dictionary from what people say to what they mean. [spec.md](spec.md) is the design of what is built.

## The idea

Garrison already models an organisation: units, people and their roles, repos, apps and their environments, agents with their rights and routines, chains of command, secrets, models, snapshots. Each is a file in Git, changed by a reviewed pull request, carried out by the deployer, and recorded in the feed. That is an ontology: typed objects, links between them, governed actions that change them, and a history, which people and AI agents work on together.

What is missing is to make it explicit, and to let units work together:

1. **Units are divisions, and today islands.** People, repos, apps, agent rights and routines all stop at a unit's border; only the agents and the platform are shared. A corporate design used by every unit, or a website unit that announces another unit's releases, cannot be expressed.
2. **Agents read the organisation one tool at a time** (`list_units`, `list_stacks`, ...). They do not know where they are: asked "which apps run in my unit?" in a private chat, the commander had to ask back which unit, though the person is in one.

## What Garrison is for, and the words it uses (design)

### What it is for

**Garrison researches, builds and keeps things current for an organisation.** People say what they want in their own words; agents find out what it takes, make it, and keep it up to date as the world it depends on changes; people decide at every step that matters.

Everything it does is one of four kinds of work, in this order, and the words below are chosen so that each has its place:

| Work | What it is | Example |
| --- | --- | --- |
| **Research** | finding out: what exists, what is new, what it would take | the prices and makers of freeze dryers; what changed in a library |
| **Build** | making an artifact or a web app, or changing one | a page for the summer fair; a signup for its stalls |
| **Run** | keeping web apps running, and their data safe | the todo web app's database, its snapshots, its address |
| **Keep current** | changing an artifact when what it follows changes | the fair's page when the programme changes; the news page every morning |

Garrison is not a hosting service with a chat on top: what it holds is what the organisation made and keeps, each with a purpose, a place and what it follows.

### The words

A few words carry the whole system. Each is used for one thing only, in the files, the tools, the prompts and the front end, so that what a person says, what an agent reads and what Git holds mean the same.

| Word | What it is | Example |
| --- | --- | --- |
| **Unit** | a part of the organisation, with its people, its artifacts and web apps, and its own say | todo, research, the shop |
| **Person**, **agent** | who works in it: people decide, agents do the work they are given | alice; the coder |
| **Artifact** | static content, only read: no logic, nothing a reader changes. Written or generated, it is files in Git, served as they are | a page for the fair, a report, a news page, a table of results, a video, a research topic's notes |
| **Web app** | software people interact with in a browser: it has logic, takes input, keeps data of its own | the todo web app, a signup form, a shop |
| **Asset** | a thing a person lives in, owns or uses: a house, a boat, a van, solar panels, a freeze dryer, a spare PC, RAM; kept in the inventory with what it cost, is worth, can do and draws | the boat, the freeze dryer, the old PC |
| **Role** | which way things flow in a unit: consumer (in), prosumer (both ways), producer (out) | `home` a consumer, `energy` a prosumer |
| **Connection** | a link to a system outside Garrison that it reads from, and acts on only where people allow it: the network, the power, Home Assistant (docs/devices.md, "Connections") | the UniFi network, the EcoFlow station |
| **Kind** | what sort of artifact, web app or connection it is, and the recipe for it: what it is, the words people use for it, how it is built, what keeps it current, how it is checked | `page`, `report`, `news`, `web-app` |
| **Follows** | what an artifact is made from and kept current from: a research topic, another artifact, a web app's data, another unit's releases | the news page follows the research topic |
| **Change** | a proposal, a pull request a person reviews | (unchanged) |
| **Routine**, **chain** | work that comes back, and the order agents do one kind of job in | (unchanged) |

**The line between artifact and web app is logic.** Can a reader change anything, or does anything compute when they look? Then it is a web app. Is it the same for every reader, until someone makes a new version? Then it is an artifact. A website that only shows is an artifact; the same website with a contact form is an artifact and a web app (the form), or one web app. "Website" is therefore not a kind: it is a word people use, and the dictionary below says which kind they mean.

An artifact can still change often: agents generate it, from research, from a web app's data, from another artifact, and generate it again when that changes. What makes it an artifact is that between two versions nothing about it moves.

### People, their things, and which way things flow

The line between private and business does not run between people; it runs through one person's life. They consume at home, supply power from the roof, and may one day sell what they make. Garrison does not ask them to choose "private use" or "business use": it sees the whole situation, and gives each part its shape, with three ideas.

**Assets: what a person lives in, owns and uses.** A house, a flat, a boat, a van, solar panels, a battery, a freeze dryer, a garden. To Garrison a house is no different from a freeze dryer: a thing that gives something (shelter, warmth, dried food), takes something (energy, upkeep, rent), and can be measured, through the devices and connections that watch it (docs/devices.md). No way of living is the default: a van with panels and a battery is described like a house with a roof full of them.

```yaml
# home/config/assets.yaml
- name: boat
  is: where we live
  measured: [power/battery, power/solar-in]      # connections that watch it
- name: freeze-dryer
  is: an appliance
  measured: [power/ac-out-1]
```

**The inventory: every asset, what it cost, what it can do.** Assets are kept as an inventory, so that "what do I have?" is a fact Garrison can reason with, not a memory:

```yaml
# home/config/assets.yaml
- name: freeze-dryer
  is: an appliance
  bought: { on: 2025-03-14, for: 2890 EUR }
  worth: 2100 EUR                       # now, the person's guess or a market price the scout found
  state: in use                         # in use, spare, broken, sold
  can: [dry 4 kg a batch]
  draws: { measured: power/ac-out-1 }   # or a figure: { idle: 5 W, working: 900 W }
- name: old-pc
  is: a computer
  bought: { on: 2021-11-02, for: 740 EUR }
  state: spare
  can: [16 cores, 150 W of heat]
  parts: [ram-32gb]                     # assets inside it
- name: ram-32gb
  is: memory
  bought: { on: 2026-12-01, for: 89 EUR }
  in: old-pc
```

- **Adding is a sentence, or a receipt**: "I bought 32 GB of RAM for 89 €", or a photo of the receipt; an agent proposes the entry, and the person merges it. Garrison's own machines are in it by themselves, from what they report (docs/nodes.md), and a spare computer can join as a machine and do work.
- **Parts and wholes**: RAM in a PC, panels on a roof, a battery in a van; spare parts are assets with `state: spare` and no `in`.
- **What it can do, and what it draws**, measured where a device or connection watches it, else as a figure, so every idea can be priced.
- **The inventory is an artifact**: a `table` of assets, with what each cost, is worth and draws now, by unit, which the person reads and shares (with an insurer, say).

**Combining what one has.** The brainstorm reads the inventory with the energy table and the seasons, and proposes uses with their numbers, as ideas in the research feed:

- "Your spare PC mining Monero is an electric heater that earns: in December it heats with 150 W you would spend on heating anyway, and earns about 0.9 € a week at today's rate; from April it costs more than it earns. Run it from November to March?" (its draw measured once it runs; the rate looked up, with its source). The heat is priced against what heats the room now, itself an asset: against an electric heater a kWh of the PC's heat is worth a kWh of power, so what it earns is the gain; against a heat pump, which makes 3 to 4 kWh of heat of one, it is worth a third or a quarter of that, and the miner must earn the rest
- "The freeze dryer stands idle 5 days a week; in summer your solar covers its batches: dried mushrooms, herbs for the neighbours?"

The numbers come from code (the energy table, the measured draw, a looked-up price), never from the model's guess; the idea says what it rests on, and what would change it. Running something on an idea (a miner as a workload on a machine) is a change the person approves, as everything else.

**Roles: which way things flow in a unit.** Each unit has one, in `unit.yaml`:

| Role | Things flow | What matters there | Example |
| --- | --- | --- | --- |
| **consumer** | in: things are used | comfort, safety, what it costs | `home`: where one lives, the network, the appliances |
| **prosumer** | both ways: used and supplied | what it makes and uses, what it earns, its duties | `energy`: solar and battery, feeding the grid |
| **producer** | out: made for others | customers, prices, books, duties | `mushrooms`, once its case says go |

- **One asset, one unit; one thing can still play two roles**: the house is in the consumer unit `home`, the panels on its roof in the prosumer unit `energy`. Units link what they share: `energy` supplies `home`, `home`'s freeze dryer draws from `energy`, and the energy table prices each batch (docs/devices.md, "Energy").
- **A role can change**: a research topic that graduates becomes a producer; an `energy` unit that only stores and uses its power is a consumer until it feeds the grid.
- **Research is a purpose, not a role**: finding out is not a flow. A research unit is a consumer (it takes in what the world says, for the person) until one of its topics starts producing, and graduates.
- **Duties come with roles.** A prosumer or producer has obligations that depend on the country and its size: registering a power system (in Germany, the Marktstammdatenregister and the grid operator), yearly meter readings and the feed-in statement, invoices, registering a business past a threshold. The scout looks them up for the person's country, with sources; Garrison keeps them as a checklist and routines in that unit, and says plainly that it is not tax or legal advice.

**The situation: who uses Garrison, and where they stand.** Onboarding is not a form but a conversation, the commander's first with a person, which ends in a description of them in their own words, `situation.md`, which they read and change, and every agent knows:

- **what they live in and with**: a house, a flat, a boat, a van; owned or rented; who else lives there;
- **what they have**: the assets above, and what already runs (a UniFi network, an EcoFlow station, a smart plug), which Garrison may connect to;
- **what they do**: work, skills, interests;
- **what they want of Garrison**: to know, to save, to earn, to build.

From it, the commander proposes the units that fit, each with its role, and the person confirms each: "You live on a boat with solar and a battery: shall I make `home`, connecting the battery and the panels? You mentioned the freeze dryer and mushrooms: shall I start `research` with those two topics?" So the units are the person's situation, organised; and the brainstorm (Research and development, "Brainstorm") starts from what they actually have, not from advice for everyone.

### Artifacts

Every artifact is a repo of files, and says in it what it is, in `artifact.yaml`:

```yaml
# animalfacts/channel/artifact.yaml
kind: page
purpose: The public page of our channel: every short, newest first.
public: true
follows:
  - media: animalfacts/shorts          # a new short: a new version of the page
  - artifact: animalfacts/storyboards   # a story's title and text
```

- **It needs no server of its own.** One stack of the platform, `garrison/artifacts`, serves every artifact's files from its repo's `main` (or a built folder, `site/`), at `<name>.<unit>.<domain>`, behind the sign-in unless `public: true`. No stack per artifact, nothing to keep running, nothing to back up but Git. A new version is a merge.
- **What it is** (`kind`, `purpose`) travels with it: a transfer to another unit takes it along.
- **What keeps it current** is `follows`, and its kind says how (below).
- **unit.md lists a unit's artifacts and web apps apart**, each by kind, with its purpose, its address and what it follows; the Apps page in the front end becomes Web apps, with Artifacts beside it.

**Web apps stay as apps are now**: a repo with code, a stack in the unit's config that its people approve, environments, data, snapshots. A web app says what it is in `artifact.yaml`'s sibling, `webapp.yaml` (`kind`, `purpose`), and what it needs to stay alive in `upkeep.yaml`, as now.

### Kinds

A kind is the recipe for one sort of artifact or web app, a file in `garrison/config/kinds/`, kept by root admins. Garrison ships the defaults; the templates, chains, skills and checks that exist today become parts of them.

```yaml
# garrison/config/kinds/page.yaml
name: page
is: artifact
about: Pages people read or watch in a browser, the same for everyone: no forms, no logins of their own, nothing that computes.
words: [website, site, homepage, web page, landing page, page for, info page]
not: [form, signup, shop, booking, dashboard that updates live]    # these need a web app
schema: schema:WebPage                                             # the standard term (The graph, below)
built:
  template: page                                                   # templates/kinds/page/
  by: coder
  skills: [design]
keeps:
  - when: { follows: research }
    chain: news-page
  - when: { follows: releases }
    chain: product-news
checks: [it is served, its links work, it uses the design, it has no script that sends anything]
asks: [what it is for, who may see it]
```

| Kind | Is | What it is | From today |
| --- | --- | --- | --- |
| `page` | artifact | pages people read or watch | template `news`'s page, generated |
| `news` | artifact | what is new on a topic, newest first | template `news`, chain `news-page` |
| `research` | artifact | a topic followed: notes and a plan | template `topic`, chain `research` |
| `report` | artifact | a document to read and pass on: text, figures | (new) |
| `table` | artifact | rows to read: results, a price list, who paid (filled in elsewhere) | (new) |
| `video` | artifact | a short, a clip | `@designer`'s media |
| `storyboards` | artifact | the stories of a channel's shorts | template `storyboards` |
| `case` | artifact | whether an interest could be a business: market, numbers, assumptions to test, steps ("From an interest to a business") | (new) |
| `channel` | artifact | a channel's page of shorts | template `channel`, a page from now on |
| `design` | artifact | how everything looks: tokens, components, a guide, the logo; the reference every other artifact and web app follows | Garrison's front end (`ui/src/app.css`) |
| `web-app` | web app | software people work in, with data of its own | template `todo` |
| `form` | web app | input people send: a signup, a survey, a booking | (new, small) |

- **A kind is `is: artifact` or `is: web-app`**, and that decides the rest: an artifact kind's template is files and is served by `garrison/artifacts`; a web app kind's has code, a stack and upkeep.
- A kind names its standard term (schema.org: `WebPage`, `Report`, `Dataset`, `VideoObject` for artifacts, `WebApplication` for web apps), so every artifact and web app is also a node of the graph (below).
- **A unit extends them**, in its own `config/kinds/`: words of its own (`words: [the shop page]`), a kind of its own (`extends: table`, a price list with its columns), never a weaker check. A unit's words win in that unit.
- **Evals go by kind:** a case can say `kind: page`, and a change of a kind's file runs the cases of its kind (`garrison/evals`).

### The design: the reference everything is built from

Every artifact and web app is made to look like something; without a reference, each agent invents a look of its own, and a unit's pages and tools look like five different places. So the look is an artifact too, of the kind `design`, and every other artifact and web app follows it.

**Garrison's own design** is the default, `garrison/design`, made from Garrison's front end so that what people build looks like the place they build it in. It is files, read by people and by agents:

| File | What it holds |
| --- | --- |
| `tokens.css` (from `tokens.yaml`) | colours for light and dark, type, spacing, radii, shadows: CSS variables, as `ui/src/app.css` has them now |
| `components.html` | each part as it should look and be marked up: header and navigation, buttons, forms and their errors, tables, cards, lists, empty and loading states, a page's layout on a phone and a desk |
| `guide.md` | how to use them: layout, tone of the words, what goes where, accessibility (contrast, focus, labels), what never to do (colours of one's own, a second font) |
| `logo.svg`, `icons/` | the mark and the icons |

- **Served like any artifact**, by `garrison/artifacts`, at `design.<domain>`: public, as a design holds nothing private, so public pages can use it too.
- **Garrison's front end uses it** (its `tokens.css` instead of its own variables), so the reference and the place agree, and a change shows in both.

**A unit's own design**, when its people want one ("our shop should look playful, in purple"): `<unit>/design`, also of the kind `design`, which names what it extends and changes only what differs:

```yaml
# shop/design/artifact.yaml
kind: design
purpose: The shop's look: Garrison's, warmer, in our purple, with our logo.
extends: garrison/design        # what it does not say is Garrison's
```

- **Which design applies**: the unit's own if it has one, else Garrison's; unit.md says which ("Design: shop/design, extending garrison/design"). `@designer` makes a unit's design on request, as a change its admins review: tokens and logo first, the guide's tone, never fewer of the guide's rules on accessibility.
- **A new unit** is asked once whether it uses Garrison's design or wants its own; most never need one.

**How it is used:**

- **Every kind follows the design by default**: its template links `https://design.<domain>/<unit>/tokens.css`, which serves the unit's design or Garrison's, so a change of tokens (a colour, a font size) shows everywhere without a new version of anything.
- **Agents read it before they build anything visual**: the skill `design` loads the unit's design, its guide and its components, for the coder and the designer; a kind's `built.skills` names it. "Make a todo app" starts from the template, which already uses the design, and anything new the agent adds is made of the design's components.
- **It is checked**: every visual kind's `checks` include "uses the design": no colours or fonts of its own outside the tokens, the components' markup where one exists (a check on the change, before a person reviews it). Evals by kind check that agents ask for and follow it.
- **A change beyond the tokens** (a component's markup, a layout) cannot show by itself: the chain `design-update` proposes it to each artifact and web app that follows the design, a change for its unit's people, as `software-updates` does for images.

### The dictionary: from what people say to what they mean

People say "I want a website", "a page for the fair", "a list of who paid": loosely, as they should. Agents look the words up before they act:

- **`define`**, a tool for every agent: words in, the kinds they may mean out, each with what it is, whether it is an artifact or a web app, and what it needs to know before it is built (its `asks`); the unit's own words first. "a page for the summer fair" → `page`; "who paid, as a list" → `table`; "a website where people sign up for stalls" → `page` and `form`, or `web-app`.
- **One kind fits:** the agent goes on with its recipe, asking only what the kind's `asks` say is missing.
- **More than one fits, or the line between artifact and web app is unclear:** it asks, in the person's words, not Garrison's: "should people only read it, or also sign up or send something on it?". The answer decides artifact or web app.
- **None fits:** it says what is closest, and once the person has said what they meant, proposes the word to the unit's dictionary (a pull request on its `kinds/`): the next time, it knows.
- **The commander** resolves words into a kind before it hands work over, and the kind's `built.by` is whom it goes to: the hand-over carries the kind, so the agent who builds it does not guess again.

So prompting stays loose, and the system stays exact: what a person says is mapped once, in the open, to a kind everyone shares.

### Keeping artifacts current

An artifact `follows` sources; its kind's `keeps` says which chain or routine makes its next version when one changes. Garrison makes the routines from them, as it makes upkeep's tasks into routines now:

| Follows | A new version when | Example |
| --- | --- | --- |
| `research: <unit>/<topic>` | the topic's notes or plan change on main | the freeze-dryer page shows the newest findings |
| `artifact: <unit>/<repo>` | that artifact's main changes | the fair's page when its programme (a report) changes |
| `webapp: <unit>/<stack>` | an export of the web app's data changes | the results table from the signup's entries |
| `releases: <unit>/<repo>` | a release of it | the page announces todo 1.4 |
| `media: <unit>/<share>` | a file is added | the channel's page lists a new short |
| `design` (always) | the design's tokens change: nothing to do, they are linked; its components change: `design-update` | a new font size shows on every page; a new button's markup is proposed to each |
| `schedule` | its time comes | the news page every morning |

- **Every version is a change**: the routine proposes it, and the kind's chain says whether it merges by itself (`merge: auto` for news, review for a public page).
- **Web apps are followed through what they publish**, never read live by an artifact: a web app exports what an artifact may show (a file in its repo, written by its upkeep), so the artifact stays static and the web app decides what leaves it.
- **No loops:** the dictionary refuses follows that come back to where they start.
- **Across units** only what is published: following another unit's artifact needs its `publishes.yaml` to name it, as releases do now.

### What changes, and what stays

| Now | Becomes |
| --- | --- |
| "app" for everything made | "artifact" for what is only read, "web app" for what has logic |
| the templates `news` and `channel`, small Go servers | artifact kinds: files, generated, served by `garrison/artifacts`; their pages built when what they follow changes |
| `templates/app/<name>/` | `templates/kinds/<kind>/` |
| "app" in the files, tools and front end (`create_repo`, the Apps page, unit.md's Apps) | "web app" (`webapp`, `web-app` in names) |
| a stack per page | none: one platform stack serves every artifact |
| the Apps page | Web apps and Artifacts, each by kind |
| `create_repo` with `template` | `create_artifact` (kind, name, purpose, unit, public): repo from the kind's template, `artifact.yaml`, served at once; web apps as apps now, with `webapp.yaml` |
| the commander's rule to ask back | the same, fed by `define`: the choices it names are kinds, and "only read, or also send something?" |
| stacks, upkeep, routines, chains, members, grants | unchanged for web apps; artifacts use routines and chains |

### Order

1. The kinds files for the defaults (`page`, `news`, `research`, `storyboards`, `web-app`), `artifact.yaml` in their templates, and `define`; the commander and the operator using it. Evals: "a page for the fair" resolves to `page`, "a website where people sign up" asks whether they only read it.
2. `garrison/artifacts`: one stack serving every artifact from Git, private by default; `create_artifact`; unit.md and the front end's Artifacts page. `garrison/design`, from the front end's look, served at `design.<domain>`; the skill `design`; the templates and the front end using its `tokens.css`.
3. `follows` and `keeps`: routines made from them, starting with research → page; `news` and `channel` as artifacts.
4. A unit's own words and kinds, and proposing a new word after a miss; a unit's own design, made by `@designer`, and `design-update`.
5. `report`, `table` and `form` as kinds; web apps exporting what artifacts may follow; "app" renamed "web app" in the files, tools and front end.

## unit.md: each unit, described live

Every unit has a `unit.md`: a Markdown description generated at the moment it is read, from Git and the cluster, never written by hand and never stale. As `AGENTS.md` describes a repository for coding agents, `unit.md` describes a unit for agents, people and other units.

```markdown
# todo: Our todo list

People: alice, carol (admins); bob (member).

## Apps
- web: https://todo.example.org/, from todo/web at 4f2c9e1 (v1.4.0, released 2 days ago), healthy
  - dev: https://dev-web.todo.example.org/, at 9a01b7c

## Recent
- v1.4.0 of todo/web: due dates for todos (#12), dark mode (#9)
- carol merged #14 into dev, 3 hours ago

## Agents here
- coder: may change todo/web on dev, for members; routine nightly-tests
- designer: no rights here

## Uses
- the design garrison/design

## Publishes
- releases of todo/web, to the unit website
```

- **Agents get it with every turn** in the unit they work in, in their system prompt: they know its apps, versions, health and people without asking.
- **People see it** on the dashboard, a page per unit (`https://garrison.<domain>/u/<unit>`), also as Markdown (`/u/<unit>.md`).
- **Other units read what is published to them:** the website's agent reads the parts of todo's `unit.md` that todo publishes to it (a tool `read_unit`), nothing else.
- **What each reader sees** follows the rights there are: a person sees what they may read in the Git server and the feed; an agent what its unit's people may.

## Links between units

Units link to each other in Git, each side in its own config, each reviewed by that unit's admins. A link works only when both sides declare it.

| Link | Declared by | Example |
| --- | --- | --- |
| **uses** | the user of something shared | every unit uses the corporate design |
| **publishes** | the sender, in `publishes.yaml` | todo publishes releases of `web` to `website` |
| **subscribes** | the receiver, a routine with `on:` another unit's event | website runs `product-news` on a release of `todo/web` |
| **reads** | given by the sender with publishes | website's agents read todo's release notes, nothing else of todo |

### Shared: one design for every unit

The design is an artifact that every unit's artifacts and web apps follow: Garrison's own by default, or a unit's that extends it (What Garrison is for, "The design"). It replaces the earlier idea of a repo `garrison/brand` with a chain `brand-update`: the same, as a kind (`design`) with its chain (`design-update`).

### Events: todo releases, the website announces it

1. A release: a tag of a unit's repo in the Git server (annotated, with its notes), recorded in the feed (a new kind, `release`), with its notes and the pull requests merged since the last one.
2. `todo/config/publishes.yaml`: `- {what: releases, repo: web, to: website}`. todo's admins decide what leaves their unit.
3. `website/config/routines.yaml`: `- {agent: coder, name: product-news, on: {release: todo/web}, chain: product-news}`.
4. The chain `product-news`: the coder reads the release through `read_unit` (only what todo publishes), writes "What's new in Todo 1.4" in the design guide's voice into the website's repo, and proposes it; a website admin reviews it.

## Events and reactions: when one part changes, who must know

Something changes in one place (a machine joins, a unit is made, a deploy fails), and other parts must follow: a metric scraped, a file in Git changed, a person asked. Two rules, in this order:

1. **Discover, do not notify, where it can.** A consumer that reads the state live needs no notice and cannot miss one. Prometheus finds every machine by itself: node-exporter is a DaemonSet, found through the DNS of its headless Service, and the kubelets through Kubernetes (`role: node`), so a machine that joins is scraped without a file changing (checked by the scenario `nodes`). unit.md, `list_stacks` and the Storage dashboard read the state the same way. This stays the first choice.
2. **Where Git must change, an event starts a routine, and the routine proposes the change.** Git is the source of truth, so a reaction that changes it is a pull request a person approves, never a write behind their back.

**Events** are what the feed records already (deploys, moves, migrations, copies, restores, members, releases, routines), and some it does not yet: machines joining and leaving, units made. Each has a kind, a status and its unit.

**Built:** routines `on_event: { kind: deploy }` (status `failed` unless named) on a unit's own events in the feed, each event once, with the events in the task; and `on_check: { repo: config }` on a check that starts failing on a pull request, with what it refuses. Not yet: machines and units as events, garrison's events for garrison's routines, and events published to other units.

**A routine on an event**, beside `every`, `on_push`, `on_release` and `on_alert`:

```yaml
# garrison/config/routines.yaml
- agent: operator
  name: new-machine
  on_event: { kind: machine, status: joined }
  task: Propose the new machine's disks for storage/pools.yaml, and ask a root admin which class each is.
```

| Event | Reaction, proposed |
| --- | --- |
| A machine joins | its disks for `pools.yaml`, asking each one's class (docs/storage.md) |
| A machine is to leave | a move for every environment whose data is on it |
| A config pull request fails on placement, or the deployer refuses a stack | the ways out, and a migration (docs/storage.md; built: `on_check`, `on_event`) |
| A unit is made | the website's directory of units gets it; the operator asks for its purpose |
| A release of a repo another unit follows | that unit's news (built: `on_release`) |

- **Who hears what:** a unit's routines hear its own events; another unit's only if that unit publishes them to it in `publishes.yaml` (`- events: deploy, to: [ops]`), as releases now. garrison's events (machines, units) reach garrison's routines, and units that garrison publishes them to.
- **Each event once:** a routine runs once per event (its key, as `on_release` keeps the last tag), and a run that has nothing to do answers `NOTHING TO DO` and posts nothing.
- **Written down, not remembered:** what a unit reacts to is in its `routines.yaml`, what it lets others hear in its `publishes.yaml`; unit.md lists both, so the links between parts of the organisation are part of its map (garrison.md, below).

## A world view: the whole organisation, and where a unit fits

unit.md describes one unit. Agents also need the whole: what the organisation is for, what each unit does, and how they relate; and a new unit must find its place in it, not just be made.

- **Each unit says what it is for**, in its own words, in `config/unit.yaml`, written by its people and changed by pull request; the approval check refuses a unit without a purpose:

  ```yaml
  purpose: The todo app our customers use to plan their week.
  serves: customers            # who it is for: customers, the team, other units
  offers: [releases of app]    # what others may use of it
  needs: [corporate design]    # what it uses of others
  related: [website, support]  # units it works with
  ```

- **The organisation says its mission once**, in `garrison/config/organisation.md`, kept by root admins: what it does, its divisions, its principles (for example "one unit per product; everything public uses the corporate design").
- **garrison.md, generated live** like unit.md, by code, never by an agent: the mission; every unit with its purpose, what it offers and needs; the links between units; what is shared (the design, the models). Agents get a short form of it with their turns; people see it on the dashboard, the organisation at a glance.
- **A new unit is placed, not only made.** The operator's new-unit conversation asks what it is for and for whom; compares that with the other units' purposes in garrison.md and suggests the links that fit ("the website unit announces releases; shall the new app publish its releases there?"), which is reasoning over facts, where the model is good; asks whether it uses the corporate design; then makes the unit with its `unit.yaml`, and proposes each link to the other unit as a pull request its admins approve. `create_unit` takes a purpose, so no unit comes without one.
- **The map stays coherent**: a monthly routine of the operator reads garrison.md and reports in garrison's feed units without a purpose, or whose purpose no longer matches what they run; units that overlap; links that are likely missing ("todo releases often; no unit announces it"). It proposes; people decide.

## Research and development: topics that grow into units (design)

Not every interest is a project. Someone follows freeze dryers, exhaust systems or a market long before they build anything; when they do (a freeze-dryer business of their own), what was gathered should go with it. So interests live in one unit, `research`, and a topic that becomes a project **graduates** into a unit of its own, taking its repo, page, data, routines and secrets along.

**Where something new goes** (built): agents put an app where it belongs by its purpose, which the unit's description says (unit.md's title). Asked about a unit for something that does not plainly fit (a news page on freeze dryers in a unit for todos), the commander and the operator ask first: another of the person's units, `research`, a new unit, or this one all the same. `create_unit` asks for the purpose. Tested in `commander`. Until `unit.yaml` (the world view, above), the purpose is the unit's description in the Git server.

**The research unit.** Made on first need, by the operator, with the purpose "research: news, notes and plans on topics we follow". One repo per topic, from the template `topic` (the `news` template grown by three files):

| File | What | Kept by |
| --- | --- | --- |
| `topics.md` | what to follow, in the person's words: questions, sources to prefer, what to leave out | people |
| `news.yaml` | what is new, with sources, newest first (the page) | the chain `news-page`, as now |
| `notes/<date>.md` | what was found that lasts: prices, makers, forums' opinions, regulations | the chain `research`, below |
| `plan.md` | where this could go: market, costs, risks, open questions, next steps | the chain `research`, on request or monthly |

Each topic is an app (`<topic>.research.<domain>`, the page lists news, notes and the plan) with its routines in research's `routines.yaml`: `news-page` daily, `research` weekly. The chain `research`: the scout searches and reads (pages, forums, shops, through `browse` where a site needs it), the coder writes notes and the plan as a pull request that merges by itself (`merge: auto`, like `news-page`: it changes only that topic's text). An analyst of its own is not needed while the coder's prompt and the chain's steps say what a plan holds; it comes when its prompt grows apart.

**Moving an app between units** (built, tested in `transfer`; the old address does not redirect yet). One request in the source unit's config, like a move between machines:

```yaml
# research/config/transfers/freezedryer.yaml
repo: freezedryer            # the repo, with its history, issues and pull requests
stack: freezedryer           # its stack, every environment, and their data
to: freezedryer              # the unit it goes to; it exists already
routines: [freezedryer-news, freezedryer-research]   # its routines, by name
secrets: [freezedryer]       # its secrets, encrypted again for the new unit
```

- **Two units agree, in one pull request.** The approval check passes only with an approval by an admin of each unit (a root admin counts for both): the source gives it away, the target takes it in. Agents propose it; they never merge it, whatever their grants: it stops an app and changes its address.
- **The deployer**, once it is merged, with each step in the feed:
  1. checks that the target unit exists and that the names are free there;
  2. moves the repo in the Git server (its history and changes go along); a repo or stack that has the new unit's own name is called `web` there, as nothing in a unit has its name;
  3. writes the stack, the routines and the secrets (decrypted, then encrypted with the target's key) to the target's config, on `main`, as the platform's account: both units' admins approved exactly these files in the transfer; and takes them out of the source's config in the same way;
  4. copies the images of the commits it runs to the new unit's name in the registry; stops the app, renames its datasets (`<pool>/research/stacks/freezedryer` → `<pool>/freezedryer/stacks/web`: a `zfs rename` on the same machine, instant, nothing copied), swaps its volumes for the new unit's there, carries its generated passwords over, and the next sync starts it in the new namespace; the old address is to redirect for 30 days (not yet);
  5. marks the request done, so it runs once.
- **Down for seconds**: stop, rename, start. Its data never leaves the machine; a move to another machine is a separate step, as now.
- **What does not move**: grants (the new unit's people decide what the agents may do there; the transfer's comment lists the old ones as a suggestion), shares it mounts from the old unit (refused, naming them, as a move does: publish them first, or leave them out).

**Graduation** is a transfer into a new unit, offered when someone says the topic has become a project ("we are building our own freeze dryer business"): the operator proposes the new unit with its purpose (from `topics.md`), its people, and the transfer; the person approves both. A topic can also join a unit that exists already, the same way. And back: an app put in the wrong unit moves out by a transfer too, which is how the freeze-dryer page that went into `todo` moves to `research`.

### From an interest to a business

The research unit is where a business can start: not with a plan, but with what a person is curious about. Garrison carries it along one path, in plain words, and each stage is made of what it already has:

| Stage | What it is | Made of |
| --- | --- | --- |
| **Interest** | something a person cares about: "growing mushrooms at home" | a sentence in the chat, or an answer in the interview |
| **Research** | following it: news, notes, what people say, prices | a topic: its `news` and `research` artifacts, kept current by `news-page` and `research` |
| **Opportunity** | "could this be a business?" | a `case` artifact, from the research |
| **Experiment** | testing whether anyone wants it, cheaply | a `page` and a `form` (a waitlist), a test batch measured by a connection |
| **Venture** | it is real | graduation: a unit of its own, by a transfer (built) |

Nothing on the path is forced: most interests stay interests, and that is their use. The path is there for the one that turns out to be more.

### The interview: knowing what to follow

A research unit does not start empty. Its agent (the scout, leading the chain `interview`) asks the person, in a few short turns, not a form:

- what they do, and what they enjoy; what they would like to learn;
- what they already have: a freeze dryer, a garden, a workshop, a skill, a network (Garrison's connections and devices show some of it);
- how much time and money they could give, and what they want of it: to know, a hobby, a side income, a business.

From the answers it proposes topics, each with one line on why ("you own a freeze dryer and like cooking: freeze-dried meals"), and the person picks. What it learnt stays in the unit as `interests.md`, the person's own words, which they can read and change, and which the brainstorm (below) reads. It asks again, briefly, every few months, or when the person says something changed.

### The feed, steered by the person

A research unit's page in the app is its feed: what each topic found, newest first, each item with its source and one line on why it is there. Each item has **like**, **dislike** and **more like this**; the page has a field to add a topic, and the chat with the unit's agents beside it.

- **Reactions are Garrison's own**, kept with the feed's events in Garrison's database (an event's reactions, by person), not a web app's: any unit's feed can have them later, and nothing needs to run for them.
- **They steer the topic**: the chain `news-page` reads the reactions since its last run and keeps the topic's `topics.md` in step: a source liked often is preferred, an angle disliked is left out, "more like this" adds what that item was about. Each such change is a proposal the person sees ("you liked three items on grow kits: follow grow kits too?"), so the feed never changes behind their back. A topic with `merge: auto` takes small ones by itself, and says so in the feed.
- **Adding a topic is a sentence**: "I'm interested in mushrooms, growing them at home" in the field or the chat. The agent asks at most two plain questions (just curious, or maybe more one day? anything to leave out?), makes the topic from the kind `research`, and the first items arrive within the hour.

### Brainstorm: crossing what is followed

Brainstorming is a mode of the research unit, not a unit of its own: one place for what is followed and what it could become. A routine, weekly, or on request ("any ideas?"), reads every topic's notes, `interests.md`, and what the person has (devices, connections, other units' purposes), and crosses them:

- "You own a freeze dryer and follow mushrooms: freeze-dried mushroom powder sells at 4 to 8 € per 100 g (sources)."
- "Your solar covers 60 % of the dryer's batches in summer: drying is cheapest from May to August."

Each idea is an item in the feed, liked or disliked like any other; one liked becomes a topic of its own, or a case at once if the person asks "could this be a business?". Ideas name their sources and what they rest on, and never present a guess as a fact.

### The business case

A `case` is an artifact kind: a document to read and pass on, written from the research and kept current with it.

```yaml
# garrison/config/kinds/case.yaml
name: case
is: artifact
about: Whether an interest could be a business, and how to find out, from the research, with sources.
words: [business case, business plan, could this be a business, is this worth it, strategy]
schema: schema:Report
built: { template: case, by: coder, skills: [design, business-case] }
follows: [research]                     # the topic's notes and plan
keeps: [{ when: { follows: research }, chain: research }]
asks: [what the person wants of it (a side income, a living), how much time and money they could put in]
```

It holds, each part from the research and marked where it is a guess:

- **The idea in one line**: what, for whom, why now.
- **The market**: who sells it already, at what price, what customers say, with sources.
- **The numbers**: what one unit costs to make (supplies; energy per batch from the unit's power connection and the machine's measured draw, docs/devices.md, "Energy"; the person's time), what it sells for, how many would pay the costs.
- **The riskiest assumptions**, each with a cheap experiment: "will 30 people join a waitlist in a month?" is a `page` and a `form`, which the unit builds on request; "can we dry 2 kg a batch?" is a test batch the energy table measures. Each experiment's result goes back into the case.
- **A strategy in steps**, what each costs, and when to stop.

The case is never a verdict: it says what is known, what is guessed and what to test next. When the person decides to go ahead, the topic graduates (above): a unit of its own with its purpose from the case, taking the topic's repo, its case, its experiments and their data along.

### Order

1. The interview (`interview` chain, `interests.md`) and adding a topic in a sentence, with the kinds `research` and `news` (docs/ontology.md, "The words", step 1).
2. Reactions on feed items in the app, and `news-page` steering `topics.md` from them.
3. The brainstorm routine and its ideas in the feed.
4. The kind `case`, its template and skill `business-case`; experiments as `page` and `form`.
5. Graduation offered from a case.

## Mission command: doctrine as the backbone

Garrison's names and its command structure ([Hierarchical-AI-Agent-Command-Structure.md](Hierarchical-AI-Agent-Command-Structure.md)) come from the military already. Of military ontologies, the formal data models (NATO's JC3IEDM and MIP Information Model, the C2SIM ontology) are built for armies exchanging battlefield data, and too heavy for an organisation of software units; they are not used. Doctrine is used: *mission command* solves what the agents keep running into, independent units acting on their own without asking back, yet in one direction. Its concepts map onto Garrison:

| Doctrine | In Garrison |
| --- | --- |
| **Commander's intent**: the purpose, so that units decide rightly without asking | a unit's `purpose` (`unit.yaml`), the organisation's mission (`organisation.md`) |
| **Order** (OPORD: situation, mission, execution, constraints, command and signal) | `ask_agent`: the situation from unit.md, `task`, a new `intent` (why), `limits`, `done_when`, `mode` |
| **Situation report** (SITREP) | unit.md and garrison.md, generated as they are read |
| **Rules of engagement** | grants, and what no grant can lift |
| **Task organisation** | chains of command, grants |
| **Commander's critical information requirements** (CCIR) | per unit, what agents bring to a person at once (`config/unit.yaml`: `tell_at_once`, e.g. a failed deploy of main, a day's cost over a sum) |
| **After action review** (AAR) | after each chain run: what was meant, what happened, why, what to keep and change; it feeds the lessons agents record already |

Language models know these forms well: an order with intent, situation, mission, limits and an end state is followed more reliably than a paragraph, and most mistakes the question bank found (`test/e2e/questions.tsv`) were missing situation or missing intent. What people read stays plain ("purpose", not "commander's intent"); the structure underneath is doctrine.

## The graph: YAML that reads like RDF (design)

Garrison's files stay YAML, as people write and review them. Underneath, everything they say is one graph, built the way RDF is: things with names, and statements about them, *subject, predicate, object*. Then one schema checks it (as SHACL does) and one query asks it (as SPARQL does), and an export to real RDF stays possible.

### Every thing has a name

A name is `<kind>:<path>`, the path as people already know it; it is an RDF IRI below `https://garrison.<domain>/o/`.

| Thing | Name | From |
| --- | --- | --- |
| Unit | `unit:animalfacts` | a unit of the Git server |
| Person | `person:alice` | Keycloak, `members.yaml` |
| Repo | `repo:animalfacts/channel` | the Git server |
| Artifact | `artifact:animalfacts/channel`, typed by its kind (`a page`) | its repo's `artifact.yaml` |
| Web app | `webapp:animalfacts/filebrowser` | `stacks/filebrowser.yaml`, its repo's `webapp.yaml` |
| Environment | `env:animalfacts/dev-filebrowser` | the app's environments; its address `dev-filebrowser.animalfacts.<domain>` |
| Volume, share | `volume:animalfacts/filebrowser/database`, `share:todo/media` | the stack, the shares |
| Machine | `machine:node2` | Kubernetes |
| Agent | `agent:operator` | `garrison/config/agents/` |
| Grant, routine | `routine:animalfacts/operator/failed-checks` | `grants.yaml`, `routines.yaml` |

Names follow the addresses, most general part first in the path: what `filebrowser.animalfacts.<domain>` is on the web, `app:animalfacts/filebrowser` is in the graph.

### Standard vocabularies, where they fit

The YAML keeps short names (`memberOf`, `mounts`); the vocabulary maps each to a term of a standard vocabulary where one fits, and coins a `garrison:` term only where none does. Then the exported RDF reads in other tools at once, language models already know the terms, and a unit's own types can build on them.

| Vocabulary | What it is for | In Garrison |
| --- | --- | --- |
| ORG (W3C Organization Ontology) | organisations, their units, memberships with roles | units (`org:OrganizationalUnit`, `org:subOrganizationOf`), membership with its role (`org:Membership`, `org:Role`: admin, member) |
| FOAF | people and groups | people (`foaf:Person`, `foaf:name`) |
| schema.org | everyday things on the web | apps (`schema:SoftwareApplication`, `schema:url`), the website and its content (`schema:WebSite`, `schema:VideoObject` for a short), releases, typed actions (`schema:Action`) |
| Dublin Core (`dcterms`) | metadata of any resource | `title`, `creator`, `created`, `modified`, `source`, `license` of files, pull requests, releases, what an agent made |
| PROV-O | provenance: who did what, for whom, from what | an agent's change for a person (`prov:actedOnBehalfOf`), a deploy from a commit (`prov:wasGeneratedBy`, `prov:used`) |
| SKOS | concepts and taxonomies | the words people use (`skos:altLabel`: organisation, team, group for a unit), a unit's topics, kinds of events, a shop's categories |
| DOAP | software projects | repos, their releases and languages |
| FIBO | finance, formally (OWL): legal entities, contracts, accounts, payments | only for a unit that keeps accounts (a shop's orders and invoices, a club's fees), as its own types build on it |

```yaml
# garrison/config/ontology/vocabulary.yaml
prefixes:
  org: http://www.w3.org/ns/org#
  foaf: http://xmlns.com/foaf/0.1/
  schema: https://schema.org/
  dcterms: http://purl.org/dc/terms/
  prov: http://www.w3.org/ns/prov#
  skos: http://www.w3.org/2004/02/skos/core#
  garrison: https://garrison.<domain>/o/terms#
terms:
  Unit: org:OrganizationalUnit
  Person: foaf:Person
  App: schema:SoftwareApplication
  memberOf: org:memberOf
  adminOf: { term: org:hasMembership, role: garrison:admin }
  title: dcterms:title
  createdBy: dcterms:creator
  actedFor: prov:actedOnBehalfOf
  mounts: garrison:mounts        # no standard term
  runsOn: garrison:runsOn
```

- A term is mapped once, by root admins; a unit's own types name their parent (`Short: { is: schema:VideoObject }`, `Order: { is: schema:Order }`) and add properties of their own.
- Only what is used is mapped: no vocabulary is taken whole, FIBO least of all.

### Statements: the files read as triples

A vocabulary, `garrison/config/ontology/vocabulary.yaml`, says what each key of each file means, as JSON-LD's `@context` does for JSON:

```yaml
# what stacks/<name>.yaml says about app:<unit>/<name>
stack:
  a: App
  ofUnit: unit:{unit}                      # from where the file is
  source: { predicate: builtFrom, object: "repo:{unit}/{value}" }
  services.*.volumes.*.share: { predicate: mounts, object: "share:{share-unit}/{share}" }
  environments.*: { predicate: hasEnvironment, object: "env:{unit}/{label}" }
members:
  admins.*: { predicate: adminOf, subject: "person:{value}", object: "unit:{unit}" }
  members.*: { predicate: memberOf, subject: "person:{value}", object: "unit:{unit}" }
publishes:
  "*.share": { predicate: publishes, object: "share:{unit}/{value}", to: "unit:{to}" }
```

So `stacks/player.yaml` in cinema, mounting `todo/media`, is:

```yaml
- [app:cinema/player, a, App]
- [app:cinema/player, ofUnit, unit:cinema]
- [app:cinema/player, mounts, share:todo/media]
```

**Declared and observed.** Git says what should be; the cluster says what is (`env:todo/todo runsOn machine:node2`, `volume:… storedOn machine:node2`, `env:… health failing`). They are kept apart, as RDF's named graphs do: `declared` from `main`, `proposed` from a pull request's branch, `observed` from the deployer. A check compares them; a query says which it asks.

### Shapes: the rules, in YAML

The checks the approval check runs in Go today become shapes, as SHACL's, in `garrison/config/ontology/shapes.yaml`, which root admins change:

```yaml
- shape: app-has-one-unit
  target: App
  path: ofUnit
  count: 1

- shape: mounts-only-what-is-published
  target: App
  path: mounts
  rule: { owner-is: ofUnit, or-published-to: ofUnit }
  message: "{this} mounts {value}, which {value.owner} does not publish to {this.ofUnit}"

- shape: data-on-one-machine
  target: Environment
  rule: { same: [storedOn, mounts/storedOn] }   # its own data and its shares
  graphs: [proposed, observed]
  message: "{this} would mount data of more than one machine"
  ways-out: placement                            # the refusal's ways out
```

- Simple shapes (`count`, `class`, `pattern`, `in`, `same`, a path through several links) are declarative. A rule too complex for that names a check in Go, `rule: { go: placement }`, so nothing is lost, and moves into YAML as the vocabulary grows.
- One engine runs every shape on a pull request's `proposed` graph: the approval check, the gateway's checks before a pull request, and the deployer before a deploy all run the same rules, as they now run the same Go only by care.
- A unit adds shapes for its own types (below), never weaker ones for the platform's.

### The query: a pattern, as SPARQL's

```yaml
find: [?app, ?machine]
where:
  - [?app, ofUnit, unit:animalfacts]
  - [?app, hasEnvironment, ?env]
  - [?env, runsOn, ?machine]        # observed
```

- A query is a list of triples with variables; the answer is every way to fill them in. Also `optional`, `not` and `filter`, as SPARQL's, and nothing more at first.
- **Agents** get one tool, `query`, instead of one tool per kind: "which apps of the units bob is in failed a deploy this week?" is one query. It answers only what the person may see, as the feed does.
- **unit.md** becomes a set of queries, so what it shows and what an agent can ask are the same facts.

### A unit's own types

```yaml
# animalfacts/config/ontology/types.yaml
Short:
  properties:
    title: { type: string, count: 1 }
    story: { class: Story }
    narratedBy: { class: Voice }
```

Their objects are files, `objects/short/<id>.yaml`, changed by pull request like the rest, checked by the unit's shapes, and asked by the same query.

### Real RDF, when it pays

`garrison graph --turtle` (or `/o/graph.ttl` for root admins) exports the graph as Turtle, and the shapes as SHACL, for a real SPARQL store or another organisation's tools. The YAML stays the source; the RDF is made from it.

### Why not RDF itself

Turtle and SPARQL are harder to read and review than YAML, and a triple store would be one more service to run and keep in step with Git. The YAML keeps reviews readable; naming and statements as RDF has them keep the meaning exact, so the step to RDF stays small.

### Typed actions

"Invite a person", "restore an app", "publish a short" as defined actions with fields, who approves them and their effect: each a shape for its input and a pull request it makes, so actions are checked by the same rules as the files.

## Order

0. The words: artifacts and web apps, their kinds, the dictionary and `define`, `follows` (What Garrison is for, above). It comes before the rest: what the other steps name (apps, topics, the website) are artifacts or web apps of kinds.
1. `unit.md`, generated, in every agent's turn and on the dashboard: it pays off at once (agents that know where they are). **Built**: people, apps (addresses, commit, running or not), repos with their last change, the agents' rights and routines; "Recent", "Uses" and "Publishes" come with the links between units.
2. Releases as events, `publishes.yaml`, routines on another unit's event, `read_unit`, the chain `product-news`: two units working together, end to end. **Built**: `publishes.yaml` for releases, routines `on_release` of another unit's repo with its notes, unit.md's "Publishes". Still to come: releases in the feed, the chain `product-news`, `read_unit` of what another unit publishes.
3. Events and reactions: routines `on_event` and `on_check` (built); machines and units as events in the feed, events published to other units in `publishes.yaml`; then the new machine's disks.
4. The design: see step 0 (What Garrison is for, "The design").
5. The world view: `unit.yaml` with each unit's purpose, `organisation.md`, garrison.md generated and given to the agents; then the operator's new-unit conversation, links proposed to both units, and the coherence routine.
6. Mission command: `intent` in `ask_agent` and the chains' steps, `tell_at_once` per unit, an after action review after each chain run.
7. Research and development: the placement rule (built); transfers between units (built, but for the old address's redirect); the template `topic` and the chain `research`; graduation in the operator's prompt.
8. The graph: names and the vocabulary (mapped to ORG, FOAF, schema.org, Dublin Core, PROV-O and SKOS), the graph built from `main` and the deployer's state, the `query` tool; then the shapes, moving the approval check's rules into them one by one; then a unit's own types, typed actions, the export to RDF.
