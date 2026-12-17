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

## Testing them

Each story becomes a browser test in `test/ui/stories.py`, from the fixture `team` (alice, bob and carol, the unit todo with its app, the agents with a real LLM): it types into the app's chats as the person, clicks on the dashboard, and checks what the person sees (the answer, the card, the feed, the app). As the agents use a real model, a test checks what happened (pull requests, merges, the page), never the wording, and retries once with a plainer request. The order to build them in: S2 and S8, S9 and S4 (built: `stories`, `autonomy`), S4's preview and sentry, S5, S1 by the commander, S3.
