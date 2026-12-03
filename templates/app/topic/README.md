# {{repo}}

A research topic of the unit {{unit}}: where it could go (`plan.md`), what is new on it (`news.yaml`) and what was found that lasts (`notes/`). Garrison's agents keep it current by themselves, with two chains of command:
- `news-page`, daily: the coder reads `topics.md`, the scout looks at its sources and searches the web, and the coder rewrites `news.yaml`;
- `research`, weekly: the scout digs deeper (makers, prices, what people say in forums, regulations, the plan's open questions), and the coder writes a note with every fact's source and keeps `plan.md` current from it.

Both propose and merge by themselves; each merge builds the page again and deploys it. The scout reads the web but cannot change any repo; the coder changes this repo but never opens a web page.

- `topics.md`: what to follow, in plain words, with the sites to look at first. Each topic is a `## ` heading. A line `Only from: example.com, forum.example.org` under one limits its news to those sites. Edit it whenever you like; a change starts an update at once.
- `plan.md`: where the topic could go: market, costs, risks, open questions, next steps. The research keeps it current; change it whenever you like, the agents keep what you wrote unless the facts say otherwise.
- `notes/<YYYY-MM-DD>.md`: what each research found, each fact with its link.
- `news.yaml`: the news, one item per story with its title, link, source, date, topic and a one-line summary. `keep` is how many days an item stays.
- `main.go`, `news.go`, `research.go`, `page.html`: the page, with the plan, the news and the notes. It has no JavaScript, escapes everything it shows, and links only to `https://` addresses.
- `main_test.go`: its tests. They check `news.yaml` (an unknown field, a link that is not `https://`, the same link twice, a topic that is not a heading of `topics.md`, a link off its topic's `Only from` sites), the notes (named by their date, at most 20 kB each) and the plan (at most 30 kB): a mistake fails the pipeline, so no image is built and the page keeps its last good version.
- `Dockerfile`, `.gitea/workflows/pipeline.yaml`: on every push, one BuildKit build that tests, builds and pushes `{{registry}}/{{unit}}/{{repo}}:<commit>`.

## Running it

How it runs is not in this repo: a stack in `{{unit}}/config` names this repo as its source. `stacks/{{repo}}.yaml` runs `main` at `https://{{repo}}.{{unit}}.<domain>`, behind the installation's sign-in:

```yaml
source: {{repo}}
entrypoint: web

services:
  web:
    image: "{{registry}}/{{unit}}/{{repo}}:{{commit}}"
    port: 8080
    resources: { memory: 64Mi }

environments:
  main: { private: true }
```

## Keeping it current

Ask the operator: "Keep {{repo}} current: news every morning, research every Monday". It proposes in `{{unit}}/config`:
- a routine running the chain `news-page` every morning, and one running the chain `research` every week;
- one running each when `topics.md` changes on `main` (`on_push` with `paths: [topics.md]`, so the coder's own merges start nothing);
- the grant that lets the coder merge into `main` once the pipeline passes, with nobody watching. Both chains say `merge: auto`.

An admin of {{unit}} approves them once. After that, nobody approves the updates: undo one by reverting its merge.

## When it becomes a project

When the topic becomes a project of its own (a product, a business), it moves to a unit of its own with everything it gathered: ask the operator to make the unit and transfer `{{repo}}` there (`transfers/<name>.yaml` in `{{unit}}/config`, which an admin of each unit approves).
