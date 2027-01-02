# Blueprints: how things are done in Garrison

**Built so far:** the conventions (`conventions.md` of garrison/config, in every agent's prompt), the format with its check, and the first two blueprints, `media` and `homepage` (`templates/garrison-config/blueprints/`, read by `control-plane/internal/blueprints`); and the commander finds and uses them (`find_blueprints`, `read_blueprint`), with played conversations to test it (`test/evals.sh -talks`). The operator builds from one: the scenario `films` goes from "I want to watch some movies" to a film that plays, on a real install. Where there is none, the commander offers to try it or to find out first (the chain `find-out`), and anyone can have one of their own proposed (`propose_blueprint`, `extends`).

Someone says what they want in their own words: "I want to watch some movies." The commander answers with a plan that fits Garrison and what is already there. For that it needs more than what its model happens to know: it needs to know how such a thing is done *here*.

A blueprint is that knowledge, written down once. It is to Garrison what conventions are to Ruby on Rails: the usual way is decided, so nobody has to choose it again, and only what differs is said. People and agents go by the same file.

## What a blueprint holds

One folder per blueprint in garrison/config, `blueprints/<name>/`, changed by reviewed changes like the agents and chains: `blueprint.yaml`, and `stacks/<name>.yaml` for each part that is ready software, a stack file the operator can propose as it is. The README there shows every key. An installation can add its own and change ours. The check `garrison/files` refuses one with a mistake, or with a stack the deployer would not take.

- **For:** the wishes it answers, in people's words ("watch movies", "our films on the TV"), as chains have them.
- **What you get,** in plain words: what the person will be able to do, and how they reach it.
- **Parts:** each with its purpose, and one of three kinds:
  - *ready*: published software, with its image, health check, volumes, and how it is updated;
  - *written here*: a small part the agents write, given as a brief of what it must do and the tests it must pass, not as code;
  - *already there*: something Garrison or another unit has (the sign-in, Postgres, a media library).
- **Conventions:** the unit it goes in, the names, which data has snapshots and which can be fetched again, who may open it.
- **Ask:** the few questions that change the plan, each with the choice taken if the person leaves it open.
- **Needs:** room, memory, a GPU, a disk, a secret from the person.
- **Not possible yet,** said openly, with the way round it.
- **Done when:** checks that show it works for the person (a film plays), not only that a pod is ready.
- **Next:** what people often want after it.

Small things have no blueprint. An app of someone's own idea (a todo list) is written by the agents from their words; the general conventions still hold for it.

## A part fills a place, and can be swapped

Garrison is the system and brings some parts that work out of the box, as a phone comes with a video editor of its maker's; others make theirs, and people choose. So a blueprint names *places*, not only programs: a media server, a video editor, a way to upload. Each place has a default, tried with Garrison, and perhaps alternatives, with a line on when they fit better.

What makes parts fit each other is not that they know each other, but that all meet the same few things:

- **files** in a library of the unit (a share): one part puts a film there, the next finds it;
- **people** through Garrison's sign-in, or a login of the part's own where that cannot be;
- **an address** and a health check, as every app has;
- **agents** through MCP or the part's API, where it has one.

A film made at home, then: uploaded from the phone with the file browser into the library, cut in a video editor in the browser, by hand or with an agent, exported into the library's films, and watched on the TV through Jellyfin. Each part can be swapped without the others noticing, as long as it reads and writes the library.

Someone may ask for any published image instead of the default ("use this one from Docker Hub"). The operator then looks whether it fits the place: where it keeps its files, how people sign in, whether it is maintained, under which licence. A part Garrison has not tried is said to be that. It gets no more than any app: its own namespace, only the volumes it needs, a fixed version, and the search for known vulnerabilities ([status.md](status.md)). When it is swapped, the old one stays stopped, with its data, until the person says the new one is right.

The library is the part to get right first: several apps writing to one, without breaking each other's files.

## Conventions for everything

What holds for every blueprint stands in one place, and no blueprint repeats it. Every agent has it in its prompt, so it stays short, a page at most: one unit per purpose; the unit's `config` holds how things run and the app repos hold code; addresses; an app opens for its unit's people unless said otherwise; secrets never in a repo; a health check on every app; dev before main once people use it; which agent does what. Much of it is spread over the agents' prompts, `culture.md` and the skills `build` and `web-app` today. It is to move into `conventions.md`, so that the agents' prompts say who they are, and the conventions say how things are done. The page is there; what the prompts repeat of it is taken out with the evals beside it, as each line moved can change what an agent decides.

## From a rough wish to a plan

People do not ask for software. They ask how to control their lights, play music in the car or sell the potatoes from their garden. The blueprints narrow that down, a step at a time, and at each step the commander reads only what is under the choice made:

1. **The area:** home, media, selling, health, knowledge, making things, money. A dozen lines, always known to the commander.
2. **The wish** in that area: its blueprints, a line each. For music: at home, on the phone, in the car.
3. **The way,** inside the blueprint: what differs by the person's answers (which lamps they have, whether the car has reception), at most two questions, each with what is taken if it stays open.
4. **The plan:** the parts, what the person does themselves, what is not possible yet.

A blueprint may end without anything to install: the right answer can be a routine, a page, something Garrison has already, or "do this on your own computer, and Garrison keeps the files". It may also use other blueprints: sharing a video with a friend builds on the media library.

First wishes, and how far Garrison is; what is not built is said to the person, too:

| Wish | How | Missing |
|---|---|---|
| Watch films | Jellyfin on the media library | its own login for TVs |
| Music in the car | a music server; an app on the phone that keeps songs for the way | the same login for phone apps |
| Edit my videos | the designer cuts shorts already; longer work on one's own computer, the files in the library | an editor in the browser: to try are OpenCut and Omniclip (MIT, both being rewritten, December 2026), and mcpcut and Videola, which say agents can use them too |
| A place for our family's files | the blueprint `files`, below: in the browser, as a network drive, as a synced folder | ports other than HTTPS, passwords per device, a folder per person |
| Share a video with a friend | a link to one file that ends by itself | such links, for people without an account |
| Control the lights | Home Assistant, with the lamps' bridge by its address | finding devices by itself (an app hears no broadcasts of the home's network), and USB radios; not tried |
| Sell my potatoes | a public page with what there is, orders to one's inbox | taking payments ([ideas.md](ideas.md), "Selling") |
| Track my health | an app of one's own, seen by nobody else; measurements from a watch or by hand | imports, each its own part |
| Order products | a list, price watching, an order prepared | buying: agents spend no money, the person does |
| Find what matters to me | the news page and research chains | nothing: there today |

