"""The UI scenarios: everything a person does, clicked and typed in the
app (its chats with the agents too, the changes they approve and merge),
from the unit todo to its todo app deployed, a screenshot and a question a
routine asks. What people do with git itself, push a commit or a branch,
goes to the Git server as them. See docs/scenarios.md, "In the browser".
Run by test/ui/run.sh ui.
"""

import os
import time
import urllib.error
import urllib.request
from datetime import datetime, timedelta
from zoneinfo import ZoneInfo

import lib
from lib import (APP, DOMAIN, Person, approval, browser, change, change_files, check, done, git, git_fetch_works, newest_change,
                 open_change, push, raw, section, until)

# The app is todo's, which its agents write as alice asks
# (test/apps/todo.md): the repo REPO, deployed as the stack STACK of the
# unit, at https://STACK.<unit>.<domain> (HOST). Garrison has no example app.
NS = os.environ.get("UI_UNIT", "todo")
REPO, STACK = os.environ.get("UI_REPO", "app"), os.environ.get("UI_STACK", "todo")
HOST = f"{STACK}.{NS}"  # the app's name below the domain: <stack>.<unit>
HEADING = "<h1>Todo</h1>"
GREEN = "rgb(46, 125, 50)"  # #2e7d32
GREY = "rgb(246, 247, 249)"  # #f6f7f9, the --bg alice asks for
# What alice asks for, but the branch dev, which she makes herself below.
BRIEF = open("/apps/todo.md").read().replace("; and the branch dev of todo/app, made from main once the app is there", "")
ZONE = ZoneInfo(os.environ.get("TIMEZONE") or "UTC")

b = browser()
alice, bob, admin = Person(b, "alice"), Person(b, "bob"), Person(b, os.environ["ADMIN_USER"], os.environ["ADMIN_PASSWORD"])


def retry(person, ask, again, found, wait=300):
    """Asks the commander, beside every page, which hands the work on; if
    found() has nothing after wait seconds, asks again more plainly, as a
    person would. Returns what found() returns."""
    answer = person.commander(ask, True)
    try:
        return until(wait, found, every=10)
    except AssertionError:
        print(f"retry it was not done; it said: {answer[:300]!r}", flush=True)
        person.commander(again)
        return until(wait, found, every=10)


section("people sign in through Keycloak")
check("alice signs in to the app", alice.sign_in_home)
check("bob signs in to the app", bob.sign_in_home)
check("the admin signs in to the app", admin.sign_in_home)

section(f"alice has the commander make the unit {NS}")
check("it makes it, with its config, alice its first admin", retry, alice,
      f"We need a place for our todo list: a unit called {NS}. Do not ask back.",
      f"Please call create_unit now: name {NS}, description Our todo list.",
      lambda: "alice" in (raw(NS, "config", "members.yaml") or ""), wait=300)
check("alice may talk to its agents in the app", until, 20, alice.may_talk_in, NS)
check("bob, not in it, may not", lambda: not bob.may_talk_in(NS))


def loop_on():
    """On the unit's page in the app, alice turns the human in the loop on:
    a new unit starts with it off, and this scenario is about people
    approving and merging."""
    p = alice.app(f"/u/{NS}")
    loop = p.locator("[data-testid=loop]")
    loop.wait_for(timeout=30_000)
    on = loop.get_by_role("button", name="Turn on")
    if on.count():  # not again once it is on
        on.click()
        p.wait_for_selector("[data-testid=notice], [data-testid=error]", timeout=30_000)
        alice.snap("the human in the loop on")
    return ": on." in loop.inner_text().lower() and "decide: people" in (raw(NS, "config", "autonomy.yaml") or "")


check("a new unit has the human in the loop off; alice turns it on, on its page", until, 60, loop_on, every=5)


check("the commander welcomes her, with the unit's page and what to ask", until, 120, alice.told, f"Welcome to {NS}", f"/u/{NS}", every=5)
alice.commander("Thanks!")
alice.snap("welcome from the commander")


def set_up_in_feed():
    p = alice.app(f"/?ns={NS}")
    try:
        p.locator("[data-testid=feed] li", has_text=f"The unit {NS} is set up").first.wait_for(timeout=10_000)
    except Exception:
        return False
    return True


check("alice's feed says it is set up", until, 20, set_up_in_feed)
alice.snap(f"feed: {NS} is set up")

section("alice makes a token for git")
token = check("the People page shows it once", alice.make_token, "laptop") or ""
check("git takes it, as alice", lambda: git_fetch_works("alice", token, NS, "config") == 200)
check("but not as someone else", lambda: git_fetch_works("bob", token, NS, "config") in (401, 403))
check("she deletes it", alice.delete_token, "laptop")
check("then git refuses it", lambda: git_fetch_works("alice", token, NS, "config") in (401, 403))

