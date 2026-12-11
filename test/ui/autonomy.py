"""The human in the loop, played in the browser (docs/stories.md, S9 and
S4): a new unit builds itself, then its people approve. Run by
test/ui/run.sh autonomy, from test/e2e/scenarios/autonomy.sh, which makes
the unit deals for alice first.

S9: in deals, new and so with the human in the loop off, alice asks the
operator for a page; it makes it and merges it itself, and nothing waits
in her inbox. Asked to add bob and carol, it leaves members.yaml open for
her: she merges it in the app. She turns the human in the loop on, on the
unit's page; bob, a member, has no switch. S4: bob asks the coder to make
the page SEO friendly; the change waits for alice, who reads its lines and
approves and merges it in the app, and the live page has its description. S9 again: alice
turns it off, which is a change carol approves and merges in the app,
while alice's app shows it live. Everything is in the app at
app.<domain>, the front end on the API; the bare domain sends people
there.
"""

import re

from lib import APP, Person, _steady, browser, check, done, gitea, pulls, raw, section, until, url

NS = "deals"
b = browser()
alice, bob, carol = Person(b, "alice"), Person(b, "bob"), Person(b, "carol")


def soon(found, seconds=60):
    """found(), waited for up to seconds; None if it never comes."""
    try:
        return until(seconds, found, every=5)
    except AssertionError:
        return None


def retry(person, agent, ask, again, found, seconds=900):
    """Asks an agent in the app: the operator through the commander, beside
    every page, which hands it the work; another on NS's page. If found()
    has nothing within a few minutes of its answer, asks again more
    plainly, as a person would."""
    def say(text, new):
        if agent == "operator":
            return person.commander(text, new, seconds)
        return person.talk(NS, agent, text, new, seconds)
    answer = say(ask, True)
    out = soon(found, 180)
    if not out:
        print(f"retry {agent} did not do it; it said: {answer[:300]!r}", flush=True)
        say(again, False)
        out = soon(found, 180)
    return out


def unit_page(person):
    """The unit's page in the app, as person sees it."""
    p = person.app(f"/u/{NS}")
    p.wait_for_selector("[data-testid=loop]", timeout=30_000)
    return p


def loop_says(person, state):
    """The unit's page says the human in the loop is state (On or Off)."""
    return f": {state.lower()}." in unit_page(person).locator("[data-testid=loop]").inner_text().lower()


def switch(person):
    """The switch's button on the unit's page, if person has one."""
    return unit_page(person).locator("[data-testid=loop] button")


def decide():
    return re.search(r"^decide:\s*(\w+)", raw(NS, "config", "autonomy.yaml") or "", re.M).group(1)


def stacks_on_main():
    return [f["name"][:-5] for f in gitea(f"/repos/{NS}/config/contents/stacks?ref=main") or []
            if isinstance(f, dict) and f["name"].endswith(".yaml")]


def merged_prs(repo):
    """The merged pull requests of repo, each read on its own: Gitea's list
    leaves out who merged them."""
    return [x for x in (gitea(f"/repos/{NS}/{repo}/pulls/{p['number']}") for p in pulls(NS, repo, "closed"))
            if x.get("merged")]


def waits_for(person, repo, n):
    """The change repo#n is in person's inbox in the app."""
    p = person.app("/inbox")
    try:
        p.locator(f"[data-change='{NS}/{repo}#{n}']").wait_for(timeout=10_000)
    except Exception:
        return False
    return True


def in_inbox(person, repo, n):
    """The change repo#n is in person's inbox, and the header counts it."""
    if not waits_for(person, repo, n):
        return False
    badge = person.page.locator("[data-testid=inbox-count]")
    return badge.is_visible() and int(badge.inner_text().rstrip("+")) >= 1


def nothing_waits(person):
    p = person.app("/inbox")
    p.wait_for_selector("[data-testid=inbox-empty], [data-testid=unread], [data-testid=changes], [data-testid=questions], [data-testid=broken]", timeout=30_000)
    return p.locator(f"[data-change^='{NS}/']").count() == 0


def act(person, repo, n, action):
    """Opens repo#n in the app and acts on it until it is merged: Gitea
    may answer "try again later" right after an approval."""
    title = gitea(f"/repos/{NS}/{repo}/pulls/{n}")["title"]
    for _ in range(3):
        said = person.act_in_app(title, action)
        print(f"info  the app says: {said[:200]!r}", flush=True)
        if soon(lambda: gitea(f"/repos/{NS}/{repo}/pulls/{n}").get("merged"), 60):
            return True
        action = "merge" if action == "approve_merge" else action
    return False


