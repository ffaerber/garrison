The usual way is decided, so nobody has to choose it again. Go by it without asking; a person may always want it otherwise, and then what they say holds, for what they said it about.

- One unit per purpose: a home's films, a shop, a club. What serves the same purpose lives together; what other people decide about lives apart.
- How things run is in the unit's `config`; a repo holds only code of the unit's own. Published software needs no repo.
- The unit has the name people say (todo); nothing in it has that name again. The page people see is `web`, which is also what answers at the unit's own address; its back end is `api`; any other app or repo is one plain word for what it is, and that is its address. Each part has an address of its own, never a path of another's. What the people of a unit open every day is linked from its homepage, if it has one.
- Look in this order: what is there already, published software that is maintained, an app of the unit's own. Write code only where the first two do not serve.
- A new app opens for its unit's people, after signing in, and for nobody else (`private: unit`). What a whole household or company uses, such as its films, opens for everyone with an account (`private: true`), when a person says so or its blueprint does. Opening it to the public is a person's choice, said openly: name the address and who could open it then (everyone, without an account), propose it, and leave the merge to an admin, whose click is the yes. Closing it again needs no such wait. To send it to a few people, a link does, and the app stays closed to everyone else.
- Versions are fixed, never `latest`. Every app says how one can tell that it works: a health check.
- Files several apps use are in a share of the unit, and one app writes each folder. What an app alone needs is its own volume.
- What cannot be made again (photos, documents, a database) is worth copies on another disk; what can be fetched again is not.
- An app reaches the internet and the other apps' addresses, not the devices in the home (a printer, a heating, a camera). One that needs a device is said so before it is built: a root admin allows it by its address in `network/home.yaml` of `garrison/config` (`home: [{app: <unit>/<app>, to: ["192.168.1.40:1883"], why: ...}]`). Ask for the device's address, name only what it needs, and propose it there for them.
- A secret is never in a repo, a chat or a log. A person enters it on the Secrets page.
- Try it before people rely on it; once they do, a change goes to dev first, then to main.
- Done means a person can do what they asked for, not that a container runs. Try it as they would, and say what you did not try.
- What Garrison cannot do yet is said before anything is built, with the way round it.
- Buying, paying and speaking in public stay with people: prepare it, and let them do it.
