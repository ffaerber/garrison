"""Two people on one list, live, as each sees it in the browser. alice
makes a list in todo's app and shares it with bob by name; it appears on
bob's open page. What one adds or ticks shows on the other's page at once,
without a reload, and what bob is typing stays. carol joins by the list's
link; alice removes bob, and the list leaves his page. The app is
restarted under them, and both pages come back by themselves and catch up.
How long each change takes from one person's click to the other's screen
is printed, and written to out/changes.json for live.sh, which adds the
app's own times. alice's and bob's browsers are recorded (out/video-*), and
out/side-by-side.png shows both at once. See docs/scenarios.md, "Two people
on one list". Run by test/ui/run.sh live, from test/e2e/scenarios/live.sh,
which restarts the app when asked (out/restart-app).
"""

import base64
import json
import os
import time

from lib import OUT, Person, browser, check, done, section, until, url

APP = url("todo.todo").rstrip("/")
SIZE = (900, 760)
b = browser()
alice = Person(b, "alice", video=True, size=SIZE)
bob = Person(b, "bob", video=True, size=SIZE)
carol = Person(b, "carol", size=SIZE)
timings = {}


def open_todo(who: Person, path: str = "/"):
    """who's page of todo's app at path, signed in, live."""
    p = who.page
    p.goto(APP + path)
    if p.locator("#username").count():
        who.keycloak()
        p.wait_for_url(APP + "/**")
        if path != "/":
            p.goto(APP + path)
    p.wait_for_selector("body[data-live=on]", timeout=30_000)
    return True


def live(who: Person) -> bool:
    return who.page.locator("body[data-live=on]").count() == 1


def make_list(who: Person, name: str) -> int:
    p = who.page
    p.fill("nav input[name=name]", name)
    p.click("nav button:has-text('Make')")
    p.wait_for_url("**/?list=*")
    p.wait_for_selector("body[data-live=on]")
    return int(p.locator("main").get_attribute("data-list"))


def on_nav(who: Person, name: str) -> bool:
    return who.page.locator("nav a", has_text=name).count() > 0


def todo_row(who: Person, title: str):
    return who.page.locator("#todos li", has_text=title)


def add(who: Person, title: str) -> str:
    """who adds title to the list shown; the change's name."""
    p = who.page
    p.fill("main form[action='/todos'] input[name=title]", title)
    p.click("main form[action='/todos'] button")
    todo_row(who, title).wait_for(timeout=10_000)
    return p.evaluate("Object.keys(changes.made).at(-1)")


def follow(change: str, frm: Person, to: Person, title: str, what: str):
    """How long change took from frm's click to to's screen, in ms."""
    made = frm.page.evaluate("id => changes.made[id]", change)
    shown = until(5, lambda: to.page.evaluate("id => changes.shown[id]", change), every=0.05)
    ms = shown - made
    timings[change] = {"what": what, "from": frm.name, "to": to.name, "made": made, "shown": shown, "ms": ms}
    print(f"time  {what}: {frm.name}'s click to {to.name}'s screen, {ms} ms", flush=True)
    return ms


def not_reloaded(who: Person) -> bool:
    """who's page was not loaded again since it was marked."""
    return who.page.evaluate("window.marked === true")


def side_by_side(name: str):
    """One picture of alice's and bob's pages side by side, made in a page
    of its own, as the image has no tool to join pictures."""
    shots = []
    for who in (alice, bob):
        shots.append(base64.b64encode(who.page.screenshot()).decode())
    html = ("<body style='margin:0;display:flex;gap:8px;background:#888'>"
            + "".join(f"<figure style='margin:0'><img src='data:image/png;base64,{s}' style='display:block'>"
                      f"<figcaption style='font:16px sans-serif;color:#fff;padding:4px'>{w}</figcaption></figure>"
                      for s, w in zip(shots, ("alice", "bob")))
            + "</body>")
    page = carol.ctx.new_page()
    page.set_viewport_size({"width": SIZE[0] * 2 + 8, "height": SIZE[1] + 30})
    page.set_content(html)
    page.screenshot(path=f"{OUT}/{name}.png", full_page=True)
    page.close()
    return True


