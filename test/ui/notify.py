"""alice is told on her phone what is new, while Garrison is closed
(docs/notifications.md). Run by test/ui/run.sh notify, from
test/e2e/scenarios/notify.sh, with its push service at UI_SITE.

The browser is Chromium whole, as its headless shell shows no notifications.
Its maker's push service is stood in for: what subscribes is replaced by a
subscription at UI_SITE with keys made here, and what came there is opened
with those keys, as a browser does, and given to the service worker.
"""

import json
import os
import urllib.request

from lib import APP, Person, browser, check, done, open_change, push, section, until

SERVICE = os.environ["UI_SITE"]
b = browser(whole=True)
alice = Person(b, "alice", size=(390, 844))
alice.ctx.grant_permissions(["notifications"], origin=APP)
alice.ctx.add_init_script("""if (window.PushManager && location.origin === '%s') {
  const b64 = (b) => btoa(String.fromCharCode(...new Uint8Array(b))).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '');
  const bytes = (s) => Uint8Array.from(atob(s.replaceAll('-', '+').replaceAll('_', '/')), (c) => c.charCodeAt(0));
  const kept = () => JSON.parse(localStorage.getItem('test.push') || 'null');
  const sub = (k) => k && { endpoint: '%s/alice', options: { applicationServerKey: bytes(k.app).buffer },
    toJSON: () => ({ keys: { p256dh: k.pub, auth: k.auth } }),
    unsubscribe: async () => { localStorage.removeItem('test.push'); return true; } };
  PushManager.prototype.getSubscription = async () => sub(kept());
  PushManager.prototype.subscribe = async (o) => {
    const pair = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, true, ['deriveBits']);
    localStorage.setItem('test.push', JSON.stringify({ app: b64(o.applicationServerKey), auth: b64(crypto.getRandomValues(new Uint8Array(16))),
      pub: b64(await crypto.subtle.exportKey('raw', pair.publicKey)), key: await crypto.subtle.exportKey('jwk', pair.privateKey) }));
    return sub(kept());
  };
  window.unseal = async (body) => {
    const k = kept(), m = bytes(body), text = new TextEncoder(), from = m.slice(21, 21 + m[20]);
    const ec = { name: 'ECDH', namedCurve: 'P-256' };
    const mine = await crypto.subtle.importKey('jwk', k.key, ec, false, ['deriveBits']);
    const shared = await crypto.subtle.deriveBits({ name: 'ECDH', public: await crypto.subtle.importKey('raw', from, ec, false, []) }, mine, 256);
    const hkdf = async (ikm, salt, info, n) => crypto.subtle.deriveBits({ name: 'HKDF', hash: 'SHA-256', salt, info }, await crypto.subtle.importKey('raw', ikm, 'HKDF', false, ['deriveBits']), n * 8);
    const ikm = await hkdf(shared, bytes(k.auth), new Uint8Array([...text.encode('WebPush: info'), 0, ...bytes(k.pub), ...from]), 32);
    const key = await hkdf(ikm, m.slice(0, 16), new Uint8Array([...text.encode('Content-Encoding: aes128gcm'), 0]), 16);
    const iv = await hkdf(ikm, m.slice(0, 16), new Uint8Array([...text.encode('Content-Encoding: nonce'), 0]), 12);
    const out = new Uint8Array(await crypto.subtle.decrypt({ name: 'AES-GCM', iv }, await crypto.subtle.importKey('raw', key, 'AES-GCM', false, ['decrypt']), m.slice(21 + m[20])));
    return new TextDecoder().decode(out.slice(0, out.lastIndexOf(2)));
  };
}""" % (APP, SERVICE))
read = 0  # the messages looked at so far


def came() -> list:
    """The messages the push service has for alice's phone, sealed."""
    with urllib.request.urlopen(f"{SERVICE}/alice", timeout=10) as r:
        return json.load(r)


def told(seconds: float = 150) -> dict:
    """The next message, opened with the phone's key."""
    global read
    sealed = until(seconds, lambda: came()[read:])[0]
    read += 1
    n = json.loads(alice.page.evaluate("m => window.unseal(m)", sealed))
    print(f"told: {n}", flush=True)
    return n


