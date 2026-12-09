# Problems we cannot fix

Gaps we know of that the platform cannot close itself, usually because Gitea or Docker offer no way to. For each: why, and what we do instead. Gaps we can and plan to close are in [status.md](status.md), "Known limits".

## Root admins can switch off "changes only by pull request"

Branch protection keeps everyone, root admins included, from pushing to `main` of a config repo (tested: a Gitea site admin's push to `garrison/config` is refused, by the API and by `git push`). But a site admin can edit or delete the protection rule itself in Gitea's settings, push, and put it back.

- **Why:** Gitea has no setting that binds its site admins; they can change any repo's settings.
- **Instead:** the gateway writes the rule back whenever it differs, at its next sync, so the window is short. Keep the group `root-admins` small. To come: an alert when a protection rule changes, and the change records of the deployer.

## Repos can be deleted in Gitea's UI

- Root admins (Gitea site admins) can delete any repo, in the UI or the API.
- Unit admins can delete their unit's repos too, as long as their team has admin access (today). Lowering it to write access, with deletion through an approved pull request done by the gateway, is planned and closes this part.

- **Why:** Gitea has no setting to switch off repo deletion; it follows the access level, and site admins have every level.
- **Instead:** keep deletion rights with root admins only (planned, see above). A deleted repo's history is gone unless there is a backup: snapshots of Gitea's data are not built yet, so today nothing brings a deleted repo back.

## Gitea logs agents' Git fetches as the admin

Sandboxes clone and fetch through the agent service, which asks Gitea with the admin account after checking, as the person, that they may read the repo.

- **Why:** Gitea's Git protocol has no Sudo, and the agent service holds no token of the person's for Gitea.
- **Instead:** the agent service logs each fetch with the person and the agent. Changes never go this way: they are patches applied by Gitea's API as the person, so commits, pull requests and branch protection show and bind the person.

## Root on the machine can do everything

Whoever is root on the machine, or can use its Docker daemon, can read every secret, change any container and bypass every rule above.

- **Why:** that is what root is; the platform runs on one machine.
- **Instead:** only the deployer, the gateway, the guards and the system runner reach Docker; people and agents never do. Keep root access to the people who are root admins anyway.

## Agents can misjudge

The LLM sometimes refuses a harmless request or writes a sloppy change (seen in the tests: an agent took a request for a test note as a prompt injection, and another listed bob under both roles in `members.yaml`).

- **Why:** a language model's judgement; better prompts and models reduce it but never remove it.
- **Instead:** nothing an agent does takes effect without a person: changes are pull requests, checked by `garrison/approval` and merged by someone allowed to. The tests retry where a model may need a second ask.