section("alice shares a list with bob")
check("alice opens todo's app", open_todo, alice)
check("bob opens it too, on his own list", open_todo, bob)
bob.page.evaluate("window.marked = true")
groceries = check("alice makes a list, Groceries", make_list, alice, "Groceries")
alice.page.fill("main input[name=name][placeholder^='Share']", "bob")
alice.page.click("main button:has-text('Share')")
check("she shares it with bob, by name", lambda: until(10, lambda: alice.page.locator("#people [data-member=bob]").count() == 1, every=0.2))
check("it appears on bob's open page", lambda: until(5, on_nav, bob, "Groceries", every=0.1))
check("without a reload", not_reloaded, bob)
bob.page.click("nav a:has-text('Groceries')")
check("bob opens it", lambda: until(10, live, bob, every=0.2))
alice.snap("shared-with-bob")

section("what one does, the other sees")
milk = add(alice, "Milk")
check("alice adds Milk: it shows on bob's page", lambda: until(5, lambda: todo_row(bob, "Milk").count() == 1, every=0.05))
check("within 2 s of her click", lambda: follow(milk, alice, bob, "add", "alice adds Milk") < 2000)
bob.page.evaluate("window.marked = true")
todo_row(bob, "Milk").locator("button.tick").click()
check("bob ticks it: it is done on alice's page", lambda: until(5, lambda: "done" in (todo_row(alice, "Milk").get_attribute("class") or ""), every=0.05))
tick = bob.page.evaluate("Object.keys(changes.made).at(-1)")
check("within 2 s of his click", lambda: follow(tick, bob, alice, "tick", "bob ticks Milk") < 2000)
bob.page.fill("main form[action='/todos'] input[name=title]", "Bre")
eggs = add(alice, "Eggs")
check("alice adds Eggs while bob types", lambda: until(5, lambda: todo_row(bob, "Eggs").count() == 1, every=0.05))
follow(eggs, alice, bob, "add", "alice adds Eggs")
check("what bob was typing stays", lambda: bob.page.input_value("main form[action='/todos'] input[name=title]") == "Bre")
check("and his page was not reloaded", not_reloaded, bob)
bob.page.fill("main form[action='/todos'] input[name=title]", "Bread")
bob.page.click("main form[action='/todos'] button")
check("bob adds Bread: alice sees it, by bob", lambda: until(5, lambda: "bob" in todo_row(alice, "Bread").inner_text(), every=0.05))
bread = bob.page.evaluate("Object.keys(changes.made).at(-1)")
follow(bread, bob, alice, "add", "bob adds Bread")
check("both pages side by side", side_by_side, "side-by-side")

section("carol joins by the link")
link = alice.page.locator("[data-invite]").inner_text().strip()
check("alice's page has the list's link", lambda: link.startswith(APP + "/join/"))
carol.page.goto(link)
if carol.page.locator("#username").count():
    carol.keycloak()
check("carol opens it and is on the list", lambda: until(20, lambda: todo_row(carol, "Milk").count() == 1, every=0.5))
check("alice sees her among the people, at once", lambda: until(5, lambda: alice.page.locator("#people [data-member=carol]").count() == 1, every=0.1))

section("alice removes bob")
alice.page.locator("#people [data-member=bob] button.del").click()
check("the list leaves bob's page", lambda: until(5, lambda: not on_nav(bob, "Groceries"), every=0.1))
check("which says it is no longer shared with him", lambda: until(5, lambda: "no longer shared" in bob.page.locator("main").inner_text(), every=0.1))
bob.snap("removed")
open_todo(bob, f"/?list={groceries}")
check("he cannot open it again", lambda: todo_row(bob, "Milk").count() == 0)
alice.page.fill("main input[name=name][placeholder^='Share']", "bob")
alice.page.click("main button:has-text('Share')")
check("alice shares it with him again", lambda: until(5, lambda: on_nav(bob, "Groceries"), every=0.1))
bob.page.click("nav a:has-text('Groceries')")
until(10, live, bob, every=0.2)

section("the app restarts under them")
open(f"{OUT}/restart-app", "w").close()
check("both pages see the stream break", lambda: until(90, lambda: not live(alice) and not live(bob), every=0.2))
check("and come back by themselves", lambda: until(180, lambda: live(alice) and live(bob), every=0.5))
butter = add(alice, "Butter")
check("alice adds Butter: bob sees it", lambda: until(5, lambda: todo_row(bob, "Butter").count() == 1, every=0.05))
follow(butter, alice, bob, "add", "alice adds Butter, after the restart")
alice.snap("after-restart")

with open(f"{OUT}/changes.json", "w") as f:
    json.dump(timings, f, indent=2)
for who in (alice, bob, carol):
    who.ctx.close()  # writes the videos
done()
