"""alice sends an app to friends by a link, in the browser (docs/stories.md,
S11). Run by test/ui/run.sh share, from test/e2e/scenarios/share.sh, which
deploys the app game of todo first.

She opens the page an agent would link her to, reads who can open the app
then, makes the link and copies it. Two friends open it, each in a browser
of their own, without an account: both are in, as two guests. She takes the
link back, and the page says so to them.

First she opens every page of the app: as a root admin she is shown the
platform too, which nobody else is.
"""

import re

from lib import Person, browser, check, done, section, until, url

GAME = url("game.todo")
b = browser()
alice, ben, eve = Person(b, "alice"), Person(b, "ben"), Person(b, "eve")


def make_link() -> str:
    p = alice.app("/apps?share=todo/game")
    panel = p.locator("[data-app='todo/game/main'] [data-testid=share]")
    panel.wait_for(timeout=30_000)
    assert "without an account" in panel.inner_text(), panel.inner_text()
    panel.get_by_test_id("make-link").click()
    code = panel.locator("[data-testid=made] code")
    code.wait_for(timeout=30_000)
    alice.snap("share")
    return code.inner_text().strip()


def guest(who: Person, link: str) -> str:
    """who opens link; the id the app knows them by."""
    who.page.goto(link)
    who.snap("opened the link")
    assert who.page.url == GAME, who.page.url
    return re.search(r"X-Auth-Request-Preferred-Username: (guest-[0-9a-f]+)", who.page.inner_text("body")).group(1)


def take_back() -> bool:
    p = alice.app("/apps?share=todo/game")
    p.locator("[data-app='todo/game/main'] [data-link] button").first.click()
    p.wait_for_selector("[data-testid=notice]")
    return "no longer works" in p.locator("[data-testid=notice]").inner_text()


def told(who: Person) -> bool:
    who.page.goto(GAME)
    return "does not work any more" in who.page.inner_text("body")


def opens(path: str, text: str) -> bool:
    """The page at path is there for alice, with what it loads: text is on it."""
    p = alice.app(path)
    p.wait_for_function("""text => { const t = document.querySelector('main').innerText.toLowerCase();
        return t.includes(text) && !t.includes('loading…') }""", arg=text.lower(), timeout=30_000)
    return p.locator("[data-testid=error]").count() == 0


section("every page of the app, for a root admin")
for path, text in (("/", "todo"), ("/inbox", "Inbox"), ("/units", "todo"), ("/u/todo", "todo"), ("/agents", "Agents"), ("/apps", "grafana"),
                   ("/storage", "Storage"), ("/people", "alice"), ("/secrets", "Secrets"), ("/models", "Models")):
    check(f"{path} opens", opens, path, text)
section("a link for friends")
link = check("alice makes a link on the app's page", make_link)
first = check("ben opens it without an account", guest, ben, link)
second = check("eve too", guest, eve, link)
check("they are two guests", lambda: first != second)
check("ben is the same guest when they come back", lambda: guest(ben, GAME) == first)
section("taken back")
check("alice takes it back", take_back)
check("ben's page says that the link ended", lambda: until(30, told, ben))
ben.snap("the link ended")
done()
