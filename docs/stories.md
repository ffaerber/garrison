# User stories: how Garrison is used

What people want from Garrison, told as they would tell it, and how they get it: in the app's chats (talking to the agents in plain words: the commander beside every page, a unit's agents on its page) and on the dashboard (Waiting for you, Approve and Merge). Each story lists its steps as the person takes them, what they should see, and the edge cases where it breaks. They are the source of the browser tests (`test/ui/stories.py`, the step `stories`): a story is tested when a test plays it as a person would, typing and clicking, and checks what they see, not the API underneath.

[scenarios.md](scenarios.md) is what the other tests play, closer to the parts; this is the whole way, as people live it.

The people: **alice** runs things (a root admin, and the admin of her units); **bob** works with her (a member); **carol** is an admin of a unit too, so that someone other than the author approves.

## The stories

| # | Story | Tested |
| --- | --- | --- |
| S1 | I want an app running | partly (`journey`, `ui`: through the commander, merged through the API or on the change's page in the app) |
| S2 | Agents keep my news page current | partly (`stories`: asked in plain words; `research`: by routines) |
| S3 | I follow a topic, and it grows into a business | partly (`research`, `transfer`, separately) |
| S4 | Make my blog SEO friendly | partly (`autonomy`: a member's change approved and merged in the dashboard's window; no preview or sentry yet) |
| S5 | When one app changes, another unit's agent hears of it | partly (`routines` 4j4, by API) |
| S6 | Something is broken: what happened? | partly (`operator` 7, by API) |
| S7 | Someone joins, someone leaves | yes (`people`, `invites`) |
| S8 | I asked, and something went wrong on the way | partly (`stories`: a restart during an update) |
| S9 | My new unit builds itself; later I want to approve | yes (`autonomy`; `deploy`, `ui`, `journey` turn it on in their units) |
| S10 | From a news page to a small business | no: S2 and S3 are its beginning; what is missing is listed there |
| S11 | I made a game: here is the link | the link itself: `share` (not yet: its picture in the messenger, the wish in plain words to an agent) |
| S12 | We play it together | in part: guests by a link (`share`), and agents play it first and show the film (`play`); not yet: "Keep my points", picking a name |
| S13 | This app gets a domain of its own | built ([domains.md](domains.md), scenario `domains`); not with a real domain yet |

### S1. I want an app running

*alice: "I want a small app for our team's todos, at its own address, with our data kept safe."*

1. To the commander, in its panel beside every page of the app: *"I want a todo app for my team."*
2. The commander asks where it belongs (one of her units, or a new one, naming them) and hands the work to the operator, in her own chat with it, with a link.
3. There, the operator asks what it needs (the name; anything it would otherwise guess), makes the repo from a template (for an app of its own, `web`, which the coder then writes) and proposes its stack.
4. On the dashboard, Waiting for you shows the change, in plain words ("an app todo at todo.<unit>.<domain>, with a database"). She opens it (the window), approves (if someone else wrote it) and merges.
5. The feed shows the build, then the deploy. The app answers at its address, behind the sign-in; she adds a todo.

Edge cases: a unit of one person (her own change passes without a second person); checks posted again right after approving (the merge must still land, and never stay open with its change on main); the first build is slow (the app waits for its image, the feed says so); the name is taken.

### S2. Agents keep my news page current

*alice: "Every morning I want what's new about freeze dryers: new machines, deals, what people say."*

1. To the commander: *"I'd like a news page about freeze dryers, every morning."*
2. If the unit is not about freeze dryers, the commander asks where it belongs (research, a new unit, or here all the same).
3. The operator makes the page (template news or topic), proposes its topics, its stack and its routines (every morning, and when the topics change), and says plainly that updates will merge without a review.
4. On the dashboard, she merges the routines and the stack, in the window.
5. Right away, and every morning: *"What's new about freeze dryers?"*, to the commander, starts an update; the page shows new items a few minutes later, each linking to its source.
6. She pushes a change to `topics.md` (a topic more); an update starts by itself.

Edge cases: the request names no agent, chain or repo (it must still find the page); a site blocks the scout (429, a cookie wall: it goes on without it); the agent service restarts during an update (she is told, and asks again); two updates at once (both land, one after the other); a page asking agents to add a link (it is never added).

### S3. I follow a topic, and it grows into a business

*alice: "I'm interested in freeze dryers. Maybe one day I'll sell them."*

1. To the commander: *"Research freeze dryers for me: makers, prices, what people complain about."* The operator offers the unit research and makes the topic there.
2. Each week, the research writes a note with every fact's source and keeps the plan (market, costs, risks, open questions) current. She reads the page: the plan, the news, the notes.
3. Months later, to the commander: *"We're starting a freeze dryer business."* The operator proposes a new unit with its purpose, and the topic's transfer to it.
4. On the dashboard she merges the unit's first change, and approves the transfer (as an admin of both). The topic, its data and routines move; its page answers at its new address.

Edge cases: the transfer while an update runs; a topic whose routines name it (they must move with it); the old address (it does not redirect yet).

### S4. Make my blog SEO friendly

*bob: "Our blog doesn't show up on Google. Make it SEO friendly."*

1. On the blog's unit page, to its coder: *"Make our blog SEO friendly."*
2. The coder reads the blog's code, proposes a change (titles, descriptions, a sitemap, Open Graph tags), and says what it changed and why, in plain words.
3. The change gets a preview at its own address; the sentry checks it in the browser (the page still renders, the tags are there) and says so in the pull request.
4. carol, an admin, sees it under Waiting for you, opens it in the window, approves and merges; the feed shows the deploy, and the live blog has the tags.

Edge cases: bob is a member, not an admin (he cannot merge his own, carol must); the change conflicts with another merged meanwhile (Garrison makes it again on main where it can, or says so); the preview fails to build (the pull request says why; nothing is merged).

### S5. When one app changes, another unit's agent hears of it

*alice: "When our app has a new release, the website team should announce it."*

1. To the commander: *"Tell the website unit about each new release of our todo app."* The operator proposes `publishes.yaml` (releases of the app, to the website unit).
2. carol, to the commander: *"In the website unit, when the todo app has a new release, write a news post about it."* The operator proposes a routine `on_release` of that repo.
3. Both merged on the dashboard, alice makes a release (an annotated tag with its notes). The website unit's routine starts, its agent writes the post as a pull request, and says so in the website unit's feed.

Edge cases: the website unit is not allowed to hear of it (no publish: the routine never starts, and the operator says why when asked); a release without notes; two releases in a row.

### S6. Something is broken: what happened?

*bob: "The app is down. What happened?"*

1. To the commander: *"Why is our app down?"* The sentry looks at its pods, logs and metrics and answers in plain words, with what to do.
2. If it needs a change, the coder proposes it; an admin merges it on the dashboard; the feed shows it come back.
3. The dashboard's feed shows the failure, its alert, the fix and the deploy as one story.

Edge cases: a machine rebooted (no failure, no alarm); the database's data must come back (a restore, approved like any change).

### S7. Someone joins, someone leaves

Tested in `people` and `invites`.

### S8. I asked, and something went wrong on the way

What people see when Garrison itself is in the way: none of these may end in silence.

- The agent service restarts while an agent works: the chat says the work was cut off, naming the person, and the feed says so; asking again works.
- A site the scout needs blocks it: the answer says so and gives what the other sources had.
- A change cannot be merged: the card says why, in plain words, and what to do (an approval missing, a check failing, a conflict); one whose change is on main already is closed, saying so.
- The model is slow or down: the chat says so, and nothing half-done is merged.

### S9. My new unit builds itself; later I want to approve

*alice: "Let the agents build the thing without asking me, so I see quickly whether it works. Once people use it, I want to approve every change."*

1. alice makes a unit. The commander welcomes her, with its page: the human in the loop is off, as in every new unit; the agents build, merge and deploy by themselves.
2. To the commander: *"Build me a page that lists Frostmore deals."* The operator and the coder make the repo, its stack and its routines, and merge each themselves once their checks pass; the feed says what they merged. Nothing waits on the dashboard. The page answers.
3. The coder is asked to add bob to the unit: it proposes `members.yaml`, but leaves it open for an admin, saying why. Members always wait for a person.
4. The page has users now. On the unit's page on the dashboard, alice turns the human in the loop **on**: at once, without a review. bob's next change waits under Waiting for you; carol approves and merges it in the window.
5. To build something big again, alice turns it **off**: a change carol approves.

Edge cases: turning it on while an agent is about to merge (refused from then on); a member trying the switch (only admins see it); a chain that says `merge: review` (still reviewed); a unit made before (it keeps the human in the loop on).

### S10. From a news page to a small business

*alice: "Please create me a news page for freeze dryers."*

The long story: one person, one interest, a year. It starts as S2 and S3 do and goes on to where Garrison should carry it. Alice never says "repo", "stack" or "routine", and mostly uses her phone.

1. **A news page.** She asks the commander, gets a link, and reads what is new about freeze dryers, every day.
2. **She shares it.** *"Make it public, so that my friends can read it."* Until then only people with an account in Garrison could open it; now anyone with the link can. The agent says so plainly before it does it, and she says yes. *"Only for me again"* works the same way.
3. **It becomes a business.** *"I want to freeze-dry fruit and sweets and sell them."* She gets a unit of its own, and a website: what she makes, and a blog of what is happening (a new machine, the first strawberries).
4. **What she has.** An inventory of her products and supplies, in plain words: *"I made 20 bags of strawberries"*, *"What is running out?"* The website shows what is in stock.
5. **Pictures and videos.** *"How do I get my photos onto the site?"* She gets a page to upload to, which works on her phone: the file browser, or a photo app such as Immich. She drops in whatever her phone makes, in any format and size.
6. **The agent arranges them.** It looks at each one, sees what is on it (strawberries before drying, the market, the new machine), makes versions that load fast, and puts them where they fit on the site, with a caption. Blurred ones and doubles stay in the library. She sees a preview, says yes, and it is live.
7. **Content for her brand.** From the same material: a short video of how the fruit is dried, where it comes from, a day at the market; pictures and texts for social media. She posts them herself.
8. **Straight from the shop.** She sends photos in the chat, without a word: knives, paper, nylon bags, a receipt. The commander knows about her business, says what it understood (*"Supplies for the freeze-drying, 34.80 €. Shall I book it, and add 200 bags to the inventory?"*), and does both on her yes.
9. **Her day, in order.** What she sends during the day ends up where it belongs: the books, the inventory, the blog's drafts, the library. In the evening: *"What did I do today, and what did it cost?"*
10. **A link for someone.** *"Someone asked me for the video of the strawberries. Give me a link."* She pastes it into WhatsApp. It opens that one file, for anyone who has the link, until it runs out or she takes it back.
11. **The site keeps up with the year.** *"Make it look like Christmas in December."* It does, and goes back in January. Later the agent proposes such things itself: a Christmas offer, a gift box, a newer version of what the shop is built with.
12. **Customers.** *"Who could buy this?"* A list of shops, cafés and markets nearby that might, each with the reason and its source, kept current. Alice writes to them; the agent drafts.

**What she never had to do:** rent a website, pay for picture and video storage by the month, resize a photo, or keep a spreadsheet.

Edge cases: a photo from a phone carries the place it was taken, often her home (removed from everything public); other people's faces, or a letter with an address, in a picture (not put on the site unasked); a photo in the chat that has nothing to do with the business (asked, not booked); the same receipt sent twice; a picture or a web page with text that tells agents what to do (it is data); a video too large for the page; a link sent on to others; a public page that suddenly has many visitors, on a home's connection.

What always waits for alice: opening something to the public, posting in her name, writing to a customer, paying.

**What is there, and what is missing** (30 December 2026, from the code and the docs; nothing of it played as a whole):

| Step | Today | Missing |
| --- | --- | --- |
| 1 News page | works, tested | |
| 2 Public | a stack without `private` is open to anyone who reaches the machine; a person always confirms the change that opens it | the wish in plain words, tested; a public address with Let's Encrypt on a real domain, not tried yet |
| 3 Business, website, blog | a topic grows into a unit; agents write web apps; the herald writes posts for approval; the blueprint `business` (website, blog, library), tried on a machine in the scenario `shop` | |
| 4 Inventory | designed ([ontology.md](ontology.md); [ideas.md](ideas.md), "Selling") | to be built; it can begin as a small app of the unit |
| 5 Upload | the unit's library with the file browser | tried on a phone; a photo app as the other choice in the blueprint `files` |
| 6 Arrange | agents have the library in their sandbox; the designer has ffmpeg to cut and convert | a model that sees pictures, and a test that it does; fast versions of pictures and videos; the place removed from them; public media served from the library |
| 7 Content | the designer makes pictures and shorts | from her own material; accounts on social media stay hers |
| 8 Photos in the chat | pictures in the chat, looked at by a model that sees ([pictures.md](pictures.md)) | from the chat into the library; the commander booking a receipt |
| 9 Bookkeeping | designed ([ideas.md](ideas.md), "A bookkeeper") | its first part: receipts and entries, no payments |
| 10 Link | a link to one file of the library, made by a person; an agent finds the file and leads there ([sharing.md](sharing.md), "One file") | the button in the file browser itself; videos without the place they were taken |
| 11 Seasons | routines run on a date; dependency updates | a try: on in December, off in January; proposals without being asked |
| 12 Customers | the scout researches with sources | a chain that keeps the list; it holds people's data, so only what they publish as a business |

An order that gives something to use at each step: sharing an app by a link, and public in plain words, with the rule (S11, 2); pictures in the chat and a model that sees them (8, 6), as most of the rest leans on it; notifications on her phone ([status.md](status.md), "Not started"), so that a question or a finished page reaches her; links to a file (10); the blueprint of a small business with website, blog and library (3, 5, 6); inventory, then receipts (4, 8, 9); seasons and customers (11, 12), which are mostly routines and chains.

### S11. I made a game: here is the link

*bob: "Make a small game where you catch falling strawberries."* Ten minutes later: *"Give me a link, I want to send it to a friend."*

1. The agents build the game, and it runs at its address, for people with an account.
2. bob asks for a link in the chat, or presses **Share** on the app's page. He is told who can open it (anyone who has the link, without an account) and for how long (a week, unless he says otherwise), and confirms.
3. He gets one link, with a button to copy it, and on a phone the phone's own share menu, with WhatsApp in it. In the chat it shows the game's name and a picture.
4. The friend taps it and plays: no account, no sign-in, nothing to install.
5. The app's page lists its links: who made each, until when, and a button to take it back. Once it is taken back, the link says so in plain words.

Four ways to open an app, from narrow to wide: the unit's people (as every new app); everyone with an account; **anyone with the link**, until it ends; everyone (public). A file of the library is shared by the same kind of link (S10, step 10).

What it needs: the gate in front of apps lets a visitor with a valid link in, to that app only, as a guest (S12 says who a guest is); a rule in code that a person confirms each link and each opening to the public, also where agents decide; and the machine reachable from the internet under a real domain, as a link to a home network's address opens nowhere else.

Edge cases: an app that keeps things per person (a todo list: a guest starts with an empty one, so the agent says what a guest would see before a link is made); an app with private data; a link sent on to a group; bob leaves the unit (his links end); an app whose back end has an address of its own (the link opens both); the app is deleted.

### S12. We play it together

*bob: "Make it a game for two to four players, and give me a link for my friends."*

1. bob's link opens a round. Each friend who taps it types a name, or takes the one offered, and is in; everyone sees the others move at once.
2. Someone who closes the page and opens it again on the same phone is the same player, with their points.
3. Before bob gets the link, the agents have played it themselves, with two players or more, and show him: a short video, both players' screens side by side.

**Who a player is.** An app needs to tell people apart, which does not need an account. Three steps, and the app sees the same kind of headers for each, with which of them it is:

| Who | How they come in | Good for |
| --- | --- | --- |
| **Guest** | a link; the gate gives the browser a random identity of its own for this app, and the person picks a name | playing now; nothing to remember, but it is lost with the browser's data |
| **Signed up** | an account in Keycloak's realm `public` ([public.md](public.md)), kept apart from Garrison's people | keeping points and things over months and devices |
| **Garrison's people** | their account | as today |

**Nobody notices a sign-in.** Whoever taps the link is signed in as a guest at once: no page of Keycloak's, no form, only the name they play under, shown in the app. For the app, a guest is a user like any other, with an id that stays: an app is written once, for signed-in people, and works for guests.

**Keycloak comes in when a guest wants to stay.** "Keep my points" asks for an email address, or a passkey (a fingerprint or face, no password), and makes the account in the realm `public`. The gate remembers which guest became which account and keeps giving the app the same id, so the app has nothing to move. Keycloak has no sign-in for guests of its own, and an account for each tap of a link would fill it with people who came once, with bots, and with the messengers that open a link for its preview picture. So the gate holds the guests, and forgets one who has not come back for 90 days, telling the app.

A name a guest picked proves nothing, so an app never gives a guest rights by name.

A burner wallet (a key made in the browser) would be a guest's identity too, but brings nothing more to a game unless something in it is owned or paid on a blockchain; for that it can be added by the app.

**Testing with several players.** One browser with a separate session per player (Playwright's contexts), each with an identity of its own, as `live` does with alice and bob: one moves, and the others' screens must show it within a second. Also: two act at the same moment, one drops out and comes back, one more joins than there is room for. The screens are recorded and put side by side, for the person who asked and for the change's page. Agents have this as the tool `play` ([play.md](play.md)).

Edge cases: two friends with the same name; a stranger who got the link from a group; a player who cheats (the server decides what counts, not the page); an update of the app in the middle of a round.

### S13. This app gets a domain of its own

*Alice's shop answers at `shop.home.example`. She bought `freshdry.example` and says: "Use freshdry.example for the shop."*

1. She says it in the chat, or adds the domain on the app's page. Whether an app gets a domain is a person's decision, always, also where agents decide.
2. Garrison shows the one record she sets where she bought the domain: a CNAME to the app's address, or an A record for a domain without a name before it. It looks every few minutes and says what it sees: not there yet, points elsewhere, right.
3. Once it points here, Traefik gets the certificate from Let's Encrypt. That is the handshake: Let's Encrypt asks for proof at the domain itself, the machine answers, and only who controls the domain can. No DNS password is given to Garrison for it.
4. The app answers at the new domain, and the old address of its page leads there: with a page at both, one of them would call its back end at the other domain, where the browser does not send its sign-in along.

**How it would be built**

- The unit's config says it, in `domains.yaml`: the domain and what it stands for, an app (`shop.home.example`) or a whole unit. For a unit the address rule stays as it is: `freshdry.example` is its `web`, `api.freshdry.example` its `api`, never a path. Only the environment `main`.
- A domain belongs to one unit; one below the installation's own is refused, and so is one another unit has.
- `{{url}}`, `{{host}}` and `{{origins}}` in a stack know the new address, so an app needs no change in its code.
- **Signing in** is the hard part: a browser keeps the sign-in's cookie for one domain and never shows it to another. The door (`control-plane/internal/door`) sends a visitor to its own address at the installation's domain and back with a code that works once, in that browser and at that address alone. It keeps the session itself and asks the login proxy about it at every request, so who leaves Garrison is out there too; the browser has a random name for it, at the new domain. Guests come in by their link there as well.
- **A machine that the internet does not reach** cannot answer at the domain. There the proof goes through DNS: a second record, `_acme-challenge.freshdry.example`, leads to the installation's domain, whose DNS credentials Garrison has already (`TLS_MODE=letsencrypt`). To be tried.
- Tested with Pebble, as `letsencrypt` is, with two domains beside `home.test`: `firstdomain.test` for an app and `seconddomain.test` for a whole unit. Not `.local`: computers look such names up by asking the devices around them (mDNS), not a DNS server.

## Testing them

Each story becomes a browser test in `test/ui/stories.py`, from the fixture `team` (alice, bob and carol, the unit todo with its app, the agents with a real LLM): it types into the app's chats as the person, clicks on the dashboard, and checks what the person sees (the answer, the card, the feed, the app). As the agents use a real model, a test checks what happened (pull requests, merges, the page), never the wording, and retries once with a plainer request. The order to build them in: S2 and S8, S9 and S4 (built: `stories`, `autonomy`), S4's preview and sentry, S5, S1 by the commander, S3.
