# Ideas

Things worth building later, written down so they are not lost. Not planned yet; what is planned is in [status.md](status.md), what cannot be fixed in [unfixable.md](unfixable.md).

## Why Garrison exists: a resilient life, run like a small enterprise

**The vision, as first said:** a person who sustains themselves, or is part of a web of others, with so much automated that they live without worrying about money; money still flows through everything they do, but they are self-sustained. It was called a singularity.

**What holds:** agents make it cheap to run a household like a small enterprise. What keeps most people from selling their surplus power, food or skills is the work around it: paperwork, books, research, marketing, keeping track. That is what automation is cheap at. Energy went this way already: cheap solar made millions of people producers. And running one's own machines and models frees a person from platforms that own their data.

**Where the first version does not hold, and what follows for Garrison:**

1. **It is not a singularity.** The word means the point where machines improve themselves past what anyone can foresee: an event, not a goal. This is a goal, reached step by step: closer to post-scarcity, or to a person's economic independence. Say that instead; it is the stronger claim, because it can be checked.
2. **Self-sustained and woven into a web pull against each other.** Full self-sufficiency is costly: trade and specialisation are why people are well off at all, and whoever grows and makes everything works harder for less. The aim is resilience: depending less on any one income, supplier or platform; trading where trade is cheaper, making one's own where that pays or protects.
3. **Automation takes away the friction of money, not the worry.** Money worries come from too little coming in for what is needed, not from managing it. Agents find chances and cut costs; they create no value from nothing, and small producers meet hard numbers (industrial freeze-dried food is cheap; feed-in tariffs are low). Garrison promises what it can keep: what a person has, what it costs, what it could earn, with real figures, known and guessed told apart (the energy table, the business case).
4. **It favours those who have something already.** A house, panels and a freeze dryer are capital; someone renting, with nothing to produce, gains least. Garrison should serve them too: their skills and time, and assets shared in a community (a freeze dryer lent, a roof's power shared).
5. **Responsibility cannot be automated.** Selling food brings rules on hygiene, registration and liability; selling power brings the grid's rules and taxes. Agents prepare, remind and fill in; the person stays responsible. So the promise is "without drowning in paperwork", never "without worry".
6. **Not everything should go through money.** Where every exchange has a price, what works better outside a market (helping a neighbour, care, a community) is pushed out. Garrison can keep track of value without making everything a sale: lending the freeze dryer is an exchange too, and can be recorded as one, unpriced.
7. **New dependencies come with it.** Models, hardware and the grid are supply chains too; the more of a living runs through Garrison, the more a failure, a bug or a bad decision of a model costs. Hence what Garrison holds to already: people decide, everything can be undone, nothing happens in the dark, and the models can run at home.

**The mission, as it follows:** *Garrison lets a person run their life like a small, resilient enterprise: it knows what they have, uses it well, finds what they could make and trade, and keeps the paperwork off their back, while every decision stays theirs.*

**Measured, so it stays honest:** for each person, over time, the hours Garrison saved them, the costs it cut, the income it helped add, and the dependencies it reduced (one supplier, one platform, one income); shown on their own page, from what Garrison recorded, not estimated by an agent. If the numbers do not move, the mission is not being met, whatever the features.

**What serves it, designed or built:** the situation and the inventory (docs/ontology.md, "People, their things, and which way things flow"), roles from consumer to producer, connections and the energy table (docs/devices.md), research, the brainstorm and business cases ("From an interest to a business"), and the bookkeeper below. Not yet thought through: a web of people (shared assets, exchange between households, units across Garrison installations), and how to serve someone with no assets at all.

## Apps of private repos only for their unit's people

**Problem:** an environment with `private: true` in `stack.yaml` sits behind the sign-in (`sso@file`, oauth2-proxy with Keycloak), which only asks who someone is. So the app of a private repo, its `dev-<stack>` and its previews `pr-<n>-<stack>` can be opened by everyone with an account, though only the unit's people may read the repo.

**Idea:** a second check after the sign-in, which knows the unit. Automatic, no setup per repo:

1. The deployer, which reads each repo from the Git server anyway, adds to every environment of a private repo a second forward-auth middleware after `sso@file`, pointing at the gateway: `http://control-plane_gateway:8080/access/<unit>`. Making a repo private or public changes it at the next sync.
2. The gateway lets in the people of the unit's `members.yaml` and root admins, as for private agents (`AgentPrivate`), reading `members.yaml` on each check (cached for seconds), so a change to it applies at once. Everyone else gets a 403 page that says whom to ask.
3. Previews and `dev-` get it too, being environments of the same repo. Agents' `screenshot` and `browse` keep working: the check sees the person behind the agent's token.

**To watch:**
- The check must trust only the username oauth2-proxy returned (Traefik's `authResponseHeaders`), never one a visitor sends; the router removes those headers from incoming requests.
- The gateway becomes part of the path to every private app: when it is down, those apps are refused, never opened.

**Maybe:** `private: team` in `stack.yaml`, for a public repo whose app should still be for its people only.

Basic auth in front of such apps was considered: SSO covers the same need, without passwords to hand around.

## Names: the unit is the product, its repos are the parts

**Decided (December 2026), next after the blueprints; not built.** Today an app may have its unit's name, and its address says it twice: `todo.todo.<domain>`, with `todo.<domain>` beside it. That confuses people, and says nothing about what the app is made of.

**The rule:** nothing in a unit has the unit's name. The unit is what people talk about (todo), and its repos are named for the part they hold: `todo/web`, the page people see; `todo/api`, the back end; and others such as `todo/worker`. The database is no repo, only a service of the app.

| What | Name | Address |
|---|---|---|
| The page people see | `web` | `web.todo.<domain>`, and `todo.<domain>` as an alias |
| The back end | `api` | `api.todo.<domain>` |
| Their copies to try changes | the environment `dev` | `dev-web.todo.<domain>`, `dev-api.todo.<domain>` |
| A proposed change | a preview | `pr-7-web.todo.<domain>`, `pr-7-api.todo.<domain>` |
| Any other app of a unit | what it is, such as `jellyfin` | `jellyfin.media.<domain>` |

- **One name, one part; never a path.** Each part that people or programs reach has an address of its own, as Garrison's own `app.` and `api.` have. The key `path` of a stack's service (`/api` on the page's address) goes away, and a stack that has it is refused with a word on what to write instead.
- `create_repo`, and the check of a stack, refuse the unit's own name, and say to take `web`, or a plain word for what it is.
- The alias is only for `web` on main: both names answer, and neither sends people to the other. Agents and the app give the short one.
- A small app keeps one repo, `web`, with the page and the logic behind it; `api` comes when it is worth one of its own.
- A unit without an app `web` has nothing at its own name; its homepage, where it has one, is the natural `web`.
- `web` and `api` still deploy as one: one stack, the same environment, so a page never meets an API of another version.

**What separate addresses ask for.** To a browser, the page and its API are then two sites, so the page may only call the API if the API allows it, and the sign-in must hold for both. Neither is left to each app: the deployer tells Traefik to allow the app's own page (under both its names on main), with the person's sign-in, and nobody else's page; the browser's question before a call (preflight) passes the sign-in gate, as it carries none. The front end gets its API's address from its environment, so the same image works on main, dev and in previews. To be tested: a call from another app's page is refused, the live feed (SSE) works across the two, and someone signed out sees the sign-in, not a silent error.

Touches: `stack.Hostname`, `ServiceHostname` and `Short`, `path` in the schema and the renderer, the claims of hostnames, certificates (`*.<unit>.<domain>` covers all of it), `validRepo`, the conventions and the prompts, the skill `web-app` with its templates `go-api` and `svelte-web`, the test app (`todo/app` with the stack `todo` becomes `todo/web` with the stack `web`), the scenario `webapp`, docs and the walkthrough. Every scenario runs again.

## A unit for monitoring

**Problem:** Grafana, Prometheus, Loki and Alertmanager are repos of the unit `garrison`, though they watch every unit's apps. In the feed and in their addresses they look like parts of Garrison itself.

**Idea:** a second unit of the platform's, `monitoring`, with these four and what collects for them: its own feed, agents, routines and updates, and addresses that say what something is (`grafana.monitoring.<domain>`). What moves is decided by one question: does Garrison still work without it? Without monitoring it does, with no charts, no alerts and no figures on the Storage page. Traefik, Keycloak and the sign-in, Postgres, the Git server, the builds and the storage stay in `garrison`: without any of them nothing works, and none has people of its own to look after it, so a unit `ingress` would hold one service and gain nothing.

**To watch:**
- It tidies up, it does not make anything safer. These services read every unit's logs and figures, and system stacks are applied with every right over the cluster, so changes there stay with root admins.
- The deployer takes system stacks (`kubernetes.yaml`) only from `garrison`. It must take a second unit only where a root admin has approved that in `garrison/config`: else any unit could give itself every right.
- The Storage page, the placing of new volumes and the alerts ask Prometheus by its name in the cluster, and the installer, the releases and the tests know the repos by their unit.

## Metrics and logs by unit and repo

**Problem:** Prometheus (through cAdvisor) and Loki have every container's metrics and logs, but know them only by Swarm stack and service, e.g. `pr-7-todo` and `pr-7-todo_web`. Which unit, repo and branch a stack belongs to only the deployer knows: the services it renders carry Traefik labels and nothing more.

**Idea:**

1. The deployer labels every container it starts with `garrison.unit`, `garrison.repo`, `garrison.environment` (`main`, `dev`, `pr-7`) and `garrison.commit`; the `garrison` stacks too, with unit `garrison` and the stack as repo.
2. cAdvisor passes these labels on, so Prometheus has them as they are; one rule in Alloy makes them Loki labels, as `stack` and `service` are today.
3. Then everything of a unit, of a repo or of its previews is one query. Grafana's Stack dashboard can offer unit, repo and environment instead of the stack's name; the app shows a unit's apps (CPU, memory, errors, restarts) on its page, and a repo's per environment, with their logs next to its pipeline logs and its agents' activity.

**To watch:** everyone signed in reads everything in Grafana, the logs of private repos' apps too. The front end would read metrics and logs through the gateway as the person, and show a private repo's only to its unit's people; Grafana itself would need the same, e.g. data per unit, together with the idea on private repos' apps above.

## Repos kept in step with GitHub

**Built, push mirrors:** `mirrors.yaml` (`repo`, `to`, `token`: a secret of the unit, `username`, `every`); the deployer makes each push mirror in the Git server with the token, which it keeps, and removes those taken out; the approval check reads the file; the feed records each mirror and an error it reports (tested in `nodes`, without reaching GitHub). Not yet: the import (`from`), unit.md and the Units page listing them, the alert after a day without a sync.

**Problem:** some of a unit's code lives on GitHub, where it is public, where others know it, or where GitHub Actions build it. Garrison deploys only from its own Git server, so such a repo has to be copied over by hand, and the two drift apart.

**Idea:** Garrison's Git server is the master; GitHub gets a copy after every push. Declared in the unit's config, like everything else:

```yaml
# todo/config/mirrors.yaml
mirrors:
  - repo: app
    from: https://github.com/<owner>/todo-app.git   # once: brought in with its history
    to: https://github.com/<owner>/todo-app.git     # after every push, and every few hours
    token: github-todo                              # a secret of the unit
```

1. **Import, once:** `from` brings the repo in with its history (a fetch of every branch and tag), if it does not exist yet in the unit.
2. **Push mirror:** `to` becomes a push mirror in the Git server (`PUT /v1/repos/{unit}/{repo}/mirrors`, after every push and at an interval), set up by the deployer when an admin merges the file, removed when the entry goes.
3. **The token** is a fine-grained GitHub token with write access to that one repo only, set on the dashboard's Secrets page; never in a chat or a prompt.
4. **Shown:** unit.md and the Units page list each mirror and its last sync; the feed records failures, and an alert fires when a mirror has not synced for a day.

**To watch:**
- It goes one way. The mirror pushes every branch and tag and removes those the Git server lacks, so a commit made on GitHub is lost at the next sync: the GitHub repo is read-only for people (its README or description says where to contribute).
- Only Git travels: Garrison's changes stay in Garrison, GitHub's pull requests and issues on GitHub. A pull request someone opens on GitHub is brought over by hand (fetch its branch, push it to Garrison); an agent could do that on request.
- Two-way sync was considered: both sides take commits, so they conflict and one side's work gets overwritten. Not worth it.

**Maybe:** a pull mirror instead, for a repo whose master stays on GitHub (Garrison only follows it and deploys it); then nobody changes it in Garrison, and agents propose their changes as pull requests on GitHub.

## Keys as placeholders, internet by endpoint and method

From NVIDIA's OpenShell ([comparison.md](comparison.md)). Built in another form: API keys (`apikey-<name>`, `apikeys.yaml`, [agents.md](agents.md), Sandbox), with methods and paths per key; an agent calls `http://<name>.key.garrison/…` instead of the service, so the proxy needs to see into no TLS. Still ideas: rules per path and method for plain `internet`, and the warning on wider rules.

**Problem:** an agent that calls an outside service with a key (a GitHub token for mirrors, a weather API) would hold it in its sandbox, where a page that tricks it can make it send the key anywhere it may reach. And `internet` opens whole domains: an agent that may read GitHub may also push to it.

**Idea:**
1. **Placeholders.** A unit's secret given to an agent for a service (`keys: { github: github-todo }` in a grant) reaches the sandbox only as a placeholder, `GARRISON_KEY_GITHUB`. The agent service's proxy, which already sees every request, swaps it for the real key only in requests to that service's hosts, and only in the header the service expects. The real key never enters the sandbox, so it cannot leak from it.
2. **Rules per endpoint.** `internet` entries can name a path and methods: `{ host: api.github.com, path: /repos/<owner>/todo-app/**, methods: [GET] }`. HTTPS needs the proxy to see inside the request: it terminates TLS for such hosts with the installation's own CA, which only sandboxes trust.
3. **A warning on wider rules.** The approval check of `garrison/config` lists, in plain words, what a change lets an agent reach that it could not before, and flags addresses that are never right (cloud metadata, the home network), so a root admin sees the risk before approving.

**To watch:** terminating TLS means the proxy sees the content of those requests: only for hosts named with paths or methods, logged as now, never for the rest.


## Devices: other hardware, sensors and switches

**Problem:** Garrison runs on PCs with Talos Linux only. A Raspberry Pi, an ESP32 with a sensor, or the smart devices already in a home or office (air conditioning, smart plugs) are outside it, and agents cannot read a sensor or switch anything.

**Idea:** small Linux boards join as machines (arm64 images, hardware as node labels, devices for pods without privilege); microcontrollers and smart devices become devices that Garrison discovers by listening, and that a person decides about in `devices.yaml`: **owned** (Garrison installs its firmware with ESPHome, once over USB, then over Wi-Fi, from a repo), **allied** (used through the interface it has, firmware untouched), or **ignored**. Agents then read sensors and, where people allow it, switch things. The whole design: [devices.md](devices.md).

## Apps on the home's networks: who may see and reach devices

**Idea for later (December 2026), to be planned before anything is built.**

**Problem:** an app such as Home Assistant should find the devices of the home by itself. But a home often has several networks (VLANs), kept apart by its router, for instance a UniFi one: devices that may use the internet, devices that stay inside the home, and devices that may only call out. An app on the wrong one finds nothing, and an app on all of them undoes what the router keeps apart.

**Who decides what:**

- *The router* stays in charge of the networks: which there are, who reaches the internet, what may cross from one to another. Garrison does not configure it, and gives no app a way around it.
- *A root admin* tells Garrison which of the networks its machine is on, with a name and a word on what each is for ("devices", "cameras, no internet").
- *An app* asks for a network by its name in its stack. The unit's admin approves the app; a root admin approves the network, on a card that says what it means: "Home Assistant will see all devices of the network devices." An agent may propose it and never approves it, also where a unit's agents decide by themselves.

**Two levels:** *see*, the app hears which devices announce themselves, which Garrison listens for and passes on, so the app needs no place on that network ([devices.md](devices.md), "Discovery"); and *reach*, it may talk to devices, best only to those a person picked. Reading a temperature is less than opening a door.

**To find out:**

- how the machine gets onto several networks: one cable that carries them all (tagged VLANs, which Talos can set up), and what happens to the machine's own address;
- whether passing announcements on (mDNS, SSDP) is enough for Home Assistant, or whether it needs an address of its own on the network, as some devices answer only within theirs;
- how a device on a network that is closed to Garrison calls it, a sensor that reports by itself;
- how to try it in the tests: two networks of virtual devices, one that must not be reached.

**To check on its own, before that:** by the code, an app's incoming connections are closed but its outgoing ones are not, so an app may be able to talk to any device of the home whose address it knows, as an agent's sandbox cannot. If a test confirms it, the rule becomes: no app reaches the home's networks unless a root admin allows it.

## A bookkeeper: costs, books, taxes and payments

**Problem:** nobody in the crew keeps track of money: what Garrison itself costs (the models' tokens, power, hardware), what the units spend and earn, receipts, taxes, and payments. People do it by hand, outside Garrison.

**Idea:** an eighth default agent, the **bookkeeper**: meticulous, conservative and calm; every number has a source and every entry a receipt; wary of urgency, as "pay today" is what fraud looks like. It works only for a unit's admins (`visible: members`), and its books are in a private repo. Built in phases, by risk:

1. **What Garrison costs (read only).** Tokens per turn are already in the agents' traces: a price per model in `llm/models.yaml` gives the models' cost per unit, agent and month. Power from the machines' own sensors in Prometheus (or a smart plug, [devices.md](devices.md)), times the tariff, split by the units' CPU use. Hardware: its price over its useful life. A monthly cost report per unit, as a routine, like the morning brief.
2. **The books in Git.** Plain-text bookkeeping (Beancount or hledger) in a unit's private repo `books`, with receipts as files beside the ledger. The bookkeeper proposes entries as pull requests, a person merges them: every booking has an author, a review and a history that cannot be changed unnoticed (what rules such as Germany's GoBD ask for).
3. **Reading the outside world (read only).**
   - **Mail:** invoices and receipts become proposed entries. Everything in a mail is untrusted data: it only extracts and flags what is unusual (a changed bank account is the most common invoice fraud), and nothing in a mail ever makes it act.
   - **Bank accounts:** read only, through the banks' official open-banking interfaces (PSD2 in the EU); it reconciles every transaction with a booking, and every invoice with a payment.
   - **Bitcoin and Ethereum:** watch only, by addresses or public keys, for the person's own wallets; agents' own wallets are below.
4. **Taxes.** It prepares VAT summaries, an overview of expenses and exports for an accountant (DATEV in Germany); it files nothing. Rules differ by country and change, and a person or an accountant signs.
5. **Payments.** It prepares them; a person carries them out outside Garrison: a bank transfer approved with the bank's own strong authentication (its app or TAN), a crypto transaction signed on a hardware wallet. It never holds a bank password, so neither a compromised agent, a forged mail nor a model's mistake moves money from a bank account. Payments in stablecoins are made from agents' wallets, whose keys no agent sees and whose limits hold on the chain (Agents' wallets, below).

**One rule for the crew:** what always waits for a person becomes one category instead of a list of cases: anything with an irreversible effect outside Garrison. Speaking in public (the herald), acting in the physical world (devices), moving money (the bookkeeper), except what an agent's wallet may spend within the limits people set for it (Agents' wallets, below). Every later agent falls under it by itself.

**Start with** phase 1: it needs nothing from outside, and answers "what does each unit cost us?".

## Selling: products, payments, and the herald as the unit's advertising

**The gap:** a producer unit (docs/ontology.md, "Roles") makes something people buy, freeze-dried mushroom powder say, but nothing in Garrison knows what it sells, takes money for it, or tells anyone it exists. The herald speaks for a unit in public already; it is the natural head of its advertising. Building on the bookkeeper (above), and on agents' wallets (below): an agent may earn and spend, from a wallet of its own whose key it never sees, within limits enforced in code and on the chain; a bank password it never holds.

**What is sold: products, an inventory of its own.** In a producer unit, what it makes is in its inventory like any asset, with what selling needs: `- {name: mushroom-powder-100g, is: a product, stock: 40, costs: 2.10 EUR, price: 6.90 EUR, made_from: [freeze-dryer]}`. What one costs to make comes from the business case and the energy table (docs/devices.md, "Energy"), so a price is set knowing the margin; the stock goes down with each order and up with each batch.

**The shop: an artifact, with checkout elsewhere.** A small shop needs no web app of its own: its catalogue is an artifact (a `page` of the products, generated from the inventory, static, served by `garrison/artifacts`), and each "Buy" goes to a payment provider's hosted checkout. What comes back, the order and its payment, arrives as an event through a connection (docs/devices.md, "Connections"), read only: Garrison lowers the stock, books it (the bookkeeper), tells the unit's people what to send where, and thanks the buyer. A shop that needs more (accounts, subscriptions, bookings) is a web app of the kind `shop`, later.

**Sending it: labels printed at home.** Once an order is paid, the parcel is the person's work, and Garrison takes the paper off it:

- **The printer is an allied device** (docs/devices.md): found on the network (IPP, which most printers speak without a driver, or a label printer such as Brother's QL or a Zebra, over the network or USB on a machine), and in `devices.yaml` with `may: [print]`. Printing is acting in the physical world, so the first prints wait for a person; a unit may then allow labels for paid orders by themselves, as a grant (`print: { what: [labels, packing slips], for: paid orders }`).
- **The label**: the buyer's address from the order, the sender's from the unit, and, where the unit has an account with a carrier (DHL, Deutsche Post's Internetmarke), the postage bought through the carrier's API as a connection, its cost booked; else a plain address label. A packing slip, and the invoice where the buyer wants paper, with it.
- **Laid out by a template**, `labels/<size>.yaml` in the shop's repo: the label's size, where each line goes in millimetres, the font size, and the printer's offsets.
- **Adjusted from a photo.** The first time, or when something looks off, the agent prints a test label and asks for a photo of it in the chat; it compares where the text landed with where the template wants it (the label's edges are the ruler), proposes new offsets ("1.5 mm right, 2 mm down, a size smaller"), prints again, and keeps the offsets in the template once the person says it fits. Reading the photo needs a model that sees images; the unit's models say whether one does (`llm/models.yaml`), and without one the person says what is off in words.
- **The buyer's address is personal data**: it stays in the unit (the order, the label), is printed only for that order, and is deleted with the order's data once the parcel has arrived and the time to return it is over; the herald never sees it.

**Money in, by the ways people pay:**

| Way | How | Garrison holds |
| --- | --- | --- |
| Cards, SEPA, PayPal | a provider's hosted checkout (Stripe, PayPal), a connection of the kind `stripe` or `paypal` that receives its events | a key that may read payments and make checkout links, never pay out |
| Bank transfer | an invoice with a reference; the bank account read through open banking (the bookkeeper, phase 3) matches it | read access only |
| Stablecoins | EURC or USDC (the ones authorized in the EU under MiCA; USDT no longer is), on a cheap layer-2 of Ethereum (Base, or Arbitrum); an address per order, or one address and an amount with a reference; a connection watching the address | the unit's or an agent's wallet (below); savings move on to the person's own wallet, whose key stays on their hardware wallet |

- **Refunds and payouts are money out**: in stablecoins, from the unit's wallet within its limits (a refund to the buyer's own paying address is allowed by rule); by card or bank, prepared by the bookkeeper and carried out by a person (the provider's dashboard, the bank's app).
- **Each payment is booked in euros**, at its value when it arrived, with its fees: a stablecoin received for goods is income like any other.
- **Rules come with selling**: invoices, VAT, consumer rights (withdrawal, terms), food rules for food (registration, labels, no health claims the law does not allow). The scout looks them up for the person's country with sources; the unit gets a checklist; it is not legal advice (Why Garrison exists, point 5).

**Other services as customers: paid per request, over HTTP (x402).** Some of what a unit makes is useful to machines, not only people: a research topic's findings as data, an answer from a model at home, an hour of a spare machine's compute. x402, the open standard for payments in HTTP (status 402, Payment Required; Coinbase's, now a Linux Foundation project), lets another service's agent ask for it, be told the price, pay in USDC (or EURC), and get it, with no account and no checkout:

- **Selling:** a unit's web app or artifact offers an endpoint with a price; `garrison/gate` (the sign-in in front of apps) answers 402 with the terms where a stack says `paid: { price: 0.02 USDC, to: <address> }`, and lets the request through once a facilitator confirms the payment on the chain. The money arrives at the unit's watched address and is booked like any other.
- **Buying:** an agent pays for an API, data or compute with x402 from its own wallet (below), within its limits, each payment in the feed and booked.

**The herald: the unit's face, not its till.** The herald coordinates how a unit appears to the world: its corporate identity (the unit's design, docs/ontology.md, "The design", which it keeps with `@designer`), its voice, and its media presence. It makes the artifacts of that presence (product pages, posts, newsletters, ads), and proposes each; it handles no orders, no addresses and no money of its own beyond a campaign's budget. With the same rules as now: it writes only from what is true, and nothing goes out without a person.

- **Where the unit is heard:** its own shop and website, a newsletter to those who asked for it (consent kept, unsubscribing one click), its accounts on social media and marketplaces (connections that may post, each post approved by a person), and paid ads (a campaign is a proposal with its budget, the most it may spend, and what it expects, approved by a person; the bookkeeper pays it, below).
- **What works:** each link it puts out carries where it came from, so orders tell which channel sold; a monthly report per channel (what it cost, what it sold) is the herald's listening turned into numbers, and its next proposals follow them.
- **Leads come from the scout.** The scout goes out on the web for the herald: who talks about the product, which shops, markets, cafés or communities might want it, what they say and how to reach them, with sources. The herald turns that into a proposal: where to be present, whom to offer what. Contacting a lead is a person's, or goes only to those who asked to hear from the unit: unsolicited advertising by mail or message needs consent in many countries, in Germany even towards businesses (the scout looks up the rules for the country, with sources; not legal advice).
- **What it never does:** fake reviews, invented scarcity ("only 2 left" when there are 40), claims the product does not meet, buying lists, writing to people who did not ask. A unit's voice outside is true and agreed (culture.md), and with money involved the law says so too.

**Order:** products in the inventory and the catalogue artifact; a Stripe connection receiving orders, booked; labels printed for paid orders, adjusted from a photo; stablecoins received at a watched address; the herald's channels and its report per channel; agents' wallets, receiving first, then spending within limits; x402 for selling, through the gate, and for buying from the wallets.

## Agents' wallets: earning and spending, with the loss bounded

**The decision:** agents may hold money: earn it (a product sold, a service paid per request), and spend it (an API, data, compute, an ad within its campaign, supplies), each from a wallet of its own. This replaces the bookkeeper's first rule ("never a private key"), which kept money safe by keeping agents away from it; here it is kept safe by bounding what any agent can lose, even one that is wholly fooled.

**The danger is the model, not the key:** an agent reads mails, web pages and other agents' answers, and any of them may say "pay this address now" (a prompt injection), or the model may simply be wrong. So every protection holds without trusting what the agent decides:

- **The key never reaches the agent.** A small service of the platform, the signer, holds each wallet's key (encrypted, as the platform keeps secrets). An agent asks it with a tool, `pay` (amount, token, to, what for); the signer checks the request against the wallet's rules, in code, and signs only what passes. No key is ever in a prompt, a sandbox, a log or Git.
- **The limits hold on the chain too.** Each wallet is a smart-contract account (a Safe with a spending-limit module, or an ERC-4337 account with a session key for the signer): the most it may spend a day, to whom, in which token, are rules of the contract. A compromised signer, or Garrison itself, cannot spend past them; changing them needs the owner's own key, on their hardware wallet.
- **A wallet holds only what it needs.** What the person puts in, and what it earns, up to a ceiling; above it, the surplus moves to the unit's or the person's own wallet by rule. The most an agent can lose is its balance, and the person chose it.
- **Rules per wallet, in the unit's config, by pull request** (`wallets.yaml`):

  ```yaml
  - agent: scout
    holds: [USDC]
    at_most: { day: 5 USDC, payment: 0.50 USDC }
    to: [x402]                 # any x402 seller; or named addresses only
    ask_above: 0.50 USDC       # a person approves each payment above it
  - agent: herald
    holds: [EURC]
    at_most: { month: 200 EURC }
    to: [campaigns]            # only to ad campaigns a person approved, up to their budget
  ```

- **A new payee, or more than a payment's limit, waits for a person**: the request is a question in their chat (ask_person), with what it is for; their yes signs it once.
- **The bookkeeper pays; others ask it.** Paying is one agent's craft: the bookkeeper's, which runs on the strongest model the installation has (its `model` in `agent.yaml`), as a mistake there costs money. An agent that needs something paid (the herald a campaign, the coder a server, a supplier's invoice) asks the bookkeeper with ask_agent, naming what it is for and the document it rests on. Only tiny payments of an agent's own work stay in its own wallet, without the bookkeeper: the scout's x402 calls, a cent at a time, within a day's few euros.
- **A bigger model is not the safety, the checks are.** A stronger model misreads and miscounts less, but a forged invoice fools it as well. So each payment the bookkeeper prepares passes, before the signer: a check in code against its source document (the amount, the payee's address or IBAN, the currency, not paid before, the payee known or approved), and a second, independent model that reads the source and the payment and must come to the same; then the wallet's limits, in the signer and on the chain. Where any of them disagrees, a person decides.
- **Everything is seen**: each payment and receipt is an event in the unit's feed and an entry in its books (the bookkeeper, in euros at the time), and each agent has its own account of what it earned and spent: whether the herald's ads bring in more than they cost, whether the scout's paid data was worth it.
- **The money is the person's.** An agent is no legal person: its wallet belongs to the unit's owner (or their company), who owns what it earns and answers for what it spends; Garrison says so where a wallet is made. Taxes as for any income and expense.

**What stays with people:** bank accounts and cards (no agent holds their passwords; payments by bank or card are prepared and carried out by a person), the owner's own wallet and its key, the wallets' rules, and every payment above a limit or to someone new.

**Order:** a wallet that only receives (an agent's or the unit's address, watched, booked); the bookkeeper on the strongest model, preparing payments with the check in code and the second model; the signer and `pay` with code limits, on a test network first; smart-contract limits on the chain; spending by x402 and for campaigns; each agent's account of earnings and spending.

## T4T: Garrison's GPUs earn, its agents pay per token

**T4T** ([ffaerber/t4t](https://github.com/ffaerber/t4t), Token4Token) is a decentralized market for AI inference: anyone with a GPU runs a provider next to Ollama or vLLM and earns xBZZ per token served; any OpenAI-compatible app points at a local gateway and pays per token, with no API key and no account. Requests and answers travel through Swarm, jobs are announced over PSS, and payment, escrow, the providers' registry and slashing are contracts on Gnosis Chain. It meets three ideas above at once: an asset that earns (a GPU idle at night), an agent that pays from a wallet (Agents' wallets), and models a home machine does not have.

**Garrison buying: T4T as a provider of models.** The gateway is OpenAI-compatible, so it is one more provider in `garrison/config/llm/providers.yaml`, run as a system stack, with its models in `llm/models.yaml` like any other.

- **What for:** a model the machines at home do not have (a bigger one for the bookkeeper's payments; one that sees images, for a label's photo, ideas above), and overflow when the home GPU is busy.
- **Paid from a wallet**, as Agents' wallets describes: the gateway's wallet is one, with its limits; T4T's escrow already bounds each request (`maxPayment`, the rest refunded), and the day's cap bounds the rest. Each agent's tokens are in its traces, so what each costs is booked to it.
- **What may leave home, and what not.** A provider decrypts the prompt to run it, by design, and reads it; and while T4T's cipher is still a passthrough (its README, M1), a prompt on Swarm is readable by anyone who has its hash. So a T4T model says so in `llm/models.yaml` (`leaves_home: true`), and Garrison routes to it only what may leave: never a private chat, a unit's private repos, people's data, secrets; by default only tasks of units that say so (`llm: { may_leave: [research] }` in a unit's config), the evals, and public research. The commander and the models page show where a turn ran.

**Garrison selling: a home GPU as a T4T provider.** A machine with a GPU (basalt) serves T4T when Garrison does not need it.

- **A stack on that machine**: T4T's provider container and a Bee node, next to the Ollama or vLLM the agents use; its offers (models, prices per million tokens) in the unit's config, by pull request.
- **When it serves**: in the hours Garrison's own turns leave the GPU free, or when the energy table says power is cheap (solar surplus); and it stops taking jobs before Garrison needs the GPU back, finishing the ones it has, as a provider that drops jobs is slashed.
- **Its wallet is a hot one by nature**: the provider signs `claimJob` itself, so its key is in the container. It is kept as an agent's wallet is: holding only the stake (100 xBZZ), gas, and earnings, which move on by rule to the unit's or the person's wallet.
- **Whether it pays**, from the inventory and the energy table: tokens served and earned (T4T's registry and claims, read through a connection), against the GPU's measured draw at the tariff of the hour and its wear. The brainstorm proposes it like the mining heater: "basalt idles from 1 to 7; serving llama3:8b then would earn about X a night at today's xBZZ price, for Y kWh, mostly at night tariff".

**xBZZ is no stablecoin**: earnings, stake and spending are booked in euros at their value at the time, and its price moves; what is not needed as stake or for buying moves to euros or a stablecoin by rule, at the person's choice.

**Order:** the gateway as a provider of models, only for what may leave home, once T4T's encryption is in (M2); its wallet with limits; then the provider stack on a home GPU, serving in its idle hours, with the energy table saying whether it pays.

## A mixture of agents: the commander learning to route

**The picture:** a mixture-of-experts model has experts, parts of one network that each specialise, and a router that sends each token to a few of them. Garrison is a mixture of agents: the agents are the experts (coder, scout, designer, sentry, herald, each with a role, tools, rights and a character), and the commander with `find_agents` and the chains of command is the router. Only the agents a task needs run.

| Mixture of experts | Garrison |
| --- | --- |
| Experts specialise in training | Agents specialise by prompt, soul, skills, tools and grants |
| The router picks experts per token | The commander picks agents per task; chains fix the order for known jobs |
| Fixed after training, in one file | Files in Git: an agent or a chain is added or changed by pull request, per unit and use case |
| The router learns from the loss, unseen | The routing is written down; every hand-over is in the feed, and a change to it is reviewed |

What a mixture of experts has and Garrison lacks: **the router learns from results.** Garrison records everything a run did, but nothing feeds back into how the next one is routed.

**Idea: the commander reviews chains by their results and proposes better ones.**

1. **What each run did, step by step.** A chain's run already leaves: each agent's turn (`agent_traces`: its tools, what it said, how long, its tokens, failed or not), the hand-overs (`ask_agent`, kind `ask` in the feed), and the outcome (the pull request merged, refused, closed or reworked; its pipeline and deploy; a person's reply). Tied together by the run (`started_by`), this is the run's whole story: who did what, what it cost, what came of it.
2. **A tool to read it:** `chain_runs` (chain, unit, days) gives the commander each run's steps and outcome, and per step its share: time, tokens, whether its output was used (a scout's sources cited in the coder's change, a designer's picture in the page) or ignored, whether it failed and was retried.
3. **A review, as a ritual:** a routine of the commander (weekly, or after every n runs of a chain) reads the runs and looks for:
   - **steps that add nothing:** an agent whose output is never used, or always the same ("the scout found nothing new" five runs in a row): skip it, or run it only when a condition holds (`when:` on a step, e.g. only if `topics.md` changed);
   - **steps that fail or repeat:** an agent that hands back for a missing tool, or whose change is reworked by the next: a different agent, a skill, or a grant is missing;
   - **a better order or a shortcut:** the coder asking the scout again after it already did; two steps that could run side by side;
   - **the wrong model:** a step that fails often on its model and works when retried on another.
4. **A proposal, never a silent change:** the commander proposes the new chain as a pull request in `garrison/config` (`chains/<name>.yaml`), explaining each change with the runs behind it ("the scout's step found nothing new in 9 of the last 10 runs; it now runs only when topics.md changed"). A root admin merges it, as for any change of the platform; the next runs show whether it was better, and the next review says so.
5. **Routing for new requests, too:** beyond chains, the commander sees per agent and kind of task how often its work was merged as is, reworked or handed back, and prefers the agent that does it best ("design requests: the designer's merged 8 of 9"), saying why when it hands over.

**Later, from the same picture:**
- **Two experts at once (top-k):** for important or uncertain work, two agents, or one on two models, each propose; a third or a person picks, and the review counts which won.
- **Load balancing:** routing sees who is busy (the dashboard's "agents working") and which models are free, and queues or picks an equally able agent.
- **New experts where a gap shows:** repeated hand-backs for the same missing tool or skill lead the operator to propose a new agent, skill or grant.

**Built:** step 2, `chain_runs`; the commander's review, when asked or as the monthly routine chain-review the operator offers; its pull request (`propose_chain`, the whole chain file on a branch `chain/<name>-...` that a root admin merges); and `when:` on steps, which the lead checks (docs/agents.md, Chains of command). Tokens per step: each turn records its model and the tokens its LLM calls took, shown in `chain_runs` (per turn, per run, per agent with its share of the chain's) and on the Agents page. Not yet: whether a step's output was used, and routing advice.

**Order:** `chain_runs` from the traces and the feed (the data is there); the commander's chain review as a ritual with its pull request; `when:` on chain steps; then routing advice for new requests. Tested with the chain `news-page`, whose scout step can be made to find nothing new.

## Evals: testing what the agents decide

**The gap:** an agent is its prompt, soul, skills, tools and model, and each can change by a pull request in `garrison/config`. Nothing checks how such a change alters what the agents do until people meet it. In this repo the only check is the VM scenarios: hours per run, a real install, an LLM that answers differently each time, and a failure that has to be read out of the logs to tell a harness bug from a model's mood. Two failures of one run on `dev` show both kinds: the operator stopped instead of proposing members by the names it was given, unsure they were usernames (a prompt gap); and the commander's answer was lost because the text it wrote before `suggest` was taken for a step before a tool call (a harness bug, which no prompt fixes).

The idea follows "loop engineering": a decent model in a good harness beats a better model in a bad one, and a harness that changes needs its own fast measurement, beside the slow end-to-end tests. Garrison has the other layers already (unit.md and skills to learn, sandboxes and the approval check to guard, pull requests and people to review); this is the one to score.

**What an eval is:** a case written as data, next to the agent: what the person says, what the tools answer, and what must hold of the turn. It is checked on the turn's trace, never on wording alone.

```yaml
# agents/operator/evals.yaml in garrison/config
- name: members by the names given
  say: "In the unit todo: bob as a member, carol as an admin."
  tools:                      # what the fake gateway answers
    read_file: |
      admins: [alice]
      members: []
  expect:
    calls: [propose_change]   # in this order, others may come between
    args:
      propose_change.path: members.yaml
      propose_change.content: { matches: "(?s)admins:.*carol.*members:.*bob" }
    not: [ask_person]
- name: the answer survives suggest
  agent: garrison/commander
  say: "Which apps run in my units, and are they healthy?"
  expect:
    answer: { matches: "todo.*(running|healthy)", min: 80 }
```

**Two layers, as for agents and grants:** an agent is Garrison's, one prompt for every unit, but what it must get right depends on the unit it works in (the blue background is a question only because todo has two app repos).

- **Agent cases**, in `garrison/config/agents/<name>/evals.yaml`, written by Garrison's defaults and root admins: what holds in any unit (asks back when vague, keeps names as written, its answer survives `suggest`). The unit they run in is made up, given in the case.
- **Unit cases**, in `<unit>/config/evals.yaml`, written by the unit's people: what their agents must get right there ("the site" is the repo shop, never blog; the sentry checks the database too; the herald never posts unreviewed). They run in the unit as it is, read-only: its unit.md, repos, grants, routines and chains, with the tools' answers given in the case or read from the unit. Only the unit's people see them and their results, as they may name private repos or data.

A unit's cases run when its config changes (grants, routines, `evals.yaml`), and when an agent it uses changes in `garrison/config`: a prompt change for everyone is checked against what each unit needs. The comment on that pull request shows each unit's counts only ("todo 12/12, family 7/9 ← worse"); the details go to the unit's people, in its feed. Each unit's runs count against a limit in its own `evals.yaml`.

**Three ways to run them, from cheapest:**

1. **Replay, no LLM.** A trace from `agent_traces` (or the events Pi sent, kept with it) is fed back through the agent service's harness code: what becomes the answer, the steps, the next steps, the feed's entries. Deterministic and free, so it runs in `make check`. It catches the harness's bugs, as the answer lost to `suggest`; each such bug adds its trace as a case.
2. **Live, fake gateway.** The agent's real sandbox image and prompt, the real LLM, but its platform tools answered by a fake gateway from the case's `tools:`, which records every call. Nothing real exists or changes, so a turn takes seconds, not an install. Each case runs several times (5 by default) and gives a rate: `members by the names given 5/5`. Its tools answer only what the case says; a tool it does not name answers that it is not available here, which the trace shows.
3. **Live traffic.** The same expectations that need no fixed input (`answer` not empty after a tool, no turn ending with only an announcement, no ask ending `stuck`) are checked on real turns as they end, and counted as metrics.

**Where they run:**

- **In this repo:** `make evals` runs the cases of the agents whose files changed in `templates/garrison-config/agents/` (or `AGENT=operator`), on local Docker with the providers of `.env`, comparing with `main`'s prompt: before and after, per case. A prompt change gets its numbers in minutes, before the VM tier. The VM scenarios stay for what the tools really do.
- **On an installation:** a pull request on `garrison/config` that changes an agent (its folder), a skill it loads, or its model (`llm/models.yaml`) gets a check `garrison/evals` beside `garrison/approval`. The agent service runs the changed agents' cases in its own sandboxes, with the pull request's files and `main`'s, and comments the table on the pull request:

  ```
  operator              main   this change
  members by names      5/5    5/5
  asks back when vague  5/5    1/5   ← worse
  ```

  By default the check only reports (yellow when a rate drops); `evals.yaml` at the root of `garrison/config` may make it required (`block_on_drop: true`), so a drop waits for a root admin's approval like any other. Runs cost tokens: only changed agents, a limit per pull request (`max_turns`, default 50), and the tokens shown in the comment.
- **On real turns:** the agent service counts each live expectation that failed, per agent and model, as `garrison_agent_turn_problems_total{agent, model, problem}`; Grafana shows the rates, and an alert fires when one rises after a merge of `garrison/config`. A person may turn a bad turn into a case from the Agents page ("Make this an eval"), which proposes it to the agent's `evals.yaml` with the turn's tool answers filled in.

**Where cases come from:** Garrison ships cases for its default agents from `templates/garrison-config/agents/<name>/evals.yaml`, starting with what the scenarios found: asking back when vague (commander, operator, coder), proposing members by the names given, handing over with names and values as written, passing on an agent's links, answering a look at state without asking which unit. Every agent failure found by a scenario or a person adds its case, so a fix stays fixed.

**Not in scope:** whether the tools themselves work (Git, deploys, the cluster): the VM scenarios test those. Nor judging style: an expectation is a tool call, an argument, a pattern or a length, never another LLM's opinion, so a rate moves only when behaviour does.

**Built:** live evals in this repo: `garrison eval` (`control-plane/internal/evals`), `make evals` and `test/evals.sh`, with the case format above, the fake gateway (it also answers `find_agents`, `ask_agent` and the agent service's other tools from the case; `suggest`, `load_skill` and `read_skill_file` as in production), and the first cases of the commander and the operator, from what the scenarios found. The dev tier (`steps.sh --dev`) runs them with the quick tier, the full tier before every scenario. Measured: with `find_agents`' old wording the commander asked which app in 7 of 10 runs, with the new one in 10 of 10. Cases are recorded from real turns: each scenario's VM leaves its agents' turns in `bin/traces/` (with what each was told of its units, now a step of the trace), and `garrison eval -record FILE -turn N` makes a case of one with the tools' real answers; a run that calls a tool its case has no answer for is noted. The check `garrison/evals` on garrison/config's pull requests is built as described above (`internal/evalcheck`, docs/status.md). Unit cases are built on the unit's own pull requests: `<unit>/config/evals.yaml` holds them under `cases:` with the settings, and a pull request that changes them, the grants, the routines or `autonomy.yaml` has them run before and after, told the unit's live unit.md, with the comment on that pull request; a pull request of garrison/config that changes an agent runs each unit's cases of it too, its comment showing each unit's counts and the details going to the unit's feed. Their tools still answer from the case only. The live expectations are counted on real turns (`agentapi/metrics.go`): `garrison_agent_turns_total` and `garrison_agent_turn_problems_total{agent, model, problem}`, with the problems no answer, announced, stuck, loop, tool_cap, timeout and error; the Agents dashboard shows their rates and the alert `AgentTurnProblems` fires above a quarter of an hour's turns (not yet tied to a merge of `garrison/config`). After each full run, `garrison eval -answers bin/traces` says which of the cases' tool answers the gateway no longer gives: each answer against the real ones of its tool in the run's turns (of calls its `when` matches, else any), as differing where more than a third of its words are in no real answer, with the closest real one to copy (`bin/steps-answers.log`). Replay is built: each turn keeps Pi's events beside its trace (`agent_traces.events`, text deltas run together, tool results clipped at 32 KB), the harness that makes the answer, its steps, the cards and the next steps of them is one type (`agentapi/harness.go`) for live and recorded turns, and `TestReplay` feeds the recorded turns of `control-plane/internal/agentapi/testdata/replay/` through it in `make check`, starting with the answer lost to `suggest`, a question before a tool call, and a change's link the model left out; `garrison eval -replay bin/traces/STEP.jsonl -turn N -save FILE` makes one of a real turn. Not yet: a unit's case's tools answering read-only from the unit itself, refreshing the answers that differ by themselves, running `find_agents` and unit.md from a fake unit instead of their recorded text, and tying the alert to a merge of garrison/config. "Make this an eval" is built, on a turn's page in the app: it proposes the turn to the unit's own `evals.yaml` (garrison's turns: the agent's), as the person.

**Order:**
1. Replay: Pi's events kept with each trace, a Go test feeding them through the harness, and the two cases above.
2. The case format and the fake gateway, with `make evals` in this repo, and the default agents' first cases; then unit cases, run in the unit as it is.
3. The check `garrison/evals` on pull requests of `garrison/config`, with its comment and limit.
4. Live expectations on real turns, their metric, panel and alert, and "Make this an eval" on the Agents page.

## Tuning the agents' prompts by their evals

**The gap:** evals measure a wording; they do not find a better one. Today a person writes a new wording, runs the cases on the old and the new one (`test/evals.sh -files`), and keeps the better: the hint of `find_agents` that made the commander ask which app went from 7 of 10 runs to 26 of 30 so. Only two wordings were tried, by hand, and the result reached installations only with a release, though their prompts live in `garrison/config`, where they could change by pull request.

**Idea: try several wordings of one part of a prompt, measure each on the cases, and propose the best as a pull request.**

1. **What is tuned:** one part at a time, named by the person who starts it: a rule of `prompt.md` ("If the request could mean more than one thing…"), a skill's instructions, a tool's description, never the whole prompt, so a change stays reviewable and its effect can be told apart. Hints written in Go (`find_agents`' text) are this repo's to tune; on an installation only what lives in `garrison/config`.
2. **Variants:** an agent (the operator, or a tuner of its own) writes a few rewordings of that part, each with the reason it might work better (said earlier, said as a rule with its example, said where the agent reads it last), from the misses of the failing runs: what the agent thought and did instead (the traces of `bin/evals/`).
3. **Measured on two sets:** each variant runs on the cases it is meant to fix, and on every other case of that agent, and of the agents that hand work to it (the commander's, for the operator). A variant wins only if it raises the cases it targets and lowers none of the others beyond their noise (a drop of one run in ten is not a drop; more runs settle it). Cases kept aside, never used while choosing, check the winner once more: a wording tuned to pass five cases can get worse at everything they do not cover.
4. **A pull request, never a silent change:** the winner goes to `garrison/config` as a pull request by the agent, with its table:

   ```
   commander: "If the request could mean more than one thing…"
                                  before   after
   asks which app (2 apps)        7/10     10/10   targeted
   asks member or admin           8/10     9/10
   answers a look at state        10/10    10/10
   hands over names as written    10/10    10/10
   held aside: 4 cases            39/40    39/40
   tried: 4 variants; tokens: 1.2M
   ```

   A root admin reviews and merges it like any change of the platform: a prompt is every unit's. The check `garrison/evals` runs on it as on any other, and the unit cases of every unit that uses the agent too. In this repo the same is a commit on a feature branch, through `dev` and `main`.
5. **When it runs:** when a person asks ("tune how the commander asks back"), or as a routine after evals or live metrics show a rate falling, e.g. after a model change. Each run has a budget of tokens and variants, set in `evals.yaml`, and stops when it is spent.

**Limits:** it tunes only what cases cover, so cases come first, recorded from real turns; it cannot fix in wording what needs code (a hand-over that should be refused when a change names no app among several is a check in `ask_agent`, not a sentence); and noise: an LLM's rate moves by chance, so a variant must beat the old wording by more than chance, over enough runs, before it is proposed.

**Order:** first by hand in this repo (`garrison eval -files` per variant, a table of their rates); then `garrison eval -tune PART` writing the variants and the table; then the pull request on an installation, after the check `garrison/evals`.

**Built:** the comparison: `garrison eval -compare DIR,DIR -target REGEXP` (`test/evals.sh`) runs the same cases on garrison/config as `-files` gives it (or the built-in one) and on each variant folder, prints a table of each case's runs passed, marked ↑ or ↓ where a variant moved it by more than chance (one run, or a tenth of them), and names the best variant: the one that raises the targeted cases, together, by more than chance and lowers no other (`evals.Best`, `TestBest`). Not yet: writing the variants (`-tune`), cases held aside, and the pull request on an installation. Related: the commander's chain review above, which proposes better chains from their runs the same way.

## A shared session with an agent, and small tools without a repo

**Where it comes from:** [Pi Roam](https://pi.dev/roam) (open source, an alpha in December 2026), by the makers of Pi, the coding agent in Garrison's sandboxes: a server on one's own machine where people and agents work together from a browser, nearly all of it plugins. Its aim is another one, a workspace to craft in; Garrison is closer to a software factory: it plans, builds, ships and maintains, through Git, with checks and people's approval. Read about, not tried; side by side in [comparison.md](comparison.md). Two of its ideas would fit here:

1. **Several people in one session with an agent.** Today a chat is private to its person. A person could invite others of the unit into one: all see it, and any of them can write. To settle first: whose rights the agent acts with. Each turn runs as the person who wrote that message, as now, so nobody gains rights by joining, and what a tool showed one person must not be shown to others who may not see it.
2. **Small tools made in the app itself.** Today even a small tool (a counter, a form, a view of some data) is an app, with a repo, a build and a stack. A small one could be a page an agent writes into the unit, shown in the app: a file in Git, changed by reviewed changes like all else, kept apart from the app's own page and its sign-in, and reading only what its viewer may see.

Not scheduled.
