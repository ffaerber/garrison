# 7. A second person

Who belongs to a unit is in `members.yaml` of its config: its admins and
its members. A change to it is a change like any other. alice asks the
commander:

> Add bob as a member of the unit todo; alice stays its admin.

It hands the work to the operator, which proposes it. alice is still todo's
only person, so her own change needs nobody else's approval. She merges it,
and within a minute bob may talk to todo's agents on its page.

![bob, added](img/members-merged-config.png)

## Now main takes only approved changes

While alice was todo's only person, she could change main freely. With two
people, main of todo's repos takes only changes that someone other than
their author approved.

bob pushes a new heading for `page.html` straight onto main, and the Git
server refuses it. He pushes it to a branch of its own instead and
proposes it, "Bob's heading". Its page tells him it needs an approval
first, from someone allowed to approve here who did not propose it:

![bob's change waits for an approval](img/members-refused.png)

alice approves it on its page:

![alice approves it](img/members-approve.png)

Then bob merges it, and todo shows his heading.

![bob merges it](img/members-merged.png)

Next: [8. Routines: agents on a schedule](08-routines.md)
