"""What only a browser sees of todo's shared lists, looked at while the
agents can still mend it (shared_ready in live.sh): the page's own script,
which no request of curl's runs. alice shares a list with bob and adds a
todo; both open pages show each at once; bob ticks it, without his page being
loaded again; carol joins by the invite link, and
alice's open page shows her; bob is removed, his open page says so, and he is
put back on the list. All that live.py looks at but the app's restart: what is
left out here fails there, where nobody can mend it. Prints a line `MISS what` for each
thing not so, for the agents to read, and `looked` at the end. The whole
scenario is live.py."""

import time

from lib import Person, browser, until, url

APP = url("web.todo").rstrip("/")
TITLE = "main form input[name=title]"
# A name of this look's own: the lists of earlier looks are still in the navs.
LIST = f"Browser check {int(time.time())}"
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
    a.fill("nav input[name=name]", LIST)
    a.click("nav button:has-text('Make')")
    a.wait_for_url("**/?list=*")
    a.wait_for_selector("body[data-live=on]")
    yield "the owner's list page has no form with <input name=\"name\" placeholder=\"Share with: name\"> and a button Share"
    a.fill("main input[name=name][placeholder^='Share']", "bob")
    a.click("main button:has-text('Share')")
    look("alice shares a list with bob by the page's form: her own open page does not show him in #people within 10 s "
         "(does the page's script find and replace #people?)",
         lambda: a.locator("#people li[data-member=bob]").count() == 1)
    if not look("alice shares a list with bob: it does not show in the nav of his open page within 10 s",
                lambda: o.locator("nav a", has_text=LIST).count() > 0):
        return
    yield "bob cannot open the list from his nav"
    o.locator("nav a", has_text=LIST).last.click()
    o.wait_for_url("**/?list=*")
    o.wait_for_selector("body[data-live=on]")
    yield "a list's page has no add form with <input name=\"title\"> and a button in <main>"
    o.fill(TITLE, "Half typ")
    a.fill(TITLE, "Seen")
    a.click("main form:has(input[name=title]) button")
    for who in (alice, bob):
        look(f"alice adds a todo to the shared list by the page's form: {who.name}'s open page does not show it in "
             "#todos within 10 s (does the page's script find and replace #todos?)",
             lambda who=who: who.page.locator("#todos li", has_text="Seen").count() == 1)
    # live.py takes its times from these: they show nowhere on the page.
    named = a.evaluate("Object.keys((window.changes || {}).made || {}).at(-1) || ''")
    if not named:
        print("MISS alice adds a todo by the page's form: window.changes.made on her page holds no change (made[id] is "
              "the time her page sent it, id the X-Change it sent)", flush=True)
    else:
        for who in (alice, bob):
            look(f"alice adds a todo to the shared list by the page's form: window.changes.shown on {who.name}'s open "
                 "page does not get the change's id within 10 s, though the todo shows (shown[id] is the time a page "
                 "showed a change, its own or another's, id the one in the event)",
                 lambda who=who: who.page.evaluate("id => !!((window.changes || {}).shown || {})[id]", named))
    look("bob is typing a todo's title while alice adds one: what he typed is gone from his page (its script should "
         "replace only #todos, #people, the nav's list and the heading)",
         lambda: o.input_value(TITLE) == "Half typ")
    yield "a todo that came onto bob's open page by itself has no <button class=\"tick\"> to click"
    o.evaluate("window.marked = true")
    o.locator("#todos li", has_text="Seen").locator("button.tick").click()
    look("bob ticks a todo that came onto his open page by itself: it is not done (<li class=\"done\">) on alice's open "
         "page within 10 s",
         lambda: "done" in (a.locator("#todos li", has_text="Seen").get_attribute("class") or ""))
    o.wait_for_timeout(1000)
    if not o.evaluate("window.marked === true"):
        print("MISS bob ticks a todo that came onto his open page by itself: his browser loads the whole page again "
              "instead of sending the form in the background (do the forms that the page's script puts in place later "
              "get its submit handler too?)", flush=True)
        o.wait_for_selector("body[data-live=on]")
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
         lambda: a.locator("#people li[data-member=carol]").count() == 1)
    yield "the owner's list page has no <button class=\"del\"> in bob's <li data-member=\"bob\"> that removes him"
    page = o.url
    a.locator("#people li[data-member=bob] button.del").click()
    look("alice removes bob while he has the list open: it is still in the nav of his open page after 10 s",
         lambda: o.locator("nav a", has_text=LIST).count() == 0)
    look("alice removes bob while he has the list open: his open page does not say \"no longer shared with you\" in <main> "
         "within 10 s (when it reads itself again and gets 404, does its script put the answer's whole <main> in place "
         "of its own?)",
         lambda: "no longer shared" in o.locator("main").inner_text())
    yield "bob, removed, opens the list's address: the page does not come up whole, with <body data-live=\"on\">"
    o.goto(page)
    o.wait_for_selector("body[data-live=on]")
    look("bob, removed, opens the list's address: he still sees its todos",
         lambda: o.locator("#todos li", has_text="Seen").count() == 0)
    yield "alice cannot share the list with bob again by the page's form"
    a.fill("main input[name=name][placeholder^='Share']", "bob")
    a.click("main button:has-text('Share')")
    look("alice shares the list with bob again: it does not show in the nav of his open page (the 404 page of the list) "
         "within 10 s",
         lambda: o.locator("nav a", has_text=LIST).count() > 0)


at = "the page does not open in a browser"
try:
    for at in steps():
        pass
except Exception as e:  # noqa: BLE001 - said, for the agents
    print(f"MISS {at}: {str(e).strip().splitlines()[0][:200]}", flush=True)
print("looked", flush=True)
