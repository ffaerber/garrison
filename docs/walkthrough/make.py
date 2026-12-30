#!/usr/bin/env python3
"""Makes the walkthrough's pictures from the browser test's screenshots,
and its installation page's output from the installer's log.

The UI step of the VM test (test/vm/steps.sh ui, test/ui/ui.py) clicks
through the app as alice, bob and the admin, and saves a screenshot of each
step in bin/ui-shots/ui/, named NNN-<person>-<what>.png. This picks the ones
the walkthrough shows and makes them smaller, into docs/walkthrough/img/.
The installer's output (bin/install-output.log, test/vm/vm.sh), when there is one, becomes
the output shown in 01-installation.md, between its markers, without the
setup link's token and the recovery key.

    python3 docs/walkthrough/make.py [SHOTS [INSTALL_LOG]]

SHOTS is bin/ui-shots/ui, INSTALL_LOG bin/install-output.log. A full run on
main (test/vm/steps.sh --all) runs it, and commits what changed
(test/vm/publish.sh). Needs Pillow. A screenshot it cannot find is named,
and nothing is written.
"""

import fnmatch
import os
import re
import sys

from PIL import Image

HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.join(HERE, "img")
WIDTH = 1000  # of every picture; the screenshots are 1400 wide

# A picture: the shots it may be, by name (without number and .png; * for a
# change's number, which differs from run to run), and which of them:
# "first" or "last", of those after the shot "after" and before the shot
# "before", if given. An agent asked again takes more shots ("asked",
# "answered"): picked by their place next to a step's own shot, they stay
# the right ones.
STILLS = {
    # 02 signing in
    "sign-in-keycloak": ("alice-keycloak", "first"),
    "sign-in-app": ("alice-the-app", "first"),
    # 03 a unit
    "unit-answer": ("alice-answered", "last", {"before": "alice-the-human-in-the-loop-on"}),
    "unit-loop": ("alice-the-human-in-the-loop-on", "first"),
    "unit-welcome": ("alice-welcome-from-the-commander", "first"),
    "unit-feed": ("alice-feed-todo-is-set-up", "first"),
    "token": ("alice-token-laptop", "first"),
    "secrets": ("alice-secrets", "first"),
    # 04 an app and its stack
    "app-ask": ("alice-asked", "last", {"after": "alice-secrets", "before": "alice-build-of-todo-web-*"}),
    "app-build": ("alice-build-of-todo-web-*", "first"),
    "app-merged": ("alice-merge-of-todo-web-*", "first"),
    "app-answer": ("alice-card-of-the-stack", "first"),
    "app-live": ("alice-todo-on-main", "first"),
    # 05 dev
    "dev-answer": ("alice-answered", "last", {"after": "alice-todo-on-main", "before": "alice-todo-is-green"}),
    "dev-merged": ("alice-merge-of-todo-web-*", "first", {"after": "alice-todo-on-main"}),
    "dev-main-merged": ("alice-merge-of-todo-web-*", "last", {"before": "alice-todo-is-green"}),
    "dev-green": ("alice-todo-is-green", "first"),
    # 06 the agents at work
    "agents-screenshot": ("alice-screenshot-proposed", "first"),
    "agents-commander": ("bob-asked-the-commander", "first"),
    # 07 a second person
    "members-merged-config": ("alice-merge-of-todo-config-*", "first", {"after": "alice-screenshot-proposed"}),
    "members-refused": ("bob-merge-of-todo-web-*", "first"),
    "members-approve": ("alice-approve-of-todo-web-*", "first"),
    "members-merged": ("bob-merge-of-todo-web-*", "last"),
    # 08 routines
    "routines-approve": ("admin-approve-of-todo-config-*", "last"),
    "routines-greeting": ("alice-greeting-in-the-feed", "first"),
    "routines-waiting": ("bob-waiting-for-you", "first"),
    "routines-went-on": ("bob-the-routine-went-on", "first"),
}

# 01 the installation: from the install image's page (test/ui/install.py), in
# the folder `install` beside SHOTS.
INSTALL_STILLS = ["install-code", "install-questions", "install-installing", "install-keys"]

INSTALL_PAGE = os.path.join(HERE, "01-installation.md")
BEGIN, END = "<!-- install output: made by make.py -->", "<!-- end of install output -->"


def shots(folder: str) -> list:
    """[(number, name, path)] of NNN-<name>.png, in order."""
    out = []
    for f in sorted(os.listdir(folder)):
        m = re.fullmatch(r"(\d{3})-(.+)\.png", f)
        if m:
            out.append((int(m.group(1)), m.group(2), os.path.join(folder, f)))
    return out


