#!/usr/bin/env python3
"""talks.py BIN INDEX: the conversations the website replays.

Takes them from what a run recorded in BIN (bin/): the agents' turns
(traces/STEP.jsonl), and the feed, the merged changes and the running
containers (feed/STEP/, test/vm/steps.sh: feed_of). It writes them into INDEX
(site/index.html), between the lines <!-- talks --> and <!-- /talks -->. The
person's part is played by the test; what the agents say is unchanged, what
they do is told in a few words, from the tools they called, and proposals,
builds, approvals and deploys are the feed's own.

A conversation that is missing, unfinished, took more questions than it
should, or holds something that looks like a secret or an address of a real
network is not taken, with a word on stderr: INDEX keeps the one it has.
"""
import datetime
import json
import pathlib
import re
import sys

# The conversations: a title, the scenario, what the person says first, and
# how many times they speak. One with "all" goes on over the person's later
# chats of the scenario, else it is the one chat.
TALKS = [
    ("From an idea to a running app", "journey", r"space for our family", 3, "all"),
    ("Watch films", "films", r"watch some movies", 2, "chat"),
    ("Someone new", "onboarding", r"friend set this up for me", 3, "chat"),
    ("One page for everything", "wishes", r"one page where all our things are", 2, "chat"),
    ("Music in the car", "wishes", r"music in the car", 2, "chat"),
]

# What a tool does, in words for someone who does not know Garrison. A tool
# that is not here is not shown.
DOING = {
    "find_blueprints": "looks for a ready plan",
    "read_blueprint": "reads the plan",
    "find_agents": "looks who can help",
    "storage": "looks at the room on the disks",
    "read_unit": "looks at what is there",
    "create_unit": "makes a new unit",
    "create_repo": "makes a place for its code",
    "write": "writes the files",
    "bash": "works in its sandbox",
    "propose_change": "proposes the change",
    "propose_workspace_changes": "proposes the change",
    "merge_change": "merges it, so it goes online",
    "stack_status": "checks that it runs",
    "browse": "opens a page in the browser",
    "web_search": "searches the web",
    "web_fetch": "reads a page on the web",
}

SECRET = re.compile(
    r"AGE-SECRET-KEY|BEGIN [A-Z ]*PRIVATE KEY|\bsk-[\w-]{8,}|\bgh[pousr]_\w{8,}|/(join|setup|invite)/\S+"
    r"|[?&](token|key|code|secret)=|(password|passwort|token)\s*[:=]\s*\S+"
    r"|[\w.+-]+@[\w-]+\.\w+|\b\d{1,3}(\.\d{1,3}){3}\b|\b(?=\w*\d)(?=\w*[A-Za-z])\w{24,}\b", re.I)


def when(s):
    # At most microseconds, as Python has them: Go writes nanoseconds.
    return datetime.datetime.fromisoformat(re.sub(r"(\.\d{6})\d+", r"\1", s).replace("Z", "+00:00"))


# Told by the feed, when the run recorded it.
IN_FEED = {"propose_change", "propose_workspace_changes", "merge_change"}


def rows(path):
    """rows(PATH): a file's JSON lines, none if it is not there."""
    return [json.loads(line) for line in path.read_text().splitlines() if line] if path.exists() else []


def diffs(text):
    """diffs(TEXT): of each merge, by its commit, the files it changed: name, lines, how many came and went."""
    out = {}
    for part in re.split(r"^commit ", text, flags=re.M)[1:]:
        commit, files = part[:40], []
        for f in re.split(r"^diff --git ", part, flags=re.M)[1:]:
            name = re.match(r"a/(.*?) b/", f)[1]
            lines = [x for x in f.splitlines()[1:] if re.match(r"[-+ ](?!--|\+\+ )|@@", x)]
            files.append({"name": name, "plus": sum(x[0] == "+" for x in lines),
                          "minus": sum(x[0] == "-" for x in lines),
                          "lines": [x for x in lines if not x.startswith("@@")]})
        out[commit] = files
    return out


def shown(files):
    """shown(FILES): a change as it is shown: its files, and the lines of the short ones, 40 at most."""
    room, out = 40, []
    for f in sorted(files, key=lambda f: len(f["lines"])):
        # Lists of checksums tell nobody anything.
        fits = len(f["lines"]) <= room and not re.search(r"\.sum$|lock", f["name"]) and not re.search(r"^.\s*(sops|enc):|ENC\[", "\n".join(f["lines"]), re.M)
        room -= len(f["lines"]) if fits else 0
        out.append({**f, "lines": f["lines"] if fits else []})
    return out


