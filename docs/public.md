# Apps for anyone who signs up

An app of a unit, a shop or a club's page, may be open to people who are not Garrison's: anyone in the world signs up with an email address, confirms it, sets a password (Keycloak asks for it only once the address is confirmed), and is in. They never become Garrison's people.

## For an app

In the stack, the environment asks for it:

```yaml
environments:
  main: { signin: public }
```

Without a session, a visitor is sent to the sign-in of the realm `public` in Keycloak, which offers to sign up. Once in, the app gets the same headers as a private app does from Garrison's sign-in: `X-Auth-Request-Email`, `X-Auth-Request-User` and `X-Auth-Request-Preferred-Username`, and the ingress key in `X-Garrison-Ingress`, which the app compares with `GARRISON_INGRESS_KEY` before it believes them (garrison/platform/contracts). So an app made for `private` works for strangers unchanged. An environment is one or the other: `private` and `signin: public` together are refused.

## Who decides

Opening an app is a person's to confirm, always: a change of a stack that opens an address to people without an account, with `signin: public` or without any sign-in (`main: {}`), or one for the unit's people (`private: unit`) to everyone with an account (`private: true`), is never merged by an agent, also where the unit's agents decide or one has a grant. It waits for an admin of the unit under Waiting for you. A new version of an app that is open already, and closing one, go the usual way.

## Apart from Garrison

The realm `public` is a realm of its own, a hard boundary rather than a setting: its people have no account in the Git server, cannot talk to the agents, are in no unit and never reach the app at `app.garrison.<domain>`, which know only the realm `garrison`. Its sign-in proxy, `sso-public` at `signin.garrison.<domain>`, keeps its session in a cookie of its own (`_garrison_public`): a session of one realm counts nothing for the other's apps. Garrison's people who want to use such an app sign up there like anyone.

## What it needs

- **Outgoing mail:** a sign-up confirms its address by mail, and a forgotten password is reset by mail. The installer's answers name the mail server (`SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM`, `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_TLS`; installer/README.md); the password is kept only as the Secret `smtp-password`. Without a mail server nobody can sign up: the realm exists, but registration is off.
- **A public address:** strangers must reach the machine, with a certificate their browsers trust: Let's Encrypt (`TLS_MODE=letsencrypt`, installer/README.md). Forwarding the ports, or a tunnel, is the machine's owner's to set up.

The installer creates and keeps the realm (`garrison/keycloak/realm.sh`); running it again with other mail settings changes them.

## Against abuse

- Sign-ups from one address are limited by Traefik: thirty requests an hour to Keycloak's registration, ten at once (`signup-limit` in `garrison/traefik/dynamic.yaml`).
- Only confirmed addresses get in: the realm asks for the confirmation, and the proxy refuses an unconfirmed address.
- Guessing passwords: after ten failures an account waits, longer each time (Keycloak's brute-force detection).
- Anyone may delete their account in Keycloak's account page (`https://keycloak.garrison.<domain>/realms/public/account`).

Not yet: a cap on the number of accounts or what each may store (that is the app's own), and a captcha (Keycloak's needs Google's reCAPTCHA, a request to an outside service on every sign-up).

Tested in the scenario `signup`.