def turn_on() -> bool:
    p = alice.app("/inbox")
    p.get_by_test_id("push").wait_for()
    p.get_by_test_id("push").scroll_into_view_if_needed()
    alice.snap("notifications")
    p.get_by_role("button", name="Turn on for this device").click()
    p.get_by_test_id("push-said").wait_for()
    alice.snap("turned on")
    return "It is on" in p.get_by_test_id("push-said").inner_text()


def shown(n: dict) -> bool:
    """The phone shows n: the service worker gets it as from the browser."""
    p = alice.page
    regs = []
    cdp = alice.ctx.new_cdp_session(p)
    cdp.on("ServiceWorker.workerRegistrationUpdated", lambda e: regs.extend(e["registrations"]))
    cdp.send("ServiceWorker.enable")
    until(10, lambda: p.wait_for_timeout(200) or regs)
    cdp.send("ServiceWorker.deliverPushMessage", {"origin": APP, "registrationId": regs[0]["registrationId"], "data": json.dumps(n)})
    return until(10, lambda: n["title"] in p.evaluate("() => navigator.serviceWorker.ready.then(r => r.getNotifications()).then(l => l.map(n => n.title))"))


def tap(path: str) -> bool:
    """alice taps the notification for path, with the app open."""
    # A page may be focused only after a real tap, which a test has none of.
    alice.ctx.service_workers[0].evaluate("""(path) => {
      WindowClient.prototype.focus = async function () { return this; };
      const e = new ExtendableEvent('notificationclick');
      e.notification = { close() {}, data: { path } };
      self.dispatchEvent(e);
    }""", path)
    p = alice.page
    p.wait_for_url(f"{APP}{path}", timeout=15_000)
    p.wait_for_timeout(1000)
    alice.snap("tapped")
    # The commander, which she left open, does not lie over it.
    return p.get_by_test_id("commander").count() == 0


def bob_proposes() -> int:
    """bob proposes a change in todo's config, with git."""
    push("bob", "todo", "config", {"notes.md": "Watering on Mondays.\n"}, "A note for the unit", new_branch="notify")
    return open_change("bob", "todo", "config", "notify", "A note for the unit")


def quiet(seconds: int) -> bool:
    """Nothing more comes for a while."""
    alice.page.wait_for_timeout(seconds * 1000)
    return len(came()) == read


section("alice turns it on for her phone")
check("one button, and it is on", turn_on)
first = check("a first message comes", told, 30) or {}
check("which the phone shows", lambda: first["title"] == "It works" and shown(first))

section("a change waits for her")
number = check("bob proposes a change", bob_proposes)
n = check("her phone is told", told) or {}
check("little: no name, no unit, no title", lambda: n["title"] == "A change waits for you" and not any(w in (n["title"] + n["body"]).lower() for w in ("bob", "todo", "note")))
check("the phone shows it", lambda: shown(n))
check("a tap opens the change", tap, f"/c/todo/config/{number}")
check("she is told once", quiet, 30)

section("the commander answers after she has left")
check("she asks and puts the phone away", lambda: alice.commander_send("Which apps does the unit todo have? One short sentence.", True) and bool(alice.page.goto("about:blank") or True))


def opened() -> dict:
    # The sealed message needs the app's page, which then reads no chat.
    sealed = until(600, lambda: came()[read:])
    alice.app("/people")
    return told(5) if sealed else {}


a = check("her phone is told", opened) or {}
check("that an agent wrote", lambda: a["title"] == "An agent wrote to you")
check("a tap opens the chat", tap, a.get("path", "/none"))
check("with the answer", lambda: until(30, lambda: alice.page.locator("main [data-testid=answer]").last.inner_text()))

section("she turns it off")


def turn_off() -> bool:
    p = alice.app("/inbox")
    p.get_by_test_id("push-devices").get_by_role("button", name="Turn off").click()
    p.get_by_role("button", name="Turn on for this device").wait_for()
    return True


check("one button", turn_off)
done()
