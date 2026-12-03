# Garrison as an ontology of the organisation (design)

A proposal; its first part, `unit.md`, is built (see [status.md](status.md)). [spec.md](spec.md) is the design of what is built.

## The idea

Garrison already models an organisation: units, people and their roles, repos, apps and their environments, agents with their rights and routines, chains of command, secrets, models, snapshots. Each is a file in Git, changed by a reviewed pull request, carried out by the deployer, and recorded in the feed. That is an ontology: typed objects, links between them, governed actions that change them, and a history, which people and AI agents work on together.

What is missing is to make it explicit, and to let units work together:

1. **Units are divisions, and today islands.** People, repos, apps, agent rights and routines all stop at a unit's border; only the agents and the platform are shared. A corporate design used by every unit, or a website unit that announces another unit's releases, cannot be expressed.
2. **Agents read the organisation one tool at a time** (`list_units`, `list_stacks`, ...). They do not know where they are: asked "which apps run in my unit?" in a private chat, the commander had to ask back which unit, though the person is in one.

## unit.md: each unit, described live

Every unit has a `unit.md`: a Markdown description generated at the moment it is read, from Git and the cluster, never written by hand and never stale. As `AGENTS.md` describes a repository for coding agents, `unit.md` describes a unit for agents, people and other units.

```markdown
# todo: Our todo list

People: alice, carol (admins); bob (member).

## Apps
- todo: https://todo.example.org/, from todo/app at 4f2c9e1 (v1.4.0, released 2 days ago), healthy
  - dev: https://dev-todo.example.org/, at 9a01b7c

## Recent
- v1.4.0 of todo/app: due dates for todos (#12), dark mode (#9)
- carol merged #14 into dev, 3 hours ago

## Agents here
- coder: may change todo/app on dev, for members; routine nightly-tests
- designer: no rights here

## Uses
- the corporate design garrison/brand

## Publishes
- releases of todo/app, to the unit website
```

- **Agents get it with every turn** in the unit they work in, in their system prompt: they know its apps, versions, health and people without asking.
- **People see it** on the dashboard, a page per unit (`https://<domain>/u/<unit>`), also as Markdown (`/u/<unit>.md`).
- **Other units read what is published to them:** the website's agent reads the parts of todo's `unit.md` that todo publishes to it (a tool `read_unit`), nothing else.
- **What each reader sees** follows the rights there are: a person sees what they may read in Gitea and the feed; an agent what its unit's people may.

## Links between units

Units link to each other in Git, each side in its own config, each reviewed by that unit's admins. A link works only when both sides declare it.

| Link | Declared by | Example |
| --- | --- | --- |
| **uses** | the user of something shared | every unit uses the corporate design |
| **publishes** | the sender, in `publishes.yaml` | todo publishes releases of `app` to `website` |
| **subscribes** | the receiver, a routine with `on:` another unit's event | website runs `product-news` on a release of `todo/app` |
| **reads** | given by the sender with publishes | website's agents read todo's release notes, nothing else of todo |

### Shared: a corporate design for every unit

- The design lives once, in `garrison/brand` (or a unit of its own that owns it): design tokens (colours, fonts, spacing) as `tokens.yaml`, the logo as SVG, and a short guide to tone and style.
- A stack serves it at `https://brand.<domain>/` (`tokens.css`, the logo), so every unit's site uses the same files, not copies.
- `@designer` and `@coder` load the guide for anything visual, in every unit; the app templates start from `tokens.css`.
- When it changes, a chain `brand-update` proposes the change to each unit that uses it, a pull request for its admins, as `software-updates` does for images.

### Events: todo releases, the website announces it

1. A release: a tag or release of a unit's repo in Gitea, recorded in the feed (a new kind, `release`), with its notes and the pull requests merged since the last one.
2. `todo/config/publishes.yaml`: `- {what: releases, repo: app, to: website}`. todo's admins decide what leaves their unit.
3. `website/config/routines.yaml`: `- {agent: coder, name: product-news, on: {release: todo/app}, chain: product-news}`.
4. The chain `product-news`: the coder reads the release through `read_unit` (only what todo publishes), writes "What's new in Todo 1.4" in the brand's voice into the website's repo, and proposes it; a website admin reviews it.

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
- **garrison.md, generated live** like unit.md, by code, never by an agent: the mission; every unit with its purpose, what it offers and needs; the links between units; what is shared (the brand, the models). Agents get a short form of it with their turns; people see it on the dashboard, the organisation at a glance.
- **A new unit is placed, not only made.** The operator's new-unit conversation asks what it is for and for whom; compares that with the other units' purposes in garrison.md and suggests the links that fit ("the website unit announces releases; shall the new app publish its releases there?"), which is reasoning over facts, where the model is good; asks whether it uses the corporate design; then makes the unit with its `unit.yaml`, and proposes each link to the other unit as a pull request its admins approve. `create_unit` takes a purpose, so no unit comes without one.
- **The map stays coherent**: a monthly routine of the operator reads garrison.md and reports in garrison's channel units without a purpose, or whose purpose no longer matches what they run; units that overlap; links that are likely missing ("todo releases often; no unit announces it"). It proposes; people decide.

