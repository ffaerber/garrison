"""An update of the machine's own system, asked for in the app
(test/vm/talos-update.sh, on Talos): alice, a root admin, sees on the Storage
page what the machine runs and proposes the version MACHINE_TO; owner, the
other root admin, approves and merges it; bob sees nothing of it. With UI_PART=after, how it went.
"""

import os
import re

from lib import Person, browser, change, check, done, until

TO, PART = os.environ["MACHINE_TO"], os.environ.get("UI_PART", "")
b = browser()
alice = Person(b, "alice")


def offered():
    p = alice.app("/storage")
    p.locator("[data-testid=machine-version]").wait_for(timeout=60_000)
    alice.snap("the machine and its versions")
    return TO in p.locator("[data-testid=machine-version] option").evaluate_all("os => os.map(o => o.value)")


def proposed():
    p = alice.page
    p.locator("[data-testid=machine-version]").select_option(TO)
    p.locator("[data-testid=machine-ask]").click()
    p.wait_for_url(re.compile(r"/c/garrison/config/\d+$"), timeout=60_000)
    p.locator(".actions button").first.wait_for(timeout=60_000)
    alice.snap("the change that asks for it")
    return "talos: " + TO in "\n".join(alice.change_lines("garrison", "config", int(p.url.rsplit("/", 1)[1])))


def merged():
    """The other root admin approves it: nobody approves their own change."""
    n = int(alice.page.url.rsplit("/", 1)[1])
    assert not alice.merge("garrison", "config", n, seconds=1), "alice merged it alone, though there is another root admin"
    owner = Person(b, "owner", os.environ["OWNER_PASSWORD"])
    owner.first_visit()
    owner.act_on("garrison", "config", n, "approve_merge")
    return until(90, lambda: change("garrison", "config", n).get("state") == "merged")


def goes_on():
    p = alice.app("/storage")
    p.locator("[data-testid=machine-update] .status.running").wait_for(timeout=120_000)
    alice.snap("the update goes on")
    return True


def went():
    p = alice.app("/storage")
    text = p.locator("[data-testid=machine-update]").inner_text(timeout=60_000)
    alice.snap("how the update went")
    return f"Talos {TO} was installed" in text and TO in p.locator("[data-testid=machine-system]").inner_text()


def not_bobs():
    bob = Person(b, "bob")
    bob.first_visit()
    p = bob.app("/storage")
    p.get_by_text("Where is what").wait_for(timeout=60_000)
    return p.locator("[data-testid=machine]").count() == 0


if PART == "after":
    check("the Storage page says that the machine runs the new version", went)
else:
    check("alice signs in", alice.first_visit)
    check(f"alice is offered Talos {TO} on the Storage page", offered)
    check("bob, no root admin, sees nothing of it", not_bobs)
    check("she proposes it: a change of garrison/config", proposed)
    check("the other root admin approves and merges it, she alone could not", merged)
    check("the page says that it goes on", goes_on)
done()