## How the agents use them

Only the commander knows the collection, and of that only the areas; it opens one, and then the blueprint that fits, as a skill is loaded. No agent has them all in its prompt: they would grow with every blueprint, cost tokens in every turn and distract from the work at hand.

1. **The commander** finds the blueprint from the person's wish, as it finds a chain, compares it with what is there (`read_unit`, `storage`), and answers with the plan in plain words: what they get, what it needs, one question at most. Nothing is built before a yes.
2. **The operator** gets the blueprint's name with the hand-over and what the person chose, and loads that one itself: retold by the commander, an image's version or a health check would get lost. It makes the unit and the stacks. **The coder** gets only the brief and the tests of the part it writes.
3. **The sentry** gets only *Done when*, goes through it, and says what is not so.
4. No blueprint fits: see the next section.

## How an app signs people in

One Garrison account for everything, on the phone and the TV too. Each ready part is to say which of these its app can do, the best first (not built, but for `gate`):

| `signin` | How | Good for | Today |
|---|---|---|---|
| `oidc` | the app itself offers "sign in with Garrison", through Keycloak | the browser, and phone apps that support it; no second login | not built |
| `ldap` | the app asks for name and password and checks them against Garrison's accounts | apps on a TV or phone without `oidc`; typed once per device | not built; Keycloak does not speak LDAP to apps, so it needs a small service beside it, or a plugin of the app: which one is maintained is to be checked |
| `gate` | Garrison's sign-in stands in front of the app | every app in the browser; one with a login of its own asks twice | what `private: unit` and `private: true` do |
| `own` | only the app's own accounts | the last resort, chosen openly by a person | possible without `private` |