## Research and development: topics that grow into units (design)

Not every interest is a project. Someone follows freeze dryers, exhaust systems or a market long before they build anything; when they do (a freeze-dryer business of their own), what was gathered should go with it. So interests live in one unit, `research`, and a topic that becomes a project **graduates** into a unit of its own, taking its repo, page, data, routines and secrets along.

**Where something new goes** (built): agents put an app where it belongs by its purpose, which the unit's description says (unit.md's title). Asked in a unit's channel for something that does not plainly fit (a news page on freeze dryers in a unit for todos), the commander and the operator ask first: another of the person's units, `research`, a new unit, or this one all the same. `create_unit` asks for the purpose. Tested in `commander`. Until `unit.yaml` (the world view, above), the purpose is the Gitea organisation's description.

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
  2. transfers the repo in Gitea (its history, pull requests and webhooks go along; Gitea redirects the old address);
  3. writes the stack, the routines and the secrets (decrypted, then encrypted with the target's key) to the target's config, on `main`, as the platform's account: both units' admins approved exactly these files in the transfer; and takes them out of the source's config in the same way;
  4. copies the images of the commits it runs to the new unit's name in the registry; stops the app, renames its datasets (`<pool>/research/stacks/freezedryer` → `<pool>/freezedryer/stacks/freezedryer`: a `zfs rename` on the same machine, instant, nothing copied), swaps its volumes for the new unit's there, carries its generated passwords over, and the next sync starts it in the new namespace; the old address is to redirect for 30 days (not yet);
  5. marks the request done, so it runs once.
- **Down for seconds**: stop, rename, start. Its data never leaves the machine; a move to another machine is a separate step, as now.
- **What does not move**: grants (the new unit's people decide what the agents may do there; the transfer's comment lists the old ones as a suggestion), shares it mounts from the old unit (refused, naming them, as a move does: publish them first, or leave them out).

**Graduation** is a transfer into a new unit, offered when someone says the topic has become a project ("we are building our own freeze dryer business"): the operator proposes the new unit with its purpose (from `topics.md`), its people, and the transfer; the person approves both. A topic can also join a unit that exists already, the same way. And back: an app put in the wrong unit moves out by a transfer too, which is how the freeze-dryer page that went into `todo` moves to `research`.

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

A name is `<kind>:<path>`, the path as people already know it; it is an RDF IRI below `https://<domain>/o/`.

| Thing | Name | From |
| --- | --- | --- |
| Unit | `unit:animalfacts` | a Gitea organisation |
| Person | `person:alice` | Keycloak, `members.yaml` |
| Repo | `repo:animalfacts/channel` | Gitea |
| App | `app:animalfacts/filebrowser` | `stacks/filebrowser.yaml` |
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
  garrison: https://<domain>/o/terms#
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

1. `unit.md`, generated, in every agent's turn and on the dashboard: it pays off at once (agents that know where they are). **Built**: people, apps (addresses, commit, running or not), repos with their last change, the agents' rights and routines; "Recent", "Uses" and "Publishes" come with the links between units.
2. Releases as events, `publishes.yaml`, routines on another unit's event, `read_unit`, the chain `product-news`: two units working together, end to end. **Built**: `publishes.yaml` for releases, routines `on_release` of another unit's repo with its notes, unit.md's "Publishes". Still to come: releases in the feed, the chain `product-news`, `read_unit` of what another unit publishes.
3. Events and reactions: routines `on_event` and `on_check` (built); machines and units as events in the feed, events published to other units in `publishes.yaml`; then the new machine's disks.
4. The corporate design: `garrison/brand`, its stack, the agents' guide, the chain `brand-update`.
5. The world view: `unit.yaml` with each unit's purpose, `organisation.md`, garrison.md generated and given to the agents; then the operator's new-unit conversation, links proposed to both units, and the coherence routine.
6. Mission command: `intent` in `ask_agent` and the chains' steps, `tell_at_once` per unit, an after action review after each chain run.
7. Research and development: the placement rule (built); transfers between units (built, but for the old address's redirect); the template `topic` and the chain `research`; graduation in the operator's prompt.
8. The graph: names and the vocabulary (mapped to ORG, FOAF, schema.org, Dublin Core, PROV-O and SKOS), the graph built from `main` and the deployer's state, the `query` tool; then the shapes, moving the approval check's rules into them one by one; then a unit's own types, typed actions, the export to RDF.
