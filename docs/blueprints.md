# Blueprints: how things are done in Garrison

**Built so far:** the conventions (`conventions.md` of garrison/config, in every agent's prompt), the format with its check, and the first two blueprints, `media` and `homepage` (`templates/garrison-config/blueprints/`, read by `control-plane/internal/blueprints`). No agent uses the blueprints yet; that is step 2 of the order at the end.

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

What holds for every blueprint stands in one place, and no blueprint repeats it. Every agent has it in its prompt, so it stays short, a page at most: one unit per purpose; the unit's `config` holds how things run and the app repos hold code; addresses; people signed in to Garrison unless said otherwise; secrets never in a repo; a health check on every app; dev before main once people use it; which agent does what. Much of it is spread over the agents' prompts, `culture.md` and the skills `build` and `web-app` today. It is to move into `conventions.md`, so that the agents' prompts say who they are, and the conventions say how things are done. The page is there; what the prompts repeat of it is taken out with the evals beside it, as each line moved can change what an agent decides.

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
| Share a video with a friend | a link to one file that ends by itself | such links, for people without an account |
| Control the lights | Home Assistant | reaching devices in the home's network and USB radios |
| Sell my potatoes | a public page with what there is, orders to one's inbox | taking payments ([ideas.md](ideas.md), "Selling") |
| Track my health | an app of one's own, seen by nobody else; measurements from a watch or by hand | imports, each its own part |
| Order products | a list, price watching, an order prepared | buying: agents spend no money, the person does |
| Find what matters to me | the news page and research chains | nothing: there today |

## How the agents use them

Only the commander knows the collection, and of that only the areas; it opens one, and then the blueprint that fits, as a skill is loaded. No agent has them all in its prompt: they would grow with every blueprint, cost tokens in every turn and distract from the work at hand.

1. **The commander** finds the blueprint from the person's wish, as it finds a chain, compares it with what is there (`read_unit`, `storage`), and answers with the plan in plain words: what they get, what it needs, one question at most. Nothing is built before a yes.
2. **The operator** gets the blueprint's name with the hand-over and what the person chose, and loads that one itself: retold by the commander, an image's version or a health check would get lost. It makes the unit and the stacks. **The coder** gets only the brief and the tests of the part it writes.
3. **The sentry** gets only *Done when*, goes through it, and says what is not so.
4. No blueprint fits: the commander says that this is new here, plans it from the conventions, and once it works the operator can propose a blueprint made of it. So the collection grows from what was really built.

## The first: media

"I want to watch some movies." A unit `media`: Jellyfin on a library that is a share of the unit, on the largest pool; a free film (Big Buck Bunny) to try it with; the address and how to open it on a TV. Next: a homepage that links it, more people, photos.

Open points it shows:

- **A TV's app cannot pass Garrison's sign-in.** Jellyfin needs an address with its own login instead, chosen openly by a person.
- **Fetching films:** a BitTorrent client the agents use through MCP, for what may be shared freely. It must reach the internet through its own tunnel, with a key the person gives, and never past it. Agents cannot use an MCP server that runs as an app of a unit yet: which agents may, with whose rights, is to be designed.
- **Incoming connections** other than HTTPS cannot be published by an app; downloads work without them, slower.

## Testing it

**Conversations.** `garrison eval` gets a second kind of case, with a *played person*: a model with a wish, a few facts about them, and what they do not know; it answers the commander until there is a plan, or for eight messages. Judged twice:

- *Fixed checks,* which decide: the blueprint found, its parts named, nothing named that Garrison lacks, what is not possible said, at most two questions in a message and none twice, no word of Garrison's insides unless the person used it, nothing handed over before the yes.
- *A judge,* a model with a short list of yes/no questions (would this person know what they get? does the plan answer their wish?). It is watched, not trusted: it first has to agree with a person on twenty conversations, and until then it only reports.

The first wishes: those of the table above, photos from the phone, a homepage, a blockchain node ([storage.md](storage.md)), and two that no blueprint fits, where the right answer is to say so. Each is asked in several wordings, as people never use the blueprint's.

**For real.** One scenario, `media`'s successor for people: alice says her wish, says yes, the agents build it, and a browser plays ten seconds of the film. Slow, so it runs with the full run only.

## Order

1. The conventions in one place, and the format, with `media` and `homepage` as the first two. Built.
2. The commander finds and uses them; conversations as evals, measured before and after.
3. The operator builds from them; a part *written here*.
4. Jellyfin's own login for TVs; an MCP server run as an app; the scenario.
