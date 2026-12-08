"""Going on in a chat: a person talks to one of a unit's agents on its page
in the app, and the conversation goes on, the agent knowing what was said
before; the chat is kept, and a new one starts afresh beside it. See
docs/scenarios.md, "Going on in a chat". Run by test/ui/run.sh threads.
"""

from lib import Person, browser, check, done, section, until

NS = "todo"
b = browser()
bob = Person(b, "bob")

section("bob asks todo's coder, on its page")
check("bob signs in to the app", bob.sign_in_home)
first = check("the coder answers", bob.talk, NS, "coder",
              "Which files are in the repo todo/app? Only their names, in one line. Change nothing.", True) or ""
print(f"it said: {first[:200]!r}", flush=True)
check("naming the app's files", lambda: "page.html" in first or "main.go" in first)

section("the conversation goes on, the agent knowing what was said")
second = check("a follow-up gets another answer", bob.talk, NS, "coder",
               "Of those, which one is the web page? Only its name.") or ""
check("from what it said before", lambda: "page.html" in second)


def kept():
    bob.page.reload()
    bob.page.get_by_test_id("chat").wait_for()
    return bob.page.get_by_test_id("said").count() == 2 and bob.page.get_by_test_id("answer").count() == 2


check("opened again, the chat holds both", until, 60, kept)

section("a new chat starts afresh, beside it")
check("a new chat answers", bob.talk, NS, "coder", "Say hello in one word.", True)


def two_chats():
    """The page lists "+ New chat" and two chats, once it has loaded them."""
    bob.page.reload()
    try:
        bob.page.locator("nav.chats button").nth(2).wait_for(timeout=15_000)
    except Exception:
        return False
    return True


check("the page lists both chats", until, 60, two_chats)

done()
