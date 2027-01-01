# {{repo}}

A page of what is new on your topics, of the unit {{unit}}: news, job offers, releases, whatever `topics.md` asks for. Garrison's agents keep it current by themselves, with the chain of command `news-page`:
1. the coder reads `topics.md` and the items already on the page;
2. the scout looks at the sources it names and searches the web for each topic;
3. the coder rewrites `news.yaml` with what is new, then proposes and merges it.

Each merge builds the page again and deploys it. The scout reads the web but cannot change any repo; the coder changes this repo but never opens a web page.

- `topics.md`: what the page looks for, in plain words, with the sites to look at first. Each topic is a `## ` heading. A line `Only from: example.com, jobs.example.org` under one limits its items to those sites. Edit it whenever you like; a change starts an update at once.
- `news.yaml`: what the page lists, one item per story with its title, link, source, date, topic and a one-line summary. `keep` is how many days an item stays.
- `main.go`, `news.go`, `page.html`: the page. It has no JavaScript, escapes everything it shows, and links only to the items' own `https://` addresses.
- `main_test.go`: its tests. They check `news.yaml`: a file with a mistake (an unknown field, a link that is not `https://`, the same link twice, a missing date, a topic that is not a heading of `topics.md`, a link off its topic's `Only from` sites, more than 100 items in one topic) fails the pipeline, so no image is built and the page keeps its last good version.
- `Dockerfile`, `.garrison/build.yaml`: on every push, one BuildKit build that tests, builds and pushes `{{registry}}/{{unit}}/{{repo}}:<commit>`.

## Running it

How it runs is not in this repo: a stack in `{{unit}}/config` names this repo as its source. `stacks/{{repo}}.yaml` runs `main` at `https://{{repo}}.{{unit}}.<domain>`, behind the installation's sign-in:

```yaml
source: {{repo}}
entrypoint: web

services:
  web:
    image: "{{registry}}/{{unit}}/{{repo}}:{{commit}}"
    port: 8080
    health: /healthz
    resources: { memory: 64Mi }

environments:
  main: { private: unit }
```

## Keeping it current

It keeps itself current: `.garrison/upkeep.yaml` says what it needs, and each task there is a routine of {{unit}}, for its first admin (`upkeep.yaml` in `{{unit}}/config` names another, or turns it off):
- the chain `news-page` every morning at 7, and when `topics.md` changes on `main` (so the coder's own merges of `news.yaml` start nothing);
- `news.yaml` must not be older than 2 days: older, the alert UpkeepStale fires, and the chain runs again.

Change the times or the tasks by editing `.garrison/upkeep.yaml`. Where {{unit}}'s agents decide by themselves (its human in the loop off), each update is merged once its checks pass; with the human in the loop on, each waits for an admin, unless {{unit}} gives the coder a grant to merge into `main` with nobody watching (ask the operator). Undo one by reverting its merge.
