# Who may do what: roles

**Planned, in the order below; what exists already is marked.** Changes to roles go through Git, as everything does; Keycloak shows them and never decides them.

## The roles

Who runs things has an account in the realm `garrison`, one for all units:

| Role | What they do | |
| --- | --- | --- |
| Root admin | look after the whole installation | exists, as the Keycloak group `root-admins` |
| Admin of a unit | decide everything in it, appoint others | exists, `members.yaml` |
| Manager of a unit | merge and deploy changes of its apps, add and remove members | planned |
| Member of a unit | work on it, propose changes | exists, `members.yaml` |

A manager, a person or an agent, does not appoint managers or admins, open an app to the public, manage secrets or delete the unit. An agent as manager waits for a person wherever an agent does today.

Who only uses an app has no role in a unit and changes nothing in Garrison:

| Who | How they come in | |
| --- | --- | --- |
| Visitor | a public page; the app does not know who they are | exists |
| Guest | a share link, without a form ([sharing.md](sharing.md)) | exists |
| Signed up | a confirmed address, in the realm `public` ([public.md](public.md)) | exists |

Roles inside an app (a game's referee, a shop's packer) are the app's own.

## Steps

1. **Nobody changes Keycloak past Git.** Its admin pages are not reachable from the network, only the sign-in and a person's own account page. Only Garrison writes groups and roles. It compares them with Git regularly, puts back what differs and says so in the feed. The list of root admins moves to Git. Whoever has the machine itself can still get in when the sign-in is broken. Passwords, passkeys, second factors and links to join stay outside Git.
2. **Managers, and units as groups.** `members.yaml` gets `managers:`. Keycloak's groups `<unit>/admins`, `<unit>/managers` and `<unit>/members` follow it, and an app is told the person's role in its unit.
3. **Guests without a link.** With `signin: guest`, a public app gives whoever opens its address a guest's id, as a share link does.
4. **"Keep my points".** A guest makes an account in the realm `public` and stays the same person for the app ([stories.md](stories.md), S12).

Later, when a unit has customers: a unit that wants its own, apart from the others', gets a realm or an organization in Keycloak for them.

## Why not a realm per unit

A realm is a set of accounts of its own: a person in three units would have three accounts and sign in three times. Groups in one realm say the same with one account.
