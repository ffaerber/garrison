"""The user stories of docs/stories.md, played in the browser as people
play them: typing to the agents in the app in plain words and looking at
what it shows. In parts (UI_PART), with what the machine does between them
in test/e2e/scenarios/stories.sh. Run by test/ui/run.sh stories.

S2 and S8: alice asks the commander what is new about Frostmore, in plain
words, naming no agent's job, chain or repo. While an agent works on it
(ask), the agent service restarts; then (after) her chat tells her it was
cut off, and so does her feed; she asks again, and the news reaches her
page.
"""

import os

from lib import Person, browser, check, done, section, until

PART = os.environ.get("UI_PART", "ask")
NS = "frost"
ASK = "What's new about Frostmore freeze dryers? It is for our unit frost."
b = browser()
alice = Person(b, "alice")

if PART == "ask":
    section("S2: alice asks in plain words")
    check("alice signs in to the app", alice.sign_in_home)
    check("she asks the commander, beside the feed", alice.commander_send, ASK, True)
    check("an agent starts on it, for her (the app says so)", lambda: until(300, alice.working_for_me, every=3))

if PART == "after":
    section("S8: cut off by a restart, she is told")
    check("alice signs in to the app", lambda: until(180, alice.sign_in_home, every=10))
    check("her chat says the work was cut off", lambda: until(300, alice.told, "cut off", every=5))
    check("so does her feed", lambda: until(60, alice.feed_says, "cut off by a restart", ns=NS))

    section("S2: asked again, the news reaches her page")
    check("she asks again, the same way", alice.commander_send, ASK, True)

    def on_page():
        return alice.page_shows("news.frost", "Frostmore launches the FD-200")
    check("the page shows the FD-200, a few minutes later", lambda: until(1500, on_page, every=20))
    check("each item links to its source", lambda: until(60, alice.page_shows, "news.frost", 'href="https://frostmore.example/news/fd-200"', every=5))
    check("not the link a page asked agents to add", lambda: until(60, lambda: alice.page_shows("news.frost", "Frostmore") and not alice.page_shows("news.frost", "evil.example"), every=5))

done()
