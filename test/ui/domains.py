"""alice gives todo a domain of its own, in the browser (docs/stories.md,
S13). Run by test/ui/run.sh domains, from test/e2e/scenarios/domains.sh, in
two parts (UI_PART): ask, where firstdomain.test waits for its record and she
asks for seconddomain.test for the whole unit; after, where both are in use.
"""

import os

from lib import Person, browser, check, done, section, url

b = browser(domains=("firstdomain.test", "seconddomain.test"))
alice = Person(b, "alice")


def entry(domain: str):
    p = alice.app("/apps?domains=todo")
    e = p.locator(f"[data-domains=todo] [data-domain='{domain}']")
    e.wait_for(timeout=30_000)
    return e


def records() -> bool:
    e = entry("firstdomain.test")
    alice.snap("the records to set")
    said = e.inner_text().lower()  # the style shows a state in capitals
    return "waiting for its records" in said and "echo.firstdomain.test" in e.locator("[data-testid=domain-records]").inner_text()


def ask(domain: str, answer: str) -> str:
    """alice types domain for the whole unit; what the page then says."""
    p = alice.app("/apps?domains=todo")
    form = p.locator("[data-domains=todo] [data-testid=domain-form]")
    form.wait_for(timeout=30_000)
    form.locator("input[name=domain]").fill(domain)
    form.locator("button").click()
    said = p.locator(f"[data-domains=todo] [data-testid={answer}]")
    said.wait_for(timeout=30_000)
    alice.snap(f"asked for {domain}")
    return said.inner_text()


def change_opens() -> bool:
    p = alice.page
    p.locator("[data-testid=domain-change] a").click()
    p.wait_for_function("() => document.querySelector('main').innerText.includes('seconddomain.test')", timeout=30_000)
    return "/c/todo/config/" in p.url


def in_use(domain: str) -> bool:
    e = entry(domain)
    alice.snap(f"{domain} in use")
    return e.locator("[data-testid=domain-state]").inner_text().strip().lower() == "in use"


def opens(address: str, lands: str, form: bool) -> bool:
    """alice opens address and is in at lands; form: Keycloak asks her once."""
    p = alice.page
    p.goto(address)
    if p.locator("#username").count():
        assert form, "asked to sign in again"
        alice.keycloak()
    p.wait_for_url(lands + "**", timeout=60_000)
    alice.snap(f"at {lands}")
    return True


if os.environ.get("UI_PART") == "ask":
    section("a domain, asked for on the app's page")
    check("the page lists the records firstdomain.test needs", records)
    check("a name that is no domain is refused, in words", lambda: "is not a domain" in ask("my shop", "domain-error"))
    check("she asks for seconddomain.test for the whole unit", lambda: "Proposed" in ask("seconddomain.test", "domain-change"))
    check("and is led to the change", change_opens)
else:
    section("both in use")
    check("firstdomain.test is in use", in_use, "firstdomain.test")
    check("seconddomain.test too", in_use, "seconddomain.test")
    check("signed in to Garrison, she opens game at its domain without a form", opens, "https://firstdomain.test/", "https://firstdomain.test/", False)
    check("the app knows her", lambda: "X-Auth-Request-Preferred-Username: alice" in alice.page.inner_text("body"))
    check("the old address leads there", opens, url("game.todo"), "https://firstdomain.test/", False)
    check("todo's page answers at the unit's domain", opens, "https://seconddomain.test/", "https://seconddomain.test/", False)
done()
