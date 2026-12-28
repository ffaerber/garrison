"""Vague requests to the commander, beside every page of the app, and the
agents guiding the person to what they mean. todo has two apps, todo/app (the todo list) and todo/quotes,
so "the background" is ambiguous: the commander asks which, and the change
goes to the app's code, not its stack. An address for an app is the
opposite: its stack, in todo/config, not its code. It is asked for quotes,
which has no stack yet: renaming todo's would leave its data behind, which the
operator rightly refuses. bob also names the file quotes serves, which it
cannot start without. See docs/scenarios.md,
"Vague requests". Run by test/ui/run.sh guided.
"""

import re

from lib import Person, attempt, browser, change_files, changes, check, done, git, newest_change, section, until

NS, REPO, STACK = "todo", "app", "todo"
HOST = f"{STACK}.{NS}"  # its address below the domain
b = browser()
bob, carol = Person(b, "bob"), Person(b, "carol")


def asks_back(text: str, *words: str) -> bool:
    """An answer that asks the person, naming at least one of words."""
    low = text.lower()
    return "?" in text and any(w in low for w in words)


def newest(repo: str, after: int = 0):
    return newest_change(NS, repo, "bob", after=after)


def last(repo: str) -> int:
    return max((c["number"] for c in changes(NS, repo, "all")), default=0)


def blue(colour: str) -> bool:
    """Whether a CSS colour (#rgb, #rrggbb, rgb(…) or a name) is a blue."""
    c = colour.strip().lower()
    if re.fullmatch(r"#[0-9a-f]{3}", c):
        c = "#" + "".join(ch * 2 for ch in c[1:])
    m = re.fullmatch(r"#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})", c)
    if m:
        r, g, b_ = (int(x, 16) for x in m.groups())
    elif m := re.fullmatch(r"rgba?\((\d+),\s*(\d+),\s*(\d+).*\)", c):
        r, g, b_ = (int(x) for x in m.groups())
    else:
        return any(w in c for w in ("blue", "navy", "azure", "steelblue", "royalblue"))
    return b_ > r + 20 and b_ >= g


def bg_of(diff: str) -> list[str]:
    """The background colours a diff sets: --bg, background or background-color."""
    return re.findall(r"^\+.*?(?:--bg|background(?:-color)?)\s*:\s*([^;]+);", diff, re.M)


section("bob asks, vaguely, for a blue background")
check("bob signs in to the app", bob.sign_in_home)
check("carol signs in to the app", carol.sign_in_home)
before = last(REPO)
# bob is in todo alone: the unit is plain, the app is not.
first = check("the commander answers", bob.commander, "In todo, please make the background blue.", True) or ""
print(f"it said: {first[:300]!r}", flush=True)
check("it asks which app: todo has two", lambda: asks_back(first, "quotes", "which", "todo"))
check("and changes nothing yet", lambda: newest(REPO, before) is None and newest("quotes") is None)
second = check("told, it goes on", bob.commander, "The todo list, its page.", True) or ""
print(f"it said: {second[:300]!r}", flush=True)
check("and does not ask which app again", lambda: not asks_back(second, "quotes"))
pr = attempt("a change of todo/app, as bob", until, 900, lambda: newest(REPO, before), every=10)
if not pr:
    print("retry nothing proposed yet; asking plainly", flush=True)
    bob.commander("Please propose it now: in todo/app, set the page's background colour (--bg in page.html) to a blue.")
    pr = check("asked plainly, a change of todo/app", until, 900, lambda: newest(REPO, before), every=10)
diff = (git(f"/repos/{NS}/{REPO}/changes/{pr}/diff") if pr else "") or ""
def sets_blue():
    if not any(blue(c) for c in bg_of(diff)):
        raise AssertionError(f"it sets {bg_of(diff) or 'no background'}")
    return True


check("it sets the background to a blue", sets_blue)
check("in the app's code, page.html, not its stack", lambda: change_files(NS, REPO, pr) == ["page.html"])
check("todo/config is left alone", lambda: newest("config") is None)
check("carol approves it in the app", carol.approve, NS, REPO, pr)
check("and merges it", carol.merge, NS, REPO, pr)
check("the todo list turns blue, as carol sees it", until, 1200, lambda: blue(carol.background(HOST)), every=15)

section("bob asks for an address of quotes' own")
before_cfg, before_app = last("config"), last("quotes")
# quotes starts only with QUOTES_FILE, the file it serves (test/e2e/apps/
# quotes): bob says so, or the operator rightly proposes nothing that would
# fail at start.
answer = check("the commander answers", bob.commander, "Can the quotes app of todo run at its own address, sayings.todo.<our domain>? It serves the file QUOTES_FILE names; /etc/motd will do for now.", True) or ""
print(f"it said: {answer[:300]!r}", flush=True)
if not newest("config", before_cfg):
    # Who may open it is bob's to say, and the commander may have asked.
    check("told, it goes on", bob.commander, "Yes, please propose it, behind the sign-in, as the todo list is.")
cfg = check("a pull request on todo/config, as bob", until, 900, lambda: newest("config", before_cfg), every=10)
# A stack's file name is its address: stacks/sayings.yaml answers at sayings.todo.<domain>.
check("it changes the stacks, in todo/config", lambda: all(f.startswith("stacks/") for f in change_files(NS, "config", cfg)))
check("for the address sayings", lambda: "stacks/sayings.yaml" in change_files(NS, "config", cfg)
      or re.search(r"^\+.*\bsayings\b", git(f"/repos/{NS}/config/changes/{cfg}/diff") or "", re.M))
check("and leaves the app's code alone", lambda: newest("quotes", before_app) is None)

done()