section("S9: a new unit builds itself")
check("alice signs in to the app", alice.sign_in_home)
check("deals' page says the human in the loop is off", until, 60, loop_says, alice, "Off")
check("alice, its admin, may turn it on", lambda: "Turn on" in switch(alice).inner_text())
alice.snap("deals: the human in the loop is off")


def stack_merged():
    s = stacks_on_main()
    return s[0] if s else None


stack = check("alice asks for a page; the operator makes it and merges its stack itself", retry, alice, "operator",
              f"Build me a small page in the unit {NS} that lists Frostmore freeze dryer deals. Use the template news; "
              "name it page. You have everything you need; do not ask back.",
              f"Please do it now: create_repo page in {NS} with template news if it is missing, then propose "
              f"stacks/page.yaml in {NS}/config with propose_change, as the README of {NS}/page says, and merge it "
              "with merge_change once its checks pass: the human in the loop is off here.",
              stack_merged)
stack = stack or "page"
check("merged by the agents, not by alice",
      lambda: any(p["merged_by"]["login"] != "alice" for p in merged_prs("config")))
check("nothing of deals waits in alice's inbox", until, 30, nothing_waits, alice)
host = f"{stack}.{NS}"


def answers(person):
    r = person.page.goto(url(host))
    return r is not None and r.ok and "404 page not found" not in person.page.content()


check(f"the page answers at {host}", until, 1200, answers, alice, every=15)
alice.snap("the page, built by itself")

section("S9: members wait for a person, even with the human in the loop off")


def members_pr():
    return next((p["number"] for p in pulls(NS, "config")
                 if "members.yaml" in [f["filename"] for f in gitea(f"/repos/{NS}/config/pulls/{p['number']}/files") or []]),
                None)


mpr = check("alice asks for bob and carol; the operator proposes members.yaml", retry, alice, "operator",
            f"Add bob to the unit {NS} as a member, and carol as an admin.",
            f"Please do it now: propose members.yaml in {NS}/config with propose_change, keeping alice as admin, "
            "adding carol as an admin and bob as a member.",
            members_pr)
check("and leaves it open for a person", lambda: not gitea(f"/repos/{NS}/config/pulls/{mpr or 0}").get("merged"))
check("it waits for alice", until, 60, waits_for, alice, "config", mpr or 0)
check("and in her inbox, counted in the header", until, 60, in_inbox, alice, "config", mpr or 0)
alice.snap("the inbox: a member's change waits for alice")
check("alice merges it in the app (the unit's only person, she needs no other approval)",
      act, alice, "config", mpr or 0, "merge")
check("bob and carol are in deals", until, 60,
      lambda: all(n in (raw(NS, "config", "members.yaml") or "") for n in ("bob", "carol")))

section("S9: alice turns the human in the loop on")


def turn(person, label):
    b = switch(person)
    b.click()
    # Turning it on shows at once; turning it off opens its change.
    person.page.wait_for_selector("[data-testid=notice], [data-testid=error], .actions", timeout=30_000)
    person.snap(f"{label} the human in the loop")
    return True


check("she clicks Turn on, on deals' page", turn, alice, "Turn on")
check("at once: the page says it is on", until, 30, loop_says, alice, "On")
check("and autonomy.yaml says people decide", until, 30, lambda: decide() == "people")
check("bob signs in to the app", bob.sign_in_home)
check("bob, a member, sees it on, without a switch", until, 120,
      lambda: loop_says(bob, "On") and switch(bob).count() == 0)
check("carol signs in to the app", carol.sign_in_home)
check("carol, an admin, may turn it off", until, 60, lambda: "Turn off" in switch(carol).inner_text())

section("S4: bob's change waits for an admin, who merges it in the app")
check("bob signs in to the app", bob.sign_in_home)
check("he may talk to deals' agents", until, 120, bob.may_talk_in, NS, every=5)


def seo_pr():
    return next((p["number"] for p in pulls(NS, stack) if p["user"]["login"] == "bob"), None)


spr = check("bob asks the coder to make the page SEO friendly; it proposes the change, as bob", retry, bob, "coder",
            "Make our page SEO friendly: give page.html a meta description saying it lists Frostmore freeze dryer deals.",
            f"Please do it now: in {NS}/{stack}, add <meta name=\"description\" content=\"Frostmore freeze dryer deals\"> "
            "to the head of page.html, with propose_patch.",
            seo_pr)