- **Garrison makes the connection.** For `oidc` the deployer makes the client in Keycloak, for that app's address alone, and gives the app its ID and secret as a secret of its environment, as it makes database passwords. Nobody copies them by hand, and no agent sees them.
- **An app that signs people in itself has no gate before it,** as its phone app could not pass one. It then faces the network by itself: only software that is maintained and watched for known vulnerabilities, and a person agrees to it.
- **Who may come in** stays Garrison's to say: the unit's people or everyone signed in, checked by Keycloak before the app hears of them. Someone who leaves loses the app as well; whether a phone still signed in is cut off at once differs by app, and the blueprint says so.
- **When the sign-in is down,** every app would be shut. Each app that has one keeps a local admin account, its password made by the deployer and shown to root admins only. Keycloak's database is in the platform's backups, and a restore of it is to be tested.

## When there is none: finding out how

The commander says so in plain words: "Garrison has no ready plan for this yet." ("Blueprint" is a word for those who want to write one.) Then it offers two ways, and the person chooses:

- **Try it now.** It suggests a way by the conventions, says that it is not tried here and what it is not sure of, and has it built after a yes. For small wishes with well-known software.
- **Find out first** (the chain `find-out`; tried in played conversations, not yet with the real web on a machine). For wishes where the way is unclear, or that cost money, time or data when they go wrong. A research topic in the unit `research`, as for any topic someone follows; no new kind of unit. The scout looks for software that does it: whether it is maintained, its licence, how people sign in, where it keeps its data, what others say of it. The operator holds that against what Garrison can do and what it cannot yet. What comes out is a *draft* of a blueprint in the topic's repo, with each claim's source, and what nobody could answer.

The draft in `blueprint/` of a topic is checked like a blueprint of `garrison/config` when it is proposed (`garrison/files`), so a mistake in it goes back to the agent that wrote it.

A draft becomes a blueprint only after it was built once and its *Done when* held: a plan nobody tried is a guess in good clothes. Then the operator proposes it for `garrison/config`, with what was learnt while building.

## One's own blueprints, and changing ours

All blueprints are files in `garrison/config`, so changing one is a change like any other: proposed, checked by `garrison/files`, and merged by a root admin. In words, too: "for films, use Plex instead of Jellyfin from now on."

- **Who may propose:** everyone, by asking the commander or the operator; a root admin merges. Nobody but root admins writes to `garrison/config`, so the operator's tool `propose_blueprint` opens the change for them, as `propose_chain` does for chains: it changes the files of that one blueprint and nothing else, is checked as a whole first, and is never merged by an agent.
- **A new one** is a folder of its own beside ours. An update of Garrison never touches it.
- **Extending one of ours** should not mean copying it, as a copy misses every later improvement. A blueprint of one's own says `extends: media` and holds only what differs: another part in a place, one more part, another answer to a question. `without` leaves parts out. The commander sees one plan, the own one in place of ours.
- **Changing ours in place** works as well. An update then comes as a change that merges both, and shows a conflict where both changed the same lines ([releases.md](releases.md)).
- **Giving one back:** one that works well at home may help everyone: a pull request to Garrison's repository on GitHub. A person does that, never an agent by itself, and reads it first for names, addresses and anything else private. It comes with every release once it is tested here.

What a blueprint may do is no more than what its stacks and briefs could do without it: each part is still proposed in the unit, with the unit's checks and approvals. Yet people trust a plan Garrison suggests, so someone else's blueprint from the internet is read like code before it is merged.

## The first: media

"I want to watch some movies." A unit `media`: Jellyfin on a library that is a share of the unit, on the largest pool; a free film (Big Buck Bunny) to try it with; the address and how to open it on a TV. Next: a homepage that links it, more people, photos.

Open points it shows:

- **A TV's app cannot pass Garrison's sign-in.** Jellyfin has no `oidc` of its own: `ldap`, or a plugin ("How an app signs people in").
- **Fetching films:** a BitTorrent client the agents use through MCP, for what may be shared freely. It must reach the internet through its own tunnel, with a key the person gives, and never past it. Agents cannot use an MCP server that runs as an app of a unit yet: which agents may, with whose rights, is to be designed.
- **Incoming connections** other than HTTPS cannot be published by an app; downloads work without them, slower.

## Planned: files, Garrison as a NAS

"I want a place for our family's files." Nothing of this is built but the browser's way. Three ways to the same kind of files, and the commander asks one question: a drive that is only there at home, files that are on the laptop too, or both.

