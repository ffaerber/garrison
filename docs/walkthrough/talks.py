#!/usr/bin/env python3
"""talks.py TRACES INDEX: the conversations the website replays.

Takes them from what the agents' turns recorded in a run (TRACES, the folder
bin/traces: one JSON object per turn) and writes them into INDEX
(site/index.html), between the lines <!-- talks --> and <!-- /talks -->. The
person's part is played by the test; what the agents say is unchanged, and
what they do is told in a few words, from the tools they called.

A conversation that is missing, unfinished, or holds something that looks
like a secret or an address of a real network is left out, with a word on
stderr. When none is left, INDEX stays as it is.
"""
import datetime
import json
import pathlib
import re
import sys

# The conversations: a title, the scenario, and what the person says first.
TALKS = [
    ("Watch films", "films", r"watch some movies"),
    ("One page for everything", "wishes", r"one page where all our things are"),
    ("Music in the car", "wishes", r"music in the car"),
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
    return datetime.datetime.fromisoformat(re.sub(r"\.\d+", "", s).replace("Z", "+00:00"))


def talk(turns, first):
    """talk(TURNS, FIRST): the lines of the chat that begins with FIRST."""
    begin = next((t for t in turns if t["started_by"] == "person" and re.search(first, t["task"], re.I)), None)
    if not begin:
        raise ValueError("not in this run")
    chat = [t for t in turns if t["chat"] == begin["chat"] and when(t["at"]) >= when(begin["at"])]
    asked = [t for t in chat if t["started_by"] == "person"]
    zero, lines = when(begin["at"]), []

    def add(at, who, kind, text):
        lines.append({"t": max(0, int((when(at) - zero).total_seconds())), "who": who, "kind": kind, "text": text})

    for i, turn in enumerate(asked):
        steps = turn["steps"] or []
        says = [s for s in steps if s["kind"] == "says" and s["text"].strip()]
        if turn["status"] != "ok" or not says:
            raise ValueError("a turn without an answer")
        answer = says[-1]
        add(turn["at"], turn["person"], "person", turn["task"])
        # What was done until the answer, by the agent asked and by those it
        # handed the work to. Each thing is told once per agent and turn.
        done, told = [], set()
        for t in chat:
            who = t["agent"].split("/")[-1]
            for s in t["steps"] or []:
                if s["kind"] != "tool" or not when(turn["at"]) <= when(s["at"]) <= when(answer["at"]):
                    continue
                if t["started_by"] == "person" and t is not turn:
                    continue
                text = DOING.get(s.get("tool"))
                if s.get("tool") == "ask_agent":
                    to = re.search(r'"agent"\s*:\s*"(?:[\w-]+/)?([\w-]+)"', s["text"])
                    text = f"hands it to the {to[1]}" if to else None
                if text and (who, text) not in told:
                    told.add((who, text))
                    done.append((s["at"], who, text))
        for at, who, text in sorted(done, key=lambda d: when(d[0])):
            add(at, who, "does", text)
        add(answer["at"], turn["agent"].split("/")[-1], "says", answer["text"].strip())
    for line in lines:
        if SECRET.search(line["text"]):
            raise ValueError("something in it looks like a secret or a real address")
    return lines


def main():
    traces, index = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
    talks = []
    for title, step, first in TALKS:
        try:
            turns = [json.loads(line) for line in (traces / f"{step}.jsonl").read_text().splitlines() if line]
            talks.append({"title": title, "lines": talk(turns, first)})
        except (OSError, ValueError) as e:
            print(f"talks.py: {title} is left out: {e}", file=sys.stderr)
    if not talks:
        return
    page = index.read_text()
    # < is escaped, so nothing said in a chat can end the script element.
    data = json.dumps(talks, ensure_ascii=False, separators=(",", ":")).replace("<", "\\u003c")
    block = f'<!-- talks -->\n<script type="application/json" id="talks">{data}</script>\n<!-- /talks -->'
    page, n = re.subn(r"<!-- talks -->.*?<!-- /talks -->", lambda _: block, page, flags=re.S)
    if n != 1:
        sys.exit("talks.py: no place for the conversations in " + str(index))
    index.write_text(page)


if __name__ == "__main__":
    main()
