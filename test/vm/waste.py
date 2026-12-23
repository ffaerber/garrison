#!/usr/bin/env python3
"""What the agents' turns lost time on, from the turns the scenarios
recorded: waste.py bin/traces/*.jsonl. A clone holds its fixture's turns
too, so each turn counts once. It judges nothing: a green scenario may hide
a turn cut off or a tool that kept failing, and this shows it."""
import collections
import datetime
import json
import os
import re
import sys

INSTALL = re.compile(r"\b(apk add|apt(-get)? install|pip3? install|npm (i|install|ci)\b|go install|go mod download)")
SLEEP = re.compile(r"\bsleep +(\d+)")


def when(text):
    text = re.sub(r"\.(\d{1,6})\d*", r".\1", text).replace("Z", "+00:00")
    text = re.sub(r"\.(\d+)", lambda m: "." + m.group(1).ljust(6, "0"), text)
    return datetime.datetime.fromisoformat(text)


def turns(paths):
    seen = set()
    for path in paths:
        for line in open(path, errors="replace"):
            try:
                t = json.loads(line)
            except ValueError:
                continue
            key = (t.get("agent"), t.get("at"), t.get("task"))
            if key not in seen:
                seen.add(key)
                yield os.path.basename(path).removesuffix(".jsonl"), t


def main(paths):
    agents = collections.defaultdict(collections.Counter)
    errors, unfinished, longest = collections.Counter(), [], []
    for step, t in turns(paths):
        a = agents[t["agent"].split("/")[-1]]
        a["turns"] += 1
        a["seconds"] += (when(t["updated"]) - when(t["at"])).total_seconds()
        steps = t.get("steps") or []
        if t.get("status") != "ok":
            last = next((s.get("text", "") for s in reversed(steps) if s.get("kind") == "error"), "")
            unfinished.append((t["at"][:19], step, t["agent"], t.get("status"), last[:100].replace("\n", " ")))
        open_calls = collections.defaultdict(list)
        for s in steps:
            tool, text = s.get("tool", ""), s.get("text") or ""
            if s.get("kind") == "tool":
                a["calls"] += 1
                open_calls[tool].append(s)
                if tool == "bash":
                    a["installs"] += bool(INSTALL.search(text))
                    a["slept"] += sum(int(n) for n in SLEEP.findall(text))
            elif s.get("kind") == "result":
                if s.get("error") or text.startswith("error"):
                    a["failed"] += 1
                    errors[(tool, re.sub(r"\S*https?://\S+|\d+", "*", text)[:90].replace("\n", " "))] += 1
                if open_calls[tool]:
                    call = open_calls[tool].pop(0)
                    took = (when(s["at"]) - when(call["at"])).total_seconds()
                    longest.append((took, step, t["agent"], tool, (call.get("text") or "")[:90].replace("\n", " ")))
    print(f"{'agent':<12}{'turns':>6}{'minutes':>9}{'calls':>7}{'failed':>8}{'installs':>10}{'slept min':>11}")
    for name, a in sorted(agents.items(), key=lambda kv: -kv[1]["seconds"]):
        print(f"{name:<12}{a['turns']:>6}{a['seconds'] / 60:>9.0f}{a['calls']:>7}{a['failed']:>8}{a['installs']:>10}{a['slept'] / 60:>11.1f}")
    print(f"\nTurns that did not end well: {len(unfinished)}")
    for u in sorted(unfinished):
        print("  " + "  ".join(u))
    print("\nErrors the tools gave most:")
    for (tool, text), n in errors.most_common(15):
        print(f"  {n:>4}  {tool}: {text}")
    print("\nThe longest calls:")
    for took, *rest in sorted(longest, reverse=True)[:15]:
        print(f"  {took / 60:>5.1f} min  " + "  ".join(rest))


if __name__ == "__main__":
    main(sys.argv[1:])