def of_the_feed(feed, begin, end):
    """of_the_feed(FEED, BEGIN, END): the lines of units' repos and apps in FEED, and the addresses it put online."""
    # What a proposal leads to, its builds and deploys, belongs to the
    # conversation it was made in, also when it happens in the next one.
    events, opened = [], {}
    for e in rows(feed / "events.jsonl"):
        if e["unit"] in ("", "garrison"):
            continue
        at, repo = when(e["at"]), (e["unit"], e["repo"] or "config")
        if e["kind"] == "pr-opened":
            opened[repo] = opened[(*repo, e["pr"])] = at
        since = opened.get((*repo, e["pr"]), opened.get(repo, at))
        if begin <= since and (not end or since < end):
            events.append(e)
    merged = diffs((feed / "changes.diff").read_text()) if (feed / "changes.diff").exists() else {}
    change = {(e["unit"], e["repo"], e["pr"]): merged.get(e["commit"], []) for e in events if e["kind"] == "pr-merged"}
    lines, live = [], set()
    for e in events:
        kind, text, more = "git", e["title"], {}
        # The root admin's account is called Garrison in the Git server.
        text = re.sub(r"^Garrison approved", "a root admin approved", text)
        text = re.sub(r"\bchange/[\w-]+", "a branch of its own", text)
        text = re.sub(r"(?<!\w)#(\d+)", rf"{e['unit']}/{e['repo']}#\1", text)
        if e["kind"] == "pr-opened":
            more = {"files": shown(change.get((e["unit"], e["repo"], e["pr"]), []))}
        elif e["kind"] == "pipeline":
            kind = "build"
            text = f"{e['unit']}/{e['repo']}: " + text.replace("build on", "tests and image of").replace(": success", " are ready").replace(": failure", " failed")
        elif e["kind"] == "deploy" and e["status"] in ("ok", "failed"):
            m = re.search(r"deployed [\w-]+/([\w-]+)@([\w-]+) at (\w+)", text)
            if not m:
                continue
            kind = "deploy"
            text = f"{m[1]} ({m[2]}) " + (f"is online at {e['link']}, from commit {m[3]}" if e["status"] == "ok" else "does not run")
        elif e["kind"] not in ("review-approved", "approval-check", "pr-merged", "autonomy"):
            continue
        lines.append({"at": e["at"], "who": {"build": "pipeline", "deploy": "deployer"}.get(kind, "git"), "kind": kind, "text": text, **more})
    for m in rows(feed / "messages.jsonl"):
        said = re.sub(r"\[([^]]*)\]\([^)]*\)", r"\1", m["text"])
        url = re.search(r"\) is live: (\S+?)\.?$", said)
        if url and url[1] not in live and url[1].rstrip("/") in {e["link"].rstrip("/") for e in events if e["kind"] == "deploy"}:
            live.add(url[1])
            lines.append({"at": m["at"], "who": m["agent"].split("/")[-1], "kind": "says", "text": said})
    return lines, {e["link"].rstrip("/") for e in events if e["kind"] == "deploy" and e["link"]}


def running(feed, online):
    """running(FEED, ONLINE): what runs at the end at the addresses ONLINE: each app's address, and its containers with
    the path that leads to each: none for one that only the app itself reaches."""
    table = lambda name, n: [r for r in (x.split(None, n - 1) for x in (feed / name).read_text().splitlines()) if len(r) == n] if (feed / name).exists() else []
    apps = {}
    for unit, app, env, service, path, hosts, gate in table("addresses.txt", 7):
        # An app named like its unit has a short address and a long one: the short one is enough.
        a = apps.setdefault((unit, app, env), {"app": app, "unit": unit, "env": env, "signin": "sso@" in gate, "paths": {},
                                               "url": "https://" + min(hosts.split(","), key=len) + "/"})
        a["paths"][service] = path
    for unit, app, env, service, pod, ip, image in table("pods.txt", 7):
        if a := apps.get((unit, app, env)):
            a.setdefault("pods", []).append({"service": service, "pod": pod, "ip": ip, "image": image, "path": a["paths"].get(service, "")})
    for a in apps.values():
        del a["paths"]
    return sorted((a for a in apps.values() if a.get("pods") and a["url"].rstrip("/") in online), key=lambda a: (a["unit"], a["app"], a["env"] != "main"))


