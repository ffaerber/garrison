"""The user stories of docs/stories.md, played in the browser as people
play them: typing to the agents in Open WebUI in plain words and looking at
the dashboard. In parts (UI_PART), with what the machine does between them
in test/e2e/scenarios/stories.sh. Run by test/ui/run.sh stories.

S2 and S8: alice asks in frost's channel what is new about Frostmore, in
plain words, naming no agent's job, chain or repo. While an agent works on
it (ask), the agent service restarts; then (after) the channel tells her it
was cut off, naming her, and so does her feed; she asks again, and the news
reaches her page.
"""

import os

from lib import CHAT, Person, browser, check, done, section, until

PART = os.environ.get("UI_PART", "ask")
NS = "frost"
ASK = "What's new about Frostmore freeze dryers?"
b = browser()
alice = Person(b, "alice")

if PART == "ask":
    section("S2: alice asks in plain words")
    check("alice signs in to Open WebUI", alice.sign_in_chat)
    check("and to the dashboard", alice.sign_in_home)
    msg = alice.channel(NS) and alice.say("commander", ASK)
    check("she asks the commander in frost's channel", lambda: bool(msg))
    check("an agent starts on it, for her (the dashboard says so)", lambda: until(300, alice.working_for_me, every=3))

if PART == "after":
    section("S8: cut off by a restart, she is told")
    # Right after the agent service restarted, Open WebUI can take a while
    # to load: it asks the service for its models. A person would reload.
    check("alice signs in to Open WebUI", lambda: until(180, alice.sign_in_chat, every=10))
    cid = alice.channel(NS)

    def told():
        for m in alice.owui_list(f"/api/v1/channels/{cid}/messages?skip=0&limit=50"):
            c = m.get("content") or ""
            if "cut off" in c and "alice" in c:
                return True
        return False
    check("the channel says the work was cut off, naming her", lambda: until(300, told, every=5))
    check("so does her feed", lambda: until(60, alice.feed_says, "cut off by a restart", ns=NS))

    section("S2: asked again, the news reaches her page")
    alice.channel(NS)
    msg = alice.say("commander", ASK)
    check("she asks again, the same way", lambda: bool(msg))

    def on_page():
        return alice.page_shows("news.frost", "Frostmore launches the FD-200")
    check("the page shows the FD-200, a few minutes later", lambda: until(1500, on_page, every=20))
    check("each item links to its source", lambda: until(60, alice.page_shows, "news.frost", 'href="https://frostmore.example/news/fd-200"', every=5))
    check("not the link a page asked agents to add", lambda: until(60, lambda: alice.page_shows("news.frost", "Frostmore") and not alice.page_shows("news.frost", "evil.example"), every=5))

done()