section("alice sets a secret in the app")
p = alice.app(f"/secrets?ns={NS}")
check(f"the Secrets page offers {NS}", lambda: p.locator("form.setform").first.wait_for(timeout=30_000) or True)
p.fill("form.setform input[name='name']", "api-token")
p.fill("form.setform input[name='value']", "tok-ui-123456")
p.locator("form.setform").get_by_role("button", name="Save").click()
check("she saves it", lambda: p.locator("[data-testid=notice]", has_text="Saved api-token").wait_for(timeout=60_000) or True)
check("the page lists its name, never its value",
      lambda: p.locator("[data-testid=secrets] code", has_text="api-token").count() == 1 and "tok-ui-123456" not in p.content())
check(f"it is in {NS}'s config, encrypted", lambda: "ENC[" in (raw(NS, "config", "secrets/api-token.yaml") or ""))
alice.snap("secrets")

section(f"alice has the commander make the todo app in {NS}; alone in {NS}, she merges it")
# The human in the loop is on: the coder's code comes as a proposal too.
code_pr = check("the coder writes the app, as a proposal", retry, alice,
                BRIEF + "\nYou have everything you need; do not ask back.",
                f"Please do it now: create_repo {REPO} in {NS} with template web if it is missing, and have the coder propose "
                f"the app in it as I described, with page.html headed {HEADING}.",
                lambda: newest_change(NS, REPO, "alice", file="page.html"), wait=1800)
check("its page is the todo list",
      lambda: HEADING in (raw(NS, REPO, "page.html", ref=change(NS, REPO, code_pr or 0).get("head_sha", "main")) or ""))
check("its page in the app shows its build, with the build's log", until, 600, lambda: alice.build_log(NS, REPO, code_pr or 0), every=15)
check("alice merges it", alice.merge, NS, REPO, code_pr or 0)
stack_pr = check("the operator proposes the stack", retry, alice,
                 f"Now propose the stack of {NS}/{REPO}, stacks/{STACK}.yaml in {NS}/config, as its README says, with the "
                 "environments main and dev, its database's volume the dataset todo-db. Do not ask back.",
                 f"Please propose stacks/{STACK}.yaml in {NS}/config now with propose_change: the yaml block of the README.md "
                 f"of {NS}/{REPO}, with source {REPO}.",
                 lambda: newest_change(NS, "config", "alice", file=f"stacks/{STACK}.yaml"))
# alice is the unit's only person: nobody else could approve, so her own needs no other approval.
check(f"as {NS}'s only person, her own passes the approval check", until, 60, lambda: approval(NS, stack_pr or 0) == "success")


def card_needs_no_approval():
    p = alice.app(f"/c/{NS}/config/{stack_pr or 0}")
    p.wait_for_selector("[data-testid=waits]", timeout=30_000)
    return "It needs no other approval here" in p.locator("[data-testid=waits]").inner_text()


check("its card in the app says it needs no other approval", until, 30, card_needs_no_approval)
alice.snap("card of the stack")
check("alice merges it with the button", alice.merge, NS, "config", stack_pr or 0)
# Behind the sign-in: alice's browser is signed in to Keycloak, so it passes.
# The heading is enough: the brief (test/apps/todo.md) does not ask the page
# to name who signed in, and the coder's page does only now and then.
check(f"https://{HOST}.{DOMAIN} shows her todo list", until, 900, alice.page_shows, HOST, HEADING, every=10)
check("on light grey", lambda: alice.background(HOST) == GREY)
alice.snap("todo on main")

section("dev: a branch, a colour by the operator, a merge into main")
def make_dev():
    """make_dev(): alice makes the branch dev from main. The agents may have
    made one already, as the stack names the environment dev, from another
    commit: she makes it again, so dev goes into main without conflicts."""
    if any(b["name"] == "dev" for b in git(f"/repos/{NS}/{REPO}/branches")):
        git(f"/repos/{NS}/{REPO}/branches/dev", "DELETE", as_="alice")
    return git(f"/repos/{NS}/{REPO}/branches", "POST", {"name": "dev", "from": "main"}, as_="alice")["name"] == "dev"


check("alice pushes the branch dev, made from main", make_dev)
check(f"https://dev-{HOST}.{DOMAIN} comes up", until, 600, alice.page_shows, f"dev-{HOST}", HEADING, every=10)
colour_pr = check("the operator proposes a green background for dev", retry, alice,
                  f"Change the background colour of the todo list of {NS}/{REPO} to #2e7d32, on its branch dev: read page.html there and "
                  "propose it with --bg: #2e7d32 instead of #f6f7f9, with base dev. Change nothing else. Do not ask back.",
                  f"Please propose it now: page.html of {NS}/{REPO} on branch dev, with --bg: #2e7d32 instead of --bg: #f6f7f9, "
                  "as a change with base dev.",
                  lambda: newest_change(NS, REPO, "alice", base="dev", file="page.html"))
