# 8. Routines: agents on a schedule

A routine is work an agent does by itself, on a schedule, such as "every
Monday at 8, check the website answers and tell us". Routines are listed in
`routines.yaml` of the unit's config. Like everything there, a new
routine is a pull request, and nothing runs until it is merged. What a
routine finds is posted in the unit's feed.

## Asking for one

The simplest way is to ask the commander:

> In todo, every day at 9, check that todo answers and tell us

The operator writes the routine into `routines.yaml` and opens a pull
request, owned by you. If the routine changes a repo, the same pull request
gives the agent the right it needs for that, in `grants.yaml`. Merge it,
and the routine runs from then on.

## Writing them in Gitea

`routines.yaml` can also be edited by hand. In the browser test, alice adds
two routines in Gitea's editor, on a new branch. `schedule` is a cron
schedule, in the installation's time zone; `every: 6h` works too:

```yaml
- agent: operator
  name: greeting
  schedule: "0 9 * * *"
  owner: alice
  task: Say in one sentence that the scheduled greeting of todo ran. Change nothing.
- agent: operator
  name: sundays
  schedule: "5 9 * * *"
  owner: bob
  task: "Call ask_person with exactly this question: Should done todos be cleared every Sunday, yes or no? Then end your turn. When you have the answer, say in one sentence what bob decided."
```

She commits it to a new branch, and Gitea offers to propose it:

![routines.yaml, ready to propose](img/routines-edit.png)

She opens the pull request. Once it is approved, she merges it:

![The pull request with the routines](img/routines-proposed.png)

At its time, the greeting is posted in todo's feed:

![The greeting in todo's feed](img/routines-greeting.png)

## A routine that asks

The second routine needs a decision from bob, so it asks him in a chat of
his own with the operator. The question waits for him in his inbox, under
**Questions for you**:

![Waiting for bob in his inbox](img/routines-waiting.png)

**Answer in the chat** opens the chat. His answer is his next message there, and the
routine goes on with it, in the same chat:

![The routine goes on](img/routines-went-on.png)

Next: [9. Scheduled jobs](09-scheduled-jobs.md)