check("it is not merged: the human in the loop is on", lambda: not gitea(f"/repos/{NS}/{stack}/pulls/{spr or 0}").get("merged"))
check("it waits in alice's inbox", until, 120, waits_for, alice, stack, spr or 0)
check("alice reads its lines in the app: the description is added", until, 60,
      lambda: any('name="description"' in line for line in alice.change_lines(NS, stack, spr or 0)), every=10)
check("alice approves and merges it in the app", act, alice, stack, spr or 0, "approve_merge")
check("merged by alice",
      lambda: gitea(f"/repos/{NS}/{stack}/pulls/{spr or 0}")["merged_by"]["login"] == "alice")
check("the live page has its description, once deployed", until, 1500,
      lambda: alice.page_shows(host, 'name="description"'), every=20)
alice.snap("the page with its description")

section("S9: turning it off is a change another admin approves")
check("alice clicks Turn off", turn, alice, "Turn off")


def off_pr():
    return next((p["number"] for p in pulls(NS, "config") if "Human in the loop off" in p["title"]), None)


opr = check("a change to turn it off is proposed", until, 30, off_pr)
check("alice is shown its card", lambda: alice.page.url.endswith(f"/c/{NS}/config/{opr or 0}"))
check("it is still on meanwhile", lambda: decide() == "people")
check("it waits in carol's inbox", until, 60, waits_for, carol, "config", opr or 0)

# carol acts in the app at app.<domain>, the front end on the API, while
# alice watches its feed: it shows what happens without reloading.
watch = alice.ctx.new_page()
watch.goto = _steady(watch.goto)


def app_live(page):
    """The app names its person and follows the live feed."""
    page.goto(f"{APP}/")
    page.locator("[data-testid=who]").wait_for(timeout=30000)
    page.locator(".live:not(.off)").wait_for(timeout=30000)
    return True


def app_inbox_has(person, repo, n):
    """The change is in person's inbox in the app, and its header counts it."""
    p = person.page
    p.goto(f"{APP}/inbox")
    p.locator(f"[data-change='{NS}/{repo}#{n}']").wait_for(timeout=20000)
    return p.locator("[data-testid=inbox-count]").is_visible()


def app_merges(person, repo, n):
    """person opens the change from the inbox and clicks its first button,
    Approve and merge; the app says they merged it. Right after an approval
    Gitea may ask to try again: then the button is Merge."""
    p = person.page
    p.locator(f"[data-change='{NS}/{repo}#{n}'] a.title").click()
    p.locator(".actions button").first.wait_for(timeout=20000)
    person.snap("the change in the app")
    for _ in range(3):
        p.locator(".actions button").first.click()
        try:
            p.locator("[data-testid=notice]").filter(has_text="You merged it").wait_for(timeout=60000)
            return True
        except Exception:
            print(f"info  the app says: {p.locator('[data-testid=error]').all_inner_texts()!r}", flush=True)
    return False


check("alice's app follows the feed live", app_live, watch)
# alice also has the change open in the app: the live feed's merge is its
# own, so it reads itself again.
alice_change = alice.ctx.new_page()
alice_change.goto = _steady(alice_change.goto)


def app_change_open(page, repo, n):
    page.goto(f"{APP}/c/{NS}/{repo}/{n}")
    page.locator(".panel.head").wait_for(timeout=30000)
    page.locator(".live:not(.off)").wait_for(timeout=30000)
    return page.locator(".status.ok", has_text="merged").count() == 0


check("alice opens the change in the app, not merged yet", app_change_open, alice_change, "config", opr or 0)
check("the change is in carol's inbox in the app, counted in its header", until, 60, app_inbox_has, carol, "config", opr or 0)
check("carol approves and merges it in the app", app_merges, carol, "config", opr or 0)
check("merged by carol", lambda: gitea(f"/repos/{NS}/config/pulls/{opr or 0}")["merged_by"]["login"] == "carol")
check("alice's app shows it at once, without reloading", until, 30,
      lambda: watch.locator("[data-testid=feed] li", has_text=f"carol merged {NS}/config#{opr or 0} in the app").count() > 0)
check("and her open change says merged, without reloading", until, 30,
      lambda: alice_change.locator(".status.ok", has_text="merged").count() > 0)
alice.page = watch
alice.snap("the app's feed, live")
check("the human in the loop is off again", until, 60, lambda: decide() == "agents" and loop_says(alice, "Off"))

done()