# The app's tests are the agents' own and may check the colour: they change with it.
check("changing page.html alone, and its tests", lambda: "page.html" in (f := change_files(NS, REPO, colour_pr or 0)) and all(n == "page.html" or n.endswith("_test.go") for n in f))
check("alice merges it into dev", alice.merge, NS, REPO, colour_pr or 0)
check(f"dev-{STACK} turns green", until, 900, lambda: alice.background(f"dev-{HOST}") == GREEN, every=10)
check(f"{STACK}, on main, is still grey", lambda: alice.background(HOST) == GREY)
main_pr = check("alice proposes dev for main", open_change, "alice", NS, REPO, "dev", "Green background")
check("and merges it", alice.merge, NS, REPO, main_pr or 0)
check(f"{STACK}, on main, turns green", until, 900, lambda: alice.background(HOST) == GREEN, every=10)
alice.snap("todo is green")

section("the operator takes a screenshot of the todo list")
shot_pr = check("it proposes the screenshot as a change", retry, alice,
                f"Take a screenshot of https://{HOST}.{DOMAIN}/ and propose it as docs/{STACK}.png in the repo {NS}/{REPO}.",
                f"Please call screenshot now: url https://{HOST}.{DOMAIN}/, unit {NS}, repo {REPO}, path docs/{STACK}.png.",
                lambda: newest_change(NS, REPO, "alice", file=f"docs/{STACK}.png"))


def png_wide():
    """The PNG on the change's head is wider than 300 pixels."""
    req = urllib.request.Request(f"https://git.garrison.{DOMAIN}/v1/repos/{NS}/{REPO}/raw/docs/{STACK}.png?ref={change(NS, REPO, shot_pr or 0)['head_sha']}")
    req.add_header("Authorization", "Bearer " + lib._KEY)
    with urllib.request.urlopen(req, context=lib._ctx, timeout=20) as r:
        head = r.read(24)
    return head[1:4] == b"PNG" and int.from_bytes(head[16:20], "big") > 300


check("its PNG is a picture of the page", png_wide)
alice.app(f"/c/{NS}/{REPO}/{shot_pr or 0}")
alice.snap("screenshot proposed")
git(f"/repos/{NS}/{REPO}/changes/{shot_pr or 0}", "PATCH", {"state": "closed"})

section(f"bob joins {NS}; main of its app then takes only approved changes")
member_pr = check("the operator proposes bob as a member", retry, alice,
                  f"Add bob as a member of the unit {NS}; alice stays its admin. Do not ask back.",
                  f"Please propose members.yaml in {NS}/config now: admins [alice], members [bob].",
                  lambda: newest_change(NS, "config", "alice", file="members.yaml"))
def admin_approves():
    """admin_approves(): the admin approves it in the app; while alice is
    todo's only person, her own change needs no other approval, and the app
    offers only to merge it."""
    if admin.approve(NS, "config", member_pr or 0):
        return True
    st = change(NS, "config", member_pr or 0).get("status") or {}
    return st.get("needed", 1) == 0 or st.get("approvals", 0) >= st.get("needed", 1)


check("the admin approves it in the app, if it needs that", admin_approves)
check("the approval check passes", until, 60, lambda: approval(NS, member_pr or 0) == "success")
check("alice merges it", alice.merge, NS, "config", member_pr or 0)
check(f"bob may talk to {NS}'s agents now", until, 60, bob.may_talk_in, NS, every=5)
page_now = (raw(NS, REPO, "page.html") or "")
BOBS = "<h1>Our todos</h1>"
time.sleep(25)  # the members sync puts the rule on main
def pushed_to_main():
    try:
        push("bob", NS, REPO, {"page.html": page_now.replace(HEADING, BOBS)}, "Bob's heading")
    except urllib.error.HTTPError as e:
        return e.code
    return 200


check("bob's push straight onto main is refused", lambda: pushed_to_main() == 403 and BOBS not in (raw(NS, REPO, "page.html") or ""))
push("bob", NS, REPO, {"page.html": page_now.replace(HEADING, BOBS)}, "Bob's heading", new_branch="bob-heading")
bob_pr = check("he pushes a branch and proposes it instead", open_change, "bob", NS, REPO, "bob-heading", "Bob's heading")
check("the app does not merge it for him yet: it needs an approval",
      lambda: "approv" in bob.act_on(NS, REPO, bob_pr or 0, "merge").lower() and change(NS, REPO, bob_pr or 0)["state"] == "open")
