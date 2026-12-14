"""Joining and leaving a unit, as each person sees it in the app. alice,
todo's only person, asks the commander, vaguely, to bring bob and carol in;
it asks which roles, and she answers. Then bob and carol may talk to todo's
agents. Later alice says, as vaguely, that bob has left: he may no longer,
while alice and carol keep them. See docs/scenarios.md, "Joining and
leaving". Run by test/ui/run.sh people.
"""

import yaml

from lib import Person, attempt, browser, check, done, gitea, newest_pr, raw, section, until

NS = "todo"
b = browser()
alice, bob, carol = Person(b, "alice"), Person(b, "bob"), Person(b, "carol")


def roster(ref: str = "main") -> dict:
    d = yaml.safe_load(raw(NS, "config", "members.yaml", ref) or "") or {}
    return {"admins": sorted(d.get("admins") or []), "members": sorted(d.get("members") or [])}


def pr_head(n: int) -> str:
    return gitea(f"/repos/{NS}/config/pulls/{n}")["head"]["sha"]


def members_pr(after: int):
    """The newest open pull request of todo/config by alice changing members.yaml."""
    return newest_pr(NS, "config", "alice", file="members.yaml", after=after)


def last_pr() -> int:
    prs = gitea(f"/repos/{NS}/config/pulls?state=all&limit=1") or []
    return prs[0]["number"] if prs else 0


def team_members(team: str) -> list:
    """The logins in todo's Gitea team."""
    t = next((t for t in gitea(f"/orgs/{NS}/teams") or [] if t["name"] == team), None)
    return [u["login"] for u in gitea(f"/teams/{t['id']}/members") or []] if t else []


section("before: todo is alice's alone")
for p in (alice, bob, carol):
    check(f"{p.name} signs in to the app", p.sign_in_home)
check("alice may talk to todo's agents", alice.may_talk_in, NS)
check("bob may not", lambda: not bob.may_talk_in(NS))
check("nor carol", lambda: not carol.may_talk_in(NS))

section("alice asks the commander, vaguely, to bring them in")
before = last_pr()
first = check("the commander answers", alice.commander, "Can bob and carol help out in todo?", True) or ""
print(f"it said: {first[:300]!r}", flush=True)
# Asking back may end on "say the word" rather than a question mark: what
# counts is that it raises their roles and proposes nothing yet.
check("it asks back, about their roles", lambda: any(w in first.lower() for w in ("admin", "member", "role")))
check("and proposes nothing yet", lambda: members_pr(before) is None)
check("told, it goes on", alice.commander, "bob as a member, carol as an admin.")
pr = attempt("a pull request on todo/config changes members.yaml, as alice", until, 600, lambda: members_pr(before), every=10)
if not pr:
    print("retry the agent proposed nothing; asking plainly", flush=True)
    alice.commander("Please propose it now: bob under members, carol under admins, alice stays admin.")
    pr = check("asked plainly, it proposes it", until, 600, lambda: members_pr(before), every=10)
check("bob a member, carol an admin, alice still an admin",
      lambda: roster(pr_head(pr)) == {"admins": ["alice", "carol"], "members": ["bob"]})
# alice is todo's only person: her own change, which keeps her its admin, needs nobody else.
check("as todo's only person, her own change passes the check", until, 120,
      lambda: gitea(f"/repos/{NS}/config/commits/{pr_head(pr)}/status").get("state") == "success", every=5)
check("alice merges it in Gitea", alice.sign_in_gitea)
check("with its button", alice.merge, NS, "config", pr)

section("after: bob and carol are in todo")
check("bob may talk to todo's agents", until, 120, bob.may_talk_in, NS, every=10)
check("so may carol", until, 120, carol.may_talk_in, NS, every=10)
# carol opens Gitea, as a new admin would before approving anything: her
# account is made then, and the sync puts it in todo's admins, which Gitea
# needs for her approval to count (an approval given before is not).
check("carol signs in to Gitea", carol.sign_in_gitea)
check("and is in todo's admins there", until, 120, lambda: "carol" in team_members("admins"), every=5)
answer = check("bob asks the commander about todo, for him", bob.commander,
               "Which stacks does the unit todo have? Use your tools and list their names.", True) or ""
check("its answer names todo's stack", lambda: "todo" in answer.lower())

section("alice says, as vaguely, that bob has left")
before = last_pr()
first = check("the commander answers", alice.commander, "bob isn't on the todo project any more.", True) or ""
print(f"it said: {first[:300]!r}", flush=True)
pr = None
try:
    pr = until(60, lambda: members_pr(before), every=10)
except AssertionError:
    # It asked first, as it may: alice confirms.
    check("told, it goes on", alice.commander, "Yes, remove him from todo.")
pr = pr or check("a pull request removes bob from members.yaml, as alice", until, 600, lambda: members_pr(before), every=10)
check("bob is out, carol and alice stay admins",
      lambda: roster(pr_head(pr)) == {"admins": ["alice", "carol"], "members": []})
check("carol approves it in Gitea", carol.sign_in_gitea)
check("with Review, Approve", carol.approve, NS, "config", pr)
check("the approval check passes", until, 120,
      lambda: gitea(f"/repos/{NS}/config/commits/{pr_head(pr)}/status").get("state") == "success", every=5)
check("alice merges it", alice.merge, NS, "config", pr)

section("after: bob is out of todo")
check("bob may no longer talk to todo's agents", until, 120, lambda: not bob.may_talk_in(NS), every=10)
check("alice still may", alice.may_talk_in, NS)
check("so may carol", carol.may_talk_in, NS)

done()
