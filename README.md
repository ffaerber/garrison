# Garrison

**Your personal computer and your cloud in one box, with agents that build and run it.**

Garrison turns a machine of your own into a home for apps, data, people and agents. You say what you want; agents build it in a sandbox, and you decide what goes live.

A household, a club, a small company: each runs on a handful of apps, a few websites, some shared files, and a lot of small chores around them. Updates, backups, "why is it down?", "can you change this?". Today that work lands on whoever knows how, or on cloud services that own your data.

Garrison is a different deal: your own organisation, run by people and AI agents together. From the personal computer it takes that the machine and everything on it are yours. From the cloud it takes apps with addresses, updates and backups, which many people use from any device. The system beneath is as slim as it gets, without a desktop, a login shell or programs to install by hand, and the agents work in sandboxes on top of it.

## The idea

**You talk; the work gets done; you decide.**
You ask in a chat, the way you would ask a colleague: *"put up a page for our summer fair"*, *"follow what is new about freeze dryers and gardening for me"*, *"why is the todo app slow?"*. An agent looks into it, does the work, and comes back with the result. In a new unit the agents put things online by themselves, so you see something quickly. Once people rely on it, an admin turns approval on, and nothing changes until a person says yes. Members, secrets and restoring data always wait for a person. Agents never get more power than the person who asked them, unless your people have agreed to it beforehand.

**An organisation, not a pile of servers.**
Garrison is organised the way people are: in **units**, like divisions of a company or groups of a club. Each unit has its people, its apps, its chat and its own say over what happens inside it. A unit for the family's photos, one for the shop, one for the website. Each works on its own. Yet they belong to one whole: a unit can let others follow what it does, so the website can announce the shop's new release without anyone copying it over.

**A software factory, not a chat window.**
Garrison does not stop at an answer or a piece of code. It takes a wish through the whole life of an application: **plan** it with you, **build** and test it, **release** it at an address of its own, and **maintain** it from then on, with updates, backups, an eye on its health and a way back.

**An organism, not one more assistant.**
An AI assistant is like a very capable single cell. Garrison is the body: agents that specialise like cells, units like organs, Git as the DNA everything grows from, checks and reviews as the immune system. You can swap an agent or an AI model, and your apps, your data and their history stay. How it compares with OpenClaw, Hermes and others: [docs/comparison.md](docs/comparison.md).

**A team that knows where it is.**
The agents are your staff, each with a craft. The **commander** listens first and finds who can help. The **operator** runs the place. The **coder** builds and fixes. The **sentry** keeps watch. The **scout** looks things up in the world. The **designer** makes pictures, videos and sound. They always know the current state of each unit: who is in it, what runs, what changed. So you ask once, and they don't send you elsewhere.

**Purpose over instructions.**
Garrison borrows an old idea from how good teams are led: say *why*, not only *what*. Where it is heading, each unit says what it is for, and each task carries its intent and its limits. Then agents can act sensibly on their own, in one direction, without asking about every step, and still stop to ask when it truly matters. Today, agents already hand each other tasks with clear limits and a picture of what done looks like.

**Nothing happens in the dark.**
Every change is written down before it happens, as a proposal anyone in the unit can read, with who asked, who approved and what it did. A feed shows the whole story as it unfolds. And everything can be undone: your data is snapshotted every hour and before every change, and bringing it back is one more proposal.

**Yours, at home.**
Your apps, your data, your conversations stay on your machines. You choose which AI models think for you: one running in your own house, or one you rent, and you can change at any time. When one machine is not enough, you will add another, and apps and their data move between them on request.

## What it feels like

- Alice asks the commander, beside every page of the app: *"Make me a page with what is new on things I care about: freeze dryers and gardening."* The commander asks where it should live, and hands the work on. The agents build the page as a small web application, test it and put it online, for the people of the installation to begin with. From then on it keeps itself current: every morning the scout looks through the web for what is new, the coder adds it with its sources, and the page goes online again. Once a week they dig deeper and write down what they found. Nobody has to press a button; if the news ever goes stale, Garrison notices and starts it again.
- Bob asks *"Is everything running?"* and gets an answer for every unit he is in, from what each one looks like right now.
- At night, the sentry checks for software updates, the scout reads what changed in each new version, and the coder prepares the updates. In the morning they wait, one click each, for a person to approve.
- The shop publishes a new release. The website unit's agent writes the news item from its release notes and proposes it to the website's people.
- Someone deletes a week of entries by mistake. An admin picks yesterday's snapshot, a colleague approves, and the data is back.

## Where it is going

Garrison is young and built in the open. It works today on one machine or a few, with apps that move between them, chat, agents, routines, snapshots, copies on another machine and off-site, updates of the main machine's system from the app, and monitoring. What comes next:
- a local AI on the machine itself, set up from the app, so that no outside provider is needed;
- units that share more with each other, such as one corporate design for every unit's websites;
- a clear picture of the whole organisation, so a new unit finds its place and its purpose from the start.

## Try it

Garrison runs on a machine of its own with [Talos Linux](https://www.talos.dev), a small system without a shell. You install it from a USB stick and a browser:

1. In a checkout of this repository, on a Linux computer with Docker and `make`: `make image` makes `bin/garrison.iso`. Write it to a stick.
2. Start the machine from the stick. Its screen shows an address and a code.
3. Open the address in a browser on the same network, type the code, and choose the disk, the domain and the machine's name. **What the disks you choose hold is lost.**
4. The machine installs itself; the page shows how far it is and then gives you its keys. Keep them safe, as nothing else has them.

[The walkthrough](docs/walkthrough/01-installation.md) shows each page, and how to keep the data on a disk of its own.

One more machine joins from the same stick: its page asks for the main machine's keys ([docs/nodes.md](docs/nodes.md)).

The page ends with a link to Garrison's own setup. There you choose the first admin, the AI providers the agents think with, and the model they use. Then invite your people.

## Learn more

- [docs/walkthrough](docs/walkthrough/README.md): how it is used, step by step, with screenshots.
- [docs/spec.md](docs/spec.md): how it works, and the design. [docs/status.md](docs/status.md): what is built.
- [docs/agents.md](docs/agents.md): the agents, what they may do, their routines and chains.
- [docs/blueprints.md](docs/blueprints.md): how a rough wish ("I want to watch films") becomes a plan that fits Garrison.
- [docs/ontology.md](docs/ontology.md): Garrison as a model of the organisation: units, purposes, links, mission command.
- [docs/storage.md](docs/storage.md): disks, copies, backups and moving data.
- [docs/releases.md](docs/releases.md): new versions of Garrison on an installed machine, kept together with its own changes.
- [docs/scenarios.md](docs/scenarios.md): what people get done by talking to the agents, as the tests play it.
- [AGENTS.md](AGENTS.md): a guide to this repository for people and coding agents working on it.

## License

Garrison is free to use, change and share under the [MIT License](LICENSE). The programs it installs, such as Keycloak, Grafana and Postgres, have licenses of their own.
