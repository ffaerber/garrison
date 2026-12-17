# Problems we cannot fix

Gaps we know of that the platform cannot close itself, usually because Kubernetes or Docker offer no way to. For each: why, and what we do instead. Gaps we can and plan to close are in [status.md](status.md), "Known limit## Repos can be deleted

- Root admins, and a unit's admins for its repos, can delete a repo through the Git server's API.

- **Why:** deleting a repo is part of running a unit, and the Git server follows the access level.
- **Instead:** the Git server's dataset (`<pool>/system/git`) has Sanoid's snapshots, hourly for a day and daily for a month, so a deleted repo comes back from the snapshot before it (by hand, on the machine). Planned: deletion through an approved change done by the gateway, and admin rights below root lowered to write.

Since Garrison has its own Git server, branch rules bind root admins too: only the platform's account (the installer's `ADMIN_USER`, whose password only the machine's root reads) changes a repo's rules, and agents' fetches reach the server as the person they work for.

on.

## Root on the machine can do everything

Whoever is root on the machine, or can use its Docker daemon, can read every secret, change any container and bypass every rule above.

- **Why:** that is what root is; the platform runs on one machine.
- **Instead:** only the deployer, the gateway, the guards and the system runner reach Docker; people and agents never do. Keep root access to the people who are root admins anyway.

## Agents can misjudge

The LLM sometimes refuses a harmless request or writes a sloppy change (seen in the tests: an agent took a request for a test note as a prompt injection, and another listed bob under both roles in `members.yaml`).

- **Why:** a language model's judgement; better prompts and models reduce it but never remove it.
- **Instead:** nothing an agent does takes effect without a person: changes are pull requests, checked by `garrison/approval` and merged by someone allowed to. The tests retry where a model may need a second ask.