def talk(turns, first, asks, chats, feed):
    """talk(TURNS, FIRST, ASKS, CHATS, FEED): the lines of the conversation that begins with FIRST."""
    begin = next((t for t in turns if t["started_by"] == "person" and re.search(first, t["task"], re.I)), None)
    if not begin:
        raise ValueError("not in this run")
    zero = when(begin["at"])
    chat = [t for t in turns if when(t["at"]) >= zero and (chats == "all" or t["chat"] == begin["chat"])]
    asked = [t for t in chat if t["started_by"] == "person"]
    if len(asked) != asks:
        raise ValueError(f"the person spoke {len(asked)} times, not {asks}")
    # It ends where the person begins another chat.
    others = [when(t["at"]) for t in turns if t["started_by"] == "person" and t not in chat and when(t["at"]) > zero]
    end = min(others, default=None)
    lines, online = of_the_feed(feed, zero, end)
    lines_of_feed = len(lines)
    for turn in asked:
        says = [s for s in turn["steps"] or [] if s["kind"] == "says" and s["text"].strip()]
        if turn["status"] != "ok" or not says:
            raise ValueError("a turn without an answer")
        answer = says[-1]
        # In the app a chat with a unit's agent says whose unit it is about; the test puts it in front.
        lines.append({"at": turn["at"], "who": turn["person"], "kind": "person", "text": re.sub(r"^In the unit [\w-]+: ", "", turn["task"])})
        # What was done until the answer, by the agent asked and by those it
        # handed the work to. Each thing is told once per agent and turn.
        told = set()
        for t in chat:
            who = t["agent"].split("/")[-1]
            if t["started_by"] == "person" and t is not turn:
                continue
            for s in t["steps"] or []:
                if s["kind"] != "tool" or not when(turn["at"]) <= when(s["at"]) <= when(answer["at"]):
                    continue
                text = None if lines_of_feed and s.get("tool") in IN_FEED else DOING.get(s.get("tool"))
                if s.get("tool") == "ask_agent":
                    to = re.search(r'"agent"\s*:\s*"(?:[\w-]+/)?([\w-]+)"', s["text"])
                    text = f"hands it to the {to[1]}" if to else None
                if text and (who, text) not in told:
                    told.add((who, text))
                    lines.append({"at": s["at"], "who": who, "kind": "does", "text": text})
        lines.append({"at": answer["at"], "who": turn["agent"].split("/")[-1], "kind": "says", "text": answer["text"].strip()})
    if SECRET.search(json.dumps(lines, ensure_ascii=False).replace("\\n", "\n")):
        raise ValueError("something in it looks like a secret or a real address")
    order = {"person": 3, "says": 2}
    lines.sort(key=lambda x: (when(x["at"]), order.get(x["kind"], 1)))
    for x in lines:
        x["t"] = int((when(x.pop("at")) - zero).total_seconds())
    # The containers' addresses are of the cluster's own network, inside the machine.
    apps = running(feed, online)
    if apps:
        lines.append({"t": lines[-1]["t"], "who": "garrison", "kind": "runs", "text": "", "apps": apps})
    return lines


def main():
    bin_, index = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
    page = index.read_text()
    had = re.search(r'<script type="application/json" id="talks">(.*?)</script>', page, re.S)
    had = {t["title"]: t for t in json.loads(had[1])} if had else {}
    talks = []
    for title, step, first, asks, chats in TALKS:
        try:
            turns = rows(bin_ / "traces" / f"{step}.jsonl")
            talks.append({"title": title, "lines": talk(turns, first, asks, chats, bin_ / "feed" / step)})
        except ValueError as e:
            print(f"talks.py: {title}: {e}; " + ("the one before stays" if title in had else "left out"), file=sys.stderr)
            talks += [had[title]] if title in had else []
    if not talks:
        return
    # < is escaped, so nothing said in a chat can end the script element.
    data = json.dumps(talks, ensure_ascii=False, separators=(",", ":")).replace("<", "\\u003c")
    block = f'<!-- talks -->\n<script type="application/json" id="talks">{data}</script>\n<!-- /talks -->'
    page, n = re.subn(r"<!-- talks -->.*?<!-- /talks -->", lambda _: block, page, flags=re.S)
    if n != 1:
        sys.exit("talks.py: no place for the conversations in " + str(index))
    index.write_text(page)


if __name__ == "__main__":
    main()