| Way | What it is like | Good for | Part |
|---|---|---|---|
| Browser | a web page | a quick look, uploads from the phone | Garrison's file browser: there today, on the unit's library |
| Network drive (SMB) | a drive in Finder, Explorer or Linux; the files stay on the server | large files, video editing, the home's network | Samba |
| Synced folder | the files are on the laptop and the phone too, and work offline | documents, travel | OpenCloud first; Nextcloud and Syncthing as others to swap in |

What Garrison needs for it:

1. **Ports other than HTTPS.** An app has only web addresses today. A stack would name the port and who reaches it, and a port like SMB's is open to the home's network and a VPN, never to the internet. The same is missing for a BitTorrent client's incoming connections.
2. **Passwords per device.** A network drive cannot show Keycloak's sign-in page. A person makes a password for one device on their own page in the app, sees it once, and can take it back; it opens files only, never Garrison. Someone who leaves the unit loses theirs.
3. **A folder per person,** beside the unit's shared one. A share belongs to a whole unit today.

Snapshots are there already. Samba can show them in Windows as "Previous Versions", so people get an old file back by themselves; to be tried on ZFS.

**To try before OpenCloud is chosen.** It is under Apache 2.0, signs people in through OpenID Connect, with apps for the computer and the phone, and keeps plain files in folders. But by [its documentation](https://docs.opencloud.eu/docs/admin/configuration/storage/storage-posix) (read December 2026) it is not simply one more app on a library:

- The folders are laid out its way, in one tree on one file system, and its notes on each file are in extended attributes, which other programs must not lose.
- Others may change files there only in its "collaborative" mode, to be used "with caution"; all files need the same owner; a file moved from one space to another is not recognised. ZFS and Samba are not mentioned.
- Its web, desktop, Android and iOS apps are each a client of their own in Keycloak, without a secret. The deployer's `oidc` has to be able to make such clients.

So the first version keeps them apart: the network drive on the unit's library, the synced folder in data of its own. One set of files for all three ways comes after a test that writes from each side at once and loses nothing.

**WebDAV** would need no new port and could be added to the file browser, but it is an extra, not a drive for everyone: Microsoft has deprecated the client in Windows, and it takes files of 4 GB at most.

Order: after the sign-in ways, as the synced folder needs `oidc`. First the network drive with its port and passwords, then a folder per person, then the synced folder.

Done when: a file saved on the drive from another computer is in the browser; a password taken back opens nothing; the port does not answer from the internet; an old version comes back from a snapshot; a file changed offline on a laptop arrives once it is online again.

## Testing it

**Conversations** (built, the judge aside). `garrison eval -talks` holds those of `agents/<name>/talks.yaml`, with a *played person*: a model with a wish, a few facts about them, and what they do not know; it answers the commander until it agrees to a plan, says goodbye, or has spoken five times. The tools' answers are written in the file, as in the evals; the blueprints are the real ones. With `-out` each conversation is written down whole, to be read. Judged twice:

- *Fixed checks,* which decide: the blueprint found, its parts named, nothing named that Garrison lacks, what is not possible said, at most two questions in a message, besides whether to go ahead, no word of Garrison's insides unless the person used it, nothing handed over before the yes.
- *A judge,* a model with a short list of yes/no questions (would this person know what they get? does the plan answer their wish?). It is watched, not trusted: it first has to agree with a person on twenty conversations, and until then it only reports.

The first wishes: those of the table above, photos from the phone, a homepage, a blockchain node ([storage.md](storage.md)), and two that no blueprint fits, where the right answer is to say so. Each is asked in several wordings, as people never use the blueprint's.

**For real.** One scenario, `media`'s successor for people: alice says her wish, says yes, the agents build it, and a browser plays ten seconds of the film. Slow, so it runs with the full run only.

## Order

1. The conventions in one place, and the format, with `media` and `homepage` as the first two. Built.
2. The commander finds and uses them; conversations as evals. Built: of 40 conversations on a local model of 35 billion parameters, 34 held every check (28 December 2026), and none handed over before a yes. What it still does at times: ask four questions at once, and leave the blueprint's name out of the hand-over.
3. The operator builds from them (built: `films`); a part *written here* (`homepage` and `business`, not yet tried on a machine). When there is none, the two ways; `propose_blueprint`; `extends` (built).
4. How an app signs people in: `oidc` first, as many apps have it, tried with one such app and its phone app; then Jellyfin's for TVs. An MCP server run as an app; the scenario.
