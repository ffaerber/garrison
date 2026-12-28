# Blueprints: how things are done in Garrison (planned)

Nothing here is built yet. Someone says what they want in their own words: "I want to watch some movies." The commander answers with a plan that fits Garrison and what is already there. For that it needs more than what its model happens to know: it needs to know how such a thing is done *here*.

A blueprint is that knowledge, written down once. It is to Garrison what conventions are to Ruby on Rails: the usual way is decided, so nobody has to choose it again, and only what differs is said. People, the commander and the agents that build read the same file.

## What a blueprint holds

One folder per blueprint in garrison/config, `blueprints/<name>/`, changed by reviewed changes like the agents and chains. An installation can add its own and change ours.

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

## Conventions for everything

What holds for every blueprint stands in one place, which every agent reads, and no blueprint repeats it: one unit per purpose; the unit's `config` holds how things run and the app repos hold code; addresses; people signed in to Garrison unless said otherwise; secrets never in a repo; a health check on every app; dev before main once people use it; which agent does what. Much of it is spread over the agents' prompts, `culture.md` and the skills `build` and `web-app` today. It moves here, so that the agents' prompts say who they are, and the conventions say how things are done.

## How the agents use them

1. **The commander** finds the blueprint from the person's wish, as it finds a chain, compares it with what is there (`read_unit`, `storage`), and answers with the plan in plain words: what they get, what it needs, one question at most. Nothing is built before a yes.
2. **The operator** gets the blueprint with the hand-over, makes the unit and the stacks, and has the coder write the parts that are *written here*.
3. **The sentry** goes through *Done when* and says what is not so.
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

The first wishes: watching movies, photos from the phone, a homepage, a blockchain node ([storage.md](storage.md)), and two that no blueprint fits, where the right answer is to say so.

**For real.** One scenario, `media`'s successor for people: alice says her wish, says yes, the agents build it, and a browser plays ten seconds of the film. Slow, so it runs with the full run only.

## Order

1. The conventions in one place, and the format, with `media` and `homepage` as the first two.
2. The commander finds and uses them; conversations as evals, measured before and after.
3. The operator builds from them; a part *written here*.
4. Jellyfin's own login for TVs; an MCP server run as an app; the scenario.