check("alice approves it in the app", alice.approve, NS, REPO, bob_pr or 0)
check("then bob merges it", bob.merge, NS, REPO, bob_pr or 0)
check(f"{STACK} shows bob's heading", until, 900, alice.page_shows, HOST, BOBS, every=10)

section(f"scheduled agents: alice gives the operator two routines in {NS}")
# The operator is garrison's; the unit's routines.yaml says what it does there
# by itself.
now = datetime.now(ZONE)
greet_at, ask_at = now + timedelta(minutes=5), now + timedelta(minutes=6)
routines = f"""- agent: operator
  name: greeting
  schedule: "{greet_at.minute} {greet_at.hour} * * *"
  owner: alice
  task: Report in one sentence that the scheduled greeting of {NS} ran. That sentence is your report, so do not answer that there is nothing to do. Change no files.
- agent: operator
  name: sundays
  schedule: "{ask_at.minute} {ask_at.hour} * * *"
  owner: bob
  task: "Call ask_person with exactly this question: Should done todos be cleared every Sunday, yes or no? Then end your turn. When you have the answer, say in one sentence what bob decided."
"""
push("alice", NS, "config", {"routines.yaml": routines}, "Two routines", new_branch="routines")
routines_pr = check("she pushes them and proposes them", open_change, "alice", NS, "config", "routines", "Two routines")
check("the admin approves in the app", admin.approve, NS, "config", routines_pr or 0)
check("the approval check passes", until, 60, lambda: approval(NS, routines_pr or 0) == "success")
check("alice merges", alice.merge, NS, "config", routines_pr or 0)
print(f"info  greeting at {greet_at:%H:%M}, sundays at {ask_at:%H:%M} ({ZONE})", flush=True)


check(f"at its time, the greeting is posted in {NS}'s feed", until, 600, alice.feed_says, "Routine greeting, for alice", ns=NS, every=15)
alice.app(f"/?ns={NS}")
alice.snap("greeting in the feed")

section("the routine asks bob; he answers from his inbox")
check("the other routine asks bob, in a chat of his own", until, 600, bob.told, "Should done todos be cleared every Sunday", every=15)


def waiting_for_bob():
    p = bob.app("/inbox")
    try:
        p.locator("[data-testid=questions] li", has_text=f"{NS}/operator asks bob").first.wait_for(timeout=10_000)
    except Exception:
        return False
    return True


check("it waits for him in his inbox", until, 30, waiting_for_bob)
bob.snap("waiting for you")
bob.page.locator("[data-testid=questions] a.answer").first.click()
check("its link opens his chat with the operator, at the question", lambda: bob.page.wait_for_url(f"{APP}/u/{NS}/operator?chat=*") or True)
chat_id = int(bob.page.url.split("chat=")[1].split("&")[0]) if "chat=" in bob.page.url else 0


def answer_there():
    """bob answers once the chat shows the question: typed before the
    page loaded it, the answer was never sent."""
    p = bob.page
    p.get_by_test_id("answer").filter(has_text="cleared every Sunday").first.wait_for(timeout=30_000)
    box = p.get_by_test_id("chat-input")
    box.fill("Yes, clear them on Sundays.")
    box.press("Enter")
    p.get_by_test_id("said").filter(has_text="clear them on Sundays").first.wait_for(timeout=30_000)
    return True


check("he answers there", answer_there)


def went_on():
    msgs = (bob.api_json(f"/v1/chats/{chat_id}") or {}).get("messages", [])
    after = [m["text"] for m in msgs[2:] if m["role"] == "agent" and len(m["text"]) > 10]
    return after[0] if after else None


check("the routine goes on with his answer, in that chat", until, 300, went_on, every=5)
bob.page.reload()
bob.snap("the routine went on")
# The question's link is gone; changes waiting for him may still be listed.
def question_gone():
    p = bob.app("/inbox")
    p.wait_for_selector("[data-testid=inbox-empty], [data-testid=unread], [data-testid=changes], [data-testid=questions], [data-testid=broken]", timeout=30_000)
    return p.locator("[data-testid=questions] a.answer").count() == 0


check("his inbox no longer lists it", until, 30, question_gone)

section("the commander, beside every page")
said = check("bob opens it and asks it", bob.commander,
             f"Which agent should I ask to change the todo app of {NS}/{REPO}? Only tell me whom; do not do it yourself.", True)
check("it answers, naming the coder or the operator", lambda: any(a in (said or "").lower() for a in ("coder", "operator")))
bob.snap("asked the commander")

done()
