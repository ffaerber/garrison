"""What only a browser sees of todo's shared lists, looked at while the
agents can still mend it (shared_ready in live.sh): the page's own script,
which no request of curl's runs. alice shares a list with bob and adds a
todo; both open pages show each at once; carol joins by the invite link, and
alice's open page shows her. Prints a line `MISS what` for each
thing not so, for the agents to read, and `looked` at the end. The whole
scenario is live.py."""

from lib import Person, browser, until, url

APP = url("todo.todo").rstrip("/")
TITLE = "main form input[name=title]"
b = browser()
alice, bob, carol = Person(b, "alice"), Person(b, "bob"), Person(b, "carol")


def open_todo(who: Person):
    p = who.page
    p.goto(APP + "/")
    if p.locator("#username").count():
        who.keycloak()
        p.wait_for_url(APP + "/**")
    p.wait_for_selector("body[data-live=on]", timeout=30_000)


def look(miss: str, fn) -> bool:
    try:
        until(10, fn, every=0.2)
        return True
    except AssertionError:
        print("MISS " + miss, flush=True)
        return False


def steps():
    """The steps, each with what is wrong if it breaks off there."""
    a, o = alice.page, bob.page
    a.set_default_timeout(15_000)
    o.set_default_timeout(15_000)
    yield "the page at / does not come up with <body data-live=\"on\"> in a browser"
    open_todo(alice)
    open_todo(bob)
    yield "the nav's form \"Make\" does not go to the new list's page, /?list=ID, live"
    a.fill("nav input[name=name]", "Browser check")
    a.click("nav button:has-text('Make')")
    a.wait_for_url("**/?list=*")
    a.wait_for_selector("body[data-live=on]")
    yield "the owner's list page has no form with <input name=\"name\" placeholder=\"Share with: name\"> and a button Share"
    a.fill("main input[name=name][placeholder^='Share']", "bob")
    a.click("main button:has-text('Share')")
    look("alice shares a list with bob by the page's form: her own open page does not show him in #people within 10 s "
         "(does the page's script find and replace #people?)",
         lambda: a.locator("#people [data-member=bob]").count() == 1)
    if not look("alice shares a list with bob: it does not show in the nav of his open page within 10 s",
                lambda: o.locator("nav a", has_text="Browser check").count() > 0):
        return
    yield "bob cannot open the list from his nav"
    o.locator("nav a", has_text="Browser check").last.click()
    o.wait_for_url("**/?list=*")
    o.wait_for_selector("body[data-live=on]")
    yield "a list's page has no add form with <input name=\"title\"> and a button in <main>"
    a.fill(TITLE, "Seen")
    a.click("main form:has(input[name=title]) button")
    for who in (alice, bob):
        look(f"alice adds a todo to the shared list by the page's form: {who.name}'s open page does not show it in "
             "#todos within 10 s (does the page's script find and replace #todos?)",
             lambda who=who: who.page.locator("#todos li", has_text="Seen").count() == 1)
    yield "the owner's list page has no invite link in <code data-invite>"
    link = a.locator("[data-invite]").inner_text().strip()
    yield "carol cannot open the invite link /join/CODE and see the list"
    c = carol.page
    c.set_default_timeout(15_000)
    c.goto(link)
    if c.locator("#username").count():
        carol.keycloak()
    c.locator("#todos li", has_text="Seen").wait_for()
    look("carol joins by the invite link: alice's open page does not show her in #people within 10 s (does joining by "
         "/join/CODE tell everyone on the list, event: change with {\"lists\": true}, as sharing by name does?)",
         lambda: a.locator("#people [data-member=carol]").count() == 1)


at = "the page does not open in a browser"
try:
    for at in steps():
        pass
except Exception as e:  # noqa: BLE001 - said, for the agents
    print(f"MISS {at}: {str(e).strip().splitlines()[0][:200]}", flush=True)
print("looked", flush=True)
