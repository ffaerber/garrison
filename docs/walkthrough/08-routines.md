# 8. Routines: agents on a schedule

A routine is work an agent does by itself, on a schedule or when something
happens, such as "every Monday at 8, check the website answers and tell
us". Routines are listed in `routines.yaml` of the unit's config. Like
everything there, a new routine is a change to approve, and nothing runs
until it is merged. What a routine finds is posted in the unit's feed.

## Asking for one

The simplest way is to ask the commander:

> In todo, every day at 9, check that todo answers and tell us

The operator writes the routine into `routines.yaml` and proposes it, owned
by you. If the routine changes a repo, the same change gives the agent the
right it needs for that, in `grants.yaml`. Merge it, and the routine runs
from then on.

## Writing them by hand

`routines.yaml` can also be written by hand. In the browser test, alice
pushes two routines to a branch of `todo/config` and proposes them.
`schedule` is a cron schedule, in the installation's time zone; `every: 6h`
works too:

```yaml
- agent: operator
  name: greeting
  schedule: "0 9 * * *"
  owner: alice
  task: Report in one sentence that the scheduled greeting of todo ran. Change no files.
- agent: operator
  name: sundays
  schedule: "5 9 * * *"
  owner: bob
  task: "Call ask_person with exactly this question: Should done todos be cleared every Sunday, yes or no? Then end your turn. When you have the answer, say in one sentence what bob decided."
```

A root admin approves it; its page then says it can be merged, and alice
merges it:

![The routines, approved](img/routines-approve.png)

At its time, the greeting is posted in todo's feed:

![The greeting in todo's feed](img/routines-greeting.png)

## A routine that asks

The second routine needs a decision from bob, so it asks him in a chat of
his own with the operator. The question waits for him in his inbox, under
**Questions for you**:

![Waiting for bob in his inbox](img/routines-waiting.png)

**Answer in the chat** opens the chat. His answer is his next message
there, and the routine goes on with it, in the same chat:

![The routine goes on](img/routines-went-on.png)

## More

The walkthrough ends here. What else people get done by talking to the
agents, each played by a test against a real model, is in
[scenarios.md](../scenarios.md); what Garrison is made of, in
[spec.md](../spec.md) and [status.md](../status.md).