def number(have: list, pattern: str):
    """The number of the first shot named like pattern, or None."""
    return next((n for n, name, _ in have if fnmatch.fnmatchcase(name, pattern)), None)


def pick(have: list, pattern: str, which: str, around: dict):
    """The path of the shot STILLS describes, or None."""
    after = number(have, around["after"]) if "after" in around else -1
    before = number(have, around["before"]) if "before" in around else 10**6
    if after is None or before is None:
        return None
    found = [p for n, name, p in have if after < n < before and fnmatch.fnmatchcase(name, pattern)]
    return (found[0] if which == "first" else found[-1]) if found else None


def smaller(path: str) -> Image.Image:
    img = Image.open(path).convert("RGB")
    return img.resize((WIDTH, round(img.height * WIDTH / img.width)), Image.LANCZOS)


def install_output(log: str) -> str:
    """What the installer printed, from the install step's log: its own
    lines (==> [time] ...) to its summary, without the deployer's log
    times, the setup link's token and the recovery key. Nothing if its end
    is missing: the page then keeps the output it has."""
    lines = open(log, errors="replace").read().splitlines()
    start = next((i for i, l in enumerate(lines) if re.match(r"==> \[\d+m\d\ds\]", l)), None)
    if start is None:
        return ""
    out, key = [], False
    for l in lines[start:]:
        # The recovery key: its sentence, up to the blank line before the key.
        key = key or l.startswith("  Recovery key")
        if key and not l.strip():
            out += ["", "  …"]
            break
        if re.match(r"==> \[\d\d:\d\d:\d\d\]", l):  # steps.sh's own lines: the installer is done
            break
        l = re.sub(r"^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d ", "", l)
        l = re.sub(r"token=[0-9A-Za-z_-]+", "token=…", l)
        out.append(l)
    # A build that failed and was tried again: that it was, not its log.
    for i in [i for i, l in enumerate(out) if "It was not built; trying again" in l][::-1]:
        step = next((j for j in range(i - 1, -1, -1) if out[j].startswith("==> ")), i)
        out[step + 1:i] = ["…", ""]
    # The deployer's lines are many: the first three, then the last.
    deployed = [i for i, l in enumerate(out) if l.startswith("deployed ")]
    if len(deployed) > 4:
        out = out[:deployed[3]] + ["…"] + out[deployed[-1]:]
    if not any(re.match(r"==> \[\d+m\d\ds\] Done$", l) for l in out):
        return ""  # the install page went on before the test had read the end
    return "\n".join(l.rstrip() for l in out).strip("\n")


def write_install(log: str) -> bool:
    text = install_output(log)
    if not text:
        return False
    page = open(INSTALL_PAGE).read()
    if BEGIN not in page or END not in page:
        sys.exit(f"{INSTALL_PAGE} has no {BEGIN} ... {END}")
    head, rest = page.split(BEGIN, 1)
    _, tail = rest.split(END, 1)
    open(INSTALL_PAGE, "w").write(f"{head}{BEGIN}\n```text\n{text}\n```\n{END}{tail}")
    return True


def main():
    folder = sys.argv[1] if len(sys.argv) > 1 else "bin/ui-shots/ui"
    log = sys.argv[2] if len(sys.argv) > 2 else "bin/install-output.log"
    have = shots(folder)
    found, missing = {}, []
    for still, (pattern, which, *around) in STILLS.items():
        path = pick(have, pattern, which, around[0] if around else {})
        if path:
            found[still] = path
        else:
            missing.append(f"{still}: no {pattern} ({which}{', ' + str(around[0]) if around else ''}) in {folder}")
    installed = {name: path for _, name, path in shots(os.path.join(os.path.dirname(folder.rstrip("/")), "install"))}
    for still in INSTALL_STILLS:
        if still in installed:
            found[still] = installed[still]
        else:
            missing.append(f"{still}: not among the install image's screenshots")
    if missing:
        sys.exit("missing screenshots:\n  " + "\n  ".join(missing))
    os.makedirs(OUT, exist_ok=True)
    for f in os.listdir(OUT):
        if f.endswith((".png", ".gif")):  # .gif: clips of earlier versions
            os.remove(os.path.join(OUT, f))
    for still, path in found.items():
        # 256 colours: the pages are flat, and a third the size.
        smaller(path).quantize(256, method=Image.Quantize.MEDIANCUT).save(os.path.join(OUT, still + ".png"), optimize=True)
    total = sum(os.path.getsize(os.path.join(OUT, f)) for f in os.listdir(OUT))
    print(f"{len(found)} pictures in {OUT}, {total // 1024} KiB")
    if os.path.isfile(log):
        print("the installer's output in 01-installation.md" if write_install(log) else f"no installer output in {log}")


if __name__ == "__main__":
    main()
