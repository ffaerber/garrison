# A domain of a unit's own

An app answers at `https://<app>.<unit>.<domain>`, below Garrison's own domain. A unit may have a domain besides, bought anywhere: `freshdry.example` for its shop, or for all of it.

## Asking for one

On the Apps page, below the unit's apps: **Use a domain of your own…**, the domain, and what it stands for. Or in the chat: "use freshdry.example for the shop". Either way it is a change of `domains.yaml` in the unit's config:

```yaml
domains:
  - domain: freshdry.example   # the app shop: its page here, its other public services below
    app: shop                  # (api.freshdry.example)
  - domain: ourclub.example    # the whole unit: web at the domain itself,
                               # every other address of the unit below it (api.ourclub.example)
```

**A person always decides**, also in a unit whose agents decide. Only the environment `main` gets a domain, and never by a path: `api.freshdry.example`, not `freshdry.example/api`. A domain has at most 50 characters.

The first unit that names a domain has it, with every name below. One that overlaps Garrison's own domain, or another unit's, is refused.

## The records

Garrison cannot change the domain's DNS, so a person sets the records where they bought it. The Apps page lists them, for example:

| Name | Type | Leads to |
| --- | --- | --- |
| `freshdry.example` | A | the address Garrison's own domain leads to |
| `api.freshdry.example` | CNAME | `freshdry.example` |

For a whole unit the second is `*.ourclub.example`. Other A, AAAA or CNAME records of the same names have to go: all of a name's addresses must lead to Garrison, as a visitor may take any.

The deployer looks every five minutes, at public name servers (`DOMAINS_DNS`, installer/README.md), and the page says what it sees: no record yet, leads elsewhere and where to, in use. A domain is used only once **every** name it needs leads here.

If a domain in use leads elsewhere, or nowhere, for an hour, its apps go back to their own addresses. Name servers that do not answer change nothing.

If the machine's own address changes, the A record has to follow. Garrison does not do that.

## What happens then

- **The certificate:** Traefik asks Let's Encrypt for it, whatever the installation's `TLS_MODE` is, and renews it. Let's Encrypt asks for a proof at the domain itself on port 443 (TLS-ALPN), so the internet must reach the machine there. No DNS password is needed.
- **The addresses:** the app's page is at the new domain, and its old address leads there, with the same path. A back end's old address goes on answering.
- **The app's code** needs no change: `{{url}}`, `{{host}}` and `{{url:<service>}}` in a stack name the new address, and `{{origins}}` both.
- **Who may open it** stays as it was: a private app asks for the sign-in there too, and one for the unit's people lets in only them.

Giving a domain up, on the same page, is a change as well. Then the apps are at their own addresses again and links to the domain no longer work.

## Signing in there

A browser sends a cookie only to the domain it is from, so Garrison's sign-in is not known at `freshdry.example`. The door (`control-plane/internal/door/own.go`) brings it there:

1. Without a session, a page's visitor is sent to `door.garrison.<domain>`, where the browser has Garrison's cookie, or gets it at the usual sign-in form.
2. From there they go back with a code that works once, for one minute, in that browser and at that address.
3. The browser gets a random name for the session, valid at the own domain for at most a week. The session itself stays in the door, which asks the login proxy about it at every request: who may no longer sign in to Garrison is out there too.

The door keeps these sessions in memory. After it restarts, a browser goes through the three steps again, without a form while the person is signed in to Garrison.

A call from a page's code without a session gets 401 rather than a form. Share links ([sharing.md](sharing.md)) work at the own domain, and those made before lead there.

## Not yet

- A machine the internet does not reach on port 443 gets no certificate for such a domain. The way there is a second record, `_acme-challenge.freshdry.example`, that leads to the installation's domain.
- Mail at the domain, or any other record of it, is not Garrison's.

Tested in the scenario `domains`, with `firstdomain.test` for an app and `seconddomain.test` for a unit; not with a real domain yet.
